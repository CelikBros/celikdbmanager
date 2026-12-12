//go:build unix

package main

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// checkKeyFile accepts a regular file that is not a link, has one name, is
// owned by the running account and grants nothing to its group or others.
func checkKeyFile(path string) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return errors.New("it is not a regular file (a link is not followed)")
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("its owner cannot be read")
	}
	if int(sys.Uid) != os.Geteuid() {
		return fmt.Errorf("it belongs to user %d, not to the running account %d", sys.Uid, os.Geteuid())
	}
	if sys.Nlink != 1 {
		return fmt.Errorf("it has %d names; another name could be readable elsewhere", sys.Nlink)
	}
	if perm := st.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("its mode %04o lets other accounts in; it must be 0600 or 0400", perm)
	}
	if st.Size() > maxKeyFile {
		return errors.New("it is larger than 16 KiB")
	}
	return nil
}

// createPrivate makes a new file readable and writable by its owner only.
func createPrivate(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0o600); err != nil { // whatever the umask
		f.Close()
		os.Remove(path)
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(path)
		return err
	}
	return f.Close()
}

// createPrivateDir makes a new folder only its owner may enter.
func createPrivateDir(path string) error {
	if err := os.Mkdir(path, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(path, 0o700); err != nil { // whatever the umask
		os.Remove(path)
		return err
	}
	return nil
}

// checkPrivateDir accepts a folder that is not a link, is owned by the
// running account and grants nothing to its group or others.
func checkPrivateDir(path string) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeType != os.ModeDir {
		return errors.New("it is not a folder (a link is not followed)")
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("its owner cannot be read")
	}
	if int(sys.Uid) != os.Geteuid() {
		return fmt.Errorf("it belongs to user %d, not to the running account %d", sys.Uid, os.Geteuid())
	}
	if perm := st.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("its mode %04o lets other accounts in; it must be 0700", perm)
	}
	return nil
}
