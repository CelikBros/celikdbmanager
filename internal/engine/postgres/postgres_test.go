package postgres

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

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
	dropDatabaseIn(t, s, fixtureDatabase)
	exec(nil,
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
		Driver:          New(),
		Login:           conformance.Login{Target: login, Secrets: password(env["PASSWORD"])},
		Plain:           conformance.Login{Target: network(env, env["PLAIN_USER"], tlsEncrypt), Secrets: password(env["PLAIN_PASSWORD"])},
		Unreachable:     unreachable,
		NoPasswordCheck: noPasswordLogins(login),
		Prepare:         prepare,
		Sleep:           func(seconds int) string { return fmt.Sprintf("SELECT pg_sleep(%d)", seconds) },
		Rows:            func(n int) string { return fmt.Sprintf("SELECT generate_series(1, %d)", n) },
		LongTexts: func(n int, letter string) []string {
			x := strings.Repeat(letter, n)
			return []string{"DROP TABLE IF EXISTS long_texts", "CREATE TABLE long_texts (c text DEFAULT '" + x + "')",
				"COMMENT ON TABLE long_texts IS '" + x + "'", "COMMENT ON COLUMN long_texts.c IS '" + x + "'"}
		},
		Crowd: crowd,
		Choices: func(labels []string) []string {
			return []string{"DROP TABLE IF EXISTS choices", "DROP TYPE IF EXISTS choices_e",
				"CREATE TYPE choices_e AS ENUM (" + literals(labels) + ")", "CREATE TABLE choices (c choices_e)"}
		},
		Typed: typed,
		// The server keeps the first track_activity_query_size bytes of a
		// running statement's text, less the end byte: 1024 on the lab, the
		// default ("Run-time Statistics").
		StatementBound: 1023,
		// "<pid>-<backend start>-<statement start>" (activityID).
		Forge: func(running, other string) string {
			_, rest, _ := strings.Cut(running, "-")
			pid, _, _ := strings.Cut(other, "-")
			return pid + "-" + rest
		},
		Moves:       moves,
		Structure:   structureFixture,
		SectionPage: lowerPage,
		Lock: func(table string) []string {
			return []string{"BEGIN", "LOCK TABLE " + quote(table) + " IN ACCESS EXCLUSIVE MODE"}
		},
		// pg_get_expr, pg_get_indexdef and the size functions wait for the
		// relation's lock (the structure design's §3, run on the lab):
		// Describe writes the default of a with pg_get_expr, the indexes
		// their definitions, the checks their expressions. A foreign key's
		// definition (pg_get_constraintdef) did not wait on the lab, nor do
		// the outline, the referencing keys and the groups, which read the
		// catalogue only. A read and a count wait for the lock as their
		// SELECT does, within the read's lock_timeout (readGuard).
		LockedCalls: []string{"describe", string(engine.StructureIndexes), string(engine.StructureChecks), "read", "count"},
		LockedFacts: []string{"table_bytes", "index_bytes", "total_bytes"},
		Canary:      canaryOf(env),
		Cautions:    cautionsOf(env),
		Changes:     changeFixture,
		// The budget's roles sign in over TCP with their password, the
		// way the panel's customers' do.
		Budget: budgetFixture(env, tlsEncrypt),
		// A function of the fixture's schema, which a SELECT calls, inserts
		// a row (readOnlyRun).
		ReadThatWrites: func(engine.Path) conformance.ReadThatWrites {
			return conformance.ReadThatWrites{
				Setup: []string{"DROP FUNCTION IF EXISTS rw_write()", "DROP TABLE IF EXISTS rw_rows", "CREATE TABLE rw_rows (n integer)",
					"CREATE FUNCTION rw_write() RETURNS integer LANGUAGE sql AS 'INSERT INTO rw_rows VALUES (1) RETURNING n'"},
				Text:    "SELECT rw_write()",
				Count:   "SELECT count(*) FROM rw_rows",
				Cleanup: []string{"DROP FUNCTION IF EXISTS rw_write()", "DROP TABLE IF EXISTS rw_rows"},
			}
		},
		Tables: func(*testing.T) conformance.TablesFixture {
			return conformance.TablesFixture{
				// ACCESS SHARE, a reader's lock, conflicts only with ACCESS
				// EXCLUSIVE, which ALTER TABLE takes ("Explicit Locking").
				Hold: func(table string) []string {
					return []string{"BEGIN", "LOCK TABLE " + quote(table) + " IN ACCESS SHARE MODE"}
				},
				Expression: "'x' || 'y'",
			}
		},
		Definitions: definitionsFixture,
	}
}

// literals writes texts as a list of string literals.
func literals(texts []string) string {
	var out []string
	for _, t := range texts {
		out = append(out, "'"+strings.ReplaceAll(t, "'", "''")+"'")
	}
	return strings.Join(out, ", ")
}

// crowdDatabase holds the crowded schema of the conformance suite's paging
// check. It is a database of its own so that it is dropped in one statement:
// dropping thousands of tables in one transaction takes a lock on each, more
// than the server's lock table holds by default (max_locks_per_transaction,
// "Lock Management").
const crowdDatabase = "cdmtest_crowd"

// crowd makes the paging check's container: a schema in a database of its own,
// the tables and views made by DO blocks of a thousand each, each block a
// transaction of its own for the same reason.
func crowd(t *testing.T, s engine.Session, tables, views []string) engine.Path {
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
	dropDatabaseIn(t, s, crowdDatabase)
	exec(nil, "CREATE DATABASE "+crowdDatabase)
	t.Cleanup(func() { dropDatabaseIn(t, s, crowdDatabase) })
	exec(engine.Path{crowdDatabase}, "CREATE SCHEMA crowd")
	block := func(names []string, make string) []string {
		var out []string
		for len(names) > 0 {
			n := min(len(names), 1000)
			out = append(out, "DO $$ DECLARE n text; BEGIN FOREACH n IN ARRAY ARRAY["+literals(names[:n])+
				"]::text[] LOOP EXECUTE format('"+make+"', n); END LOOP; END $$")
			names = names[n:]
		}
		return out
	}
	scope := engine.Path{crowdDatabase, "crowd"}
	exec(scope, append(block(tables, "CREATE TABLE crowd.%I (id integer)"),
		block(views, "CREATE VIEW crowd.%I AS SELECT 1 AS id")...)...)
	return scope
}

// typed is the conformance suite's table of types (Harness.Typed): types with
// and without comparisons and an order (json, xml, point, an array of point),
// arrays, a range and a multirange, a domain, an enum and a composite of the
// fixture's own.
var typed = []string{
	"DROP TABLE IF EXISTS typed", "DROP TYPE IF EXISTS typed_mood", "DROP DOMAIN IF EXISTS typed_count",
	"DROP TYPE IF EXISTS typed_pair",
	"CREATE TYPE typed_mood AS ENUM ('calm', 'bright')",
	"CREATE DOMAIN typed_count AS integer CHECK (VALUE >= 0)",
	"CREATE TYPE typed_pair AS (a integer, b text)",
	`CREATE TABLE typed (id integer PRIMARY KEY, j json, jb jsonb, p point, x xml, arr integer[], vc varchar(20),
		ch char(3), net cidr, u uuid, mood typed_mood, cnt typed_count, pair typed_pair, r int4range,
		mr int4multirange, b boolean, ts timestamptz, iv interval, cash money, bits bit(4), tsv tsvector,
		words text[], pts point[], n name, oid oid)`,
	`INSERT INTO typed VALUES (1, '{"a": 1}', '{"a": 1}', '(1,2)', '<a/>', '{1,2}', 'vc', 'abc', '10.0.0.0/8',
		'00000000-0000-0000-0000-000000000001', 'calm', 5, '(1,x)', '[1,5)', '{[1,5)}', true,
		'2024-02-29 13:14:15+00', '1 day', 12.5, B'1010', 'a b', '{x,y}', '{"(1,2)"}', 'name', 7)`,
}

// moves are the ways the lab user can change a console's place. The lab user
// is a member of no other role, so SET ROLE can only name itself here; other
// roles and SET SESSION AUTHORIZATION are tried on a private cluster
// (TestAPlaceNamesTheRole). Temporary tables are tried there too
// (TestATemporarySchemaIsSearchedFirst): their schema's name is the server's.
func moves(scope engine.Path, start engine.Place) []conformance.Move {
	db, schema := scope[0], scope[1]
	at := func(path engine.Path, search ...string) engine.Place {
		return engine.Place{Path: path, Search: search, User: start.User}
	}
	public := at(engine.Path{db, "public"}, "pg_catalog", "public")
	return []conformance.Move{
		{Name: "SET search_path", Statements: []string{"SET search_path TO public, " + quote(schema)},
			Want: at(engine.Path{db, "public"}, "pg_catalog", "public", schema)},
		{Name: "a schema that does not exist and $user without a schema are skipped",
			Statements: []string{`SET search_path TO cdm_no_such_schema, "$user", ` + quote(schema)},
			Want:       at(engine.Path{db, schema}, "pg_catalog", schema)},
		{Name: "an empty search path leaves the database and the catalog",
			Statements: []string{"SELECT pg_catalog.set_config('search_path', '', false)"},
			Want:       at(engine.Path{db}, "pg_catalog")},
		{Name: "pg_catalog named is searched where it stands",
			Statements: []string{"SET search_path TO " + quote(schema) + ", pg_catalog"},
			Want:       at(engine.Path{db, schema}, schema, "pg_catalog")},
		{Name: "SET LOCAL inside a transaction", Statements: []string{"BEGIN", "SET LOCAL search_path TO public"}, Want: public},
		{Name: "SET inside a transaction", Statements: []string{"BEGIN", "SET search_path TO public"}, Want: public},
		{Name: "a ROLLBACK undoes SET", Statements: []string{"BEGIN", "SET search_path TO public", "ROLLBACK"}, Want: start},
		{Name: "a COMMIT keeps SET", Statements: []string{"BEGIN", "SET search_path TO public", "COMMIT"}, Want: public},
		{Name: "a function moves it", Statements: []string{
			"CREATE OR REPLACE FUNCTION place_move() RETURNS void LANGUAGE plpgsql AS " +
				"$$ BEGIN PERFORM pg_catalog.set_config('search_path', 'public', false); END $$",
			"SELECT place_move()"}, Want: public},
		{Name: "a procedure moves it", Statements: []string{
			"CREATE OR REPLACE PROCEDURE place_call() LANGUAGE plpgsql AS " +
				"$$ BEGIN PERFORM pg_catalog.set_config('search_path', 'public', false); END $$",
			"CALL place_call()"}, Want: public},
		{Name: "a function's own SET gives the place back", Statements: []string{
			"CREATE OR REPLACE FUNCTION place_keep() RETURNS integer LANGUAGE sql SET search_path = public AS $$ SELECT 1 $$",
			"SELECT place_keep()"}, Want: start},
		{Name: "SET ROLE to oneself", Statements: []string{"SET ROLE " + quote(start.User)}, Want: start},
		{Name: "SET ROLE NONE", Statements: []string{"SET ROLE NONE"}, Want: start},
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
		for _, st := range split(c.script, reading{backslashes: c.backslashes}) {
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
		"(SELECT 1)":                                            engine.EffectRead,
	}
	for text, want := range cases {
		st := split(text, reading{})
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
	t.Setenv("PGCLIENTENCODING", "SJIS")
	t.Setenv("PGOPTIONS", "-c client_encoding=SJIS -c standard_conforming_strings=off")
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
		len(cfg.RuntimeParams) != 6 || cfg.RuntimeParams["application_name"] != "app" || cfg.RuntimeParams["extra_float_digits"] != "1" ||
		cfg.RuntimeParams["client_encoding"] != "UTF8" {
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

// throwaway makes a database of its own for one test and drops it at the end,
// also when the test fails, and returns a session and a console in it.
func throwaway(t *testing.T, name string) (engine.Session, *console) {
	t.Helper()
	env := lab(t)
	ctx := context.Background()
	s, err := New().Open(ctx, network(env, env["USER"], tlsEncrypt), password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	admin := func(statements ...string) {
		t.Helper()
		c, err := s.Console(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		conformance.Exec(t, c, statements...)
	}
	dropDatabaseIn(t, s, name)
	admin("CREATE DATABASE " + name)
	t.Cleanup(func() {
		dropDatabaseIn(t, s, name)
		_ = s.Close()
	})
	c, err := s.Console(ctx, engine.Path{name})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return s, c.(*console)
}

// outcomeOf runs one Statement as given and reads all it produces: the first
// column of every row, the rows changed, the messages.
func outcomeOf(c engine.Console, stmt engine.Statement) (cells []string, affected int64, messages []string, err error) {
	ctx := context.Background()
	out, err := c.Run(ctx, stmt, conformance.Limits)
	if err != nil {
		return nil, -1, nil, err
	}
	affected = -1
	for {
		res, err := out.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			_ = out.Close()
			return cells, affected, messages, err
		}
		messages = append(messages, res.Messages...)
		if res.Affected >= 0 {
			affected = res.Affected
		}
		if res.Rows != nil {
			for res.Rows.Next(ctx) {
				cells = append(cells, res.Rows.Row()[0].Text)
			}
			err := res.Rows.Err()
			_ = res.Rows.Close()
			if err != nil {
				_ = out.Close()
				return cells, affected, messages, err
			}
		}
	}
	return cells, affected, messages, out.Close()
}

// must runs a text that splits into one statement and fails the test on an
// error.
// confirmed runs a read that writes as the person does: refused at first, in
// the console's read-only transaction (readOnlyRun), then run as written once
// it is asked again. A text the session refused so before is asked about at
// once, and runs.
func confirmed(t *testing.T, c engine.Console, text string) []string {
	t.Helper()
	if st, err := c.Split(text); err == nil && len(st) == 1 && st[0].Effect == engine.EffectUnknown {
		return must(t, c, text)
	}
	if err := try(c, text); engine.CodeOf(err) != engine.CodeStatement {
		t.Fatalf("%q at first: %v, want %s", text, err, engine.CodeStatement)
	}
	return must(t, c, text)
}

func must(t *testing.T, c engine.Console, text string) []string {
	t.Helper()
	st, err := c.Split(text)
	if err != nil || len(st) != 1 {
		t.Fatalf("%q splits into %+v %v", text, st, err)
	}
	cells, _, _, err := outcomeOf(c, st[0])
	if err != nil {
		t.Fatalf("%q: %v", text, err)
	}
	return cells
}

// TestTheServerRunsOneStatementPerText proves what the console rests on: sent
// as the console sends a statement, a text that holds two commands is refused
// whole and nothing of it runs (the reviewer's C1 and C2 texts).
func TestTheServerRunsOneStatementPerText(t *testing.T) {
	_, c := throwaway(t, "cdmtest_fix_pg_one")
	must(t, c, "CREATE TABLE t (n int)")
	must(t, c, "INSERT INTO t VALUES (1), (2), (3)")
	ctx := context.Background()
	for _, text := range []string{
		"SELECT 1 --\r; DELETE FROM t; SELECT 2\n, 3",
		"CREATE FUNCTION f() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 1 AS case; END; DROP TABLE t;",
		"CREATE VIEW v AS SELECT s.begin atomic FROM (SELECT 1 AS begin) s; DROP TABLE t;",
		"SELECT 1; DELETE FROM t",
	} {
		c.run.Lock()
		_, err := send(ctx, c.conn, text).Close()
		c.note()
		c.run.Unlock()
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != "42601" {
			t.Errorf("%q: %v, want the server's refusal 42601", text, err)
		}
		if got := must(t, c, "SELECT count(*) FROM t"); got[0] != "3" {
			t.Fatalf("after %q the table holds %v rows", text, got)
		}
	}
	// The driver's own reading of the same texts.
	st, _ := c.Split("SELECT 1 --\r; DELETE FROM t; SELECT 2\n, 3")
	if len(st) != 3 || st[1].Text != "DELETE FROM t" || st[1].Effect != engine.EffectDestructive {
		t.Errorf("C1 splits into %+v", st)
	}
	st, _ = c.Split("CREATE FUNCTION f() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 1 AS case; END; DROP TABLE t;")
	if len(st) != 2 || st[1].Text != "DROP TABLE t" || st[1].Effect != engine.EffectDestructive {
		t.Errorf("C2 splits into %+v", st)
	}
}

// TestRunReadsTheStatementAgain: a setting that changes how text is read,
// changed by a statement of the same script, makes Run refuse the statements
// after it, and the table stands. Split afterwards reads by the new setting.
func TestRunReadsTheStatementAgain(t *testing.T) {
	s, c := throwaway(t, "cdmtest_fix_pg_again")
	must(t, c, "CREATE TABLE t (id int PRIMARY KEY, a int, n text)")
	reset := func() {
		must(t, c, "TRUNCATE t")
		must(t, c, "INSERT INTO t VALUES (1, 1, 'a'), (2, 2, 'b'), (3, 3, 'c')")
	}
	// The table is looked at from a console of its own: while c is in SJIS
	// its values come as bytes (encodingNote).
	look, err := s.Console(context.Background(), engine.Path{"cdmtest_fix_pg_again"})
	if err != nil {
		t.Fatal(err)
	}
	defer look.Close()
	unchanged := func(when string) {
		t.Helper()
		if got := strings.Join(must(t, look, "SELECT a::text || n FROM t ORDER BY id"), ","); got != "1a,2b,3c" {
			t.Errorf("%s the table holds %s", when, got)
		}
	}
	reset()
	for _, script := range []string{
		`SET standard_conforming_strings = off; UPDATE t SET n = 'x\' WHERE id = 1 '`,
		`SET standard_conforming_strings = off; UPDATE t SET n = 'x\' WHERE id = 1 --'`,
		`SET client_encoding = 'SJIS'; UPDATE t SET n = E'Ã\', a = 0 --' WHERE id = 1`,
	} {
		st, _ := c.Split(script)
		if len(st) != 2 {
			t.Fatalf("%q splits into %+v", script, st)
		}
		if _, _, _, err := outcomeOf(c, st[0]); err != nil {
			t.Fatal(err)
		}
		_, _, _, err := outcomeOf(c, st[1])
		if engine.CodeOf(err) != engine.CodeStatement {
			t.Errorf("%q after the setting changed: %v, want code %q", st[1].Text, err, engine.CodeStatement)
		}
		unchanged("after " + script)
		again, _ := c.Split(st[1].Text)
		if len(again) != 1 || (again[0].Effect != engine.EffectUnknown && again[0].Effect != engine.EffectDestructive) {
			t.Errorf("%q split again under the new setting: %+v", st[1].Text, again)
		}
		if strings.Contains(script, "SJIS") {
			// The engine reads the text otherwise than the lexer: under
			// SJIS the bytes 83 5C are one character, the string ends
			// after them and the condition is a comment. Run after the
			// window, the statement changes every row.
			_, affected, _, err := outcomeOf(c, again[0])
			if err != nil || affected != 3 {
				t.Errorf("under SJIS the statement changed %d rows: %v", affected, err)
			}
			reset()
		}
		must(t, c, "RESET ALL")
		unchanged("after RESET ALL")
	}

	// An E string continued over a line break keeps its escapes: the
	// statement has no condition of its own, and the engine agrees.
	st, _ := c.Split("UPDATE t SET n = E'x'\n'\\' WHERE id = 1 --'")
	if len(st) != 1 || st[0].Effect != engine.EffectDestructive {
		t.Fatalf("the continued string: %+v", st)
	}
	if _, affected, _, err := outcomeOf(c, st[0]); err != nil || affected != 3 {
		t.Errorf("the continued string changed %d rows: %v", affected, err)
	}
}

// TestTheConsoleKeepsWhatItNeeds: what the console does, sent with the
// extended protocol.
func TestTheConsoleKeepsWhatItNeeds(t *testing.T) {
	_, c := throwaway(t, "cdmtest_fix_pg_keeps")
	must(t, c, "CREATE TABLE t (n int)")
	must(t, c, "INSERT INTO t VALUES (1), (2), (3)")
	refused := func(text string, effect engine.Effect) {
		t.Helper()
		start := time.Now()
		_, _, _, err := outcomeOf(c, engine.Statement{Text: text, Effect: effect})
		if engine.CodeOf(err) != engine.CodeStatement {
			t.Errorf("%q: %v, want code %q", text, err, engine.CodeStatement)
		}
		if took := time.Since(start); took > 2*time.Second {
			t.Errorf("%q took %v", text, took)
		}
		if got := must(t, c, "SELECT count(*) FROM t"); got[0] != "3" {
			t.Errorf("after %q: %v", text, got)
		}
	}
	refused("COPY t FROM STDIN", engine.EffectUnknown)
	refused("COPY t TO STDOUT", engine.EffectUnknown)
	refused("COPY (SELECT 1) TO STDOUT", engine.EffectUnknown)
	refused("SELECT $1", engine.EffectRead)
	refused("", engine.EffectUnknown)
	refused("SELECT 1 \x00", engine.EffectUnknown)

	// The server refuses a parameter the statement has no value for; the
	// connection stays.
	c.run.Lock()
	_, err := send(context.Background(), c.conn, "SELECT $1").Close()
	c.note()
	c.run.Unlock()
	if err == nil || c.conn.IsClosed() {
		t.Errorf("a parameter without a value: %v, connection closed %v", err, c.conn.IsClosed())
	}

	for _, text := range []string{
		"VACUUM t", "ANALYZE t", "LISTEN cdmtest_fix_channel", "SET work_mem = '8MB'",
		"CREATE DATABASE cdmtest_fix_pg_keeps2", "DROP DATABASE cdmtest_fix_pg_keeps2",
		"CREATE FUNCTION body() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 1; SELECT CASE WHEN true THEN 2 END; END",
		"CREATE FUNCTION dollar() RETURNS int LANGUAGE plpgsql AS $$ BEGIN RETURN 3; END $$",
	} {
		must(t, c, text)
	}
	if got := must(t, c, "SHOW work_mem"); got[0] != "8MB" {
		t.Errorf("SHOW after SET: %v", got)
	}
	if got := must(t, c, "SELECT body() + dollar()"); got[0] != "5" {
		t.Errorf("the two functions: %v", got)
	}
	st, _ := c.Split("DO $$ BEGIN RAISE NOTICE 'hello from the lab'; END $$")
	if _, _, messages, err := outcomeOf(c, st[0]); err != nil || !strings.Contains(strings.Join(messages, " "), "hello from the lab") {
		t.Errorf("a notice: %v %v", messages, err)
	}

	// A failed transaction.
	must(t, c, "BEGIN")
	st, _ = c.Split("SELECT 1 / 0")
	if _, _, _, err := outcomeOf(c, st[0]); engine.CodeOf(err) != engine.CodeStatement {
		t.Errorf("division by zero: %v", err)
	}
	if !c.InTransaction() {
		t.Error("a failed transaction is not reported as open")
	}
	st, _ = c.Split("SELECT 1")
	if _, _, _, err := outcomeOf(c, st[0]); err == nil {
		t.Error("a statement ran inside a failed transaction")
	}
	must(t, c, "ROLLBACK")
	if c.InTransaction() {
		t.Error("ROLLBACK left a transaction open")
	}
}
