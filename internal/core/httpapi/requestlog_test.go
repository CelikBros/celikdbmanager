package httpapi

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
)

// maxLogLine is the longest request line the log can hold: the time (20
// bytes), the method and the path at their cut lengths with the mark, a
// status, a duration of up to 10 digits, and the spaces and the newline.
const maxLogLine = 20 + 1 + maxLoggedMethod + len(cutMark) + 1 + maxLoggedPath + len(cutMark) + 1 + 3 + 1 + 10 + 2 + 1

// maxLogPerSecond is the most bytes the log can take in one second: its
// lines and the line that counts what was left out (at most 113 bytes).
const maxLogPerSecond = maxLinesPerSecond*maxLogLine + 128

func TestALogFieldIsOnePrintableBoundedWord(t *testing.T) {
	for in, want := range map[string]string{
		"/api/v1/state":           "/api/v1/state",
		"/a\r\nb":                 "/a%0D%0Ab",
		"/x\x1b[31mred\x1b[0m":    "/x%1B[31mred%1B[0m",
		"/nul\x00del\x7f":         "/nul%00del%7F",
		"/ç":                      "/%C3%A7",
		"/a b\tc":                 "/a%20b%09c",
		"/<cut>":                  "/%3Ccut%3E",
		"GET":                     "GET",
		strings.Repeat("a", 200):  strings.Repeat("a", 200),
		strings.Repeat("a", 201):  strings.Repeat("a", 200) + cutMark,
		strings.Repeat("\n", 100): strings.Repeat("%0A", 66) + cutMark,
	} {
		if got := logField(in, maxLoggedPath); got != want {
			t.Errorf("logField(%q) = %q, want %q", in, got, want)
		}
	}
	if got := logField(strings.Repeat("M", 60000), maxLoggedMethod); got != strings.Repeat("M", 16)+cutMark {
		t.Errorf("a long method: %q", got)
	}
}

// fakeClock is a clock a test moves by hand.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Add(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// In one second at most maxLinesPerSecond lines are written; the next second's
// first request brings the count of those left out.
func TestTheRequestLogWritesAtMostTwentyLinesASecond(t *testing.T) {
	var buf lockedBuffer
	clock := &fakeClock{now: time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)}
	l := newRequestLog(&buf, clock.Now)
	buf.settle = l.settle
	t.Cleanup(l.close)
	for range 1000 {
		l.request("GET", "/x", 200, time.Millisecond)
		clock.Add(time.Microsecond)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != maxLinesPerSecond {
		t.Fatalf("%d lines in one second", len(lines))
	}
	clock.Add(time.Second)
	l.request("GET", "/y", 200, time.Millisecond)
	lines = strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != maxLinesPerSecond+2 ||
		lines[maxLinesPerSecond] != "2026-12-04T10:00:00Z 980 requests not logged since then (more than 20 a second, or the output was behind)" ||
		!strings.Contains(lines[maxLinesPerSecond+1], " GET /y 200 ") {
		t.Fatalf("after the second: %q", lines[maxLinesPerSecond:])
	}
	// A nil log, the one that is off, takes requests and writes nothing.
	var off *requestLog = newRequestLog(nil, nil)
	off.request("GET", "/x", 200, 0)
}

// When no request comes after a flood, the count is still written, about a
// second after the first request left out.
func TestTheCountOfWhatWasLeftOutComesWithoutAnotherRequest(t *testing.T) {
	var buf lockedBuffer
	l := newRequestLog(&buf, time.Now)
	t.Cleanup(l.close)
	for range maxLinesPerSecond + 5 {
		l.request("GET", "/x", 200, 0)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(buf.String(), "requests not logged") {
		if time.Now().After(deadline) {
			t.Fatalf("no count after 5 seconds:\n%s", buf.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The flood may have crossed a second's end: what the lines and the
	// count say adds up to the requests made.
	logged := strings.Count(buf.String(), " GET /x ")
	var left int
	for _, line := range strings.Split(buf.String(), "\n") {
		var n int
		var stamp string
		if _, err := fmt.Sscanf(line, "%s %d requests not logged", &stamp, &n); err == nil {
			left += n
		}
	}
	if logged+left != maxLinesPerSecond+5 {
		t.Fatalf("%d logged and %d left out of %d:\n%s", logged, left, maxLinesPerSecond+5, buf.String())
	}
}

// The second review's flood, through a real connection: pipelined requests to
// a wrong host, each with a path of 60,000 bytes. The log takes at most
// maxLogPerSecond bytes for each second the flood runs (and one more), however
// many requests come.
func TestARequestFloodWritesABoundedLog(t *testing.T) {
	e := newEnv(t, nil)
	addr := e.serveOverTCP(10 * time.Second)
	path := "/" + strings.Repeat("%25", 20000)
	req := "GET " + path + " HTTP/1.1\r\nHost: evil.example\r\n\r\n"
	start := time.Now()
	var answered int
	for range 4 {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan int)
		go func() {
			data, _ := io.ReadAll(conn)
			done <- bytes.Count(data, []byte("HTTP/1.1 421 "))
		}()
		for range 250 {
			if _, err := io.WriteString(conn, req); err != nil {
				t.Fatal(err)
			}
		}
		_ = conn.(*net.TCPConn).CloseWrite()
		answered += <-done
		conn.Close()
	}
	took := time.Since(start)
	if answered != 1000 {
		t.Fatalf("%d of 1000 requests answered", answered)
	}
	// The count of the last second comes a second later at most.
	time.Sleep(1100 * time.Millisecond)
	seconds := int(took/time.Second) + 2
	size := len(e.log.String())
	t.Logf("1000 requests with %d-byte paths in %v: %d bytes of log (at most %d)", len(path), took, size, seconds*maxLogPerSecond)
	if size > seconds*maxLogPerSecond {
		t.Fatalf("the log took %d bytes", size)
	}
	for _, line := range strings.Split(strings.TrimSpace(e.log.String()), "\n") {
		if len(line)+1 > maxLogLine {
			t.Fatalf("a line of %d bytes: %q", len(line), line)
		}
		if strings.Contains(line, " GET ") && !strings.Contains(line, cutMark+" 421 ") {
			t.Fatalf("a path not cut: %q", line)
		}
	}
	if !strings.Contains(e.log.String(), "requests not logged") {
		t.Fatalf("no count of what was left out:\n%s", e.log.String())
	}
}

// A path that carries CR, LF and terminal escape sequences, through a real
// connection (percent-encoded, the only way one arrives there) and made by
// hand (raw, as no connection can carry it), makes exactly one line, in which
// no control character stands.
func TestAPathWithLineBreaksAndEscapesMakesOneLine(t *testing.T) {
	e := newEnv(t, nil)
	addr := e.serveOverTCP(10 * time.Second)
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = io.WriteString(conn, "GET /a%0D%0A2026-12-04T00:00:00Z%20GET%20/forged%20200%201ms%0Ab%1B[2J%1B]0;title%07%C2%85%E2%80%A8 HTTP/1.1\r\nHost: "+addr+"\r\nConnection: close\r\n\r\n")
	_, _ = io.ReadAll(conn)

	req := e.request("GET", "/", nil)
	req.Method = "G\r\nE\x1bT"
	req.URL = &url.URL{Path: "/raw\r\n2026-12-04T00:00:00Z GET /forged 200 1ms\n\x1b[31m\x00\x7f\u2028", RawPath: "/raw\r\n"}
	e.send(req)

	text := e.log.String()
	if n := strings.Count(text, "\n"); n != 2 {
		t.Fatalf("%d lines for 2 requests:\n%q", n, text)
	}
	for i := 0; i < len(text); i++ {
		if c := text[i]; (c < ' ' && c != '\n') || c >= 0x7f {
			t.Fatalf("byte %#x in the log: %q", c, text)
		}
	}
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		if strings.Count(line, " ") != 4 || strings.Contains(line, " /forged ") {
			t.Fatalf("a line with its own fields: %q", line)
		}
	}
	if !strings.Contains(text, " G%0D%0AE%1BT /raw%0D%0A") {
		t.Fatalf("the hand-made request's line: %q", text)
	}
}

// Without a request log the server has none, and answers all the same (the
// program starts that way unless -log-requests is given; cmd/celikdbmanager
// tests that nothing is written then).
func TestTheServerRunsWithoutARequestLog(t *testing.T) {
	s := New(Options{Port: port, Auth: aloneAuth(t)})
	if s.log != nil {
		t.Fatal("a server without RequestLog has a log")
	}
	rec := &discardRecorder{header: http.Header{}}
	r, _ := http.NewRequest("GET", "http://evil.example/"+strings.Repeat("x", 1000), nil)
	s.ServeHTTP(rec, r)
}

// aloneAuth is a stand-alone sign-in over a store of its own, for a server
// that a test makes only to look at its hosts or its request log: New refuses
// a server given no way of running.
func aloneAuth(t *testing.T) *standalone.Auth {
	t.Helper()
	store, err := standalone.OpenStore(t.TempDir(), standalone.KDF{Time: 1, MemoryKiB: 64, Threads: 1})
	if err != nil {
		t.Fatal(err)
	}
	return standalone.NewAuth(store, time.Now)
}

type discardRecorder struct{ header http.Header }

func (d *discardRecorder) Header() http.Header         { return d.header }
func (d *discardRecorder) Write(b []byte) (int, error) { return len(b), nil }
func (d *discardRecorder) WriteHeader(int)             {}
