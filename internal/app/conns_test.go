//go:build windows || unix

package app

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
)

// inUse is the memory the process holds for its heap and its goroutines'
// stacks, after a collection.
func inUse() uint64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapInuse + m.StackInuse
}

// peakInUse samples inUse every few milliseconds until stop is closed, and
// returns the largest value seen.
func peakInUse(stop <-chan struct{}) <-chan uint64 {
	out := make(chan uint64, 1)
	go func() {
		var peak uint64
		for {
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			peak = max(peak, m.HeapInuse+m.StackInuse)
			select {
			case <-stop:
				out <- peak
				return
			case <-time.After(2 * time.Millisecond):
			}
		}
	}()
	return out
}

// maxHeldBytes is what the program may hold for MaxConnections connections
// that each send a head of nearly maxHeaderBytes: 128 heads of nearly 1 MiB are
// 128 MiB of their own, and Go's server keeps a head in a buffer that grows by
// doubling while it arrives, then copies it into the request's header and the
// program parses its cookies.
const maxHeldBytes = 4 * MaxConnections * maxHeaderBytes

// The reviewer held 15,649 idle connections, which cost 414 MB. The program
// now holds at most MaxConnections. Each of them sends nearly the largest head
// the server reads, filled with sign-in cookies, first stopping before its end
// (the most a connection can make the server keep while it waits), then ending
// it, so that 128 requests with such heads are answered at once. The peak of
// what the program holds is measured through both, and stated.
func TestTheMostConnectionsHoldBoundedMemory(t *testing.T) {
	a, err := startAt(t, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := a.listeners[0].Addr().String()
	// Sign-in cookies of the size a browser keeps (4096 bytes of name and
	// value), as many as fit.
	value := strings.Repeat("v", 4096-len(standalone.SessionCookie))
	var cookies strings.Builder
	for cookies.Len()+len(value)+64 < maxHeaderBytes-2048 {
		if cookies.Len() > 0 {
			cookies.WriteString("; ")
		}
		cookies.WriteString(standalone.SessionCookie + "=" + value)
	}
	head := "GET /api/v1/state HTTP/1.1\r\nHost: " + addr + "\r\nX-CDM-Key: x\r\nCookie: " + cookies.String() + "\r\n"
	if len(head) > maxHeaderBytes {
		t.Fatalf("a head of %d bytes", len(head))
	}
	runtime.GC()
	before := inUse()
	stop := make(chan struct{})
	peak := peakInUse(stop)
	var held []net.Conn
	t.Cleanup(func() {
		for _, c := range held {
			_ = c.Close()
		}
	})
	// Four times as many as are held: the others are closed at once.
	for range 4 * MaxConnections {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
		_ = c.SetWriteDeadline(time.Now().Add(10 * time.Second))
		_, _ = io.WriteString(c, head)
	}
	// Let the server read what it was sent.
	time.Sleep(time.Second)
	waiting := int64(inUse()) - int64(before)
	// Now every head ends, and the requests are answered together.
	var answered sync.WaitGroup
	var ok atomic.Int32
	for _, c := range held {
		answered.Add(1)
		go func() {
			defer answered.Done()
			_ = c.SetDeadline(time.Now().Add(20 * time.Second))
			if _, err := io.WriteString(c, "\r\n"); err != nil {
				return
			}
			resp, err := http.ReadResponse(bufio.NewReader(c), nil)
			if err != nil {
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ok.Add(1)
			}
		}()
	}
	answered.Wait()
	close(stop)
	grown := int64(<-peak) - int64(before)
	t.Logf("%d connections, each with a head of %d KiB (%d cookies of 4096 bytes): %d MiB held while the heads were not ended, a peak of %d MiB (%d KiB a connection) with all of them answered at once; %d answered 200",
		MaxConnections, len(head)>>10, strings.Count(head, "; ")+1, waiting>>20, grown>>20, grown/MaxConnections>>10, ok.Load())
	if ok.Load() != MaxConnections {
		t.Fatalf("%d of %d requests answered", ok.Load(), MaxConnections)
	}
	if grown > maxHeldBytes {
		t.Fatalf("the connections held %d MiB, more than %d MiB", grown>>20, maxHeldBytes>>20)
	}
}

// The server's idle and header timeouts bound the time between requests and
// for a request's head, never a request that runs: one that takes far longer
// than both is answered whole, its context alive to the end.
func TestARequestLongerThanTheServersTimeoutsIsNotCut(t *testing.T) {
	if headerTimeout != 10*time.Second || idleTimeout != 30*time.Second || maxHeaderBytes != 1<<20 || MaxConnections != 128 {
		t.Fatalf("the server's limits: head %v, idle %v, head size %d, connections %d", headerTimeout, idleTimeout, maxHeaderBytes, MaxConnections)
	}
	oldHeader, oldIdle := headerTimeout, idleTimeout
	headerTimeout, idleTimeout = 200*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { headerTimeout, idleTimeout = oldHeader, oldIdle })
	a, err := New(Config{Listen: "127.0.0.1:0", Data: t.TempDir() + "/data", RequestLog: io.Discard, KDF: &cheapKDF})
	if err != nil {
		t.Fatal(err)
	}
	if a.server.ReadHeaderTimeout != 200*time.Millisecond || a.server.IdleTimeout != 200*time.Millisecond ||
		a.server.MaxHeaderBytes != 1<<20 || a.server.ReadTimeout != 0 || a.server.WriteTimeout != 0 {
		t.Fatalf("the server's limits: %+v", a.server)
	}
	inner := a.server.Handler
	a.server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/slow" {
			inner.ServeHTTP(w, r)
			return
		}
		select {
		case <-r.Context().Done():
			w.WriteHeader(http.StatusServiceUnavailable)
		case <-time.After(1500 * time.Millisecond):
			_, _ = io.WriteString(w, "done")
		}
	})
	serve(t, a)
	addr := a.listeners[0].Addr().String()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r := bufio.NewReader(c)
	for i := range 2 {
		start := time.Now()
		_, _ = io.WriteString(c, "GET /slow HTTP/1.1\r\nHost: "+addr+"\r\n\r\n")
		_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
		resp, err := http.ReadResponse(r, nil)
		if err != nil {
			t.Fatalf("request %d: %v", i+1, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || string(body) != "done" || time.Since(start) < 1500*time.Millisecond {
			t.Fatalf("request %d: %d %q after %v", i+1, resp.StatusCode, body, time.Since(start))
		}
	}
	// Idle past the idle timeout, the connection is given up.
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := r.ReadByte(); err == nil {
		t.Fatal("an idle connection was kept past the idle timeout")
	}
}

// The fifth review's attack: each of the program's connections sends requests,
// one after the other, and never reads an answer (the review sent 400 a
// connection; here they come in batches of 400 until the server stops taking
// them, because a system with large buffers, Linux among them, takes 400
// answers whole, and the connection then merely waits for the idle timeout).
// The answers fill the system's buffers, the server's next write waits, and
// without a bound it would wait for ever, the connection held and the person
// kept out. Each write has a bound (httpapi's writeWait, shortened here to one
// second), after which the connection is closed, so a new connection is served
// soon after the attack stops being read, and long before the idle timeout (30
// seconds, which does not apply while an answer is being written) could have
// freed one. Two cases: plain requests, and requests with a body that ask for
// the interim answer "100 Continue", the server's own write before the answer.
func TestClientsThatNeverReadDoNotHoldTheConnectionsForEver(t *testing.T) {
	old := writeWait
	writeWait = time.Second
	t.Cleanup(func() { writeWait = old })
	small := net.Dialer{Control: func(_, _ string, c syscall.RawConn) error {
		var err error
		if cerr := c.Control(func(fd uintptr) { err = setReceiveBuffer(fd, 4096) }); cerr != nil {
			return cerr
		}
		return err
	}}
	for name, request := range map[string]string{
		"plain requests": "GET / HTTP/1.1\r\nHost: %s\r\n\r\n",
		"interim answers": "POST /api/v1/sign-out HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nX-CDM-Request: 1\r\n" +
			"Expect: 100-continue\r\nContent-Length: 2\r\n\r\n{}",
	} {
		t.Run(name, func(t *testing.T) {
			a, err := startAt(t, "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			addr := a.listeners[0].Addr().String()
			requests := strings.Repeat(fmt.Sprintf(request, addr), 400)
			var held []net.Conn
			var sending sync.WaitGroup
			t.Cleanup(func() {
				for _, c := range held {
					_ = c.Close()
				}
				sending.Wait()
			})
			for range MaxConnections {
				// A small receive buffer, set before the connection is
				// made (so that the system does not grow it), makes the
				// answers fill the buffers soon.
				c, err := small.Dial("tcp", addr)
				if err != nil {
					t.Fatal(err)
				}
				held = append(held, c)
				sending.Add(1)
				go func() {
					defer sending.Done()
					_ = c.SetWriteDeadline(time.Now().Add(30 * time.Second))
					for {
						if _, err := io.WriteString(c, requests); err != nil {
							return
						}
					}
				}()
			}
			// While the attack holds every connection, one more is closed at
			// once.
			time.Sleep(300 * time.Millisecond)
			start := time.Now()
			if c, ok := holdConn(t, addr); ok || c != nil {
				t.Fatal("a connection beyond the attack's was served: the attack holds nothing, the test proves nothing")
			}
			for {
				c, ok := holdConn(t, addr)
				if ok {
					_ = c.Close()
					break
				}
				if time.Since(start) > 15*time.Second {
					t.Fatalf("no new connection was served %v after the attack began", time.Since(start))
				}
				time.Sleep(100 * time.Millisecond)
			}
			served := time.Since(start)
			// And every one of the attack's connections is closed by the
			// server in the end, not only some: the attack still holds
			// its side of each open.
			slots := a.listeners[0].(*limitListener).slots
			for len(slots) != 0 {
				if time.Since(start) > 20*time.Second {
					t.Fatalf("%d of the attack's connections still held %v after it began", len(slots), time.Since(start))
				}
				time.Sleep(50 * time.Millisecond)
			}
			t.Logf("a new connection was served %v after the attack held all %d; all of them were closed after %v",
				served.Round(time.Millisecond), MaxConnections, time.Since(start).Round(time.Millisecond))
		})
	}
}

// slowLog is a request log output that takes 100 ms for each write.
type slowLog struct {
	mu    sync.Mutex
	lines int
}

func (l *slowLog) Write(p []byte) (int, error) {
	time.Sleep(100 * time.Millisecond)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines += strings.Count(string(p), "\n")
	return len(p), nil
}

func (l *slowLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lines
}

// The request log is written by a goroutine of its own, so that no request
// waits for it. When the program stops, the lines still queued are written
// before Serve returns, and nothing is written after.
func TestStoppingTheProgramWritesTheQueuedRequestLines(t *testing.T) {
	out := &slowLog{}
	a, err := New(Config{Listen: "127.0.0.1:0", Data: filepath.Join(t.TempDir(), "data"), RequestLog: out, KDF: &cheapKDF})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Serve(ctx) }()
	base := strings.TrimSuffix(a.URL(), "/")
	start := time.Now()
	for range 5 {
		resp, err := http.Get(base + "/api/v1/state")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	if took := time.Since(start); took > 400*time.Millisecond {
		t.Fatalf("5 requests took %v: they waited for the log", took)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := out.count(); n != 5 {
		t.Fatalf("%d of 5 lines written when the program had stopped", n)
	}
	time.Sleep(300 * time.Millisecond)
	if n := out.count(); n != 5 {
		t.Fatalf("%d lines written after the program stopped", n)
	}
}
