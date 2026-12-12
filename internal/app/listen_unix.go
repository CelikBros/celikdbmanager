//go:build unix

package app

import (
	"errors"
	"syscall"
)

// addrTaken reports whether listening failed because the address and port are
// in use (EADDRINUSE, bind(2)).
func addrTaken(err error) bool {
	return errors.Is(err, syscall.EADDRINUSE)
}

// addrAbsent reports whether listening failed because the machine has no such
// address (EADDRNOTAVAIL, bind(2)) or no such address family (EAFNOSUPPORT,
// socket(2)): a system without IPv6, or with IPv6 turned off on the loopback
// interface.
func addrAbsent(err error) bool {
	return errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EAFNOSUPPORT)
}
