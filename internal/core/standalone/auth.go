package standalone

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"iter"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// MinPasswordLength is the shortest administrator password, in characters.
// It is the only rule on the password: length is what makes it hard to guess.
const MinPasswordLength = 12

// MaxPasswordBytes is the longest administrator password, in bytes. A longer
// one is refused before anything else is done with it: it is never set, so it
// can never be right, and nobody may make the program hold or derive keys from
// passwords of any size.
const MaxPasswordBytes = 1024

// IdleLimit is how long a sign-in lasts without a request the person caused.
const IdleLimit = 15 * time.Minute

// The sign-in attempt limit: after maxFailures wrong passwords in a row,
// attempts are taken at most once every attemptGap. An attempt inside the gap
// is refused at once, without the key derivation, and told how long to wait. A
// right password clears the count.
//
// There is no lock that grows: one wrong password costs the person at most one
// gap, so somebody who sends a wrong password now and then can no longer keep
// the right one refused for hours. What a gap cannot do is tell the person's
// attempt from anybody else's: a flood that sends attempts at least once a gap
// and times them to its end takes every turn while it goes on.
const (
	maxFailures = 5
	attemptGap  = 3 * time.Second
)

// Errors of signing in.
var (
	ErrPasswordTooShort = errors.New("the password is shorter than 12 characters")
	// ErrPasswordTooLong: the password is longer than MaxPasswordBytes.
	ErrPasswordTooLong = errors.New("the password is longer than 1024 bytes")
	// ErrWrongSetupCode: the setup request did not carry the setup code
	// the program made at start.
	ErrWrongSetupCode = errors.New("the setup code is missing or wrong")
)

// The one-time setup code. Before setup anybody who reaches the port could set
// the administrator password: every local account and program can. So the
// program makes a code at start, gives it only to whoever can read its data
// directory (see the app package: a file there, and the terminal), and setup
// needs it. The code is 4 groups of 5 characters from an alphabet of 32 that
// leaves out the look-alikes 0, 1, I and O: 100 random bits. Auth keeps it in
// the process's memory, and drops it once setup has succeeded. A request that
// comes from the program's own account on this computer may set up without it
// (see SetUpWithoutCode); the code is made all the same.
const (
	setupAlphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	setupGroups   = 4
	setupGroupLen = 5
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

	// unlock checks a password: the store's Unlock (tests count the
	// derivations through it).
	unlock func(password string) (*DataKey, error)

	// setupCode is the code setup needs, without its dashes; nil once the
	// store is set up. Guarded by attempt.
	setupCode []byte
	// setUpDone is called once setup has succeeded (see WhenSetUp). Guarded
	// by attempt.
	setUpDone func()

	mu       sync.Mutex
	current  *Session
	failures int
	// lastAttempt is when the last attempt that ran the key derivation ended.
	lastAttempt time.Time
}

// NewAuth returns the sign-in over a store. now is the clock (time.Now when
// nil).
func NewAuth(store *Store, now func() time.Time) *Auth {
	if now == nil {
		now = time.Now
	}
	return &Auth{store: store, now: now, idle: IdleLimit, unlock: store.Unlock}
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

// NewSetupCode makes a new one-time setup code, replacing any earlier one, and
// returns it written in groups for a person to type. When the store is already
// set up it makes none and returns "". The program calls it once, at start.
func (a *Auth) NewSetupCode() string {
	a.attempt.Lock()
	defer a.attempt.Unlock()
	clear(a.setupCode)
	a.setupCode = nil
	if a.store.IsSetUp() {
		return ""
	}
	n := setupGroups * setupGroupLen
	// Five bits a character: 13 random bytes give the 100 bits needed, and
	// every character is drawn evenly from the 32.
	raw := make([]byte, (n*5+7)/8)
	if _, err := rand.Read(raw); err != nil {
		panic(err) // crypto/rand does not fail on a supported system
	}
	code := make([]byte, n)
	for i := range code {
		bit := i * 5
		v := uint(raw[bit/8])<<8 | uint(raw[min(bit/8+1, len(raw)-1)])
		code[i] = setupAlphabet[(v>>(11-bit%8))&31]
	}
	clear(raw)
	a.setupCode = code
	return formatSetupCode(code)
}

// WhenSetUp names a function that SetUp calls once the administrator password
// has been set, before it returns. The program removes the file that holds the
// setup code with it.
func (a *Auth) WhenSetUp(f func()) {
	a.attempt.Lock()
	defer a.attempt.Unlock()
	a.setUpDone = f
}

// SetupCode returns the setup code in effect, written in groups, or "" when
// there is none (the store is set up).
func (a *Auth) SetupCode() string {
	a.attempt.Lock()
	defer a.attempt.Unlock()
	if a.setupCode == nil {
		return ""
	}
	return formatSetupCode(a.setupCode)
}

func formatSetupCode(code []byte) string {
	var b strings.Builder
	for i, c := range code {
		if i > 0 && i%setupGroupLen == 0 {
			b.WriteByte('-')
		}
		b.WriteByte(c)
	}
	return b.String()
}

// setupCodeMatches compares a typed code with the one in effect, in constant
// time. Case, spaces and dashes do not matter.
func (a *Auth) setupCodeMatches(typed string) bool {
	if a.setupCode == nil {
		return false
	}
	got := make([]byte, 0, len(typed))
	for i := 0; i < len(typed); i++ {
		c := typed[i]
		switch {
		case c == '-' || c == ' ':
			continue
		case c >= 'a' && c <= 'z':
			c -= 'a' - 'A'
		}
		got = append(got, c)
	}
	return subtle.ConstantTimeCompare(got, a.setupCode) == 1
}

// SetUp sets the administrator password on first run and signs in. It needs
// the setup code (see NewSetupCode): without the right one it answers
// ErrWrongSetupCode and does not look at the password. A password longer than
// MaxPasswordBytes is refused first, with ErrPasswordTooLong.
func (a *Auth) SetUp(code, password string) (Credentials, *Session, error) {
	return a.setUp(true, code, password)
}

// SetUpWithoutCode is SetUp without the setup code, for a request the caller
// has found to come from this computer's own account and from nowhere else
// (see httpapi's setup rule): whoever that is can read the code's file
// anyway. Everything else is as in SetUp: the password's bounds, the refusal
// once the password is set, the code dropped and WhenSetUp's function called.
func (a *Auth) SetUpWithoutCode(password string) (Credentials, *Session, error) {
	return a.setUp(false, "", password)
}

func (a *Auth) setUp(withCode bool, code, password string) (Credentials, *Session, error) {
	if len(password) > MaxPasswordBytes {
		return Credentials{}, nil, ErrPasswordTooLong
	}
	a.attempt.Lock()
	defer a.attempt.Unlock()
	if a.store.IsSetUp() {
		return Credentials{}, nil, ErrAlreadySetUp
	}
	if withCode && !a.setupCodeMatches(code) {
		return Credentials{}, nil, ErrWrongSetupCode
	}
	if utf8.RuneCountInString(password) < MinPasswordLength {
		return Credentials{}, nil, ErrPasswordTooShort
	}
	key, err := a.store.SetUp(password)
	if err != nil {
		return Credentials{}, nil, err
	}
	clear(a.setupCode)
	a.setupCode = nil
	if a.setUpDone != nil {
		a.setUpDone()
	}
	creds, s := a.begin(key)
	return creds, s, nil
}

// SignIn checks the administrator password and signs in. After maxFailures
// wrong passwords in a row, an attempt that comes sooner than attemptGap after
// the last one that was checked is answered *LockedError without looking at
// the password. A password longer than MaxPasswordBytes is refused first, with
// ErrPasswordTooLong, and is not counted as an attempt: no password that long
// can have been set.
func (a *Auth) SignIn(password string) (Credentials, *Session, error) {
	if len(password) > MaxPasswordBytes {
		return Credentials{}, nil, ErrPasswordTooLong
	}
	a.attempt.Lock()
	defer a.attempt.Unlock()
	if !a.store.IsSetUp() {
		return Credentials{}, nil, ErrNotSetUp
	}
	a.mu.Lock()
	if a.failures >= maxFailures {
		if wait := a.lastAttempt.Add(attemptGap).Sub(a.now()); wait > 0 {
			a.mu.Unlock()
			return Credentials{}, nil, &LockedError{RetryAfter: wait}
		}
	}
	a.mu.Unlock()

	key, err := a.unlock(password)
	a.mu.Lock()
	a.lastAttempt = a.now()
	if err != nil {
		if errors.Is(err, ErrWrongPassword) {
			a.failures++
		}
		a.mu.Unlock()
		return Credentials{}, nil, err
	}
	a.failures = 0
	a.mu.Unlock()
	creds, s := a.begin(key)
	return creds, s, nil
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
// the value cannot be one. It allocates nothing: a request may carry many
// values to look at (see LookupAny).
func hashOf(value string) ([sha256.Size]byte, bool) {
	// A value is 32 random bytes in unpadded base64: 43 characters.
	var src [43]byte
	var raw [32]byte
	if len(value) != len(src) {
		return [sha256.Size]byte{}, false
	}
	copy(src[:], value)
	if n, err := base64.RawURLEncoding.Decode(raw[:], src[:]); err != nil || n != len(raw) {
		return [sha256.Size]byte{}, false
	}
	return sha256.Sum256(raw[:]), true
}

// LookupAny is Lookup for a request that carries several cookies of the
// sign-in's name (a browser sends every one that applies, see httpapi's
// session): it returns the session that the page key and any one of the
// cookies belong to, or nil. The page key is hashed once, and each cookie
// costs one decoding and one hash, with nothing allocated, so that a request
// head full of cookies stays cheap.
func (a *Auth) LookupAny(cookies iter.Seq[string], pageKey string) *Session {
	pageHash, ok := hashOf(pageKey)
	if !ok {
		return nil
	}
	a.mu.Lock()
	s := a.current
	var cookieWant [sha256.Size]byte
	if s != nil {
		cookieWant = s.cookie
	}
	pageMatches := s != nil && subtle.ConstantTimeCompare(s.page[:], pageHash[:]) == 1
	a.mu.Unlock()
	if !pageMatches {
		return nil
	}
	for c := range cookies {
		if h, ok := hashOf(c); ok && subtle.ConstantTimeCompare(cookieWant[:], h[:]) == 1 {
			// Lookup decides, under the lock, with the idle limit.
			return a.Lookup(c, pageKey)
		}
	}
	return nil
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
		// A request found it idle: the request waits for its work to
		// close, at most endWait, holding nothing meanwhile.
		a.endAndWait(s)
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
// been idle past the limit. It does not wait for the ended session's work to
// close (the sweep calls it, see Sweep).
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

// SignOut ends the session, and waits for its work to close, at most endWait.
func (a *Auth) SignOut(s *Session) {
	a.mu.Lock()
	if a.current == s {
		a.current = nil
	}
	a.mu.Unlock()
	a.endAndWait(s)
}

// endWait bounds how long a caller that may wait (sign-out, a request that
// finds the session idle, the program's stop) waits for an ended session's
// work to close. The work package bounds each close by its own closeWait, so
// this is a second bound.
const endWait = 15 * time.Second

// EndAll ends the signed-in session, if any, and waits for its work to close,
// at most endWait. The program calls it when it stops.
func (a *Auth) EndAll() {
	a.mu.Lock()
	s := a.current
	a.current = nil
	a.mu.Unlock()
	if s != nil {
		a.endAndWait(s)
	}
}

// endAndWait ends the session and waits for its work to close, at most
// endWait. It is for callers that hold nothing others wait for.
func (a *Auth) endAndWait(s *Session) {
	limit := time.NewTimer(endWait)
	defer limit.Stop()
	select {
	case <-a.end(s):
	case <-limit.C:
	}
}

// end ends the session: at once for the person (it is no longer current, so
// its values let nothing in, and its data key is wiped), and its attached
// work (engine sessions and consoles) is closed in the background. It returns
// a channel that is closed once that work is closed.
//
// The closing never runs in the caller's path: a new sign-in calls end while it
// holds the attempt lock, and the sweep calls it for an idle session, and a
// driver whose Close does not return must keep neither waiting (the work
// package bounds its own waits, see work.Workspace.Close).
func (a *Auth) end(s *Session) <-chan struct{} {
	done := make(chan struct{})
	a.mu.Lock()
	if s.ended {
		a.mu.Unlock()
		close(done)
		return done
	}
	s.ended = true
	attached := s.attached
	s.attached = nil
	a.mu.Unlock()
	s.key.Drop()
	go func() {
		defer close(done)
		if attached != nil {
			_ = attached.Close()
		}
	}()
	return done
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

// ResolveConnection is Resolve, and also returns the connection as it was read
// for the target (see Store.OpenConnection).
func (s *Session) ResolveConnection(id string) (Connection, engine.Target, engine.Secrets, error) {
	return s.auth.store.OpenConnection(s.key, id)
}

// Create saves a connection, sealing its secrets with the session's key.
func (s *Session) Create(d Draft) (Connection, error) {
	return s.auth.store.Create(s.key, d)
}

// Update changes a saved connection (see Store.Update).
func (s *Session) Update(id string, from uint64, d Draft, secretKeys map[string]bool) (Connection, error) {
	return s.auth.store.Update(s.key, id, from, d, secretKeys)
}
