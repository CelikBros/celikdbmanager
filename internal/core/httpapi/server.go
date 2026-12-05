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
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strings"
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

// The requests without a sign-in that may be at work at once.
//
// A slot is taken once the request's body is in, and held while the handler
// runs, never while bytes are awaited from the client: a client that sends its
// headers and then a body slowly, or never, holds a connection and nothing
// else, so a few idle connections cannot keep a person from signing in (the
// fifth review's finding). What bounds such a client is the time for reading a
// body (bodyTimeout) and the program's bound on connections (app's
// MaxConnections, 128): at most 128 public bodies of at most smallBody, 512 KiB
// in all, are being read at once, whatever the gates below say.
const (
	// maxAttempts bounds the setup and sign-in requests at work, those
	// waiting for their turn at the attempt lock included; one more is
	// answered at once with too_many_attempts. What it still bounds: the
	// queue at the attempt lock, behind which only one key derivation (64
	// MiB) runs at a time. Without it, a person's sign-in would wait behind
	// every attempt queued before it, each a full derivation; with it, a
	// person waits behind at most three, or is told at once to try again in
	// a second. Holding a slot now takes sending a whole password to be
	// checked, which the attempt limit (standalone.Auth.SignIn) slows to one
	// every few seconds after a few wrong ones.
	// TestTheAttemptsGateAdmitsFourAndRefusesTheFifth pins the size.
	maxAttempts = 4
	// maxAnonymous bounds the other requests at work that carry a body and no
	// valid sign-in (the state and sign-out, which need none); one more is
	// answered at once with too_many_requests. What it still bounds: how
	// many of those cheap handlers run at once, a bound under the connection
	// bound that costs nothing; the bodies they read are bounded as said
	// above. A request to any other route without a sign-in is refused
	// before its body is read at all.
	maxAnonymous = 8
	// maxAnswers bounds the answers whose size the data decide (see
	// handleLarge) that are in the making or being written at once; one
	// more is answered at once with too_many_answers. What it bounds is
	// said below.
	maxAnswers = 8
)

// What the answers in the making or being written hold, at worst, and why.
//
// What is written: one answer whose size the data decide (a run, a read page,
// a listing, a description, the activity list, the saved connections) is
// bounded by its budget, 16 MiB as cost.go counts it (work.RunBudget,
// answerBudget, standalone.MaxStoreBytes), and the JSON written for it is at
// most that plus a fixed part of a few KiB.
//
// What is held while it is made: a run's and a page's rows are taken in one at
// a time against the budget, and the saved connections are bounded by the
// store (standalone's recordCost counts the memory of each connection and of a
// list's copy of it). A listing, a description and the activity list are
// handed over by the driver whole, and cut to the budget only then; since 5
// December 2026 the contract bounds them (engine.ListPage, ListComment,
// ColumnText, MaxChoices, MaxActivity, ActivityText; the driver applies the
// bounds on the server). They still count as large answers, and keep their
// budget, by this arithmetic (escaped, a byte of a text costs at most 6 bytes
// of JSON; cost.go):
//
//   - A listing: at most 5,000 objects, each with a comment of at most 256
//     bytes, at most 1,536 written, and a name the contract does not bound:
//     each engine bounds it (the first two drivers' engines at 63 bytes, and
//     at 64 characters, at most 192 bytes), at most 1,152 bytes written. With the overhead
//     and the kind, at most about 2.9 KB an object: 14.2 MB written, close
//     to the 16 MiB budget, and held while made a few MB. A driver whose
//     engine allows longer names could pass the budget, which stays as the
//     cut (more, and the next page after the last name shown).
//   - The activity list: at most 1,000 statements, each text at most 2 KiB,
//     at most 12 KiB written, and a user, a database and an ID, which the
//     engines bound (the first two drivers' engines at 63 bytes each, and at
//     128 and 64 characters) and the contract at 16 KiB with the mark: about 13 MB
//     written from names the engines allow, more than 16 MiB only from names
//     near the contract's bound, where the budget cuts. Held while made, at
//     most about 35 MB (1,000 × (2 KiB + 2 × 16 KiB)), a few MB from real
//     names.
//   - A description: as many columns as the engine allows (1,600 and 4,096 on
//     the first two drivers' engines), each with a type, a default, a comment
//     and a generation expression of at most 1 KiB each (engine.ColumnText),
//     a collation and a character set (names the engines bound at 63 bytes,
//     and at 64 and 32 characters), up to 1,000 choices (engine.MaxChoices)
//     and up to 8 keys (engine.MaxColumnKeys), each a constraint's name and a
//     table and a column it points at (about 250 bytes on the first engine,
//     at most 768 on the second). Since 5 December 2026 the first driver also
//     bounds the choices of one relation at 20,000 in all, so held while made
//     its worst is about 1,600 × (4 KiB + 2 KiB of keys and names) + 20,000
//     labels of 63 bytes: about 11 MB. On the second engine a table's
//     definition, its types, defaults, comments, expressions and labels
//     included, must fit the server's limit (about 64 KiB), and what is
//     outside it is the keys and the names: about 4,096 × (8 × 768 + 300)
//     bytes, about 26 MB at worst (no table of the default storage engine
//     passes 1,017 columns: about 7 MB). Written, a text costs up to six
//     times its bytes, so either can pass the budget (the first: 1,600 × 4
//     KiB × 6, about 39 MB): a description over 16 MiB is refused with
//     too_large, never cut. Each driver states its engine's limits where it
//     describes.
//   - A section page (Session.Section): at most engine.SectionPageRows rows
//     and engine.SectionPageBytes of texts held, each cell's text at most
//     engine.MaxCellText and its names engine.CellNamesBytes; cut to the
//     budget as it is written (work.SectionRowCost), with more.
//
// The kinds of a container (at most engine.MaxKinds), an outline (at most
// engine.MaxOutline parts) and an object's facts (at most engine.MaxFacts, and
// engine.FactsBytes of texts, at most about 100 KB written) are small answers
// and are not counted here.
//
// So a listing, the activity list and a section page are bounded in what is
// held, and a description by the contract's bounds and the engine's own
// limits, at worst about 26 MB held while it is made. The figures below are
// for runs, pages and the saved connections; for one of them:
//
//   - While it is written (the long part: a client that reads slowly), the
//     encoded answer, once: at most 16 MiB and the fixed part. The values it
//     was made from are no longer held by then (writeJSON keeps no reference
//     to them once encoded, and neither do the handlers;
//     TestAnAnswerBeingWrittenNoLongerHoldsItsValues measures it). It is
//     written within writeTotal (2 minutes) or its connection is cut.
//   - While it is made (a moment, the encoding of at most 16 MiB): the values
//     read, whose memory is at most their cost (a cell is 48 bytes and its
//     text, and counts 96 and its escaped text), so 16 MiB; their JSON form
//     (48 bytes a cell, texts shared), at most 8 MiB; encoding/json's buffer,
//     which grows by doubling to at most twice the answer, 32 MiB; and the
//     answer's own copy, 16 MiB: 72 MiB at the instant the encoding ends.
//
// So, by that arithmetic, eight answers hold at most 8 × 16 MiB = 128 MiB of
// live objects while they are written, and at most 8 × 72 MiB = 576 MiB at an
// instant at which all eight end their encoding together. (One sign-in is
// current at a time; the answers of a sign-in that ended still count until
// they are written, so the bound is the program's.)
//
// Measured, eight pages of about 16 MiB each made at once and then written to
// readers that stop reading (the stub's table "distinct", over the loopback
// address; Windows 11, Go 1.27.1; by the eighth review and again for this
// comment, 4 December 2026):
//
//   - While written: 127.5 to 127.6 MiB live after a collection, as the
//     arithmetic says. Without a forced collection the heap stood at 148 to
//     475 MiB (what the making left, not yet collected) and the runtime's
//     total at 265 to 724 MiB (memory taken while they were made, not yet
//     given back to the system).
//   - Made at once: 466 to 628 MiB of heap objects at the peak, past the
//     arithmetic's 576 by the garbage of the making that the collector had
//     not yet taken; 612 to 836 MiB in the runtime's total.
//   - Eight lists of the saved connections of the largest store that opens
//     (about 16 MB of answer each): 279 to 372 MiB of heap objects at the
//     peak, 380 to 452 MiB in the runtime's total, 122 MiB live while written.
//
// Go's collector lets the heap grow to about twice what is live before it
// collects (GOGC 100), which is why the figures without a collection pass the
// live ones. Every other answer is at most tens of KiB (see handleLarge), and
// their number is bounded by the program's connection bound (app's
// MaxConnections, 128): a few MiB.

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
	// RequestLog receives the request log: one line per request, with its
	// method, path, status and duration only, bounded in length and in
	// number (see requestLog). Nil turns the request log off, which is how
	// the program runs unless it is started to find a problem.
	RequestLog io.Writer
	// Now is the clock for idle limits; time.Now when nil.
	Now func() time.Time
	// Web holds the built screens; nil or without index.html, a plain page
	// says they are not part of this build.
	Web fs.FS
	// ConsoleIdle overrides work.ConsoleIdle (tests).
	ConsoleIdle time.Duration
	// BodyTimeout overrides bodyTimeout (tests).
	BodyTimeout time.Duration
	// WriteWait overrides writeWait (tests).
	WriteWait time.Duration
	// WriteTotal overrides writeTotal (tests).
	WriteTotal time.Duration
	// SameAccount, when set, says whether the connection from peer to local
	// was made by the program's own account on this computer. It is set only
	// when the program listens on loopback addresses only and the system can
	// tell; then a plainly local request may set up without the setup code
	// (see setupCodeNeeded). Nil, setup always needs the code.
	SameAccount func(peer, local netip.AddrPort) bool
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
	writeWait   time.Duration
	writeTotal  time.Duration
	// sameAccount is Options.SameAccount.
	sameAccount func(peer, local netip.AddrPort) bool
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
	// answers holds one token for each answer under way that counts
	// against maxAnswers.
	answers chan struct{}

	// log is the request log; nil when it is off.
	log *requestLog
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
		writeWait:   o.WriteWait,
		writeTotal:  o.WriteTotal,
		sameAccount: o.SameAccount,
		tokenKey:    work.NewTokenKey(),
		mux:         http.NewServeMux(),
		log:         newRequestLog(o.RequestLog, time.Now),
		routeOf:     make(map[string]route),
		attempts:    make(chan struct{}, maxAttempts),
		anonymous:   make(chan struct{}, maxAnonymous),
		answers:     make(chan struct{}, maxAnswers),
	}
	if len(s.hosts) == 0 {
		s.hosts = []string{"127.0.0.1", "::1", "localhost"}
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.bodyTimeout == 0 {
		s.bodyTimeout = bodyTimeout
	}
	if s.writeWait == 0 {
		s.writeWait = writeWait
	}
	if s.writeTotal == 0 {
		s.writeTotal = writeTotal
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
	// large marks a route whose answer's size the data decide, which counts
	// against maxAnswers (see handleLarge).
	large bool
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

// handleLarge registers a route that needs a sign-in and whose answer's size
// the data decide, up to a budget of 16 MiB: it counts against maxAnswers from
// the moment its body is in until its answer is written or its connection is
// cut. The routes that are not counted answer at most tens of KiB (the drivers'
// texts; the kinds, the outline and the facts of an object, at most about 100
// KB), or one saved connection (one connection, an open connection), which
// is at most about 64 KiB when it was saved within the store's bounds and
// otherwise counts against maxAnswers itself (see connectionPlace); among them
// are those a person needs when eight answers are under way: the presence
// report, a console's status, stopping a script or a statement, closing.
func (s *Server) handleLarge(pattern string, h func(*call)) {
	s.handle(pattern, signedIn, h)
	rt := s.routeOf[pattern]
	rt.large = true
	s.routeOf[pattern] = rt
}

// smallConnection is the most a saved connection may be, as connectionBound
// counts it, for an answer that holds it not to count against maxAnswers.
//
// A connection saved by this version is, as the API writes it, at most
// standalone.MaxRecordBytes (64 KiB) and 4 bytes (see standalone's
// recordCost), and connectionBound counts every byte of its texts as six (the
// most encoding/json makes of one) and 6 bytes for each of its at most 64
// values and secrets, so it counts such a connection at most 128 + 6 × 64 KiB
// + 64 × 6 = 393,728 bytes, under 512 KiB. Only a connection an older version
// stored past the bounds (which a store that opens may hold, up to its whole
// 16 MiB) counts more.
const smallConnection = 512 << 10

// connectionBound is the most the JSON of c can be as writeJSON writes it,
// counted without writing it: every byte of its texts as six (a control
// character, "<", ">", "&", U+2028 and an invalid byte are written as six
// bytes, every other byte as at most two), its quotes, colons and commas, and
// 128 bytes for its fixed part (the field names, the version, the brackets).
func connectionBound(c *connectionJSON) int {
	if c == nil {
		return len("null")
	}
	n := 128 + 6*(len(c.ID)+len(c.Name)+len(c.Driver))
	for k, v := range c.Values {
		n += 6*(len(k)+len(v)) + 6
	}
	for _, k := range c.SecretsSet {
		n += 6*len(k) + 3
	}
	return n
}

// connectionPlace takes a place among the answers under way (maxAnswers) for
// an answer that holds the saved connection c, when c is past smallConnection:
// a connection an older version stored past the bounds makes an answer whose
// size its data decide, as a list's does. It returns the function that gives
// the place back once the answer is written (a no-op when no place was
// needed), or false, having answered too_many_answers, when every place is
// taken.
func (s *Server) connectionPlace(w http.ResponseWriter, c *connectionJSON) (func(), bool) {
	if connectionBound(c) <= smallConnection {
		return func() {}, true
	}
	select {
	case s.answers <- struct{}{}:
		return func() { <-s.answers }, true
	default:
		fail(w, errTooManyAnswers)
		return nil, false
	}
}

// signedInCall returns the sign-in a request is made under and its workspace,
// or why it has none.
func (s *Server) signedInCall(r *http.Request) (*standalone.Session, *work.Workspace, error) {
	if !s.auth.Store().IsSetUp() {
		return nil, nil, standalone.ErrNotSetUp
	}
	sess := s.session(r)
	if sess == nil {
		return nil, nil, work.ErrEnded
	}
	ws, _ := sess.Attached().(*work.Workspace)
	if ws == nil {
		return nil, nil, work.ErrEnded
	}
	return sess, ws, nil
}

// session returns the signed-in session the request's cookie and page key
// belong to, or nil. It does not count as activity.
//
// A browser sends every cookie of the name that applies to the request: the
// program's own, and any that a page on another port of the same host name set
// (cookies do not keep ports apart, RFC 6265bis, section 8.5), with another
// path or before the program's own was set. Every one of them is looked at,
// never one chosen by its position, and the program sets no cap of its own on
// how many: a cap would let another port keep the person out by setting that
// many. The request is signed in when one of them names the live sign-in and
// the page key header names the same sign-in (both compared in constant time,
// see standalone.Auth.LookupAny). A cookie that names no sign-in is passed
// over, not refused.
//
// The bounds are the program's head limit (1 MiB, app's maxHeaderBytes, set
// above the most cookie bytes a browser sends to one host, so that foreign
// cookies cannot get every request refused with 431) and Go's own: Go's server
// parses at most 3,000 cookies of a request and gives none at all for a request
// with more (net/http, cookie.go, defaultCookieMaxNum, as of Go 1.27.1). A
// browser keeps at most 180 cookies for a host (180 more partitioned in
// Chromium), so no browser meets Go's bound. Each cookie looked at costs one
// base64 decoding and one SHA-256 of 32 bytes, with no key derivation and
// nothing allocated beyond Go's own cookie parsing, so 3,000 of them are cheap
// (TestAHeadFullOfForeignCookiesIsCheap measures it, well under a millisecond).
//
// What remains: a page on another port of the same host name, while it is
// open in the person's browser, can overwrite or delete the program's cookie
// (same name, path and host), or crowd it out of the browser's store (a
// browser that holds its most for the host drops cookies to make room, and
// Safari leaves cookies out of a Cookie header past a size of its own), and do
// it again each time the person signs in. That signs the person out, as often
// as the page likes, and lets nobody in. The page also receives the cookie's
// value, which is of no use without the page key, kept by the browser for this
// program's own origin only.
func (s *Server) session(r *http.Request) *standalone.Session {
	cookies := r.CookiesNamed(standalone.SessionCookie)
	if len(cookies) == 0 {
		return nil
	}
	keys := r.Header.Values(PageKeyHeader)
	if len(keys) != 1 {
		return nil
	}
	return s.auth.LookupAny(func(yield func(string) bool) {
		for _, c := range cookies {
			if !yield(c.Value) {
				return
			}
		}
	}, keys[0])
}

// Close stops what the server runs beside its requests: the request log's
// writer, after the lines still queued are written (see requestLog.close). The
// program calls it once the HTTP server has shut down; a request answered
// after it is not logged.
func (s *Server) Close() { s.log.close() }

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

// writeWait bounds each write of an answer: the time the client has to take
// what one write sends. A client that takes none of it in that time (one that
// sends requests and never reads the answers, so that the system's buffers
// fill) has its connection closed, and its place among the program's
// connections is free again.
//
// The value: each write passes on at most writePiece (64 KiB) of the answer,
// so the bound asks the client to take 64 KiB in ten seconds, 6.4 KiB a
// second, however long the whole answer. The program answers on the loopback
// addresses only, where a browser that reads takes 64 KiB in well under a
// millisecond, so a connection closed by the bound was not reading; and it is
// short against the connection bound's purpose: 128 such clients hold the
// program's connections for ten seconds after their last answer stopped
// moving, not for ever.
const writeWait = 10 * time.Second

// writeTotal bounds the whole time an answer may take to be written, from its
// status on, beside writeWait's bound on each piece: a client that takes one
// piece in each piece's time would otherwise keep an answer of 16 MiB, and the
// memory it holds, for about 42 minutes (256 pieces of 64 KiB, ten seconds
// each). Once it has passed, the next write fails and the connection is cut.
// The value: a browser on the loopback addresses takes 16 MiB in well under a
// second; two minutes asks 140 KiB a second for the largest answer.
const writeTotal = 2 * time.Minute

// recorder notes the status written, for the log, and gives every write of the
// answer its deadline (see writeWait). The deadline is set when the write is
// made, never for the whole request: a console run may take minutes before its
// answer is written, and a server-wide write timeout would cut it.
type recorder struct {
	http.ResponseWriter
	status int
	// rc reaches the connection; wait is writeWait and total writeTotal
	// (tests shorten them).
	rc    *http.ResponseController
	wait  time.Duration
	total time.Duration
	// started is when the answer began to be written: its status, or its
	// first bytes.
	started time.Time
}

// deadline gives the next write its time: writeWait from now, and never past
// writeTotal from when the answer began to be written. A connection that does
// not support deadlines (a test's recorder) is written without one.
func (rec *recorder) deadline() {
	if rec.rc == nil {
		return
	}
	d := time.Now().Add(rec.wait)
	if !rec.started.IsZero() {
		if end := rec.started.Add(rec.total); end.Before(d) {
			d = end
		}
	}
	_ = rec.rc.SetWriteDeadline(d)
}

// begin notes when the answer began to be written.
func (rec *recorder) begin() {
	if rec.started.IsZero() {
		rec.started = time.Now()
	}
}

func (rec *recorder) WriteHeader(status int) {
	if rec.status == 0 {
		rec.status = status
	}
	rec.begin()
	rec.deadline()
	rec.ResponseWriter.WriteHeader(status)
}

// writePiece is the most of an answer one write passes on: a long answer
// written at once (a console run's, in one piece of many megabytes) is passed
// on in pieces, each with its own deadline, so that the bound is on the
// client's progress, writePiece bytes in writeWait, never on how long the
// whole answer takes.
const writePiece = 64 << 10

func (rec *recorder) Write(b []byte) (int, error) {
	if rec.status == 0 {
		rec.status = http.StatusOK
	}
	rec.begin()
	var written int
	for {
		piece := b[:min(len(b), writePiece)]
		rec.deadline()
		n, err := rec.ResponseWriter.Write(piece)
		written += n
		b = b[n:]
		if err != nil || len(b) == 0 {
			return written, err
		}
	}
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
// code does not rely on it, and TestTheBodyDeadlineIsTakenAwayOnceTheBodyIsIn
// looks at the deadlines this code sets, not at what Go's server does.) A
// connection that does not support deadlines (a test's recorder) is read
// without one.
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
	rec := &recorder{ResponseWriter: w, wait: s.writeWait, total: s.writeTotal}
	rc := http.NewResponseController(rec)
	rec.rc = rc
	// The server's own write before the answer, the interim answer to
	// "Expect: 100-continue" made when the body is first read, gets its
	// time too. Go's server, as of Go 1.27.1, clears the write deadline
	// after each request (net/http, conn.serve), so without this that
	// write would have none, and a client that sends such requests and
	// never reads would hold the connection for ever
	// (TestClientsThatNeverReadDoNotHoldTheConnectionsForEver, its
	// interim-answer case).
	rec.deadline()
	// Go's server gives a request without a body http.NoBody; a length of
	// 0 says the same of a request made in a test.
	hasBody := r.Body != nil && r.Body != http.NoBody && r.ContentLength != 0
	bounded := hasBody && rc.SetReadDeadline(start.Add(s.bodyTimeout)) == nil
	defer func() {
		// The server writes what is left of the answer once this
		// returns: that last write gets its time too.
		rec.deadline()
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		// Method, path, status and duration only: never a query string,
		// a body, a header or a cookie (see requestLog).
		s.log.request(r.Method, r.URL.EscapedPath(), status, time.Since(start))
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
	if rt.access != public {
		// A route that needs a sign-in reads a body of up to maxBody: it is
		// refused before a byte of it is read when the request has none.
		if _, _, err := s.signedInCall(r); err != nil {
			refuse(err)
			return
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
	// The slots of the public routes are taken only now, with the body in:
	// a slot is held while the work it protects is done, never while bytes
	// are awaited from the client (see maxAttempts). The body is all read,
	// so a refusal here keeps the connection.
	switch {
	case rt.attempt:
		select {
		case s.attempts <- struct{}{}:
			defer func() { <-s.attempts }()
		default:
			fail(rec, errAttemptsUnderWay)
			return
		}
	case rt.large:
		// Given back when the handler returns: by then its answer is
		// written, but for what Go's server keeps in its own buffer (at
		// most a few KiB), or its writing failed, the connection being cut
		// or its time passed (see recorder). A request whose client goes
		// away while it is made ends with its context, and gives its place
		// back the same way.
		select {
		case s.answers <- struct{}{}:
			defer func() { <-s.answers }()
		default:
			fail(rec, errTooManyAnswers)
			return
		}
	case rt.access == public && hasBody:
		if sess := s.session(r); sess == nil {
			select {
			case s.anonymous <- struct{}{}:
				defer func() { <-s.anonymous }()
			default:
				fail(rec, errTooManyRequests)
				return
			}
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
//   - An Origin header is present, once, and names this program's own scheme
//     and host. A browser sends it with every request whose method is neither
//     GET nor HEAD that a page's script makes (fetch, in its default "cors"
//     mode), its own origin included (Fetch standard, "append a request
//     Origin header": the origin is replaced by "null" only for a request
//     whose mode is not "cors", such as a form's), and the program's
//     Referrer-Policy does not change that. Chromium 151 was seen to send it
//     with POST, PUT, PATCH and DELETE from the program's own page, with
//     keepalive and with sendBeacon. A request without one did not come
//     from the screens and is refused.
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
	origins, ok := r.Header["Origin"]
	if !ok {
		return "a request that changes something must carry the Origin header of this program's own page"
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if len(origins) != 1 || !strings.EqualFold(origins[0], scheme+"://"+r.Host) {
		return "the request comes from another site"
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
//
// What the workspace keeps with each open work, beside its session, is the
// saved connection as it was read for the sign-in (a connectionJSON: no
// secret, only which secrets are set), from the same reading of the store as
// the target. The open answer and every confirmation answer show that, not a
// new reading of the store: what they show is what the work was opened with.
// What binds a console to it: an edit of the connection closes the
// connection's open work and its consoles (see updateConnection), a console
// is reached only through its random identifier, never made again, and a
// confirmation token is signed for that console alone (see work.Console). So
// a console made before an edit can run nothing after it, and a confirmation
// given for it is worth nothing on a console made after.
func (s *Server) newWorkspace(sess *standalone.Session) {
	source := func(id string) (engine.Target, engine.Secrets, any, error) {
		conn, target, secrets, err := sess.ResolveConnection(id)
		if errors.Is(err, standalone.ErrUnknown) {
			err = work.ErrUnknownConnection
		}
		if err != nil {
			return engine.Target{}, nil, nil, err
		}
		return target, secrets, toConnectionJSON(conn), nil
	}
	ws := work.New(work.Options{
		Registry:    s.reg,
		Source:      source,
		Now:         s.now,
		ConsoleIdle: s.consoleIdle,
		TokenKey:    s.tokenKey,
		AboutCost:   aboutCost,
	})
	sess.Attach(ws)
}
