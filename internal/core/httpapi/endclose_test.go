package httpapi

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
)

// within runs f and fails the test when it does not return in time.
func within(t *testing.T, d time.Duration, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s did not return within %v", what, d)
	}
}

// waitAllClosed waits, at most 5 seconds, until the stub has no engine
// session or console open.
func (e *env) waitAllClosed(when string) {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for e.drv.OpenSessions() != 0 || e.drv.OpenConsoles() != 0 {
		if time.Now().After(deadline) {
			e.t.Fatalf("%s: %d engine sessions, %d consoles open", when, e.drv.OpenSessions(), e.drv.OpenConsoles())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A driver whose Close does not return: a new sign-in ends the old one for the
// person at once (its cookie lets nothing in, its key is wiped) and does not
// wait for the old one's work to close; the next sign-in is not kept waiting
// either, and neither is the sweep that ends an idle sign-in. Once the closes
// return, everything is closed.
func TestABlockedCloseKeepsNobodyWaiting(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	e.console(id)
	old := e.auth.Current()
	oldCookie, oldKey := e.cookie, e.pageKey
	release := e.drv.HoldCloses()
	defer release()

	within(t, 3*time.Second, "a sign-in while the old one's work cannot close", func() {
		e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": adminPassword}), http.StatusNoContent, "", nil)
	})
	if !old.Ended() {
		t.Fatal("the old sign-in did not end")
	}
	if _, _, err := old.Resolve(id); !errors.Is(err, standalone.ErrKeyDropped) {
		t.Fatalf("the old sign-in's key was not wiped: %v", err)
	}
	if e.auth.Lookup(oldCookie, oldKey) != nil {
		t.Fatal("the old sign-in's values still sign in")
	}
	within(t, 3*time.Second, "the next sign-in", func() {
		e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": adminPassword}), http.StatusNoContent, "", nil)
	})

	// The current sign-in opens work, goes idle, and the sweep ends it.
	e.console(id)
	e.clock.Add(standalone.IdleLimit + time.Second)
	within(t, 3*time.Second, "the sweep", e.srv.Sweep)
	if e.auth.Current() != nil {
		t.Fatal("the idle sign-in was not ended")
	}
	// The closes run in the background (standalone.Auth's end, the
	// workspace's shut), so they are waited for, not assumed: the two
	// sign-ins that ended with work open, by the sign-in and by the sweep,
	// each hold their console's close (their session's waits behind it).
	for deadline := time.Now().Add(5 * time.Second); e.drv.HeldCloses() < 2; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d closes held within 5 seconds, want 2; the test proves nothing", e.drv.HeldCloses())
		}
	}

	release()
	deadline := time.Now().Add(5 * time.Second)
	for e.drv.OpenSessions() != 0 || e.drv.OpenConsoles() != 0 || e.drv.HeldCloses() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("after the closes returned: %d sessions, %d consoles open", e.drv.OpenSessions(), e.drv.OpenConsoles())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n := e.drv.CallsAfterClose(); n != 0 {
		t.Fatalf("%d calls on a console after it was closed", n)
	}
}
