package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// The tests in this file prove on the lab's engine what the fifth independent
// review of 4 December 2026 found in the drivers, and what was built after it.

// byteText returns a valid UTF-8 text that holds the byte b, and false where
// no valid text holds it (0xC0, 0xC1, 0xF5 to 0xFF). A byte from 0x80 to 0xBF
// is the second byte of a character of two; a lead byte starts a character of
// its length.
func byteText(b byte) (string, bool) {
	switch {
	case b < 0x80:
		return string([]byte{b}), true
	case b <= 0xBF:
		return string([]byte{0xC2, b}), true
	case b <= 0xC1:
		return "", false
	case b <= 0xDF:
		return string([]byte{b, 0x80}), true
	case b == 0xE0:
		return "\xE0\xA0\x80", true
	case b <= 0xEF:
		return string([]byte{b, 0x80, 0x80}), true
	case b == 0xF0:
		return "\xF0\x90\x80\x80", true
	case b <= 0xF4:
		return string([]byte{b, 0x80, 0x80, 0x80}), true
	}
	return "", false
}

// asciiPunctuation are the 32 bytes of ASCII punctuation.
const asciiPunctuation = "!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~"

// TestEveryByteAsTheServerReadsIt is the differential test of the fifth
// review's C1 (see the MariaDB driver's test of the same name): every byte
// but 0x00, which the protocol cannot carry inside a query, and every pair of
// bytes of ASCII punctuation, is put directly before a word (SELECT
// <p><word> FROM ...) and between two words (SELECT a<p><word> FROM ...). No
// column is named zq or nzq in the query, so a result column of that name is
// an alias, a word the server read on its own at the end of the probe.
// Wherever it did and the driver's lexer has no token of its own for exactly
// that word, the class must be unknown. The reverse is counted.
func TestEveryByteAsTheServerReadsIt(t *testing.T) {
	_, c := throwaway(t, "cdmtest_fix5e_pg_bytes")
	var ps []string
	invalid := 0
	for b := 1; b < 256; b++ {
		if p, ok := byteText(byte(b)); ok {
			ps = append(ps, p)
		} else {
			invalid++
		}
	}
	for i := 0; i < len(asciiPunctuation); i++ {
		for j := 0; j < len(asciiPunctuation); j++ {
			ps = append(ps, string([]byte{asciiPunctuation[i], asciiPunctuation[j]}))
		}
	}
	var count, notOne, serverWords, disagreements, reverse int
	for _, p := range ps {
		for _, tpl := range []struct{ before, after string }{{"SELECT ", " FROM (SELECT 1 AS a) s"}, {"SELECT a", " FROM (SELECT 1 AS a) s"}} {
			for _, word := range []string{"zq", "Nzq"} {
				text := tpl.before + p + word + tpl.after
				at := len(tpl.before) + len(p)
				count++
				names, effect, one, err := probe(c, text)
				if !one {
					notOne++
					continue
				}
				// Unquoted names are folded to lower case by the server.
				start := -1
				if err == nil && len(names) == 1 && names[0] != "" && strings.HasSuffix(strings.ToLower(word), names[0]) {
					start = at + len(word) - len(names[0])
				}
				tokens := lex(text, false)
				own := func(from, to int) bool {
					for _, tk := range tokens {
						if tk.start == from && tk.end == to {
							return true
						}
					}
					return false
				}
				if start >= 0 {
					serverWords++
					if !own(start, at+len(word)) {
						disagreements++
						if effect != engine.EffectUnknown {
							t.Errorf("%q: the server reads %q as a word of its own, the driver's lexer does not; classed %d, want unknown",
								text, text[start:at+len(word)], effect)
						}
					}
				} else if own(at, at+len(word)) && err == nil {
					reverse++
				}
			}
		}
	}
	t.Logf("%d probes (0x00 and %d bytes that no valid text holds left out, %d texts not one statement), %d where the server read the word on its own, "+
		"%d of them where the driver did not (each classed unknown), %d where the driver read the word and the server named the column otherwise",
		count, invalid, notOne, serverWords, disagreements, reverse)
	if serverWords == 0 {
		t.Error("no probe found the server reading the word on its own: the test proves nothing")
	}
}

// TestValuesAreWrittenAlikeWhateverTheDefaults proves the fifth review's M4
// closed: a database and a role in it that carry defaults which change how
// the server writes values (extra_float_digits = -15, bytea_output = escape,
// DateStyle = 'SQL, DMY', IntervalStyle = sql_standard) reach neither the
// grid nor a console. Without the start-up values the same connection writes
// 123456.789 as 1e+05, so the test proves something.
func TestValuesAreWrittenAlikeWhateverTheDefaults(t *testing.T) {
	const name = "cdmtest_fix5e_pg_defaults"
	_, c := throwaway(t, name)
	ctx := context.Background()
	must(t, c, "CREATE TABLE v (id int PRIMARY KEY, f float8, b bytea, d date, i interval)")
	must(t, c, `INSERT INTO v VALUES (1, 123456.789, '\x0102ff', '2026-12-04', '1 day 2 hours')`)
	for _, st := range []string{
		"ALTER DATABASE " + name + " SET extra_float_digits = -15", "ALTER DATABASE " + name + " SET bytea_output = 'escape'",
		"ALTER DATABASE " + name + " SET DateStyle = 'SQL, DMY'", "ALTER DATABASE " + name + " SET IntervalStyle = 'sql_standard'",
		"ALTER ROLE CURRENT_USER IN DATABASE " + name + " SET extra_float_digits = -14",
		"ALTER ROLE CURRENT_USER IN DATABASE " + name + " SET DateStyle = 'German'",
	} {
		must(t, c, st)
	}
	t.Cleanup(func() { must(t, c, "ALTER ROLE CURRENT_USER IN DATABASE "+name+" RESET ALL") })

	const query = "SELECT concat_ws(' | ', f, b, d, i) FROM v"
	const want = `123456.789 | \x0102ff | 2026-12-04 | 1 day 02:00:00`
	env := lab(t)
	s, err := New().Open(ctx, network(env, env["USER"], tlsEncrypt), password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows, err := s.Read(ctx, engine.ReadRequest{
		Relation: engine.Ref{Path: engine.Path{name, "public"}, Kind: engine.KindTable, Name: "v"},
		Columns:  []string{"f", "d", "i"}, Limits: conformance.Limits,
	})
	if err != nil {
		t.Fatal(err)
	}
	var grid []string
	for rows.Next(ctx) {
		for _, v := range rows.Row() {
			grid = append(grid, v.Text)
		}
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil || strings.Join(grid, " | ") != "123456.789 | 2026-12-04 | 1 day 02:00:00" {
		t.Errorf("the grid under the defaults: %q %v", grid, err)
	}
	c2, err := s.Console(ctx, engine.Path{name})
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	if got := must(t, c2, query); len(got) != 1 || got[0] != want {
		t.Errorf("a console under the defaults: %q, want %q", got, want)
	}

	// The control: the same connection without the four start-up values.
	st, err := readTarget(network(env, env["USER"], tlsEncrypt), password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := st.connConfig(name, "cdmtest")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"extra_float_digits", "bytea_output", "DateStyle", "IntervalStyle"} {
		delete(cfg.RuntimeParams, p)
	}
	conn, err := pgconn.ConnectConfig(ctx, &cfg.Config)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	res := conn.ExecParams(ctx, query, nil, nil, nil, nil).Read()
	if res.Err != nil || len(res.Rows) != 1 {
		t.Fatalf("the control: %v", res.Err)
	}
	control := string(res.Rows[0][0])
	if !strings.Contains(control, "1e+05") {
		t.Errorf("without the start-up values the connection writes %q: the test proves nothing", control)
	}
	t.Logf("without the start-up values: %s", control)
}

// TestAnErrorPointsAtItsByte proves that the position of an error is a byte
// offset into the statement's UTF-8 text, after characters of two, three and
// four bytes (the server counts characters).
func TestAnErrorPointsAtItsByte(t *testing.T) {
	_, c := throwaway(t, "cdmtest_fix5e_pg_position")
	text := "SELECT 'çğ€😀' AS a, no_such_column_here"
	_, _, _, err := outcomeOf(c, split1(t, c, text))
	var e *engine.Error
	if !errors.As(err, &e) {
		t.Fatalf("an unknown column: %v", err)
	}
	if want := strings.Index(text, "no_such_column_here"); e.Position != want {
		t.Errorf("the error points at %d, want the byte offset %d", e.Position, want)
	}
}

// TestAPositionInCharactersBecomesBytes: inStatement, without the lab.
func TestAPositionInCharactersBecomesBytes(t *testing.T) {
	for _, cs := range []struct {
		text     string
		position int32
		want     int
	}{
		{"abc", 1, 0}, {"abc", 3, 2}, {"abc", 4, 3}, {"abc", 5, -1}, {"abc", 0, -1}, {"çx", 2, 2}, {"😀x", 2, 4}, {"", 1, 0},
	} {
		for _, server := range []string{"UTF8", "LATIN1", "EUC_JP"} {
			if got := inStatement(cs.text, cs.position, server, "UTF8"); got != cs.want {
				t.Errorf("position %d in %q under %s: %d, want %d", cs.position, cs.text, server, got, cs.want)
			}
		}
		if got := inStatement(cs.text, cs.position, "UTF8", "LATIN1"); got != -1 {
			t.Errorf("position %d in %q under client_encoding LATIN1: %d, want -1", cs.position, cs.text, got)
		}
	}
	// In a SQL_ASCII database the server counts bytes (the sixth review's G).
	for _, cs := range []struct {
		text     string
		position int32
		want     int
	}{
		{"SELECT 'ééé', nosuchcol", 18, 17}, {"çx", 3, 2}, {"çx", 4, 3}, {"çx", 5, -1}, {"abc", 0, -1},
	} {
		if got := inStatement(cs.text, cs.position, "SQL_ASCII", "UTF8"); got != cs.want {
			t.Errorf("position %d in %q under SQL_ASCII: %d, want %d", cs.position, cs.text, got, cs.want)
		}
	}
}

// TestClosingAConsoleWithAnUnreadOutcomeEnds proves the fifth review's L2
// closed: Close of a console whose statement's outcome is open and never read
// returns within the bound, gives the connection up, and the outcome then
// closes too.
func TestClosingAConsoleWithAnUnreadOutcomeEnds(t *testing.T) {
	s, _ := throwaway(t, "cdmtest_fix5e_pg_close")
	ctx := context.Background()
	c, err := s.Console(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.Run(ctx, split1(t, c, "SELECT pg_sleep(30)"), conformance.Limits)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	closed := make(chan error, 1)
	go func() { closed <- c.Close() }()
	select {
	case <-closed:
	case <-time.After(20 * time.Second):
		t.Fatal("Close of a console with an unread outcome did not return in 20 seconds")
	}
	if took := time.Since(start); took > 8*time.Second {
		t.Errorf("Close took %v", took)
	}
	done := make(chan struct{})
	go func() { _ = out.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the outcome did not close after its console was closed")
	}
}
