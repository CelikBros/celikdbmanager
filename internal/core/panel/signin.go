package panel

import (
	"io"
	"maps"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Signin is one sign-in of the registry. Its methods may be called from
// several goroutines at once, and after it has ended: then each answers as for
// a sign-in that is gone (Touch false, Remaining 0, Resolve work.ErrEnded,
// Attached nil).
type Signin struct {
	reg  *Registry
	hash Hash

	// Fixed at registration.
	panelSession string
	account      string
	origin       string
	returnLink   string
	language     string
	idle, life   time.Duration
	started      time.Time
	conn         Connection
	databases    []string
	connections  int

	// Guarded by reg.mu. pending: the registration is signing in to the
	// database (SetSignIn).
	pending  bool
	last     time.Time
	ended    bool
	secrets  map[string][]byte
	attached io.Closer
}

// Connection is a sign-in's one connection as the screens may show it: no
// secret, only which secrets hold a value.
type Connection struct {
	// ID is the connection's identifier, random for each sign-in.
	ID string
	// Name is the name the registration gave, without its surrounding
	// blanks; "" when it gave none.
	Name   string
	Driver string
	Values map[string]string
	// SecretsSet lists the keys of the secrets given with a value, sorted.
	SecretsSet []string
}

// over reports whether s is past one of its limits at now. reg.mu is held.
func (s *Signin) over(now time.Time) bool {
	return now.Sub(s.last) >= s.idle || now.Sub(s.started) >= s.life
}

// Touch restarts the idle limit: the presence report. It never moves the life
// limit. A sign-in that has ended, or that is past a limit already, is not
// brought back: Touch ends the latter (waiting for its work to close, at most
// endWait), and reports false for both.
func (s *Signin) Touch() bool {
	r := s.reg
	r.mu.Lock()
	if s.ended {
		r.mu.Unlock()
		return false
	}
	now := r.now()
	if s.over(now) {
		done := r.endLocked(s.hash, s)
		r.mu.Unlock()
		waitAll(done)
		return false
	}
	s.last = now
	r.mu.Unlock()
	return true
}

// Remaining returns how long the sign-in lasts without another presence
// report: the shorter of what is left of its idle limit and of its life; 0
// once it has ended or is past a limit.
func (s *Signin) Remaining() time.Duration {
	r := s.reg
	r.mu.Lock()
	defer r.mu.Unlock()
	if s.ended {
		return 0
	}
	now := r.now()
	left := min(s.idle-now.Sub(s.last), s.life-now.Sub(s.started))
	return max(left, 0)
}

// End ends the sign-in, and waits for its work to close, at most endWait. It
// may be called more than once and from several goroutines; only the first
// call ends anything.
func (s *Signin) End() {
	r := s.reg
	r.mu.Lock()
	done := r.endLocked(s.hash, s)
	r.mu.Unlock()
	waitAll(done)
}

// Ended reports whether the sign-in has ended.
func (s *Signin) Ended() bool {
	r := s.reg
	r.mu.Lock()
	defer r.mu.Unlock()
	return s.ended
}

// Attach ties c to the sign-in, once: the workspace, made when the sign-in is
// first used, closed when the sign-in ends. It returns what is attached after
// the call, and closes c whenever it does not keep it:
//
//   - c, when nothing was attached;
//   - what was attached before, when something was (c is closed);
//   - nil, when the sign-in has ended (c is closed).
//
// So two requests that each make a workspace for the same new sign-in end up
// with the same one.
func (s *Signin) Attach(c io.Closer) io.Closer {
	r := s.reg
	r.mu.Lock()
	if s.ended || s.attached != nil {
		kept := s.attached
		r.mu.Unlock()
		_ = c.Close()
		return kept
	}
	s.attached = c
	r.mu.Unlock()
	return c
}

// Attached returns what Attach tied to the sign-in, or nil (nothing yet, or
// the sign-in has ended).
func (s *Signin) Attached() io.Closer {
	r := s.reg
	r.mu.Lock()
	defer r.mu.Unlock()
	return s.attached
}

// Resolve gives what opening the sign-in's one connection needs: its target
// and its secrets. It answers work.ErrUnknownConnection for any other
// identifier and work.ErrEnded once the sign-in has ended. Each call hands out
// a new copy; a copy is a Go string, which the program cannot wipe, and lives
// until the engine's sign-in is done with it and the collector takes it.
func (s *Signin) Resolve(id string) (engine.Target, engine.Secrets, error) {
	if id != s.conn.ID {
		return engine.Target{}, nil, work.ErrUnknownConnection
	}
	r := s.reg
	r.mu.Lock()
	defer r.mu.Unlock()
	if s.ended {
		return engine.Target{}, nil, work.ErrEnded
	}
	secrets := make(engine.Secrets, len(s.secrets))
	for k, v := range s.secrets {
		secrets[k] = engine.NewSecret(string(v))
	}
	return engine.Target{Driver: s.conn.Driver, Values: maps.Clone(s.conn.Values)}, secrets, nil
}

// Connection returns the sign-in's one connection, without its secrets. The
// caller may change what it returns.
func (s *Signin) Connection() Connection {
	c := s.conn
	c.Values = maps.Clone(c.Values)
	c.SecretsSet = append([]string{}, c.SecretsSet...)
	return c
}

// Databases returns the databases the sign-in may reach, as registered; never
// nil.
func (s *Signin) Databases() []string { return append([]string{}, s.databases...) }

// Origin returns the one origin the person's browser uses for the sign-in.
func (s *Signin) Origin() string { return s.origin }

// ReturnLink returns the link back to the panel.
func (s *Signin) ReturnLink() string { return s.returnLink }

// Language returns the sign-in's language.
func (s *Signin) Language() string { return s.language }
