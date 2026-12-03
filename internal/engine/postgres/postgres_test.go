package postgres

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// lab reads where the test engine is. The tests that need a real PostgreSQL run
// only inside the lab machine (lab/conformance.sh); anywhere else they are
// skipped, and say so.
func lab(t *testing.T) map[string]string {
	t.Helper()
	env := make(map[string]string)
	for _, key := range []string{"PG_HOST", "PG_PORT", "PG_SOCKET", "USER", "PASSWORD", "PLAIN_USER", "PLAIN_PASSWORD"} {
		env[key] = os.Getenv("CDM_LAB_" + key)
		if env[key] == "" {
			if os.Getenv("CDM_LAB_REQUIRED") != "" {
				t.Fatalf("CDM_LAB_%s is not set", key)
			}
			t.Skip("no lab engine: run lab/conformance.sh")
		}
	}
	return env
}

func network(env map[string]string, user, tls string) engine.Target {
	return engine.Target{Driver: ID, Values: map[string]string{
		fieldVia: viaNetwork, fieldHost: env["PG_HOST"], fieldPort: env["PG_PORT"],
		fieldTLS: tls, fieldUser: user, fieldDatabase: "postgres",
	}}
}

func password(value string) engine.Secrets {
	return engine.Secrets{fieldPassword: engine.NewSecret(value)}
}

const fixtureDatabase = "cdmtest_conformance"
const fixtureSchema = "Fixture Şema"

func prepare(t *testing.T, s engine.Session) engine.Path {
	t.Helper()
	ctx := context.Background()
	exec := func(scope engine.Path, statements ...string) {
		t.Helper()
		c, err := s.Console(ctx, scope)
		if err != nil {
			t.Fatalf("console in %q: %v", scope, err)
		}
		defer c.Close()
		conformance.Exec(t, c, statements...)
	}
	exec(nil,
		"DROP DATABASE IF EXISTS "+fixtureDatabase+" WITH (FORCE)",
		"CREATE DATABASE "+fixtureDatabase,
	)
	exec(engine.Path{fixtureDatabase}, "CREATE SCHEMA "+quote(fixtureSchema))
	scope := engine.Path{fixtureDatabase, fixtureSchema}
	exec(scope,
		`CREATE TABLE people (id integer PRIMARY KEY, name text NOT NULL, note text)`,
		`INSERT INTO people VALUES (1, 'Ada', ''), (2, 'Grace', NULL), (3, 'Linus', 'kernel'),
			(4, 'Ünsal', '100%_sure'), (5, 'O''Brien', 'quote')`,
		`CREATE VIEW people_view AS SELECT id, name FROM people`,
		`CREATE TABLE series (n integer PRIMARY KEY, label text NOT NULL)`,
		`INSERT INTO series SELECT g, 'row-' || lpad(g::text, 3, '0') FROM generate_series(1, 250) g`,
		`CREATE TABLE nokey (a integer, b integer)`,
		`INSERT INTO nokey VALUES (1, 1), (1, 1)`,
		`CREATE TABLE kinds (id integer PRIMARY KEY, big bigint, exact numeric(38,9), long text,
			bytes bytea, day date, stamp timestamp)`,
		fmt.Sprintf(`INSERT INTO kinds VALUES (1, %s, %s, repeat('x', %d), '\x00ff10', '2024-02-29', '2024-02-29 13:14:15')`,
			conformance.Big, conformance.Exact, conformance.LongLength),
		`CREATE TABLE `+quote(conformance.OddTable)+` (`+quote(conformance.OddColumn)+` integer PRIMARY KEY)`,
		`INSERT INTO `+quote(conformance.OddTable)+` VALUES (7)`,
	)
	return scope
}

func harness(env map[string]string, login engine.Target) conformance.Harness {
	unreachable := network(env, env["USER"], tlsOff)
	unreachable.Values[fieldPort] = "1"
	return conformance.Harness{
		Driver:      New(),
		Login:       conformance.Login{Target: login, Secrets: password(env["PASSWORD"])},
		Plain:       conformance.Login{Target: network(env, env["PLAIN_USER"], tlsEncrypt), Secrets: password(env["PLAIN_PASSWORD"])},
		Unreachable: unreachable,
		Prepare:     prepare,
		Sleep:       func(seconds int) string { return fmt.Sprintf("SELECT pg_sleep(%d)", seconds) },
	}
}

func TestConformance(t *testing.T) {
	env := lab(t)
	conformance.Run(t, harness(env, network(env, env["USER"], tlsEncrypt)))
}

func TestConformanceThroughTheSocket(t *testing.T) {
	env := lab(t)
	socket := engine.Target{Driver: ID, Values: map[string]string{
		fieldVia: viaSocket, fieldSocket: env["PG_SOCKET"], fieldPort: env["PG_PORT"],
		fieldUser: env["USER"], fieldDatabase: "postgres",
	}}
	conformance.Run(t, harness(env, socket))
}

func TestProtectionOfTheConnection(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	secure := func(s engine.Session) string {
		t.Helper()
		c, err := s.Console(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		st, _ := c.Split("SELECT ssl::text FROM pg_stat_ssl WHERE pid = pg_backend_pid()")
		out, err := c.Run(ctx, st[0], conformance.Limits)
		if err != nil {
			t.Fatal(err)
		}
		defer out.Close()
		res, err := out.Next(ctx)
		if err != nil || !res.Rows.Next(ctx) {
			t.Fatalf("no answer: %v", err)
		}
		return res.Rows.Row()[0].Text
	}

	// The lab server's certificate is signed by nobody: checking it must
	// refuse the connection, and say that this is why.
	if s, err := New().Open(ctx, network(env, env["USER"], tlsVerify), password(env["PASSWORD"])); err == nil {
		_ = s.Close()
		t.Fatal("a certificate nobody signed passed the check")
	} else if engine.CodeOf(err) != engine.CodeTLS {
		t.Errorf("code %q, want %q: %v", engine.CodeOf(err), engine.CodeTLS, err)
	}

	for choice, want := range map[string]string{tlsEncrypt: "true", tlsOff: "false"} {
		s, err := New().Open(ctx, network(env, env["USER"], choice), password(env["PASSWORD"]))
		if err != nil {
			t.Fatalf("%s: %v", choice, err)
		}
		if got := secure(s); got != want {
			t.Errorf("with the choice %q the server says encrypted = %s", choice, got)
		}
		_ = s.Close()
	}
}

func TestSplitFollowsTheEnginesOwnRules(t *testing.T) {
	cases := []struct {
		name        string
		script      string
		backslashes bool
		want        []string
	}{
		{"dollar-quoted bodies", "DO $$ BEGIN PERFORM 1; END $$; SELECT 1",
			false, []string{"DO $$ BEGIN PERFORM 1; END $$", "SELECT 1"}},
		{"tagged dollar quotes", "SELECT $a$ ; $$ ; $a$; SELECT 2",
			false, []string{"SELECT $a$ ; $$ ; $a$", "SELECT 2"}},
		{"a dollar inside a name is not a quote", "SELECT a$b$c; SELECT 2",
			false, []string{"SELECT a$b$c", "SELECT 2"}},
		{"parameters are not quotes", "SELECT $1; SELECT $2",
			false, []string{"SELECT $1", "SELECT $2"}},
		{"nested comments", "SELECT 1 /* a /* b; */ c; */; SELECT 2",
			false, []string{"SELECT 1", "SELECT 2"}},
		{"a doubled quote", "SELECT 'it''s; fine'; SELECT 2",
			false, []string{"SELECT 'it''s; fine'", "SELECT 2"}},
		{"a backslash is a plain character by default", `SELECT 'a\'; SELECT 2`,
			false, []string{`SELECT 'a\'`, "SELECT 2"}},
		{"unless the connection says otherwise", `SELECT 'a\'; SELECT 2`,
			true, []string{`SELECT 'a\'; SELECT 2`}},
		{"and always in an E string", `SELECT E'a\'; b'; SELECT 2`,
			false, []string{`SELECT E'a\'; b'`, "SELECT 2"}},
		{"quoted names", `SELECT 1 AS "a;b""c"; SELECT 2`,
			false, []string{`SELECT 1 AS "a;b""c"`, "SELECT 2"}},
		{"semicolons inside parentheses", "CREATE RULE r AS ON INSERT TO t DO (SELECT 1; SELECT 2); SELECT 3",
			false, []string{"CREATE RULE r AS ON INSERT TO t DO (SELECT 1; SELECT 2)", "SELECT 3"}},
		{"a routine body written in SQL",
			"CREATE FUNCTION f() RETURNS int BEGIN ATOMIC SELECT CASE WHEN true THEN 1 END; SELECT 2; END; SELECT 3",
			false, []string{"CREATE FUNCTION f() RETURNS int BEGIN ATOMIC SELECT CASE WHEN true THEN 1 END; SELECT 2; END", "SELECT 3"}},
		{"an unfinished string swallows the rest", "SELECT 'abc; SELECT 2",
			false, []string{"SELECT 'abc; SELECT 2"}},
	}
	for _, c := range cases {
		var got []string
		for _, st := range split(c.script, c.backslashes) {
			got = append(got, st.Text)
		}
		if strings.Join(got, "\x00") != strings.Join(c.want, "\x00") {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func TestWhatAStatementDoes(t *testing.T) {
	cases := map[string]engine.Effect{
		"SELECT * FROM t":                                       engine.EffectRead,
		"SELECT * INTO t2 FROM t":                               engine.EffectStructure,
		"SELECT (SELECT 1) FROM t FOR UPDATE":                   engine.EffectRead,
		"WITH x AS (SELECT 1) SELECT * FROM x":                  engine.EffectRead,
		"WITH x AS (DELETE FROM t RETURNING *) SELECT * FROM x": engine.EffectUnknown,
		"EXPLAIN SELECT 1":                                      engine.EffectRead,
		"EXPLAIN ANALYZE DELETE FROM t":                         engine.EffectUnknown,
		"EXPLAIN (ANALYZE, BUFFERS) SELECT 1":                   engine.EffectUnknown,
		"INSERT INTO t VALUES (1) ON CONFLICT DO NOTHING":       engine.EffectWrite,
		"UPDATE t SET a = (SELECT b FROM u WHERE u.id = 1)":     engine.EffectDestructive,
		"UPDATE t SET a = 1 WHERE id IN (SELECT id FROM u)":     engine.EffectWrite,
		"DELETE FROM t USING u WHERE t.id = u.id":               engine.EffectWrite,
		`DELETE FROM t WHERE "where" = 1`:                       engine.EffectWrite,
		`DELETE FROM "where"`:                                   engine.EffectDestructive,
		"DELETE FROM t RETURNING $$ WHERE $$":                   engine.EffectDestructive,
		"TRUNCATE t":                                            engine.EffectDestructive,
		"DROP SCHEMA s CASCADE":                                 engine.EffectDestructive,
		"ALTER TABLE t ADD COLUMN c int":                        engine.EffectStructure,
		"ALTER TABLE t DROP CONSTRAINT k":                       engine.EffectDestructive,
		"CREATE INDEX ON t (a)":                                 engine.EffectStructure,
		"START TRANSACTION":                                     engine.EffectTransaction,
		"SAVEPOINT a":                                           engine.EffectTransaction,
		"SET search_path TO x":                                  engine.EffectSession,
		"DO $$ BEGIN DELETE FROM t; END $$":                     engine.EffectUnknown,
		"CALL p()":                                              engine.EffectUnknown,
		"COPY t FROM STDIN":                                     engine.EffectUnknown,
		"(SELECT 1)":                                            engine.EffectUnknown,
	}
	for text, want := range cases {
		st := split(text, false)
		if len(st) != 1 || st[0].Effect != want {
			t.Errorf("%q: %+v, want effect %d", text, st, want)
		}
	}
}

func TestNothingIsTakenFromTheEnvironment(t *testing.T) {
	t.Setenv("PGPASSWORD", "from-the-environment")
	t.Setenv("PGHOST", "elsewhere.invalid")
	t.Setenv("PGUSER", "somebody")
	t.Setenv("PGDATABASE", "something")
	t.Setenv("PGSSLMODE", "require")
	t.Setenv("PGAPPNAME", "other")
	st, err := readTarget(engine.Target{Driver: ID, Values: map[string]string{
		fieldVia: viaNetwork, fieldHost: "db.example", fieldPort: "5433", fieldTLS: tlsOff, fieldUser: "me",
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := st.connConfig("mine", "app")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host != "db.example" || cfg.Port != 5433 || cfg.User != "me" || cfg.Database != "mine" ||
		cfg.Password != "" || cfg.TLSConfig != nil || len(cfg.Fallbacks) != 0 ||
		len(cfg.RuntimeParams) != 1 || cfg.RuntimeParams["application_name"] != "app" {
		t.Errorf("the configuration took something from the environment: host %q port %d user %q database %q password set %v tls %v fallbacks %d params %v",
			cfg.Host, cfg.Port, cfg.User, cfg.Database, cfg.Password != "", cfg.TLSConfig != nil, len(cfg.Fallbacks), cfg.RuntimeParams)
	}
}

func TestTheDriverRegisters(t *testing.T) {
	var reg engine.Registry
	if err := reg.Register(New()); err != nil {
		t.Fatal(err)
	}
}
