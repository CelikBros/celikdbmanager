package panel

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// A registered sign-in is found by its binding, and by nothing else; what it
// holds is what was registered, and the registry keeps no copy of the binding.
func TestASignInIsFoundByItsBinding(t *testing.T) {
	e := newEnv(t, Options{})
	r := valid("app")
	r.Language, r.Databases = "tr", []string{"app", "logs"}
	s, binding := e.register(r)
	if got := e.reg.Lookup(binding); got != s {
		t.Fatalf("lookup: %v", got)
	}
	other := append([]byte(nil), binding...)
	other[0] ^= 1
	for _, b := range [][]byte{nil, other, binding[:31], append(append([]byte(nil), binding...), 0)} {
		if got := e.reg.Lookup(b); got != nil {
			t.Fatalf("lookup by %d other bytes found a sign-in", len(b))
		}
	}
	if s.Origin() != "https://db.example" || s.ReturnLink() != "https://panel.example/home" || s.Language() != "tr" ||
		!slices.Equal(s.Databases(), []string{"app", "logs"}) {
		t.Fatalf("the sign-in holds %q %q %q %v", s.Origin(), s.ReturnLink(), s.Language(), s.Databases())
	}
	if h, _ := HashOf(binding); e.reg.live[h] != s || s.hash != h {
		t.Fatal("the sign-in is not kept by its binding's hash")
	}
	// Nothing the registry keeps of the sign-in holds the binding itself.
	for h := range e.reg.live {
		if string(h[:]) == string(binding) {
			t.Fatal("the binding is kept")
		}
	}
	// What is handed out is a copy.
	dbs := s.Databases()
	dbs[0] = "changed"
	conn := s.Connection()
	conn.Values["user"], conn.SecretsSet[0] = "changed", "changed"
	if s.Databases()[0] != "app" || s.Connection().Values["user"] != "app" || s.Connection().SecretsSet[0] != "password" {
		t.Fatal("a copy handed out changed the sign-in")
	}
	// The list as registered, required since the sign-in reaches only
	// those databases (TestTheListOfDatabasesIsRequiredAndHoldsTheConnectionsDatabase).
	s2, _ := e.register(valid("app"))
	if got := s2.Databases(); len(got) != 1 || got[0] != "shop" {
		t.Fatalf("the databases: %v", got)
	}
}

// Register copies what it keeps: a change to the caller's values or databases
// after it returns changes nothing.
func TestRegisterKeepsItsOwnCopy(t *testing.T) {
	e := newEnv(t, Options{})
	r := valid("app")
	r.Databases = []string{"app"}
	s, _ := e.register(r)
	r.Values["user"], r.Databases[0] = "changed", "changed"
	target, _, err := s.Resolve(s.Connection().ID)
	if err != nil || target.Values["user"] != "app" || s.Databases()[0] != "app" {
		t.Fatalf("after the caller's change: %v %v %v", target, s.Databases(), err)
	}
	// Resolve too hands out a copy.
	target.Values["user"] = "changed"
	if again, _, _ := s.Resolve(s.Connection().ID); again.Values["user"] != "app" {
		t.Fatal("a target handed out changed the sign-in")
	}
}

// The connection: one, by its random identifier, with its target and secrets
// in the engine's own types; no other identifier is known.
func TestTheOneConnection(t *testing.T) {
	e := newEnv(t, Options{})
	r := valid("app")
	r.Values = map[string]string{"host": "db", "user": "app"}
	s, _ := e.register(r)
	conn := s.Connection()
	if len(conn.ID) != 32 || conn.Driver != coretest.ID || !slices.Equal(conn.SecretsSet, []string{"password"}) ||
		len(conn.Values) != 2 {
		t.Fatalf("the connection: %+v", conn)
	}
	target, secrets, err := s.Resolve(conn.ID)
	if err != nil || target.Driver != coretest.ID || target.Values["user"] != "app" || secrets["password"].Reveal() != coretest.Password {
		t.Fatalf("resolve: %v %v", target, err)
	}
	for _, id := range []string{"", "x", conn.ID + "x", conn.ID[1:]} {
		if _, _, err := s.Resolve(id); !errors.Is(err, work.ErrUnknownConnection) {
			t.Fatalf("resolve %q: %v", id, err)
		}
	}
	// Another sign-in's connection has another identifier.
	s2, _ := e.register(valid("app"))
	if s2.Connection().ID == conn.ID {
		t.Fatal("two sign-ins share a connection identifier")
	}
}

// A connection registered without values has an empty map of them, never nil.
func TestNoValuesIsAnEmptyMap(t *testing.T) {
	drvs := new(engine.Registry)
	if err := drvs.Register(onlyPassword{coretest.New()}); err != nil {
		t.Fatal(err)
	}
	reg, err := New(Options{Drivers: drvs})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reg.EndAll() })
	r := valid("app")
	r.Values = nil
	s, err := reg.Register(r)
	if err != nil {
		t.Fatal(err)
	}
	if s.Connection().Values == nil {
		t.Fatal("no values is nil")
	}
	if target, _, _ := s.Resolve(s.Connection().ID); target.Values == nil {
		t.Fatal("the target's values are nil")
	}
}

// onlyPassword is the stub whose form holds only its password.
type onlyPassword struct{ coretest.Driver }

func (onlyPassword) ConnectionForm() []engine.Field {
	return []engine.Field{{Key: "password", Kind: engine.FieldSecret, Label: "stub.password", Required: true}}
}

// A secret given empty is not listed as set: only the keys with a value.
func TestOnlySecretsWithAValueAreListedAsSet(t *testing.T) {
	drvs := new(engine.Registry)
	if err := drvs.Register(moreSecrets{coretest.New()}); err != nil {
		t.Fatal(err)
	}
	reg, err := New(Options{Drivers: drvs})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reg.EndAll() })
	r := valid("app")
	r.Secrets = map[string][]byte{"password": []byte("pw"), "key": {}, "cert": []byte("c"), "ca": []byte("a"),
		"token": []byte("t"), "pin": []byte("p")}
	s, err := reg.Register(r)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Connection().SecretsSet; !slices.Equal(got, []string{"ca", "cert", "password", "pin", "token"}) {
		t.Fatalf("secrets set: %v", got)
	}
	_, secrets, _ := s.Resolve(s.Connection().ID)
	if len(secrets) != 6 || !secrets["key"].Empty() || secrets["cert"].Reveal() != "c" {
		t.Fatal("the secrets resolved are not the ones given")
	}
}

// moreSecrets is the stub with more secret fields, which it does not require.
type moreSecrets struct{ coretest.Driver }

func (d moreSecrets) ConnectionForm() []engine.Field {
	form := d.Driver.ConnectionForm()
	for _, k := range []string{"key", "cert", "ca", "token", "pin"} {
		form = append(form, engine.Field{Key: k, Kind: engine.FieldSecret, Label: "stub.password"})
	}
	return form
}

// The idle limit: a lookup never counts as activity, the presence report
// restarts it, and a sign-in past it is ended by the lookup that meets it.
func TestTheIdleLimitIsRestartedOnlyByTouch(t *testing.T) {
	e := newEnv(t, Options{})
	r := valid("app")
	r.Idle, r.Life = 10*time.Minute, time.Hour
	s, binding := e.register(r)
	c := newCloser()
	s.Attach(c)
	for range 9 {
		e.clock.Add(time.Minute)
		if e.reg.Lookup(binding) == nil {
			t.Fatal("ended before its idle limit")
		}
	}
	if got := s.Remaining(); got != time.Minute {
		t.Fatalf("after nine minutes of lookups: %v left", got)
	}
	if !s.Touch() {
		t.Fatal("the presence report was refused")
	}
	if got := s.Remaining(); got != 10*time.Minute {
		t.Fatalf("after the presence report: %v left", got)
	}
	e.clock.Add(10*time.Minute - time.Nanosecond)
	if e.reg.Lookup(binding) == nil {
		t.Fatal("ended before its idle limit")
	}
	e.clock.Add(time.Nanosecond)
	if s.Remaining() != 0 {
		t.Fatalf("at its idle limit: %v left", s.Remaining())
	}
	e.clock.Add(time.Minute)
	if s.Remaining() != 0 || s.Ended() {
		t.Fatalf("past its idle limit: %v left, ended %v", s.Remaining(), s.Ended())
	}
	if e.reg.Lookup(binding) != nil {
		t.Fatal("found at its idle limit")
	}
	if !s.Ended() || c.count() != 1 {
		t.Fatalf("the lookup did not end it: ended %v, closed %d times", s.Ended(), c.count())
	}
	if e.reg.Lookup(binding) != nil || e.reg.About().Signins != 0 {
		t.Fatal("an ended sign-in is found again")
	}
}

// The life limit ends a sign-in however often the person is present; the
// remaining time is the shorter of the two.
func TestTheLifeLimitIsNeverMoved(t *testing.T) {
	e := newEnv(t, Options{})
	r := valid("app")
	r.Idle, r.Life = 10*time.Minute, 25*time.Minute
	s, binding := e.register(r)
	for range 4 {
		e.clock.Add(5 * time.Minute)
		if !s.Touch() {
			t.Fatal("refused before its life limit")
		}
	}
	// 20 minutes in: 5 left of its life, 10 of its idle limit.
	if got := s.Remaining(); got != 5*time.Minute {
		t.Fatalf("five minutes before the end of its life: %v left", got)
	}
	e.clock.Add(5 * time.Minute)
	if s.Touch() {
		t.Fatal("the presence report brought back a sign-in past its life")
	}
	if !s.Ended() || e.reg.Lookup(binding) != nil {
		t.Fatal("the sign-in outlived its life")
	}
}

// A presence report that comes after the idle limit passed, before anything
// else met the sign-in, does not bring it back: it ends it.
func TestTouchDoesNotBringBackASignInPastItsIdleLimit(t *testing.T) {
	e := newEnv(t, Options{})
	s, binding := e.register(valid("app"))
	c := newCloser()
	s.Attach(c)
	e.clock.Add(15 * time.Minute)
	if s.Touch() {
		t.Fatal("the presence report was taken after the idle limit")
	}
	if !s.Ended() || c.count() != 1 || e.reg.Lookup(binding) != nil {
		t.Fatal("the sign-in past its idle limit is alive")
	}
	// Ended, it takes no presence report and has no time left.
	if s.Touch() || s.Remaining() != 0 {
		t.Fatal("an ended sign-in took the presence report")
	}
}

// Ending: one by its hash, every one of a panel session, all; each closes the
// attached value once and wipes the password, and nothing else is ended.
func TestEnding(t *testing.T) {
	e := newEnv(t, Options{})
	type one struct {
		s       *Signin
		binding []byte
		c       *closer
	}
	add := func(panel string) one {
		r := valid("app")
		r.PanelSession = panel
		s, b := e.register(r)
		c := newCloser()
		s.Attach(c)
		return one{s, b, c}
	}
	a1, a2, b1, b2, c1 := add("ps-a"), add("ps-a"), add("ps-b"), add("ps-b"), add("ps-c")

	h, _ := HashOf(b1.binding)
	if !e.reg.End(h) || e.reg.End(h) {
		t.Fatal("End did not end exactly one")
	}
	if !b1.s.Ended() || b1.c.count() != 1 || e.reg.Lookup(b1.binding) != nil {
		t.Fatal("End left the sign-in alive")
	}
	if n := e.reg.EndPanelSession("ps-a"); n != 2 {
		t.Fatalf("EndPanelSession ended %d", n)
	}
	if n := e.reg.EndPanelSession("ps-a"); n != 0 {
		t.Fatalf("EndPanelSession ended %d the second time", n)
	}
	if n := e.reg.EndPanelSession("ps-"); n != 0 {
		t.Fatalf("EndPanelSession ended %d of a prefix", n)
	}
	for _, o := range []one{a1, a2} {
		if !o.s.Ended() || o.c.count() != 1 || e.reg.Lookup(o.binding) != nil {
			t.Fatal("EndPanelSession left a sign-in alive")
		}
	}
	for _, o := range []one{b2, c1} {
		if o.s.Ended() || o.c.count() != 0 || e.reg.Lookup(o.binding) != o.s {
			t.Fatal("ending others ended this one")
		}
	}
	if n := e.reg.EndAll(); n != 2 {
		t.Fatalf("EndAll ended %d", n)
	}
	for _, o := range []one{a1, a2, b1, b2, c1} {
		if !o.s.Ended() || o.c.count() != 1 || o.s.Attached() != nil {
			t.Fatal("a sign-in survived EndAll, or was closed twice")
		}
	}
	if n := e.reg.EndAll(); n != 0 || e.reg.About().Signins != 0 {
		t.Fatal("EndAll found more")
	}
	// Ending one of its own: twice is harmless.
	o := add("ps-d")
	o.s.End()
	o.s.End()
	if !o.s.Ended() || o.c.count() != 1 || e.reg.Lookup(o.binding) != nil {
		t.Fatal("Signin.End did not end it once")
	}
}

// After the end the password is gone from the sign-in's memory (the bytes the
// registry held are zeroed, the map dropped), the caller's bytes were cleared
// at registration, and Resolve hands out nothing.
func TestThePasswordIsWipedAtTheEnd(t *testing.T) {
	for name, end := range map[string]func(e *env, s *Signin, binding []byte){
		"End":             func(e *env, s *Signin, b []byte) { h, _ := HashOf(b); e.reg.End(h) },
		"Signin.End":      func(e *env, s *Signin, b []byte) { s.End() },
		"EndPanelSession": func(e *env, s *Signin, b []byte) { e.reg.EndPanelSession("ps-1") },
		"EndAll":          func(e *env, s *Signin, b []byte) { e.reg.EndAll() },
		"idle, lookup":    func(e *env, s *Signin, b []byte) { e.clock.Add(15 * time.Minute); e.reg.Lookup(b) },
		"idle, sweep":     func(e *env, s *Signin, b []byte) { e.clock.Add(15 * time.Minute); e.reg.Sweep() },
		"idle, touch":     func(e *env, s *Signin, b []byte) { e.clock.Add(15 * time.Minute); s.Touch() },
		"idle, register": func(e *env, s *Signin, b []byte) {
			e.clock.Add(15 * time.Minute)
			if _, err := e.reg.Register(valid("other")); err != nil {
				panic(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, Options{})
			r := valid("app")
			given := r.Secrets["password"]
			s, binding := e.register(r)
			for _, b := range append(append([]byte(nil), r.Binding...), given...) {
				if b != 0 {
					t.Fatal("the caller's binding or password was not cleared")
				}
			}
			held := s.secrets["password"]
			if string(held) != coretest.Password {
				t.Fatal("the sign-in does not hold the password")
			}
			end(e, s, binding)
			if !s.Ended() {
				t.Fatal("not ended")
			}
			for _, b := range held {
				if b != 0 {
					t.Fatal("the password's bytes are still in memory")
				}
			}
			if s.secrets != nil {
				t.Fatal("the secrets are still held")
			}
			if _, secrets, err := s.Resolve(s.Connection().ID); !errors.Is(err, work.ErrEnded) || secrets != nil {
				t.Fatalf("resolve after the end: %v", err)
			}
		})
	}
}

// Attach keeps the first value, closes every later one, and closes one given
// after the end.
func TestAttachKeepsTheFirst(t *testing.T) {
	e := newEnv(t, Options{})
	s, _ := e.register(valid("app"))
	if s.Attached() != nil {
		t.Fatal("something is attached to a new sign-in")
	}
	first, second := newCloser(), newCloser()
	if got := s.Attach(first); got != first {
		t.Fatal("the first value was not kept")
	}
	if got := s.Attach(second); got != first || second.count() != 1 || first.count() != 0 {
		t.Fatal("a second value replaced the first, or was not closed")
	}
	if s.Attached() != first {
		t.Fatal("attached is not the first")
	}
	s.End()
	if first.count() != 1 || s.Attached() != nil {
		t.Fatal("the end did not close the attached value")
	}
	late := newCloser()
	if got := s.Attach(late); got != nil || late.count() != 1 {
		t.Fatal("a value attached after the end was kept, or not closed")
	}
}

// A closing that does not return holds no caller longer than endWait, and no
// other caller at all: the registry's lock is not held while it closes.
func TestAHangingCloseHoldsNobody(t *testing.T) {
	old := endWait
	endWait = 50 * time.Millisecond
	t.Cleanup(func() { endWait = old })
	e := newEnv(t, Options{})
	s, binding := e.register(valid("app"))
	other, otherBinding := e.register(valid("other"))
	c := newCloser()
	c.hold = make(chan struct{})
	defer close(c.hold)
	s.Attach(c)
	start := time.Now()
	h, _ := HashOf(binding)
	e.reg.End(h)
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("End waited %v", d)
	}
	c.waitClosed(t)
	// The close is still under way; the registry answers meanwhile.
	if e.reg.Lookup(otherBinding) != other || e.reg.Lookup(binding) != nil || !other.Touch() {
		t.Fatal("the registry did not answer while a close was under way")
	}
	if _, err := e.reg.Register(valid("third")); err != nil {
		t.Fatal(err)
	}
}

// The waits: an end waits for the attached value to close (within endWait),
// and Sweep does not wait at all.
func TestWhoWaitsForTheClose(t *testing.T) {
	cases := []struct {
		name  string
		waits bool
		end   func(e *env, s *Signin, b []byte)
	}{
		{"End", true, func(e *env, s *Signin, b []byte) { h, _ := HashOf(b); e.reg.End(h) }},
		{"Signin.End", true, func(e *env, s *Signin, b []byte) { s.End() }},
		{"EndPanelSession", true, func(e *env, s *Signin, b []byte) { e.reg.EndPanelSession("ps-1") }},
		{"EndAll", true, func(e *env, s *Signin, b []byte) { e.reg.EndAll() }},
		{"idle, lookup", true, func(e *env, s *Signin, b []byte) { e.clock.Add(15 * time.Minute); e.reg.Lookup(b) }},
		{"idle, touch", true, func(e *env, s *Signin, b []byte) { e.clock.Add(15 * time.Minute); s.Touch() }},
		{"idle, sweep", false, func(e *env, s *Signin, b []byte) { e.clock.Add(15 * time.Minute); e.reg.Sweep() }},
		{"idle, register", false, func(e *env, s *Signin, b []byte) {
			e.clock.Add(15 * time.Minute)
			_, _ = e.reg.Register(valid("other"))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			old := endWait
			endWait = 300 * time.Millisecond
			t.Cleanup(func() { endWait = old })
			e := newEnv(t, Options{})
			s, binding := e.register(valid("app"))
			cl := newCloser()
			cl.hold = make(chan struct{})
			s.Attach(cl)
			released := make(chan struct{})
			go func() {
				cl.waitClosed(t)
				time.Sleep(100 * time.Millisecond)
				close(released)
				close(cl.hold)
			}()
			c.end(e, s, binding)
			select {
			case <-released:
				if !c.waits {
					t.Fatal("it waited for the close")
				}
			default:
				if c.waits {
					t.Fatal("it did not wait for the close")
				}
			}
			<-released
		})
	}
}

// Sweep ends every sign-in past a limit, the idle or the life one, and
// returns those alive.
func TestSweep(t *testing.T) {
	e := newEnv(t, Options{})
	short := valid("short")
	short.Idle, short.Life = 2*time.Minute, time.Hour
	brief := valid("brief")
	brief.Idle, brief.Life = 10*time.Minute, 10*time.Minute
	long := valid("long")
	long.Idle, long.Life = 15*time.Minute, time.Hour
	sShort, _ := e.register(short)
	sBrief, _ := e.register(brief)
	sLong, _ := e.register(long)
	cShort, cBrief := newCloser(), newCloser()
	sShort.Attach(cShort)
	sBrief.Attach(cBrief)
	if alive := e.reg.Sweep(); len(alive) != 3 {
		t.Fatalf("the first sweep: %d alive", len(alive))
	}
	e.clock.Add(5 * time.Minute)
	sBrief.Touch()
	sLong.Touch()
	alive := e.reg.Sweep()
	if len(alive) != 2 || !sShort.Ended() || slices.Contains(alive, sShort) {
		t.Fatalf("after five minutes: %d alive", len(alive))
	}
	cShort.waitClosed(t)
	e.clock.Add(5 * time.Minute)
	sBrief.Touch() // refused: its life is over
	sLong.Touch()
	alive = e.reg.Sweep()
	if len(alive) != 1 || alive[0] != sLong || !sBrief.Ended() {
		t.Fatalf("after ten minutes: %v alive", alive)
	}
	cBrief.waitClosed(t)
	if e.reg.About().Signins != 1 || len(e.reg.live) != 1 {
		t.Fatal("the swept sign-ins are still kept")
	}
}

// About counts the sign-ins within their limits, and the distinct accounts and
// panel sessions, and tells the limits; it ends nothing.
func TestAbout(t *testing.T) {
	e := newEnv(t, Options{MaxSignins: 50, MaxPerAccount: 10, MaxPerPanelSession: 5})
	for _, ap := range [][2]string{{"a", "p1"}, {"a", "p1"}, {"a", "p2"}, {"b", "p3"}} {
		r := valid("app")
		r.Account, r.PanelSession = ap[0], ap[1]
		e.register(r)
	}
	short := valid("app")
	short.Account, short.PanelSession, short.Idle, short.Life = "c", "p4", 2*time.Minute, time.Hour
	sShort, _ := e.register(short)
	want := About{Signins: 5, Accounts: 3, PanelSessions: 4, MaxSignins: 50, MaxPerAccount: 10, MaxPerPanelSession: 5,
		MinIdle: MinIdle, MaxIdle: MaxIdle, MinLife: MinLife, MaxLife: MaxLife, EndRemembered: EndRemembered, MaxRemembered: MaxRemembered}
	if got := e.reg.About(); got != want {
		t.Fatalf("about: %+v, want %+v", got, want)
	}
	e.clock.Add(3 * time.Minute)
	want.Signins, want.Accounts, want.PanelSessions = 4, 2, 3
	if got := e.reg.About(); got != want {
		t.Fatalf("about after one passed its limit: %+v, want %+v", got, want)
	}
	if sShort.Ended() {
		t.Fatal("About ended a sign-in")
	}
}

// A second registration with the binding of a live sign-in is refused, and
// changes nothing; once that sign-in has ended, the registry holds nothing of
// it to refuse by.
func TestABindingIsRegisteredOnce(t *testing.T) {
	e := newEnv(t, Options{})
	first := valid("app")
	s, binding := e.register(first)
	again := valid("other")
	again.Binding = append([]byte(nil), binding...)
	if got, err := e.reg.Register(again); got != nil || !errors.Is(err, ErrBindingInUse) {
		t.Fatalf("the same binding again: %v %v", got, err)
	}
	if e.reg.Lookup(binding) != s || s.Ended() {
		t.Fatal("the refused registration changed the live sign-in")
	}
	if target, _, _ := s.Resolve(s.Connection().ID); target.Values["user"] != "app" {
		t.Fatal("the refused registration replaced the connection")
	}
	if e.reg.About().Signins != 1 {
		t.Fatal("the refused registration was added")
	}
	// Ended, the sign-in leaves nothing behind to refuse by; the end of the
	// old one, called again, leaves the new one alone.
	s.End()
	again = valid("other")
	again.Binding = append([]byte(nil), binding...)
	s2, err := e.reg.Register(again)
	if err != nil {
		t.Fatalf("the binding of an ended sign-in: %v", err)
	}
	s.End()
	h, _ := HashOf(binding)
	if e.reg.Lookup(binding) != s2 || s2.Ended() || !e.reg.End(h) || !s2.Ended() {
		t.Fatal("the end of the old sign-in reached the new one")
	}
}

// The caps: in all, per account, per panel session. Over one the registration
// is refused with the cap's name, and no sign-in within its limits is ended;
// one past its limits does not count.
func TestTheCaps(t *testing.T) {
	cases := []struct {
		name string
		opts Options
		edit func(r *Registration, i int)
		cap  Cap
		max  int
	}{
		{"all", Options{MaxSignins: 3}, func(r *Registration, i int) {
			r.Account, r.PanelSession = "a"+string(rune('0'+i)), "p"+string(rune('0'+i))
		}, CapAll, 3},
		{"account", Options{MaxPerAccount: 2}, func(r *Registration, i int) {
			r.PanelSession = "p" + string(rune('0'+i))
		}, CapAccount, 2},
		{"panel session", Options{MaxPerPanelSession: 2}, func(r *Registration, i int) {
			r.Account = "a" + string(rune('0'+i))
		}, CapPanelSession, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, c.opts)
			var alive []*Signin
			for i := range c.max {
				r := valid("app")
				c.edit(&r, i)
				s, _ := e.register(r)
				alive = append(alive, s)
			}
			r := valid("app")
			c.edit(&r, c.max)
			given := r.Secrets["password"]
			got, err := e.reg.Register(r)
			var ce *CapError
			if got != nil || !errors.As(err, &ce) || ce.Cap != c.cap || ce.Limit != c.max {
				t.Fatalf("over the cap: %v %#v", got, err)
			}
			if string(given) != string(make([]byte, len(given))) {
				t.Fatal("a refused registration left the caller's password in place")
			}
			for _, s := range alive {
				if s.Ended() {
					t.Fatal("a registration over the cap ended another sign-in")
				}
			}
			if e.reg.About().Signins != c.max {
				t.Fatal("the count changed")
			}
			// Another account or panel session is not held by a cap of
			// one account or one panel session.
			if c.cap != CapAll {
				r := valid("app")
				r.Account, r.PanelSession = "elsewhere", "elsewhere"
				e.register(r)
				alive[0].End()
			} else {
				// One ended makes room.
				alive[0].End()
			}
			r = valid("app")
			c.edit(&r, c.max)
			e.register(r)

			// One past its limits does not count, and is ended.
			e.clock.Add(14 * time.Minute)
			for _, s := range alive[1:] {
				s.Touch()
			}
			e.clock.Add(time.Minute) // the newest is now past its idle limit
			r = valid("app")
			c.edit(&r, c.max)
			if _, err := e.reg.Register(r); err != nil {
				t.Fatalf("one past its limits counted: %v", err)
			}
		})
	}
}

// The cap's reason, for the panel to show: each cap says which it is, with
// the number, and nothing else.
func TestTheCapErrorSaysWhich(t *testing.T) {
	for c, want := range map[Cap]string{
		CapAll:          "3 sign-ins are alive, the most the program holds",
		CapAccount:      "this account has 3 sign-ins alive, the most it may have",
		CapPanelSession: "this panel session has 3 sign-ins alive, the most it may have",
	} {
		if got := (&CapError{Cap: c, Limit: 3}).Error(); got != want {
			t.Errorf("%s: %q", c, got)
		}
	}
}

// Two sign-ins of one account are apart: each has its own connection, its own
// password, its own attached value and its own limits, and the end of one
// leaves the other as it was.
func TestTwoSignInsOfOneAccountAreApart(t *testing.T) {
	e := newEnv(t, Options{})
	r1 := valid("app_one")
	r1.Secrets["password"] = []byte("one-password")
	r1.Idle = 5 * time.Minute
	r2 := valid("app_two")
	r2.Secrets["password"] = []byte("two-password")
	r2.Origin = "https://two.example"
	s1, b1 := e.register(r1)
	s2, b2 := e.register(r2)
	if s1 == s2 || e.reg.Lookup(b1) != s1 || e.reg.Lookup(b2) != s2 {
		t.Fatal("the bindings do not find their own sign-ins")
	}
	id1, id2 := s1.Connection().ID, s2.Connection().ID
	t1, sec1, _ := s1.Resolve(id1)
	t2, sec2, _ := s2.Resolve(id2)
	if t1.Values["user"] != "app_one" || t2.Values["user"] != "app_two" ||
		sec1["password"].Reveal() != "one-password" || sec2["password"].Reveal() != "two-password" {
		t.Fatal("the connections are mixed up")
	}
	if _, _, err := s1.Resolve(id2); !errors.Is(err, work.ErrUnknownConnection) {
		t.Fatal("one sign-in resolves the other's connection")
	}
	if s2.Origin() != "https://two.example" || s1.Origin() != "https://db.example" {
		t.Fatal("the origins are mixed up")
	}
	c1, c2 := newCloser(), newCloser()
	s1.Attach(c1)
	s2.Attach(c2)
	e.clock.Add(4 * time.Minute)
	s2.Touch()
	if s1.Remaining() != time.Minute || s2.Remaining() != 15*time.Minute {
		t.Fatalf("the limits are mixed up: %v %v", s1.Remaining(), s2.Remaining())
	}
	e.clock.Add(time.Minute)
	if e.reg.Lookup(b1) != nil || e.reg.Lookup(b2) != s2 {
		t.Fatal("one's idle limit ended the other, or not itself")
	}
	if c1.count() != 1 || c2.count() != 0 || s2.Attached() != c2 {
		t.Fatal("the end of one closed the other's work")
	}
	if _, sec, err := s2.Resolve(id2); err != nil || sec["password"].Reveal() != "two-password" {
		t.Fatal("the end of one wiped the other's password")
	}
}

// The whole way, with a real workspace over the stub engine: the workspace
// opens the sign-in's one connection with its password, and an end from
// outside, while a call holds the sign-in, cuts the call, closes the engine
// session and wipes the password.
func TestAnEndFromOutsideCutsACallUnderWay(t *testing.T) {
	e := newEnv(t, Options{})
	s, binding := e.register(valid("app"))
	found := e.reg.Lookup(binding)
	held := s.secrets["password"]
	source := func(id string) (engine.Target, engine.Secrets, any, error) {
		target, secrets, err := found.Resolve(id)
		return target, secrets, nil, err
	}
	ws := found.Attach(work.New(work.Options{Registry: e.drvs, Source: source, Now: e.clock.Now})).(*work.Workspace)
	id := found.Connection().ID
	call, err := ws.Call(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if e.drv.OpenSessions() != 1 {
		t.Fatal("the engine session is not open")
	}
	if _, err := ws.Call(context.Background(), "other"); !errors.Is(err, work.ErrUnknownConnection) {
		t.Fatalf("another connection: %v", err)
	}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		h, _ := HashOf(binding)
		e.reg.End(h)
	}()
	select {
	case <-call.Ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the call was not cut")
	}
	if err := call.Interrupted(); !errors.Is(err, work.ErrEnded) {
		t.Fatalf("the call was cut by %v", err)
	}
	// What the call holds answers as ended meanwhile.
	if found.Touch() || found.Remaining() != 0 || e.reg.Lookup(binding) != nil {
		t.Fatal("the sign-in answers while it ends")
	}
	if _, _, err := found.Resolve(id); !errors.Is(err, work.ErrEnded) {
		t.Fatalf("resolve while it ends: %v", err)
	}
	call.Done()
	<-ended
	if n := e.drv.OpenSessions(); n != 0 {
		t.Fatalf("%d engine sessions open after the end", n)
	}
	if _, err := ws.Call(context.Background(), id); !errors.Is(err, work.ErrEnded) {
		t.Fatalf("a call after the end: %v", err)
	}
	for _, b := range held {
		if b != 0 {
			t.Fatal("the password is still in memory")
		}
	}
}
