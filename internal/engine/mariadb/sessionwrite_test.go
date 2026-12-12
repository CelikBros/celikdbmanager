package mariadb

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The rule readOnlyRun keeps, kind by kind: a statement classed a read or a
// change of the session runs in the console's read-only transaction, or
// cannot evaluate an expression, or asks.
func TestEveryReadAndSessionStatementRunsReadOnlyOrCannotEvaluate(t *testing.T) {
	for _, c := range []struct {
		text     string
		class    engine.Effect
		readOnly bool
	}{
		// Reads, in every form.
		{"SELECT wr()", engine.EffectRead, true},
		{"SHOW TABLES WHERE wr() > 0", engine.EffectRead, true},
		{"SHOW TABLES LIKE 'a%'", engine.EffectRead, true},
		{"HANDLER t READ FIRST", engine.EffectRead, true},
		{"EXPLAIN SELECT wr()", engine.EffectRead, true},
		{"CHECK TABLE t", engine.EffectRead, true},
		// Reads made a change of the session, whatever their first word.
		{"SELECT a INTO @x FROM t", engine.EffectSession, true},
		{"SELECT @q := wr()", engine.EffectSession, true},
		{"SHOW TABLES WHERE (@q := wr()) > 0", engine.EffectSession, true},
		{"EXPLAIN SELECT 1 INTO @e", engine.EffectSession, true},
		{"SELECT GET_LOCK('a', 0)", engine.EffectSession, true},
		// SET with a call, a subquery or a sequence's next value.
		{"SET @x = wr()", engine.EffectSession, true},
		{"SET @y = (SELECT n FROM v)", engine.EffectSession, true},
		{"SET @@session.sql_select_limit = wr() + 100", engine.EffectSession, true},
		{"SET @a = 1, @b = wr()", engine.EffectSession, true},
		{"SET STATEMENT max_statement_time = 1 FOR SET @x = wr()", engine.EffectSession, true},
		{"SET STATEMENT max_statement_time = 1 FOR SET STATEMENT lock_wait_timeout = 2 FOR SET @x = wr()", engine.EffectSession, true},
		{"SET @k = CONCAT('a', 'b')", engine.EffectSession, true},
		{"SET @n = q.nextval", engine.EffectSession, true},
		// SET without either: literals, variables, operators.
		{"SET @x = 1", engine.EffectSession, false},
		{"SET @x = @y + 1, @z = 'a'", engine.EffectSession, false},
		{"SET @t = CURRENT_TIMESTAMP", engine.EffectSession, false},
		{"SET NAMES utf8mb4", engine.EffectSession, false},
		{"SET autocommit = 0", engine.EffectSession, false},
		{"SET TRANSACTION ISOLATION LEVEL READ COMMITTED", engine.EffectSession, false},
		{"SET ROLE r", engine.EffectSession, false},
		{"SET STATEMENT max_statement_time = 1 FOR SET @x = 1", engine.EffectSession, false},
		// No expression at all.
		{"USE d", engine.EffectSession, false},
		{"DEALLOCATE PREPARE s", engine.EffectSession, false},
		{"DROP PREPARE s", engine.EffectSession, false},
		{"UNLOCK TABLES", engine.EffectSession, false},
		// A SET that cannot run in a transaction, with a call: asks.
		{"SET autocommit = (SELECT wr())", engine.EffectUnknown, false},
		{"SET @@session.autocommit = IF(wr(), 1, 0)", engine.EffectUnknown, false},
		{"SET @@transaction_isolation = CONCAT('READ-', 'COMMITTED')", engine.EffectUnknown, false},
		{"SET tx_isolation = CONCAT('READ-', 'COMMITTED')", engine.EffectUnknown, false},
		{"SET SESSION transaction_read_only = (wr())", engine.EffectUnknown, false},
		{"SET tx_read_only = IF(wr(), 1, 0)", engine.EffectUnknown, false},
		// Everything that runs code of its own: asks.
		{"DO wr()", engine.EffectUnknown, false},
		{"CALL p()", engine.EffectUnknown, false},
		{"PREPARE s FROM 'SELECT 1'", engine.EffectUnknown, false},
		{"EXECUTE s", engine.EffectUnknown, false},
		{"EXECUTE IMMEDIATE 'SELECT wr()'", engine.EffectUnknown, false},
		{"BEGIN NOT ATOMIC SELECT wr(); END", engine.EffectUnknown, false},
		{"IF wr() THEN SELECT 1; END IF", engine.EffectUnknown, false},
	} {
		got := effectOf(c.text, grantMode)
		if got != c.class {
			t.Errorf("%q is classed %s, want %s", c.text, effectNames[got], effectNames[c.class])
			continue
		}
		if ro := readOnlyRun(got, whole(c.text, grantMode)); ro != c.readOnly {
			t.Errorf("%q (%s): runs read-only %v, want %v", c.text, effectNames[got], ro, c.readOnly)
		}
	}
}

// swFunctions makes, in the console's database, the tables a stored function
// writes, InnoDB, MyISAM and Aria (the last two cannot roll back), the
// function wr() that writes one row into each, a view whose column calls it,
// and a sequence.
func swFunctions(t *testing.T, c *console) {
	t.Helper()
	for _, text := range []string{
		"CREATE TABLE w (n int) ENGINE = InnoDB",
		"CREATE TABLE m (n int) ENGINE = MyISAM",
		"CREATE TABLE a (n int) ENGINE = Aria",
		"CREATE SEQUENCE q",
		"DELIMITER //\nCREATE FUNCTION wr() RETURNS int MODIFIES SQL DATA BEGIN INSERT INTO w VALUES (1); " +
			"INSERT INTO m VALUES (1); INSERT INTO a VALUES (1); RETURN 1; END//\nDELIMITER ;",
		"CREATE VIEW v AS SELECT wr() AS n",
	} {
		if _, _, err := outcomeOf(c, splitOne(t, c, text)); err != nil {
			t.Fatalf("%s: %v", text, err)
		}
	}
}

// swRows is what wr() and the sequence change: the rows of w, m and a, and
// the sequence's next value.
func swRows(t *testing.T, sv server, db string) string {
	t.Helper()
	return sv.root(t, "SELECT CONCAT_WS('/', (SELECT COUNT(*) FROM "+db+".w), (SELECT COUNT(*) FROM "+db+".m), "+
		"(SELECT COUNT(*) FROM "+db+".a), (SELECT next_not_cached_value FROM "+db+".q))")
}

// refusedReadOnly reports whether the server refused a statement in the
// console's read-only transaction, as the console answers it (ReadWrote).
func refusedReadOnly(err error) bool {
	var e *engine.Error
	return errors.As(err, &e) && e.Code == engine.CodeStatement && e.State == strconv.Itoa(errReadOnly) &&
		len(e.Details) == 1 && e.Details[0] == engine.DetailReadWrote
}

// TestASessionStatementThatWritesIsAsked proves on a private server that a
// statement classed a change of the session whose value calls a stored
// function that writes (the second round's review: SET @x = wr(), SET @y =
// (SELECT n FROM v), SET @@session.sql_select_limit = wr() + 100, SET
// STATEMENT ... FOR SET @x = wr()) runs in the console's read-only
// transaction: refused, and no row of an InnoDB, a MyISAM or an Aria table
// changed, nor the sequence; run again it asks, and confirmed it writes. A SET
// with a built-in call runs and sets its variable; a SET of autocommit with a
// call asks.
func TestASessionStatementThatWritesIsAsked(t *testing.T) {
	const db = "cdmtest_sw"
	sv := privateServerWith(t, "cdmtest_sw_")
	sv.root(t, "CREATE DATABASE "+db)
	c := openIn(t, sv.session, db)
	swFunctions(t, c)
	for i, text := range []string{
		"SET @x = wr()",
		"SET @y = (SELECT n FROM v)",
		"SET @z = (SELECT wr())",
		"SET @@session.sql_select_limit = wr() + 100",
		"SET @p = 1, @r = wr()",
		"SET STATEMENT max_statement_time = 5 FOR SET @s = wr()",
		"SELECT @u := wr()",
	} {
		st := splitOne(t, c, text)
		if st.Effect != engine.EffectSession {
			t.Errorf("%q is classed %s", text, effectNames[st.Effect])
			continue
		}
		before := swRows(t, sv, db)
		_, _, err := outcomeOf(c, st)
		after := swRows(t, sv, db)
		t.Logf("%q (%s): %v; rows w/m/a and the sequence %s -> %s", text, effectNames[st.Effect], err, before, after)
		if !refusedReadOnly(err) {
			t.Errorf("%q: %v, want the read-only transaction's refusal", text, err)
		}
		if after != before {
			t.Errorf("%q: the rows went from %s to %s", text, before, after)
		}
		if c.InTransaction() {
			t.Errorf("%q: the console is left in a transaction", text)
		}
		if i == 0 {
			again := splitOne(t, c, text)
			if again.Effect != engine.EffectUnknown {
				t.Fatalf("%q run again is classed %s, want unknown", text, effectNames[again.Effect])
			}
			if _, _, err := outcomeOf(c, again); err != nil {
				t.Fatalf("%q confirmed: %v", text, err)
			}
			if now := swRows(t, sv, db); now == after {
				t.Errorf("%q confirmed changed nothing (%s)", text, now)
			}
		}
	}

	// SHOW with a WHERE that assigns: a change of the session, run
	// read-only; whatever the server answers, nothing changes.
	text := "SHOW TABLES WHERE (@w := wr()) > 0"
	st := splitOne(t, c, text)
	before := swRows(t, sv, db)
	_, _, err := outcomeOf(c, st)
	after := swRows(t, sv, db)
	t.Logf("%q (%s): %v; %s -> %s", text, effectNames[st.Effect], err, before, after)
	if st.Effect != engine.EffectSession || after != before {
		t.Errorf("%q (%s): the rows went from %s to %s", text, effectNames[st.Effect], before, after)
	}

	// Under sql_mode ORACLE a sequence's next value needs no parenthesis:
	// the statement either asks (classed unknown, as the lab's 11.8 and
	// 10.11 class it) or runs read-only and changes nothing.
	o := openIn(t, sv.session, db)
	if _, _, err := outcomeOf(o, splitOne(t, o, "SET SESSION sql_mode = 'ORACLE'")); err != nil {
		t.Fatal(err)
	}
	text = "SET @o = q.nextval"
	st = splitOne(t, o, text)
	switch st.Effect {
	case engine.EffectUnknown:
		t.Logf("%q under ORACLE asks", text)
	case engine.EffectSession:
		before = swRows(t, sv, db)
		_, _, err = outcomeOf(o, st)
		after = swRows(t, sv, db)
		t.Logf("%q under ORACLE (%s): %v; %s -> %s", text, effectNames[st.Effect], err, before, after)
		if after != before {
			t.Errorf("%q under ORACLE: %v; the sequence went from %s to %s", text, err, before, after)
		}
	default:
		t.Errorf("%q under ORACLE is classed %s", text, effectNames[st.Effect])
	}

	// Let through: a built-in call sets its variable; no transaction stays.
	st = splitOne(t, c, "SET @k = CONCAT('a', 'b')")
	if _, _, err := outcomeOf(c, st); err != nil {
		t.Fatal(err)
	}
	if cells, _, err := outcomeOf(c, splitOne(t, c, "SELECT @k")); err != nil || len(cells) != 1 || cells[0] != "ab" {
		t.Errorf("the variable a built-in call set: %v %v", cells, err)
	}
	if c.InTransaction() {
		t.Error("a SET with a built-in call left the console in a transaction")
	}
	// Asks: autocommit with a call cannot run in a transaction.
	for _, text := range []string{"SET autocommit = (SELECT wr())", "SET @@transaction_isolation = CONCAT('READ-', 'COMMITTED')"} {
		if e := splitOne(t, c, text).Effect; e != engine.EffectUnknown {
			t.Errorf("%q is classed %s, want unknown", text, effectNames[e])
		}
	}
}

// TestAReadWithAutocommitOffRunsReadOnly proves on a private server that with
// autocommit off, by the person's SET and by the server's own default, a read
// sent outside a transaction runs in the console's read-only transaction: a
// stored function behind it that writes an InnoDB, a MyISAM and an Aria table
// is refused and nothing changes, and no transaction stays open. The person's
// own transaction begins at their first statement that is not such a read;
// inside it a read runs as written, and what the function writes to the
// tables that cannot roll back stays after the ROLLBACK.
func TestAReadWithAutocommitOffRunsReadOnly(t *testing.T) {
	for _, way := range []struct {
		name, prefix string
		options      []string
		set          bool
	}{
		{"the person's SET", "cdmtest_ac_set_", nil, true},
		{"the server's default", "cdmtest_ac_srv_", []string{"--autocommit=0"}, false},
	} {
		const db = "cdmtest_ac"
		sv := privateServerWith(t, way.prefix, way.options...)
		if sv.openErr != nil {
			t.Fatalf("%s: %v", way.name, sv.openErr)
		}
		sv.root(t, "CREATE DATABASE "+db)
		c := openIn(t, sv.session, db)
		swFunctions(t, c)
		run := func(text string) ([]string, error) {
			t.Helper()
			cells, _, err := outcomeOf(c, splitOne(t, c, text))
			return cells, err
		}
		if way.set {
			if _, err := run("SET autocommit = 0"); err != nil {
				t.Fatal(err)
			}
		}
		if cells, err := run("SELECT @@autocommit"); err != nil || len(cells) != 1 || cells[0] != "0" {
			t.Fatalf("%s: autocommit %v %v", way.name, cells, err)
		}
		before := swRows(t, sv, db)
		_, err := run("SELECT wr()")
		after := swRows(t, sv, db)
		t.Logf("%s: SELECT wr() outside a transaction: %v; rows %s -> %s", way.name, err, before, after)
		if !refusedReadOnly(err) || after != before {
			t.Errorf("%s: SELECT wr() outside a transaction: %v, rows %s -> %s; want refused and nothing changed", way.name, err, before, after)
		}
		if c.InTransaction() {
			t.Errorf("%s: a read left a transaction open", way.name)
		}
		if _, err := run("INSERT INTO w VALUES (7)"); err != nil {
			t.Fatal(err)
		}
		if !c.InTransaction() {
			t.Fatalf("%s: the person's first write did not open their transaction", way.name)
		}
		if _, err := run("SELECT wr() + 0"); err != nil {
			t.Errorf("%s: a read inside the person's transaction: %v", way.name, err)
		}
		if _, err := run("ROLLBACK"); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: after the read inside the person's transaction and its ROLLBACK, rows %s", way.name, swRows(t, sv, db))
		if got := swRows(t, sv, db); got != "0/1/1/1" {
			t.Errorf("%s: after the ROLLBACK the rows are %s, want 0/1/1/1 (MyISAM and Aria keep the function's row)", way.name, got)
		}
	}
}

// TestADatabaseMadeOutsideTheListEndsTheConsole proves on a private server the
// second round's review's case: the anonymous account holds every right on
// the pattern test\_% (as an old installer made it) and no database matches
// it, so a sign-in bound to its own database is let in. In its console CREATE
// DATABASE test_... runs; the databases the server lists are asked again
// after it on the console's connection, the console ends with
// database_not_listed (shown_database), nothing more is made in that database,
// and the sign-in's next console is refused.
func TestADatabaseMadeOutsideTheListEndsTheConsole(t *testing.T) {
	sv := privateServerWith(t, "cdmtest_lst_")
	ctx := context.Background()
	const user, home, made = "cdmtest_lst_u", "cdmtest_lst_home", "test_cdmtest_lst"
	pw := newPassword(t)
	sv.root(t, "CREATE USER ''@'%'", "GRANT ALL ON `test\\_%`.* TO ''@'%'",
		"CREATE DATABASE "+home, "CREATE USER "+user+"@localhost IDENTIFIED BY '"+pw+"'",
		"GRANT ALL ON `cdmtest\\_lst\\_home`.* TO "+user+"@localhost")
	// Another database, which the account holds no right on.
	const other = "cdmtest_lst_other"
	sv.root(t, "CREATE DATABASE "+other, "CREATE TABLE "+other+".o (n int)", "INSERT INTO "+other+".o VALUES (7)")
	s, err := Driver{}.OpenWith(ctx, socketTarget(sv.socket, user), password(pw),
		engine.OpenOptions{Connections: 3, RefusePrivileged: true, Databases: []string{home}})
	if err != nil {
		t.Fatalf("no database matches the pattern yet, the sign-in: %v", err)
	}
	defer s.Close()
	c, err := s.Console(ctx, engine.Path{home})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, text := range []string{"CREATE TABLE t (n int)", "INSERT INTO t VALUES (1)", "USE " + home} {
		if _, _, err := outcomeOf(c, splitOne(t, c, text)); err != nil {
			t.Fatalf("%q inside the list: %v", text, err)
		}
	}
	// A statement that names the other database by a qualified name is
	// refused by the engine's rights: the sign-in let in no account with a
	// right there. The console stays open.
	for _, text := range []string{"SELECT n FROM " + other + ".o", "INSERT INTO " + other + ".o VALUES (8)", "USE " + other} {
		if _, _, err := outcomeOf(c, splitOne(t, c, text)); engine.CodeOf(err) != engine.CodeDenied {
			t.Errorf("%q: %v, want the engine's %s", text, err, engine.CodeDenied)
		}
	}
	if got := sv.root(t, "SELECT COUNT(*) FROM "+other+".o"); got != "1" {
		t.Errorf("the other database's table holds %s rows", got)
	}
	_, _, err = outcomeOf(c, splitOne(t, c, "CREATE DATABASE "+made))
	wantNotListed(t, "CREATE DATABASE "+made, err, wayShown)
	if got := sv.root(t, "SELECT COUNT(*) FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = '"+made+"'"); got != "1" {
		t.Fatalf("the database was not made (%s): the case proves nothing", got)
	}
	st, err := c.Split("CREATE TABLE " + made + ".t (n int)")
	if err == nil && len(st) == 1 {
		if _, _, err := outcomeOf(c, st[0]); err == nil {
			t.Error("the console ran a statement after the database outside the list was made")
		}
	}
	if got := sv.root(t, "SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = '"+made+"'"); got != "0" {
		t.Errorf("%s tables were made in the database outside the list", got)
	}
	_, err = s.Console(ctx, engine.Path{home})
	wantNotListed(t, "the sign-in's next console", err, wayShown)
}
