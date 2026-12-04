package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
)

// endWithin is how long ending the work may take when every call under way
// honours its context, as the stub's do: the calls are told to stop first, so
// nothing waits for them to run to their end.
const endWithin = time.Second

// sendAsync serves a request in the background and returns its answer.
func (e *env) sendAsync(req *http.Request) chan *httptest.ResponseRecorder {
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- e.send(req) }()
	return done
}

// waitUntil waits until done reports true, at most five seconds.
func (e *env) waitUntil(what string, done func() bool) {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			e.t.Fatalf("waited in vain for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// answerOf waits for a background answer, at most five seconds.
func (e *env) answerOf(done chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	e.t.Helper()
	select {
	case rec := <-done:
		return rec
	case <-time.After(5 * time.Second):
		e.t.Fatal("the request under way did not answer")
		return nil
	}
}

// The calls on a connection's engine session, each made on something of the
// stub that runs until its context ends: one that then fails as stopped, and
// one that hands back rows all the same.
var waitingCalls = []struct {
	name, route string
	body        any
}{
	{"a read", "/read", map[string]any{"relation": refJSON{Path: []string{"app"}, Kind: "table", Name: "wait"}}},
	{"a read that hands back rows when stopped", "/read", map[string]any{"relation": refJSON{Path: []string{"app"}, Kind: "table", Name: "wait-rows"}}},
	{"a listing", "/list", map[string]any{"path": []string{"wait"}}},
	{"a description", "/describe", refJSON{Path: []string{"app"}, Kind: "table", Name: "wait"}},
	{"a count", "/count", map[string]any{"relation": refJSON{Path: []string{"app"}, Kind: "table", Name: "wait"}}},
	{"a console being opened", "/consoles", map[string]any{"path": []string{"wait"}}},
}

// How the work a call runs on can end, and what the call then answers.
var workEnds = []struct {
	name   string
	end    func(e *env, id string) *httptest.ResponseRecorder
	status int
	code   string
}{
	{"the sign-out", func(e *env, id string) *httptest.ResponseRecorder {
		return e.do("POST", "/api/v1/sign-out", nil)
	}, http.StatusUnauthorized, codeSignInRequired},
	{"an edit of the connection", func(e *env, id string) *httptest.ResponseRecorder {
		return e.put(id, map[string]any{
			"name": "main", "driver": coretest.ID,
			"values":  map[string]string{"via": "network", "host": "other", "port": "5432", "user": "app"},
			"secrets": map[string]string{"password": coretest.Password},
		})
	}, http.StatusConflict, codeNotOpen},
	{"a deletion of the connection", func(e *env, id string) *httptest.ResponseRecorder {
		return e.do("DELETE", "/api/v1/connections/"+id, nil)
	}, http.StatusConflict, codeNotOpen},
	{"closing the connection", func(e *env, id string) *httptest.ResponseRecorder {
		return e.do("POST", "/api/v1/connections/"+id+"/close", nil)
	}, http.StatusConflict, codeNotOpen},
}

// The review's run: a read of a view that sleeps on the server, then the
// person signs out (or the connection is edited, deleted or closed). The read
// is stopped at once, never answers 200 with what it read, and the sign-out (or
// the edit) answers within endWithin; the engine session is closed, and only
// after the call on it has returned.
func TestEndingTheWorkStopsTheCallsUnderWay(t *testing.T) {
	for _, call := range waitingCalls {
		for _, end := range workEnds {
			t.Run(call.name+", "+end.name, func(t *testing.T) {
				e := newEnv(t, nil)
				e.setUp()
				id := e.connection()
				e.want(e.do("POST", "/api/v1/connections/"+id+"/open", nil), http.StatusOK, "", nil)
				answer := e.sendAsync(e.request("POST", "/api/v1/connections/"+id+call.route, call.body))
				e.waitUntil("the call to be under way", func() bool { return e.drv.Waiting() == 1 })

				start := time.Now()
				rec := end.end(e, id)
				took := time.Since(start)
				if rec.Code/100 != 2 {
					t.Fatalf("%s: %d %s", end.name, rec.Code, rec.Body.String())
				}
				if took > endWithin {
					t.Fatalf("%s took %v", end.name, took)
				}
				e.want(e.answerOf(answer), end.status, end.code, nil)
				if n := e.drv.Waiting(); n != 0 {
					t.Fatalf("%d calls still under way", n)
				}
				if n := e.drv.OpenSessions(); n != 0 {
					t.Fatalf("%d engine sessions left open", n)
				}
				if n := e.drv.ClosedUnderCall(); n != 0 {
					t.Fatalf("%d sessions closed under a call", n)
				}
			})
		}
	}
}

// A sign-in to the database under way (the first use of a connection) is
// stopped too, and answers the same.
func TestEndingTheWorkStopsASignInUnderWay(t *testing.T) {
	for _, end := range workEnds {
		t.Run(end.name, func(t *testing.T) {
			e := newEnv(t, nil)
			e.setUp()
			id := e.connection()
			release := e.drv.HoldOpens()
			defer release()
			answer := e.sendAsync(e.request("POST", "/api/v1/connections/"+id+"/open", nil))
			e.waitUntil("the sign-in to be under way", func() bool { return e.drv.HeldOpens() == 1 })
			start := time.Now()
			if rec := end.end(e, id); rec.Code/100 != 2 {
				t.Fatalf("%s: %d %s", end.name, rec.Code, rec.Body.String())
			}
			e.want(e.answerOf(answer), end.status, end.code, nil)
			if took := time.Since(start); took > endWithin {
				t.Fatalf("the sign-in was stopped after %v", took)
			}
			if n := e.drv.HeldOpens(); n != 0 || e.drv.OpenSessions() != 0 {
				t.Fatalf("%d sign-ins under way, %d sessions open", n, e.drv.OpenSessions())
			}
		})
	}
}

// A connection test under way when the person signs out is stopped: it does
// not keep its sign-in to the database, nor the password it was sent, until
// its own time runs out.
func TestASignOutStopsAConnectionTest(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	release := e.drv.HoldOpens()
	defer release()
	answer := e.sendAsync(e.request("POST", "/api/v1/connections/test", map[string]any{
		"driver":  coretest.ID,
		"values":  map[string]string{"via": "network", "host": "db", "port": "5432", "user": "app"},
		"secrets": map[string]string{"password": coretest.Password},
	}))
	e.waitUntil("the test to be under way", func() bool { return e.drv.HeldOpens() == 1 })
	start := time.Now()
	e.want(e.do("POST", "/api/v1/sign-out", nil), http.StatusNoContent, "", nil)
	e.want(e.answerOf(answer), http.StatusUnauthorized, codeSignInRequired, nil)
	if took := time.Since(start); took > endWithin {
		t.Fatalf("the test was stopped after %v", took)
	}
	if n := e.drv.HeldOpens(); n != 0 || e.drv.OpenSessions() != 0 {
		t.Fatalf("%d sign-ins under way, %d sessions open", n, e.drv.OpenSessions())
	}
}

// A call that is not cut answers as before: the work's context is only ever
// ended by the end of the work.
func TestACallThatIsNotCutAnswers(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	var read readJSON
	e.want(e.do("POST", "/api/v1/connections/"+id+"/read", map[string]any{
		"relation": refJSON{Path: []string{"app"}, Kind: "table", Name: "t"}}), http.StatusOK, "", &read)
	if len(read.Rows) != 3 {
		t.Fatalf("%d rows", len(read.Rows))
	}
	// Two calls of the same sign-in, one after the other, on one session.
	e.want(e.do("POST", "/api/v1/connections/"+id+"/count", map[string]any{
		"relation": refJSON{Path: []string{"app"}, Kind: "table", Name: "t"}}), http.StatusOK, "", nil)
	if n := len(e.drv.Sessions()); n != 1 {
		t.Fatalf("%d sign-ins", n)
	}
}
