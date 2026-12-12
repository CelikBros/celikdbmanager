package panel

import (
	"context"
	"errors"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/work"
)

// A sign-in signs in to its database at registration (SetSignIn): the
// registration answers only once the database has accepted the person's user,
// and a registration the database refuses registers nothing.

// The bounds of a sign-in's connections to the database server: what the
// registration's Connections may ask, and what it gets when it asks nothing.
const (
	DefaultConnections      = 1
	MaxConnectionsPerSignin = 2
)

// SignInWait bounds the sign-in to the database that a registration makes
// (SetSignIn): the connection, the server's acceptance of the password and the
// questions asked right after it, all together. The panel's door gives a
// registration 20 seconds in all, a cold start of the program included, and
// counts on this bound being the shorter. A driver's own bound on connecting
// is ten seconds too; whichever passes first ends the sign-in, and a sign-in
// this bound ends is answered as timed out.
const SignInWait = 10 * time.Second

// signInWait is SignInWait; tests shorten it.
var signInWait = SignInWait

// ErrEndedAtSignIn refuses a registration whose sign-in was ended (by the
// panel, or by the program's stop) while it signed in to the database.
var ErrEndedAtSignIn = errors.New("the sign-in was ended while it signed in to the database")

// SignInError refuses a registration whose sign-in to the database failed. Err
// is the driver's error (an *engine.Error with its code) or the workspace's;
// TimedOut says that the bound (SignInWait) passed first. The registry holds no
// part of the registration in it.
type SignInError struct {
	Err      error
	TimedOut bool
}

func (e *SignInError) Error() string { return "the sign-in to the database failed: " + e.Err.Error() }

func (e *SignInError) Unwrap() error { return e.Err }

// SetSignIn makes every registration from now on sign in to its database
// before it is answered: Register calls fn with the new sign-in, under a
// context bounded by SignInWait, after every field passed and no cap was
// reached. Until fn returns, the sign-in counts against the caps and holds its
// binding, but Lookup does not find it and About does not count it. When fn
// fails the sign-in is ended (its password wiped, what fn attached closed) and
// Register answers a *SignInError. fn is expected to attach to the sign-in
// what it opened (Signin.Attach), so that the first request finds it open. The
// HTTP side of the panel's way sets it; a registry without it registers
// without signing in.
func (r *Registry) SetSignIn(fn func(ctx context.Context, s *Signin) error) {
	r.mu.Lock()
	r.signIn = fn
	r.mu.Unlock()
}

// Connections is the most connections to the database server the sign-in
// holds at once (Registration.Connections).
func (s *Signin) Connections() int { return s.connections }

// checkConnections checks the registration's number of connections: 0 asks
// for DefaultConnections.
func checkConnections(n int) (int, error) {
	switch {
	case n == 0:
		return DefaultConnections, nil
	case n < 1 || n > MaxConnectionsPerSignin:
		e := &work.FieldError{Field: "connections", Message: "the number of connections to the database server must be 1 or 2"}
		if n > MaxConnectionsPerSignin {
			e.Limit = MaxConnectionsPerSignin
		}
		return 0, e
	}
	return n, nil
}

// signInNow runs the registry's sign-in for s, which Register has just added
// as pending, and either makes s found or ends it. r.mu is not held.
func (r *Registry) signInNow(fn func(context.Context, *Signin) error, s *Signin) error {
	ctx, cancel := context.WithTimeout(context.Background(), signInWait)
	err := fn(ctx, s)
	timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded)
	cancel()

	r.mu.Lock()
	ended := s.ended
	if err == nil && !ended && r.rememberedLocked(s.hash, r.now()) {
		// An end named the binding while no sign-in was there to end
		// (remember.go): the sign-in never becomes live.
		ended = true
	}
	if err == nil && !ended {
		s.pending = false
		// The limits count from the moment the sign-in is found.
		now := r.now()
		s.started, s.last = now, now
		r.mu.Unlock()
		return nil
	}
	done := r.endLocked(s.hash, s)
	r.mu.Unlock()
	waitAll(done)
	if ended && err == nil {
		return ErrEndedAtSignIn
	}
	if ended && errors.Is(err, work.ErrEnded) {
		return ErrEndedAtSignIn
	}
	return &SignInError{Err: err, TimedOut: timedOut}
}
