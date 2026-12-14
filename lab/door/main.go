// Command door is a stand-in for the hosting panel's door, for tests only, so
// that the browser tests of the panel way's screens can run against the real
// program. It is never part of the product's build or release: the release
// builds ./cmd/celikdbmanager alone, and nothing of the product imports it.
//
// It follows the panel's door as that door was built on 11 December 2026, in
// the simplest way that is still exact about what the screens see. Its words
// are its own; the screens show a door's sentence as given and keep no copy.
//
//   - The panel's page is a listener of its own (CDM_DOOR_PANEL): another
//     origin of the same site, as the panel's own port is. Its page posts a
//     form to POST /.celikpanel/enter (Sec-Fetch-Site same-site or absent, and
//     then a navigation of a document; Origin absent, "null" or the panel's
//     page). The door registers a sign-in over the program's control socket
//     for the connection given in its environment (never on its command line),
//     keeps the browser's set of windows under the cookie
//     __Host-celikpanel_dbm (Secure, HttpOnly, SameSite=Strict, Path=/, no
//     Domain, no Expires and no Max-Age; a cookie that names no set of this
//     door is replaced, and the windows of the set it named end) and answers
//     303 to "/#s=<start code>". A start code is random, lives 60 seconds and
//     is taken once; a code that was not taken in time ends its window.
//   - POST /.celikpanel/start, the code in X-CDM-Start, no body, with the set's
//     cookie: 200, the window's state object (below) and "window": the key.
//     A code that is unknown, spent or late: 410 (it names no live window, so
//     nothing ends). A code sent with another set's cookie or from another
//     address: 403, and the window it would have started ends. A started
//     window that no request carrying its key named within 60 seconds ends.
//   - POST /.celikpanel/end, the key in X-CDM-Window or, for a beacon, as the
//     form body k=<key> (application/x-www-form-urlencoded, at most 1 KiB):
//     204 always. It ends the window only when the request carries the cookie
//     of the window's own set.
//   - GET /.celikpanel/state (never use) and POST /.celikpanel/activity (use,
//     at most ten a minute for a window; above that 429): the window's state
//     object, {"idle_seconds_left", "idle_minutes", "life_seconds_left",
//     "panel_user"}. The window's idle limit is the registered one less 120
//     seconds. After an admitted activity the door calls POST /v1/touch
//     {"binding"} on the control socket; an answer {"touched": 0} ends the
//     window (401).
//   - A window past its idle limit or its life: the next request carrying
//     its key ends it and is answered 401, DBM_ENDED_IDLE or (the life)
//     DBM_ENDED_SIGNED_OUT, as the panel's door answers; no request runs the
//     sweep. The door's timer ends such windows every 30 seconds
//     (sweepEvery); a key of a window that has ended is answered 410.
//   - Requests under /api/v1/ (GET, POST, PUT and DELETE only) are passed to
//     the program's HTTP socket with a header built from an allowlist alone,
//     the window's binding added. At most eight of a window's requests are on
//     their way at once (the ninth: 429). A body over 1 MiB and 64 KiB, or of
//     unknown length, ends the window (413). /api/v1/presence is refused and
//     ends the window (404): the door owns the idle clock. The program's
//     answer passes only as JSON or as an empty 204, with a few of its
//     headers; its 401 sign_in_required ends the window (401).
//   - GET /.celikpanel/back: 303 to the panel's page of databases.
//     GET /.celikpanel/ended?c=<code>: the door's page for a window that is
//     over; the cause only to the screens' own navigation (Sec-Fetch-Site
//     same-origin, Sec-Fetch-Mode navigate) and only when the code is one of
//     the door's own table (table), the generic page otherwise. Any other
//     path under /.celikpanel/ (the door's page, HTML), any path under /api/
//     outside /api/v1/ (JSON), and such a path with an empty, "." or ".."
//     part or an encoded slash: 404, which ends the window a same-origin
//     request's key names. Any other path with such a part: the door's page,
//     404, and nothing ends. Every other GET is a screen file from a folder
//     (the build's output), the index for an unknown path.
//   - One rule for errors: an answer the door writes under /.celikpanel/ and
//     /api/v1/ carries X-CelikPanel-Door: 1, which the door takes off every
//     answer of the program. A marked 429, or 503 with Retry-After, is passing
//     and ends nothing; every other error status means the window is over,
//     and the door has ended the window the request named before it answers.
//     Its JSON error is {"error":{"code","message","message_tr","kind","who",
//     "next"}}. A passing answer (a hold) carries X-CelikPanel-Door-Sent
//     (sentHeader): 0 when the door did not write the request to the program
//     (every hold of its own: a hold of the hooks, too many requests, a
//     fault), 1 when it did or may have (DBM_NOT_ANSWERING after it got a
//     connection to the program, and DBM_BAD_ANSWER, an answer of the program
//     it refused). A hold is not "not passed on": only the 0 says that. No
//     other answer carries the header. A key whose window has ended: 410,
//     with the cause told only with the set's cookie from the window's
//     address. A request of another
//     site (Sec-Fetch-Site other than same-origin) is refused (403) before
//     its key is read and ends nothing; so does a service worker's request.
//     A host name that is not the door's: 421.
//
// What a loopback http listener cannot keep, and why: the origin is http on
// the listener's port, not https on the panel's; the cookie keeps its name and
// every attribute, and a browser keeps it because it treats the loopback
// address as a secure place; Strict-Transport-Security is sent and means
// nothing over http. Every request of the browser comes from the loopback
// address; the window's address check is held by a Go test that hands the
// door a request from another address (door_test.go).
//
// What this stand-in does not prove, because it does not do it as the
// panel's door does:
//
//   - plain HTTP/1.1 on loopback: a browser keeps at most six connections to
//     one host, so the page's requests never reach the door's eight in
//     flight here (the page keeps six at most itself, lib/api.ts);
//   - the start route's admission: the panel's sign-in, its licence, its
//     account and other checks, and their answers; the hook /hold answers in
//     their place, with any code of its table;
//   - the per-address limits (the enter, the anonymous one, a key that names
//     no window); only the activity limit of a window is kept;
//   - the reverse proxy's deadline (the panel's door: 345 seconds, then a
//     passing 503 DBM_NOT_ANSWERING); here a request waits for the program;
//   - the host check: only the listener's own address is the door's host
//     (421 for another); the panel's list of hosts is not here.
//
// Test hooks live on a listener of their own (CDM_DOOR_HOOKS), on the
// loopback address. Any page in the lab's browser could send a simple request
// to that port, whatever the screens' own policy says, so the hooks answer
// only a request that carries the header X-CDM-Door-Hook: 1 (hookHeader). A
// page of another origin can send that header only after a preflight, and the
// hooks refuse the preflight (403, and no CORS header in any answer):
// GET /windows (each window, how it ended and the program's answers to its
// touch and its end), GET /counts, POST /end?n=&code= (the door ends window
// n), POST /end-program?n= (the program ends window n's sign-in, the door does
// not), POST /hold?code=&status= (every window's request is answered with
// that code, as the door answers it; no code stops it),
// POST /hold-next?path=&method=&sent=1|0|none&code= (the next request of any
// window to path, with method when given, is answered with a hold of code,
// DBM_NOT_ANSWERING when none: sent=1 passes it on to the program first
// (plainly: the program's answer is read whole and dropped, never followed)
// and says 1; sent=none does the same, sends no sentHeader at all and says
// the usual sentence, as a door of an earlier build; sent=0 does not pass it
// on and says 0; words=en says the sentence in English only, so that a page
// in another language has none of its own. A part * of path
// stands for any one part. Several wait in the order given, each taken once;
// POST /hold-next without a path drops every one that waits),
// POST /prepare?database=&idle=&language=&connections= (for the next window),
// POST /port?open=0|1 (the door's own port closes, every connection to it with
// it, so that a browser's request is refused at the network level, as when
// the panel's door stops answering; open=1 listens on the same address again;
// the windows, their clocks and the program are left as they are).
//
// The environment:
//
//	CDM_DOOR_CONTROL   the program's control socket (required)
//	CDM_DOOR_HTTP      the program's HTTP socket (required)
//	CDM_DOOR_WEB       the folder of the screen files (required)
//	CDM_DOOR_DRIVER    the driver's identifier, e.g. postgresql (required)
//	CDM_DOOR_VALUES    the connection's values, a JSON object of strings (required)
//	CDM_DOOR_SECRET    the connection's password (required; read, then unset)
//	CDM_DOOR_SECRET_KEY  the secret's key in the driver's form (default password)
//	CDM_DOOR_DATABASES the databases the panel names for a window, comma-separated,
//	                   registered as given (default the one a window is opened for)
//	CDM_DOOR_DATABASE  the database a window is opened for (default the values'
//	                   "database", else the first of CDM_DOOR_DATABASES)
//	CDM_DOOR_CONNECTIONS how many connections a sign-in may hold (optional; the
//	                   program's default when not set)
//	CDM_DOOR_LISTEN, CDM_DOOR_HOOKS, CDM_DOOR_PANEL  loopback addresses (default 127.0.0.1:0)
//	CDM_DOOR_PANEL_USER the panel user's name the state object carries (default panel-user)
//	CDM_DOOR_NAME, CDM_DOOR_LANGUAGE (default en), CDM_DOOR_IDLE, CDM_DOOR_LIFE
//	(seconds; default 1800 and 43200), CDM_DOOR_RETURN_LINK (default https://panel.example/)
//
// It prints "DOOR READY <address> HOOKS <address> PANEL <address>" once all
// three listen, and "DOOR STOPPED" when it has ended every window; never a
// secret, a key, a start code, a cookie or a binding. Of a program's answer
// it logs only the error's code and field (brief), never the answer itself.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	bindingHeader = "X-CDM-Binding" // the program's (httpapi.BindingHeader)
	windowHeader  = "X-CDM-Window"
	startHeader   = "X-CDM-Start"
	markHeader    = "X-CelikPanel-Door"
	cookieName    = "__Host-celikpanel_dbm"
	policy        = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"
	// idleMargin is how much earlier than the program's the window's idle
	// limit ends.
	idleMargin = 120 * time.Second
	// startLife: a start code lives 60 seconds; unnamedLife: a started window
	// that no request carrying its key named within it ends.
	startLife   = 60 * time.Second
	unnamedLife = 60 * time.Second
	// inFlightMax: a window's requests on their way to the program at once.
	inFlightMax = 8
	// bodyMax: the program's 1 MiB with 64 KiB to spare.
	bodyMax = 1<<20 + 64<<10
	// formMax bounds the end route's form.
	formMax = 1024
	// activityMax: a window's activity reports a minute.
	activityMax = 10
	// signInAnswerMax bounds the program's 401 the door reads.
	signInAnswerMax = 16 << 10
	// sweepEvery: how often the door's own timer ends the windows whose idle
	// or life is past (the panel's door: every 30 seconds). Between two
	// sweeps, the window's next request finds it over and is answered 401.
	sweepEvery = 30 * time.Second
)

// The codes the door writes itself (the panel door's names).
const (
	codeOpenAgain     = "DBM_OPEN_AGAIN"
	codeStart         = "DBM_START"
	codeIdle          = "DBM_ENDED_IDLE"
	codeSignedOut     = "DBM_ENDED_SIGNED_OUT"
	codeOtherSignin   = "DBM_ENDED_OTHER_SIGNIN"
	codeAddress       = "DBM_ENDED_ADDRESS"
	codeReplaced      = "DBM_ENDED_REPLACED"
	codeTooLarge      = "DBM_ENDED_TOO_LARGE"
	codeNotFound      = "DBM_NOT_FOUND"
	codeMethod        = "DBM_METHOD"
	codeCrossSite     = "DBM_CROSS_SITE"
	codeServiceWorker = "DBM_SERVICE_WORKER"
	codeUpgrade       = "DBM_UPGRADE"
	codePresence      = "DBM_PRESENCE"
	codeEnterRefused  = "DBM_ENTER_REFUSED"
	codeTooMany       = "DBM_TOO_MANY"
	codeNotAnswering  = "DBM_NOT_ANSWERING"
	codeBadAnswer     = "DBM_BAD_ANSWER"
)

// passing are the passing codes and their one status each: the panel door's
// list. Every other code is an end.
var passing = map[string]int{
	"DBM_BUSY":              http.StatusServiceUnavailable,
	"DBM_BUSY_OTHERS":       http.StatusServiceUnavailable,
	"DBM_START_UNKNOWN":     http.StatusServiceUnavailable,
	codeTooMany:             http.StatusTooManyRequests,
	"DBM_CHECK_UNAVAILABLE": http.StatusServiceUnavailable,
	codeNotAnswering:        http.StatusServiceUnavailable,
	codeBadAnswer:           http.StatusServiceUnavailable,
	"DBM_NOT_AVAILABLE":     http.StatusServiceUnavailable,
	"DBM_DOOR_FAULT":        http.StatusServiceUnavailable,
}

// table is every code this door writes or a hook may give it: its own codes,
// the passing ones, and the ends the hooks stand in for. Its ended page tells
// only a code of this table; the hooks take no other.
var table = func() map[string]bool {
	t := map[string]bool{"DBM_ENDED_REFUSED": true, "DBM_DID_NOT_START": true, "DBM_ENDED_DELETED": true, "DBM_ENDED_STOPPED": true, "DBM_DOOR_FAULT": true}
	for _, c := range []string{codeOpenAgain, codeStart, codeIdle, codeSignedOut, codeOtherSignin, codeAddress, codeReplaced, codeTooLarge, codeNotFound,
		codeMethod, codeCrossSite, codeServiceWorker, codeUpgrade, codePresence, codeEnterRefused, codeTooMany, codeNotAnswering, codeBadAnswer} {
		t[c] = true
	}
	for c := range passing {
		t[c] = true
	}
	return t
}()

// sentHeader is on every hold (a passing code) the door writes: whether it
// wrote the request to the program (the panel's door, as agreed with it; the
// screens read it in web/src/lib/door.ts, DOOR_SENT). Its values: sentNo, the
// door did not write the request to the program; sentYes, it did or may have;
// sentNone, no header at all (the hook /hold-next only, for a door of an
// earlier build, which sends none and says its usual sentence).
const (
	sentHeader = "X-CelikPanel-Door-Sent"

	sentNo   = "0"
	sentYes  = "1"
	sentNone = ""
)

// shortRule: what the log may say of a code or a field the program answered.
var shortRule = regexp.MustCompile(`^[A-Za-z0-9_.]{1,64}$`)

// brief is what the log says of a program's answer: its error's code and
// field, and nothing else of it.
func brief(answer []byte) string {
	var a struct {
		Error struct {
			Code  string `json:"code"`
			Field string `json:"field"`
		} `json:"error"`
	}
	if json.Unmarshal(answer, &a) != nil || !shortRule.MatchString(a.Error.Code) {
		return "no error code"
	}
	if shortRule.MatchString(a.Error.Field) {
		return "code " + a.Error.Code + ", field " + a.Error.Field
	}
	return "code " + a.Error.Code
}

// words are the stand-in's own sentences for a code, English and Turkish;
// each names the code, so a test can tell the door's sentence on a page.
func words(code string) (en, tr string) {
	switch {
	case code == codeOpenAgain:
		return "The stand-in door holds no open window for this page. Open the database again from the panel.",
			"Deneme kapısının bu sayfa için açık bir penceresi yok. Veritabanını panelden yeniden açın."
	case code == codeStart:
		return "The stand-in door opens a database only from the stand-in panel.",
			"Deneme kapısı bir veritabanını yalnız deneme panelinden açar."
	case passing[code] != 0:
		return "The stand-in door holds this request for now (" + code + "). Nothing to do; wait a moment, then try again.",
			"Deneme kapısı bu isteği şimdilik bekletiyor (" + code + "). Bir şey yapmanız gerekmez; biraz bekleyin, sonra yeniden deneyin."
	}
	return "The stand-in door closed this window (" + code + "). Open the database again from the panel.",
		"Deneme kapısı bu pencereyi kapattı (" + code + "). Veritabanını panelden yeniden açın."
}

// passedWords are the stand-in's sentences for a hold of a request it wrote
// to the program, or may have (sentYes): no "try again", since the request may
// have been done. Each names the code, as words does. A hold without the
// header (sentNone) says words, as a door of an earlier build does.
func passedWords(code string) (en, tr string) {
	return "The stand-in door could not bring back the answer to this request (" + code + "). It may have been done.",
		"Deneme kapısı bu isteğin yanıtını geri getiremedi (" + code + "). İstek yerine getirilmiş olabilir."
}

// config is what the door is started with.
type config struct {
	control, http, web   string
	listen, hooks, panel string
	panelUser            string
	registration         map[string]any // without binding, origin and databases
	values               map[string]string
	database             string
	databases            []string // the databases the panel names; nil: the opened one alone
	connections          int      // 0: not sent
	idle, life           int
	secretKey            string
	secret               []byte
}

func configFromEnv(getenv func(string) string) (*config, error) {
	c := &config{
		control: getenv("CDM_DOOR_CONTROL"), http: getenv("CDM_DOOR_HTTP"), web: getenv("CDM_DOOR_WEB"),
		listen: getenv("CDM_DOOR_LISTEN"), hooks: getenv("CDM_DOOR_HOOKS"), panel: getenv("CDM_DOOR_PANEL"),
		panelUser: getenv("CDM_DOOR_PANEL_USER"), secretKey: getenv("CDM_DOOR_SECRET_KEY"),
		secret: []byte(getenv("CDM_DOOR_SECRET")),
	}
	for _, a := range []*string{&c.listen, &c.hooks, &c.panel} {
		if *a == "" {
			*a = "127.0.0.1:0"
		}
	}
	if c.panelUser == "" {
		c.panelUser = "panel-user"
	}
	if c.secretKey == "" {
		c.secretKey = "password"
	}
	driver := getenv("CDM_DOOR_DRIVER")
	for _, name := range []string{"CDM_DOOR_CONTROL", "CDM_DOOR_HTTP", "CDM_DOOR_WEB", "CDM_DOOR_DRIVER", "CDM_DOOR_VALUES", "CDM_DOOR_SECRET"} {
		if getenv(name) == "" {
			return nil, fmt.Errorf("%s is not set", name)
		}
	}
	if err := json.Unmarshal([]byte(getenv("CDM_DOOR_VALUES")), &c.values); err != nil {
		return nil, errors.New("CDM_DOOR_VALUES is not a JSON object of strings")
	}
	if dbs := getenv("CDM_DOOR_DATABASES"); dbs != "" {
		c.databases = strings.Split(dbs, ",")
	}
	c.database = getenv("CDM_DOOR_DATABASE")
	if c.database == "" {
		c.database = c.values["database"]
	}
	if c.database == "" && len(c.databases) > 0 {
		c.database = c.databases[0]
	}
	if c.database == "" {
		return nil, errors.New("neither CDM_DOOR_DATABASE nor CDM_DOOR_DATABASES is set, and the values name no database")
	}
	if v := getenv("CDM_DOOR_CONNECTIONS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return nil, errors.New("CDM_DOOR_CONNECTIONS is not a number of connections")
		}
		c.connections = n
	}
	seconds := func(name string, def int) (int, error) {
		v := getenv(name)
		if v == "" {
			return def, nil
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			return 0, fmt.Errorf("%s is not a number of seconds", name)
		}
		return n, nil
	}
	var err error
	if c.idle, err = seconds("CDM_DOOR_IDLE", 1800); err != nil {
		return nil, err
	}
	if c.life, err = seconds("CDM_DOOR_LIFE", 43200); err != nil {
		return nil, err
	}
	language := getenv("CDM_DOOR_LANGUAGE")
	if language == "" {
		language = "en"
	}
	returnLink := getenv("CDM_DOOR_RETURN_LINK")
	if returnLink == "" {
		returnLink = "https://panel.example/"
	}
	c.registration = map[string]any{
		"panel_session": "door-session", "account": "door-account", "return_link": returnLink,
		"language": language, "driver": driver,
	}
	if name := getenv("CDM_DOOR_NAME"); name != "" {
		c.registration["name"] = name
	}
	return c, nil
}

// loopbackListen listens on addr, which must be a loopback address with a
// port that is not 80 (a browser leaves the default port out of its Origin
// header, and the program takes no origin written with it), and returns the
// origin a browser writes for it.
func loopbackListen(addr string) (net.Listener, string, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, "", fmt.Errorf("listen address: %v", err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, "", fmt.Errorf("the door listens on a loopback address only, not %q", host)
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, "", err
	}
	a := l.Addr().(*net.TCPAddr)
	if a.Port == 80 {
		_ = l.Close()
		return nil, "", errors.New("the door may not use port 80")
	}
	return l, "http://" + net.JoinHostPort(a.IP.String(), strconv.Itoa(a.Port)), nil
}

// window is one window the door opened.
type window struct {
	n                 int
	set               string // the set's cookie value
	client            string // the address the window was entered from
	start             string // its start code until it is taken or late
	startUntil        time.Time
	key               string // "" until the start code is taken
	traded            time.Time
	named             bool
	binding, database string
	idle, life        time.Duration // the window's own: idle is the registered idle less idleMargin
	started, lastUse  time.Time
	ended             string // the door's code once the window is over
	by                string // what ended it: door, page, hook, start, unnamed, stop
	programEnd        int    // the program's answer to the window's end call: its "ended"; -1 before
	starts, state     int
	activity, api     int
	inFlight          int
	reports           []time.Time // the activity reports of the last minute
	// The program's last answer to a touch of this window: touched 1 when a
	// live sign-in held the binding, with the seconds left of its idle limit
	// (restarted) and of its life; -1 before the first touch.
	touched, touchIdle, touchLife int
	touches                       int // touches the program answered with 200
}

// prepared are the values a hook set for the next window.
type prepared struct {
	database, language string
	idle, connections  int
}

// counts is what GET /counts answers.
type counts struct {
	Start           int `json:"start"`
	StartRefused    int `json:"start_refused"`
	State           int `json:"state"`
	Activity        int `json:"activity"`
	ActivityLimited int `json:"activity_limited"`
	EndRoute        int `json:"end_route"`
	EndRouteEnded   int `json:"end_route_ended"`
	PresenceRefused int `json:"presence_refused"`
	API             int `json:"api"`
	InFlightLimited int `json:"in_flight_limited"`
	TooLarge        int `json:"too_large"`
	NotFound        int `json:"not_found"`
	Refused         int `json:"refused"`
	TouchFailed     int `json:"touch_failed"`
}

// door is the running door.
type door struct {
	port    *port // the door's own listener, which a hook closes and opens again
	cfg     *config
	origin  string // the door's own, as a browser writes it
	host    string // its host and port, as the Host header carries them
	panel   string // the panel page's origin
	control *http.Client
	proxy   *httputil.ReverseProxy
	log     io.Writer
	now     func() time.Time

	// direct passes on a request the hook /hold-next holds (passOn).
	direct *http.Client

	mu         sync.Mutex
	windows    []*window
	byKey      map[string]*window
	byStart    map[string]*window
	sets       map[string]bool
	next       *prepared
	hold       string // the code every window's request is answered with, "" when none
	holdStatus int
	holdNext   []*nextHold // the hook /hold-next's, in order
	count      counts
	swept      time.Time // when the timer last ended the windows past their idle or life
}

// nextHold is one hold the hook /hold-next asked for: the next request of any
// window whose method (any when "") and path (a part "*" stands for any one)
// match is answered with code, after it is passed on to the program (sent
// sentYes or sentNone) or without passing it on (sentNo).
type nextHold struct {
	method  string
	parts   []string
	code    string
	sent    string
	english bool // the sentence in English only (words=en)
}

func (h *nextHold) matches(method, p string) bool {
	if h.method != "" && h.method != method {
		return false
	}
	parts := strings.Split(p, "/")
	if len(parts) != len(h.parts) {
		return false
	}
	for i, part := range h.parts {
		if part != "*" && part != parts[i] {
			return false
		}
	}
	return true
}

// takeHold takes the first hold of the hook /hold-next a request matches; nil
// when none does.
func (d *door) takeHold(method, p string) *nextHold {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i, h := range d.holdNext {
		if h.matches(method, p) {
			d.holdNext = slices.Delete(d.holdNext, i, i+1)
			return h
		}
	}
	return nil
}

// passOn writes a request the hook /hold-next holds to the program, with the
// headers the door passes on (passedHeaders), reads the program's answer whole
// and drops it. Nothing of the answer is followed (a 401 of the program ends
// no window here) and nothing of it reaches the browser, which gets the hold.
func (d *door) passOn(r *http.Request, win *window) {
	out, err := http.NewRequestWithContext(r.Context(), r.Method, "http://door"+r.URL.RequestURI(), r.Body)
	if err != nil {
		return
	}
	out.Host = r.Host
	out.ContentLength = r.ContentLength
	out.Header = passedHeaders(r, win)
	resp, err := d.direct.Do(out)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
}

// passedHeaders are the headers the program gets with a request the door
// passes on: the browser's allowed ones, X-CDM-Request when it is exactly 1,
// the window's binding, and no compression.
func passedHeaders(in *http.Request, w *window) http.Header {
	out := http.Header{}
	for _, name := range forwarded {
		if v := in.Header.Values(name); len(v) > 0 {
			out[http.CanonicalHeaderKey(name)] = slices.Clone(v)
		}
	}
	if v := in.Header.Values("X-CDM-Request"); len(v) == 1 && v[0] == "1" {
		out.Set("X-CDM-Request", "1")
	}
	out.Set(bindingHeader, w.binding)
	out.Set("Accept-Encoding", "identity")
	return out
}

func unixTransport(sock string) *http.Transport {
	return &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}
}

func random(n int) (string, error) {
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	s := base64.RawURLEncoding.EncodeToString(raw)
	clear(raw)
	return s, nil
}

type ctxWindow struct{}

// ctxReached holds, for a request passed to the program, whether the door got
// a connection to the program's socket for it (from then on the request may
// have been written).
type ctxReached struct{}

var (
	// errRefusedAnswer is an answer of the program the door does not let back.
	errRefusedAnswer = errors.New("an answer that is not JSON or an empty 204")
	// errSignInGone: the program's 401 sign_in_required.
	errSignInGone = errors.New("the program holds no sign-in for the window")
)

// forwarded is the allowlist of the browser's headers the program gets;
// Host, Content-Length and X-CDM-Request are handled on their own.
var forwarded = []string{"Origin", "Content-Type", "Accept", "Accept-Language", "Sec-Fetch-Site", "Sec-Fetch-Mode", "Sec-Fetch-Dest"}

// kept are the program's answer headers that pass.
var kept = []string{"Content-Type", "Content-Length", "Vary", "Content-Language", "Retry-After", "Allow", "Date"}

func newDoor(cfg *config, origin, panel string, logw io.Writer) *door {
	d := &door{cfg: cfg, origin: origin, host: strings.TrimPrefix(origin, "http://"), panel: panel, log: logw, now: time.Now,
		byKey: map[string]*window{}, byStart: map[string]*window{}, sets: map[string]bool{},
		control: &http.Client{Timeout: time.Minute, Transport: unixTransport(cfg.control)}}
	program := unixTransport(cfg.http)
	d.direct = &http.Client{Transport: program, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	d.proxy = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			w := pr.In.Context().Value(ctxWindow{}).(*window)
			pr.SetURL(&url.URL{Scheme: "http", Host: "door"})
			pr.Out.Host = pr.In.Host
			pr.Out.Header = passedHeaders(pr.In, w)
		},
		Transport:     program,
		FlushInterval: -1,
		ErrorLog:      log.New(io.Discard, "", 0),
		ModifyResponse: func(r *http.Response) error {
			if r.StatusCode < 200 || (r.StatusCode >= 300 && r.StatusCode < 400) {
				return errRefusedAnswer
			}
			if r.StatusCode == http.StatusNoContent {
				// The client never reads a 204's body: one that says it has
				// one (a length, a transfer coding or a type) is refused.
				if cl := r.Header.Get("Content-Length"); (cl != "" && cl != "0") || r.ContentLength > 0 ||
					len(r.TransferEncoding) > 0 || r.Header.Get("Content-Type") != "" {
					return errRefusedAnswer
				}
			} else if mt, params, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" ||
				len(params) > 1 || (len(params) == 1 && !strings.EqualFold(params["charset"], "utf-8")) {
				return errRefusedAnswer
			}
			if r.StatusCode == http.StatusUnauthorized {
				body, err := io.ReadAll(io.LimitReader(r.Body, signInAnswerMax+1))
				_ = r.Body.Close()
				if err != nil || len(body) > signInAnswerMax {
					return errRefusedAnswer
				}
				var e struct {
					Error struct {
						Code string `json:"code"`
					} `json:"error"`
				}
				if json.Unmarshal(body, &e) == nil && e.Error.Code == "sign_in_required" {
					return errSignInGone
				}
				r.Body = io.NopCloser(bytes.NewReader(body))
				r.ContentLength = int64(len(body))
			}
			h := http.Header{}
			for _, name := range kept {
				if v := r.Header.Values(name); len(v) > 0 {
					h[http.CanonicalHeaderKey(name)] = slices.Clone(v)
				}
			}
			common(h)
			r.Header = h
			r.Trailer = nil
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			win := r.Context().Value(ctxWindow{}).(*window)
			for k := range w.Header() {
				w.Header().Del(k)
			}
			d.mu.Lock()
			d.count.Refused++
			d.mu.Unlock()
			switch {
			case errors.Is(err, errSignInGone):
				d.refuse(w, r, http.StatusUnauthorized, codeOpenAgain, win, true)
			case errors.Is(err, errRefusedAnswer):
				// The program answered: the request reached it.
				d.refuseSent(w, r, 0, codeBadAnswer, nil, true, sentYes)
			default:
				// Not answering: written, or perhaps, once a connection to the
				// program was got; not when none was.
				sent := sentYes
				if reached, ok := r.Context().Value(ctxReached{}).(*atomic.Bool); ok && !reached.Load() {
					sent = sentNo
				}
				d.refuseSent(w, r, 0, codeNotAnswering, nil, true, sent)
			}
		},
	}
	return d
}

// common sets the policy every answer carries.
func common(h http.Header) {
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", policy)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Strict-Transport-Security", "max-age=31536000")
}

// sameOrigin: Sec-Fetch-Site same-origin or absent (the screens' own requests).
func sameOrigin(r *http.Request) bool {
	v := r.Header.Values("Sec-Fetch-Site")
	return len(v) == 0 || (len(v) == 1 && strings.EqualFold(strings.TrimSpace(v[0]), "same-origin"))
}

// oneValue is the one value of a header, or "" when it is absent, repeated or
// longer than 128 bytes.
func oneValue(r *http.Request, name string) string {
	v := r.Header.Values(name)
	if len(v) != 1 || len(v[0]) > 128 {
		return ""
	}
	return strings.TrimSpace(v[0])
}

// cookieOf is the request's one door cookie, or "".
func cookieOf(r *http.Request) string {
	var found []string
	for _, c := range r.Cookies() {
		if c.Name == cookieName && c.Value != "" {
			found = append(found, c.Value)
		}
	}
	if len(found) != 1 || len(found[0]) > 128 {
		return ""
	}
	return found[0]
}

// clientOf is the address a request came from.
func clientOf(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// writeJSON writes one of the door's JSON answers, marked.
func writeJSON(w http.ResponseWriter, status int, v any) {
	common(w.Header())
	w.Header().Set(markHeader, "1")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// page writes one of the door's pages, marked: what happened, in English and
// Turkish, and the way back. Nothing of the address is written but a code.
func page(w http.ResponseWriter, status int, code string) {
	common(w.Header())
	w.Header().Set(markHeader, "1")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	en, tr := words(code)
	title := "The stand-in door"
	if code != codeStart {
		title = "This window is over"
	}
	_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><link rel=\"icon\" href=\"data:,\"><title>%s</title></head>"+
		"<body data-dbm-code=\"%s\"><h1>%s</h1><p>%s</p><p lang=\"tr\">%s</p><p><a href=\"/.celikpanel/back\">Back to the panel’s databases</a></p></body></html>\n",
		html.EscapeString(title), html.EscapeString(code), html.EscapeString(title), html.EscapeString(en), html.EscapeString(tr))
}

// refuse writes every refusal of the door and keeps the one rule: a passing
// code is sent with its one status (and Retry-After), and ends nothing; any
// other code is sent with status, never one the rule reads as passing, and
// the window it names (nil when none) is ended first. A passing code here is
// one the door answers without writing the request to the program (sentNo).
func (d *door) refuse(w http.ResponseWriter, r *http.Request, status int, code string, win *window, asJSON bool) {
	d.refuseSent(w, r, status, code, win, asJSON, sentNo)
}

// refuseSent is refuse, saying of a passing code whether the door wrote the
// request to the program (sentHeader: sentNo, sentYes, or sentNone for no
// header at all). No other answer carries the header.
func (d *door) refuseSent(w http.ResponseWriter, r *http.Request, status int, code string, win *window, asJSON bool, sent string) {
	d.refuseWords(w, r, status, code, win, asJSON, sent, false)
}

// refuseWords is refuseSent, with the sentence in English only when english
// is set (the hook /hold-next, words=en).
func (d *door) refuseWords(w http.ResponseWriter, r *http.Request, status int, code string, win *window, asJSON bool, sent string, english bool) {
	if s, ok := passing[code]; ok {
		if sent != sentNone {
			w.Header().Set(sentHeader, sent)
		}
		status = s
		if s == http.StatusServiceUnavailable {
			w.Header().Set("Retry-After", "5")
		} else if w.Header().Get("Retry-After") == "" {
			w.Header().Set("Retry-After", "60")
		}
	} else {
		if status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable || status < 400 {
			status = http.StatusForbidden
		}
		w.Header().Del("Retry-After")
		if win != nil {
			d.end(win, code, "door")
		}
	}
	d.mu.Lock()
	if status == http.StatusNotFound {
		d.count.NotFound++
	}
	d.mu.Unlock()
	if !asJSON {
		page(w, status, code)
		return
	}
	en, tr := words(code)
	kind, who, next := "verified", "person", "open_again"
	if _, ok := passing[code]; ok {
		kind, who, next = "unknown", "nobody", "wait"
		if sent == sentYes {
			en, tr = passedWords(code)
		}
	}
	e := map[string]string{"code": code, "message": en, "message_tr": tr, "kind": kind, "who": who, "next": next}
	if english {
		delete(e, "message_tr")
	}
	writeJSON(w, status, map[string]any{"error": e})
}

// post sends a control request and returns its status and answer.
func (d *door) post(p string, body []byte) (int, []byte, error) {
	resp, err := d.control.Post("http://control"+p, "application/json", bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, answer, nil
}

// register registers a sign-in for a new window of set, entered from client.
func (d *door) register(set, client string) (*window, error) {
	d.mu.Lock()
	p := d.next
	d.next = nil
	d.mu.Unlock()
	database, idle, connections := d.cfg.database, d.cfg.idle, d.cfg.connections
	reg := map[string]any{}
	for k, v := range d.cfg.registration {
		reg[k] = v
	}
	values := map[string]string{}
	for k, v := range d.cfg.values {
		values[k] = v
	}
	if p != nil {
		if p.database != "" {
			database = p.database
			if _, ok := values["database"]; ok {
				values["database"] = database
			}
		}
		if p.idle > 0 {
			idle = p.idle
		}
		if p.connections > 0 {
			connections = p.connections
		}
		if p.language != "" {
			reg["language"] = p.language
		}
	}
	binding, err := random(32)
	if err != nil {
		return nil, err
	}
	start, err := random(32)
	if err != nil {
		return nil, err
	}
	reg["binding"], reg["origin"], reg["values"] = binding, d.origin, values
	reg["idle"], reg["life"] = idle, d.cfg.life
	// The panel's list as it is given; a window prepared for a database the
	// list does not name has that database first.
	dbs := []string{database}
	if d.cfg.databases != nil {
		dbs = slices.Clone(d.cfg.databases)
		if !slices.Contains(dbs, database) {
			dbs = append([]string{database}, dbs...)
		}
	}
	reg["databases"] = dbs
	if connections > 0 {
		reg["connections"] = connections
	}
	reg["secrets"] = map[string]string{d.cfg.secretKey: string(d.cfg.secret)}
	body, err := json.Marshal(reg)
	if err != nil {
		return nil, err
	}
	status, answer, err := d.post("/v1/register", body)
	clear(body)
	if err != nil {
		return nil, fmt.Errorf("the control socket: %v", err)
	}
	if status != http.StatusCreated {
		// Only the error's code and field are said, never the answer itself.
		return nil, fmt.Errorf("the program refused the registration: %d, %s", status, brief(answer))
	}
	now := d.now()
	w := &window{set: set, client: client, start: start, startUntil: now.Add(startLife), binding: binding, database: database,
		idle: time.Duration(idle)*time.Second - idleMargin, life: time.Duration(d.cfg.life) * time.Second,
		started: now, lastUse: now, programEnd: -1, touched: -1, touchIdle: -1, touchLife: -1}
	var replaced []*window
	d.mu.Lock()
	// The same database again in the same set replaces that window.
	for _, o := range d.windows {
		if o.ended == "" && o.set == set && o.database == database {
			replaced = append(replaced, o)
		}
	}
	w.n = len(d.windows) + 1
	d.windows = append(d.windows, w)
	d.byStart[start] = w
	d.mu.Unlock()
	for _, o := range replaced {
		d.end(o, codeReplaced, "door")
	}
	return w, nil
}

// end ends a window with a code and what ended it, if it is open, and ends
// its sign-in at the program; the caller does not hold d.mu.
func (d *door) end(win *window, code, by string) {
	d.mu.Lock()
	binding := over(win, code, by)
	d.mu.Unlock()
	if binding != "" {
		d.endAt(win, binding)
	}
}

// over marks a window ended, if it is open; the caller holds d.mu. It returns
// the binding to end at the program, or "".
func over(w *window, code, by string) string {
	if w.ended != "" {
		return ""
	}
	w.ended, w.by = code, by
	return w.binding
}

// endAt ends the window's sign-in at the program and keeps its answer.
func (d *door) endAt(win *window, binding string) {
	body, _ := json.Marshal(map[string]string{"binding": binding})
	status, answer, err := d.post("/v1/end", body)
	var a struct {
		Ended *int `json:"ended"`
	}
	if err != nil || status != http.StatusOK || json.Unmarshal(answer, &a) != nil || a.Ended == nil {
		fmt.Fprintf(d.log, "door: the end of a sign-in: %d, %s, %v\n", status, brief(answer), err)
		return
	}
	d.mu.Lock()
	win.programEnd = *a.Ended
	d.mu.Unlock()
}

// sweep ends the windows whose start code was not taken in time, or that no
// request carrying their key named in time; and, when the door's timer is due
// (every sweepEvery), those whose idle or life is past. A request never ends
// a window by its idle or life here: it finds that itself (admit, 401).
func (d *door) sweep() {
	now := d.now()
	type ending struct {
		w       *window
		binding string
	}
	var ends []ending
	d.mu.Lock()
	timed := now.Sub(d.swept) >= sweepEvery
	if timed {
		d.swept = now
	}
	for _, w := range d.windows {
		if w.ended != "" {
			continue
		}
		b := ""
		switch {
		case w.key == "" && !now.Before(w.startUntil):
			b = over(w, codeOpenAgain, "start")
		case w.key != "" && !w.named && now.Sub(w.traded) >= unnamedLife:
			b = over(w, codeOpenAgain, "unnamed")
		case timed && now.Sub(w.started) >= w.life:
			b = over(w, codeSignedOut, "door")
		case timed && now.Sub(w.lastUse) >= w.idle:
			b = over(w, codeIdle, "door")
		}
		if b != "" {
			ends = append(ends, ending{w, b})
		}
	}
	for code, w := range d.byStart {
		if w.ended != "" || w.key != "" {
			delete(d.byStart, code)
		}
	}
	d.mu.Unlock()
	for _, e := range ends {
		d.endAt(e.w, e.binding)
	}
}

// named is the live window a same-origin request's key names, or nil.
func (d *door) named(r *http.Request) *window {
	key := oneValue(r, windowHeader)
	if key == "" || !sameOrigin(r) {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if w := d.byKey[key]; w != nil && w.ended == "" {
		return w
	}
	return nil
}

// admit finds the request's window by its key, its set's cookie and its
// address, and takes the request as use when use. It answers the door's
// error and returns nil when there is none, it is over, or it is held.
func (d *door) admit(w http.ResponseWriter, r *http.Request, use bool) *window {
	key := oneValue(r, windowHeader)
	if key == "" {
		d.refuse(w, r, http.StatusUnauthorized, codeOpenAgain, nil, true)
		return nil
	}
	// No request runs the sweep (the panel's door): a window past its idle or
	// life that the timer has not ended yet is found below, and answered 401.
	cookie, client, now := cookieOf(r), clientOf(r), d.now()
	d.mu.Lock()
	win := d.byKey[key]
	if win == nil || win.ended != "" {
		code := codeOpenAgain
		// Why it ended is told only to its set at its address.
		if win != nil && cookie != "" && same(cookie, win.set) && client == win.client {
			code = win.ended
		}
		d.count.Refused++
		d.mu.Unlock()
		d.refuse(w, r, http.StatusGone, code, nil, true)
		return nil
	}
	win.named = true
	hold, holdStatus := d.hold, d.holdStatus
	idleOver, lifeOver := now.Sub(win.lastUse) >= win.idle, now.Sub(win.started) >= win.life
	d.mu.Unlock()
	switch {
	case cookie == "":
		d.refuse(w, r, http.StatusUnauthorized, codeOpenAgain, win, true)
		return nil
	case !same(cookie, win.set):
		d.refuse(w, r, http.StatusForbidden, codeOtherSignin, win, true)
		return nil
	case client != win.client:
		d.refuse(w, r, http.StatusForbidden, codeAddress, win, true)
		return nil
	case idleOver:
		d.refuse(w, r, http.StatusUnauthorized, codeIdle, win, true)
		return nil
	case lifeOver:
		// The panel's door says a window's life end as a sign-out.
		d.refuse(w, r, http.StatusUnauthorized, codeSignedOut, win, true)
		return nil
	case hold != "":
		d.mu.Lock()
		d.count.Refused++
		d.mu.Unlock()
		d.refuse(w, r, holdStatus, hold, win, true)
		return nil
	}
	if use {
		d.mu.Lock()
		win.lastUse = d.now()
		d.mu.Unlock()
	}
	return win
}

// stateOf is a window's state object.
func (d *door) stateOf(win *window) map[string]any {
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	return map[string]any{
		"idle_seconds_left": max(0, int((win.idle-now.Sub(win.lastUse))/time.Second)),
		"idle_minutes":      int(win.idle / time.Minute),
		"life_seconds_left": max(0, int((win.life-now.Sub(win.started))/time.Second)),
		"panel_user":        d.cfg.panelUser,
	}
}

// touch tells the program of the window's use, and keeps its answer. It
// answers false when the program holds no sign-in for the window.
func (d *door) touch(win *window, binding string) bool {
	body, _ := json.Marshal(map[string]string{"binding": binding})
	status, answer, err := d.post("/v1/touch", body)
	var a struct {
		Touched *int `json:"touched"`
		Idle    *int `json:"idle"`
		Life    *int `json:"life"`
	}
	if err == nil && status == http.StatusOK && json.Unmarshal(answer, &a) == nil && a.Touched != nil {
		d.mu.Lock()
		win.touches++
		win.touched, win.touchIdle, win.touchLife = *a.Touched, -1, -1
		if a.Idle != nil && a.Life != nil {
			win.touchIdle, win.touchLife = *a.Idle, *a.Life
		}
		d.mu.Unlock()
		return *a.Touched != 0
	}
	d.mu.Lock()
	d.count.TouchFailed++
	d.mu.Unlock()
	fmt.Fprintf(d.log, "door: touch: %d, %s, %v\n", status, brief(answer), err)
	return true
}

// clean: a path with no empty, "." or ".." part and no encoded slash.
func clean(r *http.Request) bool {
	p := r.URL.Path
	if p == "" || p[0] != '/' || strings.Contains(strings.ToLower(r.URL.EscapedPath()), "%2f") {
		return false
	}
	parts := strings.Split(p[1:], "/")
	for i, part := range parts {
		if part == "." || part == ".." || (part == "" && i != len(parts)-1) {
			return false
		}
	}
	return true
}

func (d *door) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// No service worker on the door's origin: refused before anything else.
	if r.Header.Get("Service-Worker") != "" {
		page(w, http.StatusForbidden, codeServiceWorker)
		return
	}
	if r.Host != d.host {
		common(w.Header())
		w.Header().Set(markHeader, "1")
		http.Error(w, "Misdirected Request", http.StatusMisdirectedRequest)
		return
	}
	p := r.URL.Path
	api := p == "/api" || strings.HasPrefix(p, "/api/")
	own := p == "/.celikpanel" || strings.HasPrefix(p, "/.celikpanel/")
	// An address the door does not serve ends the window a request of its
	// own page names; another site's request ends nothing.
	notFound := func(asJSON bool) {
		if !sameOrigin(r) {
			d.refuse(w, r, http.StatusForbidden, codeCrossSite, nil, asJSON)
			return
		}
		d.refuse(w, r, http.StatusNotFound, codeNotFound, d.named(r), asJSON)
	}
	switch {
	case !clean(r) && (api || own):
		notFound(api)
	case !clean(r):
		// Not the door's or the program's: its page, and nothing ends.
		d.refuse(w, r, http.StatusNotFound, codeNotFound, nil, false)
	case strings.HasPrefix(p, "/api/v1/"):
		d.api(w, r)
	case api:
		notFound(true)
	case p == "/.celikpanel/enter":
		d.enter(w, r)
	case p == "/.celikpanel/start":
		d.startRoute(w, r)
	case p == "/.celikpanel/end":
		d.endRoute(w, r)
	case p == "/.celikpanel/state", p == "/.celikpanel/activity":
		d.clockRoute(w, r, p == "/.celikpanel/state")
	case p == "/.celikpanel/back":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			d.refuse(w, r, http.StatusMethodNotAllowed, codeMethod, nil, false)
			return
		}
		common(w.Header())
		w.Header().Set(markHeader, "1")
		w.Header().Set("Location", d.panel+"/databases")
		w.WriteHeader(http.StatusSeeOther)
	case p == "/.celikpanel/ended":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			d.refuse(w, r, http.StatusMethodNotAllowed, codeMethod, nil, false)
			return
		}
		code := codeOpenAgain
		if c := r.URL.Query().Get("c"); table[c] && strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "same-origin") &&
			strings.EqualFold(r.Header.Get("Sec-Fetch-Mode"), "navigate") {
			code = c
		}
		page(w, http.StatusOK, code)
	case own:
		// An unknown path of the door's own: its page (HTML), as the
		// panel's door answers it, so a page that follows it has no code.
		notFound(false)
	default:
		d.files(w, r)
	}
}

// fetchRoute applies the rules the door's fetch routes share: another site
// is refused before anything is read and ends nothing; a wrong method from
// the window's own page ends its window.
func (d *door) fetchRoute(w http.ResponseWriter, r *http.Request, method string) bool {
	if !sameOrigin(r) {
		d.refuse(w, r, http.StatusForbidden, codeCrossSite, nil, true)
		return false
	}
	if r.Method != method {
		w.Header().Set("Allow", method)
		d.refuse(w, r, http.StatusMethodNotAllowed, codeMethod, d.named(r), true)
		return false
	}
	return true
}

// enter opens a window from the panel's page.
func (d *door) enter(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		d.refuse(w, r, http.StatusMethodNotAllowed, codeMethod, nil, false)
		return
	}
	if v := r.Header.Values("Sec-Fetch-Site"); len(v) > 0 && (len(v) != 1 || !strings.EqualFold(v[0], "same-site") ||
		!strings.EqualFold(r.Header.Get("Sec-Fetch-Mode"), "navigate") || !strings.EqualFold(r.Header.Get("Sec-Fetch-Dest"), "document")) {
		d.refuse(w, r, http.StatusForbidden, codeCrossSite, nil, false)
		return
	}
	if o := r.Header.Values("Origin"); len(o) > 1 || (len(o) == 1 && o[0] != "null" && o[0] != d.panel) {
		d.refuse(w, r, http.StatusForbidden, codeCrossSite, nil, false)
		return
	}
	// A cookie that names no set of this door (another door's, or one the
	// door never gave) is replaced; it holds no window of this door.
	cookie := cookieOf(r)
	d.mu.Lock()
	keep := cookie != "" && d.sets[cookie]
	d.mu.Unlock()
	set := cookie
	if !keep {
		var err error
		if set, err = random(32); err != nil {
			d.refuse(w, r, 0, "DBM_DOOR_FAULT", nil, false)
			return
		}
	}
	win, err := d.register(set, clientOf(r))
	if err != nil {
		fmt.Fprintln(d.log, "door:", err)
		d.refuse(w, r, http.StatusConflict, codeEnterRefused, nil, false)
		return
	}
	d.mu.Lock()
	d.sets[set] = true
	start := win.start
	d.mu.Unlock()
	common(w.Header())
	w.Header().Set(markHeader, "1")
	if !keep {
		// A browser-session cookie: no Expires, no Max-Age.
		http.SetCookie(w, &http.Cookie{Name: cookieName, Value: set, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	}
	w.Header().Set("Location", "/#s="+start)
	w.WriteHeader(http.StatusSeeOther)
}

// startRoute trades a start code, once, for the window's key.
func (d *door) startRoute(w http.ResponseWriter, r *http.Request) {
	if !d.fetchRoute(w, r, http.MethodPost) {
		return
	}
	d.sweep()
	code := oneValue(r, startHeader)
	now := d.now()
	d.mu.Lock()
	d.count.Start++
	win := d.byStart[code]
	if code == "" || win == nil || win.ended != "" || win.key != "" || !now.Before(win.startUntil) {
		// Unknown, spent or late: it names no live window, so none ends.
		d.count.StartRefused++
		d.mu.Unlock()
		d.refuse(w, r, http.StatusGone, codeOpenAgain, nil, true)
		return
	}
	hold, holdStatus := d.hold, d.holdStatus
	d.mu.Unlock()
	if cookie := cookieOf(r); cookie == "" || !same(cookie, win.set) || clientOf(r) != win.client {
		// From another set or another address: the window it would have
		// started can never be reached; it ends.
		d.mu.Lock()
		delete(d.byStart, code)
		d.count.StartRefused++
		d.mu.Unlock()
		d.refuse(w, r, http.StatusForbidden, codeOpenAgain, win, true)
		return
	}
	if hold != "" {
		// A passing answer keeps the code for its 60 seconds.
		d.refuse(w, r, holdStatus, hold, win, true)
		return
	}
	key, err := random(32)
	if err != nil {
		d.refuse(w, r, 0, "DBM_DOOR_FAULT", nil, true)
		return
	}
	d.mu.Lock()
	if win.key != "" || win.ended != "" || d.byStart[code] != win {
		d.mu.Unlock()
		d.refuse(w, r, http.StatusGone, codeOpenAgain, nil, true)
		return
	}
	delete(d.byStart, code)
	win.start, win.key, win.traded, win.lastUse = "", key, now, now
	win.starts++
	d.byKey[key] = win
	d.mu.Unlock()
	state := d.stateOf(win)
	state["window"] = key
	writeJSON(w, http.StatusOK, state)
}

// endRoute ends the window a key names, when the request carries its set's
// cookie; 204 whatever it ended.
func (d *door) endRoute(w http.ResponseWriter, r *http.Request) {
	if !d.fetchRoute(w, r, http.MethodPost) {
		return
	}
	key := oneValue(r, windowHeader)
	if key == "" {
		if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err == nil && mt == "application/x-www-form-urlencoded" {
			if raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, formMax)); err == nil {
				if form, err := url.ParseQuery(string(raw)); err == nil && len(form["k"]) == 1 && len(form["k"][0]) <= 128 {
					key = form["k"][0]
				}
			}
		}
	}
	cookie := cookieOf(r)
	d.mu.Lock()
	d.count.EndRoute++
	win := d.byKey[key]
	ends := key != "" && win != nil && win.ended == "" && cookie != "" && same(cookie, win.set)
	if ends {
		d.count.EndRouteEnded++
	}
	d.mu.Unlock()
	if ends {
		d.end(win, codeOpenAgain, "page")
	}
	common(w.Header())
	w.Header().Set(markHeader, "1")
	w.WriteHeader(http.StatusNoContent)
}

// clockRoute answers GET /.celikpanel/state and POST /.celikpanel/activity.
func (d *door) clockRoute(w http.ResponseWriter, r *http.Request, state bool) {
	method := http.MethodPost
	if state {
		method = http.MethodGet
	}
	if !d.fetchRoute(w, r, method) {
		return
	}
	if !state {
		// The report's own rate, for a key that names a live window.
		if named := d.named(r); named != nil {
			now := d.now()
			d.mu.Lock()
			named.reports = slices.DeleteFunc(named.reports, func(t time.Time) bool { return now.Sub(t) >= time.Minute })
			limited := len(named.reports) >= activityMax
			if limited {
				d.count.ActivityLimited++
			} else {
				named.reports = append(named.reports, now)
			}
			d.mu.Unlock()
			if limited {
				d.refuse(w, r, 0, codeTooMany, nil, true)
				return
			}
		}
	}
	win := d.admit(w, r, !state)
	if win == nil {
		return
	}
	d.mu.Lock()
	if state {
		win.state++
		d.count.State++
	} else {
		win.activity++
		d.count.Activity++
	}
	binding := win.binding
	d.mu.Unlock()
	if !state && !d.touch(win, binding) {
		d.refuse(w, r, http.StatusUnauthorized, codeOpenAgain, win, true)
		return
	}
	writeJSON(w, http.StatusOK, d.stateOf(win))
}

// api passes a request of the screens to the program.
func (d *door) api(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		d.refuse(w, r, http.StatusForbidden, codeCrossSite, nil, true)
		return
	}
	named := d.named(r)
	if len(r.Header.Values("Upgrade")) > 0 || strings.Contains(strings.ToLower(strings.Join(r.Header.Values("Connection"), ",")), "upgrade") {
		d.refuse(w, r, http.StatusBadRequest, codeUpgrade, named, true)
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete:
	default:
		w.Header().Set("Allow", "GET, POST, PUT, DELETE")
		d.refuse(w, r, http.StatusMethodNotAllowed, codeMethod, named, true)
		return
	}
	if r.URL.Path == "/api/v1/presence" {
		d.mu.Lock()
		d.count.PresenceRefused++
		d.mu.Unlock()
		d.refuse(w, r, http.StatusNotFound, codePresence, named, true)
		return
	}
	win := d.admit(w, r, false)
	if win == nil {
		return
	}
	if r.ContentLength < 0 || r.ContentLength > bodyMax {
		d.mu.Lock()
		d.count.TooLarge++
		d.mu.Unlock()
		d.refuse(w, r, http.StatusRequestEntityTooLarge, codeTooLarge, win, true)
		return
	}
	d.mu.Lock()
	full := win.inFlight >= inFlightMax
	if full {
		d.count.InFlightLimited++
	} else {
		win.inFlight++
		d.count.API++
		win.api++
	}
	d.mu.Unlock()
	if full {
		w.Header().Set("Retry-After", "2")
		d.refuse(w, r, 0, codeTooMany, nil, true)
		return
	}
	defer func() {
		d.mu.Lock()
		win.inFlight--
		d.mu.Unlock()
	}()
	r.Body = http.MaxBytesReader(w, r.Body, bodyMax)
	reached := new(atomic.Bool)
	ctx := context.WithValue(context.WithValue(r.Context(), ctxWindow{}, win), ctxReached{}, reached)
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { reached.Store(true) }})
	if h := d.takeHold(r.Method, r.URL.Path); h != nil {
		if h.sent != sentNo {
			// Passed on: the program does what it is asked; its answer is read and dropped.
			d.passOn(r.WithContext(ctx), win)
		}
		d.mu.Lock()
		d.count.Refused++
		d.mu.Unlock()
		d.refuseWords(w, r, 0, h.code, nil, true, h.sent, h.english)
		return
	}
	d.proxy.ServeHTTP(w, r.WithContext(ctx))
}

// files answers a screen file, the index for an unknown path; another site
// gets the door's start page.
func (d *door) files(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		page(w, http.StatusMethodNotAllowed, codeMethod)
		return
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		page(w, http.StatusOK, codeStart)
		return
	}
	common(w.Header())
	name := path.Clean("/" + r.URL.Path)
	file := filepath.Join(d.cfg.web, filepath.FromSlash(name))
	if st, err := os.Stat(file); err != nil || st.IsDir() {
		file = filepath.Join(d.cfg.web, "index.html")
	}
	f, err := os.Open(file)
	if err != nil {
		http.Error(w, "no screens here", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		http.Error(w, "no screens here", http.StatusInternalServerError)
		return
	}
	http.ServeContent(w, r, filepath.Base(file), st.ModTime(), f)
}

// panelPage is the stand-in panel's page of databases, on an origin of its
// own: the page the door's way back leads to and the browser tests post the
// door's form from.
func panelPage() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && r.URL.Path != "/databases" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// The icon is named as data, so the browser asks this listener for no other.
		_, _ = io.WriteString(w, "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><link rel=\"icon\" href=\"data:,\"><title>The panel’s databases</title></head>"+
			"<body><h1>The panel’s databases</h1><p>The stand-in panel’s page of databases.</p></body></html>\n")
	})
}

// hookHeader is the header every request to the hooks carries. It is not one a
// page may send to another origin without a preflight.
const hookHeader = "X-CDM-Door-Hook"

// hooks is the tests' own listener: it answers only a request that carries
// hookHeader with the value 1; anything else, a preflight included, is 403.
func (d *door) hooks() http.Handler {
	m := d.hookRoutes()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if v := r.Header.Values(hookHeader); len(v) != 1 || v[0] != "1" || r.Method == http.MethodOptions {
			http.Error(w, "the tests' hooks", http.StatusForbidden)
			return
		}
		m.ServeHTTP(w, r)
	})
}

func (d *door) hookRoutes() *http.ServeMux {
	m := http.NewServeMux()
	m.HandleFunc("GET /windows", func(w http.ResponseWriter, _ *http.Request) {
		type item struct {
			N          int    `json:"n"`
			Database   string `json:"database"`
			Ended      string `json:"ended"`
			By         string `json:"by"`
			ProgramEnd int    `json:"program_end"`
			Started    bool   `json:"started"`
			State      int    `json:"state"`
			Activity   int    `json:"activity"`
			API        int    `json:"api"`
			Touches    int    `json:"touches"`
			Touched    int    `json:"touched"`
			Idle       int    `json:"touch_idle"`
			Life       int    `json:"touch_life"`
		}
		d.sweep()
		d.mu.Lock()
		list := []item{}
		for _, x := range d.windows {
			list = append(list, item{x.n, x.database, x.ended, x.by, x.programEnd, x.key != "", x.state, x.activity, x.api, x.touches, x.touched, x.touchIdle, x.touchLife})
		}
		d.mu.Unlock()
		_ = json.NewEncoder(w).Encode(list)
	})
	m.HandleFunc("GET /counts", func(w http.ResponseWriter, _ *http.Request) {
		d.mu.Lock()
		c := d.count
		d.mu.Unlock()
		_ = json.NewEncoder(w).Encode(c)
	})
	m.HandleFunc("POST /end", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		code := r.URL.Query().Get("code")
		if code == "" {
			code = codeOpenAgain
		}
		if !table[code] {
			http.Error(w, "a code of the door's table", http.StatusBadRequest)
			return
		}
		d.mu.Lock()
		var win *window
		binding := ""
		if n >= 1 && n <= len(d.windows) {
			win = d.windows[n-1]
			binding = over(win, code, "hook")
		}
		d.mu.Unlock()
		if binding == "" {
			http.Error(w, "no such open window", http.StatusNotFound)
			return
		}
		d.endAt(win, binding)
		w.WriteHeader(http.StatusNoContent)
	})
	// The program ends a window's sign-in on its own while the door keeps the
	// window open: the next request the door passes on meets the program's
	// 401 sign_in_required.
	m.HandleFunc("POST /end-program", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		d.mu.Lock()
		binding := ""
		if n >= 1 && n <= len(d.windows) && d.windows[n-1].ended == "" {
			binding = d.windows[n-1].binding
		}
		d.mu.Unlock()
		if binding == "" {
			http.Error(w, "no such open window", http.StatusNotFound)
			return
		}
		body, _ := json.Marshal(map[string]string{"binding": binding})
		if status, answer, err := d.post("/v1/end", body); err != nil || status != http.StatusOK {
			fmt.Fprintf(d.log, "door: the program's own end: %d, %s, %v\n", status, brief(answer), err)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	m.HandleFunc("POST /hold", func(w http.ResponseWriter, r *http.Request) {
		code := r.URL.Query().Get("code")
		status := http.StatusForbidden
		if v := r.URL.Query().Get("status"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 400 || n > 599 {
				http.Error(w, "status is an error status", http.StatusBadRequest)
				return
			}
			status = n
		}
		if code != "" && !table[code] {
			http.Error(w, "a code of the door's table", http.StatusBadRequest)
			return
		}
		d.mu.Lock()
		d.hold, d.holdStatus = code, status
		d.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	m.HandleFunc("POST /hold-next", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		p := q.Get("path")
		if p == "" {
			d.mu.Lock()
			d.holdNext = nil
			d.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if !strings.HasPrefix(p, "/api/v1/") {
			http.Error(w, "path is a path under /api/v1/", http.StatusBadRequest)
			return
		}
		h := &nextHold{method: q.Get("method"), parts: strings.Split(p, "/"), code: q.Get("code")}
		switch h.method {
		case "", http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete:
		default:
			http.Error(w, "method is GET, POST, PUT or DELETE", http.StatusBadRequest)
			return
		}
		switch q.Get("sent") {
		case "1":
			h.sent = sentYes
		case "0":
			h.sent = sentNo
		case "none":
			h.sent = sentNone
		default:
			http.Error(w, "sent is 1, 0 or none", http.StatusBadRequest)
			return
		}
		switch q.Get("words") {
		case "":
		case "en":
			h.english = true
		default:
			http.Error(w, "words is en, or not given", http.StatusBadRequest)
			return
		}
		if h.code == "" {
			h.code = codeNotAnswering
		}
		if passing[h.code] == 0 {
			http.Error(w, "a passing code of the door's table", http.StatusBadRequest)
			return
		}
		d.mu.Lock()
		d.holdNext = append(d.holdNext, h)
		d.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	m.HandleFunc("POST /prepare", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		p := &prepared{database: q.Get("database"), language: q.Get("language")}
		if v := q.Get("idle"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n <= 0 {
				http.Error(w, "idle is a number of seconds", http.StatusBadRequest)
				return
			}
			p.idle = n
		}
		if v := q.Get("connections"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n <= 0 {
				http.Error(w, "connections is a number of connections", http.StatusBadRequest)
				return
			}
			p.connections = n
		}
		d.mu.Lock()
		d.next = p
		d.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	m.HandleFunc("POST /port", func(w http.ResponseWriter, r *http.Request) {
		if d.port == nil {
			http.Error(w, "the door's port is not served", http.StatusConflict)
			return
		}
		switch r.URL.Query().Get("open") {
		case "0":
			d.port.close()
		case "1":
			if err := d.port.open(); err != nil {
				http.Error(w, "the door's port did not open again", http.StatusInternalServerError)
				return
			}
		default:
			http.Error(w, "open is 0 or 1", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return m
}

// port is the door's own listener and its server. A hook closes it (Close:
// the listener and every connection, idle or under way) and opens it again on
// the same address with a new server; the door's run ends only for an error
// of a server it did not close itself.
type port struct {
	mu      sync.Mutex
	addr    string
	handler http.Handler
	srv     *http.Server
	served  chan<- error
}

func newPort(addr string, handler http.Handler, served chan<- error) *port {
	return &port{addr: addr, handler: handler, served: served}
}

// serve starts a server on l. Its end is said to the run only when the hook
// did not close it.
func (p *port) serve(l net.Listener) {
	srv := &http.Server{Handler: p.handler, ReadHeaderTimeout: 30 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
	p.mu.Lock()
	p.srv = srv
	p.mu.Unlock()
	go func() {
		err := srv.Serve(l)
		p.mu.Lock()
		mine := p.srv == srv
		p.mu.Unlock()
		if mine {
			p.served <- err
		}
	}()
}

// close closes the listener and every connection to it; nothing answers on
// the address until open. Closing a closed port does nothing.
func (p *port) close() {
	p.mu.Lock()
	srv := p.srv
	p.srv = nil
	p.mu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
}

// open listens on the same address again; opening an open port does nothing.
func (p *port) open() error {
	p.mu.Lock()
	up := p.srv != nil
	p.mu.Unlock()
	if up {
		return nil
	}
	l, err := net.Listen("tcp", p.addr)
	if err != nil {
		return err
	}
	p.serve(l)
	return nil
}

// shutdown ends the server that serves, if one does.
func (p *port) shutdown(ctx context.Context) {
	p.mu.Lock()
	srv := p.srv
	p.srv = nil
	p.mu.Unlock()
	if srv != nil {
		_ = srv.Shutdown(ctx)
	}
}

func run(getenv func(string) string, stop <-chan os.Signal, out, logw io.Writer) error {
	cfg, err := configFromEnv(getenv)
	if err != nil {
		return err
	}
	var listeners []net.Listener
	closeAll := func() {
		for _, l := range listeners {
			_ = l.Close()
		}
	}
	var origins []string
	for _, addr := range []string{cfg.listen, cfg.hooks, cfg.panel} {
		l, origin, err := loopbackListen(addr)
		if err != nil {
			closeAll()
			return err
		}
		listeners = append(listeners, l)
		origins = append(origins, origin)
	}
	d := newDoor(cfg, origins[0], origins[2], logw)
	quiet := log.New(io.Discard, "", 0)
	servers := []*http.Server{
		{Handler: d.hooks(), ReadHeaderTimeout: 30 * time.Second, ErrorLog: quiet},
		{Handler: panelPage(), ReadHeaderTimeout: 30 * time.Second, ErrorLog: quiet},
	}
	served := make(chan error, len(servers)+1)
	d.port = newPort(listeners[0].Addr().String(), d, served)
	d.port.serve(listeners[0])
	for i, srv := range servers {
		go func() { served <- srv.Serve(listeners[i+1]) }()
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	fmt.Fprintf(out, "DOOR READY %s/ HOOKS %s/ PANEL %s/\n", origins[0], origins[1], origins[2])
loop:
	for {
		select {
		case <-stop:
			break loop
		case err = <-served:
			break loop
		case <-ticker.C:
			d.sweep()
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	d.port.shutdown(ctx)
	for _, srv := range servers {
		_ = srv.Shutdown(ctx)
	}
	d.mu.Lock()
	open := slices.Clone(d.windows)
	d.mu.Unlock()
	for _, w := range open {
		d.end(w, "DBM_ENDED_STOPPED", "stop")
	}
	clear(cfg.secret)
	fmt.Fprintln(out, "DOOR STOPPED")
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}

func main() {
	getenv := os.Getenv
	secret := os.Getenv("CDM_DOOR_SECRET")
	_ = os.Unsetenv("CDM_DOOR_SECRET")
	env := func(k string) string {
		if k == "CDM_DOOR_SECRET" {
			return secret
		}
		return getenv(k)
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	if err := run(env, stop, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "door:", err)
		os.Exit(1)
	}
}
