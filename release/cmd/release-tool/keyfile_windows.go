//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// keyFileAccounts are the accounts a key file's access list may name: the
// running account and SYSTEM (the system itself, which reads every file in
// any case). The Administrators group is not accepted, as for the program's
// data directory: an elevated process can take any file's ownership anyway.
func keyFileAccounts() (user *windows.SID, accounts []*windows.SID, err error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, nil, err
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return nil, nil, err
	}
	return tu.User.Sid, []*windows.SID{tu.User.Sid, system}, nil
}

// checkKeyFile accepts a regular file that is not a link or another reparse
// point, is owned by the running account, and whose access list lets in the
// running account and SYSTEM only.
func checkKeyFile(path string) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return errors.New("it is not a regular file (a link is not followed)")
	}
	if st.Size() > maxKeyFile {
		return errors.New("it is larger than 16 KiB")
	}
	return onlyAccountAndSystem(path)
}

// onlyAccountAndSystem accepts a file or folder owned by the running account
// whose access list lets in the running account and SYSTEM only.
func onlyAccountAndSystem(path string) error {
	user, accounts, err := keyFileAccounts()
	if err != nil {
		return err
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	if !owner.Equals(user) {
		return fmt.Errorf("it belongs to %s, not to the running account", owner)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if dacl == nil {
		return errors.New("it has no access list, which lets everybody in")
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
		for _, a := range accounts {
			known = known || sid.Equals(a)
		}
		if !known {
			return fmt.Errorf("its access list lets %s in; only the running account and SYSTEM may be named", sid)
		}
	}
	return nil
}

// createPrivateDir makes a new folder whose access list, from its first
// moment, names the running account and SYSTEM only, protected from its
// parent's, and is inherited by everything made in it.
func createPrivateDir(path string) error {
	user, _, err := keyFileAccounts()
	if err != nil {
		return err
	}
	me := user.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + me + "D:P(A;OICI;FA;;;" + me + ")(A;OICI;FA;;;SY)")
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	sa := &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	return windows.CreateDirectory(name, sa)
}

// checkPrivateDir accepts a folder that is not a link or another reparse
// point, owned by the running account, whose access list lets in the running
// account and SYSTEM only.
func checkPrivateDir(path string) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode()&os.ModeType != os.ModeDir {
		return errors.New("it is not a folder (a link is not followed)")
	}
	return onlyAccountAndSystem(path)
}

// createPrivate makes a new file whose access list, from its first moment,
// names the running account and SYSTEM only, protected from its folder's.
func createPrivate(path string, data []byte) error {
	user, _, err := keyFileAccounts()
	if err != nil {
		return err
	}
	me := user.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + me + "D:P(A;;FA;;;" + me + ")(A;;FA;;;SY)")
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	sa := &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(h), path)
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(path)
		return err
	}
	return f.Close()
}
