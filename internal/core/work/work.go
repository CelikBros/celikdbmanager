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
	"sync"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Errors of the workspace. Everything an engine reports comes back as the
// driver's *engine.Error instead.
var (
	// ErrUnknownConnection: the source has no connection by that identifier,
	// or it was closed while it was being opened.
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
	// may not open one.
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

// Source gives the target and secrets of a connection by its identifier. It
// returns ErrUnknownConnection for one it does not have.
type Source func(id string) (engine.Target, engine.Secrets, error)

// ConsoleIdle is how long a console may go without running anything before it
// is closed. Closing it rolls back a transaction the person left open, so that
// a forgotten window does not hold locks on the server.
const ConsoleIdle = 10 * time.Minute

// closeWait bounds how long closing a console waits for its running statement
// to give up after being told to stop. Every driver method honours its context,
// so this is only a guard against a driver that does not.
const closeWait = 10 * time.Second

// Options configure a workspace.
type Options struct {
	Registry *engine.Registry
	Source   Source
	// Now is the clock; time.Now when nil. Tests move it.
	Now func() time.Time
	// ConsoleIdle overrides the console idle limit; ConsoleIdle when zero.
	ConsoleIdle time.Duration
	// TokenKey signs confirmation tokens. It must be random and live no
	// longer than the process; a random key is made when it is nil.
	TokenKey []byte
}

// Workspace is the open work of one person.
type Workspace struct {
	reg         *engine.Registry
	source      Source
	now         func() time.Time
	consoleIdle time.Duration
	tokenKey    []byte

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

	// Guarded by Workspace.mu.
	driver   engine.Driver
	session  engine.Session
	consoles map[string]*Console
	gone     bool
	// pending counts the consoles being opened on this connection.
	pending int
}

// New returns an empty workspace.
func New(o Options) *Workspace {
	w := &Workspace{
		reg:         o.Registry,
		source:      o.Source,
		now:         o.Now,
		consoleIdle: o.ConsoleIdle,
		tokenKey:    o.TokenKey,
		conns:       make(map[string]*conn),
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
	return w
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
	for {
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return nil, nil, ErrEnded
		}
		c := w.conns[id]
		if c == nil {
			// Every entry is a connection open or being opened: one
			// whose sign-in failed is removed (see sessionOf).
			if len(w.conns) >= MaxConnections {
				w.mu.Unlock()
				return nil, nil, ErrTooManyConnections
			}
			c = &conn{id: id, consoles: make(map[string]*Console)}
			w.conns[id] = c
		}
		w.mu.Unlock()

		s, d, again, err := w.sessionOf(ctx, c)
		if !again {
			return s, d, err
		}
	}
}

// sessionOf returns the session of one entry, signing in when it has none. It
// answers again when the entry is no longer the connection's entry.
func (w *Workspace) sessionOf(ctx context.Context, c *conn) (s engine.Session, d engine.Driver, again bool, err error) {
	c.opening.Lock()
	defer c.opening.Unlock()

	w.mu.Lock()
	switch {
	case w.closed:
		w.mu.Unlock()
		return nil, nil, false, ErrEnded
	case w.conns[c.id] != c:
		w.mu.Unlock()
		return nil, nil, true, nil
	case c.session != nil:
		s, d := c.session, c.driver
		w.mu.Unlock()
		return s, d, false, nil
	}
	w.mu.Unlock()

	s, d, err = w.open(ctx, c.id)
	w.mu.Lock()
	defer w.mu.Unlock()
	if err != nil {
		// An entry without a session is never left behind, so identifiers
		// that name no connection do not pile up.
		if w.conns[c.id] == c && c.session == nil {
			delete(w.conns, c.id)
		}
		return nil, nil, false, err
	}
	if w.closed || c.gone || w.conns[c.id] != c {
		// The work was ended, or the connection closed, edited or deleted,
		// while the sign-in was under way: what it opened is given up at
		// once, never stored where nothing would close it.
		_ = s.Close()
		if w.closed {
			return nil, nil, false, ErrEnded
		}
		return nil, nil, false, ErrUnknownConnection
	}
	c.session, c.driver = s, d
	return s, d, false, nil
}

func (w *Workspace) open(ctx context.Context, id string) (engine.Session, engine.Driver, error) {
	target, secrets, err := w.source(id)
	if err != nil {
		return nil, nil, err
	}
	d, ok := w.reg.Driver(target.Driver)
	if !ok {
		return nil, nil, ErrUnknownDriver
	}
	s, err := d.Open(ctx, target, secrets)
	if err != nil {
		return nil, nil, err
	}
	return s, d, nil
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
	s, err := d.Open(ctx, target, secrets)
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
		w.shut(c)
	}
}

// Close ends the workspace: every console and engine session is closed, and
// every later call answers ErrEnded. It implements io.Closer.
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

	var wg sync.WaitGroup
	for _, c := range conns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.shut(c)
		}()
	}
	wg.Wait()
	return nil
}

// shut closes what is open on a connection that is already marked gone.
func (w *Workspace) shut(c *conn) {
	w.mu.Lock()
	consoles := make([]*Console, 0, len(c.consoles))
	for cid, k := range c.consoles {
		consoles = append(consoles, k)
		delete(c.consoles, cid)
	}
	session := c.session
	c.session = nil
	w.mu.Unlock()

	// Consoles first, each after its running statement has stopped, so that
	// no console is closed underneath a statement and the session is not
	// closed underneath a console.
	var wg sync.WaitGroup
	for _, k := range consoles {
		wg.Add(1)
		go func() {
			defer wg.Done()
			k.shut()
		}()
	}
	wg.Wait()
	if session != nil {
		_ = session.Close()
	}
}

// NewConsole opens a console on a connection, inside the given container, and
// returns its identifier. It answers ErrTooManyConsoles when the connection
// already has MaxConsolesPerConnection consoles open, or the workspace
// MaxConsoles; consoles idle past their limit are closed first and do not count.
func (w *Workspace) NewConsole(ctx context.Context, connID string, scope engine.Path) (string, error) {
	s, _, err := w.Session(ctx, connID)
	if err != nil {
		return "", err
	}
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
		return "", ErrUnknownConnection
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

	ec, err := s.Console(ctx, scope)

	w.mu.Lock()
	c.pending--
	w.pending--
	released = true
	if err != nil {
		w.mu.Unlock()
		return "", err
	}
	if w.closed || c.gone || w.conns[connID] != c || c.session != s {
		closed := w.closed
		w.mu.Unlock()
		_ = ec.Close()
		if closed {
			return "", ErrEnded
		}
		return "", ErrUnknownConnection
	}
	k := &Console{
		id:     randomID(),
		connID: connID,
		ec:     ec,
		w:      w,
		last:   w.now(),
	}
	c.consoles[k.id] = k
	w.mu.Unlock()
	return k.id, nil
}

// OpenSession returns the engine session of a connection only when it is open
// already, and ErrNotOpen otherwise. It never signs in: it is for requests that
// must not open a connection by themselves, such as one a screen refreshes on
// its own.
func (w *Workspace) OpenSession(id string) (engine.Session, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil, ErrEnded
	}
	c := w.conns[id]
	if c == nil || c.session == nil {
		return nil, ErrNotOpen
	}
	return c.session, nil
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
		k.shut()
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
	k.shut()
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
	for _, k := range idle {
		k.shut()
	}
}
