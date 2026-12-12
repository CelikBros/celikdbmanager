//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package app

import (
	"os"
	"path/filepath"
	"testing"
)

// The lock file is opened without following a link in its place (O_NOFOLLOW):
// a link to another file is refused, and that file is neither held nor
// changed; a link that leads nowhere is refused, and nothing is made where it
// leads. The start's own check of the directory's contents refuses such a link
// before this point too; this holds the lock's own rule, called directly.
func TestTheLockFileIsNeverOpenedThroughALink(t *testing.T) {
	for _, c := range []struct {
		name   string
		exists bool
	}{{"a link to a file", true}, {"a link that leads nowhere", false}} {
		t.Run(c.name, func(t *testing.T) {
			dir, elsewhere := t.TempDir(), t.TempDir()
			target := filepath.Join(elsewhere, "target")
			if c.exists {
				if err := os.WriteFile(target, []byte("another program's file"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(target, filepath.Join(dir, lockFile)); err != nil {
				t.Fatal(err)
			}
			lock, err := lockDataDir(dir)
			if err == nil {
				_ = lock.Close()
				t.Fatal("the lock was taken through a link")
			}
			data, rerr := os.ReadFile(target)
			switch {
			case c.exists && (rerr != nil || string(data) != "another program's file"):
				t.Fatalf("the linked file: %q %v", data, rerr)
			case !c.exists && rerr == nil:
				t.Fatal("a file was made where the link leads")
			}
		})
	}
}
