package mariadb

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// TestAStatementThatCouldNotBeStoppedSaysSo: under a budget of one connection
// the statement's own is the only one, so the KILL QUERY that stops a
// statement whose request ended cannot be sent (watch), and the statement runs
// on. What the server did is read back each time, beside a control without a
// budget, whose kill is sent:
//
//   - a console's UPDATE outside a transaction (it commits by itself): without
//     a budget it is stopped (KILL QUERY, error 1317) and the row is as it was;
//     with one connection it runs to its end, the row is changed, and the
//     answer is not_stopped, never stopped;
//   - a table's change (ALTER TABLE, which commits by itself) waiting for a
//     metadata lock: without a budget it is stopped and the table is as it
//     was; with one connection it runs once the lock is given back, the table
//     is changed, and the answer is not_stopped;
//   - a change of a row, whose statements run in a transaction: with one
//     connection its statement runs on once the row's lock is given back, the
//     transaction is rolled back, and the answer is stopped, saying that the
//     statement ran on and nothing was changed; the row is as it was.
func TestAStatementThatCouldNotBeStoppedSaysSo(t *testing.T) {
	const db = "cdmtest_fu_unstopped"
	env := lab(t)
	admin := throwaway(t, db)
	scope := engine.Path{db}
	ctx := context.Background()
	open := func(t *testing.T, budgeted bool) engine.Session {
		t.Helper()
		o := engine.OpenOptions{}
		if budgeted {
			o = engine.OpenOptions{Connections: 1, Wait: 2 * time.Second}
		}
		s, err := Driver{}.OpenWith(ctx, network(env, env["USER"], tlsEncrypt), password(env["PASSWORD"]), o)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	value := func(t *testing.T, text string) string {
		t.Helper()
		c, err := admin.Console(ctx, scope)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		cells, _, err := outcomeOf(c, splitOne(t, c, text))
		if err != nil || len(cells) != 1 {
			t.Fatalf("%s: %v %v", text, cells, err)
		}
		return cells[0]
	}
	raw, err := rawConn(env, env["USER"], env["PASSWORD"])
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	// The connection that holds a lock is held by its transaction; the list
	// of statements is read on another.
	watcher, err := rawConn(env, env["USER"], env["PASSWORD"])
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Close()
	// waitFor polls the server's list of statements until one of this
	// test's sessions runs a statement whose text holds what and whose
	// state begins with state.
	waitFor := func(t *testing.T, what, state string) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			var n int
			err := watcher.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.PROCESSLIST
				WHERE ID <> CONNECTION_ID() AND INFO LIKE CONCAT('%', ?, '%') AND STATE LIKE CONCAT(?, '%')`, what, state).Scan(&n)
			if err != nil {
				t.Fatal(err)
			}
			if n > 0 {
				return
			}
		}
		t.Fatalf("no statement holding %q was seen in the state %q", what, state)
	}

	t.Run("a console's statement outside a transaction", func(t *testing.T) {
		for _, budgeted := range []bool{false, true} {
			execIn(t, admin, scope, "DROP TABLE IF EXISTS c", "CREATE TABLE c (id int PRIMARY KEY, v int) ENGINE=InnoDB",
				"INSERT INTO c VALUES (1, 0)")
			s := open(t, budgeted)
			c, err := s.Console(ctx, scope)
			if err != nil {
				t.Fatal(err)
			}
			stmt := splitOne(t, c, "UPDATE c SET v = 1 WHERE id = 1 AND SLEEP(2) = 0")
			sctx, stop := context.WithCancel(ctx)
			time.AfterFunc(500*time.Millisecond, stop)
			start := time.Now()
			err = runTo(sctx, c, stmt)
			took := time.Since(start)
			stop()
			got := value(t, "SELECT v FROM c WHERE id = 1")
			t.Logf("one connection %v: answered %v after %v; the row's value is %s", budgeted, err, took.Round(time.Millisecond), got)
			switch {
			case !budgeted && (engine.CodeOf(err) != engine.CodeStopped || got != "0"):
				t.Errorf("the control: %v, the value %s; want stopped, and 0", err, got)
			case budgeted && (engine.CodeOf(err) != engine.CodeNotStopped || got != "1" || errMessage(err) == ""):
				t.Errorf("one connection: %v, the value %s; want not_stopped with words, and 1", err, got)
			}
			if err := runTo(ctx, c, splitOne(t, c, "SELECT 1")); err != nil {
				t.Errorf("the console after the stop: %v", err)
			}
			_ = c.Close()
		}
	})

	// A statement that could not be stopped and then failed on its own
	// answers its own error: what ended it is the server's refusal, not the
	// stop (a NULL in a column that may not be NULL, refused under the
	// server's strict mode, "SQL_MODE").
	t.Run("a statement that fails on its own after its stop", func(t *testing.T) {
		execIn(t, admin, scope, "DROP TABLE IF EXISTS f", "CREATE TABLE f (id int PRIMARY KEY, v int NOT NULL) ENGINE=InnoDB",
			"INSERT INTO f VALUES (1, 0)")
		s := open(t, true)
		c, err := s.Console(ctx, scope)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if err := runTo(ctx, c, splitOne(t, c, "SET SESSION sql_mode = 'STRICT_ALL_TABLES'")); err != nil {
			t.Fatal(err)
		}
		sctx, stop := context.WithCancel(ctx)
		time.AfterFunc(500*time.Millisecond, stop)
		err = runTo(sctx, c, splitOne(t, c, "UPDATE f SET v = IF(SLEEP(2) = 0, NULL, 1) WHERE id = 1"))
		stop()
		got := value(t, "SELECT v FROM f WHERE id = 1")
		t.Logf("answered %v; the row's value is %s", err, got)
		if code := engine.CodeOf(err); code == engine.CodeStopped || code == engine.CodeNotStopped || code == "" || got != "0" {
			t.Errorf("one connection: %v (%s), the value %s; want the server's own refusal, and 0", err, code, got)
		}
	})

	t.Run("a change of a table's structure", func(t *testing.T) {
		for _, budgeted := range []bool{false, true} {
			execIn(t, admin, scope, "DROP TABLE IF EXISTS d", "CREATE TABLE d (id int PRIMARY KEY) ENGINE=InnoDB")
			s := open(t, budgeted)
			ref := engine.Ref{Path: scope, Kind: engine.KindTable, Name: "d"}
			change, err := s.(engine.Tables).PlanTable(ctx, engine.TableRequest{Table: ref,
				Ops: []engine.TableOp{{Kind: engine.OpTableComment, Comment: "made"}}})
			if err != nil {
				t.Fatal(err)
			}
			tx, err := raw.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			// The open transaction's read holds the table's metadata lock
			// ("Metadata Locking", MariaDB) until it ends.
			if _, err := tx.ExecContext(ctx, "SELECT * FROM "+db+".d"); err != nil {
				t.Fatal(err)
			}
			sctx, stop := context.WithCancel(ctx)
			ran := make(chan error, 1)
			go func() { _, err := change.Run(sctx); ran <- err }()
			waitFor(t, "ALTER TABLE", "Waiting for table metadata lock")
			stop()
			time.Sleep(300 * time.Millisecond)
			_ = tx.Rollback()
			err = <-ran
			got := value(t, "SELECT TABLE_COMMENT FROM information_schema.TABLES WHERE TABLE_SCHEMA = '"+db+"' AND TABLE_NAME = 'd'")
			t.Logf("one connection %v: answered %v; the table's comment is %q", budgeted, err, got)
			switch {
			case !budgeted && (engine.CodeOf(err) != engine.CodeStopped || got != ""):
				t.Errorf("the control: %v, the comment %q; want stopped, and none", err, got)
			case budgeted && (engine.CodeOf(err) != engine.CodeNotStopped || got != "made"):
				t.Errorf("one connection: %v, the comment %q; want not_stopped, and made", err, got)
			}
		}
	})

	t.Run("a change of a row in a transaction", func(t *testing.T) {
		execIn(t, admin, scope, "DROP TABLE IF EXISTS r", "CREATE TABLE r (id int PRIMARY KEY, v int) ENGINE=InnoDB",
			"INSERT INTO r VALUES (1, 0)")
		s := open(t, true)
		rows := byIDs("1")
		rows[0].Values["v"] = textValue("0")
		change, err := s.Plan(ctx, engine.ChangeRequest{Relation: engine.Ref{Path: scope, Kind: engine.KindTable, Name: "r"},
			Kind: engine.ChangeUpdate, Rows: rows, Set: []engine.Input{{Column: "v", Text: "2"}},
			Limits: conformance.Limits})
		if err != nil {
			t.Fatal(err)
		}
		if !change.Plan().AllOrNothing {
			t.Fatal("a change of an InnoDB table is not all-or-nothing")
		}
		tx, err := raw.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, "SELECT * FROM "+db+".r WHERE id = 1 FOR UPDATE"); err != nil {
			t.Fatal(err)
		}
		sctx, stop := context.WithCancel(ctx)
		ran := make(chan error, 1)
		go func() { _, err := change.Run(sctx); ran <- err }()
		// The change's first statement waits for the row's lock, at most
		// innodb_lock_wait_timeout (1 second, setFor).
		waitFor(t, "FOR UPDATE", "")
		stop()
		time.Sleep(200 * time.Millisecond)
		_ = tx.Rollback()
		err = <-ran
		got := value(t, "SELECT v FROM r WHERE id = 1")
		t.Logf("answered %v; the row's value is %s", err, got)
		if engine.CodeOf(err) != engine.CodeStopped || !strings.Contains(errMessage(err), "nothing was changed") || got != "0" {
			t.Errorf("one connection: %v, the value %s; want stopped, saying nothing was changed, and 0", err, got)
		}
	})

	// A change of a row of a table that cannot roll back (Aria: ENGINES says
	// TRANSACTIONS NO, so the plan is not all or nothing): its UPDATE, slowed
	// by a trigger ("CREATE TRIGGER"; SLEEP), runs on after the request ended
	// and what it did stays, so the answer is not_stopped, saying what stays,
	// never that nothing was changed.
	t.Run("a change of a row of a table that cannot roll back", func(t *testing.T) {
		execIn(t, admin, scope, "DROP TABLE IF EXISTS n", "CREATE TABLE n (id int PRIMARY KEY, v int) ENGINE=Aria",
			"INSERT INTO n VALUES (1, 0)",
			"CREATE TRIGGER n_slow BEFORE UPDATE ON n FOR EACH ROW SET NEW.v = NEW.v + 0 * SLEEP(2)")
		s := open(t, true)
		rows := byIDs("1")
		rows[0].Values["v"] = textValue("0")
		change, err := s.Plan(ctx, engine.ChangeRequest{Relation: engine.Ref{Path: scope, Kind: engine.KindTable, Name: "n"},
			Kind: engine.ChangeUpdate, Rows: rows, Set: []engine.Input{{Column: "v", Text: "2"}},
			Limits: conformance.Limits})
		if err != nil {
			t.Fatal(err)
		}
		if change.Plan().AllOrNothing {
			t.Fatal("a change of an Aria table is all-or-nothing")
		}
		sctx, stop := context.WithCancel(ctx)
		ran := make(chan error, 1)
		go func() { _, err := change.Run(sctx); ran <- err }()
		// Only the UPDATE sleeps, in its trigger.
		waitFor(t, "UPDATE", "User sleep")
		stop()
		err = <-ran
		got := value(t, "SELECT v FROM n WHERE id = 1")
		t.Logf("answered %v; the row's value is %s", err, got)
		if engine.CodeOf(err) != engine.CodeNotStopped || !strings.Contains(errMessage(err), "cannot roll back") ||
			strings.Contains(errMessage(err), "nothing was changed") || got != "2" {
			t.Errorf("one connection: %v, the value %s; want not_stopped, saying what stays, and 2", err, got)
		}
	})
}

// runTo runs one statement on a console and reads all it gives.
func runTo(ctx context.Context, c engine.Console, stmt engine.Statement) error {
	out, err := c.Run(ctx, stmt, conformance.Limits)
	if err != nil {
		return err
	}
	for {
		res, err := out.Next(ctx)
		if errors.Is(err, io.EOF) {
			return out.Close()
		}
		if err != nil {
			_ = out.Close()
			return err
		}
		if res.Rows != nil {
			for res.Rows.Next(ctx) {
			}
			_ = res.Rows.Close()
		}
	}
}

func errMessage(err error) string {
	var e *engine.Error
	if errors.As(err, &e) {
		return e.Message
	}
	return ""
}
