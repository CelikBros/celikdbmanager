package mariadb

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// TestReadsWaitingForATableLockAreBounded holds tables under another
// session's exclusive metadata lock (CREATE TABLE ... SELECT holds the new
// table's until it ends, eachRead) and times what waits for it:
//
//   - the estimate of a count (estimate) answers locked within the contract's
//     lock limit (engine.StructureLockWait), not after the server's own
//     lock_wait_timeout;
//   - the table list (List) answers locked; its statement waits
//     lock_wait_timeout (lockWait) for each table it finds locked, so with
//     three tables locked it waits about three times as long as with one,
//     within its statement's time limit (engine.StructureTimeout), which
//     bounds it whatever the number. The times are logged.
func TestReadsWaitingForATableLockAreBounded(t *testing.T) {
	const db = "cdmtest_fu_locks"
	env := lab(t)
	s := throwaway(t, db)
	ss := s.(*session)
	ctx := context.Background()
	watcher, err := rawConn(env, env["USER"], env["PASSWORD"])
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Close()
	var global string
	if err := watcher.QueryRowContext(ctx, "SELECT @@GLOBAL.lock_wait_timeout").Scan(&global); err != nil {
		t.Fatal(err)
	}
	t.Logf("the server's own lock_wait_timeout: %s s", global)
	// hold makes each named table with CREATE TABLE ... SELECT SLEEP(secs)
	// on a connection of its own and waits until every one is running; the
	// returned function waits until they have ended.
	hold := func(t *testing.T, secs int, names ...string) func() {
		t.Helper()
		var wg sync.WaitGroup
		for _, name := range names {
			holder, err := rawConn(env, env["USER"], env["PASSWORD"])
			if err != nil {
				t.Fatal(err)
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer holder.Close()
				_, _ = holder.ExecContext(ctx, "CREATE TABLE "+db+"."+name+" SELECT SLEEP("+strconv.Itoa(secs)+") AS n")
			}()
		}
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			var n int
			if err := watcher.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.PROCESSLIST
				WHERE INFO LIKE 'CREATE TABLE `+db+`.%' AND STATE = 'User sleep'`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n == len(names) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%d of %d holders are running", n, len(names))
			}
		}
		return wg.Wait
	}

	t.Run("the estimate of a count", func(t *testing.T) {
		done := hold(t, 6, "held")
		defer done()
		bctx, end := ss.bind(ctx)
		defer end()
		qctx, cancel := context.WithTimeout(bctx, 5*time.Second)
		defer cancel()
		start := time.Now()
		var got error
		err := ss.withConn(qctx, func(p *pinned) error {
			_, got = p.estimate(qctx, db, "held")
			return nil
		})
		took := time.Since(start)
		t.Logf("the estimate under the lock: %v after %v", got, took.Round(time.Millisecond))
		if err != nil || engine.CodeOf(got) != engine.CodeLocked || took > engine.StructureLockWait+2*time.Second {
			t.Errorf("the estimate under the lock: %v %v after %v; want locked within %v", err, got, took, engine.StructureLockWait)
		}
	})

	t.Run("the table list", func(t *testing.T) {
		for _, names := range [][]string{{"one"}, {"two_a", "two_b", "two_c"}} {
			done := hold(t, 10, names...)
			start := time.Now()
			_, err := s.List(ctx, engine.Path{db}, "")
			took := time.Since(start)
			t.Logf("the list with %d tables locked: %v after %v", len(names), engine.CodeOf(err), took.Round(time.Millisecond))
			if engine.CodeOf(err) != engine.CodeLocked || took > engine.StructureTimeout+3*time.Second {
				t.Errorf("the list with %d tables locked: %v after %v; want locked within %v", len(names), err, took, engine.StructureTimeout)
			}
			done()
			execIn(t, s, engine.Path{db}, func() []string {
				var out []string
				for _, n := range names {
					out = append(out, "DROP TABLE IF EXISTS "+n)
				}
				return out
			}()...)
		}
	})
}
