package httpapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// stuckWriter is a log output that blocks every write until released: a
// terminal held still, a pipe nobody reads.
type stuckWriter struct {
	release chan struct{}
	once    sync.Once
	buf     lockedBuffer
}

func newStuckWriter() *stuckWriter { return &stuckWriter{release: make(chan struct{})} }

func (w *stuckWriter) Write(p []byte) (int, error) {
	<-w.release
	return w.buf.Write(p)
}

func (w *stuckWriter) unblock() { w.once.Do(func() { close(w.release) }) }

// requestsLeftOut adds up the counts of the lines that say what was left out.
func requestsLeftOut(text string) int {
	var left int
	for _, line := range strings.Split(text, "\n") {
		var n int
		var stamp string
		if _, err := fmt.Sscanf(line, "%s %d requests not logged since then", &stamp, &n); err == nil {
			left += n
		}
	}
	return left
}

// The fifth review's finding: with -log-requests, an output that blocks froze
// the program, every request waiting for the log. Now a request never waits
// for it: a server whose log output blocks for ever answers 1,000 requests at
// once, each in well under a second.
func TestAnOutputThatBlocksDelaysNoRequest(t *testing.T) {
	out := newStuckWriter()
	defer out.unblock()
	s := New(Options{Port: port, Auth: aloneAuth(t), RequestLog: out})
	start := time.Now()
	var slowest time.Duration
	for range 1000 {
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = host
		began := time.Now()
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, r)
		slowest = max(slowest, time.Since(began))
		if rec.Code != http.StatusOK {
			t.Fatalf("the page: %d %s", rec.Code, rec.Body.String())
		}
	}
	took := time.Since(start)
	t.Logf("1,000 requests with an output that blocks: %v, the slowest %v", took, slowest)
	if took > 5*time.Second || slowest > time.Second {
		t.Fatalf("the requests waited for the log: %v in all, the slowest %v", took, slowest)
	}
	out.unblock()
	s.Close()
}

// With a fake clock and an output that blocks, ten seconds of requests, fifty
// a second: every request is either written or counted, and the counts carry
// the second of the first request they left out. Once the output takes lines
// again, the counts kept while the queue was full are written.
func TestEveryRequestIsLoggedOrCountedWhenTheOutputBlocks(t *testing.T) {
	out := newStuckWriter()
	defer out.unblock()
	clock := &fakeClock{now: time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)}
	l := newRequestLog(out, clock.Now)
	const made = 10 * 50
	start := time.Now()
	for range 10 {
		for range 50 {
			l.request("GET", "/x", 200, 0)
		}
		clock.Add(time.Second)
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("%d requests took %v with the output blocked", made, took)
	}
	out.unblock()
	l.settle()
	// The next second's request brings the count kept since the queue was
	// full.
	clock.Add(time.Second)
	l.request("GET", "/last", 200, 0)
	l.settle()
	l.close()
	text := out.buf.String()
	logged := strings.Count(text, " GET /x ")
	left := requestsLeftOut(text)
	t.Logf("%d logged, %d counted as left out:\n%s", logged, left, text[max(0, len(text)-600):])
	if logged+left != made {
		t.Fatalf("%d logged and %d counted, of %d made", logged, left, made)
	}
	if logged > logQueue+1 {
		t.Fatalf("%d lines written while the output was blocked; the queue holds %d", logged, logQueue)
	}
	if !strings.Contains(text, " GET /last ") {
		t.Fatal("the request after the output came back was not logged")
	}
	// The count that waited for room carries the second of the first request
	// it left out, which the queue could not take.
	if !strings.Contains(text, "Z ") || strings.Count(text, "requests not logged since then") == 0 {
		t.Fatalf("no count line:\n%s", text)
	}
}

// A clock set back starts a new second at once: the request after it is
// logged, and the count of the second before is written.
func TestAClockSetBackStartsANewSecond(t *testing.T) {
	var buf lockedBuffer
	clock := &fakeClock{now: time.Date(2026, 12, 4, 10, 0, 5, 0, time.UTC)}
	l := newRequestLog(&buf, clock.Now)
	buf.settle = l.settle
	t.Cleanup(l.close)
	for range maxLinesPerSecond + 5 {
		l.request("GET", "/x", 200, 0)
	}
	clock.Add(-time.Hour)
	l.request("GET", "/after", 200, 0)
	text := buf.String()
	if !strings.Contains(text, "2026-12-04T10:00:05Z 5 requests not logged since then") {
		t.Fatalf("no count for the second before the clock went back:\n%s", text)
	}
	if !strings.Contains(text, "2026-12-04T09:00:05Z GET /after 200 ") {
		t.Fatalf("the request after the clock went back was not logged:\n%s", text)
	}
	// And forward again by less than a second's length past the old one:
	// still a new second, because the second differs.
	clock.Add(time.Hour + 500*time.Millisecond)
	for range maxLinesPerSecond {
		l.request("GET", "/again", 200, 0)
	}
	if n := strings.Count(buf.String(), " GET /again "); n != maxLinesPerSecond {
		t.Fatalf("%d of %d requests logged in the second after", n, maxLinesPerSecond)
	}
}

// goroutines waits, at most 5 seconds, for the number of goroutines to come
// down to want, and returns the last number seen.
func goroutines(want int) int {
	deadline := time.Now().Add(5 * time.Second)
	for {
		n := runtime.NumGoroutine()
		if n <= want || time.Now().After(deadline) {
			return n
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Closing the log writes what is queued and the count not yet reported, and
// leaves no goroutine behind; with an output that blocks, closing returns
// after closeLogWait, and the writing goroutine ends once the write returns.
func TestClosingTheLogLeavesNothingRunning(t *testing.T) {
	before := runtime.NumGoroutine()
	var buf lockedBuffer
	clock := &fakeClock{now: time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)}
	l := newRequestLog(&buf, clock.Now)
	for range maxLinesPerSecond + 3 {
		l.request("GET", "/x", 200, 0)
	}
	l.close()
	l.request("GET", "/late", 200, 0)
	text := buf.String()
	if strings.Count(text, " GET /x ") != maxLinesPerSecond || requestsLeftOut(text) != 3 || strings.Contains(text, "/late") {
		t.Fatalf("after close:\n%s", text)
	}
	if n := goroutines(before); n > before {
		t.Fatalf("%d goroutines after close, %d before", n, before)
	}

	out := newStuckWriter()
	l = newRequestLog(out, time.Now)
	l.request("GET", "/x", 200, 0)
	start := time.Now()
	l.close()
	if took := time.Since(start); took > closeLogWait+time.Second {
		t.Fatalf("closing the log with an output that blocks took %v", took)
	}
	out.unblock()
	if n := goroutines(before); n > before {
		t.Fatalf("%d goroutines once the blocked write returned, %d before", n, before)
	}
	// A server's Close closes its log; one without a log closes too.
	auth := aloneAuth(t)
	New(Options{Port: port, Auth: auth}).Close()
	s := New(Options{Port: port, Auth: auth, RequestLog: &buf})
	s.Close()
	s.Close()
	if n := goroutines(before); n > before {
		t.Fatalf("%d goroutines after the servers closed, %d before", n, before)
	}
}
