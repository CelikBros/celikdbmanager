package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// openRace is the sequence that once left an engine session nobody could
// close: two requests open the same connection together, the first one's
// sign-in fails because its browser gave up, and the second, which waited
// behind it, signs in. It returns once both have answered: the first with the
// engine's "stopped", the second with the open connection.
func (e *env) openRace(id string) {
	e.t.Helper()
	release := e.drv.HoldOpens()
	defer release()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := make(chan *httptest.ResponseRecorder, 1)
	req := e.request("POST", "/api/v1/connections/"+id+"/open", nil).WithContext(ctx)
	go func() { first <- e.send(req) }()
	e.waitHeldOpens(1)

	second := make(chan *httptest.ResponseRecorder, 1)
	req2 := e.request("POST", "/api/v1/connections/"+id+"/open", nil)
	go func() { second <- e.send(req2) }()
	// The second request now waits behind the first one's sign-in.
	time.Sleep(100 * time.Millisecond)

	cancel()
	select {
	case rec := <-first:
		e.want(rec, http.StatusUnprocessableEntity, "stopped", nil)
	case <-time.After(5 * time.Second):
		e.t.Fatal("the first request did not end")
	}
	e.waitHeldOpens(1)
	release()
	select {
	case rec := <-second:
		e.want(rec, http.StatusOK, "", nil)
	case <-time.After(5 * time.Second):
		e.t.Fatal("the second request did not end")
	}
}

func (e *env) waitHeldOpens(n int) {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for e.drv.HeldOpens() != n {
		if time.Now().After(deadline) {
			e.t.Fatalf("%d sign-ins held, want %d", e.drv.HeldOpens(), n)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestASignInBehindAFailedOneIsClosedBySignOut(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	for i := range 3 {
		if i > 0 {
			e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": adminPassword}), http.StatusNoContent, "", nil)
		}
		e.openRace(id)
		if n := e.drv.OpenSessions(); n != 1 {
			t.Fatalf("%d engine sessions open for one connection", n)
		}
		e.want(e.do("POST", "/api/v1/sign-out", nil), http.StatusNoContent, "", nil)
		if n := e.drv.OpenSessions(); n != 0 {
			t.Fatalf("round %d: after sign-out %d engine sessions are still open", i+1, n)
		}
	}
}

func TestASignInBehindAFailedOneIsClosedWithItsConnection(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	e.openRace(id)
	e.want(e.do("POST", "/api/v1/connections/"+id+"/close", nil), http.StatusNoContent, "", nil)
	if n := e.drv.OpenSessions(); n != 0 {
		t.Fatalf("after closing the connection %d engine sessions are still open", n)
	}
}

func TestASignInBehindAFailedOneEndsWithTheIdleSignIn(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	e.openRace(id)
	e.clock.Add(15 * time.Minute)
	e.srv.Sweep()
	if n := e.drv.OpenSessions(); n != 0 {
		t.Fatalf("after the idle end %d engine sessions are still open", n)
	}
}
