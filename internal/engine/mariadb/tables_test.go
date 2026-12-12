package mariadb

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

func iptr(v int) *int { return &v }

// The expressions a person writes are one expression under the connection's
// reading, or refused, each with its reason.
func TestCheckExpression(t *testing.T) {
	plain := modeOf("STRICT_ALL_TABLES")
	ansi := modeOf("ANSI_QUOTES")
	for _, c := range []struct {
		text string
		m    mode
		want string
	}{
		{"concat('x', 'y')", plain, ""},
		{"`a` > 0 AND (b IS NULL)", plain, ""},
		{"", plain, "is empty"},
		{"1); DROP TABLE x; --", plain, "closes a parenthesis it did not open"},
		{"1 -- x", plain, "holds a comment"},
		{"1 # x", plain, "holds a comment"},
		{"1 /* x */", plain, "holds a comment"},
		{"1 /*! + 2 */", plain, "holds an executed comment"},
		{"(1", plain, "leaves a parenthesis open"},
		{"1; SELECT 2", plain, "holds the end of a statement"},
		{"'open", plain, "ends inside a string or a quoted name"},
		{"'a\\'", plain, "ends inside a string or a quoted name"},
		{"'a\\'", modeOf("NO_BACKSLASH_ESCAPES"), ""},
		{"@x + 1", plain, "holds a variable"},
		{"@@sql_mode", plain, "holds a variable"},
		{"? + 1", plain, "holds what the tool cannot tell how the server reads"},
		{`"a" = 1`, plain, ""},
		{`"open`, ansi, "ends inside a string or a quoted name"},
	} {
		if got := checkExpression(c.text, c.m); got != c.want {
			t.Errorf("%q: got %q, want %q", c.text, got, c.want)
		}
	}
}

// A type as COLUMNS writes it: a type of the catalogue with its parameters
// where writing it again gives COLUMN_TYPE, the display width of an integer
// and of YEAR left out, anything else whole.
func TestReadType(t *testing.T) {
	v := func(n int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: true} }
	var none sql.NullInt64
	cases := []struct {
		columnType, dataType           string
		chars, precision, scale, dtime sql.NullInt64
		want                           engine.ColumnType
	}{
		{"int(11)", "int", none, v(10), v(0), none, engine.ColumnType{Name: "int"}},
		{"int(10) unsigned", "int", none, v(10), v(0), none, engine.ColumnType{Name: "int"}},
		{"bigint(20) unsigned zerofill", "bigint", none, v(20), v(0), none, engine.ColumnType{Name: "bigint"}},
		{"year(4)", "year", none, none, none, none, engine.ColumnType{Name: "year"}},
		{"varchar(10)", "varchar", v(10), none, none, none, engine.ColumnType{Name: "varchar", Length: iptr(10)}},
		{"char(3)", "char", v(3), none, none, none, engine.ColumnType{Name: "char", Length: iptr(3)}},
		{"bit(5)", "bit", none, v(5), none, none, engine.ColumnType{Name: "bit", Length: iptr(5)}},
		{"decimal(10,2)", "decimal", none, v(10), v(2), none, engine.ColumnType{Name: "decimal", Precision: iptr(10), Scale: iptr(2)}},
		{"datetime(3)", "datetime", none, none, none, v(3), engine.ColumnType{Name: "datetime", Precision: iptr(3)}},
		{"datetime", "datetime", none, none, none, v(0), engine.ColumnType{Name: "datetime"}},
		{"enum('a','b''c')", "enum", none, none, none, none, engine.ColumnType{Name: "enum", Values: []string{"a", "b'c"}}},
		{"text", "text", v(65535), none, none, none, engine.ColumnType{Name: "text"}},
		{"double(10,2)", "double", none, v(10), v(2), none, engine.ColumnType{Name: "double(10,2)"}},
		{"point", "point", none, none, none, none, engine.ColumnType{Name: "point"}},
		{"varchar(10)", "varchar", v(9), none, none, none, engine.ColumnType{Name: "varchar(10)"}},
	}
	for _, c := range cases {
		if got := readType(c.columnType, c.dataType, c.chars, c.precision, c.scale, c.dtime); !engine.SameType(got, c.want) {
			t.Errorf("%s: got %+v, want %+v", c.columnType, got, c.want)
		}
	}
}

// COLUMN_DEFAULT: SQL NULL and the word NULL are no default (a default of
// NULL is the same as none, and a description never gives DefaultNull); a
// quoted literal whose escapes each stand for one character and a plain
// number are values; anything else is an expression.
func TestReadDefault(t *testing.T) {
	value := func(v string) *engine.ColumnDefault { return &engine.ColumnDefault{Kind: engine.DefaultValue, Text: v} }
	expr := func(v string) *engine.ColumnDefault {
		return &engine.ColumnDefault{Kind: engine.DefaultExpression, Text: v}
	}
	cases := []struct {
		text string
		want *engine.ColumnDefault
	}{
		{"NULL", nil},
		{"'NULL'", value("NULL")},
		{"'abc'", value("abc")},
		{"''", value("")},
		{"'it''s'", value("it's")},
		{`'it\'s'`, value("it's")},
		{`'a\\b'`, value(`a\b`)},
		{`'n\nt\tr\rz\0b\bq\"c\Z'`, value("n\nt\tr\rz\x00b\bq\"c\x1a")},
		{`'%\_x'`, expr(`'%\_x'`)},
		{`'\%x'`, expr(`'\%x'`)},
		{`'a\'`, expr(`'a\'`)},
		{"'a'b'", expr("'a'b'")},
		{"'a''", expr("'a''")},
		{"'", expr("'")},
		{"_utf8mb4'x'", expr("_utf8mb4'x'")},
		{"'x' 'y'", expr("'x' 'y'")},
		{"12", value("12")},
		{"-1.5", value("-1.5")},
		{"1.", expr("1.")},
		{".5", expr(".5")},
		{"1.2.3", expr("1.2.3")},
		{"-", expr("-")},
		{"current_timestamp()", expr("current_timestamp()")},
	}
	for _, c := range cases {
		got := readDefault(c.text)
		if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
			t.Errorf("%q: got %+v, want %+v", c.text, got, c.want)
		}
	}
}

// A change of a column is lossless only where the wider type holds every
// value with the same signedness and collation.
func TestWidens(t *testing.T) {
	col := func(name string, length, precision, scale *int, values ...string) engine.ColumnDef {
		return engine.ColumnDef{Type: engine.ColumnType{Name: name, Length: length, Precision: precision, Scale: scale, Values: values}}
	}
	unsigned := col("int", nil, nil, nil)
	unsigned.Options = map[string]string{optUnsigned: "true"}
	collated := col("varchar", iptr(5), nil, nil)
	collated.Options = map[string]string{optCollation: "utf8mb4_bin"}
	cases := []struct {
		was, now engine.ColumnDef
		want     bool
	}{
		{col("tinyint", nil, nil, nil), col("bigint", nil, nil, nil), true},
		{col("bigint", nil, nil, nil), col("int", nil, nil, nil), false},
		{col("int", nil, nil, nil), unsigned, false},
		{col("tinytext", nil, nil, nil), col("longtext", nil, nil, nil), true},
		{col("blob", nil, nil, nil), col("tinyblob", nil, nil, nil), false},
		{col("text", nil, nil, nil), col("blob", nil, nil, nil), false},
		{col("float", nil, nil, nil), col("double", nil, nil, nil), true},
		{col("varchar", iptr(5), nil, nil), col("varchar", iptr(10), nil, nil), true},
		{col("varchar", iptr(10), nil, nil), col("varchar", iptr(5), nil, nil), false},
		{col("varchar", iptr(5), nil, nil), collated, false},
		{col("char", iptr(5), nil, nil), col("char", iptr(6), nil, nil), true},
		{col("char", nil, nil, nil), col("char", iptr(6), nil, nil), false},
		{col("char", iptr(5), nil, nil), col("char", nil, nil, nil), false},
		{col("varbinary", iptr(5), nil, nil), col("varbinary", iptr(6), nil, nil), true},
		{col("binary", iptr(5), nil, nil), col("binary", iptr(6), nil, nil), false},
		{col("datetime", nil, nil, nil), col("datetime", nil, iptr(3), nil), true},
		{col("datetime", nil, iptr(3), nil), col("datetime", nil, iptr(6), nil), true},
		{col("datetime", nil, iptr(3), nil), col("datetime", nil, iptr(2), nil), false},
		{col("datetime", nil, iptr(3), nil), col("datetime", nil, nil, nil), false},
		{col("enum", nil, nil, nil, "a", "b"), col("enum", nil, nil, nil, "a", "b", "c"), true},
		{col("enum", nil, nil, nil, "a", "b"), col("enum", nil, nil, nil, "b", "a", "c"), false},
		{col("set", nil, nil, nil, "a", "b"), col("set", nil, nil, nil, "a"), false},
		{col("decimal", nil, iptr(10), iptr(2)), col("decimal", nil, iptr(12), iptr(3)), true},
		{col("decimal", nil, iptr(10), iptr(2)), col("decimal", nil, iptr(12), iptr(5)), false},
		{col("decimal", nil, nil, nil), col("decimal", nil, iptr(10), nil), true},
		{col("decimal", nil, nil, nil), col("decimal", nil, iptr(9), nil), false},
		{col("decimal", nil, iptr(5), nil), col("decimal", nil, nil, iptr(1)), true},
		{col("int", nil, nil, nil), col("varchar", iptr(20), nil, nil), false},
	}
	for i, c := range cases {
		if got := widens(c.was, c.now); got != c.want {
			t.Errorf("case %d, %+v to %+v: got %v", i, c.was.Type, c.now.Type, got)
		}
	}
}

// The writer's one statement: the specifications in the order of the
// operations, the effect the worst of them, the notes as each says, and a
// refusal of what the tool would lose.
func TestTableWriter(t *testing.T) {
	ref := engine.Ref{Path: engine.Path{"app"}, Kind: engine.KindTable, Name: "t"}
	m := modeOf("STRICT_ALL_TABLES")
	name := engine.ColumnDef{Name: "name", Type: engine.ColumnType{Name: "varchar", Length: iptr(10)}, Nullable: true}
	wider, narrower := name, name
	wider.Type.Length = iptr(20)
	narrower.Type.Length = iptr(5)
	write := func(ops ...engine.TableOp) (*tableWriter, string, error) {
		w := &tableWriter{req: engine.TableRequest{Table: ref, Ops: ops}, m: m}
		text, err := w.write()
		return w, text, err
	}
	cases := []struct {
		about  string
		ops    []engine.TableOp
		text   string
		effect engine.Effect
		note   engine.Text
	}{
		{"a wider column", []engine.TableOp{{Kind: engine.OpChangeColumn, WasColumn: &name, Column: &wider}},
			"ALTER TABLE `app`.`t` CHANGE COLUMN `name` `name` varchar(20) NULL", engine.EffectStructure, noteCopies},
		{"a narrower column", []engine.TableOp{{Kind: engine.OpChangeColumn, WasColumn: &name, Column: &narrower}},
			"ALTER TABLE `app`.`t` CHANGE COLUMN `name` `name` varchar(5) NULL", engine.EffectDestructive, noteLossy},
		{"a comment and a column placed first", []engine.TableOp{{Kind: engine.OpTableComment, Comment: `a\b'`},
			{Kind: engine.OpAddColumn, Column: &engine.ColumnDef{Name: "x", Type: engine.ColumnType{Name: "int"},
				Options: map[string]string{optUnsigned: "true", optAuto: "true"}}, Place: &engine.ColumnPlace{First: true}}},
			"ALTER TABLE `app`.`t` COMMENT = 'a\\\\b''', ADD COLUMN `x` int UNSIGNED NOT NULL AUTO_INCREMENT FIRST", engine.EffectStructure, noteChecksRows},
		{"a drop of a foreign key and an index", []engine.TableOp{
			{Kind: engine.OpDropConstraint, WasConstraint: &engine.ConstraintDef{Kind: engine.ConstraintForeign, Name: "fk"}},
			{Kind: engine.OpDropIndex, WasIndex: &engine.IndexDef{Name: "ix"}}},
			"ALTER TABLE `app`.`t` DROP FOREIGN KEY `fk`, DROP INDEX `ix`", engine.EffectDestructive, ""},
		{"a primary key dropped", []engine.TableOp{{Kind: engine.OpDropConstraint, WasConstraint: &engine.ConstraintDef{Kind: engine.ConstraintPrimary, Name: "PRIMARY"}}},
			"ALTER TABLE `app`.`t` DROP PRIMARY KEY", engine.EffectDestructive, noteCopies},
		{"an index of a prefix, descending", []engine.TableOp{{Kind: engine.OpMakeIndex, Index: &engine.IndexDef{Name: "ix", Unique: true,
			Parts: []engine.IndexPart{{Column: "name", Length: iptr(3), Descending: true}}}}},
			"ALTER TABLE `app`.`t` ADD UNIQUE INDEX `ix` (`name`(3) DESC)", engine.EffectStructure, noteChecksRows},
		{"a new table", []engine.TableOp{{Kind: engine.OpMakeTable, Table: &engine.TableDef{Name: "t",
			Columns:     []engine.ColumnDef{{Name: "id", Type: engine.ColumnType{Name: "int"}}},
			Constraints: []engine.ConstraintDef{{Kind: engine.ConstraintPrimary, Name: "PRIMARY", Columns: []string{"id"}}},
			Options:     map[string]string{optEngine: "InnoDB"}, Comment: "c"}}},
			"CREATE TABLE `app`.`t` (`id` int NOT NULL, PRIMARY KEY (`id`)) ENGINE = `InnoDB` COMMENT = 'c'", engine.EffectStructure, ""},
		{"a truncate", []engine.TableOp{{Kind: engine.OpTruncateTable}}, "TRUNCATE TABLE `app`.`t`", engine.EffectDestructive, noteEmpties},
		{"a rename, in the table's database", []engine.TableOp{{Kind: engine.OpRenameTable, Name: "u"}},
			"ALTER TABLE `app`.`t` RENAME TO `app`.`u`", engine.EffectStructure, ""},
	}
	for _, c := range cases {
		w, text, err := write(c.ops...)
		if err != nil {
			t.Errorf("%s: %v", c.about, err)
			continue
		}
		if text != c.text || w.effect != c.effect {
			t.Errorf("%s: got %s %v, want %s %v", c.about, text, w.effect, c.text, c.effect)
		}
		if c.note != "" && !strings.Contains(strings.Join(texts(w.notes), " "), string(c.note)) {
			t.Errorf("%s: notes %v lack %s", c.about, w.notes, c.note)
		}
	}
	extra := name
	extra.Extra = "on update current_timestamp()"
	if _, _, err := write(engine.TableOp{Kind: engine.OpChangeColumn, WasColumn: &extra, Column: &wider}); err == nil {
		t.Errorf("a change of a column with attributes the tool does not edit is written")
	}
	bad := engine.ColumnDef{Name: "x", Type: engine.ColumnType{Name: "int"}, Nullable: true,
		Default: &engine.ColumnDefault{Kind: engine.DefaultExpression, Text: "1 /*! + 2 */"}}
	if _, _, err := write(engine.TableOp{Kind: engine.OpAddColumn, Column: &bad}); err == nil {
		t.Errorf("a default with an executed comment is written")
	}
	if _, _, err := write(engine.TableOp{Kind: engine.OpTableOptions, Options: map[string]string{optEngine: "InnoDB"},
		WasOptions: map[string]string{optEngine: "InnoDB"}}); err == nil {
		t.Errorf("a change of nothing is written")
	}
}

func texts(list []engine.Text) []string {
	out := make([]string, len(list))
	for i, t := range list {
		out[i] = string(t)
	}
	return out
}

// The prefix a plan's statement runs under: the lock wait, the time limit,
// the mode the statement is written for.
func TestTableSet(t *testing.T) {
	want := "SET STATEMENT lock_wait_timeout = 2, max_statement_time = 300.000, sql_mode = '" + changeMode + "' FOR "
	if got := tableSet(5 * time.Minute); got != want {
		t.Errorf("got %q", got)
	}
}

// The engine's own rules: names of at most 64 characters, not ending in a
// space; a SET of at most 64 members; a full-text or spatial index neither
// unique, descending nor of a prefix.
func TestOwnRules(t *testing.T) {
	ref := engine.Ref{Path: engine.Path{"app"}, Kind: engine.KindTable, Name: "t"}
	ops := func(op engine.TableOp) engine.TableRequest {
		return engine.TableRequest{Table: ref, Ops: []engine.TableOp{op}}
	}
	if err := ownRules(ops(engine.TableOp{Kind: engine.OpRenameTable, Name: strings.Repeat("é", 64)})); err != nil {
		t.Fatalf("a name of 64 characters: %v", err)
	}
	members := make([]string, 65)
	for i := range members {
		members[i] = strings.Repeat("m", i+1)
	}
	for i, r := range []engine.TableRequest{
		ops(engine.TableOp{Kind: engine.OpRenameTable, Name: strings.Repeat("x", 65)}),
		ops(engine.TableOp{Kind: engine.OpRenameTable, Name: "x "}),
		{Table: engine.Ref{Path: engine.Path{"app"}, Kind: engine.KindTable, Name: "t "}, Ops: []engine.TableOp{{Kind: engine.OpTruncateTable}}},
		ops(engine.TableOp{Kind: engine.OpAddColumn, Column: &engine.ColumnDef{Name: "s", Type: engine.ColumnType{Name: "set", Values: members}}}),
		ops(engine.TableOp{Kind: engine.OpAddConstraint, Constraint: &engine.ConstraintDef{Name: "x ", Kind: engine.ConstraintUnique}}),
		ops(engine.TableOp{Kind: engine.OpMakeIndex, Index: &engine.IndexDef{Options: map[string]string{optKind: "fulltext"}, Unique: true, Parts: []engine.IndexPart{{Column: "a"}}}}),
		ops(engine.TableOp{Kind: engine.OpMakeIndex, Index: &engine.IndexDef{Options: map[string]string{optKind: "spatial"}, Parts: []engine.IndexPart{{Column: "a", Length: iptr(2)}}}}),
		ops(engine.TableOp{Kind: engine.OpMakeTable, Table: &engine.TableDef{Name: "t", Columns: []engine.ColumnDef{{Name: strings.Repeat("c", 65)}}}}),
		ops(engine.TableOp{Kind: engine.OpMakeTable, Table: &engine.TableDef{Name: "t", Indexes: []engine.IndexDef{{Name: "i "}}}}),
		ops(engine.TableOp{Kind: engine.OpMakeTable, Table: &engine.TableDef{Name: "t", Constraints: []engine.ConstraintDef{{Name: "k "}}}}),
	} {
		if err := ownRules(r); err == nil {
			t.Errorf("request %d breaks a rule unseen", i)
		}
	}
}

// BIT, CHAR and BINARY are written with their length: without one they are of
// length one, which the table reads back as a length the request did not give.
func TestFixedLengthsAreRequired(t *testing.T) {
	for _, name := range []string{"bit", "char", "binary"} {
		if c, ok := catByName(name); !ok || c.length == nil || !c.length.Required {
			t.Errorf("%s: %+v", name, c)
		}
	}
}

// The connection's reading decides how a statement is written: a mode and a
// character set the driver knows are taken with what they change (a
// backslash, a double quote); a mode or a character set it does not know is
// refused, each on its own.
func TestWritingMode(t *testing.T) {
	m, err := writingMode("STRICT_TRANS_TABLES,NO_BACKSLASH_ESCAPES,ANSI_QUOTES", "utf8mb4")
	if err != nil || m.backslashes || !m.ansiQuotes {
		t.Errorf("a known reading: %+v %v", m, err)
	}
	if m, err := writingMode("", "utf8mb3"); err != nil || !m.backslashes {
		t.Errorf("the empty mode: %+v %v", m, err)
	}
	for _, c := range []struct{ sqlMode, charset string }{
		{"ORACLE", "utf8mb4"},
		{"MSSQL", "utf8mb4"},
		{"STRICT_ALL_TABLES,SOMETHING_NEW", "utf8mb4"},
		{"STRICT_ALL_TABLES", "latin1"},
		{"STRICT_ALL_TABLES", "big5"},
	} {
		if _, err := writingMode(c.sqlMode, c.charset); engine.CodeOf(err) != engine.CodeNotSupported {
			t.Errorf("%s under %s: %v", c.sqlMode, c.charset, err)
		}
	}
}

// A column changed in nothing but its place is moved: the CHANGE COLUMN is
// written with its place, as a change of structure.
func TestAColumnIsMovedByItsPlaceAloneInText(t *testing.T) {
	ref := engine.Ref{Path: engine.Path{"app"}, Kind: engine.KindTable, Name: "t"}
	col := engine.ColumnDef{Name: "b", Type: engine.ColumnType{Name: "int"}, Nullable: true,
		Options: map[string]string{optUnsigned: "false", optAuto: "false"}}
	for _, c := range []struct {
		place *engine.ColumnPlace
		want  string
	}{
		{&engine.ColumnPlace{First: true}, "ALTER TABLE `app`.`t` CHANGE COLUMN `b` `b` int NULL FIRST"},
		{&engine.ColumnPlace{After: "a"}, "ALTER TABLE `app`.`t` CHANGE COLUMN `b` `b` int NULL AFTER `a`"},
	} {
		was, now := col, col
		w := &tableWriter{req: engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpChangeColumn, WasColumn: &was, Column: &now, Place: c.place}}},
			m: modeOf("STRICT_ALL_TABLES")}
		text, err := w.write()
		if err != nil || text != c.want {
			t.Errorf("a move is written as %q (%v), want %q", text, err, c.want)
			continue
		}
		effect := w.effect
		if got := classifyText(w.check, whole(w.check, modeOf("STRICT_ALL_TABLES")), modeOf("STRICT_ALL_TABLES")); effect != engine.EffectDestructive &&
			(got == engine.EffectUnknown || got == engine.EffectDestructive) {
			effect = got
		}
		if effect != engine.EffectStructure {
			t.Errorf("%s is %v, want structure", text, effect)
		}
	}
}

// A check written with its column is told in the Extra of the column it
// bears the name of, and of every column its clause names (after a RENAME
// COLUMN the constraint keeps the old name); a table's own check is not; a
// change of such a column is refused.
func TestAColumnTellsItsOwnCheck(t *testing.T) {
	columns := []engine.ColumnDef{{Name: "n"}, {Name: "M", Extra: "zerofill"}, {Name: "x"}, {Name: "m2"}, {Name: "nn"}, {Name: "y"}}
	withColumnCheck(columns, "N", "Column", "`n` > 0")
	withColumnCheck(columns, "m", "Column", "`m` < 9")
	withColumnCheck(columns, "x", "Table", "`x` > 0")
	withColumnCheck(columns, "old", "Column", "`M2` > 0")
	withColumnCheck(columns, "y", "Column", "1 > 0")
	for i, want := range []string{"CHECK (`n` > 0)", "zerofill CHECK (`m` < 9)", "", "CHECK (`M2` > 0)", "", "CHECK (1 > 0)"} {
		if columns[i].Extra != want {
			t.Errorf("%s: extra %q, want %q", columns[i].Name, columns[i].Extra, want)
		}
	}
	ref := engine.Ref{Path: engine.Path{"app"}, Kind: engine.KindTable, Name: "t"}
	was := engine.ColumnDef{Name: "n", Type: engine.ColumnType{Name: "int"}, Nullable: true, Extra: columns[0].Extra}
	col := was
	col.Extra, col.Comment = "", "new"
	w := &tableWriter{req: engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpChangeColumn, WasColumn: &was, Column: &col}}},
		m: modeOf("STRICT_ALL_TABLES")}
	if text, err := w.write(); err == nil {
		t.Errorf("a change of a column with its own check is written: %s", text)
	}
}

// A column change is classed by what changes (tableWriter, OpChangeColumn):
// its name, its default or its comment alone destroy nothing, and the
// classifier, asked of the statement it checks, says so too; a narrower type
// destroys; a change that changes nothing writes nothing.
func TestAColumnChangeIsClassedByWhatChangesInText(t *testing.T) {
	ref := engine.Ref{Path: engine.Path{"app"}, Kind: engine.KindTable, Name: "t"}
	m := modeOf("STRICT_ALL_TABLES")
	was := engine.ColumnDef{Name: "name", Type: engine.ColumnType{Name: "varchar", Length: iptr(10)}, Nullable: true,
		Default: &engine.ColumnDefault{Kind: engine.DefaultValue, Text: "a"}, Comment: "old"}
	change := func(f func(*engine.ColumnDef)) engine.ColumnDef {
		c := was
		f(&c)
		return c
	}
	cases := []struct {
		about string
		col   engine.ColumnDef
		want  engine.Effect
	}{
		{"the comment", change(func(c *engine.ColumnDef) { c.Comment = "DROP it; CHANGE it" }), engine.EffectStructure},
		{"the default", change(func(c *engine.ColumnDef) { c.Default = &engine.ColumnDefault{Kind: engine.DefaultValue, Text: "b"} }), engine.EffectStructure},
		{"no default", change(func(c *engine.ColumnDef) { c.Default = nil }), engine.EffectStructure},
		{"the name", change(func(c *engine.ColumnDef) { c.Name = "label" }), engine.EffectStructure},
		{"NOT NULL", change(func(c *engine.ColumnDef) { c.Nullable = false }), engine.EffectStructure},
		{"a narrower type", change(func(c *engine.ColumnDef) { c.Type.Length = iptr(5) }), engine.EffectDestructive},
		{"a wider type", change(func(c *engine.ColumnDef) { c.Type.Length = iptr(20) }), engine.EffectStructure},
	}
	for _, c := range cases {
		col := c.col
		w := &tableWriter{req: engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpChangeColumn, WasColumn: &was, Column: &col}}}, m: m}
		text, err := w.write()
		if err != nil {
			t.Fatalf("%s: %v", c.about, err)
		}
		effect := w.effect
		if got := classifyText(w.check, whole(w.check, m), m); effect != engine.EffectDestructive &&
			(got == engine.EffectUnknown || got == engine.EffectDestructive) {
			effect = got
		}
		if effect != c.want || !strings.HasPrefix(text, "ALTER TABLE `app`.`t` CHANGE COLUMN `name` ") {
			t.Errorf("%s: %s is %v, want %v", c.about, text, effect, c.want)
		}
	}
	// AUTO_INCREMENT turned on numbers the rows of 0 anew: the classifier's
	// word stands; turned off, or kept on while the comment changes, it
	// changes no value.
	plain := engine.ColumnDef{Name: "n", Type: engine.ColumnType{Name: "int"}, Options: map[string]string{optUnsigned: "false", optAuto: "false"}}
	auto := plain
	auto.Options = map[string]string{optUnsigned: "false", optAuto: "true"}
	noted := auto
	noted.Comment = "noted"
	for _, c := range []struct {
		about    string
		was, now engine.ColumnDef
		want     engine.Effect
	}{
		{"AUTO_INCREMENT turned on", plain, auto, engine.EffectDestructive},
		{"AUTO_INCREMENT turned off", auto, plain, engine.EffectStructure},
		{"an AUTO_INCREMENT column's comment", auto, noted, engine.EffectStructure},
	} {
		w := &tableWriter{req: engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpChangeColumn, WasColumn: &c.was, Column: &c.now}}}, m: m}
		text, err := w.write()
		if err != nil {
			t.Fatalf("%s: %v", c.about, err)
		}
		effect := w.effect
		if got := classifyText(w.check, whole(w.check, m), m); effect != engine.EffectDestructive &&
			(got == engine.EffectUnknown || got == engine.EffectDestructive) {
			effect = got
		}
		if effect != c.want {
			t.Errorf("%s: %s is %v, want %v", c.about, text, effect, c.want)
		}
	}
	// FLOAT made DOUBLE: the classifier's word stands.
	single := engine.ColumnDef{Name: "f", Type: engine.ColumnType{Name: "float"}, Nullable: true}
	double := single
	double.Type.Name = "double"
	fw := &tableWriter{req: engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpChangeColumn, WasColumn: &single, Column: &double}}}, m: m}
	if _, err := fw.write(); err != nil {
		t.Fatal(err)
	}
	if got := classifyText(fw.check, whole(fw.check, m), m); got != engine.EffectDestructive {
		t.Errorf("FLOAT made DOUBLE is checked as %v", got)
	}
	same := was
	w := &tableWriter{req: engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpChangeColumn, WasColumn: &was, Column: &same}}}, m: m}
	if text, err := w.write(); err == nil {
		t.Errorf("a change that changes nothing wrote %s", text)
	}
}
