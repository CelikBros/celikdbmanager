package engine

import (
	"context"
	"time"
)

// Limits bound one piece of work. The core sets them on every request; a driver
// never runs anything without them.
type Limits struct {
	// Timeout is the longest the work may run. The core also ends the
	// request's context then; where the engine can end a statement by itself
	// (see SQLServerTimeLimit) the driver sets that as well.
	Timeout time.Duration
	// MaxRows is the largest number of rows returned. Rows.More reports
	// whether more were there.
	MaxRows int
	// MaxCellBytes is the longest value returned whole; a longer one is cut
	// and marked (see Value.Truncated).
	MaxCellBytes int
}

// ReadRequest asks for rows of a table or view. The core never writes the SQL
// for it: the driver does, with the engine's own quoting, parameters and paging.
type ReadRequest struct {
	Relation Ref
	// Columns limits the answer to these columns; empty means all.
	Columns []string
	Filter  []Condition
	Sort    []Order
	// Offset is the number of matching rows to skip.
	Offset int64
	// Acknowledged is the Token of the relation's Caution that the person
	// has seen and accepted, or "". Where a caution applies and its present
	// token is not this one, the read is refused with CodeCaution before a
	// row is read. Where none applies, it is ignored.
	Acknowledged string
	Limits       Limits
}

// Condition is one filter on one column. Conditions are joined with "and".
type Condition struct {
	Column string
	Op     Operator
	// Value is the text the person typed. It always travels to the engine as
	// a parameter, never as part of the statement.
	Value string
}

// Operator is a comparison the filter row offers.
type Operator int

const (
	OpEqual Operator = iota + 1
	OpNotEqual
	OpLess
	OpLessOrEqual
	OpGreater
	OpGreaterOrEqual
	OpContains
	OpStartsWith
	OpIsNull
	OpIsNotNull
)

// Order sorts by one column.
type Order struct {
	Column     string
	Descending bool
}

// Rows is a stream of rows. It is read forward once and must be closed.
type Rows interface {
	Columns() []Column
	// Next advances to the next row. It returns false at the end, at the
	// row limit, or on an error (see Err).
	Next(ctx context.Context) bool
	// Row returns the current row's values, one per column.
	Row() []Value
	// More reports, after Next returned false, that the row limit cut the
	// answer short.
	More() bool
	Err() error
	Close() error
}

// CountRequest asks how many rows a filter matches.
type CountRequest struct {
	Relation Ref
	Filter   []Condition
	// Estimate asks for the engine's own estimate instead of counting. It is
	// honoured only without a filter and only where the session has
	// DataCountEstimate; otherwise the rows are counted.
	Estimate bool
	// Acknowledged is as ReadRequest's. An estimate the engine answers from
	// its own figures reads no row and needs none; a count does.
	Acknowledged string
	Limits       Limits
}

// Count is the answer to a CountRequest.
type Count struct {
	Rows int64
	// Estimated reports that Rows is the engine's estimate, not a count.
	Estimated bool
}

// Console runs the person's own SQL on one connection of its own.
type Console interface {
	// Split cuts a script into statements, by the engine's own rules for
	// strings, comments and quoted names under the connection's settings as
	// last known. It may be called while a statement runs on the console;
	// its classes then rest on the settings before that statement, and Run's
	// own reading is what binds.
	Split(script string) ([]Statement, error)

	// Run executes one statement. The outcome must be closed before the next
	// Run.
	//
	// Before it sends the statement, Run reads its text again under the
	// connection's settings as the server reports them after a round trip
	// made by Run itself (a statement before it in the same script, or a
	// change of the server's configuration, may have changed how text is
	// read) and refuses, with CodeStatement and nothing run, a text that does
	// not read as one statement spanning the whole Text, or whose class is no
	// longer the Effect stated. A Statement whose Effect is not the class of
	// its Text is refused the same way, wherever it came from. What the
	// driver cannot see is a change made on the server between that round
	// trip and the moment the server reads the statement; each driver holds
	// the settings that change the reading where such a change does not
	// reach them, and says in its code what is left.
	Run(ctx context.Context, stmt Statement, limits Limits) (Outcome, error)

	// InTransaction reports whether the person has a transaction open, as
	// the server holds it after the last statement; nothing the person sets
	// in the session changes the answer. The core shows it, and ends an idle
	// console that holds one. Once the console's connection is lost, by any
	// path, it answers false (the server has rolled the transaction back),
	// and Run and Place answer CodeConnectionLost from then on.
	InTransaction() bool

	// Place reports where a statement run on the console now would run, and
	// as whom, as the server says at the moment it is asked. It reads the
	// server and changes nothing the person can see in the session; each
	// driver says in its code what the question costs. It honours ctx, and
	// bounds itself by PlaceTimeout whatever ctx allows.
	//
	// While a statement of this console is running or its outcome is still
	// open, Place does not touch the connection and returns an *Error with
	// CodeNotNow. It returns the same code, with nothing changed, when the
	// server will not answer in the session's present state (a failed
	// transaction on an engine that refuses every query there), or when
	// asking would change the person's transaction (a query that would fix
	// the snapshot of a transaction that has none yet). The core then says
	// that the place is not known. Other errors carry their usual codes.
	//
	// A server that does not answer within the bound costs the console its
	// connection, and with it an open transaction, as a statement's time
	// limit does: Place answers CodeTimeLimit, and the console is lost from
	// then on (InTransaction).
	Place(ctx context.Context) (Place, error)

	// Close rolls back an open transaction and gives the connection up.
	Close() error
}

// Place is where a statement run on a console would run, and as whom.
type Place struct {
	// Path is the place in the terms of the tree: the same levels, in the
	// same order, as the Path a console is opened with, as far as the server
	// has a current one. It may be shorter than the deepest level, or empty,
	// when the server has none at a level; the driver says when.
	Path Path

	// Search holds, in the order the server looks, every place an
	// unqualified name is looked up in, when the engine has such a list:
	// names at the deepest level of the hierarchy, inside the levels above it
	// as Path names them. When Path reaches that level, its last name is
	// among them where it stands in that order: a place the server adds by
	// itself may come before it. Empty when the engine has no such list. The
	// driver says which places the server adds by itself and how they are
	// written. It holds at most MaxSearch names; when the server's list is
	// longer, Place answers CodeNotNow instead, and the core says that the
	// place is not known.
	Search []string

	// User is the user the server checks rights for now: what SET ROLE and
	// the like change, not necessarily the user who signed in.
	User string
}

// PlaceTimeout bounds Console.Place: the question is small, and a server that
// does not answer it in this time is treated as not answering.
const PlaceTimeout = 5 * time.Second

// MaxSearch bounds Place.Search: a confirmation must be able to show the whole
// list.
const MaxSearch = 100

// Statement is one statement of a script.
type Statement struct {
	// Text is exactly what will be sent to the engine. It holds one
	// statement, and the driver makes sure the engine runs at most one
	// statement per Text, whatever the text holds: a text the engine would
	// read as two is refused, by the engine or by the driver, and nothing of
	// it runs.
	Text string
	// Offset is where the statement starts in the script, in bytes.
	Offset int
	// Effect is what the driver could tell about the statement.
	Effect Effect
}

// Effect classes a statement by what it does. A driver that cannot tell answers
// EffectUnknown, and the core then asks as it does for a destructive one: the
// check may only err towards asking. A class that does not ask (read, write,
// structure, transaction, session) is given only to a form of statement the
// driver recognises as that class from the engine's reference; every other
// form is EffectUnknown. A statement that runs a query or another statement of
// its own now (a table made from a query, EXPLAIN that runs, a statement
// wrapped in another) is EffectUnknown when that part changes data.
type Effect int

const (
	EffectUnknown Effect = iota
	// EffectRead is a query that itself changes nothing. A function it
	// calls may still act (a function the person wrote, or a built-in one
	// the driver does not know to act), and no reading of the text rules
	// that out; built-in functions the driver knows to act make a statement
	// something other than a read.
	EffectRead
	// EffectWrite adds rows, or changes or removes rows chosen by a
	// condition the person wrote: an INSERT, an UPDATE or DELETE with a WHERE
	// clause of its own, and a MERGE, whose rows are chosen by its ON
	// condition. The condition is not judged: one that matches every row is
	// still the person's condition. An INSERT that updates the rows whose
	// keys clash (an upsert), and a REPLACE, which removes them, are writes
	// too, also when the rows given are every row of the table: the rows
	// changed are chosen by the keys of the rows the person gives, which is
	// a choice the person wrote. A MERGE that acts on the rows its condition
	// does not match (NOT MATCHED BY SOURCE) is destructive.
	EffectWrite
	// EffectStructure creates or changes objects without removing data.
	EffectStructure
	// EffectDestructive removes data or objects at large: a drop, a truncate,
	// a delete or update with no condition.
	EffectDestructive
	// EffectTransaction opens, commits or rolls back a transaction.
	EffectTransaction
	// EffectSession changes this connection's own settings and state: its
	// settings, its variables, its prepared statements, its locks. A lock
	// the session takes (an advisory lock, a named lock) blocks other
	// sessions that want the same lock until it is released or the
	// connection ends.
	EffectSession
)

// Outcome is what one statement produced. Most statements produce one result; a
// call to a stored routine may produce several. The engine's notices and
// warnings that arrive after a result was handed out (while its rows are read,
// or before the statement's error) come as a result of their own, after it and
// before io.EOF or the error: Rows nil, Affected -1, only Messages. A driver
// keeps at most the first 100 messages of a statement, together at most 64 KiB,
// and says in one last message how many it left out.
type Outcome interface {
	// Next returns the statement's next result, or io.EOF after the last.
	Next(ctx context.Context) (Result, error)
	Close() error
}

// Result is one result of a statement.
type Result struct {
	// Rows is nil when the result carries no rows.
	Rows Rows
	// Affected is the number of rows changed, or -1 when the engine does
	// not say.
	Affected int64
	// Messages are the engine's own notices and warnings for this result,
	// each with its detail and hint where the engine gives them.
	Messages []string
}

// Activity is one statement running on the server.
type Activity struct {
	// ID is what Session.Stop takes. It names the statement, not only the
	// connection that runs it: the same statement keeps its ID from one list
	// to the next, and the connection's next statement has another. It is
	// short (at most 64 bytes), holds no secret, and means nothing to the
	// core.
	ID string
	// User is the database user running it.
	User string
	// Container is the database it runs in, where the engine says.
	Container string
	// Statement is the statement's text, where this user may see it: at
	// most ActivityText bytes of it, cut at the start of a character,
	// without a mark.
	Statement string
	// StatementCut reports that Statement holds only the beginning of the
	// text the server gave. (A server may keep only the beginning of a
	// statement's text itself; each driver says where.)
	StatementCut bool
	// Since is when it started. A statement listed again by the same
	// session keeps the same Since.
	Since time.Time
	// Own reports that it belongs to this session.
	Own bool
}
