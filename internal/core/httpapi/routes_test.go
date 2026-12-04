package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
)

func TestDriversAndTexts(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	var drivers []driverJSON
	e.want(e.do("GET", "/api/v1/drivers", nil), http.StatusOK, "", &drivers)
	if len(drivers) != 1 {
		t.Fatalf("drivers: %+v", drivers)
	}
	d := drivers[0]
	if d.ID != coretest.ID || d.Name != "Stub" || len(d.Levels) != 1 || d.Levels[0].Kind != "database" || d.Levels[0].Title != "stub.level.database" {
		t.Fatalf("driver: %+v", d)
	}
	kinds := map[string]string{}
	for _, f := range d.Form {
		kinds[f.Key] = f.Kind
	}
	for key, kind := range map[string]string{"via": "choice", "host": "text", "port": "number", "socket": "path", "password": "secret", "compress": "toggle"} {
		if kinds[key] != kind {
			t.Errorf("field %q has kind %q, want %q", key, kinds[key], kind)
		}
	}
	host := d.Form[1]
	if host.ShownWhen == nil || host.ShownWhen.Key != "via" || strings.Join(host.ShownWhen.Values, ",") != "network" || !host.Required {
		t.Errorf("host field: %+v", host)
	}
	if d.Form[0].Default != "network" || len(d.Form[0].Choices) != 2 || d.Form[0].Choices[1].Label != "stub.via.socket" {
		t.Errorf("via field: %+v", d.Form[0])
	}
	support := map[string]string{}
	for _, f := range d.Features {
		support[f.ID] = f.Support
	}
	if support["data.read"] != "supported" || support["connect.tls"] != "not_supported" || support["activity.list"] != "differs" {
		t.Errorf("features: %+v", d.Features)
	}
	if len(d.OwnFeatures) != 1 || d.OwnFeatures[0].ID != "stub:pages" {
		t.Errorf("own features: %+v", d.OwnFeatures)
	}

	var texts map[string]string
	e.want(e.do("GET", "/api/v1/texts/tr", nil), http.StatusOK, "", &texts)
	if texts["stub.host"] != "tr:stub.host" {
		t.Fatalf("texts: %v", texts)
	}
	e.want(e.do("GET", "/api/v1/texts/xx", nil), http.StatusNotFound, codeNotFound, nil)
}

func TestSavedConnections(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	other := e.secret("Second-Engine-Secret-55")
	id := e.connection()

	var list []connectionJSON
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusOK, "", &list)
	if len(list) != 1 || list[0].ID != id || list[0].Driver != coretest.ID || list[0].Values["host"] != "db" ||
		strings.Join(list[0].SecretsSet, ",") != "password" {
		t.Fatalf("list: %+v", list)
	}

	// Open it, then rename it: the open engine session is closed, and the
	// password, whose settings did not change, is kept.
	e.want(e.do("POST", "/api/v1/connections/"+id+"/open", nil), http.StatusOK, "", nil)
	edit := map[string]any{"name": "renamed", "driver": coretest.ID,
		"values": map[string]string{"via": "network", "host": "db", "port": "5432", "user": "app"}}
	var c connectionJSON
	e.want(e.put(id, edit), http.StatusOK, "", &c)
	if c.Name != "renamed" || strings.Join(c.SecretsSet, ",") != "password" {
		t.Fatalf("a new name without secrets: %+v", c)
	}
	if e.drv.OpenSessions() != 0 {
		t.Fatal("editing did not close the open session")
	}
	e.want(e.do("POST", "/api/v1/connections/"+id+"/open", nil), http.StatusOK, "", nil)

	// A new host with the password sent again.
	edit["values"] = map[string]string{"via": "network", "host": "db2", "port": "1", "user": "app"}
	edit["secrets"] = map[string]string{"password": coretest.Password}
	e.want(e.put(id, edit), http.StatusOK, "", &c)
	if c.Values["host"] != "db2" || strings.Join(c.SecretsSet, ",") != "password" {
		t.Fatalf("an edit with the password: %+v", c)
	}
	e.want(e.do("POST", "/api/v1/connections/"+id+"/open", nil), http.StatusOK, "", nil)
	sessions := e.drv.Sessions()
	if got := sessions[len(sessions)-1].Target().Values["host"]; got != "db2" {
		t.Fatalf("opened with host %q", got)
	}

	edit["secrets"] = map[string]string{"password": other}
	e.want(e.put(id, edit), http.StatusOK, "", &c)
	e.want(e.do("POST", "/api/v1/connections/"+id+"/open", nil), http.StatusUnprocessableEntity, "sign_in_refused", nil)

	// The password is required: sent as "" it is refused as a missing
	// field is, and the stored one stays.
	edit["secrets"] = map[string]string{"password": ""}
	var refused errorBody
	e.want(e.put(id, edit), http.StatusBadRequest, codeInvalidRequest, &refused)
	if refused.Error.Field != "password" || refused.Error.Message != `the field "password" is required` || refused.Error.Limit != 0 {
		t.Fatalf("an empty required secret: %+v", refused.Error)
	}

	e.want(e.put("nope", edit), http.StatusNotFound, codeNotFound, nil)
	e.want(e.do("POST", "/api/v1/connections/"+id+"/open", nil), http.StatusUnprocessableEntity, "sign_in_refused", nil)

	edit["secrets"] = map[string]string{"password": coretest.Password}
	e.want(e.put(id, edit), http.StatusOK, "", nil)
	e.console(id)
	e.want(e.do("DELETE", "/api/v1/connections/"+id, nil), http.StatusNoContent, "", nil)
	if e.drv.OpenSessions() != 0 || e.drv.OpenConsoles() != 0 {
		t.Fatal("deleting did not close the open session and its console")
	}
	e.want(e.do("DELETE", "/api/v1/connections/"+id, nil), http.StatusNotFound, codeNotFound, nil)
	e.want(e.do("POST", "/api/v1/connections/"+id+"/open", nil), http.StatusNotFound, codeNotFound, nil)
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusOK, "", &list)
	if len(list) != 0 {
		t.Fatalf("list after delete: %+v", list)
	}
}

// A stored password is never sent to settings it was not saved for: an edit
// that changes the driver or any value must carry it again, or clear it.
func TestChangingAConnectionsSettingsNeedsItsSecretAgain(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	values := func() map[string]string {
		return map[string]string{"via": "network", "host": "db", "port": "5432", "user": "app"}
	}
	for _, c := range []struct {
		name   string
		change func(map[string]string)
	}{
		{"another host", func(v map[string]string) { v["host"] = "elsewhere.example" }},
		{"another port", func(v map[string]string) { v["port"] = "6432" }},
		{"a value added", func(v map[string]string) { v["compress"] = "true" }},
		{"a value removed", func(v map[string]string) {
			delete(v, "port")
			v["via"] = "socket"
			v["socket"] = "/s"
			delete(v, "host")
		}},
		{"a value emptied", func(v map[string]string) { v["user"] = "app"; v["compress"] = "" }},
	} {
		v := values()
		c.change(v)
		rec := e.put(id, map[string]any{"name": "main", "driver": coretest.ID, "values": v})
		var refused errorBody
		e.want(rec, http.StatusUnprocessableEntity, codeSecretRequired, &refused)
		if refused.Error.Field != "password" || !strings.Contains(refused.Error.Message, `"password"`) {
			t.Fatalf("%s: %+v", c.name, refused.Error)
		}
	}
	// Nothing was changed: the connection still opens where it was saved.
	var list []connectionJSON
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusOK, "", &list)
	if len(list) != 1 || list[0].Values["host"] != "db" || list[0].Values["port"] != "5432" || len(list[0].Values) != 4 ||
		strings.Join(list[0].SecretsSet, ",") != "password" {
		t.Fatalf("a refused edit changed the connection: %+v", list)
	}
	e.want(e.do("POST", "/api/v1/connections/"+id+"/open", nil), http.StatusOK, "", nil)

	// Cleared on purpose, the change is refused too: the password is
	// required, so "" is no password (invalid_request, as a missing field).
	moved := values()
	moved["host"] = "elsewhere.example"
	var refused errorBody
	e.want(e.put(id, map[string]any{"name": "main", "driver": coretest.ID, "values": moved,
		"secrets": map[string]string{"password": ""}}), http.StatusBadRequest, codeInvalidRequest, &refused)
	if refused.Error.Field != "password" || refused.Error.Message != `the field "password" is required` {
		t.Fatalf("an edit that cleared the password: %+v", refused.Error)
	}
	for _, s := range e.drv.Sessions() {
		if s.Target().Values["host"] == "elsewhere.example" {
			t.Fatal("the password saved for one host was sent to another")
		}
	}
	// Sent again, the change is taken.
	var c connectionJSON
	e.want(e.put(id, map[string]any{"name": "main", "driver": coretest.ID, "values": moved,
		"secrets": map[string]string{"password": coretest.Password}}), http.StatusOK, "", &c)
	if c.Values["host"] != "elsewhere.example" || strings.Join(c.SecretsSet, ",") != "password" {
		t.Fatalf("an edit with the password sent again: %+v", c)
	}
}

func TestAConnectionIsCheckedAgainstItsForm(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	base := func() map[string]any {
		return map[string]any{"name": "x", "driver": coretest.ID,
			"values": map[string]string{"via": "network", "host": "h", "port": "1", "user": "u"}}
	}
	cases := []struct {
		name   string
		change func(map[string]any)
		field  string
	}{
		{"no name", func(b map[string]any) { b["name"] = " " }, "name"},
		{"an unknown driver", func(b map[string]any) { b["driver"] = "nope" }, "driver"},
		{"an unknown key", func(b map[string]any) { b["values"].(map[string]string)["colour"] = "red" }, "values"},
		{"a secret in values", func(b map[string]any) { b["values"].(map[string]string)["password"] = "x" }, "password"},
		{"a value in secrets", func(b map[string]any) { b["secrets"] = map[string]string{"user": "x"} }, "user"},
		{"a required field missing", func(b map[string]any) { delete(b["values"].(map[string]string), "host") }, "host"},
		{"a choice outside its choices", func(b map[string]any) { b["values"].(map[string]string)["via"] = "pigeon" }, "via"},
		{"a number that is not one", func(b map[string]any) { b["values"].(map[string]string)["port"] = "x1" }, "port"},
	}
	for _, c := range cases {
		for _, route := range []struct{ method, path string }{
			{"POST", "/api/v1/connections"},
			{"POST", "/api/v1/connections/test"},
		} {
			body := base()
			if route.path == "/api/v1/connections/test" {
				if c.field == "name" {
					continue
				}
				delete(body, "name")
			}
			c.change(body)
			rec := e.do(route.method, route.path, body)
			e.want(rec, http.StatusBadRequest, codeInvalidRequest, nil)
			if !strings.Contains(rec.Body.String(), `\"`+c.field+`\"`) {
				t.Errorf("%s, %s: the message does not name %q: %s", c.name, route.path, c.field, rec.Body.String())
			}
		}
	}
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusOK, "", nil)
}

func TestTestingAConnectionSavesNothing(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	wrong := e.secret("Wrong-Engine-Password-31")
	body := map[string]any{"driver": coretest.ID,
		"values":  map[string]string{"via": "network", "host": "h", "port": "1", "user": "u"},
		"secrets": map[string]string{"password": coretest.Password}}
	var out testJSON
	e.want(e.do("POST", "/api/v1/connections/test", body), http.StatusOK, "", &out)
	if out.Server.Product != "Stub" || out.Server.User != "u" {
		t.Fatalf("test: %+v", out)
	}
	if e.drv.OpenSessions() != 0 {
		t.Fatal("the test left a session open")
	}
	body["secrets"] = map[string]string{"password": wrong}
	rec := e.do("POST", "/api/v1/connections/test", body)
	var refused errorBody
	e.want(rec, http.StatusUnprocessableEntity, "sign_in_refused", &refused)
	if refused.Error.State != "28P01" || !strings.Contains(refused.Error.Message, "authentication failed") || refused.Error.Position != -1 {
		t.Fatalf("the engine's error did not pass through: %+v", refused.Error)
	}
	var list []connectionJSON
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusOK, "", &list)
	if len(list) != 0 {
		t.Fatal("testing saved a connection")
	}
}

func TestBrowsingAndReading(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	base := "/api/v1/connections/" + id

	var opened openJSON
	e.want(e.do("POST", base+"/open", nil), http.StatusOK, "", &opened)
	if opened.Server.Product != "Stub" || opened.Server.User != "app" || len(opened.Levels) != 1 {
		t.Fatalf("open: %+v", opened)
	}
	if last := opened.Features[len(opened.Features)-1]; last.ID != "stub:pages" || opened.Features[0].ID != "tree.browse" {
		t.Fatalf("features in the wrong order: %+v", opened.Features)
	}

	var listed listJSON
	e.want(e.do("POST", base+"/list", map[string]any{"path": []string{}}), http.StatusOK, "", &listed)
	if len(listed.Objects) != 1 || listed.Objects[0].Name != "app" || !listed.Objects[0].Container || listed.Objects[0].Kind != "database" {
		t.Fatalf("list: %+v", listed)
	}
	e.want(e.do("POST", base+"/list", map[string]any{"path": []string{"app"}, "kinds": []string{"view"}}), http.StatusOK, "", &listed)
	if len(listed.Objects) != 1 || listed.Objects[0].Name != "v" {
		t.Fatalf("views: %+v", listed)
	}
	e.want(e.do("POST", base+"/list", map[string]any{"path": []string{"nope"}}), http.StatusUnprocessableEntity, "not_found", nil)

	var described struct {
		Columns []map[string]any `json:"columns"`
		Key     []string         `json:"key"`
		Comment string           `json:"comment"`
	}
	e.want(e.do("POST", base+"/describe", map[string]any{"path": []string{"app"}, "kind": "table", "name": "t"}), http.StatusOK, "", &described)
	if len(described.Columns) != 2 || described.Columns[0]["class"] != "integer" || described.Columns[0]["default"] != "0" ||
		described.Columns[1]["default"] != nil || strings.Join(described.Key, ",") != "id" {
		t.Fatalf("describe: %+v", described)
	}

	rel := map[string]any{"path": []string{"app"}, "kind": "table", "name": "t"}
	var read readJSON
	e.want(e.do("POST", base+"/read", map[string]any{"relation": rel,
		"filter": []map[string]string{{"column": "id", "op": "gt", "value": "0"}},
		"sort":   []map[string]any{{"column": "id", "descending": true}}}), http.StatusOK, "", &read)
	if len(read.Rows) != 3 || read.More || !read.Rows[1][1].Null || read.Rows[0][1].Text != "one" {
		t.Fatalf("read: %+v", read)
	}
	sessions := e.drv.Sessions()
	last := sessions[len(sessions)-1].LastRead()
	if last.Limits.MaxRows != 100 || last.Limits.MaxCellBytes != 4096 || last.Limits.Timeout != 30*time.Second ||
		len(last.Filter) != 1 || last.Filter[0].Op != 5 || !last.Sort[0].Descending {
		t.Fatalf("the read was asked with %+v", last)
	}
	e.want(e.do("POST", base+"/read", map[string]any{"relation": rel, "page_size": 2}), http.StatusOK, "", &read)
	if len(read.Rows) != 2 || !read.More {
		t.Fatalf("a page of two: %+v", read)
	}
	e.want(e.do("POST", base+"/read", map[string]any{"relation": rel, "page_size": 500}), http.StatusOK, "", nil)
	e.want(e.do("POST", base+"/read", map[string]any{"relation": rel, "page_size": 501}), http.StatusBadRequest, codeInvalidRequest, nil)
	e.want(e.do("POST", base+"/read", map[string]any{"relation": rel, "offset": -1}), http.StatusBadRequest, codeInvalidRequest, nil)
	e.want(e.do("POST", base+"/read", map[string]any{"relation": rel,
		"filter": []map[string]string{{"column": "id", "op": "like", "value": "0"}}}), http.StatusBadRequest, codeInvalidRequest, nil)

	var counted countJSON
	e.want(e.do("POST", base+"/count", map[string]any{"relation": rel, "estimate": true}), http.StatusOK, "", &counted)
	if counted.Rows != 3 || !counted.Estimated {
		t.Fatalf("count: %+v", counted)
	}

	var activity activityListJSON
	e.want(e.do("GET", base+"/activity", nil), http.StatusOK, "", &activity)
	if activity.Activity == nil || len(activity.Activity) != 0 {
		t.Fatalf("activity: %+v", activity)
	}
	e.want(e.do("POST", base+"/activity/stop", map[string]string{"id": "nope"}), http.StatusUnprocessableEntity, "not_found", nil)

	e.want(e.do("POST", base+"/close", nil), http.StatusNoContent, "", nil)
	if e.drv.OpenSessions() != 0 {
		t.Fatal("close left the session open")
	}
	e.want(e.do("POST", "/api/v1/connections/nope/close", nil), http.StatusNotFound, codeNotFound, nil)
}

type confirmation struct {
	Error        apiError        `json:"error"`
	Statements   []statementJSON `json:"statements"`
	Confirmation string          `json:"confirmation"`
}

func TestDestructiveStatementsAreConfirmed(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	console := e.console(id)
	other := e.console(id)

	var ran runJSON
	e.want(e.do("POST", console+"/run", map[string]string{"script": "select 1; insert into t values (1)"}), http.StatusOK, "", &ran)
	if len(ran.Results) != 2 || ran.Results[0].Statement.Effect != "read" || ran.Results[1].Statement.Effect != "write" {
		t.Fatalf("a script needing no confirmation: %+v", ran)
	}
	if set := ran.Results[0].Sets[0]; len(set.Rows) != 2 || set.Columns[0].Name != "n" || set.Affected != -1 {
		t.Fatalf("a select: %+v", set)
	}
	if set := ran.Results[1].Sets[0]; set.Columns != nil || set.Affected != 1 || set.Messages[0] != "NOTICE: done" {
		t.Fatalf("an insert: %+v", set)
	}
	if ran.Results[0].Error != nil {
		t.Fatal("a statement that worked carries an error")
	}
	// The other console has run as many scripts, so only its identity tells
	// the two apart.
	e.want(e.do("POST", other+"/run", map[string]string{"script": "select 1"}), http.StatusOK, "", nil)

	script := "select 1;\ndelete from t; mystery statement"
	var asked confirmation
	e.want(e.do("POST", console+"/run", map[string]string{"script": script}), http.StatusConflict, codeConfirmationRequired, &asked)
	if len(asked.Statements) != 2 || asked.Statements[0].Text != "delete from t" || asked.Statements[0].Effect != "destructive" ||
		asked.Statements[0].Offset != 10 || asked.Statements[1].Effect != "unknown" || asked.Confirmation == "" {
		t.Fatalf("confirmation asked: %+v", asked)
	}
	token := asked.Confirmation

	// Each is asked about again. A run the console takes with a confirmation
	// spends the one then current, so each is sent with a token given for it,
	// made wrong in one way.
	fresh := func() string {
		var a confirmation
		e.want(e.do("POST", console+"/run", map[string]string{"script": script}), http.StatusConflict, codeConfirmationRequired, &a)
		return a.Confirmation
	}
	tampered := func(t string) string {
		b := []byte(t)
		b[0] ^= 2
		return string(b)
	}
	for _, bad := range []struct {
		path, script string
		token        func() string
	}{
		{other, script, func() string { return token }},
		{console, script, func() string { return tampered(fresh()) }},
		{console, script, func() string { return "not-a-token" }},
		{console, "delete from t", fresh},
		{console, script + ";", fresh},
		{console, script, func() string { return token }},
	} {
		e.want(e.do("POST", bad.path+"/run", map[string]string{"script": bad.script, "confirmation": bad.token()}),
			http.StatusConflict, codeConfirmationRequired, nil)
	}
	token = fresh()
	for _, k := range e.drv.Sessions()[0].Consoles() {
		for _, st := range k.Ran() {
			if strings.HasPrefix(st, "delete") || strings.HasPrefix(st, "mystery") {
				t.Fatalf("%q ran without confirmation", st)
			}
		}
	}

	e.want(e.do("POST", console+"/run", map[string]string{"script": script, "confirmation": token}), http.StatusOK, "", &ran)
	if len(ran.Results) != 3 {
		t.Fatalf("the confirmed script: %+v", ran)
	}
	// Good for one run.
	e.want(e.do("POST", console+"/run", map[string]string{"script": script, "confirmation": token}), http.StatusConflict, codeConfirmationRequired, nil)

	e.want(e.do("POST", console+"/run", map[string]string{"script": "  "}), http.StatusBadRequest, codeInvalidRequest, nil)
	e.want(e.do("POST", console+"/run", map[string]string{"script": " ; ; "}), http.StatusBadRequest, codeInvalidRequest, nil)
}

func TestAScriptStopsAtItsFirstError(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	console := e.console(e.connection())
	var ran runJSON
	e.want(e.do("POST", console+"/run", map[string]string{"script": "begin; fail here; select 1"}), http.StatusOK, "", &ran)
	if len(ran.Results) != 2 || ran.Results[1].Error == nil || ran.Results[1].Error.Code != "statement_rejected" ||
		ran.Results[1].Error.State != "42601" || ran.Results[1].Error.Position != 8 || !ran.InTransaction {
		t.Fatalf("results: %+v", ran)
	}
	var st consoleStatusJSON
	e.want(e.do("GET", console, nil), http.StatusOK, "", &st)
	if st.Running || !st.InTransaction {
		t.Fatalf("status: %+v", st)
	}
}

// runAsync starts a run and returns its answer when it ends.
func (e *env) runAsync(console, script string) chan *httptest.ResponseRecorder {
	done := make(chan *httptest.ResponseRecorder, 1)
	req := e.request("POST", console+"/run", map[string]string{"script": script})
	go func() { done <- e.send(req) }()
	return done
}

func (e *env) waitRunning(console string) {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rec := httptest.NewRecorder()
		e.srv.ServeHTTP(rec, e.request("GET", console, nil))
		var st consoleStatusJSON
		_ = json.Unmarshal(rec.Body.Bytes(), &st)
		if st.Running {
			time.Sleep(20 * time.Millisecond)
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	e.t.Fatal("the run never started")
}

func TestOneRunAtATimeAndStoppingIt(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	console := e.console(id)
	done := e.runAsync(console, "sleep 30; select 1")
	e.waitRunning(console)

	e.want(e.do("POST", console+"/run", map[string]string{"script": "select 1"}), http.StatusConflict, codeBusy, nil)
	var activity activityListJSON
	e.want(e.do("GET", "/api/v1/connections/"+id+"/activity", nil), http.StatusOK, "", &activity)
	if len(activity.Activity) != 1 || activity.Activity[0].Statement != "sleep 30" || !activity.Activity[0].Own {
		t.Fatalf("activity: %+v", activity)
	}
	e.want(e.do("POST", console+"/stop", nil), http.StatusNoContent, "", nil)
	var ran runJSON
	select {
	case rec := <-done:
		e.want(rec, http.StatusOK, "", &ran)
	case <-time.After(5 * time.Second):
		t.Fatal("stop did not end the run")
	}
	if len(ran.Results) != 1 || ran.Results[0].Error == nil || ran.Results[0].Error.Code != "stopped" {
		t.Fatalf("a stopped run: %+v", ran)
	}

	// Stopping through the activity list.
	done = e.runAsync(console, "sleep 30")
	e.waitRunning(console)
	e.want(e.do("GET", "/api/v1/connections/"+id+"/activity", nil), http.StatusOK, "", &activity)
	e.want(e.do("POST", "/api/v1/connections/"+id+"/activity/stop", map[string]string{"id": activity.Activity[0].ID}), http.StatusNoContent, "", nil)
	e.want(<-done, http.StatusOK, "", &ran)
	if ran.Results[0].Error == nil || ran.Results[0].Error.Code != "stopped" {
		t.Fatalf("a run stopped from the activity list: %+v", ran)
	}
}

func TestTheBrowserGoingAwayStopsTheRun(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	console := e.console(e.connection())
	req := e.request("POST", console+"/run", map[string]string{"script": "sleep 30"})
	ctx, cancel := contextWithCancel()
	req = req.WithContext(ctx)
	done := make(chan struct{})
	go func() {
		e.send(req)
		close(done)
	}()
	e.waitRunning(console)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the run outlived its request")
	}
	var st consoleStatusJSON
	e.want(e.do("GET", console, nil), http.StatusOK, "", &st)
	if st.Running {
		t.Fatal("the console still runs")
	}
}

func TestAnIdleConsoleIsClosedAndThenUnknown(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	console := e.console(id)
	e.want(e.do("POST", console+"/run", map[string]string{"script": "begin"}), http.StatusOK, "", nil)
	// The person is at the screen, not using the console.
	for i := 0; i < 10; i++ {
		e.clock.Add(time.Minute)
		e.want(e.do("POST", "/api/v1/presence", nil), http.StatusNoContent, "", nil)
	}
	e.srv.Sweep()
	if e.drv.OpenConsoles() != 0 {
		t.Fatal("the idle console was not closed")
	}
	e.want(e.do("GET", console, nil), http.StatusNotFound, codeNotFound, nil)
	e.want(e.do("POST", console+"/run", map[string]string{"script": "select 1"}), http.StatusNotFound, codeNotFound, nil)
	if e.drv.OpenSessions() != 1 {
		t.Fatal("closing an idle console closed its connection")
	}

	other := e.console(id)
	e.want(e.do("DELETE", other, nil), http.StatusNoContent, "", nil)
	e.want(e.do("DELETE", other, nil), http.StatusNotFound, codeNotFound, nil)
	e.want(e.do("POST", "/api/v1/connections/"+id+"/consoles/nope/stop", nil), http.StatusNotFound, codeNotFound, nil)
}
