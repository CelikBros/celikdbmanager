package control

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/panel"
	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/product"
)

// env is the control API over a real registry with the stub driver and a
// clock the test moves. Every answer is kept, and checked at the end for the
// secrets the test sent: every binding in each of its spellings and the
// engine password.
type env struct {
	t     *testing.T
	reg   *panel.Registry
	h     *Handler
	clock *coretest.Clock

	mu      sync.Mutex
	answers []string
	secrets []string
}

func newEnv(t *testing.T, o panel.Options) *env {
	t.Helper()
	drvs := new(engine.Registry)
	if err := drvs.Register(coretest.New()); err != nil {
		t.Fatal(err)
	}
	clock := coretest.NewClock()
	o.Drivers, o.Now = drvs, clock.Now
	reg, err := panel.New(o)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, reg: reg, h: New(reg), clock: clock, secrets: []string{coretest.Password}}
	t.Cleanup(func() {
		reg.EndAll()
		e.checkNoSecret()
	})
	return e
}

func (e *env) checkNoSecret() {
	e.t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, s := range e.secrets {
		for _, a := range e.answers {
			if strings.Contains(a, s) {
				e.t.Errorf("a binding or a password appears in an answer: %s", a)
			}
		}
	}
}

// newBinding returns a random binding as the body carries it, and marks every
// spelling of it as a secret.
func (e *env) newBinding() string {
	b := make([]byte, panel.BindingSize)
	if _, err := rand.Read(b); err != nil {
		e.t.Fatal(err)
	}
	e.mu.Lock()
	e.secrets = append(e.secrets, base64.RawURLEncoding.EncodeToString(b), base64.StdEncoding.EncodeToString(b), hex.EncodeToString(b))
	e.mu.Unlock()
	return base64.RawURLEncoding.EncodeToString(b)
}

// registration is a registration the registry accepts, as a map to change.
func (e *env) registration(user string) map[string]any {
	return map[string]any{
		"binding":       e.newBinding(),
		"panel_session": "ps-" + user,
		"account":       "acct-" + user,
		"origin":        "https://tool.example",
		"return_link":   "https://panel.example/sites/" + user,
		"language":      "en",
		"idle":          1800,
		"life":          43200,
		"driver":        coretest.ID,
		"values":        map[string]string{"via": "network", "host": "db", "port": "5432", "user": user},
		"secrets":       map[string]string{"password": coretest.Password},
		"databases":     []string{"shop"},
	}
}

type answer struct {
	status int
	header http.Header
	body   string
}

// errorOf decodes an error answer; it fails the test when the answer is not
// one, or holds a member besides the documented ones.
func (a answer) errorOf(t *testing.T) errorJSON {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(a.body))
	dec.DisallowUnknownFields()
	var body struct {
		Error *errorJSON `json:"error"`
	}
	if err := dec.Decode(&body); err != nil || body.Error == nil || body.Error.Code == "" || body.Error.Message == "" {
		t.Fatalf("not an error answer (%v): %d %s", err, a.status, a.body)
	}
	return *body.Error
}

func (e *env) do(req *http.Request) answer {
	e.t.Helper()
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	a := answer{status: rec.Code, header: rec.Header(), body: rec.Body.String()}
	e.mu.Lock()
	e.answers = append(e.answers, a.body)
	e.mu.Unlock()
	if ct := a.header.Get("Content-Type"); ct != "application/json" {
		e.t.Fatalf("an answer of type %q: %d %s", ct, a.status, a.body)
	}
	if a.header.Get("Cache-Control") != "no-store" || a.header.Get("X-Content-Type-Options") != "nosniff" {
		e.t.Fatalf("an answer without its headers: %v", a.header)
	}
	if !json.Valid([]byte(a.body)) {
		e.t.Fatalf("an answer that is not JSON: %q", a.body)
	}
	return a
}

func (e *env) raw(path, body string) answer {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return e.do(req)
}

func (e *env) post(path string, body any) answer {
	e.t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		e.t.Fatal(err)
	}
	return e.raw(path, string(data))
}

func (e *env) mustStatus(a answer, status int) {
	e.t.Helper()
	if a.status != status {
		e.t.Fatalf("status %d, want %d: %s", a.status, status, a.body)
	}
}

func decode(t *testing.T, a answer, v any) {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(a.body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		t.Fatalf("%v: %s", err, a.body)
	}
}

func TestARegistrationIsAnsweredWithItsLimits(t *testing.T) {
	e := newEnv(t, panel.Options{})
	reg := e.registration("ada")
	reg["name"] = "  Ada's site  "
	reg["databases"] = []string{"shop", "blog"}
	a := e.post(PathRegister, reg)
	e.mustStatus(a, http.StatusCreated)
	var got registerAnswer
	decode(t, a, &got)
	if got.Idle != 1800 || got.Life != 43200 || len(got.Connection) != 32 {
		t.Fatalf("answer: %+v", got)
	}
	if ab := e.reg.About(); ab.Signins != 1 {
		t.Fatalf("about: %+v", ab)
	}
	raw, _ := base64.RawURLEncoding.DecodeString(reg["binding"].(string))
	si := e.reg.Lookup(raw)
	if si == nil || si.Connection().ID != got.Connection || si.Connection().Name != "Ada's site" ||
		strings.Join(si.Databases(), ",") != "shop,blog" || si.Origin() != "https://tool.example" || si.Language() != "en" {
		t.Fatalf("the sign-in: %+v", si)
	}
	if si.Remaining() != 1800*time.Second {
		t.Fatalf("remaining %v", si.Remaining())
	}
	_, secrets, err := si.Resolve(got.Connection)
	if err != nil || secrets["password"].Reveal() != coretest.Password {
		t.Fatalf("the password was not taken over: %v", err)
	}
}

// Every refusal of a registration names the member it refuses, never its
// value, with the code the panel acts on.
func TestEveryRefusedMemberIsNamed(t *testing.T) {
	e := newEnv(t, panel.Options{})
	type change func(m map[string]any)
	del := func(k string) change { return func(m map[string]any) { delete(m, k) } }
	set := func(k string, v any) change { return func(m map[string]any) { m[k] = v } }
	cases := []struct {
		name   string
		change change
		field  string
		limit  int
	}{
		{"no binding", del("binding"), "binding", 0},
		{"no panel session", del("panel_session"), "panel_session", 0},
		{"no account", del("account"), "account", 0},
		{"no origin", del("origin"), "origin", 0},
		{"no return link", del("return_link"), "return_link", 0},
		{"no language", del("language"), "language", 0},
		{"no idle", del("idle"), "idle", 0},
		{"no life", del("life"), "life", 0},
		{"no driver", del("driver"), "driver", 0},

		{"binding too short", set("binding", strings.Repeat("A", 42)), "binding", 0},
		{"binding too long", set("binding", strings.Repeat("A", 44)), "binding", 0},
		{"binding padded", set("binding", strings.Repeat("A", 42)+"="), "binding", 0},
		{"binding of the other alphabet", set("binding", "+"+strings.Repeat("A", 42)), "binding", 0},
		{"binding with a blank", set("binding", " "+strings.Repeat("A", 42)), "binding", 0},
		{"binding with bits past its end", set("binding", strings.Repeat("A", 42)+"B"), "binding", 0},
		{"binding of zeros", set("binding", strings.Repeat("A", 43)), "binding", 0},
		{"binding a number", set("binding", 7), "binding", 0},
		{"binding null", set("binding", nil), "binding", 0},

		{"panel session empty", set("panel_session", ""), "panel_session", 0},
		{"panel session with a space", set("panel_session", "a b"), "panel_session", 0},
		{"panel session too long", set("panel_session", strings.Repeat("p", 129)), "panel_session", panel.MaxOpaqueBytes},
		{"panel session a number", set("panel_session", 5), "panel_session", 0},
		{"account empty", set("account", ""), "account", 0},
		{"account an object", set("account", map[string]any{}), "account", 0},
		{"origin plain http", set("origin", "http://tool.example"), "origin", 0},
		{"origin with a path", set("origin", "https://tool.example/x"), "origin", 0},
		{"return link of a script", set("return_link", "javascript:alert(1)"), "return_link", 0},
		{"language unknown", set("language", "xx"), "language", 0},
		{"language null", set("language", nil), "language", 0},
		{"idle too short", set("idle", 60), "idle", 0},
		{"idle too long", set("idle", 4*3600+1), "idle", 0},
		{"idle negative", set("idle", -5), "idle", 0},
		{"idle huge", set("idle", 1e18), "idle", 0},
		// 1800 + 2^55 seconds: in nanoseconds it wraps around to exactly 1800
		// seconds' worth, unless held at a bound first.
		{"idle wrapping around", set("idle", json.Number("36028797018965768")), "idle", 0},
		{"idle past int64", set("idle", json.Number("9223372036854775808")), "idle", 0},
		{"idle a fraction", set("idle", 1800.5), "idle", 0},
		{"idle a string", set("idle", "1800"), "idle", 0},
		{"life shorter than idle", set("life", 1799), "life", 0},
		{"life too long", set("life", 24*3600+1), "life", 0},
		{"life negative", set("life", -1), "life", 0},
		{"life negative, wrapping around", set("life", json.Number("-36028797018918568")), "life", 0},
		{"life a boolean", set("life", true), "life", 0},
		{"driver unknown", set("driver", "nothing"), "driver", 0},
		{"driver too long", set("driver", strings.Repeat("d", 65)), "driver", panel.MaxDriverBytes},
		{"name of blanks", set("name", "   "), "name", 0},
		{"name too long", set("name", strings.Repeat("n", 201)), "name", panel.MaxNameChars},
		{"name null", set("name", nil), "name", 0},
		{"values not an object", set("values", []string{"x"}), "values", 0},
		{"values with a number", set("values", map[string]any{"host": 5}), "values", 0},
		{"values with a key off the form", set("values", map[string]string{"via": "network", "host": "db", "port": "1", "user": "u", "nope": "x"}), "values", 0},
		{"a value too long", set("values", map[string]string{"via": "network", "host": strings.Repeat("h", 1025), "port": "1", "user": "u"}), "values", panel.MaxValueBytes},
		{"a required value missing", set("values", map[string]string{"via": "network", "port": "1", "user": "u"}), "host", 0},
		{"a secret among the values", set("values", map[string]string{"via": "network", "host": "db", "port": "1", "user": "u", "password": "x"}), "password", 0},
		{"secrets null", set("secrets", nil), "secrets", 0},
		{"secrets without the password", set("secrets", map[string]string{}), "password", 0},
		{"a secret off the form", set("secrets", map[string]string{"password": "p", "token": "t"}), "secrets", 0},
		{"a secret too long", set("secrets", map[string]string{"password": strings.Repeat("s", 4097)}), "secrets", panel.MaxSecretBytes},
		{"a secret a number", set("secrets", map[string]any{"password": 12345}), "secrets", 0},
		{"databases not an array", set("databases", "shop"), "databases", 0},
		{"databases with a number", set("databases", []any{"shop", 3}), "databases", 0},
		{"databases with an empty name", set("databases", []string{""}), "databases", 0},
		{"databases too many", set("databases", make257()), "databases", panel.MaxDatabases},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e.t = t
			reg := e.registration("ada")
			c.change(reg)
			a := e.post(PathRegister, reg)
			e.mustStatus(a, http.StatusUnprocessableEntity)
			got := a.errorOf(t)
			if got.Code != CodeInvalidField || got.Field != c.field || got.Limit != c.limit || got.Cap != "" {
				t.Fatalf("refusal: %+v, want the field %q with the limit %d", got, c.field, c.limit)
			}
			if !strings.Contains(got.Message, `"`+c.field+`"`) && c.field != "host" && c.field != "password" {
				t.Fatalf("the message does not name the field: %q", got.Message)
			}
			if strings.HasPrefix(c.name, "no ") && !strings.Contains(got.Message, "is required") {
				t.Fatalf("a missing member is not called required: %q", got.Message)
			}
			if b, ok := reg["binding"].(string); ok && b != "" && strings.Contains(a.body, b) {
				t.Fatalf("the answer repeats the binding: %s", a.body)
			}
		})
	}
	e.t = t
	if ab := e.reg.About(); ab.Signins != 0 {
		t.Fatalf("a refused registration was kept: %+v", ab)
	}
}

func make257() []string {
	out := make([]string, panel.MaxDatabases+1)
	for i := range out {
		out[i] = "db"
	}
	return out
}

// Strings must be UTF-8 text, also where encoding/json would put U+FFFD in
// place of what is not: a byte that is not UTF-8, an escaped half surrogate.
func TestAStringThatIsNotTextIsRefused(t *testing.T) {
	e := newEnv(t, panel.Options{})
	for _, c := range []struct{ name, member, value, field string }{
		{"a password with a byte that is not UTF-8", `"secrets"`, `{"password":"ab` + "\xff" + `cd"}`, "secrets"},
		{"a password with a lone surrogate", `"secrets"`, `{"password":"ab\ud800cd"}`, "secrets"},
		{"a password with a low surrogate first", `"secrets"`, `{"password":"\udc00\ud800"}`, "secrets"},
		{"a host with a lone surrogate", `"values"`, `{"via":"network","host":"\udfff","port":"1","user":"u"}`, "values"},
		{"a name not UTF-8", `"name"`, `"x` + "\xc3" + `"`, "name"},
		{"a database not UTF-8", `"databases"`, `["` + "\xe2\x82" + `"]`, "databases"},
		{"a binding with a lone surrogate", `"binding"`, `"\ud800` + strings.Repeat("A", 37) + `"`, "binding"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e.t = t
			reg := e.registration("ada")
			delete(reg, strings.Trim(c.member, `"`))
			data, _ := json.Marshal(reg)
			body := strings.TrimSuffix(string(data), "}") + "," + c.member + ":" + c.value + "}"
			a := e.raw(PathRegister, body)
			// json.Valid takes bytes that are not UTF-8 inside a string, as
			// encoding/json does; the member is refused, not the body.
			e.mustStatus(a, http.StatusUnprocessableEntity)
			if got := a.errorOf(t); got.Code != CodeInvalidField || got.Field != c.field {
				t.Fatalf("refusal: %+v", got)
			}
		})
	}
	e.t = t
	if e.reg.About().Signins != 0 {
		t.Fatal("a registration with a string that is not text was kept")
	}
}

// An escaped password is decoded as JSON says: the registry receives the
// text, not its escapes.
func TestAnEscapedPasswordIsDecoded(t *testing.T) {
	e := newEnv(t, panel.Options{})
	reg := e.registration("ada")
	delete(reg, "secrets")
	data, _ := json.Marshal(reg)
	// "stub-engine-Pw-81fq2", partly escaped, under an escaped key.
	pw := esc(`~u0073tub-engine-Pw-81fq~u0032`)
	body := strings.TrimSuffix(string(data), "}") + esc(`,"secrets":{"pass~u0077ord":"`) + pw + `"}}`
	a := e.raw(PathRegister, body)
	e.mustStatus(a, http.StatusCreated)
	var got registerAnswer
	decode(t, a, &got)
	b, _ := base64.RawURLEncoding.DecodeString(reg["binding"].(string))
	_, secrets, err := e.reg.Lookup(b).Resolve(got.Connection)
	if err != nil || secrets["password"].Reveal() != coretest.Password {
		t.Fatalf("the escaped password was not decoded: %v", err)
	}
}

func TestABindingInUseIsRefused(t *testing.T) {
	e := newEnv(t, panel.Options{})
	reg := e.registration("ada")
	e.mustStatus(e.post(PathRegister, reg), http.StatusCreated)
	again := e.registration("bob")
	again["binding"] = reg["binding"]
	a := e.post(PathRegister, again)
	e.mustStatus(a, http.StatusConflict)
	if got := a.errorOf(t); got.Code != CodeBindingInUse || got.Field != "" || got.Cap != "" {
		t.Fatalf("refusal: %+v", got)
	}
}

func TestEachCapIsNamedWithItsNumber(t *testing.T) {
	e := newEnv(t, panel.Options{MaxSignins: 4, MaxPerAccount: 3, MaxPerPanelSession: 2})
	reg := func(account, session string) map[string]any {
		r := e.registration("ada")
		r["account"], r["panel_session"] = account, session
		return r
	}
	refused := func(r map[string]any, cap string, limit int) {
		t.Helper()
		a := e.post(PathRegister, r)
		e.mustStatus(a, http.StatusConflict)
		if got := a.errorOf(t); got.Code != CodeCapReached || got.Cap != cap || got.Limit != limit {
			t.Fatalf("refusal: %+v, want the cap %q of %d", got, cap, limit)
		}
	}
	e.mustStatus(e.post(PathRegister, reg("a1", "s1")), http.StatusCreated)
	e.mustStatus(e.post(PathRegister, reg("a1", "s1")), http.StatusCreated)
	refused(reg("a2", "s1"), "panel_session", 2)
	e.mustStatus(e.post(PathRegister, reg("a1", "s2")), http.StatusCreated)
	refused(reg("a1", "s3"), "account", 3)
	e.mustStatus(e.post(PathRegister, reg("a2", "s3")), http.StatusCreated)
	refused(reg("a3", "s4"), "all", 4)
}

func TestTheThreeEnds(t *testing.T) {
	e := newEnv(t, panel.Options{})
	var bindings []string
	for _, who := range []struct{ user, session string }{{"ada", "p1"}, {"bob", "p1"}, {"cy", "p2"}, {"di", "p3"}} {
		r := e.registration(who.user)
		r["panel_session"] = who.session
		e.mustStatus(e.post(PathRegister, r), http.StatusCreated)
		bindings = append(bindings, r["binding"].(string))
	}
	ended := func(a answer) int {
		t.Helper()
		e.mustStatus(a, http.StatusOK)
		var got endAnswer
		decode(t, a, &got)
		return got.Ended
	}
	if n := ended(e.post(PathEnd, map[string]any{"binding": bindings[0]})); n != 1 {
		t.Fatalf("end one: %d", n)
	}
	if n := ended(e.post(PathEnd, map[string]any{"binding": bindings[0]})); n != 0 {
		t.Fatalf("end one again: %d", n)
	}
	b, _ := base64.RawURLEncoding.DecodeString(bindings[0])
	if e.reg.Lookup(b) != nil {
		t.Fatal("the ended sign-in is alive")
	}
	if n := ended(e.post(PathEndPanelSession, map[string]any{"panel_session": "p1"})); n != 1 {
		t.Fatalf("end the panel session: %d", n)
	}
	if n := ended(e.post(PathEndPanelSession, map[string]any{"panel_session": "nobody"})); n != 0 {
		t.Fatalf("end a panel session without sign-ins: %d", n)
	}
	if e.reg.About().Signins != 2 {
		t.Fatalf("about: %+v", e.reg.About())
	}
	if n := ended(e.post(PathEndAll, map[string]any{})); n != 2 {
		t.Fatalf("end all: %d", n)
	}
	if n := ended(e.post(PathEndAll, map[string]any{})); n != 0 {
		t.Fatalf("end all again: %d", n)
	}

	// The members of the ends are checked as at registration.
	for _, c := range []struct {
		path  string
		body  any
		field string
	}{
		{PathEnd, map[string]any{}, "binding"},
		{PathEnd, map[string]any{"binding": "short"}, "binding"},
		{PathEnd, map[string]any{"binding": nil}, "binding"},
		{PathTouch, map[string]any{}, "binding"},
		{PathTouch, map[string]any{"binding": "short"}, "binding"},
		{PathTouch, map[string]any{"binding": 5}, "binding"},
		{PathEndPanelSession, map[string]any{}, "panel_session"},
		{PathEndPanelSession, map[string]any{"panel_session": ""}, "panel_session"},
		{PathEndPanelSession, map[string]any{"panel_session": "a b"}, "panel_session"},
		{PathEndPanelSession, map[string]any{"panel_session": strings.Repeat("p", 129)}, "panel_session"},
		{PathEndPanelSession, map[string]any{"panel_session": 5}, "panel_session"},
	} {
		a := e.post(c.path, c.body)
		e.mustStatus(a, http.StatusUnprocessableEntity)
		if got := a.errorOf(t); got.Code != CodeInvalidField || got.Field != c.field {
			t.Fatalf("%s %v: %+v", c.path, c.body, got)
		}
	}
}

func TestAboutTellsCountsAndLimitsOnly(t *testing.T) {
	e := newEnv(t, panel.Options{MaxSignins: 9, MaxPerAccount: 5, MaxPerPanelSession: 4})
	for _, who := range []struct{ user, account, session string }{{"ada", "a1", "s1"}, {"bob", "a1", "s2"}, {"cy", "a2", "s2"}} {
		r := e.registration(who.user)
		r["account"], r["panel_session"] = who.account, who.session
		e.mustStatus(e.post(PathRegister, r), http.StatusCreated)
	}
	a := e.post(PathAbout, map[string]any{})
	e.mustStatus(a, http.StatusOK)
	var got aboutAnswer
	decode(t, a, &got)
	want := aboutAnswer{Product: product.Name, Version: product.Version, Signins: 3, Accounts: 2, PanelSessions: 2,
		Limits: limitsJSON{MaxSignins: 9, MaxPerAccount: 5, MaxPerPanelSession: 4, MinIdle: 120, MaxIdle: 4 * 3600,
			MinLife: 120, MaxLife: 24 * 3600, MaxBody: MaxBody,
			MaxConnections: 2, DefaultConnections: 1, ConnectionWait: 10, SignInWait: 10, EndRemembered: 300, MaxRemembered: 4096}}
	if got != want {
		t.Fatalf("about: %+v, want %+v", got, want)
	}
	// The bound on large answers the program runs with, once it is said.
	e.h.SetLargeAnswers(1)
	decode(t, e.post(PathAbout, map[string]any{}), &got)
	if got.Limits.LargeAnswers != 1 {
		t.Fatalf("about with the bound on large answers: %+v", got.Limits)
	}
	// A sign-in past its limit is not counted.
	e.clock.Add(31 * time.Minute)
	a = e.post(PathAbout, map[string]any{})
	decode(t, a, &got)
	if got.Signins != 0 {
		t.Fatalf("about after the idle limit: %+v", got)
	}
}

// What is not a request of the control API is refused before its body is
// read, each with its own code.
func TestTheRequestItselfIsChecked(t *testing.T) {
	e := newEnv(t, panel.Options{})
	t.Run("an unknown route", func(t *testing.T) {
		e.t = t
		for _, path := range []string{"/", "/v1", "/v1/", "/v1/register/", "/v2/register", "/V1/register", "/api/v1/state"} {
			a := e.raw(path, "{}")
			e.mustStatus(a, http.StatusNotFound)
			if a.errorOf(t).Code != CodeNotFound {
				t.Fatalf("%s: %s", path, a.body)
			}
		}
	})
	t.Run("a method other than POST", func(t *testing.T) {
		e.t = t
		for _, m := range []string{http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodOptions} {
			req := httptest.NewRequest(m, PathAbout, strings.NewReader("{}"))
			req.Header.Set("Content-Type", "application/json")
			a := e.do(req)
			e.mustStatus(a, http.StatusMethodNotAllowed)
			if a.header.Get("Allow") != http.MethodPost {
				t.Fatalf("%s: Allow %q", m, a.header.Get("Allow"))
			}
			if m != http.MethodHead && a.errorOf(t).Code != CodeMethodNotAllowed {
				t.Fatalf("%s: %s", m, a.body)
			}
		}
	})
	t.Run("a content type other than JSON", func(t *testing.T) {
		e.t = t
		for _, types := range [][]string{
			nil, {""}, {"text/plain"}, {"application/x-www-form-urlencoded"}, {"multipart/form-data; boundary=x"},
			{"application/json; charset=latin1"}, {"application/json; q=1"}, {"application/json", "application/json"},
			{"application/jsonx"}, {"application/json; charset=utf-8; x=y"},
		} {
			req := httptest.NewRequest(http.MethodPost, PathAbout, strings.NewReader("{}"))
			for _, ct := range types {
				req.Header.Add("Content-Type", ct)
			}
			a := e.do(req)
			e.mustStatus(a, http.StatusUnsupportedMediaType)
			if a.errorOf(t).Code != CodeUnsupportedContentType {
				t.Fatalf("%q: %s", types, a.body)
			}
		}
		for _, ct := range []string{"application/json", "application/json; charset=utf-8", "Application/JSON; Charset=UTF-8"} {
			req := httptest.NewRequest(http.MethodPost, PathAbout, strings.NewReader("{}"))
			req.Header.Set("Content-Type", ct)
			e.mustStatus(e.do(req), http.StatusOK)
		}
	})
	t.Run("a body that is not one JSON object", func(t *testing.T) {
		e.t = t
		for _, body := range []string{"", " ", "{", "}", "[]", `"x"`, "null", "1", "true", "{}{}", "{} {}", "{} x", "{}\x00",
			"{},", `{"a":1,}`, `{'a':1}`, "\xef\xbb\xbf{}", "{}]"} {
			a := e.raw(PathAbout, body)
			e.mustStatus(a, http.StatusBadRequest)
			if a.errorOf(t).Code != CodeInvalidJSON {
				t.Fatalf("%q: %s", body, a.body)
			}
		}
		for _, body := range []string{"{}", " {} ", "\n{\n}\n", "\t{}\r\n"} {
			e.mustStatus(e.raw(PathAbout, body), http.StatusOK)
		}
	})
	t.Run("a member the route does not take", func(t *testing.T) {
		e.t = t
		for _, c := range []struct{ path, body string }{
			{PathAbout, `{"x":1}`},
			{PathEndAll, `{"all":true}`},
			{PathEnd, `{"binding":"` + e.newBinding() + `","panel_session":"p"}`},
			{PathEndPanelSession, `{"panel_session":"p","Panel_Session":"p"}`},
			{PathRegister, `{"Binding":"x"}`},
			{PathRegister, `{"s3cret-Pw-in-a-key":"x"}`},
		} {
			a := e.raw(c.path, c.body)
			e.mustStatus(a, http.StatusBadRequest)
			got := a.errorOf(t)
			if got.Code != CodeUnknownField || got.Field != "" || strings.Contains(a.body, "s3cret") || strings.Contains(a.body, "Panel_Session") {
				t.Fatalf("%s %s: %s", c.path, c.body, a.body)
			}
		}
	})
	t.Run("a member given twice", func(t *testing.T) {
		e.t = t
		b1, b2 := e.newBinding(), e.newBinding()
		for _, c := range []struct{ path, body, field string }{
			{PathEnd, `{"binding":"` + b1 + `","binding":"` + b2 + `"}`, "binding"},
			{PathEnd, `{"binding":"` + b1 + `",` + esc(`"bind~u0069ng"`) + `:"` + b2 + `"}`, "binding"},
			{PathEndPanelSession, `{"panel_session":"a","panel_session":"b"}`, "panel_session"},
		} {
			a := e.raw(c.path, c.body)
			e.mustStatus(a, http.StatusBadRequest)
			if got := a.errorOf(t); got.Code != CodeDuplicateField || got.Field != c.field {
				t.Fatalf("%s: %s", c.body, a.body)
			}
		}
		// Inside the values and the secrets, a key given twice is refused
		// without naming it.
		for _, member := range []string{"values", "secrets"} {
			reg := e.registration("ada")
			delete(reg, member)
			data, _ := json.Marshal(reg)
			value := `{"via":"network","host":"db","port":"1","user":"u","user":"v"}`
			if member == "secrets" {
				value = `{"password":"one-Pw-x1","password":"two-Pw-x2"}`
			}
			a := e.raw(PathRegister, strings.TrimSuffix(string(data), "}")+`,"`+member+`":`+value+"}")
			e.mustStatus(a, http.StatusUnprocessableEntity)
			got := a.errorOf(t)
			if got.Code != CodeInvalidField || got.Field != member || strings.Contains(a.body, "Pw-x") || strings.Contains(a.body, `"user"`) {
				t.Fatalf("%s: %s", member, a.body)
			}
		}
	})
	e.t = t
	if e.reg.About().Signins != 0 {
		t.Fatal("a refused request registered a sign-in")
	}
}

// countingBody counts the bytes read from it.
type countingBody struct {
	r    io.Reader
	read int
	err  error
}

func (b *countingBody) Read(p []byte) (int, error) {
	if b.err != nil {
		return 0, b.err
	}
	n, err := b.r.Read(p)
	b.read += n
	return n, err
}

func (b *countingBody) Close() error { return nil }

type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

func TestTheBodyIsBounded(t *testing.T) {
	e := newEnv(t, panel.Options{})
	req := func(body io.Reader, length int64) *http.Request {
		r := httptest.NewRequest(http.MethodPost, PathAbout, nil)
		r.Header.Set("Content-Type", "application/json")
		r.Body = io.NopCloser(body)
		r.ContentLength = length
		return r
	}
	tooLarge := func(a answer) {
		t.Helper()
		e.mustStatus(a, http.StatusRequestEntityTooLarge)
		if got := a.errorOf(t); got.Code != CodeTooLarge || got.Limit != MaxBody {
			t.Fatalf("refusal: %+v", got)
		}
		if a.header.Get("Connection") != "close" {
			t.Fatal("the connection of a body over the bound is kept")
		}
	}
	// A body of exactly MaxBody bytes is read; JSON allows the blanks.
	exact := "{}" + strings.Repeat(" ", MaxBody-2)
	e.mustStatus(e.do(req(strings.NewReader(exact), int64(len(exact)))), http.StatusOK)
	e.mustStatus(e.do(req(strings.NewReader(exact), -1)), http.StatusOK)

	// One byte more is refused, whether its length is announced or not.
	over := exact + " "
	tooLarge(e.do(req(strings.NewReader(over), -1)))

	// An announced length over the bound is refused before a byte is read.
	cb := &countingBody{r: strings.NewReader(over)}
	tooLarge(e.do(req(cb, int64(len(over)))))
	if cb.read != 0 {
		t.Fatalf("%d bytes were read of a body announced over the bound", cb.read)
	}
	// Without an announced length, at most one byte past the bound is read,
	// into no buffer larger than that. One reader for the whole stream, so
	// that each read may fill whatever room the buffer offers.
	largest := 0
	track = func(b []byte) { largest = max(largest, cap(b)) }
	cb = &countingBody{r: strings.NewReader(over + strings.Repeat(" ", 4<<20))}
	tooLarge(e.do(req(cb, -1)))
	track = nil
	if cb.read > MaxBody+1 {
		t.Fatalf("%d bytes were read of a body without a length; the bound is %d", cb.read, MaxBody)
	}
	if largest > MaxBody+1 {
		t.Fatalf("a buffer of %d bytes was made for a body without a length; the bound is %d", largest, MaxBody)
	}

	// A body that does not arrive in time, or cannot be read.
	a := e.do(req(&countingBody{r: strings.NewReader("{"), err: timeoutError{}}, -1))
	e.mustStatus(a, http.StatusRequestTimeout)
	if a.errorOf(t).Code != CodeBodyTimeout {
		t.Fatal(a.body)
	}
	a = e.do(req(&countingBody{r: strings.NewReader("{"), err: errors.New("connection reset")}, -1))
	e.mustStatus(a, http.StatusBadRequest)
	if a.errorOf(t).Code != CodeUnreadableBody || strings.Contains(a.body, "reset") {
		t.Fatal(a.body)
	}
	// The server's own bound (http.MaxBytesReader) is answered the same.
	r := req(strings.NewReader(over), -1)
	rec := httptest.NewRecorder()
	r.Body = http.MaxBytesReader(rec, r.Body, 10)
	e.h.ServeHTTP(rec, r)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("MaxBytesReader: %d %s", rec.Code, rec.Body)
	}
}

// The largest registration the registry accepts fits in MaxBody in its
// longest JSON spelling (see MaxBody).
func TestTheBodyBoundHoldsTheLargestRegistration(t *testing.T) {
	const esc = 6 // the longest spelling of a byte of a text: \u00XX
	sum := panel.MaxFields * esc * (panel.MaxKeyBytes + panel.MaxSecretBytes)
	sum += esc * panel.MaxDatabases * panel.MaxDatabaseBytes
	sum += esc * (panel.MaxReturnLinkBytes + panel.MaxOriginBytes + 2*panel.MaxOpaqueBytes + panel.MaxDriverBytes + 43 + 8)
	sum += 12 * panel.MaxNameChars // a character of four bytes is a pair of escapes
	// Quotes, colons, commas, brackets and the members' names.
	sum += panel.MaxFields*6 + panel.MaxDatabases*3 + 400
	if sum > MaxBody {
		t.Fatalf("the largest registration takes %d bytes, over the bound of %d", sum, MaxBody)
	}
	t.Logf("the largest registration takes at most %d bytes of %d", sum, MaxBody)
}

// Every buffer the package makes for a request (the body, every string
// decoded from it, the binding's bytes) is clear once the request is answered,
// whatever its outcome: the registry keeps its own copy of what it takes.
func TestEveryBufferOfARequestIsClearedOnceItIsAnswered(t *testing.T) {
	e := newEnv(t, panel.Options{MaxSignins: 1})
	var mu sync.Mutex
	var bufs [][]byte
	track = func(b []byte) {
		mu.Lock()
		bufs = append(bufs, b)
		mu.Unlock()
	}
	t.Cleanup(func() { track = nil })
	check := func(name string) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if len(bufs) == 0 {
			t.Fatalf("%s: no buffer was made", name)
		}
		for _, b := range bufs {
			for _, c := range b {
				if c != 0 {
					t.Fatalf("%s: a buffer of %d bytes is not clear: %q", name, len(b), b)
				}
			}
		}
		bufs = nil
	}
	// A body without a length, larger than the first buffer, so that the
	// buffer grows.
	chunked := func(body string) answer {
		r := httptest.NewRequest(http.MethodPost, PathRegister, nil)
		r.Header.Set("Content-Type", "application/json")
		r.Body = io.NopCloser(strings.NewReader(body))
		r.ContentLength = -1
		return e.do(r)
	}
	big := e.registration("ada")
	names := make257()[:200]
	for i := range names {
		names[i] = strings.Repeat("d", 50)
	}
	big["databases"] = names
	data, _ := json.Marshal(big)
	if len(data) < 4096 {
		t.Fatalf("the body is only %d bytes", len(data))
	}
	e.mustStatus(chunked(string(data)), http.StatusCreated)
	check("a registration")

	// Refused by the cap, after the registry took the secrets.
	e.mustStatus(e.post(PathRegister, e.registration("bob")), http.StatusConflict)
	check("a registration over the cap")

	// Refused before the registry: the secrets were decoded, then a later
	// member was refused.
	late := e.registration("cy")
	late["databases"] = "not a list"
	e.mustStatus(e.post(PathRegister, late), http.StatusUnprocessableEntity)
	check("a registration refused after its secrets")

	// A secret that is not text, after one that is.
	bad := e.registration("di")
	delete(bad, "secrets")
	data, _ = json.Marshal(bad)
	e.mustStatus(e.raw(PathRegister, strings.TrimSuffix(string(data), "}")+`,"secrets":{"password":"first-Pw-1","x":"ab`+"\xff"+`"}}`),
		http.StatusUnprocessableEntity)
	check("a secret that is not text")

	// Ending by a binding, and a binding refused.
	e.mustStatus(e.post(PathEnd, map[string]any{"binding": big["binding"]}), http.StatusOK)
	check("an end")
	e.mustStatus(e.post(PathEnd, map[string]any{"binding": strings.Repeat("A", 42) + "B"}), http.StatusUnprocessableEntity)
	check("a binding refused")

	// A body over the bound, without a length.
	r := httptest.NewRequest(http.MethodPost, PathAbout, nil)
	r.Header.Set("Content-Type", "application/json")
	r.Body = io.NopCloser(strings.NewReader("{}" + strings.Repeat(" ", MaxBody)))
	r.ContentLength = -1
	e.mustStatus(e.do(r), http.StatusRequestEntityTooLarge)
	check("a body over the bound")
}

// An error of no kind the API knows is answered with its fixed sentence,
// never with its own text, which may quote what it was given. The registry
// fails only with the kinds answerOf names (its field errors, its caps and a
// binding in use), so this is asked of answerOf itself.
func TestAnErrorOfNoKnownKindIsAnsweredWithoutItsText(t *testing.T) {
	for _, err := range []error{
		errors.New("dial tcp: the password panel-test-Pw-5512 was refused"),
		fmt.Errorf("register: %w", errors.New("panel-test-Pw-5512")),
	} {
		status, body := answerOf(err)
		eb, ok := body.(errorBody)
		if status != http.StatusInternalServerError || !ok || eb.Error.Code != CodeInternal ||
			eb.Error.Message != "the sign-in could not be registered" || eb.Error.Field != "" {
			t.Fatalf("%v: %d %+v", err, status, body)
		}
		data, _ := json.Marshal(body)
		if strings.Contains(string(data), "panel-test-Pw-5512") || strings.Contains(string(data), "dial") {
			t.Fatalf("the error's own text is answered: %s", data)
		}
	}
}

// Every end answers whether the bindings it named or ended are remembered;
// a registration whose binding an end named, before or after it arrived, is
// refused as ended until the time passes; about says the time.
func TestAnEndIsRememberedAndRefusesALateRegistration(t *testing.T) {
	e := newEnv(t, panel.Options{})
	endOf := func(path string, body any) string {
		t.Helper()
		a := e.post(path, body)
		e.mustStatus(a, http.StatusOK)
		return strings.TrimSpace(a.body)
	}
	early := e.registration("early")
	if got := endOf(PathEnd, map[string]any{"binding": early["binding"]}); got != `{"ended":0,"remembered":true}` {
		t.Fatalf("an end before its registration: %s", got)
	}
	a := e.post(PathRegister, early)
	e.mustStatus(a, http.StatusConflict)
	if got := a.errorOf(t); got.Code != CodeEnded {
		t.Fatalf("a registration after its end: %+v", got)
	}
	live := e.registration("live")
	e.mustStatus(e.post(PathRegister, live), http.StatusCreated)
	if got := endOf(PathEnd, map[string]any{"binding": live["binding"]}); got != `{"ended":1,"remembered":true}` {
		t.Fatalf("the end of a live sign-in: %s", got)
	}
	e.mustStatus(e.post(PathRegister, live), http.StatusConflict)
	one := e.registration("one")
	e.mustStatus(e.post(PathRegister, one), http.StatusCreated)
	if got := endOf(PathEndPanelSession, map[string]any{"panel_session": "ps-one"}); got != `{"ended":1,"remembered":true}` {
		t.Fatalf("the end of a panel session: %s", got)
	}
	e.mustStatus(e.post(PathRegister, one), http.StatusConflict)
	if got := endOf(PathEndAll, map[string]any{}); got != `{"ended":0,"remembered":true}` {
		t.Fatalf("the end of all: %s", got)
	}
	e.clock.Add(panel.EndRemembered)
	early["binding"] = early["binding"].(string) // the same binding, past its time
	e.mustStatus(e.post(PathRegister, early), http.StatusCreated)
}

// The door sends one more end for a binding the program already ended (a
// registration that connected after its window had ended), and relies on two
// answers: that end, and every one after it, answers 200 with remembered, never
// an error; and an ended sign-in stays ended under the same binding for at
// least 120 seconds: no request brings it back. Here: the sign-in is ended,
// ended again at once and at 119 and 120 seconds; at each moment a touch finds
// no sign-in, Lookup finds none, and a registration with the binding is
// refused as ended. Only past EndRemembered (300 seconds) is it registered.
func TestASecondEndIsRememberedAndAnEndedSignInStaysEnded(t *testing.T) {
	e := newEnv(t, panel.Options{})
	r := e.registration("ended")
	e.mustStatus(e.post(PathRegister, r), http.StatusCreated)
	b, _ := base64.RawURLEncoding.DecodeString(r["binding"].(string))
	end := func() string {
		t.Helper()
		a := e.post(PathEnd, map[string]any{"binding": r["binding"]})
		e.mustStatus(a, http.StatusOK)
		return strings.TrimSpace(a.body)
	}
	if got := end(); got != `{"ended":1,"remembered":true}` {
		t.Fatalf("the end of the live sign-in: %s", got)
	}
	stillEnded := func(when string) {
		t.Helper()
		a := e.post(PathTouch, map[string]any{"binding": r["binding"]})
		e.mustStatus(a, http.StatusOK)
		if got := strings.TrimSpace(a.body); got != `{"touched":0}` {
			t.Fatalf("%s: a touch: %s", when, got)
		}
		if e.reg.Lookup(b) != nil {
			t.Fatalf("%s: the ended sign-in is found", when)
		}
		a = e.post(PathRegister, r)
		e.mustStatus(a, http.StatusConflict)
		if got := a.errorOf(t); got.Code != CodeEnded {
			t.Fatalf("%s: a registration with the ended binding: %+v", when, got)
		}
	}
	if got := end(); got != `{"ended":0,"remembered":true}` {
		t.Fatalf("a second end of the ended binding: %s", got)
	}
	stillEnded("at once")
	e.clock.Add(119 * time.Second)
	stillEnded("at 119 seconds")
	if got := end(); got != `{"ended":0,"remembered":true}` {
		t.Fatalf("one more end at 119 seconds: %s", got)
	}
	// That end started the binding's time again (rememberLocked).
	e.clock.Add(120 * time.Second)
	stillEnded("120 seconds after the last end")
	e.clock.Add(panel.EndRemembered)
	e.mustStatus(e.post(PathRegister, r), http.StatusCreated)
}

// The door's presence: a live sign-in's idle limit restarts and the seconds
// left are said; a binding no live sign-in holds is answered touched 0, and
// nothing is made.
func TestTheDoorsPresenceOnTheControlSocket(t *testing.T) {
	e := newEnv(t, panel.Options{})
	r := e.registration("app") // idle 1800, life 43200
	e.mustStatus(e.post(PathRegister, r), http.StatusCreated)
	e.clock.Add(20 * time.Minute)
	touch := func(binding any) string {
		t.Helper()
		a := e.post(PathTouch, map[string]any{"binding": binding})
		e.mustStatus(a, http.StatusOK)
		return strings.TrimSpace(a.body)
	}
	if got := touch(r["binding"]); got != `{"touched":1,"idle":1800,"life":42000}` {
		t.Fatalf("a live sign-in: %s", got)
	}
	e.clock.Add(20 * time.Minute) // 40 minutes since the start, 20 since the touch
	b, _ := base64.RawURLEncoding.DecodeString(r["binding"].(string))
	if e.reg.Lookup(b) == nil {
		t.Fatal("the presence did not restart the idle limit")
	}
	if got := touch(e.newBinding()); got != `{"touched":0}` {
		t.Fatalf("an unknown binding: %s", got)
	}
	if e.reg.About().Signins != 1 {
		t.Fatalf("about: %+v", e.reg.About())
	}
	e.mustStatus(e.post(PathEnd, map[string]any{"binding": r["binding"]}), http.StatusOK)
	if got := touch(r["binding"]); got != `{"touched":0}` {
		t.Fatalf("an ended sign-in: %s", got)
	}
}
