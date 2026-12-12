package httpapi

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// targetAnswer is a confirmation answer as the screens read it.
type targetAnswer struct {
	Statements []struct {
		Text   string `json:"text"`
		Offset int    `json:"offset"`
		Effect string `json:"effect"`
		Index  int    `json:"index"`
	} `json:"statements"`
	StatementsTotal int `json:"statements_total"`
	Target          struct {
		Connection   *connectionJSON `json:"connection"`
		OpenedPath   []string        `json:"opened_path"`
		Place        *placeJSON      `json:"place"`
		PlaceUnknown string          `json:"place_unknown"`
	} `json:"target"`
	Confirmation string `json:"confirmation"`
}

// openAnswer is the open answer's connection.
type openAnswer struct {
	Connection *connectionJSON `json:"connection"`
}

func (e *env) open(id string) *connectionJSON {
	e.t.Helper()
	var out openAnswer
	e.want(e.do("POST", "/api/v1/connections/"+id+"/open", nil), http.StatusOK, "", &out)
	if out.Connection == nil {
		e.t.Fatal("the open answer names no connection")
	}
	return out.Connection
}

// ranDestructive lists the stub's sessions on which a statement starting with
// "drop" ran, by the host each was opened with.
func (e *env) ranDestructive() []string {
	var hosts []string
	for _, s := range e.drv.Sessions() {
		for _, k := range s.Consoles() {
			for _, st := range k.Ran() {
				if strings.HasPrefix(st, "drop") {
					hosts = append(hosts, s.Target().Values["host"])
				}
			}
		}
	}
	return hosts
}

// The review's steps. Two tabs of one sign-in are the same cookie and page key
// here, so "tab A" and "tab B" are the same env. Tab A opens the connection and
// makes a console; tab B edits the connection's host; tab A's console, and the
// confirmation it was given, can then run nothing anywhere, and what a new
// console's confirmation names is the edited connection, which is where its
// statements then run.
func TestAConfirmationNamesTheTargetItRunsOn(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()

	// Tab A opens the connection: the answer names it as it was opened.
	opened := e.open(id)
	if opened.ID != id || opened.Name != "main" || opened.Driver != coretest.ID || opened.Values["host"] != "db" ||
		opened.Values["user"] != "app" || !slices.Equal(opened.SecretsSet, []string{"password"}) {
		t.Fatalf("the open answer's connection: %+v", opened)
	}
	before := opened.Version

	// Tab A makes a console and asks to run a script whose 450th and last
	// statement removes data.
	consoleA := e.console(id)
	script := strings.Repeat("select 1;\n", 449) + "drop table t"
	var asked targetAnswer
	rec := e.do("POST", consoleA+"/run", map[string]string{"script": script})
	e.want(rec, http.StatusConflict, codeConfirmationRequired, &asked)
	if len(asked.Statements) != 1 || asked.Statements[0].Index != 450 || asked.StatementsTotal != 450 ||
		asked.Statements[0].Text != "drop table t" || asked.Statements[0].Offset != 449*len("select 1;\n") {
		t.Fatalf("statement %+v of %d", asked.Statements, asked.StatementsTotal)
	}
	if c := asked.Target.Connection; c == nil || c.ID != id || c.Version != before || c.Values["host"] != "db" ||
		c.Name != "main" || !slices.Equal(c.SecretsSet, []string{"password"}) {
		t.Fatalf("the target: %+v", asked.Target.Connection)
	}
	if !slices.Equal(asked.Target.OpenedPath, []string{"app"}) {
		t.Fatalf("the target's opened path: %v", asked.Target.OpenedPath)
	}
	// What the connection counts against the run's budget is its length in
	// this answer.
	var raw struct {
		Target struct {
			Connection json.RawMessage `json:"connection"`
		} `json:"target"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &raw)
	if n := aboutCost(*asked.Target.Connection); n != len(raw.Target.Connection) {
		t.Fatalf("the connection counts %d, and is %d bytes in the answer", n, len(raw.Target.Connection))
	}
	tokenA := asked.Confirmation

	// Tab B edits the connection's host.
	var edited connectionJSON
	e.want(e.put(id, map[string]any{
		"name": "main", "driver": coretest.ID,
		"values":  map[string]string{"via": "network", "host": "other", "port": "5432", "user": "app"},
		"secrets": map[string]string{"password": coretest.Password},
	}), http.StatusOK, "", &edited)
	if edited.Version == before {
		t.Fatal("the edit did not change the version")
	}

	// Tab A's console runs nothing, with its confirmation or without one.
	for _, token := range []string{tokenA, ""} {
		e.want(e.do("POST", consoleA+"/run", map[string]string{"script": script, "confirmation": token}),
			http.StatusNotFound, codeNotFound, nil)
		e.want(e.do("POST", consoleA+"/run", map[string]string{"script": "select 1", "confirmation": token}),
			http.StatusNotFound, codeNotFound, nil)
	}

	// Tab B makes a console: tab A's confirmation is worth nothing on it,
	// and what its own confirmation names is the edited connection.
	consoleB := e.console(id)
	e.want(e.do("POST", consoleB+"/run", map[string]string{"script": script, "confirmation": tokenA}),
		http.StatusConflict, codeConfirmationRequired, &asked)
	if c := asked.Target.Connection; c == nil || c.Version != edited.Version || c.Values["host"] != "other" {
		t.Fatalf("the target after the edit: %+v", asked.Target.Connection)
	}
	if asked.Confirmation == tokenA {
		t.Fatal("the same token was made for two consoles")
	}
	if ran := e.ranDestructive(); len(ran) != 0 {
		t.Fatalf("a statement that asks for confirmation ran on %v", ran)
	}

	// Tab A opens the connection again: the answer names the edited one.
	if again := e.open(id); again.Version != edited.Version || again.Values["host"] != "other" {
		t.Fatalf("the open answer after the edit: %+v", again)
	}

	// Confirmed, the script runs where the confirmation said.
	e.want(e.do("POST", consoleB+"/run", map[string]string{"script": script, "confirmation": asked.Confirmation}),
		http.StatusOK, "", nil)
	if ran := e.ranDestructive(); !slices.Equal(ran, []string{"other"}) {
		t.Fatalf("the confirmed statement ran on %v, the confirmation named %q", ran, asked.Target.Connection.Values["host"])
	}
}

// The target an answer names is taken from the open work, not read again from
// the store when the answer is made: here the connection is taken out of the
// store behind the open work's back (as no route does: every change to it
// closes the work), and both answers still name what the work was opened with.
func TestTheTargetIsWhatTheWorkWasOpenedWith(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	opened := e.open(id)
	console := e.console(id)
	if err := e.auth.Current().Delete(id); err != nil {
		t.Fatal(err)
	}
	if again := e.open(id); again.Version != opened.Version || again.Values["host"] != "db" {
		t.Fatalf("the open answer: %+v", again)
	}
	var asked targetAnswer
	e.want(e.do("POST", console+"/run", map[string]string{"script": "delete from t"}),
		http.StatusConflict, codeConfirmationRequired, &asked)
	if c := asked.Target.Connection; c == nil || c.ID != id || c.Version != opened.Version || c.Values["host"] != "db" {
		t.Fatalf("the target: %+v", asked.Target.Connection)
	}
	if asked.Statements[0].Index != 1 || asked.StatementsTotal != 1 {
		t.Fatalf("statement %+v of %d", asked.Statements, asked.StatementsTotal)
	}
}

// A console opened at the top of the connection has an empty path, written as
// an empty list, never null.
func TestATargetWithoutAPlaceHasAnEmptyPath(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	var out newConsoleJSON
	e.want(e.do("POST", "/api/v1/connections/"+id+"/consoles", map[string]any{}), http.StatusCreated, "", &out)
	rec := e.do("POST", "/api/v1/connections/"+id+"/consoles/"+out.Console+"/run", map[string]string{"script": "drop table t"})
	e.want(rec, http.StatusConflict, codeConfirmationRequired, nil)
	if !strings.Contains(rec.Body.String(), `"opened_path":[]`) || !strings.Contains(rec.Body.String(), `"place":{"path":[],"search":[],"user":"app"}`) {
		t.Fatalf("the answer: %s", rec.Body.String())
	}
}

// What a console's target counts is taken from every run's budget (a
// confirmation answer repeats the target with the statements): with a
// connection whose host is as long as the store takes, and written six times
// longer by JSON's escaping (1,024 "<", 6 KiB), a run that passes the budget is
// cut exactly where its target leaves room.
func TestARunsBudgetLeavesRoomForItsTarget(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	var saved connectionJSON
	e.want(e.do("POST", "/api/v1/connections", map[string]any{
		"name": "main", "driver": coretest.ID,
		"values":  map[string]string{"via": "network", "host": strings.Repeat("<", standalone.MaxValueBytes), "port": "5432", "user": "app"},
		"secrets": map[string]string{"password": coretest.Password},
	}), http.StatusCreated, "", &saved)
	target := aboutCost(*e.open(saved.ID)) + 192 + len(`"app",`)
	console := e.console(saved.ID)

	const rows, size = 900, 4096
	statement := "wide 900 4096"
	var ran runJSON
	e.want(e.do("POST", console+"/run", map[string]string{"script": strings.Repeat(statement+";", 6) + "select 1"}),
		http.StatusOK, "", &ran)
	rowCost := work.RowCost([]engine.Value{{Text: strings.Repeat("w", size)}})
	perResult := 128 + work.ColumnCost(engine.Column{Name: "w", Type: "text", Class: engine.ClassText})
	budget := work.RunBudget - (1024 + work.EngineMessageBytes) - 6*(160+len(statement)) - (160 + len("select 1")) - target
	fit := (budget - 4*(perResult+rows*rowCost) - perResult) / rowCost
	if len(ran.Results) != 5 || len(ran.Results[4].Sets) != 1 {
		t.Fatalf("%d results, want 5", len(ran.Results))
	}
	if got := len(ran.Results[4].Sets[0].Rows); got != fit {
		t.Fatalf("the cut result holds %d rows, want %d", got, fit)
	}
}

// The review's same-script run, through HTTP: what changes the session before
// the statement that asks is in the answer, with its effect, place and offset.
func TestAConfirmationShowsTheSessionChangesBeforeTheStatementItAsksAbout(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	console := e.console(e.connection())
	script := "set search_path to b; drop table t; set x"
	var asked targetAnswer
	e.want(e.do("POST", console+"/run", map[string]string{"script": script}), http.StatusConflict, codeConfirmationRequired, &asked)
	if len(asked.Statements) != 2 || asked.StatementsTotal != 3 {
		t.Fatalf("statements %+v of %d", asked.Statements, asked.StatementsTotal)
	}
	first, second := asked.Statements[0], asked.Statements[1]
	if first.Text != "set search_path to b" || first.Effect != "session" || first.Index != 1 || first.Offset != 0 ||
		second.Text != "drop table t" || second.Effect != "destructive" || second.Index != 2 || second.Offset != 22 {
		t.Fatalf("statements %+v", asked.Statements)
	}
	// Confirmed, all three run.
	var ran runJSON
	e.want(e.do("POST", console+"/run", map[string]string{"script": script, "confirmation": asked.Confirmation}), http.StatusOK, "", &ran)
	if len(ran.Results) != 3 {
		t.Fatalf("%d results", len(ran.Results))
	}
}
