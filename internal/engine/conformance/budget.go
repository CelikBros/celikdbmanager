package conformance

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// BudgetFixture is what the suite needs to prove the options of a sign-in
// (engine.OpenOptions): a budget of connections the driver keeps whatever its
// callers do, a refused connection said as such, and the refusal of a
// privileged user.
type BudgetFixture struct {
	// Limited signs in as a user without rights beyond its own databases,
	// whom the engine itself lets hold at most one connection at a time (the
	// engine's own limit for the user, so that a second connection the
	// driver opened would be refused by the engine, not only counted).
	Limited Login
	// Scope is a container, at the innermost level, holding a table
	// "budget_rows" that Limited may read and change: n integer key and
	// label text, rows 1 to 250.
	Scope engine.Path
	// Other is a second container Limited may list, outside Scope's
	// database where the engine has one (a connection bound to one
	// database cannot reach the other).
	Other engine.Path
	// Sessions counts, as the engine's administrator sees it, the sessions
	// Limited's user holds on the server now.
	Sessions func() int
	// Spend holds a connection as Limited's user from outside the driver,
	// as another program of the same user would, until release is called.
	Spend func(t *testing.T) (release func())
	// Lift lets Limited's user hold two connections at a time, until
	// restore is called.
	Lift func(t *testing.T) (restore func())
	// Privileged are sign-ins the driver must refuse under
	// OpenOptions.RefusePrivileged, each with the words it must name.
	Privileged []PrivilegedLogin
	// Sleep is Harness.Sleep.
	Sleep func(seconds int) string
	// Begin and Rollback are the engine's statements that open and end a
	// transaction in a console.
	Begin, Rollback string
}

// PrivilegedLogin is a sign-in the driver must refuse as privileged, and the
// words of engine.Error.Details the refusal must hold (in any order).
type PrivilegedLogin struct {
	Name    string
	Login   Login
	Details []string
}

// budgetWait is the wait the suite gives its budgets: short, so that a
// refusal comes soon.
const budgetWait = 2 * time.Second

// sampler counts the sessions of the limited user while a check runs, and
// keeps the most it saw.
type sampler struct {
	most atomic.Int64
	stop chan struct{}
	done chan struct{}
}

func sample(count func() int) *sampler {
	s := &sampler{stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(s.done)
		for {
			if n := int64(count()); n > s.most.Load() {
				s.most.Store(n)
			}
			select {
			case <-s.stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	return s
}

func (s *sampler) end() int {
	close(s.stop)
	<-s.done
	return int(s.most.Load())
}

func openWith(t *testing.T, h Harness, l Login, o engine.OpenOptions) engine.Session {
	t.Helper()
	s, err := engine.OpenWith(context.Background(), h.Driver, l.Target, l.Secrets, o)
	if err != nil {
		t.Fatalf("sign-in with %+v: %v", o, err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func wantCode(t *testing.T, what string, err error, code engine.Code) *engine.Error {
	t.Helper()
	var ee *engine.Error
	if !errors.As(err, &ee) || ee.Code != code {
		t.Fatalf("%s: %v, want %s", what, err, code)
	}
	return ee
}

func budget(t *testing.T, h Harness) {
	if h.Budget == nil {
		t.Fatal("the harness gives no budget fixture: every driver must keep a sign-in's options (engine.OpenOptions)")
	}
	if _, ok := h.Driver.(engine.OptionsOpener); !ok {
		t.Fatal("the driver does not open with options (engine.OptionsOpener)")
	}
	f := h.Budget(t)
	ctx := context.Background()
	one := engine.OpenOptions{Connections: 1, Wait: budgetWait, RefusePrivileged: true, MaxRow: engine.MaxRowLimit * 16}
	rows := engine.Ref{Path: f.Scope, Kind: engine.KindTable, Name: "budget_rows"}
	byN := []engine.Order{{Column: "n"}}

	t.Run("a privileged user is refused with the ways its rights reach, and only under the option", func(t *testing.T) {
		for _, p := range f.Privileged {
			_, err := engine.OpenWith(ctx, h.Driver, p.Login.Target, p.Login.Secrets, one)
			ee := wantCode(t, p.Name, err, engine.CodePrivileged)
			got, want := slices.Clone(ee.Details), slices.Clone(p.Details)
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("%s: refused for %v, want %v", p.Name, ee.Details, p.Details)
			}
			if ee.Message == "" {
				t.Errorf("%s: the refusal says nothing", p.Name)
			}
			s, err := h.Driver.Open(ctx, p.Login.Target, p.Login.Secrets)
			if err != nil {
				t.Fatalf("%s: without the option the sign-in is refused: %v", p.Name, err)
			}
			_ = s.Close()
		}
		for _, l := range []Login{h.Plain, f.Limited} {
			s, err := engine.OpenWith(ctx, h.Driver, l.Target, l.Secrets, one)
			if err != nil {
				t.Fatalf("a user without rights beyond its databases is refused: %v", err)
			}
			_ = s.Close()
		}
		if len(f.Privileged) == 0 {
			t.Fatal("the fixture names no privileged sign-in")
		}
	})

	t.Run("one connection: everything the screens do works in order and side by side, and the engine never sees a second", func(t *testing.T) {
		watch := sample(f.Sessions)
		s := openWith(t, h, f.Limited, one)
		steps := []struct {
			name string
			do   func() error
		}{
			{"list the containers", func() error { _, err := s.List(ctx, nil, ""); return err }},
			{"list the scope", func() error { _, err := s.List(ctx, f.Scope, ""); return err }},
			{"list another database", func() error { _, err := s.List(ctx, f.Other, ""); return err }},
			{"kinds", func() error { _, err := s.Kinds(ctx, f.Scope); return err }},
			{"describe", func() error { _, err := s.Describe(ctx, rows); return err }},
			{"read", func() error {
				r, err := s.Read(ctx, engine.ReadRequest{Relation: rows, Sort: byN, Limits: Limits})
				if err != nil {
					return err
				}
				for r.Next(ctx) {
				}
				if err := r.Err(); err != nil {
					return err
				}
				return r.Close()
			}},
			{"count", func() error { _, err := s.Count(ctx, engine.CountRequest{Relation: rows, Limits: Limits}); return err }},
			{"activity", func() error { _, err := s.Activity(ctx); return err }},
			{"a console", func() error {
				c, err := s.Console(ctx, f.Scope)
				if err != nil {
					return err
				}
				defer c.Close()
				_, err = run(c, ctx, "SELECT 1", Limits)
				return err
			}},
			{"list the scope again", func() error { _, err := s.List(ctx, f.Scope, ""); return err }},
		}
		for _, st := range steps {
			if err := st.do(); err != nil {
				t.Fatalf("%s: %v", st.name, err)
			}
		}

		// A count beside a read whose rows are still open waits for the
		// read's connection, and is answered once the read is closed.
		r, err := s.Read(ctx, engine.ReadRequest{Relation: rows, Sort: byN, Limits: Limits})
		if err != nil {
			t.Fatal(err)
		}
		counted := make(chan error, 1)
		go func() { _, err := s.Count(ctx, engine.CountRequest{Relation: rows, Limits: Limits}); counted <- err }()
		select {
		case err := <-counted:
			t.Fatalf("a count ran beside an open read on one connection: %v", err)
		case <-time.After(300 * time.Millisecond):
		}
		_ = r.Close()
		if err := <-counted; err != nil {
			t.Fatalf("the count after the read: %v", err)
		}

		// Many calls at once wait their turn and are all answered.
		var wg sync.WaitGroup
		errs := make(chan error, 6)
		for i := range 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				var err error
				if i%2 == 0 {
					_, err = s.List(ctx, f.Scope, "")
				} else {
					_, err = s.Describe(ctx, rows)
				}
				errs <- err
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("a call made beside others: %v", err)
			}
		}
		if most := watch.end(); most > 1 {
			t.Fatalf("the engine saw %d sessions of the user at once, under a budget of one", most)
		}
	})

	t.Run("a console's open transaction holds the connection, is said to hold it, and is kept", func(t *testing.T) {
		watch := sample(f.Sessions)
		s := openWith(t, h, f.Limited, one)
		c, err := s.Console(ctx, f.Scope)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_, err = s.List(ctx, f.Scope, "")
		ee := wantCode(t, "a listing beside an open console", err, engine.CodeConnectionBusy)
		if !slices.Equal(ee.Details, []string{engine.DetailConsole}) || ee.Message == "" {
			t.Fatalf("busy says %v: %q", ee.Details, ee.Message)
		}
		if _, err := run(c, ctx, f.Begin, Limits); err != nil {
			t.Fatal(err)
		}
		// The console stands in the scope, where the table's plain name
		// reaches it.
		if _, err := run(c, ctx, "UPDATE budget_rows SET label = 'held' WHERE n = 1", Limits); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		_, err = s.Read(ctx, engine.ReadRequest{Relation: rows, Sort: byN, Limits: Limits})
		ee = wantCode(t, "a read beside an open transaction", err, engine.CodeConnectionBusy)
		if !slices.Equal(ee.Details, []string{engine.DetailConsoleTransaction}) {
			t.Fatalf("busy says %v", ee.Details)
		}
		if waited := time.Since(start); waited < budgetWait-100*time.Millisecond || waited > budgetWait+5*time.Second {
			t.Fatalf("the read waited %v, the budget's wait is %v", waited, budgetWait)
		}
		if !c.InTransaction() {
			t.Fatal("the console's transaction was ended to make room")
		}
		out, err := run(c, ctx, "SELECT label FROM budget_rows WHERE n = 1", Limits)
		if err != nil || len(out.results) != 1 || len(out.results[0].rows) != 1 || out.results[0].rows[0][0].Text != "held" {
			t.Fatalf("the console's transaction does not see its own change: %v %+v", err, out)
		}
		if _, err := run(c, ctx, f.Rollback, Limits); err != nil {
			t.Fatal(err)
		}
		_ = c.Close()
		if _, err := s.List(ctx, f.Scope, ""); err != nil {
			t.Fatalf("a listing once the console closed: %v", err)
		}
		if most := watch.end(); most > 1 {
			t.Fatalf("the engine saw %d sessions of the user at once", most)
		}
	})

	// A driver whose engine needs a second connection to stop a statement,
	// and finds none free, lets the statement end at its time limit (here 3
	// seconds) and keeps its connection: either way the statement ends long
	// before its 30 seconds, the console goes on, and so does the session.
	t.Run("a stopped statement ends, within the budget, and the console and the session go on", func(t *testing.T) {
		watch := sample(f.Sessions)
		s := openWith(t, h, f.Limited, one)
		c, err := s.Console(ctx, f.Scope)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		stmtCtx, stop := context.WithCancel(ctx)
		ran := make(chan error, 1)
		short := Limits
		short.Timeout = 3 * time.Second
		go func() { _, err := run(c, stmtCtx, f.Sleep(30), short); ran <- err }()
		time.Sleep(500 * time.Millisecond)
		stop()
		select {
		case err := <-ran:
			if err == nil {
				t.Fatal("the stopped statement ran to its end")
			}
		case <-time.After(15 * time.Second):
			t.Fatal("the stopped statement did not end")
		}
		if _, err := run(c, ctx, "SELECT 1", Limits); err != nil {
			t.Fatalf("the console after the stop: %v", err)
		}
		_ = c.Close()
		if _, err := s.List(ctx, f.Scope, ""); err != nil {
			t.Fatalf("the session after the stop: %v", err)
		}
		if most := watch.end(); most > 1 {
			t.Fatalf("the engine saw %d sessions of the user at once", most)
		}
	})

	t.Run("a budget spent by another program of the same user is said as a connection limit, in both ways", func(t *testing.T) {
		release := f.Spend(t)
		defer release()
		_, err := engine.OpenWith(ctx, h.Driver, f.Limited.Target, f.Limited.Secrets, one)
		ee := wantCode(t, "the panel's way", err, engine.CodeConnectionLimit)
		if ee.Message == "" {
			t.Fatal("the refusal says nothing")
		}
		_, err = h.Driver.Open(ctx, f.Limited.Target, f.Limited.Secrets)
		wantCode(t, "the stand-alone way", err, engine.CodeConnectionLimit)
	})

	t.Run("two connections: two consoles, and a third is refused as busy", func(t *testing.T) {
		restore := f.Lift(t)
		defer restore()
		watch := sample(f.Sessions)
		two := one
		two.Connections = 2
		s := openWith(t, h, f.Limited, two)
		a, err := s.Console(ctx, f.Scope)
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		if _, err := s.Count(ctx, engine.CountRequest{Relation: rows, Limits: Limits}); err != nil {
			t.Fatalf("a count beside one console: %v", err)
		}
		b, err := s.Console(ctx, f.Scope)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		_, err = s.Console(ctx, f.Scope)
		ee := wantCode(t, "a third console", err, engine.CodeConnectionBusy)
		if !slices.Equal(ee.Details, []string{engine.DetailConsole}) {
			t.Fatalf("busy says %v", ee.Details)
		}
		_ = b.Close()
		if _, err := s.List(ctx, f.Scope, ""); err != nil {
			t.Fatalf("a listing once a console closed: %v", err)
		}
		if most := watch.end(); most > 2 {
			t.Fatalf("the engine saw %d sessions of the user at once, under a budget of two", most)
		}
	})

	t.Run("options out of their bounds are refused before anything is opened", func(t *testing.T) {
		for _, o := range []engine.OpenOptions{{Connections: -1}, {Wait: -time.Second}, {MaxRow: 1024}} {
			if _, err := engine.OpenWith(ctx, h.Driver, f.Limited.Target, f.Limited.Secrets, o); !errors.Is(err, engine.ErrOpenOptions) {
				t.Fatalf("%+v: %v", o, err)
			}
		}
	})
}
