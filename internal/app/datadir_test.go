//go:build windows || unix

package app

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
	"github.com/CelikBros/celikdbmanager/internal/core/transfer"
)

var cheapKDF = standalone.KDF{Time: 1, MemoryKiB: 64, Threads: 1}

// startOn starts the program on a data directory and stops it when the test
// ends.
func startOn(t *testing.T, dir string) (*App, error) {
	t.Helper()
	a, err := newApp(t, Config{Listen: "127.0.0.1:0", Data: dir, RequestLog: io.Discard, KDF: &cheapKDF})
	if err == nil {
		serve(t, a)
	}
	return a, err
}

// sameFile reports whether two paths name the same directory.
func sameFile(t *testing.T, a, b string) bool {
	t.Helper()
	ia, err1 := os.Stat(a)
	ib, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(ia, ib)
}

func TestARootIsRefused(t *testing.T) {
	root := filepath.VolumeName(t.TempDir()) + string(filepath.Separator)
	if _, err := startOn(t, root); err == nil || !strings.Contains(err.Error(), "root") {
		t.Fatalf("the root %s: %v", root, err)
	}
	if _, err := os.Stat(filepath.Join(root, lockFile)); err == nil {
		t.Fatalf("a lock file was made in %s", root)
	}
}

// The second root check, made once the path is resolved: a link that resolves
// to the root of a drive (a junction to it, on Windows) or of the file system
// (a symbolic link to /, on Unix) passes the first check, made on the path as
// given, and is refused by the second as the root it is. Nothing is made there.
func TestALinkToARootIsRefused(t *testing.T) {
	root := filepath.VolumeName(t.TempDir()) + string(filepath.Separator)
	link := filepath.Join(t.TempDir(), "L")
	makeDirLink(t, link, root)
	if isRoot(link) {
		t.Fatal("the link is a root itself; the test proves nothing")
	}
	_, err := startOn(t, link)
	if err == nil || !strings.Contains(err.Error(), "the root of a drive or file system") || !strings.Contains(err.Error(), root+",") {
		t.Fatalf("a link to the root %s: %v", root, err)
	}
	if _, err := os.Lstat(filepath.Join(root, lockFile)); err == nil {
		t.Fatalf("a lock file was made in %s", root)
	}
}

// The reviewer started the program on a project tree, and every file below it
// lost other accounts' access. A directory that holds anything but the
// program's own files is refused before anything in it is changed.
func TestADirectoryOfOtherFilesIsRefusedUntouched(t *testing.T) {
	for name, fill := range map[string]func(dir string) error{
		"a file":         func(dir string) error { return os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644) },
		"a directory":    func(dir string) error { return os.Mkdir(filepath.Join(dir, "src"), 0o755) },
		"a hidden file":  func(dir string) error { return os.WriteFile(filepath.Join(dir, ".git"), []byte("x"), 0o644) },
		"a near miss":    func(dir string) error { return os.WriteFile(filepath.Join(dir, "store.json.bak"), []byte("x"), 0o644) },
		"a store folder": func(dir string) error { return os.Mkdir(filepath.Join(dir, standalone.StoreFile), 0o755) },
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "proj")
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := fill(dir); err != nil {
				t.Fatal(err)
			}
			before := describeAccess(t, dir)
			_, err := startOn(t, dir)
			if err == nil {
				t.Fatal("a directory of other files was taken")
			}
			if name != "a store folder" && !strings.Contains(err.Error(), "must be empty") {
				t.Fatalf("the message does not say what is needed: %v", err)
			}
			if after := describeAccess(t, dir); after != before {
				t.Fatalf("a refused directory was changed:\n%s\n%s", before, after)
			}
			if _, err := os.Stat(filepath.Join(dir, lockFile)); err == nil {
				t.Fatal("a lock file was made in a refused directory")
			}
		})
	}
}

func TestAnEmptyOrOwnDirectoryIsTaken(t *testing.T) {
	// An existing empty directory.
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := startOn(t, empty); err != nil {
		t.Fatalf("an empty directory: %v", err)
	}
	// One that does not exist, several levels down.
	if _, err := startOn(t, filepath.Join(t.TempDir(), "a", "b", "data")); err != nil {
		t.Fatalf("a directory that does not exist: %v", err)
	}
	// One that holds the program's own files, a temporary file a stopped
	// program left among them: the leftover is removed.
	own := filepath.Join(t.TempDir(), "own")
	first, err := newApp(t, Config{Listen: "127.0.0.1:0", Data: own, RequestLog: io.Discard, KDF: &cheapKDF})
	if err != nil {
		t.Fatal(err)
	}
	store, err := standalone.OpenStore(first.DataDir(), cheapKDF)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetUp("a long enough password"); err != nil {
		t.Fatal(err)
	}
	stopNow(t, first)
	stale := filepath.Join(own, ".store-123.tmp")
	if err := os.WriteFile(stale, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A command's private file (a password file) that a tool killed while
	// its client program ran left behind.
	private := filepath.Join(own, transfer.FileName(transfer.EndingPrivate))
	if err := os.WriteFile(private, []byte("stand-in secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := startOn(t, own)
	if err != nil {
		t.Fatalf("the program's own directory: %v", err)
	}
	if a.SetupCode() != "" {
		t.Fatal("the store was not the one kept there")
	}
	if _, err := os.Stat(stale); err == nil {
		t.Fatal("the leftover temporary file was kept")
	}
	if _, err := os.Stat(private); err == nil {
		t.Fatal("the leftover private file of a command was kept")
	}
}

// stopNow stops a program started with newApp but not served yet.
func stopNow(t *testing.T, a *App) {
	t.Helper()
	if v, ok := programs.Load(a); ok {
		p := v.(*program)
		p.mu.Lock()
		done := p.stopped
		p.stopped = true
		p.mu.Unlock()
		if done {
			return
		}
	}
	closeUnserved(a)
}

// A data directory reached through a link: the link is resolved once, and the
// directory it leads to is the one protected, checked, locked and written.
func TestADataDirectoryThroughALinkIsResolved(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	makeDirLink(t, link, target)

	a, err := startOn(t, link)
	if err != nil {
		t.Fatal(err)
	}
	if !sameFile(t, a.DataDir(), target) || filepath.Base(a.DataDir()) != "target" {
		t.Fatalf("the data directory in use is %s, not the link's target %s", a.DataDir(), target)
	}
	if _, err := os.Lstat(filepath.Join(target, lockFile)); err != nil {
		t.Fatalf("the target is not the one locked: %v", err)
	}
	if err := checkNoLinks(a.DataDir()); err != nil {
		t.Fatalf("the path in use holds a link: %v", err)
	}
	// checkNoLinks itself sees a link, as the last part and as a parent: it
	// refuses what resolving could not take away.
	for _, path := range []string{link, filepath.Join(link, lockFile)} {
		if err := checkNoLinks(path); err == nil {
			t.Fatalf("checkNoLinks took %s", path)
		}
	}
	checkClosed(t, target)

	// A link in a parent: the directory is made inside the target.
	b, err := startOn(t, filepath.Join(link, "sub"))
	if err != nil {
		t.Fatal(err)
	}
	if !sameFile(t, b.DataDir(), filepath.Join(target, "sub")) || checkNoLinks(b.DataDir()) != nil {
		t.Fatalf("the data directory in use is %s", b.DataDir())
	}
	checkClosed(t, filepath.Join(target, "sub"))
}
