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

// The tests in this file prove on the lab's engine what the second independent
// review of 4 December 2026 found, and what was built after it.

// openIn opens a console in a database for the test.
func openIn(t *testing.T, s engine.Session, db string) *console {
	t.Helper()
	c, err := s.Console(context.Background(), engine.Path{db})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c.(*console)
}

// TestExecutedCommentsPairAsTheServerPairsThem: for each text, the server's
// answer to the text is the server's answer to the text as this file reads it
// (its tokens, without the markers of executed comments). The second review's
// C2 rested on a reading that counted nested openers, which the server does not.
func TestExecutedCommentsPairAsTheServerPairsThem(t *testing.T) {
	const db = "cdmtest_fix2_my_pairs"
	s := throwaway(t, db)
	c := openIn(t, s, db)
	ctx := context.Background()
	// server returns the text's one value as the server computes it, or the
	// error it gives.
	server := func(text string) string {
		var v string
		if err := c.p.conn.QueryRowContext(ctx, text).Scan(&v); err != nil {
			return "error: " + err.Error()
		}
		return v
	}
	ours := func(text string) string {
		var parts []string
		for _, tok := range whole(text, c.mode) {
			if tok.kind != tokMarker {
				parts = append(parts, text[tok.start:tok.end])
			}
		}
		return strings.Join(parts, " ")
	}
	for _, cs := range []struct {
		text, want string
		nested     bool
	}{
		{"SELECT 2 /*! /*! */ */* + 5 */ 3", "6", true},
		{"SELECT 2 /*!/*!*/*/* + 5 */ 3", "6", true},
		{"SELECT 2 /*! + 1 /*! + 5 */ * 3", "18", true},
		{"SELECT 2 /*! + 1 /* c */ + 1 */", "4", false},
		{"SELECT 2 /* /*! */ + 1", "3", false},
		{"SELECT 2 /*! + 1 /* x */ * 3 */ + 1", "6", false},
		{"SELECT 2 /*! + 1 /* /*! */ * 3 */ + 1", "6", false},
		{"SELECT 1 /*!*/ + 1", "2", false},
		{"SELECT 1 /*!*/ + /*!*/ 1 /*! */", "2", false},
	} {
		if got := server(cs.text); got != cs.want {
			t.Errorf("%q: the server gives %s, want %s", cs.text, got, cs.want)
		}
		if got := server(ours(cs.text)); got != cs.want {
			t.Errorf("%q read as %q gives %s, the server %s", cs.text, ours(cs.text), got, cs.want)
		}
		st, _ := c.Split(cs.text)
		if len(st) != 1 || (cs.nested != (st[0].Effect == engine.EffectUnknown)) {
			t.Errorf("%q: %+v", cs.text, st)
		}
	}
	// Versioned executed comments, alone or mixed with plain ones: the
	// server's own rules, recorded here, and every one asks.
	for text, want := range map[string]string{
		"SELECT 2 /*!99999 + 1 /* x */ + 1 */ + 1":      "3",
		"SELECT 2 /*!99999 + 1 /*! + 5 */ + 1 */ + 1":   "3",
		"SELECT 2 /*! + 1 /*!99999 + 5 */ + 1 */":       "4",
		"SELECT 2 /*!100000 + 1 */":                     "3",
		"SELECT 2 /*M!100000 + 1 */":                    "3",
		"SELECT 2 /*M!999999 + 1 */":                    "2",
		"SELECT 2 /*!50700 + 1 */ + 1":                  "3",
		"SELECT 2 /*!99999 + 1 /* x /* y */ + 7 */ + 1": "3",
	} {
		if got := server(text); got != want {
			t.Errorf("%q: the server gives %s, recorded %s", text, got, want)
		}
		if st, _ := c.Split(text); len(st) != 1 || st[0].Effect != engine.EffectUnknown {
			t.Errorf("%q: %+v", text, st)
		}
	}
}

// TestTheSecondReviewsInputsChangeNothing: each input asks, and Run with the
// class the code gave it before (which did not ask) refuses it; the data stand.
func TestTheSecondReviewsInputsChangeNothing(t *testing.T) {
	const db = "cdmtest_fix2_my_inputs"
	s := throwaway(t, db)
	c := openIn(t, s, db)
	result(t, c, "CREATE TABLE t (id int PRIMARY KEY, a int, c varchar(20))")
	result(t, c, "INSERT INTO t VALUES (1, 1, 'a'), (2, 2, 'b'), (3, 3, 'c')")
	result(t, c, "CREATE EVENT e ON SCHEDULE AT CURRENT_TIMESTAMP + INTERVAL 1 YEAR DO SELECT 1")
	state := func() string {
		t.Helper()
		got := result(t, c, "SELECT CONCAT_WS(';', (SELECT GROUP_CONCAT(id, ':', a, c ORDER BY id) FROM t), "+
			"(SELECT COUNT(*) FROM information_schema.EVENTS WHERE EVENT_SCHEMA = '"+db+"'), "+
			"(SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = '"+db+"'))")
		return got[0][0]
	}
	before := state()
	if before != "1:1a,2:2b,3:3c;1;1" {
		t.Fatalf("the fixture: %s", before)
	}
	for _, in := range []struct {
		finding, text string
		old           engine.Effect
	}{
		{"C2", "UPDATE t SET a = 9 /*! /*! */ */* WHERE id = 1 */ 1", engine.EffectWrite},
		{"C2", "UPDATE t SET a = 9 /*!/*!*/*/* WHERE id = 1 */ 1", engine.EffectWrite},
		{"C2", "DELETE FROM t ORDER BY id /*! /*! */ */* WHERE id = 1 */ 1", engine.EffectWrite},
		{"H3", "ALTER EVENT e ON SCHEDULE AT CURRENT_TIMESTAMP ON COMPLETION PRESERVE ENABLE DO DELETE FROM t", engine.EffectStructure},
		{"L1", "CREATE DEFINER = function@localhost EVENT e2 ON SCHEDULE AT CURRENT_TIMESTAMP DO DELETE FROM t", engine.EffectStructure},
		{"L4", "CREATE TABLE f (a int) ENGINE=FEDERATED CONNECTION='mysql://cdmtest@127.0.0.1:1/d/t'", engine.EffectStructure},
		{"first review", "PREPARE s FROM 'DROP TABLE t'", engine.EffectSession},
		{"first review", "SET STATEMENT max_statement_time = 1 FOR DELETE FROM t", engine.EffectDestructive},
	} {
		st, _ := c.Split(in.text)
		if len(st) != 1 || (st[0].Effect != engine.EffectUnknown && st[0].Effect != engine.EffectDestructive) {
			t.Errorf("%s: %q splits into %+v: it would run without asking", in.finding, in.text, st)
		}
		_, _, err := outcomeOf(c, engine.Statement{Text: in.text, Effect: in.old})
		if engine.CodeOf(err) != engine.CodeStatement {
			t.Errorf("%s: run as %d: %v, want code %q", in.finding, in.old, err, engine.CodeStatement)
		}
		if got := state(); got != before {
			t.Fatalf("%s: after %q the data are %s", in.finding, in.text, got)
		}
	}
}

// TestWarningsComeAfterTheirRowsAndAreBounded: the warnings of a statement that
// returns rows come as a result of their own after the rows; at most 100 are
// kept, and one last message counts those left out, by the server or here.
func TestWarningsComeAfterTheirRowsAndAreBounded(t *testing.T) {
	const db = "cdmtest_fix2_my_warnings"
	s := throwaway(t, db)
	c := openIn(t, s, db)
	ctx := context.Background()
	type got struct {
		rows     int
		hasRows  bool
		affected int64
		messages []string
	}
	results := func(text string) []got {
		t.Helper()
		st, _ := c.Split(text)
		if len(st) != 1 {
			t.Fatalf("%q: %+v", text, st)
		}
		out, err := c.Run(ctx, st[0], conformance.Limits)
		if err != nil {
			t.Fatal(err)
		}
		defer out.Close()
		var all []got
		for {
			r, err := out.Next(ctx)
			if errors.Is(err, io.EOF) {
				return all
			}
			if err != nil {
				t.Fatalf("%q: %v", text, err)
			}
			g := got{hasRows: r.Rows != nil, affected: r.Affected, messages: r.Messages}
			if r.Rows != nil {
				for r.Rows.Next(ctx) {
					g.rows++
				}
				_ = r.Rows.Close()
			}
			all = append(all, g)
		}
	}
	const query = "SELECT CAST(CONCAT('x', seq) AS SIGNED) FROM seq_1_to_150"
	for limit, want := range map[int]string{200: "50 more messages of the engine were left out", 64: "86 more messages of the engine were left out"} {
		result(t, c, fmt.Sprintf("SET SESSION max_error_count = %d", limit))
		all := results(query)
		if len(all) != 2 || all[0].rows != 150 || len(all[0].messages) != 0 || all[1].hasRows || all[1].affected != -1 {
			t.Fatalf("max_error_count %d: %+v", limit, all)
		}
		m := all[1].messages
		kept := min(limit, 100)
		if len(m) != kept+1 || m[len(m)-1] != want || !strings.HasPrefix(m[0], "Warning 1292: ") {
			t.Errorf("max_error_count %d: %d messages, the last %q", limit, len(m), m[len(m)-1])
		}
	}
	// Nothing is left for the next statement.
	if all := results("SELECT 1"); len(all) != 1 || len(all[0].messages) != 0 {
		t.Errorf("the next statement: %+v", all)
	}
}

// TestBytesThatAreNotUTF8AreMarked: a value whose bytes are not UTF-8 comes as
// binary with its size. A latin1 column is converted by the server to the
// connection's utf8mb4 and comes as text; with character_set_results set to
// latin1 by the person, the same value arrives as its latin1 bytes.
func TestBytesThatAreNotUTF8AreMarked(t *testing.T) {
	const db = "cdmtest_fix2_my_bytes"
	s := throwaway(t, db)
	c := openIn(t, s, db)
	ctx := context.Background()
	result(t, c, "CREATE TABLE b (id int PRIMARY KEY, l varchar(20) CHARACTER SET latin1, v varbinary(20))")
	result(t, c, "INSERT INTO b VALUES (1, x'FF41', x'FF41'), (2, 'plain', 'plain')")
	values := func(text string) []engine.Value {
		t.Helper()
		st, _ := c.Split(text)
		out, err := c.Run(ctx, st[0], conformance.Limits)
		if err != nil {
			t.Fatal(err)
		}
		defer out.Close()
		r, err := out.Next(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var got []engine.Value
		for r.Rows.Next(ctx) {
			got = append(got, r.Rows.Row()...)
		}
		_ = r.Rows.Close()
		return got
	}
	want := []engine.Value{{Text: "ÿA", Size: 3}, {Binary: true, Size: 2}, {Text: "plain", Size: 5}, {Binary: true, Size: 5}}
	if got := values("SELECT l, v FROM b ORDER BY id"); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("under utf8mb4: %+v, want %+v", got, want)
	}
	// With character_set_results latin1 the column stays a text column and
	// its value arrives as the latin1 bytes FF 41. Every value of the result
	// comes as binary then, also one whose bytes are valid UTF-8 (the fourth
	// review's M4).
	result(t, c, "SET character_set_results = latin1")
	want = []engine.Value{{Binary: true, Size: 2}, {Binary: true, Size: 2}, {Binary: true, Size: 5}, {Binary: true, Size: 5}}
	if got := values("SELECT l, v FROM b ORDER BY id"); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("with character_set_results latin1: %+v, want %+v", got, want)
	}
	// With binary every column is reported as binary.
	result(t, c, "SET character_set_results = binary")
	want = []engine.Value{{Binary: true, Size: 2}, {Binary: true, Size: 2}, {Binary: true, Size: 5}, {Binary: true, Size: 5}}
	if got := values("SELECT l, v FROM b ORDER BY id"); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("with character_set_results binary: %+v, want %+v", got, want)
	}
	result(t, c, "SET character_set_results = utf8mb4")

	rows, err := s.Read(ctx, engine.ReadRequest{Relation: engine.Ref{Path: engine.Path{db}, Kind: engine.KindTable, Name: "b"},
		Columns: []string{"l", "v"}, Limits: conformance.Limits})
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []engine.Value
	for rows.Next(ctx) {
		got = append(got, rows.Row()...)
	}
	want = []engine.Value{{Text: "ÿA", Size: 3}, {Binary: true, Size: 2}, {Text: "plain", Size: 5}, {Binary: true, Size: 5}}
	if fmt.Sprint(got) != fmt.Sprint(want) || rows.Err() != nil {
		t.Errorf("a read: %+v %v, want %+v", got, rows.Err(), want)
	}
}
