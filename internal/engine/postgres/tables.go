package postgres

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Changes of a table's structure: plan, show, run (engine.Tables;
// docs/DRIVER-MODEL.md).
//
// A plan is made in a structure read's transaction (inRead): the form and the
// table are read from the catalogue, the request is held to both
// (engine.CheckTableRequest, then this driver's own rules), the statements are
// written, and for a superuser acting on a table that exists the caution of a
// change is computed (reachIn, write) and held to the request's token. Nothing
// is written then.
//
// A run is one transaction ("Transactional DDL": every statement used here
// runs inside a transaction block, and is undone with it). It begins with the
// lock limit of a structure read (tableBegin), takes SHARE UPDATE EXCLUSIVE on
// a table that exists ("Explicit Locking", Table-Level Locks: it conflicts
// with itself and every stronger mode, so no other change of the table's
// structure, and no VACUUM, can run while the plan runs; reads and writes of
// rows go on), reads the form and the table again and refuses where the table
// is no longer what the plan was made from, the statements written again
// are not the plan's, or the caution the plan was made under no longer holds
// (CodeStructureChanged). Then the plan's statements run,
// each as sent, under the request's time limit (statement_timeout) and the
// lock limit (lock_timeout, StructureLockWait: a statement that needs a lock
// another session holds waits that long and is then answered CodeLocked), and
// the transaction commits. Nothing of a plan stays when one of its statements
// fails: the plan is all-or-nothing.
//
// Every name is quoted by the driver (quote, "Identifiers and Key Words"), and
// a name longer than the server keeps (NAMEDATALEN - 1 = 63 bytes; a longer
// one is cut with only a NOTICE, "Identifiers and Key Words") is refused. A
// literal default is a string constant the driver writes, its quotes doubled,
// read with standard_conforming_strings on, which the run sets ("String
// Constants"); the server reads the constant as a value of the column's type
// ("Type Conversion", "Value Storage"). An expression the person writes (a
// default, a check's condition, an index's condition) is read by the driver's
// lexer (lex) and taken only as one expression (checkExpression), written in
// the driver's own parentheses.
//
// The session's pool has the search path fixed to pg_catalog and pg_temp
// (ownSearchPath): an expression that names a function or a sequence of
// another schema names that schema, or the server refuses it with its own
// error.

// Texts of the structure forms and of a plan's notes (tabletexts.go).
const (
	tableUnlogged     engine.Text = "postgresql.table.unlogged"
	tableUnloggedHelp engine.Text = "postgresql.table.unlogged.help"
	columnIdentity    engine.Text = "postgresql.column.identity"
	identityNone      engine.Text = "postgresql.column.identity.none"
	identityAlways    engine.Text = "postgresql.column.identity.always"
	identityByDefault engine.Text = "postgresql.column.identity.by_default"
	indexMethod       engine.Text = "postgresql.index.method"

	noteRewrite      engine.Text = "postgresql.table.note.rewrite"
	noteLocksOut     engine.Text = "postgresql.table.note.locks_out"
	noteBlocksWrites engine.Text = "postgresql.table.note.blocks_writes"
	noteLossy        engine.Text = "postgresql.table.note.lossy"
	noteChecksRows   engine.Text = "postgresql.table.note.checks_rows"
	noteDropsWith    engine.Text = "postgresql.table.note.drops_with"
	noteDefaultFills engine.Text = "postgresql.table.note.default_fills"
	noteEmpties      engine.Text = "postgresql.table.note.empties"
	noteDrops        engine.Text = "postgresql.table.note.drops"
)

// maxName is the longest name the server keeps, in bytes (NAMEDATALEN - 1).
const maxName = 63

// catType is one type of the driver's catalogue: the name it is shown and
// written by (format_type's spelling, "Data Types", Table 8.1), its name in
// pg_type, and its parameters.
type catType struct {
	name, typname            string
	length, precision, scale *engine.TypeParam
	zoned                    bool // time and timestamp: the zone words follow the precision
	zoneless                 bool
}

func param(min, max int) *engine.TypeParam { return &engine.TypeParam{Min: min, Max: max} }

// required is a parameter the type is not written without: character and bit
// without a length are of length one ("Character Types", "Bit String Types"),
// a type the table would read back with a length the request did not give.
func required(min, max int) *engine.TypeParam {
	return &engine.TypeParam{Min: min, Max: max, Required: true}
}

// catalogue is the driver's catalogue of column types. The bounds are the
// server's: numeric's precision up to 1000 and its scale from 0 to the
// precision ("Arbitrary Precision Numbers"; a negative scale, which 15 takes,
// is not offered); a character type's length up to 10485760 ("Character
// Types"); a bit string's up to 83886080 (the most bits a value of 10 MB
// holds; "Bit String Types" names no other); the fractional digits of a time,
// a timestamp and an interval from 0 to 6 ("Date/Time Types").
var catalogue = []catType{
	{name: "smallint", typname: "int2"},
	{name: "integer", typname: "int4"},
	{name: "bigint", typname: "int8"},
	{name: "numeric", typname: "numeric", precision: param(1, 1000), scale: param(0, 1000)},
	{name: "real", typname: "float4"},
	{name: "double precision", typname: "float8"},
	{name: "text", typname: "text"},
	{name: "character varying", typname: "varchar", length: param(1, 10485760)},
	{name: "character", typname: "bpchar", length: required(1, 10485760)},
	{name: "boolean", typname: "bool"},
	{name: "date", typname: "date"},
	{name: "time without time zone", typname: "time", precision: param(0, 6), zoneless: true},
	{name: "time with time zone", typname: "timetz", precision: param(0, 6), zoned: true},
	{name: "timestamp without time zone", typname: "timestamp", precision: param(0, 6), zoneless: true},
	{name: "timestamp with time zone", typname: "timestamptz", precision: param(0, 6), zoned: true},
	{name: "interval", typname: "interval", precision: param(0, 6)},
	{name: "bytea", typname: "bytea"},
	{name: "json", typname: "json"},
	{name: "jsonb", typname: "jsonb"},
	{name: "uuid", typname: "uuid"},
	{name: "inet", typname: "inet"},
	{name: "cidr", typname: "cidr"},
	{name: "macaddr", typname: "macaddr"},
	{name: "xml", typname: "xml"},
	{name: "money", typname: "money"},
	{name: "bit", typname: "bit", length: required(1, 83886080)},
	{name: "bit varying", typname: "varbit", length: param(1, 83886080)},
}

func catByName(name string) (catType, bool) {
	i := slices.IndexFunc(catalogue, func(c catType) bool { return c.name == name })
	if i < 0 {
		return catType{}, false
	}
	return catalogue[i], true
}

func catByTypname(typname string) (catType, bool) {
	i := slices.IndexFunc(catalogue, func(c catType) bool { return c.typname == typname })
	if i < 0 {
		return catType{}, false
	}
	return catalogue[i], true
}

// The engine's own choices, by their keys.
const (
	optUnlogged = "unlogged"
	optIdentity = "identity"
	optMethod   = "method"
)

// tableFormIn reads the form in tx: the catalogue, the types the database
// holds, and the index methods the server has.
//
// The database's types (pg_type, "pg_type"): enums, domains, ranges and
// multiranges, composite types made by CREATE TYPE (a table's row type is
// left out), and base types of extensions; not arrays (a column of any of
// them may be an array where the type has one, typarray), nor the types of
// pg_catalog, information_schema or the temporary and TOAST schemas. The
// methods of an index are pg_am's of type 'i' ("pg_am").
func (s *session) tableFormIn(ctx context.Context, tx pgx.Tx) (engine.TableForm, error) {
	f := engine.TableForm{
		Table: []engine.Field{{Key: optUnlogged, Kind: engine.FieldToggle, Label: tableUnlogged, Help: tableUnloggedHelp, Default: "false"}},
		Column: []engine.Field{{Key: optIdentity, Kind: engine.FieldChoice, Label: columnIdentity, Choices: []engine.Choice{
			{Value: "", Label: identityNone}, {Value: engine.IdentityAlways, Label: identityAlways},
			{Value: engine.IdentityByDefault, Label: identityByDefault}}}},
		ColumnFor: map[string][]engine.TypeClass{optIdentity: {engine.ClassInteger}},
		Actions:   []string{engine.ActionNoAction, engine.ActionRestrict, engine.ActionCascade, engine.ActionSetNull, engine.ActionSetDefault},
	}
	for _, c := range catalogue {
		f.Types = append(f.Types, engine.TypeInfo{Name: c.name, Class: classOf(c.typname, "b", ""), Length: c.length,
			Precision: c.precision, Scale: c.scale, Array: true})
	}
	rows, err := tx.Query(ctx, `SELECT n.nspname, t.typname, t.typtype::text, t.typcategory::text, t.typarray <> 0
		FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
		WHERE n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg\_toast%'
		  AND n.nspname NOT LIKE 'pg\_temp\_%' AND t.typisdefined AND t.typtype IN ('b', 'd', 'e', 'r', 'm', 'c')
		  AND t.typcategory <> 'A'
		  AND (t.typrelid = 0 OR (SELECT c.relkind FROM pg_class c WHERE c.oid = t.typrelid) = 'c')
		ORDER BY n.nspname COLLATE "C", t.typname COLLATE "C"
		LIMIT `+strconv.Itoa(engine.MaxTableTypes-len(catalogue)+1))
	if err != nil {
		return f, err
	}
	for rows.Next() {
		var schema, name, typtype, category string
		var array bool
		if err := rows.Scan(&schema, &name, &typtype, &category, &array); err != nil {
			rows.Close()
			return f, err
		}
		if len(f.Types) == engine.MaxTableTypes {
			f.TypesCut = true
			continue
		}
		f.Types = append(f.Types, engine.TypeInfo{Schema: schema, Name: name, Class: classOf(name, typtype, category),
			Own: true, Array: array})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return f, err
	}
	method := engine.Field{Key: optMethod, Kind: engine.FieldChoice, Label: indexMethod, Default: "btree"}
	rows, err = tx.Query(ctx, `SELECT amname FROM pg_am WHERE amtype = 'i' ORDER BY amname COLLATE "C"`)
	if err != nil {
		return f, err
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return f, err
		}
		method.Choices = append(method.Choices, engine.Choice{Value: name})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return f, err
	}
	f.Index = []engine.Field{method}
	return f, nil
}

func (s *session) TableForm(ctx context.Context, container engine.Path) (engine.TableForm, error) {
	ctx, done := s.bind(ctx)
	defer done()
	if err := s.settings.listed.CheckPath(container); err != nil {
		return engine.TableForm{}, err
	}
	if len(container) < 1 || len(container) > 2 {
		return engine.TableForm{}, notFound("%s is not a database or a schema", strings.Join(container, "."))
	}
	var f engine.TableForm
	err := s.inRead(ctx, container[0], func(tx pgx.Tx) error {
		var err error
		f, err = s.tableFormIn(ctx, tx)
		return err
	})
	return f, err
}

// tableRead is a table as tableDefIn read it.
type tableRead struct {
	def engine.TableDef
	oid uint32
}

// errTooLong refuses to describe a table for a change when a text of it passes
// the contract's bound.
var errTooLong = &engine.Error{Code: engine.CodeNotSupported, Position: -1,
	Message: "the table holds a default, an expression or a comment longer than the tool edits (64 KiB); change it in the console"}

// columnsNotNull reports whether a NOT NULL constraint of the table (contype
// n) is the column's own NOT NULL, which the column says (attnotnull,
// ColumnDef.Nullable), and so not a constraint of its own in TableDef.
//
// From PostgreSQL 18 every NOT NULL of a table's column is a row of
// pg_constraint too ("Store column NOT NULL specifications in pg_constraint
// ... This allows names to be specified for NOT NULL constraint. This also
// adds ... NOT NULL inheritance control to local tables", and "Allow ALTER
// TABLE to set the NOT VALID attribute of NOT NULL constraints", PostgreSQL 18
// release notes; "pg_constraint": contype n, "not-null constraint"). Before
// 18 there is no such row for a table's column, and nothing here applies.
//
// One is the column's own when it does what the column's NOT NULL says:
// validated and inherited by children (not NO INHERIT), whatever its name and
// whether the table has it of its own or from a parent. The name does not
// decide: the server names it after the table and the column when it makes
// it and keeps that name when either is renamed (on the lab's 18.7). A NOT
// VALID or a NO INHERIT one stays in TableDef as a constraint of another kind,
// in the server's own words (pg_get_constraintdef), so that what makes it
// differ is shown; the column says attnotnull beside it (true for both on
// 18.7). Known: a name a person gave a NOT NULL is not shown; the name is all
// that is lost, as the column says NOT NULL.
func columnsNotNull(columns []string, validated, noInherit bool) bool {
	return validated && !noInherit && len(columns) == 1
}

// tableDefIn reads a table in tx from the catalogue (pg_class, pg_attribute,
// pg_attrdef, pg_constraint, pg_index, pg_description; "System Catalogs"),
// with the server's own texts of expressions (pg_get_expr), constraints
// (pg_get_constraintdef) and indexes (pg_get_indexdef), which read the
// catalogue and run nothing of a user's ("System Information Functions").
// found is false where the schema holds no relation of the name. A relation
// that is not an ordinary or a partitioned table is refused.
func (s *session) tableDefIn(ctx context.Context, tx pgx.Tx, ref engine.Ref) (tableRead, bool, error) {
	var (
		t        tableRead
		relkind  string
		persist  string
		comment  *string
		tooLong  bool
		tooLongF = func(texts ...string) {
			for _, x := range texts {
				tooLong = tooLong || len(x) > engine.MaxStructureText
			}
		}
	)
	err := tx.QueryRow(ctx, `SELECT c.oid, c.relkind::text, c.relpersistence::text,
		(SELECT description FROM pg_description WHERE objoid = c.oid AND classoid = 'pg_catalog.pg_class'::pg_catalog.regclass AND objsubid = 0)
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relname = $2`,
		ref.Path[1], ref.Name).Scan(&t.oid, &relkind, &persist, &comment)
	if err == pgx.ErrNoRows {
		return t, false, nil
	}
	if err != nil {
		return t, false, err
	}
	if relkind != "r" && relkind != "p" {
		return t, true, &engine.Error{Code: engine.CodeNotSupported, Position: -1,
			Message: "this relation is not a table whose structure the tool changes"}
	}
	t.def = engine.TableDef{Name: ref.Name, Options: map[string]string{optUnlogged: strconv.FormatBool(persist == "u")}}
	if comment != nil {
		t.def.Comment = *comment
	}
	tooLongF(t.def.Comment)

	rows, err := tx.Query(ctx, `SELECT a.attname, a.atttypmod, a.attnotnull, a.attidentity::text, a.attgenerated::text,
		t.typname, tn.nspname, t.typtype::text, t.typcategory::text,
		coalesce(et.typname, ''), coalesce(etn.nspname, ''), coalesce(et.typtype::text, ''), coalesce(et.typcategory::text, ''),
		format_type(a.atttypid, a.atttypmod), format_type(a.atttypid, NULL), pg_get_expr(d.adbin, d.adrelid),
		(SELECT description FROM pg_description WHERE objoid = a.attrelid AND classoid = 'pg_catalog.pg_class'::pg_catalog.regclass AND objsubid = a.attnum),
		CASE WHEN a.attcollation <> 0 AND a.attcollation <> coalesce(nullif(et.typcollation, 0), t.typcollation)
		     THEN quote_ident(cn.nspname) || '.' || quote_ident(co.collname) END
		FROM pg_attribute a
		JOIN pg_type t ON t.oid = a.atttypid
		JOIN pg_namespace tn ON tn.oid = t.typnamespace
		LEFT JOIN pg_type et ON et.oid = t.typelem AND t.typcategory = 'A'
		LEFT JOIN pg_namespace etn ON etn.oid = et.typnamespace
		LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
		LEFT JOIN pg_collation co ON co.oid = a.attcollation
		LEFT JOIN pg_namespace cn ON cn.oid = co.collnamespace
		WHERE a.attrelid = $1 AND a.attnum > 0 AND NOT a.attisdropped
		ORDER BY a.attnum`, t.oid)
	if err != nil {
		return t, true, err
	}
	for rows.Next() {
		var (
			c                                      engine.ColumnDef
			typmod                                 int32
			notNull                                bool
			identity, generated                    string
			typname, typschema, typtype, category  string
			etypname, etypschema, etyptype, ecateg string
			formatted, bare                        string
			expr, colComment, collation            *string
		)
		if err := rows.Scan(&c.Name, &typmod, &notNull, &identity, &generated, &typname, &typschema, &typtype, &category,
			&etypname, &etypschema, &etyptype, &ecateg, &formatted, &bare, &expr, &colComment, &collation); err != nil {
			rows.Close()
			return t, true, err
		}
		c.Nullable = !notNull
		class := classOf(typname, typtype, category)
		if etypname != "" {
			c.Type = readType(etypname, etypschema, typmod, formatted, true)
			class = classOf(etypname, etyptype, ecateg)
			if c.Type.Name == formatted {
				class = engine.ClassArray
			}
		} else {
			c.Type = readType(typname, typschema, typmod, formatted, false)
		}
		if class == engine.ClassInteger && !c.Type.Array && c.Type.Schema == "" {
			c.Options = map[string]string{optIdentity: map[string]string{"a": engine.IdentityAlways, "d": engine.IdentityByDefault}[identity]}
		}
		switch {
		case generated != "" && expr != nil:
			g := *expr
			c.Generated = &g
		case expr != nil:
			c.Default = readDefault(*expr, class, typtype == "d", formatted, bare)
		}
		if colComment != nil {
			c.Comment = *colComment
		}
		if collation != nil {
			c.Extra = "COLLATE " + *collation
		}
		if expr != nil {
			tooLongF(*expr)
		}
		tooLongF(c.Comment)
		t.def.Columns = append(t.def.Columns, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return t, true, err
	}

	rows, err = tx.Query(ctx, `SELECT k.conname, k.contype::text,
		ARRAY(SELECT a.attname::text FROM unnest(k.conkey) WITH ORDINALITY u(n, o)
		      JOIN pg_attribute a ON a.attrelid = k.conrelid AND a.attnum = u.n ORDER BY u.o),
		coalesce(fn.nspname, ''), coalesce(fc.relname, ''),
		ARRAY(SELECT a.attname::text FROM unnest(k.confkey) WITH ORDINALITY u(n, o)
		      JOIN pg_attribute a ON a.attrelid = k.confrelid AND a.attnum = u.n ORDER BY u.o),
		k.confupdtype::text, k.confdeltype::text, coalesce(pg_get_expr(k.conbin, k.conrelid), ''),
		pg_get_constraintdef(k.oid), k.convalidated, k.connoinherit
		FROM pg_constraint k
		LEFT JOIN pg_class fc ON fc.oid = k.confrelid
		LEFT JOIN pg_namespace fn ON fn.oid = fc.relnamespace
		WHERE k.conrelid = $1
		ORDER BY k.conname COLLATE "C"`, t.oid)
	if err != nil {
		return t, true, err
	}
	actions := map[string]string{"a": engine.ActionNoAction, "r": engine.ActionRestrict, "c": engine.ActionCascade,
		"n": engine.ActionSetNull, "d": engine.ActionSetDefault}
	for rows.Next() {
		var (
			k                    engine.ConstraintDef
			contype              string
			fschema, ftable      string
			onUpdate, onDelete   string
			expr                 string
			validated, noInherit bool
		)
		if err := rows.Scan(&k.Name, &contype, &k.Columns, &fschema, &ftable, &k.TargetColumns, &onUpdate, &onDelete,
			&expr, &k.Definition, &validated, &noInherit); err != nil {
			rows.Close()
			return t, true, err
		}
		if contype == "n" && columnsNotNull(k.Columns, validated, noInherit) {
			continue
		}
		switch contype {
		case "p":
			k.Kind = engine.ConstraintPrimary
		case "u":
			k.Kind = engine.ConstraintUnique
		case "f":
			k.Kind = engine.ConstraintForeign
			k.Target = &engine.Ref{Path: engine.Path{ref.Path[0], fschema}, Kind: engine.KindTable, Name: ftable}
			k.OnUpdate, k.OnDelete = actions[onUpdate], actions[onDelete]
		case "c":
			k.Kind = engine.ConstraintCheck
			k.Expression = expr
			k.Columns = nil
		default:
			k.Kind = engine.ConstraintOther
			k.Columns = nil
		}
		if k.Kind != engine.ConstraintForeign {
			k.TargetColumns = nil
		}
		if len(k.Columns) == 0 {
			k.Columns = nil
		}
		tooLongF(k.Expression, k.Definition)
		t.def.Constraints = append(t.def.Constraints, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return t, true, err
	}

	rows, err = tx.Query(ctx, `SELECT ic.relname, i.indisunique, am.amname, coalesce(pg_get_expr(i.indpred, i.indrelid), ''),
		pg_get_indexdef(i.indexrelid),
		ARRAY(SELECT coalesce(a.attname::text, '') FROM unnest(i.indkey::int2[]) WITH ORDINALITY u(n, o)
		      LEFT JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = u.n AND u.n > 0
		      WHERE u.o <= i.indnkeyatts ORDER BY u.o),
		ARRAY(SELECT CASE WHEN u.n = 0 THEN pg_get_indexdef(i.indexrelid, u.o::int, true) ELSE '' END
		      FROM unnest(i.indkey::int2[]) WITH ORDINALITY u(n, o) WHERE u.o <= i.indnkeyatts ORDER BY u.o),
		ARRAY(SELECT (u.f & 1) = 1 FROM unnest(i.indoption::int2[]) WITH ORDINALITY u(f, o)
		      WHERE u.o <= i.indnkeyatts ORDER BY u.o)
		FROM pg_index i
		JOIN pg_class ic ON ic.oid = i.indexrelid
		JOIN pg_am am ON am.oid = ic.relam
		WHERE i.indrelid = $1 AND NOT EXISTS (SELECT 1 FROM pg_constraint k
		      WHERE k.conindid = i.indexrelid AND k.conrelid = i.indrelid AND k.contype IN ('p', 'u', 'x'))
		ORDER BY ic.relname COLLATE "C"`, t.oid)
	if err != nil {
		return t, true, err
	}
	for rows.Next() {
		var (
			ix      engine.IndexDef
			method  string
			columns []string
			exprs   []string
			desc    []bool
		)
		if err := rows.Scan(&ix.Name, &ix.Unique, &method, &ix.Condition, &ix.Definition, &columns, &exprs, &desc); err != nil {
			rows.Close()
			return t, true, err
		}
		ix.Options = map[string]string{optMethod: method}
		for j := range columns {
			p := engine.IndexPart{Column: columns[j]}
			if j < len(exprs) {
				p.Expression = exprs[j]
			}
			if j < len(desc) {
				p.Descending = desc[j]
			}
			tooLongF(p.Expression)
			ix.Parts = append(ix.Parts, p)
		}
		tooLongF(ix.Condition, ix.Definition)
		t.def.Indexes = append(t.def.Indexes, ix)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return t, true, err
	}
	if tooLong {
		return t, true, errTooLong
	}
	return t, true, nil
}

// readType turns a column's type as pg_type and pg_attribute hold it into the
// request's terms: a type of the catalogue with the parameters its typmod
// holds (the server's own decoding of each, format_type), a type the database
// holds by its schema and name, and any other type by format_type's text.
func readType(typname, schema string, typmod int32, formatted string, array bool) engine.ColumnType {
	whole := engine.ColumnType{Name: formatted}
	if schema != "pg_catalog" {
		if schema == "information_schema" || (typmod >= 0) {
			return whole
		}
		return engine.ColumnType{Schema: schema, Name: typname, Array: array}
	}
	c, ok := catByTypname(typname)
	if !ok {
		return whole
	}
	t := engine.ColumnType{Name: c.name, Array: array}
	if typmod < 0 {
		return t
	}
	n := func(v int32) *int { x := int(v); return &x }
	switch typname {
	case "varchar", "bpchar":
		t.Length = n(typmod - 4)
	case "bit", "varbit":
		t.Length = n(typmod)
	case "numeric":
		// numeric's typmod: ((precision << 16) | scale) + VARHDRSZ, the
		// scale an 11-bit signed number (numeric.c, make_numeric_typmod).
		m := typmod - 4
		t.Precision = n((m >> 16) & 0xffff)
		t.Scale = n(((m & 0x7ff) ^ 1024) - 1024)
	case "time", "timetz", "timestamp", "timestamptz":
		t.Precision = n(typmod)
	case "interval":
		// interval's typmod: the fields in the high half, the precision in
		// the low (timestamp.h, INTERVAL_TYPMOD); fields other than the
		// full range are not offered, so such a type is kept whole.
		if (typmod>>16)&0x7fff != 0x7fff {
			return whole
		}
		if p := typmod & 0xffff; p != 0xffff {
			t.Precision = n(p)
		}
	default:
		return whole
	}
	return t
}

func (s *session) TableDef(ctx context.Context, ref engine.Ref) (engine.TableDef, error) {
	ctx, done := s.bind(ctx)
	defer done()
	if err := s.settings.listed.CheckRef(ref); err != nil {
		return engine.TableDef{}, err
	}
	if len(ref.Path) != 2 {
		return engine.TableDef{}, notFound("%s is not inside a schema", ref.Name)
	}
	var t tableRead
	err := s.inRead(ctx, ref.Path[0], func(tx pgx.Tx) error {
		var (
			found bool
			err   error
		)
		t, found, err = s.tableDefIn(ctx, tx, ref)
		if err == nil && !found {
			err = notFound("there is no table %s", ref.Name)
		}
		return err
	})
	return t.def, err
}

// typeSQL writes a type of the form: a type of the catalogue in its own
// spelling with its parameters, a type of the database by its schema and name,
// each quoted; an array with [] ("Arrays", "Declaration of Array Types").
func typeSQL(t engine.ColumnType) string {
	var b strings.Builder
	if t.Schema != "" {
		b.WriteString(quote(t.Schema) + "." + quote(t.Name))
	} else {
		c, _ := catByName(t.Name)
		base := c.name
		if c.zoned || c.zoneless {
			base = strings.SplitN(c.name, " ", 2)[0]
		}
		b.WriteString(base)
		switch {
		case t.Precision != nil && t.Scale != nil:
			b.WriteString("(" + strconv.Itoa(*t.Precision) + "," + strconv.Itoa(*t.Scale) + ")")
		case t.Precision != nil:
			b.WriteString("(" + strconv.Itoa(*t.Precision) + ")")
		case t.Length != nil:
			b.WriteString("(" + strconv.Itoa(*t.Length) + ")")
		}
		if c.zoned {
			b.WriteString(" with time zone")
		} else if c.zoneless {
			b.WriteString(" without time zone")
		}
	}
	if t.Array {
		b.WriteString("[]")
	}
	return b.String()
}

// literal writes a text as a string constant, read with
// standard_conforming_strings on ("String Constants").
func literal(text string) string { return "'" + strings.ReplaceAll(text, "'", "''") + "'" }

// checkExpression takes a text the person wrote as one expression, as the
// server's lexer reads it with standard_conforming_strings on, or refuses it
// with the reason: no token the lexer cannot tell (open, touching, unread),
// no parameter, no statement end, no comment (anything but white space
// between tokens: lex leaves comments out), no string that runs over a line
// break (a string continued on the next line may hold a comment between its
// parts, "String Constants"), parentheses and brackets balanced and never
// closed before they open. Written in the driver's own parentheses, such a
// text cannot leave them.
func checkExpression(text string) string {
	tokens := lex(text, false)
	if len(tokens) == 0 {
		return "is empty"
	}
	depth, brackets, prev := 0, 0, 0
	for _, t := range tokens {
		if strings.TrimLeft(text[prev:t.start], " \t\n\r\f\v") != "" {
			return "holds a comment"
		}
		prev = t.end
		switch {
		case t.open:
			return "ends inside a string or a quoted name"
		case t.touch || t.unread:
			return "holds what the tool cannot tell how the server reads"
		case t.kind == tokParam:
			return "holds a parameter"
		case t.kind == tokString && strings.ContainsAny(text[t.start:t.end], "\n\r"):
			return "holds a string over more than one line"
		case isOther(t, ";"):
			return "holds the end of a statement"
		case isOther(t, "("):
			depth++
		case isOther(t, ")"):
			depth--
		case isOther(t, "["):
			brackets++
		case isOther(t, "]"):
			brackets--
		}
		if depth < 0 || brackets < 0 {
			return "closes a parenthesis or a bracket it did not open"
		}
	}
	if strings.TrimLeft(text[prev:], " \t\n\r\f\v") != "" {
		return "holds a comment"
	}
	if depth != 0 || brackets != 0 {
		return "leaves a parenthesis or a bracket open"
	}
	return ""
}

// expression writes a text the person wrote in the driver's parentheses, or
// refuses it (checkExpression).
func expression(i int, what, text string) (string, error) {
	if m := checkExpression(text); m != "" {
		return "", &engine.InputError{Field: "ops", Index: i,
			Message: "gives " + what + " that the tool does not take as one expression: it " + m}
	}
	return "(" + text + ")", nil
}

// tableWriter writes the statements and notes of a plan.
type tableWriter struct {
	req        engine.TableRequest
	now        *engine.TableDef
	statements []engine.PlannedStatement
	notes      []engine.Text
}

func (w *tableWriter) add(effect engine.Effect, text string, notes ...engine.Text) {
	w.statements = append(w.statements, engine.PlannedStatement{Text: text, Effect: statementEffect(effect, text)})
	w.note(notes...)
}

func (w *tableWriter) note(notes ...engine.Text) {
	for _, n := range notes {
		if !slices.Contains(w.notes, n) {
			w.notes = append(w.notes, n)
		}
	}
}

// statementEffect is the effect of a statement the driver wrote: its own, or the
// driver's classifier's where that says the statement destroys something or
// cannot tell (classify): the worse of the two.
func statementEffect(own engine.Effect, text string) engine.Effect {
	got := classify(text, lex(text, false), reading{})
	if own != engine.EffectDestructive && (got == engine.EffectUnknown || got == engine.EffectDestructive) {
		return got
	}
	return own
}

func (w *tableWriter) table() string { return qualified(w.req.Table) }

// columnSQL writes a column of CREATE TABLE and ADD COLUMN ("CREATE TABLE":
// column_constraint, GENERATED ... AS IDENTITY, NOT NULL, DEFAULT).
func columnSQL(i int, c engine.ColumnDef) (string, error) {
	text := quote(c.Name) + " " + typeSQL(c.Type)
	switch c.Options[optIdentity] {
	case engine.IdentityAlways:
		text += " GENERATED ALWAYS AS IDENTITY"
	case engine.IdentityByDefault:
		text += " GENERATED BY DEFAULT AS IDENTITY"
	}
	if !c.Nullable {
		text += " NOT NULL"
	}
	if c.Default != nil {
		d, err := defaultSQL(i, *c.Default)
		if err != nil {
			return "", err
		}
		text += " DEFAULT " + d
	}
	return text, nil
}

func defaultSQL(i int, d engine.ColumnDefault) (string, error) {
	switch d.Kind {
	case engine.DefaultValue:
		return literal(d.Text), nil
	case engine.DefaultNull:
		return "NULL", nil
	}
	return expression(i, "a default", d.Text)
}

func names(list []string) string {
	out := make([]string, len(list))
	for i, n := range list {
		out[i] = quote(n)
	}
	return strings.Join(out, ", ")
}

var actionSQL = map[string]string{engine.ActionNoAction: "NO ACTION", engine.ActionRestrict: "RESTRICT",
	engine.ActionCascade: "CASCADE", engine.ActionSetNull: "SET NULL", engine.ActionSetDefault: "SET DEFAULT"}

// constraintSQL writes a table constraint ("CREATE TABLE", table_constraint).
func constraintSQL(i int, k engine.ConstraintDef) (string, error) {
	text := ""
	if k.Name != "" {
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
		e, err := expression(i, "a check's condition", k.Expression)
		if err != nil {
			return "", err
		}
		text += "CHECK " + e
	}
	return text, nil
}

// indexSQL writes CREATE INDEX ("CREATE INDEX"): the method, the columns each
// with DESC where descending, and the condition (WHERE).
func (w *tableWriter) indexSQL(i int, ix engine.IndexDef) (string, error) {
	text := "CREATE "
	if ix.Unique {
		text += "UNIQUE "
	}
	text += "INDEX "
	if ix.Name != "" {
		text += quote(ix.Name) + " "
	}
	text += "ON " + w.table()
	if m := ix.Options[optMethod]; m != "" {
		text += " USING " + quote(m)
	}
	parts := make([]string, len(ix.Parts))
	for j, p := range ix.Parts {
		parts[j] = quote(p.Column)
		if p.Descending {
			parts[j] += " DESC"
		}
	}
	text += " (" + strings.Join(parts, ", ") + ")"
	if ix.Condition != "" {
		e, err := expression(i, "an index's condition", ix.Condition)
		if err != nil {
			return "", err
		}
		text += " WHERE " + e
	}
	return text, nil
}

func (w *tableWriter) comment(what, text string) string {
	if text == "" {
		return "COMMENT ON " + what + " IS NULL"
	}
	return "COMMENT ON " + what + " IS " + literal(text)
}

// widens reports whether a change of type keeps every value as it is: a wider
// integer, numeric of at least as many digits on each side of the point, a
// longer character varying or text from one, double precision from real, more
// fractional digits of a time, a timestamp or an interval, a longer bit
// varying ("Data Types": each wider type holds every value of the narrower).
// Every other change of type may change or lose a value, or fail on one: the
// plan says so, and is destructive.
func widens(from, to engine.ColumnType) bool {
	if from.Schema != "" || to.Schema != "" || from.Array != to.Array {
		return false
	}
	ge := func(a, b *int) bool { return a == nil || (b != nil && *a >= *b) }
	ints := map[string]int{"smallint": 1, "integer": 2, "bigint": 3}
	switch {
	case ints[from.Name] > 0 && ints[to.Name] >= ints[from.Name]:
		return true
	case ints[from.Name] > 0 && to.Name == "numeric":
		return to.Precision == nil
	case from.Name == "real" && to.Name == "double precision":
		return true
	case (from.Name == "character varying" || from.Name == "text") && to.Name == "text":
		return true
	case from.Name == to.Name && (from.Name == "character varying" || from.Name == "character"):
		return ge(to.Length, from.Length)
	case from.Name == "numeric" && to.Name == "numeric":
		if to.Precision == nil {
			return true
		}
		if from.Precision == nil {
			return false
		}
		fs, ts := 0, 0
		if from.Scale != nil {
			fs = *from.Scale
		}
		if to.Scale != nil {
			ts = *to.Scale
		}
		return ts >= fs && *to.Precision-ts >= *from.Precision-fs
	case from.Name == to.Name && (from.Name == "bit varying"):
		return ge(to.Length, from.Length)
	case from.Name == to.Name && strings.HasPrefix(from.Name, "time") || from.Name == to.Name && from.Name == "interval":
		return ge(to.Precision, from.Precision)
	}
	return false
}

// write writes the statements of a request held to the table and the form.
func (w *tableWriter) write() error {
	for i, op := range w.req.Ops {
		if err := w.op(i, op); err != nil {
			return err
		}
	}
	return nil
}

func (w *tableWriter) op(i int, op engine.TableOp) error {
	alter := "ALTER TABLE " + w.table() + " "
	switch op.Kind {
	case engine.OpMakeTable:
		t := op.Table
		var parts []string
		for _, c := range t.Columns {
			text, err := columnSQL(i, c)
			if err != nil {
				return err
			}
			parts = append(parts, text)
		}
		for _, k := range t.Constraints {
			text, err := constraintSQL(i, k)
			if err != nil {
				return err
			}
			parts = append(parts, text)
		}
		create := "CREATE "
		if t.Options[optUnlogged] == "true" {
			create += "UNLOGGED "
		}
		w.add(engine.EffectStructure, create+"TABLE "+w.table()+" ("+strings.Join(parts, ", ")+")")
		if t.Comment != "" {
			w.add(engine.EffectStructure, w.comment("TABLE "+w.table(), t.Comment))
		}
		for _, c := range t.Columns {
			if c.Comment != "" {
				w.add(engine.EffectStructure, w.comment("COLUMN "+w.table()+"."+quote(c.Name), c.Comment))
			}
		}
		for _, ix := range t.Indexes {
			text, err := w.indexSQL(i, ix)
			if err != nil {
				return err
			}
			w.add(engine.EffectStructure, text)
		}
	case engine.OpRenameTable:
		w.add(engine.EffectStructure, alter+"RENAME TO "+quote(op.Name))
	case engine.OpDropTable:
		w.add(engine.EffectDestructive, "DROP TABLE "+w.table(), noteDrops)
	case engine.OpTruncateTable:
		w.add(engine.EffectDestructive, "TRUNCATE TABLE "+w.table(), noteEmpties)
	case engine.OpTableComment:
		w.add(engine.EffectStructure, w.comment("TABLE "+w.table(), op.Comment))
	case engine.OpTableOptions:
		if v, ok := op.Options[optUnlogged]; ok && v != op.WasOptions[optUnlogged] {
			// "ALTER TABLE": SET LOGGED and SET UNLOGGED rewrite the table.
			word := "LOGGED"
			if v == "true" {
				word = "UNLOGGED"
			}
			w.add(engine.EffectStructure, alter+"SET "+word, noteRewrite, noteLocksOut)
		}
	case engine.OpAddColumn:
		text, err := columnSQL(i, *op.Column)
		if err != nil {
			return err
		}
		// "ALTER TABLE", Notes: adding a column with a volatile default or
		// an identity fills every row and rewrites the table; a NOT NULL
		// column without a default is refused where the table has rows.
		notes := []engine.Text{noteLocksOut}
		if c := op.Column; (c.Default != nil && c.Default.Kind == engine.DefaultExpression) || c.Options[optIdentity] != "" {
			notes = append(notes, noteDefaultFills)
		}
		if !op.Column.Nullable {
			notes = append(notes, noteChecksRows)
		}
		w.add(engine.EffectStructure, alter+"ADD COLUMN "+text, notes...)
		if op.Column.Comment != "" {
			w.add(engine.EffectStructure, w.comment("COLUMN "+w.table()+"."+quote(op.Column.Name), op.Column.Comment))
		}
	case engine.OpDropColumn:
		w.add(engine.EffectDestructive, alter+"DROP COLUMN "+quote(op.WasColumn.Name), noteDropsWith, noteLocksOut)
	case engine.OpRenameColumn:
		w.add(engine.EffectStructure, alter+"RENAME COLUMN "+quote(op.WasColumn.Name)+" TO "+quote(op.Name))
	case engine.OpChangeColumn:
		return w.changeColumn(i, *op.WasColumn, *op.Column)
	case engine.OpAddConstraint:
		text, err := constraintSQL(i, *op.Constraint)
		if err != nil {
			return err
		}
		notes := []engine.Text{noteChecksRows, noteLocksOut}
		if op.Constraint.Kind == engine.ConstraintForeign {
			// "ALTER TABLE": ADD FOREIGN KEY takes SHARE ROW EXCLUSIVE
			// on both tables; rows are read, not written.
			notes = []engine.Text{noteChecksRows, noteBlocksWrites}
		}
		w.add(engine.EffectStructure, alter+"ADD "+text, notes...)
	case engine.OpDropConstraint:
		w.add(engine.EffectDestructive, alter+"DROP CONSTRAINT "+quote(op.WasConstraint.Name), noteLocksOut)
	case engine.OpMakeIndex:
		text, err := w.indexSQL(i, *op.Index)
		if err != nil {
			return err
		}
		// "CREATE INDEX": a build without CONCURRENTLY, which cannot run in
		// a transaction block, locks out writes and lets reads go on.
		notes := []engine.Text{noteBlocksWrites}
		if op.Index.Unique {
			notes = append(notes, noteChecksRows)
		}
		w.add(engine.EffectStructure, text, notes...)
	case engine.OpDropIndex:
		w.add(engine.EffectDestructive, "DROP INDEX "+quote(w.req.Table.Path[1])+"."+quote(op.WasIndex.Name), noteLocksOut)
	case engine.OpRenameIndex:
		w.add(engine.EffectStructure, "ALTER INDEX "+quote(w.req.Table.Path[1])+"."+quote(op.WasIndex.Name)+" RENAME TO "+quote(op.Name))
	}
	return nil
}

// changeColumn writes what a change of a column changes, one statement for
// each part ("ALTER TABLE": RENAME COLUMN, ALTER COLUMN ... TYPE, SET/DROP
// NOT NULL, SET/DROP DEFAULT, identity; COMMENT ON COLUMN).
func (w *tableWriter) changeColumn(i int, was, now engine.ColumnDef) error {
	alter := "ALTER TABLE " + w.table() + " "
	name := was.Name
	if now.Name != was.Name {
		w.add(engine.EffectStructure, alter+"RENAME COLUMN "+quote(was.Name)+" TO "+quote(now.Name))
		name = now.Name
	}
	col := alter + "ALTER COLUMN " + quote(name) + " "
	wasIdentity, nowIdentity := was.Options[optIdentity], now.Options[optIdentity]
	if wasIdentity != "" && wasIdentity != nowIdentity && nowIdentity == "" {
		w.add(engine.EffectStructure, col+"DROP IDENTITY")
	}
	if !engine.SameType(was.Type, now.Type) {
		if was.Extra != "" {
			return &engine.InputError{Field: "ops", Index: i,
				Message: "changes the type of a column whose collation the form does not offer; change it in the console"}
		}
		// "ALTER TABLE", SET DATA TYPE: the values are converted by the
		// assignment cast, and the table is rewritten where the types are
		// not binary coercible; the column's default is converted too.
		effect, notes := engine.EffectStructure, []engine.Text{noteRewrite, noteLocksOut}
		if !widens(was.Type, now.Type) {
			effect, notes = engine.EffectDestructive, append(notes, noteLossy)
		}
		w.add(effect, col+"TYPE "+typeSQL(now.Type), notes...)
	}
	if was.Nullable != now.Nullable {
		if now.Nullable {
			w.add(engine.EffectStructure, col+"DROP NOT NULL")
		} else {
			w.add(engine.EffectStructure, col+"SET NOT NULL", noteChecksRows, noteLocksOut)
		}
	}
	if !sameDefault(was.Default, now.Default) {
		if now.Default == nil {
			w.add(engine.EffectStructure, col+"DROP DEFAULT")
		} else {
			d, err := defaultSQL(i, *now.Default)
			if err != nil {
				return err
			}
			w.add(engine.EffectStructure, col+"SET DEFAULT "+d)
		}
	}
	if nowIdentity != "" && nowIdentity != wasIdentity {
		word := map[string]string{engine.IdentityAlways: "ALWAYS", engine.IdentityByDefault: "BY DEFAULT"}[nowIdentity]
		if wasIdentity == "" {
			w.add(engine.EffectStructure, col+"ADD GENERATED "+word+" AS IDENTITY", noteDefaultFills)
		} else {
			w.add(engine.EffectStructure, col+"SET GENERATED "+word)
		}
	}
	if was.Comment != now.Comment {
		w.add(engine.EffectStructure, w.comment("COLUMN "+w.table()+"."+quote(name), now.Comment))
	}
	return nil
}

func sameDefault(a, b *engine.ColumnDefault) bool { return engine.SameDefault(a, b) }

// readDefault describes a column's default from the server's own text of it
// (pg_get_expr): a value (engine.DefaultValue) where the text is exactly a
// constant of the column's own type, and an expression otherwise.
//
// The server writes a constant as get_const_expr in ruleutils.c does: a
// string constant, its quotes doubled (simple_quote_literal; E'...' when it
// holds a backslash and standard_conforming_strings is off, which is not
// read here), followed by ::type, its type's name as format_type writes it;
// an integer, or a numeric with a decimal point, bare unless it is negative;
// true and false bare. The column's default is that constant when its type
// is the column's own: format_type of the column's type with or without its
// modifier, written in the same session, so with the same search path. A
// bare number is taken on a column of a numeric class and true or false on
// a boolean one only. Such a value, written back as the driver writes a
// value (a string constant the server reads as a value of the column's type,
// "Type Conversion", "Value Storage"), gives the same constant again: the
// round trip plans nothing (the conformance case). Anything else (a cast to
// another type, a function, an operator, NULL cast to a domain, which
// overrides the domain's default and is not the same as none) stays an
// expression. A default of plain NULL is not stored by the server (heap.c,
// AddRelationNewConstraints: "If the expression is just a NULL constant, we
// do not bother to make an explicit pg_attrdef entry"), so such a column is
// read as having none. On a type with a modifier (varchar(20), numeric(10,2))
// DEFAULT NULL is stored as the modifier's coercion of NULL, which is not a
// bare constant and is written NULL::type (seen on the lab's 17.12: the
// conformance case); NULL cast to the column's own type is NULL, so it too is
// read as no default, except on a domain (domain), where it overrides the
// domain's default.
func readDefault(expr string, class engine.TypeClass, domain bool, labels ...string) *engine.ColumnDefault {
	if label, ok := strings.CutPrefix(expr, "NULL::"); ok && !domain && slices.Contains(labels, label) {
		return nil
	}
	asExpression := &engine.ColumnDefault{Kind: engine.DefaultExpression, Text: expr}
	value, rest, quoted := "", "", false
	switch {
	case strings.HasPrefix(expr, "'"):
		var b strings.Builder
		i := 1
		for {
			j := strings.IndexByte(expr[i:], '\'')
			if j < 0 {
				return asExpression
			}
			b.WriteString(expr[i : i+j])
			i += j + 1
			if i < len(expr) && expr[i] == '\'' {
				b.WriteByte('\'')
				i++
				continue
			}
			break
		}
		value, rest, quoted = b.String(), expr[i:], true
	case expr == "true" || expr == "false":
		if class != engine.ClassBoolean {
			return asExpression
		}
		return &engine.ColumnDefault{Kind: engine.DefaultValue, Text: expr}
	default:
		n := plainNumber(expr)
		if n == 0 || (class != engine.ClassInteger && class != engine.ClassDecimal && class != engine.ClassFloat) {
			return asExpression
		}
		value, rest = expr[:n], expr[n:]
	}
	if rest != "" {
		label, ok := strings.CutPrefix(rest, "::")
		if !ok || !slices.Contains(labels, label) {
			return asExpression
		}
	} else if quoted {
		// A string constant without a type is of type unknown, which a
		// stored default never is.
		return asExpression
	}
	return &engine.ColumnDefault{Kind: engine.DefaultValue, Text: value}
}

// plainNumber is the length of the unsigned number at the start of s (digits,
// a fraction, an exponent), or 0.
func plainNumber(s string) int {
	digits := func(i int) int {
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		return i
	}
	i := digits(0)
	if i == 0 {
		return 0
	}
	if i < len(s) && s[i] == '.' {
		if j := digits(i + 1); j > i+1 {
			i = j
		}
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		j := i + 1
		if j < len(s) && (s[j] == '+' || s[j] == '-') {
			j++
		}
		if k := digits(j); k > j {
			i = k
		}
	}
	return i
}

// ownRules holds a request to what this engine adds to the contract: every
// name within maxName bytes; an identity column without a default and not an
// array; numeric's scale only with its precision and not above it.
func ownRules(req engine.TableRequest) error {
	long := func(n string) bool { return len(n) > maxName }
	check := func(i int, c *engine.ColumnDef) error {
		if c == nil {
			return nil
		}
		if long(c.Name) {
			return nameError(i)
		}
		if c.Options[optIdentity] != "" && (c.Default != nil || c.Type.Array) {
			return &engine.InputError{Field: "ops", Index: i, Message: "gives a column numbered by the engine (identity) a default or an array type"}
		}
		if c.Type.Scale != nil && (c.Type.Precision == nil || *c.Type.Scale > *c.Type.Precision) {
			return &engine.InputError{Field: "ops", Index: i, Message: "gives numeric a scale without a precision, or above it"}
		}
		return nil
	}
	if long(req.Table.Name) {
		return &engine.InputError{Field: "table", Index: -1, Message: "has a name longer than " + strconv.Itoa(maxName) + " bytes"}
	}
	for i, op := range req.Ops {
		if long(op.Name) {
			return nameError(i)
		}
		if err := check(i, op.Column); err != nil {
			return err
		}
		if op.Table != nil {
			for j := range op.Table.Columns {
				if err := check(i, &op.Table.Columns[j]); err != nil {
					return err
				}
			}
			for _, k := range op.Table.Constraints {
				if long(k.Name) {
					return nameError(i)
				}
			}
			for _, ix := range op.Table.Indexes {
				if long(ix.Name) {
					return nameError(i)
				}
			}
		}
		if (op.Constraint != nil && long(op.Constraint.Name)) || (op.Index != nil && long(op.Index.Name)) {
			return nameError(i)
		}
	}
	return nil
}

func nameError(i int) error {
	return &engine.InputError{Field: "ops", Index: i, Message: "gives a name longer than " + strconv.Itoa(maxName) +
		" bytes, which the server would cut"}
}

// tablePlanned is what planTableIn made.
type tablePlanned struct {
	def        *engine.TableDef
	statements []engine.PlannedStatement
	notes      []engine.Text
	caution    *engine.Caution
}

// planTableIn makes a plan in tx: the form and the table read, the request
// held to them, the statements written, and for a superuser acting on a table
// that exists the caution of a change, held to the request's token.
func (s *session) planTableIn(ctx context.Context, tx pgx.Tx, req engine.TableRequest) (tablePlanned, error) {
	var out tablePlanned
	form, err := s.tableFormIn(ctx, tx)
	if err != nil {
		return out, err
	}
	t, found, err := s.tableDefIn(ctx, tx, req.Table)
	if err != nil {
		return out, err
	}
	if found {
		out.def = &t.def
	} else {
		var one int
		err := tx.QueryRow(ctx, `SELECT 1 FROM pg_namespace WHERE nspname = $1`, req.Table.Path[1]).Scan(&one)
		if err == pgx.ErrNoRows {
			return out, notFound("there is no schema %s", req.Table.Path[1])
		}
		if err != nil {
			return out, err
		}
	}
	if err := engine.CheckTableRequest(s.features, form, out.def, req); err != nil {
		return out, err
	}
	if err := ownRules(req); err != nil {
		return out, err
	}
	w := &tableWriter{req: req, now: out.def}
	if err := w.write(); err != nil {
		return out, err
	}
	if len(w.statements) == 0 {
		return out, &engine.InputError{Field: "ops", Index: -1, Message: "changes nothing of the table"}
	}
	out.statements, out.notes = w.statements, w.notes
	if !found {
		return out, nil
	}
	super, err := s.superIn(ctx, tx)
	if err != nil || !super {
		return out, err
	}
	rel, err := s.describeIn(ctx, tx, req.Table)
	if err != nil {
		return out, err
	}
	c, err := s.reachIn(ctx, tx, rel, true)
	if err != nil {
		return out, err
	}
	out.caution = c
	if c != nil && c.Token != req.Acknowledged {
		return out, errWriteCaution(c)
	}
	return out, nil
}

func (s *session) PlanTable(ctx context.Context, req engine.TableRequest) (engine.TableChange, error) {
	ctx, done := s.bind(ctx)
	defer done()
	if err := s.settings.listed.CheckTable(req); err != nil {
		return nil, err
	}
	if len(req.Table.Path) != 2 {
		return nil, notFound("%s is not inside a schema", req.Table.Name)
	}
	var p tablePlanned
	err := s.inRead(ctx, req.Table.Path[0], func(tx pgx.Tx) error {
		var err error
		p, err = s.planTableIn(ctx, tx, req)
		return err
	})
	if err != nil {
		return nil, err
	}
	plan := engine.TablePlan{Table: req.Table, Statements: p.statements, AllOrNothing: true, Notes: p.notes, Caution: p.caution}
	return &tableChange{s: s, req: req, plan: plan, def: p.def}, nil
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

// tableBegin begins a run: the lock limit and the statement limit of a
// structure read, and string constants read as the driver writes them.
var tableBegin = writeBegin + "; SET LOCAL standard_conforming_strings = on"

var errTableReplanned = engine.StructureChanged("the table was changed since the plan was made, and the plan's statements " +
	"are no longer what the tool would write; nothing was changed")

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
	// The statements' own limit stops them first; the context's, a little
	// later, is the guard of the whole run.
	ctx, cancel := context.WithTimeout(ctx, limit+engine.StructureTimeout+5*time.Second)
	defer cancel()
	pool, err := s.conns(ctx, c.req.Table.Path[0])
	if err != nil {
		return none, err
	}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{BeginQuery: tableBegin})
	if err != nil {
		return none, s.readWrap(ctx, err)
	}
	committed := false
	defer func() {
		if !committed {
			rollback(ctx, tx)
		}
	}()
	if err := c.runIn(ctx, tx, limit); err != nil {
		return none, s.readWrap(ctx, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return none, s.readWrap(ctx, err)
	}
	committed = true
	out := engine.TableResult{Container: slices.Clone(c.req.Table.Path)}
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

var errTableChanged = engine.StructureChanged("the table is no longer what the plan was made from; nothing was changed")

var errCautionGone = engine.StructureChanged("the caution the plan was made under no longer holds, so the plan " +
	"no longer fits what the server says now; nothing was changed")

var errTableGone = engine.StructureChanged("the table no longer exists, or no longer under its name; nothing was changed")

// runIn runs the plan in tx (Run): the table locked against another change
// of its structure, read again and compared with the plan's before anything
// else is asked of the request (so that a table dropped or made since the plan
// answers that, not what the request would say of it now), the request planned
// again, then the statements under the run's limit.
func (c *tableChange) runIn(ctx context.Context, tx pgx.Tx, limit time.Duration) error {
	s := c.s
	if c.def != nil {
		// No test reaches this lock: without it, a change of the table
		// between the read below and the statements is a race, which no
		// deterministic test makes. A table dropped, renamed or moved since
		// the plan is no longer there under its name (undefined_table,
		// invalid_schema_name, "Appendix A. PostgreSQL Error Codes").
		if _, err := tx.Exec(ctx, "LOCK TABLE "+qualified(c.req.Table)+" IN SHARE UPDATE EXCLUSIVE MODE"); err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && (pgErr.Code == "42P01" || pgErr.Code == "3F000") {
				return errTableGone
			}
			return err
		}
	}
	// A table of the plan is there, under the lock, when it is read here: one
	// dropped since was answered by the lock above.
	t, found, err := s.tableDefIn(ctx, tx, c.req.Table)
	switch {
	case err != nil:
		return err
	case found != (c.def != nil), found && !engine.SameTable(t.def, *c.def):
		return errTableChanged
	}
	p, err := s.planTableIn(ctx, tx, c.req)
	if err != nil {
		return err
	}
	// A caution that holds now with another token than the plan's was refused
	// by planTableIn above, with that caution: the request acknowledges the
	// plan's token only. What is left is a plan made under a caution that no
	// longer holds (the code of another account it named is gone, or the
	// session user is no longer a superuser): the plan was shown with a
	// caution that is no longer true, so it is made again, not run.
	switch {
	// No test reaches this comparison: the statements are written from the
	// request and the table, which are those of the plan once the table
	// compares the same above, so only a change of the driver's own
	// catalogue between the two (none in one process) would differ.
	case !samePlan(p.statements, c.plan.Statements):
		return errTableReplanned
	case p.caution == nil && c.plan.Caution != nil:
		return errCautionGone
	case p.caution != nil && (c.plan.Caution == nil || p.caution.Token != c.plan.Caution.Token):
		// Not reached: planTableIn refuses a caution whose token is not the
		// request's, and the request's is the plan's.
		return errWriteCaution(p.caution)
	}
	if _, err := tx.Exec(ctx, "SET LOCAL statement_timeout = "+strconv.FormatInt(limit.Milliseconds(), 10)); err != nil {
		return err
	}
	for _, st := range c.plan.Statements {
		if _, err := tx.Exec(ctx, st.Text); err != nil {
			return err
		}
	}
	return nil
}
