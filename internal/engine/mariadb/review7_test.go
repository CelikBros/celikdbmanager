package mariadb

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// The tests in this file prove on the lab's engine what the seventh independent
// review of 4 December 2026 found in the drivers, and what was built after it.
// Those that need a private server start one under /tmp/cdmtest_fix7e_*.

// TestTheGridRunsNothingOfAnotherUsers proves on a private server that the
// seventh review's finding 1 has no counterpart here: MariaDB has no type,
// cast or operator a user can make ("CREATE TYPE" does not exist; CAST takes
// only the server's own types, "CAST"), a stored function named as a built-in
// one is called only when named with its database ("Function Name
// Resolution"; "Stored Functions": a stored function with the name of a
// built-in function must be qualified to be called), and a generated column
// cannot call a stored function ("Generated Columns": stored functions are
// not allowed in its expression). Functions of a user's named as every
// function the grid writes are made in the table's database, with a log
// they write to; after every Read, filter and sort, and Count, the log is
// empty.
func TestTheGridRunsNothingOfAnotherUsers(t *testing.T) {
	sv := privateServerWith(t, "cdmtest_fix7e_")
	ctx := context.Background()
	const db = "cdmtest_fix7e_m"
	execIn(t, sv.session, nil, "CREATE DATABASE "+db+" CHARACTER SET utf8mb4")
	c := openIn(t, sv.session, db)
	conformance.Exec(t, c, "CREATE TABLE log (what TEXT)")
	for _, name := range []string{"LEFT", "OCTET_LENGTH", "CHAR_LENGTH", "CONCAT", "IFNULL", "COALESCE", "LENGTH", "CONVERT", "HEX"} {
		conformance.Exec(t, c, "CREATE FUNCTION "+db+".`"+strings.ToLower(name)+"`(a TEXT) RETURNS TEXT MODIFIES SQL DATA "+
			"BEGIN INSERT INTO "+db+".log VALUES ('"+name+"'); RETURN 'fn'; END")
	}
	conformance.Exec(t, c, "CREATE FUNCTION "+db+".f(a INT) RETURNS INT DETERMINISTIC RETURN a")
	out, err := c.Run(ctx, splitOne(t, c, "CREATE TABLE g (a INT, b INT AS ("+db+".f(a)) VIRTUAL)"), conformance.Limits)
	if err == nil {
		_, err = out.Next(ctx)
		_ = out.Close()
	}
	if err == nil {
		t.Error("a generated column calls a stored function")
	} else {
		t.Logf("a generated column that calls a stored function: %v", err)
	}
	conformance.Exec(t, c, "CREATE TABLE t (id INT PRIMARY KEY, s VARCHAR(20), n INT, d DATE, e ENUM('a','b'), j JSON, b BLOB)",
		"INSERT INTO t VALUES (1, 'x', 1, '2024-01-01', 'a', '{}', 'q'), (2, NULL, NULL, NULL, NULL, NULL, NULL)",
		"DELETE FROM log")
	// The log works: a function of the user's named with its database runs,
	// once the person has said yes (the first run, as a read, is refused and
	// asks from then on: readOnlyRun).
	if _, _, err := outcomeOf(c, splitOne(t, c, "SELECT "+db+".`left`('x')")); engine.CodeOf(err) != engine.CodeStatement {
		t.Errorf("the qualified call, as a read: %v, want code %q", err, engine.CodeStatement)
	}
	result(t, c, "SELECT "+db+".`left`('x')")
	if got := result(t, c, "SELECT COUNT(*) FROM log"); got[0][0] != "1" {
		t.Fatalf("the qualified call did not run: %v", got)
	}
	conformance.Exec(t, c, "DELETE FROM log")
	ref := engine.Ref{Path: engine.Path{db}, Kind: engine.KindTable, Name: "t"}
	limits := engine.Limits{Timeout: conformance.Limits.Timeout, MaxRows: 100, MaxCellBytes: 4096}
	literal := map[string]string{"id": "1", "s": "x", "n": "1", "d": "2024-01-01", "e": "a", "j": "{}", "b": "q"}
	ops := []engine.Operator{engine.OpEqual, engine.OpNotEqual, engine.OpLess, engine.OpLessOrEqual, engine.OpGreater,
		engine.OpGreaterOrEqual, engine.OpContains, engine.OpStartsWith, engine.OpIsNull, engine.OpIsNotNull}
	read := func(req engine.ReadRequest) {
		t.Helper()
		req.Relation, req.Limits = ref, limits
		rows, err := sv.session.Read(ctx, req)
		if err != nil {
			t.Errorf("%+v: %v", req.Filter, err)
			return
		}
		for rows.Next(ctx) {
		}
		_ = rows.Close()
	}
	read(engine.ReadRequest{})
	for column, value := range literal {
		for _, op := range ops {
			filter := []engine.Condition{{Column: column, Op: op, Value: value}}
			read(engine.ReadRequest{Filter: filter})
			if _, err := sv.session.Count(ctx, engine.CountRequest{Relation: ref, Filter: filter, Limits: limits}); err != nil {
				t.Errorf("Count %+v: %v", filter, err)
			}
		}
		read(engine.ReadRequest{Sort: []engine.Order{{Column: column}, {Column: "id", Descending: true}}})
	}
	if _, err := sv.session.Describe(ctx, ref); err != nil {
		t.Error(err)
	}
	if got := result(t, c, "SELECT COUNT(*) FROM log"); got[0][0] != "0" {
		t.Errorf("the grid ran a stored function: %v", result(t, c, "SELECT what FROM log"))
	}
}

// as runs statements on a private server as an account of its own, through
// the server's own client, with the password in the client's environment
// (never on its command line), and returns what the last one printed.
func (sv server) as(user, pw string, statements ...string) (string, error) {
	var out []byte
	for _, st := range statements {
		ctx, cancel := context.WithTimeout(context.Background(), rootCallLimit)
		defer cancel()
		cmd := exec.CommandContext(ctx, "mariadb", append(clientArgs(sv.socket, user), "-N", "-B", "-e", st)...)
		cmd.Env = append(os.Environ(), "MYSQL_PWD="+pw)
		var err error
		out, err = cmd.CombinedOutput()
		if err != nil {
			return strings.TrimSpace(string(out)), err
		}
	}
	return strings.TrimSpace(string(out)), nil
}

// TestSQLSecurityOfAnExistingRoutineAsks proves the seventh review's finding
// 5 on a private server: an account allowed to EXECUTE a procedure but
// refused the table it reads is refused while the procedure runs with the
// caller's rights; after its owner runs ALTER PROCEDURE p SQL SECURITY
// DEFINER, the same account reads the value through it. Every ALTER that
// sets SQL SECURITY, of either value and on each kind that takes it, asks;
// a CREATE with SQL SECURITY DEFINER keeps its class.
func TestSQLSecurityOfAnExistingRoutineAsks(t *testing.T) {
	sv := privateServerWith(t, "cdmtest_fix7e_")
	const db = "cdmtest_fix7e_s"
	const owner, reader = "cdmtest_fix7e_owner", "cdmtest_fix7e_reader"
	const ownerPw, readerPw = "cdmtest-fix7e-owner-1", "cdmtest-fix7e-reader-1"
	sv.root(t, "CREATE DATABASE "+db,
		"CREATE TABLE "+db+".secret (v TEXT)", "INSERT INTO "+db+".secret VALUES ('hidden')",
		"CREATE USER "+owner+"@localhost IDENTIFIED BY '"+ownerPw+"'",
		"CREATE USER "+reader+"@localhost IDENTIFIED BY '"+readerPw+"'",
		"GRANT ALL PRIVILEGES ON "+db+".* TO "+owner+"@localhost WITH GRANT OPTION")
	if out, err := sv.as(owner, ownerPw,
		"CREATE PROCEDURE "+db+".p() SQL SECURITY INVOKER SELECT v FROM "+db+".secret",
		"GRANT EXECUTE ON PROCEDURE "+db+".p TO "+reader+"@localhost"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if out, err := sv.as(reader, readerPw, "CALL "+db+".p()"); err == nil {
		t.Fatalf("with the caller's rights the reader read %q: the test proves nothing", out)
	} else {
		t.Logf("with the caller's rights: %s", out)
	}
	const alter = "ALTER PROCEDURE p SQL SECURITY DEFINER"
	if e := effectOf(alter, modeOf("")); e != engine.EffectUnknown {
		t.Errorf("%q is classed %d, want unknown (asks)", alter, e)
	}
	if out, err := sv.as(owner, ownerPw, "USE "+db+"; "+alter); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	out, err := sv.as(reader, readerPw, "CALL "+db+".p()")
	if err != nil || out != "hidden" {
		t.Errorf("after %q the reader got %q %v, want hidden: the test proves nothing", alter, out, err)
	} else {
		t.Logf("after %q the reader read %q", alter, out)
	}
	for _, text := range []string{
		"ALTER PROCEDURE p SQL SECURITY INVOKER", "ALTER FUNCTION f SQL SECURITY DEFINER",
		"ALTER FUNCTION f COMMENT 'x' SQL SECURITY DEFINER", "ALTER SQL SECURITY DEFINER VIEW v AS SELECT 1",
		"ALTER ALGORITHM=MERGE SQL SECURITY INVOKER VIEW v AS SELECT 1", "alter procedure p sql   security definer",
	} {
		if e := effectOf(text, modeOf("")); e != engine.EffectUnknown {
			t.Errorf("%q is classed %d, want unknown (asks)", text, e)
		}
	}
	for _, text := range []string{
		"CREATE PROCEDURE p() SQL SECURITY DEFINER SELECT 1", "CREATE SQL SECURITY DEFINER VIEW v AS SELECT 1",
	} {
		if e := effectOf(text, modeOf("")); e != engine.EffectStructure {
			t.Errorf("%q is classed %d, want a change of structure", text, e)
		}
	}
}

// TestInsertHistoryAsks proves the seventh review's finding 8 on a private
// server: an account with only SELECT and INSERT on a system-versioned table
// is refused a row with its own ROW_START and ROW_END, and after SET
// system_versioning_insert_history = 1 it writes one, so the table's history
// shows a row it never held. A SET of the variable, in every spelling, asks.
// SET timestamp, which the same account may run while secure_timestamp is NO
// (the default, shown here), keeps its class: it needs no right.
func TestInsertHistoryAsks(t *testing.T) {
	sv := privateServerWith(t, "cdmtest_fix7e_")
	const db = "cdmtest_fix7e_h"
	const plain, pw = "cdmtest_fix7e_plain", "cdmtest-fix7e-plain-1"
	sv.root(t, "CREATE DATABASE "+db,
		"CREATE TABLE "+db+".h (x INT) WITH SYSTEM VERSIONING",
		"CREATE USER "+plain+"@localhost IDENTIFIED BY '"+pw+"'",
		"GRANT SELECT, INSERT ON "+db+".h TO "+plain+"@localhost")
	const forged = "INSERT INTO " + db + ".h (x, row_start, row_end) VALUES (1, '2001-01-01', '2002-01-01')"
	if out, err := sv.as(plain, pw, forged); err == nil {
		t.Fatal("without the variable the account wrote a history row: the test proves nothing")
	} else {
		t.Logf("without the variable: %s", out)
	}
	const set = "SET system_versioning_insert_history = 1"
	out, err := sv.as(plain, pw, set+"; "+forged+"; SELECT COUNT(*) FROM "+db+".h FOR SYSTEM_TIME ALL WHERE row_end < '2003-01-01'")
	if err != nil || out != "1" {
		t.Errorf("after %q the account's forged row: %q %v, want 1", set, out, err)
	} else {
		t.Logf("after %q the account wrote a row the history never held", set)
	}
	for _, text := range []string{
		set, "SET SESSION system_versioning_insert_history = ON", "SET @@system_versioning_insert_history = 1",
		"SET @@session.system_versioning_insert_history = 1", "SET `system_versioning_insert_history` = 1",
		"SET sql_mode = '', system_versioning_insert_history = 1",
		"SET STATEMENT system_versioning_insert_history = 1 FOR SELECT 1",
	} {
		if e := effectOf(text, modeOf("")); e != engine.EffectUnknown {
			t.Errorf("%q is classed %d, want unknown (asks)", text, e)
		}
	}
	if got, err := sv.as(plain, pw, "SELECT @@GLOBAL.secure_timestamp"); err != nil || got != "NO" {
		t.Errorf("secure_timestamp is %q %v, want NO", got, err)
	}
	if got, err := sv.as(plain, pw, "SET timestamp = 978307200; SELECT UNIX_TIMESTAMP(NOW())"); err != nil || got != "978307200" {
		t.Errorf("SET timestamp as an account without rights: %q %v", got, err)
	}
	if e := effectOf("SET timestamp = 978307200", modeOf("")); e != engine.EffectSession {
		t.Errorf("SET timestamp is classed %d, want a change of the session", e)
	}
}
