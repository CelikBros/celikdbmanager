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
