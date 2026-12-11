package httpapi

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/panel"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// This file proves the panel's way of running (panelMode) through HTTP, over
// the real registry with a clock the test moves, and the stub driver. It
// proves again, for the real way, what signins_test.go proves of the seam with
// a way that lives only there.

// panelEnv is a server run the panel's way.
type panelEnv struct {
	t     *testing.T
	srv   *Server
	reg   *panel.Registry
	clock *coretest.Clock
	drv   coretest.Driver
	log   *lockedBuffer

	mu sync.Mutex
	// answers holds every answer's head and body, for the leak check.
	answers []string
	// secrets are values that must never appear in an answer or the log:
	// every binding in each of its spellings, and the engine password.
	secrets []string
}

func newPanelEnv(t *testing.T) *panelEnv {
	t.Helper()
	drvs := new(engine.Registry)
	drv := coretest.New()
	if err := drvs.Register(drv); err != nil {
		t.Fatal(err)
	}
	clock := coretest.NewClock()
	reg, err := panel.New(panel.Options{Drivers: drvs, Now: clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	e := &panelEnv{t: t, reg: reg, clock: clock, drv: drv, log: &lockedBuffer{}, secrets: []string{coretest.Password}}
	e.srv = New(Options{Registry: drvs, Panel: reg, Port: port, RequestLog: e.log, Now: clock.Now, ConsoleIdle: 2 * time.Minute})
	e.log.settle = e.srv.log.settle
	t.Cleanup(func() {
		reg.EndAll()
		e.checkNoSecretLeaked()
		e.srv.Close()
	})
	return e
}

func (e *panelEnv) checkNoSecretLeaked() {
	e.t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	all := append([]string{e.log.String()}, e.answers...)
	for _, secret := range e.secrets {
		for _, text := range all {
			if strings.Contains(text, secret) {
				e.t.Errorf("a binding or a password appears in an answer or the log: %s", text)
			}
		}
	}
}

// person is one sign-in, as its browser reaches the program through the
// panel's door: at its origin's host, with its binding in the header.
type person struct {
	si      *panel.Signin
	binding string // as the header carries it
	hash    panel.Hash
	host    string
	origin  string
	user    string // the database user of its one connection
	conn    string // its connection's path
}

// spellings returns the ways a binding could be written that must never
// appear anywhere.
func spellings(b []byte) []string {
	return []string{base64.RawURLEncoding.EncodeToString(b), base64.StdEncoding.EncodeToString(b), hex.EncodeToString(b)}
}

// add registers a sign-in from outside the requests, as the panel would:
// origin is its origin, user the database user of its one connection; edit
// changes the registration before it is made.
func (e *panelEnv) add(user, origin string, idle, life time.Duration, edit ...func(*panel.Registration)) *person {
	e.t.Helper()
	binding := make([]byte, panel.BindingSize)
	if _, err := rand.Read(binding); err != nil {
		e.t.Fatal(err)
	}
	return e.addWith(binding, user, origin, idle, life, edit...)
}

func (e *panelEnv) addWith(binding []byte, user, origin string, idle, life time.Duration, edit ...func(*panel.Registration)) *person {
	e.t.Helper()
	p := &person{binding: base64.RawURLEncoding.EncodeToString(binding), origin: origin, user: user}
	p.hash, _ = panel.HashOf(binding)
	_, p.host, _ = strings.Cut(origin, "://")
	e.mu.Lock()
	e.secrets = append(e.secrets, spellings(binding)...)
	e.mu.Unlock()
	r := panel.Registration{
		Binding:      append([]byte(nil), binding...),
		PanelSession: "ps-" + user,
		Account:      "acct-" + user,
		Origin:       origin,
		ReturnLink:   "https://panel.example/sites/" + user,
		Language:     "en",
		Idle:         idle,
		Life:         life,
		Driver:       coretest.ID,
		Values:       map[string]string{"via": "network", "host": "db", "port": "5432", "user": user},
		Secrets:      map[string][]byte{"password": []byte(coretest.Password)},
		Databases:    []string{"shop"},
	}
	for _, f := range edit {
		f(&r)
	}
	si, err := e.reg.Register(r)
	if err != nil {
		e.t.Fatalf("register: %v", err)
	}
	p.si = si
	p.conn = "/api/v1/connections/" + si.Connection().ID
	return p
}

// request builds a request as the screens send it through the door: p's
// host, p's origin, p's binding. A nil p sends no binding, at the host
// "one.example".
func (e *panelEnv) request(p *person, method, path string, body any) *http.Request {
	e.t.Helper()
	var r io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		r = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, r)
	req.Host = "one.example"
	origin := "https://one.example"
	if p != nil {
		req.Host, origin = p.host, p.origin
		req.Header.Set(BindingHeader, p.binding)
	}
	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CDM-Request", "1")
		req.Header.Set("Origin", origin)
	}
	return req
}

func (e *panelEnv) send(req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, req)
	var head strings.Builder
	_ = rec.Header().Write(&head)
	e.mu.Lock()
	e.answers = append(e.answers, head.String()+rec.Body.String())
	e.mu.Unlock()
	return rec
}

func (e *panelEnv) do(p *person, method, path string, body any) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.send(e.request(p, method, path, body))
}

func (e *panelEnv) want(rec *httptest.ResponseRecorder, status int, code string, out any) {
	e.t.Helper()
	if rec.Code != status {
		e.t.Fatalf("status %d, want %d: %s", rec.Code, status, rec.Body.String())
	}
	if code != "" {
		var body errorBody
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error.Code != code {
			e.t.Fatalf("code %q, want %q: %s", body.Error.Code, code, rec.Body.String())
		}
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%v: %s", err, rec.Body.String())
		}
	}
}

// console opens a console on p's connection and returns its path.
func (e *panelEnv) console(p *person) string {
	e.t.Helper()
	var out newConsoleJSON
	e.want(e.do(p, "POST", p.conn+"/consoles", map[string]any{"path": []string{"app"}}), http.StatusCreated, "", &out)
	return p.conn + "/consoles/" + out.Console
}

// openSessions counts the stub's engine sessions still open for a database
// user.
func (e *panelEnv) openSessions(user string) int {
	n := 0
	for _, s := range e.drv.Sessions() {
		if !s.IsClosed() && s.Target().Values["user"] == user {
			n++
		}
	}
	return n
}

// waitUntil waits until done reports true, at most five seconds.
func (e *panelEnv) waitUntil(what string, done func() bool) {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			e.t.Fatalf("waited in vain for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// Two sign-ins at once, each named by its binding: each sees its own one
// connection and opens it as its own database user, neither reaches the
// other's connection or console, each has its own limits and its own origin,
// and the one that passes its idle limit ends while the other keeps working.
func TestThePanelWayHoldsTwoSignInsApart(t *testing.T) {
	e := newPanelEnv(t)
	one := e.add("app_one", "https://one.example", 15*time.Minute, time.Hour)
	two := e.add("app_two", "https://two.example:8443", 5*time.Minute, 30*time.Minute)

	for _, p := range []*person{one, two} {
		var list []connectionJSON
		e.want(e.do(p, "GET", "/api/v1/connections", nil), http.StatusOK, "", &list)
		if len(list) != 1 || "/api/v1/connections/"+list[0].ID != p.conn || list[0].Values["user"] != p.user {
			t.Fatalf("%s lists %+v", p.user, list)
		}
		var opened openJSON
		e.want(e.do(p, "POST", p.conn+"/open", nil), http.StatusOK, "", &opened)
		if opened.Server.User != p.user || opened.Connection == nil || "/api/v1/connections/"+opened.Connection.ID != p.conn {
			t.Fatalf("%s opened %+v", p.user, opened)
		}
	}
	consoleOne := e.console(one)
	e.want(e.do(one, "POST", consoleOne+"/run", map[string]string{"script": "select 1"}), http.StatusOK, "", nil)

	// The other's connection and console are unknown to each.
	e.want(e.do(two, "GET", one.conn, nil), http.StatusNotFound, codeNotFound, nil)
	e.want(e.do(two, "POST", one.conn+"/open", nil), http.StatusNotFound, codeNotFound, nil)
	e.want(e.do(two, "POST", one.conn+"/list", map[string]any{"path": []string{}, "open_only": true}), http.StatusNotFound, codeNotFound, nil)
	e.want(e.do(two, "GET", consoleOne, nil), http.StatusNotFound, codeNotFound, nil)
	e.want(e.do(two, "POST", consoleOne+"/run", map[string]string{"script": "select 1"}), http.StatusNotFound, codeNotFound, nil)
	e.want(e.do(one, "GET", two.conn, nil), http.StatusNotFound, codeNotFound, nil)
	if e.openSessions("app_one") != 1 || e.openSessions("app_two") != 1 {
		t.Fatalf("engine sessions: %d for one, %d for two", e.openSessions("app_one"), e.openSessions("app_two"))
	}

	// Each sign-in's own limits, in its own state answer.
	for p, idle := range map[*person]int{one: 900, two: 300} {
		var st stateJSON
		e.want(e.do(p, "GET", "/api/v1/state", nil), http.StatusOK, "", &st)
		if !st.SignedIn || st.IdleRemaining != idle || st.SetupRequired || st.SetupCodeRequired {
			t.Fatalf("%s's state: %+v", p.user, st)
		}
	}

	// Each sign-in's own origin: one's requests at two's host, or with two's
	// origin, are refused; and two's the other way round.
	at := func(p *person, host string) *http.Request {
		req := e.request(p, "GET", "/api/v1/connections", nil)
		req.Host = host
		return req
	}
	e.want(e.send(at(one, two.host)), http.StatusMisdirectedRequest, codeWrongHost, nil)
	e.want(e.send(at(two, one.host)), http.StatusMisdirectedRequest, codeWrongHost, nil)
	from := func(p *person, origin string) *http.Request {
		req := e.request(p, "POST", "/api/v1/presence", nil)
		req.Header.Set("Origin", origin)
		return req
	}
	e.want(e.send(from(one, two.origin)), http.StatusForbidden, codeForbidden, nil)
	e.want(e.send(from(two, one.origin)), http.StatusForbidden, codeForbidden, nil)

	// The presence report extends its own sign-in only.
	e.clock.Add(4 * time.Minute)
	e.want(e.do(two, "POST", "/api/v1/presence", nil), http.StatusNoContent, "", nil)
	var st stateJSON
	e.want(e.do(two, "GET", "/api/v1/state", nil), http.StatusOK, "", &st)
	if st.IdleRemaining != 300 {
		t.Fatalf("two after its presence report: %d seconds left", st.IdleRemaining)
	}
	e.want(e.do(one, "GET", "/api/v1/state", nil), http.StatusOK, "", &st)
	if st.IdleRemaining != 660 {
		t.Fatalf("one after two's presence report: %d seconds left", st.IdleRemaining)
	}

	// Two passes its idle limit and ends, its engine session closed; one goes
	// on.
	e.clock.Add(5 * time.Minute)
	e.want(e.do(two, "GET", "/api/v1/connections", nil), http.StatusUnauthorized, codeSignInRequired, nil)
	if !two.si.Ended() {
		t.Fatal("two did not end at its idle limit")
	}
	e.waitUntil("two's engine session to close", func() bool { return e.openSessions("app_two") == 0 })
	e.want(e.do(one, "POST", "/api/v1/presence", nil), http.StatusNoContent, "", nil)
	consoleOne = e.console(one)
	e.want(e.do(one, "POST", consoleOne+"/run", map[string]string{"script": "select 1"}), http.StatusOK, "", nil)
	if e.openSessions("app_one") != 1 {
		t.Fatal("one's engine session did not stay open")
	}
}

// A sign-in's life limit ends it, however often the person is present.
func TestAPanelSignInEndsAtItsLife(t *testing.T) {
	e := newPanelEnv(t)
	one := e.add("app_one", "https://one.example", 15*time.Minute, 20*time.Minute)
	e.want(e.do(one, "POST", one.conn+"/open", nil), http.StatusOK, "", nil)
	e.clock.Add(10 * time.Minute)
	e.want(e.do(one, "POST", "/api/v1/presence", nil), http.StatusNoContent, "", nil)
	var st stateJSON
	e.want(e.do(one, "GET", "/api/v1/state", nil), http.StatusOK, "", &st)
	if st.IdleRemaining != 600 {
		t.Fatalf("ten minutes before the end of its life: %d seconds left", st.IdleRemaining)
	}
	e.clock.Add(9 * time.Minute)
	e.want(e.do(one, "POST", "/api/v1/presence", nil), http.StatusNoContent, "", nil)
	e.clock.Add(time.Minute)
	e.want(e.do(one, "POST", "/api/v1/presence", nil), http.StatusUnauthorized, codeSignInRequired, nil)
	e.want(e.do(one, "GET", "/api/v1/connections", nil), http.StatusUnauthorized, codeSignInRequired, nil)
	e.waitUntil("the engine session to close", func() bool { return e.openSessions("app_one") == 0 })
}

// A sign-in ended from outside the requests (by the panel, with its panel
// session, or by the program's stop) cuts its call under way at once, which
// answers sign_in_required, and closes its engine sessions, only once the call
// on them has returned; a sign-in alive beside it keeps working, unless the
// program stops.
func TestAPanelSignInEndedFromOutsideCutsItsCalls(t *testing.T) {
	ends := []struct {
		name      string
		end       func(e *panelEnv, p *person)
		otherLive bool
	}{
		{"the panel ends it", func(e *panelEnv, p *person) {
			if !e.reg.End(p.hash) {
				e.t.Fatal("the registry found no sign-in to end")
			}
		}, true},
		{"the panel ends its panel session", func(e *panelEnv, p *person) {
			if n := e.reg.EndPanelSession("ps-" + p.user); n != 1 {
				e.t.Fatalf("%d sign-ins ended", n)
			}
		}, true},
		{"the program stops", func(e *panelEnv, p *person) { e.srv.EndSignins() }, false},
	}
	for _, end := range ends {
		t.Run(end.name, func(t *testing.T) {
			e := newPanelEnv(t)
			one := e.add("app_one", "https://one.example", 15*time.Minute, time.Hour)
			two := e.add("app_two", "https://two.example", 15*time.Minute, time.Hour)
			consoleOne, consoleTwo := e.console(one), e.console(two)
			answer := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				answer <- e.do(one, "POST", one.conn+"/read",
					map[string]any{"relation": refJSON{Path: []string{"app"}, Kind: "table", Name: "wait"}})
			}()
			e.waitUntil("the call to be under way", func() bool { return e.drv.Waiting() == 1 })

			start := time.Now()
			end.end(e, one)
			if took := time.Since(start); took > endWithin {
				t.Fatalf("the end took %v", took)
			}
			select {
			case rec := <-answer:
				e.want(rec, http.StatusUnauthorized, codeSignInRequired, nil)
			case <-time.After(5 * time.Second):
				t.Fatal("the call under way did not answer")
			}
			if n := e.drv.Waiting(); n != 0 {
				t.Fatalf("%d calls still under way", n)
			}
			if n := e.openSessions("app_one"); n != 0 {
				t.Fatalf("one ended with %d engine sessions open", n)
			}
			if n := e.drv.ClosedUnderCall(); n != 0 {
				t.Fatalf("%d sessions closed under a call", n)
			}
			e.want(e.do(one, "GET", "/api/v1/connections", nil), http.StatusUnauthorized, codeSignInRequired, nil)
			e.want(e.do(one, "POST", consoleOne+"/run", map[string]string{"script": "select 1"}), http.StatusUnauthorized, codeSignInRequired, nil)
			var st stateJSON
			e.want(e.do(one, "GET", "/api/v1/state", nil), http.StatusOK, "", &st)
			if st.SignedIn {
				t.Fatal("the ended sign-in is still signed in")
			}
			if end.otherLive {
				e.want(e.do(two, "POST", consoleTwo+"/run", map[string]string{"script": "select 1"}), http.StatusOK, "", nil)
				if e.openSessions("app_two") != 1 {
					t.Fatal("two's engine session did not stay open")
				}
			} else {
				e.want(e.do(two, "GET", "/api/v1/connections", nil), http.StatusUnauthorized, codeSignInRequired, nil)
				if n := e.drv.OpenSessions(); n != 0 || e.reg.About().Signins != 0 {
					t.Fatalf("after the stop: %d engine sessions, %d sign-ins", n, e.reg.About().Signins)
				}
			}
		})
	}
}

// The sweep ends a sign-in past its limit with no request, closing its engine
// sessions, and closes the idle consoles of every sign-in still alive.
func TestThePanelWaysSweepReachesEverySignIn(t *testing.T) {
	e := newPanelEnv(t)
	one := e.add("app_one", "https://one.example", 15*time.Minute, time.Hour)
	two := e.add("app_two", "https://two.example", 15*time.Minute, time.Hour)
	three := e.add("app_three", "https://three.example", 2*time.Minute, time.Hour)
	// A fourth that never made a request has no workspace: the sweep passes
	// it over.
	e.add("app_four", "https://four.example", 15*time.Minute, time.Hour)
	for _, p := range []*person{one, two, three} {
		e.console(p)
	}
	if n := e.drv.OpenConsoles(); n != 3 {
		t.Fatalf("%d consoles open", n)
	}
	// The consoles' idle limit is 2 minutes here, and three's sign-in's.
	e.clock.Add(3 * time.Minute)
	e.srv.Sweep()
	if !three.si.Ended() {
		t.Fatal("the sweep did not end three")
	}
	e.waitUntil("three's engine session to close", func() bool { return e.openSessions("app_three") == 0 })
	if n := e.drv.OpenConsoles(); n != 0 {
		t.Fatalf("the sweep left %d idle consoles open", n)
	}
	if e.openSessions("app_one") != 1 || e.openSessions("app_two") != 1 || one.si.Ended() || two.si.Ended() {
		t.Fatal("the sweep closed a sign-in that is alive")
	}
	if a := e.reg.About(); a.Signins != 3 {
		t.Fatalf("%d sign-ins alive after the sweep", a.Signins)
	}
}

// The routes only the stand-alone way has do not exist in the panel's way:
// each is answered exactly as a route that does not exist is, with a live
// sign-in, with an ended one and with none.
func TestThePanelWayHasNoneOfTheStandAloneRoutes(t *testing.T) {
	e := newPanelEnv(t)
	one := e.add("app_one", "https://one.example", 15*time.Minute, time.Hour)
	ended := e.add("app_ended", "https://one.example", 15*time.Minute, time.Hour)
	ended.si.End()
	connection := map[string]any{"name": "main", "driver": coretest.ID,
		"values":  map[string]string{"via": "network", "host": "db", "port": "5432", "user": "app"},
		"secrets": map[string]string{"password": coretest.Password}}
	routes := []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/v1/setup", map[string]string{"setup_code": "", "password": adminPassword}},
		{"POST", "/api/v1/sign-in", map[string]string{"password": adminPassword}},
		{"POST", "/api/v1/sign-out", nil},
		{"POST", "/api/v1/password", map[string]string{"password": adminPassword, "new_password": "Another-Password-77"}},
		{"POST", "/api/v1/connections", connection},
		{"POST", "/api/v1/connections/test", connection},
		{"PUT", one.conn, connection},
		{"DELETE", one.conn, nil},
	}
	for _, c := range routes {
		for name, p := range map[string]*person{"live": one, "ended": ended, "none": nil} {
			got := e.do(p, c.method, c.path, c.body)
			unknown := e.do(p, c.method, "/api/v1/no-such-route", c.body)
			if got.Code != http.StatusNotFound || got.Code != unknown.Code || got.Body.String() != unknown.Body.String() ||
				got.Header().Get("Content-Type") != unknown.Header().Get("Content-Type") {
				t.Errorf("%s %s (%s): %d %s; an unknown route: %d %s", c.method, c.path, name,
					got.Code, got.Body.String(), unknown.Code, unknown.Body.String())
			}
		}
	}
	var list []connectionJSON
	e.want(e.do(one, "GET", "/api/v1/connections", nil), http.StatusOK, "", &list)
	if len(list) != 1 || "/api/v1/connections/"+list[0].ID != one.conn || list[0].Values["host"] != "db" {
		t.Fatalf("the connection: %+v", list)
	}
}

// Only exactly one header holding exactly the binding's 43 characters of
// base64url, in its one strict spelling, names the sign-in; anything else
// names nobody, and leaves the sign-in as it was.
func TestOnlyAWellFormedBindingNamesASignIn(t *testing.T) {
	e := newPanelEnv(t)
	// 32 bytes of 0xff are written "_" 42 times and "8": the characters
	// that differ between the two alphabets, and a last character that has
	// aliases.
	raw := bytes.Repeat([]byte{0xff}, panel.BindingSize)
	one := e.addWith(raw, "app_one", "https://one.example", 15*time.Minute, time.Hour)
	if one.binding != strings.Repeat("_", 42)+"8" {
		t.Fatalf("the binding is written %q", one.binding)
	}
	other := make([]byte, panel.BindingSize)
	other[0] = 1
	cases := map[string]func(h http.Header){
		"missing":                     func(h http.Header) { h.Del(BindingHeader) },
		"doubled":                     func(h http.Header) { h.Add(BindingHeader, one.binding) },
		"doubled in one line":         func(h http.Header) { h.Set(BindingHeader, one.binding+", "+one.binding) },
		"empty":                       func(h http.Header) { h.Set(BindingHeader, "") },
		"one character short":         func(h http.Header) { h.Set(BindingHeader, one.binding[:42]) },
		"one character long":          func(h http.Header) { h.Set(BindingHeader, one.binding+"A") },
		"padded":                      func(h http.Header) { h.Set(BindingHeader, base64.URLEncoding.EncodeToString(raw)) },
		"padding in place of the end": func(h http.Header) { h.Set(BindingHeader, one.binding[:42]+"=") },
		"the other alphabet":          func(h http.Header) { h.Set(BindingHeader, base64.RawStdEncoding.EncodeToString(raw)) },
		"an alias of the last character": func(h http.Header) {
			h.Set(BindingHeader, one.binding[:42]+"9")
		},
		"a blank before":      func(h http.Header) { h.Set(BindingHeader, " "+one.binding[:42]) },
		"a blank after":       func(h http.Header) { h.Set(BindingHeader, one.binding[:42]+" ") },
		"a line break inside": func(h http.Header) { h.Set(BindingHeader, one.binding[:21]+"\n"+one.binding[22:]) },
		"a NUL inside":        func(h http.Header) { h.Set(BindingHeader, one.binding[:21]+"\x00"+one.binding[22:]) },
		"in hex":              func(h http.Header) { h.Set(BindingHeader, hex.EncodeToString(raw)) },
		"another binding":     func(h http.Header) { h.Set(BindingHeader, base64.RawURLEncoding.EncodeToString(other)) },
		"under another name":  func(h http.Header) { h.Del(BindingHeader); h.Set("X-CDM-Bindings", one.binding) },
	}
	// The aliases decode to the same bytes when decoding is not strict, and
	// the other alphabet with the other decoder: the test means something.
	if b, err := base64.RawURLEncoding.DecodeString(one.binding[:42] + "9"); err != nil || !bytes.Equal(b, raw) {
		t.Fatalf("the alias does not decode loosely to the binding: %v", err)
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			send := func(method, path string) *httptest.ResponseRecorder {
				req := e.request(one, method, path, nil)
				edit(req.Header)
				return e.send(req)
			}
			e.want(send("GET", "/api/v1/connections"), http.StatusUnauthorized, codeSignInRequired, nil)
			e.want(send("POST", "/api/v1/presence"), http.StatusUnauthorized, codeSignInRequired, nil)
			e.want(send("POST", one.conn+"/open"), http.StatusUnauthorized, codeSignInRequired, nil)
			var st map[string]any
			e.want(send("GET", "/api/v1/state"), http.StatusOK, "", &st)
			if st["signed_in"] != false || len(st["panel"].(map[string]any)) != 0 {
				t.Fatalf("the state: %v", st)
			}
		})
	}
	// The sign-in is untouched: it answers its well-formed binding, and no
	// engine session was opened for it beyond the one its registration
	// opened (panelsignin.go).
	e.want(e.do(one, "GET", "/api/v1/connections", nil), http.StatusOK, "", nil)
	if one.si.Ended() || e.openSessions("app_one") != 1 {
		t.Fatal("a malformed binding changed the sign-in")
	}

	// The decoder passes over a line break: 42 characters and one decode to
	// 31 bytes, which with a zero after them are this binding. Such a value
	// is 43 characters long and names nobody all the same.
	zeroLast := append(bytes.Repeat([]byte{0xff}, panel.BindingSize-1), 0)
	last := e.addWith(zeroLast, "app_last", "https://one.example", 15*time.Minute, time.Hour)
	short := strings.Repeat("_", 41) + "w\n"
	if b, err := base64.RawURLEncoding.Strict().DecodeString(short); err != nil || !bytes.Equal(append(b, 0), zeroLast) {
		t.Fatalf("the value does not decode to the binding's first 31 bytes: %v", err)
	}
	req := e.request(last, "GET", "/api/v1/connections", nil)
	req.Header.Set(BindingHeader, short)
	e.want(e.send(req), http.StatusUnauthorized, codeSignInRequired, nil)
	e.want(e.do(last, "GET", "/api/v1/connections", nil), http.StatusOK, "", nil)
}

// The Host header of a request that names a sign-in must be exactly its
// origin's host and port, and the Origin header of a request that may change
// something exactly its origin; each sign-in has its own. A request that
// names no sign-in may name any host, and is refused for want of a sign-in.
func TestTheHostAndTheOriginAreEachSignInsOwn(t *testing.T) {
	e := newPanelEnv(t)
	one := e.add("app_one", "https://one.example", 15*time.Minute, time.Hour)
	two := e.add("app_two", "https://two.example:8443", 15*time.Minute, time.Hour)
	local := e.add("app_local", "http://127.0.0.1:9000", 15*time.Minute, time.Hour)
	hosts := []struct {
		p    *person
		host string
		ok   bool
	}{
		{one, "one.example", true},
		{one, "one.example:443", false},
		{one, "one.example:80", false},
		{one, "ONE.example", false},
		{one, "one.example.", false},
		{one, "two.example:8443", false},
		{one, "", false},
		{one, "127.0.0.1:" + port, false},
		{two, "two.example:8443", true},
		{two, "two.example", false},
		{two, "two.example:443", false},
		{two, "one.example", false},
		{local, "127.0.0.1:9000", true},
		{local, "127.0.0.1", false},
		{local, "localhost:9000", false},
	}
	for _, c := range hosts {
		for _, path := range []string{"/api/v1/connections", "/api/v1/state", "/"} {
			req := e.request(c.p, "GET", path, nil)
			req.Host = c.host
			rec := e.send(req)
			if c.ok && rec.Code == http.StatusMisdirectedRequest || !c.ok && rec.Code != http.StatusMisdirectedRequest {
				t.Errorf("%s at %q, %s: %d %s", c.p.user, c.host, path, rec.Code, rec.Body.String())
			}
		}
	}
	origins := []struct {
		p      *person
		origin []string
		ok     bool
	}{
		{one, []string{"https://one.example"}, true},
		{one, []string{"http://one.example"}, false},
		{one, []string{"https://one.example:443"}, false},
		{one, []string{"https://two.example:8443"}, false},
		{one, []string{"null"}, false},
		{one, []string{""}, false},
		{one, nil, false},
		{one, []string{"https://one.example", "https://one.example"}, false},
		{two, []string{"https://two.example:8443"}, true},
		{two, []string{"https://two.example"}, false},
		{local, []string{"http://127.0.0.1:9000"}, true},
		{local, []string{"https://127.0.0.1:9000"}, false},
	}
	for _, c := range origins {
		req := e.request(c.p, "POST", "/api/v1/presence", nil)
		req.Header.Del("Origin")
		for _, o := range c.origin {
			req.Header.Add("Origin", o)
		}
		rec := e.send(req)
		if c.ok && rec.Code != http.StatusNoContent || !c.ok && rec.Code != http.StatusForbidden {
			t.Errorf("%s from %q: %d %s", c.p.user, c.origin, rec.Code, rec.Body.String())
		}
	}
	// No binding: any host passes the host check, and the routes that need
	// a sign-in are refused for want of one.
	for _, h := range []string{"one.example", "elsewhere.example:1", "127.0.0.1:" + port} {
		req := e.request(nil, "GET", "/api/v1/connections", nil)
		req.Host = h
		e.want(e.send(req), http.StatusUnauthorized, codeSignInRequired, nil)
		req = e.request(nil, "POST", "/api/v1/presence", nil)
		req.Host = h
		e.want(e.send(req), http.StatusUnauthorized, codeSignInRequired, nil)
	}
}

// A binding that was alive and has ended, and one that never was, get the
// same answers, byte for byte, on every kind of route.
func TestAnEndedBindingIsToldWhatANeverAliveOneIsTold(t *testing.T) {
	e := newPanelEnv(t)
	gone := e.add("app_gone", "https://one.example", 15*time.Minute, time.Hour)
	conn := gone.conn
	e.want(e.do(gone, "POST", conn+"/open", nil), http.StatusOK, "", nil)
	gone.si.End()
	never := &person{binding: base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{7}, panel.BindingSize)),
		host: gone.host, origin: gone.origin}
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/v1/state"},
		{"GET", "/api/v1/connections"},
		{"GET", conn},
		{"POST", conn + "/open"},
		{"POST", "/api/v1/presence"},
		{"POST", "/api/v1/sign-out"},
		{"GET", "/api/v1/no-such-route"},
	} {
		a, b := e.do(gone, c.method, c.path, nil), e.do(never, c.method, c.path, nil)
		if a.Code != b.Code || a.Body.String() != b.Body.String() {
			t.Errorf("%s %s: ended %d %s; never alive %d %s", c.method, c.path, a.Code, a.Body.String(), b.Code, b.Body.String())
		}
	}
}

// The binding is never written to the request log, nor in any answer, its
// head included, whatever the answer.
func TestTheBindingIsNeverLoggedNorEchoed(t *testing.T) {
	e := newPanelEnv(t)
	one := e.add("app_one", "https://one.example", 15*time.Minute, time.Hour)
	e.want(e.do(one, "GET", "/api/v1/state", nil), http.StatusOK, "", nil)
	e.want(e.do(one, "POST", one.conn+"/open", nil), http.StatusOK, "", nil)
	e.want(e.do(one, "GET", "/api/v1/connections/nope", nil), http.StatusNotFound, codeNotFound, nil)
	e.want(e.do(one, "GET", "/api/v1/no-such-route", nil), http.StatusNotFound, codeNotFound, nil)
	req := e.request(one, "GET", "/api/v1/connections", nil)
	req.Host = "elsewhere.example"
	e.want(e.send(req), http.StatusMisdirectedRequest, codeWrongHost, nil)
	req = e.request(one, "POST", "/api/v1/presence", nil)
	req.Header.Set("Origin", "https://elsewhere.example")
	e.want(e.send(req), http.StatusForbidden, codeForbidden, nil)
	req = e.request(one, "GET", "/api/v1/connections", nil)
	req.Header.Set(BindingHeader, one.binding[:42]+"9")
	e.want(e.send(req), http.StatusUnauthorized, codeSignInRequired, nil)
	e.want(e.do(one, "GET", "/", nil), http.StatusOK, "", nil)
	one.si.End()
	e.want(e.do(one, "GET", "/api/v1/connections", nil), http.StatusUnauthorized, codeSignInRequired, nil)

	log := e.log.String()
	if strings.Count(log, "\n") < 9 {
		t.Fatalf("the request log holds fewer lines than requests: %q", log)
	}
	for _, s := range e.secrets {
		if strings.Contains(log, s) {
			t.Fatalf("the request log holds the binding: %q", log)
		}
	}
	// The cleanup's check searches every answer, head and body.
}

// The workspace is made on first use and attached once: many requests racing
// on a new sign-in all end with the one workspace attached to it, and a
// sign-in that has ended gets none, and names nobody.
func TestThePanelWorkspaceIsMadeOnce(t *testing.T) {
	e := newPanelEnv(t)
	m := e.srv.mode.(*panelMode)
	for round := range 20 {
		p := e.add("app_race", "https://one.example", 15*time.Minute, time.Hour, func(r *panel.Registration) {
			r.PanelSession = "ps-race-" + string(rune('a'+round))
		})
		const racers = 32
		got := make([]any, racers)
		var start, done sync.WaitGroup
		start.Add(1)
		for i := range racers {
			done.Add(1)
			go func() {
				defer done.Done()
				req := e.request(p, "GET", "/api/v1/state", nil)
				start.Wait()
				if si := m.find(req); si != nil {
					got[i] = si.workspace()
				}
			}()
		}
		start.Done()
		done.Wait()
		attached := p.si.Attached()
		if attached == nil {
			t.Fatal("no workspace was attached")
		}
		for i, ws := range got {
			if ws != attached {
				t.Fatalf("round %d: racer %d holds %p, the sign-in %p", round, i, ws, attached)
			}
		}
		p.si.End()
	}
	// A sign-in that ends between its lookup and its first use gets no
	// workspace and names nobody.
	p := e.add("app_late", "https://one.example", 15*time.Minute, time.Hour)
	si := m.lookup(e.request(p, "GET", "/", nil))
	if si == nil {
		t.Fatal("the live sign-in was not found")
	}
	si.End()
	if got := m.withWorkspace(si); got != nil {
		t.Fatalf("an ended sign-in was answered: %#v", got)
	}
}

// The connection's name is the one the registration gave, without its
// surrounding blanks; with none given, the driver's display name. The list,
// the connection itself and the open answer show the same.
func TestThePanelConnectionsName(t *testing.T) {
	if panel.MaxNameChars != nameLength {
		t.Fatalf("the registry bounds a name at %d characters, the stand-alone way at %d", panel.MaxNameChars, nameLength)
	}
	e := newPanelEnv(t)
	named := e.add("app_named", "https://one.example", 15*time.Minute, time.Hour, func(r *panel.Registration) {
		r.Name = "  Shop database \t"
	})
	unnamed := e.add("app_unnamed", "https://two.example", 15*time.Minute, time.Hour)
	for p, want := range map[*person]string{named: "Shop database", unnamed: "Stub"} {
		var list []connectionJSON
		e.want(e.do(p, "GET", "/api/v1/connections", nil), http.StatusOK, "", &list)
		var one connectionJSON
		e.want(e.do(p, "GET", p.conn, nil), http.StatusOK, "", &one)
		var opened openJSON
		e.want(e.do(p, "POST", p.conn+"/open", nil), http.StatusOK, "", &opened)
		if len(list) != 1 || list[0].Name != want || one.Name != want || opened.Connection == nil || opened.Connection.Name != want {
			t.Fatalf("%s: listed %+v, got %+v, opened %+v; want the name %q", p.user, list, one, opened.Connection, want)
		}
		if one.Version != 1 || !slices.Equal(one.SecretsSet, []string{"password"}) || one.Driver != coretest.ID {
			t.Fatalf("%s: %+v", p.user, one)
		}
	}
}

// standAloneStateKeys are the keys of the stand-alone way's state answer.
var standAloneStateKeys = []string{"idle_remaining_seconds", "languages", "product", "setup_code_required", "setup_required",
	"signed_in", "version"}

func keysOf(t *testing.T, body []byte) ([]string, map[string]json.RawMessage) {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys, m
}

// The stand-alone way's state answer keeps exactly its keys, before setup,
// signed in and signed out: the panel's way adds nothing to it.
func TestTheStandAloneStateAnswerKeepsItsKeys(t *testing.T) {
	e := newEnv(t, nil)
	check := func(when string) {
		rec := e.do("GET", "/api/v1/state", nil)
		e.want(rec, http.StatusOK, "", nil)
		if keys, _ := keysOf(t, rec.Body.Bytes()); !slices.Equal(keys, standAloneStateKeys) {
			t.Fatalf("%s, the state answer's keys: %v", when, keys)
		}
	}
	check("before setup")
	e.setUp()
	check("signed in")
	e.want(e.do("POST", "/api/v1/sign-out", nil), http.StatusNoContent, "", nil)
	check("signed out")
}

// The panel's way's state answer: the stand-alone way's keys and "panel",
// which holds the return link, the sign-in's language, its databases and its
// number of connections (the registration's, 1 when it gave none) for a
// request that names a live sign-in, and nothing for any other.
func TestThePanelWaysStateAnswer(t *testing.T) {
	e := newPanelEnv(t)
	one := e.add("app_one", "https://one.example", 15*time.Minute, time.Hour, func(r *panel.Registration) {
		r.Language = "tr"
		r.Databases = []string{"shop", "blog"}
		r.Connections = 2
	})
	bare := e.add("app_bare", "https://two.example", 15*time.Minute, time.Hour)
	want := append(slices.Clone(standAloneStateKeys), "panel")
	slices.Sort(want)

	rec := e.do(one, "GET", "/api/v1/state", nil)
	e.want(rec, http.StatusOK, "", nil)
	keys, m := keysOf(t, rec.Body.Bytes())
	if !slices.Equal(keys, want) {
		t.Fatalf("the keys: %v", keys)
	}
	if got := string(m["panel"]); got != `{"return_link":"https://panel.example/sites/app_one","language":"tr","databases":["shop","blog"],"connections":2}` {
		t.Fatalf("panel: %s", got)
	}
	if string(m["languages"]) != `["en","tr"]` || string(m["signed_in"]) != "true" || string(m["setup_required"]) != "false" {
		t.Fatalf("the state: %s", rec.Body.String())
	}
	rec = e.do(bare, "GET", "/api/v1/state", nil)
	_, m = keysOf(t, rec.Body.Bytes())
	if got := string(m["panel"]); got != `{"return_link":"https://panel.example/sites/app_bare","language":"en","databases":["shop"],"connections":1}` {
		t.Fatalf("panel with the default number of connections: %s", got)
	}

	// Without a live sign-in: an empty object, the rest as signed out.
	one.si.End()
	for _, p := range []*person{one, nil} {
		rec := e.do(p, "GET", "/api/v1/state", nil)
		e.want(rec, http.StatusOK, "", nil)
		keys, m := keysOf(t, rec.Body.Bytes())
		if !slices.Equal(keys, want) || string(m["panel"]) != "{}" || string(m["signed_in"]) != "false" ||
			string(m["idle_remaining_seconds"]) != "0" || string(m["setup_code_required"]) != "false" {
			t.Fatalf("the state without a live sign-in: %s", rec.Body.String())
		}
	}
}

// Everything a sign-in may do through the shared routes works in the panel's
// way: what the program can do, its connection, opening it, browsing,
// structure, reading, counting, the activity, consoles, the presence report,
// and closing.
func TestEverySharedRouteWorksInThePanelWay(t *testing.T) {
	e := newPanelEnv(t)
	p := e.add("app_one", "https://one.example", 15*time.Minute, time.Hour)
	t1 := refJSON{Path: []string{"app"}, Kind: "table", Name: "t"}
	calls := []struct {
		method, path string
		body         any
		status       int
	}{
		{"GET", "/api/v1/drivers", nil, http.StatusOK},
		{"GET", "/api/v1/texts/tr", nil, http.StatusOK},
		{"GET", "/api/v1/connections", nil, http.StatusOK},
		{"GET", p.conn, nil, http.StatusOK},
		{"POST", p.conn + "/open", nil, http.StatusOK},
		{"POST", p.conn + "/list", map[string]any{"path": []string{}}, http.StatusOK},
		{"POST", p.conn + "/list", map[string]any{"path": []string{"app"}, "open_only": true}, http.StatusOK},
		{"POST", p.conn + "/kinds", map[string]any{"path": []string{"app"}}, http.StatusOK},
		{"POST", p.conn + "/outline", t1, http.StatusOK},
		{"POST", p.conn + "/facts", t1, http.StatusOK},
		{"POST", p.conn + "/section", map[string]any{"object": t1, "section": "structure.indexes"}, http.StatusOK},
		{"POST", p.conn + "/describe", t1, http.StatusOK},
		{"POST", p.conn + "/read", map[string]any{"relation": t1}, http.StatusOK},
		{"POST", p.conn + "/count", map[string]any{"relation": t1}, http.StatusOK},
		{"GET", p.conn + "/activity", nil, http.StatusOK},
		{"POST", p.conn + "/activity/stop", map[string]string{"id": "nope"}, http.StatusUnprocessableEntity},
		{"POST", "/api/v1/presence", nil, http.StatusNoContent},
	}
	for _, c := range calls {
		if rec := e.do(p, c.method, c.path, c.body); rec.Code != c.status {
			t.Errorf("%s %s: %d %s", c.method, c.path, rec.Code, rec.Body.String())
		}
	}
	var read readJSON
	e.want(e.do(p, "POST", p.conn+"/read", map[string]any{"relation": t1}), http.StatusOK, "", &read)
	if len(read.Rows) != 3 {
		t.Fatalf("%d rows read", len(read.Rows))
	}
	console := e.console(p)
	e.want(e.do(p, "POST", console+"/run", map[string]string{"script": "select 1"}), http.StatusOK, "", nil)
	e.want(e.do(p, "GET", console, nil), http.StatusOK, "", nil)
	e.want(e.do(p, "POST", console+"/stop", nil), http.StatusNoContent, "", nil)
	e.want(e.do(p, "DELETE", console, nil), http.StatusNoContent, "", nil)
	e.want(e.do(p, "POST", p.conn+"/close", nil), http.StatusNoContent, "", nil)
	if n := e.openSessions("app_one"); n != 0 {
		t.Fatalf("close left %d engine sessions open", n)
	}
	e.want(e.do(p, "POST", "/api/v1/connections/nope/close", nil), http.StatusNotFound, codeNotFound, nil)
	if len(e.drv.Sessions()) != 1 {
		t.Fatalf("%d sign-ins to the engine", len(e.drv.Sessions()))
	}
}

// New runs the way it is given, and refuses at start to be given both ways,
// or none, with drivers or without.
func TestNewTakesExactlyOneWay(t *testing.T) {
	drvs := new(engine.Registry)
	reg, err := panel.New(panel.Options{Drivers: drvs})
	if err != nil {
		t.Fatal(err)
	}
	alone := newEnv(t, nil)
	panics := func(what string, o Options) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Errorf("%s: New did not refuse", what)
			}
		}()
		New(o)
	}
	panics("both ways", Options{Registry: drvs, Auth: alone.auth, Panel: reg, Port: port})
	panics("both ways, without drivers", Options{Auth: alone.auth, Panel: reg, Port: port})
	panics("no way", Options{Registry: drvs, Port: port})
	panics("no way, without drivers", Options{Port: port})
	if _, ok := New(Options{Registry: drvs, Panel: reg, Port: port}).mode.(*panelMode); !ok {
		t.Error("the panel's registry did not give the panel's way")
	}
	if _, ok := New(Options{Registry: drvs, Auth: alone.auth, Port: port}).mode.(*standaloneMode); !ok {
		t.Error("the stand-alone sign-in did not give the stand-alone way")
	}
}

// EndSignins ends the stand-alone way's sign-in too.
func TestEndSigninsEndsTheStandAloneSignIn(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	e.want(e.do("POST", "/api/v1/connections/"+id+"/open", nil), http.StatusOK, "", nil)
	e.srv.EndSignins()
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusUnauthorized, codeSignInRequired, nil)
	e.waitAllClosed("after EndSignins")
}
