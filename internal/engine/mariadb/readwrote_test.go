package mariadb

import (
	"errors"
	"os"
	"strconv"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// TestAReadThatWritesIsAsked proves on a private server what a console does
// with a statement classed a read that writes (readOnlyRun): outside a
// transaction of the person's own it runs in the console's read-only
// transaction; what the server refuses there changes nothing and is answered
// with ReadWrote; the same text then splits as a statement whose effect cannot
// be told, and run so (the person's yes) it does what it says. Inside the
// person's transaction nothing changes. Each case is also a record of what a
// read-only transaction refuses on this version and what it lets through,
// which readOnlyRun's comment states. The private server loads the FEDERATEDX
// engine where the server's package has it.
func TestAReadThatWritesIsAsked(t *testing.T) {
	const db = "cdmtest_ro"
	var options []string
	federated := false
	if _, err := os.Stat("/usr/lib/mysql/plugin/ha_federatedx.so"); err == nil {
		options = append(options, "--plugin-load-add=ha_federatedx.so")
		federated = true
	}
	sv := privateServerWith(t, "cdmtest_ro_", options...)
	if sv.openErr != nil {
		t.Fatal(sv.openErr)
	}
	linkPW := throwawayPassword()
	sv.root(t, "CREATE DATABASE "+db+" CHARACTER SET utf8mb4",
		"CREATE USER cdmtest_ro_link@localhost IDENTIFIED BY '"+linkPW+"'",
		"GRANT ALL ON "+db+".* TO cdmtest_ro_link@localhost")
	c := openIn(t, sv.session, db)
	setup := []string{
		"CREATE TABLE w_innodb (n int) ENGINE = InnoDB",
		"CREATE TABLE w_myisam (n int) ENGINE = MyISAM",
		"CREATE TABLE w_aria (n int) ENGINE = Aria",
		"CREATE SEQUENCE q",
		"CREATE TEMPORARY TABLE tt (n int)",
		"DELIMITER //\nCREATE FUNCTION wr_innodb() RETURNS int MODIFIES SQL DATA BEGIN INSERT INTO w_innodb VALUES (1); RETURN 1; END//\nDELIMITER ;",
		"DELIMITER //\nCREATE DEFINER = CURRENT_USER FUNCTION wr_definer() RETURNS int MODIFIES SQL DATA SQL SECURITY DEFINER BEGIN INSERT INTO w_innodb VALUES (2); RETURN 2; END//\nDELIMITER ;",
		"DELIMITER //\nCREATE FUNCTION wr_myisam() RETURNS int MODIFIES SQL DATA BEGIN INSERT INTO w_myisam VALUES (1); RETURN 1; END//\nDELIMITER ;",
		"DELIMITER //\nCREATE FUNCTION wr_aria() RETURNS int MODIFIES SQL DATA BEGIN INSERT INTO w_aria VALUES (1); RETURN 1; END//\nDELIMITER ;",
		"DELIMITER //\nCREATE FUNCTION wr_seq() RETURNS bigint MODIFIES SQL DATA BEGIN RETURN NEXTVAL(q); END//\nDELIMITER ;",
		"DELIMITER //\nCREATE FUNCTION wr_temp() RETURNS int MODIFIES SQL DATA BEGIN INSERT INTO tt VALUES (1); RETURN 1; END//\nDELIMITER ;",
		"DELIMITER //\nCREATE FUNCTION wr_lock() RETURNS int NO SQL BEGIN RETURN GET_LOCK('cdmtest_ro', 0); END//\nDELIMITER ;",
		"DELIMITER //\nCREATE FUNCTION wr_var() RETURNS int NO SQL BEGIN SET @cdmtest_ro = 1; RETURN 1; END//\nDELIMITER ;",
		"CREATE VIEW v AS SELECT wr_innodb() AS n",
	}
	for _, text := range setup {
		if _, _, err := outcomeOf(c, splitOne(t, c, text)); err != nil {
			t.Fatalf("%s: %v", text, err)
		}
	}
	if federated {
		for _, text := range []string{
			"CREATE SERVER cdmtest_ro_loop FOREIGN DATA WRAPPER mysql OPTIONS (HOST 'localhost', SOCKET '" + sv.socket +
				"', USER 'cdmtest_ro_link', PASSWORD '" + linkPW + "', DATABASE '" + db + "')",
			"CREATE TABLE ft (n int) ENGINE = FEDERATED CONNECTION = 'cdmtest_ro_loop/w_innodb'",
			"CREATE TABLE fv (n int) ENGINE = FEDERATED CONNECTION = 'cdmtest_ro_loop/v'",
			"DELIMITER //\nCREATE FUNCTION wr_foreign() RETURNS int MODIFIES SQL DATA BEGIN INSERT INTO ft VALUES (5); RETURN 5; END//\nDELIMITER ;",
		} {
			if _, _, err := outcomeOf(c, splitOne(t, c, text)); err != nil {
				t.Fatalf("%s: %v", text, err)
			}
		}
	}
	cell := func(text string) string {
		t.Helper()
		cells, _, err := outcomeOf(c, splitOne(t, c, text))
		if err != nil || len(cells) != 1 {
			t.Fatalf("%q: %v %v", text, cells, err)
		}
		return cells[0]
	}
	count := func(table string) func() string {
		return func() string { return cell("SELECT COUNT(*) FROM " + table) }
	}

	type roCase struct {
		name, text string
		// refused: the server refuses the statement in the console's
		// read-only transaction; otherwise it lets it through.
		refused bool
		// state reads what the statement would change, before and after;
		// nil for a statement that leaves nothing to read once it ended.
		state func() string
	}
	cases := []roCase{
		{"a write to an InnoDB table", "SELECT wr_innodb()", true, count("w_innodb")},
		{"a write of a function SQL SECURITY DEFINER", "SELECT wr_definer()", true, count("w_innodb")},
		{"a view whose function writes", "SELECT * FROM v", true, count("w_innodb")},
		{"a write to a MyISAM table", "SELECT wr_myisam()", true, count("w_myisam")},
		{"a write to an Aria table", "SELECT wr_aria()", true, count("w_aria")},
		{"a query that sets a variable and writes", "SELECT wr_innodb() INTO @cdmtest_ro_into", true, count("w_innodb")},
		{"a sequence", "SELECT wr_seq()", true, func() string { return cell("SELECT next_not_cached_value FROM q") }},
		{"a write to a temporary table", "SELECT wr_temp()", false, count("tt")},
		{"a lock (GET_LOCK)", "SELECT wr_lock()", false, func() string { return cell("SELECT IS_USED_LOCK('cdmtest_ro') IS NOT NULL") }},
		{"a variable a function sets", "SELECT wr_var()", false, func() string { return cell("SELECT COALESCE(@cdmtest_ro, 0)") }},
		// Refused as well: a locking read is refused in a read-only
		// transaction (seen on the lab's 11.8 and 10.11).
		{"a row lock", "SELECT * FROM w_innodb FOR UPDATE", true, nil},
	}
	if federated {
		cases = append(cases,
			roCase{"a write through a FEDERATED table", "SELECT wr_foreign()", true, count("w_innodb")},
			roCase{"a read of a FEDERATED table whose remote view writes", "SELECT * FROM fv", false, count("w_innodb")})
	} else {
		t.Log("no FEDERATEDX engine in the server's package: the cases of a federated table are not run")
	}
	for _, cs := range cases {
		st := splitOne(t, c, cs.text)
		if st.Effect != engine.EffectRead && st.Effect != engine.EffectSession {
			t.Errorf("%s: %q is classed %s, want read or a change of the session", cs.name, cs.text, effectNames[st.Effect])
			continue
		}
		state := cs.state
		if state == nil {
			state = func() string { return "" }
		}
		before := state()
		_, _, err := outcomeOf(c, st)
		after := state()
		var e *engine.Error
		refused := errors.As(err, &e) && e.Code == engine.CodeStatement && e.State == strconv.Itoa(errReadOnly)
		t.Logf("%s: refused %v, %q -> %q, %v", cs.name, refused, before, after, err)
		if c.InTransaction() {
			t.Errorf("%s: the console is left in a transaction", cs.name)
		}
		if refused != cs.refused {
			t.Errorf("%s: refused %v, want %v (%v)", cs.name, refused, cs.refused, err)
		}
		if !refused && err != nil {
			t.Errorf("%s: %v", cs.name, err)
		}
		if cs.state != nil && refused == (before != after) {
			t.Errorf("%s: refused %v, and what it would change went from %q to %q", cs.name, refused, before, after)
		}
		if !refused {
			continue
		}
		again := splitOne(t, c, cs.text)
		if again.Effect != engine.EffectUnknown {
			t.Errorf("%s: run again, the text is classed %s, want unknown", cs.name, effectNames[again.Effect])
			continue
		}
		if _, _, err := outcomeOf(c, st); engine.CodeOf(err) != engine.CodeStatement {
			t.Errorf("%s: the statement with the class it had: %v, want code %q", cs.name, err, engine.CodeStatement)
		}
		before = state()
		if _, _, err := outcomeOf(c, again); err != nil {
			t.Errorf("%s: confirmed: %v", cs.name, err)
		}
		if after = state(); cs.state != nil && after == before {
			t.Errorf("%s: confirmed, it changed nothing (%q)", cs.name, after)
		}
	}

	// A read runs inside a transaction; the person's own afterwards is not
	// read-only.
	if got := cell("SELECT @@in_transaction"); got != "1" {
		t.Errorf("a read runs with @@in_transaction %q, want 1", got)
	}
	if _, _, err := outcomeOf(c, splitOne(t, c, "START TRANSACTION")); err != nil {
		t.Fatal(err)
	}
	before := count("w_innodb")()
	st := splitOne(t, c, "SELECT wr_definer() + 0")
	if st.Effect != engine.EffectRead {
		t.Fatalf("classed %s", effectNames[st.Effect])
	}
	if _, _, err := outcomeOf(c, st); err != nil {
		t.Errorf("inside the person's transaction: %v", err)
	}
	if after := count("w_innodb")(); after == before {
		t.Error("inside the person's transaction the write did not happen")
	}
	if !c.InTransaction() {
		t.Error("the person's transaction ended")
	}
	if _, _, err := outcomeOf(c, splitOne(t, c, "ROLLBACK")); err != nil {
		t.Fatal(err)
	}
}
