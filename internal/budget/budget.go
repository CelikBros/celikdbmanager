// Package budget keeps one session of a driver to a budget of connections to
// its server (engine.OpenOptions.Connections). The drivers use it; the core
// never does. It holds two counts, both bounded by the budget:
//
//   - places: the pieces of work under way that need a connection, each a
//     call of the session (a listing, a read, a count, ...) or an open
//     console, which keeps its place for as long as it is open. Work that
//     finds every place taken waits at most the budget's wait, and is then
//     refused with engine.CodeConnectionBusy, saying what holds the places.
//   - slots: the connections to the server that are open, idle ones in a
//     pool included. A connection takes its slot before it is dialled and
//     gives it back when its socket is closed (Conn), so the count is what
//     the server sees, whatever the client library does with it. Work that
//     finds every slot taken first has the driver close the connections it
//     keeps idle (SetEvict), then waits as for a place.
//
// A place is held by one piece of work, and a piece of work uses at most one
// connection at a time, so with the places bounded the slots are taken only by
// work that holds a place, by idle connections, and for a moment by a
// connection being closed.
package budget

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Budget is the budget of one session. A nil *Budget is no budget: every
// method then does nothing, takes nothing and refuses nothing.
type Budget struct {
	max  int
	wait time.Duration

	mu     sync.Mutex
	held   int
	places map[*Place]struct{}
	// freed is closed, and replaced, whenever a place or a slot is given
	// back, so that every waiter looks again.
	freed chan struct{}
	evict func()
}

// New returns the budget the options ask for, or nil when they ask none.
func New(o engine.OpenOptions) *Budget {
	if o.Connections <= 0 {
		return nil
	}
	return &Budget{max: o.Connections, wait: o.WaitOrDefault(), places: map[*Place]struct{}{}, freed: make(chan struct{})}
}

// Max is the budget's number of connections, 0 for no budget.
func (b *Budget) Max() int {
	if b == nil {
		return 0
	}
	return b.max
}

// SetEvict gives the budget the driver's way of closing the connections it
// keeps idle; it is called, outside the budget's lock, when a connection is
// wanted and every slot is taken.
func (b *Budget) SetEvict(evict func()) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.evict = evict
	b.mu.Unlock()
}

// broadcast wakes every waiter. b.mu is held.
func (b *Budget) broadcast() {
	close(b.freed)
	b.freed = make(chan struct{})
}

// Place is one piece of work that holds a connection of the budget, or may.
type Place struct {
	b     *Budget
	word  string
	state func() string
	once  sync.Once
}

// Enter takes a place for a piece of work, waiting at most the budget's wait
// while every place is taken; word says what holds it (engine.DetailConsole,
// engine.DetailRequest). It answers engine.CodeConnectionBusy when the wait
// passes, and ctx's error when ctx ends first. With no budget it answers nil.
func (b *Budget) Enter(ctx context.Context, word string) (*Place, error) {
	if b == nil {
		return nil, nil
	}
	timer := time.NewTimer(b.wait)
	defer timer.Stop()
	for {
		b.mu.Lock()
		if len(b.places) < b.max {
			p := &Place{b: b, word: word}
			b.places[p] = struct{}{}
			b.mu.Unlock()
			return p, nil
		}
		freed := b.freed
		b.mu.Unlock()
		select {
		case <-freed:
		case <-timer.C:
			return nil, b.busy()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Wait is how long work waits for a place or a slot of the budget; 0 for no
// budget.
func (b *Budget) Wait() time.Duration {
	if b == nil {
		return 0
	}
	return b.wait
}

// Busy is the refusal of work that waited for a connection past its bound,
// saying what holds the budget's places now: for a driver whose client
// library keeps a wait of its own (a pool's bound), which the driver bounds
// and answers so. Nil for no budget.
func (b *Budget) Busy() error {
	if b == nil {
		return nil
	}
	return b.busy()
}

// Describe gives the place a word that may change, asked whenever the budget
// says what holds it (a console with or without an open transaction).
func (p *Place) Describe(state func() string) {
	if p == nil {
		return
	}
	p.b.mu.Lock()
	p.state = state
	p.b.mu.Unlock()
}

// Leave gives the place back. It may be called more than once, and on nil.
func (p *Place) Leave() {
	if p == nil {
		return
	}
	p.once.Do(func() {
		b := p.b
		b.mu.Lock()
		delete(b.places, p)
		b.broadcast()
		b.mu.Unlock()
	})
}

// order is the order in which the words are said, the weightiest first.
var order = []string{engine.DetailConsoleTransaction, engine.DetailConsole, engine.DetailRequest}

// says is each word in plain words.
var says = map[string]string{
	engine.DetailConsoleTransaction: "a console with an open transaction (commit it or roll it back, or close the console; " +
		"it is never ended to make room)",
	engine.DetailConsole: "an open console (close it to free its connection)",
	engine.DetailRequest: "another request of this sign-in that is still under way (it gives its connection back when it ends)",
}

// busy is the refusal of work that waited past the wait, saying what holds the
// places as it stands now.
func (b *Budget) busy() *engine.Error {
	// The words that may change are asked outside the lock: a console's
	// answer takes the console's own lock.
	type holder struct {
		word  string
		state func() string
	}
	b.mu.Lock()
	holders := make([]holder, 0, len(b.places))
	for p := range b.places {
		holders = append(holders, holder{p.word, p.state})
	}
	b.mu.Unlock()
	seen := map[string]bool{}
	for _, h := range holders {
		w := h.word
		if h.state != nil {
			w = h.state()
		}
		seen[w] = true
	}
	var details, words []string
	for _, w := range order {
		if seen[w] {
			details = append(details, w)
			words = append(words, says[w])
		}
	}
	if len(details) == 0 {
		// Every place is free and the slots are not: connections are being
		// closed, or a stop holds one for a moment.
		details = []string{engine.DetailRequest}
		words = []string{says[engine.DetailRequest]}
	}
	noun := "connection"
	if b.max != 1 {
		noun = "connections"
	}
	return &engine.Error{Code: engine.CodeConnectionBusy, Position: -1, Details: details, Message: fmt.Sprintf(
		"this sign-in may hold %d %s to the database server, and every one is in use, by %s; the request waited %s, did nothing, and may be sent again once that is done",
		b.max, noun, strings.Join(words, ", and "), b.wait.Round(time.Second))}
}

// call is the work of one method call of a session: the place it holds, if
// any, and whether the call took it itself (and so gives it back).
type call struct {
	mu    sync.Mutex
	place *Place
	own   bool
}

type callKey struct{}

// Bind marks ctx as one call of the session, and returns the function that
// ends it, giving back the place the call took (Take). A ctx that is a call
// already is returned as it is, with a function that does nothing: the call
// is the outer one's.
func (b *Budget) Bind(ctx context.Context) (context.Context, func()) {
	if b == nil {
		return ctx, func() {}
	}
	if _, ok := ctx.Value(callKey{}).(*call); ok {
		return ctx, func() {}
	}
	c := &call{}
	return context.WithValue(ctx, callKey{}, c), func() {
		c.mu.Lock()
		p, own := c.place, c.own
		c.place = nil
		c.mu.Unlock()
		if own {
			p.Leave()
		}
	}
}

// Within makes the call ctx belongs to use the place p, which the caller keeps
// and gives back: Take then takes nothing. A ctx that is no call yet becomes
// one.
func Within(ctx context.Context, p *Place) context.Context {
	c, ok := ctx.Value(callKey{}).(*call)
	if !ok {
		c = &call{}
		ctx = context.WithValue(ctx, callKey{}, c)
	}
	c.mu.Lock()
	c.place, c.own = p, false
	c.mu.Unlock()
	return ctx
}

// errUnbound answers work that was not made under Bind: a defect of the
// driver, never of the caller.
var errUnbound = errors.New("budget: work outside a call of the session")

// Take makes sure the call ctx belongs to holds a place, entering one for it
// (engine.DetailRequest) when it holds none. Every piece of work takes one
// before it uses a connection.
func (b *Budget) Take(ctx context.Context) error {
	if b == nil {
		return nil
	}
	c, ok := ctx.Value(callKey{}).(*call)
	if !ok {
		return errUnbound
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.place != nil {
		return nil
	}
	p, err := b.Enter(ctx, engine.DetailRequest)
	if err != nil {
		return err
	}
	c.place, c.own = p, true
	return nil
}

type noWaitKey struct{}

// NoWait marks ctx so that a connection dialled under it takes a slot only if
// one is free now (after the idle connections are closed), and waits for none:
// for a stop, which must not wait behind the statement it stops.
func NoWait(ctx context.Context) context.Context { return context.WithValue(ctx, noWaitKey{}, true) }

// acquire takes a slot.
func (b *Budget) acquire(ctx context.Context) (func(), error) {
	noWait := ctx.Value(noWaitKey{}) != nil
	timer := time.NewTimer(b.wait)
	defer timer.Stop()
	evicted := false
	for {
		b.mu.Lock()
		if b.held < b.max {
			b.held++
			b.mu.Unlock()
			var once sync.Once
			return func() {
				once.Do(func() {
					b.mu.Lock()
					b.held--
					b.broadcast()
					b.mu.Unlock()
				})
			}, nil
		}
		freed, evict := b.freed, b.evict
		b.mu.Unlock()
		if !evicted && evict != nil {
			// Closing an idle connection gives its slot back at once
			// (Conn.Close); look again before waiting.
			evicted = true
			evict()
			continue
		}
		if noWait {
			return nil, b.busy()
		}
		select {
		case <-freed:
			evicted = false
		case <-timer.C:
			return nil, b.busy()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Dial makes a connection to the server with dial, holding a slot from before
// it is dialled until its socket is closed. With no budget it is dial.
func (b *Budget) Dial(ctx context.Context, dial func(context.Context) (net.Conn, error)) (net.Conn, error) {
	if b == nil {
		return dial(ctx)
	}
	release, err := b.acquire(ctx)
	if err != nil {
		return nil, err
	}
	nc, err := dial(ctx)
	if err != nil {
		release()
		return nil, err
	}
	return &Conn{Conn: nc, release: release}, nil
}

// Conn is a connection that holds a slot of the budget until it is closed.
type Conn struct {
	net.Conn
	mu      sync.Mutex
	closed  bool
	release func()
	tied    []*Place
}

// Close closes the socket and gives its slot back, with every place tied to
// it.
func (c *Conn) Close() error {
	err := c.Conn.Close()
	c.mu.Lock()
	first := !c.closed
	c.closed = true
	tied := c.tied
	c.tied = nil
	c.mu.Unlock()
	if first {
		c.release()
	}
	for _, p := range tied {
		p.Leave()
	}
	return err
}

// Tie gives p back when the connection is closed (at once, when it is closed
// already): a console's place lasts as long as its connection.
func (c *Conn) Tie(p *Place) {
	if p == nil {
		return
	}
	if c == nil {
		// No connection of the budget holds the place: it is given back
		// at once rather than kept for ever.
		p.Leave()
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		p.Leave()
		return
	}
	c.tied = append(c.tied, p)
	c.mu.Unlock()
}

// Closed reports whether the connection has been closed.
func (c *Conn) Closed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// SyscallConn hands over the socket's descriptor where the socket has one (a
// client library checks a pooled connection with it).
func (c *Conn) SyscallConn() (syscall.RawConn, error) {
	if sc, ok := c.Conn.(syscall.Conn); ok {
		return sc.SyscallConn()
	}
	return nil, errors.ErrUnsupported
}

// Held is the number of slots taken, for tests.
func (b *Budget) Held() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.held
}
