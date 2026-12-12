package panel

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// A registry with a sign-in at registration answers only once the sign-in
// passed: while it runs the sign-in is not found and not counted, though it
// holds its binding and its place under the caps; once it passed, the sign-in
// is found, with what the sign-in attached.
func TestARegistrationIsFoundOnlyOnceItSignedIn(t *testing.T) {
	e := newEnv(t, Options{MaxPerAccount: 1})
	entered, release := make(chan *Signin, 1), make(chan struct{})
	attached := newCloser()
	e.reg.SetSignIn(func(ctx context.Context, s *Signin) error {
		s.Attach(attached)
		entered <- s
		<-release
		return nil
	})
	r := valid("ada")
	binding := append([]byte(nil), r.Binding...)
	type result struct {
		s   *Signin
		err error
	}
	done := make(chan result, 1)
	go func() {
		s, err := e.reg.Register(r)
		done <- result{s, err}
	}()
	pending := <-entered
	if e.reg.Lookup(binding) != nil {
		t.Fatal("a sign-in still signing in was found")
	}
	if a := e.reg.About(); a.Signins != 0 {
		t.Fatalf("a sign-in still signing in was counted: %+v", a)
	}
	again := valid("ada")
	again.Binding = append([]byte(nil), binding...)
	if _, err := e.reg.Register(again); !errors.Is(err, ErrBindingInUse) {
		t.Fatalf("the binding of a sign-in still signing in: %v", err)
	}
	var capErr *CapError
	if _, err := e.reg.Register(valid("bob")); !errors.As(err, &capErr) || capErr.Cap != CapAccount {
		t.Fatalf("the cap with a sign-in still signing in: %v", err)
	}
	close(release)
	res := <-done
	if res.err != nil || res.s != pending {
		t.Fatalf("register: %v", res.err)
	}
	if e.reg.Lookup(binding) != pending || pending.Attached() != attached || pending.Connections() != DefaultConnections {
		t.Fatal("the sign-in is not found as it was signed in")
	}
}

// A registration whose sign-in fails registers nothing: the sign-in is ended,
// its password wiped, what it attached closed, and its binding free again.
func TestARegistrationThatCannotSignInRegistersNothing(t *testing.T) {
	e := newEnv(t, Options{})
	refused := &engine.Error{Code: engine.CodeSignIn, Position: -1, Message: "refused"}
	var seen *Signin
	attached := newCloser()
	e.reg.SetSignIn(func(ctx context.Context, s *Signin) error {
		seen = s
		s.Attach(attached)
		return refused
	})
	r := valid("ada")
	binding := append([]byte(nil), r.Binding...)
	_, err := e.reg.Register(r)
	var si *SignInError
	if !errors.As(err, &si) || !errors.Is(err, refused) || si.TimedOut {
		t.Fatalf("register: %v", err)
	}
	if e.reg.Lookup(binding) != nil || e.reg.About().Signins != 0 || !seen.Ended() {
		t.Fatal("a refused sign-in was kept")
	}
	if _, _, err := seen.Resolve(seen.Connection().ID); !errors.Is(err, work.ErrEnded) {
		t.Fatalf("the refused sign-in's password is still there: %v", err)
	}
	select {
	case <-attached.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("what the refused sign-in attached was not closed")
	}
	e.reg.SetSignIn(func(context.Context, *Signin) error { return nil })
	again := valid("ada")
	again.Binding = binding
	e.register(again)
}

// The sign-in runs under SignInWait; one that passes it is answered as timed
// out.
func TestASignInPastItsBoundIsTimedOut(t *testing.T) {
	saved := signInWait
	signInWait = 50 * time.Millisecond
	t.Cleanup(func() { signInWait = saved })
	e := newEnv(t, Options{})
	e.reg.SetSignIn(func(ctx context.Context, s *Signin) error {
		<-ctx.Done()
		return &engine.Error{Code: engine.CodeStopped, Position: -1}
	})
	_, err := e.reg.Register(valid("ada"))
	var si *SignInError
	if !errors.As(err, &si) || !si.TimedOut {
		t.Fatalf("register: %v", err)
	}
}

// A sign-in ended while it signs in (the panel ends its panel session, the
// program stops) is refused as ended, whatever the sign-in answered.
func TestASignInEndedWhileItSignsInIsRefused(t *testing.T) {
	e := newEnv(t, Options{})
	e.reg.SetSignIn(func(ctx context.Context, s *Signin) error {
		e.reg.EndPanelSession("ps-1")
		return nil
	})
	r := valid("ada")
	binding := append([]byte(nil), r.Binding...)
	if _, err := e.reg.Register(r); !errors.Is(err, ErrEndedAtSignIn) {
		t.Fatalf("register: %v", err)
	}
	if e.reg.Lookup(binding) != nil {
		t.Fatal("an ended sign-in was found")
	}
}

// The number of connections is 1 by default, 1 or 2 when given, and refused
// otherwise.
func TestTheNumberOfConnectionsIsOneOrTwo(t *testing.T) {
	e := newEnv(t, Options{})
	for _, c := range []struct {
		in, want int
		limit    int
	}{{0, 1, 0}, {1, 1, 0}, {2, 2, 0}, {3, 0, 2}, {-1, 0, 0}} {
		r := valid("ada")
		r.Connections = c.in
		s, err := e.reg.Register(r)
		if c.want == 0 {
			var fe *work.FieldError
			if !errors.As(err, &fe) || fe.Field != "connections" || fe.Limit != c.limit {
				t.Fatalf("%d connections: %v", c.in, err)
			}
			continue
		}
		if err != nil || s.Connections() != c.want {
			t.Fatalf("%d connections: %v", c.in, err)
		}
		s.End()
	}
}
