package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// These tests run the door against stand-ins for the program's two sockets:
// what it registers, ends and touches, and what it passes on. The door in
// front of the real program and the lab's engines is door_lab_linux_test.go.

type standIn struct {
	mu         sync.Mutex
	registered []map[string]any
	ended      []string
	touched    []string
	touchFail  bool // answer /v1/touch with 500
	touchOver  bool // answer /v1/touch with {"touched":0}
	refuseReg  bool // answer /v1/register with an error whose words carry the secret
	seen       []*http.Request
	gate       chan struct{} // /api/v1/slow waits for it
}

func serveUnix(t *testing.T, path string, h http.Handler) {
	t.Helper()
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Skipf("this system has no Unix sockets for the test: %v", err)
	}
	srv := &http.Server{Handler: h}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
}

// program answers the screens' requests by their path, as the test needs; a
// binding the program has ended gets its 401 sign_in_required, as the
// program answers it.
func (s *standIn) program(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	s.mu.Lock()
	s.seen = append(s.seen, r.Clone(r.Context()))
	gone := slices.Contains(s.ended, r.Header.Get(bindingHeader))
	gate := s.gate
	s.mu.Unlock()
	if gone {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"code":"sign_in_required"}}`)
		return
	}
	switch r.URL.Path {
	case "/api/v1/slow":
		<-gate
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"slow":true}`)
	case "/api/v1/text":
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "program")
	case "/api/v1/html":
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<p>program</p>")
	case "/api/v1/none":
		w.Header()["Content-Type"] = nil // no Content-Type at all, and none sniffed
		_, _ = w.Write([]byte(`{"a":1}`))
	case "/api/v1/jsonx":
		w.Header().Set("Content-Type", "application/jsonx")
		_, _ = io.WriteString(w, `{}`)
	case "/api/v1/redirect":
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	case "/api/v1/redirect-json":
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Location", "/elsewhere")
		w.WriteHeader(http.StatusFound)
		_, _ = io.WriteString(w, `{}`)
	case "/api/v1/empty":
		w.WriteHeader(http.StatusNoContent)
	case "/api/v1/empty-with-body":
		// A 204 that says it has a body: net/http never writes one, so the
		// answer is written by hand.
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		_, _ = buf.WriteString("HTTP/1.1 204 No Content\r\nContent-Type: application/json\r\nContent-Length: 7\r\nConnection: close\r\n\r\n{\"a\":1}")
		_ = buf.Flush()
		_ = conn.Close()
	case "/api/v1/marked":
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(markHeader, "1")
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"error":{"code":"DBM_ENDED_IDLE"}}`)
	case "/api/v1/wrong-password":
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"code":"password_wrong"}}`)
	case "/api/v1/hangup":
		// The program takes the request and closes the connection without an answer.
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	case "/api/v1/sign-in-gone":
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"code":"sign_in_required"}}`)
	default:
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = io.WriteString(w, `{"program":true}`)
	}
}

func startStandIns(t *testing.T) (*standIn, map[string]string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "door")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	web := filepath.Join(dir, "web")
	if err := os.MkdirAll(filepath.Join(web, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(web, "index.html"), []byte("<!doctype html><title>screens</title>"), 0o644)
	_ = os.WriteFile(filepath.Join(web, "assets", "app.js"), []byte("console.log(1)"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("outside"), 0o644)
	s := &standIn{gate: make(chan struct{})}
	serveUnix(t, filepath.Join(dir, "c.sock"), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		s.mu.Lock()
		defer s.mu.Unlock()
		switch r.URL.Path {
		case "/v1/register":
			if s.refuseReg {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"code":"invalid_request","field":"values.host","message":"not door-test-Pw-77 at secret.example"}}`)
				return
			}
			s.registered = append(s.registered, body)
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"connection":"c1","idle":1800,"life":43200}`)
		case "/v1/end":
			s.ended = append(s.ended, body["binding"].(string))
			_, _ = io.WriteString(w, `{"ended":1}`)
		case "/v1/touch":
			if s.touchFail {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			s.touched = append(s.touched, body["binding"].(string))
			if s.touchOver {
				_, _ = io.WriteString(w, `{"touched":0}`)
				return
			}
			_, _ = fmt.Fprintf(w, `{"touched":1,"idle":%d,"life":%d}`, 1800-len(s.touched), 43000-len(s.touched))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	serveUnix(t, filepath.Join(dir, "h.sock"), http.HandlerFunc(s.program))
	env := map[string]string{
		"CDM_DOOR_CONTROL": filepath.Join(dir, "c.sock"), "CDM_DOOR_HTTP": filepath.Join(dir, "h.sock"), "CDM_DOOR_WEB": web,
		"CDM_DOOR_DRIVER": "postgresql", "CDM_DOOR_VALUES": `{"via":"network","host":"127.0.0.1","port":"5432","user":"u","database":"shop"}`,
		"CDM_DOOR_SECRET": "door-test-Pw-77", "CDM_DOOR_DATABASES": "blog,shop",
	}
	return s, env
}

func (s *standIn) passed() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.seen)
}

func (s *standIn) last() *http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seen[len(s.seen)-1]
}

func (s *standIn) endedCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.ended)
}

// started is a door run by run(), as start.sh runs it.
type started struct {
	t                  *testing.T
	base, hooks, panel string // with the last slash
	out, log           *lockedWriter
	stop               chan os.Signal
	done               chan error
}

func startDoor(t *testing.T, env map[string]string) *started {
	t.Helper()
	d := &started{t: t, out: &lockedWriter{}, log: &lockedWriter{}, stop: make(chan os.Signal, 1), done: make(chan error, 1)}
	go func() { d.done <- run(func(k string) string { return env[k] }, d.stop, d.out, d.log) }()
	d.base, d.hooks, d.panel = waitReady(t, d.out)
	t.Cleanup(func() { d.halt() })
	return d
}

func (d *started) halt() error {
	select {
	case d.stop <- os.Interrupt:
	default:
	}
	select {
	case err, ok := <-d.done:
		if ok {
			close(d.done)
		}
		return err
	case <-time.After(20 * time.Second):
		d.t.Fatal("the door did not stop")
		return nil
	}
}

func (d *started) hook(method, path string) answer {
	d.t.Helper()
	return do(d.t, method, d.hooks+path, hookHeaders, nil)
}

// answer is what a request got.
type answer struct {
	status int
	header http.Header
	body   string
}

func (a answer) marked() bool { return a.header.Get(markHeader) == "1" }

func (a answer) error() map[string]string {
	var e struct{ Error map[string]string }
	_ = json.Unmarshal([]byte(a.body), &e)
	return e.Error
}

func (a answer) code() string { return a.error()["code"] }

// noRedirect is the client every request goes with: a redirect is an answer.
var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func do(t *testing.T, method, address string, header map[string]string, body []byte) answer {
	t.Helper()
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, _ := http.NewRequest(method, address, r)
	for k, v := range header {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	resp, err := noRedirect.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, address, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return answer{resp.StatusCode, resp.Header, string(b)}
}

// browser is a browser's set: its door cookie, sent by hand (a cookie jar
// does not send a Secure cookie over http; a browser does on a loopback
// address), and the window's key once its start code is taken.
type browser struct {
	t      *testing.T
	base   string
	cookie string
	start  string
	key    string
}

var startInLocation = regexp.MustCompile(`^/#s=([A-Za-z0-9_-]{43})$`)

// enter posts the panel's form, with the set's cookie when it has one.
func (b *browser) enter() answer {
	b.t.Helper()
	h := map[string]string{}
	if b.cookie != "" {
		h["Cookie"] = cookieName + "=" + b.cookie
	}
	a := do(b.t, http.MethodPost, b.base+".celikpanel/enter", h, nil)
	m := startInLocation.FindStringSubmatch(a.header.Get("Location"))
	if a.status != http.StatusSeeOther || m == nil || !a.marked() {
		b.t.Fatalf("enter: %d %q marked %v %q", a.status, a.header.Get("Location"), a.marked(), a.body)
	}
	b.start, b.key = m[1], ""
	if ck := a.header.Get("Set-Cookie"); ck != "" {
		c, err := http.ParseSetCookie(ck)
		if err != nil {
			b.t.Fatal(err)
		}
		b.cookie = c.Value
	}
	return a
}

// trade takes the start code for the window's key.
func (b *browser) trade() answer {
	b.t.Helper()
	a := b.do(http.MethodPost, ".celikpanel/start", map[string]string{startHeader: b.start})
	var m struct{ Window string }
	if a.status == http.StatusOK && json.Unmarshal([]byte(a.body), &m) == nil {
		b.key = m.Window
	}
	return a
}

// open is a browser with a window open: entered and started.
func open(t *testing.T, base string) *browser {
	t.Helper()
	b := &browser{t: t, base: base}
	b.enter()
	if a := b.trade(); a.status != http.StatusOK || b.key == "" {
		t.Fatalf("start: %d %q", a.status, a.body)
	}
	return b
}

// do sends a request of the screens: the set's cookie and the window's key.
func (b *browser) do(method, path string, header map[string]string) answer {
	b.t.Helper()
	return b.send(method, path, header, nil)
}

func (b *browser) send(method, path string, header map[string]string, body []byte) answer {
	b.t.Helper()
	h := map[string]string{}
	if b.cookie != "" {
		h["Cookie"] = cookieName + "=" + b.cookie
	}
	if b.key != "" {
		h[windowHeader] = b.key
	}
	for k, v := range header {
		h[k] = v
	}
	for k, v := range h {
		if v == "" {
			delete(h, k)
		}
	}
	return do(b.t, method, b.base+path, h, body)
}

func checkCommon(t *testing.T, what string, a answer) {
	t.Helper()
	if a.header.Get("Content-Security-Policy") != policy || a.header.Get("Cache-Control") != "no-store" ||
		a.header.Get("X-Frame-Options") != "DENY" || a.header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("%s: policy %q, cache %q", what, a.header.Get("Content-Security-Policy"), a.header.Get("Cache-Control"))
	}
}

// checkError holds the one rule for a marked error of the door: a passing
// one (429, or 503 with Retry-After) and every other one, with the whole body.
func checkError(t *testing.T, what string, a answer, status int, code string) {
	t.Helper()
	if a.status != status || !a.marked() || a.code() != code {
		t.Fatalf("%s: %d marked %v %q, want %d %s", what, a.status, a.marked(), a.body, status, code)
	}
	e := a.error()
	for _, k := range []string{"code", "message", "message_tr", "kind", "who", "next"} {
		if e[k] == "" {
			t.Fatalf("%s: the error has no %s: %q", what, k, a.body)
		}
	}
	if !strings.Contains(e["message"], code) && code != codeOpenAgain {
		t.Fatalf("%s: the sentence does not name its code: %q", what, e["message"])
	}
	passingAnswer := a.status == http.StatusTooManyRequests || (a.status == http.StatusServiceUnavailable && a.header.Get("Retry-After") != "")
	if _, ok := passing[code]; ok != passingAnswer {
		t.Fatalf("%s: code %s answered %d with Retry-After %q", what, code, a.status, a.header.Get("Retry-After"))
	}
	if a.status == http.StatusServiceUnavailable && a.header.Get("Retry-After") == "" {
		t.Fatalf("%s: a 503 without Retry-After", what)
	}
	// A hold says whether the door wrote the request to the program, 0 or 1;
	// no other answer carries the header.
	sent := a.header.Values(sentHeader)
	if passingAnswer && (len(sent) != 1 || (sent[0] != sentNo && sent[0] != sentYes)) {
		t.Fatalf("%s: a hold with %s %q", what, sentHeader, sent)
	}
	if !passingAnswer && len(sent) != 0 {
		t.Fatalf("%s: an end with %s %q", what, sentHeader, sent)
	}
	checkCommon(t, what, a)
}

// checkHold is checkError for a hold, with the value of sentHeader it says.
func checkHold(t *testing.T, what string, a answer, status int, code, sent string) {
	t.Helper()
	checkError(t, what, a, status, code)
	if got := a.header.Get(sentHeader); got != sent {
		t.Fatalf("%s: %s %q, want %q", what, sentHeader, got, sent)
	}
	// Only a hold of a request that was not passed on says "try again".
	tryAgain := strings.Contains(a.error()["message"], "try again")
	if tryAgain != (sent == sentNo) {
		t.Fatalf("%s: %s %s and the sentence %q", what, sentHeader, sent, a.error()["message"])
	}
}

// live says whether a browser's window is still open at the door.
func (b *browser) live() bool {
	b.t.Helper()
	return b.do(http.MethodGet, ".celikpanel/state", nil).status == http.StatusOK
}

func TestTheEnterGivesAStartCodeThatIsTradedOnceForTheKey(t *testing.T) {
	s, env := startStandIns(t)
	d := startDoor(t, env)
	origin := strings.TrimSuffix(d.base, "/")
	b := &browser{t: t, base: d.base}
	a := b.enter()
	checkCommon(t, "enter", a)

	// The cookie: its name and every attribute, a session cookie.
	ck, err := http.ParseSetCookie(a.header.Get("Set-Cookie"))
	if err != nil {
		t.Fatal(err)
	}
	if ck.Name != cookieName || !ck.Secure || !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode || ck.Path != "/" ||
		ck.Domain != "" || ck.MaxAge != 0 || !ck.Expires.IsZero() || len(ck.Value) != 43 {
		t.Fatalf("the set's cookie: %q", a.header.Get("Set-Cookie"))
	}

	s.mu.Lock()
	reg := s.registered[0]
	s.mu.Unlock()
	binding, _ := reg["binding"].(string)
	keys := make([]string, 0, len(reg))
	for k := range reg {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	want := []string{"account", "binding", "databases", "driver", "idle", "language", "life", "origin", "panel_session", "return_link", "secrets", "values"}
	if !slices.Equal(keys, want) {
		t.Fatalf("the registration's fields: %q", keys)
	}
	dbs, _ := reg["databases"].([]any)
	if len(binding) != 43 || reg["origin"] != origin || reg["driver"] != "postgresql" || reg["idle"] != float64(1800) ||
		len(dbs) != 2 || dbs[0] != "blog" || dbs[1] != "shop" || reg["secrets"].(map[string]any)["password"] != "door-test-Pw-77" {
		t.Fatalf("the registration: origin %v, databases %v, idle %v, binding of %d characters", reg["origin"], dbs, reg["idle"], len(binding))
	}
	if b.start == binding || b.start == b.cookie {
		t.Fatal("the start code is the binding or the cookie")
	}

	// A code that is unknown, absent or sent twice: 410, and nothing ends.
	code := b.start
	b.start = strings.Repeat("A", 43)
	checkError(t, "an unknown code", b.trade(), http.StatusGone, codeOpenAgain)
	b.start = ""
	checkError(t, "no code", b.trade(), http.StatusGone, codeOpenAgain)
	b.start = code
	// The start route is a fetch of the page: a GET is refused, and a
	// request of another site is refused before the code is read.
	if a := b.do(http.MethodGet, ".celikpanel/start", map[string]string{startHeader: code}); a.status != http.StatusMethodNotAllowed || !a.marked() {
		t.Fatalf("a GET of start: %d", a.status)
	}
	checkError(t, "another site's start", b.do(http.MethodPost, ".celikpanel/start", map[string]string{startHeader: code, "Sec-Fetch-Site": "same-site"}),
		http.StatusForbidden, codeCrossSite)

	st := b.trade()
	if st.status != http.StatusOK || !st.marked() || st.header.Get("Content-Type") != "application/json" {
		t.Fatalf("start: %d marked %v %q", st.status, st.marked(), st.body)
	}
	checkCommon(t, "start", st)
	var state map[string]any
	_ = json.Unmarshal([]byte(st.body), &state)
	fields := make([]string, 0, len(state))
	for k := range state {
		fields = append(fields, k)
	}
	slices.Sort(fields)
	if !slices.Equal(fields, []string{"idle_minutes", "idle_seconds_left", "life_seconds_left", "panel_user", "window"}) ||
		state["panel_user"] != "panel-user" || len(b.key) != 43 || b.key == binding || b.key == code || b.key == b.cookie {
		t.Fatalf("the start's answer: %q", fields)
	}
	checkError(t, "the code a second time", b.trade(), http.StatusGone, codeOpenAgain)
	if !b.live() || s.endedCount() != 0 {
		t.Fatal("a refused start ended a window")
	}

	// The code with another set's cookie: 403, and its window ends.
	b2 := &browser{t: t, base: d.base}
	b2.enter()
	thief := &browser{t: t, base: d.base, start: b2.start}
	thief.enter()
	thief.start = b2.start
	checkError(t, "a code of another set", thief.trade(), http.StatusForbidden, codeOpenAgain)
	checkError(t, "the code after another set tried it", b2.trade(), http.StatusGone, codeOpenAgain)
	if s.endedCount() != 1 {
		t.Fatalf("%d sign-ins ended", s.endedCount())
	}
	var c counts
	_ = json.Unmarshal([]byte(d.hook(http.MethodGet, "counts").body), &c)
	if c.Start != 6 || c.StartRefused != 5 {
		t.Fatalf("counts: %+v", c)
	}

	// Without the key, without the cookie, with another set's cookie: the
	// door's error, nothing passed on. No key names no window: nothing ends.
	checkError(t, "no key", b.do(http.MethodGet, "api/v1/state", map[string]string{windowHeader: ""}), http.StatusUnauthorized, codeOpenAgain)
	req, _ := http.NewRequest(http.MethodGet, d.base+"api/v1/state", nil)
	req.Header.Add(windowHeader, b.key)
	req.Header.Add(windowHeader, b.key)
	req.Header.Set("Cookie", cookieName+"="+b.cookie)
	resp, err := noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || s.passed() != 0 || !b.live() {
		t.Fatalf("two keys: %d; passed on: %d", resp.StatusCode, s.passed())
	}

	// With both: passed on with the door's binding alone, the browser's
	// Host, and neither the key nor the cookie.
	a = b.do(http.MethodGet, "api/v1/state", map[string]string{bindingHeader: strings.Repeat("A", 43), "X-CDM-Request": "1", "X-Other": "x"})
	if a.status != http.StatusOK || a.body != `{"program":true}` || a.marked() {
		t.Fatalf("passed on: %d marked %v %q", a.status, a.marked(), a.body)
	}
	checkCommon(t, "a program's answer", a)
	r := s.last()
	if got := r.Header.Values(bindingHeader); len(got) != 1 || got[0] != binding {
		t.Fatalf("the program saw the binding headers %q", got)
	}
	if r.Header.Get(windowHeader) != "" || r.Header.Get("Cookie") != "" || r.Header.Get("X-Other") != "" || r.Header.Get("X-CDM-Request") != "1" ||
		r.Host != strings.TrimPrefix(origin, "http://") {
		t.Fatalf("the program saw the key %q, the cookie %q, the host %q", r.Header.Get(windowHeader), r.Header.Get("Cookie"), r.Host)
	}

	// Without the cookie, or with another set's: the window ends.
	other := open(t, d.base)
	checkError(t, "another set's cookie", other.do(http.MethodGet, "api/v1/state", map[string]string{"Cookie": cookieName + "=" + b.cookie}),
		http.StatusForbidden, codeOtherSignin)
	checkError(t, "the window after another set used its key", other.do(http.MethodGet, "api/v1/state", nil), http.StatusGone, codeOtherSignin)
	checkError(t, "no cookie", b.do(http.MethodGet, "api/v1/state", map[string]string{"Cookie": ""}), http.StatusUnauthorized, codeOpenAgain)
	if b.live() {
		t.Fatal("a request without the cookie left its window open")
	}

	all := d.out.String() + d.log.String()
	for _, secret := range []string{"door-test-Pw-77", binding, b.key, code, b.cookie} {
		if strings.Contains(all, secret) {
			t.Fatal("the door printed a secret, a binding, a key, a code or a cookie")
		}
	}
}

func TestTheEnterKeepsItsSetAndReplacesTheSameDatabase(t *testing.T) {
	s, env := startStandIns(t)
	d := startDoor(t, env)
	b := open(t, d.base)
	first := *b
	// The same set opens the same database again: the old window ends.
	a := b.enter()
	if a.header.Get("Set-Cookie") != "" {
		t.Fatal("the enter replaced a cookie that names a set of the door")
	}
	b.trade()
	checkError(t, "the replaced window", first.do(http.MethodGet, "api/v1/state", nil), http.StatusGone, codeReplaced)
	// Another database in the same set: both stay.
	d.hook(http.MethodPost, "prepare?database=blog")
	third := *b
	b.enter()
	b.trade()
	if !b.live() || !third.live() || s.endedCount() != 1 {
		t.Fatal("a window of another database replaced one")
	}
	// A cookie that names no set of the door is replaced.
	stray := &browser{t: t, base: d.base, cookie: strings.Repeat("x", 43)}
	if a := stray.enter(); stray.cookie == strings.Repeat("x", 43) || a.header.Get("Set-Cookie") == "" {
		t.Fatal("a stray cookie was kept")
	}
	// The enter is a navigation of the panel's page: another origin than the
	// panel's, or a fetch, is refused.
	for name, h := range map[string]map[string]string{
		"another origin": {"Origin": "http://127.0.0.1:1"},
		"a fetch":        {"Sec-Fetch-Site": "same-site", "Sec-Fetch-Mode": "cors", "Sec-Fetch-Dest": "empty"},
		"another site":   {"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"},
	} {
		if a := do(t, http.MethodPost, d.base+".celikpanel/enter", h, nil); a.status != http.StatusForbidden || !a.marked() {
			t.Fatalf("%s: %d", name, a.status)
		}
	}
	h := map[string]string{"Origin": strings.TrimSuffix(d.panel, "/"), "Sec-Fetch-Site": "same-site", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"}
	if a := do(t, http.MethodPost, d.base+".celikpanel/enter", h, nil); a.status != http.StatusSeeOther {
		t.Fatalf("the panel's form: %d", a.status)
	}
	if a := do(t, http.MethodGet, d.base+".celikpanel/enter", nil, nil); a.status != http.StatusMethodNotAllowed {
		t.Fatalf("a GET of enter: %d", a.status)
	}
}

func TestTheEndRouteEndsOnlyWithTheSetsCookie(t *testing.T) {
	s, env := startStandIns(t)
	d := startDoor(t, env)
	form := map[string]string{"Content-Type": "application/x-www-form-urlencoded;charset=UTF-8", windowHeader: ""}

	// Without the cookie, with another set's, with an unknown key, with a
	// form over its bound: 204, and nothing ends.
	b := open(t, d.base)
	other := open(t, d.base)
	for name, a := range map[string]answer{
		"no cookie":           b.do(http.MethodPost, ".celikpanel/end", map[string]string{"Cookie": ""}),
		"another set":         b.do(http.MethodPost, ".celikpanel/end", map[string]string{"Cookie": cookieName + "=" + other.cookie}),
		"an unknown key":      b.do(http.MethodPost, ".celikpanel/end", map[string]string{windowHeader: strings.Repeat("B", 43)}),
		"no key":              b.do(http.MethodPost, ".celikpanel/end", map[string]string{windowHeader: ""}),
		"a form over 1 KiB":   b.send(http.MethodPost, ".celikpanel/end", form, []byte("k="+b.key+"&x="+strings.Repeat("y", 1100))),
		"a form of two keys":  b.send(http.MethodPost, ".celikpanel/end", form, []byte("k="+b.key+"&k="+b.key)),
		"a form of text type": b.send(http.MethodPost, ".celikpanel/end", map[string]string{"Content-Type": "text/plain", windowHeader: ""}, []byte("k="+b.key)),
	} {
		if a.status != http.StatusNoContent || !a.marked() {
			t.Fatalf("%s: %d marked %v", name, a.status, a.marked())
		}
		checkCommon(t, name, a)
	}
	if !b.live() || !other.live() || s.endedCount() != 0 {
		t.Fatal("an end without the set's cookie ended a window")
	}
	if a := b.do(http.MethodGet, ".celikpanel/end", map[string]string{windowHeader: ""}); a.status != http.StatusMethodNotAllowed {
		t.Fatalf("a GET of end: %d", a.status)
	}

	// The key in its header, with the cookie: the window ends at the door
	// and at the program.
	if a := b.do(http.MethodPost, ".celikpanel/end", nil); a.status != http.StatusNoContent {
		t.Fatalf("end: %d", a.status)
	}
	checkError(t, "after the end", b.do(http.MethodGet, "api/v1/state", nil), http.StatusGone, codeOpenAgain)
	// The beacon's form, with the cookie.
	if a := other.send(http.MethodPost, ".celikpanel/end", form, []byte(url.Values{"k": {other.key}}.Encode())); a.status != http.StatusNoContent {
		t.Fatalf("the beacon: %d", a.status)
	}
	if other.live() {
		t.Fatal("the beacon left its window open")
	}
	var list []struct {
		Ended, By  string
		ProgramEnd int `json:"program_end"`
	}
	_ = json.Unmarshal([]byte(d.hook(http.MethodGet, "windows").body), &list)
	if len(list) != 2 || list[0].By != "page" || list[1].By != "page" || list[0].ProgramEnd != 1 || list[0].Ended != codeOpenAgain || s.endedCount() != 2 {
		t.Fatalf("the windows: %+v, %d ended at the program", list, s.endedCount())
	}
	var c counts
	_ = json.Unmarshal([]byte(d.hook(http.MethodGet, "counts").body), &c)
	if c.EndRoute != 9 || c.EndRouteEnded != 2 {
		t.Fatalf("counts: %+v", c)
	}
}

func TestTheOneRuleOfTheDoorsErrors(t *testing.T) {
	s, env := startStandIns(t)
	d := startDoor(t, env)
	host := strings.TrimSuffix(strings.TrimPrefix(d.base, "http://"), "/")

	// Each refusal that ends: the window it names is over, the status is
	// not a passing one, and the body is whole.
	for _, c := range []struct {
		what, method, path string
		header             map[string]string
		body               []byte
		status             int
		code               string
	}{
		{"presence", http.MethodPost, "api/v1/presence", nil, nil, http.StatusNotFound, codePresence},
		{"another version", http.MethodGet, "api/v2/state", nil, nil, http.StatusNotFound, codeNotFound},
		{"the bare api", http.MethodGet, "api", nil, nil, http.StatusNotFound, codeNotFound},
		{"a dot segment", http.MethodGet, "api/v1/../v1/state", nil, nil, http.StatusNotFound, codeNotFound},
		{"an encoded slash", http.MethodGet, "api/v1/a%2Fb", nil, nil, http.StatusNotFound, codeNotFound},
		{"an empty segment", http.MethodGet, "api/v1//state", nil, nil, http.StatusNotFound, codeNotFound},
		{"PATCH", http.MethodPatch, "api/v1/connections", nil, nil, http.StatusMethodNotAllowed, codeMethod},
		{"HEAD", http.MethodHead, "api/v1/connections", nil, nil, http.StatusMethodNotAllowed, ""},
		{"an upgrade", http.MethodGet, "api/v1/state", map[string]string{"Upgrade": "websocket", "Connection": "Upgrade"}, nil, http.StatusBadRequest, codeUpgrade},
		{"a body over the bound", http.MethodPost, "api/v1/console", nil, make([]byte, bodyMax+1), http.StatusRequestEntityTooLarge, codeTooLarge},
		{"a POST of state", http.MethodPost, ".celikpanel/state", nil, nil, http.StatusMethodNotAllowed, codeMethod},
		{"the program's sign-in is gone", http.MethodGet, "api/v1/sign-in-gone", nil, nil, http.StatusUnauthorized, codeOpenAgain},
	} {
		b := open(t, d.base)
		a := b.send(c.method, c.path, c.header, c.body)
		if c.code == "" {
			if a.status != c.status || !a.marked() {
				t.Fatalf("%s: %d", c.what, a.status)
			}
		} else {
			checkError(t, c.what, a, c.status, c.code)
		}
		if b.live() {
			t.Fatalf("%s left its window open", c.what)
		}
	}
	// An unknown path of the door's own: its page (HTML, as the panel's door
	// answers it), and the window ends; a page that follows it has no code.
	for _, path := range []string{".celikpanel/other", ".celikpanel//other"} {
		u := open(t, d.base)
		a := u.do(http.MethodGet, path, nil)
		if a.status != http.StatusNotFound || !a.marked() || !strings.HasPrefix(a.header.Get("Content-Type"), "text/html") ||
			!strings.Contains(a.body, `data-dbm-code="DBM_NOT_FOUND"`) || a.code() != "" {
			t.Fatalf("%s: %d %q %q", path, a.status, a.header.Get("Content-Type"), a.body)
		}
		checkCommon(t, path, a)
		if u.live() {
			t.Fatalf("%s left its window open", path)
		}
	}
	// A path with an empty part outside the door's and the program's: the
	// door's page, and nothing ends.
	u := open(t, d.base)
	if a := u.do(http.MethodGet, "assets//app.js", nil); a.status != http.StatusNotFound || !a.marked() || !strings.HasPrefix(a.header.Get("Content-Type"), "text/html") {
		t.Fatalf("an unclean screen path: %d %q", a.status, a.header.Get("Content-Type"))
	}
	if !u.live() {
		t.Fatal("an unclean screen path ended the window")
	}

	// A body at the bound passes.
	b := open(t, d.base)
	if a := b.send(http.MethodPost, "api/v1/console", map[string]string{"Content-Type": "application/json"}, make([]byte, bodyMax)); a.status != http.StatusOK {
		t.Fatalf("a body at the bound: %d", a.status)
	}
	// A body of unknown length ends the window.
	pr, pw := io.Pipe()
	go func() { _, _ = pw.Write([]byte("{}")); _ = pw.Close() }()
	req, _ := http.NewRequest(http.MethodPost, d.base+"api/v1/console", pr)
	req.Header.Set(windowHeader, b.key)
	req.Header.Set("Cookie", cookieName+"="+b.cookie)
	resp, err := noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	checkError(t, "a body of unknown length", answer{resp.StatusCode, resp.Header, string(body)}, http.StatusRequestEntityTooLarge, codeTooLarge)
	if b.live() {
		t.Fatal("a body of unknown length left its window open")
	}

	// Refusals that end nothing: another site, a service worker, a source
	// map or an icon (screen files), a wrong host.
	b = open(t, d.base)
	checkError(t, "another site", b.do(http.MethodGet, "api/v1/state", map[string]string{"Sec-Fetch-Site": "cross-site"}), http.StatusForbidden, codeCrossSite)
	checkError(t, "another site's unknown path", b.do(http.MethodGet, "api/v2/state", map[string]string{"Sec-Fetch-Site": "same-site"}), http.StatusForbidden, codeCrossSite)
	if a := b.do(http.MethodGet, "assets/app.js", map[string]string{"Service-Worker": "script"}); a.status != http.StatusForbidden || !a.marked() {
		t.Fatalf("a service worker's script: %d", a.status)
	}
	for _, p := range []string{"assets/app.js.map", "favicon.ico"} {
		if a := b.do(http.MethodGet, p, nil); a.status != http.StatusOK || !strings.Contains(a.body, "<title>screens</title>") {
			t.Fatalf("%s: %d", p, a.status)
		}
	}
	misdirected := b.do(http.MethodGet, "api/v1/state", map[string]string{"Host": "localhost:" + strings.Split(host, ":")[1]})
	if misdirected.status != http.StatusMisdirectedRequest || !misdirected.marked() || !strings.HasPrefix(misdirected.header.Get("Content-Type"), "text/plain") {
		t.Fatalf("another host: %d %q", misdirected.status, misdirected.header.Get("Content-Type"))
	}
	if !b.live() {
		t.Fatal("a refusal that ends nothing ended the window")
	}

	// The holds: each passing code with its own status and Retry-After, and
	// the window lives; a code that is not passing ends it, even when the
	// hold asked for 503 or 429.
	n := s.passed()
	for code, status := range passing {
		d.hook(http.MethodPost, "hold?code="+code+"&status=403")
		for _, p := range []string{"api/v1/state", ".celikpanel/state"} {
			a := b.do(http.MethodGet, p, nil)
			checkHold(t, code+" "+p, a, status, code, sentNo)
			want := "5"
			if status == http.StatusTooManyRequests {
				want = "60"
			}
			if a.header.Get("Retry-After") != want {
				t.Fatalf("%s: Retry-After %q", code, a.header.Get("Retry-After"))
			}
		}
	}
	d.hook(http.MethodPost, "hold?code=")
	if !b.live() || s.passed() != n {
		t.Fatal("a passing hold ended the window or passed a request on")
	}
	for _, status := range []string{"503", "429"} {
		d.hook(http.MethodPost, "hold?code=DBM_ENDED_REFUSED&status="+status)
		checkError(t, "an end held as "+status, b.do(http.MethodGet, "api/v1/state", nil), http.StatusForbidden, "DBM_ENDED_REFUSED")
		d.hook(http.MethodPost, "hold?code=")
		checkError(t, "the window after an end", b.do(http.MethodGet, "api/v1/state", nil), http.StatusGone, "DBM_ENDED_REFUSED")
		b = open(t, d.base)
	}
	// A hold at the start keeps the code for its time when it is passing.
	d.hook(http.MethodPost, "hold?code=DBM_CHECK_UNAVAILABLE")
	held := &browser{t: t, base: d.base}
	held.enter()
	checkHold(t, "a held start", held.trade(), http.StatusServiceUnavailable, "DBM_CHECK_UNAVAILABLE", sentNo)
	d.hook(http.MethodPost, "hold?code=")
	if a := held.trade(); a.status != http.StatusOK {
		t.Fatalf("the start after its hold: %d", a.status)
	}

	// Every 404 is counted.
	var c counts
	_ = json.Unmarshal([]byte(d.hook(http.MethodGet, "counts").body), &c)
	if c.NotFound != 9 || c.TooLarge != 2 || c.PresenceRefused != 1 {
		t.Fatalf("counts: %+v", c)
	}
}

func TestTheDoorLetsBackOnlyJSONOrAnEmpty204AndNeverTheProgramsMark(t *testing.T) {
	_, env := startStandIns(t)
	d := startDoor(t, env)
	b := open(t, d.base)
	for _, p := range []string{"text", "html", "none", "jsonx", "redirect", "redirect-json", "empty-with-body"} {
		a := b.do(http.MethodGet, "api/v1/"+p, nil)
		// The program answered: the request reached it.
		checkHold(t, p, a, http.StatusServiceUnavailable, codeBadAnswer, sentYes)
		if strings.Contains(a.body, "program") {
			t.Fatalf("%s: %q", p, a.body)
		}
	}
	if a := b.do(http.MethodGet, "api/v1/empty", nil); a.status != http.StatusNoContent || a.marked() || a.body != "" {
		t.Fatalf("an empty 204: %d marked %v %q", a.status, a.marked(), a.body)
	}
	// An answer of the program that carries the door's mark loses it; the
	// program's other 401 passes as it is.
	if a := b.do(http.MethodGet, "api/v1/marked", nil); a.status != http.StatusConflict || a.marked() || a.code() != "DBM_ENDED_IDLE" {
		t.Fatalf("the program's marked answer: %d marked %v %q", a.status, a.marked(), a.body)
	}
	if a := b.do(http.MethodGet, "api/v1/wrong-password", nil); a.status != http.StatusUnauthorized || a.marked() || a.code() != "password_wrong" {
		t.Fatalf("the program's 401: %d marked %v %q", a.status, a.marked(), a.body)
	}
	if !b.live() {
		t.Fatal("a refused answer of the program ended the window")
	}
}

func TestAWindowHasAtMostEightRequestsOnTheirWay(t *testing.T) {
	s, env := startStandIns(t)
	d := startDoor(t, env)
	// The panel door's number, written out: not the constant under test.
	const eight = 8
	b := open(t, d.base)
	other := open(t, d.base)
	answers := make(chan answer, eight)
	for range eight {
		go func() { answers <- b.do(http.MethodGet, "api/v1/slow", nil) }()
	}
	deadline := time.Now().Add(10 * time.Second)
	for s.passed() < eight && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if s.passed() != eight {
		t.Fatalf("%d requests on their way", s.passed())
	}
	a := b.do(http.MethodGet, "api/v1/state", nil)
	checkHold(t, "the ninth", a, http.StatusTooManyRequests, codeTooMany, sentNo)
	if a.header.Get("Retry-After") != "2" {
		t.Fatalf("the ninth's Retry-After: %q", a.header.Get("Retry-After"))
	}
	// Another window's requests are its own.
	if a := other.do(http.MethodGet, "api/v1/state", nil); a.status != http.StatusOK {
		t.Fatalf("another window: %d", a.status)
	}
	close(s.gate)
	for range eight {
		if a := <-answers; a.status != http.StatusOK {
			t.Fatalf("a slow request: %d", a.status)
		}
	}
	if a := b.do(http.MethodGet, "api/v1/state", nil); a.status != http.StatusOK {
		t.Fatalf("after the eight: %d", a.status)
	}
	var c counts
	_ = json.Unmarshal([]byte(d.hook(http.MethodGet, "counts").body), &c)
	if c.InFlightLimited != 1 {
		t.Fatalf("counts: %+v", c)
	}
}

func TestTheDoorsOwnPagesAndTheScreenFiles(t *testing.T) {
	_, env := startStandIns(t)
	d := startDoor(t, env)
	for path, want := range map[string]string{
		"":               "<title>screens</title>",
		"assets/app.js":  "console.log(1)",
		"no/such/screen": "<title>screens</title>",
		"index.html":     "<title>screens</title>",
	} {
		a := do(t, http.MethodGet, d.base+path, nil, nil)
		if a.status != http.StatusOK || !strings.Contains(a.body, want) || a.marked() {
			t.Fatalf("/%s: %d marked %v %q", path, a.status, a.marked(), a.body)
		}
		checkCommon(t, "/"+path, a)
	}
	if a := do(t, http.MethodGet, d.base+"assets/../../secret.txt", nil, nil); strings.Contains(a.body, "outside") || a.status != http.StatusNotFound {
		t.Fatalf("a path out of the folder: %d %q", a.status, a.body)
	}
	if a := do(t, http.MethodPost, d.base+"assets/app.js", nil, nil); a.status != http.StatusMethodNotAllowed {
		t.Fatalf("a POST for a file: %d", a.status)
	}
	if a := do(t, http.MethodGet, d.base, map[string]string{"Sec-Fetch-Site": "cross-site"}, nil); strings.Contains(a.body, "screens") || !a.marked() {
		t.Fatalf("another site's navigation: %q", a.body)
	}
	back := do(t, http.MethodGet, d.base+".celikpanel/back", nil, nil)
	if back.status != http.StatusSeeOther || back.header.Get("Location") != d.panel+"databases" || !back.marked() {
		t.Fatalf("back: %d %q", back.status, back.header.Get("Location"))
	}
	if a := do(t, http.MethodGet, back.header.Get("Location"), nil, nil); a.status != http.StatusOK || !strings.Contains(a.body, "databases") {
		t.Fatalf("the panel's page: %d", a.status)
	}
	nav := map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Mode": "navigate"}
	for name, c := range map[string]struct {
		query  string
		header map[string]string
		shows  string
	}{
		"the screens' navigation": {"c=DBM_ENDED_IDLE", nav, `data-dbm-code="DBM_ENDED_IDLE"`},
		"another navigation":      {"c=DBM_ENDED_IDLE", map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "navigate"}, `data-dbm-code="DBM_OPEN_AGAIN"`},
		"a fetch":                 {"c=DBM_ENDED_IDLE", map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Mode": "cors"}, `data-dbm-code="DBM_OPEN_AGAIN"`},
		"an odd code":             {"c=%3Cb%3Ex", nav, `data-dbm-code="DBM_OPEN_AGAIN"`},
		"a lower-case code":       {"c=lower_case", nav, `data-dbm-code="DBM_OPEN_AGAIN"`},
		"a code of no table":      {"c=DBM_ENDED_SOMETHING_ELSE", nav, `data-dbm-code="DBM_OPEN_AGAIN"`},
		"a passing code":          {"c=DBM_TOO_MANY", nav, `data-dbm-code="DBM_TOO_MANY"`},
	} {
		a := do(t, http.MethodGet, d.base+".celikpanel/ended?"+c.query, c.header, nil)
		if a.status != http.StatusOK || !a.marked() || !strings.Contains(a.body, c.shows) || strings.Contains(a.body, "<b>") ||
			!strings.Contains(a.body, "This window is over") || !strings.Contains(a.body, `lang="tr"`) {
			t.Fatalf("%s: %d %q", name, a.status, a.body)
		}
		checkCommon(t, name, a)
	}
	// The hooks are not on the door's address.
	if a := do(t, http.MethodGet, d.base+"windows", nil, nil); strings.Contains(a.body, `"n"`) {
		t.Fatalf("the hooks answer on the door's address: %q", a.body)
	}
}

// fakeClock is the door's clock in a test.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func clockOf(t *testing.T, a answer) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(a.body), &m); err != nil || a.status != http.StatusOK || !a.marked() {
		t.Fatalf("a clock answer: %d marked %v %q", a.status, a.marked(), a.body)
	}
	return m
}

// clockDoor is a door on a test server with a clock of the test's own.
func clockDoor(t *testing.T, env map[string]string) (*door, *fakeClock, string) {
	t.Helper()
	cfg, err := configFromEnv(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	clock := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	srv := httptest.NewUnstartedServer(nil)
	dr := newDoor(cfg, "http://"+srv.Listener.Addr().String(), "http://127.0.0.1:1", &lockedWriter{})
	dr.now = clock.now
	srv.Config.Handler = dr
	srv.Start()
	t.Cleanup(srv.Close)
	return dr, clock, srv.URL + "/"
}

func TestTheWindowsClockIsTheDoorsOwnAndOnlyActivityCountsAsUse(t *testing.T) {
	s, env := startStandIns(t)
	env["CDM_DOOR_LIFE"] = "2000"
	env["CDM_DOOR_PANEL_USER"] = "Ayşe <b>&amp;"
	dr, clock, base := clockDoor(t, env)
	b := open(t, base)
	state := func() answer { return b.do(http.MethodGet, ".celikpanel/state", nil) }
	activity := func() answer { return b.do(http.MethodPost, ".celikpanel/activity", nil) }

	// The window's idle limit is the registered one less 120 seconds.
	if m := clockOf(t, state()); m["idle_seconds_left"] != float64(1680) || m["idle_minutes"] != float64(28) || m["life_seconds_left"] != float64(2000) ||
		m["panel_user"] != "Ayşe <b>&amp;" || len(m) != 4 {
		t.Fatalf("the first state: %v", m)
	}
	clock.add(100 * time.Second)
	if m := clockOf(t, state()); m["idle_seconds_left"] != float64(1580) || m["life_seconds_left"] != float64(1900) {
		t.Fatalf("a state read counted as use: %v", m)
	}
	// Requests passed to the program are not use either.
	b.do(http.MethodGet, "api/v1/connections", nil)
	if m := clockOf(t, state()); m["idle_seconds_left"] != float64(1580) {
		t.Fatalf("a request of the screens counted as use: %v", m)
	}
	// Activity is use: the clock starts again, and the program is touched
	// with the window's binding; its answer is kept for the hooks. A touch the
	// program refuses is counted and said.
	touchOf := func() (touches, touched, idle, life int) {
		dr.mu.Lock()
		defer dr.mu.Unlock()
		x := dr.windows[0]
		return x.touches, x.touched, x.touchIdle, x.touchLife
	}
	if n, tc, i, l := touchOf(); n != 0 || tc != -1 || i != -1 || l != -1 {
		t.Fatalf("before any touch: %d %d %d %d", n, tc, i, l)
	}
	if m := clockOf(t, activity()); m["idle_seconds_left"] != float64(1680) || m["life_seconds_left"] != float64(1900) {
		t.Fatalf("after activity: %v", m)
	}
	if n, tc, i, l := touchOf(); n != 1 || tc != 1 || i != 1799 || l != 42999 {
		t.Fatalf("the first touch's answer: %d %d %d %d", n, tc, i, l)
	}
	s.mu.Lock()
	binding, _ := s.registered[0]["binding"].(string)
	touched := slices.Clone(s.touched)
	s.touchFail = true
	s.mu.Unlock()
	if len(touched) != 1 || touched[0] != binding {
		t.Fatalf("the program was not touched with the window's binding: %d", len(touched))
	}
	activity()
	if dr.count.TouchFailed != 1 {
		t.Fatalf("a refused touch: %d", dr.count.TouchFailed)
	}
	s.mu.Lock()
	s.touchFail = false
	s.mu.Unlock()

	// At most ten activity reports a minute; the eleventh is a passing 429
	// that ends nothing and is no use.
	for range 8 {
		clockOf(t, activity())
	}
	clock.add(30 * time.Second)
	a := activity()
	checkError(t, "the eleventh report", a, http.StatusTooManyRequests, codeTooMany)
	if a.header.Get("Retry-After") != "60" {
		t.Fatalf("the eleventh's Retry-After: %q", a.header.Get("Retry-After"))
	}
	if m := clockOf(t, state()); m["idle_seconds_left"] != float64(1650) {
		t.Fatalf("a limited report counted as use: %v", m)
	}
	clock.add(30 * time.Second)
	clockOf(t, activity())
	if dr.count.ActivityLimited != 1 || dr.count.Activity != 11 {
		t.Fatalf("counts: %+v", dr.count)
	}
	// A refused activity is no use: a GET, a POST of state, no cookie.
	if a := b.do(http.MethodGet, ".celikpanel/activity", map[string]string{windowHeader: ""}); a.status != http.StatusMethodNotAllowed {
		t.Fatalf("a GET of activity: %d", a.status)
	}

	// The idle end: the door's error, with its cause to the set alone, and
	// the program's sign-in ended.
	clock.add(1679 * time.Second)
	if m := clockOf(t, state()); m["idle_seconds_left"] != float64(1) {
		t.Fatalf("a second before the end: %v", m)
	}
	// Past the end, and the door's timer due: still the request that finds
	// the idle end ends the window and is answered 401, as the panel's door
	// answers (no request runs the sweep); the next one finds it ended: 410.
	clock.add(sweepEvery)
	checkError(t, "at the idle end", state(), http.StatusUnauthorized, codeIdle)
	checkError(t, "activity after the end", activity(), http.StatusGone, codeIdle)
	checkError(t, "the cause without the set's cookie", b.do(http.MethodGet, ".celikpanel/state", map[string]string{"Cookie": ""}), http.StatusGone, codeOpenAgain)
	s.mu.Lock()
	ended := slices.Clone(s.ended)
	s.mu.Unlock()
	if len(ended) != 1 || ended[0] != binding {
		t.Fatal("the door did not end the window's sign-in at the program")
	}

	// The life end, whatever the use.
	b2 := open(t, base)
	b2.live() // named, so the unnamed-window rule does not end it first
	for range 4 {
		clock.add(499 * time.Second)
		b2.do(http.MethodPost, ".celikpanel/activity", nil)
	}
	clock.add(sweepEvery)
	checkError(t, "at the life end", b2.do(http.MethodGet, ".celikpanel/state", nil), http.StatusUnauthorized, codeSignedOut)
	checkError(t, "after the life end", b2.do(http.MethodGet, ".celikpanel/state", nil), http.StatusGone, codeSignedOut)

	// A touch the program answers with no sign-in ends the window.
	b3 := open(t, base)
	s.mu.Lock()
	s.touchOver = true
	s.mu.Unlock()
	checkError(t, "a touch of a sign-in that is over", b3.do(http.MethodPost, ".celikpanel/activity", nil), http.StatusUnauthorized, codeOpenAgain)
	if b3.live() {
		t.Fatal("a touch of a sign-in that is over left the window open")
	}

	// A start code lives 60 seconds; one not taken in time ends its window.
	late := &browser{t: t, base: base}
	late.enter()
	clock.add(59 * time.Second)
	onTime := &browser{t: t, base: base}
	onTime.enter()
	clock.add(time.Second)
	checkError(t, "a late code", late.trade(), http.StatusGone, codeOpenAgain)
	if a := onTime.trade(); a.status != http.StatusOK {
		t.Fatalf("a code on time: %d", a.status)
	}
	// A started window that no request carrying its key named within 60
	// seconds ends; one that was named lives.
	unnamed := open(t, base)
	named := open(t, base)
	clock.add(30 * time.Second)
	named.do(http.MethodGet, "api/v1/state", nil)
	clock.add(30 * time.Second)
	dr.sweep()
	if unnamed.live() || !named.live() {
		t.Fatal("the unnamed-window rule")
	}
	var by []string
	dr.mu.Lock()
	for _, w := range dr.windows {
		by = append(by, w.by)
	}
	dr.mu.Unlock()
	if want := []string{"door", "door", "door", "start", "unnamed", "unnamed", ""}; !slices.Equal(by, want) {
		t.Fatalf("what ended each window: %q, want %q", by, want)
	}

	// The door's timer ends a window past its idle only when it is due
	// (every sweepEvery); until then the window's next request finds the end
	// itself (401). Once the timer ended it, its key is answered 410.
	timer := open(t, base)
	timer.live()
	endedOf := func() string {
		dr.mu.Lock()
		defer dr.mu.Unlock()
		return dr.windows[len(dr.windows)-1].ended
	}
	clock.add(1679 * time.Second)
	dr.sweep() // due, and nothing is past its idle yet
	clock.add(time.Second)
	dr.sweep() // not due
	if endedOf() != "" {
		t.Fatal("a sweep that was not due ended a window by its idle")
	}
	clock.add(sweepEvery)
	dr.sweep()
	if endedOf() != codeIdle {
		t.Fatalf("the due sweep: %q", endedOf())
	}
	checkError(t, "a window the timer ended", timer.do(http.MethodGet, ".celikpanel/state", nil), http.StatusGone, codeIdle)
}

func TestTheWindowsAddressIsChecked(t *testing.T) {
	_, env := startStandIns(t)
	dr, _, base := clockDoor(t, env)
	// A request handed to the door as if it came from another address: the
	// browser's set's cookie and the window's key, the window's host.
	from := func(b *browser, method, path, addr string, header map[string]string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, base+path, nil)
		r.RemoteAddr = addr
		r.Header.Set("Cookie", cookieName+"="+b.cookie)
		if b.key != "" {
			r.Header.Set(windowHeader, b.key)
		}
		for k, v := range header {
			r.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		dr.ServeHTTP(rec, r)
		return rec
	}
	asAnswer := func(rec *httptest.ResponseRecorder) answer {
		return answer{rec.Code, rec.Header(), rec.Body.String()}
	}

	// The window's key from another address: 403 DBM_ENDED_ADDRESS, and the window ends.
	b := open(t, base)
	checkError(t, "the key from another address", asAnswer(from(b, http.MethodGet, ".celikpanel/state", "192.0.2.7:40000", nil)), http.StatusForbidden, codeAddress)
	if b.live() {
		t.Fatal("a request from another address left the window open")
	}
	// The cause is told at the window's own address only.
	checkError(t, "the cause at the window's address", b.do(http.MethodGet, ".celikpanel/state", nil), http.StatusGone, codeAddress)
	checkError(t, "the cause at another address", asAnswer(from(b, http.MethodGet, ".celikpanel/state", "192.0.2.7:40001", nil)), http.StatusGone, codeOpenAgain)
	// So for a request passed to the program.
	b = open(t, base)
	checkError(t, "a request of the screens from another address", asAnswer(from(b, http.MethodGet, "api/v1/state", "[2001:db8::7]:40000", nil)), http.StatusForbidden, codeAddress)
	if b.live() {
		t.Fatal("a request of the screens from another address left the window open")
	}
	// The same address on another port is the same address.
	b = open(t, base)
	if a := asAnswer(from(b, http.MethodGet, ".celikpanel/state", "127.0.0.1:1", nil)); a.status != http.StatusOK {
		t.Fatalf("the window's address on another port: %d %q", a.status, a.body)
	}
	// The start code from another address: 403, and the window it would have started ends.
	late := &browser{t: t, base: base}
	late.enter()
	r := httptest.NewRequest(http.MethodPost, base+".celikpanel/start", nil)
	r.RemoteAddr = "192.0.2.7:40000"
	r.Header.Set("Cookie", cookieName+"="+late.cookie)
	r.Header.Set(startHeader, late.start)
	rec := httptest.NewRecorder()
	dr.ServeHTTP(rec, r)
	checkError(t, "the start from another address", asAnswer(rec), http.StatusForbidden, codeOpenAgain)
	checkError(t, "the start after it", late.trade(), http.StatusGone, codeOpenAgain)
}

func TestTheLogSaysOnlyTheCodeAndTheFieldOfARefusedRegistration(t *testing.T) {
	s, env := startStandIns(t)
	d := startDoor(t, env)
	s.mu.Lock()
	s.refuseReg = true
	s.mu.Unlock()
	a := do(t, http.MethodPost, d.base+".celikpanel/enter", nil, nil)
	if a.status != http.StatusConflict || !a.marked() {
		t.Fatalf("a refused registration: %d", a.status)
	}
	logged := d.log.String()
	if !strings.Contains(logged, "the program refused the registration: 400, code invalid_request, field values.host") {
		t.Fatalf("the log: %q", logged)
	}
	for _, never := range []string{"door-test-Pw-77", "secret.example", "message", "{"} {
		if strings.Contains(logged, never) {
			t.Fatalf("the log says more than the code and the field (%q): %q", never, logged)
		}
	}
	if b := brief([]byte(`{"error":{"code":"x y","field":"f"}}`)); b != "no error code" {
		t.Fatalf("an odd code: %q", b)
	}
	if b := brief([]byte(`{"error":{"code":"c","field":"<b>"}}`)); b != "code c" {
		t.Fatalf("an odd field: %q", b)
	}
	if b := brief([]byte(`not json`)); b != "no error code" {
		t.Fatalf("not JSON: %q", b)
	}
}

func TestTheTestsHooks(t *testing.T) {
	s, env := startStandIns(t)
	d := startDoor(t, env)
	b := open(t, d.base)

	// prepare: the next window only.
	if a := d.hook(http.MethodPost, "prepare?database=blog&idle=270&language=tr&connections=2"); a.status != http.StatusNoContent {
		t.Fatalf("prepare: %d", a.status)
	}
	b2 := open(t, d.base)
	b3 := open(t, d.base)
	s.mu.Lock()
	r2, r3 := s.registered[1], s.registered[2]
	s.mu.Unlock()
	if r2["idle"] != float64(270) || r2["language"] != "tr" || r2["values"].(map[string]any)["database"] != "blog" ||
		fmt.Sprint(r2["databases"]) != "[blog shop]" || r2["connections"] != float64(2) {
		t.Fatalf("prepared: %v %v %v %v %v", r2["idle"], r2["language"], r2["values"], r2["databases"], r2["connections"])
	}
	if _, sent := r3["connections"]; r3["idle"] != float64(1800) || r3["language"] != "en" || r3["values"].(map[string]any)["database"] != "shop" || sent {
		t.Fatalf("the next window kept what was prepared: %v %v %v %v", r3["idle"], r3["language"], r3["values"], r3["connections"])
	}
	if m := clockOf(t, b2.do(http.MethodGet, ".celikpanel/state", nil)); m["idle_seconds_left"].(float64) < 148 || m["idle_seconds_left"].(float64) > 150 || m["idle_minutes"] != float64(2) {
		t.Fatalf("a prepared window's clock: %v", m)
	}
	for _, bad := range []string{"prepare?idle=soon", "prepare?idle=-1", "prepare?connections=0", "prepare?connections=x", "end?n=1&code=a-b", "end?n=9",
		"hold?status=200", "hold?status=x", "hold?code=a-b", "end-program?n=9", "hold?code=DBM_NOT_OF_THE_TABLE", "end?n=1&code=DBM_NOT_OF_THE_TABLE"} {
		if a := d.hook(http.MethodPost, bad); a.status < 400 {
			t.Fatalf("%s: %d", bad, a.status)
		}
	}

	// end: the door's code; the other windows go on.
	if a := d.hook(http.MethodPost, "end?n=1&code=DBM_ENDED_REPLACED"); a.status != http.StatusNoContent {
		t.Fatalf("end: %d", a.status)
	}
	checkError(t, "an ended window", b.do(http.MethodGet, "api/v1/state", nil), http.StatusGone, codeReplaced)
	if a := b2.do(http.MethodGet, "api/v1/state", nil); a.status != http.StatusOK {
		t.Fatalf("another window after the end: %d", a.status)
	}
	// end-program: the program ends the sign-in; the next request the door
	// passes on meets its 401, and the door ends the window.
	if a := d.hook(http.MethodPost, "end-program?n=3"); a.status != http.StatusNoContent {
		t.Fatalf("end-program: %d", a.status)
	}
	checkError(t, "after the program's end", b3.do(http.MethodGet, "api/v1/state", nil), http.StatusUnauthorized, codeOpenAgain)
	if b3.live() {
		t.Fatal("the program's end left the window open")
	}

	// windows and counts.
	var list []struct {
		N                    int
		Database, Ended, By  string
		ProgramEnd           int `json:"program_end"`
		Started              bool
		State, Activity, API int
	}
	if err := json.Unmarshal([]byte(d.hook(http.MethodGet, "windows").body), &list); err != nil || len(list) != 3 {
		t.Fatalf("windows: %v %v", list, err)
	}
	if list[0].Ended != codeReplaced || list[0].By != "hook" || list[0].ProgramEnd != 1 || list[1].Database != "blog" || list[1].State != 1 ||
		list[1].API != 1 || list[2].Ended != codeOpenAgain || list[2].By != "door" || !list[2].Started {
		t.Fatalf("windows: %+v", list)
	}
	b2.do(http.MethodPost, ".celikpanel/activity", nil)
	var c counts
	if err := json.Unmarshal([]byte(d.hook(http.MethodGet, "counts").body), &c); err != nil || c.Activity != 1 || c.State != 1 || c.TouchFailed != 0 || c.Start != 3 {
		t.Fatalf("counts: %+v %v", c, err)
	}
	var touches []struct {
		Touches, Touched int
		Idle             int `json:"touch_idle"`
		Life             int `json:"touch_life"`
	}
	if err := json.Unmarshal([]byte(d.hook(http.MethodGet, "windows").body), &touches); err != nil || len(touches) != 3 {
		t.Fatalf("windows: %v %v", touches, err)
	}
	if x := touches[1]; x.Touches != 1 || x.Touched != 1 || x.Idle != 1799 || x.Life != 42999 {
		t.Fatalf("the program's answer to window 2's touch: %+v", x)
	}
	if x := touches[0]; x.Touches != 0 || x.Touched != -1 || x.Idle != -1 || x.Life != -1 {
		t.Fatalf("a window never touched: %+v", x)
	}

	// A window prepared for a database the panel's list does not name has it first.
	if a := d.hook(http.MethodPost, "prepare?database=other"); a.status != http.StatusNoContent {
		t.Fatalf("prepare: %d", a.status)
	}
	b4 := open(t, d.base)
	s.mu.Lock()
	r4 := s.registered[3]
	s.mu.Unlock()
	if fmt.Sprint(r4["databases"]) != "[other blog shop]" || r4["values"].(map[string]any)["database"] != "other" {
		t.Fatalf("a window for a database outside the list: %v %v", r4["databases"], r4["values"])
	}
	if a := b4.do(http.MethodGet, "api/v1/state", nil); a.status != http.StatusOK {
		t.Fatalf("the window for a database outside the list: %d", a.status)
	}
}

func TestAHoldSaysWhetherTheDoorPassedTheRequestOn(t *testing.T) {
	s, env := startStandIns(t)
	d := startDoor(t, env)
	b := open(t, d.base)
	const run = "api/v1/connections/c1/changes/run"
	hold := func(q string) {
		t.Helper()
		if a := d.hook(http.MethodPost, "hold-next?"+q); a.status != http.StatusNoContent {
			t.Fatalf("hold-next?%s: %d %q", q, a.status, a.body)
		}
	}
	post := func(p string) answer {
		t.Helper()
		return b.send(http.MethodPost, p, map[string]string{"Content-Type": "application/json"}, []byte(`{"plan":"p"}`))
	}

	// Passed on, then held: the program got it, the browser gets the hold, 1.
	hold("path=/api/v1/connections/*/changes/run&method=POST&sent=1")
	n := s.passed()
	a := post(run)
	checkHold(t, "passed on and held", a, http.StatusServiceUnavailable, codeNotAnswering, sentYes)
	if s.passed() != n+1 || s.last().URL.Path != "/"+run || s.last().Method != http.MethodPost {
		t.Fatalf("passed on and held: the program saw %d requests", s.passed()-n)
	}
	if strings.Contains(a.body, "program\":true") {
		t.Fatalf("the program's answer went back: %q", a.body)
	}
	// Taken once: the next one passes as any request.
	if a := post(run); a.status != http.StatusOK || a.marked() {
		t.Fatalf("the next request: %d marked %v", a.status, a.marked())
	}

	// Passed on, then held without the header at all.
	hold("path=/" + run + "&sent=none&code=DBM_BAD_ANSWER")
	n = s.passed()
	a = post(run)
	if a.status != http.StatusServiceUnavailable || !a.marked() || a.code() != codeBadAnswer || a.header.Get("Retry-After") != "5" || len(a.header.Values(sentHeader)) != 0 {
		t.Fatalf("held without the header: %d %q %v", a.status, a.body, a.header)
	}
	if s.passed() != n+1 {
		t.Fatal("held without the header: not passed on")
	}
	// As a door of an earlier build: its usual sentence, never the one of a request passed on.
	if en, tr := words(codeBadAnswer); a.error()["message"] != en || a.error()["message_tr"] != tr {
		t.Fatalf("held without the header says %q", a.error()["message"])
	}

	// Without the header, the sentence in English only: no Turkish sentence at all.
	hold("path=/" + run + "&sent=none&code=DBM_BUSY&words=en")
	a = post(run)
	if a.status != http.StatusServiceUnavailable || a.code() != "DBM_BUSY" || len(a.header.Values(sentHeader)) != 0 {
		t.Fatalf("held in English only: %d %q %v", a.status, a.body, a.header)
	}
	if en, _ := words("DBM_BUSY"); a.error()["message"] != en {
		t.Fatalf("held in English only says %q", a.error()["message"])
	}
	if _, ok := a.error()["message_tr"]; ok {
		t.Fatalf("held in English only carries a Turkish sentence: %q", a.body)
	}
	// Passed on and held, in English only: the sentence of a request passed on, without its Turkish.
	hold("path=/" + run + "&sent=1&words=en")
	a = post(run)
	if a.status != http.StatusServiceUnavailable || a.code() != codeNotAnswering || a.header.Get(sentHeader) != sentYes {
		t.Fatalf("passed on and held in English only: %d %q %v", a.status, a.body, a.header)
	}
	if en, _ := passedWords(codeNotAnswering); a.error()["message"] != en {
		t.Fatalf("passed on and held in English only says %q", a.error()["message"])
	}
	if _, ok := a.error()["message_tr"]; ok {
		t.Fatalf("passed on and held in English only carries a Turkish sentence: %q", a.body)
	}
	// The next hold, without words=en: both sentences again.
	hold("path=/" + run + "&sent=1")
	a = post(run)
	if en, tr := passedWords(codeNotAnswering); a.error()["message"] != en || a.error()["message_tr"] != tr {
		t.Fatalf("the hold after one in English only: %q", a.body)
	}

	// Not passed on: the program never sees it; 0, and "try again".
	hold("path=/" + run + "&sent=0&code=DBM_BUSY")
	n = s.passed()
	checkHold(t, "not passed on", post(run), http.StatusServiceUnavailable, "DBM_BUSY", sentNo)
	if s.passed() != n {
		t.Fatal("a hold with 0 passed the request on")
	}

	// Only the method and path named: another request passes, and the hold waits for its own.
	hold("path=/api/v1/connections/*/changes/run&method=POST&sent=0")
	if a := b.do(http.MethodGet, run, nil); a.status != http.StatusOK {
		t.Fatalf("another method: %d", a.status)
	}
	if a := post("api/v1/connections/c1/changes/plan"); a.status != http.StatusOK {
		t.Fatalf("another path: %d", a.status)
	}
	if a := post("api/v1/connections/c1/x/changes/run"); a.status != http.StatusOK {
		t.Fatalf("a path of more parts: %d", a.status)
	}
	checkHold(t, "its own", post(run), http.StatusServiceUnavailable, codeNotAnswering, sentNo)
	// Dropped without a path.
	hold("path=/" + run + "&sent=0")
	hold("")
	if a := post(run); a.status != http.StatusOK {
		t.Fatalf("after the holds were dropped: %d", a.status)
	}
	if !b.live() {
		t.Fatal("a hold ended the window")
	}
	for _, bad := range []string{"hold-next?path=/" + run + "&sent=2", "hold-next?path=/" + run, "hold-next?path=/" + run + "&sent=1&code=DBM_ENDED_IDLE",
		"hold-next?path=/" + run + "&sent=1&code=a-b", "hold-next?path=/.celikpanel/state&sent=1", "hold-next?path=/" + run + "&sent=1&method=PATCH",
		"hold-next?path=/" + run + "&sent=1&words=tr"} {
		if a := d.hook(http.MethodPost, bad); a.status != http.StatusBadRequest {
			t.Fatalf("%s: %d", bad, a.status)
		}
	}

	// The program takes the request and gives no answer: written, so 1. A
	// POST, which the transport never sends a second time: the program saw it
	// once.
	n = s.passed()
	checkHold(t, "the program hung up", post("api/v1/hangup"), http.StatusServiceUnavailable, codeNotAnswering, sentYes)
	if s.passed() != n+1 {
		t.Fatalf("the program hung up: it saw %d requests", s.passed()-n)
	}
	if !b.live() {
		t.Fatal("a hold ended the window")
	}
}

// A request the hook passes on goes to the program plainly: what the program
// answers is read and dropped, never followed (its 401 ends no window, its
// redirect is not followed) and never counted as a refusal of its own; the
// browser gets the hold, counted once.
func TestARequestTheHookPassesOnIsOnlyPassedOn(t *testing.T) {
	s, env := startStandIns(t)
	d := startDoor(t, env)
	b := open(t, d.base)
	refused := func() int {
		t.Helper()
		var c counts
		if err := json.Unmarshal([]byte(d.hook(http.MethodGet, "counts").body), &c); err != nil {
			t.Fatal(err)
		}
		return c.Refused
	}
	for _, p := range []string{"api/v1/sign-in-gone", "api/v1/redirect", "api/v1/text", "api/v1/hangup"} {
		if a := d.hook(http.MethodPost, "hold-next?path=/"+p+"&sent=1"); a.status != http.StatusNoContent {
			t.Fatalf("hold-next %s: %d", p, a.status)
		}
		n, r := s.passed(), refused()
		a := b.send(http.MethodPost, p, map[string]string{"Content-Type": "application/json"}, []byte(`{}`))
		checkHold(t, p, a, http.StatusServiceUnavailable, codeNotAnswering, sentYes)
		if s.passed() != n+1 {
			t.Fatalf("%s: the program saw %d requests", p, s.passed()-n)
		}
		if got := refused(); got != r+1 {
			t.Fatalf("%s: counted %d refusals", p, got-r)
		}
		if !b.live() {
			t.Fatalf("%s: the program's answer to a request passed on ended the window", p)
		}
	}
}

func TestADoorThatCannotReachTheProgramSaysTheRequestWasNotPassedOn(t *testing.T) {
	s, env := startStandIns(t)
	// The program's HTTP socket is not there: no connection, nothing written.
	env["CDM_DOOR_HTTP"] = filepath.Join(filepath.Dir(env["CDM_DOOR_HTTP"]), "gone.sock")
	d := startDoor(t, env)
	b := open(t, d.base)
	checkHold(t, "no program", b.send(http.MethodPost, "api/v1/connections/c1/changes/run", map[string]string{"Content-Type": "application/json"}, []byte(`{}`)),
		http.StatusServiceUnavailable, codeNotAnswering, sentNo)
	if s.passed() != 0 || !b.live() {
		t.Fatalf("passed %d, live %v", s.passed(), b.live())
	}
}

// hookHeaders is what the tests send with every request to the hooks.
var hookHeaders = map[string]string{hookHeader: "1"}

func TestTheHooksAnswerOnlyARequestWithTheirHeader(t *testing.T) {
	_, env := startStandIns(t)
	d := startDoor(t, env)
	b := open(t, d.base)
	page := "http://127.0.0.1:1"
	// What a page of another origin can send without a preflight: a simple
	// GET or POST (a form's types), with its Origin. And the preflight it
	// would have to pass to add the header. And the header with another value.
	for name, a := range map[string]answer{
		"a simple POST":           do(t, http.MethodPost, d.hooks+"end?n=1&code=GONE", map[string]string{"Origin": page, "Content-Type": "text/plain"}, nil),
		"a simple GET":            do(t, http.MethodGet, d.hooks+"windows", map[string]string{"Origin": page}, nil),
		"the preflight":           do(t, http.MethodOptions, d.hooks+"end?n=1", map[string]string{"Origin": page, "Access-Control-Request-Method": "POST", "Access-Control-Request-Headers": strings.ToLower(hookHeader)}, nil),
		"another value":           do(t, http.MethodPost, d.hooks+"end?n=1&code=GONE", map[string]string{hookHeader: "yes"}, nil),
		"OPTIONS with the header": do(t, http.MethodOptions, d.hooks+"windows", hookHeaders, nil),
	} {
		if a.status != http.StatusForbidden || strings.Contains(a.body, "[") {
			t.Fatalf("%s: %d %q", name, a.status, a.body)
		}
		for k := range a.header {
			if strings.HasPrefix(k, "Access-Control-") {
				t.Fatalf("%s: the hooks answered with %s", name, k)
			}
		}
	}
	if a := b.do(http.MethodGet, "api/v1/state", nil); a.status != http.StatusOK {
		t.Fatalf("the window was ended by a request without the header: %d %q", a.status, a.body)
	}
	if a := d.hook(http.MethodGet, "windows"); a.status != http.StatusOK || !strings.Contains(a.body, `"ended":""`) {
		t.Fatalf("with the header: %d %q", a.status, a.body)
	}
}

func TestTheStopEndsEveryOpenWindow(t *testing.T) {
	s, env := startStandIns(t)
	d := startDoor(t, env)
	open(t, d.base)
	open(t, d.base)
	d.hook(http.MethodPost, "end?n=1")
	if err := d.halt(); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.ended) != 2 || s.ended[1] != s.registered[1]["binding"] {
		t.Fatalf("the stop ended %d sign-ins", len(s.ended))
	}
	if !strings.Contains(d.out.String(), "DOOR STOPPED") || strings.Contains(d.out.String(), "door-test-Pw-77") {
		t.Fatalf("the stop: %q", d.out.String())
	}
}

func TestTheDoorListensOnALoopbackAddressOnly(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:0", "192.0.2.1:0", ":0", "localhost:0"} {
		if l, _, err := loopbackListen(addr); err == nil {
			_ = l.Close()
			t.Fatalf("%s was taken", addr)
		}
	}
	l, origin, err := loopbackListen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if !strings.HasPrefix(origin, "http://127.0.0.1:") {
		t.Fatalf("origin %q", origin)
	}
}

func TestTheDoorNeedsItsEnvironment(t *testing.T) {
	_, env := startStandIns(t)
	for _, k := range []string{"CDM_DOOR_CONTROL", "CDM_DOOR_HTTP", "CDM_DOOR_WEB", "CDM_DOOR_DRIVER", "CDM_DOOR_VALUES", "CDM_DOOR_SECRET"} {
		if _, err := configFromEnv(func(n string) string {
			if n == k {
				return ""
			}
			return env[n]
		}); err == nil || !strings.Contains(err.Error(), k) {
			t.Fatalf("without %s: %v", k, err)
		}
	}
	bad := func(n string) string {
		if n == "CDM_DOOR_VALUES" {
			return `{"port":5432}`
		}
		return env[n]
	}
	if _, err := configFromEnv(bad); err == nil || strings.Contains(err.Error(), "5432") {
		t.Fatalf("values that are not strings: %v", err)
	}
	noDatabase := func(n string) string {
		if n == "CDM_DOOR_VALUES" {
			return `{"via":"socket"}`
		}
		return env[n]
	}
	if _, err := configFromEnv(noDatabase); err != nil {
		t.Fatalf("the first of the panel's databases is the window's: %v", err)
	}
	noneAtAll := func(n string) string {
		if n == "CDM_DOOR_DATABASES" {
			return ""
		}
		return noDatabase(n)
	}
	if _, err := configFromEnv(noneAtAll); err == nil {
		t.Fatal("a window with no database was taken")
	}
	if c, err := configFromEnv(noDatabase); err != nil || c.database != "blog" || fmt.Sprint(c.databases) != "[blog shop]" || c.connections != 0 || c.panelUser != "panel-user" {
		t.Fatalf("the databases without one in the values: %+v %v", c, err)
	}
	for _, v := range []string{"0", "-1", "two"} {
		if _, err := configFromEnv(func(n string) string {
			if n == "CDM_DOOR_CONNECTIONS" {
				return v
			}
			return env[n]
		}); err == nil || !strings.Contains(err.Error(), "CDM_DOOR_CONNECTIONS") {
			t.Fatalf("connections %q: %v", v, err)
		}
	}
	if c, err := configFromEnv(func(n string) string {
		if n == "CDM_DOOR_CONNECTIONS" {
			return "2"
		}
		return env[n]
	}); err != nil || c.connections != 2 {
		t.Fatalf("connections 2: %v", err)
	}
}

type lockedWriter struct {
	mu sync.Mutex
	b  strings.Builder
}

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *lockedWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

var readyLine = regexp.MustCompile(`(?m)^DOOR READY (http://127\.0\.0\.1:\d+/) HOOKS (http://127\.0\.0\.1:\d+/) PANEL (http://127\.0\.0\.1:\d+/)$`)

func waitReady(t *testing.T, out *lockedWriter) (string, string, string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if m := readyLine.FindStringSubmatch(out.String()); m != nil {
			return m[1], m[2], m[3]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the door did not say it is ready: %q", out.String())
	return "", "", ""
}

// The hook that closes the door's own port: a request meets a refused
// connection, as a browser's does when the panel's door stops answering;
// the windows and the door's other listeners stay; open=1 serves the same
// address again, and the window goes on; the door's run does not end for it.
func TestThePortHookClosesTheDoorsPortAndOpensItAgain(t *testing.T) {
	_, env := startStandIns(t)
	d := startDoor(t, env)
	b := open(t, d.base)
	if a := b.do(http.MethodGet, ".celikpanel/state", nil); a.status != http.StatusOK {
		t.Fatalf("state before: %d", a.status)
	}
	refused := func() bool {
		c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		resp, err := c.Get(d.base + ".celikpanel/state")
		if err == nil {
			resp.Body.Close()
			return false
		}
		return true
	}
	for _, q := range []string{"", "open=", "open=2", "open=true"} {
		if a := d.hook(http.MethodPost, "port?"+q); a.status != http.StatusBadRequest {
			t.Fatalf("port?%s: %d", q, a.status)
		}
	}
	for range 2 {
		if a := d.hook(http.MethodPost, "port?open=0"); a.status != http.StatusNoContent {
			t.Fatalf("close: %d", a.status)
		}
		if !refused() {
			t.Fatal("the door's port still answers")
		}
	}
	// The hooks and the panel's page still answer; the door still runs.
	if a := d.hook(http.MethodGet, "counts"); a.status != http.StatusOK {
		t.Fatalf("the hooks while the port is closed: %d", a.status)
	}
	if a := do(t, http.MethodGet, d.panel, nil, nil); a.status != http.StatusOK {
		t.Fatalf("the panel's page while the port is closed: %d", a.status)
	}
	select {
	case err := <-d.done:
		t.Fatalf("the door ended when its port closed: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	for range 2 {
		if a := d.hook(http.MethodPost, "port?open=1"); a.status != http.StatusNoContent {
			t.Fatalf("open: %d %s", a.status, a.body)
		}
	}
	if refused() {
		t.Fatal("the door's port did not open again")
	}
	if a := b.do(http.MethodGet, ".celikpanel/state", nil); a.status != http.StatusOK || !a.marked() {
		t.Fatalf("the same window after the port opened again: %d", a.status)
	}
	// Closed when the door stops: it stops as always, without an error.
	if a := d.hook(http.MethodPost, "port?open=0"); a.status != http.StatusNoContent {
		t.Fatalf("close: %d", a.status)
	}
	if err := d.halt(); err != nil {
		t.Fatalf("the door's stop: %v", err)
	}
	if !strings.Contains(d.out.String(), "DOOR STOPPED") {
		t.Fatalf("out: %q", d.out.String())
	}
}
