// Package httpapi is the program's HTTP side: the JSON API under /api/v1 and
// the web screens. It joins the stand-alone sign-in (package standalone) to the
// person's open work (package work).
//
// The handlers and their tests are the API's specification: the screens are
// written against them.
package httpapi

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// maxBody is the largest request body the API reads for a route that needs a
// sign-in.
const maxBody = 1 << 20

// smallBody is the largest request body the API reads for a route that needs
// no sign-in (the state, setup, sign-in and sign-out). None of them takes more
// than a password and a setup code.
const smallBody = 4 << 10

// The requests that may be under way at once without a sign-in. Each holds at
// most smallBody bytes of body, so all of them together hold at most
// (maxAttempts+maxAnonymous)*smallBody.
const (
	// maxAttempts bounds the setup and sign-in requests under way, those
	// waiting for their turn at the key derivation included. One more is
	// answered at once with too_many_attempts.
	maxAttempts = 4
	// maxAnonymous bounds the other requests that carry a body and no valid
	// sign-in (the state and sign-out, which need none). One more is
	// answered at once with too_many_requests. A request to any other route
	// without a sign-in is refused before its body is read at all.
	maxAnonymous = 8
)

// bodyTimeout bounds the time for reading a request's body. It bounds the
// reading only, never the handler's run (see readBody).
const bodyTimeout = 10 * time.Second

// contentSecurityPolicy lets the pages load only what this program serves,
// and nothing may frame them.
const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; " +
	"connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

// Options configure the server.
type Options struct {
	Registry *engine.Registry
	Auth     *standalone.Auth
	// Port is the port the program listens on. Only requests that name it
	// in their Host header are answered (see allowedHost).
	Port string
	// Hosts are the host names the Host header may name (see allowedHost):
	// the loopback addresses the program holds, written without brackets
	// ("127.0.0.1", "::1"), and "localhost" only when it holds both. The
	// first is the address a refusal tells the person to open. When empty,
	// the program is taken to hold both: 127.0.0.1, ::1 and localhost.
	Hosts []string
	// Log receives one line per request: method, path, status, duration.
	Log io.Writer
	// Now is the clock for idle limits; time.Now when nil.
	Now func() time.Time
	// Web holds the built screens; nil or without index.html, a plain page
	// says they are not part of this build.
	Web fs.FS
	// ConsoleIdle overrides work.ConsoleIdle (tests).
	ConsoleIdle time.Duration
	// BodyTimeout overrides bodyTimeout (tests).
	BodyTimeout time.Duration
}

// Server answers the API and serves the screens.
type Server struct {
	reg         *engine.Registry
	auth        *standalone.Auth
	port        string
	hosts       []string
	now         func() time.Time
	consoleIdle time.Duration
	bodyTimeout time.Duration
	// tokenKey signs confirmation tokens. It is made at start and lives
	// only in this process.
	tokenKey []byte
	mux      *http.ServeMux
	web      http.Handler
	// routeOf holds what ServeHTTP needs to know of each API route before
	// it reads the body, by the pattern it was registered with.
	routeOf map[string]route
	// attempts and anonymous hold one token for each request under way
	// that counts against maxAttempts and maxAnonymous.
	attempts  chan struct{}
	anonymous chan struct{}

	logMu sync.Mutex
	log   io.Writer
}

// New returns the server.
func New(o Options) *Server {
	s := &Server{
		reg:         o.Registry,
		auth:        o.Auth,
		port:        o.Port,
		hosts:       append([]string(nil), o.Hosts...),
		now:         o.Now,
		consoleIdle: o.ConsoleIdle,
		bodyTimeout: o.BodyTimeout,
		tokenKey:    work.NewTokenKey(),
		mux:         http.NewServeMux(),
		log:         o.Log,
		routeOf:     make(map[string]route),
		attempts:    make(chan struct{}, maxAttempts),
		anonymous:   make(chan struct{}, maxAnonymous),
	}
	if len(s.hosts) == 0 {
		s.hosts = []string{"127.0.0.1", "::1", "localhost"}
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.log == nil {
		s.log = io.Discard
	}
	if s.bodyTimeout == 0 {
		s.bodyTimeout = bodyTimeout
	}
	s.web = webHandler(o.Web)
	s.routes()
	return s
}

// PageKeyHeader is the request header that carries the second value of a
// sign-in (see standalone.Credentials). The answers to setup and sign-in carry
// it under the same name; the page keeps it in its own storage and sends it
// with every request.
const PageKeyHeader = "X-CDM-Key"

// access says who may call a route and whether the call keeps the sign-in
// alive.
//
// No request extends the sign-in by being made: the screens refresh lists and
// poll statuses by themselves, and an open window must not keep a sign-in
// alive (a sister project had exactly that defect). The one route that
// extends it is the presence report, which the page sends when the person
// moves the pointer, types or touches, at most once a minute. A forgotten
// report signs the person out early; it can never keep a window alive.
type access int

const (
	// public routes need no sign-in.
	public access = iota
	// signedIn routes need a sign-in and never extend it.
	signedIn
	// presence is the presence report: signed in, and it restarts the idle
	// limit.
	presence
)

// route is what ServeHTTP knows of an API route before it reads the body.
type route struct {
	access access
	// limit is the largest body the route reads.
	limit int64
	// attempt marks setup and sign-in, which count against maxAttempts.
	attempt bool
}

// call is one request to a route, with the sign-in it was made under.
type call struct {
	w    http.ResponseWriter
	r    *http.Request
	sess *standalone.Session
	ws   *work.Workspace
}

func (s *Server) handle(pattern string, a access, h func(*call)) {
	limit := int64(maxBody)
	if a == public {
		limit = smallBody
	}
	s.routeOf[pattern] = route{access: a, limit: limit}
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		c := &call{w: w, r: r}
		if a != public {
			var err error
			c.sess, c.ws, err = s.signedInCall(r)
			if err != nil {
				fail(w, err)
				return
			}
			if a == presence {
				s.auth.Touch(c.sess)
			}
		}
		h(c)
	})
}

// handleAttempt registers setup or sign-in: a public route that counts against
// maxAttempts.
func (s *Server) handleAttempt(pattern string, h func(*call)) {
	s.handle(pattern, public, h)
	rt := s.routeOf[pattern]
	rt.attempt = true
	s.routeOf[pattern] = rt
}

// signedInCall returns the sign-in a request is made under and its workspace,
// or why it has none.
func (s *Server) signedInCall(r *http.Request) (*standalone.Session, *work.Workspace, error) {
	if !s.auth.Store().IsSetUp() {
		return nil, nil, standalone.ErrNotSetUp
	}
	sess, err := s.session(r)
	if err != nil {
		return nil, nil, err
	}
	if sess == nil {
		return nil, nil, work.ErrEnded
	}
	ws, _ := sess.Attached().(*work.Workspace)
	if ws == nil {
		return nil, nil, work.ErrEnded
	}
	return sess, ws, nil
}

// maxSessionCookies is the most sign-in cookies a request may carry. A browser
// sends every cookie of the name that applies to the request: the program's
// own, and any that a page on another port of the same host name set (cookies
// do not keep ports apart, RFC 6265bis, section 8.5), with another path or
// before the program's own was set. One more than this is refused.
const maxSessionCookies = 8

// errTooManyCookies refuses a request that carries more than maxSessionCookies
// sign-in cookies.
var errTooManyCookies = errors.New("too many sign-in cookies")

// session returns the signed-in session the request's cookie and page key
// belong to, or nil. It does not count as activity.
//
// Every sign-in cookie the request carries is looked at, at most
// maxSessionCookies of them, never one chosen by its position: the request is
// signed in when one of them names the live sign-in and the page key header
// names the same sign-in (both compared in constant time, see
// standalone.Auth.Lookup). A cookie that names no sign-in is passed over, not
// refused, so that a cookie another program on the same host name set cannot
// keep the person out.
//
// What remains: a page on another port of the same host name can still
// overwrite the program's cookie itself (same name, path and host), which
// signs the person out and no more, and it receives the cookie's value, which
// is of no use without the page key, kept by the browser for this program's
// own origin only.
func (s *Server) session(r *http.Request) (*standalone.Session, error) {
	cookies := r.CookiesNamed(standalone.SessionCookie)
	if len(cookies) == 0 {
		return nil, nil
	}
	if len(cookies) > maxSessionCookies {
		return nil, errTooManyCookies
	}
	keys := r.Header.Values(PageKeyHeader)
	if len(keys) != 1 {
		return nil, nil
	}
	for _, c := range cookies {
		if sess := s.auth.Lookup(c.Value, keys[0]); sess != nil {
			return sess, nil
		}
	}
	return nil, nil
}

// Sweep ends a sign-in that has been idle past its limit and closes consoles
// idle past theirs. The program calls it now and then.
func (s *Server) Sweep() {
	s.auth.Sweep()
	if cur := s.auth.Current(); cur != nil {
		if ws, ok := cur.Attached().(*work.Workspace); ok {
			ws.Sweep()
		}
	}
}

// recorder notes the status written, for the log.
type recorder struct {
	http.ResponseWriter
	status int
}

func (rec *recorder) WriteHeader(status int) {
	if rec.status == 0 {
		rec.status = status
	}
	rec.ResponseWriter.WriteHeader(status)
}

func (rec *recorder) Write(b []byte) (int, error) {
	if rec.status == 0 {
		rec.status = http.StatusOK
	}
	return rec.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the connection.
func (rec *recorder) Unwrap() http.ResponseWriter { return rec.ResponseWriter }

// readBody reads a request's whole body, at most limit bytes, and puts it back
// as the request's body for the handler. ServeHTTP has set the time for
// reading it already (bounded reports whether the connection took the
// deadline).
//
// The deadline must bound the body only, never the handler's run: once the
// body is in, the server reads the connection to notice that the browser went
// away, and a deadline that passes during that read counts as the browser
// going away, which ends the request's context and so stops a console run that
// is still within its own limits. So the deadline is taken away as soon as the
// body is in. (Go's server, as of Go 1.27.1, also clears the deadline itself
// when it starts that read, in net/http's connReader.startBackgroundRead; this
// code does not rely on it.) A connection that does not support deadlines (a
// test's recorder) is read without one.
func readBody(w http.ResponseWriter, rc *http.ResponseController, r *http.Request, limit int64, bounded bool) error {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	switch {
	case bounded && err == nil:
		_ = rc.SetReadDeadline(time.Time{})
	case bounded:
		// The body was refused: the deadline stays passed, so that the
		// server does not wait for the rest of it before answering, and
		// gives the connection up after the answer.
		_ = rc.SetReadDeadline(time.Now())
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	return err
}

// dropBody makes the answer to a request leave its body unread, whatever of it
// is still to come. Go's server reads up to 256 KiB of an unread body before it
// answers, so that the connection can serve another request, and it does so
// without any deadline of its own: a body that never arrives would hold the
// answer back for as long as the sender likes. So the connection is closed
// after the answer ("Connection: close", which keeps the server from reading),
// and the read deadline is set to now, so that no read of it waits.
func dropBody(w http.ResponseWriter, rc *http.ResponseController, hasBody, bounded bool) {
	if !hasBody {
		return
	}
	w.Header().Set("Connection", "close")
	if bounded {
		_ = rc.SetReadDeadline(time.Now())
	}
}

// ServeHTTP applies the checks every request passes, then routes it.
//
// A request with a body gets the time for reading the body before anything
// else is done with it. Every answer given before the body is read (a wrong
// host, a request that may change something without the screens' marks, a
// route that needs a sign-in the request does not carry, a route that does not
// exist, the screens, which never read a body) leaves the body unread and does
// not wait for it (see dropBody). A request without a body gets no deadline:
// there is nothing to wait for, and the server is already reading its
// connection to notice the browser going away, a read that a deadline passing
// would turn into the request's end.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rec := &recorder{ResponseWriter: w}
	rc := http.NewResponseController(rec)
	// Go's server gives a request without a body http.NoBody; a length of
	// 0 says the same of a request made in a test.
	hasBody := r.Body != nil && r.Body != http.NoBody && r.ContentLength != 0
	bounded := hasBody && rc.SetReadDeadline(start.Add(s.bodyTimeout)) == nil
	defer func() {
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		// Method, path, status and duration only: never a query string,
		// a body, a header or a cookie. The path is logged escaped, so a
		// line cannot be broken or forged through it.
		s.logMu.Lock()
		fmt.Fprintf(s.log, "%s %s %s %d %dms\n", time.Now().UTC().Format(time.RFC3339),
			r.Method, r.URL.EscapedPath(), status, time.Since(start).Milliseconds())
		s.logMu.Unlock()
	}()

	h := rec.Header()
	h.Set("Content-Security-Policy", contentSecurityPolicy)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	api := strings.HasPrefix(r.URL.Path, "/api/")
	if api {
		h.Set("Cache-Control", "no-store")
	}
	refuse := func(err error) {
		dropBody(rec, rc, hasBody, bounded)
		fail(rec, err)
	}

	if !s.allowedHost(r) {
		refuse(s.wrongHost())
		return
	}
	if changes(r.Method) {
		if msg := s.checkChange(r); msg != "" {
			refuse(forbidden(msg))
			return
		}
	}
	if !api {
		dropBody(rec, rc, hasBody, bounded)
		s.mux.ServeHTTP(rec, r)
		return
	}
	_, pattern := s.mux.Handler(r)
	rt, known := s.routeOf[pattern]
	if !known {
		// No such route, or not with this method: the answer needs no
		// body.
		dropBody(rec, rc, hasBody, bounded)
		s.mux.ServeHTTP(rec, r)
		return
	}
	switch {
	case rt.access != public:
		if _, _, err := s.signedInCall(r); err != nil {
			refuse(err)
			return
		}
	case rt.attempt:
		select {
		case s.attempts <- struct{}{}:
			defer func() { <-s.attempts }()
		default:
			refuse(errAttemptsUnderWay)
			return
		}
	case hasBody:
		if sess, _ := s.session(r); sess == nil {
			select {
			case s.anonymous <- struct{}{}:
				defer func() { <-s.anonymous }()
			default:
				refuse(errTooManyRequests)
				return
			}
		}
	}
	if hasBody {
		if err := readBody(rec, rc, r, rt.limit, bounded); err != nil {
			var tooBig *http.MaxBytesError
			var netErr net.Error
			switch {
			case errors.As(err, &tooBig):
				fail(rec, err)
			case errors.As(err, &netErr) && netErr.Timeout():
				writeError(rec, http.StatusRequestTimeout, coreError(codeRequestTimeout,
					"the request body did not arrive in time"))
			default:
				writeError(rec, http.StatusBadRequest, coreError(codeInvalidRequest, "the request body could not be read"))
			}
			return
		}
	}
	s.mux.ServeHTTP(rec, r)
}

// changes reports whether a method may change something. Only GET and HEAD
// are taken to be safe.
func changes(method string) bool {
	return method != http.MethodGet && method != http.MethodHead
}

// allowedHost checks the Host header: the name must be one of the program's
// own (Options.Hosts) and the port the one this program listens on. A page on
// another site that makes its own name resolve to 127.0.0.1 (DNS rebinding)
// sends its own name here and is refused; the browser's same-origin rule alone
// would let it read the answers. "localhost" is accepted only when the program
// holds both loopback addresses: with one held, a browser sent to "localhost"
// may reach whoever listens on the other.
func (s *Server) allowedHost(r *http.Request) bool {
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil {
		// No port: the scheme's default port (RFC 9110, section 7.2).
		host, port = r.Host, "80"
		if r.TLS != nil {
			port = "443"
		}
		if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
			host = host[1 : len(host)-1]
		}
	}
	if port != s.port {
		return false
	}
	for _, h := range s.hosts {
		if h == "localhost" && strings.EqualFold(host, h) || host == h {
			return true
		}
	}
	return false
}

// wrongHost is the refusal of a request to another host name or port. It names
// the literal address to open.
func (s *Server) wrongHost() error {
	names := make([]string, len(s.hosts))
	for i, h := range s.hosts {
		names[i] = h
		if strings.Contains(h, ":") {
			names[i] = "[" + h + "]"
		}
	}
	var to string
	switch len(names) {
	case 1:
		to = names[0]
	case 2:
		to = names[0] + " or " + names[1]
	default:
		to = strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
	}
	return &hostError{"this program answers only to " + to + " on port " + s.port +
		"; open http://" + net.JoinHostPort(s.hosts[0], s.port) + "/"}
}

// checkChange applies the rules for a request that may change something, and
// returns why it is refused, or "".
//
//   - The body is JSON, said by Content-Type. A plain HTML form cannot send
//     that type, and a script on another site cannot send it, nor the header
//     below, without a CORS preflight, which this program never answers.
//   - The header X-CDM-Request: 1 is present, for the same reason.
//   - An Origin header, which browsers send with such requests (Fetch
//     standard, "origin" header), names this program's own scheme and host.
//   - A Sec-Fetch-Site header, where the browser sends one, says
//     same-origin.
func (s *Server) checkChange(r *http.Request) string {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return "a request that changes something must carry Content-Type: application/json"
	}
	if r.Header.Get("X-CDM-Request") != "1" {
		return "a request that changes something must carry the header X-CDM-Request: 1"
	}
	if origins, ok := r.Header["Origin"]; ok {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		if len(origins) != 1 || !strings.EqualFold(origins[0], scheme+"://"+r.Host) {
			return "the request comes from another site"
		}
	}
	if site := r.Header.Values("Sec-Fetch-Site"); len(site) > 0 && (len(site) != 1 || site[0] != "same-origin") {
		return "the request comes from another site"
	}
	return ""
}

// signedIn hands a new sign-in's two values to the browser.
func (s *Server) signedIn(c *call, creds standalone.Credentials) {
	c.w.Header().Set(PageKeyHeader, creds.PageKey)
	s.setCookie(c, creds.Cookie)
}

func (s *Server) setCookie(c *call, token string) {
	// RFC 6265bis: HttpOnly keeps the token from scripts, SameSite=Strict
	// keeps the browser from sending it with a request another site starts.
	// Secure is set when the request came over TLS; on a plain loopback
	// connection a Secure cookie would not be sent back at all.
	http.SetCookie(c.w, &http.Cookie{
		Name:     standalone.SessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   c.r.TLS != nil,
	})
}

func (s *Server) clearCookie(c *call) {
	http.SetCookie(c.w, &http.Cookie{
		Name:     standalone.SessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   c.r.TLS != nil,
	})
}

// newWorkspace gives a new sign-in its own workspace, which ends with it.
func (s *Server) newWorkspace(sess *standalone.Session) {
	source := func(id string) (engine.Target, engine.Secrets, error) {
		target, secrets, err := sess.Resolve(id)
		if errors.Is(err, standalone.ErrUnknown) {
			err = work.ErrUnknownConnection
		}
		return target, secrets, err
	}
	ws := work.New(work.Options{
		Registry:    s.reg,
		Source:      source,
		Now:         s.now,
		ConsoleIdle: s.consoleIdle,
		TokenKey:    s.tokenKey,
	})
	sess.Attach(ws)
}
