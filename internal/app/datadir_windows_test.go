//go:build windows

package app

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
)

// The accounts a data directory must never let in: every account of the
// machine, and the groups every signed-in account belongs to.
var everybody = map[string]string{
	"S-1-1-0":      "Everyone",
	"S-1-5-11":     "Authenticated Users",
	"S-1-5-32-545": "Users",
}

// openToEverybody gives a directory an access list that lets every account
// read and change what is made inside it, as C:\ does.
func openToEverybody(t *testing.T, dir string) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	old, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	var entries []windows.EXPLICIT_ACCESS
	for sid := range everybody {
		s, err := windows.StringToSid(sid)
		if err != nil {
			t.Fatal(err)
		}
		entries = append(entries, windows.EXPLICIT_ACCESS{
			AccessPermissions: fileAllAccess,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
			Trustee: windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeType: windows.TRUSTEE_IS_UNKNOWN,
				TrusteeValue: windows.TrusteeValueFromSID(s)},
		})
	}
	acl, err := windows.ACLFromEntries(entries, old)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
}

// accessList returns the accounts a file's access list allows, by SID, and
// whether the list is protected from its parent's.
func accessList(t *testing.T, path string) (allowed map[string]bool, inherited map[string]bool, protected bool) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, _ := sd.Control()
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatalf("%s has no access list: %v", path, err)
	}
	allowed, inherited = map[string]bool{}, map[string]bool{}
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			t.Fatal(err)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()
		allowed[sid] = true
		if ace.Header.AceFlags&windows.INHERITED_ACE != 0 {
			inherited[sid] = true
		}
	}
	return allowed, inherited, control&windows.SE_DACL_PROTECTED != 0
}

func TestTheDataDirectoryIsClosedToOtherAccounts(t *testing.T) {
	parent := t.TempDir()
	openToEverybody(t, parent)
	// The test's own ground: a directory made here lets everybody in.
	probe := filepath.Join(parent, "probe")
	if err := os.Mkdir(probe, 0o700); err != nil {
		t.Fatal(err)
	}
	if allowed, _, _ := accessList(t, probe); !allowed["S-1-1-0"] {
		t.Fatal("the parent does not pass Everyone on; the test proves nothing")
	}

	cheap := standalone.KDF{Time: 1, MemoryKiB: 64, Threads: 1}
	dir := filepath.Join(parent, "data")
	a, err := newApp(t, Config{Listen: "127.0.0.1:0", Data: dir, RequestLog: io.Discard, KDF: &cheap})
	if err != nil {
		t.Fatal(err)
	}
	serve(t, a)
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	me := user.User.Sid.String()

	allowed, _, protected := accessList(t, dir)
	if !protected {
		t.Error("the data directory still takes over its parent's access list")
	}
	for sid, name := range everybody {
		if allowed[sid] {
			t.Errorf("the data directory lets %s in", name)
		}
	}
	if !allowed[me] || len(allowed) != 2 || !allowed["S-1-5-18"] {
		t.Errorf("the data directory lets in %v, want this account (%s) and SYSTEM", allowed, me)
	}

	// What is written inside takes the directory's list over: a file, the
	// store as setup writes it, the lock file.
	if err := os.WriteFile(filepath.Join(dir, "written.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := standalone.OpenStore(dir, cheap)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetUp("a long enough password"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"written.txt", standalone.StoreFile, lockFile} {
		path := filepath.Join(dir, name)
		allowed, inherited, _ := accessList(t, path)
		for sid, name := range everybody {
			if allowed[sid] {
				t.Errorf("%s lets %s in", path, name)
			}
		}
		if !inherited[me] || len(allowed) != 2 {
			t.Errorf("%s lets in %v (inherited %v)", path, allowed, inherited)
		}
	}
}

func TestTheDefaultDataDirectoryIsTheLocalOne(t *testing.T) {
	dir, err := DefaultDataDir()
	if err != nil {
		t.Fatal(err)
	}
	local, roaming := os.Getenv("LOCALAPPDATA"), os.Getenv("APPDATA")
	if local == "" || roaming == "" {
		t.Skip("LOCALAPPDATA or APPDATA is not set")
	}
	if !strings.EqualFold(dir, filepath.Join(local, "celikdbmanager")) || strings.HasPrefix(strings.ToLower(dir), strings.ToLower(roaming)+`\`) {
		t.Fatalf("the default data directory is %s", dir)
	}
}

// describeAccess writes the access lists of a directory and of everything in
// it, to tell whether any of them changed.
func describeAccess(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
			windows.DACL_SECURITY_INFORMATION|windows.OWNER_SECURITY_INFORMATION)
		if err != nil {
			return err
		}
		b.WriteString(path + " " + sd.String() + "\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// makeDirLink makes a junction (mklink /J needs no extra rights).
func makeDirLink(t *testing.T, link, target string) {
	t.Helper()
	out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
	if err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	t.Cleanup(func() { _ = os.Remove(link) })
}

// checkClosed checks that a directory, and every file in it, lets in only
// this account and SYSTEM, and that the directory's list is its own.
func checkClosed(t *testing.T, dir string) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	me := user.User.Sid.String()
	allowed, _, protected := accessList(t, dir)
	if !protected || len(allowed) != 2 || !allowed[me] || !allowed["S-1-5-18"] {
		t.Errorf("%s lets in %v (protected %v)", dir, allowed, protected)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		allowed, _, _ := accessList(t, path)
		if len(allowed) != 2 || !allowed[me] || !allowed["S-1-5-18"] {
			t.Errorf("%s lets in %v", path, allowed)
		}
	}
}

// The reviewer's junction: folder T open to Everyone, J a junction to it,
// started with -data J. The access list was set on the junction, and T's
// store and lock file came out open to Everyone.
func TestADataDirectoryThroughAJunctionToAnOpenFolderIsClosed(t *testing.T) {
	base := t.TempDir()
	openToEverybody(t, base)
	target := filepath.Join(base, "T")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if allowed, _, _ := accessList(t, target); !allowed["S-1-1-0"] {
		t.Fatal("T does not let Everyone in; the test proves nothing")
	}
	junction := filepath.Join(t.TempDir(), "J")
	makeDirLink(t, junction, target)

	a, err := startOn(t, junction)
	if err != nil {
		t.Fatal(err)
	}
	store, err := standalone.OpenStore(a.DataDir(), cheapKDF)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetUp("a long enough password"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{target, filepath.Join(target, lockFile), filepath.Join(target, standalone.StoreFile)} {
		allowed, _, _ := accessList(t, path)
		for sid, name := range everybody {
			if allowed[sid] {
				t.Errorf("%s lets %s in", path, name)
			}
		}
	}
	checkClosed(t, target)
}

// grantEverybody adds an explicit entry for Everyone to a file's own list.
func grantEverybody(t *testing.T, path string) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	old, _, _ := sd.DACL()
	everyone, _ := windows.StringToSid("S-1-1-0")
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{AccessPermissions: fileAllAccess, AccessMode: windows.GRANT_ACCESS,
		Trustee: windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeType: windows.TRUSTEE_IS_UNKNOWN,
			TrusteeValue: windows.TrusteeValueFromSID(everyone)}}}, old)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	if allowed, _, _ := accessList(t, path); !allowed["S-1-1-0"] {
		t.Fatal("the entry for Everyone was not set; the test proves nothing")
	}
}

// The reviewer's store.json with an explicit entry for Everyone stayed open
// after a start, until the next write. Every start brings the program's own
// files under the directory's protection.
func TestTheProgramsOwnFilesAreClosedAtEveryStart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	first, err := newApp(t, Config{Listen: "127.0.0.1:0", Data: dir, RequestLog: io.Discard, KDF: &cheapKDF})
	if err != nil {
		t.Fatal(err)
	}
	store, _ := standalone.OpenStore(first.DataDir(), cheapKDF)
	if _, err := store.SetUp("a long enough password"); err != nil {
		t.Fatal(err)
	}
	stopNow(t, first)
	for _, name := range []string{standalone.StoreFile, lockFile} {
		grantEverybody(t, filepath.Join(dir, name))
	}
	if _, err := startOn(t, dir); err != nil {
		t.Fatal(err)
	}
	checkClosed(t, dir)
}

func TestAnOwnFileThatIsNotAPlainFileOfItsOwnIsRefused(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// store.json with a second name elsewhere.
	elsewhere := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(elsewhere, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(elsewhere, filepath.Join(dir, standalone.StoreFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := startOn(t, dir); err == nil || !strings.Contains(err.Error(), "hard link") {
		t.Fatalf("a store with a second name: %v", err)
	}
	// The lock file as a junction to a directory elsewhere.
	if err := os.Remove(filepath.Join(dir, standalone.StoreFile)); err != nil {
		t.Fatal(err)
	}
	makeDirLink(t, filepath.Join(dir, lockFile), t.TempDir())
	if _, err := startOn(t, dir); err == nil || !strings.Contains(err.Error(), "link") {
		t.Fatalf("a lock file that is a junction: %v", err)
	}
}

func TestOnlyThisAccountOrTheAdministratorsGroupMayOwnTheDirectory(t *testing.T) {
	user, _ := windows.GetCurrentProcessToken().GetTokenUser()
	for sid, want := range map[string]bool{
		user.User.Sid.String(): true,
		"S-1-5-32-544":         true,  // Administrators
		"S-1-5-18":             false, // SYSTEM
		"S-1-1-0":              false, // Everyone
		"S-1-5-32-545":         false, // Users
		"S-1-5-21-1-2-3-1001":  false, // another account
	} {
		s, err := windows.StringToSid(sid)
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := acceptedOwner(s); err != nil || ok != want {
			t.Errorf("%s as owner: %v %v", sid, ok, err)
		}
	}
	// A directory this account made is its own.
	if err := checkOwnerByHandle(t.TempDir()); err != nil {
		t.Fatal(err)
	}

	// The system's own directory belongs to another account (TrustedInstaller):
	// the program refuses it for its owner, which is looked at before anything
	// else in it, and so before anything could be changed. Making a directory
	// of another account needs that account or an elevated administrator, so
	// the test uses one the system already has.
	sys := os.Getenv("SystemRoot")
	// Whose it is, read without the program's own check, so that a broken
	// check cannot make the test skip.
	sd, err := windows.GetNamedSecurityInfo(sys, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, _ := sd.Owner()
	admins, _ := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if owner == nil || owner.Equals(user.User.Sid) || owner.Equals(admins) {
		t.Skipf("%s belongs to this account here; the start with a foreign owner cannot be tried", sys)
	}
	if err := checkOwnerByHandle(sys); err == nil {
		t.Fatalf("%s, which belongs to %s, passed the owner check", sys, owner)
	}
	if _, err := startOn(t, sys); err == nil || !strings.Contains(err.Error(), "belongs to another account") {
		t.Fatalf("a directory of another account: %v", err)
	}
}

// checkOwnerByHandle opens a directory as the program holds its data
// directory and checks its owner through the handle.
func checkOwnerByHandle(path string) error {
	h, err := openHeld(path, heldAccess)
	if err != nil {
		return err
	}
	d := &heldDir{h: h, path: path}
	defer d.Close()
	return d.checkOwner()
}

// checkPrivate is what refuses a directory or file that did not come out
// closed: it must see an entry for anybody else.
func TestCheckPrivateSeesAnybodyElse(t *testing.T) {
	owners, err := dataDirOwners()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "d")
	if err := createPrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	if err := checkPrivate(dir, owners, true); err != nil {
		t.Fatalf("a directory made private: %v", err)
	}
	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkPrivate(file, owners, false); err != nil {
		t.Fatalf("a file inside it: %v", err)
	}
	grantEverybody(t, file)
	if err := checkPrivate(file, owners, false); err == nil {
		t.Fatal("an entry for Everyone was not seen")
	}
	if err := checkPrivate(file, owners, true); err == nil {
		t.Fatal("a list that follows its parent's was taken as protected")
	}
}

// A directory whose access list the program cannot set (an "OWNER RIGHTS"
// entry takes from its owner the right to change the list) is refused, and the
// program does not start.
func TestADirectoryThatCannotBeMadePrivateIsRefused(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	user, _ := windows.GetCurrentProcessToken().GetTokenUser()
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FR;;;OW)(A;OICI;FR;;;" + user.User.Sid.String() + ")")
	if err != nil {
		t.Fatal(err)
	}
	acl, _, _ := sd.DACL()
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	_, err = startOn(t, dir)
	if err == nil || !strings.Contains(err.Error(), "cannot be closed to other users") {
		t.Fatalf("a directory that cannot be made private: %v", err)
	}
}

// checkOwnFileClosed checks one of the program's own files: its access list
// lets in only this account and SYSTEM, taken over from the directory.
func checkOwnFileClosed(t *testing.T, path string) {
	t.Helper()
	owners, err := dataDirOwners()
	if err != nil {
		t.Fatal(err)
	}
	if err := checkOwnFile(path); err != nil {
		t.Errorf("%s: %v", path, err)
	}
	if err := checkPrivate(path, owners, false); err != nil {
		t.Errorf("%s: %v", path, err)
	}
}
