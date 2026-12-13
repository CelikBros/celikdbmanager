package transfer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The test program of this file acts as a client program that reads its
// input as told, when it is given feedMarker after the test flags.
const feedMarker = "cdm-feed-program"

// TestFeedProgramProcess is the client program of the tests of feed.go. Run as
// a test, it does nothing. Its actions:
//   - read N: reads N bytes of its input (fewer at its end) and ends with 0;
//   - all: reads its input to its end and ends with 0;
//   - fail N: reads N bytes and ends with 3;
//   - wait N: reads N bytes, then waits until it is stopped (a minute at most);
//   - mark N PATH: reads N bytes, creates the empty file PATH and ends with 0.
func TestFeedProgramProcess(t *testing.T) {
	for i, a := range os.Args {
		if a == feedMarker && i+2 < len(os.Args) {
			os.Exit(actAsFeedProgram(os.Args[i+1], os.Args[i+2], os.Args[i+3:]...))
		}
	}
}

func actAsFeedProgram(action, count string, more ...string) int {
	n, _ := strconv.ParseInt(count, 10, 64)
	switch action {
	case "mark":
		_, _ = io.CopyN(io.Discard, os.Stdin, n)
		if len(more) == 0 || os.WriteFile(more[0], nil, 0o600) != nil {
			return 2
		}
		return 0
	case "read":
		_, _ = io.CopyN(io.Discard, os.Stdin, n)
		return 0
	case "all":
		_, _ = io.Copy(io.Discard, os.Stdin)
		return 0
	case "fail":
		_, _ = io.CopyN(io.Discard, os.Stdin, n)
		return 3
	case "wait":
		_, _ = io.CopyN(io.Discard, os.Stdin, n)
		time.Sleep(time.Minute)
		return 0
	}
	return 2
}

// feedRunner is the real runner, starting this test program.
func feedRunner(t *testing.T) LocalRunner {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r := LocalRunner{Dir: t.TempDir(), Look: func(string) (string, error) { return exe, nil }, WaitDelay: time.Second}
	if runtime.GOOS == "windows" {
		r.Home = filepath.Join(t.TempDir(), "no-home")
	}
	return r
}

// feedCommand is a command of this test program that reads its input as
// action says.
func feedCommand(action string, n int) engine.Command {
	return engine.Command{
		Program: "feedprogram",
		Args:    []engine.Arg{{Text: "-test.run=^TestFeedProgramProcess$"}, {Text: feedMarker}, {Text: action}, {Text: strconv.Itoa(n)}},
		Input:   engine.StreamFile,
		Output:  engine.StreamLog,
		Version: engine.VersionCheck{Pattern: `x`, Least: []int{1}},
	}
}

// openDescriptors counts the process's open descriptors where the system
// lists them (Linux), -1 elsewhere.
func openDescriptors(t *testing.T) int {
	t.Helper()
	if runtime.GOOS != "linux" {
		return -1
	}
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

// settled waits, at most five seconds, for the count of goroutines and of
// descriptors to come back to where they were, and fails the test if they do
// not.
func settled(t *testing.T, goroutines, descriptors int, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		g, d := runtime.NumGoroutine(), openDescriptors(t)
		if g <= goroutines && d <= descriptors {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: %d goroutines (were %d), %d descriptors (were %d)", what, g, goroutines, d, descriptors)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A program that ends well before it has read the whole of its input is not
// done: the bytes it left in its pipe are counted (the reviewer's two files of
// 24 and 40,968 bytes, which fit into the pipe whole, of which the program
// reads 3), also for a file larger than the pipe holds, whose writer is
// blocked when the program ends. A program that reads all, or exactly the
// whole file without waiting for its end, is done, for each size and for an
// empty file. Neither leaves a goroutine or a descriptor behind.
func TestAProgramThatLeavesItsInputUnreadIsNotDone(t *testing.T) {
	r := feedRunner(t)
	const big = 4 << 20
	for _, size := range []int{0, 24, 40968, big} {
		data := bytes.Repeat([]byte("x"), size)
		for _, c := range []struct {
			action string
			n      int
			done   bool
		}{
			{"read", 3, size <= 3},
			{"all", 0, true},
			{"read", size, true},
		} {
			name := c.action + " " + strconv.Itoa(c.n) + " of " + strconv.Itoa(size)
			t.Run(name, func(t *testing.T) {
				g, d := runtime.NumGoroutine(), openDescriptors(t)
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				err := r.Run(ctx, feedCommand(c.action, c.n), bytes.NewReader(data), nil, func(string) {})
				var unread *UnreadError
				switch {
				case c.done && err != nil:
					t.Fatalf("a program that read all: %v", err)
				case !c.done && !errors.As(err, &unread):
					t.Fatalf("a program that read %d of %d bytes ended %v", c.n, size, err)
				case !c.done && size < 64<<10 && (unread.Unknown || unread.Unread != size-c.n):
					// The whole file fits into the pipe: every byte
					// the program did not read is left there.
					t.Fatalf("left %+v, want %d bytes", unread, size-c.n)
				case !c.done && (unread.Unknown || unread.Unread == 0):
					t.Fatalf("left %+v", unread)
				}
				if err != nil {
					t.Logf("%v", err)
				}
				settled(t, g, d, name)
			})
		}
	}
}

// A program that ends with a status other than 0 is answered with its status,
// whatever it read; a stop and a time limit with the context's end; neither
// leaves a goroutine or a descriptor behind, also where the writer is blocked
// on a full pipe when the program is stopped.
func TestAnUnreadInputLeavesNothingBehindOnAnyEnd(t *testing.T) {
	r := feedRunner(t)
	data := bytes.Repeat([]byte("y"), 4<<20)
	t.Run("fail", func(t *testing.T) {
		g, d := runtime.NumGoroutine(), openDescriptors(t)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		err := r.Run(ctx, feedCommand("fail", 3), bytes.NewReader(data), nil, func(string) {})
		var exit *ExitError
		if !errors.As(err, &exit) || exit.Status != 3 {
			t.Fatalf("ended %v", err)
		}
		settled(t, g, d, "fail")
	})
	t.Run("stop", func(t *testing.T) {
		g, d := runtime.NumGoroutine(), openDescriptors(t)
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(300 * time.Millisecond)
			cancel()
		}()
		err := r.Run(ctx, feedCommand("wait", 3), bytes.NewReader(data), nil, func(string) {})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ended %v", err)
		}
		settled(t, g, d, "stop")
	})
	t.Run("time limit", func(t *testing.T) {
		g, d := runtime.NumGoroutine(), openDescriptors(t)
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		err := r.Run(ctx, feedCommand("wait", 0), bytes.NewReader(data), nil, func(string) {})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("ended %v", err)
		}
		settled(t, g, d, "time limit")
	})
	t.Run("an input that fails", func(t *testing.T) {
		g, d := runtime.NumGoroutine(), openDescriptors(t)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		bad := errors.New("the file could not be read")
		err := r.Run(ctx, feedCommand("all", 0), io.MultiReader(strings.NewReader("abc"), errReader{bad}), nil, func(string) {})
		if !errors.Is(err, bad) {
			t.Fatalf("ended %v", err)
		}
		settled(t, g, d, "an input that fails")
	})
	t.Run("an input that stalls", func(t *testing.T) {
		// The program reads the 3 bytes it was given and ends; the rest
		// of the input comes only after the runner stopped waiting for
		// it (feedBound): nothing is left in the pipe, but the input was
		// not written whole.
		g, d := runtime.NumGoroutine(), openDescriptors(t)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		late := io.MultiReader(strings.NewReader("abc"), slowReader{feedBound + time.Second, strings.NewReader("def")})
		err := r.Run(ctx, feedCommand("read", 3), late, nil, func(string) {})
		var unread *UnreadError
		if !errors.As(err, &unread) || unread.Unknown || unread.Unread != 0 {
			t.Fatalf("ended %v", err)
		}
		settled(t, g, d, "an input that stalls")
	})
}

// slowReader waits, then reads r.
type slowReader struct {
	wait time.Duration
	r    io.Reader
}

func (s slowReader) Read(p []byte) (int, error) {
	time.Sleep(s.wait)
	return s.r.Read(p)
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

// lateInput gives first; on the next read it closes asked and gives rest only
// once release is closed; then its end.
type lateInput struct {
	first, rest    []byte
	asked, release chan struct{}
	step           int
}

func (l *lateInput) Read(p []byte) (int, error) {
	l.step++
	switch l.step {
	case 1:
		return copy(p, l.first), nil
	case 2:
		close(l.asked)
		<-l.release
		return copy(p, l.rest), nil
	}
	return 0, io.EOF
}

// A program that read all that was fed to it so far and ended, while its input
// still had more to give, did not read the whole input: the pipe is empty, but
// the input was not written whole. The test acts as the program on the feed's
// read end; the input gives its rest only after the feed was told that the
// program had ended, so that the writer is stopped before its next write. The
// answer is no byte left, known, not whole and no error of the input; the
// writer has ended and both ends are closed.
func TestAFeedStoppedWhileItsInputHadMoreIsNotWhole(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("this system cannot count the bytes left in a pipe")
	}
	g, d := runtime.NumGoroutine(), openDescriptors(t)
	f, err := newFeed()
	if err != nil {
		t.Fatal(err)
	}
	in := &lateInput{first: []byte("abc"), rest: []byte("def"), asked: make(chan struct{}), release: make(chan struct{})}
	f.start(in)
	got := make([]byte, len(in.first))
	if _, err := io.ReadFull(f.r, got); err != nil || string(got) != "abc" {
		t.Fatalf("the program read %q, %v", got, err)
	}
	<-in.asked // the writer waits for more of its input
	type answer struct {
		unread       int
		known, whole bool
		err          error
	}
	answered := make(chan answer, 1)
	go func() {
		u, k, w, e := f.finish()
		answered <- answer{u, k, w, e}
	}()
	for !f.stopping.Load() {
		runtime.Gosched()
	}
	close(in.release)
	var a answer
	select {
	case a = <-answered:
	case <-time.After(time.Minute):
		t.Fatal("finish did not answer")
	}
	if a.unread != 0 || !a.known || a.whole || a.err != nil {
		t.Fatalf("finish answered %+v, want no byte left, known, not whole, no error", a)
	}
	select {
	case <-f.done:
	default:
		t.Fatal("the writer had not ended")
	}
	if err := f.r.Close(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("the read end was left open: %v", err)
	}
	if err := f.w.Close(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("the write end was left open: %v", err)
	}
	settled(t, g, d, "a feed stopped while its input had more")
}

// markedInput gives first; on the next read it waits until the program has
// made the file mark (it read first and is about to end), then a second more
// (so that the runner has told its feed that the program ended), and gives
// rest; then its end.
type markedInput struct {
	first, rest []byte
	mark        string
	step        int
}

func (m *markedInput) Read(p []byte) (int, error) {
	m.step++
	switch m.step {
	case 1:
		return copy(p, m.first), nil
	case 2:
		deadline := time.Now().Add(time.Minute)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(m.mark); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(time.Second)
		return copy(p, m.rest), nil
	}
	return 0, io.EOF
}

// The same through the real runner: the program reads the 3 bytes fed to it
// and ends with 0 while the input has more; the run is not done. The answer
// holds whichever way the late write falls: before the runner stopped the
// writer it is left in the pipe, after it the input was not written whole
// (the case the second's wait makes the usual one).
func TestARunWhoseProgramEndedWhileItsInputHadMoreIsNotDone(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("this system cannot count the bytes left in a pipe")
	}
	r := feedRunner(t)
	g, d := runtime.NumGoroutine(), openDescriptors(t)
	mark := filepath.Join(t.TempDir(), "read")
	c := feedCommand("mark", 3)
	c.Args = append(c.Args, engine.Arg{Text: mark})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	err := r.Run(ctx, c, &markedInput{first: []byte("abc"), rest: []byte("def"), mark: mark}, nil, func(string) {})
	var unread *UnreadError
	if !errors.As(err, &unread) || unread.Unknown {
		t.Fatalf("a program that ended while its input had more ended %v", err)
	}
	t.Logf("%v", err)
	settled(t, g, d, "a run whose program ended while its input had more")
}

// feedJobRunner runs every command of the stand-in driver as this test
// program with action: the real runner under the manager.
type feedJobRunner struct {
	LocalRunner
	action string
	n      int
}

func (f feedJobRunner) Probe(ctx context.Context, c engine.Command) (string, error) {
	if c.Program == coretest.LoadProgram {
		return "stub-load 3.0", nil
	}
	return "stub-dump 2.1", nil
}

func (f feedJobRunner) Run(ctx context.Context, c engine.Command, in io.Reader, out io.Writer, log func(string)) error {
	fc := feedCommand(f.action, f.n)
	fc.InputEnd = c.InputEnd
	return f.LocalRunner.Run(ctx, fc, in, out, log)
}

// An import whose program ends well after reading part of the file is not
// done; the job says the program failed, and the reviewer's two files are
// among them. One whose program reads the whole file is done.
func TestAnImportWhoseProgramLeftTheFileUnreadIsNotDone(t *testing.T) {
	for _, c := range []struct {
		size   int
		action string
		n      int
		done   bool
	}{
		{24, "read", 3, false},
		{40968, "read", 3, false},
		{4 << 20, "read", 3, false},
		{24, "all", 0, true},
		{40968, "all", 0, true},
		{4 << 20, "all", 0, true},
	} {
		t.Run(c.action+" "+strconv.Itoa(c.size), func(t *testing.T) {
			r := newRig(t, Limits{})
			r.m.Close(5 * time.Second)
			r.m = NewManager(r.dir, feedJobRunner{LocalRunner: feedRunner(t), action: c.action, n: c.n}, DefaultLimits, r.clock.Now)
			line := "INSERT INTO a VALUES (1);\n"
			text := strings.Repeat(line, c.size/len(line)+1)[:c.size-1] + "\n"
			info := r.ready("app", text)
			if _, err := r.m.Run(context.Background(), info.ID, info.Confirmation, r.open("app")); err != nil {
				t.Fatal(err)
			}
			info = r.wait(info.ID, StateRunning)
			if c.done {
				if info.State != StateDone {
					t.Fatalf("a program that read the whole file ended %s %+v", info.State, info.Failure)
				}
				return
			}
			if info.State == StateDone || info.Failure == nil || info.Failure.Code != CodeClientFailed ||
				!strings.Contains(info.Failure.Message, "before it had read the whole file") {
				t.Fatalf("a program that read 3 bytes ended %s %+v", info.State, info.Failure)
			}
			t.Logf("%s: %s", info.State, info.Failure.Message)
		})
	}
}
