package control

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/panel"
	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/product"
)

// signInEnv is env with a sign-in at registration as the HTTP side makes it:
// the registration's connection opened with the panel's options through the
// contract, and attached to the sign-in.
func signInEnv(t *testing.T) (*env, *[]engine.OpenOptions) {
	e := newEnv(t, panel.Options{})
	drv := coretest.New()
	var asked []engine.OpenOptions
	e.reg.SetSignIn(func(ctx context.Context, si *panel.Signin) error {
		target, secrets, err := si.Resolve(si.Connection().ID)
		if err != nil {
			return err
		}
		o := engine.OpenOptions{Connections: si.Connections(), RefusePrivileged: true}
		asked = append(asked, o)
		s, err := engine.OpenWith(ctx, drv, target, secrets, o)
		if err != nil {
			return err
		}
		si.Attach(s)
		return nil
	})
	return e, &asked
}

// A registration signs in before it answers, and one that cannot registers
// nothing and answers with the sign-in's code, its status and the program's own
// words, never the server's.
func TestARegistrationThatCannotSignInAnswersItsCode(t *testing.T) {
	e, _ := signInEnv(t)
	for _, c := range []struct {
		user, password string
		status         int
		code           string
		rights         []string
	}{
		{"ada", "wrong", http.StatusUnprocessableEntity, CodePasswordRefused, nil},
		{coretest.NoCheckUser, coretest.Password, http.StatusUnprocessableEntity, CodeNoPasswordCheck, nil},
		{coretest.PrivilegedUser, coretest.Password, http.StatusUnprocessableEntity, CodePrivilegedUser, coretest.PrivilegedDetails},
		{coretest.LimitedUser, coretest.Password, http.StatusServiceUnavailable, CodeConnectionLimit, nil},
		{coretest.UnreachableUser, coretest.Password, http.StatusBadGateway, CodeUnreachable, nil},
		{"undescribed", coretest.Password, http.StatusBadGateway, CodeSignInFailed, nil},
	} {
		r := e.registration(c.user)
		r["secrets"] = map[string]string{"password": c.password}
		a := e.post(PathRegister, r)
		var body struct{ Error errorJSON }
		decode(t, a, &body)
		if a.status != c.status || body.Error.Code != c.code || !slices.Equal(body.Error.Rights, c.rights) {
			t.Fatalf("%s: %d %s", c.user, a.status, a.body)
		}
		if strings.Contains(a.body, "authentication failed") || strings.Contains(a.body, "for role") || strings.Contains(a.body, "connection refused") {
			t.Fatalf("%s: the answer carries the server's text: %s", c.user, a.body)
		}
		if strings.Contains(a.body, coretest.Undescribed) || (c.code == CodeSignInFailed && body.Error.EngineCode != "") {
			// An error that is no engine error has no code to give, and
			// its text is never shown.
			t.Fatalf("%s: %s", c.user, a.body)
		}
	}
	if n := e.reg.About().Signins; n != 0 {
		t.Fatalf("%d sign-ins were registered", n)
	}
}

// The registration's connections reach the sign-in: 1 when not given, 1 or 2
// when given, anything else refused before anything is opened.
func TestARegistrationGivesItsConnections(t *testing.T) {
	e, asked := signInEnv(t)
	a := e.post(PathRegister, e.registration("ada"))
	e.mustStatus(a, http.StatusCreated)
	r := e.registration("bob")
	r["connections"] = 2
	e.mustStatus(e.post(PathRegister, r), http.StatusCreated)
	if len(*asked) != 2 || (*asked)[0].Connections != 1 || (*asked)[1].Connections != 2 {
		t.Fatalf("the sign-ins were opened with %+v", *asked)
	}
	for _, bad := range []any{0, 3, -1, 1.5, "1", nil, 1 << 40} {
		r := e.registration("cy")
		r["connections"] = bad
		a := e.post(PathRegister, r)
		var body struct{ Error errorJSON }
		decode(t, a, &body)
		if a.status != http.StatusUnprocessableEntity || body.Error.Code != CodeInvalidField || body.Error.Field != "connections" {
			t.Fatalf("connections %v: %d %s", bad, a.status, a.body)
		}
	}
	if len(*asked) != 2 {
		t.Fatalf("a refused registration was opened: %+v", *asked)
	}
}

// A sign-in ended while it signs in is answered as ended.
func TestARegistrationEndedWhileItSignsInAnswersEnded(t *testing.T) {
	e := newEnv(t, panel.Options{})
	e.reg.SetSignIn(func(ctx context.Context, si *panel.Signin) error {
		e.reg.EndAll()
		return nil
	})
	a := e.post(PathRegister, e.registration("ada"))
	var body struct{ Error errorJSON }
	decode(t, a, &body)
	if a.status != http.StatusConflict || body.Error.Code != CodeEnded {
		t.Fatalf("%d %s", a.status, a.body)
	}
}

// Every engine code a sign-in may end with has its answer; a time limit is
// time_limit with the bound.
func TestEverySignInCodeHasItsAnswer(t *testing.T) {
	for code, want := range map[engine.Code]struct {
		status int
		code   string
	}{
		engine.CodeSignIn:            {http.StatusUnprocessableEntity, CodePasswordRefused},
		engine.CodeNoPasswordCheck:   {http.StatusUnprocessableEntity, CodeNoPasswordCheck},
		engine.CodePrivileged:        {http.StatusUnprocessableEntity, CodePrivilegedUser},
		engine.CodeDatabaseNotListed: {http.StatusUnprocessableEntity, CodeDatabaseNotListed},
		engine.CodeConnectionLimit:   {http.StatusServiceUnavailable, CodeConnectionLimit},
		engine.CodeUnreachable:       {http.StatusBadGateway, CodeUnreachable},
		engine.CodeTLS:               {http.StatusBadGateway, CodeTLSFailed},
		engine.CodeTimeLimit:         {http.StatusGatewayTimeout, CodeTimeLimit},
		engine.CodeEngine:            {http.StatusBadGateway, CodeSignInFailed},
		engine.CodeConnectionLost:    {http.StatusBadGateway, CodeSignInFailed},
	} {
		status, answer := signInAnswer(&panel.SignInError{Err: &engine.Error{Code: code, Message: "secret text"}})
		data, _ := json.Marshal(answer)
		var body struct{ Error errorJSON }
		_ = json.Unmarshal(data, &body)
		if status != want.status || body.Error.Code != want.code || strings.Contains(string(data), "secret text") {
			t.Fatalf("%s: %d %s", code, status, data)
		}
		if want.code == CodeSignInFailed && body.Error.EngineCode != string(code) {
			t.Fatalf("%s: the engine code: %s", code, data)
		}
		if want.code == CodeTimeLimit && body.Error.Limit != int(panel.SignInWait.Seconds()) {
			t.Fatalf("time limit without its bound: %s", data)
		}
	}
	status, answer := signInAnswer(&panel.SignInError{Err: &engine.Error{Code: engine.CodeStopped}, TimedOut: true})
	if data, _ := json.Marshal(answer); status != http.StatusGatewayTimeout || !strings.Contains(string(data), CodeTimeLimit) {
		t.Fatalf("a sign-in past its bound: %d %s", status, data)
	}
}

// A sign-in the driver refused because the database user's rights reach a
// database outside the registration's is database_not_listed (422), with the
// driver's stable words as rights and the program's own words, never the
// driver's text; a registration refused so registers nothing.
func TestADatabaseNotListedAnswersItsCodeAndRights(t *testing.T) {
	status, answer := signInAnswer(&panel.SignInError{Err: &engine.Error{Code: engine.CodeDatabaseNotListed, Position: -1,
		Message: "secret text naming `other_db`", Details: []string{"schema", "Not A Word", "global"}}})
	data, _ := json.Marshal(answer)
	var body struct{ Error errorJSON }
	if err := json.Unmarshal(data, &body); err != nil {
		t.Fatal(err)
	}
	if status != http.StatusUnprocessableEntity || body.Error.Code != CodeDatabaseNotListed ||
		!slices.Equal(body.Error.Rights, []string{"schema", "global"}) || body.Error.EngineCode != "" ||
		strings.Contains(string(data), "secret text") || strings.Contains(string(data), "other_db") ||
		!strings.Contains(body.Error.Message, "outside the databases this registration lists") ||
		!strings.HasSuffix(body.Error.Message, "Nothing was registered") {
		t.Fatalf("%d %s", status, data)
	}
	t.Logf("the answer: %d %s", status, data)

	e := newEnv(t, panel.Options{})
	e.reg.SetSignIn(func(context.Context, *panel.Signin) error {
		return &engine.Error{Code: engine.CodeDatabaseNotListed, Position: -1, Message: "refused", Details: []string{"role"}}
	})
	a := e.post(PathRegister, e.registration("ada"))
	var got struct{ Error errorJSON }
	decode(t, a, &got)
	if a.status != http.StatusUnprocessableEntity || got.Error.Code != CodeDatabaseNotListed || !slices.Equal(got.Error.Rights, []string{"role"}) {
		t.Fatalf("a registration: %d %s", a.status, a.body)
	}
	if n := e.reg.About().Signins; n != 0 {
		t.Fatalf("%d sign-ins were registered", n)
	}
}

// about tells the version the program was built with: the version a release
// writes into the program (product.Version, set at build), exactly.
func TestAboutTellsTheVersionTheProgramWasBuiltWith(t *testing.T) {
	saved := product.Version
	product.Version = "9.8.7"
	t.Cleanup(func() { product.Version = saved })
	e := newEnv(t, panel.Options{})
	a := e.post(PathAbout, map[string]any{})
	e.mustStatus(a, http.StatusOK)
	var got aboutAnswer
	decode(t, a, &got)
	if got.Version != "9.8.7" || got.Product != product.Name {
		t.Fatalf("about: %+v", got)
	}
}
