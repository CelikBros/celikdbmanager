package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// This file drives the whole program through real HTTP against the real
// engines of the lab machine (lab/conformance.sh), as the screens will. It is
// the composition root's test, so it may name engines.

// lab reads where the test engines are. Anywhere but the lab machine the test
// is skipped, and says so; inside it (CDM_LAB_REQUIRED) a missing variable
// fails it.
func lab(t *testing.T) map[string]string {
	t.Helper()
	env := make(map[string]string)
	for _, key := range []string{"PG_HOST", "PG_PORT", "MARIADB_HOST", "MARIADB_PORT", "USER", "PASSWORD"} {
		env[key] = os.Getenv("CDM_LAB_" + key)
		if env[key] == "" {
			if os.Getenv("CDM_LAB_REQUIRED") != "" {
				t.Fatalf("CDM_LAB_%s is not set", key)
			}
			t.Skip("no lab engine: run lab/conformance.sh")
		}
	}
	env["PLAIN_PASSWORD"] = os.Getenv("CDM_LAB_PLAIN_PASSWORD")
	return env
}

type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// browser is the screens' side of the API: a cookie jar, the request header,
// and every answer kept for the leak check.
type browser struct {
	t      *testing.T
	base   string
	client *http.Client

	mu     sync.Mutex
	bodies []string
	// pageKey is what the page keeps in its own storage beside the cookie.
	pageKey string
}

func newBrowser(t *testing.T, base string) *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{t: t, base: base, client: &http.Client{Jar: jar, Timeout: 2 * time.Minute}}
}

func (b *browser) call(method, path string, body any) (int, []byte) {
	b.t.Helper()
	var r io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			b.t.Fatal(err)
		}
		r = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, b.base+path, r)
	if err != nil {
		b.t.Fatal(err)
	}
	if method != http.MethodGet {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CDM-Request", "1")
		req.Header.Set("Origin", b.base)
	}
	b.mu.Lock()
	if b.pageKey != "" {
		req.Header.Set("X-CDM-Key", b.pageKey)
	}
	b.mu.Unlock()
	resp, err := b.client.Do(req)
	if err != nil {
		b.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	b.mu.Lock()
	b.bodies = append(b.bodies, string(data))
	if key := resp.Header.Get("X-CDM-Key"); key != "" {
		b.pageKey = key
	}
	b.mu.Unlock()
	return resp.StatusCode, data
}

// must calls and checks the status, decoding the answer into out.
func (b *browser) must(method, path string, body any, status int, out any) {
	b.t.Helper()
	got, data := b.call(method, path, body)
	if got != status {
		b.t.Fatalf("%s %s: status %d, want %d: %s", method, path, got, status, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			b.t.Fatalf("%s %s: %v: %s", method, path, err, data)
		}
	}
}

type apiErr struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	State    string `json:"state"`
	Position int    `json:"position"`
}

type runAnswer struct {
	Results []struct {
		Statement struct {
			Text   string `json:"text"`
			Effect string `json:"effect"`
		} `json:"statement"`
		Sets []struct {
			Rows [][]struct {
				Null bool   `json:"null"`
				Text string `json:"text"`
			} `json:"rows"`
			Affected int64 `json:"affected"`
		} `json:"sets"`
		Error *apiErr `json:"error"`
	} `json:"results"`
	InTransaction bool `json:"in_transaction"`
}

type confirmAnswer struct {
	Error      apiErr `json:"error"`
	Statements []struct{ Text, Effect string }
	Target     struct {
		OpenedPath []string `json:"opened_path"`
		Place      *struct {
			Path   []string `json:"path"`
			Search []string `json:"search"`
			User   string   `json:"user"`
		} `json:"place"`
		PlaceUnknown string `json:"place_unknown"`
	} `json:"target"`
	Confirmation string `json:"confirmation"`
}

// run runs a script that must finish without an error, confirming it when the
// server asks.
func (b *browser) run(console, script string) runAnswer {
	b.t.Helper()
	status, data := b.call("POST", console+"/run", map[string]string{"script": script})
	if status == http.StatusConflict {
		var c confirmAnswer
		_ = json.Unmarshal(data, &c)
		if c.Error.Code != "confirmation_required" {
			b.t.Fatalf("%q: %s", script, data)
		}
		status, data = b.call("POST", console+"/run", map[string]string{"script": script, "confirmation": c.Confirmation})
	}
	if status != http.StatusOK {
		b.t.Fatalf("%q: status %d: %s", script, status, data)
	}
	var out runAnswer
	if err := json.Unmarshal(data, &out); err != nil {
		b.t.Fatal(err)
	}
	for _, r := range out.Results {
		if r.Error != nil {
			b.t.Fatalf("%q: %s failed: %+v", script, r.Statement.Text, *r.Error)
		}
	}
	return out
}

func (b *browser) console(conn string, path []string) string {
	b.t.Helper()
	var out struct{ Console string }
	b.must("POST", "/api/v1/connections/"+conn+"/consoles", map[string]any{"path": path}, http.StatusCreated, &out)
	return "/api/v1/connections/" + conn + "/consoles/" + out.Console
}

// runAsync starts a script whose answer comes later.
func (b *browser) runAsync(console, script string) chan runAnswer {
	done := make(chan runAnswer, 1)
	go func() {
		status, data := b.call("POST", console+"/run", map[string]string{"script": script})
		var out runAnswer
		if status == http.StatusOK {
			_ = json.Unmarshal(data, &out)
		}
		done <- out
	}()
	return done
}

type engineCase struct {
	name   string
	driver string
	values map[string]string
	// scope is the container the test builds its table in; levels is the
	// driver's number of container levels.
	scope  []string
	levels int
	drop   string
	sleep  string
	table  string
	// sleepView makes the view "sleepy", whose every read sleeps 20 seconds
	// on the server.
	sleepView string
	// making makes the table "slow" from a query that sleeps on the server,
	// holding while it runs what the engine holds on a table being made; on
	// MariaDB longer than the reads of aTableBeingMadeAnswersInTime take.
	making string
	// places makes a table "gone" in two places of the scope's database
	// server; away moves a console opened in the scope to the second, where
	// awayPath is the place, and back moves it to the first again.
	places         []string
	away, back     string
	awayPath       []string
	placesCleanup  string
	countAwayGone  string
	countScopeGone string
}

func engines(env map[string]string) []engineCase {
	return []engineCase{
		{
			name: "PostgreSQL", driver: "postgresql",
			values: map[string]string{"via": "network", "host": env["PG_HOST"], "port": env["PG_PORT"],
				"tls": "encrypt", "user": env["USER"], "database": "postgres"},
			scope: []string{"cdmtest_app", "public"}, levels: 2,
			drop:      "DROP DATABASE IF EXISTS cdmtest_app WITH (FORCE)",
			sleep:     "SELECT pg_sleep(30)",
			table:     "CREATE TABLE items (id integer PRIMARY KEY, name text NOT NULL, note text)",
			sleepView: "CREATE VIEW sleepy AS SELECT 1 AS slept FROM pg_sleep(20)",
			making:    "CREATE TABLE slow AS SELECT 1 AS id FROM pg_sleep(5)",
			places:    []string{"CREATE SCHEMA s2", "CREATE TABLE s2.gone (id integer)", "CREATE TABLE public.gone (id integer)"},
			away:      "SET search_path TO s2", back: "SET search_path TO public",
			awayPath:       []string{"cdmtest_app", "s2"},
			countAwayGone:  "SELECT count(*) FROM s2.gone",
			countScopeGone: "SELECT count(*) FROM public.gone",
		},
		{
			name: "MariaDB", driver: "mariadb",
			values: map[string]string{"via": "network", "host": env["MARIADB_HOST"], "port": env["MARIADB_PORT"],
				"tls": "encrypt", "user": env["USER"]},
			scope: []string{"cdmtest_app"}, levels: 1,
			drop:      "DROP DATABASE IF EXISTS cdmtest_app",
			sleep:     "SELECT SLEEP(30)",
			table:     "CREATE TABLE items (id integer PRIMARY KEY, name varchar(50) NOT NULL, note varchar(50) NULL)",
			sleepView: "CREATE VIEW sleepy AS SELECT SLEEP(20) AS slept",
			making:    "CREATE TABLE slow ENGINE=InnoDB SELECT 1 AS id, SLEEP(25) AS x",
			places: []string{"CREATE DATABASE cdmtest_other", "CREATE TABLE cdmtest_other.gone (id integer)",
				"CREATE TABLE cdmtest_app.gone (id integer)"},
			away: "USE cdmtest_other", back: "USE cdmtest_app",
			awayPath:       []string{"cdmtest_other"},
			placesCleanup:  "DROP DATABASE IF EXISTS cdmtest_other",
			countAwayGone:  "SELECT count(*) FROM cdmtest_other.gone",
			countScopeGone: "SELECT count(*) FROM cdmtest_app.gone",
		},
	}
}

const labAdminPassword = "lab-Admin-password-77"

func TestTheProgramAgainstTheLabEngines(t *testing.T) {
	env := lab(t)
	log := &lockedLog{}
	a, base := start(t, log)
	b := newBrowser(t, base)

	b.must("POST", "/api/v1/setup", map[string]string{"setup_code": a.SetupCode(), "password": labAdminPassword}, http.StatusNoContent, nil)
	for _, e := range engines(env) {
		t.Run(e.name, func(t *testing.T) {
			b.t = t
			engineFlow(t, b, env, e)
		})
	}
	b.t = t

	// Nothing the program said or logged holds a password.
	b.mu.Lock()
	all := append([]string{log.String()}, b.bodies...)
	b.mu.Unlock()
	for _, secret := range []string{env["PASSWORD"], env["PLAIN_PASSWORD"], labAdminPassword} {
		if secret == "" {
			continue
		}
		for _, text := range all {
			if strings.Contains(text, secret) {
				t.Fatal("a password appears in an answer or in the log")
			}
		}
	}
	// A request line holds the time, method, path, status and duration; the
	// one other kind of line counts the requests that were left out (more
	// than the bound in a second, or the log's output behind).
	counted := regexp.MustCompile(`^\S+ \d+ requests not logged since then \(more than 20 a second, or the output was behind\)$`)
	for _, line := range strings.Split(strings.TrimSpace(log.String()), "\n") {
		if len(strings.Fields(line)) != 5 && !counted.MatchString(line) {
			t.Fatalf("a log line with more than method, path, status and duration: %q", line)
		}
	}
}

func engineFlow(t *testing.T, b *browser, env map[string]string, e engineCase) {
	// A wrong password is the engine's refusal, passed through.
	var refused struct{ Error apiErr }
	b.must("POST", "/api/v1/connections/test", map[string]any{"driver": e.driver, "values": e.values,
		"secrets": map[string]string{"password": "not-the-password"}}, http.StatusUnprocessableEntity, &refused)
	if refused.Error.Code != "sign_in_refused" {
		t.Fatalf("a wrong engine password: %+v", refused.Error)
	}

	secrets := map[string]string{"password": env["PASSWORD"]}
	var tested struct {
		Server struct{ Product, Version, User string }
	}
	b.must("POST", "/api/v1/connections/test", map[string]any{"driver": e.driver, "values": e.values, "secrets": secrets}, http.StatusOK, &tested)
	if tested.Server.User != env["USER"] || tested.Server.Version == "" {
		t.Fatalf("test: %+v", tested)
	}

	var saved struct {
		ID         string
		SecretsSet []string `json:"secrets_set"`
	}
	b.must("POST", "/api/v1/connections", map[string]any{"name": e.name + " lab", "driver": e.driver,
		"values": e.values, "secrets": secrets}, http.StatusCreated, &saved)
	if strings.Join(saved.SecretsSet, ",") != "password" {
		t.Fatalf("saved: %+v", saved)
	}
	conn := "/api/v1/connections/" + saved.ID

	var opened struct {
		Server   struct{ Product, Version, User string }
		Features []struct{ ID, Support string }
		Levels   []struct{ Kind, Title string }
	}
	b.must("POST", conn+"/open", nil, http.StatusOK, &opened)
	if len(opened.Levels) != e.levels || opened.Server.User != env["USER"] || len(opened.Features) < 9 {
		t.Fatalf("open: %+v", opened)
	}

	// The database the test works in is made through a console.
	root := b.console(saved.ID, nil)
	b.run(root, e.drop)
	b.run(root, "CREATE DATABASE cdmtest_app")
	defer func() {
		// Leave nothing behind.
		b.run(b.console(saved.ID, nil), e.drop)
	}()

	type objects struct {
		Objects []struct {
			Name, Kind string
			Container  bool
		}
	}
	find := func(path []string, name, kind string, container bool) {
		t.Helper()
		var out objects
		b.must("POST", conn+"/list", map[string]any{"path": path}, http.StatusOK, &out)
		for _, o := range out.Objects {
			if o.Name == name && o.Kind == kind && o.Container == container {
				return
			}
		}
		t.Fatalf("%q (%s) is not listed in %q: %+v", name, kind, path, out)
	}
	for i := range e.scope {
		find(e.scope[:i], e.scope[i], []string{"database", "schema"}[i], true)
	}

	app := b.console(saved.ID, e.scope)
	built := b.run(app, e.table+";\nINSERT INTO items VALUES (1, 'alpha', NULL), (2, 'beta', 'b'), (3, 'gamma', 'c'), (4, 'delta', '')")
	if len(built.Results) != 2 || built.Results[0].Statement.Effect != "structure" || built.Results[1].Sets[0].Affected != 4 {
		t.Fatalf("building the table: %+v", built)
	}
	find(e.scope, "items", "table", false)

	rel := map[string]any{"path": e.scope, "kind": "table", "name": "items"}
	var described struct {
		Columns []struct{ Name, Class string }
		Key     []string
	}
	b.must("POST", conn+"/describe", rel, http.StatusOK, &described)
	if len(described.Columns) != 3 || described.Columns[0].Class != "integer" || strings.Join(described.Key, ",") != "id" {
		t.Fatalf("describe: %+v", described)
	}

	type cell struct {
		Null bool
		Text string
	}
	var read struct {
		Columns []struct{ Name string }
		Rows    [][]cell
		More    bool
	}
	b.must("POST", conn+"/read", map[string]any{"relation": rel,
		"filter": []map[string]string{{"column": "id", "op": "gt", "value": "1"}},
		"sort":   []map[string]any{{"column": "name", "descending": true}}}, http.StatusOK, &read)
	var ids []string
	for _, r := range read.Rows {
		ids = append(ids, r[0].Text)
	}
	if strings.Join(ids, ",") != "3,4,2" || read.More || len(read.Columns) != 3 {
		t.Fatalf("read with a filter and a sort: %v %+v", ids, read)
	}
	if delta := read.Rows[1][2]; delta.Null || delta.Text != "" {
		t.Fatalf("the empty note reads as %+v", delta)
	}
	b.must("POST", conn+"/read", map[string]any{"relation": rel, "page_size": 2,
		"sort": []map[string]any{{"column": "id"}}}, http.StatusOK, &read)
	if len(read.Rows) != 2 || !read.More || !read.Rows[0][2].Null {
		t.Fatalf("a page of two: %+v", read)
	}

	var counted struct {
		Rows      int64
		Estimated bool
	}
	b.must("POST", conn+"/count", map[string]any{"relation": rel,
		"filter": []map[string]string{{"column": "note", "op": "is_not_null"}}}, http.StatusOK, &counted)
	if counted.Rows != 3 || counted.Estimated {
		t.Fatalf("count: %+v", counted)
	}

	// A destructive statement waits for its confirmation.
	var asked confirmAnswer
	b.must("POST", app+"/run", map[string]string{"script": "DELETE FROM items"}, http.StatusConflict, &asked)
	if len(asked.Statements) != 1 || asked.Statements[0].Effect != "destructive" || asked.Confirmation == "" {
		t.Fatalf("confirmation: %+v", asked)
	}
	// Each wrong confirmation is asked about again, and spends the one then
	// current (a run the console takes with a confirmation spends it,
	// whatever becomes of the run): the token given first confirms nothing
	// after them, and a new one is asked for.
	tampered := []byte(asked.Confirmation)
	tampered[len(tampered)/2] ^= 1
	b.must("POST", app+"/run", map[string]string{"script": "DELETE FROM items", "confirmation": string(tampered)}, http.StatusConflict, nil)
	b.must("POST", app+"/run", map[string]string{"script": "DROP TABLE items", "confirmation": asked.Confirmation}, http.StatusConflict, nil)
	b.must("POST", app+"/run", map[string]string{"script": "DELETE FROM items", "confirmation": asked.Confirmation}, http.StatusConflict, nil)
	b.must("POST", conn+"/count", map[string]any{"relation": rel}, http.StatusOK, &counted)
	if counted.Rows != 4 {
		t.Fatalf("a statement ran without its confirmation: %d rows left", counted.Rows)
	}
	b.must("POST", app+"/run", map[string]string{"script": "DELETE FROM items"}, http.StatusConflict, &asked)
	var deleted runAnswer
	b.must("POST", app+"/run", map[string]string{"script": "DELETE FROM items", "confirmation": asked.Confirmation}, http.StatusOK, &deleted)
	if len(deleted.Results) != 1 || deleted.Results[0].Error != nil || deleted.Results[0].Sets[0].Affected != 4 {
		t.Fatalf("the confirmed delete: %+v", deleted)
	}
	b.run(app, "INSERT INTO items VALUES (1, 'alpha', NULL)")

	// A sleeping statement is seen in the activity list and stopped, first
	// through its console, then through the list.
	for _, how := range []string{"console", "activity"} {
		done := b.runAsync(app, e.sleep)
		id := ""
		deadline := time.Now().Add(15 * time.Second)
		for id == "" && time.Now().Before(deadline) {
			var activity struct {
				Activity []struct {
					ID, Statement string
					Own           bool
				}
			}
			b.must("GET", conn+"/activity", nil, http.StatusOK, &activity)
			for _, a := range activity.Activity {
				if a.Own && strings.Contains(a.Statement, e.sleep) {
					id = a.ID
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		if id == "" {
			t.Fatalf("the sleeping statement never appeared in the activity list")
		}
		var status struct {
			Running bool `json:"running"`
		}
		b.must("GET", app, nil, http.StatusOK, &status)
		if !status.Running {
			t.Fatal("the console does not say it is running")
		}
		b.must("POST", app+"/run", map[string]string{"script": "SELECT 1"}, http.StatusConflict, nil)
		start := time.Now()
		if how == "console" {
			b.must("POST", app+"/stop", nil, http.StatusNoContent, nil)
		} else {
			b.must("POST", conn+"/activity/stop", map[string]string{"id": id}, http.StatusNoContent, nil)
		}
		select {
		case out := <-done:
			if len(out.Results) != 1 || out.Results[0].Error == nil || out.Results[0].Error.Code != "stopped" {
				t.Fatalf("stopped through the %s: %+v", how, out)
			}
		case <-time.After(15 * time.Second):
			t.Fatalf("stopping through the %s did not end the statement", how)
		}
		if took := time.Since(start); took > 8*time.Second {
			t.Errorf("stopping through the %s took %v", how, took)
		}
	}

	// Signing out closes everything: an open transaction is rolled back and
	// a running statement ends.
	tx := b.run(app, "BEGIN; INSERT INTO items VALUES (10, 'uncommitted', NULL)")
	if !tx.InTransaction {
		t.Fatal("the open transaction is not reported")
	}
	other := b.console(saved.ID, e.scope)
	running := b.runAsync(other, e.sleep)
	time.Sleep(500 * time.Millisecond)
	start := time.Now()
	b.must("POST", "/api/v1/sign-out", nil, http.StatusNoContent, nil)
	select {
	case out := <-running:
		if len(out.Results) == 1 && out.Results[0].Error == nil {
			t.Fatalf("the statement ran to its end after sign-out: %+v", out)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("sign-out did not end the running statement")
	}
	if took := time.Since(start); took > 12*time.Second {
		t.Errorf("sign-out took %v to end the running statement", took)
	}
	b.must("GET", app, nil, http.StatusUnauthorized, nil)
	b.must("POST", conn+"/open", nil, http.StatusUnauthorized, nil)

	b.must("POST", "/api/v1/sign-in", map[string]string{"password": labAdminPassword}, http.StatusNoContent, nil)
	b.must("GET", app, nil, http.StatusNotFound, nil)
	check := b.console(saved.ID, e.scope)
	left := b.run(check, "SELECT count(*) FROM items WHERE id = 10")
	if got := left.Results[0].Sets[0].Rows[0][0].Text; got != "0" {
		t.Fatalf("the transaction open at sign-out was kept: %s rows", got)
	}
	b.must("DELETE", check, nil, http.StatusNoContent, nil)

	aConfirmationNamesWhereItRuns(t, b, e, saved.ID)
	endingTheWorkStopsAReadUnderWay(t, b, env, e, saved.ID)
	aTableBeingMadeAnswersInTime(t, b, e, saved.ID)
	t.Logf("%s %s passed through the API", opened.Server.Product, opened.Server.Version)
}

// The browser run of 6 December 2026: another session makes a table from a
// query that sleeps (on MariaDB that holds the new table's exclusive metadata
// lock until it ends), and the page reads the table. Each reading route the
// page calls for it answers within the contract's lock limit and slack, with
// an answer, locked (409) or not_found (422; on PostgreSQL the table is not
// seen before the other session commits), and so do the calls after it on the
// same connection.
func aTableBeingMadeAnswersInTime(t *testing.T, b *browser, e engineCase, id string) {
	conn := "/api/v1/connections/" + id
	maker := b.console(id, e.scope)
	type answer struct {
		status int
		data   []byte
	}
	made := make(chan answer, 1)
	go func() {
		status, data := b.call("POST", maker+"/run", map[string]string{"script": e.making})
		if status == http.StatusConflict {
			var c confirmAnswer
			_ = json.Unmarshal(data, &c)
			status, data = b.call("POST", maker+"/run", map[string]string{"script": e.making, "confirmation": c.Confirmation})
		}
		made <- answer{status, data}
	}()
	defer func() {
		if a := <-made; a.status != http.StatusOK {
			t.Errorf("making the table: status %d: %s", a.status, a.data)
		}
		b.run(maker, "DROP TABLE slow")
		b.must("DELETE", maker, nil, http.StatusNoContent, nil)
	}()
	time.Sleep(1500 * time.Millisecond)
	rel := map[string]any{"path": e.scope, "kind": "table", "name": "slow"}
	limit := engine.StructureLockWait + 3*time.Second
	for _, call := range []struct {
		path string
		body any
	}{
		{"/describe", rel}, {"/outline", rel}, {"/facts", rel}, {"/list", map[string]any{"path": e.scope}},
		{"/kinds", map[string]any{"path": e.scope}}, {"/read", map[string]any{"relation": rel}},
		{"/count", map[string]any{"relation": rel, "estimate": true}}, {"/describe", rel},
	} {
		start := time.Now()
		status, data := b.call("POST", conn+call.path, call.body)
		took := time.Since(start)
		var answer struct{ Error apiErr }
		_ = json.Unmarshal(data, &answer)
		t.Logf("%s while the table is made: %d %s after %v", call.path, status, answer.Error.Code, took.Round(time.Millisecond))
		answered := status == http.StatusOK || (status == http.StatusConflict && answer.Error.Code == "locked") ||
			(status == http.StatusUnprocessableEntity && answer.Error.Code == "not_found")
		if !answered || took > limit {
			t.Errorf("%s while the table is made: %d %s after %v; want an answer, locked or not_found within %v",
				call.path, status, data, took, limit)
		}
	}
}

// The bounds the run below holds the program to, when the engine stops a
// statement when asked, as both lab engines do.
const (
	// endWithin bounds the answer to the sign-out, the edit or the close
	// that ends the work a read runs on.
	endWithin = time.Second
	// goneWithin bounds how long after that answer the read's statement may
	// still be in the server's list of running statements.
	goneWithin = 2 * time.Second
)

// The sixth review's run: a read of a view that sleeps on the server, then the
// work it runs on ends: the person signs out, or the connection is closed or
// edited. The sign-out (the close, the edit) answers within endWithin; the
// read answers what the page can understand (sign_in_required, not_open),
// never 200 with rows; and its statement is gone from the server within
// goneWithin of that answer.
func endingTheWorkStopsAReadUnderWay(t *testing.T, b *browser, env map[string]string, e engineCase, id string) {
	conn := "/api/v1/connections/" + id
	setup := b.console(id, e.scope)
	b.run(setup, e.sleepView)
	b.must("DELETE", setup, nil, http.StatusNoContent, nil)
	view := map[string]any{"path": e.scope, "kind": "view", "name": "sleepy"}
	// sleeping reports whether a statement reading the view runs on the
	// server.
	sleeping := func() bool {
		t.Helper()
		var activity struct {
			Activity []struct{ Statement string }
		}
		b.must("GET", conn+"/activity", nil, http.StatusOK, &activity)
		for _, a := range activity.Activity {
			if strings.Contains(a.Statement, "sleepy") {
				return true
			}
		}
		return false
	}
	ends := []struct {
		name   string
		end    func()
		status int
		code   string
	}{
		{"the sign-out", func() {
			b.must("POST", "/api/v1/sign-out", nil, http.StatusNoContent, nil)
		}, http.StatusUnauthorized, "sign_in_required"},
		{"closing the connection", func() {
			b.must("POST", conn+"/close", nil, http.StatusNoContent, nil)
		}, http.StatusConflict, "not_open"},
		{"an edit of the connection", func() {
			var list []struct {
				ID      string
				Version uint64
			}
			b.must("GET", "/api/v1/connections", nil, http.StatusOK, &list)
			body := map[string]any{"name": e.name + " lab", "driver": e.driver, "values": e.values,
				"secrets": map[string]string{"password": env["PASSWORD"]}}
			for _, c := range list {
				if c.ID == id {
					body["version"] = c.Version
				}
			}
			b.must("PUT", conn, body, http.StatusOK, nil)
		}, http.StatusConflict, "not_open"},
	}
	type answer struct {
		status int
		data   []byte
	}
	for _, end := range ends {
		b.must("POST", conn+"/open", nil, http.StatusOK, nil)
		done := make(chan answer, 1)
		go func() {
			status, data := b.call("POST", conn+"/read", map[string]any{"relation": view})
			done <- answer{status, data}
		}()
		deadline := time.Now().Add(15 * time.Second)
		for !sleeping() {
			if time.Now().After(deadline) {
				t.Fatalf("%s: the read of the sleeping view never appeared in the activity list", end.name)
			}
			time.Sleep(100 * time.Millisecond)
		}

		start := time.Now()
		end.end()
		took := time.Since(start)

		var got answer
		select {
		case got = <-done:
		case <-time.After(25 * time.Second):
			t.Fatalf("%s: the read did not answer", end.name)
		}
		answered := time.Since(start)
		var refused struct{ Error apiErr }
		_ = json.Unmarshal(got.data, &refused)
		if got.status != end.status || refused.Error.Code != end.code {
			t.Fatalf("%s: the read under way answered %d: %s", end.name, got.status, got.data)
		}

		if end.code == "sign_in_required" {
			b.must("POST", "/api/v1/sign-in", map[string]string{"password": labAdminPassword}, http.StatusNoContent, nil)
		}
		b.must("POST", conn+"/open", nil, http.StatusOK, nil)
		for sleeping() {
			if time.Since(start) > took+goneWithin {
				t.Fatalf("%s: the read's statement still runs on the server %v after the answer", end.name, time.Since(start)-took)
			}
			time.Sleep(50 * time.Millisecond)
		}
		gone := time.Since(start)
		t.Logf("%s: answered in %v; the read answered %d after %v; its statement was gone from the server within %v",
			end.name, took.Round(time.Millisecond), got.status, answered.Round(time.Millisecond), gone.Round(time.Millisecond))
		if took > endWithin {
			t.Errorf("%s took %v", end.name, took)
		}
	}
}

// The sixth review's F1: a console opened in the scope moves (USE on MariaDB,
// SET search_path on PostgreSQL) and is asked to drop a table. The
// confirmation names the place it moved to, not the one it was opened in.
// Moved again between the confirmation and the confirmed call, the call is
// asked again, with the place it is in now, and both tables still exist.
func aConfirmationNamesWhereItRuns(t *testing.T, b *browser, e engineCase, id string) {
	console := b.console(id, e.scope)
	if e.placesCleanup != "" {
		b.run(console, e.placesCleanup)
		defer b.run(b.console(id, nil), e.placesCleanup)
	}
	for _, st := range e.places {
		b.run(console, st)
	}
	b.run(console, e.away)
	var asked confirmAnswer
	b.must("POST", console+"/run", map[string]string{"script": "DROP TABLE gone"}, http.StatusConflict, &asked)
	if p := asked.Target.Place; p == nil || strings.Join(p.Path, "/") != strings.Join(e.awayPath, "/") {
		t.Fatalf("the confirmation's place: %+v, unknown %q; want the path %v", p, asked.Target.PlaceUnknown, e.awayPath)
	}
	if strings.Join(asked.Target.OpenedPath, "/") != strings.Join(e.scope, "/") {
		t.Fatalf("the opened path: %v", asked.Target.OpenedPath)
	}
	b.run(console, e.back)
	var again confirmAnswer
	b.must("POST", console+"/run", map[string]string{"script": "DROP TABLE gone", "confirmation": asked.Confirmation},
		http.StatusConflict, &again)
	if p := again.Target.Place; p == nil || strings.Join(p.Path, "/") != strings.Join(e.scope, "/") {
		t.Fatalf("asked again with the place %+v, unknown %q; want the path %v", p, again.Target.PlaceUnknown, e.scope)
	}
	// Both tables are there: nothing was dropped.
	b.run(console, e.countAwayGone)
	b.run(console, e.countScopeGone)
	t.Logf("the confirmation named %v (opened in %v, user %q); after the move back it named %v",
		asked.Target.Place.Path, asked.Target.OpenedPath, asked.Target.Place.User, again.Target.Place.Path)
	b.must("DELETE", console, nil, http.StatusNoContent, nil)
}
