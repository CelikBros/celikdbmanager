package mariadb

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// lab reads where the test engine is. The tests that need a real MariaDB run
// only inside the lab machine (lab/conformance.sh); anywhere else they are
// skipped, and say so.
func lab(t *testing.T) map[string]string {
	t.Helper()
	env := make(map[string]string)
	for _, key := range []string{"MARIADB_HOST", "MARIADB_PORT", "MARIADB_SOCKET", "USER", "PASSWORD", "PLAIN_USER", "PLAIN_PASSWORD"} {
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

// serverAtLeast says whether the session's server is MariaDB of the given
// version or newer, read from VERSION() as the session reports it
// ("10.11.14-MariaDB-0ubuntu0.24.04.1").
func serverAtLeast(t *testing.T, s engine.Session, major, minor int) bool {
	t.Helper()
	return versionAtLeast(t, s.Server().Version, major, minor)
}

// versionAtLeast says whether a version VERSION() answered is the given one or
// newer.
func versionAtLeast(t *testing.T, version string, major, minor int) bool {
	t.Helper()
	parts := strings.SplitN(version, ".", 3)
	if len(parts) < 2 {
		t.Fatalf("the server's version %q has no major and minor version", version)
	}
	gotMajor, err1 := strconv.Atoi(parts[0])
	gotMinor, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		t.Fatalf("the server's version %q has no major and minor version", version)
	}
	return gotMajor > major || gotMajor == major && gotMinor >= minor
}

func network(env map[string]string, user, tls string) engine.Target {
	return engine.Target{Driver: ID, Values: map[string]string{
		fieldVia: viaNetwork, fieldHost: env["MARIADB_HOST"], fieldPort: env["MARIADB_PORT"],
		fieldTLS: tls, fieldUser: user,
	}}
}

func socket(env map[string]string, user string) engine.Target {
	return engine.Target{Driver: ID, Values: map[string]string{
		fieldVia: viaSocket, fieldSocket: env["MARIADB_SOCKET"], fieldUser: user,
	}}
}

func password(value string) engine.Secrets {
	return engine.Secrets{fieldPassword: engine.NewSecret(value)}
}

// The test user may create databases whose names start with cdmtest_.
const fixtureDatabase = "cdmtest_conformance"

func execIn(t *testing.T, s engine.Session, scope engine.Path, statements ...string) {
	t.Helper()
	c, err := s.Console(context.Background(), scope)
	if err != nil {
		t.Fatalf("console in %q: %v", scope, err)
	}
	defer c.Close()
	conformance.Exec(t, c, statements...)
}

func prepare(t *testing.T, s engine.Session) engine.Path {
	t.Helper()
	execIn(t, s, nil,
		"DROP DATABASE IF EXISTS "+fixtureDatabase,
		"CREATE DATABASE "+fixtureDatabase+" CHARACTER SET utf8mb4",
	)
	scope := engine.Path{fixtureDatabase}
	execIn(t, s, scope,
		`CREATE TABLE people (id int PRIMARY KEY, name varchar(100) NOT NULL, note text)`,
		`INSERT INTO people VALUES (1, 'Ada', ''), (2, 'Grace', NULL), (3, 'Linus', 'kernel'),
			(4, 'Ünsal', '100%_sure'), (5, 'O''Brien', 'quote')`,
		`CREATE VIEW people_view AS SELECT id, name FROM people`,
		`CREATE TABLE series (n int PRIMARY KEY, label varchar(20) NOT NULL)`,
		// The 250 rows come from a recursive common table expression, which
		// both products have (MariaDB 10.2, MySQL 8.0); MariaDB's Sequence
		// storage engine would do it too, but MySQL lacks it.
		`INSERT INTO series WITH RECURSIVE g (n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM g WHERE n < 250)
			SELECT n, CONCAT('row-', LPAD(n, 3, '0')) FROM g`,
		`CREATE TABLE nokey (a int, b int)`,
		`INSERT INTO nokey VALUES (1, 1), (1, 1)`,
		// LONG is a word of the engine's own and must be quoted.
		"CREATE TABLE kinds (id int PRIMARY KEY, big bigint, exact decimal(38,9), `long` longtext,"+
			" bytes varbinary(16), day date, stamp datetime)",
		fmt.Sprintf(`INSERT INTO kinds VALUES (1, %s, %s, REPEAT('x', %d), X'00FF10', '2024-02-29', '2024-02-29 13:14:15')`,
			conformance.Big, conformance.Exact, conformance.LongLength),
		`CREATE TABLE `+quote(conformance.OddTable)+` (`+quote(conformance.OddColumn)+` int PRIMARY KEY)`,
		`INSERT INTO `+quote(conformance.OddTable)+` VALUES (7)`,
	)
	return scope
}

// typedFixture is the harness's Typed table. VECTOR came with MariaDB 11.7
// ("Vector Overview"): its column and value are in executed comments that a
// server older than 11.7.0 skips ("Comment Syntax": /*M!###### runs on
// MariaDB of that version or newer); TestTheTypedFixtureHoldsAVectorFrom117
// shows which servers make it.
var typedFixture = []string{"DROP TABLE IF EXISTS typed",
	`CREATE TABLE typed (id int PRIMARY KEY, e ENUM('calm', 'bright'), s SET('a', 'b'), j JSON, b BIT(4),
		y YEAR, u UUID, i6 INET6, i4 INET4, p POINT, g GEOMETRY, d DATE, bl BLOB /*M!110700 , v VECTOR(2) */)`,
	`INSERT INTO typed VALUES (1, 'calm', 'a,b', '{"a": 1}', b'1010', 2024, '00000000-0000-0000-0000-000000000001',
		'::1', '1.2.3.4', ST_GeomFromText('POINT(1 2)'), ST_GeomFromText('POINT(1 2)'), '2024-02-29', 'x'
		/*M!110700 , VEC_FromText('[1,2]') */)`}

// TestTheTypedFixtureHoldsAVectorFrom117 proves the executed comments of
// typedFixture: the table has its VECTOR column, holding the value, on
// MariaDB 11.7 or newer, and is made without it before.
func TestTheTypedFixtureHoldsAVectorFrom117(t *testing.T) {
	const db = "cdmtest_typed_vector"
	s := throwaway(t, db)
	execIn(t, s, engine.Path{db}, typedFixture...)
	rel, err := s.Describe(context.Background(), engine.Ref{Path: engine.Path{db}, Kind: engine.KindTable, Name: "typed"})
	if err != nil {
		t.Fatal(err)
	}
	has := false
	for _, c := range rel.Columns {
		has = has || c.Name == "v"
	}
	want := serverAtLeast(t, s, 11, 7)
	if has != want {
		t.Fatalf("on %s the typed table has a VECTOR column: %v, want %v", s.Server().Version, has, want)
	}
	if want {
		c := openIn(t, s, db)
		if got := result(t, c, "SELECT VEC_ToText(v) FROM typed"); len(got) != 1 || len(got[0]) != 1 || got[0][0] != "[1,2]" {
			t.Errorf("the VECTOR value: %v", got)
		}
	}
	t.Logf("%s: %d columns, a VECTOR column: %v", s.Server().Version, len(rel.Columns), has)
}

func harness(env map[string]string, login engine.Target) conformance.Harness {
	unreachable := network(env, env["USER"], tlsOff)
	unreachable.Values[fieldPort] = "1"
	return conformance.Harness{
		Driver:          New(),
		Login:           conformance.Login{Target: login, Secrets: password(env["PASSWORD"])},
		Plain:           conformance.Login{Target: network(env, env["PLAIN_USER"], tlsEncrypt), Secrets: password(env["PLAIN_PASSWORD"])},
		Unreachable:     unreachable,
		NoPasswordCheck: noPasswordLogins(env, login),
		Prepare:         prepare,
		// A killed SLEEP() fails with ER_QUERY_INTERRUPTED on MariaDB 11.8,
		// and so does one ended by max_statement_time (checked in the lab).
		Sleep: func(seconds int) string { return fmt.Sprintf("SELECT SLEEP(%d)", seconds) },
		Rows:  func(n int) string { return fmt.Sprintf("SELECT seq FROM seq_1_to_%d", n) },
		// The engine takes a table comment of at most 2048 characters and a
		// column comment of at most 1024 ("CREATE TABLE", MariaDB). The
		// default is kept to 4096 characters: with a letter of three bytes a
		// longer one makes the table's definition too large for the server.
		LongTexts: func(n int, letter string) []string {
			return []string{"DROP TABLE IF EXISTS long_texts", fmt.Sprintf(
				"CREATE TABLE long_texts (c TEXT DEFAULT '%s' COMMENT '%s') COMMENT '%s'",
				strings.Repeat(letter, min(n, 4096)), strings.Repeat(letter, min(n, 1024)), strings.Repeat(letter, min(n, 2048)))}
		},
		Crowd: crowd,
		Choices: func(labels []string) []string {
			return []string{"DROP TABLE IF EXISTS choices", "CREATE TABLE choices (c ENUM(" + literals(labels) + "))"}
		},
		// Every type takes every comparison and sorts (filterPart); the
		// table holds the types where that is least obvious.
		Typed: typedFixture,
		// "<connection>-<query id>" (activityID).
		Forge: func(running, other string) string {
			_, query, _ := strings.Cut(running, "-")
			conn, _, _ := strings.Cut(other, "-")
			return conn + "-" + query
		},
		Moves:     moves,
		Structure: structureFixture,
		Changes:   changeFixture,
		Tables: func(*testing.T) conformance.TablesFixture {
			return conformance.TablesFixture{
				// A read in an open transaction holds the table's shared
				// metadata lock until the transaction ends, which keeps
				// ALTER TABLE waiting ("Metadata Locking").
				Hold:       func(table string) []string { return []string{"START TRANSACTION", "SELECT * FROM " + quote(table)} },
				Expression: "concat('x', 'y')",
			}
		},
		SectionPage: lowerPage,
		// LOCK TABLES ... WRITE takes the lock that keeps every other session
		// from the table's rows ("LOCK TABLES": "Only the session that holds
		// the lock can access the table"). Whether the catalogue's reads wait
		// for it is what the suite finds out; none must.
		Lock: func(table string) []string { return []string{"LOCK TABLES " + quote(table) + " WRITE"} },
		// A read and a count wait for the table's metadata lock as their
		// SELECT does, within the lock limit (limited).
		LockedCalls: []string{"read", "count"},
		Canary:      canaryOf(env),
		Cautions:    cautionsOf(env),
		// The budget's accounts sign in over TCP with their password, the
		// way the panel's customers' do.
		Budget: budgetFixture(env, tlsEncrypt),
		// A function of the fixture's database, which a SELECT calls,
		// inserts a row into an InnoDB table (readOnlyRun).
		ReadThatWrites: func(engine.Path) conformance.ReadThatWrites {
			return conformance.ReadThatWrites{
				Setup: []string{"DROP FUNCTION IF EXISTS rw_write", "DROP TABLE IF EXISTS rw_rows", "CREATE TABLE rw_rows (n int) ENGINE = InnoDB",
					"DELIMITER //\nCREATE FUNCTION rw_write() RETURNS int MODIFIES SQL DATA BEGIN INSERT INTO rw_rows VALUES (1); RETURN 1; END//\nDELIMITER ;"},
				Text:    "SELECT rw_write()",
				Count:   "SELECT COUNT(*) FROM rw_rows",
				Cleanup: []string{"DROP FUNCTION IF EXISTS rw_write", "DROP TABLE IF EXISTS rw_rows"},
			}
		},
		Definitions: definitionsFixture,
	}
}

// literals writes texts as a list of string literals, quotes doubled; the
// fixture's texts hold no backslash.
func literals(texts []string) string {
	var out []string
	for _, t := range texts {
		out = append(out, "'"+strings.ReplaceAll(t, "'", "''")+"'")
	}
	return strings.Join(out, ", ")
}

// crowdDatabase holds the crowded container of the conformance suite's paging
// check.
const crowdDatabase = "cdmtest_crowd"

// crowd makes the paging check's container: a database of its own, the tables
// and views made by compound statements of a thousand each ("BEGIN END":
// BEGIN NOT ATOMIC runs its statements one after the other). The tables are
// of the MEMORY storage engine, whose tables are made without files of data
// ("MEMORY Storage Engine"), so that thousands are made in seconds.
func crowd(t *testing.T, s engine.Session, tables, views []string) engine.Path {
	t.Helper()
	// The server writes a file for each table's and view's definition, and
	// removes it again when it drops one: with thousands, a DROP DATABASE took
	// more than the suite's 30 s time limit on the lab. These statements have a
	// longer one, and the cleanup drops the objects side by side first.
	long := conformance.Limits
	long.Timeout = 5 * time.Minute
	for _, text := range []string{"DROP DATABASE IF EXISTS " + crowdDatabase, "CREATE DATABASE " + crowdDatabase + " CHARACTER SET utf8mb4"} {
		if err := runOne(s, nil, text, long); err != nil {
			t.Fatalf("%s: %v", text, err)
		}
	}
	block := func(names []string, make func(string) string) []string {
		var out []string
		for len(names) > 0 {
			n := min(len(names), 1000)
			var b strings.Builder
			b.WriteString("BEGIN NOT ATOMIC ")
			for _, name := range names[:n] {
				b.WriteString(make(quote(name)) + "; ")
			}
			b.WriteString("END")
			out = append(out, b.String())
			names = names[n:]
		}
		return out
	}
	scope := engine.Path{crowdDatabase}
	blocks := append(block(tables, func(q string) string { return "CREATE TABLE " + q + " (id int) ENGINE=MEMORY" }),
		block(views, func(q string) string { return "CREATE VIEW " + q + " AS SELECT 1 AS id" })...)
	// Each block runs on a console of its own, side by side: one after the
	// other they took about 20 s on the lab, a table's definition being
	// written as a file of its own.
	sideBySide := func(what string, blocks []string) {
		errs := make([]error, len(blocks))
		var wg sync.WaitGroup
		for i, text := range blocks {
			wg.Go(func() { errs[i] = runOne(s, scope, text, long) })
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Errorf("%s: %v", what, err)
			}
		}
	}
	t.Cleanup(func() {
		start := time.Now()
		sideBySide("dropping the crowd", append(block(tables, func(q string) string { return "DROP TABLE " + q }),
			block(views, func(q string) string { return "DROP VIEW " + q })...))
		if err := runOne(s, nil, "DROP DATABASE IF EXISTS "+crowdDatabase, long); err != nil {
			t.Errorf("dropping the crowd's database: %v", err)
		}
		t.Logf("the crowd dropped in %v", time.Since(start).Round(time.Millisecond))
	})
	sideBySide("making the crowd", blocks)
	if t.Failed() {
		t.FailNow()
	}
	return scope
}

// runOne runs one statement on a console of its own and reads all it gives.
// It does not call t, so it may run on any goroutine.
func runOne(s engine.Session, scope engine.Path, text string, limits engine.Limits) error {
	ctx := context.Background()
	c, err := s.Console(ctx, scope)
	if err != nil {
		return err
	}
	defer c.Close()
	st, err := c.Split(text)
	if err != nil {
		return err
	}
	for _, one := range st {
		out, err := c.Run(ctx, one, limits)
		if err != nil {
			return err
		}
		for {
			_, err := out.Next(ctx)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				_ = out.Close()
				return err
			}
		}
		if err := out.Close(); err != nil {
			return err
		}
	}
	return nil
}

// moves are the ways the lab user can change a console's place. USE is
// refused in a stored routine (ER_SP_BADSTATEMENT; TestARoutineCannotMoveThePlace),
// and a routine runs with its own database as the default and gives the
// caller's back when it ends ("Stored Routines", MySQL: "an implicit USE
// db_name is performed (and undone when the routine terminates)"), so a call
// moves nothing. Roles are tried on a private server (TestAPlaceNamesTheRole): the
// lab user may set none.
func moves(scope engine.Path, start engine.Place) []conformance.Move {
	schema := engine.Place{Path: engine.Path{"information_schema"}, User: start.User}
	return []conformance.Move{
		{Name: "USE", Statements: []string{"USE information_schema"}, Want: schema},
		{Name: "USE inside a transaction", Statements: []string{"BEGIN", "USE information_schema"}, Want: schema},
		// USE is no part of a transaction.
		{Name: "a ROLLBACK leaves USE", Statements: []string{"BEGIN", "USE information_schema", "ROLLBACK"}, Want: schema},
		{Name: "a dropped default database leaves none", Statements: []string{
			"CREATE DATABASE IF NOT EXISTS cdmtest_conformance_gone", "USE cdmtest_conformance_gone",
			"DROP DATABASE cdmtest_conformance_gone"}, Want: engine.Place{User: start.User}},
		{Name: "a procedure gives the place back", Statements: []string{
			"CREATE OR REPLACE PROCEDURE place_here() SELECT DATABASE()", "USE information_schema",
			"CALL " + quote(scope[0]) + ".place_here()"}, Want: schema},
		{Name: "SET ROLE NONE", Statements: []string{"SET ROLE NONE"}, Want: start},
	}
}

func TestConformance(t *testing.T) {
	env := lab(t)
	conformance.Run(t, harness(env, network(env, env["USER"], tlsEncrypt)))
}

func TestConformanceThroughTheSocket(t *testing.T) {
	env := lab(t)
	conformance.Run(t, harness(env, socket(env, env["USER"])))
}

// result runs one statement in a console and returns the first column of every
// row of every result, one slice per result.
func result(t *testing.T, c engine.Console, text string) [][]string {
	t.Helper()
	ctx := context.Background()
	st, err := c.Split(text)
	if err != nil || len(st) != 1 {
		t.Fatalf("%q splits into %+v %v", text, st, err)
	}
	out, err := c.Run(ctx, st[0], conformance.Limits)
	if err != nil {
		t.Fatalf("%q: %v", text, err)
	}
	defer out.Close()
	var all [][]string
	for {
		res, err := out.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		if res.Rows == nil {
			continue
		}
		var cells []string
		for res.Rows.Next(ctx) {
			cells = append(cells, res.Rows.Row()[len(res.Rows.Row())-1].Text)
		}
		if err := res.Rows.Err(); err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		_ = res.Rows.Close()
		all = append(all, cells)
	}
	return all
}

func TestProtectionOfTheConnection(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	cipher := func(s engine.Session) string {
		t.Helper()
		c, err := s.Console(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		// Ssl_cipher is empty on a connection without TLS ("Server Status
		// Variables").
		return result(t, c, "SHOW SESSION STATUS LIKE 'Ssl_cipher'")[0][0]
	}

	// The lab server's certificate is signed by nobody: checking it must
	// refuse the connection, and say that this is why.
	if s, err := New().Open(ctx, network(env, env["USER"], tlsVerify), password(env["PASSWORD"])); err == nil {
		_ = s.Close()
		t.Fatal("a certificate nobody signed passed the check")
	} else if engine.CodeOf(err) != engine.CodeTLS {
		t.Errorf("code %q, want %q: %v", engine.CodeOf(err), engine.CodeTLS, err)
	}

	for choice, encrypted := range map[string]bool{tlsEncrypt: true, tlsOff: false} {
		s, err := New().Open(ctx, network(env, env["USER"], choice), password(env["PASSWORD"]))
		if err != nil {
			t.Fatalf("%s: %v", choice, err)
		}
		if got := cipher(s); (got != "") != encrypted {
			t.Errorf("with the choice %q the server names the cipher %q", choice, got)
		}
		_ = s.Close()
	}
}

// TestLikeMatchesItself proves that a "contains" filter matches %, _, the
// backslash and the escape character literally, with and without the
// NO_BACKSLASH_ESCAPES mode. The condition is the driver's own; the console
// prepares it with the pattern as its parameter, as Read does. Statement and
// pattern reach the server as hexadecimal literals, which read the same under
// every mode.
func TestLikeMatchesItself(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	s, err := New().Open(ctx, socket(env, env["USER"]), password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const db = "cdmtest_like"
	values := []string{`a%b`, `axb`, `a_b`, `a\b`, `a\\b`, `a!b`, `a!%b`, `ab`, `a\%b`}
	var rows []string
	for _, v := range values {
		rows = append(rows, "(CONVERT(X'"+hex.EncodeToString([]byte(v))+"' USING utf8mb4))")
	}
	execIn(t, s, nil, "DROP DATABASE IF EXISTS "+db, "CREATE DATABASE "+db)
	defer execIn(t, s, nil, "DROP DATABASE "+db)
	execIn(t, s, engine.Path{db}, "CREATE TABLE t (v varchar(20), n int)", "INSERT INTO t (v) VALUES "+strings.Join(rows, ", "))

	text := engine.Column{Name: "v", Class: engine.ClassText}
	other := engine.Column{Name: "v", Class: engine.ClassOther} // read through CAST(... AS CHAR)
	for _, sqlMode := range []string{"", "NO_BACKSLASH_ESCAPES"} {
		c, err := s.Console(ctx, engine.Path{db})
		if err != nil {
			t.Fatal(err)
		}
		if sqlMode != "" {
			result(t, c, "SET SESSION sql_mode = CONCAT(@@sql_mode, ',"+sqlMode+"')")
		}
		got := result(t, c, "SELECT @@sql_mode")[0][0]
		if strings.Contains(got, "NO_BACKSLASH_ESCAPES") != (sqlMode != "") {
			t.Fatalf("the mode is %q", got)
		}
		for _, col := range []engine.Column{text, other} {
			rel := relation{Relation: engine.Relation{Columns: []engine.Column{col}}, dataTypes: map[string]string{"v": "varchar"}}
			rel.Columns[0].Filters = filtersOf(rel, "v")
			for _, probe := range []string{`%`, `_`, `\`, `!`, `\\`, `!%`, `\%`, `x`} {
				var args []any
				cond, err := where(rel, []engine.Condition{{Column: "v", Op: engine.OpContains, Value: probe}}, &args)
				if err != nil {
					t.Fatal(err)
				}
				query := "SELECT v FROM t" + cond + " ORDER BY v"
				result(t, c, "SET @q = CONVERT(X'"+hex.EncodeToString([]byte(query))+"' USING utf8mb4)")
				result(t, c, "SET @p = CONVERT(X'"+hex.EncodeToString([]byte(args[0].(string)))+"' USING utf8mb4)")
				result(t, c, "PREPARE s FROM @q")
				matched := result(t, c, "EXECUTE s USING @p")[0]
				result(t, c, "DEALLOCATE PREPARE s")
				var want []string
				for _, v := range values {
					if strings.Contains(v, probe) {
						want = append(want, v)
					}
				}
				sort.Strings(matched)
				sort.Strings(want)
				if strings.Join(matched, " ") != strings.Join(want, " ") {
					t.Errorf("mode %q, class %v, contains %q: matched %q, want %q", sqlMode, col.Class, probe, matched, want)
				}
			}
		}
		_ = c.Close()
	}
}

// TestTwoStatementsInOneTextAreRefused proves what the classes rest on: the
// server runs no part of a text that holds two statements.
func TestTwoStatementsInOneTextAreRefused(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	s, err := New().Open(ctx, socket(env, env["USER"]), password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const db = "cdmtest_two"
	execIn(t, s, nil, "DROP DATABASE IF EXISTS "+db, "CREATE DATABASE "+db)
	defer execIn(t, s, nil, "DROP DATABASE "+db)
	scope := engine.Path{db}
	execIn(t, s, scope, "CREATE TABLE keep (n int)", "INSERT INTO keep VALUES (1)")

	c, err := s.Console(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, err = c.Run(ctx, engine.Statement{Text: "SELECT 1; DROP TABLE keep", Effect: engine.EffectRead}, conformance.Limits)
	if engine.CodeOf(err) != engine.CodeStatement {
		t.Errorf("two statements in one text: %v, want code %q", err, engine.CodeStatement)
	}
	if got := result(t, c, "SELECT COUNT(*) FROM keep"); got[0][0] != "1" {
		t.Errorf("the table holds %v", got)
	}
}

func TestARoutineReturnsSeveralResults(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	s, err := New().Open(ctx, socket(env, env["USER"]), password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const db = "cdmtest_routine"
	execIn(t, s, nil, "DROP DATABASE IF EXISTS "+db, "CREATE DATABASE "+db)
	defer execIn(t, s, nil, "DROP DATABASE "+db)
	c, err := s.Console(ctx, engine.Path{db})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	script := "DELIMITER //\nCREATE PROCEDURE two() BEGIN SELECT 1 AS a; SELECT 'x;y' AS b; END //\nDELIMITER ;\n" +
		"CREATE PROCEDURE three() BEGIN IF 1 THEN SELECT 3; END IF; END;\nCALL two();"
	st, _ := c.Split(script)
	if len(st) != 3 || st[0].Effect != engine.EffectStructure || st[1].Effect != engine.EffectStructure || st[2].Effect != engine.EffectUnknown {
		t.Fatalf("the script splits into %+v", st)
	}
	for _, text := range []string{st[0].Text, st[1].Text} {
		result(t, c, text)
	}
	if got := result(t, c, "CALL two()"); len(got) != 2 || got[0][0] != "1" || got[1][0] != "x;y" {
		t.Errorf("CALL two() gave %q", got)
	}
	if got := result(t, c, "CALL three()"); len(got) != 1 || got[0][0] != "3" {
		t.Errorf("CALL three() gave %q", got)
	}
	if got := result(t, c, "SELECT 'still usable'"); got[0][0] != "still usable" {
		t.Errorf("after the calls: %q", got)
	}
}

// TestATransactionOpenedByAutocommitOffIsSeen: with autocommit off the
// person's transaction opens at their first statement that is not a read run
// in the console's read-only transaction, and the console says so.
func TestATransactionOpenedByAutocommitOffIsSeen(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	s, err := New().Open(ctx, socket(env, env["USER"]), password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const db = "cdmtest_autocommit"
	execIn(t, s, nil, "DROP DATABASE IF EXISTS "+db, "CREATE DATABASE "+db)
	defer execIn(t, s, nil, "DROP DATABASE "+db)
	execIn(t, s, engine.Path{db}, "CREATE TABLE t (n int)")
	c, err := s.Console(ctx, engine.Path{db})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	result(t, c, "SET autocommit = 0")
	if c.InTransaction() {
		t.Error("SET autocommit = 0 alone opened a transaction")
	}
	// A read runs in the console's own read-only transaction, which ends
	// with it (readOnlyRun): it opens none of the person's.
	result(t, c, "SELECT COUNT(*) FROM t")
	if c.InTransaction() {
		t.Error("reading a table with autocommit off left a transaction open")
	}
	result(t, c, "INSERT INTO t VALUES (1)")
	if !c.InTransaction() {
		t.Error("a write with autocommit off shows no open transaction")
	}
	result(t, c, "COMMIT")
	if c.InTransaction() {
		t.Error("COMMIT left a transaction open")
	}
}

func TestSplitFollowsTheEnginesOwnRules(t *testing.T) {
	plain := mode{backslashes: true}
	noBackslash := mode{}
	ansi := mode{backslashes: true, ansiQuotes: true}
	cases := []struct {
		name   string
		script string
		mode   mode
		want   []string
	}{
		{"a backslash escapes a quote", `SELECT 'a\'; b'; SELECT 2`, plain, []string{`SELECT 'a\'; b'`, "SELECT 2"}},
		{"unless NO_BACKSLASH_ESCAPES", `SELECT 'a\'; SELECT 2`, noBackslash, []string{`SELECT 'a\'`, "SELECT 2"}},
		{"also inside double quotes", `SELECT "a\"; b"; SELECT 2`, plain, []string{`SELECT "a\"; b"`, "SELECT 2"}},
		{"a doubled quote", "SELECT 'it''s; fine'; SELECT 2", plain, []string{"SELECT 'it''s; fine'", "SELECT 2"}},
		{"backticks quote names", "SELECT 1 AS `a;b``c`; SELECT 2", plain, []string{"SELECT 1 AS `a;b``c`", "SELECT 2"}},
		{"a double quote is a name under ANSI_QUOTES", `SELECT 1 AS "a\"; SELECT 2`, ansi, []string{`SELECT 1 AS "a\"`, "SELECT 2"}},
		{"a hash comment", "SELECT 1 # one; two\n; SELECT 2", plain, []string{"SELECT 1", "SELECT 2"}},
		{"dashes need white space", "SELECT 2--1; SELECT 2", plain, []string{"SELECT 2--1", "SELECT 2"}},
		{"dashes and a tab", "SELECT 2 --\t; x\n; SELECT 3", plain, []string{"SELECT 2", "SELECT 3"}},
		{"block comments do not nest", "SELECT 1 /* a /* b */ ; SELECT 2", plain, []string{"SELECT 1", "SELECT 2"}},
		{"a semicolon inside an executed comment ends nothing", "SELECT 1 /*!50700 ; */ SELECT 2; SELECT 3", plain,
			[]string{"SELECT 1 /*!50700 ; */ SELECT 2", "SELECT 3"}},
		{"an executed comment holds a statement", "/*! DROP TABLE x */; SELECT 2", plain, []string{"/*! DROP TABLE x */", "SELECT 2"}},
		{"a plain comment inside an executed one", "SELECT 1 /*! + 1 /* c */ + 1 */; SELECT 2", plain,
			[]string{"SELECT 1 /*! + 1 /* c */ + 1 */", "SELECT 2"}},
		{"MariaDB's executed comments", "/*M!100100 SELECT 1 */; SELECT 2", plain, []string{"/*M!100100 SELECT 1 */", "SELECT 2"}},
		{"no dollar quotes", "SELECT $a$; SELECT 2", plain, []string{"SELECT $a$", "SELECT 2"}},
		{"a routine body", "CREATE PROCEDURE p() BEGIN SELECT 1; IF a THEN SELECT 2; END IF; END; SELECT 3", plain,
			[]string{"CREATE PROCEDURE p() BEGIN SELECT 1; IF a THEN SELECT 2; END IF; END", "SELECT 3"}},
		{"loops and the IF function", "CREATE PROCEDURE p() BEGIN l: LOOP SET @x = IF(@x, 1, 2); LEAVE l; END LOOP l; " +
			"WHILE 0 DO SELECT 1; END WHILE; REPEAT SELECT REPEAT('a', 2); UNTIL 1 END REPEAT; " +
			"CASE WHEN 1 THEN SELECT 1; END CASE; FOR i IN 1..2 DO SELECT i; END FOR; END; SELECT 3", plain,
			[]string{"CREATE PROCEDURE p() BEGIN l: LOOP SET @x = IF(@x, 1, 2); LEAVE l; END LOOP l; " +
				"WHILE 0 DO SELECT 1; END WHILE; REPEAT SELECT REPEAT('a', 2); UNTIL 1 END REPEAT; " +
				"CASE WHEN 1 THEN SELECT 1; END CASE; FOR i IN 1..2 DO SELECT i; END FOR; END", "SELECT 3"}},
		{"a trigger body", "CREATE TRIGGER t BEFORE INSERT ON x FOR EACH ROW BEGIN SET NEW.a = 1; END; SELECT 2", plain,
			[]string{"CREATE TRIGGER t BEFORE INSERT ON x FOR EACH ROW BEGIN SET NEW.a = 1; END", "SELECT 2"}},
		{"BEGIN alone is a transaction", "BEGIN; SELECT 1", plain, []string{"BEGIN", "SELECT 1"}},
		{"BEGIN NOT ATOMIC is a block", "BEGIN NOT ATOMIC SELECT 1; END; SELECT 2", plain,
			[]string{"BEGIN NOT ATOMIC SELECT 1; END", "SELECT 2"}},
		{"IF outside a routine", "IF 1 THEN SELECT 1; END IF; SELECT 2", plain, []string{"IF 1 THEN SELECT 1; END IF", "SELECT 2"}},
		{"IF EXISTS opens nothing", "DROP TABLE IF EXISTS a; SELECT 2", plain, []string{"DROP TABLE IF EXISTS a", "SELECT 2"}},
		{"FOR UPDATE opens nothing", "SELECT 1 FROM t WHERE (a) FOR UPDATE; SELECT 2", plain,
			[]string{"SELECT 1 FROM t WHERE (a) FOR UPDATE", "SELECT 2"}},
		{"the client's DELIMITER", "DELIMITER //\nSELECT 1; SELECT 2 //\ndelimiter ;\nSELECT 3; SELECT 4", plain,
			[]string{"SELECT 1; SELECT 2", "SELECT 3", "SELECT 4"}},
		{"an unfinished string swallows the rest", "SELECT 'abc; SELECT 2", plain, []string{"SELECT 'abc; SELECT 2"}},
	}
	for _, c := range cases {
		var got []string
		for _, st := range split(c.script, c.mode) {
			got = append(got, st.Text)
			if c.script[st.Offset:st.Offset+len(st.Text)] != st.Text {
				t.Errorf("%s: the offset of %q is wrong", c.name, st.Text)
			}
		}
		if strings.Join(got, "\x00") != strings.Join(c.want, "\x00") {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func TestWhatAStatementDoes(t *testing.T) {
	cases := map[string]engine.Effect{
		"SELECT * FROM t":                                        engine.EffectRead,
		"SELECT * FROM t FOR UPDATE":                             engine.EffectRead,
		"SELECT a INTO @x FROM t":                                engine.EffectSession,
		"SELECT * FROM t INTO OUTFILE '/tmp/x'":                  engine.EffectUnknown,
		"SELECT (SELECT 1 INTO @x)":                              engine.EffectSession,
		"WITH x AS (SELECT 1) SELECT * FROM x":                   engine.EffectRead,
		"WITH x AS (SELECT 1) DELETE FROM t":                     engine.EffectUnknown,
		"SHOW TABLES":                                            engine.EffectRead,
		"EXPLAIN SELECT 1":                                       engine.EffectRead,
		"EXPLAIN ANALYZE SELECT 1":                               engine.EffectUnknown,
		"ANALYZE TABLE t":                                        engine.EffectStructure,
		"ANALYZE DELETE FROM t":                                  engine.EffectUnknown,
		"INSERT INTO t VALUES (1) ON DUPLICATE KEY UPDATE a = 1": engine.EffectWrite,
		"REPLACE INTO t VALUES (1)":                              engine.EffectWrite,
		"UPDATE t SET a = (SELECT b FROM u WHERE u.id = 1)":      engine.EffectDestructive,
		"UPDATE t SET a = 1 WHERE id IN (SELECT id FROM u)":      engine.EffectWrite,
		"DELETE t FROM t JOIN u ON t.id = u.id":                  engine.EffectDestructive,
		"DELETE FROM t LIMIT 1":                                  engine.EffectDestructive,
		"DELETE FROM t WHERE `where` = 1":                        engine.EffectWrite,
		"DELETE FROM `where`":                                    engine.EffectDestructive,
		"DELETE FROM t # WHERE a = 1":                            engine.EffectDestructive,
		`DELETE FROM t WHERE a = 'x\' WHERE'`:                    engine.EffectWrite,
		"/*! DROP TABLE t */":                                    engine.EffectDestructive,
		"SELECT 1 /*! , (DELETE FROM t) */":                      engine.EffectUnknown,
		"/*!40101 SET NAMES utf8mb4 */":                          engine.EffectUnknown, // versioned: see sql.go
		"/*M!100100 TRUNCATE t */":                               engine.EffectUnknown,
		"TRUNCATE t":                                             engine.EffectDestructive,
		"DROP DATABASE d":                                        engine.EffectDestructive,
		"ALTER TABLE t ADD COLUMN c int":                         engine.EffectStructure,
		"ALTER TABLE t MODIFY c tinyint":                         engine.EffectDestructive,
		"ALTER TABLE t ENGINE = BLACKHOLE":                       engine.EffectDestructive,
		"ALTER TABLE t DROP INDEX k":                             engine.EffectDestructive,
		"CREATE TABLE t (a int)":                                 engine.EffectStructure,
		"CREATE OR REPLACE TABLE t (a int)":                      engine.EffectDestructive,
		"CREATE OR REPLACE DATABASE d":                           engine.EffectDestructive,
		"CREATE OR REPLACE VIEW v AS SELECT 1":                   engine.EffectUnknown,
		"CREATE PROCEDURE p() BEGIN DELETE FROM t; END":          engine.EffectStructure,
		"CREATE TABLE begin (a int); DROP TABLE x":               engine.EffectUnknown,
		"BEGIN NOT ATOMIC DELETE FROM t; END":                    engine.EffectUnknown,
		"IF 1 THEN DELETE FROM t; END IF":                        engine.EffectUnknown,
		"BEGIN":                                                  engine.EffectTransaction,
		"BEGIN WORK":                                             engine.EffectTransaction,
		"START TRANSACTION READ ONLY":                            engine.EffectTransaction,
		"START SLAVE":                                            engine.EffectUnknown,
		"ROLLBACK TO SAVEPOINT a":                                engine.EffectTransaction,
		"XA START 'x'":                                           engine.EffectTransaction,
		"SET autocommit = 0":                                     engine.EffectSession,
		"SET @@SESSION.sql_mode = ''":                            engine.EffectSession,
		"SET GLOBAL max_connections = 1":                         engine.EffectUnknown,
		"SET @@global.max_connections = 1":                       engine.EffectUnknown,
		"SET PASSWORD = PASSWORD('x')":                           engine.EffectUnknown,
		"SET DEFAULT ROLE r":                                     engine.EffectUnknown,
		"SET STATEMENT max_statement_time = 1 FOR SELECT 1":      engine.EffectRead,
		"SET STATEMENT max_statement_time = 1 FOR DELETE FROM t": engine.EffectUnknown,
		"USE d":                             engine.EffectSession,
		"CALL p()":                          engine.EffectUnknown,
		"EXECUTE s":                         engine.EffectUnknown,
		"LOAD DATA INFILE 'x' INTO TABLE t": engine.EffectUnknown,
		"LOCK TABLES t WRITE":               engine.EffectUnknown,
		"KILL 5":                            engine.EffectUnknown,
		"REPAIR TABLE t":                    engine.EffectUnknown,
		"(SELECT 1)":                        engine.EffectUnknown,
		"DELIMITER":                         engine.EffectUnknown,
	}
	for text, want := range cases {
		st := split(text, mode{backslashes: true})
		if text == "DELIMITER" {
			// The client's command alone is no statement at all.
			if len(st) != 0 {
				t.Errorf("DELIMITER alone gives %+v", st)
			}
			continue
		}
		if len(st) != 1 || st[0].Effect != want {
			t.Errorf("%q: %+v, want effect %d", text, st, want)
		}
	}
	for _, text := range []string{"SELECT 1", "SET x = 1"} {
		if st := split(text, modeOf("ORACLE")); len(st) != 1 || st[0].Effect != engine.EffectUnknown {
			t.Errorf("%q under the ORACLE mode: %+v", text, st)
		}
	}
}

func TestChoicesAreReadFromTheType(t *testing.T) {
	got := choices("enum('a','b''c','d,e','')")
	if strings.Join(got, "|") != "a|b'c|d,e|" || len(got) != 4 {
		t.Errorf("choices: %q", got)
	}
}

func TestNothingIsTakenFromTheEnvironment(t *testing.T) {
	// The variables and the option file the engine's own client reads.
	home := t.TempDir()
	cnf := "[client]\nuser=somebody\npassword=from-the-file\nhost=elsewhere.invalid\nport=4406\nsocket=/elsewhere.sock\n"
	if err := os.WriteFile(filepath.Join(home, ".my.cnf"), []byte(cnf), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("MYSQL_PWD", "from-the-environment")
	t.Setenv("MYSQL_HOST", "elsewhere.invalid")
	t.Setenv("MYSQL_TCP_PORT", "4406")
	t.Setenv("MYSQL_UNIX_PORT", "/elsewhere.sock")
	t.Setenv("USER", "somebody")
	t.Setenv("MARIADB_HOME", home)

	st, err := readTarget(engine.Target{Driver: ID, Values: map[string]string{
		fieldVia: viaNetwork, fieldHost: "db.example", fieldPort: "3307", fieldTLS: tlsOff, fieldUser: "me",
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg := st.config()
	if cfg.User != "me" || cfg.Passwd != "" || cfg.Net != "tcp" || cfg.Addr != "db.example:3307" || cfg.DBName != "" ||
		cfg.TLS != nil || cfg.TLSConfig != "" || len(cfg.Params) != 0 || cfg.Collation != "" {
		t.Errorf("the configuration took something from elsewhere: user %q password set %v net %q addr %q db %q tls %v %q params %v collation %q",
			cfg.User, cfg.Passwd != "", cfg.Net, cfg.Addr, cfg.DBName, cfg.TLS != nil, cfg.TLSConfig, cfg.Params, cfg.Collation)
	}
	if cfg.AllowCleartextPasswords || cfg.AllowOldPasswords || cfg.AllowAllFiles || cfg.InterpolateParams ||
		cfg.MultiStatements || cfg.AllowFallbackToPlaintext || cfg.ParseTime || cfg.ServerPubKey != "" || cfg.DialFunc == nil {
		t.Errorf("an unsafe choice: %+v", cfg)
	}

	st, err = readTarget(engine.Target{Driver: ID, Values: map[string]string{
		fieldVia: viaSocket, fieldSocket: "/run/mine.sock", fieldUser: "me",
	}}, password("given"))
	if err != nil {
		t.Fatal(err)
	}
	cfg = st.config()
	if cfg.Net != "unix" || cfg.Addr != "/run/mine.sock" || cfg.Passwd != "given" || cfg.TLS != nil {
		t.Errorf("the socket configuration: net %q addr %q tls %v", cfg.Net, cfg.Addr, cfg.TLS != nil)
	}
}

func TestTheDriverRegisters(t *testing.T) {
	var reg engine.Registry
	if err := reg.Register(New()); err != nil {
		t.Fatal(err)
	}
}

// throwaway makes a database of its own for one test and drops it at the end,
// also when the test fails, and returns the session.
func throwaway(t *testing.T, name string) engine.Session {
	t.Helper()
	env := lab(t)
	s, err := New().Open(context.Background(), socket(env, env["USER"]), password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	execIn(t, s, nil, "DROP DATABASE IF EXISTS "+name, "CREATE DATABASE "+name+" CHARACTER SET utf8mb4")
	t.Cleanup(func() {
		execIn(t, s, nil, "DROP DATABASE IF EXISTS "+name)
		_ = s.Close()
	})
	return s
}

// outcomeOf runs one Statement as given and reads all it produces: the last
// column of every row and the rows changed.
func outcomeOf(c engine.Console, stmt engine.Statement) (cells []string, affected int64, err error) {
	return outcomeWith(c, stmt, conformance.Limits)
}

// outcomeWith is outcomeOf under the given limits.
func outcomeWith(c engine.Console, stmt engine.Statement, limits engine.Limits) (cells []string, affected int64, err error) {
	ctx := context.Background()
	out, err := c.Run(ctx, stmt, limits)
	if err != nil {
		return nil, -1, err
	}
	affected = -1
	for {
		res, err := out.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			_ = out.Close()
			return cells, affected, err
		}
		if res.Affected >= 0 {
			affected = res.Affected
		}
		if res.Rows != nil {
			for res.Rows.Next(ctx) {
				row := res.Rows.Row()
				cells = append(cells, row[len(row)-1].Text)
			}
			err := res.Rows.Err()
			_ = res.Rows.Close()
			if err != nil {
				_ = out.Close()
				return cells, affected, err
			}
		}
	}
	return cells, affected, out.Close()
}

// TestRunReadsTheStatementAgain: the reviewer's C6 and H1 scripts. A setting
// that changes how text is read, changed by a statement of the same script,
// makes Run refuse the statement after it; the table stands. Split afterwards
// reads by the new setting.
func TestRunReadsTheStatementAgain(t *testing.T) {
	const db = "cdmtest_fix_my_again"
	s := throwaway(t, db)
	ctx := context.Background()
	scope := engine.Path{db}
	setup := func() {
		execIn(t, s, scope, "DROP TABLE IF EXISTS t",
			"CREATE TABLE t (id int PRIMARY KEY, a int, c varchar(50), d int)",
			"INSERT INTO t VALUES (1, 1, 'a', 1), (2, 2, 'b', 2), (3, 3, 'c', 3)")
	}
	stands := func(c engine.Console, when string) {
		t.Helper()
		got := result(t, c, "SELECT CONCAT(a, c, d) FROM t ORDER BY id")
		if strings.Join(got[0], ",") != "1a1,2b2,3c3" {
			t.Errorf("%s the table holds %v", when, got)
		}
	}
	cases := []struct{ mode, script string }{
		{"", `SET sql_mode = 'NO_BACKSLASH_ESCAPES'; ALTER TABLE t COMMENT 'C:\', DROP COLUMN d -- '`},
		{"NO_BACKSLASH_ESCAPES", `SET sql_mode = ''; UPDATE t SET c = 'x\' WHERE id = 1 '`},
		{"ANSI_QUOTES", `SET sql_mode = ''; UPDATE t SET c = "x\" WHERE id = 1 -- "`},
		{"", `SET NAMES gbk; ALTER TABLE t COMMENT '€\', DROP COLUMN d -- '`},
		{"", `SET NAMES big5; ALTER TABLE t COMMENT '€\', DROP COLUMN d -- '`},
	}
	for _, cs := range cases {
		setup()
		c, err := s.Console(ctx, scope)
		if err != nil {
			t.Fatal(err)
		}
		if cs.mode != "" {
			result(t, c, "SET SESSION sql_mode = '"+cs.mode+"'")
		}
		st, _ := c.Split(cs.script)
		if len(st) != 2 || st[0].Effect != engine.EffectSession {
			t.Fatalf("%q splits into %+v", cs.script, st)
		}
		if _, _, err := outcomeOf(c, st[0]); err != nil {
			t.Fatal(err)
		}
		_, _, err = outcomeOf(c, st[1])
		if engine.CodeOf(err) != engine.CodeStatement {
			t.Errorf("%q after the setting changed: %v, want code %q", st[1].Text, err, engine.CodeStatement)
		}
		// A later script is read by the new setting.
		again, _ := c.Split(st[1].Text)
		if len(again) != 1 || (again[0].Effect != engine.EffectUnknown && again[0].Effect != engine.EffectDestructive) {
			t.Errorf("%q split again: %+v", st[1].Text, again)
		}
		result(t, c, "SET NAMES utf8mb4")
		stands(c, "after "+cs.script)
		if strings.HasPrefix(cs.script, "SET NAMES gbk") {
			// The engine reads the text otherwise than the lexer: in gbk
			// the last byte of € and the backslash are one character, the
			// string ends there and the column is dropped. Run after the
			// window, the statement drops it.
			result(t, c, "SET NAMES gbk")
			again, _ := c.Split(st[1].Text)
			if _, _, err := outcomeOf(c, again[0]); err != nil {
				t.Errorf("run under gbk: %v", err)
			}
			result(t, c, "SET NAMES utf8mb4")
			if got := result(t, c, "SELECT COUNT(*) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = '"+db+"' AND TABLE_NAME = 't' AND COLUMN_NAME = 'd'"); got[0][0] != "0" {
				t.Errorf("under gbk the column d is still there: the engine read the text as this file does")
			}
		}
		_ = c.Close()
	}
}

// TestCommentsFollowTheServer: for every byte that can follow "--" in UTF-8
// text, and for characters beyond ASCII, the split's reading of a comment is
// the server's. The whole text goes to the server as it is, on the console's
// own connection: Run would refuse a text that ends in a comment.
func TestCommentsFollowTheServer(t *testing.T) {
	const db = "cdmtest_fix_my_dashes"
	s := throwaway(t, db)
	ctx := context.Background()
	opened, err := s.Console(ctx, engine.Path{db})
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	c := opened.(*console)
	// server reports whether the server reads the text as SELECT 7 alone.
	server := func(text string) bool {
		rows, err := c.p.conn.QueryContext(ctx, text)
		if err != nil {
			return false
		}
		defer rows.Close()
		columns, _ := rows.Columns()
		return len(columns) == 1
	}
	var after []string
	for b := 1; b <= 0x7f; b++ {
		after = append(after, string(rune(b)))
	}
	after = append(after, "\u00a0", "\u0085", "\u2028", "\u3000", "\u00d7")
	texts := []string{"SELECT 7 # x\r, 8", "SELECT 7 -- x\r, 8", "SELECT 7 # x\n, 8", "SELECT 7 --"}
	for _, x := range after {
		texts = append(texts, "SELECT 7 --"+x+" , 8")
	}
	for _, text := range texts {
		st, _ := c.Split(text)
		ours := len(st) == 1 && st[0].Text == "SELECT 7"
		if theirs := server(text); ours != theirs {
			t.Errorf("%q: SELECT 7 alone for the split %v, for the server %v", text, ours, theirs)
		}
	}
}

// TestVersionedCommentsAsk: the server skips or runs the content of a versioned
// executed comment by rules of its own; every such statement asks.
func TestVersionedCommentsAsk(t *testing.T) {
	const db = "cdmtest_fix_my_versions"
	s := throwaway(t, db)
	c, err := s.Console(context.Background(), engine.Path{db})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for text, want := range map[string]string{
		"SELECT 1 /*!50699 + 1 */":   "2",
		"SELECT 1 /*!50700 + 1 */":   "1", // MySQL's versions above 5.7 are skipped
		"SELECT 1 /*!80000 + 1 */":   "1",
		"SELECT 1 /*M!100000 + 1 */": "2",
		"SELECT 1 /*M!999999 + 1 */": "1",
		"SELECT 1 /*! + 1 */":        "2",
	} {
		st, _ := c.Split(text)
		if len(st) != 1 {
			t.Fatalf("%q: %+v", text, st)
		}
		if versioned := !strings.HasPrefix(text, "SELECT 1 /*! "); versioned != (st[0].Effect == engine.EffectUnknown) {
			t.Errorf("%q is classed %d", text, st[0].Effect)
		}
		if cells, _, err := outcomeOf(c, st[0]); err != nil || len(cells) != 1 || cells[0] != want {
			t.Errorf("%q gave %v %v, want %s", text, cells, err, want)
		}
	}
}

// TestADelimiterScriptRuns: an ordinary routine script for the command-line
// client, with END$$ and END// right after the word, splits and runs.
func TestADelimiterScriptRuns(t *testing.T) {
	const db = "cdmtest_fix_my_delimiter"
	s := throwaway(t, db)
	c, err := s.Console(context.Background(), engine.Path{db})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	script := "DELIMITER $$\n" +
		"CREATE PROCEDURE one()\nBEGIN\n  SELECT 1;\nEND$$\n" +
		"CREATE FUNCTION two() RETURNS int\nBEGIN\n  DECLARE x int DEFAULT 2;\n  RETURN x;\nEND$$\n" +
		"DELIMITER //\n" +
		"CREATE PROCEDURE three()\nBEGIN\n  IF 1 THEN SELECT 3; END IF;\nEND//\n" +
		"DELIMITER ;\n" +
		"CALL one();\nSELECT two();\nCALL three();\n"
	st, _ := c.Split(script)
	if len(st) != 6 {
		t.Fatalf("the script splits into %d statements: %+v", len(st), st)
	}
	var got []string
	for _, x := range st {
		cells, _, err := outcomeOf(c, x)
		if err != nil {
			t.Fatalf("%q: %v", x.Text, err)
		}
		got = append(got, cells...)
	}
	if strings.Join(got, ",") != "1,2,3" {
		t.Errorf("the routines gave %v", got)
	}
}
