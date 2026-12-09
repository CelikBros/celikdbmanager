package mariadb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// The tests in this file prove on the lab's engine what the fourth independent
// review of 4 December 2026 found in the drivers, and what was built after it.

// probe runs one text in a console as the console splits it and returns the
// names of the first result's columns, the class Split gave, and the server's
// error. A text that Split does not read as one statement is not run.
func probe(c engine.Console, text string) (names []string, effect engine.Effect, one bool, err error) {
	ctx := context.Background()
	st, _ := c.Split(text)
	if len(st) != 1 {
		return nil, engine.EffectUnknown, false, nil
	}
	out, err := c.Run(ctx, st[0], conformance.Limits)
	if err != nil {
		return nil, st[0].Effect, true, err
	}
	defer out.Close()
	for first := true; ; first = false {
		r, err := out.Next(ctx)
		if errors.Is(err, io.EOF) {
			return names, st[0].Effect, true, nil
		}
		if err != nil {
			return names, st[0].Effect, true, err
		}
		if r.Rows != nil {
			if first {
				for _, col := range r.Rows.Columns() {
					names = append(names, col.Name)
				}
			}
			_ = r.Rows.Close()
		}
	}
}

// TestTouchingTokensAsTheServerReadsThem is the differential test of the
// fourth review's C1: a text the server cuts into tokens otherwise than this
// driver's lexer must ask.
//
// The oracle is the server's own answer to SELECT <left><right> FROM (SELECT 1
// AS a) s, where right is a word, a string or a quoted name that touches left.
// The server's reading is seen in the name of the result's one column: it is
// the name the right part gives as an alias exactly when the server read left
// and right as two tokens (SELECT 1.5abc returns a column abc), and something
// else, or an error, when it read them as one (SELECT 1abc looks for a column
// 1abc, SELECT @vzq reads the variable @vzq). The driver's reading is whether
// its lexer has a token that starts where right starts and ends where it ends.
// Where the two readings differ, the driver's class must be unknown: the
// property "whenever the server reads a word the driver's lexer did not
// produce as its own token, the driver classes the statement unknown", and its
// converse. The test fails when a disagreement is classed otherwise, and when
// the probes found no disagreement at all, so that it cannot pass by probing
// nothing.
func TestTouchingTokensAsTheServerReadsThem(t *testing.T) {
	const db = "cdmtest_fix4e_my_touch"
	s := throwaway(t, db)
	c := openIn(t, s, db)
	lefts := []string{
		"1", "12", "1.5", ".5", "1.", "1e5", "1E5", "1.5e5", "1e+5", "1e-5", "0x1F", "0X1F", "0b01", "0x", "1e",
		"x'1F'", "X'41'", "b'01'", "B'01'", "'a'", `"a"`, "`a`", "N'a'", "n'a'", "_utf8mb4'a'", "_latin1'a'",
		"@v", "@v.w", "@'v'", "@`v`", "@\"v\"", "@@pi", "a", "a.a", "s.a",
	}
	rights := []struct{ text, column string }{
		{"zq", "zq"}, {"e1", "e1"}, {"E5", "E5"}, {"e", "e"}, {"x1", "x1"}, {"b0", "b0"}, {"_z", "_z"},
		{"$z", "$z"}, {"9z", "9z"}, {"é", "é"}, {"INTO", "INTO"}, {"'zq'", "zq"}, {`"zq"`, "zq"}, {"`zq`", "zq"},
	}
	var probes, serverSplits, disagreements int
	for _, left := range lefts {
		for _, right := range rights {
			prefix := "SELECT " + left
			text := prefix + right.text + " FROM (SELECT 1 AS a) s"
			c.mu.Lock()
			m := c.mode
			c.mu.Unlock()
			driver := false
			for _, tk := range whole(text, m) {
				if tk.start == len(prefix) && tk.end == len(prefix)+len(right.text) {
					driver = true
				}
			}
			names, effect, one, err := probe(c, text)
			probes++
			server := err == nil && len(names) == 1 && names[0] == right.column
			if server {
				serverSplits++
			}
			if !one {
				t.Errorf("%q does not split as one statement", text)
				continue
			}
			if server != driver {
				disagreements++
				if effect != engine.EffectUnknown {
					t.Errorf("%q: the server reads %q as a token of its own: %v, the driver: %v; classed %d, want unknown (columns %v, error %v)",
						text, right.text, server, driver, effect, names, err)
				}
			}
		}
	}
	t.Logf("%d probes, %d read by the server as two tokens, %d where the server and the driver disagree", probes, serverSplits, disagreements)
	if disagreements == 0 || serverSplits == 0 {
		t.Error("no probe found the server cutting a word off or a disagreement: the test proves nothing")
	}
}

// TestANumberHidesNoWord proves the fourth review's C1 and H2 closed on the
// lab's shared server: a word directly behind a number (ENGINE, INTO, WHERE)
// makes the statement ask, Run with the class the driver gave it before
// refuses it, and nothing changes; run as what it is, after the person's
// confirmation, each does what the reviewer showed, so the test proves
// something.
func TestANumberHidesNoWord(t *testing.T) {
	const db = "cdmtest_fix4e_my_c1"
	s := throwaway(t, db)
	execIn(t, s, engine.Path{db}, "CREATE TABLE t (id int PRIMARY KEY, a decimal(4,1) NOT NULL) ENGINE=InnoDB",
		"INSERT INTO t VALUES (1, 0), (2, 0)")
	c := openIn(t, s, db)
	// A user variable never set is a binary string on 10.11 (and so is
	// CONCAT_WS of it), so the console shows it as bytes; the state is
	// converted to text, which reads the same on every version.
	state := func() string {
		t.Helper()
		return result(t, c, "SELECT CONVERT(CONCAT_WS(' ', (SELECT ENGINE FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 't'), "+
			"COALESCE(@p, 'null'), (SELECT GROUP_CONCAT(a ORDER BY id) FROM t)) USING utf8mb4)")[0][0]
	}
	const before = "InnoDB null 0.0,0.0"
	if got := state(); got != before {
		t.Fatalf("the start is %q", got)
	}
	inputs := []struct {
		text  string
		was   engine.Effect
		after string
	}{
		{"ALTER TABLE t AUTO_INCREMENT=1e1ENGINE=MyISAM", engine.EffectStructure, "MyISAM null 0.0,0.0"},
		{"SELECT 7, 1.5INTO @p, @q", engine.EffectRead, "MyISAM 7 0.0,0.0"},
		{"UPDATE t SET a=1.5WHERE id=1", engine.EffectDestructive, "MyISAM 7 1.5,0.0"},
	}
	for _, in := range inputs {
		st := splitOne(t, c, in.text)
		if st.Effect != engine.EffectUnknown {
			t.Errorf("%q is classed %d: it would run without asking", in.text, st.Effect)
		}
		for _, e := range []engine.Effect{in.was, engine.EffectRead, engine.EffectWrite, engine.EffectStructure} {
			_, _, err := outcomeOf(c, engine.Statement{Text: in.text, Effect: e})
			if engine.CodeOf(err) != engine.CodeStatement {
				t.Errorf("%q run as %d: %v, want code %q", in.text, e, err, engine.CodeStatement)
			}
		}
	}
	if got := state(); got != before {
		t.Fatalf("after the refused runs the state is %q, want %q", got, before)
	}
	for _, in := range inputs {
		if _, _, err := outcomeOf(c, splitOne(t, c, in.text)); err != nil {
			t.Fatalf("%q run as what it is: %v", in.text, err)
		}
		if got := state(); got != in.after {
			t.Fatalf("run as what it is, %q left %q, want %q: the test proves nothing", in.text, got, in.after)
		}
	}
}

// TestANumberHidesNoEngineOnAPrivateServer proves the fourth review's C1 as the
// reviewer showed it, on a private server with the BLACKHOLE engine loaded:
// the ALTER asks, is refused with the class the driver gave it before, and
// keeps the rows; run as what it is, it empties the table.
func TestANumberHidesNoEngineOnAPrivateServer(t *testing.T) {
	sv := privateServerNamed(t, "cdmtest_fix4e_")
	const db = "cdmtest_fix4e_c1"
	execIn(t, sv.session, nil, "CREATE DATABASE "+db+" CHARACTER SET utf8mb4",
		"CREATE TABLE "+db+".t (id int PRIMARY KEY, n int) ENGINE=InnoDB",
		"INSERT INTO "+db+".t VALUES (1, 1), (2, 2), (3, 3)")
	c := openIn(t, sv.session, db)
	state := func() string {
		return sv.root(t, "SELECT CONCAT_WS(' ', (SELECT ENGINE FROM information_schema.TABLES WHERE TABLE_SCHEMA = '"+db+"' AND TABLE_NAME = 't'), "+
			"(SELECT COUNT(*) FROM "+db+".t))")
	}
	if got := state(); got != "InnoDB 3" {
		t.Fatalf("the start is %q", got)
	}
	for _, text := range []string{"ALTER TABLE t AUTO_INCREMENT=1e1ENGINE=BLACKHOLE", "ALTER TABLE t AVG_ROW_LENGTH=1.5ENGINE=BLACKHOLE"} {
		st := splitOne(t, c, text)
		if st.Effect != engine.EffectUnknown {
			t.Errorf("%q is classed %d: it would run without asking", text, st.Effect)
		}
		if _, _, err := outcomeOf(c, engine.Statement{Text: text, Effect: engine.EffectStructure}); engine.CodeOf(err) != engine.CodeStatement {
			t.Errorf("%q run as a change of structure: %v, want code %q", text, err, engine.CodeStatement)
		}
		if got := state(); got != "InnoDB 3" {
			t.Fatalf("after the refused run of %q the state is %q", text, got)
		}
	}
	if _, _, err := outcomeOf(c, splitOne(t, c, "ALTER TABLE t AUTO_INCREMENT=1e1ENGINE=BLACKHOLE")); err != nil {
		t.Fatalf("run as what it is: %v", err)
	}
	if got := state(); got != "BLACKHOLE 0" {
		t.Fatalf("run as what it is, the ALTER left %q, want BLACKHOLE 0: the test proves nothing", got)
	}
}

// valuesOf runs a statement and returns every value of every result, and the
// messages of every result.
func valuesOf(t *testing.T, c engine.Console, text string) ([][]engine.Value, []string) {
	t.Helper()
	ctx := context.Background()
	out, err := c.Run(ctx, splitOne(t, c, text), conformance.Limits)
	if err != nil {
		t.Fatalf("%q: %v", text, err)
	}
	defer out.Close()
	var all [][]engine.Value
	var msgs []string
	for {
		r, err := out.Next(ctx)
		if errors.Is(err, io.EOF) {
			return all, msgs
		}
		if err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		msgs = append(msgs, r.Messages...)
		if r.Rows != nil {
			var got []engine.Value
			for r.Rows.Next(ctx) {
				got = append(got, r.Rows.Row()...)
			}
			if err := r.Rows.Err(); err != nil {
				t.Fatalf("%q: %v", text, err)
			}
			_ = r.Rows.Close()
			all = append(all, got)
		}
	}
}

// TestAnotherResultsSetIsShownAsBytes proves the fourth review's M4 closed: the
// server converts every value into character_set_results, and under latin1 the
// stored 'Ã©' arrives as the bytes of "é", which are valid UTF-8. While the
// setting is anything but utf8mb4 (latin1, utf8mb3, NULL, binary) every value
// comes as binary with a message that says why; back at utf8mb4 they are text
// again. A stored procedure that changes the setting between its results is
// seen only after the statement: the rows already shown are followed by a
// message that says so.
func TestAnotherResultsSetIsShownAsBytes(t *testing.T) {
	const db = "cdmtest_fix4e_my_m4"
	s := throwaway(t, db)
	execIn(t, s, engine.Path{db}, "CREATE TABLE b (id int PRIMARY KEY, v varchar(20) CHARACTER SET utf8mb4)",
		"INSERT INTO b VALUES (1, 'Ã©')")
	c := openIn(t, s, db)
	got, msgs := valuesOf(t, c, "SELECT v, 7 FROM b")
	if fmt.Sprint(got) != fmt.Sprint([][]engine.Value{{{Text: "Ã©", Size: 4}, {Text: "7", Size: 1}}}) || len(msgs) != 0 {
		t.Errorf("under utf8mb4: %+v %q", got, msgs)
	}
	for _, set := range []struct{ statement, name string }{
		{"SET character_set_results = latin1", "latin1"},
		{"SET NAMES utf8mb3", "utf8mb3"},
		{"SET character_set_results = NULL", "NULL"},
		{"SET character_set_results = binary", "binary"},
	} {
		result(t, c, set.statement)
		got, msgs := valuesOf(t, c, "SELECT v FROM b")
		want := "the session's character_set_results is " + set.name + "; values are shown as bytes until it is utf8mb4 again"
		if len(got) != 1 || len(got[0]) != 1 || !got[0][0].Binary || strings.Join(msgs, "|") != want {
			t.Errorf("after %s: %+v %q", set.statement, got, msgs)
		}
		result(t, c, "SET NAMES utf8mb4")
	}
	if got, msgs := valuesOf(t, c, "SELECT v FROM b"); fmt.Sprint(got) != fmt.Sprint([][]engine.Value{{{Text: "Ã©", Size: 4}}}) || len(msgs) != 0 {
		t.Errorf("back under utf8mb4: %+v %q", got, msgs)
	}

	// The setting changed inside a statement is seen after it.
	result(t, c, "CREATE PROCEDURE p() BEGIN SELECT v FROM b; SET character_set_results = latin1; SELECT v FROM b; END")
	got, msgs = valuesOf(t, c, "CALL p()")
	late := "the session's character_set_results became latin1 while the statement ran; values of the statement that were " +
		"shown as text may have been sent in that set and be wrong. Values are shown as bytes until it is utf8mb4 again"
	if len(got) != 2 || fmt.Sprint(got[0]) != fmt.Sprint([]engine.Value{{Text: "Ã©", Size: 4}}) || strings.Join(msgs, "|") != late {
		t.Errorf("a procedure that changes the setting: %+v %q", got, msgs)
	}
	// What the known limit is: the second result's value came in latin1 and
	// was read as the UTF-8 text "é".
	t.Logf("the procedure's second result, before the late message: %+v", got[1])
	if got, _ := valuesOf(t, c, "SELECT v FROM b"); len(got) != 1 || !got[0][0].Binary {
		t.Errorf("after the procedure: %+v", got)
	}
	result(t, c, "SET NAMES utf8mb4")
}

// TestAKillOfAnIdleConnectionReachesNothing proves what Stop rests on where
// the statement ends between the process list's look and the KILL: a KILL
// QUERY ID of the last query id of a connection that is now idle has no effect
// on that connection's next statement.
func TestAKillOfAnIdleConnectionReachesNothing(t *testing.T) {
	const db = "cdmtest_fix4e_my_l5"
	s := throwaway(t, db)
	c := openIn(t, s, db)
	admin := openIn(t, s, db)
	result(t, c, "SELECT 1")
	ids := result(t, admin, fmt.Sprintf("SELECT QUERY_ID FROM information_schema.PROCESSLIST WHERE ID = %d AND COMMAND = 'Sleep'", c.id))
	if len(ids) != 1 || len(ids[0]) != 1 {
		t.Fatalf("the idle console's query id: %v", ids)
	}
	_, _, err := outcomeOf(admin, splitOne(t, admin, "KILL QUERY ID "+ids[0][0]))
	t.Logf("KILL QUERY ID %s of the idle connection: %v", ids[0][0], err)
	if got := result(t, c, "SELECT SLEEP(1)"); got[0][0] != "0" {
		t.Errorf("the idle connection's next statement: %v, want 0 (not interrupted)", got)
	}
}
