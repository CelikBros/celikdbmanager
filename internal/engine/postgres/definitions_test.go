package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// definitionsFixture is the conformance suite's fixture of the changes of
// definitions, in the fixture's schema (the console stands in it).
func definitionsFixture(*testing.T) conformance.DefinitionsFixture {
	at := func(text, part string) int { return strings.Index(text, part) }
	refused := []conformance.RefusedText{
		{Name: "a second statement", Text: "CREATE VIEW cdm_defs_r1 AS SELECT 1; CREATE VIEW cdm_defs_r2 AS SELECT 2",
			Absent: []string{"cdm_defs_r1", "cdm_defs_r2"}},
		{Name: "a second statement after a comment that holds a semicolon",
			Text: "CREATE VIEW cdm_defs_r3 AS SELECT 1 /* ; */; DROP TABLE cdm_defs_t", Absent: []string{"cdm_defs_r3"}},
		{Name: "a name in another schema", Text: "CREATE VIEW public.cdm_defs_r4 AS SELECT 1"},
		{Name: "a name in another database", Text: "CREATE VIEW postgres.public.cdm_defs_r5 AS SELECT 1"},
		{Name: "a string not closed", Text: "CREATE VIEW cdm_defs_r6 AS SELECT 'open", Absent: []string{"cdm_defs_r6"}},
		{Name: "a temporary view", Text: "CREATE TEMP VIEW cdm_defs_r7 AS SELECT 1"},
		{Name: "another statement", Text: "DROP VIEW cdm_defs_v"},
	}
	for i, part := range []string{"CREATE VIEW cdm_defs_r2", "DROP TABLE", "public", "postgres", "'open", "TEMP", "DROP"} {
		refused[i].Position = at(refused[i].Text, part)
	}
	return conformance.DefinitionsFixture{
		Setup: []string{
			"CREATE TABLE cdm_defs_t (a integer)",
			"CREATE FUNCTION cdm_defs_tf() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$",
		},
		Teardown: []string{"DROP TABLE IF EXISTS cdm_defs_t", "DROP FUNCTION IF EXISTS cdm_defs_tf()"},
		Complete: func(kind engine.Kind, start string) string {
			return strings.NewReplacer("table_name", "cdm_defs_t", "trigger_function", "cdm_defs_tf").Replace(start)
		},
		Cases: []conformance.DefinitionCase{
			{Kind: engine.KindView, Name: "cdm_defs_v", NewName: "cdm_defs_v2",
				Make:    "CREATE VIEW cdm_defs_v AS SELECT 1 AS one",
				Changed: "CREATE OR REPLACE VIEW cdm_defs_v AS SELECT 1 AS one, ';' AS two"},
			{Kind: KindMaterializedView, Name: "cdm_defs_m", NewName: "cdm_defs_m2",
				Make:    "CREATE MATERIALIZED VIEW cdm_defs_m AS SELECT 1 AS one",
				Changed: "CREATE MATERIALIZED VIEW cdm_defs_m AS SELECT 2 AS two WITH NO DATA"},
			// A body of two statements, in a dollar quote.
			{Kind: engine.KindFunction, Name: "cdm_defs_f(integer)", NewName: "cdm_defs_f2",
				Make:    "CREATE FUNCTION cdm_defs_f(a integer) RETURNS integer LANGUAGE sql AS $$ SELECT a; SELECT a + 1 $$",
				Changed: "CREATE OR REPLACE FUNCTION cdm_defs_f(a integer) RETURNS integer LANGUAGE sql SECURITY DEFINER AS 'SELECT a + 2'"},
			{Kind: engine.KindProcedure, Name: "cdm_defs_p()", NewName: "cdm_defs_p2",
				Make:    "CREATE PROCEDURE cdm_defs_p() LANGUAGE plpgsql AS $body$ BEGIN RAISE NOTICE 'x;y'; END $body$",
				Changed: "CREATE OR REPLACE PROCEDURE cdm_defs_p() LANGUAGE sql AS $$ SELECT 1 $$"},
			{Kind: engine.KindTrigger, Name: "cdm_defs_tr", Table: "cdm_defs_t", NewName: "cdm_defs_tr2",
				Make:    "CREATE TRIGGER cdm_defs_tr BEFORE INSERT ON cdm_defs_t FOR EACH ROW EXECUTE FUNCTION cdm_defs_tf()",
				Changed: "CREATE OR REPLACE TRIGGER cdm_defs_tr BEFORE INSERT OR UPDATE ON cdm_defs_t FOR EACH ROW EXECUTE FUNCTION cdm_defs_tf()"},
		},
		Refused: refused,
		// ACCESS SHARE, a reader's lock, conflicts with the ACCESS EXCLUSIVE
		// lock CREATE OR REPLACE VIEW takes ("Explicit Locking"; LOCK takes a
		// view, "LOCK").
		Hold: func(view string) []string {
			return []string{"BEGIN", "LOCK TABLE " + quote(view) + " IN ACCESS SHARE MODE"}
		},
		// A view on the view: DROP VIEW without CASCADE refuses ("DROP VIEW":
		// "RESTRICT: Refuse to drop the view if any objects depend on it.
		// This is the default").
		Dependent: func(view string) ([]string, []string) {
			return []string{"CREATE VIEW cdm_defs_dep AS SELECT * FROM " + quote(view)}, []string{"DROP VIEW cdm_defs_dep"}
		},
	}
}

// readText refuses, at its place, whatever is not one statement of the kind
// asked, named in the container asked; and reads the name the server will
// hold, whatever looks like a second statement inside a string, a comment, a
// quoted name or a body.
func TestADefinitionTextIsReadAsTheServerReadsIt(t *testing.T) {
	view := textWant{kind: engine.KindView, db: "d", schema: "s"}
	replace := textWant{kind: engine.KindView, db: "d", schema: "s", replace: true}
	matview := textWant{kind: KindMaterializedView, db: "d", schema: "s"}
	function := textWant{kind: engine.KindFunction, db: "d", schema: "s"}
	trigger := textWant{kind: engine.KindTrigger, db: "d", schema: "s"}
	type want struct {
		name, table string
		// refused is the substring the refusal must point at; "" reads.
		refused string
		// atStart: the refusal points at the text's first byte.
		atStart bool
		// says is a part of the refusal's message.
		says string
	}
	for _, c := range []struct {
		text string
		want textWant
		out  want
	}{
		// Things that look like a second statement and are not.
		{"CREATE VIEW v AS SELECT ';' AS x", view, want{name: "v"}},
		{"CREATE VIEW v AS SELECT 1 -- ; DROP TABLE t", view, want{name: "v"}},
		{"CREATE VIEW v AS SELECT 1 /* ; DROP TABLE t; */", view, want{name: "v"}},
		{"CREATE VIEW v AS SELECT 1 /* /* nested */ ; */", view, want{name: "v"}},
		{`CREATE VIEW v AS SELECT 1 AS ";DROP"`, view, want{name: "v"}},
		{"CREATE VIEW v AS SELECT E'\\';' AS x", view, want{name: "v"}},
		{"CREATE FUNCTION f() RETURNS int LANGUAGE sql AS $$ SELECT 1; SELECT 2 $$", function, want{name: "f"}},
		{"CREATE FUNCTION f() RETURNS text LANGUAGE sql AS $a$ SELECT $b$;$b$ $a$", function, want{name: "f"}},
		{"CREATE FUNCTION f() RETURNS int LANGUAGE sql AS 'SELECT 1; SELECT 2'", function, want{name: "f"}},
		{"CREATE FUNCTION f() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 1; SELECT 2; END", function, want{name: "f"}},
		// The statement's own end, and the console's commands.
		{"CREATE VIEW v AS SELECT 1;", view, want{name: "v"}},
		{"CREATE VIEW v AS SELECT 1; \n", view, want{name: "v"}},
		{"  ;  ", view, want{atStart: true}},
		{`CREATE VIEW v AS SELECT 1 \gexec`, view, want{refused: `\gexec`}},
		// Second statements.
		{"CREATE VIEW v AS SELECT 1; DROP TABLE t", view, want{refused: "DROP TABLE t"}},
		{"CREATE VIEW v AS SELECT 1 /* ; */; DROP TABLE t", view, want{refused: "DROP TABLE t"}},
		{"CREATE VIEW v AS SELECT ';'; SELECT 2", view, want{refused: "SELECT 2"}},
		{"CREATE FUNCTION f() RETURNS int LANGUAGE sql AS $$ SELECT 1 $$; DROP TABLE t", function, want{refused: "DROP TABLE t"}},
		// Tokens not read whole.
		{"CREATE VIEW v AS SELECT 'open", view, want{refused: "'open"}},
		{"CREATE FUNCTION f() RETURNS int LANGUAGE sql AS $$ SELECT 1", function, want{refused: "$$ SELECT 1"}},
		{`CREATE VIEW "v AS SELECT 1`, view, want{refused: `"v AS`}},
		{"CREATE VIEW v AS SELECT 1 /* open", view, want{refused: "/* open"}},
		// Tokens that touch, which the server's lexer may cut otherwise.
		{"CREATE VIEW v AS SELECT 'a'AS x", view, want{refused: "'a'AS"}},
		{`CREATE VIEW v AS SELECT "a"b FROM t`, view, want{refused: `"a"b`}},
		{"CREATE FUNCTION f() RETURNS int LANGUAGE sql AS $$SELECT 1$$IMMUTABLE", function, want{refused: "$$SELECT"}},
		{"CREATE VIEW v AS SELECT 1 /* a /* b */ open", view, want{refused: "/* a"}},
		{"CREATE VIEW v AS SELECT 1 -- /* not open", view, want{name: "v"}},
		{"CREATE VIEW v AS SELECT 1 /* closed */ -- /* x\n", view, want{name: "v"}},
		{"CREATE VIEW v AS SELECT 1 -- x\n/* open", view, want{refused: "/* open"}},
		// Names, as the server holds them.
		{`CREATE VIEW "My View" AS SELECT 1`, view, want{name: "My View"}},
		{"CREATE VIEW My_View AS SELECT 1", view, want{name: "my_view"}},
		{`CREATE VIEW "a""b" AS SELECT 1`, view, want{name: `a"b`}},
		{"CREATE VIEW ÇIĞ AS SELECT 1", view, want{name: "ÇiĞ"}},
		{"CREATE VIEW s.v AS SELECT 1", view, want{name: "v"}},
		{`CREATE VIEW "s"."v" AS SELECT 1`, view, want{name: "v"}},
		{"CREATE VIEW d.s.v AS SELECT 1", view, want{name: "v"}},
		{`CREATE VIEW U&"d\0061t" AS SELECT 1`, view, want{refused: `U&"`}},
		{`CREATE VIEW "" AS SELECT 1`, view, want{refused: `""`}},
		{"CREATE VIEW " + strings.Repeat("n", 64) + " AS SELECT 1", view, want{refused: "nnn"}},
		{"CREATE VIEW S2.v AS SELECT 1", view, want{refused: "S2"}},
		{`CREATE VIEW "S".v AS SELECT 1`, view, want{refused: `"S"`}},
		{"CREATE VIEW x.s.v AS SELECT 1", view, want{refused: "x.s"}},
		{"CREATE VIEW a.d.s.v AS SELECT 1", view, want{refused: "a.d"}},
		// The statement, the kind and the form.
		{"", view, want{atStart: true}},
		{"DROP VIEW v", view, want{refused: "DROP"}},
		{"SELECT 1", view, want{refused: "SELECT"}},
		{"CREATE OR REPLACE VIEW v AS SELECT 1", view, want{refused: "OR REPLACE"}},
		{"CREATE VIEW v AS SELECT 1", replace, want{refused: "CREATE VIEW"}},
		{"CREATE OR REPLACE VIEW v AS SELECT 1", replace, want{name: "v"}},
		{"CREATE TEMP VIEW v AS SELECT 1", view, want{refused: "TEMP", says: "temporary"}},
		{"CREATE TEMPORARY VIEW v AS SELECT 1", view, want{refused: "TEMPORARY", says: "temporary"}},
		{"CREATE RECURSIVE VIEW v (n) AS VALUES (1)", view, want{name: "v"}},
		{"CREATE TABLE v (a int)", view, want{refused: "TABLE"}},
		{"CREATE MATERIALIZED VIEW m AS SELECT 1", view, want{refused: "MATERIALIZED"}},
		{"CREATE VIEW m AS SELECT 1", matview, want{refused: "VIEW m"}},
		{"CREATE MATERIALIZED VIEW IF NOT EXISTS m AS SELECT 1", matview, want{refused: "IF NOT"}},
		{"CREATE OR REPLACE MATERIALIZED VIEW m AS SELECT 1", matview, want{refused: "OR REPLACE"}},
		{"CREATE MATERIALIZED VIEW m AS SELECT 1 WITH NO DATA", matview, want{name: "m"}},
		{"CREATE FUNCTION f AS 'x'", function, want{refused: "AS 'x'"}},
		{"CREATE PROCEDURE f() LANGUAGE sql AS 'SELECT 1'", function, want{refused: "PROCEDURE"}},
		// A trigger: its own name of one part, its table in the container.
		{`CREATE TRIGGER tr BEFORE INSERT ON "T" FOR EACH ROW EXECUTE FUNCTION f()`, trigger, want{name: "tr", table: "T"}},
		{"CREATE TRIGGER tr AFTER UPDATE ON s.t FOR EACH ROW EXECUTE FUNCTION f()", trigger, want{name: "tr", table: "t"}},
		{"CREATE CONSTRAINT TRIGGER tr AFTER INSERT ON t FOR EACH ROW EXECUTE FUNCTION f()", trigger, want{name: "tr", table: "t"}},
		{"CREATE TRIGGER s.tr BEFORE INSERT ON t FOR EACH ROW EXECUTE FUNCTION f()", trigger, want{refused: "s.tr"}},
		{"CREATE TRIGGER tr BEFORE INSERT ON other.t FOR EACH ROW EXECUTE FUNCTION f()", trigger, want{refused: "other"}},
		{"CREATE TRIGGER tr BEFORE INSERT FOR EACH ROW EXECUTE FUNCTION f()", trigger, want{refused: "BEFORE"}},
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
		at := strings.Index(c.text, c.out.refused)
		if c.out.atStart {
			at = 0
		}
		if e.Position != at {
			t.Errorf("%q: refused at %d, want %d (%q): %s", c.text, e.Position, at, c.out.refused, e.Message)
		}
		if !strings.Contains(e.Message, c.out.says) {
			t.Errorf("%q: the refusal does not say %q: %s", c.text, c.out.says, e.Message)
		}
		if !strings.Contains(e.Message, "nothing was sent") {
			t.Errorf("%q: the refusal does not say that nothing was sent: %s", c.text, e.Message)
		}
	}
}

// SECURITY DEFINER is read at the top of a function's text, not inside its
// body or its arguments.
func TestADefinerIsReadOutsideTheBody(t *testing.T) {
	function := textWant{kind: engine.KindFunction, db: "d", schema: "s"}
	for text, definer := range map[string]bool{
		"CREATE FUNCTION f() RETURNS int LANGUAGE sql SECURITY DEFINER AS 'SELECT 1'":           true,
		"CREATE FUNCTION f() RETURNS int LANGUAGE sql security definer AS 'SELECT 1'":           true,
		"CREATE FUNCTION f() RETURNS int LANGUAGE sql SECURITY INVOKER AS 'SELECT 1'":           false,
		"CREATE FUNCTION f() RETURNS int LANGUAGE sql AS $$ SELECT 1 $$ -- SECURITY DEFINER":    false,
		"CREATE FUNCTION f() RETURNS int LANGUAGE sql AS 'SECURITY DEFINER'":                    false,
		`CREATE FUNCTION f("security" int, definer int) RETURNS int LANGUAGE sql AS 'SELECT 1'`: false,
		"CREATE FUNCTION f(security definer) RETURNS int LANGUAGE sql AS 'SELECT 1'":            false,
	} {
		got, err := readText(text, function)
		if err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		if got.definer != definer {
			t.Errorf("%q: definer %v, want %v", text, got.definer, definer)
		}
	}
}

// checkMade holds what the person's text did to the objects of its kind and
// name.
func TestATextThatMadeAnotherObjectIsRolledBack(t *testing.T) {
	before := map[uint32]string{1: "a", 2: "b"}
	for _, c := range []struct {
		name    string
		after   map[uint32]string
		was     uint32
		inPlace bool
		made    uint32
	}{
		{"a make", map[uint32]string{1: "a", 2: "b", 3: "c"}, 0, false, 3},
		{"a make that made nothing", map[uint32]string{1: "a", 2: "b"}, 0, false, 0},
		{"a make that made two", map[uint32]string{1: "a", 2: "b", 3: "c", 4: "d"}, 0, false, 0},
		{"a make that changed another", map[uint32]string{1: "a", 2: "x", 3: "c"}, 0, false, 0},
		{"a make that removed another", map[uint32]string{1: "a", 3: "c"}, 0, false, 0},
		{"a replace in place", map[uint32]string{1: "x", 2: "b"}, 1, true, 1},
		{"a replace in place that kept the text", map[uint32]string{1: "a", 2: "b"}, 1, true, 1},
		{"a replace in place that made another", map[uint32]string{1: "a", 2: "b", 3: "c"}, 1, true, 0},
		{"a replace in place that changed another", map[uint32]string{1: "x", 2: "x"}, 1, true, 0},
		{"a replace in place that removed its object", map[uint32]string{2: "b", 3: "c"}, 1, true, 0},
		{"a replace through a drop", map[uint32]string{2: "b", 3: "c"}, 1, false, 3},
		{"a replace through a drop that made nothing", map[uint32]string{2: "b"}, 1, false, 0},
	} {
		got, err := checkMade(before, c.after, c.was, c.inPlace)
		if c.made == 0 {
			if engine.CodeOf(err) != engine.CodeTextRefused || !strings.Contains(err.Error(), "rolled back") {
				t.Errorf("%s: %d, %v", c.name, got, err)
			}
			continue
		}
		if err != nil || got != c.made {
			t.Errorf("%s: %d, %v, want %d", c.name, got, err, c.made)
		}
	}
}

// A view's options are written back as the server takes them, each value a
// string constant; an option the driver cannot write back is not changed.
func TestAViewsOptionsAreWrittenBack(t *testing.T) {
	for _, c := range []struct {
		in   []string
		want string
		bad  bool
	}{
		{nil, "", false},
		{[]string{"security_barrier=true"}, " WITH (security_barrier = 'true')", false},
		{[]string{"check_option=local", "security_invoker=on"}, " WITH (check_option = 'local', security_invoker = 'on')", false},
		{[]string{"fillfactor=70'); DROP TABLE t; --"}, " WITH (fillfactor = '70''); DROP TABLE t; --')", false},
		{[]string{"Bad=1"}, "", true},
		{[]string{"a b=1"}, "", true},
		{[]string{"=1"}, "", true},
		{[]string{"1a=1"}, "", true},
	} {
		got, err := viewOptions(c.in)
		if c.bad {
			if engine.CodeOf(err) != engine.CodeNotSupported {
				t.Errorf("%q: %q, %v", c.in, got, err)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%q: %q, %v, want %q", c.in, got, err, c.want)
		}
	}
}

// The kinds follow the server's version: procedures from 11, EXECUTE FUNCTION
// from 11, a trigger replaced in place from 14.
func TestTheKindsFollowTheVersion(t *testing.T) {
	has := func(kinds []engine.DefinitionKind, kind engine.Kind) (engine.DefinitionKind, bool) {
		return engine.FindKind(kinds, kind)
	}
	k10 := definitionKinds(10, "s")
	if _, ok := has(k10, engine.KindProcedure); ok {
		t.Errorf("10 has procedures")
	}
	if tr, _ := has(k10, engine.KindTrigger); tr.Replace || !strings.Contains(tr.Start, "EXECUTE PROCEDURE") {
		t.Errorf("10's trigger: %+v", tr)
	}
	k13 := definitionKinds(13, "s")
	if tr, _ := has(k13, engine.KindTrigger); tr.Replace || !strings.Contains(tr.Start, "EXECUTE FUNCTION") {
		t.Errorf("13's trigger: %+v", tr)
	}
	if _, ok := has(k13, engine.KindProcedure); !ok {
		t.Errorf("13 has no procedures")
	}
	k17 := definitionKinds(17, `a"b`)
	if tr, _ := has(k17, engine.KindTrigger); !tr.Replace || !tr.OnTable {
		t.Errorf("17's trigger: %+v", tr)
	}
	if m, _ := has(k17, KindMaterializedView); m.Replace || !m.Rename {
		t.Errorf("a materialized view: %+v", m)
	}
	for _, k := range k17 {
		if !strings.Contains(k.Start, `"a""b"`) {
			t.Errorf("%s: the starting text does not name the schema quoted: %s", k.Kind, k.Start)
		}
		// Each starting text is read as a make of its own kind in its schema.
		if k.Kind == engine.KindTrigger {
			continue
		}
		if _, err := readText(k.Start, textWant{kind: k.Kind, db: "d", schema: `a"b`}); err != nil {
			t.Errorf("%s: the starting text is refused: %v", k.Kind, err)
		}
	}
	tr, _ := has(k17, engine.KindTrigger)
	if _, err := readText(tr.Start, textWant{kind: engine.KindTrigger, db: "d", schema: `a"b`}); err != nil {
		t.Errorf("the trigger's starting text is refused: %v", err)
	}
	if err := engine.CheckDefinitionKinds(New(), k17); err != nil {
		t.Error(err)
	}
}

// On the lab's PostgreSQL: a replace whose text, of the right name, makes
// another function (another list of arguments: "CREATE FUNCTION") is rolled
// back after it ran, and the function asked for is as it was.
func TestATextThatMakesAnotherFunctionIsRolledBackOnTheServer(t *testing.T) {
	const db = "cdmtest_definitions"
	s, _ := throwaway(t, db)
	defs := s.(engine.Definitions)
	ctx := context.Background()
	scope := engine.Path{db, "public"}
	c, err := s.Console(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	conformance.Exec(t, c, "CREATE FUNCTION f(a integer) RETURNS integer LANGUAGE sql AS 'SELECT a'")
	_ = c.Close()
	f := engine.DefinitionRef{Path: scope, Kind: engine.KindFunction, Name: "f(integer)"}
	def, err := defs.Definition(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	change, err := defs.PlanDefinition(ctx, engine.DefinitionRequest{Op: engine.DefinitionReplace, Object: f, Mark: def.Mark,
		Text: "CREATE OR REPLACE FUNCTION f(a text) RETURNS integer LANGUAGE sql AS 'SELECT 1'"})
	if err != nil {
		t.Fatalf("the plan: %v", err)
	}
	_, err = change.Run(ctx)
	if engine.CodeOf(err) != engine.CodeTextRefused || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("a text that made another function: %v", err)
	}
	if _, err := defs.Definition(ctx, engine.DefinitionRef{Path: scope, Kind: engine.KindFunction, Name: "f(text)"}); engine.CodeOf(err) != engine.CodeNotFound {
		t.Errorf("the other function is there: %v", err)
	}
	if now, err := defs.Definition(ctx, f); err != nil || now.Text != def.Text || now.Mark != def.Mark {
		t.Errorf("the function asked for changed: %v", err)
	}
}

// A replace's text is held, at the plan, to the object as read: its name (a
// function's own, without its argument types) and a trigger's table, each
// refused at its place in the text.
func TestAReplaceNamesTheObjectAsRead(t *testing.T) {
	view := engine.DefinitionRef{Path: engine.Path{"d", "s"}, Kind: engine.KindView, Name: "v"}
	function := engine.DefinitionRef{Path: engine.Path{"d", "s"}, Kind: engine.KindFunction, Name: "f(integer)"}
	trigger := engine.DefinitionRef{Path: engine.Path{"d", "s"}, Kind: engine.KindTrigger, Name: "tr", Table: "t"}
	for _, c := range []struct {
		name string
		ref  engine.DefinitionRef
		was  defRead
		got  textRead
		at   int
	}{
		{"the view", view, defRead{}, textRead{name: "v", namePos: 12}, -1},
		{"another view", view, defRead{}, textRead{name: "w", namePos: 12}, 12},
		{"the function by its own name", function, defRead{proname: "f"}, textRead{name: "f", namePos: 27}, -1},
		{"the function by the tree's name", function, defRead{proname: "f"}, textRead{name: "f(integer)", namePos: 27}, 27},
		{"another function", function, defRead{proname: "f"}, textRead{name: "g", namePos: 27}, 27},
		{"the trigger on its table", trigger, defRead{}, textRead{name: "tr", namePos: 26, table: "t", tablePos: 50}, -1},
		{"the trigger on another table", trigger, defRead{}, textRead{name: "tr", namePos: 26, table: "u", tablePos: 50}, 50},
		{"another trigger", trigger, defRead{}, textRead{name: "tr2", namePos: 26, table: "t", tablePos: 50}, 26},
	} {
		err := sameObject(c.ref, c.was, c.got)
		if c.at < 0 {
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
			continue
		}
		var e *engine.Error
		if !errors.As(err, &e) || e.Code != engine.CodeTextRefused || e.Position != c.at {
			t.Errorf("%s: %v, want text_refused at %d", c.name, err, c.at)
		}
	}
}

// A materialized view made with its data says that its query runs at the
// make and at a replace; one made WITH NO DATA does not.
func TestAMaterializedViewSaysItsQueryRuns(t *testing.T) {
	want := textWant{kind: KindMaterializedView, db: "d", schema: "s"}
	for text, runs := range map[string]bool{
		"CREATE MATERIALIZED VIEW m AS SELECT 1":                        true,
		"CREATE MATERIALIZED VIEW m AS SELECT 1 WITH DATA":              true,
		"CREATE MATERIALIZED VIEW m AS SELECT 1 WITH NO DATA":           false,
		"CREATE MATERIALIZED VIEW m AS SELECT 1 with no data;":          false,
		"CREATE MATERIALIZED VIEW m AS SELECT 1 WITH NO DATA -- x":      false,
		"CREATE MATERIALIZED VIEW m AS SELECT 'WITH NO DATA'":           true,
		"CREATE MATERIALIZED VIEW m AS (SELECT 1) WITH DATA":            true,
		"CREATE MATERIALIZED VIEW m WITH (fillfactor = 70) AS SELECT 1": true,
	} {
		got, err := readText(text, want)
		if err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		if notes := matviewRuns(got); (len(notes) == 1 && notes[0] == noteMatviewRuns) != runs {
			t.Errorf("%q: notes %v, want the query's run said %v", text, notes, runs)
		}
	}
	if !shipped(noteMatviewRuns) {
		t.Errorf("the note is not shipped in every language")
	}
}

// shipped reports whether a text is the driver's in every language.
func shipped(key engine.Text) bool {
	texts := New().Texts()
	for _, lang := range engine.Languages {
		if strings.TrimSpace(texts[lang][key]) == "" {
			return false
		}
	}
	return true
}

// The text's class is the console's: a plain make is a change of structure,
// and a replace of a view or a trigger, which sets every option anew, asks.
func TestATextIsClassedAsTheConsoleClassesIt(t *testing.T) {
	for _, c := range []struct {
		text   string
		want   textWant
		effect engine.Effect
	}{
		{"CREATE VIEW v AS SELECT 1", textWant{kind: engine.KindView, db: "d", schema: "s"}, engine.EffectStructure},
		{"CREATE OR REPLACE VIEW v AS SELECT 1", textWant{kind: engine.KindView, db: "d", schema: "s", replace: true}, engine.EffectUnknown},
		{"CREATE OR REPLACE TRIGGER tr BEFORE INSERT ON t FOR EACH ROW EXECUTE FUNCTION f()",
			textWant{kind: engine.KindTrigger, db: "d", schema: "s", replace: true}, engine.EffectUnknown},
		{"CREATE FUNCTION f() RETURNS int LANGUAGE sql SECURITY DEFINER AS 'SELECT 1'",
			textWant{kind: engine.KindFunction, db: "d", schema: "s"}, engine.EffectUnknown},
	} {
		got, err := readText(c.text, c.want)
		if err != nil || got.effect != c.effect {
			t.Errorf("%q: %d, %v, want %d", c.text, got.effect, err, c.effect)
		}
	}
}
