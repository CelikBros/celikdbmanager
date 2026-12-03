package standalone

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// MinPasswordLength is the shortest administrator password, in characters.
// It is the only rule on the password: length is what makes it hard to guess.
const MinPasswordLength = 12

// IdleLimit is how long a sign-in lasts without a request the person caused.
const IdleLimit = 15 * time.Minute

// The sign-in attempt limit: after maxFailures wrong passwords in a row, the
// next attempt is refused for firstLockout, the wait doubling with every
// further wrong password up to lastLockout. A right password clears the count.
const (
	maxFailures  = 5
	firstLockout = time.Minute
	lastLockout  = 15 * time.Minute
)

// Errors of signing in.
var (
	ErrPasswordTooShort = errors.New("the password is shorter than 12 characters")
)

// LockedError refuses a sign-in attempt while the attempt limit holds.
type LockedError struct {
	RetryAfter time.Duration
}

func (e *LockedError) Error() string { return "too many wrong passwords; try again later" }

// SessionCookie is the name of the browser cookie that carries the sign-in.
const SessionCookie = "cdm_session"

// Credentials are what a sign-in hands the browser: two random values, both
// needed for every later request.
//
// Cookie travels as the cookie SessionCookie. A browser sends a cookie to
// every port of the host it was set for (RFC 6265bis, section 8.5: cookies do
// not provide isolation by port), so another program listening on the same
// host name would receive it. PageKey therefore travels in a header the
// tool's own page sets from its own storage, which browsers keep apart per
// origin, port included. Neither alone signs anything in.
type Credentials struct {
	Cookie  string
	PageKey string
}

// Session is one signed-in browser. The server keeps only the SHA-256 of each
// value the browser holds, so the stored record cannot be replayed as them.
type Session struct {
	cookie [sha256.Size]byte
	page   [sha256.Size]byte
	key    *DataKey
	auth   *Auth

	// Guarded by Auth.mu.
	last     time.Time
	ended    bool
	attached io.Closer
}

// Auth is the administrator's sign-in. One browser is signed in at a time: a
// new sign-in ends the session before it.
type Auth struct {
	store *Store
	now   func() time.Time
	idle  time.Duration

	// attempt serialises setup and sign-in, so that each attempt is counted
	// before the next is checked and only one key derivation (64 MiB of
	// memory) runs at a time.
	attempt sync.Mutex

	mu          sync.Mutex
	current     *Session
	failures    int
	lockedUntil time.Time
}

// NewAuth returns the sign-in over a store. now is the clock (time.Now when
// nil).
func NewAuth(store *Store, now func() time.Time) *Auth {
	if now == nil {
		now = time.Now
	}
	return &Auth{store: store, now: now, idle: IdleLimit}
}

// Store returns the store the sign-in opens.
func (a *Auth) Store() *Store { return a.store }

func newToken() (string, [sha256.Size]byte) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		panic(err) // crypto/rand does not fail on a supported system
	}
	return base64.RawURLEncoding.EncodeToString(raw), sha256.Sum256(raw)
}

// SetUp sets the administrator password on first run and signs in.
func (a *Auth) SetUp(password string) (Credentials, *Session, error) {
	a.attempt.Lock()
	defer a.attempt.Unlock()
	if a.store.IsSetUp() {
		return Credentials{}, nil, ErrAlreadySetUp
	}
	if utf8.RuneCountInString(password) < MinPasswordLength {
		return Credentials{}, nil, ErrPasswordTooShort
	}
	key, err := a.store.SetUp(password)
	if err != nil {
		return Credentials{}, nil, err
	}
	creds, s := a.begin(key)
	return creds, s, nil
}

// SignIn checks the administrator password and signs in. While the attempt
// limit holds it answers *LockedError without looking at the password.
func (a *Auth) SignIn(password string) (Credentials, *Session, error) {
	a.attempt.Lock()
	defer a.attempt.Unlock()
	if !a.store.IsSetUp() {
		return Credentials{}, nil, ErrNotSetUp
	}
	a.mu.Lock()
	now := a.now()
	if wait := a.lockedUntil.Sub(now); wait > 0 {
		a.mu.Unlock()
		return Credentials{}, nil, &LockedError{RetryAfter: wait}
	}
	a.mu.Unlock()

	key, err := a.store.Unlock(password)
	if err != nil {
		if errors.Is(err, ErrWrongPassword) {
			a.mu.Lock()
			a.failures++
			if a.failures >= maxFailures {
				a.lockedUntil = a.now().Add(lockout(a.failures))
			}
			a.mu.Unlock()
		}
		return Credentials{}, nil, err
	}
	a.mu.Lock()
	a.failures = 0
	a.lockedUntil = time.Time{}
	a.mu.Unlock()
	creds, s := a.begin(key)
	return creds, s, nil
}

// lockout is how long attempts are refused after the given number of wrong
// passwords in a row (at least maxFailures).
func lockout(failures int) time.Duration {
	wait := firstLockout
	for i := maxFailures; i < failures && wait < lastLockout; i++ {
		wait *= 2
	}
	return min(wait, lastLockout)
}

// begin makes the new session the current one and ends the one before it.
func (a *Auth) begin(key *DataKey) (Credentials, *Session) {
	cookie, cookieHash := newToken()
	page, pageHash := newToken()
	s := &Session{cookie: cookieHash, page: pageHash, key: key, auth: a}
	a.mu.Lock()
	s.last = a.now()
	old := a.current
	a.current = s
	a.mu.Unlock()
	if old != nil {
		a.end(old)
	}
	return Credentials{Cookie: cookie, PageKey: page}, s
}

// hashOf returns the SHA-256 of a value a sign-in handed out, or false when
// the value cannot be one.
func hashOf(value string) ([sha256.Size]byte, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(raw) != 32 {
		return [sha256.Size]byte{}, false
	}
	return sha256.Sum256(raw), true
}

// Lookup returns the session both values belong to, or nil. It does not count
// as activity. A session found idle past the limit is ended here.
func (a *Auth) Lookup(cookie, pageKey string) *Session {
	cookieHash, ok1 := hashOf(cookie)
	pageHash, ok2 := hashOf(pageKey)
	if !ok1 || !ok2 {
		return nil
	}
	a.mu.Lock()
	s := a.current
	if s == nil || subtle.ConstantTimeCompare(s.cookie[:], cookieHash[:])&subtle.ConstantTimeCompare(s.page[:], pageHash[:]) != 1 {
		a.mu.Unlock()
		return nil
	}
	if a.now().Sub(s.last) >= a.idle {
		a.current = nil
		a.mu.Unlock()
		a.end(s)
		return nil
	}
	a.mu.Unlock()
	return s
}

// Touch records that the person did something. Only that keeps the session
// alive: no request extends it by being made (see httpapi's presence route).
func (a *Auth) Touch(s *Session) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !s.ended {
		s.last = a.now()
	}
}

// Remaining returns how long the session lasts without another request the
// person causes.
func (a *Auth) Remaining(s *Session) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s.ended {
		return 0
	}
	left := a.idle - a.now().Sub(s.last)
	if left < 0 {
		return 0
	}
	return left
}

// Current returns the signed-in session, or nil, ending it first if it has
// been idle past the limit.
func (a *Auth) Current() *Session {
	a.mu.Lock()
	s := a.current
	if s != nil && a.now().Sub(s.last) >= a.idle {
		a.current = nil
		a.mu.Unlock()
		a.end(s)
		return nil
	}
	a.mu.Unlock()
	return s
}

// Sweep ends the session if it has been idle past the limit. The program
// calls it now and then, so that an idle session's engine sessions are closed
// and its key dropped even when no request comes.
func (a *Auth) Sweep() { a.Current() }

// SignOut ends the session.
func (a *Auth) SignOut(s *Session) {
	a.mu.Lock()
	if a.current == s {
		a.current = nil
	}
	a.mu.Unlock()
	a.end(s)
}

// EndAll ends the signed-in session, if any. The program calls it when it
// stops.
func (a *Auth) EndAll() {
	a.mu.Lock()
	s := a.current
	a.current = nil
	a.mu.Unlock()
	if s != nil {
		a.end(s)
	}
}

// end closes what is attached to the session and drops its data key.
func (a *Auth) end(s *Session) {
	a.mu.Lock()
	if s.ended {
		a.mu.Unlock()
		return
	}
	s.ended = true
	attached := s.attached
	s.attached = nil
	a.mu.Unlock()
	if attached != nil {
		_ = attached.Close()
	}
	s.key.Drop()
}

// Attach ties something to the session that must end with it: the engine
// sessions and consoles opened for it. If the session has already ended, c is
// closed at once.
func (s *Session) Attach(c io.Closer) {
	a := s.auth
	a.mu.Lock()
	if s.ended {
		a.mu.Unlock()
		_ = c.Close()
		return
	}
	s.attached = c
	a.mu.Unlock()
}

// Attached returns what Attach tied to the session, or nil.
func (s *Session) Attached() io.Closer {
	a := s.auth
	a.mu.Lock()
	defer a.mu.Unlock()
	return s.attached
}

// Ended reports whether the session has ended.
func (s *Session) Ended() bool {
	a := s.auth
	a.mu.Lock()
	defer a.mu.Unlock()
	return s.ended
}

// Resolve opens a saved connection with the session's data key. It is the
// work package's Source in stand-alone mode.
func (s *Session) Resolve(id string) (engine.Target, engine.Secrets, error) {
	return s.auth.store.Open(s.key, id)
}

// Create saves a connection, sealing its secrets with the session's key.
func (s *Session) Create(d Draft) (Connection, error) {
	return s.auth.store.Create(s.key, d)
}

// Update changes a saved connection (see Store.Update).
func (s *Session) Update(id string, d Draft, secretKeys map[string]bool) (Connection, error) {
	return s.auth.store.Update(s.key, id, d, secretKeys)
}
