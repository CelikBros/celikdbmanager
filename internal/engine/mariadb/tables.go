package mariadb

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Changes of a table's structure: plan, show, run (engine.Tables;
// docs/DRIVER-MODEL.md). On MariaDB only: no MySQL server was run, and every
// statement carries MariaDB's SET STATEMENT.
//
// A plan is one statement: CREATE TABLE, DROP TABLE, TRUNCATE TABLE, or one
// ALTER TABLE that holds every operation of the request ("ALTER TABLE":
// alter_specification [, alter_specification] ..., table options among them).
// MariaDB makes such a statement whole or not at all ("Atomic DDL", 10.6:
// CREATE, DROP, RENAME and ALTER TABLE are atomic: a statement that fails, or
// a crash in the middle of it, leaves the table as it was), so the plan is
// all-or-nothing; and it commits at once ("Implicit commits"), so nothing of
// it can be undone afterwards.
//
// The statement carries its own limits and mode (SET STATEMENT ... FOR,
// "SET STATEMENT"): lock_wait_timeout, engine.StructureLockWait, for the
// table's metadata lock, which an ALTER TABLE waits for while another session
// reads or writes the table ("Metadata Locking"; error 1205,
// engine.CodeLocked); max_statement_time, the run's limit; and sql_mode
// STRICT_ALL_TABLES, ERROR_FOR_DIVISION_BY_ZERO and NO_ENGINE_SUBSTITUTION
// (changeMode): a value that a change of type would cut or convert is an
// error, not a warning ("SQL_MODE"), and a storage engine the server lacks is
// refused, not replaced. The warnings left after the statement (SHOW
// WARNINGS) are answered with the result: the statement has committed.
//
// The text of a statement is read by the server under the connection's own
// sql_mode before SET STATEMENT applies, so the driver writes it for that
// mode: it asks the connection's sql_mode and character set first (tableMode)
// and writes literals and reads expressions as the server will. A connection
// whose reading the driver does not know (modeOf, withCharset) is refused.
//
// A run reads the table again on one connection and refuses where it is no
// longer what the plan was made from (CodeStructureChanged); between that read
// and the statement another session could still change the table, since the
// engine has no transaction around a change of structure: the statement then
// fails on its own terms, or acts on the table as it is.
//
// The caution of a change of structure: none. A DEFAULT, a CHECK and a
// generated column cannot call a stored function ("CREATE TABLE": "Stored
// functions ... are not allowed" in each), and no trigger runs for a change of
// structure.

// Texts of the structure forms and of a plan's notes (tabletexts.go).
const (
	tableEngine     engine.Text = "mariadb.table.engine"
	tableCollation  engine.Text = "mariadb.table.collation"
	serverDefault   engine.Text = "mariadb.table.server_default"
	columnUnsigned  engine.Text = "mariadb.column.unsigned"
	columnAuto      engine.Text = "mariadb.column.auto_increment"
	columnCollation engine.Text = "mariadb.column.collation"
	tableDefault    engine.Text = "mariadb.column.table_default"
	indexKind       engine.Text = "mariadb.index.kind"
	indexPlain      engine.Text = "mariadb.index.kind.plain"
	indexFulltext   engine.Text = "mariadb.index.kind.fulltext"
	indexSpatial    engine.Text = "mariadb.index.kind.spatial"

	noteCopies       engine.Text = "mariadb.table.note.copies"
	noteLossy        engine.Text = "mariadb.table.note.lossy"
	noteChecksRows   engine.Text = "mariadb.table.note.checks_rows"
	noteDropsWith    engine.Text = "mariadb.table.note.drops_with"
	noteEmpties      engine.Text = "mariadb.table.note.empties"
	noteDrops        engine.Text = "mariadb.table.note.drops"
	noteCollationNew engine.Text = "mariadb.table.note.collation_new"
	noteCommits      engine.Text = "mariadb.table.note.commits"
)

// maxName is the longest name the server takes, in characters ("Identifier
// Names": 64 characters for a database, a table, a column, an index and a
// constraint).
const maxName = 64

// The engine's own choices, by their keys.
const (
	optEngine    = "engine"
	optCollation = "collation"
	optUnsigned  = "unsigned"
	optAuto      = "auto_increment"
	optKind      = "kind"
)

// catType is one type of the driver's catalogue: its name, as COLUMNS.DATA_TYPE
// writes it, and its parameters. The bounds are the server's ("Data Types":
// DECIMAL(M,D) M up to 65, D up to 38; BIT(M) M from 1 to 64; CHAR and BINARY
// up to 255; VARCHAR and VARBINARY up to 65,532 bytes in a row, which the
// server checks itself for a column's character set; TIME, DATETIME and
// TIMESTAMP up to 6 fractional digits; SET up to 64 members). BIT, CHAR and
// BINARY without a length are of length one, which the table reads back as a
// length the request did not give: the length is required.
type catType struct {
	name                     string
	length, precision, scale *engine.TypeParam
	values                   bool
}

func param(min, max int, required bool) *engine.TypeParam {
	return &engine.TypeParam{Min: min, Max: max, Required: required}
}

var catalogue = []catType{
	{name: "tinyint"}, {name: "smallint"}, {name: "mediumint"}, {name: "int"}, {name: "bigint"},
	{name: "decimal", precision: param(1, 65, false), scale: param(0, 38, false)},
	{name: "float"}, {name: "double"},
	{name: "bit", length: param(1, 64, true)},
	{name: "char", length: param(0, 255, true)},
	{name: "varchar", length: param(0, 65532, true)},
	{name: "binary", length: param(0, 255, true)},
	{name: "varbinary", length: param(0, 65532, true)},
	{name: "tinytext"}, {name: "text"}, {name: "mediumtext"}, {name: "longtext"},
	{name: "tinyblob"}, {name: "blob"}, {name: "mediumblob"}, {name: "longblob"},
	{name: "enum", values: true}, {name: "set", values: true},
	{name: "date"},
	{name: "time", precision: param(0, 6, false)},
	{name: "datetime", precision: param(0, 6, false)},
	{name: "timestamp", precision: param(0, 6, false)},
	{name: "year"}, {name: "uuid"}, {name: "inet4"}, {name: "inet6"},
}

func catByName(name string) (catType, bool) {
	i := slices.IndexFunc(catalogue, func(c catType) bool { return c.name == name })
	if i < 0 {
		return catType{}, false
	}
	return catalogue[i], true
}

// maxSetValues is the most members a SET takes ("SET Data Type").
const maxSetValues = 64

var (
	numericClasses = []engine.TypeClass{engine.ClassInteger, engine.ClassDecimal, engine.ClassFloat}
	textClasses    = []engine.TypeClass{engine.ClassText, engine.ClassEnum, engine.ClassSet}
)

// tableFormIn reads the form on p: the catalogue, the storage engines the
// server offers (information_schema.ENGINES, SUPPORT YES or DEFAULT,
// "Information Schema ENGINES Table") and its collations by their full names
// (below).
func (s *session) tableFormIn(ctx context.Context, p *pinned) (engine.TableForm, error) {
	f := engine.TableForm{
		ColumnFor: map[string][]engine.TypeClass{optUnsigned: numericClasses, optAuto: {engine.ClassInteger}, optCollation: textClasses},
		Actions:   []string{engine.ActionNoAction, engine.ActionRestrict, engine.ActionCascade, engine.ActionSetNull},
	}
	for _, c := range catalogue {
		f.Types = append(f.Types, engine.TypeInfo{Name: c.name, Class: classOf(c.name), Length: c.length,
			Precision: c.precision, Scale: c.scale, Values: c.values})
	}
	engines := engine.Field{Key: optEngine, Kind: engine.FieldChoice, Label: tableEngine,
		Choices: []engine.Choice{{Value: "", Label: serverDefault}}}
	err := p.eachRead(ctx, `SELECT ENGINE FROM information_schema.ENGINES WHERE SUPPORT IN ('YES', 'DEFAULT')
		ORDER BY CAST(ENGINE AS BINARY)`, nil, func(rows *sql.Rows) error {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		engines.Choices = append(engines.Choices, engine.Choice{Value: name})
		return nil
	})
	if err != nil {
		return f, err
	}
	// A collation is named in a column's and a table's description by its
	// full name (COLUMNS.COLLATION_NAME, TABLES.TABLE_COLLATION), which since
	// MariaDB 10.10 is not always the name COLLATIONS lists: a collation of
	// the Unicode Collation Algorithm 14.0.0 is listed once without its
	// character set (uca1400_ai_ci) and applies to many, each by a full name
	// of its own (utf8mb4_uca1400_ai_ci). Those full names are in
	// COLLATION_CHARACTER_SET_APPLICABILITY.FULL_COLLATION_NAME ("Information
	// Schema COLLATION_CHARACTER_SET_APPLICABILITY Table"); a server without
	// that column names every collation fully in COLLATIONS.
	var full int
	if _, err := p.one(ctx, `SELECT COUNT(*) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = 'information_schema'
		AND TABLE_NAME = 'COLLATION_CHARACTER_SET_APPLICABILITY' AND COLUMN_NAME = 'FULL_COLLATION_NAME'`, nil, &full); err != nil {
		return f, err
	}
	collationQuery := `SELECT COLLATION_NAME FROM information_schema.COLLATIONS ORDER BY CAST(COLLATION_NAME AS BINARY)`
	if full > 0 {
		collationQuery = `SELECT DISTINCT FULL_COLLATION_NAME FROM information_schema.COLLATION_CHARACTER_SET_APPLICABILITY
			ORDER BY CAST(FULL_COLLATION_NAME AS BINARY)`
	}
	var collations []engine.Choice
	err = p.eachRead(ctx, collationQuery,
		nil, func(rows *sql.Rows) error {
			var name string
			if err := rows.Scan(&name); err != nil {
				return err
			}
			collations = append(collations, engine.Choice{Value: name})
			return nil
		})
	if err != nil {
		return f, err
	}
	f.Table = []engine.Field{engines, {Key: optCollation, Kind: engine.FieldChoice, Label: tableCollation,
		Choices: append([]engine.Choice{{Value: "", Label: serverDefault}}, collations...)}}
	f.Column = []engine.Field{
		{Key: optUnsigned, Kind: engine.FieldToggle, Label: columnUnsigned, Default: "false"},
		{Key: optAuto, Kind: engine.FieldToggle, Label: columnAuto, Default: "false"},
		{Key: optCollation, Kind: engine.FieldChoice, Label: columnCollation,
			Choices: append([]engine.Choice{{Value: "", Label: tableDefault}}, collations...)},
	}
	f.Index = []engine.Field{{Key: optKind, Kind: engine.FieldChoice, Label: indexKind, Choices: []engine.Choice{
		{Value: "", Label: indexPlain}, {Value: "fulltext", Label: indexFulltext}, {Value: "spatial", Label: indexSpatial}}}}
	return f, nil
}

func (s *session) TableForm(ctx context.Context, container engine.Path) (engine.TableForm, error) {
	ctx, done := s.bind(ctx)
	defer done()
	if err := s.settings.listed.CheckPath(container); err != nil {
		return engine.TableForm{}, err
	}
	if !s.mariadb {
		return engine.TableForm{}, errNoStructure
	}
	if len(container) != 1 {
		return engine.TableForm{}, notFound("%s is not a database", strings.Join(container, "."))
	}
	var f engine.TableForm
	err := s.withConn(ctx, func(p *pinned) error {
		var err error
		f, err = s.tableFormIn(ctx, p)
		return err
	})
	return f, err
}

var (
	errNoStructure = &engine.Error{Code: engine.CodeNotSupported, Position: -1,
		Message: "this driver changes the structure of tables on MariaDB only"}
	errTooLong = &engine.Error{Code: engine.CodeNotSupported, Position: -1,
		Message: "the table holds a default, an expression or a comment longer than the tool edits (64 KiB); change it in the console"}
	errTableReplanned = engine.StructureChanged("the statement the tool would write now is no longer the plan's: the table, " +
		"or how the connection reads SQL, changed since the plan was made; nothing was changed")
)

// structureCut is one character over the contract's bound of a text, so that a
// longer one is seen.
var structureCut = strconv.Itoa(engine.MaxStructureText + 1)

// tableDefIn reads a table on p from information_schema (TABLES, COLUMNS,
// STATISTICS, TABLE_CONSTRAINTS, KEY_COLUMN_USAGE, REFERENTIAL_CONSTRAINTS,
// CHECK_CONSTRAINTS; "Information Schema Tables"). found is false where the
// database holds no table, view or sequence of the name. Only a base table
// outside the server's own schemas is described: a view, a sequence and a
// system-versioned table are refused.
//
// On MariaDB a unique key is an index ("CREATE TABLE": UNIQUE KEY), so every
// unique key, made as a constraint or as an index, is described as a unique
// index; the primary key is the one key described as a constraint.
func (s *session) tableDefIn(ctx context.Context, p *pinned, ref engine.Ref) (engine.TableDef, bool, error) {
	db, name := ref.Path[0], ref.Name
	args := []any{db, db, name, name}
	var (
		def                                 = engine.TableDef{Name: name}
		tableType, storage, collation, note sql.NullString
		tooLong                             bool
	)
	long := func(texts ...string) {
		for _, t := range texts {
			tooLong = tooLong || len(t) > engine.MaxStructureText
		}
	}
	found, err := p.read(ctx, `SELECT TABLE_TYPE, ENGINE, TABLE_COLLATION, TABLE_COMMENT FROM information_schema.TABLES
		WHERE `+sameName("TABLE_SCHEMA")+` AND `+sameName("TABLE_NAME"), args, &tableType, &storage, &collation, &note)
	if err != nil || !found {
		return def, found, err
	}
	if tableType.String != "BASE TABLE" || slices.Contains(systemSchemas, any(strings.ToLower(db))) {
		return def, true, &engine.Error{Code: engine.CodeNotSupported, Position: -1,
			Message: "this relation is not a table whose structure the tool changes (a view, a sequence, a system-versioned table or a table of the server's own)"}
	}
	def.Comment = note.String
	def.Options = map[string]string{optEngine: storage.String, optCollation: collation.String}
	long(def.Comment)

	err = p.eachRead(ctx, `SELECT COLUMN_NAME, COLUMN_TYPE, DATA_TYPE, IS_NULLABLE, LEFT(COLUMN_DEFAULT, `+structureCut+`), EXTRA,
			LEFT(GENERATION_EXPRESSION, `+structureCut+`), COLUMN_COMMENT, COALESCE(COLLATION_NAME, ''),
			CHARACTER_MAXIMUM_LENGTH, NUMERIC_PRECISION, NUMERIC_SCALE, DATETIME_PRECISION, IS_GENERATED
		FROM information_schema.COLUMNS WHERE `+sameName("TABLE_SCHEMA")+` AND `+sameName("TABLE_NAME")+`
		ORDER BY ORDINAL_POSITION`, args, func(rows *sql.Rows) error {
		var (
			c                                   engine.ColumnDef
			columnType, dataType, nullable      string
			deflt, generation                   sql.NullString
			extra, coll, isGenerated            string
			charLength, precision, scale, dtPre sql.NullInt64
		)
		if err := rows.Scan(&c.Name, &columnType, &dataType, &nullable, &deflt, &extra, &generation, &c.Comment, &coll,
			&charLength, &precision, &scale, &dtPre, &isGenerated); err != nil {
			return err
		}
		c.Nullable = nullable == "YES"
		c.Type = readType(columnType, dataType, charLength, precision, scale, dtPre)
		class := classOf(dataType)
		if _, ok := catByName(c.Type.Name); !ok {
			class = engine.ClassOther
		}
		lower := strings.ToLower(columnType)
		switch {
		case class == engine.ClassInteger:
			c.Options = map[string]string{optUnsigned: strconv.FormatBool(strings.Contains(lower, " unsigned")),
				optAuto: strconv.FormatBool(strings.Contains(strings.ToLower(extra), "auto_increment"))}
		case slices.Contains(numericClasses, class):
			c.Options = map[string]string{optUnsigned: strconv.FormatBool(strings.Contains(lower, " unsigned"))}
		case slices.Contains(textClasses, class):
			c.Options = map[string]string{optCollation: coll}
		}
		// What the tool does not edit stays in Extra: the attributes EXTRA
		// names (ON UPDATE, INVISIBLE, ...) but those the description holds
		// otherwise, and ZEROFILL ("Information Schema COLUMNS Table").
		// COMPRESSED is not among them: COLUMN_TYPE carries it
		// ("varchar(100) /*M!100301 COMPRESSED*/"), so the type is read whole
		// (readType) and a CHANGE COLUMN restates it, seen on the lab's 10.11
		// and 11.8 (TestAColumnChangeKeepsWhatItCannotRestate).
		var rest []string
		for _, word := range []string{"auto_increment", "VIRTUAL GENERATED", "STORED GENERATED", "PERSISTENT GENERATED"} {
			extra = strings.ReplaceAll(extra, word, "")
		}
		if e := strings.TrimSpace(extra); e != "" {
			rest = append(rest, e)
		}
		if strings.Contains(lower, " zerofill") {
			rest = append(rest, "zerofill")
		}
		c.Extra = strings.Join(rest, " ")
		if isGenerated == "ALWAYS" {
			g := generation.String
			c.Generated = &g
		} else if deflt.Valid {
			c.Default = readDefault(deflt.String)
		}
		long(deflt.String, generation.String, c.Comment)
		def.Columns = append(def.Columns, c)
		return nil
	})
	if err != nil {
		return def, true, err
	}

	// The keys and indexes (STATISTICS): one row per part, in order.
	type part struct {
		index, column, collation, kind string
		unique                         bool
		subPart                        sql.NullInt64
	}
	var parts []part
	err = p.eachRead(ctx, `SELECT INDEX_NAME, NON_UNIQUE = 0, COLUMN_NAME, SUB_PART, COALESCE(COLLATION, ''), INDEX_TYPE
		FROM information_schema.STATISTICS WHERE `+sameName("TABLE_SCHEMA")+` AND `+sameName("TABLE_NAME")+`
		ORDER BY CAST(INDEX_NAME AS BINARY), SEQ_IN_INDEX`, args, func(rows *sql.Rows) error {
		var x part
		if err := rows.Scan(&x.index, &x.unique, &x.column, &x.subPart, &x.collation, &x.kind); err != nil {
			return err
		}
		parts = append(parts, x)
		return nil
	})
	if err != nil {
		return def, true, err
	}
	var primary *engine.ConstraintDef
	for _, x := range parts {
		ip := engine.IndexPart{Column: x.column, Descending: x.collation == "D"}
		if x.subPart.Valid {
			n := int(x.subPart.Int64)
			ip.Length = &n
		}
		if x.index == "PRIMARY" {
			if primary == nil {
				primary = &engine.ConstraintDef{Kind: engine.ConstraintPrimary, Name: "PRIMARY"}
			}
			primary.Columns = append(primary.Columns, x.column)
			primary.Definition += partText(primary.Definition, ip)
			continue
		}
		if n := len(def.Indexes); n == 0 || def.Indexes[n-1].Name != x.index {
			ix := engine.IndexDef{Name: x.index, Unique: x.unique, Options: map[string]string{optKind: ""}}
			switch x.kind {
			case "FULLTEXT":
				ix.Options[optKind] = "fulltext"
			case "SPATIAL":
				ix.Options[optKind] = "spatial"
			case "BTREE":
			default:
				ix.Definition = "USING " + x.kind
			}
			def.Indexes = append(def.Indexes, ix)
		}
		ix := &def.Indexes[len(def.Indexes)-1]
		ix.Parts = append(ix.Parts, ip)
	}
	var constraints []engine.ConstraintDef
	if primary != nil {
		primary.Definition = "PRIMARY KEY (" + primary.Definition + ")"
		constraints = append(constraints, *primary)
	}

	// Foreign keys: REFERENTIAL_CONSTRAINTS for the actions, KEY_COLUMN_USAGE
	// for the columns in order.
	err = p.eachRead(ctx, `SELECT r.CONSTRAINT_NAME, r.UPDATE_RULE, r.DELETE_RULE, k.COLUMN_NAME, k.REFERENCED_TABLE_SCHEMA,
			k.REFERENCED_TABLE_NAME, k.REFERENCED_COLUMN_NAME
		FROM information_schema.REFERENTIAL_CONSTRAINTS r
		JOIN information_schema.KEY_COLUMN_USAGE k ON k.CONSTRAINT_SCHEMA = r.CONSTRAINT_SCHEMA
			AND k.TABLE_NAME = r.TABLE_NAME AND k.CONSTRAINT_NAME = r.CONSTRAINT_NAME
		WHERE `+sameName("r.CONSTRAINT_SCHEMA")+` AND `+sameName("r.TABLE_NAME")+` AND k.REFERENCED_TABLE_NAME IS NOT NULL
		ORDER BY CAST(r.CONSTRAINT_NAME AS BINARY), k.ORDINAL_POSITION`, args, func(rows *sql.Rows) error {
		var name, onUpdate, onDelete, column, tdb, table, tcolumn string
		if err := rows.Scan(&name, &onUpdate, &onDelete, &column, &tdb, &table, &tcolumn); err != nil {
			return err
		}
		if n := len(constraints); n == 0 || constraints[n-1].Kind != engine.ConstraintForeign || constraints[n-1].Name != name {
			constraints = append(constraints, engine.ConstraintDef{Kind: engine.ConstraintForeign, Name: name,
				Target:   &engine.Ref{Path: engine.Path{tdb}, Kind: engine.KindTable, Name: table},
				OnUpdate: actionOf(onUpdate), OnDelete: actionOf(onDelete)})
		}
		k := &constraints[len(constraints)-1]
		k.Columns = append(k.Columns, column)
		k.TargetColumns = append(k.TargetColumns, tcolumn)
		return nil
	})
	if err != nil {
		return def, true, err
	}
	// A check written with its column is also told in its Extra
	// (withColumnCheck).
	err = p.eachRead(ctx, `SELECT CONSTRAINT_NAME, LEFT(CHECK_CLAUSE, `+structureCut+`), LEVEL FROM information_schema.CHECK_CONSTRAINTS
		WHERE `+sameName("CONSTRAINT_SCHEMA")+` AND `+sameName("TABLE_NAME")+`
		ORDER BY CAST(CONSTRAINT_NAME AS BINARY)`, args, func(rows *sql.Rows) error {
		k := engine.ConstraintDef{Kind: engine.ConstraintCheck}
		var level string
		if err := rows.Scan(&k.Name, &k.Expression, &level); err != nil {
			return err
		}
		long(k.Expression)
		withColumnCheck(def.Columns, k.Name, level, k.Expression)
		constraints = append(constraints, k)
		return nil
	})
	if err != nil {
		return def, true, err
	}
	slices.SortStableFunc(constraints, func(a, b engine.ConstraintDef) int { return strings.Compare(a.Name, b.Name) })
	def.Constraints = constraints
	if tooLong {
		return def, true, errTooLong
	}
	return def, true, nil
}

// withColumnCheck tells a check written with its column ("CONSTRAINT":
// "CHECK(expression) given as part of a column definition"; "Information
// Schema CHECK_CONSTRAINTS Table": LEVEL Column, the constraint bearing the
// column's name) in that column's Extra as well: it belongs to the column's
// definition, which a CHANGE COLUMN restates without it, dropping the check
// without a word, so such a change is refused. After a RENAME COLUMN the
// constraint keeps the old name while its clause reads the new one, so every
// column the clause names is told too. Seen on the lab's 10.11 and 11.8
// (TestAColumnChangeKeepsWhatItCannotRestate). Column names are not case
// sensitive ("Identifier Case Sensitivity"); the clause quotes them.
func withColumnCheck(columns []engine.ColumnDef, name, level, clause string) {
	if !strings.EqualFold(level, "Column") {
		return
	}
	lower := strings.ToLower(clause)
	for i := range columns {
		c := &columns[i]
		if strings.EqualFold(c.Name, name) || strings.Contains(lower, strings.ToLower(quote(c.Name))) {
			c.Extra = strings.TrimSpace(c.Extra + " CHECK (" + clause + ")")
		}
	}
}

// partText writes one part of a key for its definition.
func partText(before string, p engine.IndexPart) string {
	text := quote(p.Column)
	if p.Length != nil {
		text += "(" + strconv.Itoa(*p.Length) + ")"
	}
	if before != "" {
		text = ", " + text
	}
	return text
}

func actionOf(rule string) string {
	return map[string]string{"NO ACTION": engine.ActionNoAction, "RESTRICT": engine.ActionRestrict, "CASCADE": engine.ActionCascade,
		"SET NULL": engine.ActionSetNull, "SET DEFAULT": engine.ActionSetDefault}[rule]
}

// readType turns a column's type as COLUMNS writes it into the request's
// terms: a type of the catalogue with its parameters, where writing it again
// gives what COLUMN_TYPE says (without the display width of an integer and of
// YEAR, which MariaDB still shows, and without UNSIGNED and ZEROFILL, which
// are options); any other type by COLUMN_TYPE whole.
func readType(columnType, dataType string, charLength, precision, scale, dtPrecision sql.NullInt64) engine.ColumnType {
	whole := engine.ColumnType{Name: columnType}
	c, ok := catByName(dataType)
	if !ok {
		return whole
	}
	t := engine.ColumnType{Name: c.name}
	n := func(v sql.NullInt64) *int {
		if !v.Valid {
			return nil
		}
		x := int(v.Int64)
		return &x
	}
	switch {
	case c.values:
		t.Values = choices(columnType)
	case c.length != nil && (c.name == "bit"):
		t.Length = n(precision)
	case c.length != nil:
		t.Length = n(charLength)
	case c.precision != nil && c.scale != nil:
		t.Precision, t.Scale = n(precision), n(scale)
	case c.precision != nil:
		if dtPrecision.Valid && dtPrecision.Int64 > 0 {
			t.Precision = n(dtPrecision)
		}
	}
	got := strings.ToLower(columnType)
	for _, word := range []string{" unsigned", " zerofill"} {
		got = strings.ReplaceAll(got, word, "")
	}
	want := strings.ToLower(typeSQL(t, mode{backslashes: true}))
	if !c.values && got != want {
		if i := strings.IndexByte(got, '('); i < 0 || got[:i] != want || (!isIntegerName(c.name) && c.name != "year") {
			return whole
		}
	}
	return t
}

func isIntegerName(name string) bool {
	switch name {
	case "tinyint", "smallint", "mediumint", "int", "bigint":
		return true
	}
	return false
}

// readDefault reads COLUMN_DEFAULT ("Information Schema COLUMNS Table": SQL
// NULL "means that the column has no default"; since 10.2.7 "literals are
// quoted to distinguish them from expressions"). SQL NULL is no default, and
// so is the word NULL: a default of NULL is the same as none
// (engine.ColumnDef.Default), and a column that may not be NULL cannot have
// it. A quoted literal is a value when every quote and backslash in it is one
// of the escapes of "String Literals" that stand for one character (two
// quotes, and a backslash before ' " \ 0 b n r t Z); a plain number is a
// value; anything else, a literal with another escape among them (\% and \_
// keep their backslash, so the text does not say the value for certain),
// stays an expression of the text, which writes it again as it is. (Seen on
// the lab's 11.8: the server doubles a quote and writes a backslash, a line
// feed, a carriage return and a NUL as \\, \n, \r and \0, every other
// character as it is; TestTableOptionsAndTheRunLimitOnTheServer reads each
// back as made.)
func readDefault(text string) *engine.ColumnDefault {
	switch {
	case text == "NULL":
		return nil
	case isPlainNumber(text):
		return &engine.ColumnDefault{Kind: engine.DefaultValue, Text: text}
	}
	if v, ok := unquoteLiteral(text); ok {
		return &engine.ColumnDefault{Kind: engine.DefaultValue, Text: v}
	}
	return &engine.ColumnDefault{Kind: engine.DefaultExpression, Text: text}
}

// literalEscapes are the escapes of "String Literals" that stand for one
// character.
var literalEscapes = map[byte]byte{'\'': '\'', '"': '"', '\\': '\\', '0': 0, 'b': '\b', 'n': '\n', 'r': '\r', 't': '\t', 'Z': 0x1a}

// unquoteLiteral reads a string literal in quotes, with no prefix and nothing
// after it, whose every quote and backslash is an escape of literalEscapes.
func unquoteLiteral(text string) (string, bool) {
	if len(text) < 2 || text[0] != '\'' || text[len(text)-1] != '\'' {
		return "", false
	}
	inner := text[1 : len(text)-1]
	var b strings.Builder
	for i := 0; i < len(inner); i++ {
		switch inner[i] {
		case '\'':
			if i+1 >= len(inner) || inner[i+1] != '\'' {
				return "", false
			}
			b.WriteByte('\'')
			i++
		case '\\':
			if i+1 >= len(inner) {
				return "", false
			}
			c, ok := literalEscapes[inner[i+1]]
			if !ok {
				return "", false
			}
			b.WriteByte(c)
			i++
		default:
			b.WriteByte(inner[i])
		}
	}
	return b.String(), true
}

func isPlainNumber(text string) bool {
	t := strings.TrimPrefix(text, "-")
	if t == "" {
		return false
	}
	dot := false
	for i := 0; i < len(t); i++ {
		switch {
		case t[i] >= '0' && t[i] <= '9':
		case t[i] == '.' && !dot && i > 0 && i < len(t)-1:
			dot = true
		default:
			return false
		}
	}
	return true
}

func (s *session) TableDef(ctx context.Context, ref engine.Ref) (engine.TableDef, error) {
	ctx, done := s.bind(ctx)
	defer done()
	if err := s.settings.listed.CheckRef(ref); err != nil {
		return engine.TableDef{}, err
	}
	if !s.mariadb {
		return engine.TableDef{}, errNoStructure
	}
	if len(ref.Path) != 1 {
		return engine.TableDef{}, notFound("%s is not inside a database", ref.Name)
	}
	var def engine.TableDef
	err := s.withConn(ctx, func(p *pinned) error {
		var (
			found bool
			err   error
		)
		def, found, err = s.tableDefIn(ctx, p, ref)
		if err == nil && !found {
			err = notFound("there is no table %s", ref.Name)
		}
		return err
	})
	return def, err
}

// tableMode asks how the connection reads a text: its sql_mode and character
// set ("Server System Variables"). A reading the driver does not know is
// refused.
func (s *session) tableMode(ctx context.Context, p *pinned) (mode, error) {
	var sqlMode, charset string
	if _, err := p.one(ctx, "SELECT @@SESSION.sql_mode, @@SESSION.character_set_client", nil, &sqlMode, &charset); err != nil {
		return mode{}, err
	}
	return writingMode(sqlMode, charset)
}

// writingMode decides from the connection's sql_mode and character_set_client
// how the driver writes a statement for it, or refuses a reading it does not
// know (modeOf, withCharset).
func writingMode(sqlMode, charset string) (mode, error) {
	m := modeOf(sqlMode).withCharset(charset)
	if m.opaque {
		return m, &engine.Error{Code: engine.CodeNotSupported, Position: -1,
			Message: "the connection reads SQL in a mode or a character set the tool does not write for; nothing was planned"}
	}
	return m, nil
}

// literal writes a text as a string literal read under m: a quote doubled, and
// a backslash doubled where it escapes ("String Literals").
func literal(text string, m mode) string {
	if m.backslashes {
		text = strings.ReplaceAll(text, `\`, `\\`)
	}
	return "'" + strings.ReplaceAll(text, "'", "''") + "'"
}

// typeSQL writes a type of the catalogue with its parameters, an enum's and a
// set's values as literals read under m.
func typeSQL(t engine.ColumnType, m mode) string {
	text := t.Name
	switch {
	case len(t.Values) > 0:
		vals := make([]string, len(t.Values))
		for i, v := range t.Values {
			vals[i] = literal(v, m)
		}
		text += "(" + strings.Join(vals, ",") + ")"
	case t.Precision != nil && t.Scale != nil:
		text += "(" + strconv.Itoa(*t.Precision) + "," + strconv.Itoa(*t.Scale) + ")"
	case t.Precision != nil:
		text += "(" + strconv.Itoa(*t.Precision) + ")"
	case t.Length != nil:
		text += "(" + strconv.Itoa(*t.Length) + ")"
	}
	return text
}

// checkExpression takes a text the person wrote as one expression, as the
// server's lexer reads it under m, or refuses it with the reason: no token the
// lexer cannot tell (open, touching, unread), no executed comment, no
// statement end, no comment (anything but white space between tokens: the
// lexer leaves comments out), no variable, parentheses balanced
// and never closed before they open. Written in the driver's own parentheses,
// such a text cannot leave them.
func checkExpression(text string, m mode) string {
	tokens := whole(text, m)
	if len(tokens) == 0 {
		return "is empty"
	}
	depth, prev := 0, 0
	for _, t := range tokens {
		if strings.TrimLeft(text[prev:t.start], " \t\n\r\f\v") != "" {
			return "holds a comment"
		}
		prev = t.end
		switch {
		case t.open:
			return "ends inside a string or a quoted name"
		case t.kind == tokMarker:
			return "holds an executed comment"
		case t.touch || t.unread:
			return "holds what the tool cannot tell how the server reads"
		case t.kind == tokOther && t.word == "@":
			// A placeholder ("?") is a byte the lexer does not read
			// (unread, above).
			return "holds a variable"
		case t.kind == tokOther && t.word == ";":
			return "holds the end of a statement"
		case t.kind == tokOther && t.word == "(":
			depth++
		case t.kind == tokOther && t.word == ")":
			depth--
		}
		if depth < 0 {
			return "closes a parenthesis it did not open"
		}
	}
	if strings.TrimLeft(text[prev:], " \t\n\r\f\v") != "" {
		return "holds a comment"
	}
	if depth != 0 {
		return "leaves a parenthesis open"
	}
	return ""
}

// tableWriter writes the statement and the notes of a plan.
type tableWriter struct {
	req    engine.TableRequest
	m      mode
	effect engine.Effect
	notes  []engine.Text
	specs  []string
	// quiet holds, by the place of its spec, what the classifier is asked
	// of a column change that keeps the column's type, and check the
	// statement it is asked of (write; "" for a statement other than ALTER
	// TABLE, which it is asked of as written).
	quiet map[int]string
	check string
}

func (w *tableWriter) note(notes ...engine.Text) {
	for _, n := range notes {
		if !slices.Contains(w.notes, n) {
			w.notes = append(w.notes, n)
		}
	}
}

func (w *tableWriter) destroys() { w.effect = engine.EffectDestructive }

func (w *tableWriter) expression(i int, what, text string) (string, error) {
	if m := checkExpression(text, w.m); m != "" {
		return "", &engine.InputError{Field: "ops", Index: i,
			Message: "gives " + what + " that the tool does not take as one expression: it " + m}
	}
	return "(" + text + ")", nil
}

// columnSQL writes a column definition ("CREATE TABLE", column_definition):
// the type, UNSIGNED, the collation, NULL or NOT NULL, the default,
// AUTO_INCREMENT, the comment.
func (w *tableWriter) columnSQL(i int, c engine.ColumnDef) (string, error) {
	text := quote(c.Name) + " " + typeSQL(c.Type, w.m)
	if c.Options[optUnsigned] == "true" {
		text += " UNSIGNED"
	}
	if coll := c.Options[optCollation]; coll != "" {
		text += " COLLATE " + quote(coll)
	}
	if c.Nullable {
		text += " NULL"
	} else {
		text += " NOT NULL"
	}
	if d := c.Default; d != nil {
		switch d.Kind {
		case engine.DefaultValue:
			text += " DEFAULT " + literal(d.Text, w.m)
		case engine.DefaultNull:
			text += " DEFAULT NULL"
		default:
			e, err := w.expression(i, "a default", d.Text)
			if err != nil {
				return "", err
			}
			text += " DEFAULT " + e
		}
	}
	if c.Options[optAuto] == "true" {
		text += " AUTO_INCREMENT"
	}
	if c.Comment != "" {
		text += " COMMENT " + literal(c.Comment, w.m)
	}
	return text, nil
}

func names(list []string) string {
	out := make([]string, len(list))
	for i, n := range list {
		out[i] = quote(n)
	}
	return strings.Join(out, ", ")
}

var actionSQL = map[string]string{engine.ActionNoAction: "NO ACTION", engine.ActionRestrict: "RESTRICT",
	engine.ActionCascade: "CASCADE", engine.ActionSetNull: "SET NULL"}

// constraintSQL writes a constraint ("CREATE TABLE": PRIMARY KEY, UNIQUE,
// FOREIGN KEY ... REFERENCES, CHECK).
func (w *tableWriter) constraintSQL(i int, k engine.ConstraintDef) (string, error) {
	text := ""
	if k.Name != "" && k.Kind != engine.ConstraintPrimary {
		text = "CONSTRAINT " + quote(k.Name) + " "
	}
	switch k.Kind {
	case engine.ConstraintPrimary:
		text += "PRIMARY KEY (" + names(k.Columns) + ")"
	case engine.ConstraintUnique:
		text += "UNIQUE (" + names(k.Columns) + ")"
	case engine.ConstraintForeign:
		text += "FOREIGN KEY (" + names(k.Columns) + ") REFERENCES " + qualified(*k.Target) + " (" + names(k.TargetColumns) + ")"
		if k.OnUpdate != "" {
			text += " ON UPDATE " + actionSQL[k.OnUpdate]
		}
		if k.OnDelete != "" {
			text += " ON DELETE " + actionSQL[k.OnDelete]
		}
	case engine.ConstraintCheck:
		e, err := w.expression(i, "a check's condition", k.Expression)
		if err != nil {
			return "", err
		}
		text += "CHECK " + e
	}
	return text, nil
}

// indexSQL writes an index ("CREATE TABLE": index_definition): its kind, its
// name, its parts each with a prefix length and DESC where given.
func indexSQL(ix engine.IndexDef) string {
	text := "INDEX "
	switch {
	case ix.Options[optKind] == "fulltext":
		text = "FULLTEXT INDEX "
	case ix.Options[optKind] == "spatial":
		text = "SPATIAL INDEX "
	case ix.Unique:
		text = "UNIQUE INDEX "
	}
	if ix.Name != "" {
		text += quote(ix.Name) + " "
	}
	parts := make([]string, len(ix.Parts))
	for j, p := range ix.Parts {
		parts[j] = partText("", p)
		if p.Descending {
			parts[j] += " DESC"
		}
	}
	return text + "(" + strings.Join(parts, ", ") + ")"
}

func place(p *engine.ColumnPlace) string {
	switch {
	case p == nil:
		return ""
	case p.First:
		return " FIRST"
	}
	return " AFTER " + quote(p.After)
}

// tableOptions writes a table's options ("CREATE TABLE": table_option).
func (w *tableWriter) tableOptions(options map[string]string, was map[string]string) []string {
	var out []string
	if v := options[optEngine]; v != "" && v != was[optEngine] {
		out = append(out, "ENGINE = "+quote(v))
	}
	if v := options[optCollation]; v != "" && v != was[optCollation] {
		out = append(out, "COLLATE = "+quote(v))
	}
	return out
}

// widens reports whether a change of a column keeps every value as it is: the
// same signedness and collation, and a wider integer, a DECIMAL of at least as
// many digits on each side of the point, DOUBLE from FLOAT, a longer VARCHAR or
// VARBINARY, a larger member of the TEXT or BLOB family, more fractional
// digits of a time, an ENUM or a SET whose members are the old ones followed by
// more ("Data Types"; "ENUM": a member's number is its place). Every other
// change of type may change or lose a value, or fail on one.
func widens(was, now engine.ColumnDef) bool {
	from, to := was.Type, now.Type
	if was.Options[optUnsigned] != now.Options[optUnsigned] || was.Options[optCollation] != now.Options[optCollation] {
		return false
	}
	rank := func(list []string, name string) int { return slices.Index(list, name) + 1 }
	for _, family := range [][]string{{"tinyint", "smallint", "mediumint", "int", "bigint"},
		{"tinytext", "text", "mediumtext", "longtext"}, {"tinyblob", "blob", "mediumblob", "longblob"}} {
		if f, t := rank(family, from.Name), rank(family, to.Name); f > 0 && t >= f {
			return true
		}
	}
	switch {
	case from.Name == "float" && to.Name == "double":
		return true
	case from.Name == to.Name && (from.Name == "varchar" || from.Name == "varbinary" || from.Name == "char"):
		return to.Length != nil && from.Length != nil && *to.Length >= *from.Length
	case from.Name == to.Name && (from.Name == "time" || from.Name == "datetime" || from.Name == "timestamp"):
		return to.Precision != nil && (from.Precision == nil || *to.Precision >= *from.Precision)
	case from.Name == to.Name && (from.Name == "enum" || from.Name == "set"):
		return len(to.Values) >= len(from.Values) && slices.Equal(to.Values[:len(from.Values)], from.Values)
	case from.Name == "decimal" && to.Name == "decimal":
		p := func(v *int, d int) int {
			if v == nil {
				return d
			}
			return *v
		}
		fp, fs, tp, ts := p(from.Precision, 10), p(from.Scale, 0), p(to.Precision, 10), p(to.Scale, 0)
		return ts >= fs && tp-ts >= fp-fs
	}
	return false
}

// write writes the plan's statement.
func (w *tableWriter) write() (string, error) {
	t := qualified(w.req.Table)
	w.effect = engine.EffectStructure
	w.quiet, w.check = map[int]string{}, ""
	for i, op := range w.req.Ops {
		switch op.Kind {
		case engine.OpMakeTable:
			var parts []string
			for _, c := range op.Table.Columns {
				text, err := w.columnSQL(i, c)
				if err != nil {
					return "", err
				}
				parts = append(parts, text)
			}
			for _, k := range op.Table.Constraints {
				text, err := w.constraintSQL(i, k)
				if err != nil {
					return "", err
				}
				parts = append(parts, text)
			}
			for _, ix := range op.Table.Indexes {
				parts = append(parts, indexSQL(ix))
			}
			text := "CREATE TABLE " + t + " (" + strings.Join(parts, ", ") + ")"
			for _, o := range w.tableOptions(op.Table.Options, nil) {
				text += " " + o
			}
			if op.Table.Comment != "" {
				text += " COMMENT = " + literal(op.Table.Comment, w.m)
			}
			return text, nil
		case engine.OpDropTable:
			w.destroys()
			w.note(noteDrops)
			return "DROP TABLE " + t, nil
		case engine.OpTruncateTable:
			w.destroys()
			w.note(noteEmpties)
			return "TRUNCATE TABLE " + t, nil
		case engine.OpRenameTable:
			// The new name in the table's own database: a name alone is
			// read in the connection's default database, and the
			// connection has none ("ALTER TABLE", RENAME TO).
			w.specs = append(w.specs, "RENAME TO "+qualified(engine.Ref{Path: w.req.Table.Path, Kind: engine.KindTable, Name: op.Name}))
		case engine.OpTableComment:
			w.specs = append(w.specs, "COMMENT = "+literal(op.Comment, w.m))
		case engine.OpTableOptions:
			opts := w.tableOptions(op.Options, op.WasOptions)
			if v, ok := op.Options[optCollation]; ok && v != op.WasOptions[optCollation] {
				w.note(noteCollationNew)
			}
			if v, ok := op.Options[optEngine]; ok && v != op.WasOptions[optEngine] {
				w.note(noteCopies)
			}
			w.specs = append(w.specs, opts...)
		case engine.OpAddColumn:
			text, err := w.columnSQL(i, *op.Column)
			if err != nil {
				return "", err
			}
			if !op.Column.Nullable && op.Column.Default == nil {
				w.note(noteChecksRows)
			}
			w.note(noteCopies)
			w.specs = append(w.specs, "ADD COLUMN "+text+place(op.Place))
		case engine.OpDropColumn:
			w.destroys()
			w.note(noteDropsWith, noteCopies)
			w.specs = append(w.specs, "DROP COLUMN "+quote(op.WasColumn.Name))
		case engine.OpRenameColumn:
			w.specs = append(w.specs, "RENAME COLUMN "+quote(op.WasColumn.Name)+" TO "+quote(op.Name))
		case engine.OpChangeColumn:
			if op.WasColumn.Extra != "" {
				return "", &engine.InputError{Field: "ops", Index: i, Message: "changes a column with attributes the tool " +
					"does not edit (its description's extra), which the change would lose; change it in the console"}
			}
			was, col := *op.WasColumn, *op.Column
			if engine.SameColumn(was, col) && op.Place == nil {
				// Nothing of the column changes: nothing is written for it.
				continue
			}
			// CHANGE COLUMN restates the column's whole definition ("ALTER
			// TABLE", MariaDB: CHANGE COLUMN "works like MODIFY COLUMN except
			// that you can also change the name"; MODIFY COLUMN: "you should
			// specify all attributes for the new column"), so what it may lose
			// is told by what differs. A new type, signedness or collation may
			// change or lose a value unless it widens (widens). A new name, a
			// default or a comment touch no value. NOT NULL where NULL was
			// allowed runs under STRICT_ALL_TABLES (changeMode; "SQL_MODE":
			// "Statements with invalid or missing data are aborted and rolled
			// back"; without strict mode MariaDB "will automatically adjust
			// invalid values"), so a NULL in the column makes the server refuse
			// the change, and no value is changed: seen on the lab's 11.8 for
			// InnoDB and Aria (TestAColumnChangeIsClassedByWhatChanges).
			typed := !engine.SameType(was.Type, col.Type) || was.Options[optUnsigned] != col.Options[optUnsigned] ||
				was.Options[optCollation] != col.Options[optCollation]
			if typed {
				w.note(noteCopies)
				if !widens(was, col) {
					w.destroys()
					w.note(noteLossy)
				}
			}
			if was.Nullable && !col.Nullable {
				w.note(noteChecksRows)
			}
			text, err := w.columnSQL(i, col)
			if err != nil {
				return "", err
			}
			// AUTO_INCREMENT turned on gives every row whose value in the
			// column is 0 (or NULL) a new number ("AUTO_INCREMENT"; "SQL_MODE",
			// NO_AUTO_VALUE_ON_ZERO, which changeMode does not set: "Normally
			// both zero and NULL generate new AUTO_INCREMENT values", also
			// "when adding an AUTO_INCREMENT attribute with the ALTER TABLE
			// statement"): a value changes, so the classifier's word stands.
			// Turned off, or kept on while something else changes (a 0
			// stored under NO_AUTO_VALUE_ON_ZERO stays 0), it changes no
			// value. Seen on the lab's 11.8 for InnoDB and Aria
			// (TestAColumnChangeIsClassedByWhatChanges).
			numbers := was.Options[optAuto] != "true" && col.Options[optAuto] == "true"
			if !numbers && (!typed || (widens(was, col) && was.Type.Name != "float")) {
				// The classifier, which takes any CHANGE for destructive,
				// is asked of the same definition as an added column
				// (check): every text of the person's in it is read all the
				// same. A wider type keeps every value as it is; FLOAT made
				// DOUBLE keeps the stored number, but the server shows it
				// with other digits (a FLOAT 0.1 reads back as a DOUBLE
				// 0.10000000149011612), so the classifier's word stands
				// there.
				w.quiet[len(w.specs)] = "ADD COLUMN " + text + place(op.Place)
			}
			w.specs = append(w.specs, "CHANGE COLUMN "+quote(was.Name)+" "+text+place(op.Place))
		case engine.OpAddConstraint:
			text, err := w.constraintSQL(i, *op.Constraint)
			if err != nil {
				return "", err
			}
			w.note(noteChecksRows, noteCopies)
			w.specs = append(w.specs, "ADD "+text)
		case engine.OpDropConstraint:
			w.destroys()
			k := op.WasConstraint
			switch k.Kind {
			case engine.ConstraintPrimary:
				w.note(noteCopies)
				w.specs = append(w.specs, "DROP PRIMARY KEY")
			case engine.ConstraintForeign:
				w.specs = append(w.specs, "DROP FOREIGN KEY "+quote(k.Name))
			default:
				w.specs = append(w.specs, "DROP CONSTRAINT "+quote(k.Name))
			}
		case engine.OpMakeIndex:
			if op.Index.Unique {
				w.note(noteChecksRows)
			}
			w.note(noteCopies)
			w.specs = append(w.specs, "ADD "+indexSQL(*op.Index))
		case engine.OpDropIndex:
			w.destroys()
			w.specs = append(w.specs, "DROP INDEX "+quote(op.WasIndex.Name))
		case engine.OpRenameIndex:
			w.specs = append(w.specs, "RENAME INDEX "+quote(op.WasIndex.Name)+" TO "+quote(op.Name))
		}
	}
	if len(w.specs) == 0 {
		return "", &engine.InputError{Field: "ops", Index: -1, Message: "changes nothing of the table"}
	}
	check := slices.Clone(w.specs)
	for at, spec := range w.quiet {
		check[at] = spec
	}
	w.check = "ALTER TABLE " + t + " " + strings.Join(check, ", ")
	return "ALTER TABLE " + t + " " + strings.Join(w.specs, ", "), nil
}

// tableSet is the SET STATEMENT a plan's statement begins with (see the top of
// the file).
func tableSet(limit time.Duration) string {
	return "SET STATEMENT lock_wait_timeout = " + strconv.FormatInt(int64(engine.StructureLockWait/time.Second), 10) +
		", max_statement_time = " + strconv.FormatFloat(limit.Seconds(), 'f', 3, 64) +
		", sql_mode = '" + changeMode + "' FOR "
}

// ownRules holds a request to what this engine adds to the contract: every
// name within maxName characters and not ending in a space ("Identifier
// Names"); a SET of at most maxSetValues members; a FULLTEXT or SPATIAL index
// neither unique nor descending nor of a prefix.
func ownRules(req engine.TableRequest) error {
	bad := func(n string) bool {
		return len([]rune(n)) > maxName || strings.HasSuffix(n, " ")
	}
	nameErr := func(i int) error {
		return &engine.InputError{Field: "ops", Index: i, Message: "gives a name longer than " + strconv.Itoa(maxName) +
			" characters or ending in a space, which the server refuses"}
	}
	column := func(i int, c *engine.ColumnDef) error {
		if c == nil {
			return nil
		}
		if bad(c.Name) {
			return nameErr(i)
		}
		if c.Type.Name == "set" && len(c.Type.Values) > maxSetValues {
			return &engine.InputError{Field: "ops", Index: i, Message: "gives a SET of more than " + strconv.Itoa(maxSetValues) + " members"}
		}
		return nil
	}
	index := func(i int, ix *engine.IndexDef) error {
		if ix == nil {
			return nil
		}
		if bad(ix.Name) {
			return nameErr(i)
		}
		if ix.Options[optKind] != "" {
			for _, p := range ix.Parts {
				if ix.Unique || p.Descending || p.Length != nil {
					return &engine.InputError{Field: "ops", Index: i, Message: "gives a full-text or spatial index that is unique, descending or of a prefix"}
				}
			}
		}
		return nil
	}
	if bad(req.Table.Name) {
		return &engine.InputError{Field: "table", Index: -1, Message: "has a name longer than " + strconv.Itoa(maxName) +
			" characters or ending in a space"}
	}
	for i, op := range req.Ops {
		if bad(op.Name) || (op.Constraint != nil && bad(op.Constraint.Name)) {
			return nameErr(i)
		}
		if err := column(i, op.Column); err != nil {
			return err
		}
		if err := index(i, op.Index); err != nil {
			return err
		}
		if op.Table != nil {
			for j := range op.Table.Columns {
				if err := column(i, &op.Table.Columns[j]); err != nil {
					return err
				}
			}
			for j := range op.Table.Indexes {
				if err := index(i, &op.Table.Indexes[j]); err != nil {
					return err
				}
			}
			for _, k := range op.Table.Constraints {
				if bad(k.Name) {
					return nameErr(i)
				}
			}
		}
	}
	return nil
}

// tablePlanned is what planTableIn made.
type tablePlanned struct {
	def       *engine.TableDef
	statement engine.PlannedStatement
	notes     []engine.Text
}

// planTableIn makes a plan on p: the connection's reading, the form and the
// table read, the request held to them, the statement written.
func (s *session) planTableIn(ctx context.Context, p *pinned, req engine.TableRequest) (tablePlanned, error) {
	var out tablePlanned
	m, err := s.tableMode(ctx, p)
	if err != nil {
		return out, err
	}
	form, err := s.tableFormIn(ctx, p)
	if err != nil {
		return out, err
	}
	def, found, err := s.tableDefIn(ctx, p, req.Table)
	if err != nil {
		return out, err
	}
	if found {
		out.def = &def
	} else {
		ok, err := s.schemaExists(ctx, p, req.Table.Path[0])
		if err != nil {
			return out, err
		}
		if !ok || slices.Contains(systemSchemas, any(strings.ToLower(req.Table.Path[0]))) {
			return out, notFound("there is no database %s the tool makes tables in", req.Table.Path[0])
		}
	}
	if err := engine.CheckTableRequest(s.features, form, out.def, req); err != nil {
		return out, err
	}
	if err := ownRules(req); err != nil {
		return out, err
	}
	limit := req.Timeout
	if limit <= 0 {
		limit = engine.StructureRunTimeout
	}
	w := &tableWriter{req: req, m: m}
	text, err := w.write()
	if err != nil {
		return out, err
	}
	// The classifier's word is asked of the statement the driver wrote, read
	// under the connection's mode as the server reads it: the prefix only
	// bounds its time and sets the mode it runs in, which the classifier
	// asks about wherever a person writes it (classifyText, SET STATEMENT),
	// but which here is the driver's own (changeMode). A column change that
	// keeps the column's type is asked of as the same definition added
	// (tableWriter.check): the classifier takes every CHANGE for destructive,
	// while the driver knows what such a change keeps.
	effect := w.effect
	check := text
	if w.check != "" {
		check = w.check
	}
	if got := classifyText(check, whole(check, m), m); effect != engine.EffectDestructive &&
		(got == engine.EffectUnknown || got == engine.EffectDestructive) {
		effect = got
	}
	text = tableSet(limit) + text
	w.note(noteCommits)
	out.statement = engine.PlannedStatement{Text: text, Effect: effect}
	out.notes = w.notes
	return out, nil
}

func (s *session) PlanTable(ctx context.Context, req engine.TableRequest) (engine.TableChange, error) {
	ctx, done := s.bind(ctx)
	defer done()
	if err := s.settings.listed.CheckTable(req); err != nil {
		return nil, err
	}
	if !s.mariadb {
		return nil, errNoStructure
	}
	if len(req.Table.Path) != 1 {
		return nil, notFound("%s is not inside a database", req.Table.Name)
	}
	var planned tablePlanned
	err := s.withConn(ctx, func(p *pinned) error {
		var err error
		planned, err = s.planTableIn(ctx, p, req)
		return err
	})
	if err != nil {
		return nil, err
	}
	plan := engine.TablePlan{Table: req.Table, Statements: []engine.PlannedStatement{planned.statement},
		AllOrNothing: true, Notes: planned.notes}
	return &tableChange{s: s, req: req, plan: plan, def: planned.def}, nil
}

// tableChange is a planned change of a table's structure.
type tableChange struct {
	s    *session
	req  engine.TableRequest
	plan engine.TablePlan
	def  *engine.TableDef
	ran  atomic.Bool
}

func (c *tableChange) Plan() engine.TablePlan { return c.plan }

var errTableChanged = engine.StructureChanged("the table is no longer what the plan was made from; nothing was changed")

var errTableGone = engine.StructureChanged("the table no longer exists, or no longer under its name; nothing was changed")

func (c *tableChange) Run(ctx context.Context) (engine.TableResult, error) {
	var none engine.TableResult
	if !c.ran.CompareAndSwap(false, true) {
		return none, errSpent
	}
	s := c.s
	ctx, done := s.bind(ctx)
	defer done()
	limit := c.req.Timeout
	if limit <= 0 {
		limit = engine.StructureRunTimeout
	}
	// The statement's own limit stops it first; the context's, a little
	// later, ends it with KILL QUERY (watch).
	ctx, cancel := context.WithTimeout(ctx, limit+engine.StructureTimeout+5*time.Second)
	defer cancel()
	p, err := s.pin(ctx)
	if err != nil {
		return none, err
	}
	defer p.release()
	// The table is read again and compared with the plan's before anything
	// else is asked of the request, so that a table dropped or made since the
	// plan answers that, not what the request would say of it now.
	def, found, err := s.tableDefIn(ctx, p, c.req.Table)
	switch {
	case err != nil:
		return none, err
	case c.def != nil && !found:
		return none, errTableGone
	case c.def == nil && found, found && !engine.SameTable(def, *c.def):
		return none, errTableChanged
	}
	// The statement is written again on the connection that runs it, under
	// that connection's reading (tableMode), and must be the plan's.
	planned, err := s.planTableIn(ctx, p, c.req)
	switch {
	case err != nil:
		return none, err
	case !samePlan([]engine.PlannedStatement{planned.statement}, c.plan.Statements):
		return none, errTableReplanned
	}
	out := engine.TableResult{Container: slices.Clone(c.req.Table.Path)}
	for _, st := range c.plan.Statements {
		if err := p.exec(ctx, st.Text); err != nil {
			return none, s.readWrap(err)
		}
		err := p.each(ctx, "SHOW WARNINGS", nil, func(rows *sql.Rows) error {
			var (
				level, message string
				code           int
			)
			if err := rows.Scan(&level, &code, &message); err != nil {
				return err
			}
			if len(out.Warnings) < 16 {
				out.Warnings = append(out.Warnings, bound(s.scrub(level+" "+strconv.Itoa(code)+": "+message)))
			}
			return nil
		})
		if err != nil {
			// The statement has run; only its warnings could not be read.
			out.Warnings = append(out.Warnings, "the server's warnings could not be read")
		}
	}
	table := c.req.Table
	table.Path = slices.Clone(table.Path)
	for _, op := range c.req.Ops {
		switch op.Kind {
		case engine.OpRenameTable:
			table.Name = op.Name
		case engine.OpDropTable:
			return out, nil
		}
	}
	out.Table = &table
	return out, nil
}
