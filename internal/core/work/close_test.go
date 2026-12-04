package work

import (
	"context"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// shortCloseWait shortens how long a close waits, for one test.
func shortCloseWait(t *testing.T, d time.Duration) {
	t.Helper()
	old := closeWait
	closeWait = d
	t.Cleanup(func() { closeWait = old })
}

// A statement that does not stop when its context ends (a driver that keeps
// to the contract would stop it): closing its console gives up waiting after
// closeWait, and the engine console is closed only once the statement has
// returned, after the last question asked of it. Nothing is ever called on a
// console after its Close.
func TestAConsoleIsNeverUsedAfterItWasClosed(t *testing.T) {
	shortCloseWait(t, 200*time.Millisecond)
	w, d, _ := workspace(t)
	ctx := context.Background()
	release := d.HoldDeaf()
	defer release()
	cid, err := w.NewConsole(ctx, "c1", engine.Path{"app"})
	if err != nil {
		t.Fatal(err)
	}
	k, _ := w.Console("c1", cid)
	ran := make(chan struct{})
	go func() {
		defer close(ran)
		_, _ = k.Run(ctx, "deaf", "", limits)
	}()
	for running, _ := k.Status(); !running; running, _ = k.Status() {
		time.Sleep(5 * time.Millisecond)
	}
	start := time.Now()
	if err := w.CloseConsole("c1", cid); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("closing the console waited %v for a statement that does not stop", took)
	}
	consoles := d.Sessions()[0].Consoles()
	if consoles[0].IsClosed() {
		t.Error("the engine console was closed while its statement still ran")
	}
	release()
	<-ran
	deadline := time.Now().Add(5 * time.Second)
	for !consoles[0].IsClosed() {
		if time.Now().After(deadline) {
			t.Fatal("the engine console was not closed once its statement returned")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if n := d.CallsAfterClose(); n != 0 {
		t.Fatalf("%d calls on a console after it was closed", n)
	}
}

// Closing the workspace, with a statement that does not stop and a driver
// whose closes do not return, gives up after closeWait; what was not closed
// is closed in the background once it can be.
func TestClosingTheWorkspaceIsBounded(t *testing.T) {
	shortCloseWait(t, 200*time.Millisecond)
	w, d, _ := workspace(t)
	ctx := context.Background()
	if _, err := w.NewConsole(ctx, "c1", nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.Session(ctx, "c2"); err != nil {
		t.Fatal(err)
	}
	release := d.HoldCloses()
	defer release()
	start := time.Now()
	_ = w.Close()
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("closing the workspace waited %v for closes that do not return", took)
	}
	release()
	deadline := time.Now().Add(5 * time.Second)
	for d.OpenSessions() != 0 || d.OpenConsoles() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("%d sessions and %d consoles left open", d.OpenSessions(), d.OpenConsoles())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if n := d.CallsAfterClose(); n != 0 {
		t.Fatalf("%d calls on a console after it was closed", n)
	}
}
