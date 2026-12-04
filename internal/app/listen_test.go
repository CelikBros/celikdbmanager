//go:build windows || linux || darwin || freebsd || netbsd || openbsd || dragonfly

package app

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// hasIPv6Loopback reports whether this machine lets anybody listen on ::1.
func hasIPv6Loopback() bool {
	l, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}

// startAt starts the program with a -listen address on a fresh data directory
// and serves it until the test ends.
func startAt(t *testing.T, listen string) (*App, error) {
	t.Helper()
	a, err := newApp(t, Config{Listen: listen, Data: filepath.Join(t.TempDir(), "data"), RequestLog: io.Discard, KDF: &cheapKDF})
	if err == nil {
		serve(t, a)
	}
	return a, err
}

func portOf(t *testing.T, a *App) int {
	t.Helper()
	u := strings.TrimSuffix(a.URL(), "/")
	p, err := strconv.Atoi(u[strings.LastIndex(u, ":")+1:])
	if err != nil {
		t.Fatalf("the address %s", a.URL())
	}
	return p
}

// get asks for the state at an address, with a Host header of its own when
// host is not empty, and returns the status and the error message.
func get(t *testing.T, addr, host string) (int, string) {
	t.Helper()
	req, err := http.NewRequest("GET", "http://"+addr+"/api/v1/state", nil)
	if err != nil {
		t.Fatal(err)
	}
	if host != "" {
		req.Host = host
	}
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s (Host %s): %v", addr, host, err)
	}
	defer resp.Body.Close()
	var body struct {
		Error struct{ Code, Message string }
	}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return resp.StatusCode, body.Error.Message
}

func TestBothLoopbackAddressesAreHeldByDefault(t *testing.T) {
	if !hasIPv6Loopback() {
		t.Skip("this machine has no IPv6 loopback")
	}
	a, err := startAt(t, "localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	p := portOf(t, a)
	ps := strconv.Itoa(p)
	if a.URL() != "http://127.0.0.1:"+ps+"/" {
		t.Fatalf("the address printed is %s, not the literal one", a.URL())
	}
	if len(a.listeners) != 2 {
		t.Fatalf("%d addresses held", len(a.listeners))
	}
	for _, c := range []struct{ addr, host string }{
		{"127.0.0.1:" + ps, ""},
		{"[::1]:" + ps, ""},
		{"localhost:" + ps, ""},
		{"127.0.0.1:" + ps, "localhost:" + ps},
		{"[::1]:" + ps, "localhost:" + ps},
	} {
		if status, msg := get(t, c.addr, c.host); status != http.StatusOK {
			t.Errorf("%s (Host %q): %d %s", c.addr, c.host, status, msg)
		}
	}
	// Nobody else listens beside it, on either address.
	for _, addr := range []string{"127.0.0.1:" + ps, "[::1]:" + ps} {
		if l, err := net.Listen("tcp", addr); err == nil {
			_ = l.Close()
			t.Errorf("%s was bound beside the program", addr)
		}
	}
	// A second program on the same port is refused and says which address.
	// It leaves nothing behind, not even its data directory.
	second := filepath.Join(t.TempDir(), "data")
	_, err = newApp(t, Config{Listen: "localhost:" + ps, Data: second, RequestLog: io.Discard, KDF: &cheapKDF})
	if err == nil || !strings.Contains(err.Error(), "127.0.0.1:"+ps) || !strings.Contains(err.Error(), "taken") {
		t.Fatalf("a second program on the same port: %v", err)
	}
	if _, err := os.Lstat(second); err == nil {
		t.Fatal("a program refused for its port made its data directory")
	}
	// The default is both addresses on port 8480.
	if p, err := planListen(DefaultListen); err != nil || !p.both || p.port != 8480 {
		t.Fatalf("the default: %+v %v", p, err)
	}
}

// The reviewer's case: another account listens on [::1]:P, where a browser
// sent to localhost tries first. The program refuses to start, and says so.
func TestAPortTakenOnEitherAddressIsRefused(t *testing.T) {
	if !hasIPv6Loopback() {
		t.Skip("this machine has no IPv6 loopback")
	}
	for _, taken := range []string{"[::1]", "127.0.0.1"} {
		var other net.Listener
		var ps string
		for range 20 {
			l, err := net.Listen("tcp", taken+":0")
			if err != nil {
				t.Fatal(err)
			}
			_, ps, _ = net.SplitHostPort(l.Addr().String())
			// The port must be free on the other address for the test to
			// say anything.
			otherAddr := "127.0.0.1:" + ps
			if taken == "127.0.0.1" {
				otherAddr = "[::1]:" + ps
			}
			if probe, err := net.Listen("tcp", otherAddr); err == nil {
				_ = probe.Close()
				other = l
				break
			}
			_ = l.Close()
		}
		if other == nil {
			t.Fatal("no port free on one address and taken on the other")
		}
		dir := filepath.Join(t.TempDir(), "data")
		_, err := newApp(t, Config{Listen: "localhost:" + ps, Data: dir, RequestLog: io.Discard, KDF: &cheapKDF})
		if err == nil || !strings.Contains(err.Error(), taken+":"+ps) || !strings.Contains(err.Error(), "taken") {
			t.Fatalf("the port taken on %s: %v", taken, err)
		}
		_ = other.Close()
		// The refusal left nothing held: the port and the directory are free.
		a, err := newApp(t, Config{Listen: "localhost:" + ps, Data: dir, RequestLog: io.Discard, KDF: &cheapKDF})
		if err != nil {
			t.Fatalf("after the other program stopped: %v", err)
		}
		serve(t, a)
	}
}

// A machine without an IPv6 loopback: binding ::1 fails because the address
// (EADDRNOTAVAIL) or the address family (EAFNOSUPPORT) does not exist. The
// program then runs on 127.0.0.1 alone, and answers to that address only. A
// port that is taken on ::1 is never taken for that.
func TestWithoutAnIPv6LoopbackTheProgramRunsOnIPv4Alone(t *testing.T) {
	real := listenTCP
	t.Cleanup(func() { listenTCP = real })
	var tries int
	failV6 := func(errno error) {
		tries = 0
		listenTCP = func(ip string, port int) (net.Listener, error) {
			if ip == loopbackV6 {
				tries++
				return nil, &net.OpError{Op: "listen", Net: "tcp6", Err: os.NewSyscallError("bind", errno)}
			}
			return real(ip, port)
		}
	}
	for _, errno := range []error{errAddrNotAvail, errAFNoSupport} {
		failV6(errno)
		a, err := startAt(t, "localhost:0")
		if err != nil {
			t.Fatalf("%v: %v", errno, err)
		}
		ps := strconv.Itoa(portOf(t, a))
		if len(a.listeners) != 1 || a.URL() != "http://127.0.0.1:"+ps+"/" {
			t.Fatalf("%v: %d listeners at %s", errno, len(a.listeners), a.URL())
		}
		if status, _ := get(t, "127.0.0.1:"+ps, ""); status != http.StatusOK {
			t.Fatalf("%v: 127.0.0.1: %d", errno, status)
		}
		status, msg := get(t, "127.0.0.1:"+ps, "localhost:"+ps)
		if status != http.StatusMisdirectedRequest || !strings.Contains(msg, "open http://127.0.0.1:"+ps+"/") {
			t.Fatalf("%v: the Host localhost with one address held: %d %q", errno, status, msg)
		}
	}

	// Taken is not absent: a fixed port is refused at once, port 0 looks for
	// another port a bounded number of times and then gives up.
	failV6(errAddrInUse)
	_, err := startAt(t, "localhost:0")
	if err == nil || !strings.Contains(err.Error(), "[::1]:") || !strings.Contains(err.Error(), "taken") || tries != portTries {
		t.Fatalf("::1 always taken, port 0: %d tries, %v", tries, err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, ps, _ := net.SplitHostPort(l.Addr().String())
	_ = l.Close()
	failV6(errAddrInUse)
	_, err = startAt(t, "localhost:"+ps)
	if err == nil || !strings.Contains(err.Error(), "[::1]:"+ps) || tries != 1 {
		t.Fatalf("::1 taken on a fixed port: %d tries, %v", tries, err)
	}
	// Any other failure on ::1 refuses too.
	failV6(errors.New("something else"))
	if _, err := startAt(t, "localhost:0"); err == nil {
		t.Fatal("an unknown failure on ::1 was taken for its absence")
	}
}

func TestALiteralAddressHoldsOnlyThatOne(t *testing.T) {
	a, err := startAt(t, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ps := strconv.Itoa(portOf(t, a))
	if len(a.listeners) != 1 || a.URL() != "http://127.0.0.1:"+ps+"/" {
		t.Fatalf("%d listeners at %s", len(a.listeners), a.URL())
	}
	if status, _ := get(t, "127.0.0.1:"+ps, ""); status != http.StatusOK {
		t.Fatalf("127.0.0.1: %d", status)
	}
	for _, host := range []string{"localhost:" + ps, "[::1]:" + ps} {
		status, msg := get(t, "127.0.0.1:"+ps, host)
		if status != http.StatusMisdirectedRequest || msg != "this program answers only to 127.0.0.1 on port "+ps+"; open http://127.0.0.1:"+ps+"/" {
			t.Fatalf("Host %s: %d %q", host, status, msg)
		}
	}
	if hasIPv6Loopback() {
		// ::1 is not held: another program may listen there.
		l, err := net.Listen("tcp", "[::1]:"+ps)
		if err != nil {
			t.Fatalf("[::1]:%s is held: %v", ps, err)
		}
		_ = l.Close()

		b, err := startAt(t, "[::1]:0")
		if err != nil {
			t.Fatal(err)
		}
		bs := strconv.Itoa(portOf(t, b))
		if len(b.listeners) != 1 || b.URL() != "http://[::1]:"+bs+"/" {
			t.Fatalf("%d listeners at %s", len(b.listeners), b.URL())
		}
		if status, _ := get(t, "[::1]:"+bs, ""); status != http.StatusOK {
			t.Fatalf("[::1]: %d", status)
		}
		if status, msg := get(t, "[::1]:"+bs, "localhost:"+bs); status != http.StatusMisdirectedRequest || !strings.Contains(msg, "open http://[::1]:"+bs+"/") {
			t.Fatalf("Host localhost on [::1] alone: %d %q", status, msg)
		}
	}
	for _, bad := range []string{"127.0.0.1:x", "127.0.0.1:65536", "127.0.0.1:-1", "127.0.0.1:080", "localhost:"} {
		if _, err := planListen(bad); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}

// Every listening socket is held for the program's use alone: the option is
// read back from each, and a second bind of the same address and port, plain
// or with the option that would share it, is refused, in this process and in
// another.
func TestNoOtherSocketMayBindBesideTheProgram(t *testing.T) {
	listen := "localhost:0"
	if !hasIPv6Loopback() {
		listen = "127.0.0.1:0"
	}
	a, err := startAt(t, listen)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range a.listeners {
		addr := l.Addr().String()
		raw := l.(*limitListener).Listener.(*net.TCPListener)
		sc, err := raw.SyscallConn()
		if err != nil {
			t.Fatal(err)
		}
		var held bool
		var optErr error
		if err := sc.Control(func(fd uintptr) { held, optErr = soleUse(fd) }); err != nil || optErr != nil {
			t.Fatalf("%s: %v %v", addr, err, optErr)
		}
		if !held {
			t.Errorf("%s is not held for the program's use alone", addr)
		}
		if other, err := net.Listen("tcp", addr); err == nil {
			_ = other.Close()
			t.Errorf("%s was bound a second time", addr)
		}
		if other, err := listenSharing(addr); err == nil {
			_ = other.Close()
			t.Errorf("%s was bound a second time with the option that shares it", addr)
		}
		cmd := exec.Command(os.Args[0], "-test.run=^TestBindFromAnotherProcess$", "-test.count=1")
		cmd.Env = append(os.Environ(), "CDM_BIND_ADDR="+addr)
		out, _ := cmd.CombinedOutput()
		if !strings.Contains(string(out), "refused plain") || !strings.Contains(string(out), "refused sharing") {
			t.Errorf("another process on %s: %s", addr, out)
		}
	}
}

// TestBindFromAnotherProcess is not a test of its own: the test above runs this
// test program again with CDM_BIND_ADDR set, as another program.
func TestBindFromAnotherProcess(t *testing.T) {
	addr := os.Getenv("CDM_BIND_ADDR")
	if addr == "" {
		t.Skip("only run by TestNoOtherSocketMayBindBesideTheProgram")
	}
	if l, err := net.Listen("tcp", addr); err == nil {
		_ = l.Close()
		fmt.Println("bound plain")
	} else {
		fmt.Println("refused plain")
	}
	if l, err := listenSharing(addr); err == nil {
		_ = l.Close()
		fmt.Println("bound sharing")
	} else {
		fmt.Println("refused sharing")
	}
}

// holdConn opens a connection, sends one request on it and reads the answer,
// so that the server holds the connection open and idle.
func holdConn(t *testing.T, addr string) (net.Conn, bool) {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(c, "GET /api/v1/state HTTP/1.1\r\nHost: "+addr+"\r\n\r\n"); err != nil {
		_ = c.Close()
		return nil, false
	}
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		_ = c.Close()
		return nil, false
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	_ = c.SetDeadline(time.Time{})
	return c, resp.StatusCode == http.StatusOK
}

func TestConnectionsAreBoundedOverAllAddresses(t *testing.T) {
	listen := "localhost:0"
	if !hasIPv6Loopback() {
		listen = "127.0.0.1:0"
	}
	a, err := startAt(t, listen)
	if err != nil {
		t.Fatal(err)
	}
	var addrs []string
	for _, l := range a.listeners {
		addrs = append(addrs, l.Addr().String())
	}
	var held []net.Conn
	t.Cleanup(func() {
		for _, c := range held {
			_ = c.Close()
		}
	})
	for i := range MaxConnections {
		c, ok := holdConn(t, addrs[i%len(addrs)])
		if !ok {
			t.Fatalf("connection %d was refused", i+1)
		}
		held = append(held, c)
	}
	// One more, on any address, is closed at once, without an answer.
	for _, addr := range addrs {
		start := time.Now()
		if c, ok := holdConn(t, addr); ok || c != nil {
			t.Fatalf("connection %d on %s was answered", MaxConnections+1, addr)
		}
		if took := time.Since(start); took > 2*time.Second {
			t.Fatalf("the refused connection waited %v", took)
		}
	}
	// Once one closes, a new one gets in.
	_ = held[0].Close()
	held = held[1:]
	deadline := time.Now().Add(5 * time.Second)
	for {
		c, ok := holdConn(t, addrs[0])
		if ok {
			held = append(held, c)
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no connection got in after one was closed")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
