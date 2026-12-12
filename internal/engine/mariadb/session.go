package mariadb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/budget"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// session is one sign-in. A connection to this engine is not bound to a
// database, so one pool serves every database the session reads; every
// statement the driver writes names its database.
type session struct {
	settings settings
	server   engine.Server
	features engine.Set
	mariadb  bool

	// db holds the connections of the session's own reads. A console takes
	// one out of it for good and closes it when it ends, so that the
	// person's settings, variables and locks never reach a pooled
	// connection.
	db *sql.DB
	// control sends KILL QUERY. It is a pool of its own so that stopping a
	// statement never waits for a connection that is busy.
	control *sql.DB

	// life ends when the session is closed; end ends it. Every method's
	// context is bound to it (bind), so that Close ends every call that runs:
	// its guard stops the statement on the server (watch).
	life context.Context
	end  context.CancelFunc

	mu       sync.Mutex
	closed   bool
	ids      map[any]known // what the driver knows of each connection of db, by the library's connection
	consoles map[*console]struct{}
	// since holds the start of each statement of the last activity list,
	// by Activity.ID, so that a statement listed again keeps the same start.
	since map[string]time.Time

	// wrote holds the texts its consoles ran as reads that the server
	// refused for writing (readOnlyRun).
	wrote engine.Wrote
}

func newSession(st settings) (*session, error) {
	// Under a budget of connections (budget.go) the session's pool holds no
	// more than the budget, and the control pool keeps no idle connection:
	// every connection of both holds a slot of the budget while it is open.
	dbOpen, dbIdle, controlIdle := 0, 4, 1
	if n := st.budget.Max(); n > 0 {
		dbOpen, dbIdle, controlIdle = n, n, 0
	}
	db, err := newPool(st, dbOpen, dbIdle)
	if err != nil {
		return nil, err
	}
	control, err := newPool(st, 2, controlIdle)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	life, end := context.WithCancelCause(context.Background())
	// A connection wanted while every slot of the budget is taken first
	// closes the session's idle ones ("DB.SetMaxIdleConns", database/sql:
	// lowering it closes the idle connections over the new number before it
	// returns).
	st.budget.SetEvict(func() {
		db.SetMaxIdleConns(0)
		db.SetMaxIdleConns(dbIdle)
	})
	return &session{
		settings: st,
		db:       db,
		control:  control,
		life:     life,
		end:      func() { end(closedCause) },
		ids:      make(map[any]known),
		consoles: make(map[*console]struct{}),
		since:    make(map[string]time.Time),
	}, nil
}

// closedCause is the cause life ends with. wrap answers an error of work that
// ended by it as errSessionClosed.
var closedCause = errors.New("the session is closed")

// bind returns ctx, ended also when the session is closed, and the function
// that lets it go.
//
// Under a budget of connections the call is one piece of work of the budget
// (budget.Bind): the place it takes when it first asks for a connection (pin)
// is given back when it is let go.
func (s *session) bind(ctx context.Context) (context.Context, func()) {
	ctx, leave := s.settings.budget.Bind(ctx)
	ctx, cancel := context.WithCancelCause(ctx)
	stop := context.AfterFunc(s.life, func() { cancel(closedCause) })
	return ctx, func() {
		stop()
		cancel(context.Canceled)
		leave()
	}
}

func (s *session) Server() engine.Server { return s.server }
func (s *session) Features() engine.Set  { return s.features }

// pinned is one connection of the pool, held for one piece of work, with the
// number the server knows it by and the meter it is read under (maxRow).
type pinned struct {
	s     *session
	conn  *sql.Conn
	id    uint64
	meter *meter
}

// known is what the driver knows of one connection of the pool.
type known struct {
	id    uint64
	meter *meter
}

func (s *session) pin(ctx context.Context) (*pinned, error) {
	// Under a budget, the call takes its place before it uses a connection
	// (budget.Take); it waits for one at most the budget's wait.
	if err := s.settings.budget.Take(ctx); err != nil {
		return nil, s.wrap(ctx, err)
	}
	for range 3 {
		s.mu.Lock()
		closed := s.closed
		s.mu.Unlock()
		if closed {
			return nil, errSessionClosed
		}
		if err := ctx.Err(); err != nil {
			return nil, s.wrap(ctx, err)
		}
		// A connection the library makes for this request leaves its meter
		// in d (dial).
		d := &dialed{}
		conn, err := s.acquire(context.WithValue(ctx, dialedKey{}, d))
		if err != nil {
			return nil, s.wrap(ctx, err)
		}
		var key any
		_ = conn.Raw(func(dc any) error { key = dc; return nil })
		s.mu.Lock()
		k := s.ids[key]
		s.mu.Unlock()
		if d.m != nil {
			k = known{meter: d.m}
		}
		if k.meter == nil {
			// A connection whose meter was forgotten (connID) is closed,
			// and another one taken.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			_ = conn.Close()
			continue
		}
		if k.id == 0 {
			if k.id, err = s.connID(ctx, conn); err != nil {
				err = s.wrap(ctx, err)
				_ = conn.Close()
				return nil, err
			}
			s.mu.Lock()
			// Connections the pool has closed are never removed one by one:
			// the library does not say when it closes one. The table is
			// emptied now and then instead and fills again as connections
			// are made; one made before is then closed when next taken.
			if len(s.ids) >= 64 {
				clear(s.ids)
			}
			s.ids[key] = k
			s.mu.Unlock()
		}
		return &pinned{s: s, conn: conn, id: k.id, meter: k.meter}, nil
	}
	return nil, s.wrap(ctx, driver.ErrBadConn)
}

// connID asks the server's number for a connection: CONNECTION_ID(), the
// number KILL takes and the processlist shows ("CONNECTION_ID", both manuals).
// It is asked once per connection and remembered (pin).
func (s *session) connID(ctx context.Context, conn *sql.Conn) (uint64, error) {
	var id uint64
	err := conn.QueryRowContext(ctx, "SELECT CONNECTION_ID()").Scan(&id)
	return id, err
}

// wrap turns an error of the pinned connection into the contract's error, and
// says so when the row bound closed it (maxRow).
func (p *pinned) wrap(ctx context.Context, err error) error {
	if err != nil && p.meter.over() {
		return tooLarge(p.meter.limit)
	}
	return p.s.wrap(ctx, err)
}

// forget drops a connection the driver is about to close.
func (s *session) forget(conn *sql.Conn) {
	_ = conn.Raw(func(dc any) error {
		s.mu.Lock()
		delete(s.ids, dc)
		s.mu.Unlock()
		return nil
	})
}

func (p *pinned) release() { _ = p.conn.Close() }

// guard stops a statement on the server when its request ends.
//
// The library's own answer to a context that ends is to close the connection
// ("context support" in its README): the statement would go on running on the
// server, and a console would lose the person's transaction. So the library is
// given a context that does not end with the request, and the guard sends KILL
// QUERY for the connection over another connection instead. KILL QUERY ends the
// statement and leaves the connection ("KILL", both manuals). Only if the
// statement has not ended five seconds later is the library's context ended, and
// with it the connection.
type guard struct {
	stop chan struct{}
	done chan struct{}
	once sync.Once
	// killed is set when the request ended while the statement ran; busy
	// when a kill could not be sent for want of a connection of the budget,
	// sent once a kill reached the server (answer).
	killed atomic.Bool
	busy   atomic.Bool
	sent   atomic.Bool
	hard   context.CancelFunc
}

func (s *session) watch(ctx context.Context, id uint64) (context.Context, *guard) {
	lib, hard := context.WithCancel(context.WithoutCancel(ctx))
	g := &guard{stop: make(chan struct{}), done: make(chan struct{}), hard: hard}
	if ctx.Done() == nil {
		close(g.done)
		return lib, g
	}
	go func() {
		defer close(g.done)
		select {
		case <-g.stop:
			return
		case <-ctx.Done():
		}
		g.killed.Store(true)
		// The kill is sent again every second: a statement that only
		// reached the server after the first kill is not touched by it.
		giveUp := time.NewTimer(5 * time.Second)
		defer giveUp.Stop()
		again := time.NewTicker(time.Second)
		defer again.Stop()
		waiting := false
		for {
			err := s.kill(id)
			if err == nil {
				g.sent.Store(true)
			}
			if engine.CodeOf(err) == engine.CodeConnectionBusy {
				g.busy.Store(true)
			}
			if engine.CodeOf(err) == engine.CodeConnectionBusy && !waiting {
				// Under a budget whose every connection is in use (one
				// connection: the statement's own) no kill can be sent.
				// Ending the connection would not end the statement
				// either: the server goes on with it until it next
				// writes to the connection or its time limit
				// (max_statement_time, set for every statement) ends
				// it, still counting the connection against the user's
				// limit, and the transaction on it would be lost. So
				// the connection is kept: the kill is sent again each
				// second, in case a connection of the budget frees, and
				// the statement otherwise ends at its time limit.
				waiting = true
				giveUp.Stop()
			}
			select {
			case <-g.stop:
				return
			case <-giveUp.C:
				hard()
				return
			case <-again.C:
			}
		}
	}()
	return lib, g
}

// end tells the guard the statement is over and waits until no kill of its
// own is still on the way: a late kill must not reach the next statement on the
// same connection. On MariaDB a KILL QUERY that finds the connection idle has
// no effect on the connection's next statement (checked on the lab's 11.8); on
// MySQL this wait is what keeps it from mattering.
func (g *guard) end() {
	g.once.Do(func() { close(g.stop) })
	<-g.done
	g.hard()
}

// answer ends the guard (end) and classes what the statement it watched
// answered, err as the library gave it; wrap is the caller's wrap.
//
//   - The request did not end while the statement ran: err, wrapped.
//   - It ended and a kill reached the server: the statement was stopped, or
//     ended before the kill reached it; either way what came back may be
//     incomplete, so a statement that ended well answers the context's
//     error (CodeStopped, CodeTimeLimit).
//   - It ended and no kill could be sent, for want of a connection of the
//     budget (watch): the statement was not stopped and ran on. An error it
//     ended with is its own and is answered so, not as a stop: its time
//     limit (max_statement_time, error 1969) is CodeTimeLimit, a lock it
//     waited for past lock_wait_timeout CodeLocked or the engine's error. A
//     statement that ended well answers errNotStopped: what it did stands.
//     (Seen on the lab's 11.8: TestAStatementThatCouldNotBeStoppedSaysSo.)
func (g *guard) answer(ctx context.Context, err error, wrap func(context.Context, error) error) error {
	g.end()
	switch {
	case !g.killed.Load():
		return wrap(ctx, err)
	case !g.unsent(ctx):
		// Close's end of the work is answered as Close's (wrap).
		if err == nil {
			err = ctx.Err()
		}
		return wrap(ctx, err)
	case err == nil:
		return errNotStopped
	}
	return wrap(context.WithoutCancel(ctx), err)
}

// unsent reports that the request ended while the statement ran and no kill
// could be sent for want of a connection of the budget (watch), Close not
// having ended the work: an error the statement then ends with is its own,
// and is classed as if the request were still going (answer; a console's
// error read with its rows, rowsErr).
func (g *guard) unsent(ctx context.Context) bool {
	return g.killed.Load() && g.busy.Load() && !g.sent.Load() && !errors.Is(context.Cause(ctx), closedCause)
}

// errNotStopped answers a statement that ran to its end after its request
// ended, because no kill could be sent (answer).
var errNotStopped = &engine.Error{Code: engine.CodeNotStopped, Position: -1,
	Message: "the statement could not be stopped: every connection this sign-in may use was in use, the statement's own " +
		"among them, so the stop could not be sent to the server. The statement ran on to its end, and what it did stands; " +
		"what it returned may not all have been read"}

// kill sends KILL QUERY for a connection. The number is the driver's own
// (a connection id, or an Activity.ID already parsed as a number), written
// into the statement as digits: KILL is not a statement every version
// prepares.
//
// Under a budget the kill takes a connection only if one is free at once,
// after the idle ones are closed (budget.NoWait): it never waits behind the
// statement it is to stop.
func (s *session) kill(id uint64) error {
	ctx, cancel := context.WithTimeout(budget.NoWait(context.Background()), 5*time.Second)
	defer cancel()
	_, err := s.control.ExecContext(ctx, "KILL QUERY "+strconv.FormatUint(id, 10))
	return err
}

// each runs a query on the pinned connection under a guard and hands every row
// to fn.
func (p *pinned) each(ctx context.Context, text string, args []any, fn func(*sql.Rows) error) error {
	if err := ctx.Err(); err != nil {
		return p.s.wrap(ctx, err)
	}
	lib, g := p.s.watch(ctx, p.id)
	rows, err := p.conn.QueryContext(lib, text, args...)
	if err == nil {
		for rows.Next() {
			p.meter.reset()
			if err = fn(rows); err != nil {
				break
			}
		}
		drain(rows, p.meter)
		if cerr := rows.Close(); err == nil {
			err = rows.Err()
			if err == nil {
				err = cerr
			}
		}
	}
	// The request may have ended while the statement ran: whatever came
	// back may be incomplete (answer).
	return g.answer(ctx, err, p.wrap)
}

// one runs a query that returns at most one row and scans it.
func (p *pinned) one(ctx context.Context, text string, args []any, dest ...any) (bool, error) {
	found := false
	err := p.each(ctx, text, args, func(rows *sql.Rows) error {
		if found {
			return nil
		}
		found = true
		return rows.Scan(dest...)
	})
	return found, err
}

// withConn runs fn with a connection of the pool.
func (s *session) withConn(ctx context.Context, fn func(p *pinned) error) error {
	p, err := s.pin(ctx)
	if err != nil {
		return err
	}
	defer p.release()
	return fn(p)
}

// systemSchemas hold the server's own catalogue, statistics and accounts, not
// the person's data. The tree leaves them out; they stay reachable by name, and
// from the console. ("System Tables" and "sys Schema", MariaDB; "System
// Schema", "Performance Schema", "sys Schema", MySQL.)
var systemSchemas = []any{"information_schema", "performance_schema", "mysql", "sys"}

// sameName is the condition that a catalogue column holds exactly the given
// name. The catalogue's columns compare without case; the cast to bytes makes
// the comparison exact. Names are UTF-8 in both, and a name cannot hold a
// character outside the Basic Multilingual Plane ("Identifier Names"), so the
// bytes of the three-byte character set the catalogue uses and of the
// connection's utf8mb4 are the same. The plain comparison stays in front so
// that the server can still look the name up instead of reading the whole
// catalogue.
func sameName(column string) string {
	return column + " = ? AND CAST(" + column + " AS BINARY) = CAST(? AS BINARY)"
}

func (s *session) schemaExists(ctx context.Context, p *pinned, name string) (bool, error) {
	var one int
	return p.one(ctx, "SELECT 1 FROM information_schema.SCHEMATA WHERE "+sameName("SCHEMA_NAME"),
		[]any{name, name}, &one)
}

// nameKey is the key a listing is ordered and paged by: the bytes of a name
// (engine.NameLess). The catalogue's columns are of a character set of up to
// three bytes and compare without case; the cast to bytes compares them byte
// by byte ("CAST": "CAST(expr AS BINARY)"; a binary string is compared by "the
// numeric values of the bytes", "Binary and Non-Binary Strings", MariaDB), and
// a name cannot hold a character outside the Basic Multilingual Plane
// ("Identifier Names"), so its bytes there are its UTF-8 bytes, the bytes the
// driver receives. Proven with names in upper case, with quotes and outside
// ASCII by the conformance suite's paging check (bounds).
func nameKey(column string) string { return "CAST(" + column + " AS BINARY)" }

// tableTypes is the condition on TABLES.TABLE_TYPE for the kinds a listing of a
// database asks for (kindOf), or "" for all of them. Tables, views and
// sequences of one database share one namespace ("CREATE VIEW": "Base tables
// and views share the same namespace"; a sequence is a table, "CREATE
// SEQUENCE"), so one listing pages through all of them in one order.
func tableTypes(kinds []engine.Kind) (string, bool) {
	if len(kinds) == 0 {
		return "", true
	}
	var parts []string
	for _, k := range kinds {
		switch k {
		case engine.KindTable:
			parts = append(parts, "TABLE_TYPE NOT IN ('VIEW', 'SYSTEM VIEW', 'SEQUENCE')")
		case engine.KindView:
			parts = append(parts, "TABLE_TYPE IN ('VIEW', 'SYSTEM VIEW')")
		case engine.KindSequence:
			parts = append(parts, "TABLE_TYPE = 'SEQUENCE'")
		}
	}
	if len(parts) == 0 {
		return "", false
	}
	return " AND (" + strings.Join(parts, " OR ") + ")", true
}

// routineType is the ROUTINES.ROUTINE_TYPE a listing of a database asks for,
// or "". Functions and procedures have namespaces of their own, apart from the
// tables' and from each other's ("Stored Routines": a function and a procedure
// may have the same name; "CREATE FUNCTION"), so each is listed apart, and a
// listing that asks for two namespaces at once is refused (mixed).
func routineType(kinds []engine.Kind) (string, error) {
	var routine string
	tables := false
	for _, k := range kinds {
		switch k {
		case engine.KindFunction, engine.KindProcedure:
			t := strings.ToUpper(string(k))
			if routine != "" && routine != t {
				return "", mixed
			}
			routine = t
		case engine.KindTable, engine.KindView, engine.KindSequence:
			tables = true
		}
	}
	if routine != "" && tables {
		return "", mixed
	}
	return routine, nil
}

var mixed = &engine.Error{Code: engine.CodeNotSupported, Position: -1,
	Message: "functions, procedures and tables are listed apart: their names are kept apart"}

func (s *session) List(ctx context.Context, parent engine.Path, after string, kinds ...engine.Kind) (engine.Listing, error) {
	// The sign-in's list of databases (listed.go).
	if err := s.settings.listed.CheckPath(parent); err != nil {
		return engine.Listing{}, err
	}
	ctx, done := s.bind(ctx)
	defer done()
	var out engine.Listing
	if len(parent) > 1 {
		return out, notFound("there is no container inside the database %s", parent[0])
	}
	// One page and one object more (pageCut) after the given name, in the
	// order of nameKey; the comment one character over its bound (listCut).
	add := func(kind engine.Kind, name, comment string, container bool) {
		if len(out.Objects) == engine.ListPage {
			out.More = true
			return
		}
		o := engine.Object{Ref: engine.Ref{Path: append(engine.Path(nil), parent...), Kind: kind, Name: name}, Container: container}
		o.Comment, o.CommentCut = cutText(comment, engine.ListComment)
		out.Objects = append(out.Objects, o)
	}
	// Each statement runs as a structure read's does (eachRead): within the
	// lock limit, and refused with engine.CodeLocked past it.
	err := s.withConn(ctx, func(p *pinned) error {
		if len(parent) == 0 {
			if !wants(kinds, engine.KindDatabase) {
				return nil
			}
			// SCHEMATA lists the databases the user has some right in, or
			// all of them with SHOW DATABASES ("Information Schema
			// SCHEMATA Table").
			// A sign-in bound to a list of databases lists only those
			// (listedOnly).
			only, onlyArgs := s.listedOnly("SCHEMA_NAME")
			return p.eachRead(ctx, `SELECT SCHEMA_NAME FROM information_schema.SCHEMATA
				WHERE SCHEMA_NAME NOT IN (?, ?, ?, ?) AND `+nameKey("SCHEMA_NAME")+` > ?`+only+`
				ORDER BY `+nameKey("SCHEMA_NAME")+` LIMIT `+pageCut, append(append(append([]any(nil), systemSchemas...), afterKey(after)), onlyArgs...),
				func(rows *sql.Rows) error {
					var name string
					if err := rows.Scan(&name); err != nil {
						return err
					}
					add(engine.KindDatabase, name, "", true)
					return nil
				})
		}
		exists, err := s.schemaExists(ctx, p, parent[0])
		if err != nil {
			return err
		}
		if !exists {
			return notFound("there is no database %s", parent[0])
		}
		routine, err := routineType(kinds)
		if err != nil {
			return err
		}
		if routine != "" {
			// "Information Schema ROUTINES Table": the routines the user
			// has some right on.
			return p.eachRead(ctx, `SELECT ROUTINE_NAME, LEFT(ROUTINE_COMMENT, `+listCut+`) FROM information_schema.ROUTINES
				WHERE `+sameName("ROUTINE_SCHEMA")+` AND ROUTINE_TYPE = ? AND `+nameKey("ROUTINE_NAME")+` > ?
				ORDER BY `+nameKey("ROUTINE_NAME")+` LIMIT `+pageCut, []any{parent[0], parent[0], routine, afterKey(after)},
				func(rows *sql.Rows) error {
					var name, comment string
					if err := rows.Scan(&name, &comment); err != nil {
						return err
					}
					add(engine.Kind(strings.ToLower(routine)), name, comment, false)
					return nil
				})
		}
		types, some := tableTypes(kinds)
		if !some {
			return nil
		}
		return p.eachRead(ctx, `SELECT TABLE_NAME, TABLE_TYPE, LEFT(TABLE_COMMENT, `+listCut+`) FROM information_schema.TABLES
			WHERE `+sameName("TABLE_SCHEMA")+types+` AND `+nameKey("TABLE_NAME")+` > ?
			ORDER BY `+nameKey("TABLE_NAME")+` LIMIT `+pageCut, []any{parent[0], parent[0], afterKey(after)},
			func(rows *sql.Rows) error {
				var name, kind, comment string
				if err := rows.Scan(&name, &kind, &comment); err != nil {
					return err
				}
				k := kindOf(kind)
				if k == engine.KindView {
					comment = ""
				}
				add(k, name, comment, false)
				return nil
			})
	})
	if err != nil {
		return engine.Listing{}, err
	}
	return out, nil
}

func wants(kinds []engine.Kind, kind engine.Kind) bool {
	if len(kinds) == 0 {
		return true
	}
	for _, k := range kinds {
		if k == kind {
			return true
		}
	}
	return false
}

// kindOf reads TABLES.TABLE_TYPE: BASE TABLE, VIEW, SYSTEM VIEW, SEQUENCE,
// SYSTEM VERSIONED, TEMPORARY ("Information Schema TABLES Table", MariaDB).
func kindOf(tableType string) engine.Kind {
	switch tableType {
	case "VIEW", "SYSTEM VIEW":
		return engine.KindView
	case "SEQUENCE":
		return engine.KindSequence
	default:
		return engine.KindTable
	}
}

// relation is a described relation with what the driver needs to read it.
type relation struct {
	engine.Relation
	// dataTypes holds COLUMNS.DATA_TYPE of each column, in lower case.
	dataTypes map[string]string
}

func (s *session) Describe(ctx context.Context, ref engine.Ref) (engine.Relation, error) {
	// The sign-in's list of databases (listed.go).
	if err := s.settings.listed.CheckRef(ref); err != nil {
		return engine.Relation{}, err
	}
	ctx, done := s.bind(ctx)
	defer done()
	var rel relation
	err := s.withConn(ctx, func(p *pinned) error {
		var err error
		if rel, err = s.describe(ctx, p, ref); err != nil || !s.features.Has(engine.DataChange) {
			return err
		}
		_, err = s.editIn(ctx, p, &rel)
		return err
	})
	return rel.Relation, err
}

func (s *session) describe(ctx context.Context, p *pinned, ref engine.Ref) (relation, error) {
	var rel relation
	if len(ref.Path) != 1 {
		return rel, notFound("%s is not inside a database", ref.Name)
	}
	db := ref.Path[0]
	var tableType string
	found, err := p.read(ctx, `SELECT TABLE_TYPE, LEFT(TABLE_COMMENT, `+textCut+`) FROM information_schema.TABLES
		WHERE `+sameName("TABLE_SCHEMA")+` AND `+sameName("TABLE_NAME"),
		[]any{db, db, ref.Name, ref.Name}, &tableType, &rel.Comment)
	if err != nil {
		return rel, err
	}
	if !found {
		return rel, notFound("there is no table or view %s", ref.Name)
	}
	kind := kindOf(tableType)
	if kind == engine.KindView {
		// A view's TABLE_COMMENT is the word VIEW, not a comment.
		rel.Comment = ""
	}
	rel.Comment = bound(rel.Comment)
	rel.Ref = engine.Ref{Path: append(engine.Path(nil), ref.Path...), Kind: kind, Name: ref.Name}
	rel.dataTypes = make(map[string]string)

	// "Information Schema COLUMNS Table". COLUMN_TYPE is the type as the
	// engine writes it; COLUMN_DEFAULT is the default as stored (MariaDB
	// quotes a literal since 10.2.7, MySQL does not); GENERATION_EXPRESSION
	// is a generated column's expression, and EXTRA says whether its values
	// are stored (STORED GENERATED, MariaDB's PERSISTENT GENERATED) and
	// whether the engine numbers the column (auto_increment). The texts are
	// bounded by engine.ColumnText and flagged; COLUMN_TYPE is read whole
	// (maxText). CHARACTER_SET_NAME and COLLATION_NAME are names, bounded by
	// the engine at 32 and 64 characters ("Information Schema
	// CHARACTER_SETS", "COLLATIONS").
	//
	// The number of columns is bounded by the engine: at most 4096 per table,
	// and fewer where the row or the table's definition does not fit ("MariaDB
	// Server Limitations": "Maximum number of columns in a table is 4096");
	// InnoDB, the default storage engine, takes at most 1017 ("InnoDB
	// Limitations": "InnoDB tables can have a maximum of 1,017 columns").
	at := make(map[string]int)
	err = p.eachRead(ctx, `SELECT COLUMN_NAME, COLUMN_TYPE, DATA_TYPE, IS_NULLABLE, LEFT(COLUMN_DEFAULT, `+columnCut+`), EXTRA,
			LEFT(GENERATION_EXPRESSION, `+columnCut+`), LEFT(COLUMN_COMMENT, `+columnCut+`),
			COALESCE(COLLATION_NAME, ''), COALESCE(CHARACTER_SET_NAME, '')
		FROM information_schema.COLUMNS
		WHERE `+sameName("TABLE_SCHEMA")+` AND `+sameName("TABLE_NAME")+`
		ORDER BY ORDINAL_POSITION`, []any{db, db, ref.Name, ref.Name},
		func(rows *sql.Rows) error {
			var (
				col                       engine.Column
				dataType, nullable, extra string
				def, expression           sql.NullString
			)
			if err := rows.Scan(&col.Name, &col.Type, &dataType, &nullable, &def, &extra, &expression, &col.Comment,
				&col.Collation, &col.Charset); err != nil {
				return err
			}
			dataType = strings.ToLower(dataType)
			col.Nullable = nullable == "YES"
			col.Generated = expression.String != "" || generatedExtra(extra)
			if def.Valid && !col.Generated {
				d, cut := cutText(def.String, engine.ColumnText)
				col.Default, col.DefaultCut = &d, cut
			}
			if expression.String != "" {
				e, cut := cutText(expression.String, engine.ColumnText)
				col.Expression, col.ExpressionCut = &e, cut
			}
			upper := strings.ToUpper(extra)
			col.Stored = strings.Contains(upper, "STORED GENERATED") || strings.Contains(upper, "PERSISTENT GENERATED")
			if strings.Contains(upper, "AUTO_INCREMENT") {
				col.Identity = engine.IdentityAuto
			}
			col.Class = classOf(dataType)
			if col.Class == engine.ClassEnum || col.Class == engine.ClassSet {
				col.Choices = choices(col.Type)
				if len(col.Choices) > engine.MaxChoices {
					col.Choices, col.ChoicesCut = col.Choices[:engine.MaxChoices], true
				}
			}
			col.Type, col.TypeCut = cutText(col.Type, engine.ColumnText)
			col.Comment, col.CommentCut = cutText(col.Comment, engine.ColumnText)
			col.Keys = []engine.ColumnKey{}
			at[col.Name] = len(rel.Columns)
			rel.Columns = append(rel.Columns, col)
			rel.dataTypes[col.Name] = dataType
			return nil
		})
	if err != nil {
		return rel, err
	}
	// The keys each column takes part in: "Information Schema
	// KEY_COLUMN_USAGE Table" lists the columns of every primary key
	// (CONSTRAINT_NAME PRIMARY), unique key and foreign key (with
	// REFERENCED_TABLE_NAME) of the table; at most maxColumnKeys and one more
	// for each column, the primary key first, then the unique keys, then the
	// foreign keys, each by name.
	err = p.eachRead(ctx, `SELECT COLUMN_NAME, CONSTRAINT_NAME, REFERENCED_TABLE_SCHEMA, REFERENCED_TABLE_NAME, REFERENCED_COLUMN_NAME
		FROM (SELECT k.COLUMN_NAME, k.CONSTRAINT_NAME, k.REFERENCED_TABLE_SCHEMA, k.REFERENCED_TABLE_NAME, k.REFERENCED_COLUMN_NAME,
		        ROW_NUMBER() OVER (PARTITION BY k.COLUMN_NAME ORDER BY
		          CASE WHEN k.CONSTRAINT_NAME = 'PRIMARY' THEN 0 WHEN k.REFERENCED_TABLE_NAME IS NULL THEN 1 ELSE 2 END,
		          CAST(k.CONSTRAINT_NAME AS BINARY)) AS n
		      FROM information_schema.KEY_COLUMN_USAGE k
		      WHERE `+sameName("k.TABLE_SCHEMA")+` AND `+sameName("k.TABLE_NAME")+`) x
		WHERE n <= ? ORDER BY COLUMN_NAME, n`, []any{db, db, ref.Name, ref.Name, maxColumnKeys + 1},
		func(rows *sql.Rows) error {
			var (
				name, constraint      string
				schema, table, target sql.NullString
			)
			if err := rows.Scan(&name, &constraint, &schema, &table, &target); err != nil {
				return err
			}
			i, ok := at[name]
			if !ok {
				return nil
			}
			c := &rel.Columns[i]
			if len(c.Keys) == maxColumnKeys {
				c.KeysCut = true
				return nil
			}
			k := engine.ColumnKey{Kind: engine.KeyUnique, Constraint: constraint}
			switch {
			case table.Valid:
				k.Kind = engine.KeyForeign
				k.Target = &engine.Ref{Path: engine.Path{schema.String}, Kind: engine.KindTable, Name: table.String}
				k.TargetColumn = target.String
			case constraint == "PRIMARY":
				k.Kind = engine.KeyPrimary
			}
			c.Keys = append(c.Keys, k)
			return nil
		})
	if err != nil {
		return rel, err
	}
	if len(rel.Columns) == 0 {
		// The table vanished between the two questions, or the user may
		// see the table and none of its columns.
		return rel, notFound("there is no table or view %s", ref.Name)
	}
	for i := range rel.Columns {
		rel.Columns[i].Filters = filtersOf(rel, rel.Columns[i].Name)
		_, err := ordered(rel, rel.Columns[i].Name)
		rel.Columns[i].Sortable = err == nil
	}
	if kind == engine.KindView {
		rel.Caution, err = s.viewCaution(ctx, p, db, ref.Name)
		return rel, err
	}

	// The key: the primary key, or else the unique index with the fewest
	// columns none of which may be NULL. An index on a prefix of a column
	// (SUB_PART) or on an expression (no COLUMN_NAME, MySQL) does not tell
	// rows apart by their values and is not taken. "Information Schema
	// STATISTICS Table".
	type index struct {
		columns []string
		usable  bool
	}
	indexes := make(map[string]*index)
	var order []string
	err = p.eachRead(ctx, `SELECT INDEX_NAME, NON_UNIQUE, COLUMN_NAME, SUB_PART, NULLABLE
		FROM information_schema.STATISTICS
		WHERE `+sameName("TABLE_SCHEMA")+` AND `+sameName("TABLE_NAME")+`
		ORDER BY INDEX_NAME, SEQ_IN_INDEX`, []any{db, db, ref.Name, ref.Name},
		func(rows *sql.Rows) error {
			var (
				name, nullable string
				nonUnique      int
				column         sql.NullString
				subPart        sql.NullInt64
			)
			if err := rows.Scan(&name, &nonUnique, &column, &subPart, &nullable); err != nil {
				return err
			}
			ix, ok := indexes[name]
			if !ok {
				ix = &index{usable: nonUnique == 0}
				indexes[name] = ix
				order = append(order, name)
			}
			if !column.Valid || subPart.Valid || nullable == "YES" {
				ix.usable = false
			}
			ix.columns = append(ix.columns, column.String)
			return nil
		})
	if err != nil {
		return rel, err
	}
	if ix, ok := indexes["PRIMARY"]; ok && ix.usable {
		rel.Key = ix.columns
		return rel, nil
	}
	for _, name := range order {
		ix := indexes[name]
		if ix.usable && (rel.Key == nil || len(ix.columns) < len(rel.Key)) {
			rel.Key = ix.columns
		}
	}
	return rel, nil
}

// generatedExtra reads COLUMNS.EXTRA: "VIRTUAL GENERATED", "STORED GENERATED"
// and MariaDB's "PERSISTENT GENERATED" mark a computed column, "ROW START" and
// "ROW END" the period columns of a system-versioned table. MySQL's
// "DEFAULT_GENERATED" only marks a default given as an expression.
func generatedExtra(extra string) bool {
	e := strings.ToUpper(extra)
	return strings.Contains(e, "VIRTUAL GENERATED") || strings.Contains(e, "STORED GENERATED") ||
		strings.Contains(e, "PERSISTENT GENERATED") || strings.Contains(e, "ROW START") || strings.Contains(e, "ROW END")
}

// classOf picks the grid's cell from COLUMNS.DATA_TYPE ("Data Types", both
// manuals).
func classOf(dataType string) engine.TypeClass {
	switch dataType {
	case "tinyint":
		// BOOLEAN is a synonym for TINYINT(1), and the display width is
		// all that tells them apart. The column still holds any number from
		// -128 to 127, and the engine does not know it is meant as a truth
		// value: it is shown and edited as the integer it is.
		return engine.ClassInteger
	case "smallint", "mediumint", "int", "integer", "bigint":
		return engine.ClassInteger
	case "decimal", "numeric", "dec", "fixed":
		return engine.ClassDecimal
	case "float", "double", "real", "double precision":
		return engine.ClassFloat
	case "date":
		return engine.ClassDate
	case "time":
		return engine.ClassTime
	case "datetime":
		return engine.ClassDateTime
	case "timestamp":
		// Stored as an instant and shown in the connection's time zone
		// ("TIMESTAMP", both manuals).
		return engine.ClassDateTimeZone
	case "char", "varchar", "tinytext", "text", "mediumtext", "longtext":
		// MariaDB's JSON is LONGTEXT under another name and is listed as
		// such; it is shown as the text it is.
		return engine.ClassText
	case "binary", "varbinary", "tinyblob", "blob", "mediumblob", "longblob":
		return engine.ClassBinary
	case "json":
		return engine.ClassJSON
	case "uuid":
		return engine.ClassUUID
	case "enum":
		return engine.ClassEnum
	case "set":
		return engine.ClassSet
	}
	// BIT, YEAR, spatial types, INET4, INET6, VECTOR and anything newer are
	// shown as the engine renders them and not edited in the cell.
	return engine.ClassOther
}

// choices reads the values out of an ENUM or SET type as COLUMN_TYPE writes
// it, enum('a','b') for example. A quote inside a value is written twice.
func choices(columnType string) []string {
	open := strings.IndexByte(columnType, '(')
	if open < 0 {
		return nil
	}
	var out []string
	var cur strings.Builder
	in := false
	t := columnType[open+1:]
	for i := 0; i < len(t); i++ {
		c := t[i]
		switch {
		case !in && c == '\'':
			in = true
			cur.Reset()
		case in && c == '\'' && i+1 < len(t) && t[i+1] == '\'':
			cur.WriteByte('\'')
			i++
		case in && c == '\'':
			in = false
			out = append(out, cur.String())
		case in:
			cur.WriteByte(c)
		}
	}
	return out
}

// An Activity.ID names one statement, never only its connection: the third
// review's M1 listed a SLEEP, let it end, and the stop of its ID then ended the
// UPDATE the same connection had started since.
//
// On MariaDB the ID is the connection's number and the statement's query id,
// "<connection>-<query id>". The query id is the server's own number for each
// statement, counted up for the whole server (QUERY_ID of "Information Schema
// PROCESSLIST Table"), and KILL QUERY ID ends the statement with that number
// and no other ("KILL", MariaDB). KILL QUERY ID looks at the query id alone and
// finds a connection that has gone idle after the statement, whose last query
// id stays in place, and a connection part of the ID that is not the
// statement's own does not matter to it (the fourth review's L5). So Stop first
// looks the statement up in the process list: the connection and the query id
// both, on a connection that is not idle (COMMAND not Sleep or Daemon). What
// is not there is not found, and nothing is sent. Between that look and the
// KILL the statement may end: the server then finds no statement with the
// number and refuses it with ER_NO_SUCH_QUERY ("Unknown query id"), which Stop
// gives as not found as well, or finds the connection idle with its last query
// id, where a KILL QUERY has no effect on the connection's next statement
// (guard.end; checked on the lab's 11.8). The query id is counted from 1 again
// when the server restarts, so an ID kept over a restart may name another
// statement of a connection with the same number; the process list's look
// narrows that to a statement of that connection with that same count.
// Inside a stored routine every statement the routine runs has a
// query id of its own (checked on the lab's 11.8): the ID listed for a CALL
// names the routine's statement running at the time of the list, and once
// that one has ended the ID is not found; a new list names the next one.
//
// MySQL has no query id in its process list and no KILL QUERY ID ("KILL",
// MySQL). There the ID is the connection's number and the second the
// statement started, "<connection>-<second>", and Stop ends the connection's
// statement only if one that started in the same second (one second either
// side) is running: two statements of one connection that start within the
// same second cannot be told apart, and a statement that starts between the
// check and the KILL QUERY can still be ended. Not run: the lab has no MySQL.
//
// The bounds of the texts are stated at maxText.

// activityID writes an Activity.ID.
func activityID(conn, statement uint64) string {
	return strconv.FormatUint(conn, 10) + "-" + strconv.FormatUint(statement, 10)
}

// parseActivityID reads an Activity.ID strictly: two numbers as activityID
// writes them, nothing else.
func parseActivityID(id string) (conn, statement uint64, ok bool) {
	if len(id) > 41 {
		return 0, 0, false
	}
	a, b, found := strings.Cut(id, "-")
	if !found {
		return 0, 0, false
	}
	conn, err1 := strconv.ParseUint(a, 10, 64)
	statement, err2 := strconv.ParseUint(b, 10, 64)
	if err1 != nil || err2 != nil || conn == 0 || activityID(conn, statement) != id {
		return 0, 0, false
	}
	return conn, statement, true
}

func (s *session) Activity(ctx context.Context) (engine.Running, error) {
	ctx, done := s.bind(ctx)
	defer done()
	// "Information Schema PROCESSLIST Table": without the PROCESS right a
	// user sees only their own threads. The start is worked out on the
	// server, from its clock and the statement's running time: @@timestamp
	// (the time this statement started, in seconds since 1970 with
	// microseconds, whatever the time zone; "timestamp", server system
	// variables) less TIME_MS (milliseconds, three decimals) on MariaDB;
	// UNIX_TIMESTAMP() less TIME (whole seconds) on MySQL. The statement's text
	// is cut on the server to one character over engine.ActivityText; the
	// process list holds the whole text (INFO, "Information Schema
	// PROCESSLIST Table"). At most maxActivity statements and one more are
	// asked for, the longest running first.
	// A sign-in bound to a list of databases is shown the statements whose
	// default database is listed, or that have none (listedOnly).
	listed, listedArgs := s.listedOrNone()
	query := `SELECT ID, QUERY_ID, COALESCE(USER, ''), COALESCE(DB, ''), COALESCE(LEFT(INFO, ` + activityCut + `), ''),
			CAST(@@timestamp * 1000000 AS SIGNED) - CAST(TIME_MS * 1000 AS SIGNED)
		FROM information_schema.PROCESSLIST
		WHERE COMMAND NOT IN ('Sleep', 'Daemon') AND ID <> CONNECTION_ID()` + listed + `
		ORDER BY 6, ID LIMIT ` + strconv.Itoa(maxActivity+1)
	if !s.mariadb {
		query = `SELECT ID, UNIX_TIMESTAMP() - TIME, COALESCE(USER, ''), COALESCE(DB, ''), COALESCE(LEFT(INFO, ` + activityCut + `), ''),
			(UNIX_TIMESTAMP() - TIME) * 1000000
		FROM information_schema.PROCESSLIST
		WHERE COMMAND NOT IN ('Sleep', 'Daemon') AND ID <> CONNECTION_ID()` + listed + `
		ORDER BY 6, ID LIMIT ` + strconv.Itoa(maxActivity+1)
	}
	own := make(map[uint64]bool)
	s.mu.Lock()
	for _, k := range s.ids {
		own[k.id] = true
	}
	for c := range s.consoles {
		own[c.id] = true
	}
	s.mu.Unlock()

	var out []engine.Activity
	more := false
	err := s.withConn(ctx, func(p *pinned) error {
		return p.each(ctx, query, listedArgs,
			func(rows *sql.Rows) error {
				var (
					a              engine.Activity
					conn, stmt     uint64
					micros         int64
					user, db, text string
				)
				if err := rows.Scan(&conn, &stmt, &user, &db, &text, &micros); err != nil {
					return err
				}
				if len(out) == maxActivity {
					more = true
					return nil
				}
				a.ID = activityID(conn, stmt)
				a.User, a.Container = bound(user), bound(db)
				a.Statement, a.StatementCut = cutText(text, engine.ActivityText)
				// To the millisecond: the server's clock is read anew for
				// every list, and the microseconds wander by one or two.
				a.Since = time.UnixMilli(micros / 1000)
				a.Own = own[conn] && user == s.server.User
				out = append(out, a)
				return nil
			})
	})
	if err != nil {
		return engine.Running{}, err
	}
	// A statement listed before keeps the start it was first listed with.
	s.mu.Lock()
	since := make(map[string]time.Time, len(out))
	for i := range out {
		if first, ok := s.since[out[i].ID]; ok {
			out[i].Since = first
		}
		since[out[i].ID] = out[i].Since
	}
	s.since = since
	s.mu.Unlock()
	return engine.Running{Entries: out, More: more}, nil
}

func (s *session) Stop(ctx context.Context, id string) error {
	ctx, done := s.bind(ctx)
	defer done()
	conn, stmt, ok := parseActivityID(id)
	if !ok {
		return notFound("there is no running statement %s", bound(id))
	}
	if err := ctx.Err(); err != nil {
		return s.wrap(ctx, err)
	}
	// Stop is a piece of work of the budget, as every call (pin).
	if err := s.settings.budget.Take(ctx); err != nil {
		return s.wrap(ctx, err)
	}
	// KILL QUERY ends the statement and leaves the connection and its
	// transaction to their owner. A user may stop their own threads; others'
	// need the CONNECTION ADMIN or SUPER right ("KILL", both manuals).
	//
	// A sign-in bound to a list of databases stops only what Activity shows
	// it (listedOrNone): a statement whose default database is outside the
	// list is not found.
	var err error
	listed, listedArgs := s.listedOrNone()
	if s.mariadb {
		var running bool
		err = s.control.QueryRowContext(ctx, `SELECT COUNT(*) > 0 FROM information_schema.PROCESSLIST
			WHERE ID = ? AND QUERY_ID = ? AND COMMAND NOT IN ('Sleep', 'Daemon')`+listed,
			append([]any{conn, stmt}, listedArgs...)...).Scan(&running)
		if err == nil && !running {
			return notFound("there is no running statement %s", id)
		}
		if err == nil {
			_, err = s.control.ExecContext(ctx, "KILL QUERY ID "+strconv.FormatUint(stmt, 10))
		}
	} else {
		var running bool
		err = s.control.QueryRowContext(ctx, `SELECT COUNT(*) > 0 FROM information_schema.PROCESSLIST
			WHERE ID = ? AND COMMAND = 'Query' AND ABS(UNIX_TIMESTAMP() - TIME - ?) <= 1`+listed,
			append([]any{conn, stmt}, listedArgs...)...).Scan(&running)
		if err == nil && !running {
			return notFound("there is no running statement %s", id)
		}
		if err == nil {
			_, err = s.control.ExecContext(ctx, "KILL QUERY "+strconv.FormatUint(conn, 10))
		}
	}
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return s.wrap(ctx, err)
		}
		if code := errorNumber(err); code == errUnknownQuery || code == errUnknownThread {
			return notFound("there is no running statement %s", id)
		}
		return s.wrap(nil, err)
	}
	return nil
}

// Close ends life first: every call that runs then ends, its guard stopping its
// statement on the server (watch). The pool's Close waits for the statements
// that have started to finish ("DB.Close", database/sql), which the guards'
// KILL QUERY, sent over control, brings about; control is closed last.
func (s *session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.end()
	consoles := make([]*console, 0, len(s.consoles))
	for c := range s.consoles {
		consoles = append(consoles, c)
	}
	s.mu.Unlock()

	for _, c := range consoles {
		_ = c.Close()
	}
	_ = s.db.Close()
	_ = s.control.Close()
	return nil
}

// afterKey is the bytes of a listing's after for its parameter: never nil, which
// the library would send as NULL, after which no name comes.
func afterKey(after string) []byte { return append(make([]byte, 0, len(after)), after...) }
