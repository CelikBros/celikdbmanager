package httpapi

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
)

// accountCheck stands for the system's answer to who made a connection: it
// answers own, and keeps what it was asked.
type accountCheck struct {
	mu    sync.Mutex
	own   bool
	asked []netip.AddrPort
}

func (a *accountCheck) check(peer, local netip.AddrPort) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked = append(a.asked, peer, local)
	return a.own
}

func (a *accountCheck) calls() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.asked) / 2
}

// newLocalEnv is newEnv with a server that may take a setup without the code
// (Options.SameAccount set), answering to hosts (the default ones when nil).
func newLocalEnv(t *testing.T, account *accountCheck, hosts []string) *env {
	t.Helper()
	e := newEnv(t, nil)
	old := e.srv
	e.srv = New(Options{Registry: old.reg, Auth: e.auth, Port: port, Hosts: hosts, RequestLog: e.log, Now: e.clock.Now,
		SameAccount: account.check})
	e.log.settle = e.srv.log.settle
	t.Cleanup(func() {
		// Before newEnv's own end, which closes the server it made.
		e.srv.Close()
		e.srv = old
		e.log.settle = old.log.settle
	})
	return e
}

// fromHere makes a request come over a loopback connection: from peer to the
// program's port at local (both "" for 127.0.0.1).
func fromHere(req *http.Request, peer, local string) *http.Request {
	if peer == "" {
		peer = "127.0.0.1:50123"
	}
	if local == "" {
		local = "127.0.0.1:" + port
	}
	req.RemoteAddr = peer
	addr := net.TCPAddrFromAddrPort(netip.MustParseAddrPort(local))
	return req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey, addr))
}

// codeRequired asks the state for a request and returns its
// setup_code_required.
func (e *env) codeRequired(req *http.Request) bool {
	e.t.Helper()
	var st stateJSON
	e.want(e.send(req), http.StatusOK, "", &st)
	if !st.SetupRequired && st.SetupCodeRequired {
		e.t.Fatalf("a code is said to be needed after setup: %+v", st)
	}
	return st.SetupCodeRequired
}

// setupBodyWithout is a setup without the code.
var setupBodyWithout = map[string]string{"password": adminPassword}

// What makes a request other than plainly local, each alone, applied to a
// plainly local request (see the setup rule in setup.go).
var notPlainlyLocal = map[string]func(*http.Request) *http.Request{
	"a peer on another computer": func(r *http.Request) *http.Request {
		r.RemoteAddr = "192.0.2.1:50123"
		return r
	},
	"a peer address that does not read": func(r *http.Request) *http.Request {
		r.RemoteAddr = "somewhere"
		return r
	},
	"no address of the program's own end": func(r *http.Request) *http.Request {
		return r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, nil))
	},
	"the program's own end not on loopback": func(r *http.Request) *http.Request {
		return fromHere(r, "", "192.0.2.10:"+port)
	},
	"the program's own end at another port": func(r *http.Request) *http.Request {
		return fromHere(r, "", "127.0.0.1:9999")
	},
	"a Host the program answers to that is not loopback": func(r *http.Request) *http.Request {
		r.Host = "tool.internal:" + port
		r.Header.Set("Origin", "http://"+r.Host)
		return r
	},
}

// The headers proxies and tunnels add, each alone, in the case they are sent
// in; the last ones are matched by a part of their name.
var proxyHeaders = []string{
	"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-IP", "Via",
	"X-Forwarded-Port", "X-Forwarded-Server", "X-Forwarded-Ssl", "X-Original-Forwarded-For",
	"CDN-Loop", "X-Client-IP", "True-Client-IP", "X-Cluster-Client-IP", "X-Original-URL", "X-Original-Host",
	"X-Host", "X-Url-Scheme", "X-Scheme", "Front-End-Https", "X-Request-Id", "Traceparent",
	"x-forwarded-for", "Vendor-Connecting-IP", "X-Vendor-ClientIP", "X-ProxyUser-Ip",
}

func TestTheStateSaysWhetherThisRequestNeedsTheCode(t *testing.T) {
	account := &accountCheck{own: true}
	e := newLocalEnv(t, account, []string{"127.0.0.1", "::1", "localhost", "tool.internal"})

	// Plainly local, by every loopback name and address it answers to.
	for _, c := range []struct{ host, peer, local string }{
		{"127.0.0.1:" + port, "", ""},
		{"localhost:" + port, "", ""},
		{"LocalHost:" + port, "", ""},
		{"[::1]:" + port, "[::1]:50123", "[::1]:" + port},
		{"localhost:" + port, "[::1]:50123", "[::1]:" + port},
		// Anywhere in 127.0.0.0/8 is this computer.
		{"127.0.0.1:" + port, "127.0.0.2:50123", ""},
		// An IPv4-mapped peer is the IPv4 one.
		{"127.0.0.1:" + port, "[::ffff:127.0.0.1]:50123", ""},
	} {
		req := fromHere(e.request("GET", "/api/v1/state", nil), c.peer, c.local)
		req.Host = c.host
		before := account.calls()
		if e.codeRequired(req) {
			t.Fatalf("%+v: a plainly local request is told to send the code", c)
		}
		if account.calls() != before+1 {
			t.Fatalf("%+v: the account was not asked", c)
		}
	}
	// The account is asked with the connection's two ends, as the program
	// holds them.
	account.mu.Lock()
	peer, local := account.asked[0], account.asked[1]
	account.mu.Unlock()
	if peer != netip.MustParseAddrPort("127.0.0.1:50123") || local != netip.MustParseAddrPort("127.0.0.1:"+port) {
		t.Fatalf("the account was asked about %v to %v", peer, local)
	}

	// Each thing that makes it other than plainly local, alone, needs the
	// code; the account is asked only once all the rest holds.
	for name, change := range notPlainlyLocal {
		before := account.calls()
		if !e.codeRequired(change(fromHere(e.request("GET", "/api/v1/state", nil), "", ""))) {
			t.Fatalf("%s: no code needed", name)
		}
		if account.calls() != before {
			t.Fatalf("%s: the account was asked", name)
		}
	}
	for _, h := range proxyHeaders {
		req := fromHere(e.request("GET", "/api/v1/state", nil), "", "")
		req.Header[h] = []string{"192.0.2.7"}
		if !e.codeRequired(req) {
			t.Fatalf("%s: no code needed", h)
		}
	}
	// Another account made the connection.
	account.own = false
	if !e.codeRequired(fromHere(e.request("GET", "/api/v1/state", nil), "", "")) {
		t.Fatal("another account: no code needed")
	}
	account.own = true

	// Set up, nothing is needed and nothing is asked.
	e.want(e.send(fromHere(e.request("POST", "/api/v1/setup", setupBodyWithout), "", "")), http.StatusNoContent, "", nil)
	before := account.calls()
	for _, req := range []*http.Request{
		fromHere(e.request("GET", "/api/v1/state", nil), "", ""),
		e.request("GET", "/api/v1/state", nil),
	} {
		if e.codeRequired(req) {
			t.Fatal("a code is needed after setup")
		}
	}
	if account.calls() != before {
		t.Fatal("the account was asked after setup")
	}
}

// A program whose server is given no way to tell the account (it may be
// reached from another computer, or the system cannot tell) always needs the
// code, for a request that is plainly local by everything else too.
func TestWithoutTheAccountCheckSetupAlwaysNeedsTheCode(t *testing.T) {
	e := newEnv(t, nil)
	if !e.codeRequired(fromHere(e.request("GET", "/api/v1/state", nil), "", "")) {
		t.Fatal("no code needed without the account check")
	}
	e.want(e.send(fromHere(e.request("POST", "/api/v1/setup", setupBodyWithout), "", "")), http.StatusForbidden, codeWrongSetupCode, nil)
	e.want(e.send(fromHere(e.request("POST", "/api/v1/setup", map[string]string{"setup_code": e.setupCode, "password": adminPassword}), "", "")),
		http.StatusNoContent, "", nil)
}

// The Host must carry the program's port written out: a Host without one names
// the scheme's default port, which allowedHost takes when the program listens
// on it, and setup without the code does not.
func TestAHostWithoutItsPortNeedsTheCode(t *testing.T) {
	account := &accountCheck{own: true}
	e := newEnv(t, nil)
	srv := New(Options{Registry: e.srv.reg, Auth: e.auth, Port: "80", SameAccount: account.check})
	defer srv.Close()
	ask := func(host string) bool {
		req := httptest.NewRequest("GET", "/api/v1/state", nil)
		req.Host = host
		req = fromHere(req, "", "127.0.0.1:80")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", host, rec.Code, rec.Body.String())
		}
		return strings.Contains(rec.Body.String(), `"setup_code_required":true`)
	}
	if ask("127.0.0.1:80") {
		t.Fatal("the port written out: a code is needed")
	}
	if !ask("127.0.0.1") {
		t.Fatal("the port left out: no code needed")
	}
}

func TestASetupFromHereNeedsNoCode(t *testing.T) {
	account := &accountCheck{own: true}
	e := newLocalEnv(t, account, nil)
	// The password's rules hold.
	e.want(e.send(fromHere(e.request("POST", "/api/v1/setup", map[string]string{"password": "short pass"}), "", "")),
		http.StatusUnprocessableEntity, codePasswordTooShort, nil)
	e.want(e.send(fromHere(e.request("POST", "/api/v1/setup", map[string]string{"password": strings.Repeat("x", 1025)}), "", "")),
		http.StatusUnprocessableEntity, codePasswordTooLong, nil)
	// An empty code is no code.
	e.want(e.send(fromHere(e.request("POST", "/api/v1/setup", map[string]string{"setup_code": "", "password": adminPassword}), "", "")),
		http.StatusNoContent, "", nil)
	if e.cookie == "" || e.pageKey == "" {
		t.Fatal("setup without the code did not sign in")
	}
	e.want(e.do("GET", "/api/v1/drivers", nil), http.StatusOK, "", nil)
	// A second setup is refused, by either way.
	e.cookie, e.pageKey = "", ""
	e.want(e.send(fromHere(e.request("POST", "/api/v1/setup", setupBodyWithout), "", "")), http.StatusConflict, codeAlreadySetUp, nil)
	e.want(e.send(fromHere(e.request("POST", "/api/v1/setup", map[string]string{"setup_code": e.setupCode, "password": "another long password"}), "", "")),
		http.StatusConflict, codeAlreadySetUp, nil)
	e.want(e.do("POST", "/api/v1/setup", map[string]string{"setup_code": e.setupCode, "password": "another long password"}),
		http.StatusConflict, codeAlreadySetUp, nil)
	e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": adminPassword}), http.StatusNoContent, "", nil)
}

// A code sent on a plainly local request is checked as anywhere else: the
// right one is taken, and a wrong one is refused, not passed over.
func TestACodeSentFromHereIsChecked(t *testing.T) {
	account := &accountCheck{own: true}
	e := newLocalEnv(t, account, nil)
	for _, wrong := range []string{"22222-22222-22222-22222", e.setupCode[1:], "x"} {
		e.want(e.send(fromHere(e.request("POST", "/api/v1/setup", map[string]string{"setup_code": wrong, "password": adminPassword}), "", "")),
			http.StatusForbidden, codeWrongSetupCode, nil)
	}
	if e.auth.Store().IsSetUp() {
		t.Fatal("a wrong code set the password")
	}
	e.want(e.send(fromHere(e.request("POST", "/api/v1/setup", map[string]string{"setup_code": e.setupCode, "password": adminPassword}), "", "")),
		http.StatusNoContent, "", nil)
}

// Every request that is not plainly local needs the code as before: refused
// without it, taken with it.
func TestASetupFromElsewhereNeedsTheCode(t *testing.T) {
	cases := map[string]func(*http.Request) *http.Request{}
	for name, change := range notPlainlyLocal {
		cases[name] = change
	}
	for _, h := range proxyHeaders {
		cases[h] = func(r *http.Request) *http.Request {
			r.Header[h] = []string{"192.0.2.7"}
			return r
		}
	}
	cases["another account"] = nil
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			account := &accountCheck{own: change != nil}
			e := newLocalEnv(t, account, []string{"127.0.0.1", "::1", "localhost", "tool.internal"})
			if change == nil {
				change = func(r *http.Request) *http.Request { return r }
			}
			e.want(e.send(change(fromHere(e.request("POST", "/api/v1/setup", setupBodyWithout), "", ""))),
				http.StatusForbidden, codeWrongSetupCode, nil)
			if e.auth.Store().IsSetUp() {
				t.Fatal("the password was set without the code")
			}
			e.want(e.send(change(fromHere(e.request("POST", "/api/v1/setup", map[string]string{"setup_code": e.setupCode, "password": adminPassword}), "", ""))),
				http.StatusNoContent, "", nil)
		})
	}
}

// A page of another site open in the person's browser reaches the program over
// a loopback connection made by the person's own account, which is everything
// the account check asks. It still cannot set up without the code: its
// requests are refused by the checks every changing request passes.
func TestAnotherSiteCannotSetUpWithoutTheCode(t *testing.T) {
	account := &accountCheck{own: true}
	e := newLocalEnv(t, account, nil)
	for name, req := range map[string]func() *http.Request{
		"a script on another site": func() *http.Request {
			r := fromHere(e.request("POST", "/api/v1/setup", setupBodyWithout), "", "")
			r.Header.Set("Origin", "http://evil.example")
			r.Header.Set("Sec-Fetch-Site", "cross-site")
			return r
		},
		"another port of the same address": func() *http.Request {
			r := fromHere(e.request("POST", "/api/v1/setup", setupBodyWithout), "", "")
			r.Header.Set("Origin", "http://127.0.0.1:9999")
			r.Header.Set("Sec-Fetch-Site", "same-site")
			return r
		},
		"a cross-site request without Origin": func() *http.Request {
			r := fromHere(e.request("POST", "/api/v1/setup", setupBodyWithout), "", "")
			r.Header.Del("Origin")
			r.Header.Set("Sec-Fetch-Site", "cross-site")
			return r
		},
		"a page that made its own name resolve to 127.0.0.1": func() *http.Request {
			r := fromHere(e.request("POST", "/api/v1/setup", setupBodyWithout), "", "")
			r.Host = "evil.example:" + port
			r.Header.Set("Origin", "http://evil.example:"+port)
			return r
		},
		"a form post": func() *http.Request {
			r := fromHere(httptest.NewRequest("POST", "/api/v1/setup", strings.NewReader("password=Admin-Password-0912")), "", "")
			r.Host = host
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header.Set("Origin", "null")
			r.Header.Set("Sec-Fetch-Site", "cross-site")
			return r
		},
		"a form post as text": func() *http.Request {
			r := fromHere(httptest.NewRequest("POST", "/api/v1/setup", strings.NewReader(`{"password":"Admin-Password-0912"}`)), "", "")
			r.Host = host
			r.Header.Set("Content-Type", "text/plain")
			r.Header.Set("Origin", "http://evil.example")
			return r
		},
		"a script that cannot set the program's header": func() *http.Request {
			r := fromHere(e.request("POST", "/api/v1/setup", setupBodyWithout), "", "")
			r.Header.Del("X-CDM-Request")
			return r
		},
	} {
		rec := e.send(req())
		if rec.Code != http.StatusForbidden && rec.Code != http.StatusMisdirectedRequest {
			t.Fatalf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), codeWrongSetupCode) {
			t.Fatalf("%s: reached setup: %s", name, rec.Body.String())
		}
		if e.auth.Store().IsSetUp() {
			t.Fatalf("%s: set the password", name)
		}
	}
	if account.calls() != 0 {
		t.Fatal("the account was asked for a request refused before setup")
	}
	// The same request from the program's own page is taken.
	e.want(e.send(fromHere(e.request("POST", "/api/v1/setup", setupBodyWithout), "", "")), http.StatusNoContent, "", nil)
}

// Setup without the code still counts against the attempts at work: the gate
// is the route's, whatever the body carries.
func TestASetupWithoutTheCodeCountsAsAnAttempt(t *testing.T) {
	account := &accountCheck{own: true}
	e := newLocalEnv(t, account, nil)
	for range maxAttempts {
		e.srv.attempts <- struct{}{}
	}
	e.want(e.send(fromHere(e.request("POST", "/api/v1/setup", setupBodyWithout), "", "")), http.StatusTooManyRequests, codeTooManyAttempts, nil)
	for range maxAttempts {
		<-e.srv.attempts
	}
	e.want(e.send(fromHere(e.request("POST", "/api/v1/setup", setupBodyWithout), "", "")), http.StatusNoContent, "", nil)
}
