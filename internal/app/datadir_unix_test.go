//go:build unix

package app

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
)

// describeAccess writes the modes and owners of a directory and everything in
// it, to tell whether any of them changed.
func describeAccess(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, st, err := ownerOf(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "%s %v %d\n", path, info.Mode(), st.Uid)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func makeDirLink(t *testing.T, link, target string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// checkClosed checks the modes: 0700 for the directory, 0600 for its files.
func checkClosed(t *testing.T, dir string) {
	t.Helper()
	if err := checkPrivate(dir, 0o700); err != nil {
		t.Errorf("%s: %v", dir, err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if err := checkPrivate(filepath.Join(dir, e.Name()), 0o600); err != nil {
			t.Errorf("%s: %v", e.Name(), err)
		}
	}
}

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
	for path, mode := range map[string]os.FileMode{dir: 0o777, filepath.Join(dir, standalone.StoreFile): 0o666, filepath.Join(dir, lockFile): 0o644} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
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
	elsewhere := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(elsewhere, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(elsewhere, filepath.Join(dir, standalone.StoreFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := startOn(t, dir); err == nil || !strings.Contains(err.Error(), "hard link") {
		t.Fatalf("a store with a second name: %v", err)
	}
	_ = os.Remove(filepath.Join(dir, standalone.StoreFile))
	if err := os.Symlink(elsewhere, filepath.Join(dir, standalone.StoreFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := startOn(t, dir); err == nil || !strings.Contains(err.Error(), "not a plain file") {
		t.Fatalf("a store that is a symbolic link: %v", err)
	}
	if info, _ := os.Stat(elsewhere); info.Mode().Perm() != 0o644 {
		t.Fatal("the file a link points to was changed")
	}
}

// Run as root (the lab runs its tests so), a directory is given to another
// user: the program refuses it.
func TestADirectoryOfAnotherUserIsRefused(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("giving a directory to another user needs root")
	}
	for _, own := range []string{"directory", "store"} {
		dir := filepath.Join(t.TempDir(), "data")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		target := dir
		if own == "store" {
			target = filepath.Join(dir, standalone.StoreFile)
			if err := os.WriteFile(target, []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Lchown(target, 4242, 4242); err != nil {
			t.Fatal(err)
		}
		// A mode the program would change, so that a change shows.
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		before := describeAccess(t, dir)
		if _, err := startOn(t, dir); err == nil || !strings.Contains(err.Error(), "another user") {
			t.Fatalf("the %s of another user: %v", own, err)
		}
		// Refused before anything in it was changed.
		if after := describeAccess(t, dir); after != before {
			t.Fatalf("the %s of another user was changed:\n%s\n%s", own, before, after)
		}
	}
}

func TestCheckPrivateSeesAnybodyElse(t *testing.T) {
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkPrivate(file, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []os.FileMode{0o644, 0o640, 0o602, 0o700} {
		_ = os.Chmod(file, mode)
		if err := checkPrivate(file, 0o600); err == nil {
			t.Errorf("mode %v was taken as 0600", mode)
		}
	}
}

// checkOwnFileClosed checks one of the program's own files: mode 0600.
func checkOwnFileClosed(t *testing.T, path string) {
	t.Helper()
	if err := checkPrivate(path, 0o600); err != nil {
		t.Errorf("%s: %v", path, err)
	}
}

// The data directory is opened as itself: a symbolic link in its place is
// refused, never followed, even when what it leads to would pass every check.
func TestTheDataDirectoryIsNeverOpenedThroughALink(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	makeDirLink(t, link, target)
	if d, err := openDir(link); err == nil {
		d.close()
		t.Fatal("a symbolic link was opened as the data directory")
	}
	if _, err := secureDataDir(link); err == nil {
		t.Fatal("a symbolic link was taken as the data directory")
	}
	if err := writeOwnFile(link, setupCodeFile, []byte("x")); err == nil {
		t.Fatal("a file was written through a symbolic link")
	}
	if info, _ := os.Stat(target); info.Mode().Perm() != 0o755 {
		t.Fatalf("the directory a link leads to was changed: %v", info.Mode().Perm())
	}
	if _, err := os.Lstat(filepath.Join(target, setupCodeFile)); err == nil {
		t.Fatal("a file was made in the directory a link leads to")
	}
}
