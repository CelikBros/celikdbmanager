//go:build windows || unix

package app

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"runtime"
	"strings"
	"testing"
)

// procNetLine writes one line of /proc/net/tcp or /proc/net/tcp6 as the kernel
// does: each 32-bit word of an address in the system's own byte order, in
// hexadecimal.
func procNetLine(sl int, local, remote netip.AddrPort, uid int) string {
	addr := func(ap netip.AddrPort) string {
		var b []byte
		if ap.Addr().Is4() {
			a := ap.Addr().As4()
			b = a[:]
		} else {
			a := ap.Addr().As16()
			b = a[:]
		}
		var s strings.Builder
		for i := 0; i < len(b); i += 4 {
			fmt.Fprintf(&s, "%08X", binary.NativeEndian.Uint32(b[i:]))
		}
		return fmt.Sprintf("%s:%04X", s.String(), ap.Port())
	}
	return fmt.Sprintf("%4d: %s %s 01 00000000:00000000 00:00000000 00000000 %5d        0 %d 1 0000000000000000 20 4 30 10 -1",
		sl, addr(local), addr(remote), uid, 40000+sl)
}

func TestTheLinuxConnectionTableIsRead(t *testing.T) {
	client := netip.MustParseAddrPort("127.0.0.1:50123")
	server := netip.MustParseAddrPort("127.0.0.1:8480")
	table := "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n" +
		procNetLine(0, server, netip.MustParseAddrPort("0.0.0.0:0"), 1000) + "\n" +
		procNetLine(1, server, client, 1000) + "\n" + // the program's own end
		procNetLine(2, netip.MustParseAddrPort("127.0.0.1:50124"), server, 33) + "\n" +
		procNetLine(3, client, server, 1001) + "\n"
	if uid, ok := procNetOwner(strings.NewReader(table), client, server); !ok || uid != 1001 {
		t.Fatalf("the client's end: %d %v", uid, ok)
	}
	if uid, ok := procNetOwner(strings.NewReader(table), netip.MustParseAddrPort("127.0.0.1:50124"), server); !ok || uid != 33 {
		t.Fatalf("another client: %d %v", uid, ok)
	}
	if _, ok := procNetOwner(strings.NewReader(table), netip.MustParseAddrPort("127.0.0.1:50125"), server); ok {
		t.Fatal("a connection not in the table was found")
	}

	// IPv6, and a socket open to both families, listed with IPv4-mapped
	// addresses.
	v6client := netip.MustParseAddrPort("[::1]:40000")
	v6server := netip.MustParseAddrPort("[::1]:8480")
	mapped := netip.AddrPortFrom(netip.AddrFrom16(client.Addr().As16()), client.Port())
	mappedServer := netip.AddrPortFrom(netip.AddrFrom16(server.Addr().As16()), server.Port())
	table6 := "  sl  local_address                         remote_address                        st\n" +
		procNetLine(0, v6client, v6server, 1002) + "\n" +
		procNetLine(1, mapped, mappedServer, 1003) + "\n"
	if uid, ok := procNetOwner(strings.NewReader(table6), v6client, v6server); !ok || uid != 1002 {
		t.Fatalf("an IPv6 client: %d %v", uid, ok)
	}
	if uid, ok := procNetOwner(strings.NewReader(table6), client, server); !ok || uid != 1003 {
		t.Fatalf("a mapped client: %d %v", uid, ok)
	}

	// Lines that do not read are passed over, and a line too long ends the
	// reading with nothing found.
	broken := "garbage\n 0: 0100007F:ZZZZ 0100007F:2120 01 0 0 0 1000\n" + procNetLine(1, client, server, 7) + "\n"
	if uid, ok := procNetOwner(strings.NewReader(broken), client, server); !ok || uid != 7 {
		t.Fatalf("after lines that do not read: %d %v", uid, ok)
	}
	if _, ok := procNetOwner(strings.NewReader(strings.Repeat("x", 8192)+"\n"+procNetLine(1, client, server, 7)), client, server); ok {
		t.Fatal("a table with a line too long was read on")
	}
}

// tcpRow and tcp6Row write rows of GetExtendedTcpTable's tables.
func tcpRow(local, remote netip.AddrPort, pid uint32) []byte {
	row := make([]byte, tcpRowSize)
	binary.LittleEndian.PutUint32(row[0:], 5) // established
	l, r := local.Addr().As4(), remote.Addr().As4()
	copy(row[4:8], l[:])
	binary.BigEndian.PutUint16(row[8:], local.Port())
	copy(row[12:16], r[:])
	binary.BigEndian.PutUint16(row[16:], remote.Port())
	binary.LittleEndian.PutUint32(row[20:], pid)
	return row
}

func tcp6Row(local, remote netip.AddrPort, pid uint32) []byte {
	row := make([]byte, tcp6RowSize)
	l, r := local.Addr().As16(), remote.Addr().As16()
	copy(row[0:16], l[:])
	binary.BigEndian.PutUint16(row[20:], local.Port())
	copy(row[24:40], r[:])
	binary.BigEndian.PutUint16(row[44:], remote.Port())
	binary.LittleEndian.PutUint32(row[48:], 5)
	binary.LittleEndian.PutUint32(row[52:], pid)
	return row
}

func tcpTableOf(rows ...[]byte) []byte {
	t := binary.LittleEndian.AppendUint32(nil, uint32(len(rows)))
	for _, r := range rows {
		t = append(t, r...)
	}
	return t
}

func TestTheWindowsConnectionTableIsRead(t *testing.T) {
	client := netip.MustParseAddrPort("127.0.0.1:50123")
	server := netip.MustParseAddrPort("127.0.0.1:8480")
	t4 := tcpTableOf(
		tcpRow(server, client, 100), // the program's own end
		tcpRow(netip.MustParseAddrPort("127.0.0.1:50124"), server, 200),
		tcpRow(client, server, 300),
	)
	if pid, ok := tcpTableOwner(t4, false, client, server); !ok || pid != 300 {
		t.Fatalf("the client's end: %d %v", pid, ok)
	}
	if _, ok := tcpTableOwner(t4, false, netip.MustParseAddrPort("127.0.0.1:50125"), server); ok {
		t.Fatal("a connection not in the table was found")
	}
	// A table shorter than its count says is not read.
	if _, ok := tcpTableOwner(t4[:len(t4)-1], false, client, server); ok {
		t.Fatal("a short table was read")
	}
	if _, ok := tcpTableOwner(t4[:3], false, client, server); ok {
		t.Fatal("a table without its count was read")
	}
	long := append([]byte(nil), t4...)
	binary.LittleEndian.PutUint32(long, 1<<31)
	if _, ok := tcpTableOwner(long, false, client, server); ok {
		t.Fatal("a table with a count past its rows was read")
	}

	v6client := netip.MustParseAddrPort("[::1]:40000")
	v6server := netip.MustParseAddrPort("[::1]:8480")
	mapped := netip.AddrPortFrom(netip.AddrFrom16(client.Addr().As16()), client.Port())
	mappedServer := netip.AddrPortFrom(netip.AddrFrom16(server.Addr().As16()), server.Port())
	t6 := tcpTableOf(tcp6Row(v6server, v6client, 100), tcp6Row(v6client, v6server, 400), tcp6Row(mapped, mappedServer, 500))
	if pid, ok := tcpTableOwner(t6, true, v6client, v6server); !ok || pid != 400 {
		t.Fatalf("an IPv6 client: %d %v", pid, ok)
	}
	if pid, ok := tcpTableOwner(t6, true, client, server); !ok || pid != 500 {
		t.Fatalf("a mapped client: %d %v", pid, ok)
	}
}

// stubListener is a listener that only says where it listens.
type stubListener struct {
	net.Listener
	addr net.Addr
}

func (l stubListener) Addr() net.Addr { return l.addr }

// ordinary is an ordinary account of either system.
var ordinary = processAccount{uid: 1000, sid: "S-1-5-21-1004336348-1177238915-682003330-1001"}

// runAs makes the program take itself to run as acct (or to fail to read its
// account, with err) until the test ends.
func runAs(t *testing.T, acct processAccount, err error) {
	t.Helper()
	real := programAccount
	programAccount = func() (processAccount, error) { return acct, err }
	t.Cleanup(func() { programAccount = real })
}

// The administrator's and the system's own accounts never take the code-less
// path; an ordinary account of either system does. Both systems' accounts are
// judged on every system.
func TestTheAdministratorsAccountsAreTold(t *testing.T) {
	for name, c := range map[string]struct {
		acct  processAccount
		admin bool
	}{
		"an ordinary user":                 {processAccount{uid: 1000, sid: ""}, false},
		"an ordinary Windows account":      {processAccount{uid: -1, sid: ordinary.sid}, false},
		"root":                             {processAccount{uid: 0}, true},
		"the system account":               {processAccount{uid: -1, sid: "S-1-5-18"}, true},
		"the local service account":        {processAccount{uid: -1, sid: "S-1-5-19"}, true},
		"the network service account":      {processAccount{uid: -1, sid: "S-1-5-20"}, true},
		"an elevated token":                {processAccount{uid: -1, sid: ordinary.sid, elevated: true}, true},
		"an account in the administrators": {processAccount{uid: -1, sid: "S-1-5-21-1-2-3-500", elevated: false}, false},
	} {
		if got := administrative(c.acct); got != c.admin {
			t.Errorf("%s: administrative %v", name, got)
		}
	}
	listeners := []net.Listener{stubListener{addr: net.TCPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:8480"))}}
	for name, c := range map[string]struct {
		acct     processAccount
		err      error
		possible bool
	}{
		"ordinary":           {ordinary, nil, true},
		"root":               {processAccount{uid: 0}, nil, false},
		"the system account": {processAccount{uid: -1, sid: "S-1-5-18"}, nil, false},
		"local service":      {processAccount{uid: -1, sid: "S-1-5-19"}, nil, false},
		"network service":    {processAccount{uid: -1, sid: "S-1-5-20"}, nil, false},
		"elevated":           {processAccount{uid: -1, sid: ordinary.sid, elevated: true}, nil, false},
		"unknown":            {ordinary, errors.New("the account cannot be read"), false},
	} {
		runAs(t, c.acct, c.err)
		if got := localSetupCheck(listeners) != nil; got != (c.possible && canTellAccount) {
			t.Errorf("%s: setup without the code possible %v", name, got)
		}
	}
}

// What the system says of this process's own account is what it runs as.
func TestThisProcessesAccountIsRead(t *testing.T) {
	acct, err := currentAccount()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && (acct.uid != os.Geteuid() || acct.sid != "" || acct.elevated) {
		t.Fatalf("the account: %+v", acct)
	}
	if runtime.GOOS == "windows" && (acct.uid != -1 || !strings.HasPrefix(acct.sid, "S-1-5-")) {
		t.Fatalf("the account: %+v", acct)
	}
}

// A program that runs as an administrator's account asks for the code from
// every request, and its start-up lines say so.
func TestUnderAnAdministratorsAccountSetupNeedsTheCode(t *testing.T) {
	runAs(t, processAccount{uid: 0, sid: "S-1-5-18"}, nil)
	a, err := startAt(t, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if a.localSetup {
		t.Fatal("the program says setup without the code is possible")
	}
	var out bytes.Buffer
	a.Announce(&out, false)
	if lines := strings.Split(out.String(), "\n"); len(lines) != 3 ||
		lines[1] != "Set the administrator password at that address with the one-time setup code in the file "+a.SetupCodeFile() {
		t.Fatalf("start-up lines: %q", out.String())
	}
	base := strings.TrimSuffix(a.URL(), "/")
	resp, err := http.Get(base + "/api/v1/state")
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()
	if st["setup_code_required"] != true {
		t.Fatalf("state: %v", st)
	}
	if status := setUpOver(t, a, ""); status != http.StatusForbidden {
		t.Fatalf("setup without the code: %d", status)
	}
	if status := setUpOver(t, a, a.SetupCode()); status != http.StatusNoContent {
		t.Fatalf("setup with the code: %d", status)
	}
}

// Setup without the code is possible only when every listener is on a
// loopback address and the system can tell who made a connection.
func TestSetupWithoutTheCodeNeedsEveryListenerOnLoopback(t *testing.T) {
	runAs(t, ordinary, nil)
	at := func(addrs ...string) []net.Listener {
		var ls []net.Listener
		for _, a := range addrs {
			ls = append(ls, stubListener{addr: net.TCPAddrFromAddrPort(netip.MustParseAddrPort(a))})
		}
		return ls
	}
	for name, c := range map[string]struct {
		listeners []net.Listener
		possible  bool
	}{
		"127.0.0.1":              {at("127.0.0.1:8480"), true},
		"::1":                    {at("[::1]:8480"), true},
		"both loopback":          {at("127.0.0.1:8480", "[::1]:8480"), true},
		"none":                   {nil, false},
		"every address":          {at("0.0.0.0:8480"), false},
		"another computer's":     {at("192.0.2.10:8480"), false},
		"loopback and another":   {at("127.0.0.1:8480", "192.0.2.10:8480"), false},
		"another and loopback":   {at("[::]:8480", "[::1]:8480"), false},
		"a listener that is not": {[]net.Listener{stubListener{addr: &net.UnixAddr{Name: "x", Net: "unix"}}}, false},
	} {
		got := localSetupCheck(c.listeners) != nil
		if got != (c.possible && canTellAccount) {
			t.Errorf("%s: setup without the code possible %v", name, got)
		}
	}
	// What it returns asks nothing of the system for an address that is not
	// loopback.
	if ownConnection(netip.MustParseAddrPort("192.0.2.1:50000"), netip.MustParseAddrPort("127.0.0.1:8480")) ||
		ownConnection(netip.MustParseAddrPort("127.0.0.1:50000"), netip.MustParseAddrPort("192.0.2.1:8480")) {
		t.Fatal("a connection off loopback was taken as the program's own")
	}
}

// A real loopback connection made by this process is the program's own
// account's; the same ends the other way round, or a port nobody holds, name
// no connection.
func TestARealConnectionFromThisAccountIsOwn(t *testing.T) {
	if !canTellAccount {
		t.Skip("this system does not say who made a connection")
	}
	for _, addr := range loopbackAddrs() {
		peer, local := loopbackConnection(t, addr)
		if !ownConnection(peer, local) {
			t.Fatalf("%s: a connection from this process is not its account's", addr)
		}
		if ownConnection(netip.AddrPortFrom(peer.Addr(), 1), local) {
			t.Fatalf("%s: a port nobody connected from was taken", addr)
		}
	}
}

// loopbackAddrs are the loopback addresses this machine has, each with port 0.
func loopbackAddrs() []string {
	addrs := []string{"127.0.0.1:0"}
	if hasIPv6Loopback() {
		addrs = append(addrs, "[::1]:0")
	}
	return addrs
}

// loopbackConnection makes a TCP connection to a listener on addr, both in
// this process, and returns its client's end and the listener's end, as the
// program sees a request's peer and its own address. Both stay open until the
// test ends.
func loopbackConnection(t *testing.T, addr string) (peer, local netip.AddrPort) {
	t.Helper()
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	accepted := make(chan net.Conn, 1)
	go func() {
		c, _ := l.Accept()
		accepted <- c
	}()
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	s := <-accepted
	if s == nil {
		t.Fatal("nothing accepted")
	}
	t.Cleanup(func() { _ = s.Close() })
	return s.RemoteAddr().(*net.TCPAddr).AddrPort(), s.LocalAddr().(*net.TCPAddr).AddrPort()
}

// The program, served in this process, takes a setup without the code from a
// request of this account over loopback, by each address it holds; through a
// proxy it asks for the code.
func TestASetupFromThisAccountNeedsNoCode(t *testing.T) {
	runAs(t, ordinary, nil)
	if !canTellAccount {
		t.Skip("this system does not say who made a connection; setup always needs the code")
	}
	a, err := startAt(t, "localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	p := portOf(t, a)
	bases := []string{fmt.Sprintf("http://127.0.0.1:%d", p)}
	if hasIPv6Loopback() {
		bases = append(bases, fmt.Sprintf("http://[::1]:%d", p), fmt.Sprintf("http://localhost:%d", p))
	}
	state := func(base string, proxied bool) map[string]any {
		t.Helper()
		req, _ := http.NewRequest("GET", base+"/api/v1/state", nil)
		if proxied {
			req.Header.Set("X-Forwarded-For", "192.0.2.7")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var st map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&st); err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("state: %d %v", resp.StatusCode, err)
		}
		return st
	}
	setUp := func(base, body string, proxied bool) int {
		t.Helper()
		req, _ := http.NewRequest("POST", base+"/api/v1/setup", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CDM-Request", "1")
		req.Header.Set("Origin", base)
		if proxied {
			req.Header.Set("Via", "1.1 proxy")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	const body = `{"password":"a long enough password"}`
	for _, base := range bases {
		if st := state(base, false); st["setup_required"] != true || st["setup_code_required"] != false {
			t.Fatalf("%s: state %v", base, st)
		}
		if st := state(base, true); st["setup_code_required"] != true {
			t.Fatalf("%s through a proxy: state %v", base, st)
		}
		if status := setUp(base, body, true); status != http.StatusForbidden {
			t.Fatalf("%s through a proxy without the code: %d", base, status)
		}
		// A wrong code is refused, here too.
		if status := setUp(base, `{"setup_code":"22222-22222-22222-22222","password":"a long enough password"}`, false); status != http.StatusForbidden {
			t.Fatalf("%s with a wrong code: %d", base, status)
		}
	}
	if setupCodeGone(t, a.DataDir()) {
		t.Fatal("the code's file is gone before setup")
	}
	if status := setUp(bases[len(bases)-1], body, false); status != http.StatusNoContent {
		t.Fatalf("setup without the code: %d", status)
	}
	if !setupCodeGone(t, a.DataDir()) || a.SetupCode() != "" {
		t.Fatal("the setup code outlived a setup without it")
	}
	for _, base := range bases {
		if status := setUp(base, body, false); status != http.StatusConflict {
			t.Fatalf("%s: a second setup: %d", base, status)
		}
		if st := state(base, false); st["setup_required"] != false || st["setup_code_required"] != false {
			t.Fatalf("%s: state after setup %v", base, st)
		}
	}
}

// The start-up lines say what is true for the way the program listens.
func TestTheStartUpLinesSayHowToSetUp(t *testing.T) {
	runAs(t, ordinary, nil)
	a, err := startAt(t, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if a.localSetup != canTellAccount {
		t.Fatalf("a program on 127.0.0.1 says setup without the code is possible: %v", a.localSetup)
	}
	code, file := a.SetupCode(), a.SetupCodeFile()
	first := fmt.Sprintf("%s is running at %s (data in %s)\n", "", a.URL(), a.DataDir())
	for _, local := range []bool{true, false} {
		a.localSetup = local
		for _, terminal := range []bool{false, true} {
			var out bytes.Buffer
			a.Announce(&out, terminal)
			lines := strings.SplitAfter(out.String(), "\n")
			if !strings.HasSuffix(lines[0], first) {
				t.Fatalf("first line: %q", lines[0])
			}
			want := []string{"Set the administrator password at that address with the one-time setup code in the file " + file + "\n"}
			if local {
				want = []string{
					"Open that address in a browser on this computer and choose the administrator password.\n",
					"A setup from another account, from another computer or through a proxy needs the one-time setup code in the file " + file + "\n",
				}
			}
			if terminal {
				want = append(want, "Setup code: "+code+"\n")
			}
			if got := strings.Join(lines[1:], ""); got != strings.Join(want, "") {
				t.Fatalf("local %v, terminal %v: %q", local, terminal, got)
			}
		}
	}
}
