package httpapi

import (
	"net/http"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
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
