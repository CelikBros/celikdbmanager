package work

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// panicDriver is the stub driver, except that its sessions' Console panics
// while panics is set.
type panicDriver struct {
	coretest.Driver
	panics *atomic.Bool
}

func (d panicDriver) Open(ctx context.Context, target engine.Target, secrets engine.Secrets) (engine.Session, error) {
	s, err := d.Driver.Open(ctx, target, secrets)
	if err != nil {
		return nil, err
	}
	return panicSession{Session: s, panics: d.panics}, nil
}

type panicSession struct {
	engine.Session
	panics *atomic.Bool
}

func (s panicSession) Console(ctx context.Context, scope engine.Path) (engine.Console, error) {
	if s.panics.Load() {
		panic("the driver failed")
	}
	return s.Session.Console(ctx, scope)
}

// A driver that panics while a console is being opened does not keep the place
// the console had taken: every place is still there afterwards.
func TestADriverThatPanicsDoesNotKeepAConsolesPlace(t *testing.T) {
	reg := new(engine.Registry)
	panics := new(atomic.Bool)
	d := panicDriver{Driver: coretest.New(), panics: panics}
	if err := reg.Register(d); err != nil {
		t.Fatal(err)
	}
	src := func(id string) (engine.Target, engine.Secrets, any, error) {
		return engine.Target{Driver: coretest.ID, Values: map[string]string{"user": id}},
			engine.Secrets{"password": engine.NewSecret(coretest.Password)}, "about " + id, nil
	}
	w := New(Options{Registry: reg, Source: src})
	t.Cleanup(func() { _ = w.Close() })
	ctx := context.Background()

	panics.Store(true)
	for range 3 {
		func() {
			defer func() {
				if recover() == nil {
					t.Fatal("the driver's panic did not reach the caller")
				}
			}()
			_, _ = w.NewConsole(ctx, "c1", nil)
		}()
	}
	panics.Store(false)
	for i := range MaxConsolesPerConnection {
		if _, err := w.NewConsole(ctx, "c1", nil); err != nil {
			t.Fatalf("console %d after the panics: %v", i+1, err)
		}
	}
	w.mu.Lock()
	pending := w.pending
	w.mu.Unlock()
	if pending != 0 {
		t.Fatalf("%d places are still taken by consoles being opened", pending)
	}
}

// A confirmation token is good on the connection it was made for only: two
// consoles that differ in nothing but their connection get different tokens.
func TestAConfirmationTokenCoversTheConnection(t *testing.T) {
	w, _, _ := workspace(t)
	one := &Console{id: "same", connID: "c1", w: w}
	other := &Console{id: "same", connID: "c2", w: w}
	script := "drop table t"
	token := one.token(script, 0, Where{})
	if !one.confirmed(script, token, 0, Where{}) {
		t.Fatal("the token does not confirm its own script")
	}
	if other.confirmed(script, token, 0, Where{}) || other.token(script, 0, Where{}) == token {
		t.Fatal("a token made on one connection confirms the same script on another")
	}
	// Moving the boundary between the two identifiers changes the token too.
	a := &Console{id: "2", connID: "c1", w: w}
	b := &Console{id: "12", connID: "c", w: w}
	if a.token(script, 0, Where{}) == b.token(script, 0, Where{}) {
		t.Fatal("the connection and console identifiers are not kept apart in the token")
	}
}
