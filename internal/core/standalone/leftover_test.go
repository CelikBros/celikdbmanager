package standalone

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Opening the store removes the temporary files a write left behind: regular
// files of exactly the write's names. Anything else, also what only looks
// like one, is left as it is: other names, a folder, a link (and what it
// points to).
func TestOpeningTheStoreRemovesOnlyItsOwnLeftovers(t *testing.T) {
	s, dir := newStore(t)
	if _, err := s.SetUp(adminPassword); err != nil {
		t.Fatal(err)
	}
	removed := []string{".store-0.tmp", ".store-123.tmp", ".store-4294967295.tmp", ".store-0000000001.tmp"}
	kept := []string{".store-.tmp", ".store-12a.tmp", ".store-12345678901.tmp", ".store-1.tmp.bak", "x.store-1.tmp",
		".store-1.TMP", ".Store-1.tmp", ".store--1.tmp", ".store-1 .tmp", "store-1.tmp", StoreFile}
	for _, name := range append(append([]string(nil), removed...), kept[:len(kept)-1]...) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A folder of the write's name, with a file in it.
	if err := os.MkdirAll(filepath.Join(dir, ".store-7.tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".store-7.tmp", "inside"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	kept = append(kept, ".store-7.tmp", filepath.Join(".store-7.tmp", "inside"))
	// A link of the write's name, to a file outside the folder.
	outside := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, ".store-8.tmp")); err == nil {
		kept = append(kept, ".store-8.tmp")
	} else if runtime.GOOS == "windows" {
		// Without the right to make a link, a junction to a folder.
		target := filepath.Dir(outside)
		out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(dir, ".store-8.tmp"), target).CombinedOutput()
		if err != nil {
			t.Fatalf("no junction made: %v %s", err, out)
		}
		kept = append(kept, ".store-8.tmp")
	} else {
		t.Fatalf("no link made: %v", err)
	}

	if _, err := OpenStore(dir, cheap); err != nil {
		t.Fatal(err)
	}
	for _, name := range removed {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s was kept: %v", name, err)
		}
	}
	for _, name := range kept {
		if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s was removed: %v", name, err)
		}
	}
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("the link's target was removed: %v", err)
	}
	// The names the write makes are the ones removed.
	f, err := os.CreateTemp(dir, tempPattern)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if !isLeftover(filepath.Base(f.Name())) || !strings.HasPrefix(filepath.Base(f.Name()), ".store-") {
		t.Fatalf("the write's own name %s is not one", f.Name())
	}
	// A folder that cannot be read is not an error of the open.
	if _, err := OpenStore(filepath.Join(dir, "missing"), cheap); err != nil {
		t.Fatalf("a folder that does not exist: %v", err)
	}
}
