package postgres

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// The tests in this file prove on the lab's engine what the fourth independent
// review of 4 December 2026 found in the drivers, and what was built after it.

func TestAnEncodingOtherThanUTF8IsRefused(t *testing.T) {
	if err := checkEncoding("UTF8"); err != nil {
		t.Errorf("UTF8: %v", err)
	}
	for _, enc := range []string{"LATIN1", "SQL_ASCII", "SJIS", "utf8", ""} {
		err := checkEncoding(enc)
		var e *engine.Error
		if !errors.As(err, &e) || e.Code != engine.CodeEngine || !strings.Contains(e.Message, fmt.Sprintf("%q", enc)) {
			t.Errorf("%q: %v", enc, err)
		}
	}
	if got := encodingNote("LATIN1"); got != "the session's client_encoding is LATIN1; values are shown as bytes until it is UTF8 again" {
		t.Errorf("the note: %q", got)
	}
}

// probe runs one text in a console as the console splits it and returns the
// names of the result's columns, the class Split gave, and the server's error.
// A text that Split does not read as one statement is not run.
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
// fourth review's C1 on this engine: a text the server cuts into tokens
// otherwise than this driver's lexer must ask.
//
// The oracle is the server's own answer to SELECT <left><right> FROM (SELECT 1
// AS a) s, where right is a word, a string or a quoted name that touches left.
// The server's reading is seen in the name of the result's one column: it is
// the name the right part gives as an alias exactly when the server read left
// and right as two tokens ('a'zq returns a column zq), and something else, or
// an error, when it read them as one or refused the text (17 refuses 1.5zq as
// "trailing junk"). The driver's reading is whether its lexer has a token that
// starts where right starts and ends where it ends. Where the two readings
// differ, the driver's class must be unknown. The test fails when a
// disagreement is classed otherwise, and when the probes found no
// disagreement and no alias at all, so that it cannot pass by probing nothing.
func TestTouchingTokensAsTheServerReadsThem(t *testing.T) {
	_, c := throwaway(t, "cdmtest_fix4e_pg_touch")
	lefts := []string{
		"1", "12", "1.5", ".5", "1.", "1e5", "1E5", "1.5e5", "1e+5", "1e-5", "0x1F", "0X1F", "0o7", "0b1", "1_000",
		"0x", "1e", "'a'", `"a"`, "x'1F'", "X'1F'", "b'1'", "E'a'", "e'a'", "N'a'", "U&'a'", `U&"a"`, "$$a$$",
		"$q$a$q$", "date'2024-01-01'", "a", "s.a",
	}
	rights := []struct{ text, column string }{
		{"zq", "zq"}, {"e1", "e1"}, {"E5", "e5"}, {"e", "e"}, {"x1", "x1"}, {"o7", "o7"}, {"b0", "b0"},
		{"_z", "_z"}, {"$z", "$z"}, {"9z", "9z"}, {"é", "é"}, {"INTO", "into"}, {"'zq'", "zq"}, {`"zq"`, "zq"},
	}
	var probes, serverSplits, disagreements int
	for _, left := range lefts {
		for _, right := range rights {
			prefix := "SELECT " + left
			text := prefix + right.text + " FROM (SELECT 1 AS a) s"
			driver := false
			for _, tk := range lex(text, false) {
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

// TestTheGridReadsUTF8WhateverTheDefaults proves the fourth review's M3 closed:
// a database and a role that both set client_encoding to LATIN1 reach no
// connection of the driver. The grid shows 'Ã©' and 'é' exactly, not cut; a
// console starts in UTF8. Without the start-up value the same connection
// starts in LATIN1, so the test proves something; and a connection that asks
// for LATIN1 at start-up is refused by the driver's check.
func TestTheGridReadsUTF8WhateverTheDefaults(t *testing.T) {
	const name = "cdmtest_fix4e_pg_enc"
	_, c := throwaway(t, name)
	ctx := context.Background()
	must(t, c, "CREATE TABLE e (id int PRIMARY KEY, v text)")
	must(t, c, "INSERT INTO e VALUES (1, 'Ã©'), (2, 'é')")
	must(t, c, "ALTER DATABASE "+name+" SET client_encoding = 'LATIN1'")
	must(t, c, "ALTER ROLE CURRENT_USER IN DATABASE "+name+" SET client_encoding = 'LATIN1'")
	t.Cleanup(func() { must(t, c, "ALTER ROLE CURRENT_USER IN DATABASE "+name+" RESET client_encoding") })

	// A new session: none of its connections stood before the defaults.
	env := lab(t)
	s, err := New().Open(ctx, network(env, env["USER"], tlsEncrypt), password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows, err := s.Read(ctx, engine.ReadRequest{
		Relation: engine.Ref{Path: engine.Path{name, "public"}, Kind: engine.KindTable, Name: "e"},
		Columns:  []string{"v"}, Limits: conformance.Limits,
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []engine.Value
	for rows.Next(ctx) {
		got = append(got, rows.Row()[0])
	}
	err = rows.Err()
	_ = rows.Close()
	want := []engine.Value{{Text: "Ã©", Size: 4}, {Text: "é", Size: 2}}
	if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("the grid under the defaults LATIN1: %+v %v, want %+v", got, err, want)
	}
	c2, err := s.Console(ctx, engine.Path{name})
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	if got := must(t, c2, "SHOW client_encoding"); got[0] != "UTF8" {
		t.Errorf("a console starts in %s", got[0])
	}
	if got := must(t, c2, "SELECT v FROM e ORDER BY id"); strings.Join(got, ",") != "Ã©,é" {
		t.Errorf("the console's values: %q", got)
	}

	st, err := readTarget(network(env, env["USER"], tlsEncrypt), password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := st.connConfig(name, "cdmtest")
	if err != nil {
		t.Fatal(err)
	}
	// The control: no start-up value and no check.
	control := cfg.Copy()
	delete(control.RuntimeParams, "client_encoding")
	control.ValidateConnect = nil
	conn, err := pgconn.ConnectConfig(ctx, &control.Config)
	if err != nil {
		t.Fatal(err)
	}
	if got := conn.ParameterStatus("client_encoding"); got != "LATIN1" {
		t.Errorf("without the start-up value the connection starts in %s, want LATIN1: the test proves nothing", got)
	}
	_ = conn.Close(ctx)
	// The check: a connection that the server reports in LATIN1 is refused.
	cfg.RuntimeParams["client_encoding"] = "LATIN1"
	conn, err = pgconn.ConnectConfig(ctx, &cfg.Config)
	var e *engine.Error
	if err == nil {
		_ = conn.Close(ctx)
		t.Error("a connection in LATIN1 was taken")
	} else if !errors.As(err, &e) || !strings.Contains(e.Message, `"LATIN1"`) {
		t.Errorf("a connection in LATIN1: %v", err)
	}
}

// TestAnotherEncodingIsShownAsBytes proves the fourth review's M4 closed: while
// the session's client_encoding is LATIN1, the stored 'Ã©', which then arrives
// as the bytes of "é", comes as binary, and the result says why. A statement
// that changes the encoding while it runs (set_config in the query) is seen
// only at its end: a late message says that its values may be wrong.
func TestAnotherEncodingIsShownAsBytes(t *testing.T) {
	_, c := throwaway(t, "cdmtest_fix4e_pg_m4")
	must(t, c, "CREATE TABLE e (id int PRIMARY KEY, v text)")
	must(t, c, "INSERT INTO e VALUES (1, 'Ã©')")
	must(t, c, "SET client_encoding = 'LATIN1'")
	got, err := results(t, c, "SELECT v, 7 FROM e", conformance.Limits)
	if err != nil || len(got) != 1 || strings.Join(got[0].messages, "|") != encodingNote("LATIN1") {
		t.Errorf("under LATIN1: %+v %v", got, err)
	}
	out, err := c.Run(context.Background(), split1(t, c, "SELECT v, 7 FROM e"), conformance.Limits)
	if err != nil {
		t.Fatal(err)
	}
	r, err := out.Next(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !r.Rows.Next(context.Background()) {
		t.Fatal("no row")
	}
	want := []engine.Value{{Binary: true, Size: 2}, {Binary: true, Size: 1}}
	if row := r.Rows.Row(); fmt.Sprint(row) != fmt.Sprint(want) {
		t.Errorf("the row under LATIN1: %+v, want %+v", row, want)
	}
	_ = r.Rows.Close()
	_ = out.Close()
	must(t, c, "RESET client_encoding")
	if got := must(t, c, "SELECT v FROM e"); got[0] != "Ã©" {
		t.Errorf("after RESET: %q", got)
	}

	got, err = results(t, c, "SELECT v, set_config('client_encoding', 'LATIN1', false) FROM e", conformance.Limits)
	late := lateEncodingNote("LATIN1")
	if err != nil || len(got) != 2 || strings.Join(got[1].messages, "|") != late {
		t.Errorf("set_config in a query: %+v %v", got, err)
	}
	// What the known limit is: the row went out in LATIN1 and was read as
	// the UTF-8 text "é" before the end of the statement said so.
	if len(got) > 0 {
		t.Logf("the row sent after set_config: %q", got[0].rows)
	}
	must(t, c, "RESET client_encoding")
}
