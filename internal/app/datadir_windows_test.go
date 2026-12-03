//go:build windows

package app

import (
	"io"
	"os"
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
	a, err := New(Config{Listen: "127.0.0.1:0", Data: dir, Log: io.Discard, KDF: &cheap})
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
