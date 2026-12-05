package postgres

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// The tests in this file prove on the lab's engine what the third independent
// review of 4 December 2026 found, and what was built after it.

// TestAFunctionThatRunsAQueryAsks proves the third review's H1 closed: crosstab
// ran a query that removed a large object, though it runs its query read-only,
// and so does connectby, which builds its query from its arguments. Each asks,
// Run as the read it was classed before refuses it and the large object stays;
// run as what it is, after the person's confirmation, the large object is
// gone, so the test proves something.
func TestAFunctionThatRunsAQueryAsks(t *testing.T) {
	_, c := throwaway(t, "cdmtest_fix3_pg_h1")
	must(t, c, "CREATE EXTENSION tablefunc")
	must(t, c, "SELECT lo_create(424242)")
	must(t, c, "SELECT lo_create(424243)")
	exists := func(oid string) string {
		return must(t, c, "SELECT count(*) FROM pg_largeobject_metadata WHERE oid = "+oid)[0]
	}
	inputs := []struct{ text, oid string }{
		{"SELECT * FROM crosstab('SELECT lo_unlink(424242)::text, 1::text, 1::text') AS c(a text, b text)", "424242"},
		{"SELECT * FROM connectby('(SELECT 1 AS id, 0 AS parent, CASE WHEN EXISTS (SELECT FROM pg_largeobject_metadata " +
			"WHERE oid = 424243) THEN lo_unlink(424243) END AS z) s', 'id', 'parent', '0', 0) AS c(k int, p int, l int)", "424243"},
	}
	for _, in := range inputs {
		st := split1(t, c, in.text)
		if st.Effect != engine.EffectUnknown {
			t.Errorf("%q is classed %d: it would run without asking", in.text, st.Effect)
		}
		if _, _, _, err := outcomeOf(c, engine.Statement{Text: in.text, Effect: engine.EffectRead}); engine.CodeOf(err) != engine.CodeStatement {
			t.Errorf("%q run as a read: %v, want code %q", in.text, err, engine.CodeStatement)
		}
		if got := exists(in.oid); got != "1" {
			t.Fatalf("after %q was refused the large object %s is gone", in.text, in.oid)
		}
	}
	for _, in := range inputs {
		if _, _, _, err := outcomeOf(c, split1(t, c, in.text)); err != nil {
			t.Fatalf("%q run as what it is: %v", in.text, err)
		}
		if got := exists(in.oid); got != "0" {
			t.Errorf("run as what it is, %q left the large object %s: the test proves nothing", in.text, in.oid)
		}
	}
}

// TestAnExplainOptionThatIsNotAPlainWordAsks proves the third review's L1
// closed: a quoted option name is the option ANALYZE for the server, which then
// runs the statement and makes the table. Each asks, Run as a read refuses it
// and no table is made; run as what it is, the table is there. EXPLAIN without
// ANALYZE of a SELECT INTO stays a read and makes nothing.
func TestAnExplainOptionThatIsNotAPlainWordAsks(t *testing.T) {
	_, c := throwaway(t, "cdmtest_fix3_pg_l1")
	tables := func() string {
		return must(t, c, "SELECT count(*) FROM pg_class WHERE relname IN ('t1', 't2', 't3')")[0]
	}
	if st := split1(t, c, "EXPLAIN SELECT 1 INTO t3"); st.Effect != engine.EffectRead {
		t.Errorf("EXPLAIN of a SELECT INTO is %d", st.Effect)
	}
	must(t, c, "EXPLAIN SELECT 1 INTO t3")
	must(t, c, "EXPLAIN (FORMAT JSON, COSTS off, BUFFERS) SELECT 1 INTO t3")
	inputs := []string{`EXPLAIN ("analyze") SELECT 1 INTO t1`, `EXPLAIN (U&"analyze", costs off) CREATE TABLE t2 AS SELECT 1`}
	for _, text := range inputs {
		st := split1(t, c, text)
		if st.Effect != engine.EffectUnknown {
			t.Errorf("%q is classed %d: it would run without asking", text, st.Effect)
		}
		if _, _, _, err := outcomeOf(c, engine.Statement{Text: text, Effect: engine.EffectRead}); engine.CodeOf(err) != engine.CodeStatement {
			t.Errorf("%q run as a read: %v, want code %q", text, err, engine.CodeStatement)
		}
	}
	if got := tables(); got != "0" {
		t.Fatalf("after the refused runs and the plain EXPLAINs %s tables were made", got)
	}
	for i, text := range inputs {
		if _, _, _, err := outcomeOf(c, split1(t, c, text)); err != nil {
			t.Fatalf("%q run as what it is: %v", text, err)
		}
		if got := tables(); got != fmt.Sprint(i+1) {
			t.Errorf("run as what it is, %q left %s tables: the test proves nothing", text, got)
		}
	}
}

// TestACursorOfTheSessionRunsWithoutAsking: DECLARE of a query that only reads,
// FETCH, MOVE and CLOSE are session statements and run as classed; a cursor of
// a query that acts asks.
func TestACursorOfTheSessionRunsWithoutAsking(t *testing.T) {
	_, c := throwaway(t, "cdmtest_fix3_pg_cursor")
	must(t, c, "CREATE TABLE t AS SELECT generate_series(1, 10) AS n")
	for _, f := range []struct {
		text  string
		class engine.Effect
		cells string
	}{
		{"BEGIN", engine.EffectTransaction, ""},
		{"DECLARE c SCROLL CURSOR FOR SELECT n FROM t ORDER BY n", engine.EffectSession, ""},
		{"FETCH 2 FROM c", engine.EffectSession, "1 2"},
		{"MOVE FORWARD 3 IN c", engine.EffectSession, ""},
		{"FETCH NEXT FROM c", engine.EffectSession, "6"},
		{"FETCH ABSOLUTE -1 FROM c", engine.EffectSession, "10"},
		{"CLOSE c", engine.EffectSession, ""},
		{"DECLARE d CURSOR WITH HOLD FOR SELECT count(*) FROM t", engine.EffectSession, ""},
		{"COMMIT", engine.EffectTransaction, ""},
		{"FETCH ALL IN d", engine.EffectSession, "10"},
		{"CLOSE ALL", engine.EffectSession, ""},
	} {
		st := split1(t, c, f.text)
		if st.Effect != f.class {
			t.Errorf("%q is %d, want %d", f.text, st.Effect, f.class)
		}
		cells, _, _, err := outcomeOf(c, st)
		if err != nil {
			t.Fatalf("%q: %v", f.text, err)
		}
		if got := strings.Join(cells, " "); got != f.cells {
			t.Errorf("%q gave %q, want %q", f.text, got, f.cells)
		}
	}
	if st := split1(t, c, "DECLARE e CURSOR FOR SELECT lo_unlink(1)"); st.Effect != engine.EffectUnknown {
		t.Errorf("a cursor of a query that removes a large object is %d", st.Effect)
	}
}

// TestStopNamesTheStatement is the third review's M1 on this engine: a
// statement is listed and ends, the same connection starts an UPDATE of
// 300,000 rows, and stopping the first statement's ID does not cancel it.
func TestStopNamesTheStatement(t *testing.T) {
	s, c := throwaway(t, "cdmtest_fix3_pg_m1")
	must(t, c, "CREATE TABLE t AS SELECT n AS id, 0 AS n FROM generate_series(1, 300000) n")
	ctx := context.Background()
	find := func(text string) string {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			list, err := s.Activity(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range list.Entries {
				if a.Own && strings.HasPrefix(a.Statement, text) {
					return a.ID
				}
			}
		}
		t.Fatalf("%q was never listed", text)
		return ""
	}
	done := make(chan error, 1)
	go func() { _, _, _, err := outcomeOf(c, split1(t, c, "SELECT pg_sleep(2)")); done <- err }()
	old := find("SELECT pg_sleep(2)")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	const update = "UPDATE t SET n = n + 1 WHERE id > 0"
	go func() { _, _, _, err := outcomeOf(c, split1(t, c, update)); done <- err }()
	now := find(update)
	err := s.Stop(ctx, old)
	select {
	case <-done:
		t.Fatal("the UPDATE had ended before the stop: the test proves nothing")
	default:
	}
	if engine.CodeOf(err) != engine.CodeNotFound {
		t.Errorf("stopping %s while %s runs: %v, want code %q", old, now, err, engine.CodeNotFound)
	}
	if err := <-done; err != nil {
		t.Errorf("the UPDATE ended with %v", err)
	}
	if got := must(t, c, "SELECT count(*) FROM t WHERE n = 1")[0]; got != "300000" {
		t.Errorf("%s rows were updated, want 300000", got)
	}
	for _, bad := range []string{"", "1", "1-2", "1-2-3-4", "-1-2-3", "01-2-3", "1-02-3", "1-2-03", "1-+2-3", "1- 2-3",
		"0-2-3", "2147483648-1-1", "1-ZZZZZZZZZZZZZZ-1", strings.Repeat("1", 100)} {
		if err := s.Stop(ctx, bad); engine.CodeOf(err) != engine.CodeNotFound {
			t.Errorf("Stop(%q): %v", bad, err)
		}
	}
}

// heap samples the heap in use while fn runs and returns how far it rose above
// what was in use before.
func heap(fn func()) uint64 {
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	base := ms.HeapAlloc
	var peak atomic.Uint64
	stop := make(chan struct{})
	sampled := make(chan struct{})
	go func() {
		defer close(sampled)
		var m runtime.MemStats
		for {
			runtime.ReadMemStats(&m)
			if m.HeapAlloc > peak.Load() {
				peak.Store(m.HeapAlloc)
			}
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Millisecond):
			}
		}
	}()
	fn()
	close(stop)
	<-sampled
	if p := peak.Load(); p > base {
		return p - base
	}
	return 0
}

// TestARowLargerThanTheBoundIsRefused proves the third review's L2 closed: a
// row of 400 MB is refused with a clear error while the heap stays within the
// stated figure; the console says its connection is gone; a pooled connection
// that tripped is replaced; a row of 60 MiB passes; and the grid reads values
// of 200 MB in every column type that holds them, because the server cuts them.
func TestARowLargerThanTheBoundIsRefused(t *testing.T) {
	opened, c := throwaway(t, "cdmtest_fix3_pg_l2")
	s := opened.(*session)
	ctx := context.Background()

	const statedMiB = 64
	var err error
	rose := heap(func() { _, _, _, err = outcomeOf(c, split1(t, c, "SELECT repeat('x', 400000000)")) })
	if err != errRowTooLarge {
		t.Fatalf("a row of 400 MB: %v, want the bound's error", err)
	}
	t.Logf("a row of 400 MB refused; the heap rose by %d MiB while it was read", rose>>20)
	if rose > statedMiB<<20 {
		t.Errorf("the heap rose by %d MiB, more than %d", rose>>20, statedMiB)
	}
	if _, _, _, err := outcomeOf(c, split1(t, c, "SELECT 1")); engine.CodeOf(err) != engine.CodeConnectionLost {
		t.Errorf("the console after the bound tripped: %v, want code %q", err, engine.CodeConnectionLost)
	}

	pool, err := s.pool(ctx, "cdmtest_fix3_pg_l2")
	if err != nil {
		t.Fatal(err)
	}
	var big string
	if err := s.wrap(ctx, pool.QueryRow(ctx, "SELECT repeat('x', 100 * 1024 * 1024)").Scan(&big)); err != errRowTooLarge {
		t.Errorf("a pooled connection's row of 100 MiB: %v", err)
	}
	if _, err := s.List(ctx, engine.Path{"cdmtest_fix3_pg_l2"}, ""); err != nil {
		t.Errorf("the session after a pooled connection tripped: %v", err)
	}

	c2, err := s.Console(ctx, engine.Path{"cdmtest_fix3_pg_l2"})
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	if cells, _, _, err := outcomeOf(c2, split1(t, c2, "SELECT repeat('x', 60 * 1024 * 1024)")); err != nil || len(cells) != 1 {
		t.Errorf("a row of 60 MiB: %v", err)
	}
	if _, _, _, err := outcomeOf(c2, split1(t, c2, "SELECT repeat('x', 1024 * 1024) FROM generate_series(1, 200)")); err != nil {
		t.Errorf("200 rows of 1 MiB: %v", err)
	}

	const x = "repeat('x', 200000000)"
	conformance.Exec(t, c2, "CREATE TYPE pair AS (a text, b int)", "CREATE DOMAIN word AS text")
	for _, col := range []struct{ typ, value string }{
		{"text", x}, {"varchar", x}, {"bytea", x + "::bytea"}, {"json", "('\"' || " + x + " || '\"')::json"},
		{"jsonb", "('\"' || " + x + " || '\"')::jsonb"}, {"xml", "('<a>' || " + x + " || '</a>')::xml"},
		{"text[]", "ARRAY[" + x + "]"}, {"pair", "ROW(" + x + ", 1)::pair"}, {"word", x + "::word"},
	} {
		conformance.Exec(t, c2, "DROP TABLE IF EXISTS big", "CREATE TABLE big (id int PRIMARY KEY, v "+col.typ+")",
			"INSERT INTO big VALUES (1, "+col.value+")")
		rows, err := s.Read(ctx, engine.ReadRequest{Relation: engine.Ref{Path: engine.Path{"cdmtest_fix3_pg_l2", "public"},
			Kind: engine.KindTable, Name: "big"}, Limits: conformance.Limits})
		if err != nil {
			t.Fatalf("%s: %v", col.typ, err)
		}
		var v engine.Value
		for rows.Next(ctx) {
			v = rows.Row()[1]
		}
		if err := rows.Err(); err != nil {
			t.Errorf("the grid's read of a %s of 200 MB: %v", col.typ, err)
		}
		_ = rows.Close()
		if v.Size < 200000000 || len(v.Text) > conformance.Limits.MaxCellBytes {
			t.Errorf("%s: the cell is %d bytes of %d", col.typ, len(v.Text), v.Size)
		}
	}
}

// TestNonASCIIReadsAsTheServer proves on the lab's 17.12 what the lexer of
// this file assumes (scan.l: every byte from 0x80 up is part of a name, white
// space is ASCII only): every character from U+0080 to U+FFFF but the
// surrogates, and a few beyond, U+00A0, U+0085, U+2028, U+3000 and U+FEFF
// among them, in a name x<c>y, names the column with the whole name, as this
// file reads it, and none stands for white space.
func TestNonASCIIReadsAsTheServer(t *testing.T) {
	opened, _ := throwaway(t, "cdmtest_fix3_pg_ascii")
	s := opened.(*session)
	ctx := context.Background()
	pool, err := s.pool(ctx, "cdmtest_fix3_pg_ascii")
	if err != nil {
		t.Fatal(err)
	}
	var enc string
	if err := pool.QueryRow(ctx, "SHOW client_encoding").Scan(&enc); err != nil || enc != "UTF8" {
		t.Fatalf("client_encoding %q %v", enc, err)
	}
	names := func(text string) ([]string, error) {
		rows, err := pool.Query(ctx, text)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []string
		for _, f := range rows.FieldDescriptions() {
			out = append(out, f.Name)
		}
		for rows.Next() {
		}
		return out, rows.Err()
	}
	var chars []rune
	for r := rune(0x80); r <= 0xffff; r++ {
		if r < 0xd800 || r > 0xdfff {
			chars = append(chars, r)
		}
	}
	chars = append(chars, 0x10000, 0x1f600, 0x10fffd, 0xe0001)
	for _, r := range chars {
		alias := "x" + string(r) + "y"
		tokens := lex("SELECT 1 AS "+alias, false)
		if len(tokens) != 4 || tokens[3].kind != tokWord || tokens[3].end-tokens[3].start != len(alias) {
			t.Errorf("this file does not read %q as one name", alias)
		}
	}
	same := 0
	var differ, spaces []string
	one := func(r rune) {
		alias := "x" + string(r) + "y"
		got, err := names("SELECT 1 AS " + alias)
		if err == nil && len(got) == 1 && got[0] == alias {
			same++
		} else {
			differ = append(differ, fmt.Sprintf("U+%04X %q %v", r, got, err))
		}
		if got, err := names("SELECT 'z'" + string(r) + "AS q"); err == nil && len(got) == 1 && got[0] == "q" {
			spaces = append(spaces, fmt.Sprintf("U+%04X", r))
		}
	}
	const batch = 1000
	for i := 0; i < len(chars); i += batch {
		part := chars[i:min(i+batch, len(chars))]
		var sel []string
		for _, r := range part {
			sel = append(sel, "1 AS x"+string(r)+"y")
		}
		got, err := names("SELECT " + strings.Join(sel, ", "))
		whole := err == nil && len(got) == len(part)
		for j, r := range part {
			if !whole || got[j] != "x"+string(r)+"y" {
				whole = false
				break
			}
		}
		if !whole {
			for _, r := range part {
				one(r)
			}
			continue
		}
		same += len(part)
	}
	for _, r := range []rune{0xa0, 0x85, 0x2028, 0x3000, 0xfeff} {
		before := same
		one(r)
		same = before
	}
	t.Logf("%d characters name the column whole, %d are read otherwise %v, %d stand for white space %v",
		same, len(differ), differ, len(spaces), spaces)
	if len(differ) > 0 || len(spaces) > 0 {
		t.Error("the server reads characters otherwise than this file")
	}
}
