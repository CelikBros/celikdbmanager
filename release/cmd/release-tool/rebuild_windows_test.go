//go:build windows

package main

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

// The build's folder's access list is protected from its parent's: a later
// change of the parent's inheritable entries does not reach it.
func TestThePrivateFolderIsProtectedFromItsParent(t *testing.T) {
	p, err := makePrivateDir()
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(p)
	sd, err := windows.GetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatal("the folder's access list takes entries from its parent")
	}
}
