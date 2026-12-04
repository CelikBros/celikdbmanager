//go:build unix

package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// refuseLater makes the start refuse the data directory dir after it was made
// and resolved: the directory above it becomes writable by everybody, without
// the sticky bit, which the rule for the directories above refuses.
func refuseLater(t *testing.T, dir string) {
	t.Helper()
	if err := os.Chmod(filepath.Dir(dir), 0o777); err != nil {
		t.Fatal(err)
	}
}

// checkMadeClosed checks a directory the program made above its data
// directory: the mode 0700, and this user its owner.
func checkMadeClosed(t *testing.T, dir string) {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Lstat(dir, &st); err != nil {
		t.Fatal(err)
	}
	if st.Mode&0o7777 != 0o700 || int(st.Uid) != os.Geteuid() {
		t.Errorf("%s: mode %#o, owner %d", dir, st.Mode&0o7777, st.Uid)
	}
}

// The deepest directory that exists is checked before anything is made: one
// that every user may change (no sticky bit) is refused, and nothing is made
// under it.
func TestNothingIsMadeUnderADirectoryOthersCanChange(t *testing.T) {
	base := t.TempDir()
	open := filepath.Join(base, "open")
	if err := os.Mkdir(open, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o777); err != nil {
		t.Fatal(err)
	}
	// Whether anything was made at any moment, not only after the refusal
	// cleaned up.
	var made bool
	afterStep = func(string) {
		if _, err := os.Lstat(filepath.Join(open, "a")); err == nil {
			made = true
		}
	}
	defer func() { afterStep = nil }()
	_, err := startOn(t, filepath.Join(open, "a", "b", "data"))
	afterStep = nil
	if err == nil || !strings.Contains(err.Error(), "can be changed by") {
		t.Fatalf("a data directory to be made under a directory open to all: %v", err)
	}
	if made {
		t.Fatal("directories were made under a directory the program refuses")
	}
	if entries, _ := os.ReadDir(open); len(entries) != 0 {
		t.Fatalf("%s holds %v after the refusal", open, entries)
	}
}
