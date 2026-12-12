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
	// A case without secrets sends the password, which the stub's form
	// requires.
	pw := map[string]bool{"password": true}
	cases := []struct {
		name    string
		driver  string
		change  func(map[string]string)
		secrets map[string]bool
		field   string
	}{
		{"a complete connection", coretest.ID, nil, pw, ""},
		// The stub's password is required, as every driver's secret is:
		// left out, or sent as "", it is missing.
		{"no secret at all", coretest.ID, nil, map[string]bool{}, "password"},
		{"a required secret sent empty", coretest.ID, nil, map[string]bool{"password": false}, "password"},
		{"an unknown driver", "nope", nil, nil, "driver"},
		{"an unknown key", coretest.ID, func(v map[string]string) { v["colour"] = "red" }, nil, "values"},
		{"a secret sent as a value", coretest.ID, func(v map[string]string) { v["password"] = "x" }, nil, "password"},
		{"a value sent as a secret", coretest.ID, nil, map[string]bool{"password": true, "host": true}, "host"},
		{"an unknown secret", coretest.ID, nil, map[string]bool{"password": true, "token": true}, "secrets"},
		{"a required field missing", coretest.ID, func(v map[string]string) { delete(v, "user") }, nil, "user"},
		{"a required field blank", coretest.ID, func(v map[string]string) { v["user"] = "  " }, nil, "user"},
		{"a required field shown by its controller", coretest.ID, func(v map[string]string) { delete(v, "host") }, nil, "host"},
		// A field left out takes its default, as the screen shows it: the
		// stub's port is required and defaults to "1"; its "via" defaults
		// to "network", which shows the host.
		{"a required field left out takes its default", coretest.ID, func(v map[string]string) { delete(v, "port") }, nil, ""},
		{"a controller left out takes its default", coretest.ID, func(v map[string]string) { delete(v, "via") }, nil, ""},
		{"a controller left out shows what its default shows", coretest.ID, func(v map[string]string) {
			delete(v, "via")
			delete(v, "host")
		}, nil, "host"},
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
			secrets := c.secrets
			if secrets == nil {
				secrets = pw
			}
			_, err := CheckConnection(reg, c.driver, values, secrets, nil)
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

// A required secret is given only when it is sent with a value, or kept as
// stored; sent as "" it is neither, whatever keep says ("" clears a stored
// secret). Its error is the one a missing field has.
func TestARequiredSecretIsNeverEmpty(t *testing.T) {
	reg, _ := registry(t)
	values := map[string]string{"via": "network", "host": "db", "port": "5432", "user": "u"}
	kept := func(string) bool { return true }
	for _, c := range []struct {
		name    string
		secrets map[string]bool
		keep    func(string) bool
		ok      bool
	}{
		{"sent", map[string]bool{"password": true}, nil, true},
		{"kept", nil, kept, true},
		{"sent and kept", map[string]bool{"password": true}, kept, true},
		{"left out", nil, nil, false},
		{"left out, not kept", nil, func(string) bool { return false }, false},
		{"sent empty", map[string]bool{"password": false}, nil, false},
		{"sent empty where it would be kept", map[string]bool{"password": false}, kept, false},
	} {
		_, err := CheckConnection(reg, coretest.ID, values, c.secrets, c.keep)
		var fe *FieldError
		switch {
		case c.ok && err != nil:
			t.Errorf("%s: refused: %v", c.name, err)
		case !c.ok && (!errors.As(err, &fe) || fe.Field != "password" || fe.Message != `the field "password" is required` || fe.Limit != 0):
			t.Errorf("%s: %v", c.name, err)
		}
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
	// A key that is not a field key is not repeated either: it may be a
	// password pasted into the wrong place.
	good := map[string]string{"via": "network", "user": "u", "host": "h"}
	withKey := map[string]string{value: "x"}
	for k, v := range good {
		withKey[k] = v
	}
	for _, c := range []struct {
		values  map[string]string
		secrets map[string]bool
		field   string
	}{
		{withKey, nil, "values"},
		{good, map[string]bool{value: true}, "secrets"},
		{good, map[string]bool{"password": true, "Host": true}, "secrets"},
	} {
		_, err := CheckConnection(reg, coretest.ID, c.values, c.secrets, nil)
		var fe *FieldError
		if !errors.As(err, &fe) || strings.Contains(err.Error(), value) || strings.Contains(err.Error(), "Host") || fe.Field != c.field {
			t.Fatalf("%v (field %v)", err, fe)
		}
	}
}

func workspace(t *testing.T) (*Workspace, coretest.Driver, *coretest.Clock) {
	t.Helper()
	reg, d := registry(t)
	clock := coretest.NewClock()
	src := func(id string) (engine.Target, engine.Secrets, any, error) {
		if id != "c1" && id != "c2" && id != "c3" && id != "c4" {
			return engine.Target{}, nil, nil, ErrUnknownConnection
		}
		return engine.Target{Driver: coretest.ID, Values: map[string]string{"user": id}},
			engine.Secrets{"password": engine.NewSecret(coretest.Password)}, "about " + id, nil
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

	// Each of these is asked about again. Each run the console takes with a
	// confirmation spends the confirmation then current (see begin), so each
	// is sent with a token given for it, made wrong in one way.
	ask(k2, script, token) // another console, which has run as many scripts
	tampered := []byte(token)
	tampered[3] ^= 1
	ask(k, script, string(tampered))
	ask(k, script, ask(k, script, "").Token+"A")
	ask(k, script+" ", ask(k, script, "").Token)              // another script
	ask(k, "drop table t", ask(k, script, "").Token)          // another script
	ask(k, strings.ToUpper(script), ask(k, script, "").Token) // another script, same statements to the eye
	// The token given before them all was spent by the tampered one.
	ask(k, script, token)

	token = ask(k, script, "").Token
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

func TestNoEntryIsLeftForAConnectionThatDidNotOpen(t *testing.T) {
	w, _, _ := workspace(t)
	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	for range 50 {
		if _, _, err := w.Session(context.Background(), "nope"); !errors.Is(err, ErrUnknownConnection) {
			t.Fatalf("an unknown connection: %v", err)
		}
		if _, _, err := w.Session(stopped, "c1"); engine.CodeOf(err) != engine.CodeStopped {
			t.Fatalf("a sign-in whose request ended: %v", err)
		}
	}
	w.mu.Lock()
	n := len(w.conns)
	w.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d entries left behind by sign-ins that failed", n)
	}
}

func TestARequestBehindAFailedSignInMakesItsOwnAttempt(t *testing.T) {
	w, d, _ := workspace(t)
	release := d.HoldOpens()
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() {
		_, _, err := w.Session(ctx, "c1")
		first <- err
	}()
	for d.HeldOpens() != 1 {
		time.Sleep(time.Millisecond)
	}
	second := make(chan error, 1)
	go func() {
		_, _, err := w.Session(context.Background(), "c1")
		second <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	if err := <-first; engine.CodeOf(err) != engine.CodeStopped {
		t.Fatalf("the first sign-in: %v", err)
	}
	for d.HeldOpens() != 1 {
		time.Sleep(time.Millisecond)
	}
	release()
	if err := <-second; err != nil {
		t.Fatalf("the request that waited: %v", err)
	}
	if !w.IsOpen("c1") || d.OpenSessions() != 1 {
		t.Fatalf("open %v, %d engine sessions", w.IsOpen("c1"), d.OpenSessions())
	}
	w.CloseConnection("c1")
	if d.OpenSessions() != 0 {
		t.Fatal("the session of the request that waited outlived its connection")
	}
}

func TestConsolesAreBounded(t *testing.T) {
	w, d, clock := workspace(t)
	ctx := context.Background()
	var first string
	for i := range MaxConsolesPerConnection {
		id, err := w.NewConsole(ctx, "c1", nil)
		if err != nil {
			t.Fatalf("console %d: %v", i+1, err)
		}
		if i == 0 {
			first = id
		}
	}
	if _, err := w.NewConsole(ctx, "c1", nil); !errors.Is(err, ErrTooManyConsoles) {
		t.Fatalf("a ninth console on one connection: %v", err)
	}
	if err := w.CloseConsole("c1", first); err != nil {
		t.Fatal(err)
	}
	if _, err := w.NewConsole(ctx, "c1", nil); err != nil {
		t.Fatalf("a console after one was closed: %v", err)
	}
	for _, conn := range []string{"c2", "c3"} {
		for range MaxConsolesPerConnection {
			if _, err := w.NewConsole(ctx, conn, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := w.NewConsole(ctx, "c4", nil); !errors.Is(err, ErrTooManyConsoles) {
		t.Fatalf("a twenty-fifth console in one sign-in: %v", err)
	}
	if n := d.OpenConsoles(); n != MaxConsoles {
		t.Fatalf("%d engine consoles open, want %d", n, MaxConsoles)
	}
	// Consoles idle past their limit are closed and do not count.
	clock.Add(ConsoleIdle)
	if _, err := w.NewConsole(ctx, "c4", nil); err != nil {
		t.Fatalf("idle consoles counted: %v", err)
	}
	if n := d.OpenConsoles(); n != 1 {
		t.Fatalf("%d engine consoles open after the idle ones were closed", n)
	}
}

func TestConsolesOpenedTogetherStayWithinTheBound(t *testing.T) {
	w, d, _ := workspace(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	opened := 0
	for range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := w.NewConsole(context.Background(), "c1", nil)
			if err == nil {
				mu.Lock()
				opened++
				mu.Unlock()
			} else if !errors.Is(err, ErrTooManyConsoles) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if opened != MaxConsolesPerConnection || d.OpenConsoles() != MaxConsolesPerConnection {
		t.Fatalf("%d consoles handed out, %d engine consoles open", opened, d.OpenConsoles())
	}
}
