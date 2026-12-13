package transfer

import "sync"

// The bounds of a job's log: the first LogHead lines and the last LogTail
// lines a program wrote, each at most LogLine bytes; the lines between are
// counted, not kept.
const (
	LogHead = 20
	LogTail = 80
	LogLine = 512
)

// Log is a job's bounded log.
type Log struct {
	mu   sync.Mutex
	head []string
	tail []string // a ring of LogTail lines once full
	next int
	cut  int64
}

// Add keeps one line, cleaned (see Clean).
func (l *Log) Add(line string) {
	line = Clean(line, LogLine)
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.head) < LogHead {
		l.head = append(l.head, line)
		return
	}
	if len(l.tail) < LogTail {
		l.tail = append(l.tail, line)
		return
	}
	l.tail[l.next] = line
	l.next = (l.next + 1) % LogTail
	l.cut++
}

// Lines returns the lines kept, in order, and how many were left out between
// the first ones and the last ones.
func (l *Log) Lines() ([]string, int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := append([]string{}, l.head...)
	out = append(out, l.tail[l.next:]...)
	out = append(out, l.tail[:l.next]...)
	return out, l.cut
}
