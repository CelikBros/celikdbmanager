//go:build windows

package app

import (
	"errors"
	"path/filepath"
	"syscall"
)

// errSharingViolation is ERROR_SHARING_VIOLATION: another handle holds the
// file without sharing it.
const errSharingViolation syscall.Errno = 32

// lockDataDir holds the data directory for this process: it opens the lock
// file inside it without sharing it with any other opener ("CreateFile",
// dwShareMode 0, Microsoft Learn). A second program that tries is refused; the
// system closes the handle when the process ends, however it ends.
func lockDataDir(dir string) (closer, error) {
	path := filepath.Join(dir, lockFile)
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil,
		syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if errors.Is(err, errSharingViolation) {
		return nil, errInUse(dir)
	}
	if err != nil {
		return nil, err
	}
	return handle(h), nil
}

type handle syscall.Handle

func (h handle) Close() error { return syscall.CloseHandle(syscall.Handle(h)) }
