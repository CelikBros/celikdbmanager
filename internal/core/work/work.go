// Package work holds the engine sessions and consoles of one person who is
// already let in, with a set of connections they may use.
//
// It knows nothing of how the person was let in: no password, cookie or file.
// On its own the tool hands it the saved connections of the signed-in person;
// inside CelikPanel the panel will hand it the connections its ticket names. In
// both cases the connections come through a Source.
package work

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Errors of the workspace. Everything an engine reports comes back as the
// driver's *engine.Error instead.
var (
	// ErrUnknownConnection: the source has no connection by that identifier.
	ErrUnknownConnection = errors.New("there is no such connection")
	// ErrUnknownDriver: the connection names a driver this program lacks.
	ErrUnknownDriver = errors.New("the connection names a driver this program does not have")
	// ErrUnknownConsole: there is no such console, or it was closed (by
	// request, by idleness, or with its connection).
	ErrUnknownConsole = errors.New("there is no such console")
	// ErrBusy: the console is running a script already.
	ErrBusy = errors.New("the console is running a script")
	// ErrEmptyScript: the script holds no statement.
	ErrEmptyScript = errors.New("the script holds no statement")
	// ErrEnded: the workspace was closed: the person's sign-in has ended.
	ErrEnded = errors.New("the sign-in has ended")
	// ErrTooManyConsoles: the connection or the sign-in has as many open
	// consoles as it may (MaxConsolesPerConnection, MaxConsoles).
	ErrTooManyConsoles = errors.New("too many open consoles")
	// ErrNotOpen: the connection has no open engine session, and the request
	// may not open one; or its open work was closed (by request, or because
	// the connection was edited or deleted) while the request was at work on
	// it, or signing in to it.
	ErrNotOpen = errors.New("the connection is not open")
	// ErrTooManyConnections: the workspace has as many connections open, or
	// being opened, as it may (MaxConnections).
	ErrTooManyConnections = errors.New("too many open connections")
	// ErrTooManyTests: the workspace has as many connection tests under way
	// as it may (MaxTests).
	ErrTooManyTests = errors.New("too many connection tests under way")
)

// The most consoles open at once. Each console is a database connection of its
// own, so without a bound one person could use up the server's connections for
// everybody.
const (
	// MaxConsolesPerConnection bounds the consoles open on one connection.
	MaxConsolesPerConnection = 8
	// MaxConsoles bounds the consoles open in one workspace (one sign-in).
	MaxConsoles = 24
	// MaxConnections bounds the connections open in one workspace, those
	// being opened included: each holds an engine session.
	MaxConnections = 16
	// MaxTests bounds the connection tests under way in one workspace: each
	// holds an engine sign-in while it lasts.
	MaxTests = 2
)

// Source gives what opening a connection needs, by its identifier: its target
// and secrets, and about, which the workspace keeps with the open work and
// hands back unchanged (see Opened and Console.About). The program gives the
// saved connection's settings as about, read in the same step as the target, so
// that what is shown of an open connection is what it was opened with, never
// what the store holds later. It returns ErrUnknownConnection for one it does
// not have.
type Source func(id string) (target engine.Target, secrets engine.Secrets, about any, err error)

// ConsoleIdle is how long a console may go without running anything before it
// is closed. Closing it rolls back a transaction the person left open, so that
// a forgotten window does not hold locks on the server.
const ConsoleIdle = 10 * time.Minute

// closeWait bounds how long whoever closes something waits for it to be
// closed: a console whose statement was told to stop, an engine session, a
// whole workspace. Every driver method honours its context and Close returns,
// so this is only a guard against a driver that does not; what has not closed
// by then is left to close in the background (see waitClosed). Tests shorten
// it.
var closeWait = 10 * time.Second

// closeInBackground closes c in the background and returns a channel that is
// closed once it is.
func closeInBackground(c io.Closer) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = c.Close()
	}()
	return done
}

// waitClosed waits until every channel is closed, at most closeWait in all,
// and reports whether they all were. What has not closed by then goes on
// closing in the background.
func waitClosed(closing ...<-chan struct{}) bool {
	limit := time.NewTimer(closeWait)
	defer limit.Stop()
	for _, ch := range closing {
		select {
		case <-ch:
		case <-limit.C:
			return false
		}
	}
	return true
}

// Options configure a workspace.
type Options struct {
	Registry *engine.Registry
	Source   Source
	// Now is the clock; time.Now when nil. Tests move it.
	Now func() time.Time
	// ConsoleIdle overrides the console idle limit; ConsoleIdle when zero.
	ConsoleIdle time.Duration
	// AboutCost, when set, says what an about (see Source) counts against
	// a run's budget, as the caller's answer writes it: a confirmation
	// answer repeats the console's about and path, and must stay within
	// RunBudget with the statements it lists.
	AboutCost func(about any) int
	// TokenKey signs confirmation tokens. It must be random and live no
	// longer than the process; a random key is made when it is nil.
	TokenKey []byte
	// PlaceTimeout overrides the bound on asking a console's place
	// (engine.PlaceTimeout) (tests).
	PlaceTimeout time.Duration
	// Open are the options every session of the workspace is opened with
	// (engine.OpenWith): the panel's way asks for a budget of connections
	// and the refusal of a privileged user; the zero value opens with
	// Driver.Open.
	Open engine.OpenOptions
}

// Workspace is the open work of one person.
type Workspace struct {
	reg         *engine.Registry
	source      Source
	now         func() time.Time
	consoleIdle time.Duration
	tokenKey    []byte
	aboutCost   func(about any) int
	// placeTimeout bounds Console.Place (see Console.where).
	placeTimeout time.Duration
	// openOptions are Options.Open.
	openOptions engine.OpenOptions

	// ctx ends, with ErrEnded as its cause, when the workspace is closed:
	// every engine call, sign-in and connection test of the workspace runs
	// under a context that ends with it (see Call and Test).
	ctx    context.Context
	cancel context.CancelCauseFunc

	mu     sync.Mutex
	closed bool
	conns  map[string]*conn
	// pending counts the consoles being opened, over every connection, so
	// that two requests together cannot pass the bound.
	pending int
	// tests counts the connection tests under way.
	tests int
}

// conn is one connection of the workspace and what is open on it.
type conn struct {
	id string
	// opening serialises opening the engine session, so that two requests
	// arriving together sign in once.
	opening sync.Mutex

	// ctx ends when the entry is closed or given up, with ErrNotOpen as its
	// cause, or with the workspace (ErrEnded). The sign-in and every call on
	// the entry's session run under a context that ends with it.
	ctx    context.Context
	cancel context.CancelCauseFunc

	// Guarded by Workspace.mu.
	driver  engine.Driver
	session engine.Session
	// calls counts the calls under way on the session (see Call). The
	// session is closed only once they have returned: the contract promises
	// nothing of a session closed under a call. drained is made by shut
	// when calls are under way, and closed when the last one returns.
	calls   int
	drained chan struct{}
	// about is what the Source gave with the target the session was opened
	// with.
	about    any
	consoles map[string]*Console
	gone     bool
	// pending counts the consoles being opened on this connection.
	pending int
	// plans are the planned changes kept for their run (change.go).
	plans map[string]*heldPlan
}

// New returns an empty workspace.
func New(o Options) *Workspace {
	w := &Workspace{
		reg:          o.Registry,
		source:       o.Source,
		now:          o.Now,
		consoleIdle:  o.ConsoleIdle,
		tokenKey:     o.TokenKey,
		aboutCost:    o.AboutCost,
		conns:        make(map[string]*conn),
		placeTimeout: o.PlaceTimeout,
		openOptions:  o.Open,
	}
	if w.placeTimeout == 0 {
		w.placeTimeout = engine.PlaceTimeout
	}
	if w.now == nil {
		w.now = time.Now
	}
	if w.consoleIdle == 0 {
		w.consoleIdle = ConsoleIdle
	}
	if w.tokenKey == nil {
		w.tokenKey = NewTokenKey()
	}
	w.ctx, w.cancel = context.WithCancelCause(context.Background())
	return w
}

// newConn returns a new entry for a connection.
func (w *Workspace) newConn(id string) *conn {
	ctx, cancel := context.WithCancelCause(w.ctx)
	return &conn{id: id, consoles: make(map[string]*Console), ctx: ctx, cancel: cancel}
}

// merge returns a context that ends when ctx ends or when other ends; when
// other ends first, its cause is the new context's cause. stop must be called
// when the context is no longer used.
func merge(ctx, other context.Context) (merged context.Context, stop func()) {
	m, cancel := context.WithCancelCause(ctx)
	unhook := context.AfterFunc(other, func() { cancel(context.Cause(other)) })
	return m, func() {
		unhook()
		cancel(context.Canceled)
	}
}

// interruption returns why ctx ended, when it ended because the workspace was
// closed (ErrEnded) or the connection's open work was (ErrNotOpen).
func interruption(ctx context.Context) error {
	cause := context.Cause(ctx)
	if errors.Is(cause, ErrEnded) || errors.Is(cause, ErrNotOpen) {
		return cause
	}
	return nil
}

// targetCost is what a console's about and path count against each of its
// runs' budgets (see Console.fixedCost).
func (w *Workspace) targetCost(about any, path engine.Path) int {
	n := targetOverhead + pathCost(path)
	if w.aboutCost != nil {
		n += w.aboutCost(about)
	}
	return n
}

// NewTokenKey returns a random key for confirmation tokens.
func NewTokenKey() []byte {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		panic(err) // crypto/rand does not fail on a supported system
	}
	return key
}

func randomID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// Session returns the open engine session of a connection, signing in on
// first use. The session stays open until CloseConnection or Close. A
// connection that is not open yet is refused with ErrTooManyConnections when
// MaxConnections are open or being opened already.
//
// A session is only ever stored on the entry that is the connection's entry in
// the workspace at that moment, so that CloseConnection and Close always find
// it. A request that waited behind another one's sign-in and finds, once its
// turn comes, that the entry it waited on is no longer the connection's (that
// sign-in failed, or the connection was closed, edited or deleted meanwhile)
// starts again and makes its own attempt.
func (w *Workspace) Session(ctx context.Context, id string) (engine.Session, engine.Driver, error) {
	s, d, _, err := w.Opened(ctx, id)
	return s, d, err
}

// Opened is Session, and also answers what the Source gave with the target the
// session was opened with (see Source), from the same open work.
func (w *Workspace) Opened(ctx context.Context, id string) (engine.Session, engine.Driver, any, error) {
	s, d, about, _, err := w.opened(ctx, id)
	return s, d, about, err
}

// opened is Opened, and also returns the entry the session belongs to.
func (w *Workspace) opened(ctx context.Context, id string) (engine.Session, engine.Driver, any, *conn, error) {
	for {
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return nil, nil, nil, nil, ErrEnded
		}
		c := w.conns[id]
		if c == nil {
			// Every entry is a connection open or being opened: one
			// whose sign-in failed is removed (see sessionOf).
			if len(w.conns) >= MaxConnections {
				w.mu.Unlock()
				return nil, nil, nil, nil, ErrTooManyConnections
			}
			c = w.newConn(id)
			w.conns[id] = c
		}
		w.mu.Unlock()

		s, d, about, again, err := w.sessionOf(ctx, c)
		if !again {
			return s, d, about, c, err
		}
	}
}

// sessionOf returns the session of one entry, signing in when it has none. It
// answers again when the entry is no longer the connection's entry.
//
// The sign-in runs under a context that ends with the entry (and so with the
// workspace) as well as with ctx: a sign-in under way when the person signs
// out, or when the connection is closed, edited or deleted, is stopped, not
// left to run to its end.
func (w *Workspace) sessionOf(ctx context.Context, c *conn) (s engine.Session, d engine.Driver, about any, again bool, err error) {
	c.opening.Lock()
	defer c.opening.Unlock()

	w.mu.Lock()
	switch {
	case w.closed:
		w.mu.Unlock()
		return nil, nil, nil, false, ErrEnded
	case w.conns[c.id] != c:
		w.mu.Unlock()
		return nil, nil, nil, true, nil
	case c.session != nil:
		s, d, about := c.session, c.driver, c.about
		w.mu.Unlock()
		return s, d, about, false, nil
	}
	w.mu.Unlock()

	signInCtx, stop := merge(ctx, c.ctx)
	s, d, about, err = w.open(signInCtx, c.id)
	stop()
	w.mu.Lock()
	defer w.mu.Unlock()
	if err != nil {
		// An entry without a session is never left behind, so identifiers
		// that name no connection do not pile up.
		if w.conns[c.id] == c && c.session == nil {
			delete(w.conns, c.id)
			c.cancel(ErrNotOpen)
		}
		switch {
		case w.closed:
			return nil, nil, nil, false, ErrEnded
		case c.gone:
			return nil, nil, nil, false, ErrNotOpen
		}
		return nil, nil, nil, false, err
	}
	if w.closed || c.gone || w.conns[c.id] != c {
		// The work was ended, or the connection closed, edited or deleted,
		// while the sign-in was under way: what it opened is given up at
		// once, never stored where nothing would close it.
		_ = s.Close()
		if w.closed {
			return nil, nil, nil, false, ErrEnded
		}
		return nil, nil, nil, false, ErrNotOpen
	}
	c.session, c.driver, c.about = s, d, about
	return s, d, about, false, nil
}

func (w *Workspace) open(ctx context.Context, id string) (engine.Session, engine.Driver, any, error) {
	target, secrets, about, err := w.source(id)
	if err != nil {
		return nil, nil, nil, err
	}
	d, ok := w.reg.Driver(target.Driver)
	if !ok {
		return nil, nil, nil, ErrUnknownDriver
	}
	s, err := engine.OpenWith(ctx, d, target, secrets, w.openOptions)
	if err != nil {
		return nil, nil, nil, err
	}
	return s, d, about, nil
}

// Test signs in to a database with what a connection form holds, and signs out
// again at once; it returns what answered. Nothing of it is kept. At most
// MaxTests tests are under way at once in a workspace; one more is refused at
// once with ErrTooManyTests.
func (w *Workspace) Test(ctx context.Context, d engine.Driver, target engine.Target, secrets engine.Secrets) (engine.Server, error) {
	w.mu.Lock()
	switch {
	case w.closed:
		w.mu.Unlock()
		return engine.Server{}, ErrEnded
	case w.tests >= MaxTests:
		w.mu.Unlock()
		return engine.Server{}, ErrTooManyTests
	}
	w.tests++
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		w.tests--
		w.mu.Unlock()
	}()
	// The test is part of the workspace's open work: it ends when the
	// workspace is closed, so that a sign-in to the database, and the
	// password it was sent, are not kept past the person's sign-in.
	testCtx, stop := merge(ctx, w.ctx)
	defer stop()
	s, err := d.Open(testCtx, target, secrets)
	if s != nil && err == nil && w.ctx.Err() != nil {
		_ = s.Close()
	}
	if w.ctx.Err() != nil {
		return engine.Server{}, ErrEnded
	}
	if err != nil {
		return engine.Server{}, err
	}
	server := s.Server()
	_ = s.Close()
	return server, nil
}

// IsOpen reports whether the connection has an open engine session.
func (w *Workspace) IsOpen(id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	c := w.conns[id]
	return c != nil && c.session != nil
}

// CloseConnection closes the engine session of a connection and every console
// on it. A connection that is not open is left as it is.
func (w *Workspace) CloseConnection(id string) {
	w.mu.Lock()
	c := w.conns[id]
	if c != nil {
		delete(w.conns, id)
		c.gone = true
	}
	w.mu.Unlock()
	if c != nil {
		waitClosed(w.shut(c, ErrNotOpen))
	}
}

// Close ends the workspace: every console and engine session is closed, and
// every later call answers ErrEnded. It waits for the closing at most
// closeWait; what is not closed by then is closed in the background (see
// Console.shut). It implements io.Closer.
func (w *Workspace) Close() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	conns := make([]*conn, 0, len(w.conns))
	for id, c := range w.conns {
		c.gone = true
		conns = append(conns, c)
		delete(w.conns, id)
	}
	w.mu.Unlock()
	// Every call, sign-in and test under way is told to stop first, so
	// that the closing below does not wait for them to run to their end.
	w.cancel(ErrEnded)

	closing := make([]<-chan struct{}, 0, len(conns))
	for _, c := range conns {
		closing = append(closing, w.shut(c, ErrEnded))
	}
	waitClosed(closing...)
	return nil
}

// shut closes what is open on a connection that is already marked gone, in the
// background, and returns a channel that is closed once all of it is. cause
// is why: ErrNotOpen, or ErrEnded when the workspace is closed.
func (w *Workspace) shut(c *conn, cause error) <-chan struct{} {
	// The calls and the sign-in under way on the entry are told to stop.
	c.cancel(cause)
	w.mu.Lock()
	consoles := make([]*Console, 0, len(c.consoles))
	for cid, k := range c.consoles {
		consoles = append(consoles, k)
		delete(c.consoles, cid)
	}
	session := c.session
	c.session = nil
	if c.calls > 0 && c.drained == nil {
		c.drained = make(chan struct{})
	}
	drained := c.drained
	w.mu.Unlock()

	// Consoles first, each after its running statement has returned (see
	// Console.shut), and the session once every console is closed and every
	// call on it has returned, so that it is not closed underneath either.
	closing := make([]<-chan struct{}, 0, len(consoles)+1)
	for _, k := range consoles {
		closing = append(closing, k.shut())
	}
	if drained != nil {
		closing = append(closing, drained)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, ch := range closing {
			<-ch
		}
		if session != nil {
			_ = session.Close()
		}
	}()
	return done
}

// Call is one call on the engine session of a connection's open work. Ctx is
// the context to make it under: it ends with the context the call was asked
// with, when the connection's open work is closed (CloseConnection, which an
// edit or a deletion of the connection does) and when the workspace is closed
// (the person's sign-in has ended). Done must be called once the call has
// returned and its results have been read; the session is not closed before.
type Call struct {
	Session engine.Session
	Driver  engine.Driver
	// About is what the Source gave with the target the session was opened
	// with (see Source).
	About any
	Ctx   context.Context

	w    *Workspace
	c    *conn
	stop func()
	once sync.Once
}

// Done ends the call.
func (call *Call) Done() {
	call.once.Do(func() {
		call.stop()
		w, c := call.w, call.c
		w.mu.Lock()
		c.calls--
		if c.calls == 0 && c.drained != nil {
			close(c.drained)
		}
		w.mu.Unlock()
	})
}

// Interrupted returns ErrEnded when the call's context ended because the
// workspace was closed, ErrNotOpen when it ended because the connection's
// open work was closed, and nil otherwise. A call that was interrupted is
// answered with that error, whatever it returned: what it read belongs to work
// that has ended.
func (call *Call) Interrupted() error { return interruption(call.Ctx) }

// Call starts a call on the engine session of a connection, signing in on
// first use (see Session).
func (w *Workspace) Call(ctx context.Context, id string) (*Call, error) {
	s, d, about, c, err := w.opened(ctx, id)
	if err != nil {
		return nil, err
	}
	return w.track(ctx, c, s, d, about)
}

// CallOpen is Call on a connection that is open already: it never signs in,
// and answers ErrNotOpen when the connection is not open. It is for requests
// that must not open a connection by themselves, such as one a screen refreshes
// on its own.
func (w *Workspace) CallOpen(ctx context.Context, id string) (*Call, error) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil, ErrEnded
	}
	c := w.conns[id]
	if c == nil || c.session == nil {
		w.mu.Unlock()
		return nil, ErrNotOpen
	}
	s, d, about := c.session, c.driver, c.about
	w.mu.Unlock()
	return w.track(ctx, c, s, d, about)
}

// track counts a call on an entry's session, if the entry still holds it.
func (w *Workspace) track(ctx context.Context, c *conn, s engine.Session, d engine.Driver, about any) (*Call, error) {
	w.mu.Lock()
	switch {
	case w.closed:
		w.mu.Unlock()
		return nil, ErrEnded
	case c.gone || c.session != s:
		w.mu.Unlock()
		return nil, ErrNotOpen
	}
	c.calls++
	w.mu.Unlock()
	callCtx, stop := merge(ctx, c.ctx)
	return &Call{Session: s, Driver: d, About: about, Ctx: callCtx, w: w, c: c, stop: stop}, nil
}

// NewConsole opens a console on a connection, inside the given container, and
// returns its identifier. It answers ErrTooManyConsoles when the connection
// already has MaxConsolesPerConnection consoles open, or the workspace
// MaxConsoles; consoles idle past their limit are closed first and do not count.
func (w *Workspace) NewConsole(ctx context.Context, connID string, scope engine.Path) (string, error) {
	// Opening the engine console is a call on the session (see Call): it is
	// stopped when the work ends, and the session is not closed under it.
	call, err := w.Call(ctx, connID)
	if err != nil {
		return "", err
	}
	defer call.Done()
	s := call.Session
	w.Sweep()

	// A place is taken before the engine console is opened, so that never
	// more engine consoles exist than the bounds allow, not even for a
	// moment.
	w.mu.Lock()
	c := w.conns[connID]
	if w.closed || c == nil || c.gone || c.session != s {
		closed := w.closed
		w.mu.Unlock()
		if closed {
			return "", ErrEnded
		}
		return "", ErrNotOpen
	}
	total := w.pending
	for _, other := range w.conns {
		total += len(other.consoles)
	}
	if len(c.consoles)+c.pending >= MaxConsolesPerConnection || total >= MaxConsoles {
		w.mu.Unlock()
		return "", ErrTooManyConsoles
	}
	c.pending++
	w.pending++
	w.mu.Unlock()
	// The place is given back in the same locked step that keeps the new
	// console, so that the bound holds between the two; if the driver panics,
	// the deferred call gives it back instead, so that a place is never lost.
	released := false
	defer func() {
		if !released {
			w.mu.Lock()
			c.pending--
			w.pending--
			w.mu.Unlock()
		}
	}()

	ec, err := s.Console(call.Ctx, scope)

	w.mu.Lock()
	c.pending--
	w.pending--
	released = true
	if err != nil {
		w.mu.Unlock()
		if cut := call.Interrupted(); cut != nil {
			return "", cut
		}
		return "", err
	}
	if w.closed || c.gone || w.conns[connID] != c || c.session != s {
		closed := w.closed
		w.mu.Unlock()
		waitClosed(closeInBackground(ec))
		if closed {
			return "", ErrEnded
		}
		return "", ErrNotOpen
	}
	k := &Console{
		id:           randomID(),
		connID:       connID,
		ec:           ec,
		w:            w,
		about:        c.about,
		path:         slices.Clone(scope),
		fixedCost:    w.targetCost(c.about, scope),
		last:         w.now(),
		engineClosed: make(chan struct{}),
	}
	c.consoles[k.id] = k
	w.mu.Unlock()
	return k.id, nil
}

// Console returns an open console. A console that has been idle past the
// limit is closed here and reported as unknown, even if the sweep has not come
// to it yet.
func (w *Workspace) Console(connID, consoleID string) (*Console, error) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil, ErrEnded
	}
	c := w.conns[connID]
	var k *Console
	if c != nil {
		k = c.consoles[consoleID]
	}
	if k == nil {
		w.mu.Unlock()
		return nil, ErrUnknownConsole
	}
	if k.idle(w.now(), w.consoleIdle) {
		delete(c.consoles, consoleID)
		w.mu.Unlock()
		waitClosed(k.shut())
		return nil, ErrUnknownConsole
	}
	w.mu.Unlock()
	return k, nil
}

// CloseConsole closes one console, stopping what it runs.
func (w *Workspace) CloseConsole(connID, consoleID string) error {
	w.mu.Lock()
	c := w.conns[connID]
	var k *Console
	if c != nil {
		k = c.consoles[consoleID]
		delete(c.consoles, consoleID)
	}
	w.mu.Unlock()
	if k == nil {
		return ErrUnknownConsole
	}
	waitClosed(k.shut())
	return nil
}

// Sweep closes every console that has been idle past the limit. The program
// calls it now and then, so that an idle console is closed even when nobody
// asks for it again.
func (w *Workspace) Sweep() {
	now := w.now()
	var idle []*Console
	w.mu.Lock()
	for _, c := range w.conns {
		for cid, k := range c.consoles {
			if k.idle(now, w.consoleIdle) {
				idle = append(idle, k)
				delete(c.consoles, cid)
			}
		}
	}
	w.mu.Unlock()
	// Waited for, at most closeWait, so that the idle consoles are gone
	// before NewConsole opens another (see there).
	closing := make([]<-chan struct{}, 0, len(idle))
	for _, k := range idle {
		closing = append(closing, k.shut())
	}
	waitClosed(closing...)
}
