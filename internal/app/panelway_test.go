package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/control"
	"github.com/CelikBros/celikdbmanager/internal/core/httpapi"
	"github.com/CelikBros/celikdbmanager/internal/product"
)

// These tests run the panel way's wiring on every system, over connections in
// memory whose peer the test names: the peer check's logic, the two servers,
// the control API and the HTTP side over one registry, and the stop. The real
// sockets and the real peer check are proven on Linux in the lab
// (panelway_lab_linux_test.go).

// noUID marks a connection whose peer's user id cannot be read.
const noUID = ^uint32(0)

// peerConn is the server's end of a connection in memory, with the user id the
// test gave its peer, and a count of what the server did with it.
type peerConn struct {
	net.Conn
	uid    uint32
	reads  atomic.Int64
	writes atomic.Int64
	closed atomic.Bool
}

func (c *peerConn) Read(p []byte) (int, error) {
	c.reads.Add(1)
	return c.Conn.Read(p)
}

func (c *peerConn) Write(p []byte) (int, error) {
	c.writes.Add(1)
	return c.Conn.Write(p)
}

func (c *peerConn) Close() error {
	c.closed.Store(true)
	return c.Conn.Close()
}

func fakePeerUID(c net.Conn) (uint32, error) {
	pc, ok := c.(*peerConn)
	if !ok || pc.uid == noUID {
		// The allowed id with the error: only the error may keep it out.
		return panelUID, errors.New("the peer cannot be told")
	}
	return pc.uid, nil
}

// memListener is a listener whose connections the test makes with dial.
type memListener struct {
	conns  chan net.Conn
	done   chan struct{}
	once   sync.Once
	closed atomic.Bool
}

func newMemListener() *memListener {
	return &memListener{conns: make(chan net.Conn), done: make(chan struct{})}
}

func (l *memListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *memListener) Close() error {
	l.once.Do(func() { l.closed.Store(true); close(l.done) })
	return nil
}

func (l *memListener) Addr() net.Addr { return &net.UnixAddr{Name: "mem", Net: "unix"} }

// dial makes a connection whose peer is uid, and returns the client's end
// and the server's.
func (l *memListener) dial(uid uint32) (net.Conn, *peerConn, error) {
	client, server := net.Pipe()
	pc := &peerConn{Conn: server, uid: uid}
	select {
	case l.conns <- pc:
		return client, pc, nil
	case <-l.done:
		return nil, nil, net.ErrClosed
	}
}

// client is an HTTP client over l whose connections come from uid.
func (l *memListener) client(uid uint32) *http.Client {
	return &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			c, _, err := l.dial(uid)
			return c, err
		},
	}}
}

const panelUID = 4321

// The peer check: a connection from the allowed user id is handed to the
// server; one from any other user id, or whose peer cannot be told, is closed
// and nothing of it is read or written; the next connection is waited for.
func TestThePeerCheckLetsInTheAllowedUserOnly(t *testing.T) {
	inner := newMemListener()
	l := &peerListener{Listener: inner, allowed: panelUID, peerUID: fakePeerUID, slots: make(connSlots, 2)}
	accepted := make(chan net.Conn, 8)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				close(accepted)
				return
			}
			accepted <- c
		}
	}()
	for _, uid := range []uint32{0, panelUID + 1, panelUID - 1, noUID, 65534} {
		client, server, err := inner.dial(uid)
		if err != nil {
			t.Fatal(err)
		}
		// The client sends a request, which nothing reads.
		go func() { _, _ = io.WriteString(client, "POST /v1/end-all HTTP/1.1\r\nHost: x\r\n\r\n") }()
		buf := make([]byte, 1)
		_ = client.SetReadDeadline(time.Now().Add(5 * time.Second))
		if n, err := client.Read(buf); n != 0 || err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("uid %d: the client read %d bytes (%v)", uid, n, err)
		}
		if !server.closed.Load() || server.reads.Load() != 0 || server.writes.Load() != 0 {
			t.Fatalf("uid %d: closed %v, %d reads, %d writes", uid, server.closed.Load(), server.reads.Load(), server.writes.Load())
		}
		select {
		case c := <-accepted:
			t.Fatalf("uid %d: a connection was handed to the server: %v", uid, c)
		default:
		}
	}
	_, server, err := inner.dial(panelUID)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case c := <-accepted:
		if c.(*slotConn).Conn != server || server.closed.Load() {
			t.Fatal("another connection was handed over")
		}
		_ = c.Close()
	case <-time.After(5 * time.Second):
		t.Fatal("the allowed user's connection was not handed over")
	}
	// Past its slots, an allowed connection is closed too.
	var held []net.Conn
	for range 2 {
		if _, _, err := inner.dial(panelUID); err != nil {
			t.Fatal(err)
		}
		held = append(held, <-accepted)
	}
	_, extra, err := inner.dial(panelUID)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !extra.closed.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !extra.closed.Load() || extra.reads.Load() != 0 {
		t.Fatal("a connection past the slots was kept")
	}
	for _, c := range held {
		_ = c.Close()
	}
	_ = inner.Close()
	if _, ok := <-accepted; ok {
		t.Fatal("a connection after the close")
	}
}

func TestThePanelWayNeedsTheAllowedUser(t *testing.T) {
	_, err := NewPanel(PanelConfig{HTTPSocket: "h.sock", ControlSocket: "c.sock"})
	if err == nil || !strings.Contains(err.Error(), "-panel-user") || !strings.Contains(err.Error(), product.Name) ||
		strings.Count(err.Error(), ". ") > 0 {
		t.Fatalf("without the allowed user: %v", err)
	}
}

// panelRun is the panel way served over two listeners in memory.
type panelRun struct {
	t               *testing.T
	a               *PanelApp
	httpL, ctlL     *memListener
	cancel          context.CancelFunc
	served          chan error
	panel, stranger *http.Client
}

func runPanelInMemory(t *testing.T) *panelRun {
	t.Helper()
	r := &panelRun{t: t, httpL: newMemListener(), ctlL: newMemListener(), served: make(chan error, 1)}
	a, err := newPanelApp(PanelConfig{}, &panelSockets{http: r.httpL, control: r.ctlL, httpWhere: "at h", controlWhere: "at c",
		allowed: panelUID, peerUID: fakePeerUID})
	if err != nil {
		t.Fatal(err)
	}
	// These tests are about the sockets, the stop and the two servers over
	// one registry, with no database to sign in to: here a registration
	// does not sign in (TestARegistrationSignsInBeforeItIsAnswered, and the
	// lab's tests, sign in).
	if !signInAtRegistration(t) {
		a.reg.SetSignIn(nil)
	}
	r.a = a
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	go func() { r.served <- a.Serve(ctx) }()
	t.Cleanup(func() { r.stop() })
	return r
}

func (r *panelRun) stop() error {
	r.cancel()
	select {
	case err, ok := <-r.served:
		if ok {
			close(r.served)
		}
		return err
	case <-time.After(30 * time.Second):
		r.t.Fatal("the panel way did not stop")
		return nil
	}
}

// control posts to the control API from the allowed user.
func (r *panelRun) control(path string, body any) (int, map[string]any) {
	r.t.Helper()
	data, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, "http://control"+path, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.ctlL.client(panelUID).Do(req)
	if err != nil {
		r.t.Fatalf("%s: %v", path, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		r.t.Fatalf("%s: %v", path, err)
	}
	return resp.StatusCode, out
}

// get asks the HTTP side, as the panel's door does, for a sign-in's binding.
func (r *panelRun) get(path, binding string) (int, []byte) {
	r.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:9"+path, nil)
	req.Header.Set(httpapi.BindingHeader, binding)
	resp, err := r.httpL.client(panelUID).Do(req)
	if err != nil {
		r.t.Fatalf("%s: %v", path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, data
}

func newBindingText(t *testing.T) string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func panelRegistration(binding, user string) map[string]any {
	return map[string]any{
		"binding": binding, "panel_session": "ps-" + user, "account": "acct-" + user,
		"origin": "http://127.0.0.1:9", "return_link": "https://panel.example/" + user, "language": "en",
		"idle": 600, "life": 3600, "driver": "postgresql",
		"values":  map[string]string{"via": "network", "host": "127.0.0.1", "port": "5432", "tls": "encrypt", "user": user, "database": "postgres"},
		"secrets": map[string]string{"password": "panel-test-Pw-5512"},
		// The databases the sign-in may reach: the one the values name, and
		// the one the lab's tests make (panelDatabase on the lab).
		"databases": []string{"postgres", "cdmtest_app"},
	}
}

// The two servers over one registry: a sign-in registered on the control
// socket is the HTTP side's at once, and ends for it when the control socket
// ends it. Nothing answered holds the password or the binding.
func TestTheControlSocketAndTheHTTPSocketShareTheSignins(t *testing.T) {
	r := runPanelInMemory(t)
	var announced bytes.Buffer
	r.a.Announce(&announced)
	if !strings.Contains(announced.String(), "only user id 4321 may connect") || !strings.Contains(announced.String(), "the HTTP socket at h") {
		t.Fatalf("announced %q", announced.String())
	}
	binding := newBindingText(t)
	status, reg := r.control(control.PathRegister, panelRegistration(binding, "ada"))
	if status != http.StatusCreated || reg["connection"] == "" {
		t.Fatalf("register: %d %v", status, reg)
	}
	status, body := r.get("/api/v1/connections", binding)
	if status != http.StatusOK || !strings.Contains(string(body), reg["connection"].(string)) {
		t.Fatalf("the HTTP side's list: %d %s", status, body)
	}
	if strings.Contains(string(body), "panel-test-Pw-5512") || strings.Contains(string(body), binding) {
		t.Fatalf("a secret in an answer: %s", body)
	}
	status, about := r.control(control.PathAbout, map[string]any{})
	if status != http.StatusOK || about["signins"] != float64(1) || about["product"] != product.Name {
		t.Fatalf("about: %d %v", status, about)
	}
	if status, out := r.control(control.PathEnd, map[string]any{"binding": binding}); status != http.StatusOK || out["ended"] != float64(1) {
		t.Fatalf("end: %d %v", status, out)
	}
	if status, body := r.get("/api/v1/connections", binding); status != http.StatusUnauthorized {
		t.Fatalf("after the end: %d %s", status, body)
	}
	// Another account reaches neither socket.
	if _, err := r.ctlL.client(panelUID+1).Post("http://control"+control.PathAbout, "application/json", strings.NewReader("{}")); err == nil {
		t.Fatal("another account was answered on the control socket")
	}
	if _, err := r.httpL.client(0).Get("http://127.0.0.1:9/api/v1/state"); err == nil {
		t.Fatal("root was answered on the HTTP socket")
	}
}

// The stop: both sockets stop accepting, every sign-in ends, and a
// registration that was under way when the stop began is ended once it is
// answered, so that nothing outlives the program's stop.
func TestTheStopEndsEverySigninEvenOneRegisteredDuringIt(t *testing.T) {
	r := runPanelInMemory(t)
	status, _ := r.control(control.PathRegister, panelRegistration(newBindingText(t), "ada"))
	if status != http.StatusCreated {
		t.Fatal(status)
	}
	// A registration whose body is still on its way when the stop begins.
	conn, _, err := r.ctlL.dial(panelUID)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(panelRegistration(newBindingText(t), "bob"))
	head := "POST " + control.PathRegister + " HTTP/1.1\r\nHost: control\r\nContent-Type: application/json\r\nContent-Length: " +
		itoa(len(data)) + "\r\n\r\n"
	answer := make(chan string, 1)
	go func() {
		all, _ := io.ReadAll(conn)
		answer <- string(all)
	}()
	if _, err := io.WriteString(conn, head+string(data[:10])); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	stopped := make(chan error, 1)
	go func() { stopped <- r.stop() }()
	// Once both sockets are closed, the first end of every sign-in is past.
	deadline := time.Now().Add(10 * time.Second)
	for !(r.httpL.closed.Load() && r.ctlL.closed.Load()) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	if _, err := io.WriteString(conn, string(data[10:])); err != nil {
		t.Fatal(err)
	}
	if err := <-stopped; err != nil {
		t.Fatalf("serve: %v", err)
	}
	if got := <-answer; !strings.Contains(got, "201 Created") {
		t.Fatalf("the registration under way: %q", got)
	}
	if about := r.a.reg.About(); about.Signins != 0 {
		t.Fatalf("%d sign-ins outlive the stop", about.Signins)
	}
	if _, _, err := r.httpL.dial(panelUID); err == nil {
		t.Fatal("the HTTP socket accepts after the stop")
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
