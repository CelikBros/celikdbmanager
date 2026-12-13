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
//     with one the statement runs to its end (mariadb/session.go, watch), and
//     the test makes sure it did. What the run answers is measured and
//     logged, not asserted (on the lab's 11.8.9 on 13 December 2026: not_stopped
//     with one connection, stopped with two).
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
	//
	// The statement is not a SLEEP: a SLEEP ends by the server's wall clock,
	// which the lab machines set forward in steps while it sleeps (measured
	// up to 2.3 seconds lost within 8, and a SELECT SLEEP(8) answered 4.687
	// seconds after a stop asked one second in), so a bound on how long it
	// took could not tell "ran to its end" from "the stop ended it" however
	// the clock steps. It waits instead for a user lock that another sign-in
	// holds ("GET_LOCK": it waits until the lock is free, up to the timeout
	// given), and that sign-in releases it three seconds after the stop, by
	// this test's own steady clock. So the statement can end before the
	// release only if something ended it: an answer before the release fails
	// the test, whatever the wall clock does. And the server says afterwards
	// whether the statement ran to its end: then its connection, the
	// console's, holds the user lock (IS_USED_LOCK names it); a stopped
	// GET_LOCK takes no lock. The wall clock reaches the statement only
	// through GET_LOCK's own timeout of 60 seconds, which ends it with 0 and
	// no lock, and so fails the test rather than passing it.
	const (
		userLock = "cdmtest_panel_times_one"
		hold     = 3 * time.Second
	)
	_, holderConn, hb := registerFor(t, r, maria, 1)
	holder := hb.console(holderConn, nil)
	if got := summary(hb.run(holder, "SELECT GET_LOCK('"+userLock+"', 0)")); got != "value 1" {
		t.Fatalf("MariaDB, one connection: the user lock was not taken: %s", got)
	}
	_, conn, b = registerFor(t, r, maria, 1)
	console = b.console(conn, nil)
	running = b.runAsyncConfirmed(console, "SELECT GET_LOCK('"+userLock+"', 60)")
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		waiting := hb.run(holder, "SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE STATE = 'User lock' AND INFO LIKE 'SELECT GET_LOCK(''"+userLock+"'', 60)'")
		if summary(waiting) == "value 1" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("MariaDB, one connection: the statement did not come to wait for the user lock: %s", summary(waiting))
		}
	}
	start = time.Now()
	b.must("POST", console+"/stop", map[string]any{}, http.StatusNoContent, nil)
	select {
	case answer = <-running:
		t.Fatalf("MariaDB, one connection: answered %s after %v, while the lock it waits for was still held: the stop ended it",
			summary(answer), time.Since(start).Round(time.Millisecond))
	case <-time.After(time.Until(start.Add(hold))):
	}
	hb.run(holder, "SELECT RELEASE_LOCK('"+userLock+"')")
	released := time.Since(start)
	select {
	case answer = <-running:
	case <-time.After(30 * time.Second):
		t.Fatal("MariaDB, one connection: the statement did not end")
	}
	took = time.Since(start)
	t.Logf("TIME stop of a running statement, MariaDB, one connection: %v (the lock released %v after the stop), answered %s",
		took.Round(time.Millisecond), released.Round(time.Millisecond), summary(answer))
	if got := summary(b.run(console, "SELECT IS_USED_LOCK('"+userLock+"') = CONNECTION_ID()")); got != "value 1" {
		t.Errorf("MariaDB, one connection: after the run the console's connection does not hold the user lock (%s): "+
			"the statement did not run to its end; it answered %s", got, summary(answer))
	}
	b.run(console, "SELECT RELEASE_LOCK('"+userLock+"')")
	b.run(console, "SELECT 1")
}

// runAsyncConfirmed starts a script whose answer comes later, as runAsync
// does, confirming it first when the tool asks for a confirmation.
func (b *browser) runAsyncConfirmed(console, script string) chan runAnswer {
	done := make(chan runAnswer, 1)
	go func() {
		status, data := b.call("POST", console+"/run", map[string]string{"script": script})
		if status == http.StatusConflict {
			var c confirmAnswer
			_ = json.Unmarshal(data, &c)
			if c.Error.Code == "confirmation_required" {
				status, data = b.call("POST", console+"/run", map[string]string{"script": script, "confirmation": c.Confirmation})
			}
		}
		var out runAnswer
		if status == http.StatusOK {
			_ = json.Unmarshal(data, &out)
		}
		done <- out
	}()
	return done
}
