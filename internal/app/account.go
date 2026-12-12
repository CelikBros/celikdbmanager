package app

import (
	"bufio"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
)

// Who made a loopback connection, for the setup rule: setup without the
// one-time code is open only to a request that comes from the program's own
// account on this computer (see httpapi's setupCodeNeeded). Each system answers
// in its own file (account_*.go) with connectionIsOwn; this file holds what
// reads the systems' connection tables, so that it is tested on every system.
//
// Why the account: whoever runs under the program's account can read the code's
// file, so setup without the code gives that account nothing it does not have.
// A reverse proxy or a tunnel on the same computer connects from a loopback
// address too, and may send nothing that marks it as one; it normally runs
// under an account of its own, and is then asked for the code.

// localSetupCheck returns what tells whether a connection was made by the
// program's own account, for the setup rule, or nil when setup must always ask
// for the code: when a listener is not on a loopback address (the program could
// then be reached from another computer), when there is none, when the system
// cannot tell who made a connection (canTellAccount), or when the program runs
// as an administrator's account (administrative) or its account cannot be read.
func localSetupCheck(listeners []net.Listener) func(peer, local netip.AddrPort) bool {
	if !canTellAccount || len(listeners) == 0 {
		return nil
	}
	for _, l := range listeners {
		if !boundToLoopback(l.Addr()) {
			return nil
		}
	}
	if acct, err := programAccount(); err != nil || administrative(acct) {
		return nil
	}
	return ownConnection
}

// processAccount is what is known of the account a process runs as, for
// administrative.
type processAccount struct {
	// uid is the effective user ID on a system that has one, -1 elsewhere.
	uid int
	// sid is the account's security identifier as text on Windows, ""
	// elsewhere.
	sid string
	// elevated says that the process's token is elevated (Windows).
	elevated bool
}

// programAccount returns the account this process runs as (see currentAccount
// in each system's file). Tests replace it.
var programAccount = currentAccount

// The service accounts of Windows, by their well-known security identifiers
// (the system's documentation of well-known SIDs): the system account, the
// local service account and the network service account.
const (
	sidLocalSystem    = "S-1-5-18"
	sidLocalService   = "S-1-5-19"
	sidNetworkService = "S-1-5-20"
)

// administrative reports whether an account is one of the administrator's or
// the system's own, under which setup always needs the code: root (effective
// user ID 0), Windows' service accounts, and an elevated token on Windows.
//
// Why: such an account is the one a server's own forwarders run under (a port
// forward of a remote shell session, a relay or a tunnel started by the
// system), so that a connection was made by the same account proves little,
// and that is not the case of a person's own computer, where the program and
// the browser run as the person's ordinary account.
//
// An elevated token counts too: it is Windows' counterpart of root, and on a
// server the administrator's account, elevated, is the one forwarders and
// tunnels are started under. On a person's own computer the program has no need
// to run elevated; if it is started so, it asks for the code, which is the safe
// side, and says so when it starts.
func administrative(a processAccount) bool {
	if a.uid == 0 || a.elevated {
		return true
	}
	switch a.sid {
	case sidLocalSystem, sidLocalService, sidNetworkService:
		return true
	}
	return false
}

// accountLookup lets one connection table be read at a time: a table holds
// every connection of the machine, and requests before setup are not bounded
// otherwise.
var accountLookup sync.Mutex

// ownConnection reports whether the connection from peer to local, both on
// loopback addresses, was made by the program's own account. Any doubt is a
// no.
func ownConnection(peer, local netip.AddrPort) bool {
	peer = netip.AddrPortFrom(peer.Addr().Unmap(), peer.Port())
	local = netip.AddrPortFrom(local.Addr().Unmap(), local.Port())
	if !peer.Addr().IsLoopback() || !local.Addr().IsLoopback() {
		return false
	}
	accountLookup.Lock()
	defer accountLookup.Unlock()
	return connectionIsOwn(peer, local)
}

// unmapped is a with an IPv4 address written as IPv4: a table lists a
// connection of a socket open to both families with IPv4-mapped addresses.
func unmapped(a netip.Addr, port uint16) netip.AddrPort {
	return netip.AddrPortFrom(a.Unmap(), port)
}

// procNetOwner finds, in a table of the form of Linux's /proc/net/tcp or
// /proc/net/tcp6 (the kernel's Documentation/networking/proc_net_tcp.rst), the
// connection whose own end is from and whose other end is to, and returns the
// user ID that owns its socket. Each line is "sl local rem st queues tr
// retrnsmt uid ...": an address is written as words of 32 bits in hexadecimal,
// each as the system holds it in memory (so in its own byte order), and a port
// as a hexadecimal number. The header line and any line that does not read are
// passed over.
func procNetOwner(r io.Reader, from, to netip.AddrPort) (uid uint64, ok bool) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 512), 4096)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 8 {
			continue
		}
		local, ok1 := procNetAddr(f[1])
		remote, ok2 := procNetAddr(f[2])
		if !ok1 || !ok2 || local != from || remote != to {
			continue
		}
		id, err := strconv.ParseUint(f[7], 10, 32)
		if err != nil {
			return 0, false
		}
		return id, true
	}
	return 0, false
}

// procNetAddr reads "ADDR:PORT" as /proc/net/tcp writes it.
func procNetAddr(s string) (netip.AddrPort, bool) {
	addr, port, ok := strings.Cut(s, ":")
	if !ok || (len(addr) != 8 && len(addr) != 32) || len(port) != 4 {
		return netip.AddrPort{}, false
	}
	p, err := strconv.ParseUint(port, 16, 16)
	if err != nil {
		return netip.AddrPort{}, false
	}
	var b [16]byte
	for i := 0; i < len(addr)/8; i++ {
		w, err := strconv.ParseUint(addr[i*8:i*8+8], 16, 32)
		if err != nil {
			return netip.AddrPort{}, false
		}
		binary.NativeEndian.PutUint32(b[i*4:], uint32(w))
	}
	if len(addr) == 8 {
		return unmapped(netip.AddrFrom4([4]byte(b[:4])), uint16(p)), true
	}
	return unmapped(netip.AddrFrom16(b), uint16(p)), true
}

// The sizes of a row of the tables GetExtendedTcpTable returns for
// TCP_TABLE_OWNER_PID_CONNECTIONS (tcpmib.h): MIB_TCPROW_OWNER_PID is six
// DWORDs (state, local address, local port, remote address, remote port,
// owning process); MIB_TCP6ROW_OWNER_PID is the local address (16 bytes), its
// scope, the local port, the remote address (16 bytes), its scope, the remote
// port, the state and the owning process. A table is a DWORD count of rows,
// then the rows.
const (
	tcpRowSize  = 24
	tcp6RowSize = 56
)

// tcpTableOwner finds, in a table GetExtendedTcpTable returned for
// TCP_TABLE_OWNER_PID_CONNECTIONS (MIB_TCPTABLE_OWNER_PID, or
// MIB_TCP6TABLE_OWNER_PID when v6), the connection whose own end is from and
// whose other end is to, and returns the process that owns it. Addresses are
// in network order; a port is in network order in the first two bytes of its
// DWORD; the DWORDs are in the system's order, little-endian on every Windows
// machine Go builds for. A table shorter than its count says is not read.
func tcpTableOwner(table []byte, v6 bool, from, to netip.AddrPort) (pid uint32, ok bool) {
	if len(table) < 4 {
		return 0, false
	}
	n := uint64(binary.LittleEndian.Uint32(table))
	size := uint64(tcpRowSize)
	if v6 {
		size = tcp6RowSize
	}
	rows := table[4:]
	if n*size > uint64(len(rows)) {
		return 0, false
	}
	port := func(b []byte) uint16 { return binary.BigEndian.Uint16(b[:2]) }
	for i := uint64(0); i < n; i++ {
		row := rows[i*size : (i+1)*size]
		var local, remote netip.AddrPort
		var owner uint32
		if v6 {
			local = unmapped(netip.AddrFrom16([16]byte(row[0:16])), port(row[20:24]))
			remote = unmapped(netip.AddrFrom16([16]byte(row[24:40])), port(row[44:48]))
			owner = binary.LittleEndian.Uint32(row[52:56])
		} else {
			local = netip.AddrPortFrom(netip.AddrFrom4([4]byte(row[4:8])), port(row[8:12]))
			remote = netip.AddrPortFrom(netip.AddrFrom4([4]byte(row[12:16])), port(row[16:20]))
			owner = binary.LittleEndian.Uint32(row[20:24])
		}
		if local == from && remote == to {
			return owner, true
		}
	}
	return 0, false
}
