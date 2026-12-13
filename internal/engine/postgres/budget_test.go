package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// The lab's roles of the budget fixture. They are made by the cluster's
// administrator, as the panel makes a customer's role, and removed by the test
// that made them, also when it fails.
const (
	budgetRole  = "cdmtest_budget"
	budgetDB    = "cdmtest_budget"
	budgetOther = "cdmtest_budget_other"
)

// asPostgres runs SQL on the lab's cluster as its administrator, through its
// local socket.
func asPostgres(t *testing.T, env map[string]string, database string, statements ...string) string {
	t.Helper()
	args := []string{"-u", "postgres", "--", "psql", "-X", "-q", "-At", "-v", "ON_ERROR_STOP=1",
		"-h", env["PG_SOCKET"], "-p", env["PG_PORT"], "-d", database}
	for _, s := range statements {
		args = append(args, "-c", s)
	}
	out, err := exec.Command("runuser", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("as the administrator: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func newPassword(t *testing.T) string {
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return "Cdm" + hex.EncodeToString(b)
}

// dropBudgetRoles removes every role and database of the fixture, also those
// a failed run left.
func dropBudgetRoles(t *testing.T, env map[string]string, roles []string) {
	asPostgres(t, env, "postgres",
		"DROP DATABASE IF EXISTS "+budgetDB+" WITH (FORCE)",
		"DROP DATABASE IF EXISTS "+budgetOther+" WITH (FORCE)")
	for _, r := range roles {
		asPostgres(t, env, "postgres", "DROP ROLE IF EXISTS "+r)
	}
}

// budgetFixture makes the fixture of a sign-in's options on the lab's cluster.
//
// Limited is a role with CONNECTION LIMIT 1 ("CREATE ROLE": "If role can log
// in, this specifies how many concurrent connections the role can make"),
// owning two databases, signing in over TCP with its password (the cluster
// asks local roles other than the lab's own for peer authentication on its
// socket). The privileged roles hold one attribute or membership each, or one
// through a role they belong to.
func budgetFixture(env map[string]string, tls string) func(t *testing.T) conformance.BudgetFixture {
	return func(t *testing.T) conformance.BudgetFixture {
		ctx := context.Background()
		type priv struct {
			role, make string
			details    []string
		}
		privs := []priv{
			{"cdmtest_priv_super", "SUPERUSER", []string{rightSuperuser}},
			{"cdmtest_priv_db", "CREATEDB", []string{rightCreateDB}},
			{"cdmtest_priv_role", "CREATEROLE", []string{rightCreateRole}},
			{"cdmtest_priv_rls", "BYPASSRLS", []string{rightBypassRLS}},
			{"cdmtest_priv_repl", "REPLICATION", []string{rightReplication}},
			{"cdmtest_priv_files", "IN ROLE pg_read_server_files", []string{rightServerFiles}},
			{"cdmtest_priv_program", "IN ROLE pg_execute_server_program", []string{rightServerFiles}},
			{"cdmtest_priv_monitor", "IN ROLE pg_monitor", []string{rightPredefined}},
			{"cdmtest_priv_data", "IN ROLE pg_read_all_data", []string{rightPredefined}},
			{"cdmtest_priv_two", "CREATEDB CREATEROLE", []string{rightCreateDB, rightCreateRole}},
			// A member of a role that may make databases, without INHERIT:
			// it may SET ROLE to it.
			{"cdmtest_priv_member", "NOINHERIT IN ROLE cdmtest_priv_db", []string{rightCreateDB}},
		}
		roles := []string{budgetRole}
		for i := len(privs) - 1; i >= 0; i-- {
			roles = append(roles, privs[i].role)
		}
		dropBudgetRoles(t, env, roles)
		t.Cleanup(func() { dropBudgetRoles(t, env, roles) })

		limitedPassword := newPassword(t)
		asPostgres(t, env, "postgres",
			"CREATE ROLE "+budgetRole+" LOGIN CONNECTION LIMIT 1 PASSWORD '"+limitedPassword+"'",
			"CREATE DATABASE "+budgetDB+" OWNER "+budgetRole,
			"CREATE DATABASE "+budgetOther+" OWNER "+budgetRole)
		asPostgres(t, env, budgetDB,
			"SET ROLE "+budgetRole,
			"CREATE TABLE public.budget_rows (n integer PRIMARY KEY, label text NOT NULL)",
			"INSERT INTO public.budget_rows SELECT g, 'row-' || g FROM generate_series(1, 250) g")

		login := func(role, password string) conformance.Login {
			target := network(env, role, tls)
			target.Values[fieldDatabase] = budgetDB
			return conformance.Login{Target: target, Secrets: engine.Secrets{fieldPassword: engine.NewSecret(password)}}
		}
		f := conformance.BudgetFixture{
			Limited: login(budgetRole, limitedPassword),
			Scope:   engine.Path{budgetDB, "public"},
			Other:   engine.Path{budgetOther},
			Sleep:   func(seconds int) string { return "SELECT pg_sleep(" + strconv.Itoa(seconds) + ")" },
			Begin:   "BEGIN", Rollback: "ROLLBACK",
			// A name qualified with another database is refused
			// ("cross-database references are not implemented", "Overview
			// of PostgreSQL Internals": a connection reaches one database).
			ReadOther: "SELECT n FROM " + budgetOther + ".public.budget_rows",
		}
		for _, p := range privs {
			pw := newPassword(t)
			asPostgres(t, env, "postgres", "CREATE ROLE "+p.role+" LOGIN "+p.make+" PASSWORD '"+pw+"'",
				"GRANT CONNECT ON DATABASE "+budgetDB+" TO "+p.role)
			f.Privileged = append(f.Privileged, conformance.PrivilegedLogin{Name: p.role, Login: login(p.role, pw), Details: p.details})
		}
		// The lab's own user may make databases.
		f.Privileged = append(f.Privileged, conformance.PrivilegedLogin{Name: "the lab's user",
			Login:   conformance.Login{Target: network(env, env["USER"], tls), Secrets: password(env["PASSWORD"])},
			Details: []string{rightCreateDB}})
		// A right given to every role (PUBLIC) on the role's own listed
		// database: no way of a sign-in, as the role's own is not. PUBLIC can
		// hold no attribute and no membership ("GRANT": a role is granted to
		// a role; "role \"public\" does not exist" on the lab's 17.12), so
		// none of the sign-in's ways can come from it (rights.go).
		f.Everyone = append(f.Everyone, conformance.EveryoneGrant{Name: "CREATE on the role's own listed database given to every role",
			Grant: func(t *testing.T) func() {
				// The rights in effect: a database with no explicit rights
				// has its defaults (acldefault, "System Information
				// Functions"), which a grant and its revoke write out.
				acl := "SELECT string_agg(e.grantee || ':' || e.privilege_type || ':' || e.is_grantable, ',' ORDER BY e.grantee, e.privilege_type) " +
					"FROM pg_catalog.pg_database d, pg_catalog.aclexplode(coalesce(d.datacl, pg_catalog.acldefault('d', d.datdba))) e " +
					"WHERE d.datname = '" + budgetDB + "'"
				before := asPostgres(t, env, "postgres", acl)
				asPostgres(t, env, "postgres", "GRANT CREATE ON DATABASE "+budgetDB+" TO PUBLIC")
				done := false
				revoke := func() {
					if done {
						return
					}
					done = true
					asPostgres(t, env, "postgres", "REVOKE CREATE ON DATABASE "+budgetDB+" FROM PUBLIC")
					if after := asPostgres(t, env, "postgres", acl); after != before {
						t.Errorf("the database's rights are %q after, %q before", after, before)
					}
				}
				t.Cleanup(revoke)
				return revoke
			}})

		// The sessions of the role, as every role may count them in
		// pg_stat_activity ("The Cumulative Statistics System": usename is
		// shown for every session), asked on a connection of the lab's user.
		watcher, err := pgconn.Connect(ctx, "host="+env["PG_SOCKET"]+" port="+env["PG_PORT"]+" dbname=postgres user="+env["USER"]+
			" password="+env["PASSWORD"]+" sslmode=disable")
		if err != nil {
			t.Fatalf("the watcher's connection: %v", errors.New(strings.ReplaceAll(err.Error(), env["PASSWORD"], "[secret]")))
		}
		t.Cleanup(func() { _ = watcher.Close(context.Background()) })
		f.Sessions = func() int {
			res := watcher.ExecParams(ctx, "SELECT count(*) FROM pg_stat_activity WHERE usename = $1 AND backend_type = 'client backend'",
				[][]byte{[]byte(budgetRole)}, nil, nil, nil).Read()
			if res.Err != nil || len(res.Rows) != 1 {
				return 99
			}
			n, err := strconv.Atoi(string(res.Rows[0][0]))
			if err != nil {
				return 99
			}
			return n
		}
		f.Spend = func(t *testing.T) func() {
			c, err := pgconn.Connect(ctx, "host="+env["PG_HOST"]+" port="+env["PG_PORT"]+" dbname="+budgetDB+" user="+budgetRole+
				" password="+limitedPassword+" sslmode=disable")
			if err != nil {
				t.Fatalf("another program's connection: %v", err)
			}
			return func() { _ = c.Close(context.Background()) }
		}
		f.Lift = func(t *testing.T) func() {
			asPostgres(t, env, "postgres", "ALTER ROLE "+budgetRole+" CONNECTION LIMIT 2")
			return func() { asPostgres(t, env, "postgres", "ALTER ROLE "+budgetRole+" CONNECTION LIMIT 1") }
		}
		// The sessions of the earlier steps are gone before the next counts.
		deadline := time.Now().Add(5 * time.Second)
		for f.Sessions() != 0 && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
		}
		return f
	}
}

// A connection the server refuses at a limit on connections (SQLSTATE 53300,
// "too_many_connections", PostgreSQL: "Appendix A. PostgreSQL Error Codes") is
// answered as connection_limit, in words that say the password is not at
// fault: the person must not be sent to change a password that is right.
func TestARefusalAtALimitSaysThePasswordIsNotAtFault(t *testing.T) {
	server := `too many connections for role "cdmtest_budget"`
	refused := fmt.Errorf("failed to connect: %w", &pgconn.PgError{Severity: "FATAL", Code: "53300", Message: server})
	err := (&session{}).wrap(context.Background(), refused)
	var ee *engine.Error
	if !errors.As(err, &ee) {
		t.Fatalf("want an engine error, got %v", err)
	}
	if ee.Code != engine.CodeConnectionLimit || ee.State != "53300" {
		t.Fatalf("want connection_limit with 53300, got %s %s", ee.Code, ee.State)
	}
	for _, words := range []string{"nothing is wrong with the password", "nothing was done", server} {
		if !strings.Contains(ee.Message, words) {
			t.Errorf("the answer does not say %q: %s", words, ee.Message)
		}
	}
}

// Rows read to their end give their connection back at once, before they are
// closed (heldRows.Next): under a budget of one connection, another piece of
// work gets the pool's one connection well within the wait while the first
// rows are still open.
func TestRowsReadToTheirEndGiveTheirConnectionBack(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	const wait = 2 * time.Second
	opened, err := Driver{}.OpenWith(ctx, network(env, env["USER"], tlsOff), password(env["PASSWORD"]),
		engine.OpenOptions{Connections: 1, Wait: wait})
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	s := opened.(*session)
	bctx, done := s.bind(ctx)
	defer done()
	h, err := s.conns(bctx, s.settings.database)
	if err != nil {
		t.Fatal(err)
	}
	var version string
	if err := h.QueryRow(bctx, "SHOW server_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	t.Logf("server %s", version)
	rows, err := h.Query(bctx, "SELECT generate_series(1, 3)")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		n++
	}
	if err := rows.Err(); err != nil || n != 3 {
		t.Fatalf("read %d rows: %v", n, err)
	}
	start := time.Now()
	var v int
	err = h.QueryRow(bctx, "SELECT 2").Scan(&v)
	took := time.Since(start)
	t.Logf("the next piece of work, with the first rows still open: %v after %v", err, took)
	if err != nil || v != 2 || took >= wait {
		t.Errorf("rows read to their end kept their connection: %v after %v", err, took)
	}
}

// A wait for the pool's connection that ends because the request ended is
// answered as stopped, at once, and not as busy (acquire): busy is only the
// answer of a wait that ran out its own bound (budget.Busy, which counts
// nothing beside its answer).
func TestAWaitEndedByItsRequestIsNotBusy(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	const wait = 2 * time.Second
	opened, err := Driver{}.OpenWith(ctx, network(env, env["USER"], tlsOff), password(env["PASSWORD"]),
		engine.OpenOptions{Connections: 1, Wait: wait})
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	s := opened.(*session)
	// The pool's one connection is held without a place, as in
	// TestAConnectionHeldOutsideTheBudgetIsWaitedForBoundedly.
	bctx, done := s.bind(ctx)
	p, err := s.pool(bctx, s.settings.database)
	if err != nil {
		t.Fatal(err)
	}
	held, err := p.Acquire(bctx)
	done()
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	sctx, stop := context.WithCancel(ctx)
	time.AfterFunc(300*time.Millisecond, stop)
	start := time.Now()
	_, err = s.List(sctx, nil, "")
	took := time.Since(start)
	stop()
	t.Logf("a list whose request ended while it waited: %v after %v", err, took)
	if code := engine.CodeOf(err); code != engine.CodeStopped || took >= wait {
		t.Errorf("a wait ended by its request: %q after %v, want %q before the wait's bound", code, took, engine.CodeStopped)
	}
}

// The library's own pool bound (as many connections as the budget) is a wait
// of its own: work that finds every connection of the pool held otherwise
// than by a place waits at most the budget's wait and a dial's time, and is
// answered as busy, never kept for ever (acquire). Each kind of work that
// takes a pool's connection is asked: a listing (Query, QueryRow), a read's
// and a structure read's transaction (BeginTx), the activity list and a stop.
func TestAConnectionHeldOutsideTheBudgetIsWaitedForBoundedly(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	const wait = 2 * time.Second
	opened, err := Driver{}.OpenWith(ctx, network(env, env["USER"], tlsOff), password(env["PASSWORD"]),
		engine.OpenOptions{Connections: 1, Wait: wait})
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	s := opened.(*session)
	// The pool's one connection is taken by a call of the session that then
	// ends, leaving the connection held without a place.
	bctx, done := s.bind(ctx)
	p, err := s.pool(bctx, s.settings.database)
	if err != nil {
		t.Fatal(err)
	}
	held, err := p.Acquire(bctx)
	done()
	if err != nil {
		t.Fatal(err)
	}
	works := []struct {
		name string
		do   func() error
	}{
		{"list", func() error { _, err := s.List(ctx, nil, ""); return err }},
		{"schemas", func() error { _, err := s.List(ctx, engine.Path{s.settings.database}, ""); return err }},
		{"description", func() error {
			_, err := s.Describe(ctx, engine.Ref{Path: engine.Path{s.settings.database, "pg_catalog"}, Kind: engine.KindTable, Name: "pg_class"})
			return err
		}},
		{"activity", func() error { _, err := s.Activity(ctx); return err }},
		{"stop", func() error { return s.Stop(ctx, "1-1-1") }},
	}
	for _, w := range works {
		answered := make(chan error, 1)
		start := time.Now()
		go func() { answered <- w.do() }()
		select {
		case err := <-answered:
			var ee *engine.Error
			if !errors.As(err, &ee) || ee.Code != engine.CodeConnectionBusy {
				t.Errorf("%s: want connection_busy, got %v", w.name, err)
			}
			if took := time.Since(start); took < wait || took > wait+acquireBeyond+5*time.Second {
				t.Errorf("%s: answered after %v", w.name, took)
			}
		case <-time.After(wait + acquireBeyond + 15*time.Second):
			t.Fatalf("%s: the wait for the pool's connection has no bound", w.name)
		}
	}
	held.Release()
	if _, err := s.List(ctx, nil, ""); err != nil {
		t.Fatalf("once the connection was given back: %v", err)
	}
}
