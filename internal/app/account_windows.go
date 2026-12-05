//go:build windows

package app

import (
	"net/netip"
	"unsafe"

	"golang.org/x/sys/windows"
)

// canTellAccount: Windows says which process holds each TCP connection
// (GetExtendedTcpTable), and a process's token says its account.
const canTellAccount = true

var procGetExtendedTcpTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

// tcpTableOwnerPIDConnections is TCP_TABLE_OWNER_PID_CONNECTIONS (iprtrmib.h):
// the connections that are not listening sockets, each with its process.
const tcpTableOwnerPIDConnections = 4

// maxTCPTable bounds the memory one reading of a table may take: 64 MiB holds
// more than a million IPv6 connections.
const maxTCPTable = 64 << 20

// tcpTable returns the TCP connection table of one address family, as
// GetExtendedTcpTable gives it (the system's documentation of
// GetExtendedTcpTable, iphlpapi.h), or false when it cannot be read within
// maxTCPTable.
func tcpTable(family uint32) ([]byte, bool) {
	size := uint32(64 << 10)
	for range 8 {
		if size > maxTCPTable {
			return nil, false
		}
		buf := make([]byte, size)
		want := size
		r, _, _ := procGetExtendedTcpTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&want)),
			0, uintptr(family), tcpTableOwnerPIDConnections, 0)
		switch windows.Errno(r) {
		case 0:
			return buf, true
		case windows.ERROR_INSUFFICIENT_BUFFER:
			// Connections may come between two calls: some room beyond
			// what was asked.
			size = want + want/4 + 4096
		default:
			return nil, false
		}
	}
	return nil, false
}

// connectionOwner returns the process that holds the end from of the TCP
// connection from from to to, looking in both families' tables: a socket open
// to both families is listed with IPv4-mapped addresses.
func connectionOwner(from, to netip.AddrPort) (uint32, bool) {
	for _, family := range []struct {
		af uint32
		v6 bool
	}{{windows.AF_INET, false}, {windows.AF_INET6, true}} {
		table, ok := tcpTable(family.af)
		if !ok {
			return 0, false
		}
		if pid, ok := tcpTableOwner(table, family.v6, from, to); ok {
			return pid, true
		}
	}
	return 0, false
}

// connectionIsOwn reports whether the process that holds the peer's end of the
// connection runs as the program's own account.
//
// The process is opened before its account is read, and the table is read once
// more while it is held open: a process ID is not given to another process
// while a handle to it is open, so if the table still names the same process
// for the connection, the account read is that of the process that holds it,
// not of one that took over the number of a process that has ended. A process
// that cannot be opened or whose token cannot be read (the system's own
// processes, an elevated one when the program is not) is not the program's
// account.
func connectionIsOwn(peer, local netip.AddrPort) bool {
	pid, ok := connectionOwner(peer, local)
	if !ok || pid == 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	if again, ok := connectionOwner(peer, local); !ok || again != pid {
		return false
	}
	me, err := currentUser()
	if err != nil {
		return false
	}
	return processRunsAs(h, me)
}

// currentAccount returns the account the program runs as: its token's user and
// whether the token is elevated (TokenElevation). A question the system does
// not answer is an error, and setup then always needs the code.
func currentAccount() (processAccount, error) {
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return processAccount{}, err
	}
	var elevation uint32
	var n uint32
	if err := windows.GetTokenInformation(token, windows.TokenElevation, (*byte)(unsafe.Pointer(&elevation)),
		uint32(unsafe.Sizeof(elevation)), &n); err != nil {
		return processAccount{}, err
	}
	return processAccount{uid: -1, sid: user.User.Sid.String(), elevated: elevation != 0}, nil
}

// processRunsAs reports whether the process h runs as the account sid, by its
// token's user.
func processRunsAs(h windows.Handle, sid *windows.SID) bool {
	var token windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &token); err != nil {
		return false
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return false
	}
	return windows.EqualSid(user.User.Sid, sid)
}
