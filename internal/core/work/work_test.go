package work

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

var limits = engine.Limits{Timeout: 5 * time.Second, MaxRows: 10, MaxCellBytes: 100}

func registry(t *testing.T) (*engine.Registry, coretest.Driver) {
	t.Helper()
	reg := new(engine.Registry)
	d := coretest.New()
	if err := reg.Register(d); err != nil {
		t.Fatal(err)
	}
	return reg, d
}

func TestCheckConnection(t *testing.T) {
	reg, _ := registry(t)
	good := func() map[string]string {
		return map[string]string{"via": "network", "host": "db", "port": "5432", "user": "u"}
	}
	cases := []struct {
		name    string
		driver  string
		change  func(map[string]string)
		secrets []string
		field   string
	}{
		{"a complete connection", coretest.ID, nil, []string{"password"}, ""},
		{"no secret at all", coretest.ID, nil, nil, ""},
		{"an unknown driver", "nope", nil, nil, "driver"},
		{"an unknown key", coretest.ID, func(v map[string]string) { v["colour"] = "red" }, nil, "colour"},
		{"a secret sent as a value", coretest.ID, func(v map[string]string) { v["password"] = "x" }, nil, "password"},
		{"a value sent as a secret", coretest.ID, nil, []string{"host"}, "host"},
		{"an unknown secret", coretest.ID, nil, []string{"token"}, "token"},
		{"a required field missing", coretest.ID, func(v map[string]string) { delete(v, "user") }, nil, "user"},
		{"a required field blank", coretest.ID, func(v map[string]string) { v["user"] = "  " }, nil, "user"},
		{"a required field shown by its controller", coretest.ID, func(v map[string]string) { delete(v, "host") }, nil, "host"},
		{"a required field that is hidden is not asked for", coretest.ID, func(v map[string]string) {
			v["via"] = "socket"
			v["socket"] = "/run/db.sock"
			delete(v, "host")
			delete(v, "port")
		}, nil, ""},
		{"a field shown only for the other choice", coretest.ID, func(v map[string]string) {
			v["via"] = "socket"
			delete(v, "host")
		}, nil, "socket"},
		{"a choice outside its choices", coretest.ID, func(v map[string]string) { v["via"] = "pigeon" }, nil, "via"},
		{"a number that is not a number", coretest.ID, func(v map[string]string) { v["port"] = "54x" }, nil, "port"},
		{"a number with a sign and a fraction", coretest.ID, func(v map[string]string) { v["port"] = "-1.5" }, nil, ""},
		{"a toggle that is neither", coretest.ID, func(v map[string]string) { v["compress"] = "yes" }, nil, "compress"},
		{"a toggle", coretest.ID, func(v map[string]string) { v["compress"] = "true" }, nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			values := good()
			if c.change != nil {
				c.change(values)
			}
			_, err := CheckConnection(reg, c.driver, values, c.secrets, nil)
			if c.field == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			var fe *FieldError
			if !errors.As(err, &fe) {
				t.Fatalf("accepted or refused without naming a field: %v", err)
			}
			if fe.Field != c.field || !strings.Contains(fe.Message, `"`+c.field+`"`) {
				t.Fatalf("refused naming %q (%s), want %q", fe.Field, fe.Message, c.field)
			}
		})
	}
}

func TestCheckConnectionNeverRepeatsAValue(t *testing.T) {
	reg, _ := registry(t)
	const value = "Hunter2-typed-in-the-wrong-box"
	for _, values := range []map[string]string{
		{"via": value, "user": "u", "host": "h"},
		{"via": "network", "user": "u", "host": "h", "port": value},
		{"via": "network", "user": "u", "host": "h", "compress": value},
	} {
		_, err := CheckConnection(reg, coretest.ID, values, nil, nil)
		if err == nil || strings.Contains(err.Error(), value) {
			t.Fatalf("%v", err)
		}
	}
}

func workspace(t *testing.T) (*Workspace, coretest.Driver, *coretest.Clock) {
	t.Helper()
	reg, d := registry(t)
	clock := coretest.NewClock()
	src := func(id string) (engine.Target, engine.Secrets, error) {
		if id != "c1" && id != "c2" {
			return engine.Target{}, nil, ErrUnknownConnection
		}
		return engine.Target{Driver: coretest.ID, Values: map[string]string{"user": id}},
			engine.Secrets{"password": engine.NewSecret(coretest.Password)}, nil
	}
	w := New(Options{Registry: reg, Source: src, Now: clock.Now})
	t.Cleanup(func() { _ = w.Close() })
	return w, d, clock
}

func TestASessionIsOpenedOnceAndClosedWithItsConnection(t *testing.T) {
	w, d, _ := workspace(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := w.Session(ctx, "c1"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := len(d.Sessions()); n != 1 {
		t.Fatalf("five requests together signed in %d times", n)
	}
	cid, err := w.NewConsole(ctx, "c1", engine.Path{"app"})
	if err != nil {
		t.Fatal(err)
	}
	w.CloseConnection("c1")
	if d.OpenSessions() != 0 || d.OpenConsoles() != 0 {
		t.Fatalf("after closing the connection: %d sessions, %d consoles open", d.OpenSessions(), d.OpenConsoles())
	}
	if _, err := w.Console("c1", cid); !errors.Is(err, ErrUnknownConsole) {
		t.Fatalf("the console of a closed connection: %v", err)
	}
	if _, _, err := w.Session(ctx, "nope"); !errors.Is(err, ErrUnknownConnection) {
		t.Fatalf("an unknown connection: %v", err)
	}
}

func TestClosingTheWorkspaceClosesEverythingAndEndsIt(t *testing.T) {
	w, d, _ := workspace(t)
	ctx := context.Background()
	cid, err := w.NewConsole(ctx, "c1", nil)
	if err != nil {
		t.Fatal(err)
	}
	k, _ := w.Console("c1", cid)
	done := make(chan *RunResult)
	go func() {
		res, _ := k.Run(ctx, "sleep 30", "", limits)
		done <- res
	}()
	waitRunning(t, k)
	if _, _, err := w.Session(ctx, "c2"); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	select {
	case res := <-done:
		if res == nil || engine.CodeOf(res.Results[0].Err) != engine.CodeStopped {
			t.Fatalf("the running statement ended with %+v", res)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("closing did not stop the running statement")
	}
	if d.OpenSessions() != 0 || d.OpenConsoles() != 0 {
		t.Fatalf("after Close: %d sessions, %d consoles open", d.OpenSessions(), d.OpenConsoles())
	}
	if _, _, err := w.Session(ctx, "c1"); !errors.Is(err, ErrEnded) {
		t.Fatalf("a closed workspace opened a session: %v", err)
	}
}

func waitRunning(t *testing.T, k *Console) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if running, _ := k.Status(); running {
			// Give the stub a moment to start its sleep.
			time.Sleep(20 * time.Millisecond)
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the script never started")
}

func TestConfirmation(t *testing.T) {
	w, _, _ := workspace(t)
	ctx := context.Background()
	cid, _ := w.NewConsole(ctx, "c1", nil)
	other, _ := w.NewConsole(ctx, "c1", nil)
	k, _ := w.Console("c1", cid)
	k2, _ := w.Console("c1", other)

	ask := func(k *Console, script, token string) *ConfirmationRequired {
		t.Helper()
		_, err := k.Run(ctx, script, token, limits)
		var cr *ConfirmationRequired
		if !errors.As(err, &cr) {
			t.Fatalf("%q with token %q ran without confirmation: %v", script, token, err)
		}
		return cr
	}
	runs := func(k *Console, script, token string) *RunResult {
		t.Helper()
		res, err := k.Run(ctx, script, token, limits)
		if err != nil {
			t.Fatalf("%q did not run: %v", script, err)
		}
		return res
	}

	// Nothing to confirm: runs without a token.
	runs(k, "select 1; insert into t values (1); update t set a = 1 where b = 2", "")
	// The other console has run as many scripts, so only its identity tells
	// the two apart.
	runs(k2, "select 1", "")

	script := "select 1; drop table t; gibberish here"
	cr := ask(k, script, "")
	if len(cr.Statements) != 2 || cr.Statements[0].Text != "drop table t" || cr.Statements[1].Effect != engine.EffectUnknown {
		t.Fatalf("statements needing confirmation: %+v", cr.Statements)
	}
	token := cr.Token

	tampered := []byte(token)
	tampered[3] ^= 1
	ask(k, script, string(tampered))
	ask(k, script, token+"A")
	ask(k, script+" ", token)              // another script
	ask(k, "drop table t", token)          // another script
	ask(k2, script, token)                 // another console
	ask(k, strings.ToUpper(script), token) // another script, same statements to the eye

	res := runs(k, script, token)
	if len(res.Results) != 3 {
		t.Fatalf("results: %+v", res.Results)
	}
	// The token was for that run only.
	again := ask(k, script, token)
	if again.Token == token {
		t.Fatal("the same token was issued for the next run")
	}
	runs(k, script, again.Token)
}

func TestARunStopsAtTheFirstErrorAndReportsTheTransaction(t *testing.T) {
	w, _, _ := workspace(t)
	ctx := context.Background()
	cid, _ := w.NewConsole(ctx, "c1", nil)
	k, _ := w.Console("c1", cid)
	res, err := k.Run(ctx, "begin; select 1; fail now; select 2", "", limits)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Results) != 3 || res.Results[2].Err == nil || engine.CodeOf(res.Results[2].Err) != engine.CodeStatement {
		t.Fatalf("results: %+v", res.Results)
	}
	if len(res.Results[1].Sets) != 1 || len(res.Results[1].Sets[0].Rows) != 2 || res.Results[1].Sets[0].Columns == nil {
		t.Fatalf("the select gave %+v", res.Results[1].Sets)
	}
	if !res.InTransaction {
		t.Fatal("the open transaction is not reported")
	}
	if _, inTx := k.Status(); !inTx {
		t.Fatal("the status does not report the open transaction")
	}
	if _, err := k.Run(ctx, "  ;; ", "", limits); !errors.Is(err, ErrEmptyScript) {
		t.Fatalf("an empty script: %v", err)
	}
}

func TestOneRunAtATimeAndStop(t *testing.T) {
	w, _, _ := workspace(t)
	ctx := context.Background()
	cid, _ := w.NewConsole(ctx, "c1", nil)
	k, _ := w.Console("c1", cid)
	done := make(chan *RunResult)
	go func() {
		res, _ := k.Run(ctx, "sleep 30; select 1", "", limits)
		done <- res
	}()
	waitRunning(t, k)
	if _, err := k.Run(ctx, "select 1", "", limits); !errors.Is(err, ErrBusy) {
		t.Fatalf("a second run: %v", err)
	}
	k.Stop()
	res := <-done
	if len(res.Results) != 1 || engine.CodeOf(res.Results[0].Err) != engine.CodeStopped {
		t.Fatalf("a stopped run: %+v", res.Results)
	}
	if _, err := k.Run(ctx, "select 1", "", limits); err != nil {
		t.Fatalf("the console is not usable after a stop: %v", err)
	}
}

func TestTheRequestGoingAwayEndsTheRun(t *testing.T) {
	w, _, _ := workspace(t)
	cid, _ := w.NewConsole(context.Background(), "c1", nil)
	k, _ := w.Console("c1", cid)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	res, err := k.Run(ctx, "sleep 30", "", limits)
	if err != nil || engine.CodeOf(res.Results[0].Err) != engine.CodeStopped {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestAnIdleConsoleIsClosed(t *testing.T) {
	w, d, now := workspace(t)
	ctx := context.Background()
	idle, _ := w.NewConsole(ctx, "c1", nil)
	used, _ := w.NewConsole(ctx, "c1", nil)

	now.Add(9 * time.Minute)
	asked, _ := w.NewConsole(ctx, "c1", nil)
	k, _ := w.Console("c1", used)
	if _, err := k.Run(ctx, "begin", "", limits); err != nil {
		t.Fatal(err)
	}
	now.Add(time.Minute)
	w.Sweep()
	if _, err := w.Console("c1", idle); !errors.Is(err, ErrUnknownConsole) {
		t.Fatalf("a console idle for 10 minutes is still there: %v", err)
	}
	if _, err := w.Console("c1", used); err != nil {
		t.Fatalf("a console used a minute ago was closed: %v", err)
	}
	if got := d.OpenConsoles(); got != 2 {
		t.Fatalf("%d consoles open, want 2", got)
	}

	// Asked for after its limit, before any sweep: closed then and there.
	now.Add(10 * time.Minute)
	if _, err := w.Console("c1", asked); !errors.Is(err, ErrUnknownConsole) {
		t.Fatalf("an idle console was handed out: %v", err)
	}
	w.Sweep()
	if got := d.OpenConsoles(); got != 0 {
		t.Fatalf("%d consoles open after the sweep, want 0", got)
	}
	// The console that held a transaction was closed by the engine console's
	// Close, which rolls it back.
	for _, s := range d.Sessions() {
		for _, c := range s.Consoles() {
			if c.InTransaction() {
				t.Fatal("a closed console still holds a transaction")
			}
		}
	}
}

func TestAConsoleRunningIsNeverIdle(t *testing.T) {
	w, _, now := workspace(t)
	ctx := context.Background()
	cid, _ := w.NewConsole(ctx, "c1", nil)
	k, _ := w.Console("c1", cid)
	done := make(chan struct{})
	go func() {
		_, _ = k.Run(ctx, "sleep 30", "", limits)
		close(done)
	}()
	waitRunning(t, k)
	now.Add(time.Hour)
	w.Sweep()
	if _, err := w.Console("c1", cid); err != nil {
		t.Fatalf("a running console was closed as idle: %v", err)
	}
	k.Stop()
	<-done
}
