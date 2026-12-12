package mariadb

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// The tests in this file prove what the contract round of 5 December 2026
// built: Close ends the calls that run, and the bound of Activity.

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if done() {
			return
		}
	}
	t.Fatalf("waited in vain for %s", what)
}

// TestCloseEndsTheCallsThatRun: a count that runs on the server when the
// session is closed ends, with CodeConnectionLost, and its guard stops the
// statement on the server (KILL QUERY). Close does not wait for that (0s on
// the lab): the pool closes a connection in use when it is given back. A call
// after Close answers the same code.
func TestCloseEndsTheCallsThatRun(t *testing.T) {
	env := lab(t)
	other := throwaway(t, "cdmtest_fix9_my_close")
	execIn(t, other, engine.Path{"cdmtest_fix9_my_close"}, "CREATE VIEW slow AS SELECT SLEEP(30) AS x")
	ctx := context.Background()
	s, err := New().Open(ctx, socket(env, env["USER"]), password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() {
		_, err := s.Count(ctx, engine.CountRequest{Relation: engine.Ref{Path: engine.Path{"cdmtest_fix9_my_close"},
			Kind: engine.KindView, Name: "slow"}, Limits: engine.Limits{Timeout: time.Minute, MaxRows: 10, MaxCellBytes: 100}})
		ended <- err
	}()
	watch, err := other.Console(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close()
	running := "SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE INFO LIKE '%COUNT(*)%slow%' AND ID <> CONNECTION_ID()"
	waitFor(t, "the count to run", func() bool { return result(t, watch, running)[0][0] == "1" })
	start := time.Now()
	_ = s.Close()
	took := time.Since(start)
	select {
	case err := <-ended:
		if engine.CodeOf(err) != engine.CodeConnectionLost {
			t.Errorf("the count ended with %v, want code %q", err, engine.CodeConnectionLost)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the count did not end after Close")
	}
	if took > 6*time.Second {
		t.Errorf("Close took %v", took)
	}
	t.Logf("Close took %v", took.Round(time.Millisecond))
	waitFor(t, "the count to end on the server", func() bool { return result(t, watch, running)[0][0] == "0" })
	if _, err := s.List(ctx, nil, ""); engine.CodeOf(err) != engine.CodeConnectionLost {
		t.Errorf("a call after Close: %v, want code %q", err, engine.CodeConnectionLost)
	}
}

// TestActivityIsBoundedOnTheServer: with the bound lowered to one, two running
// statements of the session list as one, the longest running, and more. The
// statements run far longer than the test looks at them and are ended when it
// has seen what it came for: a statement of a few seconds left a window of
// under a second, which a busy machine or a clock that steps forward closed.
func TestActivityIsBoundedOnTheServer(t *testing.T) {
	s := throwaway(t, "cdmtest_fix9_my_activity")
	defer func(n int) { maxActivity = n }(maxActivity)
	maxActivity = 1
	ctx, end := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	defer wg.Wait()
	defer end()
	for i := range 2 {
		c, err := s.Console(ctx, engine.Path{"cdmtest_fix9_my_activity"})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, _ := c.Split(fmt.Sprintf("SELECT SLEEP(20), %d", i))
			if out, err := c.Run(ctx, st[0], conformance.Limits); err == nil {
				for {
					if _, err := out.Next(ctx); err != nil {
						break
					}
				}
				_ = out.Close()
			}
		}()
		time.Sleep(1100 * time.Millisecond)
	}
	waitFor(t, "both statements to be listed apart", func() bool {
		list, err := s.Activity(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return list.More && len(list.Entries) == 1 && strings.HasSuffix(list.Entries[0].Statement, ", 0")
	})
}
