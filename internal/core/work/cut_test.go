package work

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// A connection test asked after the workspace was closed (the person's
// sign-in has ended) is refused, and no sign-in to the database is even tried.
func TestATestAfterTheWorkspaceClosedSignsInNowhere(t *testing.T) {
	w, d, _ := workspace(t)
	_ = w.Close()
	drv, _ := w.reg.Driver(coretest.ID)
	_, err := w.Test(context.Background(), drv, engine.Target{Driver: coretest.ID, Values: map[string]string{"user": "app"}},
		engine.Secrets{"password": engine.NewSecret(coretest.Password)})
	if !errors.Is(err, ErrEnded) {
		t.Fatalf("a test after the end: %v", err)
	}
	if n := d.Opens(); n != 0 {
		t.Fatalf("%d sign-ins tried", n)
	}
}

// A call's context ends with the workspace and with its connection's open
// work, with the cause, and the session is closed only once the call is done.
func TestACallEndsWithItsWork(t *testing.T) {
	for _, c := range []struct {
		name  string
		end   func(w *Workspace)
		cause error
	}{
		{"the workspace closed", func(w *Workspace) { _ = w.Close() }, ErrEnded},
		{"the connection closed", func(w *Workspace) { w.CloseConnection("c1") }, ErrNotOpen},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, d, _ := workspace(t)
			call, err := w.Call(context.Background(), "c1")
			if err != nil {
				t.Fatal(err)
			}
			if call.Interrupted() != nil || call.Ctx.Err() != nil {
				t.Fatal("a new call is cut already")
			}
			ended := make(chan struct{})
			go func() {
				defer close(ended)
				c.end(w)
			}()
			select {
			case <-call.Ctx.Done():
			case <-time.After(5 * time.Second):
				t.Fatal("the call's context did not end")
			}
			if err := call.Interrupted(); !errors.Is(err, c.cause) {
				t.Fatalf("the call was cut by %v", err)
			}
			// The call has not returned yet: the session stays open.
			time.Sleep(50 * time.Millisecond)
			if d.OpenSessions() != 1 {
				t.Fatal("the session was closed under a call")
			}
			call.Done()
			call.Done() // a second Done changes nothing
			<-ended
			waitFor(t, "the session to close", func() bool { return d.OpenSessions() == 0 })
			// After the end, a new call is refused.
			if c.cause == ErrEnded {
				if _, err := w.Call(context.Background(), "c1"); !errors.Is(err, ErrEnded) {
					t.Fatalf("a call after the end: %v", err)
				}
			}
		})
	}
}

// A call that ends with its request is not an interruption: the work goes on.
func TestACallEndedByItsRequestIsNotCut(t *testing.T) {
	w, d, _ := workspace(t)
	ctx, cancel := context.WithCancel(context.Background())
	call, err := w.Call(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	<-call.Ctx.Done()
	if err := call.Interrupted(); err != nil {
		t.Fatalf("a call ended by its request: %v", err)
	}
	call.Done()
	if !w.IsOpen("c1") || d.OpenSessions() != 1 {
		t.Fatal("the connection was closed with the call")
	}
	if _, err := w.CallOpen(context.Background(), "c2"); !errors.Is(err, ErrNotOpen) {
		t.Fatalf("a call on a connection that is not open: %v", err)
	}
	open, err := w.CallOpen(context.Background(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	open.Done()
}
