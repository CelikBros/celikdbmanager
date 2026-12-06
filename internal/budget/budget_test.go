package budget

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The budget's own counting, without a server: the drivers' use of it on the
// real engines is the conformance suite's section Budget.

const wait = 200 * time.Millisecond

func newBudget(t *testing.T, n int) *Budget {
	t.Helper()
	b := New(engine.OpenOptions{Connections: n, Wait: wait})
	if b == nil || b.Max() != n {
		t.Fatalf("a budget of %d", n)
	}
	return b
}

func busyOf(t *testing.T, err error) *engine.Error {
	t.Helper()
	var ee *engine.Error
	if !errors.As(err, &ee) || ee.Code != engine.CodeConnectionBusy {
		t.Fatalf("want connection_busy, got %v", err)
	}
	return ee
}

// No budget takes nothing and refuses nothing.
func TestNoBudgetDoesNothing(t *testing.T) {
	var b *Budget
	if New(engine.OpenOptions{}) != nil || b.Max() != 0 || b.Held() != 0 || b.Wait() != 0 || b.Busy() != nil {
		t.Fatal("options without connections make a budget")
	}
	ctx := context.Background()
	p, err := b.Enter(ctx, engine.DetailConsole)
	if p != nil || err != nil || b.Take(ctx) != nil {
		t.Fatal("no budget took a place")
	}
	p.Describe(func() string { return "x" })
	p.Leave()
	c, leave := b.Bind(ctx)
	leave()
	if c != ctx {
		t.Fatal("no budget marked a call")
	}
	b.SetEvict(func() {})
	nc, err := b.Dial(ctx, func(context.Context) (net.Conn, error) { a, _ := net.Pipe(); return a, nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := nc.(*Conn); ok {
		t.Fatal("no budget counted a connection")
	}
	_ = nc.Close()
}

// The places are bounded: the next waits the budget's wait, then is refused as
// busy, naming what holds them, the weightiest first, in words that may change;
// a place given back lets a waiter in.
func TestPlacesAreBoundedAndBusySaysWhatHoldsThem(t *testing.T) {
	b := newBudget(t, 2)
	ctx := context.Background()
	console, err := b.Enter(ctx, engine.DetailConsole)
	if err != nil {
		t.Fatal(err)
	}
	request, err := b.Enter(ctx, engine.DetailRequest)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = b.Enter(ctx, engine.DetailRequest)
	ee := busyOf(t, err)
	if waited := time.Since(start); waited < wait || waited > wait+2*time.Second {
		t.Fatalf("waited %v, the wait is %v", waited, wait)
	}
	if !slices.Equal(ee.Details, []string{engine.DetailConsole, engine.DetailRequest}) ||
		!strings.Contains(ee.Message, "may hold 2 connections") || !strings.Contains(ee.Message, "an open console") {
		t.Fatalf("busy: %v %q", ee.Details, ee.Message)
	}
	console.Describe(func() string { return engine.DetailConsoleTransaction })
	ee = busyOf(t, func() error { _, err := b.Enter(ctx, engine.DetailRequest); return err }())
	if !slices.Equal(ee.Details, []string{engine.DetailConsoleTransaction, engine.DetailRequest}) ||
		!strings.Contains(ee.Message, "never ended to make room") {
		t.Fatalf("busy: %v %q", ee.Details, ee.Message)
	}

	got := make(chan error, 1)
	go func() { p, err := b.Enter(ctx, engine.DetailRequest); p.Leave(); got <- err }()
	time.Sleep(wait / 4)
	request.Leave()
	request.Leave() // twice is once
	if err := <-got; err != nil {
		t.Fatalf("a place given back within the wait: %v", err)
	}
	console.Leave()
	if len(b.places) != 0 {
		t.Fatalf("%d places left", len(b.places))
	}

	// A waiter whose request ends stops waiting with its request's error.
	one := newBudget(t, 1)
	held, _ := one.Enter(ctx, engine.DetailConsole)
	defer held.Leave()
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := one.Enter(cctx, engine.DetailRequest); !errors.Is(err, context.Canceled) {
		t.Fatalf("an ended request: %v", err)
	}
}

// Busy is the refusal a driver gives work that its client library kept past
// the budget's wait (Wait): the same words as the budget's own refusal,
// naming what holds the places now, and the request's words when nothing does.
func TestBusyIsTheBudgetsOwnRefusal(t *testing.T) {
	b := newBudget(t, 1)
	if b.Wait() != wait {
		t.Fatalf("wait %v, want %v", b.Wait(), wait)
	}
	ee := busyOf(t, b.Busy())
	if !slices.Equal(ee.Details, []string{engine.DetailRequest}) || !strings.Contains(ee.Message, "may hold 1 connection to") {
		t.Fatalf("busy with nothing held: %v %q", ee.Details, ee.Message)
	}
	console, err := b.Enter(context.Background(), engine.DetailConsole)
	if err != nil {
		t.Fatal(err)
	}
	defer console.Leave()
	if ee := busyOf(t, b.Busy()); !slices.Equal(ee.Details, []string{engine.DetailConsole}) {
		t.Fatalf("busy with a console held: %v", ee.Details)
	}
}

// A call takes one place however many times its work asks (Take), gives it
// back when it ends, and an inner call is the outer one's; a place a caller
// keeps (Within) is used by the call and never given back by it; work outside
// a call is a defect.
func TestACallHoldsOnePlace(t *testing.T) {
	b := newBudget(t, 1)
	ctx := context.Background()
	if err := b.Take(ctx); !errors.Is(err, errUnbound) {
		t.Fatalf("work outside a call: %v", err)
	}
	call, end := b.Bind(ctx)
	inner, endInner := b.Bind(call)
	if inner != call {
		t.Fatal("an inner call is a call of its own")
	}
	for range 3 {
		if err := b.Take(inner); err != nil {
			t.Fatal(err)
		}
	}
	endInner()
	if len(b.places) != 1 {
		t.Fatal("the inner call's end gave the place back")
	}
	end()
	end()
	if len(b.places) != 0 {
		t.Fatal("the call's end did not give its place back")
	}

	kept, _ := b.Enter(ctx, engine.DetailConsole)
	within := Within(ctx, kept)
	if err := b.Take(within); err != nil {
		t.Fatalf("a call within a kept place took another: %v", err)
	}
	bound, endBound := b.Bind(Within(ctx, kept))
	if err := b.Take(bound); err != nil {
		t.Fatal(err)
	}
	endBound()
	if len(b.places) != 1 {
		t.Fatal("a call gave back a place it did not take")
	}
	kept.Leave()
}

// A connection holds a slot from before it is dialled until it is closed;
// with every slot taken the driver's idle connections are closed first, then
// the dial waits, then it is refused as busy; NoWait never waits; a failed
// dial gives its slot back; a place tied to a connection lasts as long as it.
func TestSlotsCountTheConnections(t *testing.T) {
	b := newBudget(t, 1)
	ctx := context.Background()
	var peers []net.Conn
	dial := func(context.Context) (net.Conn, error) {
		a, z := net.Pipe()
		peers = append(peers, z)
		return a, nil
	}
	first, err := b.Dial(ctx, dial)
	if err != nil || b.Held() != 1 {
		t.Fatalf("%v, %d held", err, b.Held())
	}
	evicted := 0
	b.SetEvict(func() { evicted++ })
	start := time.Now()
	_, err = b.Dial(ctx, dial)
	busyOf(t, err)
	if evicted == 0 || time.Since(start) < wait {
		t.Fatalf("evicted %d times, waited %v", evicted, time.Since(start))
	}
	evicted = 0
	start = time.Now()
	_, err = b.Dial(NoWait(ctx), dial)
	busyOf(t, err)
	if evicted != 1 || time.Since(start) > wait/2 {
		t.Fatalf("a dial that must not wait: evicted %d, waited %v", evicted, time.Since(start))
	}

	// The eviction closes the idle connection: the slot is free at once.
	b.SetEvict(func() { _ = first.Close() })
	second, err := b.Dial(ctx, dial)
	if err != nil || b.Held() != 1 {
		t.Fatalf("after the eviction: %v, %d held", err, b.Held())
	}
	if !first.(*Conn).Closed() {
		t.Fatal("the evicted connection is open")
	}
	_ = first.Close() // twice is once
	if b.Held() != 1 {
		t.Fatalf("a second close gave back another slot: %d held", b.Held())
	}

	p, _ := b.Enter(ctx, engine.DetailConsole)
	second.(*Conn).Tie(p)
	_ = second.Close()
	if b.Held() != 0 || len(b.places) != 0 {
		t.Fatalf("the close kept %d slots, %d places", b.Held(), len(b.places))
	}
	q, _ := b.Enter(ctx, engine.DetailConsole)
	second.(*Conn).Tie(q)
	var none *Conn
	r, _ := newBudget(t, 1).Enter(ctx, engine.DetailConsole)
	none.Tie(r)
	if len(b.places) != 0 || len(r.b.places) != 0 {
		t.Fatal("a place tied to a closed connection, or to none, was kept")
	}

	refused := errors.New("refused")
	if _, err := b.Dial(ctx, func(context.Context) (net.Conn, error) { return nil, refused }); !errors.Is(err, refused) || b.Held() != 0 {
		t.Fatalf("a failed dial: %v, %d held", err, b.Held())
	}
	for _, z := range peers {
		_ = z.Close()
	}
}
