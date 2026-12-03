package postgres

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// console is one connection of the person's own. Statements are sent with the
// simple query protocol ("Message Flow", section "Simple Query"), one at a
// time, exactly as written.
type console struct {
	s    *session
	conn *pgconn.PgConn

	// run guards the connection: one statement at a time.
	run sync.Mutex

	mu      sync.Mutex
	notices []string
	closed  bool
}

func (s *session) Console(ctx context.Context, scope engine.Path) (engine.Console, error) {
	if len(scope) > 2 {
		return nil, notFound("there is no container inside the schema %s", scope[1])
	}
	cfg, err := s.settings.connConfig(s.database(scope), s.application)
	if err != nil {
		return nil, err
	}
	c := &console{s: s}
	cfg.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) {
		c.mu.Lock()
		c.notices = append(c.notices, n.Severity+": "+n.Message)
		c.mu.Unlock()
	}
	conn, err := pgconn.ConnectConfig(ctx, &cfg.Config)
	if err != nil {
		return nil, s.wrap(ctx, err)
	}
	c.conn = conn
	if len(scope) == 2 {
		// The schema becomes the place unqualified names are looked up in:
		// "Schemas", section "The Schema Search Path".
		res := conn.ExecParams(ctx, `SELECT set_config('search_path', $1, false)`,
			[][]byte{[]byte(quote(scope[1]))}, nil, nil, nil).Read()
		if res.Err != nil {
			_ = conn.Close(context.Background())
			return nil, s.wrap(ctx, res.Err)
		}
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = conn.Close(context.Background())
		return nil, &engine.Error{Code: engine.CodeConnectionLost, Message: "the session is closed", Position: -1}
	}
	s.consoles[c] = struct{}{}
	s.mu.Unlock()
	return c, nil
}

func (c *console) Split(script string) ([]engine.Statement, error) {
	// With standard_conforming_strings off, a backslash escapes inside a
	// plain string: "String Constants" and the setting of that name.
	backslashes := c.conn.ParameterStatus("standard_conforming_strings") == "off"
	return split(script, backslashes), nil
}

func (c *console) InTransaction() bool {
	// 'I' is idle; 'T' is inside a transaction, 'E' inside a failed one:
	// "Message Formats", ReadyForQuery.
	return c.conn.TxStatus() != 'I'
}

func (c *console) takeNotices() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.notices
	c.notices = nil
	return n
}

func (c *console) Run(ctx context.Context, stmt engine.Statement, limits engine.Limits) (engine.Outcome, error) {
	c.run.Lock()
	if c.conn.IsClosed() {
		c.run.Unlock()
		return nil, &engine.Error{Code: engine.CodeConnectionLost, Message: "the console's connection is closed", Position: -1}
	}
	idle := c.conn.TxStatus() == 'I'
	parent := ctx
	ctx, cancel := withLimit(ctx, limits)

	// The engine's own time limit stands behind the tool's, a little later,
	// for the case that the tool cannot ask the server to stop. It is set
	// only outside a transaction: inside one the setting would be undone by
	// a rollback and refused after an error.
	if idle && limits.Timeout > 0 {
		ms := (limits.Timeout + 2*time.Second).Milliseconds()
		if _, err := c.conn.Exec(ctx, fmt.Sprintf("SET statement_timeout = %d", ms)).ReadAll(); err != nil {
			err = c.s.wrap(ctx, err)
			cancel()
			c.run.Unlock()
			return nil, err
		}
	}
	c.takeNotices()

	o := &outcome{c: c, parent: parent, ctx: ctx, cancel: cancel, limits: limits, started: time.Now()}
	// Only a statement that reads, outside a transaction, is stopped at the
	// row limit. Anything else runs to its end, because stopping it would
	// undo what it did.
	o.stopAtLimit = idle && stmt.Effect == engine.EffectRead
	o.results = c.conn.Exec(ctx, stmt.Text)
	return o, nil
}

func (c *console) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()

	c.s.mu.Lock()
	delete(c.s.consoles, c)
	c.s.mu.Unlock()

	// A statement still running is asked to stop, so that closing does not
	// wait for it. The server rolls an open transaction back when the
	// connection ends.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !c.run.TryLock() {
		_ = c.conn.CancelRequest(ctx)
		c.run.Lock()
	}
	defer c.run.Unlock()
	return c.conn.Close(ctx)
}

// outcome is what one statement produced.
type outcome struct {
	c           *console
	parent, ctx context.Context
	cancel      context.CancelFunc
	limits      engine.Limits
	started     time.Time
	results     *pgconn.MultiResultReader
	rows        *consoleRows
	stopAtLimit bool
	stopped     bool // the driver itself stopped the statement at the row limit
	done        bool
}

// fail maps the end of a statement to the contract's error.
func (o *outcome) fail(err error) error {
	if err == nil {
		return nil
	}
	wrapped := o.c.s.wrap(o.ctx, err)
	var e *engine.Error
	if errors.As(wrapped, &e) && e.State == "57014" && o.parent.Err() == nil && o.ctx.Err() == nil {
		// The server stopped the statement and no request of ours had
		// ended. Either its own time limit fired, or somebody stopped the
		// statement from outside.
		if o.limits.Timeout > 0 && time.Since(o.started) >= o.limits.Timeout {
			e.Code = engine.CodeTimeLimit
		} else {
			e.Code = engine.CodeStopped
		}
	}
	return wrapped
}

func (o *outcome) Next(context.Context) (engine.Result, error) {
	if o.done {
		return engine.Result{}, io.EOF
	}
	if o.rows != nil {
		if err := o.rows.Close(); err != nil {
			return engine.Result{}, err
		}
		o.rows = nil
	}
	if !o.results.NextResult() {
		err := o.finish()
		if err != nil {
			return engine.Result{}, err
		}
		return engine.Result{}, io.EOF
	}
	reader := o.results.ResultReader()
	fields := reader.FieldDescriptions()
	if len(fields) == 0 {
		tag, err := reader.Close()
		if err != nil {
			return engine.Result{}, o.fail(err)
		}
		return engine.Result{Affected: affected(tag), Messages: o.c.takeNotices()}, nil
	}

	types := pgtype.NewMap()
	columns := make([]engine.Column, len(fields))
	binary := make([]bool, len(fields))
	for i, f := range fields {
		name := fmt.Sprintf("oid %d", f.DataTypeOID)
		if t, ok := types.TypeForOID(f.DataTypeOID); ok {
			name = t.Name
		}
		class := classOf(name, "", "")
		columns[i] = engine.Column{Name: f.Name, Type: name, Class: class, Nullable: true}
		binary[i] = class == engine.ClassBinary
	}
	maxRows, maxCell := o.limits.MaxRows, o.limits.MaxCellBytes
	if maxRows <= 0 {
		maxRows = 1000
	}
	if maxCell <= 0 {
		maxCell = 1 << 20
	}
	o.rows = &consoleRows{o: o, reader: reader, columns: columns, binary: binary, maxRows: maxRows, maxCell: maxCell}
	return engine.Result{Rows: o.rows, Affected: -1, Messages: o.c.takeNotices()}, nil
}

// affected reads the row count of a command tag. Tags of commands that count
// rows end in the count ("Message Formats", CommandComplete); for any other
// command the engine does not say.
func affected(tag pgconn.CommandTag) int64 {
	word, _, _ := strings.Cut(tag.String(), " ")
	switch word {
	case "INSERT", "UPDATE", "DELETE", "MERGE", "SELECT", "COPY", "MOVE", "FETCH":
		return tag.RowsAffected()
	}
	return -1
}

// finish reads the statement to its end and gives the connection back.
func (o *outcome) finish() error {
	if o.done {
		return nil
	}
	o.done = true
	err := o.results.Close()
	if err != nil && o.stopped {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "57014" {
			err = nil
		}
	}
	// The error is classed while the request's context still says why the
	// statement ended; only then is the context given up.
	err = o.fail(err)
	o.cancel()
	o.c.run.Unlock()
	return err
}

func (o *outcome) Close() error {
	if o.rows != nil {
		_ = o.rows.Close()
		o.rows = nil
	}
	return o.finish()
}

// consoleRows are the rows of one result of a statement.
type consoleRows struct {
	o       *outcome
	reader  *pgconn.ResultReader
	columns []engine.Column
	binary  []bool
	maxRows int
	maxCell int
	count   int
	more    bool
	closed  bool
	current []engine.Value
	err     error
}

func (r *consoleRows) Columns() []engine.Column { return r.columns }
func (r *consoleRows) Row() []engine.Value      { return r.current }
func (r *consoleRows) More() bool               { return r.more }
func (r *consoleRows) Err() error               { return r.err }

func (r *consoleRows) Next(context.Context) bool {
	if r.closed || r.more || r.err != nil {
		return false
	}
	if !r.reader.NextRow() {
		r.end()
		return false
	}
	if r.count == r.maxRows {
		r.more = true
		if r.o.stopAtLimit {
			// Ask the server to stop: "Canceling Requests in Progress".
			r.o.stopped = true
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = r.o.c.conn.CancelRequest(ctx)
			cancel()
		}
		r.end()
		return false
	}
	r.count++
	raw := r.reader.Values()
	r.current = make([]engine.Value, len(raw))
	for i, b := range raw {
		switch {
		case b == nil:
			r.current[i] = engine.Value{Null: true}
		case r.binary[i]:
			// Binary values arrive in the hex format, "\x" and two
			// digits a byte: "Binary Data Types", bytea hex format.
			size := int64(len(b))
			if strings.HasPrefix(string(b[:min(len(b), 2)]), `\x`) {
				size = int64(len(b)-2) / 2
			}
			r.current[i] = engine.Value{Binary: true, Size: size}
		default:
			text := cut(string(b), r.maxCell)
			r.current[i] = engine.Value{Text: text, Size: int64(len(b)), Truncated: len(text) < len(b)}
		}
	}
	return true
}

// end reads the result to its end.
func (r *consoleRows) end() {
	if r.closed {
		return
	}
	r.closed = true
	_, err := r.reader.Close()
	if err != nil && r.o.stopped {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "57014" {
			err = nil
		}
	}
	if err != nil {
		r.err = r.o.fail(err)
	}
}

func (r *consoleRows) Close() error {
	if !r.closed && !r.more {
		// Rows the caller did not read still have to leave the wire.
		r.more = r.reader.NextRow()
	}
	r.end()
	return r.err
}
