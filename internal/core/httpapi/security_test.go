package httpapi

import (
	"crypto/tls"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/product"
)

func TestFirstRunAllowsOnlySetup(t *testing.T) {
	e := newEnv(t, nil)
	var st stateJSON
	e.want(e.do("GET", "/api/v1/state", nil), http.StatusOK, "", &st)
	if !st.SetupRequired || st.SignedIn || st.Product != product.Name || st.Version != product.Version ||
		strings.Join(st.Languages, ",") != "en,tr" || st.IdleRemaining != 0 {
		t.Fatalf("state before setup: %+v", st)
	}
	for _, r := range []struct{ method, path string }{
		{"GET", "/api/v1/drivers"},
		{"GET", "/api/v1/connections"},
		{"POST", "/api/v1/connections"},
		{"POST", "/api/v1/sign-in"},
		{"GET", "/api/v1/connections/x/activity"},
	} {
		body := any(nil)
		if r.path == "/api/v1/sign-in" {
			body = map[string]string{"password": adminPassword}
		}
		e.want(e.do(r.method, r.path, body), http.StatusConflict, codeSetupRequired, nil)
	}

	// The setup code printed at start is needed, and the password is not
	// looked at without it.
	for _, body := range []map[string]string{
		{"password": adminPassword},
		{"setup_code": "", "password": adminPassword},
		{"setup_code": "22222-22222-22222-22222", "password": "short"},
		{"setup_code": e.setupCode[1:], "password": adminPassword},
	} {
		e.want(e.do("POST", "/api/v1/setup", body), http.StatusForbidden, codeWrongSetupCode, nil)
	}
	e.want(e.do("GET", "/api/v1/state", nil), http.StatusOK, "", &st)
	if !st.SetupRequired {
		t.Fatal("a setup without the code set the password")
	}
	e.want(e.do("POST", "/api/v1/setup", map[string]string{"setup_code": e.setupCode, "password": "short pass"}), http.StatusUnprocessableEntity, codePasswordTooShort, nil)
	e.setUp()
	if e.cookie == "" {
		t.Fatal("setup did not sign in")
	}
	e.want(e.do("GET", "/api/v1/state", nil), http.StatusOK, "", &st)
	if st.SetupRequired || !st.SignedIn || st.IdleRemaining != 15*60 {
		t.Fatalf("state after setup: %+v", st)
	}
	e.want(e.do("POST", "/api/v1/setup", map[string]string{"setup_code": e.setupCode, "password": "another long password"}), http.StatusConflict, codeAlreadySetUp, nil)
	e.want(e.do("GET", "/api/v1/drivers", nil), http.StatusOK, "", nil)
}

func TestSignInSignOutAndTheAttemptLimit(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	e.want(e.do("POST", "/api/v1/sign-out", nil), http.StatusNoContent, "", nil)
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusUnauthorized, codeSignInRequired, nil)

	for i := 0; i < 5; i++ {
		e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": "not the password"}), http.StatusUnauthorized, codeWrongPassword, nil)
	}
	rec := e.do("POST", "/api/v1/sign-in", map[string]string{"password": adminPassword})
	var locked struct {
		Error struct {
			RetryAfter int `json:"retry_after_seconds"`
		} `json:"error"`
	}
	e.want(rec, http.StatusTooManyRequests, codeTooManyAttempts, &locked)
	if locked.Error.RetryAfter != 3 || rec.Header().Get("Retry-After") != "3" {
		t.Fatalf("retry after %d, header %q", locked.Error.RetryAfter, rec.Header().Get("Retry-After"))
	}
	e.clock.Add(3 * time.Second)
	e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": adminPassword}), http.StatusNoContent, "", nil)
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusOK, "", nil)
}

func TestTheSessionCookie(t *testing.T) {
	e := newEnv(t, nil)
	rec := e.do("POST", "/api/v1/setup", map[string]string{"setup_code": e.setupCode, "password": adminPassword})
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies: %v", cookies)
	}
	c := cookies[0]
	if c.Name != "cdm_session" || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Secure {
		t.Fatalf("cookie: %+v", c)
	}
	if len(c.Value) != 43 {
		t.Fatalf("the token is not 32 bytes in base64: %d characters", len(c.Value))
	}
	// A new sign-in ends the session before it.
	old := e.cookie
	e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": adminPassword}), http.StatusNoContent, "", nil)
	e.cookie = old
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusUnauthorized, codeSignInRequired, nil)

	e.cookie, e.pageKey = "", ""
	e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": adminPassword}), http.StatusNoContent, "", nil)
	if len(e.pageKey) != 43 || e.pageKey == e.cookie {
		t.Fatalf("the page key is not a second 32-byte value: %q", e.pageKey)
	}

	// Another program on the same host name receives the cookie (cookies
	// are not kept apart by port); without the page's key it is nothing.
	cookie, key := e.cookie, e.pageKey
	e.pageKey = ""
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusUnauthorized, codeSignInRequired, nil)
	var st stateJSON
	e.want(e.do("GET", "/api/v1/state", nil), http.StatusOK, "", &st)
	if st.SignedIn {
		t.Fatal("the state counts a cookie without the page key as signed in")
	}
	e.pageKey = cookie // well formed, and not the page's key
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusUnauthorized, codeSignInRequired, nil)
	e.pageKey = ""
	e.want(e.do("POST", "/api/v1/sign-out", nil), http.StatusNoContent, "", nil)
	e.cookie, e.pageKey = "", key
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusUnauthorized, codeSignInRequired, nil)
	e.cookie = cookie
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusOK, "", nil) // the sign-out without the key did nothing
	req := e.request("GET", "/api/v1/connections", nil)
	req.Header.Add(PageKeyHeader, key)
	e.want(e.send(req), http.StatusUnauthorized, codeSignInRequired, nil)
	// A second cookie of the same name, set by someone else, is passed over
	// (see TestACookieFromAnotherPortDoesNotKeepThePersonOut).
	req = e.request("GET", "/api/v1/connections", nil)
	req.AddCookie(&http.Cookie{Name: "cdm_session", Value: "planted"})
	e.want(e.send(req), http.StatusOK, "", nil)
	req = e.request("GET", "/api/v1/connections", nil)
	req.Header.Set("Cookie", "cdm_session=planted; "+req.Header.Get("Cookie"))
	e.want(e.send(req), http.StatusOK, "", nil)

	rec = e.do("POST", "/api/v1/sign-out", nil)
	if c := rec.Result().Cookies(); len(c) != 1 || c[0].MaxAge >= 0 || c[0].Value != "" {
		t.Fatalf("sign-out does not clear the cookie: %v", c)
	}
}

// The defect this guards against happened in a sister project: a window left
// open kept the sign-in alive by refreshing on its own.
func TestPassiveRequestsNeverExtendTheSignIn(t *testing.T) {
	e := newEnv(t, nil)
	// The console must outlive the sign-in here, to be seen closed with it.
	e.srv.consoleIdle = time.Hour
	e.setUp()
	id := e.connection()
	console := e.console(id)
	e.want(e.do("POST", "/api/v1/connections/"+id+"/open", nil), http.StatusOK, "", nil)

	// Fourteen and a half minutes of a window refreshing by itself.
	for i := 0; i < 29; i++ {
		e.clock.Add(30 * time.Second)
		e.want(e.do("GET", "/api/v1/state", nil), http.StatusOK, "", nil)
		e.want(e.do("GET", "/api/v1/connections/"+id+"/activity", nil), http.StatusOK, "", nil)
		e.want(e.do("GET", console, nil), http.StatusOK, "", nil)
	}
	var st stateJSON
	e.want(e.do("GET", "/api/v1/state", nil), http.StatusOK, "", &st)
	if !st.SignedIn || st.IdleRemaining != 30 {
		t.Fatalf("after 14.5 minutes of passive requests: %+v", st)
	}
	e.clock.Add(30 * time.Second)
	e.want(e.do("GET", "/api/v1/state", nil), http.StatusOK, "", &st)
	if st.SignedIn {
		t.Fatal("passive requests kept the sign-in alive past 15 minutes")
	}
	if e.drv.OpenSessions() != 0 || e.drv.OpenConsoles() != 0 {
		t.Fatalf("after the idle end: %d engine sessions, %d consoles open", e.drv.OpenSessions(), e.drv.OpenConsoles())
	}
	e.want(e.do("GET", console, nil), http.StatusUnauthorized, codeSignInRequired, nil)
}

// No request extends the sign-in by being made, whatever it does: only the
// page's report that the person is at the screen does.
func TestOnlyThePresenceReportExtendsTheSignIn(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	console := e.console(id)
	for i := 0; i < 14; i++ {
		e.clock.Add(time.Minute)
		e.want(e.do("GET", "/api/v1/connections", nil), http.StatusOK, "", nil)
		e.want(e.do("POST", "/api/v1/connections/"+id+"/list", map[string]any{"path": []string{}}), http.StatusOK, "", nil)
		e.want(e.do("POST", console+"/run", map[string]string{"script": "select 1"}), http.StatusOK, "", nil)
	}
	var st stateJSON
	e.want(e.do("GET", "/api/v1/state", nil), http.StatusOK, "", &st)
	if !st.SignedIn || st.IdleRemaining != 60 {
		t.Fatalf("other requests extended the sign-in: %+v", st)
	}
	e.want(e.do("POST", "/api/v1/presence", nil), http.StatusNoContent, "", nil)
	e.clock.Add(14 * time.Minute)
	e.want(e.do("GET", "/api/v1/state", nil), http.StatusOK, "", &st)
	if !st.SignedIn || st.IdleRemaining != 60 {
		t.Fatalf("the presence report did not extend the sign-in: %+v", st)
	}
	e.clock.Add(time.Minute)
	e.want(e.do("POST", "/api/v1/presence", nil), http.StatusUnauthorized, codeSignInRequired, nil)
}

func TestTheSweepEndsAnIdleSignInWithoutARequest(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	e.console(id)
	e.clock.Add(15 * time.Minute)
	e.srv.Sweep()
	// The sweep does not wait for the work to close (a driver whose Close
	// does not return must not hold it up); it is closed in the background.
	e.waitAllClosed("after the sweep")
	if e.auth.Current() != nil {
		t.Fatal("the sign-in outlived the sweep")
	}
}

func TestSignOutClosesEverything(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	e.console(id)
	e.console(id)
	if e.drv.OpenSessions() != 1 || e.drv.OpenConsoles() != 2 {
		t.Fatalf("%d sessions, %d consoles", e.drv.OpenSessions(), e.drv.OpenConsoles())
	}
	e.want(e.do("POST", "/api/v1/sign-out", nil), http.StatusNoContent, "", nil)
	if e.drv.OpenSessions() != 0 || e.drv.OpenConsoles() != 0 {
		t.Fatalf("after sign-out: %d sessions, %d consoles", e.drv.OpenSessions(), e.drv.OpenConsoles())
	}
}

func TestTheHostMustBeThisProgramOnItsPort(t *testing.T) {
	e := newEnv(t, nil)
	cases := []struct {
		host string
		ok   bool
	}{
		{"127.0.0.1:8480", true},
		{"localhost:8480", true},
		{"LocalHost:8480", true},
		{"[::1]:8480", true},
		{"127.0.0.1:8481", false},
		{"localhost", false},
		{"127.0.0.1", false},
		{"evil.example:8480", false},
		{"localhost.evil.example:8480", false},
		{"127.0.0.2:8480", false},
		{"0.0.0.0:8480", false},
		{"[::ffff:127.0.0.1]:8480", false},
		{"localhost.:8480", false},
		{"", false},
	}
	for _, c := range cases {
		req := e.request("GET", "/api/v1/state", nil)
		req.Host = c.host
		rec := e.send(req)
		if c.ok && rec.Code != http.StatusOK {
			t.Errorf("host %q refused: %d", c.host, rec.Code)
		}
		if !c.ok {
			if rec.Code != http.StatusMisdirectedRequest {
				t.Errorf("host %q answered %d", c.host, rec.Code)
			} else {
				e.want(rec, http.StatusMisdirectedRequest, codeWrongHost, nil)
			}
		}
	}
	// The screens too.
	req := e.request("GET", "/", nil)
	req.Host = "evil.example:8480"
	if rec := e.send(req); rec.Code != http.StatusMisdirectedRequest {
		t.Errorf("a page was served to another host: %d", rec.Code)
	}
}

func TestADefaultPortIsTheSchemesOwn(t *testing.T) {
	reg := newEnv(t, nil)
	reg.srv.port = "80"
	req := reg.request("GET", "/api/v1/state", nil)
	req.Host = "localhost"
	if rec := reg.send(req); rec.Code != http.StatusOK {
		t.Fatalf("a Host without a port on port 80: %d", rec.Code)
	}
	req.Host = "[::1]"
	if rec := reg.send(req); rec.Code != http.StatusOK {
		t.Fatalf("[::1] without a port on port 80: %d", rec.Code)
	}
}

func TestARequestThatChangesSomethingMustComeFromTheScreens(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	cases := []struct {
		name   string
		change func(*http.Request)
		ok     bool
	}{
		{"as the screens send it", func(*http.Request) {}, true},
		{"with a charset", func(r *http.Request) { r.Header.Set("Content-Type", "application/json; charset=utf-8") }, true},
		{"from its own origin", func(r *http.Request) { r.Header.Set("Origin", "http://"+host) }, true},
		{"from its own origin by another loopback name", func(r *http.Request) {
			r.Host = "localhost:" + port
			r.Header.Set("Origin", "http://localhost:"+port)
		}, true},
		{"same-origin fetch metadata", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-origin") }, true},
		{"no content type", func(r *http.Request) { r.Header.Del("Content-Type") }, false},
		{"a form's content type", func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") }, false},
		{"plain text", func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, false},
		{"no request header", func(r *http.Request) { r.Header.Del("X-CDM-Request") }, false},
		{"a wrong request header", func(r *http.Request) { r.Header.Set("X-CDM-Request", "yes") }, false},
		{"another origin", func(r *http.Request) { r.Header.Set("Origin", "http://evil.example") }, false},
		{"another port", func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:9999") }, false},
		{"another scheme", func(r *http.Request) { r.Header.Set("Origin", "https://"+host) }, false},
		// A request that came over TLS: the program's own origin is then
		// https, and the plain one is another site's.
		{"over TLS from its own origin", func(r *http.Request) {
			r.TLS = &tls.ConnectionState{}
			r.Header.Set("Origin", "https://"+host)
		}, true},
		{"over TLS from the plain scheme", func(r *http.Request) {
			r.TLS = &tls.ConnectionState{}
			r.Header.Set("Origin", "http://"+host)
		}, false},
		{"the null origin", func(r *http.Request) { r.Header.Set("Origin", "null") }, false},
		{"an empty origin", func(r *http.Request) { r.Header.Set("Origin", "") }, false},
		{"another loopback name as origin", func(r *http.Request) { r.Header.Set("Origin", "http://localhost:"+port) }, false},
		{"two origins", func(r *http.Request) {
			r.Header.Add("Origin", "http://"+host)
			r.Header.Add("Origin", "http://evil.example")
		}, false},
		{"cross-site fetch metadata", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, false},
		{"same-site fetch metadata", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") }, false},
		// Every browser sends Origin with such a request, its own origin
		// included: one without it did not come from the screens, whatever
		// else it carries (the seventh review's finding).
		{"no origin", func(r *http.Request) { r.Header.Del("Origin") }, false},
		{"no origin and no fetch metadata", func(r *http.Request) {
			r.Header.Del("Origin")
			r.Header.Del("Sec-Fetch-Site")
		}, false},
		{"no origin with same-origin fetch metadata", func(r *http.Request) {
			r.Header.Del("Origin")
			r.Header.Set("Sec-Fetch-Site", "same-origin")
		}, false},
	}
	for _, c := range cases {
		for _, method := range []string{"POST", "PUT", "DELETE"} {
			path := "/api/v1/connections"
			var body any = map[string]any{"name": "x", "driver": coretest.ID,
				"values": map[string]string{"host": "h", "user": "u"}}
			switch method {
			case "PUT":
				path = "/api/v1/connections/none"
			case "DELETE":
				path, body = "/api/v1/connections/none", nil
			}
			req := e.request(method, path, body)
			c.change(req)
			rec := e.send(req)
			if c.ok && rec.Code == http.StatusForbidden {
				t.Errorf("%s, %s: refused: %s", c.name, method, rec.Body.String())
			}
			if !c.ok {
				if rec.Code != http.StatusForbidden {
					t.Errorf("%s, %s: answered %d", c.name, method, rec.Code)
				} else {
					e.want(rec, http.StatusForbidden, codeForbidden, nil)
				}
			}
		}
	}
	// Signing in is a change too.
	req := e.request("POST", "/api/v1/sign-in", map[string]string{"password": adminPassword})
	req.Header.Del("X-CDM-Request")
	if rec := e.send(req); rec.Code != http.StatusForbidden {
		t.Fatalf("a sign-in without the request header: %d", rec.Code)
	}
	req = e.request("POST", "/api/v1/sign-in", map[string]string{"password": adminPassword})
	req.Header.Del("Origin")
	if rec := e.send(req); rec.Code != http.StatusForbidden {
		t.Fatalf("a sign-in without an Origin: %d", rec.Code)
	}
}

func TestEveryAnswerCarriesTheSecurityHeaders(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	wrongHost := e.request("GET", "/api/v1/state", nil)
	wrongHost.Host = "evil.example:8480"
	noHeader := e.request("POST", "/api/v1/sign-out", nil)
	noHeader.Header.Del("X-CDM-Request")
	for _, req := range []*http.Request{
		e.request("GET", "/api/v1/state", nil),
		e.request("GET", "/api/v1/nowhere", nil),
		e.request("POST", "/api/v1/sign-in", "{not json"),
		e.request("GET", "/", nil),
		e.request("GET", "/some/screen", nil),
		e.request("POST", "/", "{}"),
		wrongHost,
		noHeader,
	} {
		rec := e.send(req)
		h := rec.Header()
		want := map[string]string{
			"Content-Security-Policy":    "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'",
			"X-Content-Type-Options":     "nosniff",
			"Referrer-Policy":            "no-referrer",
			"Cross-Origin-Opener-Policy": "same-origin",
		}
		if strings.HasPrefix(req.URL.Path, "/api/") {
			want["Cache-Control"] = "no-store"
		}
		for k, v := range want {
			if h.Get(k) != v {
				t.Errorf("%s %s (%d): %s is %q", req.Method, req.URL.Path, rec.Code, k, h.Get(k))
			}
		}
	}
}

func TestRequestBodiesAreStrict(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	big := `{"password": "` + strings.Repeat("x", 1<<20) + `"}`
	e.want(e.do("POST", "/api/v1/sign-in", big), http.StatusBadRequest, codeInvalidRequest, nil)
	e.want(e.do("POST", "/api/v1/sign-in", `{"password": "x", "remember": true}`), http.StatusBadRequest, codeInvalidRequest, nil)
	e.want(e.do("POST", "/api/v1/sign-in", `{"password": "x"} {}`), http.StatusBadRequest, codeInvalidRequest, nil)
	e.want(e.do("POST", "/api/v1/sign-in", `{"password": 12}`), http.StatusBadRequest, codeInvalidRequest, nil)
	e.want(e.do("POST", "/api/v1/sign-out", `{"x": 1}`), http.StatusBadRequest, codeInvalidRequest, nil)

	// A broken body never has a piece of itself repeated in the answer.
	secret := e.secret("Zq9-broken-json-secret")
	rec := e.do("POST", "/api/v1/sign-in", `{"password": `+secret+`}`)
	e.want(rec, http.StatusBadRequest, codeInvalidRequest, nil)
	if strings.Contains(rec.Body.String(), "Z") {
		t.Fatalf("the answer quotes the body: %s", rec.Body.String())
	}
}

var logLine = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ (GET|POST|PUT|DELETE|HEAD) /\S* \d{3} \d+ms$`)

func TestTheLogHoldsMethodPathStatusAndDurationOnly(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	e.connection()
	req := e.request("GET", "/api/v1/state?password=from-the-query&token=abc", nil)
	e.send(req)
	e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": "a wrong password"}), http.StatusUnauthorized, codeWrongPassword, nil)
	e.do("GET", "/api/v1/evil%0Aline%20forged", nil)

	lines := strings.Split(strings.TrimSpace(e.log.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("%d log lines for 5 requests:\n%s", len(lines), e.log.String())
	}
	for _, line := range lines {
		if !logLine.MatchString(line) {
			t.Errorf("log line %q", line)
		}
	}
	for _, never := range []string{"from-the-query", "a wrong password", "cdm_session", e.cookie, e.pageKey, "main", "db"} {
		if strings.Contains(e.log.String(), never) {
			t.Errorf("the log holds %q", never)
		}
	}
	if !strings.Contains(lines[0], " POST /api/v1/setup 204 ") {
		t.Errorf("first line %q", lines[0])
	}
}

func TestTheScreens(t *testing.T) {
	e := newEnv(t, nil)
	rec := e.do("GET", "/", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "not part of this build") ||
		!strings.Contains(rec.Body.String(), "bu derlemesinde") || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("without screens: %d %q", rec.Code, rec.Body.String())
	}
	if rec := e.do("GET", "/.gitkeep", nil); strings.Contains(rec.Body.String(), "gitkeep") {
		t.Fatal("a hidden file was served")
	}

	e = newEnv(t, fstest.MapFS{
		"index.html":    {Data: []byte("<!doctype html><title>screens</title>")},
		"assets/app.js": {Data: []byte("console.log(1)")},
		".hidden":       {Data: []byte("hidden")},
	})
	for path, want := range map[string]string{
		"/":                  "<title>screens</title>",
		"/index.html":        "<title>screens</title>",
		"/connections/42":    "<title>screens</title>",
		"/assets/app.js":     "console.log(1)",
		"/assets/":           "<title>screens</title>",
		"/.hidden":           "<title>screens</title>",
		"/assets/missing.js": "<title>screens</title>",
	} {
		rec := e.do("GET", path, nil)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d %q", path, rec.Code, rec.Body.String())
		}
	}
	if ct := e.do("GET", "/assets/app.js", nil).Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Errorf("a script is served as %q", ct)
	}
	e.want(e.do("GET", "/api/v1/nowhere", nil), http.StatusNotFound, codeNotFound, nil)
	e.want(e.do("PATCH", "/api/v1/state", "{}"), http.StatusNotFound, codeNotFound, nil)
	if rec := e.do("POST", "/", "{}"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("a POST to a screen: %d", rec.Code)
	}
}
