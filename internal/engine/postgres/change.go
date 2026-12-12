package postgres

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/jackc/pgx/v5"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Changes of rows: plan, show, run (engine.Change; docs/DRIVER-MODEL.md).
//
// A plan is made in a structure read's transaction (inRead): the relation is
// described, its editability decided (editIn), the request held to both
// (engine.CheckChange), the statements written, and for a superuser the
// caution of a change computed (reachIn, write) and held to the request's
// token. Nothing is written then.
//
// A run is one transaction on the session's pool (writeBegin): the relation is
// locked ROW EXCLUSIVE, the lock the change itself takes ("Explicit Locking",
// Table-Level Locks: "acquired by any command that modifies data in a table"),
// within the lock limit; then the relation is described again, the caution
// computed again for a superuser and refused unless it is the plan's, and the
// statements written again from the same request; where they are not exactly
// the plan's (a column, the key or a type changed in between) nothing runs
// (CodeRowChanged). The lock holds off what takes a stronger one until the
// change ends: ALTER TABLE, CREATE TRIGGER, a change of the owner ("Explicit
// Locking": CREATE TRIGGER takes SHARE ROW EXCLUSIVE, ALTER TABLE ... OWNER
// ACCESS EXCLUSIVE, each in conflict with ROW EXCLUSIVE). Then the plan's
// statements run, exactly, with their parameters, under the request's time
// limit (statement_timeout) and the lock limit (lock_timeout), and the
// transaction commits.
//
// Every value travels as a parameter of the extended protocol, in text format,
// and the server reads it with the input function of the type it infers for
// the placeholder: the target column's type in an INSERT's VALUES and an
// UPDATE's SET ("INSERT": "the corresponding column's data type"; "Type
// Conversion", "Value Storage": the value is converted to the column's type),
// the column's type in a key's comparison (compared), text where the driver
// writes ::pg_catalog.text. So a value is never part of the statement's text
// ("Extended Query": "Bind ... parameter values"), and a NULL is a NULL
// parameter. Bytes are written to the bytea input as \x and hexadecimal
// digits ("Binary Data Types", "bytea Hex Format": "The hex format is ...
// \x"), whatever bytea_output says.
//
// The session's pool has the search path fixed to pg_catalog and pg_temp
// (ownSearchPath). A trigger, a default or a check whose function names an
// object without its schema, and relies on the search path the person's
// sessions have, fails in a change made here with the server's own error, and
// nothing is changed (known and left; a function can fix its own search path
// with SET search_path, "CREATE FUNCTION").

// Texts of a relation's editability and of a plan's notes, which the driver
// ships (texts.go).
const (
	editSystem       engine.Text = "postgresql.edit.system"
	editTemporary    engine.Text = "postgresql.edit.temporary"
	editView         engine.Text = "postgresql.edit.view"
	editMaterialized engine.Text = "postgresql.edit.materialized_view"
	editForeign      engine.Text = "postgresql.edit.foreign"
	editRules        engine.Text = "postgresql.edit.rules"
	editInherited    engine.Text = "postgresql.edit.inherited"
	editNoKey        engine.Text = "postgresql.edit.no_key"
	editKeyType      engine.Text = "postgresql.edit.key_type"

	noteTriggers  engine.Text = "postgresql.change.triggers"
	noteCascade   engine.Text = "postgresql.change.cascade"
	notePartially engine.Text = "postgresql.change.compared_in_part"
)

// editQuery reads what decides whether the rows of the relation $1 can be
// changed one by one: whether it is in a schema of the server's own catalog
// ("The System Catalog Schema", "The Information Schema"), its kind and
// persistence (relkind, relpersistence t for a temporary table, "pg_class"),
// whether it has rules (relhasrules), whether it is a table with children
// that is not partitioned (pg_inherits: a parent of plain inheritance, whose
// read shows its children's rows, "Inheritance"), and the two notes: whether
// it or any partition under it has a trigger of its own (pg_trigger,
// tgisinternal false: not one the server made for a foreign key), and whether
// a foreign key of a table points at it with an action that changes rows
// (confdeltype or confupdtype c, n or d: CASCADE, SET NULL, SET DEFAULT,
// "pg_constraint"). The partitions are found through pg_inherits, never
// pg_partition_tree, which locks them.
const editQuery = `
WITH RECURSIVE tree(oid) AS (
  SELECT $1::oid
  UNION
  SELECT h.inhrelid FROM pg_inherits h JOIN tree ON h.inhparent = tree.oid
   WHERE (SELECT relkind FROM pg_class WHERE oid = $1) = 'p'
)
SELECT n.nspname IN ('pg_catalog', 'information_schema'), c.relkind::text, c.relpersistence::text, c.relhasrules,
       c.relkind = 'r' AND EXISTS (SELECT FROM pg_inherits h WHERE h.inhparent = c.oid),
       EXISTS (SELECT FROM pg_trigger g JOIN tree ON tree.oid = g.tgrelid WHERE NOT g.tgisinternal),
       EXISTS (SELECT FROM pg_constraint f JOIN tree ON tree.oid = f.confrelid
               WHERE f.contype = 'f' AND (f.confdeltype IN ('c', 'n', 'd') OR f.confupdtype IN ('c', 'n', 'd')))
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.oid = $1`

// editIn decides, in a structure read's transaction, whether the rows of a
// described relation can be changed (Relation.Edit) and what a change may give
// each column (Column.Settable).
//
// Not changed here: a view (its rows are its tables'), a materialized view (it
// is refreshed, "REFRESH MATERIALIZED VIEW"), a foreign table (its rows are
// another server's), a table of the server's catalog, a temporary table (it
// belongs to the session that made it, and the pool's sessions are not that
// one: "CREATE TABLE", TEMPORARY), a table with rules (a rule may rewrite a
// change into other statements, "The Rule System", so what runs is not what
// was shown), a parent of plain inheritance (its read shows its children's
// rows too, and its key names no row among them), a table without a key
// (Relation.Key) and a table whose key has a column the driver does not
// compare (bytes, which a read gives only the length of; a type a database
// user made, compared). A partitioned table is changed as one table: its key
// holds across its partitions ("Table Partitioning", Limitations: "a unique
// or primary key constraint on a partitioned table must include all the
// partition key columns"), and a change that moves a row to another partition
// moves it ("UPDATE": "If the update causes a row to move to a different
// partition..."). A partition and a child of plain inheritance are changed as
// tables of their own, by their own key.
//
// A generated column takes no value ("Generated Columns": "A generated column
// cannot be written to directly"); a column GENERATED ALWAYS AS IDENTITY takes
// no value either: an insert gives it one only with OVERRIDING SYSTEM VALUE,
// which the tool does not write, and an update only DEFAULT ("CREATE TABLE",
// GENERATED ALWAYS: "a user-specified value is only accepted if the INSERT
// statement specifies OVERRIDING SYSTEM VALUE"; "ALTER TABLE"). Every other
// column takes NULL or a text, read by its type's input function.
func (s *session) editIn(ctx context.Context, tx pgx.Tx, rel *relation) error {
	var (
		system, rules, inherited, triggers, cascade bool
		relkind, persistence                        string
	)
	if err := tx.QueryRow(ctx, editQuery, rel.oid).Scan(&system, &relkind, &persistence, &rules, &inherited,
		&triggers, &cascade); err != nil {
		return err
	}
	var reason engine.Text
	switch {
	case system:
		reason = editSystem
	case persistence == "t":
		reason = editTemporary
	case relkind == "v":
		reason = editView
	case relkind == "m":
		reason = editMaterialized
	case relkind == "f":
		reason = editForeign
	case relkind != "r" && relkind != "p":
		reason = editView
	case rules:
		reason = editRules
	case inherited:
		reason = editInherited
	case len(rel.Key) == 0:
		reason = editNoKey
	}
	if reason == "" {
		for _, k := range rel.Key {
			i := slices.IndexFunc(rel.Columns, func(c engine.Column) bool { return c.Name == k })
			if _, err := compared(*rel, k, "=", "$1"); err != nil || i < 0 || rel.Columns[i].Class == engine.ClassBinary {
				reason = editKeyType
				break
			}
		}
	}
	rel.Edit = engine.Editing{}
	if reason != "" {
		rel.Edit.Reason = reason
	} else {
		rel.Edit.Insert, rel.Edit.Update, rel.Edit.Delete = true, true, true
		if triggers {
			rel.Edit.Notes = append(rel.Edit.Notes, noteTriggers)
		}
		if cascade {
			rel.Edit.Notes = append(rel.Edit.Notes, noteCascade)
		}
	}
	for i := range rel.Columns {
		c := &rel.Columns[i]
		switch {
		case c.Generated:
			c.Settable = engine.Settable{}
		case c.Identity == engine.IdentityAlways:
			c.Settable = engine.Settable{Text: true}
		default:
			c.Settable = engine.Settable{Insert: true, Update: true, Text: true}
		}
	}
	return nil
}

// params gathers the parameters of one statement as it is written.
type params struct {
	args  []any
	shown []engine.Param
}

// add adds a parameter and returns its placeholder. text is what the plan
// shows, arg what is sent: nil for NULL.
func (p *params) add(column string, role engine.ParamRole, arg any, text string) string {
	p.args = append(p.args, arg)
	p.shown = append(p.shown, engine.Param{Column: column, Role: role, Null: arg == nil, Text: text})
	return "$" + strconv.Itoa(len(p.args))
}

// input adds what a change gives a column: NULL, or its text (for bytes, the
// \x form of the bytea input). DEFAULT is written in the statement, and is
// no parameter.
func (p *params) input(c engine.Column, in engine.Input) string {
	switch {
	case in.Default:
		return "DEFAULT"
	case in.Null:
		return p.add(c.Name, engine.RoleValue, nil, "")
	case c.Class == engine.ClassBinary:
		return p.add(c.Name, engine.RoleValue, `\x`+in.Text, in.Text)
	}
	return p.add(c.Name, engine.RoleValue, in.Text, in.Text)
}

// rowCondition writes the condition that names one row as the page read it:
// every column of the key compared with the value read, as a filter compares
// it (compared), which an index of the key answers; and every other value the
// request gives compared with the row as it is: NULL by being NULL (nullOf),
// a whole value by its text as the server writes it (textOf), byte by byte
// (the collation "C", "Collation Support": "the C ... collation ... sort by
// byte values"; it also keeps a nondeterministic collation of the column out
// of the comparison), a value read cut by its beginning and its length in
// bytes, a value of bytes, or a text the read gave only as bytes, by its
// length. partly reports that a value was compared in part.
func rowCondition(rel relation, row engine.RowRef, p *params) (cond string, partly bool, err error) {
	var parts []string
	key := make(map[string]bool, len(rel.Key))
	for _, k := range rel.Key {
		key[k] = true
		v := row.Values[k]
		part, err := compared(rel, k, "=", p.add(k, engine.RoleKey, v.Text, v.Text))
		if err != nil {
			return "", false, err
		}
		parts = append(parts, part)
	}
	for _, c := range rel.Columns {
		v, ok := row.Values[c.Name]
		if !ok || key[c.Name] {
			continue
		}
		text, length := textOf(rel, c.Name), textOf(rel, c.Name)
		if c.Class == engine.ClassBinary {
			length = quote(c.Name)
		}
		size := strconv.FormatInt(v.Size, 10)
		switch {
		case v.Null:
			parts = append(parts, nullOf(c.Name))
		case v.Binary:
			parts = append(parts, "octet_length("+length+") OPERATOR(pg_catalog.=) "+
				p.add(c.Name, engine.RoleReadLength, size, size)+"::pg_catalog.int8")
			partly = true
		case v.Truncated:
			parts = append(parts, "starts_with("+text+` COLLATE pg_catalog."C", `+
				p.add(c.Name, engine.RoleReadStart, v.Text, v.Text)+"::pg_catalog.text)",
				"octet_length("+text+") OPERATOR(pg_catalog.=) "+
					p.add(c.Name, engine.RoleReadLength, size, size)+"::pg_catalog.int8")
			partly = true
		default:
			parts = append(parts, text+` COLLATE pg_catalog."C" OPERATOR(pg_catalog.=) `+
				p.add(c.Name, engine.RoleRead, v.Text, v.Text)+"::pg_catalog.text")
		}
	}
	return strings.Join(parts, " AND "), partly, nil
}

// written is a plan's statements as the driver writes them, with what is sent.
type written struct {
	statements []engine.PlannedStatement
	args       [][]any
	partly     bool
}

// write writes the statements of a change of a described relation, which the
// request has been held to (engine.CheckChange). An insert and a change answer
// the row as the statement left it (RETURNING, "Returning Data from Modified
// Rows"), asked for as a read asks (selectList); a delete names every row in
// one statement.
func write(rel relation, req engine.ChangeRequest, maxCell int) (written, error) {
	byName := make(map[string]engine.Column, len(rel.Columns))
	for _, c := range rel.Columns {
		byName[c.Name] = c
	}
	given := make(map[string]engine.Input, len(req.Set))
	for _, in := range req.Set {
		given[in.Column] = in
	}
	returning := " RETURNING " + strings.Join(selectList(rel, rel.Columns, maxCell), ", ")
	var (
		p    params
		text string
		out  written
	)
	switch req.Kind {
	case engine.ChangeInsert:
		var names, values []string
		for _, c := range rel.Columns {
			if in, ok := given[c.Name]; ok {
				names = append(names, quote(c.Name))
				values = append(values, p.input(c, in))
			}
		}
		if len(names) == 0 {
			text = "INSERT INTO " + qualified(rel.Ref) + " DEFAULT VALUES" + returning
		} else {
			text = "INSERT INTO " + qualified(rel.Ref) + " (" + strings.Join(names, ", ") + ") VALUES (" +
				strings.Join(values, ", ") + ")" + returning
		}
	case engine.ChangeUpdate:
		var sets []string
		for _, c := range rel.Columns {
			if in, ok := given[c.Name]; ok {
				sets = append(sets, quote(c.Name)+" = "+p.input(c, in))
			}
		}
		cond, partly, err := rowCondition(rel, req.Rows[0], &p)
		if err != nil {
			return out, err
		}
		out.partly = partly
		text = "UPDATE " + qualified(rel.Ref) + " SET " + strings.Join(sets, ", ") + " WHERE " + cond + returning
	case engine.ChangeDelete:
		var conds []string
		for _, r := range req.Rows {
			cond, partly, err := rowCondition(rel, r, &p)
			if err != nil {
				return out, err
			}
			out.partly = out.partly || partly
			conds = append(conds, "("+cond+")")
		}
		text = "DELETE FROM " + qualified(rel.Ref) + " WHERE " + strings.Join(conds, " OR ")
	}
	effect := engine.EffectWrite
	if req.Kind == engine.ChangeDelete {
		effect = engine.EffectDestructive
	}
	out.statements = []engine.PlannedStatement{{Text: text, Params: p.shown, Effect: effect}}
	out.args = [][]any{p.args}
	return out, nil
}

// errWriteCaution refuses a change that a caution holds.
func errWriteCaution(c *engine.Caution) error {
	return &engine.Error{Code: engine.CodeCaution, Position: -1, Caution: c,
		Message: "this change may run code of another account with a superuser's rights; it is planned and run only once the caution is acknowledged"}
}

// errRowChanged answers a change or a delete that did not act on exactly the
// rows it names, and a run whose statements would no longer be the plan's.
func errRowChanged(message string) error {
	return &engine.Error{Code: engine.CodeRowChanged, Position: -1, Message: message}
}

var (
	errNotThatRow = errRowChanged("the row is no longer what the page showed: it was changed or deleted " +
		"elsewhere, or a trigger kept the change from it; nothing was changed")
	errReplanned = errRowChanged("the table was changed since the plan was made, and the plan's statements " +
		"are no longer what the tool would write; nothing was changed")
	errNoInsert = &engine.Error{Code: engine.CodeEngine, Position: -1,
		Message: "the server inserted no row: a trigger of the table kept it out; nothing was changed"}
	errSpent = &engine.Error{Code: engine.CodeNotFound, Position: -1, Message: "the plan has run already"}
)

// planIn makes a plan in tx: the description, the editability, the request
// held to them, the statements, and for a superuser the caution of a change,
// held to the request's token.
func (s *session) planIn(ctx context.Context, tx pgx.Tx, req engine.ChangeRequest) (relation, written, *engine.Caution, error) {
	rel, err := s.describeIn(ctx, tx, req.Relation)
	if err != nil {
		return rel, written{}, nil, err
	}
	if err := s.editIn(ctx, tx, &rel); err != nil {
		return rel, written{}, nil, err
	}
	if err := engine.CheckChange(rel.Relation, req); err != nil {
		return rel, written{}, nil, err
	}
	w, err := write(rel, req, maxCellOf(req.Limits))
	if err != nil {
		return rel, written{}, nil, err
	}
	super, err := s.superIn(ctx, tx)
	if err != nil || !super {
		return rel, w, nil, err
	}
	c, err := s.reachIn(ctx, tx, rel, true)
	if err != nil {
		return rel, w, nil, err
	}
	if c != nil && c.Token != req.Acknowledged {
		return rel, w, c, errWriteCaution(c)
	}
	return rel, w, c, nil
}

// maxCellOf is the bound of a cell of the row a change answers, as Read's.
func maxCellOf(limits engine.Limits) int {
	if limits.MaxCellBytes <= 0 {
		return 1 << 20
	}
	return limits.MaxCellBytes
}

func (s *session) Plan(ctx context.Context, req engine.ChangeRequest) (engine.Change, error) {
	// The sign-in's list of databases (listed.go).
	if err := s.settings.listed.CheckRef(req.Relation); err != nil {
		return nil, err
	}
	ctx, done := s.bind(ctx)
	defer done()
	if len(req.Relation.Path) != 2 {
		return nil, notFound("%s is not inside a schema", req.Relation.Name)
	}
	var (
		rel  relation
		w    written
		caut *engine.Caution
	)
	err := s.inRead(ctx, req.Relation.Path[0], func(tx pgx.Tx) error {
		var err error
		rel, w, caut, err = s.planIn(ctx, tx, req)
		return err
	})
	if err != nil {
		return nil, err
	}
	rows := len(req.Rows)
	if req.Kind == engine.ChangeInsert {
		rows = 1
	}
	plan := engine.Plan{Relation: rel.Ref, Kind: req.Kind, Rows: rows, Statements: w.statements,
		AllOrNothing: true, Caution: caut}
	for _, n := range rel.Edit.Notes {
		if n == noteCascade && req.Kind == engine.ChangeInsert {
			continue
		}
		plan.Notes = append(plan.Notes, n)
	}
	if w.partly {
		plan.Notes = append(plan.Notes, notePartially)
	}
	req.Rows = slices.Clone(req.Rows)
	req.Set = slices.Clone(req.Set)
	return &change{s: s, req: req, plan: plan, args: w.args}, nil
}

// change is a planned change of the PostgreSQL driver.
type change struct {
	s    *session
	req  engine.ChangeRequest
	plan engine.Plan
	args [][]any
	ran  atomic.Bool
}

func (c *change) Plan() engine.Plan { return c.plan }

// writeBegin begins a change's transaction with the lock limit of a
// structure read and its statement limit for the description and the caution
// (readGuard, without READ ONLY). The statements of the plan run under the
// request's own limit (Run).
var writeBegin = "BEGIN; SET LOCAL lock_timeout = " +
	strconv.FormatInt(engine.StructureLockWait.Milliseconds(), 10) +
	"; SET LOCAL statement_timeout = " + strconv.FormatInt(engine.StructureTimeout.Milliseconds(), 10)

func (c *change) Run(ctx context.Context) (engine.ChangeResult, error) {
	var none engine.ChangeResult
	if !c.ran.CompareAndSwap(false, true) {
		return none, errSpent
	}
	s := c.s
	ctx, done := s.bind(ctx)
	defer done()
	ctx, stop := withLimit(ctx, c.req.Limits)
	defer stop()
	pool, err := s.conns(ctx, c.req.Relation.Path[0])
	if err != nil {
		return none, err
	}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{BeginQuery: writeBegin})
	if err != nil {
		return none, s.readWrap(ctx, err)
	}
	committed := false
	defer func() {
		if !committed {
			rollback(ctx, tx)
		}
	}()
	result, err := c.runIn(ctx, tx)
	if err != nil {
		return none, s.readWrap(ctx, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return none, s.readWrap(ctx, err)
	}
	committed = true
	return result, nil
}

// runIn runs the plan in tx (Run).
func (c *change) runIn(ctx context.Context, tx pgx.Tx) (engine.ChangeResult, error) {
	var none engine.ChangeResult
	s := c.s
	if _, err := tx.Exec(ctx, "LOCK TABLE "+qualified(c.req.Relation)+" IN ROW EXCLUSIVE MODE"); err != nil {
		return none, err
	}
	rel, w, _, err := s.planIn(ctx, tx, c.req)
	if err != nil {
		return none, err
	}
	if !samePlan(w.statements, c.plan.Statements) {
		return none, errReplanned
	}
	limit := c.req.Limits.Timeout
	if limit <= 0 {
		limit = engine.StructureTimeout
	}
	if _, err := tx.Exec(ctx, "SET LOCAL statement_timeout = "+strconv.FormatInt(limit.Milliseconds(), 10)); err != nil {
		return none, err
	}
	st, args := c.plan.Statements[0], c.args[0]
	if c.req.Kind == engine.ChangeDelete {
		tag, err := tx.Exec(ctx, st.Text, args...)
		if err != nil {
			return none, err
		}
		if tag.RowsAffected() != int64(len(c.req.Rows)) {
			return none, errNotThatRow
		}
		return engine.ChangeResult{Deleted: tag.RowsAffected()}, nil
	}
	rows, err := tx.Query(ctx, st.Text, args...)
	if err != nil {
		return none, err
	}
	defer rows.Close()
	maxCell := maxCellOf(c.req.Limits)
	var got [][]engine.Value
	for rows.Next() {
		v, err := scanValues(rows.Scan, rel.Columns, maxCell)
		if err != nil {
			return none, err
		}
		got = append(got, v)
	}
	if err := rows.Err(); err != nil {
		return none, err
	}
	rows.Close()
	switch {
	case len(got) == 1:
	case c.req.Kind == engine.ChangeInsert:
		return none, errNoInsert
	default:
		return none, errNotThatRow
	}
	return engine.ChangeResult{Columns: rel.Columns, Row: got[0]}, nil
}

// samePlan reports whether statements written again are the plan's: the same
// texts and the same parameters.
func samePlan(a, b []engine.PlannedStatement) bool {
	return slices.EqualFunc(a, b, func(x, y engine.PlannedStatement) bool {
		return x.Text == y.Text && x.Effect == y.Effect && slices.Equal(x.Params, y.Params)
	})
}
