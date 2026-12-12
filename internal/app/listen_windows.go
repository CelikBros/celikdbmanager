//go:build windows

package app

import (
	"errors"

	"golang.org/x/sys/windows"
)

// soExclusiveAddrUse is SO_EXCLUSIVEADDRUSE, defined in winsock2.h as
// ((int)(~SO_REUSEADDR)).
const soExclusiveAddrUse = ^windows.SO_REUSEADDR

// listenControlFD sets SO_EXCLUSIVEADDRUSE on a listening socket before it is
// bound. "Using SO_REUSEADDR and SO_EXCLUSIVEADDRUSE" (Microsoft Learn, Winsock):
// without it, another socket may "hijack" the port; "All server applications
// must set SO_EXCLUSIVEADDRUSE for a strong level of socket security", and the
// option must be set "before the socket is bound". (The same page's tables show
// that, since Windows Server 2003, a socket bound to a specific address is
// already refused to a second bind of the same address and port, from the same
// account or another, with WSAEADDRINUSE or WSAEACCES; the option is set all
// the same, as the page asks.) Go's own listener sets no SO_REUSEADDR on
// Windows.
func listenControlFD(fd uintptr) error {
	return windows.SetsockoptInt(windows.Handle(fd), windows.SOL_SOCKET, soExclusiveAddrUse, 1)
}

// exclusiveUse reads SO_EXCLUSIVEADDRUSE back from a socket (tests).
func exclusiveUse(fd uintptr) (bool, error) {
	v, err := windows.GetsockoptInt(windows.Handle(fd), windows.SOL_SOCKET, soExclusiveAddrUse)
	return v != 0, err
}

// addrTaken reports whether listening failed because the address and port are
// in use (WSAEADDRINUSE) or held for exclusive use, or reserved by the system
// (WSAEACCES) ("Windows Sockets Error Codes", Microsoft Learn).
func addrTaken(err error) bool {
	return errors.Is(err, windows.WSAEADDRINUSE) || errors.Is(err, windows.WSAEACCES)
}

// addrAbsent reports whether listening failed because the machine has no such
// address (WSAEADDRNOTAVAIL) or no such address family (WSAEAFNOSUPPORT).
func addrAbsent(err error) bool {
	return errors.Is(err, windows.WSAEADDRNOTAVAIL) || errors.Is(err, windows.WSAEAFNOSUPPORT)
}
