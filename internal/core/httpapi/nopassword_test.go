package httpapi

import (
	"net/http"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// A sign-in the engine let through without checking the password is refused
// by the driver with no_password_check (engine.Driver.Open), from an open, a
// test of a connection, and a console's own connection. The wire passes the
// code with 422 and the engine's message; a refused open or console leaves
// nothing open and takes no place (more such refusals than a sign-in may hold
// connections, consoles or tests, and the next good one is taken); and none of
// it counts as a wrong password of the tool's own sign-in.
func TestASignInWithoutAPasswordCheckIsPassedOnAndHoldsNothing(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	values := map[string]string{"via": "network", "host": "db", "port": "5432", "user": coretest.NoCheckUser}
	secrets := map[string]string{"password": coretest.Password}
	var nocheck connectionJSON
	e.want(e.do("POST", "/api/v1/connections", map[string]any{"name": "no check", "driver": coretest.ID, "values": values,
		"secrets": secrets}), http.StatusCreated, "", &nocheck)
	good := e.connection()
	check := func(what, method, path string, body any) {
		t.Helper()
		var out struct{ Error apiError }
		e.want(e.do(method, path, body), http.StatusUnprocessableEntity, string(engine.CodeNoPasswordCheck), &out)
		if out.Error.Message != coretest.NoCheckMessage {
			t.Fatalf("%s: the message %q", what, out.Error.Message)
		}
	}
	for range work.MaxConnections + 1 {
		check("an open", "POST", "/api/v1/connections/"+nocheck.ID+"/open", nil)
	}
	for range work.MaxTests + 1 {
		check("a test", "POST", "/api/v1/connections/test", map[string]any{"driver": coretest.ID, "values": values, "secrets": secrets})
	}
	if n := e.drv.OpenSessions(); n != 0 {
		t.Fatalf("%d sessions open after refused opens", n)
	}
	ws := e.auth.Current().Attached().(*work.Workspace)
	if ws.IsOpen(nocheck.ID) {
		t.Fatal("the refused connection is open")
	}
	for range work.MaxConsolesPerConnection + 1 {
		check("a console", "POST", "/api/v1/connections/"+good+"/consoles", map[string]any{"path": []string{coretest.NoCheckUser}})
	}
	if n := e.drv.OpenConsoles(); n != 0 {
		t.Fatalf("%d consoles open after refused ones", n)
	}
	// Each loop above made one more refusal than its places hold, so a
	// refusal that kept its place would have been answered with too_many_*.
	// A good console is taken.
	e.console(good)
	// Not a wrong password of the tool's own sign-in: after all of them,
	// four wrong passwords and the right one are each answered at once, as
	// they are only when the count of wrong ones in a row (five before the
	// sign-in is held back) started from none.
	e.want(e.do("POST", "/api/v1/sign-out", nil), http.StatusNoContent, "", nil)
	for range 4 {
		e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": "not the password"}), http.StatusUnauthorized, codeWrongPassword, nil)
	}
	e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": adminPassword}), http.StatusNoContent, "", nil)
}

// A connection stored without a password, as a version before the password
// field was required wrote one (its record holds no sealed secret), is still
// listed, can still be opened (the driver then refuses the sign-in with
// no_password_check, before any connection is made) and deleted, and no edit
// is taken, not even a new name alone, until the password is typed: each is
// refused with `the field "password" is required` (updateConnection).
func TestAConnectionStoredWithoutAPassword(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	values := map[string]string{"via": "network", "host": "db", "port": "5432", "user": "app"}
	old, err := e.auth.Current().Create(standalone.Draft{Name: "older", Driver: coretest.ID, Values: values})
	if err != nil {
		t.Fatal(err)
	}
	if len(old.SecretsSet) != 0 {
		t.Fatalf("the connection was stored with the secrets %v", old.SecretsSet)
	}

	var list []connectionJSON
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusOK, "", &list)
	if len(list) != 1 || list[0].ID != old.ID || list[0].Name != "older" || len(list[0].SecretsSet) != 0 {
		t.Fatalf("the list: %+v", list)
	}

	var refused struct{ Error apiError }
	e.want(e.do("POST", "/api/v1/connections/"+old.ID+"/open", nil), http.StatusUnprocessableEntity,
		string(engine.CodeNoPasswordCheck), &refused)
	if refused.Error.Message != coretest.NoPasswordMessage {
		t.Fatalf("the open's message: %q", refused.Error.Message)
	}
	if n := e.drv.OpenSessions(); n != 0 {
		t.Fatalf("%d sessions open after the refused open", n)
	}

	other := map[string]string{"via": "network", "host": "db2", "port": "5432", "user": "app"}
	for _, edit := range []map[string]any{
		{"name": "renamed", "driver": coretest.ID, "values": values},
		{"name": "older", "driver": coretest.ID, "values": values},
		{"name": "older", "driver": coretest.ID, "values": values, "secrets": map[string]string{"password": ""}},
		{"name": "renamed", "driver": coretest.ID, "values": other, "secrets": map[string]string{}},
	} {
		var out struct{ Error apiError }
		e.want(e.put(old.ID, edit), http.StatusBadRequest, codeInvalidRequest, &out)
		if out.Error.Field != "password" || out.Error.Message != `the field "password" is required` {
			t.Fatalf("the edit %v: %+v", edit, out.Error)
		}
	}
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusOK, "", &list)
	if len(list) != 1 || list[0].Name != "older" || list[0].Version != old.Version || list[0].Values["host"] != "db" {
		t.Fatalf("after the refused edits: %+v", list)
	}

	e.want(e.do("DELETE", "/api/v1/connections/"+old.ID, nil), http.StatusNoContent, "", nil)
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusOK, "", &list)
	if len(list) != 0 {
		t.Fatalf("after the delete: %+v", list)
	}
}
