//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package app

import (
	"context"
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

// The errors binding ::1 gives on a machine without it, or with its port taken.
var (
	errAddrNotAvail error = syscall.EADDRNOTAVAIL
	errAFNoSupport  error = syscall.EAFNOSUPPORT
	errAddrInUse    error = syscall.EADDRINUSE
)

// soleUse reports whether a socket is held for the program alone: SO_REUSEPORT
// is off.
func soleUse(fd uintptr) (bool, error) {
	on, err := reusePort(fd)
	return !on, err
}

// listenSharing listens with SO_REUSEPORT, which binds beside a socket of the
// same user that has it on too (socket(7)).
func listenSharing(addr string) (net.Listener, error) {
	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var err error
		_ = c.Control(func(fd uintptr) {
			err = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEPORT, 1)
		})
		return err
	}}
	return lc.Listen(context.Background(), "tcp", addr)
}
