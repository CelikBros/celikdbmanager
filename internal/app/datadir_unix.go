//go:build unix

package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// createPrivateDir makes a directory that does not exist yet with the mode
// 0700 (the process's umask can only take bits away).
func createPrivateDir(path string) error {
	return os.Mkdir(path, 0o700)
}

// realPath returns the path with every symbolic link in it followed.
func realPath(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}

// checkNoLinks fails when any part of a path is a symbolic link.
func checkNoLinks(path string) error {
	cur := "/"
	for _, part := range strings.Split(strings.Trim(path, "/"), "/") {
		if part == "" {
			continue
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symbolic link", cur)
		}
	}
	return nil
}

// ownerOf returns the owner and the number of names of what a path names,
// itself, not what a link points to.
func ownerOf(path string) (os.FileInfo, *syscall.Stat_t, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, nil, errors.New("its owner cannot be read")
	}
	return info, st, nil
}

// checkOwner fails unless the directory belongs to the running user: the
// owner of a directory may always change its mode.
func checkOwner(path string) error {
	_, st, err := ownerOf(path)
	if err != nil {
		return err
	}
	if int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("it belongs to another user (uid %d), who could open it to others again", st.Uid)
	}
	return nil
}

// checkOwnFile fails unless a file is a plain file (not a directory or a
// symbolic link), with no other name (a hard link), belonging to the running
// user.
func checkOwnFile(path string) error {
	info, st, err := ownerOf(path)
	if err != nil {
		return err
	}
	switch {
	case !info.Mode().IsRegular():
		return errors.New("it is not a plain file")
	case uint64(st.Nlink) != 1:
		return errors.New("it has other names (hard links)")
	case int(st.Uid) != os.Geteuid():
		return fmt.Errorf("it belongs to another user (uid %d)", st.Uid)
	}
	return nil
}

// protectDataDir gives the data directory the mode 0700, only its owner may
// look into it, and checks it.
func protectDataDir(dir string) error {
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	return checkPrivate(dir, 0o700)
}

// protectOwnFile gives one of the program's own files the mode 0600 and checks
// it. (The store writes its file with that mode; a file changed outside the
// program is put back.)
func protectOwnFile(path string) error {
	if err := os.Chmod(path, 0o600); err != nil {
		return err
	}
	return checkPrivate(path, 0o600)
}

// checkPrivate reads a file's or directory's mode and owner back and fails
// unless the mode is exactly perm, with no special bit, and the owner the
// running user.
func checkPrivate(path string, perm os.FileMode) error {
	info, st, err := ownerOf(path)
	if err != nil {
		return err
	}
	if info.Mode()&(os.ModePerm|os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != perm {
		return fmt.Errorf("its mode is %v, not %v", info.Mode().Perm(), perm)
	}
	if int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("it belongs to another user (uid %d)", st.Uid)
	}
	return nil
}

// userDataDir is the user's configuration directory, the system's place for a
// program's own files ($XDG_CONFIG_HOME, ~/.config, ~/Library/Application
// Support).
func userDataDir() (string, error) {
	return os.UserConfigDir()
}
