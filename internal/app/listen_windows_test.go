//go:build windows

package app

import (
	"context"
	"net"
	"syscall"

	"golang.org/x/sys/windows"
)

// The errors binding ::1 gives on a machine without it, or with its port taken.
var (
	errAddrNotAvail error = windows.WSAEADDRNOTAVAIL
	errAFNoSupport  error = windows.WSAEAFNOSUPPORT
	errAddrInUse    error = windows.WSAEADDRINUSE
)

// soleUse reports whether a socket is held for exclusive use.
func soleUse(fd uintptr) (bool, error) { return exclusiveUse(fd) }

// listenSharing listens with SO_REUSEADDR, which binds beside a socket that is
// not held for exclusive use ("Using SO_REUSEADDR and SO_EXCLUSIVEADDRUSE",
// Microsoft Learn).
func listenSharing(addr string) (net.Listener, error) {
	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var err error
		_ = c.Control(func(fd uintptr) {
			err = windows.SetsockoptInt(windows.Handle(fd), windows.SOL_SOCKET, windows.SO_REUSEADDR, 1)
		})
		return err
	}}
	return lc.Listen(context.Background(), "tcp", addr)
}
