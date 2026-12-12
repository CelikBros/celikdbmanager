package app

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// heldDir is the data directory on Windows, opened once, before it is first
// checked, and held for as long as the program runs.
//
// The handle is opened as the directory itself (FILE_FLAG_BACKUP_SEMANTICS),
// without following a reparse point in its place (FILE_FLAG_OPEN_REPARSE_POINT),
// and without FILE_SHARE_DELETE ("CreateFileW", Microsoft Learn). It asks for
// FILE_LIST_DIRECTORY among its rights: a handle with no right to the data
// (only READ_CONTROL, WRITE_DAC, FILE_READ_ATTRIBUTES) takes no part in
// sharing, and does not keep a rename out (tried on Windows 11 build 26300).
// While it is held:
//
//   - the directory cannot be renamed or removed, by any account, because that
//     needs an open for DELETE, which the share mode refuses (sharing
//     violation);
//   - no directory above it can be renamed or removed either: NTFS refuses to
//     rename a directory under which a file or directory is open (access
//     denied).
//
// Both were tried on this system with the directory, its parent and the one
// above that. So the path, once the handle's own final path has been found
// equal to it, names the held directory for as long as the program runs. The
// owner check, the reparse-point check and the change of the access list with
// its read-back are made on the handle itself.
//
// That holds only while the program runs. No rule is made on the directories
// above, as Unix makes one (see datadir_unix.go), so a data directory whose
// parent another account may change is accepted. While the program is
// stopped, such an account can move the data directory away and put it back
// later: the program then finds an older store again, or none, and setup opens
// again. It cannot read the directory (its access list lets in only the
// person and SYSTEM, see dataDirOwners), and a directory it makes in the data directory's place is its own,
// which the owner check refuses at the next start. This is a known limit.
//
// A directory put in the data directory's place before the handle is opened
// is the directory the program opens: if another account made it, it belongs
// to that account, and the owner check on the handle refuses it before
// anything in it is changed; if it is a junction or another reparse point, the
// handle is the reparse point itself and is refused; if a directory above it
// was replaced by a junction, the handle's final path is not the resolved path
// and it is refused.
type heldDir struct {
	h    windows.Handle
	path string
}

// heldAccess are the rights the handle is opened with. FILE_LIST_DIRECTORY
// makes the share mode count (see heldDir).
const heldAccess = windows.READ_CONTROL | windows.FILE_READ_ATTRIBUTES | windows.FILE_LIST_DIRECTORY

func openHeld(path string, access uint32) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return windows.InvalidHandle, err
	}
	return windows.CreateFile(name, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
}

// holdDir opens the resolved data directory, checks that the handle is the
// directory itself, at that path, and that it belongs to the running account
// (see acceptedOwner), before anything in it is looked at or changed.
func holdDir(dir string) (*heldDir, error) {
	h, err := openHeld(dir, heldAccess|windows.WRITE_DAC)
	var denied error
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		// Without the right to change its access list, it cannot be
		// closed; it is opened without that right only to say whose it
		// is.
		denied = err
		h, err = openHeld(dir, heldAccess)
	}
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return nil, fmt.Errorf("the data directory %s is open in another program in a way that lets it be moved or removed, "+
			"so it cannot be held; close that program, or give another directory", dir)
	}
	if err != nil {
		return nil, errUnreadable(dir, err)
	}
	d := &heldDir{h: h, path: dir}
	if err := d.check(); err != nil {
		d.Close()
		return nil, err
	}
	if err := d.checkOwner(); err != nil {
		d.Close()
		return nil, errOwner(dir, err)
	}
	if denied != nil {
		d.Close()
		return nil, errProtect(dir, denied)
	}
	return d, nil
}

// Close lets the directory go.
func (d *heldDir) Close() error {
	if d.h == windows.InvalidHandle {
		return nil
	}
	err := windows.CloseHandle(d.h)
	d.h = windows.InvalidHandle
	return err
}

// check fails unless the handle is a directory, not a reparse point, whose
// final path is the resolved path.
func (d *heldDir) check() error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(d.h, &info); err != nil {
		return errUnreadable(d.path, err)
	}
	switch {
	case info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0:
		return fmt.Errorf("the data directory %s is refused: it is a link or another reparse point", d.path)
	case info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0:
		return fmt.Errorf("the data directory %s is not a directory", d.path)
	}
	final, err := finalPath(d.h)
	if err != nil {
		return errUnreadable(d.path, err)
	}
	if !strings.EqualFold(final, d.path) {
		return fmt.Errorf("the data directory %s is refused: it was moved or replaced while the program started (it is now %s); start it again", d.path, final)
	}
	return nil
}

// checkOwner fails unless the held directory belongs to the running account
// (see acceptedOwner).
func (d *heldDir) checkOwner() error {
	sd, err := windows.GetSecurityInfo(d.h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	return checkOwnerOf(sd)
}

// protect closes the held directory to other accounts. A directory made under
// another one takes over that one's access list, and under C:\ that lets every
// account of the machine read and change the store. So the directory gets an
// access list of its own, protected from what its parent says (see
// privateDirACL), set on the handle ("SetSecurityInfo", Microsoft Learn). It is
// then read back through the handle and checked; the program does not start
// when it does not hold.
func (d *heldDir) protect() error {
	owners, err := dataDirOwners()
	if err != nil {
		return err
	}
	acl, err := privateDirACL(owners)
	if err != nil {
		return err
	}
	err = windows.SetSecurityInfo(d.h, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
	if err != nil {
		return err
	}
	sd, err := windows.GetSecurityInfo(d.h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	return checkPrivateSD(sd, owners, true)
}

// secureDataDir checks the resolved data directory and closes it to other
// accounts (see the comment at the top of datadir.go and heldDir), and returns
// the hold on it. The directory's access list, set here and passed on to
// everything made inside it, is what keeps other accounts out.
func secureDataDir(dir string) (io.Closer, error) {
	d, err := holdDir(dir)
	if err != nil {
		return nil, err
	}
	held := false
	defer func() {
		if !held {
			_ = d.Close()
		}
	}()
	// holdDir has checked the owner already.
	step("held")
	step("owner checked")
	if err := checkContents(dir); err != nil {
		return nil, err
	}
	step("contents checked")
	if err := d.protect(); err != nil {
		return nil, errProtect(dir, err)
	}
	step("protected")
	// What came in before the directory was closed is looked at as well.
	if err := checkContents(dir); err != nil {
		return nil, err
	}
	step("contents checked again")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, errUnreadable(dir, err)
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if err := protectOwnFile(path); err != nil {
			return nil, errProtectFile(path, err)
		}
	}
	held = true
	return d, nil
}

// checkMadeUnder has nothing to check on Windows: while the program runs, the
// held data directory keeps every directory above it from being renamed or
// removed (see heldDir).
func checkMadeUnder(string, string) error { return nil }

// checkContents refuses a directory that holds anything but the program's own
// files, and an own file that is not a plain file of the running account.
func checkContents(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return errUnreadable(dir, err)
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return checkEntries(dir, names, func(name string) error { return checkOwnFile(filepath.Join(dir, name)) })
}

// writeOwnFile writes one of the program's own files in the data directory
// anew: whatever had the name is removed first, and the file is made new
// (CREATE_NEW, never opened through a link or another file that had the name),
// then checked and brought under the directory's protection like the
// program's other files. The directory is held, so its path names it.
func writeOwnFile(dir, name string, data []byte) error {
	path := filepath.Join(dir, name)
	if err := removeOwnFile(dir, name); err != nil {
		return err
	}
	step("own file removed")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	if err := f.Close(); werr == nil {
		werr = err
	}
	if werr != nil {
		_ = os.Remove(path)
		return werr
	}
	if err := checkOwnFile(path); err != nil {
		return err
	}
	return protectOwnFile(path)
}

// removeOwnFile removes one of the program's own files from the data
// directory, if it is there.
func removeOwnFile(dir, name string) error {
	err := os.Remove(filepath.Join(dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
