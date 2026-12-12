//go:build unix

package app

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// On Unix the data directory is protected by its mode (0700) and by the
// directories above it.
//
// A directory's mode keeps others from looking into it, not from renaming it:
// whoever may write to its parent may move it away and put something else
// under its name, and so on up to the root. The reviewer did both: in a parent
// that others could write to, a swap between the program's check and its
// chmod made the program change the mode of a directory that was not its own,
// and renaming the parent after start sent later saves elsewhere. So:
//
//   - Every directory above the data directory's resolved path, up to the
//     root, must belong to root or to the running user, and may be writable by
//     its group or by others only with the sticky bit (as /tmp is), which
//     keeps others from renaming or removing what is not theirs (chmod(2),
//     S_ISVTX; unlink(2) and rename(2), EPERM). Such a chain cannot be changed
//     by another account, so the path, once checked, names the same directory
//     for as long as the program runs. checkAncestors checks from the root
//     down, so that each directory is checked only after the one holding it
//     has been found closed.
//   - The directory itself is opened once, with O_DIRECTORY|O_NOFOLLOW
//     (open(2)), and its owner check, its mode change (fchmod(2)) and the
//     listing of its contents are made through that handle; the program's own
//     files inside it are checked and changed through the same handle with
//     fstatat(2) and openat(2), never following a link.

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

// ancestors returns the directories above a clean absolute path, from the root
// down, the path itself left out.
func ancestors(path string) []string {
	out := []string{"/"}
	cur := "/"
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for _, part := range parts[:len(parts)-1] {
		cur = filepath.Join(cur, part)
		out = append(out, cur)
	}
	return out
}

// checkAncestors refuses a data directory with a directory above it that
// another account could change (see the comment at the top of this file).
func checkAncestors(dir string) error {
	return checkAbove(dir, ancestors(dir))
}

// checkMadeUnder applies the same rule before a data directory that does not
// exist yet is made: to the deepest directory above it that exists (resolved,
// as top), which is to hold it, and to every directory above that one.
// Nothing is made under a directory the program would then refuse.
func checkMadeUnder(dir, top string) error {
	return checkAbove(dir, append(ancestors(top), top))
}

// checkAbove applies the rule for the directories above the data directory dir
// to dirs, from the root down.
func checkAbove(dir string, dirs []string) error {
	euid := os.Geteuid()
	for _, anc := range dirs {
		var st unix.Stat_t
		if err := unix.Lstat(anc, &st); err != nil {
			return fmt.Errorf("the data directory %s is refused: the directory %s above it cannot be read: %w", dir, anc, err)
		}
		if st.Mode&unix.S_IFMT != unix.S_IFDIR {
			return fmt.Errorf("the data directory %s is refused: %s above it is not a directory", dir, anc)
		}
		if st.Uid != 0 && int(st.Uid) != euid {
			return fmt.Errorf("the data directory %s is refused: the directory %s above it belongs to another user (uid %d), "+
				"who could move the data directory or put another in its place; give a directory whose every parent belongs to you or to root",
				dir, anc, st.Uid)
		}
		if st.Mode&unix.S_ISVTX == 0 && st.Mode&0o022 != 0 {
			who := "its group"
			switch {
			case st.Mode&0o022 == 0o022:
				who = "its group and by every user"
			case st.Mode&0o002 != 0:
				who = "every user"
			}
			return fmt.Errorf("the data directory %s is refused: the directory %s above it can be changed by %s and has no sticky bit, "+
				"so another user could move the data directory or put another in its place; give a directory whose every parent only you or root can change",
				dir, anc, who)
		}
	}
	return nil
}

// dirHandle is the data directory, opened once.
type dirHandle struct {
	fd   int
	path string
}

// openDir opens a directory as itself: a symbolic link in its place is
// refused, not followed.
func openDir(path string) (*dirHandle, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return &dirHandle{fd: fd, path: path}, nil
}

func (d *dirHandle) close() { _ = unix.Close(d.fd) }

// names lists the directory through the handle.
func (d *dirHandle) names() ([]string, error) {
	fd, err := unix.Openat(d.fd, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), d.path)
	defer f.Close()
	return f.Readdirnames(-1)
}

// checkContents refuses a directory that holds anything but the program's own
// files, and an own file that is not a plain file of the running user.
func (d *dirHandle) checkContents() error {
	names, err := d.names()
	if err != nil {
		return errUnreadable(d.path, err)
	}
	return checkEntries(d.path, names, d.checkFile)
}

// checkFile fails unless a name in the directory is a plain file (not a
// directory or a symbolic link, which is looked at as itself), with no other
// name (a hard link), belonging to the running user.
func (d *dirHandle) checkFile(name string) error {
	var st unix.Stat_t
	if err := unix.Fstatat(d.fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	return checkFileStat(&st)
}

func checkFileStat(st *unix.Stat_t) error {
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFREG:
		return errors.New("it is not a plain file")
	case uint64(st.Nlink) != 1:
		return errors.New("it has other names (hard links)")
	case int(st.Uid) != os.Geteuid():
		return fmt.Errorf("it belongs to another user (uid %d)", st.Uid)
	}
	return nil
}

// checkModeStat fails unless a mode is exactly perm, with no special bit, and
// the owner the running user.
func checkModeStat(st *unix.Stat_t, perm uint32) error {
	if got := uint32(st.Mode) & (0o777 | unix.S_ISUID | unix.S_ISGID | unix.S_ISVTX); got != perm {
		return fmt.Errorf("its mode is %#o, not %#o", got, perm)
	}
	if int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("it belongs to another user (uid %d)", st.Uid)
	}
	return nil
}

// protectFile gives one of the program's own files the mode 0600 and checks
// it, through a handle opened without following a link. (The store writes its
// file with that mode; a file changed outside the program is put back.)
func (d *dirHandle) protectFile(name string) error {
	if err := d.checkFile(name); err != nil {
		return err
	}
	fd, err := unix.Openat(d.fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	return protectOpened(fd)
}

// protectOpened checks an opened file of the program's own, gives it the mode
// 0600 and reads it back.
func protectOpened(fd int) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if err := checkFileStat(&st); err != nil {
		return err
	}
	if err := unix.Fchmod(fd, 0o600); err != nil {
		return err
	}
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	return checkModeStat(&st, 0o600)
}

// secureDataDir checks the resolved data directory and closes it to other
// users (see the comment at the top of this file and of datadir.go). Nothing
// needs holding afterwards: the directories above it, which another account
// cannot change, keep its path naming it.
func secureDataDir(dir string) (io.Closer, error) {
	if err := secureDir(dir); err != nil {
		return nil, err
	}
	return io.NopCloser(nil), nil
}

func secureDir(dir string) error {
	if err := checkAncestors(dir); err != nil {
		return err
	}
	d, err := openDir(dir)
	if err != nil {
		return fmt.Errorf("the data directory %s cannot be opened: %w", dir, err)
	}
	defer d.close()
	step("held")
	var st unix.Stat_t
	if err := unix.Fstat(d.fd, &st); err != nil {
		return errUnreadable(dir, err)
	}
	if int(st.Uid) != os.Geteuid() {
		return errOwner(dir, fmt.Errorf("it belongs to another user (uid %d), who could open it to others again", st.Uid))
	}
	step("owner checked")
	if err := d.checkContents(); err != nil {
		return err
	}
	step("contents checked")
	if err := unix.Fchmod(d.fd, 0o700); err != nil {
		return errProtect(dir, err)
	}
	if err := unix.Fstat(d.fd, &st); err != nil {
		return errProtect(dir, err)
	}
	if err := checkModeStat(&st, 0o700); err != nil {
		return errProtect(dir, err)
	}
	step("protected")
	// What came in before the directory was closed is looked at as well.
	if err := d.checkContents(); err != nil {
		return err
	}
	step("contents checked again")
	names, err := d.names()
	if err != nil {
		return errUnreadable(dir, err)
	}
	for _, name := range names {
		if err := d.protectFile(name); err != nil {
			return errProtectFile(filepath.Join(dir, name), err)
		}
	}
	return nil
}

// writeOwnFile writes one of the program's own files in the data directory
// anew, through a handle of the directory: whatever had the name is removed
// first, and the file is made new with the mode 0600 (O_CREAT|O_EXCL, which
// never follows a link), then checked like the program's other files.
func writeOwnFile(dir, name string, data []byte) error {
	d, err := openDir(dir)
	if err != nil {
		return err
	}
	defer d.close()
	if err := unix.Unlinkat(d.fd, name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	step("own file removed")
	fd, err := unix.Openat(d.fd, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), filepath.Join(dir, name))
	_, werr := f.Write(data)
	if werr == nil {
		werr = protectOpened(int(f.Fd()))
	}
	if err := f.Close(); werr == nil {
		werr = err
	}
	if werr != nil {
		_ = unix.Unlinkat(d.fd, name, 0)
	}
	return werr
}

// removeOwnFile removes one of the program's own files from the data
// directory, if it is there, through a handle of the directory.
func removeOwnFile(dir, name string) error {
	d, err := openDir(dir)
	if err != nil {
		return err
	}
	defer d.close()
	if err := unix.Unlinkat(d.fd, name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return err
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
