package mariadb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/budget"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// console is one connection of the person's own, taken out of the session's
// pool for good and closed, never given back, when the console ends: the
// person's variables, settings, temporary tables and locks die with it.
// Statements are sent one at a time, exactly as written, with the text
// protocol ("COM_QUERY", client/server protocol); the library has
// multi-statements off, so the server refuses a text with two statements.
//
// Every statement of this engine that changes structure commits an open
// transaction first ("Implicit Commits", MariaDB; "Statements That Cause an
// Implicit Commit", MySQL). Nothing here depends on it yet; InTransaction
// reports what the server says after each statement.
type console struct {
	s *session
	p *pinned

	// run guards the connection: one statement at a time.
	run sync.Mutex

	mu sync.Mutex
	id uint64
	// mode is how the connection reads a text, as last seen: its sql_mode,
	// its character set and its default database. Split reads by it; Run
	// reads them again before every statement.
	mode    mode
	inTx    bool
	closed  bool
	broken  bool
	current *outcome
	// results is the connection's character_set_results as last seen
	// (unconverted).
	results sql.NullString
}

func (s *session) Console(ctx context.Context, scope engine.Path) (engine.Console, error) {
	// The sign-in's list of databases (listed.go).
	if err := s.settings.listed.CheckPath(scope); err != nil {
		return nil, err
	}
	// The console is made under the session's life (bind); once handed out
	// it is closed by Close, as every console of the session.
	ctx, done := s.bind(ctx)
	defer done()
	if len(scope) > 1 {
		return nil, notFound("there is no container inside the database %s", scope[0])
	}
	// Under a budget of connections the console holds a place of its own
	// for as long as its connection stands (tied to it below), waiting for
	// one at most the budget's wait; the connection it takes is the place's
	// (budget.Within).
	place, err := s.settings.budget.Enter(ctx, engine.DetailConsole)
	if err != nil {
		return nil, s.wrap(ctx, err)
	}
	p, err := s.pin(budget.Within(ctx, place))
	if err != nil {
		place.Leave()
		return nil, err
	}
	p.meter.conn.Tie(place)
	c := &console{s: s, p: p, id: p.id, mode: modeOf("")}
	place.Describe(func() string {
		if c.InTransaction() {
			return engine.DetailConsoleTransaction
		}
		return engine.DetailConsole
	})
	fail := func(err error) (engine.Console, error) {
		c.discard()
		return nil, err
	}
	if len(scope) == 1 {
		// USE makes the database the default for unqualified names
		// ("USE", both manuals). An unknown database is ER_BAD_DB_ERROR.
		if err := p.each(ctx, "USE "+quote(scope[0]), nil, ignoreRows); err != nil {
			return fail(err)
		}
	}
	if _, _, err := c.refresh(ctx, engine.EffectSession, ""); err != nil {
		return fail(err)
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return fail(errSessionClosed)
	}
	s.consoles[c] = struct{}{}
	s.mu.Unlock()
	return c, nil
}

func ignoreRows(*sql.Rows) error { return nil }

// discard closes the console's connection without giving it back to the pool.
func (c *console) discard() {
	c.s.forget(c.p.conn)
	// A function given to Raw that answers driver.ErrBadConn makes the pool
	// close the connection instead of keeping it ("Conn.Raw", database/sql).
	_ = c.p.conn.Raw(func(any) error { return driver.ErrBadConn })
	_ = c.p.conn.Close()
}

// Split reads the script under the settings the console last saw. It never
// touches the connection, so it may be called while a statement runs; Run reads
// each statement again under the settings of that moment, and that is what
// binds.
func (c *console) Split(script string) ([]engine.Statement, error) {
	c.mu.Lock()
	m := c.mode
	c.mu.Unlock()
	out, err := splitScript(script, m)
	for i := range out {
		out[i].Effect = c.s.wrote.Class(out[i].Text, out[i].Effect)
	}
	return out, err
}

// InTransaction says what the server held after the console's last statement
// or question. Once the connection is lost (lose) it is false: the server ends
// a connection's transaction with the connection.
func (c *console) InTransaction() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.inTx && !c.broken && !c.closed
}

// errConsoleLost is every call's answer once the console's connection is lost
// or closed.
var errConsoleLost = &engine.Error{Code: engine.CodeConnectionLost, Message: "the console's connection is closed", Position: -1}

// alive says whether the console's connection is still open, as the library
// knows it: the library marks a connection closed when a read or a write on it
// fails, or when its context ends during a statement ("context support" in its
// README), and database/sql closes a Conn whose driver answered ErrBadConn
// ("Conn.Raw": ErrConnDone once closed).
func (p *pinned) alive() bool {
	open := true
	if err := p.conn.Raw(func(dc any) error {
		if v, ok := dc.(driver.Validator); ok && !v.IsValid() {
			open = false
		}
		return nil
	}); err != nil {
		open = false
	}
	return open
}

// lose gives the console's connection up: from now on every call answers
// errConsoleLost and InTransaction is false. The connection is closed at once,
// so that the server ends what it held then, and not later; what the console
// says is then what the server holds. It is called with c.run held, when the
// connection did not answer or the driver's own question about it failed.
func (c *console) lose() {
	c.mu.Lock()
	c.broken = true
	c.inTx = false
	c.mu.Unlock()
	c.discard()
}

// failed is what a call answers when its question failed with err: err, and
// the connection is given up when the library has closed it.
func (c *console) failed(err error) error {
	if !c.p.alive() {
		c.lose()
	}
	return err
}

// refresh asks the server, after a statement, what the statement left behind:
// the rows it changed, its warnings, the connection's sql_mode and character
// set (a statement may have changed them, and Split reads by them) and whether
// a transaction is open.
//
// MariaDB says the last in @@in_transaction ("Server System Variables",
// in_transaction): 1 after BEGIN, 0 after COMMIT or ROLLBACK, and 1 once a
// statement under autocommit=0 has touched a table (checked on the lab's 11.8).
// MySQL has no such variable, and the library does not expose the server's
// "in transaction" status flag; for MySQL the console keeps its own account,
// which errs towards "open": see account.
//
// Reading these is a statement of its own, so afterwards ROW_COUNT() and
// FOUND_ROWS() describe it and not the person's statement. The list of warnings
// survives it: a SELECT that reads no table does not clear it (checked on the
// lab's 11.8).
func (c *console) refresh(ctx context.Context, effect engine.Effect, text string) (int64, []string, error) {
	query := c.refreshText()
	var (
		affected, warnings, flag, autocommit int64
		sqlMode, charset                     string
		database, results                    sql.NullString
	)
	read := func() error {
		found, err := c.p.one(ctx, query, nil, &affected, &warnings, &sqlMode, &charset, &database, &flag, &results, &autocommit)
		if err == nil && !found {
			err = &engine.Error{Code: engine.CodeEngine, Message: "the server did not say what the statement left behind", Position: -1}
		}
		return err
	}
	err := read()
	if isNumber(err, errQueryInterrupted) {
		// A kill meant for the statement before arrived after it ended.
		err = read()
	}
	if err != nil {
		return -1, nil, err
	}
	var kept messages
	if warnings > 0 {
		// At most maxMessages are asked for. The server itself keeps at most
		// max_error_count of them (64 by default), while @@warning_count
		// counts them all ("SHOW WARNINGS", "max_error_count"); those the
		// server or the bound left out are counted in one last message.
		err = c.p.each(ctx, c.warningsText(), nil, func(rows *sql.Rows) error {
			var level, message string
			var code int64
			if err := rows.Scan(&level, &code, &message); err != nil {
				return err
			}
			kept.add(fmt.Sprintf("%s %d: %s", level, code, message))
			return nil
		})
		if err != nil {
			return -1, nil, err
		}
		kept.left += int(warnings) - kept.seen
		// A statement that reads no table and raises no warning leaves the
		// list of the statement before it in place (checked on the lab's
		// 11.8). A query over a derived table empties it, so that the next
		// statement's warnings are its own.
		if err := c.p.each(ctx, c.clearText(), nil, ignoreRows); err != nil {
			return -1, nil, err
		}
	}
	c.mu.Lock()
	c.mode = modeOf(sqlMode).withCharset(charset).inDatabase(database.String)
	c.results = results
	if c.s.mariadb {
		c.inTx = flag != 0
	} else {
		c.inTx = c.account(effect, text, flag == 0)
	}
	c.mu.Unlock()
	return affected, kept.take(), nil
}

// Bounds on the engine's messages kept for one statement: a statement may raise
// a warning for every row it touches.
const (
	maxMessages     = 100
	maxMessageBytes = 64 << 10
)

// messages are the engine's messages for one statement: the first maxMessages,
// together at most maxMessageBytes long, a message that would pass that length
// cut to what is left, and a count of those left out.
type messages struct {
	kept  []string
	bytes int
	seen  int
	left  int
}

func (m *messages) add(text string) {
	m.seen++
	if len(m.kept) >= maxMessages || m.bytes >= maxMessageBytes {
		m.left++
		return
	}
	text = cut(text, maxMessageBytes-m.bytes)
	m.kept = append(m.kept, text)
	m.bytes += len(text)
}

// take returns the messages kept, with one last message that says how many
// were left out.
func (m *messages) take() []string {
	out := m.kept
	if m.left > 0 {
		out = append(out, fmt.Sprintf("%d more messages of the engine were left out", m.left))
	}
	return out
}

// account is MySQL's transaction state as the console can know it without the
// server's word (untested: the lab has no MySQL). COMMIT and ROLLBACK end a
// transaction; everything that may open one, or that the console cannot tell
// about, counts as opening one, and with autocommit off any statement may. A
// structure change commits implicitly but is not counted as ending one, so the
// account may say "open" too long, never "closed" too early.
func (c *console) account(effect engine.Effect, text string, autocommitOff bool) bool {
	words := strings.Fields(strings.ToUpper(text))
	if effect == engine.EffectTransaction && len(words) > 0 && (words[0] == "COMMIT" || words[0] == "ROLLBACK") {
		for _, w := range words {
			if w == "TO" {
				return true
			}
		}
		return false
	}
	return c.inTx || autocommitOff || effect == engine.EffectTransaction || effect == engine.EffectUnknown
}

// reading asks the server how the connection reads a text now: its sql_mode,
// its character set and its default database ("Server System Variables":
// sql_mode, character_set_client; "DATABASE"), the engine's own time limit as
// the connection has it now (max_statement_time, MariaDB, in seconds;
// max_execution_time, MySQL, in milliseconds), and the character set the
// values will be sent in (character_set_results, unconverted). It is one round
// trip before every statement. The texts are readingText's (owntexts.go).
func (c *console) reading(ctx context.Context) (mode, string, error) {
	var (
		sqlMode, charset, limit string
		database, results       sql.NullString
	)
	found, err := c.p.one(ctx, c.readingText(false), nil, &sqlMode, &charset, &database, &limit, &results)
	if isNumber(err, errStatementTimeout) && c.s.mariadb {
		// The person's own max_statement_time stopped the question: it is
		// asked again without it, and the limit is set again (limit "").
		found, err = c.p.one(ctx, c.readingText(true), nil, &sqlMode, &charset, &database, &limit, &results)
		limit = ""
	}
	if err == nil && !found {
		err = &engine.Error{Code: engine.CodeEngine, Message: "the server did not say how the connection reads a text", Position: -1}
	}
	if err != nil {
		return mode{}, "", c.s.wrap(ctx, err)
	}
	m := modeOf(sqlMode).withCharset(charset).inDatabase(database.String)
	c.mu.Lock()
	c.mode = m
	c.results = results
	c.mu.Unlock()
	return m, limit, nil
}

// unconverted says whether values sent under a character_set_results may be
// anything but utf8mb4, the encoding every text of the tool rests on. The
// server converts every value it sends into character_set_results ("Server
// System Variables", character_set_results; "Setting Character Sets and
// Collations", both manuals), which the person may change with SET NAMES,
// SET CHARACTER SET or SET character_set_results although the connection
// starts in utf8mb4 (open). The bytes of another set can read as valid UTF-8
// and still be another text (the fourth review's M4: under latin1, 'Ã©' arrives
// as the bytes of "é").
//
// NULL and binary mean that the server converts nothing: every value is sent
// in the character set of its own column or expression ("character_set_results":
// "If set to NULL, no conversion is performed"; with binary the result's
// metadata names the binary set, 63). The library does not say which set a
// result column has, so under NULL a column of latin1 and a column of utf8mb4
// cannot be told apart, and no value is shown as text; under binary the
// library reports the columns as binary already. utf8mb3 (also spelled utf8)
// counts as another set: the server sends a character it cannot hold, any
// outside the Basic Multilingual Plane, as "?", which is a changed text and
// not the stored one.
func unconverted(results sql.NullString) bool {
	return !results.Valid || !strings.EqualFold(results.String, "utf8mb4")
}

// resultsNote says why a result's values come as bytes.
func resultsNote(results sql.NullString) string {
	name := "NULL"
	if results.Valid {
		name = results.String
	}
	return bound(fmt.Sprintf("the session's character_set_results is %s; values are shown as bytes until it is utf8mb4 again", name))
}

// lateResultsNote says that character_set_results changed while the statement
// ran (a stored routine may set it): the rows already shown were read as
// utf8mb4 and may have been sent in the new set. The settings are read only
// between statements, so it is said after the rows.
func lateResultsNote(results sql.NullString) string {
	name := "NULL"
	if results.Valid {
		name = results.String
	}
	return bound(fmt.Sprintf("the session's character_set_results became %s while the statement ran; values of the statement "+
		"that were shown as text may have been sent in that set and be wrong. Values are shown as bytes until it is utf8mb4 again", name))
}

// serverLimit returns the statement that sets the engine's own time limit to
// want, or "" when the connection has that limit already. MariaDB's
// max_statement_time is in seconds with a fraction and ends any statement;
// MySQL's max_execution_time is in milliseconds and ends SELECT only ("Server
// System Variables", both manuals). Zero is no limit.
func (c *console) serverLimit(want time.Duration, now string) string {
	if c.s.mariadb {
		if have, err := strconv.ParseFloat(now, 64); err == nil && math.Abs(have-want.Seconds()) < 0.0005 {
			return ""
		}
		return "SET SESSION max_statement_time = " + strconv.FormatFloat(want.Seconds(), 'f', 3, 64)
	}
	if have, err := strconv.ParseInt(now, 10, 64); err == nil && have == want.Milliseconds() {
		return ""
	}
	return "SET SESSION max_execution_time = " + strconv.FormatInt(want.Milliseconds(), 10)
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
// moment, as one statement, and says why it must not be sent, if it must not.
// That the server runs at most one statement of the text is the server's own
// doing: the library has multi-statements off, and the server refuses a text
// with two (TestTwoStatementsInOneTextAreRefused). Here the text must read as
// one run of tokens from its first byte to its last, of the class stated. A
// text that holds a semicolon outside a routine's body is unknown both when it
// is split and here, and the server refuses it.
func check(stmt engine.Statement, m mode) error {
	_, err := checkWith(stmt, m, nil)
	return err
}

// checkWith is check with the texts the session remembers as reads that wrote
// (engine.Wrote), which Split classes unknown; it returns the statement's
// tokens.
func checkWith(stmt engine.Statement, m mode, wrote *engine.Wrote) ([]token, error) {
	tokens := whole(stmt.Text, m)
	if len(tokens) == 0 || tokens[0].start != 0 || tokens[len(tokens)-1].end != len(stmt.Text) {
		return nil, rejected("nothing was run: under the connection's present settings the text does not read as " +
			"one statement from its first character to its last. If a setting that changes how SQL text is read " +
			"(sql_mode, the character set, the default database) was changed after the script was checked, run the rest of the script again")
	}
	if e := wrote.Class(stmt.Text, classifyText(stmt.Text, tokens, m)); e != stmt.Effect {
		return nil, rejected("nothing was run: under the connection's present settings this statement reads as %s, "+
			"not as %s as it was checked. A setting that changes how SQL text is read (sql_mode, the character "+
			"set, the default database) was changed after the script was checked; run the rest of the script again",
			effectNames[e], effectNames[stmt.Effect])
	}
	return tokens, nil
}

// readOnlyRun reports whether a statement the person sends outside a
// transaction runs inside a read-only transaction of the console's own. The
// rule it keeps, for every statement this driver classes a read or a change
// of the session: such a statement either runs in that transaction, or
// cannot evaluate an expression or run a query, or is not classed so and
// asks. A read or a session statement may call a stored function, or read a
// view, that the person or another account wrote, which this driver does not
// look into (engine.Wrote); the transaction makes the server refuse what such
// code writes. Kind by kind (classify.go):
//
//   - SELECT, VALUES, TABLE, WITH; SHOW in every form, with a WHERE or LIKE
//     as well; HELP; HANDLER (its READ ... WHERE evaluates an expression);
//     CHECK TABLE and CHECK VIEW; CHECKSUM TABLE; EXPLAIN and DESCRIBE of a
//     table or of a query (the plan only; the optimizer may still evaluate a
//     constant subquery); EXPLAIN FOR CONNECTION: classed a read, run in the
//     transaction. CHECK TABLE commits implicitly ("Implicit Commits") and so
//     runs as without it; it evaluates no expression of the person's.
//   - the same statements made a change of the session by what they call or
//     set (SELECT ... INTO @v, MySQL's EXPLAIN ... INTO @v, an assignment
//     with :=, GET_LOCK, RELEASE_LOCK, LAST_INSERT_ID(n): classify, into and
//     calls), whatever their first word: run in the transaction.
//   - SET of a user variable, of a variable of the session, NAMES,
//     CHARACTER SET, ROLE, TRANSACTION: run in the transaction when the
//     statement holds a parenthesis (a call, a subquery: the second round's
//     review, SET @x = wr(), SET @y = (SELECT n FROM v),
//     SET @@session.sql_select_limit = wr() + 100) or the word NEXTVAL (a
//     sequence's next value written seq.nextval under sql_mode ORACLE);
//     without either, its values are literals, variables and operators, and
//     the built-in functions written without parentheses (CURRENT_USER,
//     CURRENT_TIMESTAMP and the like), which call nothing stored and run no
//     query. A SET of autocommit or of a transaction's characteristics
//     (transaction_isolation, tx_isolation, transaction_read_only,
//     tx_read_only) cannot run in a transaction (autocommit = 1 commits it;
//     the server refuses a change of the next transaction's characteristics
//     while one is open, "SET TRANSACTION"): with a parenthesis it asks (set).
//     Every other SET that outlives the session or changes later statements
//     asks already (set, laterVariables).
//   - SET STATEMENT ... FOR: as the statement after FOR, whose class it has.
//   - USE, DEALLOCATE PREPARE, DROP PREPARE, UNLOCK TABLES: no expression.
//   - DO, CALL, PREPARE, EXECUTE, EXECUTE IMMEDIATE, a compound statement
//     (BEGIN NOT ATOMIC, and IF, CASE, LOOP, WHILE, REPEAT outside a
//     routine), LOAD, and everything else: classed unknown, asked.
//
// "START TRANSACTION" (MariaDB): "READ ONLY ... the transaction is not
// permitted to modify any table that is visible to other transactions" and
// such a change fails with ER_CANT_EXECUTE_IN_READ_ONLY_TRANSACTION, 1792
// ("Cannot execute statement in a READ ONLY transaction", "MariaDB Error Code
// Reference"); a temporary table may still be changed. A stored function
// cannot end the transaction ("Stored Routine Limitations": no COMMIT, no
// statement that commits implicitly). Run on the lab's 11.8.9 and 10.11.14
// on a private server (TestAReadThatWritesIsAsked, and for the session's
// statements TestASessionStatementThatWritesIsAsked), from inside a stored
// function the statement calls: refused, and nothing changed, a write to an
// InnoDB, an Aria or a MyISAM table, also from a function of SQL SECURITY
// DEFINER, from a view whose function writes, from SELECT ... INTO @v and
// from a SET, NEXTVAL of a sequence, a write through a table of the
// FEDERATEDX engine, and a locking read (SELECT ... FOR UPDATE, refused
// itself); let through, known, a write to a temporary table, GET_LOCK, a
// function's own SET of a user variable, and a read of a FEDERATEDX table
// whose remote view writes (the remote server runs it on a connection of its
// own, outside this transaction). A statement that commits implicitly ends
// the transaction before it runs, and runs as without it.
//
// With autocommit off the same holds: a read or such a change of the session
// sent outside a transaction runs in the console's read-only transaction,
// which COMMIT or ROLLBACK ends (endReadOnly), and it does not open a
// transaction of the person's. Their own transaction begins at their first
// statement that is not such a read, as "SET autocommit" says of any
// statement that touches a table (TestAReadWithAutocommitOffRunsReadOnly, by
// the person's SET and by the server's own default, with an Aria and a MyISAM
// table, which cannot roll back). Inside a transaction of the person's own
// nothing changes: the statement runs in it as written, and what a function
// writes there to a table that cannot roll back stays.
func readOnlyRun(effect engine.Effect, tokens []token) bool {
	switch effect {
	case engine.EffectRead:
		return true
	case engine.EffectSession:
		v := make(view, 0, len(tokens))
		for _, t := range tokens {
			if t.kind != tokMarker {
				v = append(v, t)
			}
		}
		for len(v) > 1 && v.word(0) == "SET" && v.word(1) == "STATEMENT" {
			at := statementSettings(v)
			if at < 0 || at+1 >= len(v) {
				return true
			}
			v = v[at+1:]
		}
		switch v.word(0) {
		case "USE", "DEALLOCATE", "DROP", "UNLOCK":
			return false
		case "SET":
			return evaluates(v)
		}
		return true
	}
	return false
}

// evaluates reports whether a SET holds a parenthesis or the word NEXTVAL,
// through which its values may call a function or run a query (readOnlyRun).
func evaluates(v view) bool {
	for _, t := range v {
		if isOther(t, "(") || isWord(t, "NEXTVAL") {
			return true
		}
	}
	return false
}

// listedStill asks again, on the console's connection, the databases the
// server lists to the account (information_schema.SCHEMATA), under a list of
// databases, after a statement that may have made one: every statement that is
// not classed a read, and a read the server refused as a write (finish). The
// sign-in's check of the grants (grantsChecked) sees only the databases that
// exist when a connection is made: a right of the anonymous account on a
// pattern (an old installer's test\_%) or a right on a database that does
// not exist yet reaches it once the console makes the database (the second
// round's review: CREATE DATABASE test_x in a listed console, then a table
// filled in it). A database outside the list returns the refusal the
// sign-in gives (wayShown), and finish ends the console; every later
// connection of the session is refused by its own check, which now sees the
// database. What stays is the one statement that made the database, and any
// statement after it in the same text of the server's (none: the server runs
// one statement a text, see check). The question runs on the person's
// connection under the rules of the driver's own questions (owntexts.go):
// no string, a LIMIT, the names unconverted, and on MariaDB without the
// person's max_statement_time or max_join_size.
func (c *console) listedStill(ctx context.Context) (outside, err error) {
	listed := c.s.settings.listed
	if listed == nil {
		return nil, nil
	}
	err = c.p.each(ctx, c.shownText(), nil, func(rows *sql.Rows) error {
		var name []byte
		if err := rows.Scan(&name); err != nil {
			return err
		}
		if outside == nil && string(name) != "information_schema" && !listed.Allows(string(name)) {
			outside = &engine.Error{Code: engine.CodeDatabaseNotListed, Position: -1, Details: []string{wayShown}, Message: bound(
				"the statement ran, and afterwards the server lists to the database user the database " + quoteSchema(string(name)) +
					", which is outside the databases this sign-in is bound to; this console's connection was closed, and the " +
					"sign-in's new connections are refused")}
		}
		return nil
	})
	return outside, err
}

// errReadOnly is the engine's refusal of a change in a read-only transaction
// (readOnlyRun).
const errReadOnly = 1792

// refusedWrite answers a statement that the server refused in the console's
// read-only transaction (readOnlyRun): nothing was changed, and the text asks
// from now on.
func (o *outcome) refusedWrite(err error) (error, bool) {
	my, ok := engineError(err)
	if !o.readOnly || !ok || my.Number != errReadOnly {
		return err, false
	}
	o.c.s.wrote.Add(o.stmt.Text)
	return engine.ReadWrote(bound(o.c.s.scrub(my.Message)), strconv.Itoa(errReadOnly)), true
}

func (c *console) Run(ctx context.Context, stmt engine.Statement, limits engine.Limits) (engine.Outcome, error) {
	c.run.Lock()
	c.mu.Lock()
	gone := c.closed || c.broken
	idle := !c.inTx
	c.mu.Unlock()
	if gone {
		c.run.Unlock()
		return nil, errConsoleLost
	}
	ctx, cancel := withLimit(ctx, limits)

	// The statement is read again under the connection's settings of this
	// moment: a statement before it in the same script may have changed
	// sql_mode or the character set after the script was split.
	var tokens []token
	m, limit, err := c.reading(ctx)
	if err != nil {
		err = c.failed(err)
	} else {
		tokens, err = checkWith(stmt, m, &c.s.wrote)
	}
	if err != nil {
		cancel()
		c.run.Unlock()
		return nil, err
	}

	// The engine's own time limit stands behind the tool's, a little later,
	// for the case that the tool cannot reach the server to stop the
	// statement. It is a setting of the connection, not of the transaction,
	// so it may be set inside one. The value the connection has is read with
	// the settings above, right before the statement, and set again when it
	// differs: a value the person set themselves (SET max_statement_time =
	// 0) is replaced before their next statement (the third review's L3: the
	// driver had remembered what it set last and did not see the person's
	// change). A SET STATEMENT max_statement_time = ... FOR the person writes
	// holds for that one statement; the tool's own limit still stops it.
	want := time.Duration(0)
	if limits.Timeout > 0 {
		want = limits.Timeout + 2*time.Second
	}
	if set := c.serverLimit(want, limit); set != "" {
		if err := c.p.each(ctx, set, nil, ignoreRows); err != nil {
			err = c.failed(c.s.wrap(ctx, err))
			cancel()
			c.run.Unlock()
			return nil, err
		}
	}

	o := &outcome{c: c, ctx: ctx, cancel: cancel, limits: limits, stmt: stmt, affected: -1}
	c.mu.Lock()
	o.results = c.results
	c.mu.Unlock()
	// Only a statement that reads, outside a transaction, is stopped at the
	// row limit, with KILL QUERY. Anything else is read to its end and the
	// rows past the limit are thrown away: stopping it would undo what it did,
	// or leave it half done in a table that cannot roll back, and inside a
	// transaction a stopped statement would leave the person's transaction
	// in a state they did not ask for. A read that calls a stored function
	// which writes is still classed a read, and is stopped all the same: what
	// the function wrote to a transactional table is rolled back with the
	// statement, but what it wrote to a table that cannot roll back (Aria,
	// MyISAM, MEMORY) stays as far as it got, as it would when the statement
	// is stopped at its time limit.
	o.stopAtLimit = idle && stmt.Effect == engine.EffectRead
	if idle && readOnlyRun(stmt.Effect, tokens) {
		// Ended when the statement has ended (endReadOnly).
		if err := c.p.each(ctx, "START TRANSACTION READ ONLY", nil, ignoreRows); err != nil {
			// No transaction was begun: the connection is as it was.
			err = c.failed(c.s.wrap(ctx, err))
			cancel()
			c.run.Unlock()
			return nil, err
		}
		o.readOnly = true
	}
	lib, g := c.s.watch(ctx, c.id)
	o.g = g
	c.mu.Lock()
	c.current = o
	c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, o.finish(err)
	}
	rows, err := c.p.conn.QueryContext(lib, stmt.Text)
	if err != nil {
		return nil, o.finish(err)
	}
	o.rows = rows
	return o, nil
}

func (c *console) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	current := c.current
	c.mu.Unlock()

	c.s.mu.Lock()
	delete(c.s.consoles, c)
	c.s.mu.Unlock()

	// A statement still running is stopped, so that closing does not wait
	// for it. If its outcome is not closed within five seconds, the
	// connection is given up under it.
	locked := c.run.TryLock()
	if !locked {
		_ = c.s.kill(c.id)
		for deadline := time.Now().Add(5 * time.Second); !locked && time.Now().Before(deadline); {
			time.Sleep(20 * time.Millisecond)
			locked = c.run.TryLock()
		}
		if !locked && current != nil {
			current.g.hard()
		}
	}
	if locked {
		defer c.run.Unlock()
		// The server rolls back what a connection leaves open when it
		// ends, but only once it notices; the rollback is asked for here so
		// that it has happened when Close returns.
		if c.InTransaction() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = c.p.each(ctx, "ROLLBACK", nil, ignoreRows)
			cancel()
		}
	}
	c.discard()
	return nil
}

// endReadOnly ends the console's read-only transaction (readOnlyRun): with
// COMMIT when the statement ended well, so that what a read-only transaction
// lets through stands as it would have without it, and with ROLLBACK
// otherwise. A kill meant for the statement that arrives after it ended stops
// the end instead, which is asked once more. Afterwards the connection is
// outside a transaction: a stored function cannot open one, and the end
// closed the console's. It is called with c.run held.
func (o *outcome) endReadOnly(ctx context.Context, ok bool) error {
	end := "ROLLBACK"
	if ok {
		end = "COMMIT"
	}
	err := o.c.p.each(ctx, end, nil, ignoreRows)
	if isNumber(err, errQueryInterrupted) {
		err = o.c.p.each(ctx, end, nil, ignoreRows)
	}
	if err != nil {
		return err
	}
	o.c.mu.Lock()
	o.c.inTx = false
	o.c.mu.Unlock()
	return nil
}

// outcome is what one statement produced.
type outcome struct {
	c      *console
	ctx    context.Context
	cancel context.CancelFunc
	limits engine.Limits
	stmt   engine.Statement
	g      *guard
	rows   *sql.Rows
	// current is the result being read.
	current     *consoleRows
	started     bool
	stopAtLimit bool
	stopped     bool // the driver itself stopped the statement at the row limit
	// readOnly: the statement runs inside the console's own read-only
	// transaction (readOnlyRun).
	readOnly bool
	done     bool
	err      error
	affected int64
	messages []string
	// results is the connection's character_set_results before the
	// statement was sent (unconverted).
	results sql.NullString
	hadRows bool // the statement returned rows
}

// finish ends the statement: reads what is left of it, classes its error while
// the request's context still says why it ended, gives the context up, asks the
// server what the statement left behind, and frees the connection.
func (o *outcome) finish(err error) error {
	if o.done {
		return o.err
	}
	o.done = true
	if o.rows != nil {
		for {
			drain(o.rows, o.c.p.meter)
			if !o.rows.NextResultSet() {
				break
			}
		}
		if cerr := o.rows.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = o.rows.Err()
		}
	}
	if o.stopped && isNumber(err, errQueryInterrupted) {
		err = nil
	}
	refused, wrote := o.refusedWrite(err)
	// The request may have ended while the statement ran; what came back
	// may be incomplete (MySQL answers a killed SLEEP() with a row), or, when
	// no kill could be sent, the statement ran on to its end (answer).
	err = o.g.answer(o.ctx, err, o.c.p.wrap)
	if wrote {
		err = refused
	}
	o.cancel()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	// What the statement left behind is asked inside the console's
	// read-only transaction, before it ends: its end would be the statement
	// ROW_COUNT() and the warnings describe.
	affected, messages, rerr := o.c.refresh(ctx, o.stmt.Effect, o.stmt.Text)
	if rerr == nil && o.readOnly {
		rerr = o.endReadOnly(ctx, err == nil)
	}
	var outside error
	if rerr == nil && (o.stmt.Effect != engine.EffectRead || wrote) {
		outside, rerr = o.c.listedStill(ctx)
	}
	cancel()
	if outside != nil {
		// The statement ran; the console's connection reaches a database
		// outside the list, and is given up with whatever it held.
		o.c.lose()
		err = outside
	}
	if rerr != nil {
		// The connection did not answer, or the server would not say what the
		// statement left behind: without that the console cannot say whether
		// a transaction is open, nor read the next statement. The connection
		// is given up, and with it any transaction it held.
		o.c.lose()
		if err == nil {
			err = o.c.s.wrap(nil, rerr)
		}
	}
	o.c.mu.Lock()
	o.c.current = nil
	now := o.c.results
	o.c.mu.Unlock()
	if rerr == nil && o.hadRows && !unconverted(o.results) && unconverted(now) {
		messages = append(messages, lateResultsNote(now))
	}
	o.affected, o.messages = affected, messages
	o.err = err
	o.c.run.Unlock()
	return err
}

func (o *outcome) Next(context.Context) (engine.Result, error) {
	if o.done {
		if len(o.messages) > 0 && o.started {
			// The warnings of a statement that returned rows arrive after
			// its rows: they come as a last result of their own.
			m := o.messages
			o.messages = nil
			return engine.Result{Affected: -1, Messages: m}, nil
		}
		return engine.Result{}, io.EOF
	}
	if o.current != nil {
		o.current.Close()
		if err := o.current.err; err != nil {
			return engine.Result{}, o.finish(err)
		}
		o.current = nil
		if o.stopped {
			// The statement was stopped at the row limit: it has no more
			// results.
			if err := o.finish(nil); err != nil {
				return engine.Result{}, err
			}
			return o.Next(context.Background())
		}
		drain(o.rows, o.c.p.meter)
		if !o.rows.NextResultSet() {
			if err := o.finish(nil); err != nil {
				return engine.Result{}, err
			}
			return o.Next(context.Background())
		}
	}
	first := !o.started
	o.started = true
	types, err := o.rows.ColumnTypes()
	if err != nil {
		return engine.Result{}, o.finish(err)
	}
	if len(types) == 0 && first {
		// The statement returned no rows and has ended.
		if err := o.finish(nil); err != nil {
			return engine.Result{}, err
		}
		o.started = false
		r := engine.Result{Affected: o.affected, Messages: o.messages}
		o.messages = nil
		return r, nil
	}
	columns := make([]engine.Column, len(types))
	binary := make([]bool, len(types))
	for i, t := range types {
		name := strings.ToLower(t.DatabaseTypeName())
		nullable, ok := t.Nullable()
		columns[i] = engine.Column{Name: t.Name(), Type: name, Class: resultClass(name), Nullable: nullable || !ok}
		binary[i] = columns[i].Class == engine.ClassBinary || name == "bit" || name == "geometry" || name == "vector"
	}
	maxRows, maxCell := o.limits.MaxRows, o.limits.MaxCellBytes
	if maxRows <= 0 {
		maxRows = 1000
	}
	if maxCell <= 0 {
		maxCell = 1 << 20
	}
	foreign := unconverted(o.results)
	o.hadRows = true
	o.current = &consoleRows{o: o, columns: columns, binary: binary, foreign: foreign, maxRows: maxRows, maxCell: maxCell}
	var msgs []string
	if foreign && first {
		msgs = []string{resultsNote(o.results)}
	}
	return engine.Result{Rows: o.current, Affected: -1, Messages: msgs}, nil
}

// resultClass picks the cell for a result column from the type the protocol
// names (the library spells it in upper case, with UNSIGNED in front).
func resultClass(name string) engine.TypeClass {
	name = strings.TrimPrefix(name, "unsigned ")
	switch name {
	case "char", "varchar", "tinytext", "text", "mediumtext", "longtext":
		return engine.ClassText
	}
	return classOf(name)
}

func (o *outcome) Close() error {
	if o.current != nil {
		o.current.Close()
		o.current = nil
	}
	return o.finish(nil)
}

// consoleRows are the rows of one result of a statement.
type consoleRows struct {
	o       *outcome
	columns []engine.Column
	binary  []bool
	foreign bool // the values may be in another set than utf8mb4 (unconverted)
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
	o := r.o
	if !o.rows.Next() {
		r.closed = true
		if err := o.rows.Err(); err != nil && !(o.stopped && isNumber(err, errQueryInterrupted)) {
			r.err = o.rowsErr(err)
		}
		return false
	}
	o.c.p.meter.reset()
	if r.count == r.maxRows {
		r.cut()
		return false
	}
	r.count++
	raw := make([]any, len(r.columns))
	targets := make([]any, len(r.columns))
	for i := range raw {
		targets[i] = &raw[i]
	}
	if err := o.rows.Scan(targets...); err != nil {
		r.err = o.c.p.wrap(o.ctx, err)
		return false
	}
	r.current = make([]engine.Value, len(raw))
	for i, v := range raw {
		full, ok := textOf(v)
		switch {
		case !ok:
			r.current[i] = engine.Value{Null: true}
		case r.binary[i]:
			r.current[i] = engine.Value{Binary: true, Size: int64(len(full))}
		case r.foreign:
			// A number the library parsed is the server's own digits, in
			// any set; everything else came in character_set_results.
			if _, isBytes := v.([]byte); isBytes {
				r.current[i] = engine.Value{Binary: true, Size: int64(len(full))}
				continue
			}
			r.current[i] = engine.Value{Text: full, Size: int64(len(full))}
		default:
			// A value arrives in the connection's character_set_results,
			// utf8mb4 here; a value whose bytes are not UTF-8 goes as binary
			// all the same.
			if _, ok := utf8Text(full, false); !ok {
				r.current[i] = engine.Value{Binary: true, Size: int64(len(full))}
				continue
			}
			text := cut(full, r.maxCell)
			r.current[i] = engine.Value{Text: text, Size: int64(len(full)), Truncated: len(text) < len(full)}
		}
	}
	return true
}

// textOf turns a value of the text protocol back into its text. The engine
// sends every value as text and NULL as nothing; an empty text stays an empty,
// not a missing, value. The library parses integer and floating-point columns
// into Go numbers on the way. An integer is written back with every digit (a
// ZEROFILL column's leading zeros are lost); a FLOAT or DOUBLE is written back
// as the shortest text that reads as the same number, which keeps every digit
// the value has but may be spelled differently from the engine's own text (an
// exponent written "1e+20").
func textOf(v any) (string, bool) {
	switch x := v.(type) {
	case nil:
		return "", false
	case []byte:
		return string(x), true
	case string:
		return x, true
	case int64:
		return strconv.FormatInt(x, 10), true
	case uint64:
		return strconv.FormatUint(x, 10), true
	case float32:
		return strconv.FormatFloat(float64(x), 'g', -1, 32), true
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64), true
	}
	return fmt.Sprint(v), true
}

// cut marks the result as cut at the row limit and, where the statement may be
// stopped, stops it on the server: the rows past the limit then never travel.
func (r *consoleRows) cut() {
	r.more = true
	r.closed = true
	if r.o.stopAtLimit && !r.o.stopped {
		r.o.stopped = true
		_ = r.o.c.s.kill(r.o.c.id)
	}
}

func (r *consoleRows) Close() error {
	if !r.closed && !r.more && r.err == nil {
		// Whether rows the caller did not read were there is learnt from
		// one more row.
		if r.o.rows.Next() {
			r.o.c.p.meter.reset()
			r.cut()
		} else if err := r.o.rows.Err(); err != nil && !(r.o.stopped && isNumber(err, errQueryInterrupted)) {
			r.err = r.o.rowsErr(err)
		}
	}
	r.closed = true
	return r.err
}

// rowsErr classes an error read with the statement's rows: under the
// request's context, unless the request ended while the statement ran and no
// kill could be sent (guard.unsent), when the error is the statement's own,
// its time limit among them.
func (o *outcome) rowsErr(err error) error {
	if refused, wrote := o.refusedWrite(err); wrote {
		return refused
	}
	ctx := o.ctx
	if o.g.unsent(ctx) {
		ctx = context.WithoutCancel(ctx)
	}
	return o.c.p.wrap(ctx, err)
}
