//go:build windows

package app

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// fileAllAccess is FILE_ALL_ACCESS, full control of a file or directory
// ("File Security and Access Rights", Microsoft Learn): the standard rights and
// every right specific to files.
const fileAllAccess = windows.STANDARD_RIGHTS_ALL | 0x1FF

// currentUser is the account the program runs as.
func currentUser() (*windows.SID, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("the account the program runs as is unknown: %w", err)
	}
	return user.User.Sid, nil
}

// dataDirOwners are the accounts the data directory's access list names: the
// account the program runs as, and SYSTEM.
//
// SYSTEM is the operating system itself, which can read every file in any case;
// naming it keeps the system's own services (backup, the volume shadow copy)
// working on the directory. The Administrators group is not named: a process of
// an administrator that is not elevated carries that group only for denying,
// so naming it would open the directory to elevated processes alone, and those
// can take any file's ownership anyway.
func dataDirOwners() ([]*windows.SID, error) {
	user, err := currentUser()
	if err != nil {
		return nil, err
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return nil, err
	}
	return []*windows.SID{user, system}, nil
}

// createPrivateDir makes a directory that does not exist yet with its access
// list already in place ("CreateDirectoryW", lpSecurityAttributes, Microsoft
// Learn), so that there is no moment in which it takes over its parent's: the
// running account as its owner, and full control for it and SYSTEM only,
// protected from the parent's list and passed on to everything inside.
func createPrivateDir(path string) error {
	user, err := currentUser()
	if err != nil {
		return err
	}
	me := user.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + me + "D:P(A;OICI;FA;;;" + me + ")(A;OICI;FA;;;SY)")
	if err != nil {
		return err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return windows.CreateDirectory(name, sa)
}

// The flags of GetFinalPathNameByHandleW (fileapi.h): the normalized name, with
// a drive letter.
const (
	fileNameNormalized = 0x0
	volumeNameDOS      = 0x0
)

// realPath returns the final path of an existing file or directory: every
// junction and symbolic link in any part of it followed, short names written
// long, as the system itself resolves it ("GetFinalPathNameByHandleW",
// Microsoft Learn). A drive made with subst resolves to the folder behind it.
func realPath(path string) (string, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), fileNameNormalized|volumeNameDOS)
		if err != nil {
			return "", err
		}
		if int(n) < len(buf) {
			final := windows.UTF16ToString(buf[:n])
			switch {
			case strings.HasPrefix(final, `\\?\UNC\`):
				final = `\\` + final[len(`\\?\UNC\`):]
			case strings.HasPrefix(final, `\\?\`):
				final = final[len(`\\?\`):]
			}
			return filepath.Clean(final), nil
		}
		buf = make([]uint16, n)
	}
}

// checkNoLinks fails when any part of a path, from the volume down, is a
// reparse point: a junction, a symbolic link, a mount point, or a reparse point
// of another kind (a cloud-synchronised folder, for example).
func checkNoLinks(path string) error {
	vol := filepath.VolumeName(path)
	cur := vol + `\`
	for _, part := range strings.Split(strings.Trim(path[len(vol):], `\`), `\`) {
		if part == "" {
			continue
		}
		cur = filepath.Join(cur, part)
		name, err := windows.UTF16PtrFromString(cur)
		if err != nil {
			return err
		}
		attrs, err := windows.GetFileAttributes(name)
		if err != nil {
			return err
		}
		if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return fmt.Errorf("%s is a link or another reparse point", cur)
		}
	}
	return nil
}

// acceptedOwner reports whether a file's owner may stay its owner. The owner
// of a file may always change its access list, whatever the list says, so the
// owner must be the running account.
//
// The Administrators group is accepted as well. Windows records it as the owner
// of what an elevated administrator makes (the "Default owner for objects
// created by members of the Administrators group" policy), and the owner's
// rights then reach only processes that hold the group enabled, that is
// elevated processes of an administrator. Those can take the ownership of any
// file in any case (SeTakeOwnershipPrivilege, SeRestorePrivilege), so the
// group as owner gives nobody anything they do not have already.
func acceptedOwner(owner *windows.SID) (bool, error) {
	user, err := currentUser()
	if err != nil {
		return false, err
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return false, err
	}
	return owner != nil && (owner.Equals(user) || owner.Equals(admins)), nil
}

func ownerError(owner *windows.SID) error {
	return fmt.Errorf("it belongs to another account (%s), which could open it to others again", owner)
}

// checkOwner fails unless the directory belongs to the running account (see
// acceptedOwner).
func checkOwner(path string) error {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	ok, err := acceptedOwner(owner)
	if err != nil {
		return err
	}
	if !ok {
		return ownerError(owner)
	}
	return nil
}

// checkOwnFile fails unless a file is a plain file (not a directory, link or
// other reparse point, which is opened as itself, not followed), with no other
// name (a hard link would let the protection set here reach a file elsewhere,
// or another name of it be kept open to others), belonging to the running
// account.
func checkOwnFile(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return err
	}
	switch {
	case info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0:
		return errors.New("it is a link or another reparse point")
	case info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0:
		return errors.New("it is a directory")
	case info.NumberOfLinks != 1:
		return errors.New("it has other names (hard links)")
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	ok, err := acceptedOwner(owner)
	if err != nil {
		return err
	}
	if !ok {
		return ownerError(owner)
	}
	return nil
}

// protectDataDir closes the data directory to other accounts. A directory
// made under another one takes over that one's access list, and under C:\ that
// lets every account of the machine read and change the store. So the
// directory gets an access list of its own, protected from what its parent
// says: full control for the account the program runs as and for SYSTEM, and
// nothing for anybody else, passed on to every file and directory inside
// ("SetNamedSecurityInfo", "ACL inheritance", Microsoft Learn). It is then
// read back and checked; the program does not start when it does not hold.
func protectDataDir(dir string) error {
	owners, err := dataDirOwners()
	if err != nil {
		return err
	}
	entries := make([]windows.EXPLICIT_ACCESS, 0, len(owners))
	for _, sid := range owners {
		entries = append(entries, windows.EXPLICIT_ACCESS{
			AccessPermissions: fileAllAccess,
			AccessMode:        windows.SET_ACCESS,
			Inheritance:       windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
				TrusteeValue: windows.TrusteeValueFromSID(sid),
			},
		})
	}
	acl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		return err
	}
	err = windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
	if err != nil {
		return err
	}
	return checkPrivate(dir, owners, true)
}

// protectOwnFile brings one of the program's own files under the directory's
// protection: every entry of its own access list is removed (a store.json
// written with an entry for Everyone, say), so that it holds only what it takes
// over from the directory ("SetNamedSecurityInfo",
// UNPROTECTED_DACL_SECURITY_INFORMATION, Microsoft Learn). It is then read back
// and checked.
func protectOwnFile(path string) error {
	owners, err := dataDirOwners()
	if err != nil {
		return err
	}
	// An access list that is present and empty: nothing of the file's own.
	// (A missing list would let everybody in; checkPrivate refuses that.)
	empty, err := windows.SecurityDescriptorFromString("D:")
	if err != nil {
		return err
	}
	acl, _, err := empty.DACL()
	if err != nil || acl == nil {
		return fmt.Errorf("an empty access list cannot be made: %v", err)
	}
	err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.UNPROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
	if err != nil {
		return err
	}
	return checkPrivate(path, owners, false)
}

// checkPrivate reads a file's or directory's access list and fails unless
// every entry that allows anything names one of owners. With protected, the
// list must also be protected from the parent's.
func checkPrivate(path string, owners []*windows.SID, protected bool) error {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	control, _, err := sd.Control()
	if err != nil {
		return err
	}
	if protected && control&windows.SE_DACL_PROTECTED == 0 {
		return errors.New("its access list still follows its parent's")
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if dacl == nil {
		// No access list at all lets everybody in.
		return errors.New("it has no access list")
	}
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return err
		}
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		known := false
		for _, owner := range owners {
			known = known || sid.Equals(owner)
		}
		if !known {
			return fmt.Errorf("its access list lets %s in", sid)
		}
	}
	return nil
}

// userDataDir is the user's local application data directory. The roaming one
// (os.UserConfigDir) is copied to a server when a company network keeps
// roaming profiles; a store of passwords stays on this computer.
func userDataDir() (string, error) {
	return windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
}
