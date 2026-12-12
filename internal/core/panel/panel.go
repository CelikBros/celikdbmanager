// Package panel keeps the sign-ins of the way of running inside the hosting
// panel: the panel signs people in, and registers each sign-in with the tool
// over a control connection of its own; every request then names its sign-in
// by a binding the panel's door adds to it.
//
// The registry holds many sign-ins at once, in memory only: nothing of it
// survives the program's stop. Each sign-in holds exactly one connection,
// fixed at registration, whose password lives in memory for the sign-in's life
// and is wiped when it ends. A sign-in ends at its idle limit (restarted only
// by the presence report, Signin.Touch), at its life limit however active the
// person is, when the panel ends it, and when the program stops (EndAll).
//
// The registry knows nothing of HTTP, sockets or how a binding travels: the
// HTTP side's adapter sits on it, as the stand-alone adapter sits on package
// standalone. It writes no log line, runs no goroutine of its own except to
// close an ended sign-in's attached work, and reads the time only from the
// clock it is given; the program calls Sweep now and then.
//
// No error of this package holds a binding, a hash, a password or any value of
// a registration: an error names the field it refuses, and nothing more.
package panel

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The default caps, and the most any cap may be set to.
const (
	DefaultMaxSignins         = 256
	DefaultMaxPerAccount      = 16
	DefaultMaxPerPanelSession = 8
	MaxCap                    = 10000
)

// endWait bounds how long a caller that may wait (End, EndPanelSession,
// EndAll, and a request that meets a sign-in past its limits) waits for the
// ended sign-ins' attached work to close. The work package bounds each close
// by its own wait, so this is a second bound. Tests shorten it.
var endWait = 15 * time.Second

// Hash is the SHA-256 of a binding: all the registry keeps of it.
type Hash [sha256.Size]byte

// HashOf returns the SHA-256 of a binding, or false when the value cannot be
// one (it is not BindingSize bytes long).
func HashOf(binding []byte) (Hash, bool) {
	if len(binding) != BindingSize {
		return Hash{}, false
	}
	return sha256.Sum256(binding), true
}

// Options configure a registry.
type Options struct {
	// Drivers are the program's drivers: a registration's connection is
	// checked against its driver's connection form. Required.
	Drivers *engine.Registry
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// The caps: the most sign-ins alive at once in all, for one account and
	// for one panel session. Zero means the default; each may be at most
	// MaxCap.
	MaxSignins         int
	MaxPerAccount      int
	MaxPerPanelSession int
}

// ErrOptions refuses options New cannot work with.
var ErrOptions = errors.New("the registry's options are not valid")

// Registry is the sign-ins alive in the panel's way of running.
type Registry struct {
	drivers    *engine.Registry
	now        func() time.Time
	maxAll     int
	maxAccount int
	maxPanel   int

	// mu guards live and the changing state of every sign-in (see Signin).
	mu   sync.Mutex
	live map[Hash]*Signin
	// signIn, when set, signs a registration in to its database before it
	// is answered (SetSignIn).
	signIn func(context.Context, *Signin) error
	// ended holds the hashes of the bindings ends named, with when
	// (remember.go); at most maxRemembered (MaxRemembered; tests lower it).
	ended         map[Hash]time.Time
	maxRemembered int
}

// New returns an empty registry.
func New(o Options) (*Registry, error) {
	if o.Drivers == nil {
		return nil, ErrOptions
	}
	r := &Registry{drivers: o.Drivers, now: o.Now, live: map[Hash]*Signin{}, ended: map[Hash]time.Time{}, maxRemembered: MaxRemembered}
	if r.now == nil {
		r.now = time.Now
	}
	for _, c := range []struct {
		dst *int
		v   int
		def int
	}{
		{&r.maxAll, o.MaxSignins, DefaultMaxSignins},
		{&r.maxAccount, o.MaxPerAccount, DefaultMaxPerAccount},
		{&r.maxPanel, o.MaxPerPanelSession, DefaultMaxPerPanelSession},
	} {
		switch {
		case c.v == 0:
			*c.dst = c.def
		case c.v < 0 || c.v > MaxCap:
			return nil, ErrOptions
		default:
			*c.dst = c.v
		}
	}
	return r, nil
}

// Registration is what the panel registers a sign-in with.
type Registration struct {
	// Binding is 32 random bytes the panel made; the panel's door adds it
	// to every request of the sign-in. The registry keeps only its SHA-256.
	Binding []byte
	// PanelSession is the panel's session the sign-in was made in, opaque
	// (already a hash): EndPanelSession ends every sign-in of it.
	PanelSession string
	// Account is the panel's account, opaque: the cap per account counts by
	// it.
	Account string
	// Origin is the one origin the person's browser uses for the tool.
	Origin string
	// ReturnLink is the screens' link back to the panel.
	ReturnLink string
	// Language is one of the product's languages (engine.Languages).
	Language string
	// Idle and Life are the sign-in's idle and life limits.
	Idle time.Duration
	Life time.Duration
	// Name is the connection's name as the screens show it, optional: when
	// it is empty the screens show the driver's display name. It is checked
	// by the rule a saved connection's name is checked by (see checkName),
	// and kept with its surrounding blanks taken away.
	Name string
	// Driver, Values and Secrets are the one connection, in the driver's
	// form keys (see engine.Target and engine.Secrets). Register takes the
	// secrets: it copies them and clears the bytes of the caller's slices.
	Driver  string
	Values  map[string]string
	Secrets map[string][]byte
	// Databases are the only databases the sign-in may reach, at least one
	// (engine.OpenOptions.Databases); where the driver's form names the
	// database the connection is made to, the list holds it. The screens
	// show them as well.
	Databases []string
	// Connections is the most connections to the database server the
	// sign-in may hold at once: 1 or 2 (MaxConnectionsPerSignin), and
	// DefaultConnections when 0.
	Connections int
}

// wipe clears what a registration holds that is secret: the binding and the
// secrets' bytes.
func (in *Registration) wipe() {
	clear(in.Binding)
	for _, b := range in.Secrets {
		clear(b)
	}
}

// check checks every field of a registration against its bounds and rules,
// and returns the binding's hash.
func (r *Registry) check(in *Registration) (Hash, error) {
	h, err := hashBinding(in.Binding)
	if err != nil {
		return Hash{}, err
	}
	for _, step := range []func() error{
		func() error { return checkOpaque("panel_session", in.PanelSession) },
		func() error { return checkOpaque("account", in.Account) },
		func() error { return checkOrigin(in.Origin) },
		func() error { return checkReturnLink(in.ReturnLink) },
		func() error { return checkLanguage(in.Language) },
		func() error { return checkLimits(in.Idle, in.Life) },
		func() error { return checkName(in.Name) },
		func() error { return checkConnection(r.drivers, in.Driver, in.Values, in.Secrets) },
		func() error { return checkDatabases(r.drivers, in.Driver, in.Values, in.Databases) },
		func() (err error) { in.Connections, err = checkConnections(in.Connections); return },
	} {
		if err := step(); err != nil {
			return Hash{}, err
		}
	}
	return h, nil
}

// newConnectionID returns a random identifier for a sign-in's connection, so
// that what one sign-in's page kept of its connection never matches another
// sign-in's.
func newConnectionID() string {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		panic(err) // crypto/rand does not fail on a supported system
	}
	return hex.EncodeToString(raw)
}

// Register checks a registration and, when every field passes and no cap is
// reached, adds the sign-in. Its errors are a *work.FieldError for a field
// that is refused, ErrBindingInUse while a sign-in with the same binding is
// alive, a *CapError when a cap is reached, and ErrEndedBefore when an end
// named the binding within EndRemembered (checked before any sign-in to the
// database, and again when the sign-in would become live). Whatever the
// outcome, the caller's binding and secret bytes are cleared before it returns.
//
// A sign-in past its limits that Register meets while it counts is ended (as
// Sweep would), and does not count; a sign-in within its limits is never ended
// to make room.
func (r *Registry) Register(in Registration) (*Signin, error) {
	defer in.wipe()
	h, err := r.check(&in)
	if err != nil {
		return nil, err
	}
	s := &Signin{
		reg:          r,
		hash:         h,
		panelSession: in.PanelSession,
		account:      in.Account,
		origin:       in.Origin,
		returnLink:   in.ReturnLink,
		language:     in.Language,
		idle:         in.Idle,
		life:         in.Life,
		conn: Connection{
			ID:     newConnectionID(),
			Name:   strings.TrimSpace(in.Name),
			Driver: in.Driver,
			Values: maps.Clone(in.Values),
		},
		databases:   append([]string{}, in.Databases...),
		connections: in.Connections,
	}
	if s.conn.Values == nil {
		s.conn.Values = map[string]string{}
	}
	s, signIn, err := r.add(in, s, h)
	if err != nil || signIn == nil {
		return s, err
	}
	if err := r.signInNow(signIn, s); err != nil {
		return nil, err
	}
	return s, nil
}

// add counts the caps and adds s, pending when the registry signs in at
// registration (signIn is then returned).
func (r *Registry) add(in Registration, s *Signin, h Hash) (*Signin, func(context.Context, *Signin) error, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	var all, account, panel int
	for hh, o := range r.live {
		if o.over(now) {
			r.endLocked(hh, o)
			continue
		}
		all++
		if o.account == in.Account {
			account++
		}
		if o.panelSession == in.PanelSession {
			panel++
		}
	}
	switch {
	case r.rememberedLocked(h, now):
		return nil, nil, ErrEndedBefore
	case r.live[h] != nil:
		return nil, nil, ErrBindingInUse
	case all >= r.maxAll:
		return nil, nil, &CapError{Cap: CapAll, Limit: r.maxAll}
	case account >= r.maxAccount:
		return nil, nil, &CapError{Cap: CapAccount, Limit: r.maxAccount}
	case panel >= r.maxPanel:
		return nil, nil, &CapError{Cap: CapPanelSession, Limit: r.maxPanel}
	}
	s.secrets = make(map[string][]byte, len(in.Secrets))
	for k, v := range in.Secrets {
		s.secrets[k] = append([]byte(nil), v...)
		if len(v) > 0 {
			s.conn.SecretsSet = append(s.conn.SecretsSet, k)
		}
	}
	slices.Sort(s.conn.SecretsSet)
	s.started, s.last = now, now
	s.pending = r.signIn != nil
	r.live[h] = s
	return s, r.signIn, nil
}

// Lookup returns the sign-in a binding belongs to, or nil. It never counts as
// activity. A sign-in it finds past its limits it ends, waits for its work to
// close (at most endWait), and answers nil.
//
// The binding is compared only through its SHA-256, as the key of the map: a
// lookup's timing can tell at most something of the hash of the value looked
// up, which tells nothing of any live binding.
func (r *Registry) Lookup(binding []byte) *Signin {
	h, ok := HashOf(binding)
	if !ok {
		return nil
	}
	r.mu.Lock()
	s := r.live[h]
	if s == nil || s.pending {
		// A sign-in still signing in to its database is not found
		// (SetSignIn): its registration has not been answered.
		r.mu.Unlock()
		return nil
	}
	if s.over(r.now()) {
		done := r.endLocked(h, s)
		r.mu.Unlock()
		waitAll(done)
		return nil
	}
	r.mu.Unlock()
	return s
}

// End ends the sign-in whose binding has the hash h, and waits for its work
// to close, at most endWait. It reports whether there was one alive. It
// remembers h as EndBinding does.
func (r *Registry) End(h Hash) bool {
	ended, _ := r.EndBinding(h)
	return ended
}

// EndPanelSession ends every sign-in of a panel session, waits for their work
// to close (at most endWait in all), and returns how many it ended. It
// remembers the bindings it ended (EndPanelSessionRemembered).
func (r *Registry) EndPanelSession(panelSession string) int {
	n, _ := r.EndPanelSessionRemembered(panelSession)
	return n
}

func samePanelSession(s *Signin, panelSession string) bool {
	return subtle.ConstantTimeCompare([]byte(s.panelSession), []byte(panelSession)) == 1
}

// EndAll ends every sign-in, waits for their work to close (at most endWait in
// all), and returns how many it ended. The program calls it when it stops. It
// remembers the bindings it ended (EndAllRemembered).
func (r *Registry) EndAll() int {
	n, _ := r.EndAllRemembered()
	return n
}

// endWhere ends every sign-in that matches, remembers their bindings, waits
// for their work to close, and returns how many it ended and whether every
// binding is remembered.
func (r *Registry) endWhere(match func(*Signin) bool) (int, bool) {
	var done []<-chan struct{}
	all := true
	r.mu.Lock()
	now := r.now()
	for h, s := range r.live {
		if match(s) {
			all = r.rememberLocked(h, now) && all
			done = append(done, r.endLocked(h, s))
		}
	}
	r.mu.Unlock()
	waitAll(done...)
	return len(done), all
}

// Sweep ends every sign-in past one of its limits, without waiting for their
// work to close, and returns the sign-ins still alive. The program calls it
// now and then, so that a sign-in's engine sessions are closed and its
// password wiped even when no request comes.
func (r *Registry) Sweep() []*Signin {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	alive := make([]*Signin, 0, len(r.live))
	for h, s := range r.live {
		if s.over(now) {
			r.endLocked(h, s)
			continue
		}
		alive = append(alive, s)
	}
	return alive
}

// About is what the registry tells of itself: counts and limits, no secret.
type About struct {
	// Signins counts the sign-ins within their limits; Accounts and
	// PanelSessions the distinct accounts and panel sessions they belong to.
	Signins       int
	Accounts      int
	PanelSessions int

	MaxSignins         int
	MaxPerAccount      int
	MaxPerPanelSession int

	MinIdle, MaxIdle time.Duration
	MinLife, MaxLife time.Duration

	// EndRemembered is how long an end's binding is remembered, and
	// MaxRemembered how many at most (remember.go).
	EndRemembered time.Duration
	MaxRemembered int
}

// About returns the counts and the limits. It ends nothing.
func (r *Registry) About() About {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	accounts := map[string]bool{}
	panels := map[string]bool{}
	a := About{
		MaxSignins: r.maxAll, MaxPerAccount: r.maxAccount, MaxPerPanelSession: r.maxPanel,
		MinIdle: MinIdle, MaxIdle: MaxIdle, MinLife: MinLife, MaxLife: MaxLife,
		EndRemembered: EndRemembered, MaxRemembered: r.maxRemembered,
	}
	for _, s := range r.live {
		if s.over(now) || s.pending {
			continue
		}
		a.Signins++
		accounts[s.account] = true
		panels[s.panelSession] = true
	}
	a.Accounts, a.PanelSessions = len(accounts), len(panels)
	return a
}

// endLocked ends a sign-in, at once for every caller: it leaves the registry,
// its password is wiped, and what is attached to it is taken away. That is
// closed in the background, never in the caller's path; the channel returned
// is closed once it is. r.mu is held.
func (r *Registry) endLocked(h Hash, s *Signin) <-chan struct{} {
	if r.live[h] == s {
		delete(r.live, h)
	}
	// A second end finds nothing left to wipe or close.
	s.ended = true
	for _, b := range s.secrets {
		clear(b)
	}
	s.secrets = nil
	attached := s.attached
	s.attached = nil
	done := make(chan struct{})
	if attached == nil {
		close(done)
		return done
	}
	go func() {
		defer close(done)
		_ = attached.Close()
	}()
	return done
}

// waitAll waits until every channel is closed, at most endWait in all.
func waitAll(done ...<-chan struct{}) {
	limit := time.NewTimer(endWait)
	defer limit.Stop()
	for _, ch := range done {
		select {
		case <-ch:
		case <-limit.C:
			return
		}
	}
}
