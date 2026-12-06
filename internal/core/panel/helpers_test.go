package panel

import (
	"crypto/rand"
	"sync"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// env is a registry over the stub driver, with a clock the test moves.
type env struct {
	t     *testing.T
	reg   *Registry
	clock *coretest.Clock
	drv   coretest.Driver
	drvs  *engine.Registry
}

func newEnv(t *testing.T, o Options) *env {
	t.Helper()
	drvs := new(engine.Registry)
	drv := coretest.New()
	if err := drvs.Register(drv); err != nil {
		t.Fatal(err)
	}
	clock := coretest.NewClock()
	o.Drivers, o.Now = drvs, clock.Now
	reg, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reg.EndAll() })
	return &env{t: t, reg: reg, clock: clock, drv: drv, drvs: drvs}
}

func newBinding() []byte {
	b := make([]byte, BindingSize)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

// valid returns a registration that passes every check: account "acct-1",
// panel session "ps-1", database user user.
func valid(user string) Registration {
	return Registration{
		Binding:      newBinding(),
		PanelSession: "ps-1",
		Account:      "acct-1",
		Origin:       "https://db.example",
		ReturnLink:   "https://panel.example/home",
		Language:     "en",
		Idle:         15 * time.Minute,
		Life:         time.Hour,
		Driver:       coretest.ID,
		Values:       map[string]string{"via": "network", "host": "db", "port": "1", "user": user},
		Secrets:      map[string][]byte{"password": []byte(coretest.Password)},
		Databases:    []string{"shop"},
	}
}

// register registers r and fails the test on an error. It returns the sign-in
// and a copy of the binding (Register clears the caller's).
func (e *env) register(r Registration) (*Signin, []byte) {
	e.t.Helper()
	binding := append([]byte(nil), r.Binding...)
	s, err := e.reg.Register(r)
	if err != nil {
		e.t.Fatalf("register: %v", err)
	}
	return s, binding
}

// closer counts its closes; with hold set, Close waits until hold is closed.
type closer struct {
	mu     sync.Mutex
	closes int
	hold   chan struct{}
	closed chan struct{}
}

func newCloser() *closer { return &closer{closed: make(chan struct{})} }

func (c *closer) Close() error {
	c.mu.Lock()
	c.closes++
	first := c.closes == 1
	c.mu.Unlock()
	if first {
		close(c.closed)
	}
	if c.hold != nil {
		<-c.hold
	}
	return nil
}

func (c *closer) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closes
}

// waitClosed waits for c's first close, at most a few seconds.
func (c *closer) waitClosed(t *testing.T) {
	t.Helper()
	select {
	case <-c.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the attached value was not closed")
	}
}
