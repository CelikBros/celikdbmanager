package postgres

import (
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// A change of type is destructive on this engine whether it widens or not:
// the classifier counts every ALTER COLUMN ... TYPE as a rewrite of the
// column's values (classify.go, relationAction), and a plan's statement is
// never milder than the classifier says. widens decides the note only.

func iptr(v int) *int { return &v }

// The expressions a person writes are one expression or refused, each with
// its reason.
func TestCheckExpression(t *testing.T) {
	for text, want := range map[string]string{
		"'x' || 'y'":                  "",
		"lower(name) <> ''":           "",
		"arr[1] > 0":                  "",
		"  id > 0  ":                  "",
		"":                            "is empty",
		"   ":                         "is empty",
		"1); DROP TABLE x; --":        "closes a parenthesis or a bracket it did not open",
		"1 -- x":                      "holds a comment",
		"1 /* x */":                   "holds a comment",
		"/* x */ 1":                   "holds a comment",
		"1 /* x */ + 2":               "holds a comment",
		"(1":                          "leaves a parenthesis or a bracket open",
		"arr[1":                       "leaves a parenthesis or a bracket open",
		"1]":                          "closes a parenthesis or a bracket it did not open",
		"1; SELECT 2":                 "holds the end of a statement",
		"'open":                       "ends inside a string or a quoted name",
		"\"open":                      "ends inside a string or a quoted name",
		"$1 > 0":                      "holds a parameter",
		"'a\nb'":                      "holds a string over more than one line",
		"'a'\n'b'":                    "holds a string over more than one line",
		"$$a$$":                       "",
		"e'\\''":                      "",
		"1 /* nested /* x */ */ + 2":  "holds a comment",
		"'a' -- x\n|| 'b'":            "holds a comment",
		"current_timestamp":           "",
		"(id > 0) AND (name IS NULL)": "",
	} {
		if got := checkExpression(text); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
	if _, err := expression(3, "a default", "1; x"); err == nil || !strings.Contains(err.Error(), "end of a statement") {
		t.Errorf("expression: %v", err)
	}
	if got, _ := expression(0, "a default", "now()"); got != "(now())" {
		t.Errorf("expression writes %q", got)
	}
}

// A type as the catalogue reads it: typmods decoded for each type that has
// one, a type of the database by its schema and name, anything else whole.
func TestReadType(t *testing.T) {
	same := func(a, b engine.ColumnType) bool { return engine.SameType(a, b) }
	cases := []struct {
		typname, schema string
		typmod          int32
		formatted       string
		array           bool
		want            engine.ColumnType
	}{
		{"int4", "pg_catalog", -1, "integer", false, engine.ColumnType{Name: "integer"}},
		{"int4", "pg_catalog", -1, "integer[]", true, engine.ColumnType{Name: "integer", Array: true}},
		{"varchar", "pg_catalog", 14, "character varying(10)", false, engine.ColumnType{Name: "character varying", Length: iptr(10)}},
		{"varchar", "pg_catalog", -1, "character varying", false, engine.ColumnType{Name: "character varying"}},
		{"bpchar", "pg_catalog", 9, "character(5)", false, engine.ColumnType{Name: "character", Length: iptr(5)}},
		{"bit", "pg_catalog", 3, "bit(3)", false, engine.ColumnType{Name: "bit", Length: iptr(3)}},
		{"varbit", "pg_catalog", 8, "bit varying(8)", false, engine.ColumnType{Name: "bit varying", Length: iptr(8)}},
		// numeric(10,2): ((10 << 16) | 2) + 4.
		{"numeric", "pg_catalog", (10<<16 | 2) + 4, "numeric(10,2)", false, engine.ColumnType{Name: "numeric", Precision: iptr(10), Scale: iptr(2)}},
		// numeric(5,-2) on a server that takes a negative scale: the scale's
		// 11 bits read signed.
		{"numeric", "pg_catalog", (5<<16 | (0x7ff & -2)) + 4, "numeric(5,-2)", false, engine.ColumnType{Name: "numeric", Precision: iptr(5), Scale: iptr(-2)}},
		{"timestamptz", "pg_catalog", 3, "timestamp(3) with time zone", false, engine.ColumnType{Name: "timestamp with time zone", Precision: iptr(3)}},
		{"interval", "pg_catalog", 0x7fff<<16 | 2, "interval(2)", false, engine.ColumnType{Name: "interval", Precision: iptr(2)}},
		{"interval", "pg_catalog", 0x7fff<<16 | 0xffff, "interval", false, engine.ColumnType{Name: "interval"}},
		{"interval", "pg_catalog", 4<<16 | 0xffff, "interval year", false, engine.ColumnType{Name: "interval year"}},
		{"int4", "pg_catalog", 7, "integer", false, engine.ColumnType{Name: "integer"}},
		{"point", "pg_catalog", -1, "point", false, engine.ColumnType{Name: "point"}},
		{"mood", "app", -1, "app.mood", false, engine.ColumnType{Schema: "app", Name: "mood"}},
		{"mood", "app", -1, "app.mood[]", true, engine.ColumnType{Schema: "app", Name: "mood", Array: true}},
		{"geometry", "app", 1107460, "app.geometry(Point,4326)", false, engine.ColumnType{Name: "app.geometry(Point,4326)"}},
		{"cardinal_number", "information_schema", -1, "information_schema.cardinal_number", false, engine.ColumnType{Name: "information_schema.cardinal_number"}},
	}
	for _, c := range cases {
		if got := readType(c.typname, c.schema, c.typmod, c.formatted, c.array); !same(got, c.want) {
			t.Errorf("%s %d: got %+v, want %+v", c.formatted, c.typmod, got, c.want)
		}
	}
}

// A type is written in its own spelling with its parameters, and the zone
// words after the precision.
func TestTypeSQL(t *testing.T) {
	for want, typ := range map[string]engine.ColumnType{
		"integer":                        {Name: "integer"},
		"numeric(10,2)":                  {Name: "numeric", Precision: iptr(10), Scale: iptr(2)},
		"numeric(10)":                    {Name: "numeric", Precision: iptr(10)},
		"character varying(5)":           {Name: "character varying", Length: iptr(5)},
		"time(3) with time zone":         {Name: "time with time zone", Precision: iptr(3)},
		"timestamp without time zone":    {Name: "timestamp without time zone"},
		"timestamp(0) without time zone": {Name: "timestamp without time zone", Precision: iptr(0)},
		`"a""b"."c"[]`:                   {Schema: `a"b`, Name: "c", Array: true},
		"text[]":                         {Name: "text", Array: true},
	} {
		if got := typeSQL(typ); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if got := literal("it's"); got != "'it''s'" {
		t.Errorf("literal: %q", got)
	}
}

// A change of type is lossless only where the wider type holds every value.
func TestWidens(t *testing.T) {
	ty := func(name string, length, precision, scale *int) engine.ColumnType {
		return engine.ColumnType{Name: name, Length: length, Precision: precision, Scale: scale}
	}
	cases := []struct {
		from, to engine.ColumnType
		want     bool
	}{
		{ty("smallint", nil, nil, nil), ty("bigint", nil, nil, nil), true},
		{ty("bigint", nil, nil, nil), ty("integer", nil, nil, nil), false},
		{ty("integer", nil, nil, nil), ty("numeric", nil, nil, nil), true},
		{ty("integer", nil, nil, nil), ty("numeric", nil, iptr(20), nil), false},
		{ty("real", nil, nil, nil), ty("double precision", nil, nil, nil), true},
		{ty("double precision", nil, nil, nil), ty("real", nil, nil, nil), false},
		{ty("character varying", iptr(5), nil, nil), ty("text", nil, nil, nil), true},
		{ty("character", iptr(5), nil, nil), ty("text", nil, nil, nil), false},
		{ty("character varying", iptr(5), nil, nil), ty("character varying", iptr(10), nil, nil), true},
		{ty("character varying", iptr(10), nil, nil), ty("character varying", iptr(5), nil, nil), false},
		{ty("character varying", iptr(10), nil, nil), ty("character varying", nil, nil, nil), true},
		{ty("character varying", nil, nil, nil), ty("character varying", iptr(10), nil, nil), false},
		{ty("character", iptr(5), nil, nil), ty("character", iptr(5), nil, nil), true},
		{ty("numeric", nil, iptr(10), iptr(2)), ty("numeric", nil, iptr(12), iptr(3)), true},
		{ty("numeric", nil, iptr(10), iptr(2)), ty("numeric", nil, iptr(12), iptr(5)), false},
		{ty("numeric", nil, iptr(10), iptr(2)), ty("numeric", nil, iptr(10), iptr(1)), false},
		{ty("numeric", nil, iptr(10), iptr(2)), ty("numeric", nil, nil, nil), true},
		{ty("numeric", nil, nil, nil), ty("numeric", nil, iptr(10), nil), false},
		{ty("numeric", nil, iptr(5), nil), ty("numeric", nil, iptr(6), iptr(1)), true},
		{ty("bit varying", iptr(3), nil, nil), ty("bit varying", iptr(4), nil, nil), true},
		{ty("bit", iptr(3), nil, nil), ty("bit", iptr(4), nil, nil), false},
		{ty("timestamp with time zone", nil, iptr(3), nil), ty("timestamp with time zone", nil, iptr(6), nil), true},
		{ty("timestamp with time zone", nil, iptr(6), nil), ty("timestamp with time zone", nil, iptr(3), nil), false},
		{ty("timestamp with time zone", nil, iptr(3), nil), ty("timestamp with time zone", nil, nil, nil), true},
		{ty("timestamp without time zone", nil, nil, nil), ty("timestamp with time zone", nil, nil, nil), false},
		{ty("interval", nil, iptr(1), nil), ty("interval", nil, iptr(2), nil), true},
		{ty("text", nil, nil, nil), ty("character varying", nil, nil, nil), false},
		{engine.ColumnType{Name: "integer"}, engine.ColumnType{Name: "bigint", Array: true}, false},
		{engine.ColumnType{Schema: "s", Name: "integer"}, engine.ColumnType{Name: "bigint"}, false},
	}
	for _, c := range cases {
		if got := widens(c.from, c.to); got != c.want {
			t.Errorf("%+v to %+v: got %v", c.from, c.to, got)
		}
	}
}

// The writer's statements: each operation in its own statement, the effects
// and the notes as the operation's kind says, and the driver's own rules.
func TestTableWriter(t *testing.T) {
	ref := engine.Ref{Path: engine.Path{"db", "app"}, Kind: engine.KindTable, Name: "t"}
	id := engine.ColumnDef{Name: "id", Type: engine.ColumnType{Name: "integer"}}
	name := engine.ColumnDef{Name: "name", Type: engine.ColumnType{Name: "character varying", Length: iptr(10)}, Nullable: true}
	now := engine.TableDef{Name: "t", Columns: []engine.ColumnDef{id, name}}
	write := func(ops ...engine.TableOp) ([]engine.PlannedStatement, []engine.Text, error) {
		w := tableWriter{req: engine.TableRequest{Table: ref, Ops: ops}, now: &now}
		err := w.write()
		return w.statements, w.notes, err
	}
	wider, narrower := name, name
	wider.Type.Length = iptr(20)
	narrower.Type.Length = iptr(5)
	cases := []struct {
		about  string
		ops    []engine.TableOp
		texts  []string
		effect engine.Effect
		note   engine.Text
	}{
		{"a wider type", []engine.TableOp{{Kind: engine.OpChangeColumn, WasColumn: &name, Column: &wider}},
			[]string{`ALTER TABLE "app"."t" ALTER COLUMN "name" TYPE character varying(20)`}, engine.EffectDestructive, noteRewrite},
		{"a narrower type", []engine.TableOp{{Kind: engine.OpChangeColumn, WasColumn: &name, Column: &narrower}},
			[]string{`ALTER TABLE "app"."t" ALTER COLUMN "name" TYPE character varying(5)`}, engine.EffectDestructive, noteLossy},
		{"a drop of a column", []engine.TableOp{{Kind: engine.OpDropColumn, WasColumn: &name}},
			[]string{`ALTER TABLE "app"."t" DROP COLUMN "name"`}, engine.EffectDestructive, noteDropsWith},
		{"a comment", []engine.TableOp{{Kind: engine.OpTableComment, Comment: "it's"}},
			[]string{`COMMENT ON TABLE "app"."t" IS 'it''s'`}, engine.EffectStructure, ""},
		{"an emptied comment", []engine.TableOp{{Kind: engine.OpTableComment, WasComment: "x"}},
			[]string{`COMMENT ON TABLE "app"."t" IS NULL`}, engine.EffectStructure, ""},
		{"an index with a condition", []engine.TableOp{{Kind: engine.OpMakeIndex, Index: &engine.IndexDef{Name: "ix",
			Parts: []engine.IndexPart{{Column: "name", Descending: true}}, Condition: "id > 0", Options: map[string]string{optMethod: "btree"}}}},
			[]string{`CREATE INDEX "ix" ON "app"."t" USING "btree" ("name" DESC) WHERE (id > 0)`}, engine.EffectStructure, noteBlocksWrites},
		{"a truncate", []engine.TableOp{{Kind: engine.OpTruncateTable}},
			[]string{`TRUNCATE TABLE "app"."t"`}, engine.EffectDestructive, noteEmpties},
	}
	for _, c := range cases {
		got, notes, err := write(c.ops...)
		if err != nil {
			t.Errorf("%s: %v", c.about, err)
			continue
		}
		if len(got) != len(c.texts) {
			t.Errorf("%s: %+v", c.about, got)
			continue
		}
		for i, s := range got {
			if s.Text != c.texts[i] || s.Effect != c.effect {
				t.Errorf("%s: got %q %v, want %q %v", c.about, s.Text, s.Effect, c.texts[i], c.effect)
			}
		}
		if c.note != "" && !containsText(notes, c.note) {
			t.Errorf("%s: notes %v lack %s", c.about, notes, c.note)
		}
	}
	// A default the person wrote that is not one expression is refused with
	// the operation's index.
	bad := engine.ColumnDef{Name: "x", Type: engine.ColumnType{Name: "integer"}, Nullable: true,
		Default: &engine.ColumnDefault{Kind: engine.DefaultExpression, Text: "1); DROP TABLE t; --"}}
	if _, _, err := write(engine.TableOp{Kind: engine.OpTableComment, Comment: "a"}, engine.TableOp{Kind: engine.OpAddColumn, Column: &bad}); err == nil {
		t.Errorf("a default of two statements is written")
	} else if in, ok := err.(*engine.InputError); !ok || in.Index != 1 {
		t.Errorf("the refusal: %v", err)
	}
}

func containsText(list []engine.Text, t engine.Text) bool {
	for _, x := range list {
		if x == t {
			return true
		}
	}
	return false
}

// The driver's own rules: names of at most 63 bytes, an identity column with
// no default and of no array, a scale with a precision and within it.
func TestOwnRules(t *testing.T) {
	ref := engine.Ref{Path: engine.Path{"db", "app"}, Kind: engine.KindTable, Name: "t"}
	col := func(c engine.ColumnDef) engine.TableRequest {
		return engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpAddColumn, Column: &c}}}
	}
	ok := engine.ColumnDef{Name: "x", Type: engine.ColumnType{Name: "integer"}, Options: map[string]string{optIdentity: engine.IdentityAlways}}
	if err := ownRules(col(ok)); err != nil {
		t.Fatalf("a valid column: %v", err)
	}
	long := ok
	long.Name = strings.Repeat("x", 64)
	defaulted := ok
	defaulted.Default = &engine.ColumnDefault{Kind: engine.DefaultValue, Text: "1"}
	array := ok
	array.Type.Array = true
	scaleOnly := engine.ColumnDef{Name: "x", Type: engine.ColumnType{Name: "numeric", Scale: iptr(2)}}
	scaleOver := engine.ColumnDef{Name: "x", Type: engine.ColumnType{Name: "numeric", Precision: iptr(2), Scale: iptr(3)}}
	for i, c := range []engine.ColumnDef{long, defaulted, array, scaleOnly, scaleOver} {
		if err := ownRules(col(c)); err == nil {
			t.Errorf("column %d breaks a rule unseen", i)
		}
	}
	renamed := engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpRenameTable, Name: strings.Repeat("é", 32)}}}
	if err := ownRules(renamed); err == nil {
		t.Errorf("a name of 64 bytes is taken")
	}
}

// character and bit are written with their length: without one they are of
// length one, which the table reads back as a length the request did not give.
func TestFixedLengthsAreRequired(t *testing.T) {
	for _, name := range []string{"character", "bit"} {
		if c, ok := catByName(name); !ok || c.length == nil || !c.length.Required {
			t.Errorf("%s: %+v", name, c)
		}
	}
}

// A default is read as a value only where the server's text of it is exactly
// a constant of the column's own type, as get_const_expr in ruleutils.c
// writes one (readDefault); anything else stays an expression of that text.
func TestADefaultIsReadAsAValueOnlyWhereItIsOne(t *testing.T) {
	text := []string{"character varying(20)", "character varying"}
	for _, c := range []struct {
		expr   string
		class  engine.TypeClass
		labels []string
		value  string // "" reads as an expression
	}{
		{"'plain'::character varying", engine.ClassText, text, "plain"},
		{"'it''s'::character varying(20)", engine.ClassText, text, "it's"},
		{"''::character varying", engine.ClassText, text, ""},
		{`'a\b'::character varying`, engine.ClassText, text, `a\b`},
		{"42", engine.ClassInteger, []string{"integer"}, "42"},
		{"'-42'::integer", engine.ClassInteger, []string{"integer"}, "-42"},
		{"'5'::bigint", engine.ClassInteger, []string{"bigint"}, "5"},
		{"1.50", engine.ClassDecimal, []string{"numeric(10,2)", "numeric"}, "1.50"},
		{"1.50::numeric(10,2)", engine.ClassDecimal, []string{"numeric(10,2)", "numeric"}, "1.50"},
		{"true", engine.ClassBoolean, []string{"boolean"}, "true"},
		{"'x'::text", engine.ClassText, text, ""},
		{"'plain'::character varying || 'x'::text", engine.ClassText, text, ""},
		{"'plain'", engine.ClassText, text, ""},
		{"42", engine.ClassText, text, ""},
		{"true", engine.ClassInteger, []string{"integer"}, ""},
		{"now()", engine.ClassDateTimeZone, []string{"timestamp with time zone"}, ""},
		{"NULL::s.dom", engine.ClassText, []string{"s.dom"}, ""},
		{"nextval('t_id_seq'::regclass)", engine.ClassInteger, []string{"integer"}, ""},
		{"'unterminated", engine.ClassText, text, ""},
		{"(42 + 1)", engine.ClassInteger, []string{"integer"}, ""},
	} {
		got := readDefault(c.expr, c.class, strings.HasPrefix(c.expr, "NULL::s."), c.labels...)
		switch {
		case got == nil:
			t.Errorf("%s reads as no default", c.expr)
		case c.value == "" && c.expr != "''::character varying":
			if got.Kind != engine.DefaultExpression || got.Text != c.expr {
				t.Errorf("%s reads as %+v, want the expression", c.expr, *got)
			}
		case got.Kind != engine.DefaultValue || got.Text != c.value:
			t.Errorf("%s reads as %+v, want the value %q", c.expr, *got, c.value)
		}
	}
	// NULL cast to the column's own type is no default; to a domain, which
	// it overrides, or to another type, an expression.
	if got := readDefault("NULL::character varying", engine.ClassText, false, text...); got != nil {
		t.Errorf("NULL cast to the column's own type reads as %+v", *got)
	}
	if got := readDefault("NULL::s.dom", engine.ClassText, true, "s.dom"); got == nil || got.Kind != engine.DefaultExpression {
		t.Errorf("NULL cast to a domain reads as %+v", got)
	}
	if got := readDefault("NULL::text", engine.ClassText, false, text...); got == nil || got.Kind != engine.DefaultExpression {
		t.Errorf("NULL cast to another type reads as %+v", got)
	}
}

// Which NOT NULL constraints are the column's own (columnsNotNull): every
// validated one that children inherit, whatever its name; not a NOT VALID or a
// NO INHERIT one.
func TestColumnsNotNull(t *testing.T) {
	for _, cs := range []struct {
		columns              []string
		validated, noInherit bool
		own                  bool
	}{
		{[]string{"a"}, true, false, true},
		{[]string{"a"}, false, false, false},
		{[]string{"a"}, true, true, false},
		{[]string{"a"}, false, true, false},
		{nil, true, false, false},
		{[]string{"a", "b"}, true, false, false},
	} {
		if got := columnsNotNull(cs.columns, cs.validated, cs.noInherit); got != cs.own {
			t.Errorf("%+v: %v", cs, got)
		}
	}
}
