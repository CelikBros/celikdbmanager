package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// While the program runs, its data directory cannot be renamed or removed, and
// neither can the directory above it nor the one above that; once it has
// stopped, they can.
func TestTheHeldDataDirectoryCannotBeMoved(t *testing.T) {
	top := filepath.Join(t.TempDir(), "top")
	parent := filepath.Join(top, "parent")
	dir := filepath.Join(parent, "data")
	if err := os.MkdirAll(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	a, err := newApp(t, Config{Listen: "127.0.0.1:0", Data: dir, KDF: &cheapKDF})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, parent, top} {
		if err := os.Rename(path, path+".moved"); err == nil {
			_ = os.Rename(path+".moved", path)
			t.Errorf("%s was renamed while the program ran", path)
		} else if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			t.Errorf("renaming %s: %v", path, err)
		}
	}
	if err := windows.RemoveDirectory(windows.StringToUTF16Ptr(dir)); err == nil {
		t.Fatal("the data directory was removed while the program ran")
	}
	stopNow(t, a)
	for _, path := range []string{dir, parent, top} {
		if err := os.Rename(path, path+".moved"); err != nil {
			t.Fatalf("after the program stopped, %s: %v", path, err)
		}
		if err := os.Rename(path+".moved", path); err != nil {
			t.Fatal(err)
		}
	}
}

// The steps of preparing the data directory, as afterStep names them.
var dataDirSteps = []string{"resolved", "held", "owner checked", "contents checked", "protected", "contents checked again"}

// The reviewer's swap, tried after each step: the data directory, in a parent
// open to everybody, is renamed and a directory open to everybody is put in
// its place. From the step at which the directory is held on, the swap is
// refused, and so is renaming the parent, and the program runs on the
// directory it checked. Before that step, the program opens whatever is at the
// path then and does everything on that one: the directory moved away keeps
// its access list unchanged.
func TestASwapAtAnyStepNeverReachesAnotherDirectory(t *testing.T) {
	for _, at := range dataDirSteps {
		t.Run(at, func(t *testing.T) {
			base := t.TempDir()
			openToEverybody(t, base)
			parent := filepath.Join(base, "parent")
			dir := filepath.Join(parent, "data")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			original := fileID(t, dir)
			before := describeAccess(t, dir)
			moved := dir + ".old"
			var swapped bool
			var swapErr, parentErr error
			afterStep = func(step string) {
				if step != at {
					return
				}
				parentErr = os.Rename(parent, parent+".old")
				if parentErr == nil {
					_ = os.Rename(parent+".old", parent)
				}
				swapErr = os.Rename(dir, moved)
				if swapErr == nil {
					swapped = true
					if err := os.Mkdir(dir, 0o700); err != nil {
						t.Error(err)
					}
				}
			}
			defer func() { afterStep = nil }()
			a, err := startOn(t, dir)
			afterStep = nil
			if err != nil {
				t.Fatalf("the start: %v", err)
			}
			held := fileID(t, a.DataDir())
			if at == "resolved" {
				// Not held yet: the swap succeeds, and the program
				// holds what it then opened, the new directory.
				if !swapped {
					t.Fatalf("the swap before the directory is held failed: %v", swapErr)
				}
				if held == original {
					t.Fatal("the program holds the directory that was moved away")
				}
				if after := describeAccess(t, moved); after != strings.ReplaceAll(before, dir, moved) {
					t.Fatalf("the directory moved away was changed:\n%s\n%s", before, after)
				}
				checkClosed(t, dir)
				return
			}
			if swapped || swapErr == nil {
				t.Fatalf("the data directory was renamed after the step %q", at)
			}
			if parentErr == nil {
				t.Fatalf("the parent was renamed after the step %q", at)
			}
			if held != original {
				t.Fatal("the program does not hold the directory it checked")
			}
			checkClosed(t, dir)
		})
	}
}

// fileID returns what tells a directory from any other at the time of the
// call: its volume and its file index, read through a handle. (os.SameFile
// reads them from the path when it compares, so it cannot tell a directory
// from the one later put in its place.)
func fileID(t *testing.T, path string) [3]uint32 {
	t.Helper()
	h, err := windows.CreateFile(windows.StringToUTF16Ptr(path), windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		t.Fatal(err)
	}
	return [3]uint32{info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow}
}

// Swapped before the directory is held, for a junction to a directory open to
// everybody: the program refuses it, and the directory the junction leads to
// is left as it was.
func TestAJunctionSwappedInBeforeTheHoldIsRefused(t *testing.T) {
	base := t.TempDir()
	openToEverybody(t, base)
	dir := filepath.Join(base, "data")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(base, "elsewhere")
	if err := os.Mkdir(elsewhere, 0o700); err != nil {
		t.Fatal(err)
	}
	before := describeAccess(t, elsewhere)
	afterStep = func(step string) {
		if step == "resolved" {
			if err := os.Rename(dir, dir+".old"); err != nil {
				t.Error(err)
			}
			makeDirLink(t, dir, elsewhere)
		}
	}
	defer func() { afterStep = nil }()
	_, err := startOn(t, dir)
	afterStep = nil
	if err == nil || !strings.Contains(err.Error(), "reparse point") {
		t.Fatalf("a junction swapped in: %v", err)
	}
	if after := describeAccess(t, elsewhere); after != before {
		t.Fatalf("the directory the junction leads to was changed:\n%s\n%s", before, after)
	}
}

// The handle's own final path is compared with the resolved path: a handle
// that is not the directory at that path is refused.
func TestAHandleElsewhereThanThePathIsRefused(t *testing.T) {
	dir := t.TempDir()
	h, err := openHeld(dir, heldAccess)
	if err != nil {
		t.Fatal(err)
	}
	d := &heldDir{h: h, path: filepath.Join(filepath.Dir(dir), "another")}
	defer d.Close()
	if err := d.check(); err == nil || !strings.Contains(err.Error(), "moved or replaced") {
		t.Fatalf("a handle of another directory: %v", err)
	}
	d.path = dir
	if err := d.check(); err != nil {
		t.Fatalf("the handle of the directory itself: %v", err)
	}
}

// refuseLater makes the start refuse the data directory dir after it was made
// and resolved: an "OWNER RIGHTS" entry takes from its owner the right to
// change its access list.
func refuseLater(t *testing.T, dir string) {
	t.Helper()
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
}

// checkMadeClosed checks a directory the program made above its data
// directory: closed to everybody but this account and SYSTEM.
func checkMadeClosed(t *testing.T, dir string) {
	t.Helper()
	user, _ := windows.GetCurrentProcessToken().GetTokenUser()
	me := user.User.Sid.String()
	allowed, _, protected := accessList(t, dir)
	if !protected || len(allowed) != 2 || !allowed[me] || !allowed["S-1-5-18"] {
		t.Errorf("%s lets in %v (protected %v)", dir, allowed, protected)
	}
}
