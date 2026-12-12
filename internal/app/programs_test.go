package app

import (
	"context"
	"sync"
	"testing"
	"time"
)

// Every program a test starts in this process is stopped when the test ends,
// whatever its outcome, and the test waits for it: a program left running
// holds its data directory's lock, so the test's temporary directory could not
// be removed, folders would stay behind, and tests after it would fail for a
// reason of no concern to them.

// stopWait bounds how long a test's end waits for a program to stop.
const stopWait = 20 * time.Second

// programs holds the programs the running tests started, with how each is
// stopped.
var programs sync.Map // *App -> *program

type program struct {
	mu sync.Mutex
	// served is set once the program serves; stopped once it was stopped
	// without serving (see stopNow).
	served  *served
	stopped bool
}

// served is a program serving in the background.
type served struct {
	cancel   context.CancelFunc
	finished chan struct{}
	err      error
}

// newApp is New for a test: the program it starts is stopped when the test
// ends.
func newApp(t *testing.T, cfg Config) (*App, error) {
	t.Helper()
	a, err := New(cfg)
	if err != nil {
		return a, err
	}
	p := &program{}
	programs.Store(a, p)
	t.Cleanup(func() {
		defer programs.Delete(a)
		p.mu.Lock()
		s, stopped := p.served, p.stopped
		p.stopped = true
		p.mu.Unlock()
		switch {
		case s != nil:
			_ = s.stop(t)
		case !stopped:
			closeUnserved(a)
		}
	})
	return a, nil
}

// serveApp serves a in the background until the test ends or stop is called.
func serveApp(t *testing.T, a *App) *served {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	s := &served{cancel: cancel, finished: make(chan struct{})}
	if v, ok := programs.Load(a); ok {
		p := v.(*program)
		p.mu.Lock()
		p.served = s
		p.mu.Unlock()
	}
	go func() {
		defer close(s.finished)
		s.err = a.Serve(ctx)
	}()
	t.Cleanup(func() { _ = s.stop(t) })
	return s
}

// stop ends the program and waits until it has stopped, at most stopWait. It
// may be called more than once; each returns what Serve returned.
func (s *served) stop(t *testing.T) error {
	s.cancel()
	select {
	case <-s.finished:
		return s.err
	case <-time.After(stopWait):
		t.Error("the program did not stop")
		return nil
	}
}

// closeUnserved lets go of what New took for a program that never served.
func closeUnserved(a *App) {
	closeAll(a.listeners)
	a.api.Close()
	_ = a.lock.Close()
}
