//go:build windows || unix

package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// What comes into the data directory after its contents were first checked,
// and before it was closed (as another account could put it there then), is
// refused by the second look at its contents.
func TestWhatCameInBeforeTheDirectoryWasClosedIsRefused(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	afterStep = func(step string) {
		if step == "contents checked" {
			if err := os.WriteFile(filepath.Join(dir, "planted.txt"), []byte("x"), 0o600); err != nil {
				t.Error(err)
			}
		}
	}
	defer func() { afterStep = nil }()
	_, err := startOn(t, dir)
	afterStep = nil
	if err == nil || !strings.Contains(err.Error(), "must be empty") {
		t.Fatalf("a file that came in before the directory was closed: %v", err)
	}
}

// One of the program's own files is written new: an old file of that name is
// replaced, and a link put at the name after the old file was removed (a hard
// link or a symbolic link to a file elsewhere) is never written through.
func TestAnOwnFileIsNeverWrittenThroughALink(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if err := createPrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, setupCodeFile)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	plant := map[string]func() error{
		"a hard link":     func() error { return os.Link(outside, path) },
		"a symbolic link": func() error { return os.Symlink(outside, path) },
	}
	for name, plant := range plant {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(outside, []byte("outside\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			before, _ := os.Stat(outside)
			var planted error
			afterStep = func(step string) {
				if step == "own file removed" {
					planted = plant()
				}
			}
			defer func() { afterStep = nil }()
			err := writeOwnFile(dir, setupCodeFile, []byte("secret\n"))
			afterStep = nil
			if planted != nil {
				t.Skipf("%s cannot be made here: %v", name, planted)
			}
			if err == nil {
				t.Fatalf("the file was written over %s", name)
			}
			data, _ := os.ReadFile(outside)
			after, _ := os.Stat(outside)
			if string(data) != "outside\n" || after.Mode() != before.Mode() {
				t.Fatalf("the file elsewhere was written through %s: %q %v", name, data, after.Mode())
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		})
	}
	// An old file of the name, open to others, is replaced by a new one of
	// the program's own.
	if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeOwnFile(dir, setupCodeFile, []byte("new\n")); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "new\n" {
		t.Fatalf("the file holds %q", data)
	}
	checkOwnFileClosed(t, path)
}
