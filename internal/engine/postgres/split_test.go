package postgres

import (
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// TestStatementsEndWhereTheServerEndsThem holds the reviewer's inputs of
// 4 December 2026 (C1, C2) and the forms of "Lexical Structure" read again
// against scan.l.
func TestStatementsEndWhereTheServerEndsThem(t *testing.T) {
	scsOff := reading{backslashes: true}
	cases := []struct {
		name   string
		script string
		r      reading
		want   []string
	}{
		{"C1: a comment ends at a carriage return", "SELECT 1 --\r; DELETE FROM t; SELECT 2\n, 3", reading{},
			[]string{"SELECT 1", "DELETE FROM t", "SELECT 2\n, 3"}},
		{"C2: CASE as a label in a body", "CREATE FUNCTION f() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 1 AS case; END; DROP TABLE t;", reading{},
			[]string{"CREATE FUNCTION f() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 1 AS case; END", "DROP TABLE t"}},
		{"C2: begin atomic as names", "CREATE VIEW v AS SELECT s.begin atomic FROM (SELECT 1 AS begin) s; DROP TABLE t;", reading{},
			[]string{"CREATE VIEW v AS SELECT s.begin atomic FROM (SELECT 1 AS begin) s", "DROP TABLE t"}},
		{"END as a bare label in a body", "CREATE FUNCTION f() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 1 end; END; SELECT 3", reading{},
			[]string{"CREATE FUNCTION f() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 1 end; END", "SELECT 3"}},
		{"an empty body", "CREATE OR REPLACE PROCEDURE p() BEGIN ATOMIC END; SELECT 3", reading{},
			[]string{"CREATE OR REPLACE PROCEDURE p() BEGIN ATOMIC END", "SELECT 3"}},
		{"CASE in a body", "CREATE FUNCTION f() RETURNS int BEGIN ATOMIC SELECT CASE WHEN true THEN 1 END; END; SELECT 3", reading{},
			[]string{"CREATE FUNCTION f() RETURNS int BEGIN ATOMIC SELECT CASE WHEN true THEN 1 END; END", "SELECT 3"}},
		{"BEGIN ATOMIC outside a routine", "SELECT 1 AS begin, atomic FROM x; SELECT 2", reading{},
			[]string{"SELECT 1 AS begin, atomic FROM x", "SELECT 2"}},
		{"an E string continued over a line break keeps its escapes", "SELECT E'x'\n'\\'; SELECT 2'; SELECT 3", reading{},
			[]string{"SELECT E'x'\n'\\'; SELECT 2'", "SELECT 3"}},
		{"a continuation needs a line break", "SELECT E'x' '\\'; SELECT 2", reading{},
			[]string{"SELECT E'x' '\\'", "SELECT 2"}},
		{"a continuation after a comment", "SELECT E'x' -- c\n'\\'; SELECT 2'; SELECT 3", reading{},
			[]string{"SELECT E'x' -- c\n'\\'; SELECT 2'", "SELECT 3"}},
		{"B and X strings take no escapes", `SELECT X'41\'; SELECT B'1\'; SELECT 2`, scsOff,
			[]string{`SELECT X'41\'`, `SELECT B'1\'`, "SELECT 2"}},
		{"nor a doubled quote", `SELECT X'41''; SELECT 2'; SELECT 3`, reading{},
			[]string{`SELECT X'41''; SELECT 2'`, "SELECT 3"}},
		{"U& strings take no backslash escapes", `SELECT U&'a\'; SELECT 2`, scsOff,
			[]string{`SELECT U&'a\'`, "SELECT 2"}},
		{"N strings are plain strings", `SELECT N'a\'; SELECT 2'; SELECT 3`, scsOff,
			[]string{`SELECT N'a\'; SELECT 2'`, "SELECT 3"}},
		{"a word ending in E is not a prefix", `SELECT xe'a\'; SELECT 2`, reading{},
			[]string{`SELECT xe'a\'`, "SELECT 2"}},
		{"a dollar quote right after a number", "SELECT 1$a$; DROP TABLE t; $a$; SELECT 2", reading{},
			[]string{"SELECT 1$a$; DROP TABLE t; $a$", "SELECT 2"}},
		{"a vertical tab is white space", "SELECT\v1; SELECT 2", reading{}, []string{"SELECT\v1", "SELECT 2"}},
	}
	for _, c := range cases {
		var got []string
		for _, st := range split(c.script, c.r) {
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

// TestTheReviewersInputsAsk: each input that lost rows or columns with no
// window, and more of the same kinds.
func TestTheReviewersInputsAsk(t *testing.T) {
	cases := map[string]engine.Effect{
		// C1, C2: the statements after the cut.
		"DELETE FROM t": engine.EffectDestructive,
		"CREATE FUNCTION f() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 1 AS case; END": engine.EffectStructure,
		// A semicolon that ends nothing for this file is doubt.
		"SELECT (1; DROP TABLE t":                                     engine.EffectUnknown,
		"CREATE RULE r AS ON INSERT TO t DO (SELECT 1; SELECT 2)":     engine.EffectStructure,
		"CREATE FUNCTION f() RETURNS int BEGIN ATOMIC SELECT (1; END": engine.EffectUnknown,
		// C3.
		"UPDATE t SET a = 9 RETURNING a AS where":              engine.EffectDestructive,
		"DELETE FROM t RETURNING 1 AS where":                   engine.EffectDestructive,
		"UPDATE t SET a = t.where":                             engine.EffectDestructive,
		"DELETE FROM t WHERE":                                  engine.EffectDestructive,
		"UPDATE t SET a = 9 WHERE id = 1 RETURNING a AS where": engine.EffectWrite,
		// The continued E string hides the WHERE: the server changed every
		// row (checked on the lab's 17.12).
		"UPDATE t SET n = E'x'\n'\\' WHERE id = 1 --'": engine.EffectDestructive,
		"UPDATE t SET n = 'x'\n'\\' WHERE id = 1 --'":  engine.EffectWrite,
		// H3, ALTER SYSTEM.
		"ALTER TABLE t ALTER COLUMN a TYPE int USING 0":  engine.EffectDestructive,
		"ALTER TABLE t ALTER COLUMN c TYPE int":          engine.EffectDestructive,
		"ALTER TABLE t ALTER COLUMN c SET DATA TYPE int": engine.EffectDestructive,
		"ALTER SYSTEM SET work_mem = '1MB'":              engine.EffectUnknown,
		"ALTER TABLE t ADD COLUMN c int":                 engine.EffectStructure,
		// M1.
		"SELECT lo_unlink(oid) FROM pg_largeobject_metadata":                 engine.EffectUnknown,
		"SELECT pg_terminate_backend(pid) FROM pg_stat_activity":             engine.EffectUnknown,
		"SELECT dblink_exec('db', 'DELETE FROM t')":                          engine.EffectUnknown,
		"SELECT lo_truncate(1, 0)":                                           engine.EffectUnknown,
		"SELECT lo_put(1, 0, 'x')":                                           engine.EffectUnknown,
		"SELECT pg_drop_replication_slot('s')":                               engine.EffectUnknown,
		"SELECT pg_catalog.lo_unlink(1)":                                     engine.EffectUnknown,
		`SELECT "lo_unlink"(1)`:                                              engine.EffectUnknown,
		`SELECT U&"lo_unlink"(1)`:                                            engine.EffectUnknown,
		"SELECT * FROM query_to_xml('select lo_unlink(1)', true, false, '')": engine.EffectUnknown,
		"INSERT INTO t SELECT pg_terminate_backend(1)":                       engine.EffectUnknown,
		"SELECT setval('s', 1)":                                              engine.EffectWrite,
		"SELECT nextval('s')":                                                engine.EffectWrite,
		"SELECT lo_create(0)":                                                engine.EffectWrite,
		"SELECT pg_notify('c', 'x')":                                         engine.EffectWrite,
		"SELECT set_config('search_path', 'x', false)":                       engine.EffectSession,
		"SELECT pg_advisory_lock(1)":                                         engine.EffectSession,
		"SELECT pg_advisory_lock(1), nextval('s')":                           engine.EffectWrite,
		"SELECT lo_unlink":                                                   engine.EffectRead,
		"SELECT 'lo_unlink(1)'":                                              engine.EffectRead,
		// L2.
		"ROLLBACK PREPARED 'x'":                    engine.EffectUnknown,
		"COMMIT PREPARED 'x'":                      engine.EffectUnknown,
		"PREPARE TRANSACTION 'x'":                  engine.EffectUnknown,
		"ROLLBACK":                                 engine.EffectTransaction,
		"REFRESH MATERIALIZED VIEW v WITH NO DATA": engine.EffectDestructive,
		"REFRESH MATERIALIZED VIEW v":              engine.EffectStructure,
		"DISCARD ALL":                              engine.EffectUnknown,
		"DISCARD TEMP":                             engine.EffectUnknown,
		"DISCARD TEMPORARY":                        engine.EffectUnknown,
		"DISCARD PLANS":                            engine.EffectSession,
		// Text the server cannot take as it is.
		"UPDATE t SET a = 9 \x00 WHERE id = 1": engine.EffectUnknown,
		"UPDATE t SET a = '\xff' WHERE id = 1": engine.EffectUnknown,
		"UPDATE t SET a = 'x WHERE id = 1":     engine.EffectUnknown,
		"UPDATE t SET a = $$x WHERE id = 1":    engine.EffectUnknown,
	}
	for text, want := range cases {
		st := split(text, reading{})
		if len(st) != 1 || st[0].Effect != want {
			t.Errorf("%q: %+v, want effect %d", text, st, want)
		}
	}
	// Under an encoding other than UTF8 nothing is told.
	for _, text := range []string{"SELECT 1", `UPDATE t SET n = E'Ã\', a = 0 --' WHERE id = 1`} {
		if st := split(text, reading{foreign: true}); len(st) != 1 || st[0].Effect != engine.EffectUnknown {
			t.Errorf("%q under SJIS: %+v", text, st)
		}
	}
}

// TestRunReadsTheTextAgain: the reviewer's C6 script and the encoding case are
// split under the settings before the script ran; the statement after the
// setting is refused by the check Run makes under the new settings.
func TestRunReadsTheTextAgain(t *testing.T) {
	cases := []struct {
		script      string
		before, now reading
	}{
		// The reviewer's script: its second statement ends inside a string
		// as read before the setting, and asks already.
		{`SET standard_conforming_strings = off; UPDATE t SET n = 'x\' WHERE id = 1 '`, reading{}, reading{backslashes: true}},
		{`SET standard_conforming_strings = off; UPDATE t SET n = 'x\' WHERE id = 1 --'`, reading{}, reading{backslashes: true}},
		{`SET client_encoding = 'SJIS'; UPDATE t SET n = E'Ã\', a = 0 --' WHERE id = 1`, reading{}, reading{foreign: true}},
	}
	for _, c := range cases {
		st := split(c.script, c.before)
		if len(st) != 2 || st[0].Effect != engine.EffectSession {
			t.Fatalf("%q splits into %+v", c.script, st)
		}
		if err := check(st[1], c.before); err != nil {
			t.Errorf("%q: refused under the settings it was split by: %v", st[1].Text, err)
		}
		if err := check(st[1], c.now); engine.CodeOf(err) != engine.CodeStatement {
			t.Errorf("%q: under the new settings %v, want code %q", st[1].Text, err, engine.CodeStatement)
		}
	}
	for _, stmt := range []engine.Statement{
		{Text: "SELECT 1; SELECT 2", Effect: engine.EffectRead},
		{Text: "SELECT 1; SELECT 2", Effect: engine.EffectUnknown},
		{Text: "DROP TABLE t", Effect: engine.EffectRead},
		{Text: "", Effect: engine.EffectUnknown},
		{Text: " SELECT 1", Effect: engine.EffectRead},
		{Text: "SELECT 1;", Effect: engine.EffectRead},
		{Text: "SELECT $1", Effect: engine.EffectRead},
		{Text: "SELECT 1 \x00", Effect: engine.EffectUnknown},
		{Text: "COPY t FROM STDIN", Effect: engine.EffectUnknown},
		{Text: "COPY (SELECT 1) TO stdout", Effect: engine.EffectUnknown},
	} {
		if err := check(stmt, reading{}); engine.CodeOf(err) != engine.CodeStatement {
			t.Errorf("%+v: %v, want code %q", stmt, err, engine.CodeStatement)
		}
	}
	if err := check(engine.Statement{Text: "COPY t FROM '/tmp/x'", Effect: engine.EffectUnknown}, reading{}); err != nil {
		t.Errorf("COPY from a file of the server: %v", err)
	}
}

// TestSplitCostsItsLength: a megabyte of script splits in well under two
// seconds.
func TestSplitCostsItsLength(t *testing.T) {
	const size = 1 << 20
	for name, script := range map[string]string{
		"many statements":    strings.Repeat("SELECT 1; ", size/10),
		"a long body":        "CREATE FUNCTION f() RETURNS int BEGIN ATOMIC " + strings.Repeat("SELECT 1; ", size/10) + "END",
		"many dollar quotes": strings.Repeat("SELECT $a$x$a$; ", size/16),
		"continued strings":  "SELECT " + strings.Repeat("E'x'\n", size/5),
	} {
		start := time.Now()
		st := split(script, reading{})
		if took := time.Since(start); took > 2*time.Second/4 {
			t.Errorf("%s: %d bytes took %v", name, len(script), took)
		}
		if len(st) > 0 {
			start = time.Now()
			_ = check(st[len(st)-1], reading{})
			if took := time.Since(start); took > 2*time.Second/4 {
				t.Errorf("%s: the check took %v", name, took)
			}
		}
	}
}

// TestSplitNeverLosesItsPlace splits random scripts made of the pieces the
// lexer cares about and checks that nothing panics and that every statement
// points at its own text, in order, without overlap.
func TestSplitNeverLosesItsPlace(t *testing.T) {
	pieces := []string{"SELECT", " ", "\n", "\r", "'", `"`, "E'", "B'", "X'", "U&'", `U&"`, "\\", ";", "(", ")",
		"--", "/*", "*/", "$$", "$a$", "$1", "1", "BEGIN", "ATOMIC", "END", "CASE", "AS", ".", "WHERE", "x", "\x00",
		"é", "CREATE FUNCTION f() ", "COPY ", "STDIN", "lo_unlink(", "\v"}
	r := rand.New(rand.NewSource(20261204))
	for round := 0; round < 20000; round++ {
		var b strings.Builder
		for n := r.Intn(30); n > 0; n-- {
			b.WriteString(pieces[r.Intn(len(pieces))])
		}
		script := b.String()
		rd := reading{backslashes: round%2 == 0}
		last := 0
		for _, st := range split(script, rd) {
			if st.Offset < last || st.Offset+len(st.Text) > len(script) || script[st.Offset:st.Offset+len(st.Text)] != st.Text || st.Text == "" {
				t.Fatalf("%q: statement %+v is out of place", script, st)
			}
			last = st.Offset + len(st.Text)
			if err := check(st, rd); err != nil && st.Effect != engine.EffectUnknown && !strings.Contains(err.Error(), "parameter") &&
				!strings.Contains(err.Error(), "COPY") {
				t.Fatalf("%q: a statement of the split is refused under the same settings: %v", st.Text, err)
			}
		}
	}
}
