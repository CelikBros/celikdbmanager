package panel

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// These tests run many goroutines against one registry at once. The race
// detector is not at hand on every computer this is built on, so each test is
// written to show a lost update by its outcome: a cap passed, a value closed
// twice or never, a sign-in found after its end.

// start runs n goroutines that each wait for the same signal, so that they
// begin together, and returns once they all have returned.
func start(n int, f func(i int)) {
	var ready, done sync.WaitGroup
	gate := make(chan struct{})
	ready.Add(n)
	done.Add(n)
	for i := range n {
		go func() {
			defer done.Done()
			ready.Done()
			<-gate
			f(i)
		}()
	}
	ready.Wait()
	close(gate)
	done.Wait()
}

// Many registrations at once against the caps: exactly as many pass as the
// caps allow, the rest are refused with the cap, and the registry holds what
// passed and nothing more.
func TestRegistrationsAtOnceKeepTheCaps(t *testing.T) {
	for round := range 20 {
		e := newEnv(t, Options{MaxSignins: 12, MaxPerAccount: 4, MaxPerPanelSession: 3})
		var passed, overAll, overAccount, overPanel atomic.Int32
		perAccount := make([]atomic.Int32, 5)
		start(200, func(i int) {
			r := valid("app")
			acct := i % 5
			r.Account = fmt.Sprintf("acct-%d", acct)
			r.PanelSession = fmt.Sprintf("ps-%d-%d", acct, i%2)
			_, err := e.reg.Register(r)
			var ce *CapError
			switch {
			case err == nil:
				passed.Add(1)
				perAccount[acct].Add(1)
			case errors.As(err, &ce) && ce.Cap == CapAll:
				overAll.Add(1)
			case errors.As(err, &ce) && ce.Cap == CapAccount:
				overAccount.Add(1)
			case errors.As(err, &ce) && ce.Cap == CapPanelSession:
				overPanel.Add(1)
			default:
				t.Errorf("register: %v", err)
			}
		})
		if passed.Load() != 12 || passed.Load()+overAll.Load()+overAccount.Load()+overPanel.Load() != 200 {
			t.Fatalf("round %d: %d passed, %d %d %d refused", round, passed.Load(), overAll.Load(), overAccount.Load(), overPanel.Load())
		}
		for i := range perAccount {
			if n := perAccount[i].Load(); n > 4 {
				t.Fatalf("round %d: account %d has %d sign-ins", round, i, n)
			}
		}
		if a := e.reg.About(); a.Signins != 12 || len(e.reg.live) != 12 {
			t.Fatalf("round %d: the registry holds %d (%d kept)", round, a.Signins, len(e.reg.live))
		}
		perPanel := map[string]int{}
		for _, s := range e.reg.live {
			perPanel[s.panelSession]++
		}
		for ps, n := range perPanel {
			if n > 3 {
				t.Fatalf("round %d: panel session %s has %d sign-ins", round, ps, n)
			}
		}
	}
}

// Many attachments at once: one value is kept, every other is closed, and
// every caller is handed the kept one.
func TestAttachmentsAtOnceKeepOne(t *testing.T) {
	for range 20 {
		e := newEnv(t, Options{})
		s, _ := e.register(valid("app"))
		closers := make([]*closer, 50)
		got := make([]any, 50)
		start(50, func(i int) {
			closers[i] = newCloser()
			got[i] = s.Attach(closers[i])
		})
		kept := s.Attached()
		closed := 0
		for i, c := range closers {
			if got[i] != kept {
				t.Fatal("a caller was handed another value than the one kept")
			}
			if c == kept {
				if c.count() != 0 {
					t.Fatal("the kept value was closed")
				}
				continue
			}
			closed += c.count()
		}
		if kept == nil || closed != 49 {
			t.Fatalf("%d of 49 values not kept were closed", closed)
		}
		s.End()
		if kept.(*closer).count() != 1 {
			t.Fatal("the kept value was not closed at the end")
		}
	}
}

// Ends of one sign-in by every way at once close its value exactly once and
// wipe its password; lookups, presence reports and resolves under way meanwhile
// see it either alive or ended, and once the ends have returned, ended.
func TestEndsAtOnceCloseOnce(t *testing.T) {
	for range 20 {
		e := newEnv(t, Options{})
		var signins []*Signin
		var bindings [][]byte
		var closers []*closer
		for i := range 8 {
			r := valid("app")
			r.PanelSession = fmt.Sprintf("ps-%d", i%2)
			s, b := e.register(r)
			c := newCloser()
			s.Attach(c)
			signins, bindings, closers = append(signins, s), append(bindings, b), append(closers, c)
		}
		held := make([][]byte, len(signins))
		for i, s := range signins {
			held[i] = s.secrets["password"]
		}
		start(64, func(i int) {
			k := i % len(signins)
			s, b := signins[k], bindings[k]
			h, _ := HashOf(b)
			switch i / len(signins) {
			case 0:
				s.End()
			case 1:
				e.reg.End(h)
			case 2:
				e.reg.EndPanelSession(s.panelSession)
			case 3:
				e.reg.EndAll()
			case 4:
				e.reg.Lookup(b)
			case 5:
				s.Touch()
			case 6:
				_, _, _ = s.Resolve(s.conn.ID)
			default:
				e.reg.Sweep()
			}
		})
		for i, s := range signins {
			if !s.Ended() || e.reg.Lookup(bindings[i]) != nil || s.Attached() != nil {
				t.Fatal("a sign-in is alive after every way of ending it")
			}
			closers[i].waitClosed(t)
			if n := closers[i].count(); n != 1 {
				t.Fatalf("a value was closed %d times", n)
			}
			for _, b := range held[i] {
				if b != 0 {
					t.Fatal("a password was not wiped")
				}
			}
		}
		if len(e.reg.live) != 0 {
			t.Fatal("the registry still holds ended sign-ins")
		}
	}
}

// Registrations, lookups, presence reports, sweeps and ends at once, with the
// clock moving: at the end every sign-in is either alive and found, or ended,
// not found and closed exactly once.
func TestEverythingAtOnce(t *testing.T) {
	old := endWait
	endWait = time.Second
	t.Cleanup(func() { endWait = old })
	e := newEnv(t, Options{MaxSignins: 40, MaxPerAccount: 40, MaxPerPanelSession: 40})
	type made struct {
		s *Signin
		b []byte
		c *closer
	}
	var mu sync.Mutex
	var all []made
	start(120, func(i int) {
		r := valid("app")
		r.Idle, r.Life = 2*time.Minute, time.Hour
		r.PanelSession = fmt.Sprintf("ps-%d", i%3)
		b := append([]byte(nil), r.Binding...)
		s, err := e.reg.Register(r)
		if err != nil {
			var ce *CapError
			if !errors.As(err, &ce) {
				t.Errorf("register: %v", err)
			}
			return
		}
		c := newCloser()
		s.Attach(c)
		mu.Lock()
		all = append(all, made{s, b, c})
		mu.Unlock()
		switch i % 6 {
		case 0:
			e.reg.Lookup(b)
		case 1:
			s.Touch()
		case 2:
			e.reg.Sweep()
		case 3:
			s.End()
		case 4:
			e.clock.Add(10 * time.Second)
		default:
			if i%12 == 5 {
				e.reg.EndPanelSession("ps-2")
			}
		}
	})
	e.reg.Sweep()
	alive := 0
	for _, m := range all {
		found := e.reg.Lookup(m.b)
		switch {
		case found == m.s && !m.s.Ended():
			alive++
			if m.c.count() != 0 {
				t.Fatal("a live sign-in's value was closed")
			}
		case found == nil && m.s.Ended():
			m.c.waitClosed(t)
			if m.c.count() != 1 {
				t.Fatalf("an ended sign-in's value was closed %d times", m.c.count())
			}
		default:
			t.Fatalf("a sign-in is found %v and ended %v", found != nil, m.s.Ended())
		}
	}
	if a := e.reg.About(); a.Signins != alive || len(e.reg.live) != alive {
		t.Fatalf("the registry counts %d (%d kept), %d are alive", a.Signins, len(e.reg.live), alive)
	}
}
