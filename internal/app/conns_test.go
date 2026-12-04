//go:build windows || unix

package app

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"runtime"
	"strings"
	"testing"
	"time"
)

// inUse is the memory the process holds for its heap and its goroutines'
// stacks, after a collection.
func inUse() uint64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapInuse + m.StackInuse
}

// maxHeldBytes is what the program may hold for MaxConnections connections
// that each sent all but the end of the largest head it reads: 128 heads of
// nearly 64 KiB are 8 MiB of their own.
const maxHeldBytes = 24 << 20

// The reviewer held 15,649 idle connections, which cost 414 MB. The program
// now holds at most MaxConnections, and those cost little even when each of
// them sends nearly the largest head the server reads and stops before its
// end, the most a connection can make the server keep.
func TestTheMostConnectionsHoldLittleMemory(t *testing.T) {
	a, err := startAt(t, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := a.listeners[0].Addr().String()
	before := inUse()
	head := "GET /api/v1/state HTTP/1.1\r\nHost: " + addr + "\r\nX-Filler: " + strings.Repeat("f", maxHeaderBytes-1024)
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
		_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
		_, _ = io.WriteString(c, head)
	}
	// Let the server read what it was sent.
	time.Sleep(time.Second)
	grown := int64(inUse()) - int64(before)
	t.Logf("%d connections, each with a head of %d KiB not ended: the program holds %d KiB more (%d KiB a connection)",
		MaxConnections, maxHeaderBytes>>10, grown>>10, grown/MaxConnections>>10)
	if grown > maxHeldBytes {
		t.Fatalf("the connections hold %d MiB, more than %d MiB", grown>>20, maxHeldBytes>>20)
	}
}

// The server's idle and header timeouts bound the time between requests and
// for a request's head, never a request that runs: one that takes far longer
// than both is answered whole, its context alive to the end.
func TestARequestLongerThanTheServersTimeoutsIsNotCut(t *testing.T) {
	if headerTimeout != 10*time.Second || idleTimeout != 30*time.Second || maxHeaderBytes != 64<<10 || MaxConnections != 128 {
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
		a.server.MaxHeaderBytes != 64<<10 || a.server.ReadTimeout != 0 || a.server.WriteTimeout != 0 {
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
