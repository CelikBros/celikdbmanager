package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/control"
)

// The control server's own bounds, on real connections to a real Unix socket
// (the peer check is proven elsewhere; here every peer is let in): a body that
// does not arrive in time, a head past its bound, and the server's own
// messages, which go nowhere.

// socketRun is the panel way serving its control socket on a real Unix socket.
type socketRun struct {
	a      *PanelApp
	ctl    string
	cancel context.CancelFunc
	served chan error
}

// anyPeer lets every connection in: these tests are not about the peer check.
func anyPeer(net.Conn) (uint32, error) { return panelUID, nil }

func runPanelOnSockets(t *testing.T, wrap func(net.Listener) net.Listener) *socketRun {
	t.Helper()
	// A short folder: a socket's path is bounded (about 108 bytes).
	dir, err := os.MkdirTemp("", "cdm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	r := &socketRun{ctl: filepath.Join(dir, "c.sock"), served: make(chan error, 1)}
	ctlL, err := net.Listen("unix", r.ctl)
	if err != nil {
		t.Skipf("this system has no Unix sockets for the test: %v", err)
	}
	httpL, err := net.Listen("unix", filepath.Join(dir, "h.sock"))
	if err != nil {
		t.Fatal(err)
	}
	if wrap != nil {
		ctlL = wrap(ctlL)
	}
	a, err := newPanelApp(PanelConfig{}, &panelSockets{http: httpL, control: ctlL, httpWhere: "h", controlWhere: "c",
		allowed: panelUID, peerUID: anyPeer})
	if err != nil {
		t.Fatal(err)
	}
	r.a = a
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	go func() { r.served <- a.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-r.served:
		case <-time.After(30 * time.Second):
			t.Error("the panel way did not stop")
		}
	})
	return r
}

// exchange writes raw to the control socket and returns the first line of
// the answer ("" when the connection was closed without one) and how long it
// took, waiting at most wait.
func (r *socketRun) exchange(t *testing.T, raw string, wait time.Duration) (string, time.Duration) {
	t.Helper()
	c, err := net.Dial("unix", r.ctl)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	start := time.Now()
	if _, err := io.WriteString(c, raw); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(wait))
	line, err := bufio.NewReader(c).ReadString('\n')
	took := time.Since(start)
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		t.Fatalf("nothing came back within %v: neither an answer nor the end of the connection", wait)
	}
	return strings.TrimSpace(line), took
}

func aboutRequest(extra string, length int, body string) string {
	return "POST " + control.PathAbout + " HTTP/1.1\r\nHost: control\r\nContent-Type: application/json\r\n" + extra +
		"Content-Length: " + itoa(length) + "\r\n\r\n" + body
}

// A body that does not arrive is answered (or its connection cut) once the
// control server's read limit is past, not waited for.
func TestTheControlSocketDoesNotWaitForABodyThatDoesNotArrive(t *testing.T) {
	old := controlReadTimeout
	controlReadTimeout = 400 * time.Millisecond
	t.Cleanup(func() { controlReadTimeout = old })
	r := runPanelOnSockets(t, nil)

	if line, _ := r.exchange(t, aboutRequest("", 2, "{}"), 5*time.Second); !strings.HasPrefix(line, "HTTP/1.1 200") {
		t.Fatalf("a whole request: %q", line)
	}
	// Ten bytes announced, one sent, and nothing more.
	line, took := r.exchange(t, aboutRequest("", 10, "{"), 5*time.Second)
	if took < controlReadTimeout-50*time.Millisecond || took > controlReadTimeout+2*time.Second {
		t.Fatalf("the unfinished body was answered after %v; the limit is %v", took, controlReadTimeout)
	}
	if line != "" && !strings.HasPrefix(line, "HTTP/1.1 408") {
		t.Fatalf("the unfinished body: %q", line)
	}
	t.Logf("a body that did not arrive: %q after %v", line, took)
}

// A head past the control server's bound is refused; a head well under it
// is read.
func TestTheControlSocketRefusesAHeadPastItsBound(t *testing.T) {
	r := runPanelOnSockets(t, nil)
	small := "X-Pad: " + strings.Repeat("a", controlMaxHeaderBytes/4) + "\r\n"
	if line, _ := r.exchange(t, aboutRequest(small, 2, "{}"), 5*time.Second); !strings.HasPrefix(line, "HTTP/1.1 200") {
		t.Fatalf("a head of a quarter of the bound: %q", line)
	}
	// Past the bound and the server's own slack (4 KiB), well under the
	// default bound of 1 MiB that holds without one.
	big := "X-Pad: " + strings.Repeat("a", 4*controlMaxHeaderBytes) + "\r\n"
	if line, _ := r.exchange(t, aboutRequest(big, 2, "{}"), 5*time.Second); !strings.HasPrefix(line, "HTTP/1.1 431") {
		t.Fatalf("a head of four times the bound: %q", line)
	}
}

// flakyListener fails its first Accept as a listener out of descriptors does,
// with an error the server retries after and reports in its own log.
type flakyListener struct {
	net.Listener
	failed atomic.Bool
}

type outOfDescriptors struct{}

func (outOfDescriptors) Error() string   { return "accept: too many open files" }
func (outOfDescriptors) Timeout() bool   { return false }
func (outOfDescriptors) Temporary() bool { return true }

func (l *flakyListener) Accept() (net.Conn, error) {
	if l.failed.CompareAndSwap(false, true) {
		return nil, outOfDescriptors{}
	}
	return l.Listener.Accept()
}

// lockedBuffer is a buffer the logger and the test share.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *lockedBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *lockedBuffer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

// The control server's own messages are written nowhere: an HTTP server
// without a log of its own writes them through the process's standard logger,
// to standard error. Here that logger writes to a buffer the test reads, and
// the server is made to have something to say (an Accept that fails as one
// does when the process is out of descriptors).
func TestTheControlServerWritesNothingToStandardError(t *testing.T) {
	var out lockedBuffer
	oldOut, oldFlags := log.Writer(), log.Flags()
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(oldOut); log.SetFlags(oldFlags) })
	fl := &flakyListener{}
	r := runPanelOnSockets(t, func(l net.Listener) net.Listener { fl.Listener = l; return fl })
	if line, _ := r.exchange(t, aboutRequest("", 2, "{}"), 10*time.Second); !strings.HasPrefix(line, "HTTP/1.1 200") {
		t.Fatalf("after the failed accept: %q", line)
	}
	if !fl.failed.Load() {
		t.Fatal("the failing accept was not reached")
	}
	if got := out.String(); strings.Contains(got, "too many open files") || strings.Contains(got, "http:") {
		t.Fatalf("the control server wrote to the standard logger: %q", got)
	}
}

// fakeClock is the registry's clock, moved by the test.
type fakeClock struct{ offset atomic.Int64 }

func (c *fakeClock) now() time.Time { return time.Now().Add(time.Duration(c.offset.Load())) }

// closeRecorder stands for the work attached to a sign-in (its engine
// sessions and consoles): it records that it was closed.
type closeRecorder struct{ closed atomic.Bool }

func (c *closeRecorder) Close() error { c.closed.Store(true); return nil }

// An idle sign-in is ended by the panel way's own sweep, with no request at
// all: its work is closed (its engine sessions with it) and its connection's
// password can no longer be had. Without the sweep it would end only when a
// request came for it.
func TestTheSweepEndsAnIdleSigninWithoutAnyRequest(t *testing.T) {
	clock := &fakeClock{}
	oldClock, oldEvery := panelClock, panelSweepEvery
	panelClock, panelSweepEvery = clock.now, 20*time.Millisecond
	t.Cleanup(func() { panelClock, panelSweepEvery = oldClock, oldEvery })
	r := runPanelInMemory(t)

	binding := newBindingText(t)
	status, out := r.control(control.PathRegister, panelRegistration(binding, "ada"))
	if status != 201 {
		t.Fatalf("register: %d %v", status, out)
	}
	id := out["connection"].(string)
	raw, err := base64.RawURLEncoding.DecodeString(binding)
	if err != nil {
		t.Fatal(err)
	}
	si := r.a.reg.Lookup(raw)
	if si == nil {
		t.Fatal("the sign-in is not in the registry")
	}
	work := &closeRecorder{}
	if si.Attach(work) == nil {
		t.Fatal("the work could not be attached")
	}
	if _, _, err := si.Resolve(id); err != nil {
		t.Fatalf("the live sign-in's connection: %v", err)
	}
	// Some sweeps pass while it is within its idle limit (600 seconds).
	time.Sleep(200 * time.Millisecond)
	if si.Ended() || work.closed.Load() {
		t.Fatal("a sign-in within its limits was ended")
	}
	// Past the limit, nothing is asked: the sweep alone ends it.
	clock.offset.Store(int64(11 * time.Minute))
	if !waitUntil(5*time.Second, func() bool { return si.Ended() && work.closed.Load() }) {
		t.Fatalf("the idle sign-in was not ended by the sweep: ended %v, work closed %v", si.Ended(), work.closed.Load())
	}
	if _, secrets, err := si.Resolve(id); err == nil || secrets != nil {
		t.Fatalf("the ended sign-in still gives its connection: %v", err)
	}
	if n := r.a.reg.About().Signins; n != 0 {
		t.Fatalf("%d sign-ins after the sweep", n)
	}
}

func waitUntil(d time.Duration, ok func() bool) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if ok() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return ok()
}
