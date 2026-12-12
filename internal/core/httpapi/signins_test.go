package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// This file proves the seam between the server and the way the program runs
// (signins) with a second way that lives only here: sign-ins that something
// outside the requests registers and ends, any number alive at once, each
// named by a header, each with its own workspace, its own idle and life
// limits, its own origin and one connection of its own, and none of the
// stand-alone way's routes.

// signInHeader names a request's sign-in in headerWay.
const signInHeader = "X-Test-Sign-In"

// headerWay is the second way of running.
type headerWay struct {
	s   *Server
	now func() time.Time

	mu   sync.Mutex
	live map[string]*headerSignin
	// made holds every sign-in ever registered, ended ones included: a
	// name's host and origin stay its own, so that a request of an ended
	// sign-in passes the host and origin checks and is told to sign in.
	made map[string]*headerSignin
}

// headerSignin is one of its sign-ins.
type headerSignin struct {
	way    *headerWay
	origin string
	host   string
	conn   connectionJSON
	idle   time.Duration
	life   time.Duration

	// Guarded by way.mu. ws is nil once the sign-in has ended.
	started time.Time
	last    time.Time
	ws      *work.Workspace
}

// add registers a sign-in, as the program that runs this way would from
// outside the requests: name is what its requests carry in signInHeader, host
// the one host it is reached at (over https), user the database user of its one
// connection.
func (h *headerWay) add(name, host, user string, idle, life time.Duration) *headerSignin {
	values := map[string]string{"via": "network", "host": "db", "port": "5432", "user": user}
	si := &headerSignin{way: h, origin: "https://" + host, host: host, idle: idle, life: life,
		conn: connectionJSON{ID: "conn-" + name, Name: name, Version: 1, Driver: coretest.ID, Values: values, SecretsSet: []string{"password"}}}
	target := engine.Target{Driver: coretest.ID, Values: values}
	si.ws = h.s.newWork(func(id string) (engine.Target, engine.Secrets, any, error) {
		if id != si.conn.ID {
			return engine.Target{}, nil, nil, work.ErrUnknownConnection
		}
		return target, engine.Secrets{"password": engine.NewSecret(coretest.Password)}, si.conn, nil
	}, engine.OpenOptions{})
	h.mu.Lock()
	si.started, si.last = h.now(), h.now()
	h.live[name] = si
	h.made[name] = si
	h.mu.Unlock()
	return si
}

// end ends a sign-in from outside the requests.
func (h *headerWay) end(name string) {
	h.mu.Lock()
	si := h.live[name]
	delete(h.live, name)
	ws := si.ws
	si.ws = nil
	h.mu.Unlock()
	_ = ws.Close()
}

// over reports whether si is past one of its limits. h.mu is held.
func (si *headerSignin) over(now time.Time) bool {
	return now.Sub(si.last) >= si.idle || now.Sub(si.started) >= si.life
}

func (h *headerWay) routes(string) {}

func (h *headerWay) ready() error { return nil }

// named returns the name the request carries and the sign-in of that name in
// from (live or made), past its limits or not. h.mu is held.
func named(r *http.Request, from map[string]*headerSignin) (string, *headerSignin) {
	names := r.Header.Values(signInHeader)
	if len(names) != 1 {
		return "", nil
	}
	return names[0], from[names[0]]
}

func (h *headerWay) find(r *http.Request) signin {
	h.mu.Lock()
	name, si := named(r, h.live)
	if si == nil {
		h.mu.Unlock()
		return nil
	}
	if si.over(h.now()) {
		delete(h.live, name)
		ws := si.ws
		si.ws = nil
		h.mu.Unlock()
		_ = ws.Close()
		return nil
	}
	h.mu.Unlock()
	return si
}

func (h *headerWay) sweep() []*work.Workspace {
	var ended, alive []*work.Workspace
	h.mu.Lock()
	for name, si := range h.live {
		if si.over(h.now()) {
			delete(h.live, name)
			ended = append(ended, si.ws)
			si.ws = nil
			continue
		}
		alive = append(alive, si.ws)
	}
	h.mu.Unlock()
	for _, ws := range ended {
		_ = ws.Close()
	}
	return alive
}

func (h *headerWay) setupState(*http.Request) (bool, bool) { return false, false }

// checkHost holds a request that names a sign-in to that sign-in's one host;
// one that names none may name any, and is refused for want of a sign-in (or,
// when it may change something, for want of an origin).
func (h *headerWay) checkHost(r *http.Request) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, si := named(r, h.made); si != nil && r.Host != si.host {
		return &hostError{"this sign-in answers only at " + si.origin}
	}
	return nil
}

func (h *headerWay) origin(r *http.Request) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, si := named(r, h.made); si != nil {
		return si.origin
	}
	return ""
}

func (si *headerSignin) workspace() *work.Workspace {
	si.way.mu.Lock()
	defer si.way.mu.Unlock()
	return si.ws
}

func (si *headerSignin) touch() {
	si.way.mu.Lock()
	defer si.way.mu.Unlock()
	if si.ws != nil {
		si.last = si.way.now()
	}
}

func (si *headerSignin) remaining() time.Duration {
	si.way.mu.Lock()
	defer si.way.mu.Unlock()
	if si.ws == nil {
		return 0
	}
	now := si.way.now()
	left := min(si.idle-now.Sub(si.last), si.life-now.Sub(si.started))
	return max(left, 0)
}

func (si *headerSignin) connections() []connectionJSON { return []connectionJSON{si.conn} }

func (si *headerSignin) connection(id string) (connectionJSON, error) {
	if id != si.conn.ID {
		return connectionJSON{}, work.ErrUnknownConnection
	}
	return si.conn, nil
}

// headerEnv is a server run the second way, with the stub driver and a clock
// the test moves.
type headerEnv struct {
	t     *testing.T
	srv   *Server
	way   *headerWay
	clock *coretest.Clock
	drv   coretest.Driver
}

func newHeaderEnv(t *testing.T) *headerEnv {
	t.Helper()
	reg := new(engine.Registry)
	drv := coretest.New()
	if err := reg.Register(drv); err != nil {
		t.Fatal(err)
	}
	clock := coretest.NewClock()
	way := &headerWay{now: clock.Now, live: map[string]*headerSignin{}, made: map[string]*headerSignin{}}
	srv := newServer(Options{Registry: reg, Port: port, Now: clock.Now, ConsoleIdle: 2 * time.Minute},
		func(s *Server) signins { way.s = s; return way })
	e := &headerEnv{t: t, srv: srv, way: way, clock: clock, drv: drv}
	t.Cleanup(func() {
		way.mu.Lock()
		names := make([]string, 0, len(way.live))
		for name := range way.live {
			names = append(names, name)
		}
		way.mu.Unlock()
		for _, name := range names {
			way.end(name)
		}
		srv.Close()
	})
	return e
}

// do sends a request as a page of the sign-in name would through the program
// that runs this way: at the sign-in's host, with its origin, naming it in the
// header. An empty name sends no header, at the host of the sign-in "one".
func (e *headerEnv) do(name, method, path string, body any) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.doAt(name, "", method, path, body)
}

// doAt is do with the Host header (and the Origin) set to host, when not "".
func (e *headerEnv) doAt(name, host, method, path string, body any) *httptest.ResponseRecorder {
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
	if host == "" {
		host = name + ".example"
		if name == "" {
			host = "one.example"
		}
	}
	req.Host = host
	if name != "" {
		req.Header.Set(signInHeader, name)
	}
	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CDM-Request", "1")
		req.Header.Set("Origin", "https://"+host)
	}
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, req)
	return rec
}

func (e *headerEnv) want(rec *httptest.ResponseRecorder, status int, code string, out any) {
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

// console opens a console on the sign-in's one connection and returns its path.
func (e *headerEnv) console(name string) string {
	e.t.Helper()
	conn := "/api/v1/connections/conn-" + name
	var out newConsoleJSON
	e.want(e.do(name, "POST", conn+"/consoles", map[string]any{"path": []string{"app"}}), http.StatusCreated, "", &out)
	return conn + "/consoles/" + out.Console
}

// openSessions counts the stub's engine sessions still open for a database
// user.
func (e *headerEnv) openSessions(user string) int {
	n := 0
	for _, s := range e.drv.Sessions() {
		if !s.IsClosed() && s.Target().Values["user"] == user {
			n++
		}
	}
	return n
}

// Two sign-ins at once, each named by its header: each sees its own one
// connection and opens it as its own database user, neither reaches the
// other's connection or console, each has its own idle limit and its own
// origin, and the one that passes its idle limit ends while the other keeps
// working.
func TestASecondWayHoldsTwoSignInsApart(t *testing.T) {
	e := newHeaderEnv(t)
	e.way.add("one", "one.example", "app_one", 15*time.Minute, time.Hour)
	e.way.add("two", "two.example", "app_two", 5*time.Minute, 30*time.Minute)

	for _, name := range []string{"one", "two"} {
		var list []connectionJSON
		e.want(e.do(name, "GET", "/api/v1/connections", nil), http.StatusOK, "", &list)
		if len(list) != 1 || list[0].ID != "conn-"+name {
			t.Fatalf("%s lists %+v", name, list)
		}
		var opened openJSON
		e.want(e.do(name, "POST", "/api/v1/connections/conn-"+name+"/open", nil), http.StatusOK, "", &opened)
		if opened.Server.User != "app_"+name || opened.Connection == nil || opened.Connection.ID != "conn-"+name {
			t.Fatalf("%s opened %+v", name, opened)
		}
	}
	consoleOne := e.console("one")
	e.want(e.do("one", "POST", consoleOne+"/run", map[string]string{"script": "select 1"}), http.StatusOK, "", nil)

	// The other's connection and console are unknown to each.
	e.want(e.do("two", "GET", "/api/v1/connections/conn-one", nil), http.StatusNotFound, codeNotFound, nil)
	e.want(e.do("two", "POST", "/api/v1/connections/conn-one/open", nil), http.StatusNotFound, codeNotFound, nil)
	e.want(e.do("two", "POST", "/api/v1/connections/conn-one/list", map[string]any{"path": []string{}, "open_only": true}),
		http.StatusNotFound, codeNotFound, nil)
	e.want(e.do("two", "GET", consoleOne, nil), http.StatusNotFound, codeNotFound, nil)
	e.want(e.do("two", "POST", consoleOne+"/run", map[string]string{"script": "select 1"}), http.StatusNotFound, codeNotFound, nil)
	if e.openSessions("app_one") != 1 || e.openSessions("app_two") != 1 {
		t.Fatalf("engine sessions: %d for one, %d for two", e.openSessions("app_one"), e.openSessions("app_two"))
	}

	// Each sign-in's own limits, in its own state answer.
	for name, idle := range map[string]int{"one": 900, "two": 300} {
		var st stateJSON
		e.want(e.do(name, "GET", "/api/v1/state", nil), http.StatusOK, "", &st)
		if !st.SignedIn || st.IdleRemaining != idle || st.SetupRequired || st.SetupCodeRequired {
			t.Fatalf("%s's state: %+v", name, st)
		}
	}
	var st stateJSON
	e.want(e.do("", "GET", "/api/v1/state", nil), http.StatusOK, "", &st)
	if st.SignedIn || st.IdleRemaining != 0 {
		t.Fatalf("the state without a sign-in: %+v", st)
	}
	e.want(e.do("", "GET", "/api/v1/connections", nil), http.StatusUnauthorized, codeSignInRequired, nil)

	// Each sign-in's own origin: one's requests at two's host, or with the
	// origin the stand-alone way would want, are refused.
	e.want(e.doAt("one", "two.example", "GET", "/api/v1/connections", nil), http.StatusMisdirectedRequest, codeWrongHost, nil)
	req := httptest.NewRequest("POST", "/api/v1/presence", nil)
	req.Host = "one.example"
	req.Header.Set(signInHeader, "one")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CDM-Request", "1")
	req.Header.Set("Origin", "http://one.example")
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, req)
	e.want(rec, http.StatusForbidden, codeForbidden, nil)

	// The presence report extends its own sign-in only.
	e.clock.Add(4 * time.Minute)
	e.want(e.do("two", "POST", "/api/v1/presence", nil), http.StatusNoContent, "", nil)
	e.want(e.do("two", "GET", "/api/v1/state", nil), http.StatusOK, "", &st)
	if st.IdleRemaining != 300 {
		t.Fatalf("two after its presence report: %d seconds left", st.IdleRemaining)
	}
	e.want(e.do("one", "GET", "/api/v1/state", nil), http.StatusOK, "", &st)
	if st.IdleRemaining != 660 {
		t.Fatalf("one after two's presence report: %d seconds left", st.IdleRemaining)
	}

	// Two passes its idle limit and ends; one goes on.
	e.clock.Add(5 * time.Minute)
	e.want(e.do("two", "GET", "/api/v1/connections", nil), http.StatusUnauthorized, codeSignInRequired, nil)
	if n := e.openSessions("app_two"); n != 0 {
		t.Fatalf("two ended with %d engine sessions open", n)
	}
	e.want(e.do("one", "POST", "/api/v1/presence", nil), http.StatusNoContent, "", nil)
	consoleOne = e.console("one")
	e.want(e.do("one", "POST", consoleOne+"/run", map[string]string{"script": "select 1"}), http.StatusOK, "", nil)
	if e.openSessions("app_one") != 1 {
		t.Fatal("one's engine session did not stay open")
	}
}

// A sign-in's longest life ends it, however often the person is present.
func TestASecondWaysSignInEndsAtItsLongestLife(t *testing.T) {
	e := newHeaderEnv(t)
	e.way.add("one", "one.example", "app_one", 15*time.Minute, 20*time.Minute)
	e.clock.Add(10 * time.Minute)
	e.want(e.do("one", "POST", "/api/v1/presence", nil), http.StatusNoContent, "", nil)
	var st stateJSON
	e.want(e.do("one", "GET", "/api/v1/state", nil), http.StatusOK, "", &st)
	if st.IdleRemaining != 600 {
		t.Fatalf("ten minutes before the end of its life: %d seconds left", st.IdleRemaining)
	}
	e.clock.Add(10 * time.Minute)
	e.want(e.do("one", "GET", "/api/v1/connections", nil), http.StatusUnauthorized, codeSignInRequired, nil)
}

// A sign-in ended from outside the requests answers nothing more, and its open
// work is closed; another sign-in alive beside it keeps working.
func TestASecondWaysSignInEndedFromOutsideLeavesTheOtherAlone(t *testing.T) {
	e := newHeaderEnv(t)
	e.way.add("one", "one.example", "app_one", 15*time.Minute, time.Hour)
	e.way.add("two", "two.example", "app_two", 15*time.Minute, time.Hour)
	consoleOne, consoleTwo := e.console("one"), e.console("two")

	e.way.end("one")
	e.want(e.do("one", "GET", "/api/v1/connections", nil), http.StatusUnauthorized, codeSignInRequired, nil)
	e.want(e.do("one", "POST", consoleOne+"/run", map[string]string{"script": "select 1"}), http.StatusUnauthorized, codeSignInRequired, nil)
	var st stateJSON
	e.want(e.do("one", "GET", "/api/v1/state", nil), http.StatusOK, "", &st)
	if st.SignedIn {
		t.Fatal("the ended sign-in is still signed in")
	}
	if n := e.openSessions("app_one"); n != 0 {
		t.Fatalf("one ended with %d engine sessions open", n)
	}
	e.want(e.do("two", "POST", consoleTwo+"/run", map[string]string{"script": "select 1"}), http.StatusOK, "", nil)
	e.want(e.do("two", "GET", "/api/v1/connections", nil), http.StatusOK, "", nil)
}

// The sweep ends a sign-in past its limit with no request, and closes the idle
// consoles of every sign-in still alive.
func TestASecondWaysSweepReachesEverySignIn(t *testing.T) {
	e := newHeaderEnv(t)
	e.way.add("one", "one.example", "app_one", 15*time.Minute, time.Hour)
	e.way.add("two", "two.example", "app_two", 15*time.Minute, time.Hour)
	e.way.add("three", "three.example", "app_three", 2*time.Minute, time.Hour)
	for _, name := range []string{"one", "two", "three"} {
		e.console(name)
	}
	if n := e.drv.OpenConsoles(); n != 3 {
		t.Fatalf("%d consoles open", n)
	}
	// The consoles' idle limit is 2 minutes here, and three's sign-in's.
	e.clock.Add(3 * time.Minute)
	e.srv.Sweep()
	if n := e.openSessions("app_three"); n != 0 {
		t.Fatalf("the sweep left three's %d engine sessions open", n)
	}
	if n := e.drv.OpenConsoles(); n != 0 {
		t.Fatalf("the sweep left %d idle consoles open", n)
	}
	if e.openSessions("app_one") != 1 || e.openSessions("app_two") != 1 {
		t.Fatal("the sweep closed a sign-in that is alive")
	}
}

// The routes only the stand-alone way has do not exist in the second way: each
// is answered exactly as a route that does not exist is, with or without a
// sign-in (without one, a request that may change something carries no origin
// this way accepts, and both are refused for that).
func TestASecondWayHasNoneOfTheStandAloneRoutes(t *testing.T) {
	e := newHeaderEnv(t)
	e.way.add("one", "one.example", "app_one", 15*time.Minute, time.Hour)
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
		{"POST", "/api/v1/connections", connection},
		{"POST", "/api/v1/connections/test", connection},
		{"PUT", "/api/v1/connections/conn-one", connection},
		{"DELETE", "/api/v1/connections/conn-one", nil},
	}
	// In the stand-alone way each of them is a route of its own.
	alone := newEnv(t, nil)
	alone.setUp()
	for _, c := range routes {
		got := alone.do(c.method, c.path, c.body)
		unknown := alone.do(c.method, "/api/v1/no-such-route", c.body)
		if got.Code == unknown.Code && got.Body.String() == unknown.Body.String() {
			t.Errorf("stand-alone, %s %s is answered as an unknown route: %d %s", c.method, c.path, got.Code, got.Body.String())
		}
	}
	for _, c := range routes {
		for _, name := range []string{"one", ""} {
			got := e.do(name, c.method, c.path, c.body)
			unknown := e.do(name, c.method, "/api/v1/no-such-route", c.body)
			if name != "" && got.Code != http.StatusNotFound || got.Code != unknown.Code || got.Body.String() != unknown.Body.String() ||
				got.Header().Get("Content-Type") != unknown.Header().Get("Content-Type") {
				t.Errorf("%s %s (sign-in %q): %d %s; an unknown route: %d %s", c.method, c.path, name,
					got.Code, got.Body.String(), unknown.Code, unknown.Body.String())
			}
		}
	}
	// The connection is still there, as it was.
	var list []connectionJSON
	e.want(e.do("one", "GET", "/api/v1/connections", nil), http.StatusOK, "", &list)
	if len(list) != 1 || list[0].ID != "conn-one" || list[0].Name != "one" {
		t.Fatalf("the connections: %+v", list)
	}
}
