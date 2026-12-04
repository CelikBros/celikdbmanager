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

// requestLog writes the request lines: at most maxLinesPerSecond in each second
// of the clock, each at most a fixed length. What is left out is counted, and
// one line says how many requests of that second were not logged, written when
// the next second's first request comes or a second after the first one left
// out, whichever is first.
type requestLog struct {
	w   io.Writer
	now func() time.Time

	mu sync.Mutex
	// second is the second of the clock the counts below belong to.
	second  time.Time
	lines   int
	dropped int
	// flushing is set while a timer is due to write the count.
	flushing bool
}

func newRequestLog(w io.Writer, now func() time.Time) *requestLog {
	if w == nil {
		return nil
	}
	if now == nil {
		now = time.Now
	}
	return &requestLog{w: w, now: now}
}

// request logs one request: method, path, status and duration only, never a
// query string, a header, a cookie or a body. A nil log is off.
func (l *requestLog) request(method, path string, status int, took time.Duration) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.roll(now)
	if l.lines >= maxLinesPerSecond {
		l.dropped++
		if !l.flushing {
			l.flushing = true
			time.AfterFunc(l.second.Add(time.Second).Sub(now), l.flush)
		}
		return
	}
	l.lines++
	fmt.Fprintf(l.w, "%s %s %s %d %dms\n", now.UTC().Format(time.RFC3339),
		logField(method, maxLoggedMethod), logField(path, maxLoggedPath), status, took.Milliseconds())
}

// roll starts a new second when now is past the current one, after writing
// how many requests of the old one were left out. l.mu is held.
func (l *requestLog) roll(now time.Time) {
	if now.Before(l.second.Add(time.Second)) {
		return
	}
	if l.dropped > 0 {
		fmt.Fprintf(l.w, "%s %d requests not logged (more than %d in one second)\n",
			l.second.UTC().Format(time.RFC3339), l.dropped, maxLinesPerSecond)
	}
	l.second = now.Truncate(time.Second)
	l.lines, l.dropped = 0, 0
}

// flush writes the count of a second that has passed with no request after it.
func (l *requestLog) flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.flushing = false
	now := l.now()
	if now.Before(l.second.Add(time.Second)) {
		// The timer came early by the clock in use: try again at the
		// second's end.
		l.flushing = true
		time.AfterFunc(l.second.Add(time.Second).Sub(now), l.flush)
		return
	}
	l.roll(now)
}
