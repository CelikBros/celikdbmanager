//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package app

import (
	"errors"

	"golang.org/x/sys/unix"
)

// listenControlFD makes sure SO_REUSEPORT is off on a listening socket before
// it is bound. With SO_REUSEPORT, a second socket of the same user may bind the
// same address and port beside the program and take part of its connections
// (socket(7), SO_REUSEPORT: "all of the sockets (including the first socket)
// must have this flag set"; the BSD systems name the same rule in
// getsockopt(2)). Go does not set it; it is turned off here explicitly and
// read back. SO_REUSEADDR, which Go sets on listeners, lets a socket bind while
// an old connection of the port is in TIME_WAIT, never beside a listening
// socket (socket(7), SO_REUSEADDR).
func listenControlFD(fd uintptr) error {
	if err := unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEPORT, 0); err != nil {
		return err
	}
	v, err := unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEPORT)
	if err != nil {
		return err
	}
	if v != 0 {
		return errors.New("SO_REUSEPORT could not be turned off")
	}
	return nil
}

// reusePort reads SO_REUSEPORT back from a socket (tests).
func reusePort(fd uintptr) (bool, error) {
	v, err := unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEPORT)
	return v != 0, err
}
