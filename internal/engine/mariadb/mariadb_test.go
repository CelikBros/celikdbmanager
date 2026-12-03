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
	"strings"
	"testing"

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

func harness(env map[string]string, login engine.Target) conformance.Harness {
	unreachable := network(env, env["USER"], tlsOff)
	unreachable.Values[fieldPort] = "1"
	return conformance.Harness{
		Driver:      New(),
		Login:       conformance.Login{Target: login, Secrets: password(env["PASSWORD"])},
		Plain:       conformance.Login{Target: network(env, env["PLAIN_USER"], tlsEncrypt), Secrets: password(env["PLAIN_PASSWORD"])},
		Unreachable: unreachable,
		Prepare:     prepare,
		// A killed SLEEP() fails with ER_QUERY_INTERRUPTED on MariaDB 11.8,
		// and so does one ended by max_statement_time (checked in the lab).
		Sleep: func(seconds int) string { return fmt.Sprintf("SELECT SLEEP(%d)", seconds) },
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
	result(t, c, "SELECT COUNT(*) FROM t")
	if !c.InTransaction() {
		t.Error("reading a table with autocommit off shows no open transaction")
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
		"SELECT (SELECT 1 INTO @x)":                              engine.EffectRead,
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
		"SELECT 1 /*! , (DELETE FROM t) */":                      engine.EffectRead,
		"/*!40101 SET NAMES utf8mb4 */":                          engine.EffectSession,
		"/*M!100100 TRUNCATE t */":                               engine.EffectDestructive,
		"TRUNCATE t":                                             engine.EffectDestructive,
		"DROP DATABASE d":                                        engine.EffectDestructive,
		"ALTER TABLE t ADD COLUMN c int":                         engine.EffectStructure,
		"ALTER TABLE t MODIFY c tinyint":                         engine.EffectDestructive,
		"ALTER TABLE t ENGINE = BLACKHOLE":                       engine.EffectDestructive,
		"ALTER TABLE t DROP INDEX k":                             engine.EffectDestructive,
		"CREATE TABLE t (a int)":                                 engine.EffectStructure,
		"CREATE OR REPLACE TABLE t (a int)":                      engine.EffectDestructive,
		"CREATE OR REPLACE DATABASE d":                           engine.EffectDestructive,
		"CREATE OR REPLACE VIEW v AS SELECT 1":                   engine.EffectStructure,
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
		"SET STATEMENT max_statement_time = 1 FOR DELETE FROM t": engine.EffectDestructive,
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
