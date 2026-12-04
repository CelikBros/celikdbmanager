package mariadb

import (
	"context"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// The tests in this file prove on the lab's engine what Console.Place reports
// and that asking changes nothing the person can see.

const placeDatabase = "cdmtest_fix5e_place"

func placeSession(t *testing.T) engine.Session {
	t.Helper()
	env := lab(t)
	s, err := New().Open(context.Background(), socket(env, env["USER"]), password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	execIn(t, s, nil, "DROP DATABASE IF EXISTS "+placeDatabase, "CREATE DATABASE "+placeDatabase)
	t.Cleanup(func() { execIn(t, s, nil, "DROP DATABASE IF EXISTS "+placeDatabase) })
	execIn(t, s, engine.Path{placeDatabase}, "CREATE TABLE t (n int PRIMARY KEY) ENGINE=InnoDB", "INSERT INTO t VALUES (1), (2), (3)")
	return s
}

func placeConsole(t *testing.T, s engine.Session, scope engine.Path) engine.Console {
	t.Helper()
	c, err := s.Console(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// TestAPlaceDisturbsNothing: a statement's traces that the person can read
// with the next statement are the same whether or not the place was asked in
// between, and a place asked inside a transaction takes no snapshot.
func TestAPlaceDisturbsNothing(t *testing.T) {
	s := placeSession(t)
	ctx := context.Background()
	scope := engine.Path{placeDatabase}
	traces := "SELECT CONCAT_WS('|', ROW_COUNT(), FOUND_ROWS(), @@warning_count, @@in_transaction, LAST_INSERT_ID(), @@autocommit)"
	for _, before := range [][]string{
		{"SELECT n FROM t WHERE n <= 2"},
		{"SELECT CAST('1x' AS SIGNED)"},
		{"UPDATE t SET n = n WHERE n <= 2"},
		{"SET autocommit = 0"},
		{"SET autocommit = 0", "SELECT DATABASE()"},
		{"START TRANSACTION"},
		{"START TRANSACTION", "SELECT COUNT(*) FROM t"},
	} {
		plain := placeConsole(t, s, scope)
		asked := placeConsole(t, s, scope)
		for _, text := range before {
			result(t, plain, text)
			result(t, asked, text)
		}
		if _, err := asked.Place(ctx); err != nil {
			t.Fatal(err)
		}
		want := result(t, plain, traces)[0][0]
		if got := result(t, asked, traces)[0][0]; got != want {
			t.Errorf("after %q and a place: %s, without the place: %s", before, got, want)
		}
		if plain.InTransaction() != asked.InTransaction() {
			t.Errorf("after %q the console's transaction is %v with the place and %v without", before, asked.InTransaction(), plain.InTransaction())
		}
		_ = plain.Close()
		_ = asked.Close()
	}

	// REPEATABLE READ, the default of InnoDB: the first consistent read
	// fixes what the transaction sees. A place asked before it must not.
	other := placeConsole(t, s, scope)
	reader := placeConsole(t, s, scope)
	result(t, reader, "START TRANSACTION")
	if _, err := reader.Place(ctx); err != nil {
		t.Fatal(err)
	}
	result(t, other, "INSERT INTO t VALUES (100)")
	if got := result(t, reader, "SELECT COUNT(*) FROM t")[0][0]; got != "4" {
		t.Errorf("after a place, the transaction's first read sees %s rows, want 4: the place fixed its snapshot", got)
	}
	// The control: a read does fix it, so the check above can fail.
	result(t, other, "INSERT INTO t VALUES (101)")
	if got := result(t, reader, "SELECT COUNT(*) FROM t")[0][0]; got != "4" {
		t.Errorf("the second read sees %s rows, want 4: the isolation is not what the test assumes", got)
	}
	result(t, reader, "ROLLBACK")
}

// TestARoutineCannotMoveThePlace: USE is refused in a stored routine, so
// calling one cannot change the default database the console reports after it.
func TestARoutineCannotMoveThePlace(t *testing.T) {
	s := placeSession(t)
	c := placeConsole(t, s, engine.Path{placeDatabase})
	st := splitOne(t, c, "CREATE PROCEDURE p() USE information_schema")
	out, err := c.Run(context.Background(), st, conformance.Limits)
	if err == nil {
		_, err = out.Next(context.Background())
		_ = out.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "USE") {
		t.Errorf("a procedure that holds USE: %v, want it refused", err)
	}
}

// TestAPlaceNamesTheRole: SET ROLE adds a role's rights to the account's, and
// the place says so; SET ROLE NONE takes it away again. On a private server,
// whose administrator may make roles.
func TestAPlaceNamesTheRole(t *testing.T) {
	sv := privateServerNamed(t, "cdmtest_fix5e_role_")
	sv.root(t, "CREATE ROLE cdmtest_fix5e_reader", "GRANT cdmtest_fix5e_reader TO "+sv.admin+"@localhost")
	ctx := context.Background()
	c := placeConsole(t, sv.session, nil)
	p, err := c.Place(ctx)
	if err != nil {
		t.Fatal(err)
	}
	account := sv.admin + "@localhost"
	if len(p.Path) != 0 || len(p.Search) != 0 || p.User != account {
		t.Errorf("a console opened without a database: %+v, want no path and the user %s", p, account)
	}
	result(t, c, "SET ROLE cdmtest_fix5e_reader")
	if p, err = c.Place(ctx); err != nil || p.User != account+" + cdmtest_fix5e_reader" {
		t.Errorf("after SET ROLE: %+v %v", p, err)
	}
	result(t, c, "SET ROLE NONE")
	if p, err = c.Place(ctx); err != nil || p.User != account {
		t.Errorf("after SET ROLE NONE: %+v %v", p, err)
	}
}
