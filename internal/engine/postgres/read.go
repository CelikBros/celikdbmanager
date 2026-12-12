package postgres

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// quote writes a name as a quoted identifier: "Lexical Structure", section
// "Identifiers and Key Words". A quote inside the name is written twice.
func quote(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func qualified(ref engine.Ref) string {
	return quote(ref.Path[1]) + "." + quote(ref.Name)
}

// likeEscape makes a text match itself inside a LIKE pattern whose escape
// character is the backslash: "Pattern Matching", section "LIKE".
func likeEscape(text string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(text)
}

// textOf is the text of a column's value as the server itself writes it: the
// output function of the column's type, as a console's result shows it.
//
// format's %s converts its argument with the output function of the
// argument's type (text_format and text_format_string_conversion,
// src/backend/utils/adt/varlena.c, PostgreSQL 17: getTypeOutputInfo, then
// OutputFunctionCall), never through pg_cast. A cast to text is looked up in
// pg_cast by its types ("CREATE CAST": the owner of a type may make a cast
// from it to text, in any context, with a function of their own), whatever
// the search path, and the server's own casts to text write some values
// otherwise than their output does: char(n) without its trailing blanks, inet
// with its netmask, boolean as true and false ("Type Conversion", "Data Type
// Formatting Functions"; the seventh review's findings 1 and 9). The output
// function comes from pg_type.typoutput, which only a superuser can set: a
// type a role that is not a superuser may make (composite, enum, range,
// domain, an array of one) is written by the server's own record_out,
// enum_out, range_out, array_out and its base type's output, each calling
// the output of the types inside it. A value of text and varchar is its own
// text (textout, varcharout), and is taken as it is, so that its length is
// read without copying it. format is resolved in pg_catalog: the search path
// of the session's pool names nothing else a database user can write to
// (ownSearchPath).
func textOf(rel relation, column string) string {
	col := quote(column)
	switch rel.types[column].oid {
	case 25, 1043: // text, varchar ("pg_type", src/include/catalog/pg_type.dat)
		return col
	}
	return "format('%s', " + col + ")"
}

// nullOf is true where a column's value is NULL. num_nulls counts the
// arguments that are NULL ("Comparison Functions"); unlike IS NULL it does
// not look inside a composite value, which IS NULL calls NULL when every
// field of it is ("Comparison Functions and Operators"), and it calls no
// function of the value's type.
func nullOf(column string) string {
	return "num_nulls(" + quote(column) + ") = 1"
}

// errNoComparison refuses a comparison on a column of a type that is not
// the server's own (compared).
func errNoComparison(column string) error {
	return &engine.Error{Code: engine.CodeNotSupported, Position: -1, Message: bound(fmt.Sprintf("the column %s is "+
		"of a type a database user made; it is compared only by its text (contains, starts with) and by whether it is "+
		"empty, so that the comparison calls nothing of that user's", column))}
}

// errNoOperator refuses a comparison the server has no operator for on the
// column's type (comparable).
func errNoOperator(column, op string) error {
	return &engine.Error{Code: engine.CodeNotSupported, Position: -1, Message: bound(fmt.Sprintf("the column %s "+
		"cannot be compared with %s: the server has no such comparison for its type; it is compared by its text "+
		"(contains, starts with) and by whether it is empty", column, op))}
}

// errNoSort refuses a sort by a column the server cannot sort by, or that the
// driver does not sort by (ordered).
func errNoSort(column string) error {
	return &engine.Error{Code: engine.CodeNotSupported, Position: -1, Message: bound(fmt.Sprintf("the rows cannot be "+
		"sorted by the column %s: the server has no order for its type, or its order would call what a database "+
		"user made", column))}
}

// compared writes a comparison of a column with a parameter, or refuses it.
//
// An operator is chosen by the types of both sides, among the operators the
// search path shows (pg_catalog alone, ownSearchPath), but when no operator
// takes the column's type exactly the server also looks at the casts the
// column's type may be implicitly converted by ("Operator Type Resolution"),
// and the owner of a type may make such casts with a function of their own;
// and a parameter takes the column's type, whose input runs a domain's CHECK
// (an array of a domain, a composite holding one). So a comparison is written
// only where the server itself decides it:
//   - a column of one of the server's own types: the operator of that type
//     (OPERATOR(pg_catalog.op), "Operator Invocation"), the parameter read by
//     the type's own input. A user cannot make a cast between two of the
//     server's types ("CREATE CAST": the maker must own one of them), so a
//     cast of theirs can only lead to a type of theirs, which no operator of
//     pg_catalog takes but the polymorphic ones, which are matched by the
//     type itself, never through a cast ("Polymorphic Types");
//   - a domain over one of the server's own types: the column as its base
//     type (a domain is always converted to its base without a cast:
//     "Domain Types"; a cast from a domain is ignored, "CREATE CAST") and
//     the parameter read as the base type, so the domain's CHECK does not run.
//     The base type is written without a type modifier, format_type(oid,
//     -1): bpchar, "bit", numeric, character varying ("System Information
//     Functions": format_type; a modifier of -1 is "none", where the name
//     alone, character or bit, means a length of one). Its own modifier
//     would make the parameter what the domain makes of it, a numeric(5,2)
//     rounded, a char(5) or varchar(5) cut, so a filter on a domain would
//     match rows a filter on a column of the base type does not (= 1.239
//     matching 1.24, = 'abcdefg' matching 'abcde'). The eighth review's
//     M2: format_type(oid, NULL) wrote character and bit, so a domain over
//     char(5) or bit(8) was compared by its first character or bit only;
//     TestADomainIsComparedAsAColumnOfItsBase holds every base type that
//     takes a modifier to what the same filter on a column of the base
//     type answers;
//   - an enum: the enum's own comparison functions (enum_eq and the others,
//     "Enum Support Functions"), which take any enum and nothing else, so no
//     cast is looked for, and the parameter read by enum_in;
//
// anything else (a composite, a range, an array of a user's type, a type of
// an extension) is refused (errNoComparison): its comparison would call the
// comparisons of the types inside it, and its input their input functions.
// For the server's own types (and a domain over one) only the operators the
// server resolves for the type are written (comparable); any other is refused
// (errNoOperator) before anything is sent: json, xml and point, for example,
// have no equality, and the server would refuse the statement.
//
// This holds for the SQL the driver writes. What the server runs while it
// plans that SQL is not written by the driver: an IMMUTABLE function with
// constant arguments may be pre-evaluated by the planner ("Function
// Volatility Categories"), so the owner's such function in an index
// expression of the table runs, as the reader, for any query of the table.
// That is a known limit (the eighth review's C1), shown by
// TestTheGridsSQLCallsNothingOfATypesOwner.
func compared(rel relation, column, op, param string) (string, error) {
	ct := rel.types[column]
	col := quote(column)
	switch {
	case ct.own || ct.kind == "d" && ct.baseOwn:
		if !slices.Contains(ct.ops, op) {
			return "", errNoOperator(column, op)
		}
		if ct.own {
			return col + " OPERATOR(pg_catalog." + op + ") " + param, nil
		}
		return "(" + col + ")::" + ct.baseName + " OPERATOR(pg_catalog." + op + ") " + param + "::" + ct.baseName, nil
	case ct.kind == "e":
		fn := map[string]string{"=": "enum_eq", "<>": "enum_ne", "<": "enum_lt", "<=": "enum_le", ">": "enum_gt", ">=": "enum_ge"}[op]
		return "pg_catalog." + fn + "(" + col + ", " + param + ")", nil
	}
	return "", errNoComparison(column)
}

// filterPart writes one condition of a filter, or refuses it. param adds a
// parameter and returns its place. It is the only writer of a condition, and
// a column's Filters are its answers (filtersOf).
func filterPart(rel relation, cond engine.Condition, param func(any) string) (string, error) {
	op := map[engine.Operator]string{engine.OpEqual: "=", engine.OpNotEqual: "<>", engine.OpLess: "<",
		engine.OpLessOrEqual: "<=", engine.OpGreater: ">", engine.OpGreaterOrEqual: ">="}[cond.Op]
	switch cond.Op {
	case engine.OpEqual, engine.OpNotEqual, engine.OpLess, engine.OpLessOrEqual, engine.OpGreater, engine.OpGreaterOrEqual:
		return compared(rel, cond.Column, op, param(cond.Value))
	case engine.OpContains:
		// E'\\' is one backslash whatever the server's setting for
		// backslashes in plain strings is.
		return textOf(rel, cond.Column) + " LIKE " + param("%"+likeEscape(cond.Value)+"%") + `::text ESCAPE E'\\'`, nil
	case engine.OpStartsWith:
		return textOf(rel, cond.Column) + " LIKE " + param(likeEscape(cond.Value)+"%") + `::text ESCAPE E'\\'`, nil
	case engine.OpIsNull, engine.OpIsNotNull:
		// A composite whose every field is NULL IS NULL, yet the grid
		// shows it, as the server writes it, "(,)" (nullOf); so a
		// composite, or a domain over one (or over another domain), is
		// empty where its value is NULL. Any other column keeps IS NULL,
		// which an index can answer.
		ct := rel.types[cond.Column]
		isNull, notNull := quote(cond.Column)+" IS NULL", quote(cond.Column)+" IS NOT NULL"
		if ct.baseKind == "c" || ct.baseKind == "d" {
			isNull, notNull = nullOf(cond.Column), "NOT "+nullOf(cond.Column)
		}
		if cond.Op == engine.OpIsNull {
			return isNull, nil
		}
		return notNull, nil
	}
	return "", &engine.Error{Code: engine.CodeNotSupported, Message: "the comparison is not known", Position: -1}
}

// filtersOf is a column's Filters: the operators filterPart writes for it.
func filtersOf(rel relation, column string) []engine.Operator {
	var out []engine.Operator
	for _, op := range engine.Operators() {
		n := 0
		if _, err := filterPart(rel, engine.Condition{Column: column, Op: op}, func(any) string {
			n++
			return fmt.Sprintf("$%d", n)
		}); err == nil {
			out = append(out, op)
		}
	}
	return out
}

// ordered writes a column of an ORDER BY, or refuses it. It is the only writer
// of a sort, and a column's Sortable is its answer.
//
// The server sorts by the default btree operator class of the column's type
// ("ORDER BY"; sortableType), and a sort calls the comparison of the type and
// of every type inside it. So the driver sorts, as it compares (compared), by
// a column of one of the server's own types, or a domain over one, where the
// server has an order for the type; and by an enum, whose order is the
// server's enum_cmp ("Enum Support Functions"). Any other column (a composite,
// a range or an array of a user's type, a type of an extension) is refused
// (errNoSort) before anything is sent.
//
// The column is named with its relation. A plain name in ORDER BY is first
// looked for among the names of the select list ("SELECT", ORDER BY Clause:
// "an output column's name ... In case of ambiguity, an ORDER BY name will be
// interpreted as an output-column name"), and the select list's columns are
// named after their outer function or type (case, convert_to, coalesce,
// bytea, int8, bool); a qualified name is always a column of the relation.
// The eighth review's L1: a table ("case" int PRIMARY KEY) was sorted by a
// length, and with a second column the read failed, "ORDER BY "case" is
// ambiguous".
func ordered(rel relation, column string) (string, error) {
	ct := rel.types[column]
	if !(ct.kind == "e" || (ct.own || ct.kind == "d" && ct.baseOwn) && ct.sortable) {
		return "", errNoSort(column)
	}
	return qualified(rel.Ref) + "." + quote(column), nil
}

// where builds the conditions of a filter. Every value travels as a parameter.
func where(rel relation, filter []engine.Condition, args *[]any) (string, error) {
	if len(filter) == 0 {
		return "", nil
	}
	known := make(map[string]bool, len(rel.Columns))
	for _, c := range rel.Columns {
		known[c.Name] = true
	}
	param := func(v any) string {
		*args = append(*args, v)
		return fmt.Sprintf("$%d", len(*args))
	}
	var parts []string
	for _, cond := range filter {
		if !known[cond.Column] {
			return "", notFound("there is no column %s", cond.Column)
		}
		part, err := filterPart(rel, cond, param)
		if err != nil {
			return "", err
		}
		parts = append(parts, part)
	}
	return " WHERE " + strings.Join(parts, " AND "), nil
}

// readGuard begins the transaction of a Read or a Count: the lock limit of a
// structure read (readBegin), so that a read behind another session's ACCESS
// EXCLUSIVE lock (an ALTER TABLE, a VACUUM FULL, a LOCK TABLE) is answered
// with engine.CodeLocked instead of waiting until its own time limit (run on
// the lab's 17.12: a SELECT and a count(*) waited until then before), and the
// statement limit of a structure read for the description and the caution
// (guarded). The statement limit is set back to the session's own before the
// rows are read (readRows); the lock limit stays.
//
// The transaction is READ ONLY ("BEGIN", "SET TRANSACTION"): a grid read
// changes nothing, as every change is shown as SQL before it runs. A view or
// a column's expression that calls a function that writes fails with the
// server's own words (25006; run on the lab's 17.12: an INSERT, a nextval and
// a CREATE TEMP TABLE are each refused, "cannot execute ... in a read-only
// transaction"); the console still runs it. READ ONLY is not what protects a
// superuser: code run with a superuser's rights still acts outside the
// transaction (run so too: in a read-only transaction a superuser took a
// session's advisory lock, which outlasted it, and wrote a file with COPY ...
// TO). The caution is what does (guarded).
var readGuard = "BEGIN READ ONLY; SET LOCAL lock_timeout = " +
	strconv.FormatInt(engine.StructureLockWait.Milliseconds(), 10) +
	"; SET LOCAL statement_timeout = " + strconv.FormatInt(engine.StructureTimeout.Milliseconds(), 10)

// readRows sets a read's statement limit back to the session's own: "SET
// LOCAL ... TO DEFAULT" is the value the session would have without the SET
// LOCAL of readGuard ("SET": DEFAULT).
const readRows = "SET LOCAL statement_timeout TO DEFAULT"

// rollback ends a read's transaction, under a time of its own: the request's
// context may have ended.
func rollback(ctx context.Context, tx pgx.Tx) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	_ = tx.Rollback(rctx)
	cancel()
}

func (s *session) Read(ctx context.Context, req engine.ReadRequest) (engine.Rows, error) {
	// The sign-in's list of databases (listed.go).
	if err := s.settings.listed.CheckRef(req.Relation); err != nil {
		return nil, err
	}
	// The rows keep the session's life until they are closed (bind).
	ctx, done := s.bind(ctx)
	ctx, stop := withLimit(ctx, req.Limits)
	var tx pgx.Tx
	cancel := func() {
		if tx != nil {
			rollback(ctx, tx)
		}
		stop()
		done()
	}
	fail := func(err error) (engine.Rows, error) {
		err = s.readWrap(ctx, err)
		cancel()
		return nil, err
	}
	if len(req.Relation.Path) != 2 {
		return fail(notFound("%s is not inside a schema", req.Relation.Name))
	}
	pool, err := s.conns(ctx, req.Relation.Path[0])
	if err != nil {
		return fail(err)
	}
	if tx, err = pool.BeginTx(ctx, pgx.TxOptions{BeginQuery: readGuard}); err != nil {
		tx = nil
		return fail(err)
	}
	rel, err := s.guarded(ctx, tx, req.Relation, req.Acknowledged)
	if err != nil {
		return fail(err)
	}

	byName := make(map[string]engine.Column, len(rel.Columns))
	for _, c := range rel.Columns {
		byName[c.Name] = c
	}
	columns := rel.Columns
	if len(req.Columns) > 0 {
		columns = nil
		for _, name := range req.Columns {
			c, ok := byName[name]
			if !ok {
				return fail(notFound("there is no column %s", name))
			}
			columns = append(columns, c)
		}
	}

	maxCell := req.Limits.MaxCellBytes
	if maxCell <= 0 {
		maxCell = 1 << 20
	}
	var args []any
	sql := "SELECT " + strings.Join(selectList(rel, columns, maxCell), ", ") + " FROM " + qualified(rel.Ref)

	cond, err := where(rel, req.Filter, &args)
	if err != nil {
		return fail(err)
	}
	sql += cond

	// The key's columns end every order, so that pages do not overlap when
	// the chosen order leaves rows tied. They are written as every column of
	// a sort is (ordered), but are not refused: the server keeps a key by a
	// btree index on its columns.
	var orders []string
	sorted := make(map[string]bool)
	for _, o := range req.Sort {
		if _, ok := byName[o.Column]; !ok {
			return fail(notFound("there is no column %s", o.Column))
		}
		column, err := ordered(rel, o.Column)
		if err != nil {
			return fail(err)
		}
		dir := " ASC"
		if o.Descending {
			dir = " DESC"
		}
		orders = append(orders, column+dir)
		sorted[o.Column] = true
	}
	for _, k := range rel.Key {
		if !sorted[k] {
			orders = append(orders, qualified(rel.Ref)+"."+quote(k)+" ASC")
		}
	}
	if len(orders) > 0 {
		sql += " ORDER BY " + strings.Join(orders, ", ")
	}

	maxRows := req.Limits.MaxRows
	if maxRows <= 0 {
		maxRows = 1000
	}
	// One row more than the limit is asked for, only to learn whether more
	// are there.
	sql += fmt.Sprintf(" LIMIT %d OFFSET %d", maxRows+1, max(req.Offset, 0))

	if _, err := tx.Exec(ctx, readRows); err != nil {
		return fail(err)
	}
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return fail(err)
	}
	return &tableRows{s: s, ctx: ctx, cancel: cancel, rows: rows, columns: columns, maxRows: maxRows, maxCell: maxCell}, nil
}

// tableRows are the rows of a Read.
type tableRows struct {
	s       *session
	ctx     context.Context
	cancel  context.CancelFunc
	rows    pgx.Rows
	columns []engine.Column
	maxRows int
	maxCell int
	count   int
	more    bool
	current []engine.Value
	err     error
}

func (r *tableRows) Columns() []engine.Column { return r.columns }
func (r *tableRows) Row() []engine.Value      { return r.current }
func (r *tableRows) More() bool               { return r.more }
func (r *tableRows) Err() error               { return r.err }

func (r *tableRows) Next(context.Context) bool {
	if r.err != nil || r.more {
		return false
	}
	if !r.rows.Next() {
		r.err = r.s.readWrap(r.ctx, r.rows.Err())
		return false
	}
	if r.count == r.maxRows {
		r.more = true
		return false
	}
	r.count++
	values, err := scanValues(r.rows.Scan, r.columns, r.maxCell)
	if err != nil {
		r.err = r.s.wrap(r.ctx, err)
		return false
	}
	r.current = values
	return true
}

// selectList asks for each of columns as text, cut on the server, together
// with its full length and whether the cut took anything: a long value never
// travels whole. A binary column sends its length only. Read and a change's
// RETURNING (change.go) use it, and scanValues reads what it asks for.
//
// The text travels as the bytes of its UTF-8 form (convert_to, "Other
// Binary String Functions"), and in a SQL_ASCII database as the bytes it
// holds: the connection reads UTF8 (fill), and the server refuses to send
// a text of a SQL_ASCII database that is not UTF-8 ("invalid byte
// sequence", 22021; "Character Set Support": no conversion from SQL_ASCII
// is possible, and the result is checked), also when its own cut split a
// character. As bytes it arrives, and utf8Text decides whether it is text.
// convert_to to SQL_ASCII returns the bytes unchanged.
func selectList(rel relation, columns []engine.Column, maxCell int) []string {
	var selects []string
	for _, c := range columns {
		col := quote(c.Name)
		if c.Class == engine.ClassBinary {
			// bytea, or a domain over it (classOf names only the server's
			// own types), whose octet_length is pg_catalog's.
			selects = append(selects, "NULL::bytea", "octet_length("+col+")::bigint", "false")
		} else {
			// The text the server writes for the value (textOf), its
			// length where the value is not NULL (nullOf).
			text := textOf(rel, c.Name)
			selects = append(selects,
				fmt.Sprintf("convert_to(left(%s, %d), %s)", text, maxCell, readEncoding),
				fmt.Sprintf("CASE WHEN NOT %s THEN octet_length(%s)::bigint END", nullOf(c.Name), text),
				fmt.Sprintf("coalesce(char_length(%s) > %d, false)", text, maxCell))
		}
	}
	return selects
}

// scanValues reads one row of what selectList asked for.
func scanValues(scan func(...any) error, columns []engine.Column, maxCell int) ([]engine.Value, error) {
	targets := make([]any, 0, 3*len(columns))
	texts := make([][]byte, len(columns))
	sizes := make([]*int64, len(columns))
	cuts := make([]bool, len(columns))
	for i := range columns {
		targets = append(targets, &texts[i], &sizes[i], &cuts[i])
	}
	if err := scan(targets...); err != nil {
		return nil, err
	}
	out := make([]engine.Value, len(columns))
	for i, c := range columns {
		if sizes[i] == nil {
			out[i] = engine.Value{Null: true}
			continue
		}
		v := engine.Value{Size: *sizes[i]}
		if c.Class == engine.ClassBinary {
			v.Binary = true
		} else if texts[i] != nil {
			// left() cut the text to maxCell characters where the server
			// says so; the text is cut again here to maxCell bytes.
			text, ok := utf8Text(string(texts[i]), cuts[i])
			if ok {
				v.Text = cut(text, maxCell)
				v.Truncated = cuts[i] || len(v.Text) < len(text)
			} else {
				v.Binary = true
			}
		}
		out[i] = v
	}
	return out, nil
}

// readEncoding is the encoding a Read asks the text of a cell in: UTF8, and in
// a SQL_ASCII database SQL_ASCII, which leaves the bytes as they are.
//
// A known limit: a database of another encoding may hold a character with no
// UTF-8 form too (a byte a single-byte encoding leaves undefined, as WIN1252's
// 0x81, which the server stores unchecked). convert_to to UTF8 then fails with
// the server's 22P05 (untranslatable_character), and the Read answers that
// error instead of the rows; the grid does not show such a cell as bytes.
const readEncoding = "CASE current_setting('server_encoding') WHEN 'SQL_ASCII' THEN 'SQL_ASCII' ELSE 'UTF8' END"

func (r *tableRows) Close() error {
	r.rows.Close()
	r.cancel()
	return nil
}

// cut shortens a text to at most limit bytes without splitting a character.
func cut(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}

// utf8Text returns a value's bytes as text, and false when they are not UTF-8.
// Such a value is delivered as binary with its size, and never as cut: the
// caller sees that it is not text as it stands, instead of text changed on the
// way (the contract's Value; decided on 4 December 2026). cut says that the
// server itself cut the value at the cell limit, to a number of characters: in
// a database whose characters are single bytes (PostgreSQL's SQL_ASCII) that
// cut may split a UTF-8 sequence at the end, and only then is that incomplete
// last character dropped before the bytes are looked at. A cut never turns a
// value into an empty text: where nothing would be left, the value is not
// text as it stands (the fourth review's M3, where a value re-encoded on the
// way came as an empty text marked cut).
func utf8Text(s string, cut bool) (string, bool) {
	if cut {
		for i := len(s) - 1; i >= 0 && i >= len(s)-utf8.UTFMax; i-- {
			if utf8.RuneStart(s[i]) {
				if !utf8.FullRuneInString(s[i:]) {
					if i == 0 {
						return "", false
					}
					s = s[:i]
				}
				break
			}
		}
	}
	return s, utf8.ValidString(s)
}

// withLimit gives the work its time limit.
func withLimit(ctx context.Context, limits engine.Limits) (context.Context, context.CancelFunc) {
	if limits.Timeout > 0 {
		return context.WithTimeout(ctx, limits.Timeout)
	}
	return context.WithCancel(ctx)
}

func (s *session) Count(ctx context.Context, req engine.CountRequest) (engine.Count, error) {
	// The sign-in's list of databases (listed.go).
	if err := s.settings.listed.CheckRef(req.Relation); err != nil {
		return engine.Count{}, err
	}
	ctx, done := s.bind(ctx)
	defer done()
	ctx, cancel := withLimit(ctx, req.Limits)
	defer cancel()
	n, err := s.count(ctx, req)
	return n, s.readWrap(ctx, err)
}

// count is Count in a read's transaction (readGuard).
func (s *session) count(ctx context.Context, req engine.CountRequest) (engine.Count, error) {
	if len(req.Relation.Path) != 2 {
		return engine.Count{}, notFound("%s is not inside a schema", req.Relation.Name)
	}
	pool, err := s.conns(ctx, req.Relation.Path[0])
	if err != nil {
		return engine.Count{}, err
	}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{BeginQuery: readGuard})
	if err != nil {
		return engine.Count{}, err
	}
	defer rollback(ctx, tx)

	if req.Estimate && len(req.Filter) == 0 {
		// pg_class.reltuples is the planner's estimate; it is -1 for a
		// table that has never been vacuumed or analysed ("pg_class",
		// system catalogs). It reads no row, so no caution holds it.
		rel, err := s.describeIn(ctx, tx, req.Relation)
		if err != nil {
			return engine.Count{}, err
		}
		var estimate int64
		if err := tx.QueryRow(ctx, `SELECT reltuples::bigint FROM pg_class WHERE oid = $1`, rel.oid).Scan(&estimate); err != nil {
			return engine.Count{}, err
		}
		if estimate >= 0 {
			return engine.Count{Rows: estimate, Estimated: true}, nil
		}
	}

	rel, err := s.guarded(ctx, tx, req.Relation, req.Acknowledged)
	if err != nil {
		return engine.Count{}, err
	}
	var args []any
	cond, err := where(rel, req.Filter, &args)
	if err != nil {
		return engine.Count{}, err
	}
	if _, err := tx.Exec(ctx, readRows); err != nil {
		return engine.Count{}, err
	}
	var n int64
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+qualified(rel.Ref)+cond, args...).Scan(&n); err != nil {
		return engine.Count{}, err
	}
	return engine.Count{Rows: n}, nil
}
