package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// dropDatabase drops a test's database if it is there, from console c of
// another database, run by the lab user, who is not a superuser.
//
// DROP DATABASE … WITH (FORCE) "terminates background worker connections and
// connections that the current user has permission to terminate with
// pg_terminate_backend", and "if connections would remain, this command will
// fail" (DROP DATABASE, PostgreSQL 17); "only superusers can terminate
// superuser backends" (pg_terminate_backend, "Server Signaling Functions").
// An autovacuum worker, which the launcher starts "within each database every
// autovacuum_naptime seconds" ("The Autovacuum Daemon"), is not one the lab
// user may terminate: the FORCE drop fails with 42501 "permission denied to
// terminate process" while one is in the database (shown on the lab's 17.12
// by TestAFixtureDropHoldsBesideAutovacuum). The plain drop does not need that
// permission: the server stops the autovacuum workers in the database itself
// before it counts the connections left, so it holds where nothing of ours is
// connected. Each round tries the FORCE drop first, for our own pooled
// connections, then the plain one, for a worker; the rounds are bounded.
func dropDatabase(t *testing.T, c engine.Console, name string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		err := try(c, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		if err == nil {
			return
		}
		var e *engine.Error
		if !errors.As(err, &e) || e.State != "42501" || time.Now().After(deadline) {
			t.Fatalf("dropping %s: %v", name, err)
		}
		if try(c, "DROP DATABASE IF EXISTS "+name) == nil {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// dropDatabaseIn is dropDatabase from a console of its own, opened in s
// outside any database and closed after.
func dropDatabaseIn(t *testing.T, s engine.Session, name string) {
	t.Helper()
	c, err := s.Console(context.Background(), nil)
	if err != nil {
		t.Fatalf("console: %v", err)
	}
	defer c.Close()
	dropDatabase(t, c, name)
}

// TestAFixtureDropHoldsBesideAutovacuum makes an autovacuum worker stay in a
// test's database (a table with dead rows, a zero threshold and the slowest
// cost settings, all storage parameters its owner may set: CREATE TABLE,
// "Storage Parameters"), waits until the server shows the worker in
// pg_stat_activity, and then shows both halves: the FORCE drop alone fails
// with 42501, and dropDatabase drops the database. It waits for the launcher,
// up to two naptimes of the lab's default of one minute.
func TestAFixtureDropHoldsBesideAutovacuum(t *testing.T) {
	const db = "cdmtest_dropdb_pg"
	env := lab(t)
	ctx := context.Background()
	open := func() engine.Session {
		s, err := New().Open(ctx, network(env, env["USER"], tlsEncrypt), password(env["PASSWORD"]))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	t.Cleanup(func() { _ = s.Close() })
	admin, err := s.Console(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	dropDatabase(t, admin, db)
	must(t, admin, "CREATE DATABASE "+db)
	t.Cleanup(func() { dropDatabase(t, admin, db) })

	// The rows are made in a sign-in of their own, closed before the drop,
	// so that nothing of ours is connected to the database.
	w := open()
	c, err := w.Console(ctx, engine.Path{db})
	if err != nil {
		t.Fatal(err)
	}
	must(t, c, `CREATE TABLE crawl (id integer, pad text) WITH (autovacuum_vacuum_threshold = 0,
		autovacuum_vacuum_scale_factor = 0, autovacuum_vacuum_cost_delay = 100, autovacuum_vacuum_cost_limit = 1)`)
	must(t, c, "INSERT INTO crawl SELECT g, repeat('x', 200) FROM generate_series(1, 20000) g")
	must(t, c, "UPDATE crawl SET pad = repeat('y', 200)")
	_ = c.Close()
	_ = w.Close()

	// No session of ours runs VACUUM, so a row of pg_stat_progress_vacuum in
	// the database is an autovacuum worker's ("VACUUM Progress Reporting": it
	// has a row "for each backend (including autovacuum worker processes) that
	// is currently vacuuming"; its pid and database are shown to every role).
	worker := "SELECT count(*) FROM pg_stat_progress_vacuum WHERE datname = '" + db + "'"
	start := time.Now()
	for must(t, admin, worker)[0] == "0" {
		if time.Since(start) > 150*time.Second {
			t.Fatalf("no autovacuum worker came to %s within %v", db, time.Since(start).Round(time.Second))
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Logf("an autovacuum worker is in %s after %v; pg_stat_activity shows the lab user %v", db,
		time.Since(start).Round(time.Second),
		must(t, admin, "SELECT pid || ': ' || coalesce(backend_type, '(hidden)') || ' of ' ||"+
			" coalesce(usesysid::regrole::text, '(no role)') FROM pg_stat_activity WHERE datname = '"+db+"'"))

	err = try(admin, "DROP DATABASE IF EXISTS "+db+" WITH (FORCE)")
	var e *engine.Error
	if !errors.As(err, &e) || e.State != "42501" {
		t.Errorf("the FORCE drop beside the worker: %v, want the state 42501", err)
	} else {
		t.Logf("the FORCE drop beside the worker: %v (state %s)", err, e.State)
	}
	dropDatabase(t, admin, db)
	if left := must(t, admin, "SELECT count(*) FROM pg_database WHERE datname = '"+db+"'"); left[0] != "0" {
		t.Fatalf("%s is still there", db)
	}
}
