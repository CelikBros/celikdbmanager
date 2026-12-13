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
	// Everyone are rights given to every user of the server at once (PUBLIC,
	// where the engine has it); none where the engine cannot give one.
	Everyone []EveryoneGrant
	// Sleep is Harness.Sleep.
	Sleep func(seconds int) string
	// Begin and Rollback are the engine's statements that open and end a
	// transaction in a console.
	Begin, Rollback string
	// ReadOther is a statement that, run in a console in Scope, reads the
	// table budget_rows of Other's database, written as the engine writes a
	// name qualified with its database. Limited may read it there.
	ReadOther string
	// Inside, when set, signs in as a user like Limited (at most one
	// connection at a time, its sessions counted by InsideSessions) whose
	// rights are all inside Scope's database: the sign-ins bound to a list
	// of Scope's database use it, for a driver that refuses Limited bound
	// to that list. Unset, they use Limited.
	Inside         Login
	InsideSessions func() int
}

// PrivilegedLogin is a sign-in the driver must refuse as privileged, and the
// words of engine.Error.Details the refusal must hold (in any order).
type PrivilegedLogin struct {
	Name    string
	Login   Login
	Details []string
}

// EveryoneGrant is a right given to every user at once. Grant gives it and
// returns what takes it back, which also checks that every user's grants are
// as they were before; the fixture takes it back as well should the test end
// before. Under OpenOptions.RefusePrivileged, bound to Scope's database,
// Limited is then refused naming Details (in any order), or let in when
// Details is empty: a right every user holds counts as the user's own.
type EveryoneGrant struct {
	Name    string
	Grant   func(t *testing.T) (revoke func())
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

	t.Run("a right given to every user counts as the user's own", func(t *testing.T) {
		everyone(t, h, f)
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
		if defs, ok := s.(engine.Definitions); ok && s.Features().Has(engine.DefinitionChange) {
			steps = append(steps, struct {
				name string
				do   func() error
			}{"a view made, read and dropped", func() error { return definitionRoundTrip(ctx, defs, f.Scope) }})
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
		start := time.Now()
		go func() { _, err := run(c, stmtCtx, f.Sleep(30), short); ran <- err }()
		time.Sleep(500 * time.Millisecond)
		stop()
		select {
		case err := <-ran:
			if err == nil {
				t.Fatal("the stopped statement ran to its end")
			}
			// A statement that ran on to its time limit was not stopped,
			// and is not said to be (engine.CodeNotStopped).
			if took := time.Since(start); engine.CodeOf(err) == engine.CodeStopped && took >= short.Timeout {
				t.Fatalf("answered %v after %v: the statement ended at its time limit, not by the stop", err, took)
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

	t.Run("a sign-in bound to a list of databases reaches, lists and opens only those", func(t *testing.T) {
		listedDatabases(t, h, f)
	})

	t.Run("exports and imports: none under a budget, and only the listed databases under a list", func(t *testing.T) {
		transferUnderOptions(t, h, f)
	})

	t.Run("options out of their bounds are refused before anything is opened", func(t *testing.T) {
		for _, o := range []engine.OpenOptions{{Connections: -1}, {Wait: -time.Second}, {MaxRow: 1024}} {
			if _, err := engine.OpenWith(ctx, h.Driver, f.Limited.Target, f.Limited.Secrets, o); !errors.Is(err, engine.ErrOpenOptions) {
				t.Fatalf("%+v: %v", o, err)
			}
		}
	})
}

// listedDatabases proves engine.OpenOptions.Databases: a sign-in bound to Scope's
// database never reads a table of a database outside its list (either the
// sign-in of Limited, whose rights reach Other's database, is refused with
// engine.CodeDatabaseNotListed, or its console's read of Other's table is
// refused); it lists only Scope's database among the server's databases,
// counts only it, works in it, and refuses a place, a plan or a console in
// Other's database with engine.CodeDatabaseNotListed without a connection
// more; a list that does not hold the database the target's values name
// refuses the sign-in.
func listedDatabases(t *testing.T, h Harness, f BudgetFixture) {
	ctx := context.Background()
	scopeDB, otherDB := f.Scope[0], f.Other[0]
	if scopeDB == otherDB {
		t.Fatal("the fixture's Scope and Other are in the same database")
	}
	o := engine.OpenOptions{Connections: 1, Wait: budgetWait, Databases: []string{scopeDB}}
	if f.ReadOther == "" {
		t.Fatal("the fixture names no statement that reads Other's table")
	}

	// Limited's rights reach Other's database: bound to Scope's, it never
	// reads Other's table.
	reached := false
	if s, err := engine.OpenWith(ctx, h.Driver, f.Limited.Target, f.Limited.Secrets, o); err != nil {
		wantCode(t, "a sign-in bound to a list, whose user's rights reach outside it", err, engine.CodeDatabaseNotListed)
	} else {
		reached = true
		c, err := s.Console(ctx, f.Scope)
		if err != nil {
			t.Fatalf("a console in the listed database: %v", err)
		}
		if got, err := run(c, ctx, f.ReadOther, Limits); err == nil {
			t.Fatalf("a console bound to a list read a table of a database outside it: %+v", got)
		}
		_ = c.Close()
		_ = s.Close()
	}

	in, sessions := f.Limited, f.Sessions
	if f.Inside.Target.Driver != "" {
		in, sessions = f.Inside, f.InsideSessions
	}
	if home, has := engine.DatabaseOf(h.Driver.ConnectionForm(), in.Target.Values); has && home != "" {
		bad := o
		bad.Databases = []string{otherDB}
		_, err := engine.OpenWith(ctx, h.Driver, in.Target, in.Secrets, bad)
		wantCode(t, "a list without the target's database", err, engine.CodeDatabaseNotListed)
	}
	for deadline := time.Now().Add(10 * time.Second); sessions() > 0 && time.Now().Before(deadline); {
		time.Sleep(50 * time.Millisecond)
	}
	s := openWith(t, h, in, o)
	watch := sample(sessions)

	var names []string
	for after := ""; ; {
		page, err := s.List(ctx, nil, after, engine.KindDatabase)
		if err != nil {
			t.Fatalf("the server's databases: %v", err)
		}
		for _, obj := range page.Objects {
			names = append(names, obj.Ref.Name)
		}
		if !page.More || len(page.Objects) == 0 {
			break
		}
		after = page.Objects[len(page.Objects)-1].Ref.Name
	}
	if !slices.Equal(names, []string{scopeDB}) {
		t.Fatalf("the server's databases under a list of %q: %q", scopeDB, names)
	}
	counts, err := s.Kinds(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range counts {
		if c.Kind == engine.KindDatabase && c.Count != 1 {
			t.Fatalf("the databases counted under a list of one: %d", c.Count)
		}
	}
	if _, err := s.List(ctx, f.Scope, ""); err != nil {
		t.Fatalf("a listing in the listed database: %v", err)
	}

	inOther := engine.Ref{Path: f.Other, Kind: engine.KindTable, Name: "budget_rows"}
	otherObj := engine.Ref{Kind: engine.KindDatabase, Name: otherDB}
	for name, call := range map[string]func() error{
		"list":     func() error { _, err := s.List(ctx, f.Other, ""); return err },
		"kinds":    func() error { _, err := s.Kinds(ctx, f.Other); return err },
		"describe": func() error { _, err := s.Describe(ctx, inOther); return err },
		"read":     func() error { _, err := s.Read(ctx, engine.ReadRequest{Relation: inOther}); return err },
		"count":    func() error { _, err := s.Count(ctx, engine.CountRequest{Relation: inOther}); return err },
		"outline":  func() error { _, err := s.Outline(ctx, otherObj); return err },
		"facts":    func() error { _, err := s.Facts(ctx, otherObj); return err },
		"plan": func() error {
			_, err := s.Plan(ctx, engine.ChangeRequest{Relation: inOther, Kind: engine.ChangeInsert})
			return err
		},
		"console": func() error {
			c, err := s.Console(ctx, f.Other)
			if err == nil {
				_ = c.Close()
			}
			return err
		},
	} {
		err := call()
		wantCode(t, name+" in a database outside the list", err, engine.CodeDatabaseNotListed)
	}
	if tables, ok := s.(engine.Tables); ok {
		inScope := engine.Ref{Path: f.Scope, Kind: engine.KindTable, Name: "budget_rows"}
		rename := []engine.TableOp{{Kind: engine.OpRenameTable, Name: "budget_rows_named"}}
		pointsOut := []engine.TableOp{{Kind: engine.OpAddConstraint, Constraint: &engine.ConstraintDef{
			Kind: "foreign", Columns: []string{"id"}, Target: &inOther, TargetColumns: []string{"id"},
		}}}
		madeOut := []engine.TableOp{{Kind: engine.OpMakeTable, Table: &engine.TableDef{Name: "budget_rows", Constraints: []engine.ConstraintDef{
			{Kind: "foreign", Columns: []string{"id"}, Target: &inOther, TargetColumns: []string{"id"}},
		}}}}
		for name, call := range map[string]func() error{
			"table form": func() error { _, err := tables.TableForm(ctx, f.Other); return err },
			"table def":  func() error { _, err := tables.TableDef(ctx, inOther); return err },
			"table plan": func() error {
				_, err := tables.PlanTable(ctx, engine.TableRequest{Table: inOther, Ops: rename})
				return err
			},
			"table plan with a foreign key that points outside": func() error {
				_, err := tables.PlanTable(ctx, engine.TableRequest{Table: inScope, Ops: pointsOut})
				return err
			},
			"table made with a foreign key that points outside": func() error {
				_, err := tables.PlanTable(ctx, engine.TableRequest{Table: inScope, Ops: madeOut})
				return err
			},
		} {
			err := call()
			wantCode(t, name+" in a database outside the list", err, engine.CodeDatabaseNotListed)
		}
	}
	if defs, ok := s.(engine.Definitions); ok {
		inOtherView := engine.DefinitionRef{Path: f.Other, Kind: engine.KindView, Name: "budget_view"}
		for name, call := range map[string]func() error{
			"definition kinds": func() error { _, err := defs.DefinitionKinds(ctx, f.Other); return err },
			"definition":       func() error { _, err := defs.Definition(ctx, inOtherView); return err },
			"definition plan": func() error {
				_, err := defs.PlanDefinition(ctx, engine.DefinitionRequest{Op: engine.DefinitionDrop, Object: inOtherView, Mark: "m"})
				return err
			},
		} {
			err := call()
			wantCode(t, name+" in a database outside the list", err, engine.CodeDatabaseNotListed)
		}
	}
	if tr, ok := s.(engine.Transfers); ok {
		for name, call := range transferCalls(ctx, tr, f.Other, inOther) {
			wantCode(t, name+" in a database outside the list", call(), engine.CodeDatabaseNotListed)
		}
	}
	c, err := s.Console(ctx, f.Scope)
	if err != nil {
		t.Fatalf("a console in the listed database: %v", err)
	}
	_ = c.Close()
	if most := watch.end(); most > 1 {
		t.Fatalf("the user held %d sessions: a connection was made beside the listed database's", most)
	}
	if !reached {
		// What follows needs a sign-in of Limited bound to the list, which
		// the driver refused.
		_ = s.Close()
		t.Log("the activity and the stop under a list are not checked: the driver refuses a user whose rights reach outside the list")
		return
	}

	// The activity names no database outside the list: a statement the same
	// user runs in Other's database, through a sign-in without a list, is not
	// shown to the listed sign-in. The user may hold two connections for this:
	// one runs the statement, the other reads the activity. (That leaves no
	// room to read the activity without a list as well; that the statement was
	// running when the list was read is checked below.)
	restore := f.Lift(t)
	defer restore()
	free := openWith(t, h, f.Limited, engine.OpenOptions{Connections: 1, Wait: budgetWait})
	fc, err := free.Console(ctx, f.Other)
	if err != nil {
		t.Fatalf("a console in the other database, without a list: %v", err)
	}
	defer fc.Close()
	stmtCtx, stop := context.WithCancel(ctx)
	ran := make(chan error, 1)
	go func() { _, err := run(fc, stmtCtx, f.Sleep(6), Limits); ran <- err }()
	var once sync.Once
	end := func() { once.Do(func() { stop(); <-ran }) }
	defer end()
	time.Sleep(time.Second)
	running, err := s.Activity(ctx)
	if err != nil {
		t.Fatalf("the activity under a list: %v", err)
	}
	for _, a := range running.Entries {
		if a.Container != "" && a.Container != scopeDB {
			t.Fatalf("the activity under a list of %q names the database %q", scopeDB, a.Container)
		}
	}
	select {
	case err := <-ran:
		ran <- err
		t.Fatalf("the statement in the other database was not running when the activity was read: %v", err)
	default:
	}
	end()

	// Stop stops only what the activity shows: a statement in Other's
	// database, named by the ID a sign-in without a list reads for it, is
	// not found by the listed sign-in, and runs on; the sign-in without a
	// list stops it with the same ID. The user's two connections are the
	// statement's and the one that reads or stops, one sign-in at a time.
	_ = s.Close()
	settle := func(n int) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); f.Sessions() > n; {
			if time.Now().After(deadline) {
				t.Fatalf("the user still holds %d sessions, want %d", f.Sessions(), n)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	settle(1)
	stmtCtx, stop = context.WithCancel(ctx)
	defer stop()
	ran2 := make(chan error, 1)
	go func() { _, err := run(fc, stmtCtx, f.Sleep(8), Limits); ran2 <- err }()
	time.Sleep(time.Second)
	reader := openWith(t, h, f.Limited, engine.OpenOptions{Connections: 1, Wait: budgetWait})
	all, err := reader.Activity(ctx)
	if err != nil {
		t.Fatalf("the activity without a list: %v", err)
	}
	id := ""
	for _, a := range all.Entries {
		if a.Container == otherDB {
			id = a.ID
		}
	}
	if id == "" {
		t.Fatalf("the activity without a list does not show the statement in %q: %+v", otherDB, all.Entries)
	}
	_ = reader.Close()
	settle(1)
	listed := openWith(t, h, f.Limited, o)
	err = listed.Stop(ctx, id)
	wantCode(t, "a stop, under a list, of a statement in a database outside it", err, engine.CodeNotFound)
	time.Sleep(300 * time.Millisecond)
	select {
	case err := <-ran2:
		t.Fatalf("the statement in the other database ended after the listed sign-in's stop: %v", err)
	default:
	}
	_ = listed.Close()
	settle(1)
	reader = openWith(t, h, f.Limited, engine.OpenOptions{Connections: 1, Wait: budgetWait})
	if err := reader.Stop(ctx, id); err != nil {
		t.Fatalf("the stop without a list, with the same ID: %v", err)
	}
	select {
	case err := <-ran2:
		if engine.CodeOf(err) != engine.CodeStopped {
			t.Fatalf("the statement stopped without a list ended with %v, want %s", err, engine.CodeStopped)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the statement did not end after the stop without a list")
	}
}

// definitionRoundTrip makes a view in a container through a planned change of
// a definition, reads it and drops it.
func definitionRoundTrip(ctx context.Context, defs engine.Definitions, scope engine.Path) error {
	made, err := defs.PlanDefinition(ctx, engine.DefinitionRequest{Op: engine.DefinitionMake,
		Object: engine.DefinitionRef{Path: scope, Kind: engine.KindView}, Text: "CREATE VIEW budget_view AS SELECT 1 AS one"})
	if err != nil {
		return err
	}
	res, err := made.Run(ctx)
	if err != nil {
		return err
	}
	if res.Object == nil {
		return errors.New("the make names no object")
	}
	def, err := defs.Definition(ctx, *res.Object)
	if err != nil {
		return err
	}
	drop, err := defs.PlanDefinition(ctx, engine.DefinitionRequest{Op: engine.DefinitionDrop, Object: *res.Object, Mark: def.Mark})
	if err != nil {
		return err
	}
	_, err = drop.Run(ctx)
	return err
}
