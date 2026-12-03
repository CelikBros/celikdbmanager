//go:build windows

package app

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// fileAllAccess is FILE_ALL_ACCESS, full control of a file or directory
// ("File Security and Access Rights", Microsoft Learn): the standard rights and
// every right specific to files.
const fileAllAccess = windows.STANDARD_RIGHTS_ALL | 0x1FF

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
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("the account the program runs as is unknown: %w", err)
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return nil, err
	}
	return []*windows.SID{user.User.Sid, system}, nil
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
