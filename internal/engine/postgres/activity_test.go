package postgres

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// TestAStatementListedWhileItIsPlannedIsStopped makes the planning of a
// console's statement seconds long: an IMMUTABLE function with constant
// arguments is run by the planner and its result put in the plan ("Function
// Volatility Categories": "An IMMUTABLE function ... allows the optimizer to
// pre-evaluate the function when a query calls it with constant arguments"),
// and the planner runs at Bind (activity.go). A list taken while the statement
// is planned and a list taken while it runs give the same ID, and Stop with
// the first stops the statement: the session's own statement is not answered
// not found while it still runs.
func TestAStatementListedWhileItIsPlannedIsStopped(t *testing.T) {
	s, c := throwaway(t, "cdmtest_fu_planned")
	must(t, c, `CREATE FUNCTION public.slow_fold() RETURNS integer LANGUAGE plpgsql IMMUTABLE AS
		$$ BEGIN PERFORM pg_catalog.pg_sleep(2); RETURN 1; END $$`)
	other, err := s.Console(context.Background(), engine.Path{"cdmtest_fu_planned"})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	ctx := context.Background()
	const text = "SELECT pg_catalog.pg_sleep(4), public.slow_fold()"
	listed := func() (string, time.Time) {
		t.Helper()
		list, err := s.Activity(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range list.Entries {
			if a.Own && strings.HasPrefix(a.Statement, text) {
				own := []string{}
				for pid, r := range s.(*session).ownRuns() {
					own = append(own, fmt.Sprintf("%d: run %d running %v", pid, r.seq, r.running))
				}
				t.Logf("listed %s; the console's process %d; the session's consoles %v", a.ID, c.conn.PID(), own)
				return a.ID, a.Since
			}
		}
		return "", time.Time{}
	}
	done := make(chan error, 1)
	start := time.Now()
	go func() { _, _, _, err := outcomeOf(c, split1(t, c, text)); done <- err }()
	var planned string
	var plannedAt time.Time
	for deadline := start.Add(1500 * time.Millisecond); planned == "" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		planned, plannedAt = listed()
	}
	if planned == "" {
		t.Fatal("the statement was not listed while it was planned")
	}
	// Execute begins once the plan is made, two seconds after Bind.
	time.Sleep(time.Until(start.Add(3 * time.Second)))
	running, runningSince := listed()
	select {
	case err := <-done:
		t.Fatalf("the statement had ended before the stop (%v): the test proves nothing", err)
	default:
	}
	// The server's own start of the running statement, asked on another
	// connection: it is later than the one listed while it was planned, so
	// the ID made of the server's start alone would not name it any more.
	var now string
	for _, row := range must(t, other, `SELECT CASE WHEN query_start > '`+plannedAt.UTC().Format(time.RFC3339Nano)+`'::timestamptz
		THEN 'later' ELSE 'same' END FROM pg_catalog.pg_stat_activity WHERE query LIKE 'SELECT pg_catalog.pg_sleep(4)%'`) {
		now = row
	}
	if now != "later" {
		t.Errorf("the server's start of the running statement is %q of the one listed while it was planned; want later", now)
	}
	if running != planned {
		t.Errorf("the list while the statement runs gives %q, while it was planned %q", running, planned)
	}
	if !runningSince.Equal(plannedAt) {
		t.Errorf("the list while the statement runs says it started at %v, while it was planned %v", runningSince, plannedAt)
	}
	if err := s.Stop(ctx, planned); err != nil {
		t.Fatalf("stopping the statement listed while it was planned: %v", err)
	}
	select {
	case err := <-done:
		if engine.CodeOf(err) != engine.CodeStopped {
			t.Errorf("the stopped statement answered %v, want %q", err, engine.CodeStopped)
		}
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("the statement ended after %v: it ran to its end", took)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the stopped statement did not end")
	}
	// The console's next statement is listed with its own start.
	go func() { _, _, _, err := outcomeOf(c, split1(t, c, text)); done <- err }()
	var next string
	for deadline := time.Now().Add(1500 * time.Millisecond); next == "" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		next, _ = listed()
	}
	if next == "" || next == planned {
		t.Errorf("the next statement is listed as %q, the one before as %q", next, planned)
	}
	if err := <-done; err != nil {
		t.Errorf("the next statement: %v", err)
	}
}

// A row of the list is the console's running statement, and keeps the start
// first listed for it, only where the console's state before and after the
// list says so (stampOf): the same statement running throughout; or the one
// before ended and this one sent while the list was asked, with the row's
// text the beginning of the statement's. The round trip before a statement
// (another text), a statement that ended and the next that began within the
// list, and a statement of another process keep their own start.
func TestAStatementOfAConsoleKeepsTheStartFirstListed(t *testing.T) {
	s := &session{consoles: map[*console]struct{}{}}
	c := &console{s: s, conn: &pgconn.PgConn{}}
	s.consoles[c] = struct{}{}
	const text = "SELECT pg_sleep(4), slow_fold()"
	idle := s.ownRuns()
	c.started(text)
	running := s.ownRuns()
	if got := stampOf(idle, running, 0, 100, "SET statement_timeout = 7000"); got != 100 {
		t.Errorf("the round trip's row is given %d", got)
	}
	if got := stampOf(idle, running, 0, 101, text[:10]); got != 101 {
		t.Errorf("the statement listed as it was sent is given %d", got)
	}
	if got := stampOf(running, s.ownRuns(), 0, 102, text); got != 101 {
		t.Errorf("the statement listed again is given %d, want the first start", got)
	}
	if got := stampOf(running, running, 1, 103, text); got != 103 {
		t.Errorf("a row of another process is given %d", got)
	}
	c.ended()
	ended := s.ownRuns()
	c.started(text)
	next := s.ownRuns()
	if got := stampOf(running, next, 0, 104, text); got != 104 {
		t.Errorf("a row read while one statement ended and the next began is given %d", got)
	}
	if got := stampOf(ended, next, 0, 105, text); got != 105 {
		t.Errorf("the next statement is given %d, want its own start", got)
	}
	if got := stampOf(next, s.ownRuns(), 0, 106, text); got != 105 {
		t.Errorf("the next statement listed again is given %d", got)
	}
}
