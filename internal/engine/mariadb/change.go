package mariadb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Changes of rows: plan, show, run (engine.Change; docs/DRIVER-MODEL.md). On
// MariaDB only: no MySQL server was run, and the statements use MariaDB's SET
// STATEMENT and INSERT ... RETURNING, which MySQL does not have.
//
// Every statement of a plan carries its own limits and mode ("SET
// STATEMENT"): lock_wait_timeout for a table's metadata lock and
// innodb_lock_wait_timeout for a row's lock, each lockWait (error 1205,
// engine.CodeLocked; "Server System Variables", "InnoDB System Variables");
// max_statement_time, the request's limit and a little more, as a read's
// (limited); and sql_mode STRICT_ALL_TABLES, ERROR_FOR_DIVISION_BY_ZERO and
// NO_ENGINE_SUBSTITUTION ("SQL_MODE": strict mode refuses an invalid or
// out-of-range value instead of storing an adjusted one with a warning, also
// for a table that cannot roll back, STRICT_ALL_TABLES; a trigger and a
// stored routine keep the mode they were made under, "CREATE TRIGGER").
// After every statement the server's warnings are read (SHOW WARNINGS): any
// warning or note rolls the change back and is answered with
// engine.CodeWarning, its words shown. So a value the server would round or
// cut (a number of more decimals than the column has, a text longer than
// it) is refused, not stored changed.
//
// Every value travels as a parameter of a prepared statement ("Prepared
// Statements"; the connection never interpolates, config), and the server
// converts the text to the column's type as it stores it ("Type Conversions":
// a string assigned to a numeric or temporal column is converted; under strict
// mode an invalid one is an error). Bytes travel as hexadecimal digits that
// UNHEX turns into bytes ("UNHEX"), the digits checked by the contract first
// (engine.DecodeHex).
//
// A run is one transaction on one connection (START TRANSACTION ... COMMIT,
// "START TRANSACTION"). The relation is described again in it and the
// statements written again from the same request; where they are not exactly
// the plan's, nothing runs (engine.CodeRowChanged).
//
// The caution of a change: none for a table. What a change runs of another
// account's runs with that account's rights: a trigger always runs with its
// definer's ("CREATE TRIGGER": "the DEFINER clause determines the security
// context to be used when checking access privileges at trigger activation
// time"), and so does an SQL SECURITY INVOKER routine it calls; a DEFAULT, a
// CHECK and a generated column cannot call a stored function ("CREATE TABLE":
// "Stored functions ... are not allowed" in each). TestAChangeRunsNoCodeAsTheWriter
// runs it so on the lab's 11.8.9. A view, whose INVOKER code would run as the
// writer, is not changed here.

// Texts of a relation's editability and of a plan's notes, which the driver
// ships (texts.go).
const (
	editSystem   engine.Text = "mariadb.edit.system"
	editView     engine.Text = "mariadb.edit.view"
	editSequence engine.Text = "mariadb.edit.sequence"
	editNoKey    engine.Text = "mariadb.edit.no_key"
	editKeyType  engine.Text = "mariadb.edit.key_type"

	noteTriggers   engine.Text = "mariadb.change.triggers"
	noteCascade    engine.Text = "mariadb.change.cascade"
	noteVersioned  engine.Text = "mariadb.change.versioned"
	noteNoRollback engine.Text = "mariadb.change.no_rollback"
	notePartially  engine.Text = "mariadb.change.compared_in_part"
)

// changeMode is the sql_mode of every statement of a change (see above).
const changeMode = "STRICT_ALL_TABLES,ERROR_FOR_DIVISION_BY_ZERO,NO_ENGINE_SUBSTITUTION"

// keyClasses are the classes of a column a key may have for the tool to name
// a row by it: the value read is its text, and the server reads that text
// back as the same value (a number, a decimal, a date or time in the
// connection's zone, a text in its collation). A FLOAT or DOUBLE is not
// among them: its text is a rounded decimal, and a FLOAT compared with it is
// not equal ("Problems with Floating-Point Values"); nor bytes, which a read
// gives only the length of, nor a type the grid shows only as the engine
// renders it (BIT, spatial, VECTOR), but YEAR, INET4 and INET6.
var keyClasses = map[engine.TypeClass]bool{
	engine.ClassInteger: true, engine.ClassDecimal: true, engine.ClassDate: true, engine.ClassTime: true,
	engine.ClassDateTime: true, engine.ClassDateTimeZone: true, engine.ClassText: true, engine.ClassEnum: true,
	engine.ClassSet: true, engine.ClassUUID: true,
}

// textTypes are the types of ClassOther whose text the server reads back
// (Settable.Text, keyClasses): YEAR, INET4 and INET6.
var textTypes = map[string]bool{"year": true, "inet4": true, "inet6": true}

// editIn decides whether the rows of a described relation can be changed
// (Relation.Edit) and what a change may give each column (Column.Settable).
// It also answers whether the table's storage engine can roll back
// (ENGINES.TRANSACTIONS, "Information Schema ENGINES Table").
//
// Not changed here: a view, a sequence ("CREATE SEQUENCE": its row is changed
// by its functions), a table of the server's own schemas (systemSchemas), a
// table without a key, a table whose key has a column outside keyClasses. A
// system-versioned table is changed, with a note: a change and a delete keep
// the old row in its history ("System-Versioned Tables"). Notes also say that
// the table has triggers (information_schema.TRIGGERS, which shows a trigger
// only to who holds the TRIGGER right on its table: "Information Schema
// TRIGGERS Table"), that a foreign key of another table changes rows of its
// own when a row here goes or its key changes (REFERENTIAL_CONSTRAINTS:
// DELETE_RULE, UPDATE_RULE CASCADE, SET NULL, SET DEFAULT), and that the
// storage engine cannot roll back.
//
// A generated column, and a period column of a system-versioned table (ROW
// START, ROW END, which generatedExtra counts as generated), take no value
// ("Generated Columns": "cannot be inserted into or updated"). A column of
// ClassOther takes only NULL and DEFAULT, but YEAR, INET4 and INET6.
func (s *session) editIn(ctx context.Context, p *pinned, rel *relation) (transactional bool, err error) {
	db, name := rel.Ref.Path[0], rel.Ref.Name
	var (
		tableType, transactions string
		triggers, cascade       bool
	)
	found, err := p.read(ctx, `SELECT t.TABLE_TYPE, COALESCE(e.TRANSACTIONS, ''),
			EXISTS (SELECT 1 FROM information_schema.TRIGGERS g
			        WHERE `+sameName("g.EVENT_OBJECT_SCHEMA")+` AND `+sameName("g.EVENT_OBJECT_TABLE")+`),
			EXISTS (SELECT 1 FROM information_schema.REFERENTIAL_CONSTRAINTS r
			        WHERE `+sameName("r.UNIQUE_CONSTRAINT_SCHEMA")+` AND `+sameName("r.REFERENCED_TABLE_NAME")+`
			          AND (r.DELETE_RULE IN ('CASCADE', 'SET NULL', 'SET DEFAULT') OR r.UPDATE_RULE IN ('CASCADE', 'SET NULL', 'SET DEFAULT')))
		FROM information_schema.TABLES t LEFT JOIN information_schema.ENGINES e ON e.ENGINE = t.ENGINE
		WHERE `+sameName("t.TABLE_SCHEMA")+` AND `+sameName("t.TABLE_NAME"),
		[]any{db, db, name, name, db, db, name, name, db, db, name, name}, &tableType, &transactions, &triggers, &cascade)
	if err != nil {
		return false, err
	}
	if !found {
		return false, notFound("there is no table or view %s", name)
	}
	var reason engine.Text
	switch {
	case slices.ContainsFunc(systemSchemas, func(v any) bool { return strings.EqualFold(v.(string), db) }):
		reason = editSystem
	case tableType == "SEQUENCE":
		reason = editSequence
	case rel.Ref.Kind != engine.KindTable:
		reason = editView
	case len(rel.Key) == 0:
		reason = editNoKey
	}
	byName := make(map[string]engine.Column, len(rel.Columns))
	for _, c := range rel.Columns {
		byName[c.Name] = c
	}
	if reason == "" {
		for _, k := range rel.Key {
			c := byName[k]
			if !keyClasses[c.Class] && !(c.Class == engine.ClassOther && textTypes[rel.dataTypes[k]]) {
				reason = editKeyType
				break
			}
		}
	}
	transactional = transactions == "YES"
	rel.Edit = engine.Editing{}
	if reason != "" {
		rel.Edit.Reason = reason
	} else {
		rel.Edit.Insert, rel.Edit.Update, rel.Edit.Delete = true, true, true
		if !transactional {
			rel.Edit.Notes = append(rel.Edit.Notes, noteNoRollback)
		}
		if tableType == "SYSTEM VERSIONED" {
			rel.Edit.Notes = append(rel.Edit.Notes, noteVersioned)
		}
		if triggers {
			rel.Edit.Notes = append(rel.Edit.Notes, noteTriggers)
		}
		if cascade {
			rel.Edit.Notes = append(rel.Edit.Notes, noteCascade)
		}
	}
	for i := range rel.Columns {
		c := &rel.Columns[i]
		text := c.Class != engine.ClassOther || textTypes[rel.dataTypes[c.Name]]
		if c.Generated {
			c.Settable = engine.Settable{}
		} else {
			c.Settable = engine.Settable{Insert: true, Update: true, Text: text}
		}
	}
	return transactional, nil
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
	return "?"
}

// input adds what a change gives a column: NULL, its text, or for bytes the
// hexadecimal digits UNHEX reads. DEFAULT is written in the statement.
func (p *params) input(c engine.Column, in engine.Input) string {
	switch {
	case in.Default:
		return "DEFAULT"
	case in.Null:
		return p.add(c.Name, engine.RoleValue, nil, "")
	case c.Class == engine.ClassBinary:
		return "UNHEX(" + p.add(c.Name, engine.RoleValue, in.Text, in.Text) + ")"
	}
	return p.add(c.Name, engine.RoleValue, in.Text, in.Text)
}

// rowCondition writes the condition that names one row as the page read it:
// every column of the key compared with the value read, the server reading
// the text as the column's type, which an index of the key answers; and every
// other value the request gives compared with the row as it is: NULL by IS
// NULL, a whole value by its text as a read asks for it (selectList), byte by
// byte (CAST ... AS BINARY: "a binary string ... comparison is byte by
// byte", "CAST"; so neither the column's collation nor its padding of
// trailing spaces takes part), a value read cut by its beginning (LOCATE of
// the beginning at 1, "LOCATE") and its length in bytes, a value of bytes, or
// a text the read gave only as bytes, by its length. partly reports that a
// value was compared in part.
func rowCondition(rel relation, row engine.RowRef, p *params) (cond string, partly bool) {
	var parts []string
	key := make(map[string]bool, len(rel.Key))
	for _, k := range rel.Key {
		key[k] = true
		v := row.Values[k]
		parts = append(parts, quote(k)+" = "+p.add(k, engine.RoleKey, v.Text, v.Text))
	}
	for _, c := range rel.Columns {
		v, ok := row.Values[c.Name]
		if !ok || key[c.Name] {
			continue
		}
		r, expr := renderOf(c, rel.dataTypes[c.Name])
		text, length := "CAST("+expr+" AS CHAR)", "CAST("+expr+" AS CHAR)"
		if r == renderBinary {
			length = quote(c.Name)
		}
		size := strconv.FormatInt(v.Size, 10)
		switch {
		case v.Null:
			parts = append(parts, quote(c.Name)+" IS NULL")
		case v.Binary:
			parts = append(parts, "OCTET_LENGTH("+length+") = "+p.add(c.Name, engine.RoleReadLength, size, size))
			partly = true
		case r == renderBinary:
			// A text given for a column a read gives only the length of
			// (VECTOR) cannot be compared; it names no row.
			parts = append(parts, "FALSE")
		case v.Truncated:
			parts = append(parts, "LOCATE(CAST("+p.add(c.Name, engine.RoleReadStart, v.Text, v.Text)+" AS BINARY), CAST("+
				text+" AS BINARY)) = 1",
				"OCTET_LENGTH("+text+") = "+p.add(c.Name, engine.RoleReadLength, size, size))
			partly = true
		default:
			parts = append(parts, "CAST("+text+" AS BINARY) = CAST("+p.add(c.Name, engine.RoleRead, v.Text, v.Text)+" AS BINARY)")
		}
	}
	return strings.Join(parts, " AND "), partly
}

// written is a plan's statements as the driver writes them, with what is sent.
type written struct {
	statements []engine.PlannedStatement
	args       [][]any
	partly     bool
}

// setFor is the SET STATEMENT every statement of a change begins with.
func setFor(timeout time.Duration) string {
	if timeout <= 0 {
		timeout = engine.StructureTimeout
	}
	wait := strconv.FormatInt(int64(lockWait/time.Second), 10)
	return "SET STATEMENT lock_wait_timeout = " + wait + ", innodb_lock_wait_timeout = " + wait +
		", max_statement_time = " + strconv.FormatFloat((timeout+2*time.Second).Seconds(), 'f', 3, 64) +
		", sql_mode = '" + changeMode + "' FOR "
}

// write writes the statements of a change of a described relation, which the
// request has been held to (engine.CheckChange).
//
// An insert answers its row with RETURNING ("INSERT ... RETURNING", MariaDB
// 10.5). A change first locks its row and counts it (SELECT ... FOR UPDATE,
// "SELECT ... FOR UPDATE"; LIMIT 2, so that it learns whether there is
// exactly one): the UPDATE's own count is of the rows it changed, which is 0
// for a row given the values it has (the connection does not ask for found
// rows, config: "ClientFoundRows"), so it cannot tell a row gone from one left
// as it was. Then it changes the row, by the same condition, and reads it
// back by its key as the change left it. A delete names every row in one
// statement, and its count is of the rows it deleted.
func write(rel relation, req engine.ChangeRequest, maxCell int) written {
	byName := make(map[string]engine.Column, len(rel.Columns))
	for _, c := range rel.Columns {
		byName[c.Name] = c
	}
	given := make(map[string]engine.Input, len(req.Set))
	for _, in := range req.Set {
		given[in.Column] = in
	}
	set := setFor(req.Limits.Timeout)
	_, selects := selectList(rel, rel.Columns, maxCell)
	selected := strings.Join(selects, ", ")
	var out written
	add := func(text string, p params, effect engine.Effect) {
		out.statements = append(out.statements, engine.PlannedStatement{Text: set + text, Params: p.shown, Effect: effect})
		out.args = append(out.args, p.args)
	}
	switch req.Kind {
	case engine.ChangeInsert:
		var (
			p             params
			names, values []string
		)
		for _, c := range rel.Columns {
			if in, ok := given[c.Name]; ok {
				names = append(names, quote(c.Name))
				values = append(values, p.input(c, in))
			}
		}
		add("INSERT INTO "+qualified(rel.Ref)+" ("+strings.Join(names, ", ")+") VALUES ("+strings.Join(values, ", ")+
			") RETURNING "+selected, p, engine.EffectWrite)
	case engine.ChangeUpdate:
		var lock, change, back params
		cond, partly := rowCondition(rel, req.Rows[0], &lock)
		out.partly = partly
		add("SELECT 1 FROM "+qualified(rel.Ref)+" WHERE "+cond+" LIMIT 2 FOR UPDATE", lock, engine.EffectRead)
		var sets []string
		for _, c := range rel.Columns {
			if in, ok := given[c.Name]; ok {
				sets = append(sets, quote(c.Name)+" = "+change.input(c, in))
			}
		}
		cond, _ = rowCondition(rel, req.Rows[0], &change)
		add("UPDATE "+qualified(rel.Ref)+" SET "+strings.Join(sets, ", ")+" WHERE "+cond, change, engine.EffectWrite)
		// The row by its key as the change left it: a column of the key
		// the change set is looked for by its new value.
		var keys []string
		for _, k := range rel.Key {
			v := req.Rows[0].Values[k].Text
			if in, ok := given[k]; ok && !in.Null {
				v = in.Text
			}
			keys = append(keys, quote(k)+" = "+back.add(k, engine.RoleKey, v, v))
		}
		add("SELECT "+selected+" FROM "+qualified(rel.Ref)+" WHERE "+strings.Join(keys, " AND "), back, engine.EffectRead)
	case engine.ChangeDelete:
		var (
			p     params
			conds []string
		)
		for _, r := range req.Rows {
			cond, partly := rowCondition(rel, r, &p)
			out.partly = out.partly || partly
			conds = append(conds, "("+cond+")")
		}
		add("DELETE FROM "+qualified(rel.Ref)+" WHERE "+strings.Join(conds, " OR "), p, engine.EffectDestructive)
	}
	return out
}

// errRowChanged answers a change or a delete that did not act on exactly the
// rows it names, and a run whose statements would no longer be the plan's.
func errRowChanged(message string) error {
	return &engine.Error{Code: engine.CodeRowChanged, Position: -1, Message: message}
}

var (
	errNotThatRow = errRowChanged("the row is no longer what the page showed: it was changed or deleted " +
		"elsewhere; nothing was changed")
	errReplanned = errRowChanged("the table was changed since the plan was made, and the plan's statements " +
		"are no longer what the tool would write; nothing was changed")
	errNoInsert = &engine.Error{Code: engine.CodeEngine, Position: -1, Message: "the server inserted no row; nothing was changed"}
	errSpent    = &engine.Error{Code: engine.CodeNotFound, Position: -1, Message: "the plan has run already"}
	errNoChange = &engine.Error{Code: engine.CodeNotSupported, Position: -1,
		Message: "rows are changed by the tool on MariaDB only; this server is not MariaDB"}
)

// leftDone says what is left after a failure in a table that cannot roll
// back.
const leftDone = "; the table's storage engine cannot roll back, so what the statement did before it failed stays"

// planIn makes a plan on p: the description, the editability, the request held
// to them, the statements.
func (s *session) planIn(ctx context.Context, p *pinned, req engine.ChangeRequest) (relation, written, bool, error) {
	rel, err := s.describe(ctx, p, req.Relation)
	if err != nil {
		return rel, written{}, false, err
	}
	transactional, err := s.editIn(ctx, p, &rel)
	if err != nil {
		return rel, written{}, false, err
	}
	if err := engine.CheckChange(rel.Relation, req); err != nil {
		return rel, written{}, false, err
	}
	if !transactional && len(req.Rows) > 1 {
		return rel, written{}, false, &engine.InputError{Field: "rows", Index: -1,
			Message: "the table's storage engine cannot roll back; its rows are deleted one at a time"}
	}
	return rel, write(rel, req, maxCellOf(req.Limits)), transactional, nil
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
	if !s.mariadb {
		return nil, errNoChange
	}
	var (
		rel           relation
		w             written
		transactional bool
	)
	err := s.withConn(ctx, func(p *pinned) error {
		var err error
		rel, w, transactional, err = s.planIn(ctx, p, req)
		return err
	})
	if err != nil {
		return nil, err
	}
	rows := len(req.Rows)
	if req.Kind == engine.ChangeInsert {
		rows = 1
	}
	plan := engine.Plan{Relation: rel.Ref, Kind: req.Kind, Rows: rows, Statements: w.statements, AllOrNothing: transactional}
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

// change is a planned change of this driver.
type change struct {
	s    *session
	req  engine.ChangeRequest
	plan engine.Plan
	args [][]any
	ran  atomic.Bool
}

func (c *change) Plan() engine.Plan { return c.plan }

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
	p, err := s.pin(ctx)
	if err != nil {
		return none, err
	}
	defer p.release()
	if err := p.exec(ctx, "START TRANSACTION"); err != nil {
		p.endChange()
		return none, s.readWrap(err)
	}
	result, err := c.runIn(ctx, p)
	inside := err != nil
	if err == nil {
		err = p.exec(ctx, "COMMIT")
	}
	if err != nil {
		p.endChange()
		err = s.readWrap(err)
		if inside && c.plan.AllOrNothing && engine.CodeOf(err) == engine.CodeNotStopped {
			// A statement of the transaction ran on after the request
			// ended, but the transaction is rolled back (endChange): the
			// change is not made. A COMMIT that ran on is: not_stopped
			// stands for it.
			return none, errUndone
		}
		var e *engine.Error
		if !c.plan.AllOrNothing && errors.As(err, &e) && e.Code != engine.CodeRowChanged {
			out := *e
			out.Message = bound(out.Message + leftDone)
			err = &out
		}
		return none, err
	}
	return result, nil
}

// errUndone answers a change whose request ended while a statement of its
// transaction ran on, unstopped, and whose transaction was then rolled back.
var errUndone = &engine.Error{Code: engine.CodeStopped, Position: -1,
	Message: "the change was stopped: its statement could not be stopped on the server (every connection this sign-in " +
		"may use was in use) and ran on, but its transaction was rolled back; nothing was changed"}

// exec runs a statement without rows on p under a guard.
func (p *pinned) exec(ctx context.Context, text string, args ...any) error {
	if err := ctx.Err(); err != nil {
		return p.s.wrap(ctx, err)
	}
	lib, g := p.s.watch(ctx, p.id)
	_, err := p.conn.ExecContext(lib, text, args...)
	return g.answer(ctx, err, p.wrap)
}

// endChange rolls a change's transaction back, under a time of its own, as
// endRead does a read's; a connection the rollback fails on is closed.
func (p *pinned) endChange() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := p.conn.ExecContext(ctx, "ROLLBACK"); err != nil {
		p.s.forget(p.conn)
		_ = p.conn.Raw(func(any) error { return driver.ErrBadConn })
	}
}

// warned reads the warnings of the last statement on p (SHOW WARNINGS, "SHOW
// WARNINGS"): any warning, note or error is engine.CodeWarning, with the
// first one's words, and the lock wait of a metadata read (1205)
// engine.CodeLocked.
func (p *pinned) warned(ctx context.Context) error {
	var (
		first   string
		number  int
		seen    bool
		message string
	)
	err := p.each(ctx, "SHOW WARNINGS", nil, func(rows *sql.Rows) error {
		var (
			level, text string
			code        int
		)
		if err := rows.Scan(&level, &code, &text); err != nil {
			return err
		}
		if !seen {
			seen, first, number, message = true, level, code, text
		}
		return nil
	})
	if err != nil || !seen {
		return err
	}
	if number == errLockWait {
		return &engine.Error{Code: engine.CodeLocked, State: strconv.Itoa(errLockWait), Position: -1,
			Message: "another session holds a lock on the table; the change could not wait for it within the time limit"}
	}
	return &engine.Error{Code: engine.CodeWarning, State: strconv.Itoa(number), Position: -1,
		Message: bound(p.s.scrub("the server warned (" + first + " " + strconv.Itoa(number) + "): " + message +
			"; the change is not made with a warning"))}
}

// runIn runs the plan on p, inside its transaction (Run).
func (c *change) runIn(ctx context.Context, p *pinned) (engine.ChangeResult, error) {
	var none engine.ChangeResult
	s := c.s
	rel, w, _, err := s.planIn(ctx, p, c.req)
	if err != nil {
		return none, err
	}
	if !samePlan(w.statements, c.plan.Statements) {
		return none, errReplanned
	}
	maxCell := maxCellOf(c.req.Limits)
	renders, _ := selectList(rel, rel.Columns, maxCell)
	var result engine.ChangeResult
	for i, st := range c.plan.Statements {
		args := c.args[i]
		switch {
		case c.req.Kind == engine.ChangeDelete:
			lib, g := s.watch(ctx, p.id)
			res, err := p.conn.ExecContext(lib, st.Text, args...)
			if err = g.answer(ctx, err, p.wrap); err != nil {
				return none, err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return none, s.wrap(ctx, err)
			}
			if err := p.warned(ctx); err != nil {
				return none, err
			}
			if n != int64(len(c.req.Rows)) {
				return none, errNotThatRow
			}
			result.Deleted = n
		case c.req.Kind == engine.ChangeUpdate && i == 0:
			found := 0
			if err := p.each(ctx, st.Text, args, func(*sql.Rows) error { found++; return nil }); err != nil {
				return none, err
			}
			if err := p.warned(ctx); err != nil {
				return none, err
			}
			if found != 1 {
				return none, errNotThatRow
			}
		case c.req.Kind == engine.ChangeUpdate && i == 1:
			if err := p.exec(ctx, st.Text, args...); err != nil {
				return none, err
			}
			if err := p.warned(ctx); err != nil {
				return none, err
			}
		default:
			// The insert's RETURNING, or the change's row read back.
			var got [][]engine.Value
			err := p.each(ctx, st.Text, args, func(rows *sql.Rows) error {
				v, err := scanValues(rows.Scan, renders, maxCell)
				if err == nil {
					got = append(got, v)
				}
				return err
			})
			if err != nil {
				return none, err
			}
			if err := p.warned(ctx); err != nil {
				return none, err
			}
			switch {
			case len(got) == 1:
				result.Columns, result.Row = rel.Columns, got[0]
			case c.req.Kind == engine.ChangeInsert:
				return none, errNoInsert
			default:
				// A trigger changed the row's key: the change stands, and
				// the row is not read back.
				result.Columns = rel.Columns
			}
		}
	}
	return result, nil
}

// samePlan reports whether statements written again are the plan's: the same
// texts and the same parameters.
func samePlan(a, b []engine.PlannedStatement) bool {
	return slices.EqualFunc(a, b, func(x, y engine.PlannedStatement) bool {
		return x.Text == y.Text && x.Effect == y.Effect && slices.Equal(x.Params, y.Params)
	})
}
