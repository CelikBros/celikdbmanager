package postgres

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

const clientCheckPort = 55481

func TestChecksClientByVersion(t *testing.T) {
	for version, want := range map[string]bool{
		"13.16": false, "14.0": true, "16.15 (Ubuntu 16.15-1)": true, "17.12": true, "18.7": true,
		"9.6.24": false, "": false, "devel": false,
	} {
		if got := checksClient(version); got != want {
			t.Errorf("checksClient(%q) = %v, want %v", version, got, want)
		}
	}
}

// TestABackendEndsWhenTheToolLetsGo proves on a private cluster that a
// backend whose statement catches the cancel ends soon after the tool has
// given its connection up (clientCheckInterval): the statement catches
// query_canceled in a loop, the console's time limit sends the cancel, the
// tool gives the connection up five seconds later, the library closes its
// socket once its own drain ends (at most 15 seconds later, pgconn's
// asyncClose), and the backend is gone within a few seconds of that. The control, the same statement after the
// person's SET client_connection_check_interval = 0, leaves the backend
// running. Every connection of the session, the pool's made at sign-in
// included, starts with the setting.
func TestABackendEndsWhenTheToolLetsGo(t *testing.T) {
	if os.Getenv("CDM_LAB_PG_HOST") == "" && os.Getenv("CDM_LAB_REQUIRED") == "" {
		t.Skip("no lab engine: run lab/conformance.sh")
	}
	cl := startCluster(t, "cdmtest_alive_", clientCheckPort, "UTF8")
	s := cl.open(t)
	ctx := context.Background()

	var pooled string
	h, err := s.(*session).conns(ctx, "postgres")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.QueryRow(ctx, "SHOW client_connection_check_interval").Scan(&pooled); err != nil || pooled != "1s" {
		t.Errorf("a connection of the pool: client_connection_check_interval %q %v, want 1s", pooled, err)
	}

	cfg, err := pgconn.ParseConfig("host=" + cl.dir + " port=" + strconv.Itoa(cl.port) + " dbname=postgres user=" + cl.user)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Password = cl.password
	watcher, err := pgconn.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Close(context.Background())
	alive := func(pid uint32) bool {
		res := watcher.ExecParams(ctx, "SELECT count(*) FROM pg_stat_activity WHERE pid = $1",
			[][]byte{[]byte(strconv.Itoa(int(pid)))}, nil, nil, nil).Read()
		if res.Err != nil || len(res.Rows) != 1 {
			t.Fatalf("pg_stat_activity: %v", res.Err)
		}
		return string(res.Rows[0][0]) == "1"
	}

	const catches = `DO $$ BEGIN LOOP BEGIN PERFORM pg_sleep(0.2); EXCEPTION WHEN query_canceled THEN NULL; END; END LOOP; END $$`
	limits := engine.Limits{Timeout: time.Second, MaxRows: 10, MaxCellBytes: 100}
	run := func(c *console) (uint32, time.Time) {
		pid := c.conn.PID()
		out, err := c.Run(ctx, split1(t, c, catches), limits)
		if err == nil {
			for {
				if _, err = out.Next(ctx); err != nil {
					break
				}
			}
			_ = out.Close()
		}
		gaveUp := time.Now()
		t.Logf("the statement that catches the cancel ended with %v", err)
		if !c.conn.IsClosed() {
			t.Fatal("the console's connection still stands")
		}
		return pid, gaveUp
	}

	c := openIn(t, s, nil).(*console)
	if got := must(t, c, "SHOW client_connection_check_interval"); got[0] != "1s" {
		t.Fatalf("a console's connection: client_connection_check_interval %q, want 1s", got[0])
	}
	pid, gaveUp := run(c)
	select {
	case <-c.conn.CleanupDone():
	case <-time.After(20 * time.Second):
		t.Fatal("the library did not close the connection's socket")
	}
	closed := time.Now()
	t.Logf("the socket closed %v after the tool gave its connection up", closed.Sub(gaveUp).Round(time.Millisecond))
	for alive(pid) {
		if time.Since(closed) > 3*time.Second {
			t.Fatalf("the backend %d still runs %v after the socket closed", pid, time.Since(closed).Round(time.Millisecond))
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Logf("the backend ended %v after the socket closed", time.Since(closed).Round(time.Millisecond))

	// The control: without the check the backend runs on.
	c = openIn(t, s, nil).(*console)
	must(t, c, "SET client_connection_check_interval = 0")
	pid, _ = run(c)
	<-c.conn.CleanupDone()
	time.Sleep(4 * time.Second)
	if !alive(pid) {
		t.Error("the control: without the check the backend ended too; the test proves nothing")
	}
	if _, err := watcher.Exec(ctx, "SELECT pg_terminate_backend("+strconv.Itoa(int(pid))+")").ReadAll(); err != nil {
		t.Fatal(err)
	}
}
