package mariadb

import (
	"errors"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// definitionsFixture is the conformance suite's fixture of the changes of
// definitions, in the fixture's database (the console stands in it).
func definitionsFixture(*testing.T) conformance.DefinitionsFixture {
	refused := []conformance.RefusedText{
		{Name: "a second statement", Text: "CREATE VIEW cdm_defs_r1 AS SELECT 1; CREATE VIEW cdm_defs_r2 AS SELECT 2",
			Absent: []string{"cdm_defs_r1", "cdm_defs_r2"}},
		// "--" followed by no space is no comment ("Comment Syntax"): the
		// semicolon after it ends the statement.
		{Name: "a second statement after what looks like a comment", Text: "CREATE VIEW cdm_defs_r3 AS SELECT 1 --; DROP TABLE cdm_defs_t",
			Absent: []string{"cdm_defs_r3"}},
		{Name: "a name in another database", Text: "CREATE VIEW cdmtest_other.cdm_defs_r4 AS SELECT 1"},
		{Name: "a string not closed", Text: "CREATE VIEW cdm_defs_r5 AS SELECT 'open", Absent: []string{"cdm_defs_r5"}},
		{Name: "an executed comment", Text: "CREATE VIEW cdm_defs_r6 AS SELECT 1 /*!99999 , 2 */", Absent: []string{"cdm_defs_r6"}},
		{Name: "the console's DELIMITER", Text: "DELIMITER //\nCREATE VIEW cdm_defs_r7 AS SELECT 1 //", Absent: []string{"cdm_defs_r7"}},
		{Name: "IF NOT EXISTS", Text: "CREATE VIEW IF NOT EXISTS cdm_defs_r8 AS SELECT 1", Absent: []string{"cdm_defs_r8"}},
		{Name: "another statement", Text: "DROP VIEW cdm_defs_v"},
	}
	for i, part := range []string{"CREATE VIEW cdm_defs_r2", "DROP TABLE", "cdmtest_other", "'open", "/*!", "DELIMITER", "IF NOT", "DROP"} {
		refused[i].Position = strings.Index(refused[i].Text, part)
	}
	return conformance.DefinitionsFixture{
		Setup:    []string{"CREATE TABLE cdm_defs_t (a INT)"},
		Teardown: []string{"DROP TABLE IF EXISTS cdm_defs_t"},
		Complete: func(kind engine.Kind, start string) string {
			return strings.NewReplacer("`table_name`", "`cdm_defs_t`", "`column_name`", "`a`").Replace(start)
		},
		Cases: []conformance.DefinitionCase{
			{Kind: engine.KindView, Name: "cdm_defs_v", NewName: "cdm_defs_v2",
				Make:    "CREATE VIEW cdm_defs_v AS SELECT 1 AS one",
				Changed: "CREATE OR REPLACE VIEW cdm_defs_v AS SELECT 1 AS one, ';' AS two"},
			{Kind: engine.KindFunction, Name: "cdm_defs_f",
				Make:    "CREATE FUNCTION cdm_defs_f(a INT) RETURNS INT DETERMINISTIC RETURN a + 1",
				Changed: "CREATE OR REPLACE FUNCTION cdm_defs_f(a INT) RETURNS INT DETERMINISTIC SQL SECURITY INVOKER RETURN a + 2"},
			// A body of two statements, one with a semicolon in a string.
			{Kind: engine.KindProcedure, Name: "cdm_defs_p",
				Make:    "CREATE PROCEDURE cdm_defs_p()\nBEGIN\n    SELECT 'a;b';\n    SELECT 2;\nEND",
				Changed: "CREATE OR REPLACE PROCEDURE cdm_defs_p() SELECT 3"},
			{Kind: engine.KindTrigger, Name: "cdm_defs_tr", Table: "cdm_defs_t",
				Make:    "CREATE TRIGGER cdm_defs_tr BEFORE INSERT ON cdm_defs_t FOR EACH ROW SET NEW.a = NEW.a + 1",
				Changed: "CREATE OR REPLACE TRIGGER cdm_defs_tr BEFORE INSERT ON cdm_defs_t FOR EACH ROW SET NEW.a = NEW.a + 2"},
			{Kind: KindEvent, Name: "cdm_defs_e", NewName: "cdm_defs_e2",
				Make:    "CREATE EVENT cdm_defs_e ON SCHEDULE EVERY 1 DAY DISABLE DO SELECT 1",
				Changed: "CREATE OR REPLACE EVENT cdm_defs_e ON SCHEDULE EVERY 2 DAY DISABLE DO SELECT 2"},
		},
		Refused: refused,
		// A read of the view in an open transaction holds the view's shared
		// metadata lock until the transaction ends, which keeps CREATE OR
		// REPLACE VIEW waiting ("Metadata Locking").
		Hold: func(view string) []string { return []string{"START TRANSACTION", "SELECT * FROM " + quote(view)} },
		NoDependencies: "the server does not refuse a drop that others depend on: \"DROP VIEW\": RESTRICT and CASCADE " +
			"\"are parsed and ignored\"; a view or a routine that uses the object fails when it next runs",
	}
}

// readText refuses, at its place, whatever is not one statement of the kind
// asked, named in the database asked, under the connection's way of reading
// SQL; and reads the name the server will hold, whatever looks like a second
// statement inside a string, a comment, a quoted name or a body.
func TestADefinitionTextIsReadAsTheServerReadsIt(t *testing.T) {
	plain := mode{backslashes: true}
	noBackslash := mode{}
	ansi := mode{backslashes: true, ansiQuotes: true}
	at := func(kind engine.Kind, m mode, replace bool) textWant {
		return textWant{kind: kind, db: "d", replace: replace, m: m}
	}
	view := at(engine.KindView, plain, false)
	function := at(engine.KindFunction, plain, false)
	procedure := at(engine.KindProcedure, plain, false)
	trigger := at(engine.KindTrigger, plain, false)
	event := at(KindEvent, plain, false)
	type want struct {
		name, table string
		// refused is the substring the refusal must point at; "" reads,
		// unless atStart.
		refused string
		atStart bool
	}
	for _, c := range []struct {
		text string
		want textWant
		out  want
	}{
		// Things that look like a second statement and are not.
		{"CREATE VIEW v AS SELECT ';' AS x", view, want{name: "v"}},
		{"CREATE VIEW v AS SELECT 1 # ; DROP TABLE t", view, want{name: "v"}},
		{"CREATE VIEW v AS SELECT 1 -- ; DROP TABLE t", view, want{name: "v"}},
		{"CREATE VIEW v AS SELECT 1 /* ; DROP TABLE t; */", view, want{name: "v"}},
		{"CREATE VIEW v AS SELECT 1 AS `;DROP`", view, want{name: "v"}},
		{`CREATE VIEW v AS SELECT 'a\';' AS x`, view, want{name: "v"}},
		{`CREATE VIEW v AS SELECT "a;b" AS x`, view, want{name: "v"}},
		{`CREATE VIEW v AS SELECT "a;b" AS x`, at(engine.KindView, ansi, false), want{name: "v"}},
		{"CREATE PROCEDURE p() BEGIN SELECT 1; SELECT 2; END", procedure, want{name: "p"}},
		{"CREATE PROCEDURE p() BEGIN IF 1 THEN SELECT 1; END IF; END", procedure, want{name: "p"}},
		{"CREATE EVENT e ON SCHEDULE AT CURRENT_TIMESTAMP DO BEGIN SELECT 1; SELECT 2; END", event, want{name: "e"}},
		// The statement's own end.
		{"CREATE VIEW v AS SELECT 1;", view, want{name: "v"}},
		{"CREATE VIEW v AS SELECT 1; \n", view, want{name: "v"}},
		// Second statements.
		{"CREATE VIEW v AS SELECT 1; DROP TABLE t", view, want{refused: "DROP TABLE t"}},
		{"CREATE VIEW v AS SELECT 1 --; DROP TABLE t", view, want{refused: "DROP TABLE t"}},
		{`CREATE VIEW v AS SELECT 'a\'; DROP TABLE t; -- '`, at(engine.KindView, noBackslash, false), want{refused: "DROP TABLE t"}},
		{"CREATE PROCEDURE p() BEGIN SELECT 1; END; DROP TABLE t", procedure, want{refused: "DROP TABLE t"}},
		{"DELIMITER //\nCREATE VIEW v AS SELECT 1 //", view, want{atStart: true}},
		// Tokens not read whole, and executed comments.
		{"CREATE VIEW v AS SELECT 'open", view, want{refused: "'open"}},
		{"CREATE VIEW `v AS SELECT 1", view, want{refused: "`v AS"}},
		{"CREATE VIEW v AS SELECT 1 /*!50000 , 2 */", view, want{refused: "/*!"}},
		{"CREATE VIEW v AS SELECT 1 /*M! , 2 */", view, want{refused: "/*M!"}},
		{"CREATE VIEW v AS SELECT 1 /* open", view, want{refused: "/* open"}},
		{"CREATE VIEW v AS SELECT 1 /* a /* b */", view, want{name: "v"}},
		{"CREATE VIEW v AS SELECT 1 # /* not open", view, want{name: "v"}},
		{"CREATE VIEW v AS SELECT 1 -- x\n/* open", view, want{refused: "/* open"}},
		// Names, as the server holds them.
		{"CREATE VIEW `my view` AS SELECT 1", view, want{name: "my view"}},
		{"CREATE VIEW `a``b` AS SELECT 1", view, want{name: "a`b"}},
		{"CREATE VIEW My_View AS SELECT 1", view, want{name: "My_View"}},
		{"CREATE VIEW d.v AS SELECT 1", view, want{name: "v"}},
		{"CREATE VIEW `d`.`v` AS SELECT 1", view, want{name: "v"}},
		{`CREATE VIEW "d"."v" AS SELECT 1`, at(engine.KindView, ansi, false), want{name: "v"}},
		{`CREATE VIEW "v" AS SELECT 1`, view, want{refused: `"v"`}},
		{"CREATE VIEW other.v AS SELECT 1", view, want{refused: "other"}},
		{"CREATE VIEW D.v AS SELECT 1", view, want{refused: "D.v"}},
		{"CREATE VIEW `v ` AS SELECT 1", view, want{refused: "`v `"}},
		{"CREATE VIEW `` AS SELECT 1", view, want{refused: "``"}},
		{"CREATE VIEW " + strings.Repeat("n", 65) + " AS SELECT 1", view, want{refused: "nnn"}},
		// The statement, the kind and the form.
		{"", view, want{atStart: true}},
		{"DROP VIEW v", view, want{refused: "DROP"}},
		{"CREATE OR REPLACE VIEW v AS SELECT 1", view, want{refused: "OR REPLACE"}},
		{"CREATE VIEW v AS SELECT 1", at(engine.KindView, plain, true), want{refused: "CREATE VIEW"}},
		{"CREATE OR REPLACE VIEW v AS SELECT 1", at(engine.KindView, plain, true), want{name: "v"}},
		{"CREATE VIEW IF NOT EXISTS v AS SELECT 1", view, want{refused: "IF NOT"}},
		{"CREATE TABLE v (a INT)", view, want{refused: "TABLE"}},
		{"CREATE FUNCTION f() RETURNS INT RETURN 1", view, want{refused: "FUNCTION"}},
		{"CREATE ALGORITHM=MERGE DEFINER=`u`@`h` SQL SECURITY DEFINER VIEW v AS SELECT 1", view, want{name: "v"}},
		{"CREATE ALGORITHM = MERGE FUNCTION f() RETURNS INT RETURN 1", function, want{refused: "ALGORITHM"}},
		{"CREATE SQL SECURITY INVOKER FUNCTION f() RETURNS INT RETURN 1", function, want{refused: "SQL SECURITY"}},
		{"CREATE FUNCTION f(a INT) RETURNS INT DETERMINISTIC RETURN a + 1", function, want{name: "f"}},
		{"CREATE AGGREGATE FUNCTION f(a INT) RETURNS INT BEGIN RETURN 1; END", function, want{name: "f"}},
		{"CREATE FUNCTION f RETURNS INT RETURN 1", function, want{refused: "RETURNS"}},
		{"CREATE PROCEDURE p() SELECT 1", function, want{refused: "PROCEDURE"}},
		// A trigger and its table, in the database.
		{"CREATE TRIGGER tr BEFORE INSERT ON t FOR EACH ROW SET NEW.a = 1", trigger, want{name: "tr", table: "t"}},
		{"CREATE TRIGGER d.tr BEFORE INSERT ON d.t FOR EACH ROW SET NEW.a = 1", trigger, want{name: "tr", table: "t"}},
		{"CREATE DEFINER = CURRENT_USER TRIGGER tr AFTER UPDATE ON `t` FOR EACH ROW BEGIN SET @x = 1; END", trigger, want{name: "tr", table: "t"}},
		{"CREATE TRIGGER tr BEFORE INSERT ON other.t FOR EACH ROW SET NEW.a = 1", trigger, want{refused: "other"}},
		{"CREATE TRIGGER other.tr BEFORE INSERT ON t FOR EACH ROW SET NEW.a = 1", trigger, want{refused: "other"}},
		{"CREATE TRIGGER tr BEFORE INSERT FOR EACH ROW SET NEW.a = 1", trigger, want{refused: "BEFORE"}},
	} {
		got, err := readText(c.text, c.want)
		if c.out.refused == "" && !c.out.atStart {
			if err != nil {
				t.Errorf("%q: refused: %v", c.text, err)
				continue
			}
			if got.name != c.out.name || got.table != c.out.table {
				t.Errorf("%q: read %q on %q, want %q on %q", c.text, got.name, got.table, c.out.name, c.out.table)
			}
			if got.effect != engine.EffectStructure && got.effect != engine.EffectUnknown {
				t.Errorf("%q: classed %d", c.text, got.effect)
			}
			continue
		}
		var e *engine.Error
		if err == nil || !errors.As(err, &e) || e.Code != engine.CodeTextRefused {
			t.Errorf("%q: %v, want text_refused", c.text, err)
			continue
		}
		pos := strings.Index(c.text, c.out.refused)
		if c.out.atStart {
			pos = 0
		}
		if e.Position != pos {
			t.Errorf("%q: refused at %d, want %d (%q): %s", c.text, e.Position, pos, c.out.refused, e.Message)
		}
		if !strings.Contains(e.Message, "nothing was sent") {
			t.Errorf("%q: the refusal does not say that nothing was sent: %s", c.text, e.Message)
		}
	}
}

// The account whose rights the object's code runs with is read from the text
// where it is certain: the definer it names, the account that runs it where it
// names none, nobody's for SQL SECURITY INVOKER; a form the driver does not
// read exactly is not certain.
func TestTheAccountACodeRunsAsIsReadFromTheText(t *testing.T) {
	m := mode{backslashes: true}
	for _, c := range []struct {
		text    string
		kind    engine.Kind
		who     string
		certain bool
	}{
		{"CREATE VIEW v AS SELECT 1", engine.KindView, "me@%", true},
		{"CREATE DEFINER=`u`@`h` VIEW v AS SELECT 1", engine.KindView, "u@h", true},
		{"CREATE DEFINER='u'@'h' VIEW v AS SELECT 1", engine.KindView, "u@h", true},
		{"CREATE DEFINER='u''x'@'h' VIEW v AS SELECT 1", engine.KindView, "u'x@h", true},
		{"CREATE DEFINER=u VIEW v AS SELECT 1", engine.KindView, "u@%", true},
		{`CREATE DEFINER='u\'x'@'h' VIEW v AS SELECT 1`, engine.KindView, "", false},
		{"CREATE DEFINER=CURRENT_USER VIEW v AS SELECT 1", engine.KindView, "me@%", true},
		{"CREATE DEFINER=CURRENT_USER() VIEW v AS SELECT 1", engine.KindView, "me@%", true},
		{"CREATE DEFINER=CURRENT_ROLE VIEW v AS SELECT 1", engine.KindView, "", false},
		{"CREATE DEFINER=`u`@`h` SQL SECURITY INVOKER VIEW v AS SELECT 1", engine.KindView, "", true},
		{"CREATE FUNCTION f() RETURNS INT SQL SECURITY INVOKER RETURN 1", engine.KindFunction, "", true},
		{"CREATE FUNCTION f() RETURNS INT RETURN (SELECT 'SQL SECURITY INVOKER')", engine.KindFunction, "me@%", true},
		{"CREATE DEFINER=`u`@`h` TRIGGER tr BEFORE INSERT ON t FOR EACH ROW SET NEW.a = 1", engine.KindTrigger, "u@h", true},
		{"CREATE EVENT e ON SCHEDULE EVERY 1 DAY DO SELECT 1", KindEvent, "me@%", true},
	} {
		got, err := readText(c.text, textWant{kind: c.kind, db: "d", m: m})
		if err != nil {
			t.Fatalf("%q: %v", c.text, err)
		}
		who, certain := got.runsAs(c.text, "me@%")
		if who != c.who || certain != c.certain {
			t.Errorf("%q: %q %v, want %q %v", c.text, who, certain, c.who, c.certain)
		}
	}
}

// OR REPLACE is written after the CREATE the server's SHOW CREATE begins with,
// once.
func TestADefinitionAsReadReplacesInPlace(t *testing.T) {
	for in, want := range map[string]string{
		"CREATE ALGORITHM=UNDEFINED DEFINER=`u`@`h` VIEW `d`.`v` AS select 1": "CREATE OR REPLACE ALGORITHM=UNDEFINED DEFINER=`u`@`h` VIEW `d`.`v` AS select 1",
		"CREATE OR REPLACE VIEW v AS SELECT 1":                                "CREATE OR REPLACE VIEW v AS SELECT 1",
		"SELECT 1":                                                            "SELECT 1",
	} {
		if got := orReplace(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

// Each kind's starting text is read as a make of its kind in its database, and
// the list keeps the contract.
func TestEachStartingTextIsAMakeOfItsKind(t *testing.T) {
	kinds := definitionKinds("my`db")
	for _, k := range kinds {
		if !strings.Contains(k.Start, "`my``db`") {
			t.Errorf("%s: the starting text does not name the database quoted: %s", k.Kind, k.Start)
		}
		got, err := readText(k.Start, textWant{kind: k.Kind, db: "my`db", m: mode{backslashes: true}})
		if err != nil {
			t.Errorf("%s: the starting text is refused: %v", k.Kind, err)
			continue
		}
		if !strings.HasPrefix(got.name, "new_") {
			t.Errorf("%s: the starting text makes %q", k.Kind, got.name)
		}
	}
	if err := engine.CheckDefinitionKinds(New(), kinds); err != nil {
		t.Error(err)
	}
}
