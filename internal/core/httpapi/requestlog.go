package httpapi

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// The request log's bounds. The log is off unless the program is started to
// find a problem (Options.RequestLog), and even then a flood of requests must
// not fill the disk: each line is bounded, and so is the number of lines.
const (
	// maxLoggedPath is the most bytes of a request's path a line holds; a
	// longer path is cut there and marked with cutMark.
	maxLoggedPath = 200
	// maxLoggedMethod is the same for the method. Go's server takes any
	// token as a method, as long as the request's head.
	maxLoggedMethod = 16
	// maxLinesPerSecond is the most request lines written in one second of
	// the clock. The requests beyond it are counted, and one line says how
	// many were left out.
	maxLinesPerSecond = 20
)

// cutMark ends a field that was cut. A path as logged never holds '<' or '>'
// (url.URL.EscapedPath escapes them, and logField escapes whatever else might
// carry them), so the mark cannot be part of a real path.
const cutMark = "<cut>"

// logField makes a request's method or path safe for one line of the log, at
// most max bytes and cutMark: every byte outside printable ASCII (control
// characters, CR, LF, escape, DEL, every byte of a non-ASCII character), and
// '<' and '>', is written as %XX, so that no line can be broken, forged or
// coloured through it. The path comes in already escaped (EscapedPath escapes
// all of those), so this changes it only by cutting; the method is a token, so
// the same holds. The escaping here is the guard that does not depend on that.
func logField(s string, max int) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		var add string
		if c <= ' ' || c >= 0x7f || c == '<' || c == '>' {
			add = fmt.Sprintf("%%%02X", c)
		} else {
			add = string(c)
		}
		if b.Len()+len(add) > max {
			b.WriteString(cutMark)
			return b.String()
		}
		b.WriteString(add)
	}
	return b.String()
}

// logQueue is how many lines may wait for the log's output. Four seconds' worth
// of lines: a writer that keeps up never meets the bound; one that is slow, or
// blocks (a terminal held still, a pipe nobody reads), makes the lines beyond
// it be left out and counted, never waited for.
const logQueue = 4 * (maxLinesPerSecond + 1)

// closeLogWait bounds how long closing the log waits for the lines still
// queued to be written. A writer that blocks is left behind, blocked.
const closeLogWait = 2 * time.Second

// requestLog writes the request lines: at most maxLinesPerSecond in each second
// of the clock, each at most a fixed length.
//
// A request never waits for the log: the line is put in a queue of logQueue
// lines, and one goroutine writes the queue to the output. A line that would
// pass the second's bound, or that finds the queue full, is left out and
// counted. The count is written as one line, "T N requests not logged since
// then", when the clock's second changes (at the next request, or by a timer a
// second after the first line left out). When that line itself finds the queue
// full, the count is kept and added to until it can be written, and T stays
// the second of the first request left out, so the line stays true.
//
// A new second starts whenever the clock's second differs from the current
// one, in either direction: a clock set back starts a new second at once,
// rather than leaving the log at the old second's bound until the clock has
// caught up.
type requestLog struct {
	w   io.Writer
	now func() time.Time

	queue chan string
	// done is closed when the writing goroutine has ended.
	done chan struct{}

	mu sync.Mutex
	// second is the second of the clock lines are being counted in, and lines
	// how many were queued in it.
	second time.Time
	lines  int
	// dropped counts the requests left out and not yet reported, since the
	// second droppedSince.
	dropped      int
	droppedSince time.Time
	// timer reports the count when no request comes to do it.
	timer  *time.Timer
	closed bool

	// pending counts the lines queued and not yet written (see settle).
	pendingMu sync.Mutex
	pending   int
	written   *sync.Cond
}

func newRequestLog(w io.Writer, now func() time.Time) *requestLog {
	if w == nil {
		return nil
	}
	if now == nil {
		now = time.Now
	}
	l := &requestLog{w: w, now: now, queue: make(chan string, logQueue), done: make(chan struct{})}
	l.written = sync.NewCond(&l.pendingMu)
	go l.write()
	return l
}

// write is the one goroutine that writes to the output.
func (l *requestLog) write() {
	defer close(l.done)
	for line := range l.queue {
		_, _ = io.WriteString(l.w, line)
		l.pendingMu.Lock()
		l.pending--
		if l.pending == 0 {
			l.written.Broadcast()
		}
		l.pendingMu.Unlock()
	}
}

// put queues a line, without waiting, and reports whether it was queued. l.mu
// is held.
func (l *requestLog) put(line string) bool {
	if l.closed {
		return false
	}
	l.pendingMu.Lock()
	defer l.pendingMu.Unlock()
	select {
	case l.queue <- line:
		l.pending++
		return true
	default:
		return false
	}
}

// request logs one request: method, path, status and duration only, never a
// query string, a header, a cookie or a body. A nil log is off.
func (l *requestLog) request(method, path string, status int, took time.Duration) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	now := l.now()
	l.roll(now)
	if l.lines < maxLinesPerSecond && l.put(fmt.Sprintf("%s %s %s %d %dms\n", now.UTC().Format(time.RFC3339),
		logField(method, maxLoggedMethod), logField(path, maxLoggedPath), status, took.Milliseconds())) {
		l.lines++
		return
	}
	if l.dropped == 0 {
		l.droppedSince = l.second
	}
	l.dropped++
	l.wake(now)
}

// roll starts a new second when now's second is not the current one, either
// way, and then reports what was left out. l.mu is held.
func (l *requestLog) roll(now time.Time) {
	sec := now.Truncate(time.Second)
	if sec.Equal(l.second) {
		return
	}
	l.second, l.lines = sec, 0
	if l.dropped > 0 && l.put(fmt.Sprintf("%s %d requests not logged since then (more than %d a second, or the output was behind)\n",
		l.droppedSince.UTC().Format(time.RFC3339), l.dropped, maxLinesPerSecond)) {
		l.dropped = 0
	}
}

// wake makes sure the count is reported about when now's second ends, should
// no request come to do it. l.mu is held.
func (l *requestLog) wake(now time.Time) {
	if l.timer != nil || l.closed {
		return
	}
	wait := l.second.Add(time.Second).Sub(now)
	if wait <= 0 || wait > time.Second {
		// A clock that moved: the next second starts in a second.
		wait = time.Second
	}
	l.timer = time.AfterFunc(wait, l.tick)
}

// tick reports the count when the second has changed, and comes again while
// a count waits.
func (l *requestLog) tick() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.timer = nil
	if l.closed {
		return
	}
	now := l.now()
	l.roll(now)
	if l.dropped > 0 {
		l.wake(now)
	}
}

// close stops the log: what is queued is written (waiting at most
// closeLogWait), a count not yet reported is queued first, and the writing
// goroutine ends. A writer that blocks is left behind; its goroutine ends
// when the write returns. Requests made after close are not logged. A nil
// log does nothing.
func (l *requestLog) close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	if l.dropped > 0 {
		l.second = time.Time{}
		l.roll(l.now())
	}
	l.closed = true
	close(l.queue)
	l.mu.Unlock()
	select {
	case <-l.done:
	case <-time.After(closeLogWait):
	}
}

// settle waits until every line queued has been written (tests).
func (l *requestLog) settle() {
	if l == nil {
		return
	}
	l.pendingMu.Lock()
	defer l.pendingMu.Unlock()
	for l.pending > 0 {
		l.written.Wait()
	}
}
