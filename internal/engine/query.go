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
	Limits Limits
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
	Limits   Limits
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
	// Before it sends anything, Run reads the statement's text again under
	// the connection's settings as they stand at that moment (a statement
	// before it in the same script may have changed how text is read) and
	// refuses, with CodeStatement and nothing run, a text that does not read
	// as one statement spanning the whole Text, or whose class is no longer
	// the Effect stated. A Statement whose Effect is not the class of its
	// Text is refused the same way, wherever it came from.
	Run(ctx context.Context, stmt Statement, limits Limits) (Outcome, error)

	// InTransaction reports whether the person has a transaction open. The
	// core shows it, and ends an idle console that holds one.
	InTransaction() bool

	// Close rolls back an open transaction and gives the connection up.
	Close() error
}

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
// check may only err towards asking.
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
	// still the person's condition.
	EffectWrite
	// EffectStructure creates or changes objects without removing data.
	EffectStructure
	// EffectDestructive removes data or objects at large: a drop, a truncate,
	// a delete or update with no condition.
	EffectDestructive
	// EffectTransaction opens, commits or rolls back a transaction.
	EffectTransaction
	// EffectSession changes only this connection's own settings.
	EffectSession
)

// Outcome is what one statement produced. Most statements produce one result; a
// call to a stored routine may produce several.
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
	// Messages are the engine's own notices and warnings for this result.
	Messages []string
}

// Activity is one statement running on the server.
type Activity struct {
	// ID is what Session.Stop takes.
	ID string
	// User is the database user running it.
	User string
	// Container is the database it runs in, where the engine says.
	Container string
	// Statement is the statement's text, where this user may see it.
	Statement string
	// Since is when it started.
	Since time.Time
	// Own reports that it belongs to this session.
	Own bool
}
