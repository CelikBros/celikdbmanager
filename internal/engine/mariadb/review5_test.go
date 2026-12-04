package mariadb

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The tests in this file prove on the lab's engine what the fifth independent
// review of 4 December 2026 found in the drivers, and what was built after it.

// byteText returns a valid UTF-8 text that holds the byte b, and false where no
// valid text holds it (0xC0, 0xC1, 0xF5 to 0xFF). A byte from 0x80 to 0xBF is
// the second byte of a character of two; a lead byte starts a character of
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

// probes are the texts placed directly before a word and between two words:
// every byte as valid text, and every pair of bytes of ASCII punctuation.
func probes() (out []string, invalid int) {
	for b := 0; b < 256; b++ {
		if p, ok := byteText(byte(b)); ok {
			out = append(out, p)
		} else {
			invalid++
		}
	}
	for i := 0; i < len(asciiPunctuation); i++ {
		for j := 0; j < len(asciiPunctuation); j++ {
			out = append(out, string([]byte{asciiPunctuation[i], asciiPunctuation[j]}))
		}
	}
	return out, invalid
}

// TestEveryByteAsTheServerReadsIt is the differential test of the fifth
// review's C1: every byte, and every pair of bytes of ASCII punctuation, is put
// directly before a word (SELECT <p><word> FROM ...) and between two words
// (SELECT a<p><word> FROM ...). The server's reading is seen in the name of
// the result's one column: no column is named zq (or nzq) in the query, so a
// column of that name is an alias, a word the server read on its own at the
// end of the probe. Wherever it did and the driver's lexer has no token of
// its own for exactly that word, the class must be unknown. The reverse (the
// driver has the word as a token, the server read none) is counted.
func TestEveryByteAsTheServerReadsIt(t *testing.T) {
	const db = "cdmtest_fix5e_my_bytes"
	s := throwaway(t, db)
	c := openIn(t, s, db)
	c.mu.Lock()
	m := c.mode
	c.mu.Unlock()
	ps, invalid := probes()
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
				// Where the server read a word: the column's name, a suffix of
				// the word, ends where the word ends.
				start := -1
				if err == nil && len(names) == 1 && names[0] != "" && strings.HasSuffix(word, names[0]) {
					start = at + len(word) - len(names[0])
				}
				tokens := whole(text, m)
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
	t.Logf("%d probes (%d bytes that no valid text holds left out, %d texts not one statement), %d where the server read the word on its own, "+
		"%d of them where the driver did not (each classed unknown), %d where the driver read the word and the server named the column otherwise",
		count, invalid, notOne, serverWords, disagreements, reverse)
	if serverWords == 0 || disagreements == 0 {
		t.Error("no probe found the server reading the word on its own where the driver did not: the test proves nothing")
	}
}

// TestABackslashHidesNoWord proves the fifth review's C1 closed on the lab's
// shared server: \N is NULL for the server and takes the N of the word after
// it, so SELECT 7, \NINTO @a, @b sets two variables. The statement asks, Run
// with the class the driver gave it before refuses it, and nothing changes;
// run as what it is, it sets the variables, so the test proves something.
func TestABackslashHidesNoWord(t *testing.T) {
	const db = "cdmtest_fix5e_my_c1"
	s := throwaway(t, db)
	c := openIn(t, s, db)
	state := func() string {
		t.Helper()
		return result(t, c, "SELECT CAST(CONCAT_WS(' ', COALESCE(@a, 'null'), COALESCE(@b, 'null')) AS CHAR)")[0][0]
	}
	if got := state(); got != "null null" {
		t.Fatalf("the start is %q", got)
	}
	const text = `SELECT 7, \NINTO @a, @b`
	st := splitOne(t, c, text)
	if st.Effect != engine.EffectUnknown {
		t.Errorf("%q is classed %d: it would run without asking", text, st.Effect)
	}
	if _, _, err := outcomeOf(c, engine.Statement{Text: text, Effect: engine.EffectRead}); engine.CodeOf(err) != engine.CodeStatement {
		t.Errorf("%q run as a read: %v, want code %q", text, err, engine.CodeStatement)
	}
	if got := state(); got != "null null" {
		t.Fatalf("after the refused run the state is %q", got)
	}
	if _, _, err := outcomeOf(c, st); err != nil {
		t.Fatalf("run as what it is: %v", err)
	}
	if got := state(); got != "7 null" {
		t.Fatalf("run as what it is, the statement left %q, want 7 null: the test proves nothing", got)
	}
}

// TestASequenceReachesNoFile proves the fifth review's H2 closed, on a private
// server: CREATE SEQUENCE with ENGINE=MyISAM and DATA DIRECTORY and INDEX
// DIRECTORY asks and is refused as a change of structure, writing nothing; run
// as what it is, it writes the sequence's files into the directory.
func TestASequenceReachesNoFile(t *testing.T) {
	sv := privateServerNamed(t, "cdmtest_fix5e_")
	const db = "cdmtest_fix5e_h2"
	execIn(t, sv.session, nil, "CREATE DATABASE "+db+" CHARACTER SET utf8mb4")
	c := openIn(t, sv.session, db)
	text := "CREATE SEQUENCE s ENGINE=MyISAM DATA DIRECTORY='" + sv.files + "' INDEX DIRECTORY='" + sv.files + "'"
	files := func() []string {
		entries, _ := os.ReadDir(sv.files)
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names
	}
	st := splitOne(t, c, text)
	if st.Effect != engine.EffectUnknown {
		t.Errorf("%q is classed %d: it would run without asking", text, st.Effect)
	}
	if _, _, err := outcomeOf(c, engine.Statement{Text: text, Effect: engine.EffectStructure}); engine.CodeOf(err) != engine.CodeStatement {
		t.Errorf("run as a change of structure: %v, want code %q", err, engine.CodeStatement)
	}
	if got := files(); len(got) != 0 {
		t.Fatalf("after the refused run the directory holds %v", got)
	}
	if _, _, err := outcomeOf(c, st); err != nil {
		t.Fatalf("run as what it is: %v", err)
	}
	got := files()
	if len(got) == 0 {
		t.Fatal("run as what it is, the sequence wrote nothing outside the data directory: the test proves nothing")
	}
	t.Logf("run as what it is, the sequence wrote %v into %s", got, filepath.Base(sv.files))
}

// TestEveryConnectionReadsUTF8MB4 proves the fifth review's M5 closed, on
// private servers. Under init_connect = 'SET character_set_results = latin1',
// which the server runs for a user without the right to skip it, a sign-in, a
// console's connection, a new connection of the pool and of the control pool
// are refused, with a message that names the character set; a connection made
// without the check reads latin1, so the test proves something. A server
// started with skip-character-set-client-handshake and latin1 as its own
// character set refuses the same way.
func TestEveryConnectionReadsUTF8MB4(t *testing.T) {
	ctx := context.Background()
	sv := privateServerNamed(t, "cdmtest_fix5e_")
	const plain = "cdmtest_fix5e_plain"
	const pw = "cdmtest-fix5e-plain-1"
	sv.root(t, "CREATE USER "+plain+"@localhost IDENTIFIED BY '"+pw+"'")
	target := engine.Target{Driver: ID, Values: map[string]string{fieldVia: viaSocket, fieldSocket: sv.socket, fieldUser: plain}}
	open, err := New().Open(ctx, target, password(pw))
	if err != nil {
		t.Fatal(err)
	}
	defer open.Close()

	sv.root(t, "SET GLOBAL init_connect = 'SET character_set_results = latin1'")
	refused := func(what string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s: a connection reading latin1 was taken", what)
			return
		}
		if !strings.Contains(err.Error(), "latin1") || !strings.Contains(err.Error(), "utf8mb4") {
			t.Errorf("%s: %v, want a message naming latin1 and utf8mb4", what, err)
		}
	}
	_, err = New().Open(ctx, target, password(pw))
	refused("a sign-in", err)
	s := open.(*session)
	s.db.SetMaxIdleConns(0)
	_, err = s.Console(ctx, nil)
	refused("a console", err)
	conn, err := s.db.Conn(ctx)
	if conn != nil {
		_ = conn.Close()
	}
	refused("a new connection of the pool", err)
	s.control.SetMaxIdleConns(0)
	conn, err = s.control.Conn(ctx)
	if conn != nil {
		_ = conn.Close()
	}
	refused("a new connection of the control pool", err)

	// The control: the same connection without the check.
	st, err := readTarget(target, password(pw))
	if err != nil {
		t.Fatal(err)
	}
	if got := unchecked(t, st, "@@character_set_results"); got != "latin1" {
		t.Errorf("without the check the connection reads %q, want latin1: the test proves nothing", got)
	}
	sv.root(t, "SET GLOBAL init_connect = ''")
	if again, err := New().Open(ctx, target, password(pw)); err != nil {
		t.Errorf("without init_connect the sign-in is refused: %v", err)
	} else {
		_ = again.Close()
	}

	other := privateServerWith(t, "cdmtest_fix5e_", "--skip-character-set-client-handshake",
		"--character-set-server=latin1", "--collation-server=latin1_swedish_ci")
	refused("a sign-in to a server that skips the handshake", other.openErr)
	if other.session != nil {
		_ = other.session.Close()
	}
	st, err = readTarget(engine.Target{Driver: ID, Values: map[string]string{
		fieldVia: viaSocket, fieldSocket: other.socket, fieldUser: other.admin,
	}}, password(other.pw))
	if err != nil {
		t.Fatal(err)
	}
	if got := unchecked(t, st, "@@character_set_client"); got != "latin1" {
		t.Errorf("without the check the connection to the server that skips the handshake reads %q, want latin1: the test proves nothing", got)
	}
}

// unchecked reads one variable on a connection made without the check of the
// character sets.
func unchecked(t *testing.T, st settings, variable string) string {
	t.Helper()
	connector, err := mysql.NewConnector(st.config())
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(connector)
	defer db.Close()
	var v sql.NullString
	if err := db.QueryRowContext(context.Background(), "SELECT "+variable).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v.String
}
