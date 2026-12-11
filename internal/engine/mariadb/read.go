package mariadb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// quote writes a name as a quoted identifier: between backticks, a backtick
// inside the name written twice ("Identifier Names", both manuals). Under the
// ANSI_QUOTES mode a double quote also quotes a name, but the backtick always
// does, so the driver's statements read the same under every mode.
func quote(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

func qualified(ref engine.Ref) string {
	return quote(ref.Path[0]) + "." + quote(ref.Name)
}

// likeEscape makes a text match itself inside a LIKE pattern whose escape
// character is "!".
//
// The pattern travels as a parameter, so no string-literal rule touches it.
// Only the escape character is written into the statement, and the backslash,
// LIKE's default, would be read differently there with and without the
// NO_BACKSLASH_ESCAPES mode ("String Literals"; "LIKE", both manuals). "!" means
// nothing in a string literal under any mode. With an ESCAPE clause the
// backslash in the pattern is an ordinary character. TestLikeMatchesItself
// proves both on the engine, under both settings of the mode.
func likeEscape(text string) string {
	return strings.NewReplacer(`!`, `!!`, `%`, `!%`, `_`, `!_`).Replace(text)
}

const likeTail = ` ESCAPE '!'`

// render says how a column is read.
type render int

const (
	// renderText: the value as text, cut on the server.
	renderText render = iota
	// renderBinary: only the length travels.
	renderBinary
)

// renderOf picks how a column travels, and the expression that gives its text.
func renderOf(col engine.Column, dataType string) (render, string) {
	name := quote(col.Name)
	switch {
	case col.Class == engine.ClassBinary, dataType == "vector":
		return renderBinary, ""
	case dataType == "bit":
		// A BIT value is bytes; its number is what a person reads.
		return renderText, name + " + 0"
	case isSpatial(dataType):
		// A spatial value is stored as bytes; its well-known text is what a
		// person reads ("ST_AsText", both manuals).
		return renderText, "ST_AsText(" + name + ")"
	}
	return renderText, name
}

func isSpatial(dataType string) bool {
	switch dataType {
	case "geometry", "point", "linestring", "polygon", "multipoint", "multilinestring",
		"multipolygon", "geometrycollection", "geomcollection":
		return true
	}
	return false
}

// asText is the expression for a column's text form, for LIKE.
func asText(col engine.Column, dataType string) string {
	_, expr := renderOf(col, dataType)
	if expr == "" {
		expr = quote(col.Name)
	}
	switch col.Class {
	case engine.ClassText, engine.ClassEnum, engine.ClassSet:
		if expr == quote(col.Name) {
			// Compared in the column's own collation.
			return expr
		}
	}
	return "CAST(" + expr + " AS CHAR)"
}

// filterPart writes one condition of a filter, or refuses it. param adds a
// parameter ("?", the engine's only placeholder). A text compared with a
// column is converted by the server to the column's type ("Type Conversion in
// Expression Evaluation"), which is how a typed text finds a number or a date.
// It is the only writer of a condition, and a column's Filters are its answers
// (filtersOf).
//
// The server takes every comparison with a text on every type: on the lab's
// 11.8.9 the six comparisons and ORDER BY ran, with a text that is and one that
// is not a value of the type, on POINT, GEOMETRY, INET6, INET4, UUID, JSON,
// BIT, YEAR, SET, ENUM, VECTOR, BLOB and DATE columns; a text that is not a
// value of the type gives a warning ("Incorrect inet6 value", 1292), not an
// error. So every column takes the six comparisons, and sorts.
//
// Contains and starts with compare the column's text (asText), and a VECTOR
// has none: on the lab's 11.8.9 CAST of a VECTOR AS CHAR is refused ("Illegal
// parameter data type vector for operation 'cast_as_char'"), and Read
// shows only its length (renderOf). So a VECTOR column does not take them.
func filterPart(rel relation, c engine.Column, cond engine.Condition, param func(any)) (string, error) {
	col := quote(cond.Column)
	if (cond.Op == engine.OpContains || cond.Op == engine.OpStartsWith) && rel.dataTypes[c.Name] == "vector" {
		return "", &engine.Error{Code: engine.CodeNotSupported, Position: -1, Message: bound(fmt.Sprintf(
			"the column %s has no text to search: it is compared by value and by whether it is empty", c.Name))}
	}
	compare := func(op string) (string, error) {
		param(cond.Value)
		return col + " " + op + " ?", nil
	}
	switch cond.Op {
	case engine.OpEqual:
		return compare("=")
	case engine.OpNotEqual:
		return compare("<>")
	case engine.OpLess:
		return compare("<")
	case engine.OpLessOrEqual:
		return compare("<=")
	case engine.OpGreater:
		return compare(">")
	case engine.OpGreaterOrEqual:
		return compare(">=")
	case engine.OpContains:
		param("%" + likeEscape(cond.Value) + "%")
		return asText(c, rel.dataTypes[c.Name]) + " LIKE ?" + likeTail, nil
	case engine.OpStartsWith:
		param(likeEscape(cond.Value) + "%")
		return asText(c, rel.dataTypes[c.Name]) + " LIKE ?" + likeTail, nil
	case engine.OpIsNull:
		return col + " IS NULL", nil
	case engine.OpIsNotNull:
		return col + " IS NOT NULL", nil
	}
	return "", &engine.Error{Code: engine.CodeNotSupported, Message: "the comparison is not known", Position: -1}
}

// filtersOf is a column's Filters: the operators filterPart writes for it.
func filtersOf(rel relation, column string) []engine.Operator {
	var c engine.Column
	for _, col := range rel.Columns {
		if col.Name == column {
			c = col
		}
	}
	var out []engine.Operator
	for _, op := range engine.Operators() {
		if _, err := filterPart(rel, c, engine.Condition{Column: column, Op: op}, func(any) {}); err == nil {
			out = append(out, op)
		}
	}
	return out
}

// ordered writes a column of an ORDER BY. It is the only writer of a sort, and
// a column's Sortable is its answer: every column sorts (see filterPart).
//
// The column is named with its relation. ORDER BY may name a select
// expression by its alias, and where an alias is also the name of a column of
// the FROM clause it takes the alias, without a warning; a column is reached
// for certain by qualifying it with its table ("ORDER BY", section "Aliases in
// ORDER BY"). A select expression without an alias is named by its own text:
// on MariaDB 11.8.9 in the lab, a column named OCTET_LENGTH(`b`) beside a
// binary column b, and one named NULL, sorted by the driver's own select
// expressions of those texts, and in the qualified form by their values (the
// eighth review's L1, found on PostgreSQL; TestTheSortNamesTheTablesColumn).
func ordered(rel relation, column string) (string, error) {
	return qualified(rel.Ref) + "." + quote(column), nil
}

// where builds the conditions of a filter. Every value travels as a parameter.
func where(rel relation, filter []engine.Condition, args *[]any) (string, error) {
	if len(filter) == 0 {
		return "", nil
	}
	byName := make(map[string]engine.Column, len(rel.Columns))
	for _, c := range rel.Columns {
		byName[c.Name] = c
	}
	var parts []string
	for _, cond := range filter {
		c, ok := byName[cond.Column]
		if !ok {
			return "", notFound("there is no column %s", cond.Column)
		}
		if !c.Accepts(cond.Op) {
			return "", &engine.Error{Code: engine.CodeNotSupported, Message: "the comparison is not offered for this column", Position: -1}
		}
		part, err := filterPart(rel, c, cond, func(v any) { *args = append(*args, v) })
		if err != nil {
			return "", err
		}
		parts = append(parts, part)
	}
	return " WHERE " + strings.Join(parts, " AND "), nil
}

// limited puts the engine's own time limit on a SELECT the driver wrote, a
// little later than the tool's own, for the case that the tool cannot reach the
// server to stop it. MariaDB: SET STATEMENT max_statement_time = seconds FOR
// ("SET STATEMENT"). MySQL: the optimizer hint MAX_EXECUTION_TIME(milliseconds)
// ("Optimizer Hints").
//
// On MariaDB it also puts the lock limit of a structure read on it,
// lock_wait_timeout = lockWait ("SET STATEMENT"; structured): a SELECT waits
// for a table's metadata lock while another session holds a lock that
// excludes reading (LOCK TABLES ... WRITE, an ALTER TABLE that copies), and
// is then refused with error 1205, engine.CodeLocked (readWrap), instead of
// waiting until its own time limit (run on the lab's 11.8.9: a SELECT and a
// COUNT(*) waited until then before). MySQL has no SET STATEMENT, and no lock
// limit is set there, as for the structure reads.
func (s *session) limited(text string, timeout time.Duration) string {
	if s.mariadb {
		set := "SET STATEMENT lock_wait_timeout = " + strconv.FormatInt(int64(lockWait/time.Second), 10)
		if timeout > 0 {
			set += ", max_statement_time = " + strconv.FormatFloat((timeout+2*time.Second).Seconds(), 'f', 3, 64)
		}
		return set + " FOR " + text
	}
	if timeout <= 0 {
		return text
	}
	timeout += 2 * time.Second
	rest, _ := strings.CutPrefix(text, "SELECT ")
	return fmt.Sprintf("SELECT /*+ MAX_EXECUTION_TIME(%d) */ %s", timeout.Milliseconds(), rest)
}

// beginRead begins the transaction a Read or a Count reads the table in:
// START TRANSACTION READ ONLY ("START TRANSACTION", Access Mode, MariaDB). A
// grid read changes nothing, as every change is shown as SQL before it runs:
// a view whose stored function writes is refused with the
// server's own words, and nothing is written (run on the lab's 11.8.9: error
// 1792, "Cannot execute statement in a READ ONLY transaction", for a write to
// an InnoDB table, to a MyISAM and to an Aria table, and for CREATE TEMPORARY
// TABLE; without the transaction, a Read of such a view wrote, and committed,
// a row for each time the function ran). It is not what protects the reader:
// code a read runs still acts outside the transaction (GET_LOCK, run so too);
// the caution does. The statement's lock limit and time limit stay on the
// statement (limited). MySQL: untested, the lab has no MySQL.
func (p *pinned) beginRead(ctx context.Context) error {
	lib, g := p.s.watch(ctx, p.id)
	_, err := p.conn.ExecContext(lib, "START TRANSACTION READ ONLY")
	g.end()
	return err
}

// endRead ends a read's transaction with ROLLBACK, under a time of its own:
// the request may have ended. A connection the rollback fails on is closed
// instead of going back to the pool, so that no connection of the pool is
// left inside a transaction ("START TRANSACTION", autocommit: the transaction
// lasts until COMMIT or ROLLBACK; run on the lab's 11.8.9: @@in_transaction is
// 0 again after the rollback, also after a failed and after a cancelled read).
// A begin that fails is rolled back too: the server may have begun.
func (p *pinned) endRead() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := p.conn.ExecContext(ctx, "ROLLBACK"); err != nil {
		p.s.forget(p.conn)
		_ = p.conn.Raw(func(any) error { return driver.ErrBadConn })
	}
}

func (s *session) Read(ctx context.Context, req engine.ReadRequest) (engine.Rows, error) {
	// The sign-in's list of databases (listed.go).
	if err := s.settings.listed.CheckRef(req.Relation); err != nil {
		return nil, err
	}
	// The rows keep the session's life until they are closed (bind).
	ctx, done := s.bind(ctx)
	ctx, stop := withLimit(ctx, req.Limits)
	cancel := func() {
		stop()
		done()
	}
	p, err := s.pin(ctx)
	if err != nil {
		cancel()
		return nil, err
	}
	fail := func(err error) (engine.Rows, error) {
		err = s.wrap(ctx, err)
		p.release()
		cancel()
		return nil, err
	}
	rel, err := s.describe(ctx, p, req.Relation)
	if err != nil {
		return fail(err)
	}
	if rel.Caution != nil && rel.Caution.Token != req.Acknowledged {
		return fail(errCaution(rel.Caution))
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
	renders, selects := selectList(rel, columns, maxCell)
	text := "SELECT " + strings.Join(selects, ", ") + " FROM " + qualified(rel.Ref)

	var args []any
	cond, err := where(rel, req.Filter, &args)
	if err != nil {
		return fail(err)
	}
	text += cond

	// The key's columns end every order, so that pages do not overlap when
	// the chosen order leaves rows tied. Every column is written by ordered.
	var orders []string
	sorted := make(map[string]bool)
	for _, o := range req.Sort {
		c, ok := byName[o.Column]
		if !ok {
			return fail(notFound("there is no column %s", o.Column))
		}
		if !c.Sortable {
			return fail(&engine.Error{Code: engine.CodeNotSupported, Message: "the rows cannot be sorted by this column", Position: -1})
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
			column, _ := ordered(rel, k)
			orders = append(orders, column+" ASC")
		}
	}
	if len(orders) > 0 {
		text += " ORDER BY " + strings.Join(orders, ", ")
	}

	maxRows := req.Limits.MaxRows
	if maxRows <= 0 {
		maxRows = 1000
	}
	// One row more than the limit is asked for, only to learn whether more
	// are there.
	text += fmt.Sprintf(" LIMIT %d OFFSET %d", maxRows+1, max(req.Offset, 0))

	if err := p.beginRead(ctx); err != nil {
		p.endRead()
		return fail(err)
	}
	lib, g := s.watch(ctx, p.id)
	rows, err := p.conn.QueryContext(lib, s.limited(text, req.Limits.Timeout), args...)
	if err != nil {
		err = s.readWrap(p.wrap(ctx, err))
		g.end()
		p.endRead()
		p.release()
		cancel()
		return nil, err
	}
	return &tableRows{s: s, ctx: ctx, cancel: cancel, p: p, g: g, rows: rows,
		columns: columns, renders: renders, maxRows: maxRows, maxCell: maxCell}, nil
}

// selectList asks for each of columns as text, cut on the server, together
// with the full length of that text in bytes: a long value never travels
// whole. LEFT counts characters, so a cut text may still hold more than
// maxCell bytes and is cut again here. OCTET_LENGTH counts bytes in both
// products; LENGTH counts characters in MariaDB's Oracle mode ("LENGTH",
// "OCTET_LENGTH"). A binary column sends its length only. Read and a
// change's answer (change.go) use it, and scanValues reads what it asks for.
func selectList(rel relation, columns []engine.Column, maxCell int) ([]render, []string) {
	renders := make([]render, len(columns))
	var selects []string
	for i, c := range columns {
		r, expr := renderOf(c, rel.dataTypes[c.Name])
		renders[i] = r
		if r == renderBinary {
			selects = append(selects, "NULL", "OCTET_LENGTH("+quote(c.Name)+")")
		} else {
			text := "CAST(" + expr + " AS CHAR)"
			selects = append(selects, fmt.Sprintf("LEFT(%s, %d)", text, maxCell), "OCTET_LENGTH("+text+")")
		}
	}
	return renders, selects
}

// scanValues reads one row of what selectList asked for.
func scanValues(scan func(...any) error, renders []render, maxCell int) ([]engine.Value, error) {
	targets := make([]any, 0, 2*len(renders))
	texts := make([]sql.NullString, len(renders))
	sizes := make([]sql.NullInt64, len(renders))
	for i := range renders {
		targets = append(targets, &texts[i], &sizes[i])
	}
	if err := scan(targets...); err != nil {
		return nil, err
	}
	out := make([]engine.Value, len(renders))
	for i := range renders {
		if !sizes[i].Valid {
			out[i] = engine.Value{Null: true}
			continue
		}
		v := engine.Value{Size: sizes[i].Int64}
		if renders[i] == renderBinary {
			v.Binary = true
		} else if texts[i].Valid {
			// LEFT cuts by characters of the connection's character set;
			// a value whose bytes are not UTF-8 goes as binary.
			text, ok := utf8Text(texts[i].String, int64(len(texts[i].String)) < v.Size)
			if ok {
				v.Text = cut(text, maxCell)
				v.Truncated = int64(len(v.Text)) < v.Size
			} else {
				v.Binary = true
			}
		}
		out[i] = v
	}
	return out, nil
}

// tableRows are the rows of a Read.
type tableRows struct {
	s       *session
	ctx     context.Context
	cancel  context.CancelFunc
	p       *pinned
	g       *guard
	rows    *sql.Rows
	columns []engine.Column
	renders []render
	maxRows int
	maxCell int
	count   int
	more    bool
	closed  bool
	current []engine.Value
	err     error
}

func (r *tableRows) Columns() []engine.Column { return r.columns }
func (r *tableRows) Row() []engine.Value      { return r.current }
func (r *tableRows) More() bool               { return r.more }
func (r *tableRows) Err() error               { return r.err }

func (r *tableRows) Next(context.Context) bool {
	if r.err != nil || r.more || r.closed {
		return false
	}
	if !r.rows.Next() {
		err := r.rows.Err()
		if err == nil && r.g.killed.Load() {
			err = r.ctx.Err()
		}
		r.err = r.s.readWrap(r.p.wrap(r.ctx, err))
		return false
	}
	r.p.meter.reset()
	if r.count == r.maxRows {
		r.more = true
		return false
	}
	r.count++
	values, err := scanValues(r.rows.Scan, r.renders, r.maxCell)
	if err != nil {
		r.err = r.p.wrap(r.ctx, err)
		return false
	}
	r.current = values
	return true
}

func (r *tableRows) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	drain(r.rows, r.p.meter)
	_ = r.rows.Close()
	r.g.end()
	r.p.endRead()
	r.p.release()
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
// server cut the value to a number of characters: should that cut split a
// UTF-8 sequence at the end, the incomplete last character is dropped before
// the bytes are looked at. A cut never turns a value into an empty text: where
// nothing would be left, the value is not text as it stands (the fourth
// review's M3, on the other engine).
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

// estimate reads the storage engine's own figure of a table's rows,
// TABLES.TABLE_ROWS: exact for MyISAM and Aria, an estimate for InnoDB, NULL
// for a view ("Information Schema TABLES Table"); MySQL may answer from a cache
// up to information_schema_stats_expiry old. It is read as a structure read
// is (read: lock_wait_timeout and max_statement_time set for the statement, and
// the warning 1205 of a wait for a table's metadata lock past it answered
// engine.CodeLocked), so a table another session holds an exclusive lock on is
// waited for at most the contract's lock limit, not the server's own
// lock_wait_timeout (a day, unless the server is set otherwise: "Server System
// Variables"). Not found, or NULL, is an invalid figure.
func (p *pinned) estimate(ctx context.Context, db, table string) (sql.NullInt64, error) {
	var estimate sql.NullInt64
	found, err := p.read(ctx, `SELECT TABLE_ROWS FROM information_schema.TABLES
		WHERE `+sameName("TABLE_SCHEMA")+` AND `+sameName("TABLE_NAME"),
		[]any{db, db, table, table}, &estimate)
	if err != nil || !found {
		return sql.NullInt64{}, err
	}
	return estimate, nil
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
	var out engine.Count
	err := s.withConn(ctx, func(p *pinned) error {
		rel, err := s.describe(ctx, p, req.Relation)
		if err != nil {
			return err
		}
		db := rel.Ref.Path[0]
		// A view has no estimate (below), so its caution holds every
		// count of it.
		if rel.Caution != nil && rel.Caution.Token != req.Acknowledged {
			return errCaution(rel.Caution)
		}
		if req.Estimate && len(req.Filter) == 0 && rel.Ref.Kind != engine.KindView {
			estimate, err := p.estimate(ctx, db, rel.Ref.Name)
			if err != nil {
				return err
			}
			if estimate.Valid {
				out = engine.Count{Rows: estimate.Int64, Estimated: true}
				return nil
			}
		}
		var args []any
		cond, err := where(rel, req.Filter, &args)
		if err != nil {
			return err
		}
		if err := p.beginRead(ctx); err != nil {
			p.endRead()
			return err
		}
		defer p.endRead()
		_, err = p.one(ctx, s.limited("SELECT COUNT(*) FROM "+qualified(rel.Ref)+cond, req.Limits.Timeout), args, &out.Rows)
		return s.readWrap(err)
	})
	if err != nil {
		return engine.Count{}, s.wrap(ctx, err)
	}
	return out, nil
}
