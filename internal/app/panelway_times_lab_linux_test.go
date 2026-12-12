//go:build linux

package app

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/control"
)

// Two times the panel counts on, measured on the real engines through the
// panel way as the program wires it (the sign-in at registration included):
//
//   - an end while the sign-in runs a long statement: the panel waits 25
//     seconds for an end's answer (on MariaDB with one connection and with
//     two: with one, no connection is free to stop the statement, and the end
//     waits for the sign-in's work at most the registry's own bound);
//   - a stop of a running statement on MariaDB, which stops a statement only
//     from a second connection: quick with a sign-in of two connections, and
//     with one the statement runs to its end (mariadb/session.go, watch). The
//     run is then answered as stopped although the statement ran to its end:
//     this test only measures it and says what came back.
//
// Each figure is written to the test's log ("TIME ...").

// panelEndWait is how long the panel waits for an end's answer.
const panelEndWait = 25 * time.Second

func registerFor(t *testing.T, r *panelRun, e panelEngine, connections int) (string, string, *browser) {
	t.Helper()
	binding := newBindingText(t)
	reg := panelRegistration(binding, "lab")
	reg["driver"], reg["values"], reg["secrets"] = e.driver, e.values, map[string]string{"password": e.password}
	reg["connections"] = connections
	status, out := r.control(control.PathRegister, reg)
	if status != http.StatusCreated {
		t.Fatalf("%s: register: %d %v", e.name, status, out)
	}
	b := newBrowser(t, "http://127.0.0.1:9")
	b.client = &http.Client{Timeout: 2 * time.Minute, Transport: &bindingTransport{base: r.httpL.client(panelUID).Transport, binding: binding}}
	conn := out["connection"].(string)
	b.must("POST", "/api/v1/connections/"+conn+"/open", nil, http.StatusOK, nil)
	return binding, conn, b
}

// summary says what a run answered, in a few words.
func summary(a runAnswer) string {
	if len(a.Results) == 0 {
		return "no answer"
	}
	r := a.Results[0]
	if r.Error != nil {
		return "error " + r.Error.Code
	}
	if len(r.Sets) > 0 && len(r.Sets[0].Rows) > 0 && len(r.Sets[0].Rows[0]) > 0 {
		return "value " + r.Sets[0].Rows[0][0].Text
	}
	data, _ := json.Marshal(r)
	return string(data)
}

func TestThePanelsTimesOnTheRealEngines(t *testing.T) {
	needRoot(t) // the administrator makes the panel way's MariaDB account
	env := lab(t)
	makePanelDatabase(t, env)
	signInTests[t.Name()] = true
	r := runPanelInMemory(t)
	engines := panelEngines(t, env)

	type endCase struct {
		e           panelEngine
		connections int
	}
	var ends []endCase
	for _, e := range engines {
		ends = append(ends, endCase{e, 1})
		if e.driver == "mariadb" {
			ends = append(ends, endCase{e, 2})
		}
	}
	for _, c := range ends {
		e := c.e
		binding, conn, b := registerFor(t, r, e, c.connections)
		console := b.console(conn, nil)
		running := b.runAsync(console, e.sleep) // 30 seconds
		time.Sleep(time.Second)
		start := time.Now()
		status, out := r.control(control.PathEnd, map[string]any{"binding": binding})
		took := time.Since(start)
		if status != http.StatusOK || out["ended"] != float64(1) {
			t.Fatalf("%s: end: %d %v", e.name, status, out)
		}
		select {
		case <-running:
		case <-time.After(panelEndWait):
			t.Fatalf("%s: the running statement's request did not end with the sign-in", e.name)
		}
		t.Logf("TIME end while a statement runs, %s, %d connection(s): %v", e.name, c.connections, took.Round(time.Millisecond))
		if took >= panelEndWait {
			t.Errorf("%s: the end took %v, the panel waits %v", e.name, took, panelEndWait)
		}
	}

	var maria panelEngine
	for _, e := range engines {
		if e.driver == "mariadb" {
			maria = e
		}
	}
	// Two connections: the stop takes the second one for KILL QUERY.
	_, conn, b := registerFor(t, r, maria, 2)
	console := b.console(conn, nil)
	running := b.runAsync(console, "SELECT SLEEP(30)")
	time.Sleep(time.Second)
	start := time.Now()
	b.must("POST", console+"/stop", map[string]any{}, http.StatusNoContent, nil)
	var answer runAnswer
	select {
	case answer = <-running:
	case <-time.After(20 * time.Second):
		t.Fatal("MariaDB, two connections: the stopped statement did not end")
	}
	took := time.Since(start)
	t.Logf("TIME stop of a running statement, MariaDB, two connections: %v, answered %s", took.Round(time.Millisecond), summary(answer))
	if took > 5*time.Second {
		t.Errorf("MariaDB, two connections: the stop took %v", took)
	}
	b.run(console, "SELECT 1")

	// One connection: no connection is free for KILL QUERY, so the
	// statement runs to its end, and the console goes on. What the run
	// answers is logged, not asserted.
	const seconds = 8
	_, conn, b = registerFor(t, r, maria, 1)
	console = b.console(conn, nil)
	running = b.runAsync(console, "SELECT SLEEP(8)")
	time.Sleep(time.Second)
	start = time.Now()
	b.must("POST", console+"/stop", map[string]any{}, http.StatusNoContent, nil)
	select {
	case answer = <-running:
	case <-time.After(30 * time.Second):
		t.Fatal("MariaDB, one connection: the statement did not end")
	}
	took = time.Since(start)
	t.Logf("TIME stop of a running statement, MariaDB, one connection: %v, answered %s", took.Round(time.Millisecond), summary(answer))
	// The server's SLEEP ends by the wall clock, this test measures by the
	// steady one: a computer whose wall clock is set forward while the
	// statement sleeps (the lab's is, about a second every half minute) ends
	// it that much earlier. A stopped statement answers at once, so three
	// seconds of margin still tell the two apart.
	if took < (seconds-3)*time.Second {
		t.Errorf("MariaDB, one connection: answered after %v with %s; the statement should have run to its end", took, summary(answer))
	}
	b.run(console, "SELECT 1")
}
