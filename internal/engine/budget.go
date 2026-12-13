package engine

import (
	"context"
	"errors"
	"time"
)

// This file is the part of the contract a sign-in asks for beyond Open: a
// budget of connections, the refusal of a privileged database user, and a
// bound of its own on one row (see OpenOptions). The panel way opens every
// session with it; the stand-alone way opens with Open and none of it.

// Codes of this part of the contract.
const (
	// CodeConnectionBusy: the session holds as many connections to the
	// server as its budget allows (OpenOptions.Connections), every one in
	// use, and the work waited for one past OpenOptions.Wait. Nothing was
	// done. Error.Details says what holds them (DetailConsole,
	// DetailConsoleTransaction, DetailRequest), and the message says it in
	// words; once that work ends, the same request is answered. A console's
	// open transaction is never ended to make room.
	CodeConnectionBusy Code = "connection_busy"
	// CodeConnectionLimit: the server refused a new connection because a
	// limit on connections is reached: the database user's, the database's
	// or the server's own. Nothing was done, and nothing is wrong with the
	// password. Each driver says which of its engine's errors these are.
	CodeConnectionLimit Code = "connection_limit"
	// CodePrivileged: the database user's rights reach beyond what one
	// customer's user holds (OpenOptions.RefusePrivileged), so the sign-in
	// was refused right after the server accepted the password, before
	// anything else ran as that user, and its connection was closed.
	// Error.Details names each way the rights reach further, in the
	// driver's own words (lower-case letters and "_").
	CodePrivileged Code = "privileged_user"
)

// The words of Error.Details with CodeConnectionBusy: what holds the session's
// connections.
const (
	// DetailConsole: a console holds a connection of its own for as long as
	// it is open.
	DetailConsole = "console"
	// DetailConsoleTransaction: a console holds a connection with a
	// transaction the person opened.
	DetailConsoleTransaction = "console_transaction"
	// DetailRequest: another call of the session (a listing, a read, a
	// count, a description, a change, the activity list, a stop) is under
	// way on a connection.
	DetailRequest = "request"
)

// ConnectionWait is how long work waits for a connection of a budget that is
// in use, when OpenOptions.Wait is zero.
const ConnectionWait = 10 * time.Second

// MaxRowLimit is the least OpenOptions.MaxRow may be: a smaller bound would
// refuse the rows of the drivers' own questions.
const MaxRowLimit = 1 << 20

// OpenOptions are what a sign-in asks of its session beyond Open. The zero
// value asks nothing: a session opened with it is the session Open makes.
type OpenOptions struct {
	// Connections bounds the connections to the server the session holds at
	// once, whatever its callers do: the connections of every database it
	// reaches, every console's, and those it makes to stop a statement or to
	// list what runs. Zero leaves the driver's own numbers. Work that needs
	// a connection while all are in use waits for one at most Wait, and is
	// then refused with CodeConnectionBusy; a console holds one of the
	// connections for as long as it is open. A connection the engine does
	// not count as a sign-in (a request to cancel a statement that is not a
	// session of its own) is not counted. A driver whose engine cannot stop
	// a running statement without a second connection, and finds none free,
	// says in its code what it does instead. Such a session offers no export
	// and no import (transfer.go).
	Connections int
	// Wait bounds how long work waits for a connection of the budget;
	// ConnectionWait when zero.
	Wait time.Duration
	// RefusePrivileged makes the sign-in fail with CodePrivileged when the
	// database user's rights reach beyond its own databases: the driver asks
	// right after the server accepted the password, before anything else
	// runs as that user. What counts is each driver's rule, cited from its
	// engine's documentation.
	RefusePrivileged bool
	// MaxRow bounds what the session takes from the server for one row or
	// one message, in bytes, where it is less than the driver's own bound;
	// zero leaves the driver's own. At least MaxRowLimit.
	MaxRow int
	// Databases are the only databases the session may reach (listed.go):
	// nil for no bound. A driver whose connections each belong to one
	// database opens none outside them; every driver lists only these when
	// it lists the server's databases, and refuses a place, a plan or a
	// console in another with CodeDatabaseNotListed before anything is sent
	// to the server. Where the target names a database the connection is
	// made to first, the list must hold it (a driver refuses the sign-in
	// otherwise).
	Databases []string
}

// zero reports whether the options ask nothing.
func (o OpenOptions) zero() bool {
	return o.Connections == 0 && o.Wait == 0 && !o.RefusePrivileged && o.MaxRow == 0 && o.Databases == nil
}

// ErrOpenOptions refuses options no driver may be opened with.
var ErrOpenOptions = errors.New("the options of a sign-in are not valid")

// Check refuses options out of their bounds.
func (o OpenOptions) Check() error {
	if o.Connections < 0 || o.Wait < 0 || o.MaxRow < 0 || (o.MaxRow > 0 && o.MaxRow < MaxRowLimit) {
		return ErrOpenOptions
	}
	if o.Databases != nil && len(o.Databases) == 0 {
		// An empty list would reach nothing: it is no bound anyone asks for.
		return ErrOpenOptions
	}
	return nil
}

// WaitOrDefault is Wait, or ConnectionWait when it is zero.
func (o OpenOptions) WaitOrDefault() time.Duration {
	if o.Wait == 0 {
		return ConnectionWait
	}
	return o.Wait
}

// OptionsOpener is a driver that opens a session with OpenOptions. Every
// driver must be one: the conformance suite holds each to it, and the panel
// way opens no session otherwise.
type OptionsOpener interface {
	// OpenWith is Open with the options; with the zero options it is Open.
	OpenWith(ctx context.Context, target Target, secrets Secrets, o OpenOptions) (Session, error)
}

// OpenWith opens a session of d with the options: through Open when they ask
// nothing, through OpenWith otherwise. A driver that is not an OptionsOpener
// is refused with CodeNotSupported, before any connection is made.
func OpenWith(ctx context.Context, d Driver, target Target, secrets Secrets, o OpenOptions) (Session, error) {
	if err := o.Check(); err != nil {
		return nil, err
	}
	if o.zero() {
		return d.Open(ctx, target, secrets)
	}
	oo, ok := d.(OptionsOpener)
	if !ok {
		return nil, &Error{Code: CodeNotSupported, Position: -1,
			Message: "this driver cannot hold a sign-in to a budget of connections or refuse a privileged user"}
	}
	return oo.OpenWith(ctx, target, secrets, o)
}
