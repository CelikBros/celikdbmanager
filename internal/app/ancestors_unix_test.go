//go:build unix

package app

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The directories above the data directory must be closed to other users: a
// group- or other-writable one without the sticky bit is refused, and so is
// one that belongs to neither root nor the running user. The message names the
// directory and says why. Nothing is left behind by the refusal.
func TestADataDirectoryUnderAnOpenParentIsRefused(t *testing.T) {
	checkAncestorRules(t, t.TempDir(), os.Geteuid() == 0)
}

// checkAncestorRules runs the ancestor cases inside base, a directory of the
// running user's own that only it may change. With chown, a parent is also
// given to another user (that needs root).
func checkAncestorRules(t *testing.T, base string, chown bool) {
	t.Helper()
	for _, c := range []struct {
		mode os.FileMode
		why  string
	}{
		{0o775, "can be changed by its group and has no sticky bit"},
		{0o757, "can be changed by every user and has no sticky bit"},
		{0o777, "can be changed by its group and by every user and has no sticky bit"},
		{0o770, "can be changed by its group and has no sticky bit"},
	} {
		parent := filepath.Join(base, "open-"+c.mode.String()[1:])
		if err := os.Mkdir(parent, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(parent, c.mode); err != nil {
			t.Fatal(err)
		}
		// The open directory is two levels up: every ancestor counts.
		data := filepath.Join(parent, "mine", "data")
		if err := os.MkdirAll(filepath.Dir(data), 0o700); err != nil {
			t.Fatal(err)
		}
		_, err := startOn(t, data)
		if err == nil || !strings.Contains(err.Error(), parent+" above it "+c.why) {
			t.Fatalf("a parent of mode %v: %v", c.mode, err)
		}
		if _, err := os.Lstat(data); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("a refused start left %s behind", data)
		}
	}
	// The sticky bit is the exception: others may not rename or remove what is
	// not theirs there.
	sticky := filepath.Join(base, "sticky")
	if err := os.Mkdir(sticky, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sticky, 0o777|os.ModeSticky); err != nil {
		t.Fatal(err)
	}
	if _, err := startOn(t, filepath.Join(sticky, "data")); err != nil {
		t.Fatalf("under a sticky directory: %v", err)
	}
	if !chown {
		return
	}
	foreign := filepath.Join(base, "foreign")
	if err := os.MkdirAll(filepath.Join(foreign, "mine"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(foreign, 4242, 4242); err != nil {
		t.Fatal(err)
	}
	_, err := startOn(t, filepath.Join(foreign, "mine", "data"))
	if err == nil || !strings.Contains(err.Error(), foreign+" above it belongs to another user (uid 4242)") {
		t.Fatalf("a parent of another user: %v", err)
	}
	// A sticky directory of another user is refused for its owner all the
	// same: its owner may rename anything in it.
	if err := os.Chmod(foreign, 0o777|os.ModeSticky); err != nil {
		t.Fatal(err)
	}
	if _, err := startOn(t, filepath.Join(foreign, "mine", "data")); err == nil {
		t.Fatal("a sticky parent of another user was taken")
	}
}

func TestAncestorsAreListedFromTheRootDown(t *testing.T) {
	got := strings.Join(ancestors("/a/b/c"), " ")
	if got != "/ /a /a/b" {
		t.Fatalf("ancestors of /a/b/c: %s", got)
	}
	if got := strings.Join(ancestors("/a"), " "); got != "/" {
		t.Fatalf("ancestors of /a: %s", got)
	}
}
