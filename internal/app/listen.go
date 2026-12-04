package app

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/CelikBros/celikdbmanager/internal/product"
)

// The program listens on this computer's own loopback addresses only, and holds
// them so that no other account can answer in its place.
//
// A browser asked for http://localhost:P/ resolves "localhost" to both ::1 and
// 127.0.0.1 and tries ::1 first. Any account of the machine may listen on
// [::1]:P while the program holds only 127.0.0.1:P, and would then receive the
// person's requests and answer them as this program. So, unless one literal
// address is asked for, the program holds the port on both loopback addresses
// and answers on both; the name "localhost" is never resolved, it stands for
// the two. Where the machine has no IPv6 loopback at all (binding ::1 fails
// because the address family or the address does not exist), nobody can listen
// there either, and the program runs on 127.0.0.1 alone; where ::1 exists but
// the port is taken there, the program refuses to start and says which address
// is taken.
//
// The Host header "localhost" is accepted only when both addresses are held
// (see hostsFor): with one address held, the other may belong to somebody else,
// and a browser sent to "localhost" may already have been answered there.

// loopbackV4 and loopbackV6 are the two loopback addresses.
const (
	loopbackV4 = "127.0.0.1"
	loopbackV6 = "::1"
)

// MaxConnections is the most connections the program holds open at a time, on
// all its addresses together. One more is closed as soon as it is accepted,
// not queued. Each connection costs memory (the reviewer measured about 27 KB
// for an idle one, 15,649 of them took 414 MB), so without a bound any account
// of the machine could use up the program's memory.
//
// What remains: while another account holds all 128 connections, the person's
// browser cannot connect either; that ends when the flood ends. Each way of
// holding a connection is bounded in time: a head that does not arrive by the
// server's header timeout (10 seconds), a body by the API's body timeout (10
// seconds), a pause between requests by the idle timeout (30 seconds), and an
// answer the client does not read by the API's bound on each write (10 seconds,
// httpapi's writeWait), after which the connection is closed; a request at work
// is bounded by its own limits (a statement's time limit). A connection that
// keeps sending requests and reading their answers is a client being served,
// and holds its place as long as it does.
const MaxConnections = 128

// listenPlan is what the -listen address asks for.
type listenPlan struct {
	// both: hold 127.0.0.1 and ::1 (the host part was "localhost").
	both bool
	// ip is the one literal address to hold when both is false.
	ip   string
	port int
}

// planListen reads an address given to -listen (see CheckListen).
func planListen(addr string) (listenPlan, error) {
	host, port, err := CheckListen(addr)
	if err != nil {
		return listenPlan{}, err
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 0 || n > 65535 || strconv.Itoa(n) != port {
		return listenPlan{}, fmt.Errorf("%s needs a port number from 0 to 65535, so %q is refused", product.Name, addr)
	}
	if strings.EqualFold(host, "localhost") {
		return listenPlan{both: true, port: n}, nil
	}
	return listenPlan{ip: host, port: n}, nil
}

// listenTCP opens one listening socket on a literal loopback address, with the
// socket options of listenControl. Tests replace it.
var listenTCP = func(ip string, port int) (net.Listener, error) {
	network := "tcp4"
	if ip == loopbackV6 {
		network = "tcp6"
	}
	lc := net.ListenConfig{Control: listenControl}
	return lc.Listen(context.Background(), network, net.JoinHostPort(ip, strconv.Itoa(port)))
}

// listenControl sets the options of a listening socket before it is bound
// (see listenControlFD in the system's own file).
func listenControl(_, _ string, c syscall.RawConn) error {
	var err error
	if cerr := c.Control(func(fd uintptr) { err = listenControlFD(fd) }); cerr != nil {
		return cerr
	}
	return err
}

// errAddrTaken says that a loopback address and port is taken by another
// program.
func errAddrTaken(ip string, port int, err error) error {
	return fmt.Errorf("%s cannot start: the address %s is taken by another program or reserved by the system (%v); "+
		"stop that program, or give -listen another port", product.Name, net.JoinHostPort(ip, strconv.Itoa(port)), err)
}

func errCannotListen(ip string, port int, err error) error {
	return fmt.Errorf("%s cannot listen on %s: %w", product.Name, net.JoinHostPort(ip, strconv.Itoa(port)), err)
}

// refusal turns an error of listening into the program's message.
func refusal(ip string, port int, err error) error {
	if addrTaken(err) {
		return errAddrTaken(ip, port, err)
	}
	return errCannotListen(ip, port, err)
}

// portTries bounds how often a free port is looked for when port 0 is asked
// for with both addresses: the port the system gives on 127.0.0.1 may be taken
// on ::1.
const portTries = 20

// hold opens the listeners a plan asks for: one, or one on each loopback
// address on the same port. When it fails, nothing it opened stays open.
func hold(p listenPlan) ([]net.Listener, error) {
	if !p.both {
		l, err := listenTCP(p.ip, p.port)
		if err != nil {
			return nil, refusal(p.ip, p.port, err)
		}
		return []net.Listener{l}, nil
	}
	for try := 1; ; try++ {
		v4, err := listenTCP(loopbackV4, p.port)
		if err != nil {
			return nil, refusal(loopbackV4, p.port, err)
		}
		port := v4.Addr().(*net.TCPAddr).Port
		v6, err := listenTCP(loopbackV6, port)
		switch {
		case err == nil:
			return []net.Listener{v4, v6}, nil
		case addrAbsent(err):
			// No IPv6 loopback on this machine: nobody can listen there.
			return []net.Listener{v4}, nil
		}
		_ = v4.Close()
		if p.port == 0 && addrTaken(err) && try < portTries {
			continue
		}
		return nil, refusal(loopbackV6, port, err)
	}
}

// hostsFor returns the Host names the program answers to for the addresses it
// holds, the literal address to tell the person first.
func hostsFor(listeners []net.Listener) []string {
	var v4, v6 bool
	for _, l := range listeners {
		ip := l.Addr().(*net.TCPAddr).IP
		v4 = v4 || ip.Equal(net.ParseIP(loopbackV4))
		v6 = v6 || ip.Equal(net.ParseIP(loopbackV6))
	}
	switch {
	case v4 && v6:
		return []string{loopbackV4, loopbackV6, "localhost"}
	case v4:
		return []string{loopbackV4}
	default:
		return []string{loopbackV6}
	}
}

// connSlots holds one token for each connection open on any of the program's
// listeners.
type connSlots chan struct{}

// limitListener accepts a connection only while a slot is free; one more is
// closed at once (see MaxConnections).
type limitListener struct {
	net.Listener
	slots connSlots
}

func (l *limitListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		select {
		case l.slots <- struct{}{}:
			return &slotConn{Conn: c, slots: l.slots}, nil
		default:
			_ = c.Close()
		}
	}
}

// slotConn gives its slot back when it is closed.
type slotConn struct {
	net.Conn
	slots connSlots
	once  sync.Once
}

func (c *slotConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { <-c.slots })
	return err
}
