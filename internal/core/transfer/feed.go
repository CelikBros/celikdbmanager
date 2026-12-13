package transfer

import (
	"errors"
	"io"
	"os"
	"strconv"
	"sync/atomic"
	"time"
)

// UnreadError says that a client program ended with status 0 before it had
// taken the whole of its input from its pipe: the file was written into its
// pipe, or part of it, but the program did not take it. Unread is the count
// of bytes left in the pipe when it ended, when it is known; Unknown says
// that this system could not tell whether bytes were left (unreadInPipe), so
// that it is not known that the program took the whole file. Either way the
// run is not done.
type UnreadError struct {
	Program string
	Unread  int
	Unknown bool
}

func (e *UnreadError) Error() string {
	if e.Unknown {
		return "the program " + e.Program + " ended, and this system cannot tell whether it had read the whole file"
	}
	if e.Unread > 0 {
		return "the program " + e.Program + " ended before it had read the whole file (" + strconv.Itoa(e.Unread) +
			" bytes fed to it were left unread, and more may not have been fed)"
	}
	return "the program " + e.Program + " ended before the whole file was fed to it"
}

// feed writes a program's input into a pipe of the runner's own, so that the
// runner can tell, once the program has ended, whether it read all of it.
//
// The program gets the pipe's read end as its standard input; the runner
// keeps its own copy of that end open until the program has ended. A writer
// of the runner's own (not exec's) copies the input into the write end and
// closes it at the input's end. When the program has ended, the runner stops
// the writer from starting another write, waits until the writer has ended
// or the pipe holds bytes (a write in progress into a pipe with room ends by
// itself; one into a full pipe leaves bytes in it), asks the system how many
// bytes are left in the pipe (unreadInPipe), and only then closes its read
// end, which ends a write still blocked on the full pipe with an error. The
// program took all of its input from the pipe exactly when the writer had
// written all of it and none of it is left in the pipe. That is what the
// feed proves, and no more: a program that takes the input into a buffer of
// its own and runs only part of it is not told apart (Runner.Run says what
// the answer rests on beyond it).
type feed struct {
	r, w     *os.File
	stopping atomic.Bool
	done     chan struct{}
	// Set by the writer before done is closed.
	whole bool
	err   error
}

// errFeedStopped ends the writer once the program has ended.
var errFeedStopped = errors.New("the program had ended")

// feedPoll and feedBound pace and bound the wait for a write in progress
// once the program has ended (a write into a pipe with room ends at once).
const (
	feedPoll  = 2 * time.Millisecond
	feedBound = 5 * time.Second
)

func newFeed() (*feed, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	return &feed{r: r, w: w, done: make(chan struct{})}, nil
}

// start starts the writer, copying in into the pipe.
func (f *feed) start(in io.Reader) {
	go func() {
		defer close(f.done)
		_, err := io.Copy(stoppable{f}, in)
		cerr := f.w.Close()
		if err == nil {
			err = cerr
		}
		f.whole, f.err = err == nil, err
	}()
}

// stoppable writes into the pipe until the program has ended.
type stoppable struct{ f *feed }

func (s stoppable) Write(p []byte) (int, error) {
	if s.f.stopping.Load() {
		return 0, errFeedStopped
	}
	return s.f.w.Write(p)
}

// abandon ends a feed whose program never started: both ends are closed and
// the writer, if it was started, ends.
func (f *feed) abandon(started bool) {
	f.stopping.Store(true)
	_ = f.r.Close()
	if started {
		<-f.done
	} else {
		_ = f.w.Close()
	}
}

// finish is called once the program has ended. It answers how many bytes the
// program left unread (known false where the system cannot tell), whether the
// whole input was written, and the input's own read error, if any; both ends
// are closed and the writer has ended when it returns, or, where the input
// itself does not end its read within feedBound, is left to end by itself
// (its write end is closed by it).
func (f *feed) finish() (unread int, known, whole bool, srcErr error) {
	f.stopping.Store(true)
	deadline := time.Now().Add(feedBound)
	var n int
	var ok bool
	for {
		select {
		case <-f.done:
		default:
			n, ok = unreadInPipe(f.r)
			if ok && n == 0 && time.Now().Before(deadline) {
				// The writer is reading its input, or a write it
				// started before stopping was set is under way: with
				// stopping set it starts no new write, so it ends,
				// or the write under way leaves bytes in the pipe.
				time.Sleep(feedPoll)
				continue
			}
			// Bytes are left (or this system cannot tell): the program
			// did not read all, whatever the writer still does.
			_ = f.r.Close()
			select {
			case <-f.done:
			case <-time.After(feedBound):
			}
			return n, ok, false, nil
		}
		break
	}
	n, ok = unreadInPipe(f.r)
	_ = f.r.Close()
	err := f.err
	if errors.Is(err, errFeedStopped) {
		err = nil
	}
	return n, ok, f.whole, err
}
