//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package app

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// lockDataDir holds the data directory for this process with an exclusive
// lock on the lock file inside it (flock(2), LOCK_EX | LOCK_NB). A second
// program that tries is refused; the system lets the lock go when the process
// ends, however it ends. A symbolic link in the lock file's place is refused,
// not followed.
func lockDataDir(dir string) (closer, error) {
	f, err := os.OpenFile(filepath.Join(dir, lockFile), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errInUse(dir)
		}
		return nil, err
	}
	return f, nil
}
