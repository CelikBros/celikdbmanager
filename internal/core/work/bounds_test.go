package work

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// manyWorkspace is a workspace whose source knows the connections c0 to c39.
func manyWorkspace(t *testing.T) (*Workspace, coretest.Driver) {
	t.Helper()
	reg, d := registry(t)
	src := func(id string) (engine.Target, engine.Secrets, any, error) {
		var n int
		if _, err := fmt.Sscanf(id, "c%d", &n); err != nil || n < 0 || n >= 40 {
			return engine.Target{}, nil, nil, ErrUnknownConnection
		}
		return engine.Target{Driver: coretest.ID, Values: map[string]string{"user": id}},
			engine.Secrets{"password": engine.NewSecret(coretest.Password)}, "about " + id, nil
	}
	w := New(Options{Registry: reg, Source: src})
	t.Cleanup(func() { _ = w.Close() })
	return w, d
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("waited in vain for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// The reviewer saved 40 connections to one server and opened them all: 40
// engine sessions. At most MaxConnections are open, those being opened
// included.
func TestOpenConnectionsAreBounded(t *testing.T) {
	w, d := manyWorkspace(t)
	ctx := context.Background()
	// Half of them are held in their sign-in: they count as well.
	release := d.HoldOpens()
	var wg sync.WaitGroup
	for i := range MaxConnections / 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := w.Session(ctx, fmt.Sprintf("c%d", i)); err != nil {
				t.Error(err)
			}
		}()
	}
	waitFor(t, "the held sign-ins", func() bool { return d.HeldOpens() == MaxConnections/2 })
	release()
	wg.Wait()
	for i := MaxConnections / 2; i < MaxConnections; i++ {
		if _, _, err := w.Session(ctx, fmt.Sprintf("c%d", i)); err != nil {
			t.Fatalf("connection %d: %v", i+1, err)
		}
	}
	if _, _, err := w.Session(ctx, "c39"); !errors.Is(err, ErrTooManyConnections) {
		t.Fatalf("a seventeenth connection: %v", err)
	}
	// One already open is still served.
	if _, _, err := w.Session(ctx, "c0"); err != nil {
		t.Fatalf("an open connection: %v", err)
	}
	if n := d.OpenSessions(); n != MaxConnections {
		t.Fatalf("%d engine sessions open, want %d", n, MaxConnections)
	}
	w.CloseConnection("c0")
	if _, _, err := w.Session(ctx, "c39"); err != nil {
		t.Fatalf("a connection after one was closed: %v", err)
	}

	// Opened together, they stay within the bound as well.
	w2, d2 := manyWorkspace(t)
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := w2.Session(ctx, fmt.Sprintf("c%d", i)); err != nil && !errors.Is(err, ErrTooManyConnections) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := d2.OpenSessions(); n != MaxConnections {
		t.Fatalf("40 opened together: %d engine sessions open, want %d", n, MaxConnections)
	}
}

// The reviewer held 60 connection tests at once inside the engine sign-in. At
// most MaxTests are under way; one more is refused at once.
func TestConnectionTestsAreBounded(t *testing.T) {
	w, d := manyWorkspace(t)
	drv, _ := w.reg.Driver(coretest.ID)
	target := engine.Target{Driver: coretest.ID, Values: map[string]string{"user": "u"}}
	secrets := engine.Secrets{"password": engine.NewSecret(coretest.Password)}
	release := d.HoldOpens()
	defer release()
	var wg sync.WaitGroup
	for range MaxTests {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if server, err := w.Test(context.Background(), drv, target, secrets); err != nil || server.User != "u" {
				t.Errorf("%+v %v", server, err)
			}
		}()
	}
	waitFor(t, "the held tests", func() bool { return d.HeldOpens() == MaxTests })
	third := make(chan error, 1)
	go func() {
		_, err := w.Test(context.Background(), drv, target, secrets)
		third <- err
	}()
	select {
	case err := <-third:
		if !errors.Is(err, ErrTooManyTests) {
			t.Fatalf("a third test: %v", err)
		}
	case <-time.After(time.Second):
		release()
		t.Fatal("a third test was not refused at once")
	}
	release()
	wg.Wait()
	if d.OpenSessions() != 0 {
		t.Fatalf("a test left %d engine sessions open", d.OpenSessions())
	}
	if _, err := w.Test(context.Background(), drv, target, secrets); err != nil {
		t.Fatalf("a test after the others ended: %v", err)
	}
}

// An open racing a close: the connection is closed (or edited, or deleted)
// while its sign-in is under way. The sign-in is told to stop; if it opened a
// session all the same (here the stub's held sign-in is let go at the same
// moment, and either may come first), that session is closed at once, never
// kept where nothing would close it. The open answers that the connection is
// not open.
func TestAnOpenRacingACloseLeavesNothingOpen(t *testing.T) {
	w, d, _ := workspace(t)
	release := d.HoldOpens()
	defer release()
	opened := make(chan error, 1)
	go func() {
		_, _, err := w.Session(context.Background(), "c1")
		opened <- err
	}()
	waitFor(t, "the held sign-in", func() bool { return d.HeldOpens() == 1 })
	w.CloseConnection("c1")
	release()
	if err := <-opened; !errors.Is(err, ErrNotOpen) {
		t.Fatalf("the open that raced the close: %v", err)
	}
	made := len(d.Sessions())
	if n := d.OpenSessions(); n != 0 || made > 1 {
		t.Fatalf("%d engine sessions open of %d", n, made)
	}
	w.mu.Lock()
	n := len(w.conns)
	w.mu.Unlock()
	if n != 0 || w.IsOpen("c1") {
		t.Fatalf("%d entries left; open %v", n, w.IsOpen("c1"))
	}
	// The connection opens again afterwards, with a sign-in of its own.
	if _, _, err := w.Session(context.Background(), "c1"); err != nil || len(d.Sessions()) != made+1 {
		t.Fatalf("opening again: %v, %d sign-ins", err, len(d.Sessions()))
	}
}

// A console open racing a close of its connection, and one racing the end of
// the workspace: the engine console comes into being after the close, and the
// core must close it itself. (The stub's held console opening does not honour
// its context, as a driver might not: the close is told to stop it, and closes
// the session only once the opening has returned.)
func TestAConsoleOpenRacingACloseLeavesNothingOpen(t *testing.T) {
	for _, c := range []struct {
		name  string
		close func(w *Workspace)
		want  error
	}{
		{"the connection closed", func(w *Workspace) { w.CloseConnection("c1") }, ErrNotOpen},
		{"the workspace closed", func(w *Workspace) { _ = w.Close() }, ErrEnded},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, d, _ := workspace(t)
			if _, _, err := w.Session(context.Background(), "c1"); err != nil {
				t.Fatal(err)
			}
			release := d.HoldConsoles()
			defer release()
			opened := make(chan error, 1)
			go func() {
				_, err := w.NewConsole(context.Background(), "c1", nil)
				opened <- err
			}()
			waitFor(t, "the held console", func() bool { return d.HeldConsoles() == 1 })
			closed := make(chan struct{})
			go func() {
				defer close(closed)
				c.close(w)
			}()
			waitFor(t, "the close to begin", func() bool {
				w.mu.Lock()
				defer w.mu.Unlock()
				return len(w.conns) == 0
			})
			if d.OpenSessions() != 1 {
				t.Fatal("the session was closed while a console was being opened on it")
			}
			release()
			<-closed
			if err := <-opened; !errors.Is(err, c.want) {
				t.Fatalf("the console open that raced: %v", err)
			}
			waitFor(t, "everything closed", func() bool { return d.OpenConsoles() == 0 && d.OpenSessions() == 0 })
		})
	}
}

func run(t *testing.T, script string) (*RunResult, *Console) {
	t.Helper()
	w, _, _ := workspace(t)
	cid, err := w.NewConsole(context.Background(), "c1", nil)
	if err != nil {
		t.Fatal(err)
	}
	k, _ := w.Console("c1", cid)
	res, err := k.Run(context.Background(), script, "", engine.Limits{Timeout: time.Minute, MaxRows: 1000, MaxCellBytes: 4096})
	if err != nil {
		t.Fatal(err)
	}
	return res, k
}

// answerCost counts a run's result as cost.go does.
func answerCost(r *RunResult) int {
	n := runOverhead
	for _, res := range r.Results {
		n += statementCost(res.Statement)
		for _, set := range res.Sets {
			n += resultOverhead + ColumnsCost(set.Columns)
			for _, m := range set.Messages {
				n += TextCost(m)
			}
			for _, row := range set.Rows {
				n += RowCost(row)
			}
		}
	}
	return n
}

// The reviewer's statement: 2,000 results of 100 columns, no rows and 20
// notices of 1 KiB each, about 60 MiB of which the run kept everything. Every
// part of a result counts against the budget now.
func TestEveryPartOfAResultCountsAgainstTheRunsBudget(t *testing.T) {
	var before runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	res, _ := run(t, "many 2000 100 20 1024; select 1")
	if res.Statements != 2 || len(res.Results) != 1 {
		t.Fatalf("%d statements, %d results", res.Statements, len(res.Results))
	}
	first := res.Results[0]
	if !errors.Is(first.Err, ErrResultTooLarge) {
		t.Fatalf("the statement past the budget ended with %v", first.Err)
	}
	perResult := resultOverhead + 20*TextCost(strings.Repeat("n", 1024))
	for i := range 100 {
		perResult += ColumnCost(engine.Column{Name: fmt.Sprintf("c%d", i), Type: "text", Class: engine.ClassText})
	}
	fit := (RunBudget - runOverhead - statementCost(first.Statement) - statementCost(engine.Statement{Text: "select 1"})) / perResult
	if len(first.Sets) != fit || fit >= 2000 {
		t.Fatalf("%d results kept, want the %d that fit", len(first.Sets), fit)
	}
	if n := answerCost(res); n > RunBudget {
		t.Fatalf("the answer counts %d, more than the budget", n)
	}
	var after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&after)
	if grown := int64(after.HeapAlloc) - int64(before.HeapAlloc); grown > 3*RunBudget {
		t.Fatalf("the run holds %d bytes", grown)
	}

	// Results with no columns and no messages count as well: a statement
	// cannot make an answer of any size out of empty results.
	res, _ = run(t, "many 1000000 0 0 0")
	if !errors.Is(res.Results[0].Err, ErrResultTooLarge) || len(res.Results[0].Sets) >= 1000000 {
		t.Fatalf("a million empty results: %d kept, %v", len(res.Results[0].Sets), res.Results[0].Err)
	}
	// Within the budget nothing is cut.
	res, _ = run(t, "many 10 3 2 10; select 1")
	if len(res.Results) != 2 || res.Results[0].Err != nil || len(res.Results[0].Sets) != 10 ||
		len(res.Results[0].Sets[0].Columns) != 3 || len(res.Results[0].Sets[0].Messages) != 2 {
		t.Fatalf("a small run: %+v", res.Results[0])
	}
}

// The statements' texts count too, all of them at once, before anything runs.
func TestAScriptTooLargeToRepeatIsRefusedBeforeAnythingRuns(t *testing.T) {
	w, _, _ := workspace(t)
	cid, err := w.NewConsole(context.Background(), "c1", nil)
	if err != nil {
		t.Fatal(err)
	}
	k, _ := w.Console("c1", cid)
	// Each "<" is written as six bytes.
	script := "select 1; select '" + strings.Repeat("<", RunBudget/6+1) + "'"
	if _, err := k.Run(context.Background(), script, "", limits); !errors.Is(err, ErrScriptTooLarge) {
		t.Fatalf("a script whose texts pass the budget: %v", err)
	}
	if ran := k.ec.(*coretest.Console).Ran(); len(ran) != 0 {
		t.Fatalf("%d statements of a refused script ran", len(ran))
	}
}

// The run says how many statements the script held, so that what did not run
// after an error can be told.
func TestARunSaysHowManyStatementsTheScriptHeld(t *testing.T) {
	res, _ := run(t, "select 1; fail; select 2; select 3")
	if res.Statements != 4 || len(res.Results) != 2 || res.Results[1].Err == nil {
		t.Fatalf("%d statements, %d results", res.Statements, len(res.Results))
	}
	res, _ = run(t, "select 1; select 2")
	if res.Statements != 2 || len(res.Results) != 2 {
		t.Fatalf("%d statements, %d results", res.Statements, len(res.Results))
	}
}

func TestAnEngineMessageIsBounded(t *testing.T) {
	short := strings.Repeat("é", 100)
	if EngineMessage(short) != short {
		t.Fatal("a short message was changed")
	}
	long := strings.Repeat("é", EngineMessageBytes)
	cut := EngineMessage(long)
	if len(cut) > EngineMessageBytes || !strings.HasSuffix(cut, "…") || !strings.HasPrefix(long, strings.TrimSuffix(cut, "…")) {
		t.Fatalf("the cut message: %d bytes", len(cut))
	}
}
