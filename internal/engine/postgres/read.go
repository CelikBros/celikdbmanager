package postgres

import (
	"context"
	"fmt"
	"strings"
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

// where builds the conditions of a filter. Every value travels as a parameter.
// A text parameter compared with a column takes the column's type on the
// server, which is how a typed text finds a number or a date.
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
		col := quote(cond.Column)
		switch cond.Op {
		case engine.OpEqual:
			parts = append(parts, col+" = "+param(cond.Value))
		case engine.OpNotEqual:
			parts = append(parts, col+" <> "+param(cond.Value))
		case engine.OpLess:
			parts = append(parts, col+" < "+param(cond.Value))
		case engine.OpLessOrEqual:
			parts = append(parts, col+" <= "+param(cond.Value))
		case engine.OpGreater:
			parts = append(parts, col+" > "+param(cond.Value))
		case engine.OpGreaterOrEqual:
			parts = append(parts, col+" >= "+param(cond.Value))
		case engine.OpContains:
			// E'\\' is one backslash whatever the server's setting for
			// backslashes in plain strings is.
			parts = append(parts, col+"::text LIKE "+param("%"+likeEscape(cond.Value)+"%")+`::text ESCAPE E'\\'`)
		case engine.OpStartsWith:
			parts = append(parts, col+"::text LIKE "+param(likeEscape(cond.Value)+"%")+`::text ESCAPE E'\\'`)
		case engine.OpIsNull:
			parts = append(parts, col+" IS NULL")
		case engine.OpIsNotNull:
			parts = append(parts, col+" IS NOT NULL")
		default:
			return "", &engine.Error{Code: engine.CodeNotSupported, Message: "the comparison is not known", Position: -1}
		}
	}
	return " WHERE " + strings.Join(parts, " AND "), nil
}

func (s *session) Read(ctx context.Context, req engine.ReadRequest) (engine.Rows, error) {
	ctx, cancel := withLimit(ctx, req.Limits)
	rel, err := s.describe(ctx, req.Relation)
	if err != nil {
		err = s.wrap(ctx, err)
		cancel()
		return nil, err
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
				cancel()
				return nil, notFound("there is no column %s", name)
			}
			columns = append(columns, c)
		}
	}

	maxCell := req.Limits.MaxCellBytes
	if maxCell <= 0 {
		maxCell = 1 << 20
	}
	var args []any
	// Each column is asked for as text, cut on the server, together with its
	// full length: a long value never travels whole. A binary column sends
	// its length only.
	var selects []string
	for _, c := range columns {
		col := quote(c.Name)
		if c.Class == engine.ClassBinary {
			selects = append(selects, "NULL::text", "octet_length("+col+")::bigint")
		} else {
			selects = append(selects, fmt.Sprintf("left(%s::text, %d)", col, maxCell), "octet_length("+col+"::text)::bigint")
		}
	}
	sql := "SELECT " + strings.Join(selects, ", ") + " FROM " + qualified(rel.Ref)

	cond, err := where(rel, req.Filter, &args)
	if err != nil {
		cancel()
		return nil, err
	}
	sql += cond

	// The key's columns end every order, so that pages do not overlap when
	// the chosen order leaves rows tied.
	var orders []string
	ordered := make(map[string]bool)
	for _, o := range req.Sort {
		if _, ok := byName[o.Column]; !ok {
			cancel()
			return nil, notFound("there is no column %s", o.Column)
		}
		dir := " ASC"
		if o.Descending {
			dir = " DESC"
		}
		orders = append(orders, quote(o.Column)+dir)
		ordered[o.Column] = true
	}
	for _, k := range rel.Key {
		if !ordered[k] {
			orders = append(orders, quote(k)+" ASC")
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

	pool, err := s.pool(ctx, rel.Ref.Path[0])
	if err != nil {
		err = s.wrap(ctx, err)
		cancel()
		return nil, err
	}
	rows, err := pool.Query(ctx, sql, args...)
	if err != nil {
		err = s.wrap(ctx, err)
		cancel()
		return nil, err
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
		r.err = r.s.wrap(r.ctx, r.rows.Err())
		return false
	}
	if r.count == r.maxRows {
		r.more = true
		return false
	}
	r.count++
	targets := make([]any, 0, 2*len(r.columns))
	texts := make([]*string, len(r.columns))
	sizes := make([]*int64, len(r.columns))
	for i := range r.columns {
		targets = append(targets, &texts[i], &sizes[i])
	}
	if err := r.rows.Scan(targets...); err != nil {
		r.err = r.s.wrap(r.ctx, err)
		return false
	}
	r.current = make([]engine.Value, len(r.columns))
	for i, c := range r.columns {
		if sizes[i] == nil {
			r.current[i] = engine.Value{Null: true}
			continue
		}
		v := engine.Value{Size: *sizes[i]}
		if c.Class == engine.ClassBinary {
			v.Binary = true
		} else if texts[i] != nil {
			// left() cut the text to maxCell characters; whether it did is
			// told by the full length in bytes.
			text, ok := utf8Text(*texts[i], int64(len(*texts[i])) < v.Size)
			if ok {
				v.Text = cut(text, r.maxCell)
				v.Truncated = int64(len(v.Text)) < v.Size
			} else {
				v.Binary = true
			}
		}
		r.current[i] = v
	}
	return true
}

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
// Such a value is delivered as binary with its size: the caller sees that it
// is not text as it stands, instead of text changed on the way (the contract's
// Value; decided on 4 December 2026). cut says that the server cut the value
// to a number of characters: in a database whose characters are single bytes
// (PostgreSQL's SQL_ASCII) the cut may split a UTF-8 sequence at the end, and
// that incomplete last character is dropped before the bytes are looked at.
func utf8Text(s string, cut bool) (string, bool) {
	if cut {
		for i := len(s) - 1; i >= 0 && i >= len(s)-utf8.UTFMax; i-- {
			if utf8.RuneStart(s[i]) {
				if !utf8.FullRuneInString(s[i:]) {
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
	ctx, cancel := withLimit(ctx, req.Limits)
	defer cancel()
	rel, err := s.describe(ctx, req.Relation)
	if err != nil {
		return engine.Count{}, s.wrap(ctx, err)
	}
	pool, err := s.pool(ctx, rel.Ref.Path[0])
	if err != nil {
		return engine.Count{}, s.wrap(ctx, err)
	}

	if req.Estimate && len(req.Filter) == 0 {
		// pg_class.reltuples is the planner's estimate; it is -1 for a
		// table that has never been vacuumed or analysed ("pg_class",
		// system catalogs).
		var estimate int64
		err := pool.QueryRow(ctx, `SELECT reltuples::bigint FROM pg_class WHERE oid = $1`, rel.oid).Scan(&estimate)
		if err != nil {
			return engine.Count{}, s.wrap(ctx, err)
		}
		if estimate >= 0 {
			return engine.Count{Rows: estimate, Estimated: true}, nil
		}
	}

	var args []any
	cond, err := where(rel, req.Filter, &args)
	if err != nil {
		return engine.Count{}, err
	}
	var n int64
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+qualified(rel.Ref)+cond, args...).Scan(&n); err != nil {
		return engine.Count{}, s.wrap(ctx, err)
	}
	return engine.Count{Rows: n}, nil
}
