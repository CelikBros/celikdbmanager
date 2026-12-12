package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

const (
	adminPassword = "Admin-Password-0912"
	port          = "8480"
	host          = "127.0.0.1:" + port
)

// lockedBuffer is a log the server and the test share. When settle is set,
// reading it first waits for the lines the log has queued to be written.
type lockedBuffer struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	settle func()
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	if b.settle != nil {
		b.settle()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// env is one server with the stub driver, a store in a temporary directory, a
// clock the test moves and a browser holding a cookie.
type env struct {
	t      *testing.T
	srv    *Server
	auth   *standalone.Auth
	clock  *coretest.Clock
	drv    coretest.Driver
	log    *lockedBuffer
	cookie string
	// pageKey is what the page keeps in its own storage.
	pageKey string
	// setupCode is what the program printed at start.
	setupCode string

	mu     sync.Mutex
	bodies []string
	// secrets are values that must never appear in an answer or the log.
	secrets []string
}

func newEnv(t *testing.T, web fstest.MapFS) *env {
	t.Helper()
	return newEnvAt(t, t.TempDir(), web)
}

// newEnvAt is newEnv with the store in dir: a second one on the same dir is the
// program started again.
func newEnvAt(t *testing.T, dir string, web fstest.MapFS) *env {
	t.Helper()
	reg := new(engine.Registry)
	drv := coretest.New()
	if err := reg.Register(drv); err != nil {
		t.Fatal(err)
	}
	store, err := standalone.OpenStore(dir, standalone.KDF{Time: 1, MemoryKiB: 64, Threads: 1})
	if err != nil {
		t.Fatal(err)
	}
	clock := coretest.NewClock()
	auth := standalone.NewAuth(store, clock.Now)
	code := auth.NewSetupCode()
	e := &env{t: t, auth: auth, clock: clock, drv: drv, log: &lockedBuffer{}, setupCode: code,
		secrets: []string{adminPassword, coretest.Password}}
	if code != "" {
		e.secrets = append(e.secrets, code, strings.ReplaceAll(code, "-", ""))
	}
	o := Options{Registry: reg, Auth: auth, Port: port, RequestLog: e.log, Now: clock.Now}
	if web != nil {
		o.Web = web
	}
	e.srv = New(o)
	e.log.settle = e.srv.log.settle
	t.Cleanup(func() {
		auth.EndAll()
		e.checkNoSecretLeaked()
		e.checkBounds()
		e.srv.Close()
	})
	return e
}

// checkNoSecretLeaked searches every answer and the whole log for every
// password the test used.
func (e *env) checkNoSecretLeaked() {
	e.t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	all := append([]string{e.log.String()}, e.bodies...)
	for _, secret := range e.secrets {
		for _, text := range all {
			if strings.Contains(text, secret) {
				e.t.Errorf("a password appears in an answer or the log: %s", text)
			}
		}
	}
}

// checkBounds holds, over every error answer a test received, the rule the
// screens read a too-long value by: an invalid_request carries "limit" exactly
// when a value or the whole connection is too long (its message says "longer
// than"), and then a "field" that is a value's key or none; store_full always
// carries "bound" ("count" or "size") and "limit"; no other error carries
// "bound".
func (e *env) checkBounds() {
	e.t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, text := range e.bodies {
		var body struct {
			Error *struct {
				Code    string          `json:"code"`
				Message string          `json:"message"`
				Field   *string         `json:"field"`
				Limit   json.RawMessage `json:"limit"`
				Bound   *string         `json:"bound"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(text), &body) != nil || body.Error == nil {
			continue
		}
		er := body.Error
		limit := 0
		if er.Limit != nil {
			if json.Unmarshal(er.Limit, &limit) != nil || limit <= 0 {
				e.t.Errorf("a limit that is not a positive number: %s", text)
			}
		}
		switch er.Code {
		case codeInvalidRequest:
			if tooLong := strings.Contains(er.Message, "longer than"); tooLong != (er.Limit != nil) {
				e.t.Errorf("an invalid_request whose limit does not say whether a value is too long: %s", text)
			}
			if er.Limit != nil && er.Field != nil && !plainName.MatchString(*er.Field) {
				e.t.Errorf("a too-long value's field is not a key: %s", text)
			}
		case codeStoreFull:
			if er.Bound == nil || !(*er.Bound == boundCount && limit == standalone.MaxSaved ||
				*er.Bound == boundSize && limit == standalone.MaxStoreBytes) {
				e.t.Errorf("a store_full without its bound: %s", text)
			}
		}
		if er.Bound != nil && er.Code != codeStoreFull {
			e.t.Errorf("a bound on an error that is not store_full: %s", text)
		}
	}
}

func (e *env) secret(s string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.secrets = append(e.secrets, s)
	return s
}

// request builds a request the way the screens send it: right host, JSON,
// the request header, the page's Origin, the cookie.
func (e *env) request(method, path string, body any) *http.Request {
	var r io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		r = strings.NewReader(b)
	default:
		data, err := json.Marshal(b)
		if err != nil {
			e.t.Fatal(err)
		}
		r = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, r)
	req.Host = host
	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CDM-Request", "1")
		req.Header.Set("Origin", "http://"+host)
	}
	if e.cookie != "" {
		req.AddCookie(&http.Cookie{Name: standalone.SessionCookie, Value: e.cookie})
	}
	if e.pageKey != "" {
		req.Header.Set(PageKeyHeader, e.pageKey)
	}
	return req
}

// send serves a request and keeps its answer for the leak check.
func (e *env) send(req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, req)
	e.mu.Lock()
	e.bodies = append(e.bodies, rec.Body.String())
	e.mu.Unlock()
	for _, c := range rec.Result().Cookies() {
		if c.Name == standalone.SessionCookie {
			e.cookie = c.Value
		}
	}
	if key := rec.Header().Get(PageKeyHeader); key != "" {
		e.pageKey = key
	}
	return rec
}

func (e *env) do(method, path string, body any) *httptest.ResponseRecorder {
	return e.send(e.request(method, path, body))
}

// want checks an answer's status and, for an error, its code; it decodes
// the body into out when out is not nil.
func (e *env) want(rec *httptest.ResponseRecorder, status int, code string, out any) {
	e.t.Helper()
	if rec.Code != status {
		e.t.Fatalf("status %d, want %d: %s", rec.Code, status, rec.Body.String())
	}
	if code != "" {
		var body struct {
			Error map[string]any `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			e.t.Fatalf("an error answer that is not JSON: %s", rec.Body.String())
		}
		if body.Error["code"] != code {
			e.t.Fatalf("code %v, want %q: %s", body.Error["code"], code, rec.Body.String())
		}
		for _, key := range []string{"code", "message", "state", "position"} {
			if _, ok := body.Error[key]; !ok {
				e.t.Fatalf("an error answer without %q: %s", key, rec.Body.String())
			}
		}
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%v: %s", err, rec.Body.String())
		}
	}
}

// setUp sets the administrator password and leaves the browser signed in.
func (e *env) setUp() {
	e.t.Helper()
	e.want(e.do("POST", "/api/v1/setup", map[string]string{"setup_code": e.setupCode, "password": adminPassword}), http.StatusNoContent, "", nil)
}

// connection saves a stub connection and returns its identifier.
func (e *env) connection() string {
	e.t.Helper()
	var c connectionJSON
	e.want(e.do("POST", "/api/v1/connections", map[string]any{
		"name": "main", "driver": coretest.ID,
		"values":  map[string]string{"via": "network", "host": "db", "port": "5432", "user": "app"},
		"secrets": map[string]string{"password": coretest.Password},
	}), http.StatusCreated, "", &c)
	return c.ID
}

// put edits a connection as the screens do: the body names the version of the
// connection the edit is made from, read from the list just before.
func (e *env) put(id string, body map[string]any) *httptest.ResponseRecorder {
	e.t.Helper()
	var list []connectionJSON
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusOK, "", &list)
	with := map[string]any{"version": 0}
	for _, c := range list {
		if c.ID == id {
			with["version"] = c.Version
		}
	}
	for k, v := range body {
		with[k] = v
	}
	return e.do("PUT", "/api/v1/connections/"+id, with)
}

// console opens a console on a connection and returns its path.
func (e *env) console(id string) string {
	e.t.Helper()
	var out newConsoleJSON
	e.want(e.do("POST", "/api/v1/connections/"+id+"/consoles", map[string]any{"path": []string{"app"}}), http.StatusCreated, "", &out)
	return "/api/v1/connections/" + id + "/consoles/" + out.Console
}

func contextWithCancel() (context.Context, context.CancelFunc) {
	return context.WithCancel(context.Background())
}
