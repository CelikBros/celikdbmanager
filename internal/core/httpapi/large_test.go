package httpapi

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
)

// largeAnswer is where the rule of TestEveryRouteWhoseAnswerTheDataSizeIsLarge
// draws its line: an answer whose size the code decides (a status, the
// drivers' texts, one saved connection or an open connection with its saved
// connection, of at most 64 KiB as saved within the store's bounds) is tens
// of KiB at most; one whose size the data decide reaches megabytes when the
// data are large. (A connection an older version stored past the bounds is
// counted by the route itself; TestOneConnectionPastTheBoundsTakesAPlace.)
const largeAnswer = 1 << 20

// Every route whose answer's size the data decide counts against maxAnswers
// (handleLarge), and no other. The rule is tested, not a list: every route of
// the table is called with the stub engine and the store at their largest
// (a listing, a description, a page, the activity list and a run of
// megabytes; 150 saved connections of 61 KB each), and a route is large exactly
// when its answer passes largeAnswer. A route the test does not know how to
// call fails it, so a new route is looked at when it is added.
func TestEveryRouteWhoseAnswerTheDataSizeIsLarge(t *testing.T) {
	dir := t.TempDir()
	var fillers []storedRecord
	for i := range 150 {
		fillers = append(fillers, record(i, strings.Repeat("<", standalone.MaxValueBytes), 10, nil))
	}
	replaceConnections(t, dir, fillers, false)
	e := newEnvAt(t, dir, nil)
	e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": adminPassword}), http.StatusOK, "", nil)
	crowd := map[string]any{"name": "crowd", "driver": coretest.ID,
		"values":  map[string]string{"via": "network", "host": "db", "port": "5432", "user": "crowd"},
		"secrets": map[string]string{"password": coretest.Password}}
	var made connectionJSON
	e.want(e.do("POST", "/api/v1/connections", crowd), http.StatusCreated, "", &made)
	const v1 = "/api/v1"
	e.secret(newPassword)
	conn := v1 + "/connections/" + made.ID
	filler := v1 + "/connections/" + fillers[0].ID
	e.want(e.do("POST", conn+"/open", nil), http.StatusOK, "", nil)
	console := e.console(made.ID)
	table := func(name string) map[string]any {
		return map[string]any{"path": []string{"app"}, "kind": "table", "name": name}
	}

	// A change that sets a text of about 900 KB of characters the API
	// writes as six bytes, sent as they are: its plan, and the row its run
	// answers (the stub gives the text back), each pass largeAnswer.
	wideInsert := `{"relation":{"path":["app"],"kind":"table","name":"t"},"kind":"insert",` +
		`"set":[{"column":"name","text":"` + strings.Repeat("<", 900<<10) + `"}]}`
	var planned planJSON
	e.want(e.do("POST", conn+"/changes/plan", wideInsert), http.StatusOK, "", &planned)

	// A change of the stub's wide table: its plan holds 40 statements of 60
	// KiB of such characters; its run's warnings are cut to a small answer.
	wideComment := map[string]any{"table": table(coretest.Wide), "ops": []any{
		map[string]any{"kind": "table_comment", "comment": "x"}}}
	var tablePlanned tablePlanJSON
	e.want(e.do("POST", conn+"/tables/plan", wideComment), http.StatusOK, "", &tablePlanned)

	// A view of the stub whose definition is a text of about 512 KiB of such
	// characters: its read and its plan pass largeAnswer; its run's warnings
	// are cut to a small answer.
	wideView := map[string]any{"path": []string{"app"}, "kind": "view", "name": coretest.Wide}
	wideReplace := map[string]any{"op": "replace", "object": wideView, "mark": "m1", "text": "CREATE OR REPLACE VIEW wide AS SELECT 1"}
	var definitionPlanned definitionPlanJSON
	e.want(e.do("POST", conn+"/definitions/plan", wideReplace), http.StatusOK, "", &definitionPlanned)

	type recipe struct {
		method, path string
		body         any
		// late orders the calls that end what others need: deletions,
		// closes, the sign-out.
		late int
	}
	recipes := map[string]recipe{
		"GET " + v1 + "/state":     {"GET", v1 + "/state", nil, 0},
		"POST " + v1 + "/setup":    {"POST", v1 + "/setup", map[string]string{"setup_code": "x", "password": "not the one"}, 0},
		"POST " + v1 + "/sign-in":  {"POST", v1 + "/sign-in", map[string]string{"password": "not the one at all"}, 0},
		"POST " + v1 + "/sign-out": {"POST", v1 + "/sign-out", nil, 3},
		"POST " + v1 + "/presence": {"POST", v1 + "/presence", nil, 0},
		// A change that succeeds: every connection is sealed again.
		"POST " + v1 + "/password":    {"POST", v1 + "/password", map[string]string{"password": adminPassword, "new_password": newPassword}, 0},
		"GET " + v1 + "/drivers":      {"GET", v1 + "/drivers", nil, 0},
		"GET " + v1 + "/texts/{lang}": {"GET", v1 + "/texts/en", nil, 0},
		"GET " + v1 + "/connections":  {"GET", v1 + "/connections", nil, 0},
		"POST " + v1 + "/connections": {"POST", v1 + "/connections", map[string]any{"name": "small", "driver": coretest.ID,
			"values":  map[string]string{"via": "network", "host": "db", "port": "1", "user": "app"},
			"secrets": crowd["secrets"]}, 0},
		"POST " + v1 + "/connections/test": {"POST", v1 + "/connections/test", map[string]any{"driver": coretest.ID,
			"values": crowd["values"], "secrets": crowd["secrets"]}, 0},
		"GET " + v1 + "/connections/{id}": {"GET", filler, nil, 0},
		"PUT " + v1 + "/connections/{id}": {"PUT", filler, map[string]any{"version": 1, "name": "renamed", "driver": coretest.ID,
			"values": map[string]string{"via": "network", "host": "db", "port": "1", "user": "app"}}, 1},
		"DELETE " + v1 + "/connections/{id}":        {"DELETE", filler, nil, 2},
		"POST " + v1 + "/connections/{id}/open":     {"POST", conn + "/open", nil, 0},
		"POST " + v1 + "/connections/{id}/close":    {"POST", conn + "/close", nil, 2},
		"POST " + v1 + "/connections/{id}/list":     {"POST", conn + "/list", map[string]any{"path": []string{"crowd"}}, 0},
		"POST " + v1 + "/connections/{id}/describe": {"POST", conn + "/describe", table("throng"), 0},
		"POST " + v1 + "/connections/{id}/read":     {"POST", conn + "/read", map[string]any{"relation": table("wide"), "page_size": 500}, 0},
		"POST " + v1 + "/connections/{id}/count":    {"POST", conn + "/count", map[string]any{"relation": table("t")}, 0},
		"POST " + v1 + "/connections/{id}/kinds":    {"POST", conn + "/kinds", map[string]any{"path": []string{"app"}}, 0},
		"POST " + v1 + "/connections/{id}/outline":  {"POST", conn + "/outline", table("t"), 0},
		"POST " + v1 + "/connections/{id}/facts":    {"POST", conn + "/facts", table("crowd"), 0},
		"POST " + v1 + "/connections/{id}/section": {"POST", conn + "/section",
			map[string]any{"object": table("crowd"), "section": "structure.indexes"}, 0},
		"GET " + v1 + "/connections/{id}/activity":          {"GET", conn + "/activity", nil, 0},
		"POST " + v1 + "/connections/{id}/activity/stop":    {"POST", conn + "/activity/stop", map[string]string{"id": "1"}, 0},
		"POST " + v1 + "/connections/{id}/consoles":         {"POST", conn + "/consoles", map[string]any{"path": []string{"app"}}, 0},
		"GET " + v1 + "/connections/{id}/consoles/{cid}":    {"GET", console, nil, 0},
		"DELETE " + v1 + "/connections/{id}/consoles/{cid}": {"DELETE", console, nil, 1},
		"POST " + v1 + "/connections/{id}/consoles/{cid}/run": {"POST", console + "/run",
			map[string]string{"script": "wide 1000 4096"}, 0},
		"POST " + v1 + "/connections/{id}/consoles/{cid}/stop": {"POST", console + "/stop", nil, 0},
		"POST " + v1 + "/connections/{id}/changes/plan":        {"POST", conn + "/changes/plan", wideInsert, 0},
		"POST " + v1 + "/connections/{id}/changes/run":         {"POST", conn + "/changes/run", map[string]string{"plan": planned.Plan}, 0},
		"POST " + v1 + "/connections/{id}/tables/form":         {"POST", conn + "/tables/form", map[string]any{"path": []string{coretest.Wide}}, 0},
		"POST " + v1 + "/connections/{id}/tables/describe":     {"POST", conn + "/tables/describe", table(coretest.Wide), 0},
		"POST " + v1 + "/connections/{id}/tables/plan":         {"POST", conn + "/tables/plan", wideComment, 0},
		"POST " + v1 + "/connections/{id}/tables/run":          {"POST", conn + "/tables/run", map[string]string{"plan": tablePlanned.Plan}, 0},
		"POST " + v1 + "/connections/{id}/definitions/kinds":   {"POST", conn + "/definitions/kinds", map[string]any{"path": []string{"app"}}, 0},
		"POST " + v1 + "/connections/{id}/definitions/read":    {"POST", conn + "/definitions/read", map[string]any{"object": wideView}, 0},
		"POST " + v1 + "/connections/{id}/definitions/plan":    {"POST", conn + "/definitions/plan", wideReplace, 0},
		"POST " + v1 + "/connections/{id}/definitions/run": {"POST", conn + "/definitions/run",
			map[string]string{"plan": definitionPlanned.Plan}, 0},
	}
	for pattern, c := range transferCalls(t, e, made.ID) {
		recipes[pattern] = recipe{c.method, c.path, c.body, c.late}
	}
	var patterns []string
	for pattern := range e.srv.routeOf {
		if _, ok := recipes[pattern]; !ok {
			t.Errorf("the route %q has no call here: add one that asks for its largest answer", pattern)
			continue
		}
		patterns = append(patterns, pattern)
	}
	for pattern := range recipes {
		if _, ok := e.srv.routeOf[pattern]; !ok {
			t.Errorf("the call for %q names no route", pattern)
		}
	}
	sort.Slice(patterns, func(i, j int) bool {
		a, b := recipes[patterns[i]], recipes[patterns[j]]
		return a.late < b.late || a.late == b.late && patterns[i] < patterns[j]
	})
	for _, pattern := range patterns {
		r := recipes[pattern]
		start := time.Now()
		rec := e.do(r.method, r.path, r.body)
		size, large := rec.Body.Len(), e.srv.routeOf[pattern].large
		t.Logf("%-55s %3d %9d bytes in %v", pattern, rec.Code, size, time.Since(start).Round(time.Millisecond))
		switch {
		case size > largeAnswer && !large:
			t.Errorf("%s answered %d bytes and does not count against maxAnswers: register it with handleLarge", pattern, size)
		case large && size <= largeAnswer:
			t.Errorf("%s counts against maxAnswers, and its largest answer here is %d bytes (status %d): "+
				"its call does not reach the data's size, or it is not large", pattern, size, rec.Code)
		}
		if rec.Code >= 500 {
			t.Errorf("%s: %s", pattern, rec.Body.String()[:min(rec.Body.Len(), 200)])
		}
	}
	if t.Failed() {
		t.Log(fmt.Sprintf("%d routes", len(e.srv.routeOf)))
	}
}
