package postgres

import (
	"context"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Every structure read and every description runs in a transaction of its own
// on a connection of the session's pool, whose search path is pinned to
// pg_catalog, pg_temp (fill): a catalogue function named without its schema is
// the server's own, never one a database user placed earlier on a search path
// (the canary of the structure design ran a shadowing pg_get_expr under a
// person's path, and none under the pinned one).
//
// The transaction is read only and sets the time limits for itself (SET LOCAL
// ends with the transaction, "SET"): lock_timeout, "Abort any statement that
// waits longer than the specified amount of time while attempting to acquire a
// lock on a table, index, row, or other database object", and
// statement_timeout ("Client Connection Defaults"). pg_get_expr,
// pg_get_constraintdef, pg_get_indexdef and the size functions take a lock on
// the relation and wait behind a session that holds ACCESS EXCLUSIVE (an ALTER
// TABLE, a VACUUM FULL, a LOCK TABLE) (run on the lab's 17.12 by the structure
// design, §3); without the limit a description waited until its context ended.
// The three statements go in one message, so they cost one round trip (the
// library sends a statement without arguments in the simple protocol, which
// runs every statement of the message, "Simple Query").
//
// The reads use pg_catalog only, never information_schema, which leaves out
// what the user holds no right on; they find an object by joining pg_class and
// pg_namespace on its names, never by casting a name to regclass, which needs
// the right to use the schema; and they never call
// pg_get_partition_constraintdef, which ran the owner's code in the canary.
var readBegin = "BEGIN READ ONLY; SET LOCAL lock_timeout = " +
	strconv.FormatInt(engine.StructureLockWait.Milliseconds(), 10) +
	"; SET LOCAL statement_timeout = " + strconv.FormatInt(engine.StructureTimeout.Milliseconds(), 10)

// inRead runs fn in a structure read's transaction on the pool of database.
func (s *session) inRead(ctx context.Context, database string, fn func(pgx.Tx) error) error {
	pool, err := s.conns(ctx, database)
	if err != nil {
		return err
	}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{BeginQuery: readBegin})
	if err != nil {
		return s.readWrap(ctx, err)
	}
	defer func() {
		// The transaction only read; it is rolled back, under a time of its
		// own: the request's context may have ended.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_ = tx.Rollback(rctx)
		cancel()
	}()
	return s.readWrap(ctx, fn(tx))
}

// readWrap is wrap for a structure read: the server's lock_not_available
// (55P03, "PostgreSQL Error Codes"), which a lock_timeout raises, is
// engine.CodeLocked; its query_canceled (57014) while the request's context is
// still alive is the read's own statement_timeout, engine.CodeTimeLimit.
func (s *session) readWrap(ctx context.Context, err error) error {
	err = s.wrap(ctx, err)
	var e *engine.Error
	if !errors.As(err, &e) {
		return err
	}
	switch {
	case e.State == "55P03":
		out := *e
		out.Code = engine.CodeLocked
		return &out
	case e.State == "57014" && ctx.Err() == nil:
		out := *e
		out.Code = engine.CodeTimeLimit
		return &out
	}
	return err
}

// The bounds of the structure reads, asked of the server as the others are
// (bounds.go): a text one character over engine.MaxCellText, a page one row
// over sectionPage, a list of names one name over engine.MaxCellNames.
var (
	cellCut  = strconv.Itoa(engine.MaxCellText + 1)
	namesCut = strconv.Itoa(engine.MaxCellNames + 1)
)

// sectionPage is the most rows a page of a section holds. It is a variable so
// that a lab test can lower it (the conformance suite's paging check).
var sectionPage = engine.SectionPageRows

// sectionKey writes a row's key: the bytes of each part of the row's place in
// the order (nameKey), in hexadecimal, joined by dots. Hexadecimal keeps the
// order of the bytes, and a dot comes before every hexadecimal digit, so a
// shorter part comes first where one begins the other, as in the server's
// order of bytea.
func sectionKey(parts ...[]byte) string {
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = hex.EncodeToString(p)
	}
	return strings.Join(out, ".")
}

// afterParts reads an after that sectionKey wrote with n parts; "" is the
// start, n empty parts.
func afterParts(after string, n int) ([][]byte, error) {
	out := make([][]byte, n)
	if after == "" {
		for i := range out {
			out[i] = []byte{}
		}
		return out, nil
	}
	parts := strings.Split(after, ".")
	if len(parts) != n || len(after) > engine.MaxRowKey {
		return nil, badKey()
	}
	for i, p := range parts {
		b, err := hex.DecodeString(p)
		if err != nil {
			return nil, badKey()
		}
		out[i] = b
	}
	return out, nil
}

func badKey() error {
	return &engine.Error{Code: engine.CodeNotFound, Message: "the page's key is not one this driver wrote", Position: -1}
}

func notOffered(section engine.Feature) error {
	return &engine.Error{Code: engine.CodeNotSupported, Message: bound("this object has no section " + string(section)), Position: -1}
}

// object is an object the structure reads found by its name.
type object struct {
	oid     uint32
	kind    engine.Kind
	relkind string // pg_class.relkind, or "" for a function or procedure
	// owner is the role that owns the object (pg_get_userbyid), kept for
	// the caution of a later step.
	owner string
}

// procName is the name a function or procedure is listed and found by: its
// name, and the types of its arguments in parentheses, each as format_type
// writes it under the pinned search path (a type of pg_catalog without its
// schema, every other with it), separated by ", ". The server keeps one
// function per name, argument types and schema (the unique index of pg_proc on
// proname, proargtypes, pronamespace, "pg_proc"), and format_type writes two
// types apart where they are apart (a type that is not on the search path is
// written with its schema), so the name is unique in its schema and stays the
// same as long as the function does.
//
// A function has at most 100 arguments (FUNC_MAX_ARGS, "Appendix K.
// PostgreSQL Limits"), and a name is at most 63 bytes (NAMEDATALEN, the same
// appendix). format_type writes a type outside the search path as
// schema.type, each part quoted where it needs it, a quote inside doubled
// (quote_ident, "String Functions and Operators"), and an array type as its
// element's name and []. So one argument's type is at most 2 × (2 + 2 × 63) +
// 1 + 2 = 259 bytes, and the name at most 63 + 1 + 100 × 259 + 99 × 2 + 1 =
// 26,163 bytes (TestTheLongestRoutineNames, run on the lab: a function of 100
// arguments, each an array of a type named by 63 quotes in a schema named
// so, is listed and found by a name of that length). A page of routines is
// bounded by the bytes of its names as well (procPage).
const procName = `(p.proname::text || '(' || coalesce((SELECT string_agg(format_type(a.t, NULL), ', ' ORDER BY a.o)
	FROM unnest(p.proargtypes::oid[]) WITH ORDINALITY a(t, o)), '') || ')')`

// prokinds are the values of pg_proc.prokind a kind lists: f a function, w a
// window function, p a procedure ("pg_proc"). Aggregates (a) are not listed.
func prokinds(kind engine.Kind) []string {
	switch kind {
	case engine.KindFunction:
		return []string{"f", "w"}
	case engine.KindProcedure:
		return []string{"p"}
	}
	return nil
}

// find finds an object by its name: a function or procedure by procName, any
// other kind among the relations of the schema (a partition too). The
// relation's own kind is the one answered, whatever kind the reference names.
func (s *session) find(ctx context.Context, tx pgx.Tx, ref engine.Ref) (object, error) {
	var o object
	if len(ref.Path) != 2 {
		return o, notFound("%s is not inside a schema", ref.Name)
	}
	if kinds := prokinds(ref.Kind); kinds != nil {
		var prokind string
		err := tx.QueryRow(ctx, `
			SELECT p.oid, p.prokind::text, pg_get_userbyid(p.proowner)::text
			FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
			WHERE n.nspname = $1 AND p.prokind::text = ANY ($2::text[])
			  AND starts_with($3, p.proname::text || '(') AND `+procName+` = $3`,
			ref.Path[1], kinds, ref.Name).Scan(&o.oid, &prokind, &o.owner)
		if err == pgx.ErrNoRows {
			return o, notFound("there is no "+string(ref.Kind)+" %s", ref.Name)
		}
		if prokind == "p" {
			o.kind = engine.KindProcedure
		} else {
			o.kind = engine.KindFunction
		}
		return o, err
	}
	err := tx.QueryRow(ctx, `
		SELECT c.oid, c.relkind::text, pg_get_userbyid(c.relowner)::text
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind IN ('r', 'p', 'f', 'v', 'm', 'S')`,
		ref.Path[1], ref.Name).Scan(&o.oid, &o.relkind, &o.owner)
	if err == pgx.ErrNoRows {
		return o, notFound("there is no table, view or sequence %s", ref.Name)
	}
	o.kind = kindOf(o.relkind)
	return o, err
}

// Kinds counts what List answers at the place, kind by kind, with the same
// conditions; at the innermost level every kind of the engine is answered,
// those without objects with 0.
func (s *session) Kinds(ctx context.Context, parent engine.Path) ([]engine.KindCount, error) {
	// The sign-in's list of databases (listed.go).
	if err := s.settings.listed.CheckPath(parent); err != nil {
		return nil, err
	}
	ctx, done := s.bind(ctx)
	defer done()
	if len(parent) > 2 {
		return nil, notFound("there is no container inside the schema %s", parent[1])
	}
	var out []engine.KindCount
	err := s.inRead(ctx, s.database(parent), func(tx pgx.Tx) error {
		var n int64
		switch len(parent) {
		case 0:
			err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_database d
				WHERE d.datallowconn AND NOT d.datistemplate AND has_database_privilege(d.oid, 'CONNECT')
				  AND `+listedOnly("d.datname", "$1"), s.settings.listed.Names()).Scan(&n)
			out = []engine.KindCount{{Kind: engine.KindDatabase, Count: n}}
			return err
		case 1:
			err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_namespace n
				WHERE n.nspname !~ '^pg_' AND n.nspname <> 'information_schema' AND has_schema_privilege(n.oid, 'USAGE')`).Scan(&n)
			out = []engine.KindCount{{Kind: engine.KindSchema, Count: n}}
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_namespace WHERE nspname = $1)`, parent[1]).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return notFound("there is no schema %s", parent[1])
		}
		counts := make(map[string]int64)
		rows, err := tx.Query(ctx, `
			SELECT k, count(*) FROM (
			  SELECT CASE WHEN c.relkind IN ('r', 'p', 'f') THEN 'r' ELSE c.relkind::text END AS k
			  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			  WHERE n.nspname = $1 AND c.relkind IN ('r', 'p', 'f', 'v', 'm', 'S') AND NOT c.relispartition
			  UNION ALL
			  SELECT CASE WHEN p.prokind = 'p' THEN 'P' ELSE 'F' END
			  FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
			  WHERE n.nspname = $1 AND p.prokind IN ('f', 'w', 'p')) x
			GROUP BY k`, parent[1])
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			if err := rows.Scan(&k, &n); err != nil {
				return err
			}
			counts[k] = n
		}
		if err := rows.Err(); err != nil {
			return err
		}
		out = []engine.KindCount{{Kind: engine.KindTable, Count: counts["r"]}, {Kind: engine.KindView, Count: counts["v"]},
			{Kind: KindMaterializedView, Count: counts["m"]}, {Kind: engine.KindSequence, Count: counts["S"]},
			{Kind: engine.KindFunction, Count: counts["F"]}, {Kind: engine.KindProcedure, Count: counts["P"]}}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// sectionsOf returns the sections the driver declares for a kind and the
// session offers, in the driver's order.
func (s *session) sectionsOf(kind engine.Kind) []engine.Feature {
	var out []engine.Feature
	for _, sec := range (Driver{}).Sections() {
		for _, k := range sec.Kinds {
			if k == kind && s.features.Has(sec.ID) {
				out = append(out, sec.ID)
			}
		}
	}
	return out
}

// Outline counts each section's rows in the catalogue with the conditions of
// Section, in one statement; none of the counts takes a lock on the relation.
// pg_constraint has no index on confrelid, so the count of the referencing
// keys reads the whole catalogue (11 ms for 15,000 constraints on the lab, the
// structure design's §9).
func (s *session) Outline(ctx context.Context, obj engine.Ref) (engine.Outline, error) {
	// The sign-in's list of databases (listed.go).
	if err := s.settings.listed.CheckRef(obj); err != nil {
		return engine.Outline{}, err
	}
	ctx, done := s.bind(ctx)
	defer done()
	out := engine.Outline{Parts: []engine.OutlinePart{}}
	if len(obj.Path) != 2 {
		return out, notFound("%s is not inside a schema", obj.Name)
	}
	err := s.inRead(ctx, obj.Path[0], func(tx pgx.Tx) error {
		o, err := s.find(ctx, tx, obj)
		if err != nil {
			return err
		}
		sections := s.sectionsOf(o.kind)
		if len(sections) == 0 {
			return nil
		}
		var indexes, foreign, referencing, checks int64
		err = tx.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM pg_index i WHERE i.indrelid = $1),
			(SELECT count(*) FROM pg_constraint k WHERE k.conrelid = $1 AND k.contype = 'f'),
			(SELECT count(*) FROM pg_constraint k WHERE k.confrelid = $1 AND k.contype = 'f' AND k.conparentid = 0),
			(SELECT count(*) FROM pg_constraint k WHERE k.conrelid = $1 AND k.contype = 'c')`,
			o.oid).Scan(&indexes, &foreign, &referencing, &checks)
		if err != nil {
			return err
		}
		counts := map[engine.Feature]int64{engine.StructureIndexes: indexes, engine.StructureForeignKeys: foreign,
			engine.StructureReferencing: referencing, engine.StructureChecks: checks}
		for _, id := range sections {
			n := counts[id]
			out.Parts = append(out.Parts, engine.OutlinePart{Section: id, Count: &n})
		}
		return nil
	})
	if err != nil {
		return engine.Outline{}, err
	}
	return out, nil
}

// Facts reads the object's facts in one statement, and its sizes in another,
// under a savepoint: the size functions wait for a lock another session holds
// on the relation, and need no right on it ("Database Object Management
// Functions"); a size that could not be read in time is NULL with a note, and
// the other facts stand. reltuples is -1 for a table never analysed or
// vacuumed ("pg_class": "If the table has never yet been vacuumed or analyzed,
// reltuples contains -1").
func (s *session) Facts(ctx context.Context, obj engine.Ref) ([]engine.Fact, error) {
	// The sign-in's list of databases (listed.go).
	if err := s.settings.listed.CheckRef(obj); err != nil {
		return nil, err
	}
	ctx, done := s.bind(ctx)
	defer done()
	if len(obj.Path) != 2 {
		return nil, notFound("%s is not inside a schema", obj.Name)
	}
	var out []engine.Fact
	err := s.inRead(ctx, obj.Path[0], func(tx pgx.Tx) error {
		o, err := s.find(ctx, tx, obj)
		if err != nil {
			return err
		}
		add := func(key string, kind engine.CellKind, value engine.Cell, heading bool) {
			f := engine.Fact{Key: key, Kind: kind, Value: value, Heading: heading}
			if strings.HasPrefix(key, ID+":") {
				f.Title = engine.Text(strings.Replace(key, ":", ".fact.", 1))
			}
			out = append(out, f)
		}
		owner := engine.TextCell(o.owner)
		if o.relkind == "" {
			var comment *string
			if err := tx.QueryRow(ctx, `SELECT left(obj_description($1, 'pg_proc'), `+cellCut+`)`, o.oid).Scan(&comment); err != nil {
				return err
			}
			if comment != nil {
				add("comment", engine.CellText, engine.TextCell(*comment), false)
			}
			add("owner", engine.CellText, owner, true)
			return nil
		}
		var (
			comment, tablespace, method *string
			tuples                      float64
			unlogged, security          bool
			partition                   bool
		)
		err = tx.QueryRow(ctx, `
			SELECT left(obj_description(c.oid, 'pg_class'), `+cellCut+`), c.reltuples::float8,
			       ts.spcname::text, am.amname::text, c.relpersistence = 'u', c.relrowsecurity, c.relispartition
			FROM pg_class c LEFT JOIN pg_tablespace ts ON ts.oid = c.reltablespace LEFT JOIN pg_am am ON am.oid = c.relam
			WHERE c.oid = $1`, o.oid).Scan(&comment, &tuples, &tablespace, &method, &unlogged, &security, &partition)
		if err != nil {
			return err
		}
		if comment != nil {
			add("comment", engine.CellText, engine.TextCell(*comment), false)
		}
		add("owner", engine.CellText, owner, true)
		stored := o.relkind == "r" || o.relkind == "m"
		if stored || o.relkind == "p" {
			if tuples < 0 {
				out = append(out, engine.Fact{Key: "rows_estimate", Kind: engine.CellNumber, Value: engine.NullCell(),
					Heading: true, Note: "postgresql.note.never_analysed"})
			} else {
				add("rows_estimate", engine.CellNumber, engine.NumberCell(int64(tuples)), true)
			}
		}
		if stored || o.relkind == "S" {
			sizes, note := s.sizes(ctx, tx, o)
			for i, key := range []string{"table_bytes", "index_bytes", "total_bytes"} {
				if o.relkind == "S" && i > 0 {
					break
				}
				f := engine.Fact{Key: key, Kind: engine.CellBytes, Heading: i != 1, Note: note, Value: engine.NullCell()}
				if note == "" {
					f.Value = engine.NumberCell(sizes[i])
				}
				out = append(out, f)
			}
		}
		if tablespace != nil {
			add(ID+":tablespace", engine.CellText, engine.TextCell(*tablespace), false)
		}
		if method != nil {
			add(ID+":access_method", engine.CellText, engine.TextCell(*method), false)
		}
		if o.relkind == "r" || o.relkind == "p" || o.relkind == "m" || o.relkind == "S" {
			add(ID+":unlogged", engine.CellFlag, engine.FlagCell(unlogged), false)
		}
		if o.relkind == "r" || o.relkind == "p" {
			add(ID+":row_security", engine.CellFlag, engine.FlagCell(security), false)
			add(ID+":partitioned", engine.CellFlag, engine.FlagCell(o.relkind == "p"), false)
			add(ID+":partition", engine.CellFlag, engine.FlagCell(partition), false)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// sizes reads a relation's table, index and total size under a savepoint, or
// the note that says why it could not: the lock was not had in time, the
// statement ran past its limit, the right was missing.
func (s *session) sizes(ctx context.Context, tx pgx.Tx, o object) ([3]int64, string) {
	var sizes [3]int64
	sp, err := tx.Begin(ctx)
	if err != nil {
		return sizes, engine.NoteTimeLimit
	}
	err = sp.QueryRow(ctx, `SELECT pg_table_size($1), pg_indexes_size($1), pg_total_relation_size($1)`, o.oid).
		Scan(&sizes[0], &sizes[1], &sizes[2])
	if err == nil {
		_ = sp.Commit(ctx)
		return sizes, ""
	}
	_ = sp.Rollback(ctx)
	switch engine.CodeOf(s.readWrap(ctx, err)) {
	case engine.CodeLocked:
		return sizes, engine.NoteLocked
	case engine.CodeDenied:
		return sizes, engine.NoteDenied
	}
	return sizes, engine.NoteTimeLimit
}

// action reads the letters of pg_constraint.confupdtype and confdeltype: a no
// action, r restrict, c cascade, n set null, d set default ("pg_constraint").
func action(letter string) engine.Cell {
	switch letter {
	case "a":
		return engine.WordCell("no_action")
	case "r":
		return engine.WordCell("restrict")
	case "c":
		return engine.WordCell("cascade")
	case "n":
		return engine.WordCell("set_null")
	case "d":
		return engine.WordCell("set_default")
	}
	return engine.NullCell()
}

// match reads pg_constraint.confmatchtype: f full, p partial, s simple.
func match(letter string) engine.Cell {
	switch letter {
	case "f":
		return engine.TextCell("FULL")
	case "p":
		return engine.TextCell("PARTIAL")
	case "s":
		return engine.TextCell("SIMPLE")
	}
	return engine.NullCell()
}

func codeCell(s *string) engine.Cell {
	if s == nil {
		return engine.NullCell()
	}
	return engine.TextCell(*s)
}

// A list of names is asked of the server one name over engine.MaxCellNames;
// an expression in it (a key part of an index) one character over
// engine.MaxCellText, so that one longer than the bound arrives longer and ends
// the list where engine.NamesCell cuts it (a name is never cut).
//
// columnList is a list of column names asked of the server one over the
// bound: the names of the attribute numbers in the array expression nums of
// the relation rel, in the array's order.
func columnList(nums, rel string) string {
	return `ARRAY(SELECT a.attname::text FROM unnest(` + nums + `) WITH ORDINALITY k(n, o)
		JOIN pg_attribute a ON a.attrelid = ` + rel + ` AND a.attnum = k.n ORDER BY k.o LIMIT ` + namesCut + `)`
}

// Section reads one page of a section, one statement per section, from
// pg_catalog, in the order of its key, after the given key, one row over the
// page (sectionPage).
func (s *session) Section(ctx context.Context, obj engine.Ref, section engine.Feature, after string) (engine.SectionPage, error) {
	// The sign-in's list of databases (listed.go).
	if err := s.settings.listed.CheckRef(obj); err != nil {
		return engine.SectionPage{}, err
	}
	ctx, done := s.bind(ctx)
	defer done()
	var page engine.SectionPage
	if !s.features.Has(section) {
		return page, notOffered(section)
	}
	parts := 1
	if section == engine.StructureReferencing {
		parts = 3
	}
	keys, err := afterParts(after, parts)
	if err != nil {
		return page, err
	}
	if len(obj.Path) != 2 {
		return page, notFound("%s is not inside a schema", obj.Name)
	}
	err = s.inRead(ctx, obj.Path[0], func(tx pgx.Tx) error {
		o, err := s.find(ctx, tx, obj)
		if err != nil {
			return err
		}
		found := false
		for _, id := range s.sectionsOf(o.kind) {
			found = found || id == section
		}
		if !found {
			return notOffered(section)
		}
		limit := strconv.Itoa(sectionPage + 1)
		var rows pgx.Rows
		switch section {
		case engine.StructureIndexes:
			// "pg_index", "pg_constraint": a constraint of kind p, u or x
			// that owns the index makes it a primary key, a unique key or
			// an exclusion constraint; key parts past indnkeyatts are the
			// included columns ("CREATE INDEX": INCLUDE); a key part of
			// number 0 is an expression, written by pg_get_indexdef for that
			// column ("System Information Functions").
			rows, err = tx.Query(ctx, `
				SELECT `+nameKey("ic.relname")+`, ic.relname::text,
				       CASE WHEN co.contype = 'p' THEN 'primary' WHEN co.contype = 'x' THEN 'exclusion'
				            WHEN i.indisunique THEN 'unique' ELSE 'index' END,
				       ARRAY(SELECT CASE WHEN k.attnum = 0 THEN left(pg_get_indexdef(i.indexrelid, k.ord::int, true), `+cellCut+`)
				                         ELSE a.attname::text END
				             FROM unnest(i.indkey::int2[]) WITH ORDINALITY k(attnum, ord)
				             LEFT JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum
				             WHERE k.ord <= i.indnkeyatts ORDER BY k.ord LIMIT `+namesCut+`),
				       ARRAY(SELECT a.attname::text FROM unnest(i.indkey::int2[]) WITH ORDINALITY k(attnum, ord)
				             JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum
				             WHERE k.ord > i.indnkeyatts ORDER BY k.ord LIMIT `+namesCut+`),
				       am.amname::text, left(pg_get_expr(i.indpred, i.indrelid), `+cellCut+`), i.indisvalid, i.indisclustered,
				       left(coalesce('CONSTRAINT ' || quote_ident(co.conname) || ' ' || pg_get_constraintdef(co.oid),
				                     pg_get_indexdef(i.indexrelid)), `+cellCut+`)
				FROM pg_index i JOIN pg_class ic ON ic.oid = i.indexrelid JOIN pg_am am ON am.oid = ic.relam
				LEFT JOIN pg_constraint co ON co.conindid = i.indexrelid AND co.conrelid = i.indrelid AND co.contype IN ('p', 'u', 'x')
				WHERE i.indrelid = $1 AND `+nameKey("ic.relname")+` > $2
				ORDER BY 1 LIMIT `+limit, o.oid, keys[0])
		case engine.StructureForeignKeys:
			rows, err = tx.Query(ctx, `
				SELECT `+nameKey("co.conname")+`, co.conname::text, `+columnList("co.conkey", "co.conrelid")+`,
				       tn.nspname::text, tc.relname::text, `+columnList("co.confkey", "co.confrelid")+`,
				       co.confupdtype::text, co.confdeltype::text, co.confmatchtype::text, co.condeferrable, co.condeferred,
				       co.convalidated, left(pg_get_constraintdef(co.oid), `+cellCut+`)
				FROM pg_constraint co JOIN pg_class tc ON tc.oid = co.confrelid JOIN pg_namespace tn ON tn.oid = tc.relnamespace
				WHERE co.conrelid = $1 AND co.contype = 'f' AND `+nameKey("co.conname")+` > $2
				ORDER BY 1 LIMIT `+limit, o.oid, keys[0])
		case engine.StructureReferencing:
			// conparentid is 0 for a key made on its own; the copies a
			// partitioned table's key makes on each partition, and on the
			// partitions of the table it points at, have it set
			// ("pg_constraint").
			rows, err = tx.Query(ctx, `
				SELECT `+nameKey("sn.nspname")+`, `+nameKey("sc.relname")+`, `+nameKey("co.conname")+`,
				       co.conname::text, sn.nspname::text, sc.relname::text,
				       `+columnList("co.conkey", "co.conrelid")+`, `+columnList("co.confkey", "co.confrelid")+`,
				       co.confupdtype::text, co.confdeltype::text
				FROM pg_constraint co JOIN pg_class sc ON sc.oid = co.conrelid JOIN pg_namespace sn ON sn.oid = sc.relnamespace
				WHERE co.confrelid = $1 AND co.contype = 'f' AND co.conparentid = 0
				  AND (`+nameKey("sn.nspname")+`, `+nameKey("sc.relname")+`, `+nameKey("co.conname")+`) > ($2, $3, $4)
				ORDER BY 1, 2, 3 LIMIT `+limit, o.oid, keys[0], keys[1], keys[2])
		case engine.StructureChecks:
			// "pg_constraint": conkey lists the columns a check reads, in no
			// order the catalogue states; connoinherit marks NO INHERIT.
			rows, err = tx.Query(ctx, `
				SELECT `+nameKey("co.conname")+`, co.conname::text, left(pg_get_expr(co.conbin, co.conrelid), `+cellCut+`),
				       ARRAY(SELECT a.attname::text FROM unnest(co.conkey) k(n)
				             JOIN pg_attribute a ON a.attrelid = co.conrelid AND a.attnum = k.n ORDER BY k.n LIMIT `+namesCut+`),
				       co.convalidated, co.connoinherit
				FROM pg_constraint co
				WHERE co.conrelid = $1 AND co.contype = 'c' AND `+nameKey("co.conname")+` > $2
				ORDER BY 1 LIMIT `+limit, o.oid, keys[0])
		default:
			return notOffered(section)
		}
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			row, err := s.sectionRow(section, obj.Path, rows)
			if err != nil {
				return err
			}
			if len(page.Rows) == sectionPage {
				page.More = true
				break
			}
			if !page.Add(row) {
				break
			}
		}
		rows.Close()
		return rows.Err()
	})
	if err != nil {
		return engine.SectionPage{}, err
	}
	return page, nil
}

// sectionRow scans one row of a section's statement.
func (s *session) sectionRow(section engine.Feature, path engine.Path, rows pgx.Rows) (engine.SectionRow, error) {
	r := engine.SectionRow{Cells: map[string]engine.Cell{}}
	switch section {
	case engine.StructureIndexes:
		var (
			key                   []byte
			name, kind, method    string
			columns, included     []string
			predicate, definition *string
			valid, clustered      bool
		)
		if err := rows.Scan(&key, &name, &kind, &columns, &included, &method, &predicate, &valid, &clustered, &definition); err != nil {
			return r, err
		}
		r.Key = sectionKey(key)
		if kind == "exclusion" {
			kind = wordExclusion
		}
		r.Cells["name"] = engine.TextCell(name)
		r.Cells["kind"] = engine.WordCell(kind)
		r.Cells["columns"] = engine.NamesCell(columns)
		r.Cells["included"] = engine.NamesCell(included)
		r.Cells["method"] = engine.TextCell(method)
		r.Cells["predicate"] = codeCell(predicate)
		r.Cells[colValid] = engine.FlagCell(valid)
		r.Cells[colClustered] = engine.FlagCell(clustered)
		r.Cells["definition"] = codeCell(definition)
	case engine.StructureForeignKeys:
		var (
			key                                    []byte
			name, schema, table, upd, del, matched string
			columns, targets                       []string
			deferrable, deferred, validated        bool
			definition                             *string
		)
		if err := rows.Scan(&key, &name, &columns, &schema, &table, &targets, &upd, &del, &matched,
			&deferrable, &deferred, &validated, &definition); err != nil {
			return r, err
		}
		r.Key = sectionKey(key)
		r.Cells["name"] = engine.TextCell(name)
		r.Cells["columns"] = engine.NamesCell(columns)
		r.Cells["target"] = engine.RefCell(engine.Ref{Path: engine.Path{path[0], schema}, Kind: engine.KindTable, Name: table})
		r.Cells["target_columns"] = engine.NamesCell(targets)
		r.Cells["on_update"] = action(upd)
		r.Cells["on_delete"] = action(del)
		r.Cells[colMatch] = match(matched)
		r.Cells[colDeferrable] = engine.FlagCell(deferrable)
		r.Cells[colDeferred] = engine.FlagCell(deferred)
		r.Cells[colValidated] = engine.FlagCell(validated)
		r.Cells["definition"] = codeCell(definition)
	case engine.StructureReferencing:
		var (
			kn, kr, kc               []byte
			name, schema, table, upd string
			del                      string
			columns, targets         []string
		)
		if err := rows.Scan(&kn, &kr, &kc, &name, &schema, &table, &columns, &targets, &upd, &del); err != nil {
			return r, err
		}
		r.Key = sectionKey(kn, kr, kc)
		r.Cells["name"] = engine.TextCell(name)
		r.Cells["source"] = engine.RefCell(engine.Ref{Path: engine.Path{path[0], schema}, Kind: engine.KindTable, Name: table})
		r.Cells["columns"] = engine.NamesCell(columns)
		r.Cells["target_columns"] = engine.NamesCell(targets)
		r.Cells["on_update"] = action(upd)
		r.Cells["on_delete"] = action(del)
	case engine.StructureChecks:
		var (
			key                  []byte
			name                 string
			expression           *string
			columns              []string
			validated, noInherit bool
		)
		if err := rows.Scan(&key, &name, &expression, &columns, &validated, &noInherit); err != nil {
			return r, err
		}
		r.Key = sectionKey(key)
		r.Cells["name"] = engine.TextCell(name)
		r.Cells["expression"] = codeCell(expression)
		r.Cells["columns"] = engine.NamesCell(columns)
		r.Cells[colValidated] = engine.FlagCell(validated)
		r.Cells[colNoInherit] = engine.FlagCell(noInherit)
	}
	return r, nil
}
