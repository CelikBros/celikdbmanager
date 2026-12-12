package mariadb

import (
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

var plainMode = modeOf("").withCharset("utf8mb4")

// TestTheReviewersInputsAsk holds the inputs of the independent review of
// 4 December 2026 that lost rows or columns with no window, and more of the
// same kinds. Each must now ask, or be classed as what it is.
func TestTheReviewersInputsAsk(t *testing.T) {
	cases := map[string]engine.Effect{
		// C3: a word WHERE that is not the condition.
		"UPDATE t SET a = @where":              engine.EffectDestructive,
		"UPDATE t SET a = @@where":             engine.EffectDestructive,
		"UPDATE t SET a = t.where":             engine.EffectDestructive,
		"UPDATE t SET a = t . where":           engine.EffectDestructive,
		"DELETE FROM t WHERE":                  engine.EffectDestructive,
		"UPDATE t SET a = @where WHERE id = 1": engine.EffectWrite,
		// C4: versioned executed comments the server may skip.
		"DELETE FROM t /*!80000 WHERE id = 1 */":        engine.EffectUnknown,
		"UPDATE t SET a = 9 /*!50700 WHERE id = 1 */":   engine.EffectUnknown,
		"UPDATE t SET a = 9 /*M!999999 WHERE id = 1 */": engine.EffectUnknown,
		"UPDATE t SET a = 9 /*M!110900 WHERE id = 1 */": engine.EffectUnknown,
		"UPDATE t SET a = 9 /*!50699 WHERE id = 1 */":   engine.EffectUnknown,
		"UPDATE t SET a = 9 /*M! WHERE id = 1 */":       engine.EffectUnknown,
		"UPDATE t SET a = 9 /*!1 WHERE id = 1 */":       engine.EffectUnknown,
		"UPDATE t SET a = 9 /*! WHERE id = 1 */":        engine.EffectWrite,
		"SELECT 1 /*!50700 + 1 */":                      engine.EffectUnknown,
		// C5: DEL after the dashes makes a comment.
		"UPDATE t SET a = 9 --\x7f WHERE id = 1":   engine.EffectDestructive,
		"UPDATE t SET a = 9 --\x01 WHERE id = 1":   engine.EffectDestructive,
		"UPDATE t SET a = 9 --\u00a0 WHERE id = 1": engine.EffectWrite,
		// Comments end at a line feed or NUL, not at a carriage return.
		"UPDATE t SET a = 9 # x\r WHERE id = 1":  engine.EffectDestructive,
		"UPDATE t SET a = 9 -- x\r WHERE id = 1": engine.EffectDestructive,
		"UPDATE t SET a = 9 -- x\n WHERE id = 1": engine.EffectWrite,
		// A NUL byte ends the server's reading of a statement with an
		// error; the class asks.
		"UPDATE t SET a = 9 \x00 WHERE id = 1":    engine.EffectUnknown,
		"UPDATE t SET a = 9 # x\x00 WHERE id = 1": engine.EffectUnknown,
		// Text that is not UTF-8.
		"UPDATE t SET a = '\xff' WHERE id = 1": engine.EffectUnknown,
		// A string the text ends inside.
		"UPDATE t SET a = 'x WHERE id = 1": engine.EffectUnknown,
		// H2.
		"ALTER IGNORE TABLE t ADD UNIQUE KEY (c)":        engine.EffectDestructive,
		"ALTER ONLINE IGNORE TABLE t ADD UNIQUE KEY (c)": engine.EffectDestructive,
		// L2.
		"XA ROLLBACK 'x'": engine.EffectUnknown,
		"XA COMMIT 'x'":   engine.EffectUnknown,
		"XA PREPARE 'x'":  engine.EffectUnknown,
		"XA RECOVER":      engine.EffectUnknown,
		"XA START 'x'":    engine.EffectTransaction,
		"XA END 'x'":      engine.EffectTransaction,
		"CREATE EVENT e ON SCHEDULE AT CURRENT_TIMESTAMP DO DELETE FROM t": engine.EffectUnknown,
		"PREPARE s FROM 'DROP TABLE t'":                                    engine.EffectUnknown,
		// Functions that act, and what runs only for what it does.
		"SELECT NEXTVAL(s)":                   engine.EffectWrite,
		"SELECT SETVAL(s, 1)":                 engine.EffectWrite,
		"SELECT NEXT VALUE FOR s":             engine.EffectWrite,
		"SELECT PREVIOUS VALUE FOR s":         engine.EffectRead,
		"SELECT GET_LOCK('a', 1)":             engine.EffectSession,
		"SELECT `get_lock`('a', 1)":           engine.EffectSession,
		"SELECT GET_LOCK ('a', 1)":            engine.EffectSession,
		"SELECT db.nextval(s)":                engine.EffectWrite,
		"SELECT RELEASE_LOCK('a')":            engine.EffectSession,
		"SELECT RELEASE_ALL_LOCKS()":          engine.EffectSession,
		"SELECT LAST_INSERT_ID(5)":            engine.EffectSession,
		"SELECT LAST_INSERT_ID()":             engine.EffectRead,
		"SELECT @a := 1":                      engine.EffectSession,
		"SELECT GET_LOCK('a', 1), NEXTVAL(s)": engine.EffectWrite,
		"DO SLEEP(1)":                         engine.EffectUnknown,
		"INSERT INTO t VALUES (NEXTVAL(s))":   engine.EffectWrite,
		// SET STATEMENT reads the statement after FOR, and asks when it changes data.
		"SET STATEMENT a=1 FOR SET STATEMENT b=2 FOR DELETE FROM t": engine.EffectUnknown,
		"SET STATEMENT a=(SELECT 1 FOR UPDATE) FOR SELECT 1":        engine.EffectUnknown, // a is not a listed variable
		"SET STATEMENT a=1": engine.EffectUnknown,
	}
	for text, want := range cases {
		st := split(text, plainMode)
		if len(st) != 1 || st[0].Effect != want {
			t.Errorf("%q: %+v, want effect %d", text, st, want)
		}
	}
}

// TestSettingsThatChangeReadingAsk: a mode this file does not know, a mode in
// which the server reads another language, and a character set other than
// those whose bytes read the same, class every statement unknown.
func TestSettingsThatChangeReadingAsk(t *testing.T) {
	for _, m := range []mode{
		modeOf("ORACLE"), modeOf("MSSQL"), modeOf("POSTGRESQL"), modeOf("SOMETHING_NEW"),
		plainMode.withCharset("gbk"), plainMode.withCharset("big5"), plainMode.withCharset("sjis"),
		plainMode.withCharset("cp932"), plainMode.withCharset("gb18030"), plainMode.withCharset("binary"),
		// The third review's C1: latin1 reads 0xA0 as white space, and no
		// single-byte character set is proven to read as this file does.
		plainMode.withCharset("latin1"), plainMode.withCharset("ascii"), plainMode.withCharset("cp1252"),
		plainMode.withCharset("koi8r"), plainMode.withCharset("utf16"), plainMode.withCharset(""),
	} {
		for _, text := range []string{"SELECT 1", "UPDATE t SET a = 1 WHERE id = 1"} {
			if st := split(text, m); len(st) != 1 || st[0].Effect != engine.EffectUnknown {
				t.Errorf("%q under %+v: %+v", text, m, st)
			}
		}
	}
	for _, cs := range []string{"utf8mb4", "utf8mb3", "utf8", "UTF8MB4"} {
		if m := plainMode.withCharset(cs); m.opaque {
			t.Errorf("%s reads as another character set", cs)
		}
	}
	m := modeOf("STRICT_TRANS_TABLES,ERROR_FOR_DIVISION_BY_ZERO,NO_AUTO_CREATE_USER,NO_ENGINE_SUBSTITUTION")
	if m.opaque || !m.backslashes || m.ansiQuotes {
		t.Errorf("the default mode reads as %+v", m)
	}
	// MSSQL quotes names in square brackets.
	got := split("SELECT 1 AS [a;b]]c]; SELECT 2", modeOf("PIPES_AS_CONCAT,ANSI_QUOTES,IGNORE_SPACE,MSSQL"))
	if len(got) != 2 || got[0].Text != "SELECT 1 AS [a;b]]c]" {
		t.Errorf("square brackets under MSSQL: %+v", got)
	}
}

// TestRunReadsTheTextAgain: the reviewer's C6 and H1 scripts are split under
// the settings before the script ran; the statement after the setting is then
// refused by the check Run makes under the new settings.
func TestRunReadsTheTextAgain(t *testing.T) {
	cases := []struct {
		script      string
		before, now mode
	}{
		{`SET sql_mode = 'NO_BACKSLASH_ESCAPES'; ALTER TABLE t COMMENT 'C:\', DROP COLUMN d -- '`,
			plainMode, modeOf("NO_BACKSLASH_ESCAPES")},
		{`SET sql_mode = ''; UPDATE t SET c = 'x\' WHERE id = 1 '`,
			modeOf("NO_BACKSLASH_ESCAPES"), plainMode},
		{`SET sql_mode = ''; UPDATE t SET c = "x\" WHERE id = 1 -- "`,
			modeOf("ANSI_QUOTES"), plainMode},
		{`SET NAMES gbk; ALTER TABLE t COMMENT '€\', DROP COLUMN d -- '`,
			plainMode, plainMode.withCharset("gbk")},
	}
	for _, c := range cases {
		st := split(c.script, c.before)
		// The second statement may ask already (the reviewer's second
		// script ends inside a string under NO_BACKSLASH_ESCAPES); what
		// matters is that it is refused once the setting has changed.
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
		{Text: "DROP TABLE t", Effect: engine.EffectRead},
		{Text: "", Effect: engine.EffectUnknown},
		{Text: " SELECT 1", Effect: engine.EffectRead},
		{Text: "SELECT 1 -- x", Effect: engine.EffectRead},
	} {
		if err := check(stmt, plainMode); engine.CodeOf(err) != engine.CodeStatement {
			t.Errorf("%+v: %v, want code %q", stmt, err, engine.CodeStatement)
		}
	}
}

// TestDelimiterLikeTheClient follows client/mysql.cc: the delimiter ends a
// statement wherever it stands outside strings and plain comments, also right
// after a word.
func TestDelimiterLikeTheClient(t *testing.T) {
	cases := []struct {
		name, script string
		want         []string
	}{
		{"END$$", "DELIMITER $$\nCREATE PROCEDURE p() BEGIN SELECT 1; END$$\nDELIMITER ;\nSELECT 2",
			[]string{"CREATE PROCEDURE p() BEGIN SELECT 1; END", "SELECT 2"}},
		{"END//", "DELIMITER //\nCREATE PROCEDURE p() BEGIN SELECT 1; END//\nCALL p()//\nDELIMITER ;\nSELECT 2",
			[]string{"CREATE PROCEDURE p() BEGIN SELECT 1; END", "CALL p()", "SELECT 2"}},
		{"after a number", "DELIMITER $$\nSELECT 1$$SELECT 2$$", []string{"SELECT 1", "SELECT 2"}},
		{"not inside a string", "DELIMITER $$\nSELECT '$$'$$", []string{"SELECT '$$'"}},
		{"not inside a comment", "DELIMITER $$\nSELECT 1 /* $$ */ + 1$$", []string{"SELECT 1 /* $$ */ + 1"}},
		{"inside an executed comment", "DELIMITER $$\nSELECT 1 /*! + 1 $$ */", []string{"SELECT 1 /*! + 1", "*/"}},
		{"only at the start of a line", "SELECT 1; DELIMITER //\nSELECT 2", []string{"SELECT 1", "DELIMITER //\nSELECT 2"}},
	}
	for _, c := range cases {
		var got []string
		for _, st := range split(c.script, plainMode) {
			got = append(got, st.Text)
			if c.script[st.Offset:st.Offset+len(st.Text)] != st.Text {
				t.Errorf("%s: the offset of %q is wrong", c.name, st.Text)
			}
		}
		if strings.Join(got, "\x00") != strings.Join(c.want, "\x00") {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
	// A routine cut by the delimiter passes the check Run makes, which
	// reads it without a delimiter.
	st := split("DELIMITER $$\nCREATE PROCEDURE p() BEGIN IF 1 THEN SELECT 1; END IF; END$$", plainMode)
	if len(st) != 1 || st[0].Effect != engine.EffectStructure || check(st[0], plainMode) != nil {
		t.Errorf("a routine: %+v %v", st, check(st[0], plainMode))
	}
}

// TestSplitCostsItsLength: the reviewer's two shapes of script, a megabyte
// each, split in well under two seconds.
func TestSplitCostsItsLength(t *testing.T) {
	const size = 1 << 20
	nested := strings.Repeat("SET STATEMENT a=1 FOR ", size/22) + "SELECT 1"
	block := "BEGIN NOT ATOMIC " + strings.Repeat("SELECT 1; ", size/10) + "END"
	ifs := "BEGIN NOT ATOMIC " + strings.Repeat("IF (1) THEN SELECT IF(1, 2, 3); END IF; ", size/40) + "END"
	// The second review's M2: markers before a block of many semicolons.
	markers := strings.Repeat("/*!*/", 75000) + "BEGIN NOT ATOMIC " + strings.Repeat(";", 600000) + " END"
	for name, script := range map[string]string{"nested SET STATEMENT": nested, "a block of many statements": block,
		"IF in a block": ifs, "markers before a block": markers} {
		start := time.Now()
		st := split(script, plainMode)
		took := time.Since(start)
		if len(st) != 1 {
			t.Errorf("%s: %d statements", name, len(st))
		}
		if took > 2*time.Second/4 {
			t.Errorf("%s: %d bytes took %v", name, len(script), took)
		}
		start = time.Now()
		_ = check(st[0], plainMode)
		if took := time.Since(start); took > 2*time.Second/4 {
			t.Errorf("%s: the check took %v", name, took)
		}
	}
}

// TestSplitNeverLosesItsPlace splits random scripts made of the pieces the
// lexer cares about and checks that nothing panics and that every statement
// points at its own text, in order, without overlap.
func TestSplitNeverLosesItsPlace(t *testing.T) {
	pieces := []string{"SELECT", " ", "\n", "\r", "'", `"`, "`", "\\", ";", "(", ")", "--", "-- ", "#", "/*", "*/",
		"/*!", "/*!50700", "/*M!", "DELIMITER $$\n", "DELIMITER ;\n", "$$", "//", "BEGIN", "END", "IF", "WHERE",
		"@", ".", "x", "1", "\x00", "\x7f", "é", "[", "]", "CREATE PROCEDURE p() ", "UPDATE t SET a = 1 "}
	modes := []mode{plainMode, modeOf("NO_BACKSLASH_ESCAPES"), modeOf("ANSI_QUOTES"), modeOf("MSSQL")}
	r := rand.New(rand.NewSource(20261204))
	for round := 0; round < 20000; round++ {
		var b strings.Builder
		for n := r.Intn(30); n > 0; n-- {
			b.WriteString(pieces[r.Intn(len(pieces))])
		}
		script := b.String()
		m := modes[round%len(modes)]
		last := 0
		for _, st := range split(script, m) {
			if st.Offset < last || st.Offset+len(st.Text) > len(script) || script[st.Offset:st.Offset+len(st.Text)] != st.Text || st.Text == "" {
				t.Fatalf("%q: statement %+v is out of place", script, st)
			}
			last = st.Offset + len(st.Text)
			_ = check(st, m)
		}
	}
}
