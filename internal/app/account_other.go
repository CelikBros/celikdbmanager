//go:build !windows && !linux

package app

import (
	"net/netip"
	"os"
)

// canTellAccount: on the other systems the program does not ask who made a
// connection, so setup always asks for the one-time code.
const canTellAccount = false

func connectionIsOwn(_, _ netip.AddrPort) bool { return false }

// currentAccount returns the account the program runs as: its effective user
// ID (-1 where the system has none).
func currentAccount() (processAccount, error) {
	return processAccount{uid: os.Geteuid()}, nil
}
