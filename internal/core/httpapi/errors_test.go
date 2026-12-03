package httpapi

import (
	"net/http"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// A driver must describe its errors as *engine.Error. Any other error may hold
// anything, a password among it, so its text never leaves the program.
func TestAnErrorTheDriverDidNotDescribeIsNeverPassedOn(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	leak := e.secret(coretest.Undescribed)
	undescribed := func(rec interface{ Result() *http.Response }, body string) {
		t.Helper()
		if strings.Contains(body, leak) || strings.Contains(e.log.String(), leak) {
			t.Fatalf("the driver's own text was passed on: %s", body)
		}
	}
	values := map[string]string{"via": "network", "host": "db", "port": "1", "user": "undescribed"}

	// Opening a session: testing a connection, and opening a saved one.
	rec := e.do("POST", "/api/v1/connections/test", map[string]any{"driver": coretest.ID, "values": values,
		"secrets": map[string]string{"password": coretest.Password}})
	e.want(rec, http.StatusUnprocessableEntity, string(engine.CodeEngine), nil)
	undescribed(rec, rec.Body.String())
	var saved connectionJSON
	e.want(e.do("POST", "/api/v1/connections", map[string]any{"name": "u", "driver": coretest.ID, "values": values,
		"secrets": map[string]string{"password": coretest.Password}}), http.StatusCreated, "", &saved)
	rec = e.do("POST", "/api/v1/connections/"+saved.ID+"/open", nil)
	e.want(rec, http.StatusUnprocessableEntity, string(engine.CodeEngine), nil)
	undescribed(rec, rec.Body.String())

	// Listing.
	id := e.connection()
	rec = e.do("POST", "/api/v1/connections/"+id+"/list", map[string]any{"path": []string{"undescribed"}})
	e.want(rec, http.StatusUnprocessableEntity, string(engine.CodeEngine), nil)
	undescribed(rec, rec.Body.String())

	// A console statement, inside a run's answer.
	console := e.console(id)
	rec = e.do("POST", console+"/run", map[string]string{"script": "select 1; explode; select 2"})
	var ran runJSON
	e.want(rec, http.StatusOK, "", &ran)
	undescribed(rec, rec.Body.String())
	if len(ran.Results) != 2 || ran.Results[1].Error == nil || ran.Results[1].Error.Code != string(engine.CodeEngine) ||
		ran.Results[1].Error.Message == "" {
		t.Fatalf("the statement's error: %+v", ran.Results)
	}
}

// A key the request sends that is not a field of the form is named in the
// answer only when it looks like a field key: it may be a password typed into
// the wrong place.
func TestAKeyThatIsNotAFieldIsNotRepeated(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	pasted := e.secret("Typed-My-Password-Here-77")
	base := map[string]string{"via": "network", "host": "h", "port": "1", "user": "u"}
	with := func(extra string) map[string]string {
		v := map[string]string{}
		for k, x := range base {
			v[k] = x
		}
		v[extra] = "x"
		return v
	}
	for _, c := range []struct {
		name  string
		body  map[string]any
		field string
	}{
		{"in values", map[string]any{"name": "x", "driver": coretest.ID, "values": with(pasted)}, "values"},
		{"in secrets", map[string]any{"name": "x", "driver": coretest.ID, "values": base,
			"secrets": map[string]string{pasted: "x"}}, "secrets"},
		{"a plain key in values", map[string]any{"name": "x", "driver": coretest.ID, "values": with("colour")}, "colour"},
		{"a plain key in secrets", map[string]any{"name": "x", "driver": coretest.ID, "values": base,
			"secrets": map[string]string{"token": "x"}}, "token"},
	} {
		for _, path := range []string{"/api/v1/connections", "/api/v1/connections/test"} {
			body := map[string]any{}
			for k, v := range c.body {
				if path == "/api/v1/connections/test" && k == "name" {
					continue
				}
				body[k] = v
			}
			rec := e.do("POST", path, body)
			var refused errorBody
			e.want(rec, http.StatusBadRequest, codeInvalidRequest, &refused)
			if strings.Contains(rec.Body.String(), pasted) || strings.Contains(strings.ToLower(rec.Body.String()), "typed-my") {
				t.Fatalf("%s, %s: the key was repeated: %s", c.name, path, rec.Body.String())
			}
			if refused.Error.Field != c.field || !strings.Contains(refused.Error.Message, `"`+c.field+`"`) {
				t.Fatalf("%s, %s: field %q, message %q", c.name, path, refused.Error.Field, refused.Error.Message)
			}
		}
	}
}
