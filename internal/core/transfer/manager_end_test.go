package transfer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The end of the program's input follows the whole file, and only then: a
// program that stops reading early never gets it, and the job does not end
// as done.
func TestTheInputsEndFollowsOnlyTheWholeFile(t *testing.T) {
	const end = "\n;\nTHE END;\n"
	const text = "CREATE TABLE a (b int);\nINSERT INTO a VALUES (1);\n"
	r := newRig(t, Limits{})
	r.drv.Transfers().SetInputEnd(end)
	var fed bytes.Buffer
	var mu sync.Mutex
	r.runner.Do = func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
		mu.Lock()
		defer mu.Unlock()
		if c.InputEnd != end {
			t.Errorf("the command's end %q", c.InputEnd)
		}
		_, err := io.Copy(&fed, in)
		return err
	}
	info := r.ready("app", text)
	if info.Plan == nil || info.Plan.InputEnd != end {
		t.Fatalf("plan %+v", info.Plan)
	}
	if _, err := r.m.Run(context.Background(), info.ID, info.Confirmation, r.open("app")); err != nil {
		t.Fatal(err)
	}
	if info = r.wait(info.ID, StateRunning); info.State != StateDone {
		t.Fatalf("ended %+v", info)
	}
	mu.Lock()
	got := fed.String()
	mu.Unlock()
	if got != text+end {
		t.Fatalf("fed %q", got)
	}

	// A program that reads part of the file and ends.
	r = newRig(t, Limits{})
	r.drv.Transfers().SetInputEnd(end)
	var part bytes.Buffer
	r.runner.Do = func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
		_, err := io.CopyN(&part, in, 5)
		return err
	}
	info = r.ready("app", text)
	if _, err := r.m.Run(context.Background(), info.ID, info.Confirmation, r.open("app")); err != nil {
		t.Fatal(err)
	}
	if info = r.wait(info.ID, StateRunning); info.State == StateDone || info.Failure == nil {
		t.Fatalf("a program that read part of the file ended %+v", info)
	}
	if strings.Contains(part.String(), "THE END") {
		t.Fatalf("fed %q", part.String())
	}
	r.noFiles()
}

// The end is not fed when the file read is not the one inspected, even at its
// full length.
func TestTheEndIsNotFedAfterAFileOtherThanTheOneInspected(t *testing.T) {
	e := &endAfter{r: strings.NewReader("abc"), end: "END", whole: func() bool { return false }}
	got, _ := io.ReadAll(e)
	if string(got) != "abc" || e.ended {
		t.Fatalf("%q %v", got, e.ended)
	}
	e = &endAfter{r: strings.NewReader("abc"), end: "END", whole: func() bool { return true }}
	got, _ = io.ReadAll(e)
	if string(got) != "abcEND" || !e.ended {
		t.Fatalf("%q %v", got, e.ended)
	}
}

// A stop or the time limit ends the import's statement on the server through
// the driver (StopImport), with the import's own request; an import that ends
// by itself stops nothing. The run's time limit is given to the driver.
func TestAStoppedImportIsEndedOnTheServer(t *testing.T) {
	block := func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
		<-ctx.Done()
		return ctx.Err()
	}
	for _, c := range []struct {
		name   string
		limit  time.Duration
		cancel bool
		do     func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error
		stops  int
	}{
		{"the person stops it", 0, true, block, 1},
		{"the time limit", 50 * time.Millisecond, false, block, 1},
		{"it ends by itself", 0, false, nil, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			limits := DefaultLimits
			if c.limit != 0 {
				limits.ImportTime = c.limit
			}
			r := newRig(t, limits)
			r.runner.Do = c.do
			info := r.ready("app", "CREATE TABLE a (b int);\n")
			if _, err := r.m.Run(context.Background(), info.ID, info.Confirmation, r.open("app")); err != nil {
				t.Fatal(err)
			}
			if c.cancel {
				if _, err := r.m.Cancel(info.ID); err != nil {
					t.Fatal(err)
				}
			}
			r.wait(info.ID, StateRunning)
			imports := r.drv.Transfers().Imports()
			stops := r.drv.Transfers().Stops()
			if len(stops) != c.stops {
				t.Fatalf("stops %d, want %d", len(stops), c.stops)
			}
			for _, imp := range imports {
				if imp.TimeLimit != limits.ImportTime {
					t.Fatalf("the driver was given the time limit %v, want %v", imp.TimeLimit, limits.ImportTime)
				}
			}
			if c.stops > 0 && (stops[0].Nonce != imports[0].Nonce || stops[0].Database[0] != "app") {
				t.Fatalf("stopped %+v, ran %+v", stops[0], imports[0])
			}
		})
	}
}

// A file that is not plain is shown so: no atomic claim, the driver's words
// on what is not classed, and the line from which nothing is claimed.
func TestAPlanOfAFileThatIsNotPlainClaimsNothingAfterItsFirstUnclassedLine(t *testing.T) {
	r := newRig(t, Limits{})
	info := r.ready("app", "CREATE TABLE a (b int);\nUPDATE a SET b = 1;\nCREATE TABLE c (d int);\n")
	p := info.Plan
	if p == nil || p.Atomic || !p.Unknown || p.From != 2 || p.Code == "" {
		t.Fatalf("plan %+v", p)
	}
	info = r.ready("app", "CREATE TABLE a (b int);\n")
	if p := info.Plan; p == nil || !p.Atomic || p.Unknown || p.From != 0 || p.Code != "" {
		t.Fatalf("plan of a plain file %+v", p)
	}
}

// One bound of disk holds across the managers of every sign-in that share it.
func TestTheDiskIsBoundedAcrossSignIns(t *testing.T) {
	disk := NewDisk(100)
	a, b := newRig(t, Limits{}), newRig(t, Limits{})
	a.m.UseDisk(disk)
	b.m.UseDisk(disk)
	first := a.ready("app", strings.Repeat("CREATE TABLE a (b int);\n", 3)) // 72 bytes
	if first.State != StateReady {
		t.Fatalf("first %+v", first)
	}
	info, err := b.m.NewImport(context.Background(), "app", b.open("app"), engine.ImportRequest{Database: engine.Path{"app"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.m.Upload(info.ID, strings.NewReader(strings.Repeat("CREATE TABLE a (b int);\n", 2)), b.open("app")); !errors.Is(err, ErrDiskFull) {
		t.Fatalf("a file past the shared bound: %v", err)
	}
	b.noFiles()
	if disk.Used() != 72 {
		t.Fatalf("used %d", disk.Used())
	}
	if _, err := a.m.Cancel(first.ID); err != nil {
		t.Fatal(err)
	}
	if disk.Used() != 0 {
		t.Fatalf("used %d after the file was removed", disk.Used())
	}
	if _, err := b.m.Upload(info.ID, strings.NewReader(strings.Repeat("CREATE TABLE a (b int);\n", 2)), b.open("app")); err != nil {
		t.Fatalf("after the first file was removed: %v", err)
	}
	if got := b.wait(info.ID, StateInspecting); got.State != StateReady {
		t.Fatalf("%+v", got)
	}
}

// The end of a command's input is bounded, plain, and only for a command that
// reads a file.
func TestTheInputsEndIsChecked(t *testing.T) {
	base := func() engine.Command {
		return engine.Command{Program: coretest.LoadProgram, Input: engine.StreamFile,
			Version: engine.VersionCheck{Args: []string{"--version"}, Pattern: `(\d+)`, Least: []int{1}}}
	}
	c := base()
	c.InputEnd = "\nCOMMIT;\n"
	if err := engine.CheckCommand(c); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*engine.Command){
		func(c *engine.Command) { c.InputEnd = strings.Repeat("x", engine.MaxInputEnd+1) },
		func(c *engine.Command) { c.InputEnd = "a\x00b" },
		func(c *engine.Command) { c.InputEnd = "\xff" },
		func(c *engine.Command) { c.InputEnd, c.Input = "COMMIT;", engine.StreamNone },
	} {
		c := base()
		change(&c)
		if err := engine.CheckCommand(c); err == nil {
			t.Fatalf("taken: %+v", c)
		}
	}
}

// The stop of an import is asked of the server while the client program still
// runs, and only then is the program ended: the driver can tell a client whose
// session it found and ended from one it could not find. A driver that could
// not confirm the stop (engine.CodeNotStopped) makes the job say so, failed
// with that code, never cancelled; a stop the driver confirmed leaves the job
// cancelled; an import that ended by itself asks no stop.
func TestAStopIsAskedWhileTheClientRunsAndTheJobSaysNoMoreThanIsKnown(t *testing.T) {
	notStopped := &engine.Error{Code: engine.CodeNotStopped, Position: -1, Message: "no session of the client was found"}
	for _, c := range []struct {
		name   string
		answer error
		gone   bool // the work cannot be opened for the stop
		stops  int64
		state  State
		code   string
	}{
		{"the driver confirmed the stop", nil, false, 1, StateCancelled, ""},
		{"the driver could not confirm it", notStopped, false, 1, StateFailed, string(engine.CodeNotStopped)},
		// A stop the driver could not even ask is no more a stop than one
		// it could not confirm: the job says not_stopped, never cancelled.
		{"the driver's connection failed", errors.New("the connection to the server was lost"), false, 1, StateFailed,
			string(engine.CodeNotStopped)},
		{"the driver answered another error", &engine.Error{Code: engine.CodeUnreachable, Position: -1, Message: "the server went away"},
			false, 1, StateFailed, string(engine.CodeNotStopped)},
		{"the work could not be opened", nil, true, 0, StateFailed, string(engine.CodeNotStopped)},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, DefaultLimits)
			r.drv.Transfers().SetStopAnswer(c.answer)
			var atKill atomic.Int64
			atKill.Store(-1)
			var gone atomic.Bool
			started := make(chan struct{})
			r.runner.Do = func(ctx context.Context, cmd engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
				gone.Store(c.gone)
				close(started)
				<-ctx.Done()
				atKill.Store(int64(len(r.drv.Transfers().Stops())))
				return ctx.Err()
			}
			open := r.open("app")
			opened := open.Work
			open.Work = func(ctx context.Context) (*work.Call, error) {
				if gone.Load() {
					return nil, errors.New("the connection's sign-in has ended")
				}
				return opened(ctx)
			}
			info := r.ready("app", "CREATE TABLE a (b int);\n")
			if _, err := r.m.Run(context.Background(), info.ID, info.Confirmation, open); err != nil {
				t.Fatal(err)
			}
			<-started
			if _, err := r.m.Cancel(info.ID); err != nil {
				t.Fatal(err)
			}
			info = r.wait(info.ID, StateRunning)
			if got := atKill.Load(); got != c.stops {
				t.Errorf("the client was ended after %d stops on the server, want %d: the stop was not asked while the client ran", got, c.stops)
			}
			if info.State != c.state || (c.code == "") != (info.Failure == nil) || info.Failure != nil && info.Failure.Code != c.code {
				t.Errorf("the job ended %s with %+v, want %s %q", info.State, info.Failure, c.state, c.code)
			}
			if wrapped := c.answer == nil || engine.CodeOf(c.answer) != engine.CodeNotStopped; info.Failure != nil && wrapped &&
				!strings.Contains(info.Failure.Message, "could not be confirmed ended on the server") {
				t.Errorf("the failure's words: %q", info.Failure.Message)
			}
		})
	}
}

// The driver's end of the client's session also ends the program, by itself
// and with an error of its own (a lost connection), while what the session ran
// may still be on the server: the driver's answer that it could not confirm
// the end stands, however the program ended after the stop was asked. Also
// when the program ends well once its session is gone.
func TestAStopAnsweredNotStoppedStandsHoweverTheProgramEndsAfterIt(t *testing.T) {
	for _, c := range []struct {
		name string
		end  error
	}{
		{"the program ends with an error of its own", errors.New("exit status 1")},
		{"the program ends well", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, DefaultLimits)
			r.drv.Transfers().SetStopAnswer(&engine.Error{Code: engine.CodeNotStopped, Position: -1, Message: "the connection of the import's client did not end in time"})
			cut := make(chan struct{})
			r.drv.Transfers().SetStopHook(func() {
				// The driver ends the client's session; the program ends
				// at once, while the driver still waits for the session.
				close(cut)
				time.Sleep(200 * time.Millisecond)
			})
			started := make(chan struct{})
			r.runner.Do = func(ctx context.Context, cmd engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
				close(started)
				select {
				case <-cut:
					log("ERROR 2013 (HY000): Lost connection to server during query")
					return c.end
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			info := r.ready("app", "CREATE TABLE a (b int);\n")
			if _, err := r.m.Run(context.Background(), info.ID, info.Confirmation, r.open("app")); err != nil {
				t.Fatal(err)
			}
			<-started
			if _, err := r.m.Cancel(info.ID); err != nil {
				t.Fatal(err)
			}
			info = r.wait(info.ID, StateRunning)
			if info.State != StateFailed || info.Failure == nil || info.Failure.Code != string(engine.CodeNotStopped) {
				t.Fatalf("the driver could not confirm the stop, yet the job ended %s with %+v", info.State, info.Failure)
			}
			if !strings.Contains(strings.Join(info.Log, "\n"), "could not be confirmed ended on the server") {
				t.Errorf("the job's log does not say so: %q", info.Log)
			}
		})
	}
}

// A feed that was not the whole file inspected ends the job failed, also for a
// command without an end of the input and a program that ends well: the file
// changed on the disk while it was fed, or the program did not read it to its
// end.
func TestAFeedThatWasNotTheFileInspectedIsNeverDone(t *testing.T) {
	const text = "CREATE TABLE a (b int);\n"
	for _, c := range []struct {
		name string
		with string // what the file holds once the program started
		read bool   // the program reads its input to the end
		code string
	}{
		{"the same length, other bytes", "GRANT ALL ON a TO pu;\n\n", true, CodeFileChanged},
		{"longer", text + "GRANT ALL ON a TO pu;\n", true, CodeFileChanged},
		{"shorter", "CREATE TABLE a;\n", true, CodeFileChanged},
		{"not read to its end", text, false, CodeInternal},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, Limits{})
			var path string
			r.runner.Do = func(ctx context.Context, cmd engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
				if err := os.WriteFile(path, []byte(c.with), 0o600); err != nil {
					return err
				}
				if !c.read {
					_, err := io.CopyN(io.Discard, in, 3)
					return err
				}
				_, err := io.Copy(io.Discard, in)
				return err
			}
			info := r.ready("app", text)
			if info.Plan == nil || info.Plan.InputEnd != "" {
				t.Fatalf("the command has an end of its input: %+v", info.Plan)
			}
			files := r.files()
			if len(files) != 1 {
				t.Fatalf("files %v", files)
			}
			path = filepath.Join(r.dir, files[0])
			if _, err := r.m.Run(context.Background(), info.ID, info.Confirmation, r.open("app")); err != nil {
				t.Fatal(err)
			}
			info = r.wait(info.ID, StateRunning)
			if info.State != StateFailed || info.Failure == nil || info.Failure.Code != c.code {
				t.Fatalf("ended %s with %+v", info.State, info.Failure)
			}
			r.noFiles()
		})
	}
}
