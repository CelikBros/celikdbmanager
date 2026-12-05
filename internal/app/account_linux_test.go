//go:build linux

package app

import (
	"os"
	"testing"
)

// A real connection's client socket is found in the kernel's tables with this
// process's user, and is not taken for another user's.
func TestAConnectionIsTakenForItsOwnUserOnly(t *testing.T) {
	me := uint64(os.Geteuid())
	for _, addr := range loopbackAddrs() {
		peer, local := loopbackConnection(t, addr)
		if !connectionOwnedBy(peer, local, me) {
			t.Fatalf("%s: the connection is not this user's", addr)
		}
		if connectionOwnedBy(peer, local, me+1) {
			t.Fatalf("%s: the connection is taken for another user's", addr)
		}
	}
}
