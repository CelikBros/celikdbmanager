//go:build linux

package app

import (
	"net/netip"
	"os"
)

// canTellAccount: Linux lists every TCP socket of the network namespace with
// the user that owns it (/proc/net/tcp and /proc/net/tcp6). A loopback peer is
// always in the program's own namespace.
const canTellAccount = true

// currentAccount returns the account the program runs as: its effective user
// ID.
func currentAccount() (processAccount, error) {
	return processAccount{uid: os.Geteuid()}, nil
}

// connectionIsOwn reports whether the socket at the peer's end of the
// connection belongs to the user the program runs as.
func connectionIsOwn(peer, local netip.AddrPort) bool {
	return connectionOwnedBy(peer, local, uint64(os.Geteuid()))
}

// connectionOwnedBy reports whether the socket at the end from of the
// connection from from to to belongs to the user uid. The tables are read
// fresh for each question; a socket open to both families is listed in
// /proc/net/tcp6 with IPv4-mapped addresses, so both are looked in.
func connectionOwnedBy(from, to netip.AddrPort, uid uint64) bool {
	for _, path := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		owner, ok := procNetOwner(f, from, to)
		_ = f.Close()
		if ok {
			return owner == uid
		}
	}
	return false
}
