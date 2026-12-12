package engine

import "errors"

// Code is a stable name for why something failed. The screens choose their
// guidance (what happened, who acts, what to do next) by the code; the engine's
// own words are shown beside it, never instead of it.
type Code string

const (
	// CodeSignIn: the engine refused the user name or password.
	CodeSignIn Code = "sign_in_refused"
	// CodeNoPasswordCheck: the engine let the sign-in through without asking
	// for and checking the password the person gave (a rule that trusts the
	// address, the system account of the process that connects, a
	// certificate or another system's ticket; an account without a password;
	// a server started without its accounts), or no password was given. The
	// driver closed that connection before anything of its own ran on it, or,
	// for a missing password, made none. It is refused on every connection a
	// driver makes, always: a sign-in must rest on the person's password
	// (Driver.Open). The remedy lies with the server's administrator: the
	// server's rule for this user and address must ask for the password, and
	// the account must have one.
	CodeNoPasswordCheck Code = "no_password_check"
	// CodeUnreachable: no connection could be made to the address.
	CodeUnreachable Code = "unreachable"
	// CodeTLS: the connection could not be protected as the target asks.
	CodeTLS Code = "tls_failed"
	// CodeDenied: the database user lacks the right for this.
	CodeDenied Code = "permission_denied"
	// CodeNotFound: the named container or object does not exist.
	CodeNotFound Code = "not_found"
	// CodeStatement: the engine rejected the statement as written.
	CodeStatement Code = "statement_rejected"
	// CodeConstraint: the data breaks a rule of the table.
	CodeConstraint Code = "constraint_violated"
	// CodeTimeLimit: the work ran into its time limit and was stopped.
	CodeTimeLimit Code = "time_limit"
	// CodeStopped: the work was stopped on request.
	CodeStopped Code = "stopped"
	// CodeNotStopped: the request ended (it was stopped, or its time ran out)
	// while a statement ran, and the statement could not be stopped: the
	// engine stops a statement only from another connection, and none was
	// free (a budget whose every connection was in use). The statement ran
	// on to its end, and what it did stands: a change it made outside a
	// transaction is made. Where the driver could undo it (a transaction it
	// rolled back) it answers CodeStopped instead, saying so. A statement
	// that ended in an error of its own (its time limit) answers that error.
	CodeNotStopped Code = "not_stopped"
	// CodeConnectionLost: the connection ended while the work ran, so its
	// result is unknown.
	CodeConnectionLost Code = "connection_lost"
	// CodeNotSupported: the session does not offer this feature.
	CodeNotSupported Code = "not_supported"
	// CodeNotNow: the question cannot be answered at this moment, though it
	// may be later and nothing was changed: a statement of the same console is
	// running or its outcome is still open, or the server will not answer in
	// the console's present state (Console.Place).
	CodeNotNow Code = "not_now"
	// CodeLocked: the work waited for a lock that another session holds on
	// the object (a change of its structure under way, a table locked for
	// writing) past the tool's lock time limit (StructureLockWait), and was
	// stopped. Nothing was changed; asked again once the other session is
	// done, the question is answered. The structure reads (Kinds, Outline,
	// Facts, Section), List, Describe, Read and Count answer it.
	CodeLocked Code = "locked"
	// CodeCaution: a Read or a Count was refused before a row was read,
	// because reading the relation would run what another account wrote with
	// the reader's rights (Relation.Caution), and the request did not carry
	// the caution's present token. Error.Caution holds the caution as it
	// stands now; sent again with its token, the request is answered, unless
	// the caution has changed meanwhile.
	CodeCaution Code = "caution"
	// CodeRowChanged: a change or a delete did not act on exactly the rows it
	// named (Change.Run): a row was changed or deleted elsewhere since the
	// page read it, so that the key and the values read no longer find it.
	// The change was rolled back; nothing was changed. Read again, the page
	// shows the row as it is.
	CodeRowChanged Code = "row_changed"
	// CodeStructureChanged: a change of a table's structure names a part of
	// the table (the table, a column, a constraint, an index) as the page read
	// it, and the table is no longer so (TableOp): another session changed it
	// since. Nothing was changed; read the table again and plan again. A run
	// whose plan was made under a caution that no longer holds answers it too
	// (TableChange.Run): the plan no longer fits what the server says now.
	CodeStructureChanged Code = "structure_changed"
	// CodeTextRefused: a text the person wrote for a change of a definition
	// (Definitions) is not one the driver runs as the change asked: not
	// exactly one statement, a statement the driver cannot read whole, of
	// another kind, or naming another object or another container.
	// Error.Position says where in the text, as a byte offset. Nothing of the
	// text was sent to the server; the console is the place for free SQL.
	// The one case where the text was sent: the driver found, after it ran
	// and before anything was committed, that it made or replaced another
	// object than the one asked for (Position -1); the run was rolled back,
	// and nothing was changed.
	CodeTextRefused Code = "text_refused"
	// CodeWarning: the engine warned about a change (a value cut or
	// converted, a trigger's warning). The change was rolled back, and the
	// message holds the engine's warnings. Where the table cannot roll back,
	// the plan said so before it ran.
	CodeWarning Code = "warning"
	// CodeEngine: the engine reported an error that fits none of the above.
	CodeEngine Code = "engine_error"
)

// Error is the only error a driver returns for something the engine or the
// connection did. It never carries a password, a key or a connection string.
type Error struct {
	Code Code
	// Message is the engine's own message.
	Message string
	// State is the engine's own error code (an SQLSTATE or a number), if any.
	State string
	// Position is where in the statement the engine points: a 0-based offset
	// in bytes into the statement's text as UTF-8 (Statement.Text, as it was
	// run), never a count of characters, or -1 when the engine points nowhere
	// in it. A driver whose engine counts otherwise converts.
	Position int
	// Caution is, with CodeCaution only, the caution that refused the read
	// as it stands now; nil otherwise.
	Caution *Caution
	// Details are stable words that qualify the code, never the engine's
	// text: with CodeConnectionBusy what holds the connections, with
	// CodePrivileged each way the user's rights reach further (budget.go),
	// with CodeStatement DetailReadWrote for a read the server refused for
	// writing (wrote.go); nil otherwise.
	Details []string
}

func (e *Error) Error() string {
	if e.Message == "" {
		return string(e.Code)
	}
	return string(e.Code) + ": " + e.Message
}

// CodeOf returns the code of err, or CodeEngine for an error that is not an
// *Error.
func CodeOf(err error) Code {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return CodeEngine
}
