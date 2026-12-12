package postgres

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/CelikBros/celikdbmanager/internal/budget"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// console is one connection of the person's own. Statements are sent one at a
// time, exactly as written, with the extended query protocol ("Message Flow",
// "Extended Query"): Parse, Bind without parameters, Describe, Execute, Sync.
// There the server refuses a text that holds more than one command (a syntax
// error, "cannot insert multiple commands into a prepared statement"; checked on
// the lab's 17.12), so a text is never run as two statements, whatever the
// driver's reading of it was.
type console struct {
	s    *session
	conn *pgconn.PgConn

	// run guards the connection: one statement at a time.
	run sync.Mutex

	mu      sync.Mutex
	notices messages
	closed  bool
	// known is how the connection reads a text and whether a transaction is
	// open, as last seen. The connection's own record of the server's
	// reports may change while a statement runs, so Split and InTransaction
	// read this copy, which is taken only while run is held.
	known known

	// The person's statement as Activity and Stop see it (activity.go):
	// seq counts the statements sent, running is true from just before one
	// is sent until the server has answered its end, and stamp is the start
	// the activity list first gave the running one (stamped); text is the
	// text of the one sent last.
	stampMu sync.Mutex
	seq     uint64
	running bool
	stamped bool
	stamp   int64
	text    string
}

// known is what the console last saw of the connection's state.
type known struct {
	reading reading
	tx      byte
	// lost says that the connection has ended, by any path: a statement's
	// time limit or the person's stop given up on, Place's bound, the
	// server ending the session (idle_in_transaction_session_timeout,
	// pg_terminate_backend), a broken network. The server rolls back what
	// the connection held when it ends.
	lost bool
}

// errConsoleLost is every answer of a console whose connection has ended.
var errConsoleLost = &engine.Error{Code: engine.CodeConnectionLost, Message: "the console's connection is closed", Position: -1}

func (s *session) Console(ctx context.Context, scope engine.Path) (engine.Console, error) {
	// The console is made under the session's life (bind); once handed out
	// it is closed by Close, as every console of the session.
	ctx, done := s.bind(ctx)
	defer done()
	if len(scope) > 2 {
		return nil, notFound("there is no container inside the schema %s", scope[1])
	}
	// A console's connection belongs to its scope's database, and its
	// statements reach that database only ("Connection Strings", libpq,
	// dbname: a connection is to one database; a statement cannot name an
	// object of another, "Managing Databases": "a client connection to the
	// server can only access the data in a single database"). So the
	// sign-in's list holds by refusing a scope outside it here; what the
	// person writes is never parsed.
	if err := s.settings.listed.Check(s.database(scope)); err != nil {
		return nil, err
	}
	if len(scope) == 2 {
		if err := placeable(s.server.Version, scope[1]); err != nil {
			return nil, err
		}
	}
	cfg, err := s.settings.connConfig(s.database(scope), s.application)
	if err != nil {
		return nil, err
	}
	s.watchClient(&cfg.Config)
	// Under a budget of connections the console holds a place of its own
	// for as long as its connection stands (count ties it to the
	// connection), waiting for one at most the budget's wait. What holds it
	// is said with the console's transaction state.
	place, err := s.settings.budget.Enter(ctx, engine.DetailConsole)
	if err != nil {
		return nil, s.wrap(ctx, err)
	}
	opened := false
	defer func() {
		if !opened {
			place.Leave()
		}
	}()
	// A sign-in that refuses privileged users connects a console only to a
	// database whose pool was made, and so asked (privilegedThere), under the
	// console's own place (budget.Within); a refused console leaves its place
	// (above) and no connection.
	if s.settings.refuse {
		if _, err := s.pool(budget.Within(ctx, place), s.database(scope)); err != nil {
			return nil, err
		}
	}
	// The defaults the session would start with are read on a connection of
	// the pool, under the console's own place (budget.Within), so that the
	// read needs no place of its own beside it.
	if err := s.defaultsReportable(budget.Within(ctx, place), s.database(scope)); err != nil {
		return nil, err
	}
	s.settings.count(&cfg.Config, place)
	// A console sends and reads UTF-8, as every connection of the driver
	// does (fill): neither a default of the database or the role nor a
	// reload makes a console read the person's text in another encoding
	// (checked on the lab's 17.12, TestTheClientEncodingIsAlwaysUTF8, and on
	// a private cluster, TestAReloadDoesNotChangeTheReading). From a
	// SQL_ASCII database the server converts nothing but checks that what it
	// sends is valid in the client's encoding ("Character Set Support",
	// SQL_ASCII; pg_server_to_any in src/backend/utils/mb/mbutils.c): a value
	// that is not UTF-8 ends the statement with "invalid byte sequence"
	// (22021), and the grid reads such a value as bytes instead (Read). The
	// person may still change client_encoding with SET; Next then delivers
	// every value as binary, with a message that says why (encodingNote).
	c := &console{s: s}
	cfg.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) {
		c.mu.Lock()
		c.notices.add(noticeText(n))
		c.mu.Unlock()
	}
	conn, err := pgconn.ConnectConfig(ctx, &cfg.Config)
	if err != nil {
		return nil, s.wrap(ctx, err)
	}
	c.conn = conn
	fail := func(err error) (engine.Console, error) {
		_ = conn.Close(context.Background())
		return nil, s.wrap(ctx, err)
	}
	if len(scope) == 2 {
		// The schema becomes the place unqualified names are looked up in:
		// "Schemas", section "The Schema Search Path".
		res := conn.ExecParams(ctx, searchPathText,
			[][]byte{[]byte(quote(scope[1]))}, nil, nil, nil).Read()
		if res.Err != nil {
			return fail(res.Err)
		}
	}
	// standard_conforming_strings is held at its present value as a setting
	// of this session. A value set in the session outranks the configuration
	// file ("Setting Parameters": a value set with SET or set_config holds
	// for the session; the configuration file is read again on a reload),
	// so an administrator who changes the setting in the file and reloads
	// does not change how this console's text is read (checked on a
	// private cluster in the lab, TestAReloadDoesNotChangeTheReading).
	// RESET, RESET ALL and DISCARD ALL give the setting back to the file's
	// value; the server reports the new value, Run reads the next statement
	// by it, and from then on a reload reaches the session again, within the
	// window Run describes.
	res := conn.ExecParams(ctx, holdStringsText, nil, nil, nil, nil).Read()
	if res.Err != nil {
		return fail(res.Err)
	}
	c.note()
	// Said from the state the console last saw (note), never by asking the
	// connection, which a statement may be using.
	place.Describe(func() string {
		if c.InTransaction() {
			return engine.DetailConsoleTransaction
		}
		return engine.DetailConsole
	})

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = conn.Close(context.Background())
		return nil, errClosed
	}
	s.consoles[c] = struct{}{}
	s.mu.Unlock()
	opened = true
	return c, nil
}

// note copies the connection's state into known. It is called only while
// nothing reads from the connection: under run, or before the console is
// handed out.
func (c *console) note() known {
	// The server reports standard_conforming_strings and client_encoding
	// whenever they change ("Message Flow", "Asynchronous Operations":
	// ParameterStatus). With standard_conforming_strings off, a backslash
	// escapes inside a plain string ("String Constants").
	k := known{
		reading: reading{
			backslashes: c.conn.ParameterStatus("standard_conforming_strings") != "on",
			foreign:     c.conn.ParameterStatus("client_encoding") != "UTF8",
		},
		tx:   c.conn.TxStatus(),
		lost: c.conn.IsClosed(),
	}
	c.mu.Lock()
	c.known = k
	c.mu.Unlock()
	return k
}

// Split reads the script under the settings the console last saw. It never
// touches the connection, so it may be called while a statement runs; Run reads
// each statement again under the settings of that moment, and that is what
// binds.
func (c *console) Split(script string) ([]engine.Statement, error) {
	c.mu.Lock()
	r := c.known.reading
	c.mu.Unlock()
	out := split(script, r)
	for i := range out {
		out[i].Effect = c.s.wrote.Class(out[i].Text, out[i].Effect)
	}
	return out, nil
}

func (c *console) InTransaction() bool {
	// 'I' is idle; 'T' is inside a transaction, 'E' inside a failed one:
	// "Message Formats", ReadyForQuery.
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.known.tx != 'I' && !c.known.lost && !c.closed
}

// takeNotices returns the notices that arrived since the last were taken.
func (c *console) takeNotices() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.notices.take()
}

// lastNotices returns the notices that arrived since the last were taken, with
// one last message that says how many of the statement's were left out, and
// starts the count again for the next statement.
func (c *console) lastNotices() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.notices.take()
	if c.notices.left > 0 {
		out = append(out, fmt.Sprintf("%d more messages of the engine were left out", c.notices.left))
	}
	c.notices = messages{}
	return out
}

// noticeText writes a notice with its detail and hint, each on a line of its
// own, as the engine's own client shows them ("Message Fields": S, M, D, H).
func noticeText(n *pgconn.Notice) string {
	text := n.Severity + ": " + n.Message
	if n.Detail != "" {
		text += "\nDETAIL: " + n.Detail
	}
	if n.Hint != "" {
		text += "\nHINT: " + n.Hint
	}
	return text
}

// Bounds on the engine's messages kept for one statement: a statement may raise
// a notice for every row it touches.
const (
	maxMessages     = 100
	maxMessageBytes = 64 << 10
)

// messages are the engine's messages for one statement: the first maxMessages,
// together at most maxMessageBytes long, a message that would pass that length
// cut to what is left, and a count of those left out. The bounds hold for the
// whole statement, also when its messages are taken in parts.
type messages struct {
	kept  []string
	count int
	bytes int
	left  int
}

func (m *messages) add(text string) {
	if m.count >= maxMessages || m.bytes >= maxMessageBytes {
		m.left++
		return
	}
	text = cut(text, maxMessageBytes-m.bytes)
	m.kept = append(m.kept, text)
	m.count++
	m.bytes += len(text)
}

// take returns the messages kept since the last were taken.
func (m *messages) take() []string {
	out := m.kept
	m.kept = nil
	return out
}

func rejected(format string, args ...any) error {
	return &engine.Error{Code: engine.CodeStatement, Message: bound(fmt.Sprintf(format, args...)), Position: -1}
}

// effectNames name the classes in the driver's messages.
var effectNames = map[engine.Effect]string{
	engine.EffectUnknown:     "a statement whose effect cannot be told",
	engine.EffectRead:        "a read",
	engine.EffectWrite:       "a change of rows chosen by a condition",
	engine.EffectStructure:   "a change of structure",
	engine.EffectDestructive: "a destructive statement",
	engine.EffectTransaction: "a transaction statement",
	engine.EffectSession:     "a change of the connection's settings",
}

// check reads a statement's text again under the connection's settings of the
// moment and says why it must not be sent, if it must not.
func check(stmt engine.Statement, r reading) error {
	_, err := checkWith(stmt, r, nil)
	return err
}

// checkWith is check with the texts the session remembers as reads that wrote
// (engine.Wrote), which Split classes unknown; it returns the statement as
// read now.
func checkWith(stmt engine.Statement, r reading, wrote *engine.Wrote) (statement, error) {
	sts := statements(stmt.Text, r)
	if len(sts) == 1 {
		sts[0].Effect = wrote.Class(sts[0].Text, sts[0].Effect)
	}
	err := checkRead(stmt, sts)
	if err != nil {
		return statement{}, err
	}
	return sts[0], nil
}

func checkRead(stmt engine.Statement, sts []statement) error {
	if len(sts) != 1 || sts[0].Offset != 0 || sts[0].Text != stmt.Text {
		return rejected("nothing was run: under the connection's present settings the text does not read as " +
			"exactly one statement. If a setting that changes how SQL text is read (standard_conforming_strings, " +
			"client_encoding) was changed after the script was checked, by a statement or by a reload of the " +
			"server's configuration, run the rest of the script again")
	}
	st := sts[0]
	if st.Effect != stmt.Effect {
		return rejected("nothing was run: under the connection's present settings this statement reads as %s, "+
			"not as %s as it was checked. A setting that changes how SQL text is read (standard_conforming_strings, "+
			"client_encoding) was changed after the script was checked, by a statement or by a reload of the "+
			"server's configuration; run the rest of the script again",
			effectNames[st.Effect], effectNames[stmt.Effect])
	}
	if strings.IndexByte(stmt.Text, 0) >= 0 {
		return rejected("nothing was run: the statement holds a NUL character, which the engine does not take in a statement")
	}
	for _, t := range st.tokens {
		if t.kind == tokParam {
			return rejected("nothing was run: the statement holds a parameter (%s), and the console sends no parameter values",
				stmt.Text[t.start:t.end])
		}
	}
	// COPY ... FROM STDIN waits for data from the client and COPY ... TO
	// STDOUT sends its rows as copy data, not as a result ("COPY",
	// "Message Flow", "COPY Operations"); the console does neither. Sent
	// with the extended protocol, COPY FROM STDIN would wait until the time
	// limit and cost the connection (checked on the lab's 17.12).
	if isWord(st.tokens[0], "COPY") {
		for _, t := range st.tokens {
			if isWord(t, "STDIN") || isWord(t, "STDOUT") {
				return rejected("nothing was run: COPY to or from the client (STDIN, STDOUT) is not offered in the console")
			}
		}
	}
	return nil
}

// roundTrip is Run's round trip before a statement (see Run): outside a
// transaction it sets the engine's own time limit, inside one it is a lone
// Sync. The caller holds c.run.
//
// The SET is a statement, and runs under the time limit in force, which may
// be the person's own: after the person's SET statement_timeout = 1, its
// timer can fire after the SET has done its work and before the server
// disarms it, and the server raises the cancel at its next read, the person's
// statement, which then fails without having run (TestTheRoundTripUnderATiny
// TimeLimit, once in 3,000 on the lab's 17.12 on 5 December 2026: the
// server's log has the error with no statement). So the SET is followed by a
// lone Sync (idleSync), on which such a cancel is raised instead; outside a
// transaction it changes nothing. A lone Sync before the SET takes a cancel
// that the previous statement's own limit left the same way. A SET that the
// limit stopped while it ran is asked once more: nothing was changed.
func (c *console) roundTrip(ctx context.Context, limits engine.Limits) error {
	if c.conn.TxStatus() == 'I' && limits.Timeout > 0 {
		if err := c.idleSync(ctx); err != nil {
			return err
		}
		ms := (limits.Timeout + 2*time.Second).Milliseconds()
		var err error
		for range 2 {
			_, err = c.conn.Exec(ctx, timeoutText(ms)).ReadAll()
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "57014" || ctx.Err() != nil || c.conn.TxStatus() != 'I' {
				break
			}
		}
		if err != nil {
			return err
		}
		return c.idleSync(ctx)
	}
	return syncRoundTrip(ctx, c.conn)
}

// idleSync is a lone Sync outside a transaction (syncRoundTrip). An error that
// answers it is a cancel left by a statement before it (query_canceled,
// 57014); outside a transaction it fails nothing, and is passed over while
// the connection is kept and stays outside a transaction.
func (c *console) idleSync(ctx context.Context) error {
	err := syncRoundTrip(ctx, c.conn)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "57014" && !c.conn.IsClosed() && c.conn.TxStatus() == 'I' && ctx.Err() == nil {
		return nil
	}
	return err
}

func (c *console) Run(ctx context.Context, stmt engine.Statement, limits engine.Limits) (engine.Outcome, error) {
	c.run.Lock()
	if c.conn.IsClosed() {
		c.note()
		c.run.Unlock()
		return nil, errConsoleLost
	}
	parent := ctx
	ctx, cancel := withLimit(ctx, limits)
	fail := func(err error) (engine.Outcome, error) {
		cancel()
		c.note()
		c.run.Unlock()
		return nil, err
	}

	// First a round trip to the server, and only then the settings are noted
	// and the text read again. A backend applies a reload of the
	// configuration file only when the next message arrives, before it reads
	// that message ("Server Signaling Functions", pg_reload_conf; the main
	// loop of src/backend/tcop/postgres.c), and reports a changed
	// standard_conforming_strings or client_encoding before its next
	// ReadyForQuery ("Asynchronous Operations", ParameterStatus). Without the
	// round trip, the driver's record of the settings could predate a reload
	// that the statement itself would be read under (the second review's H2
	// changed every row that way, on a private cluster in the lab).
	//
	// The round trip is the engine's own time limit outside a transaction
	// (it stands behind the tool's, a little later, for the case that the
	// tool cannot ask the server to stop; inside a transaction the setting
	// would be undone by a rollback and refused after an error), and
	// otherwise a lone Sync of the extended protocol (syncRoundTrip): the
	// server answers it with ReadyForQuery and starts no statement for it,
	// so it is taken in a failed transaction too and changes nothing there
	// (TestTheRoundTripChangesNoTransaction), and it arms no time limit. The
	// round trip was a query that held only a comment (the library's Ping)
	// until the flaky TestHTinyTimeLimitsInATransaction showed what that
	// cost: the empty query is a statement, and under the person's
	// statement_timeout of 1 ms its timer could fire after the server had
	// answered it and before the timer was disarmed; the server then raised
	// the cancel at its next read, and the person's next statement failed
	// with "canceling statement due to statement timeout" without having run
	// (the lab's log at 2026-12-04 17:11:55: the error with no statement).
	// TestTheRoundTripStartsNoStatement holds roundTrip to that.
	//
	// What remains is the time between the round trip's answer and the
	// moment the server reads the statement: a reload signalled then is
	// applied before the statement is read, and the check has not seen it.
	// It is accepted because the two settings that change the reading are
	// held above the configuration file: client_encoding is sent at
	// start-up (fill) and standard_conforming_strings is set for the session
	// when the console opens (Console), so a reload changes neither, unless
	// the person has given one back to the file with RESET, RESET ALL or
	// DISCARD ALL and an administrator changes it in the file and reloads in
	// that same moment.
	if err := c.roundTrip(ctx, limits); err != nil {
		return fail(c.s.wrap(ctx, err))
	}
	k := c.note()
	st, err := checkWith(stmt, k.reading, &c.s.wrote)
	if err != nil {
		return fail(err)
	}
	idle := k.tx == 'I'
	c.lastNotices()

	o := &outcome{c: c, parent: parent, ctx: ctx, cancel: cancel, limits: limits, started: time.Now(),
		encoding: c.conn.ParameterStatus("client_encoding"), server: c.conn.ParameterStatus("server_encoding"), text: stmt.Text}
	// Only a statement that reads, outside a transaction, is stopped at the
	// row limit. Anything else runs to its end, because stopping it would
	// undo what it did.
	o.stopAtLimit = idle && stmt.Effect == engine.EffectRead
	if idle && readOnlyRun(st) {
		// A read outside the person's transaction runs inside a read-only
		// transaction of the console's own (readOnlyRun), ended when the
		// statement has ended (endReadOnly).
		if _, err := c.conn.Exec(ctx, beginReadOnlyText).ReadAll(); err != nil {
			if c.conn.TxStatus() != 'I' && !c.conn.IsClosed() {
				_ = c.conn.Close(context.Background())
			}
			return fail(c.s.wrap(ctx, err))
		}
		o.readOnly = true
	}
	c.started(stmt.Text)
	o.reader = send(ctx, c.conn, stmt.Text)
	return o, nil
}

// readOnlyRun reports whether a statement the person sends outside a
// transaction of their own runs inside a read-only transaction of the
// console's. The rule it keeps, for every statement this driver classes a
// read or a change of the session: such a statement either runs in that
// transaction, or cannot evaluate an expression or run a query, or is not
// classed so and asks. A statement may call a function, or read a view whose
// rules or functions act, that another account wrote (engine.Wrote): the
// driver does not look into a function the person or anyone wrote (acting),
// so the server is made to refuse what writes. Kind by kind (classify.go):
//
//   - SELECT, VALUES, TABLE, WITH that changes no data, a query in
//     parentheses, EXPLAIN without ANALYZE (the planner may still evaluate a
//     function it may fold): classed a read, run in the transaction.
//   - the same made a change of the session by a call of set_config or of an
//     advisory lock (calls), whatever their first token, a parenthesis or
//     EXPLAIN included: run in the transaction. Every statement classed a
//     change of the session is run so but those whose first word is one of
//     the kinds below that evaluate no expression: a form this list does not
//     know is wrapped, not let out. A cursor declared WITH HOLD,
//     whose query the server runs whole when the transaction that declared it
//     ends ("DECLARE": "the rows represented by a held cursor are copied into
//     a temporary file or memory area"): run in the transaction.
//   - DECLARE without HOLD: the server refuses it outside a transaction
//     ("DECLARE CURSOR can only be used in transaction blocks"); FETCH and
//     MOVE outside a transaction reach only a held cursor, whose rows were
//     made in the read-only transaction that declared it; CLOSE: no
//     expression.
//   - SET, SET LOCAL, RESET, SET ROLE, SET SESSION AUTHORIZATION, SET
//     TRANSACTION, SET CONSTRAINTS: the value is a constant, a name or a list
//     of them ("SET": "value: New value of parameter. Values can be specified
//     as string constants, identifiers, numbers, or comma-separated lists of
//     these"), and no expression is evaluated. SET CONSTRAINTS outside a
//     transaction changes nothing ("SET CONSTRAINTS": it works on the current
//     transaction only).
//   - SHOW: the value of a setting.
//   - LISTEN, UNLISTEN, DEALLOCATE, DISCARD PLANS and SEQUENCES: no
//     expression.
//   - DO, CALL, PREPARE, EXECUTE, COPY, EXPLAIN ANALYZE and every other
//     statement: classed unknown, asked.
//
// "BEGIN" with READ ONLY, "SET TRANSACTION": "When a transaction is
// read-only, the following SQL commands are disallowed: INSERT, UPDATE,
// DELETE, MERGE, and COPY FROM if the table they would write to is not a
// temporary table; all CREATE, ALTER, and DROP commands; COMMENT, GRANT,
// REVOKE, TRUNCATE; and EXPLAIN ANALYZE and EXECUTE if the command they would
// execute is among those listed. This is a high-level notion of read-only
// that does not prevent all writes to disk." The server answers what it
// refuses with SQLSTATE 25006, read_only_sql_transaction ("PostgreSQL Error
// Codes"), raised before the change is made. Run on the lab's 16.15, 17.12
// and 18.7 on a private cluster (TestAReadThatWritesIsAsked), from inside a
// function the statement calls: refused, and nothing changed, a write to a
// table, also from a function SECURITY DEFINER and from a view whose function
// writes, nextval of a sequence, GRANT, a write through a foreign table
// (postgres_fdw), and a row lock (SELECT ... FOR UPDATE, refused itself); let
// through, known, a write to a temporary table, NOTIFY, an advisory lock,
// COPY ... TO a file of the server, a write over another connection (dblink),
// and a read of a foreign table whose remote view writes (the remote
// transaction postgres_fdw opens is not read-only, as the dblink
// connection's is not). What a function does outside the database (a
// program, a signal to another backend) is let through as well; not run.
// The query in parentheses with an advisory lock beside a writing function
// (TestAQueryInParenthesesThatWritesIsAsked) is run on 16 and 17.
//
// The statement is the first query of the transaction, so the read-only mode
// cannot be undone by it ("SET TRANSACTION": transaction_read_only "cannot
// be changed after the first query"). Inside a transaction of the person's
// own nothing changes: the statement runs in it as written.
func readOnlyRun(st statement) bool {
	switch st.Effect {
	case engine.EffectRead:
		return true
	case engine.EffectSession:
		if len(st.tokens) == 0 {
			return false
		}
		switch first := st.tokens[0]; {
		case isWord(first, "SET"), isWord(first, "RESET"), isWord(first, "LISTEN"), isWord(first, "UNLISTEN"),
			isWord(first, "DEALLOCATE"), isWord(first, "DISCARD"), isWord(first, "FETCH"), isWord(first, "MOVE"),
			isWord(first, "CLOSE"):
			return false
		case isWord(first, "DECLARE"):
			for i := 1; i+1 < len(st.tokens); i++ {
				if isWord(st.tokens[i], "FOR") {
					break
				}
				if isWord(st.tokens[i], "WITH") && isWord(st.tokens[i+1], "HOLD") {
					return true
				}
			}
			return false
		}
		return true
	}
	return false
}

// endReadOnly ends the console's read-only transaction once the statement has
// ended: with COMMIT when it ended well, so that what a read-only
// transaction lets through stands as it would have without it, and with
// ROLLBACK otherwise. A connection that cannot be brought back outside a
// transaction is given up: the person never sits in the console's own.
func (o *outcome) endReadOnly(err error) error {
	conn := o.c.conn
	if conn.IsClosed() {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err == nil && conn.TxStatus() == 'T' {
		if _, cerr := conn.Exec(ctx, commitText).ReadAll(); cerr != nil {
			err = cerr
		}
	}
	if conn.TxStatus() != 'I' {
		_, _ = conn.Exec(ctx, rollbackText).ReadAll()
	}
	if conn.TxStatus() != 'I' {
		_ = conn.Close(context.Background())
	}
	return err
}

// send sends one statement with the extended query protocol, without
// parameters, every result column as text.
func send(ctx context.Context, conn *pgconn.PgConn, text string) *pgconn.ResultReader {
	return conn.ExecParams(ctx, text, nil, nil, nil, nil)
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
	// wait for it. If its outcome is not closed within five seconds (an
	// outcome left open and unread, the fifth review's L2), the connection is
	// given up under it: its socket is closed, and the outcome's next read
	// fails. The server rolls an open transaction back when the connection
	// ends.
	locked := c.run.TryLock()
	if !locked {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = c.conn.CancelRequest(ctx)
		cancel()
		for deadline := time.Now().Add(5 * time.Second); !locked && time.Now().Before(deadline); {
			time.Sleep(20 * time.Millisecond)
			locked = c.run.TryLock()
		}
		if !locked {
			_ = c.conn.Conn().Close()
			return nil
		}
	}
	defer c.run.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return c.conn.Close(ctx)
}

// outcome is what one statement produced.
type outcome struct {
	c           *console
	parent, ctx context.Context
	cancel      context.CancelFunc
	limits      engine.Limits
	started     time.Time
	reader      *pgconn.ResultReader
	served      bool // the statement's one result has been handed out
	rows        *consoleRows
	stopAtLimit bool
	stopped     bool // the driver itself stopped the statement at the row limit
	// readOnly: the statement runs inside the console's own read-only
	// transaction (readOnlyRun).
	readOnly bool
	done     bool
	// encoding is the client_encoding the server reported before the
	// statement was sent (encodingNote).
	encoding string
	hadRows  bool // the statement's result carried rows
	// late are the notices that arrived after the statement's result was
	// handed out (while its rows were read, or before its error), and err
	// the statement's error: both are handed out by Next after the result,
	// the notices first.
	late []string
	err  error
	// text is the statement as it was sent: the server's position of an
	// error counts its characters (inStatement), in the database's encoding,
	// server.
	text   string
	server string
}

// fail maps the end of a statement to the contract's error.
func (o *outcome) fail(err error) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if o.readOnly && errors.As(err, &pgErr) && pgErr.Code == "25006" {
		// The server refused the statement in the console's read-only
		// transaction (readOnlyRun): nothing was changed, and the text asks
		// from now on.
		o.c.s.wrote.Add(o.text)
		return engine.ReadWrote(bound(pgErr.Message), pgErr.Code)
	}
	wrapped := o.c.s.wrap(o.ctx, err)
	var e *engine.Error
	if errors.As(wrapped, &e) && errors.As(err, &pgErr) {
		e.Position = inStatement(o.text, pgErr.Position, o.server, o.encoding)
	}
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
	if errors.As(wrapped, &e) && e.State == "08P01" && !o.c.conn.IsClosed() {
		// A protocol violation the server reports for the statement
		// (parameters it expected and did not receive) leaves the
		// connection in place: the statement was refused, the connection
		// is not lost.
		e.Code = engine.CodeStatement
	}
	return wrapped
}

func (o *outcome) Next(context.Context) (engine.Result, error) {
	if o.done {
		// Notices that came after the result was handed out come as a result
		// of their own, which carries nothing else; then the statement's
		// error, if it ended with one.
		if len(o.late) > 0 {
			late := o.late
			o.late = nil
			return engine.Result{Affected: -1, Messages: late}, nil
		}
		if err := o.err; err != nil {
			o.err = nil
			return engine.Result{}, err
		}
		return engine.Result{}, io.EOF
	}
	if o.rows != nil {
		if err := o.rows.Close(); err != nil {
			return engine.Result{}, err
		}
		o.rows = nil
	}
	// A statement sent with the extended protocol has exactly one result.
	if o.served {
		o.err = o.finish()
		return o.Next(context.Background())
	}
	o.served = true
	reader := o.reader
	fields := reader.FieldDescriptions()
	if len(fields) == 0 {
		tag, err := reader.Close()
		if err != nil {
			// The notices raised before the error come first.
			o.err = o.finish()
			return o.Next(context.Background())
		}
		// The statement has ended: every notice of it is in.
		return engine.Result{Affected: affected(tag), Messages: o.c.lastNotices()}, nil
	}

	types := pgtype.NewMap()
	columns := make([]engine.Column, len(fields))
	binary := make([]bool, len(fields))
	foreign := o.encoding != "UTF8"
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
	o.hadRows = true
	o.rows = &consoleRows{o: o, reader: reader, columns: columns, binary: binary, foreign: foreign, maxRows: maxRows, maxCell: maxCell}
	msgs := o.c.takeNotices()
	if foreign {
		msgs = append(msgs, encodingNote(o.encoding))
	}
	return engine.Result{Rows: o.rows, Affected: -1, Messages: msgs}, nil
}

// encodingNote says why a result's values come as bytes. The server converts
// every text it sends into the session's client_encoding ("Character Set
// Support", "Automatic Character Set Conversion Between Server and Client"),
// which the person may change with SET, RESET or set_config although every
// connection starts in UTF8 (fill). The bytes of another encoding can read as
// valid UTF-8 and still be another text (the fourth review's M4: under LATIN1,
// 'Ã©' arrives as the bytes of "é"), so while the server reported anything but
// UTF8 before the statement, no value of it is shown as text.
func encodingNote(encoding string) string {
	return bound(fmt.Sprintf("the session's client_encoding is %s; values are shown as bytes until it is UTF8 again", encoding))
}

// lateEncodingNote says that the encoding changed while the statement ran. The
// server reports a change of client_encoding with ParameterStatus only when the
// statement has ended ("Message Flow", "Asynchronous Operations";
// ReportChangedGUCOptions runs before ReadyForQuery in
// src/backend/tcop/postgres.c), after its rows have been sent and shown: a
// statement that changes the encoding itself (set_config in a query, a
// function that sets it) may have sent rows in the new encoding that were
// read as UTF-8.
func lateEncodingNote(encoding string) string {
	return bound(fmt.Sprintf("the session's client_encoding became %s while the statement ran; values of the statement "+
		"that were shown as text may have been sent in that encoding and be wrong. Values are shown as bytes until it is UTF8 again",
		encoding))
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
	_, err := o.reader.Close()
	// The server has answered the statement's end (ReadyForQuery): nothing
	// of it runs any more, and nothing else is sent before this.
	o.c.ended()
	if err != nil && o.stopped {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "57014" {
			err = nil
		}
	}
	if o.readOnly {
		err = o.endReadOnly(err)
	}
	// The error is classed while the request's context still says why the
	// statement ended; only then is the context given up.
	err = o.fail(err)
	o.cancel()
	o.c.note()
	o.late = o.c.lastNotices()
	if now := o.c.conn.ParameterStatus("client_encoding"); o.hadRows && o.encoding == "UTF8" && now != "UTF8" {
		o.late = append(o.late, lateEncodingNote(now))
	}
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
	foreign bool // the values are not in UTF-8 (encodingNote)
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
		r.cut()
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
		case r.foreign:
			r.current[i] = engine.Value{Binary: true, Size: int64(len(b))}
		default:
			// With client_encoding UTF8 the server sends valid UTF-8, also
			// from a SQL_ASCII database (Console); the check stays, so that
			// nothing that is not UTF-8 is ever shown as text.
			full, ok := utf8Text(string(b), false)
			if !ok {
				r.current[i] = engine.Value{Binary: true, Size: int64(len(b))}
				continue
			}
			text := cut(full, r.maxCell)
			r.current[i] = engine.Value{Text: text, Size: int64(len(b)), Truncated: len(text) < len(b)}
		}
	}
	return true
}

// cut ends the result where the caller stops taking rows while more are there:
// at the row limit, or when the rows are closed before it. A statement that may
// be stopped (a read, outside a transaction) is asked to stop ("Canceling
// Requests in Progress"), so the rows it has not sent never travel; any other
// is read to its end, because stopping it would undo what it did.
func (r *consoleRows) cut() {
	r.more = true
	if r.o.stopAtLimit && !r.o.stopped {
		r.o.stopped = true
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = r.o.c.conn.CancelRequest(ctx)
		cancel()
	}
	r.end()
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
	if !r.closed && !r.more && r.err == nil && r.reader.NextRow() {
		// The caller stops before the end: as at the row limit.
		r.cut()
	}
	r.end()
	return r.err
}

// syncRoundTrip sends a lone Sync and reads the server's ReadyForQuery ("Message
// Flow", "Extended Query": Sync; the backend's main loop answers it by
// finishing a transaction command only where one was started, and starts none:
// src/backend/tcop/postgres.c, PqMsg_Sync). Before that ReadyForQuery the
// server applies a pending reload and reports the settings that changed
// (ParameterStatus), as it does for any message.
//
// A Sync itself fails in no way but the end of the connection. An error that
// answers it was raised while the server waited for or took the message: the
// time limit (statement_timeout) of the statement before it fired after that
// statement had done its work and before the server disarmed it, and the
// server raised the cancel at its next read (ProcessClientReadInterrupt and
// ProcessInterrupts, src/backend/tcop/postgres.c: a statement timeout is
// raised also while a command is read). The error stands: inside a
// transaction the server has marked the transaction failed.
//
// After such an error the server may owe one more ReadyForQuery, or none: when
// the cancel was raised before it read the Sync, it sends the error and a
// ReadyForQuery of its own and then answers the Sync with another; when it was
// raised while the Sync was being taken, the error and one ReadyForQuery are
// all. Both happened on the lab (17.12): waiting for a second ReadyForQuery
// that never came held a test for two hours on 5 December 2026. The library
// takes the first ReadyForQuery as the Sync's answer, and the two cases cannot
// be told apart by what has come. So the driver then sends a marker, a Close
// of a prepared statement no one made and a Sync, and reads up to the answer
// of the marker: whatever came before it (an owed ReadyForQuery) is passed
// over. Closing a name that does not exist is no error ("Message Flow",
// "Extended Query": "It is not an error to issue Close against a nonexistent
// statement or portal name"), and the server answers it with CloseComplete;
// if it answers with an error instead, that error and its ReadyForQuery end
// the marker as well. The reading has a deadline of its own (markerWait);
// past it, or on any other answer, the connection cannot be trusted to answer
// in step and is given up.
func syncRoundTrip(ctx context.Context, conn *pgconn.PgConn) error {
	p := conn.StartPipeline(ctx)
	err := p.Sync()
	if closeErr := p.Close(); err == nil {
		err = closeErr
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && !resync(ctx, conn) {
		_ = conn.Close(context.Background())
	}
	return err
}

// markerName is the prepared statement the marker closes; the driver never
// prepares a statement of that name.
const markerName = "cdm_resync_marker"

// markerWait bounds the reading of the marker's answer.
var markerWait = 10 * time.Second

// resyncs counts the markers sent and the ReadyForQuery messages the server
// owed before their answers, for the lab test that shows both cases.
var resyncs struct{ sent, owed atomic.Int64 }

// resync sends the marker (see syncRoundTrip) and reads up to its answer. It
// reports whether the connection is in step again.
func resync(ctx context.Context, conn *pgconn.PgConn) bool {
	ctx, cancel := context.WithTimeout(ctx, markerWait)
	defer cancel()
	resyncs.sent.Add(1)
	f := conn.Frontend()
	f.SendClose(&pgproto3.Close{ObjectType: 'S', Name: markerName})
	f.SendSync(&pgproto3.Sync{})
	if err := f.Flush(); err != nil {
		return false
	}
	answered := false
	for {
		msg, err := conn.ReceiveMessage(ctx)
		if err != nil {
			return false
		}
		switch msg.(type) {
		case *pgproto3.CloseComplete, *pgproto3.ErrorResponse:
			answered = true
		case *pgproto3.ReadyForQuery:
			if answered {
				return true
			}
			// The ReadyForQuery the server owed for the Sync.
			resyncs.owed.Add(1)
		case *pgproto3.ParameterStatus, *pgproto3.NoticeResponse, *pgproto3.NotificationResponse:
		default:
			return false
		}
	}
}
