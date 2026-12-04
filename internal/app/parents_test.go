//go:build windows || unix

package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A data directory two levels below what exists: the directories above it are
// made one at a time, each closed to other accounts like the data directory.
func TestMissingParentsAreMadeClosed(t *testing.T) {
	base := t.TempDir()
	a1 := filepath.Join(base, "a1")
	a2 := filepath.Join(a1, "a2")
	dir := filepath.Join(a2, "data")
	if _, err := startOn(t, dir); err != nil {
		t.Fatal(err)
	}
	for _, made := range []string{a1, a2} {
		checkMadeClosed(t, made)
	}
}

// A refusal after the directories were made removes every one of them, the
// deepest first; what existed before is left as it was.
func TestARefusalRemovesTheDirectoriesTheStartMade(t *testing.T) {
	base := t.TempDir()
	a1 := filepath.Join(base, "a1")
	dir := filepath.Join(a1, "a2", "data")
	afterStep = func(step string) {
		if step == "resolved" {
			refuseLater(t, dir)
		}
	}
	defer func() { afterStep = nil }()
	_, err := startOn(t, dir)
	afterStep = nil
	if err == nil {
		t.Fatal("the start was not refused; the test proves nothing")
	}
	if _, serr := os.Lstat(a1); serr == nil {
		t.Fatalf("a directory the refused start made is left behind (%v)", err)
	}
	if entries, _ := os.ReadDir(base); len(entries) != 0 {
		t.Fatalf("the refused start left %v in %s", entries, base)
	}
}

// Nothing is made under something that is not a directory.
func TestNothingIsMadeUnderAFile(t *testing.T) {
	base := t.TempDir()
	file := filepath.Join(base, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := startOn(t, filepath.Join(file, "a", "data"))
	if err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("a data directory under a file: %v", err)
	}
	if entries, _ := os.ReadDir(base); len(entries) != 1 {
		t.Fatalf("%s holds %v", base, entries)
	}
}
