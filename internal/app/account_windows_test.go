//go:build windows

package app

import (
	"testing"

	"golang.org/x/sys/windows"
)

// The program's own account is its token's user, and its token's elevation.
func TestTheProgramsAccountIsItsToken(t *testing.T) {
	acct, err := currentAccount()
	if err != nil {
		t.Fatal(err)
	}
	me, err := currentUser()
	if err != nil {
		t.Fatal(err)
	}
	token := windows.GetCurrentProcessToken()
	if acct.sid != me.String() || acct.elevated != token.IsElevated() || acct.uid != -1 {
		t.Fatalf("the account %+v, the token's user %s, elevated %v", acct, me, token.IsElevated())
	}
}

// A process's account is read from its token: this process runs as the
// program's account, and not as SYSTEM.
func TestAProcessIsTakenForItsOwnAccountOnly(t *testing.T) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, windows.GetCurrentProcessId())
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	me, err := currentUser()
	if err != nil {
		t.Fatal(err)
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		t.Fatal(err)
	}
	if !processRunsAs(h, me) {
		t.Fatal("this process is not taken for its own account")
	}
	if windows.EqualSid(me, system) {
		t.Skip("the tests run as SYSTEM")
	}
	if processRunsAs(h, system) {
		t.Fatal("this process is taken for SYSTEM")
	}
	// A real connection's client is found in the table, as this process.
	for _, addr := range loopbackAddrs() {
		peer, local := loopbackConnection(t, addr)
		pid, ok := connectionOwner(peer, local)
		if !ok || pid != windows.GetCurrentProcessId() {
			t.Fatalf("%s: the connection's process %d %v", addr, pid, ok)
		}
	}
}
