package panel

import (
	"context"
	"errors"
	"testing"
	"time"
)

// An end keeps the hash of the binding it names for EndRemembered, whether it
// ended a sign-in or found none: a registration with that binding is refused
// in that time, and registered after it.
func TestAnEndIsRemembered(t *testing.T) {
	e := newEnv(t, Options{})
	early := valid("early")
	h, _ := HashOf(early.Binding)
	if ended, remembered := e.reg.EndBinding(h); ended || !remembered {
		t.Fatalf("an end before its registration: ended %v, remembered %v", ended, remembered)
	}
	keep := append([]byte(nil), early.Binding...)
	if _, err := e.reg.Register(early); !errors.Is(err, ErrEndedBefore) {
		t.Fatalf("a registration after its end: %v", err)
	}
	e.clock.Add(EndRemembered - time.Second)
	late := valid("early")
	late.Binding = append([]byte(nil), keep...)
	if _, err := e.reg.Register(late); !errors.Is(err, ErrEndedBefore) {
		t.Fatalf("within the time: %v", err)
	}
	e.clock.Add(time.Second)
	again := valid("early")
	again.Binding = keep
	e.register(again)

	// An end of a live sign-in is remembered as well: the same binding is
	// then refused as ended, not as in use.
	s, b := e.register(valid("live"))
	h, _ = HashOf(b)
	if ended, remembered := e.reg.EndBinding(h); !ended || !remembered || !s.Ended() {
		t.Fatalf("the end of a live sign-in: ended %v, remembered %v", ended, remembered)
	}
	r := valid("live")
	r.Binding = b
	if _, err := e.reg.Register(r); !errors.Is(err, ErrEndedBefore) {
		t.Fatalf("a registration after the end of its sign-in: %v", err)
	}

	// The ends of a panel session and of every sign-in remember theirs.
	e.reg.EndAll()
	for _, end := range []func() (int, bool){
		func() (int, bool) { return e.reg.EndPanelSessionRemembered("ps-1") },
		e.reg.EndAllRemembered,
	} {
		_, b := e.register(valid("one"))
		if n, remembered := end(); n != 1 || !remembered {
			t.Fatalf("ended %d, remembered %v", n, remembered)
		}
		r := valid("one")
		r.Binding = b
		if _, err := e.reg.Register(r); !errors.Is(err, ErrEndedBefore) {
			t.Fatalf("a registration after a broad end: %v", err)
		}
	}
	if a := e.reg.About(); a.EndRemembered != EndRemembered || a.MaxRemembered != MaxRemembered {
		t.Fatalf("about: %+v", a)
	}
}

// The memory is bounded: when it is full the entries past their time go
// first, an entry within its time is never dropped, and an end that finds no
// room says it is not remembered.
func TestTheMemoryOfEndsIsBoundedAndKeepsEveryEntryInItsTime(t *testing.T) {
	e := newEnv(t, Options{})
	e.reg.maxRemembered = 3
	hash := func() Hash { h, _ := HashOf(newBinding()); return h }
	old1, old2 := hash(), hash()
	for _, h := range []Hash{old1, old2} {
		if _, ok := e.reg.EndBinding(h); !ok {
			t.Fatal("not remembered with room left")
		}
	}
	e.clock.Add(200 * time.Second)
	recent := hash()
	if _, ok := e.reg.EndBinding(recent); !ok {
		t.Fatal("not remembered with room left")
	}
	if _, ok := e.reg.EndBinding(hash()); ok {
		t.Fatal("remembered with the memory full of entries within their time")
	}
	// The same binding again finds its own entry and starts its time again.
	if _, ok := e.reg.EndBinding(old1); !ok {
		t.Fatal("an end named twice is not remembered")
	}
	e.clock.Add(100 * time.Second) // old2 is past its time, old1 and recent are not
	if _, ok := e.reg.EndBinding(hash()); !ok {
		t.Fatal("not remembered although an entry was past its time")
	}
	e.reg.mu.Lock()
	defer e.reg.mu.Unlock()
	now := e.reg.now()
	if !e.reg.rememberedLocked(old1, now) || !e.reg.rememberedLocked(recent, now) || e.reg.rememberedLocked(old2, now) {
		t.Fatalf("what is kept: old1 %v, recent %v, old2 %v", e.reg.rememberedLocked(old1, now), e.reg.rememberedLocked(recent, now),
			e.reg.rememberedLocked(old2, now))
	}
	if len(e.reg.ended) != 3 {
		t.Fatalf("%d entries kept, at most 3", len(e.reg.ended))
	}
}

// With a sign-in at registration, a remembered binding is refused when the
// registration arrives, before any sign-in to the database; and an end that
// is remembered while the sign-in signs in (with no sign-in yet to end) keeps
// it from becoming live.
func TestARememberedEndIsCheckedOnArrivalAndWhenTheSigninWouldBecomeLive(t *testing.T) {
	e := newEnv(t, Options{})
	calls := 0
	e.reg.SetSignIn(func(context.Context, *Signin) error { calls++; return nil })
	r := valid("arrive")
	h, _ := HashOf(r.Binding)
	e.reg.EndBinding(h)
	if _, err := e.reg.Register(r); !errors.Is(err, ErrEndedBefore) || calls != 0 {
		t.Fatalf("a remembered binding: %v, %d sign-ins to the database", err, calls)
	}

	r = valid("during")
	h, _ = HashOf(r.Binding)
	e.reg.SetSignIn(func(context.Context, *Signin) error {
		// As an end that found nothing to end would, had it come just
		// before the sign-in was added.
		e.reg.mu.Lock()
		e.reg.rememberLocked(h, e.reg.now())
		e.reg.mu.Unlock()
		return nil
	})
	if s, err := e.reg.Register(r); err == nil || s != nil {
		t.Fatalf("a sign-in whose binding was remembered while it signed in became live: %v", err)
	}
	if e.reg.About().Signins != 0 {
		t.Fatal("a sign-in is counted")
	}
}

// The door's presence restarts the idle limit exactly as the person's own
// presence report does, never the life, and says what is left of each; it
// finds nothing for a binding no live sign-in holds, and makes nothing.
func TestTheDoorsPresenceRestartsTheIdleLimit(t *testing.T) {
	e := newEnv(t, Options{})
	s, b := e.register(valid("app")) // idle 15 minutes, life an hour
	h, _ := HashOf(b)
	e.clock.Add(10 * time.Minute)
	idle, life, ok := e.reg.TouchBinding(h)
	if !ok || idle != 15*time.Minute || life != 50*time.Minute {
		t.Fatalf("touch: %v %v %v", idle, life, ok)
	}
	e.clock.Add(10 * time.Minute) // 20 minutes since the start, 10 since the touch
	if s.Ended() || e.reg.Lookup(b) != s {
		t.Fatal("the touch did not restart the idle limit")
	}
	if _, _, ok := e.reg.TouchBinding(h); !ok {
		t.Fatal("a live sign-in is not touched")
	}
	e.clock.Add(15 * time.Minute)
	if _, _, ok := e.reg.TouchBinding(h); ok || !s.Ended() {
		t.Fatal("a sign-in past its idle limit was brought back")
	}
	unknown, _ := HashOf(newBinding())
	if _, _, ok := e.reg.TouchBinding(unknown); ok {
		t.Fatal("an unknown binding is touched")
	}
	e.reg.mu.Lock()
	n := len(e.reg.ended) + len(e.reg.live)
	e.reg.mu.Unlock()
	if n != 0 {
		t.Fatalf("a touch made or remembered something: %d", n)
	}
	// A sign-in still signing in is not touched.
	e.reg.SetSignIn(func(ctx context.Context, s *Signin) error {
		hs := s.hash
		if _, _, ok := e.reg.TouchBinding(hs); ok {
			t.Error("a sign-in signing in is touched")
		}
		return nil
	})
	e.register(valid("pending"))
}

// The door's presence never waits for work: a sign-in it finds past a limit is
// ended, and its attached work closes in the background.
func TestTheDoorsPresenceWaitsForNoWork(t *testing.T) {
	e := newEnv(t, Options{})
	s, b := e.register(valid("app"))
	c := newCloser()
	c.hold = make(chan struct{})
	defer close(c.hold)
	s.Attach(c)
	h, _ := HashOf(b)
	e.clock.Add(time.Hour)
	start := time.Now()
	if _, _, ok := e.reg.TouchBinding(h); ok {
		t.Fatal("a sign-in past its life was touched")
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("the presence waited %v for the sign-in's work", took)
	}
	c.waitClosed(t)
}
