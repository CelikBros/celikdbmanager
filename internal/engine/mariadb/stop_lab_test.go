package mariadb

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/transfer"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The stop of an import ends the connection of the session's own user that
// holds the import's lock, and no other user's. The stop is asked while the
// client runs (engine.Transfers.StopImport), so with no connection of the
// user's own holding the lock (nothing running, or only another user's
// connection holding it) it answers not_stopped: it cannot confirm anything
// was stopped. That other connection goes on, also when the user holds
// PROCESS and so sees every connection (a sign-in that does not refuse a
// privileged user; KILL of another's connection would fail). The user's name
// holds an @, which a name may and a host may not. With the user's own
// connection holding the lock, the stop ends that one and answers nil.
func TestAStopEndsOnlyTheUsersOwnConnection(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	const (
		user  = "cdmtest_stop@user"
		other = "cdmtest_stop_other"
		nonce = "StopProof1"
		db    = "cdmtest_stop"
	)
	accounts := "'" + user + "'@'%', '" + other + "'@'%'"
	drop := func() { asRoot(t, env, "DROP USER IF EXISTS "+accounts, "DROP DATABASE IF EXISTS "+db) }
	drop()
	t.Cleanup(drop)
	pw := newPassword(t)
	asRoot(t, env, "CREATE USER '"+user+"'@'%' IDENTIFIED BY '"+pw+"'", "CREATE USER '"+other+"'@'%' IDENTIFIED BY '"+pw+"'",
		"CREATE DATABASE "+db, "GRANT ALL ON `"+likeEscaped(db)+"`.* TO '"+user+"'@'%'")
	tag := importTag(nonce)

	// holder is a connection of account, opened by the library alone, that
	// holds the import's lock.
	holder := func(account string) *sql.Conn {
		pool, err := rawConn(env, account, pw)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = pool.Close() })
		c, err := pool.Conn(ctx)
		if err != nil {
			t.Fatalf("a connection of %s: %v", account, strings.ReplaceAll(err.Error(), pw, "[secret]"))
		}
		t.Cleanup(func() { _ = c.Close() })
		var got sql.NullInt64
		if err := c.QueryRowContext(ctx, "SELECT GET_LOCK(?, 0)", tag).Scan(&got); err != nil || got.Int64 != 1 {
			t.Fatalf("the lock for %s: %v %v", account, got, err)
		}
		return c
	}
	alive := func(c *sql.Conn) bool {
		var one int
		return c.QueryRowContext(ctx, "SELECT 1").Scan(&one) == nil
	}
	stop := func(refuse bool) error {
		// A sign-in that refuses a privileged user is bound to the database
		// (the panel's way); one that does not is the stand-alone way's,
		// bound to no list, as a listed sign-in refuses a global right such
		// as PROCESS whatever else it allows.
		options := engine.OpenOptions{RefusePrivileged: true, Databases: []string{db}}
		if !refuse {
			options = engine.OpenOptions{}
		}
		s, err := Driver{}.OpenWith(ctx, network(env, user, tlsEncrypt), password(pw), options)
		if err != nil {
			t.Fatalf("the sign-in: %v", err)
		}
		defer s.Close()
		return s.(engine.Transfers).StopImport(ctx, engine.ImportRequest{Database: engine.Path{db}, Nonce: nonce, TimeLimit: time.Minute})
	}

	if err := stop(true); engine.CodeOf(err) != engine.CodeNotStopped {
		t.Fatalf("a stop that found nothing: %v, want %s", err, engine.CodeNotStopped)
	}
	theirs := holder(other)
	if err := stop(true); engine.CodeOf(err) != engine.CodeNotStopped {
		t.Errorf("a stop with another user's connection holding the lock: %v, want %s as with nothing found", err, engine.CodeNotStopped)
	}
	asRoot(t, env, "GRANT PROCESS ON *.* TO '"+user+"'@'%'")
	err := stop(false)
	asRoot(t, env, "REVOKE PROCESS ON *.* FROM '"+user+"'@'%'")
	if engine.CodeOf(err) != engine.CodeNotStopped {
		t.Errorf("a stop by a user who sees every connection, with another user's holding the lock: %v, want %s", err, engine.CodeNotStopped)
	}
	if !alive(theirs) {
		t.Fatal("the stop ended another user's connection")
	}
	if _, err := theirs.ExecContext(ctx, "DO RELEASE_LOCK(?)", tag); err != nil {
		t.Fatal(err)
	}
	mine := holder(user)
	if err := stop(true); err != nil {
		t.Errorf("a stop with the user's own connection holding the lock: %v", err)
	}
	if alive(mine) {
		t.Error("the stop left the user's own connection")
	}
}

// A file that gives the import's lock back (RELEASE_LOCK, reached through
// code the inspection cannot read) is not found by the stop: the stop answers
// not_stopped, and the statement the connection runs goes on, which is what
// the answer says. A connection of the user's own that does not end within
// the stop's wait (one that rolls back a large transaction as it ends, with
// the wait made short) is answered not_stopped as well, never nil.
func TestAStopThatCannotConfirmTheEndSaysNotStopped(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	const (
		user  = "cdmtest_stop_gone"
		nonce = "StopProof2"
		db    = "cdmtest_stop_gone"
	)
	drop := func() { asRoot(t, env, "DROP USER IF EXISTS '"+user+"'@'%'", "DROP DATABASE IF EXISTS "+db) }
	drop()
	t.Cleanup(drop)
	pw := newPassword(t)
	asRoot(t, env, "CREATE USER '"+user+"'@'%' IDENTIFIED BY '"+pw+"'", "CREATE DATABASE "+db,
		"GRANT ALL ON `"+likeEscaped(db)+"`.* TO '"+user+"'@'%'")
	tag := importTag(nonce)
	pool, err := rawConn(env, user, pw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	// Each subtest's connection goes back to the pool at its own end.
	conn := func(t *testing.T) *sql.Conn {
		c, err := pool.Conn(ctx)
		if err != nil {
			t.Fatalf("a connection of %s: %v", user, strings.ReplaceAll(err.Error(), pw, "[secret]"))
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	stop := func() error {
		s, err := Driver{}.OpenWith(ctx, network(env, user, tlsEncrypt), password(pw),
			engine.OpenOptions{RefusePrivileged: true, Databases: []string{db}})
		if err != nil {
			t.Fatalf("the sign-in: %v", err)
		}
		defer s.Close()
		return s.(engine.Transfers).StopImport(ctx, engine.ImportRequest{Database: engine.Path{db}, Nonce: nonce, TimeLimit: time.Minute})
	}

	t.Run("lock given back", func(t *testing.T) {
		c := conn(t)
		if _, err := c.ExecContext(ctx, "DO GET_LOCK(?, 0), RELEASE_LOCK(?)", tag, tag); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			var slept int
			done <- c.QueryRowContext(ctx, "SELECT SLEEP(3)").Scan(&slept)
		}()
		time.Sleep(200 * time.Millisecond)
		if err := stop(); engine.CodeOf(err) != engine.CodeNotStopped {
			t.Errorf("a stop that did not find the connection: %v, want %s", err, engine.CodeNotStopped)
		}
		if err := <-done; err != nil {
			t.Errorf("the connection's statement did not run on: %v", err)
		}
	})

	t.Run("slow to end", func(t *testing.T) {
		was := stopWait
		stopWait = time.Millisecond
		t.Cleanup(func() { stopWait = was })
		c := conn(t)
		for _, q := range []string{
			"CREATE TABLE " + db + ".big (a bigint) ENGINE=InnoDB",
			"START TRANSACTION",
			"INSERT INTO " + db + ".big SELECT seq FROM " + db + ".seq_1_to_1000000",
		} {
			if _, err := c.ExecContext(ctx, q); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
		var got sql.NullInt64
		if err := c.QueryRowContext(ctx, "SELECT GET_LOCK(?, 0)", tag).Scan(&got); err != nil || got.Int64 != 1 {
			t.Fatalf("the lock: %v %v", got, err)
		}
		if err := stop(); engine.CodeOf(err) != engine.CodeNotStopped {
			t.Errorf("a stop whose connection did not end within the wait: %v, want %s", err, engine.CodeNotStopped)
		}
	})
}

// A stop of an import whose statement goes on past the stop's wait ends the
// job failed with not_stopped, however the client program ended: the stop's
// own KILL CONNECTION closes the client's socket, so that the program ends by
// itself ("Lost connection"), while the server rolls the statement back for
// longer than the wait (made short here, rather than minutes of rollback).
// The job runs through the tool's own manager of transfers, with the client
// programs of the lab.
func TestAStopWhoseStatementRunsOnEndsTheJobNotStopped(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	const (
		user = "cdmtest_stop_job"
		db   = "cdmtest_stop_job"
	)
	drop := func() { asRoot(t, env, "DROP USER IF EXISTS '"+user+"'@'%'", "DROP DATABASE IF EXISTS "+db) }
	drop()
	t.Cleanup(drop)
	pw := newPassword(t)
	asRoot(t, env, "CREATE USER '"+user+"'@'%' IDENTIFIED BY '"+pw+"'", "CREATE DATABASE "+db,
		"GRANT ALL ON `"+likeEscaped(db)+"`.* TO '"+user+"'@'%'")
	was := stopWait
	stopWait = time.Millisecond
	t.Cleanup(func() { stopWait = was })

	reg := new(engine.Registry)
	if err := reg.Register(New()); err != nil {
		t.Fatal(err)
	}
	// Over the socket: a client of an older series is taken there too.
	ws := work.New(work.Options{Registry: reg, Source: func(string) (engine.Target, engine.Secrets, any, error) {
		return socket(env, user), password(pw), nil, nil
	}})
	t.Cleanup(func() { _ = ws.Close() })
	open := transfer.Opener{
		Start: func(ctx context.Context) (*work.Call, error) { return ws.Call(ctx, "c") },
		Work:  func(ctx context.Context) (*work.Call, error) { return ws.CallOpen(ctx, "c") },
	}
	dir := t.TempDir()
	m := transfer.NewManager(dir, transfer.LocalRunner{Dir: dir}, transfer.DefaultLimits, time.Now)
	t.Cleanup(func() { m.Close(10 * time.Second) })
	wait := func(id string, working transfer.State) transfer.Info {
		deadline := time.Now().Add(2 * time.Minute)
		for {
			info, err := m.Get(id)
			if err != nil {
				t.Fatal(err)
			}
			if info.State != working {
				return info
			}
			if time.Now().After(deadline) {
				t.Fatalf("the job stays %s", working)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	file := "CREATE TABLE big (a bigint) ENGINE=InnoDB;\nINSERT INTO big SELECT seq FROM seq_1_to_50000000;\n"
	info, err := m.NewImport(ctx, "c", open, engine.ImportRequest{Database: engine.Path{db}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Upload(info.ID, strings.NewReader(file), open); err != nil {
		t.Fatal(err)
	}
	info = wait(info.ID, transfer.StateInspecting)
	if info.State != transfer.StateReady {
		t.Fatalf("not ready: %s %+v %+v", info.State, info.Failure, info.Inspection)
	}
	if info, err = m.Run(ctx, info.ID, info.Confirmation, open); err != nil {
		t.Fatal(err)
	}
	// The INSERT runs, seen twice a second and a half apart by the clock of
	// this process (not the server's): by then it has written rows that
	// take the server longer than the stop's wait to roll back.
	running := func() bool {
		out, err := rootRun(rootCallLimit, "mariadb", env["MARIADB_SOCKET"], "-N", "-B", "-e",
			"SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE USER = '"+user+"' AND INFO LIKE 'INSERT INTO big%'")
		if err != nil {
			t.Fatalf("as root: %v: %s", err, out)
		}
		return strings.TrimSpace(string(out)) == "1"
	}
	deadline := time.Now().Add(time.Minute)
	for !running() {
		if time.Now().After(deadline) {
			t.Fatal("the INSERT was not seen running")
		}
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(1500 * time.Millisecond)
	if !running() {
		t.Fatal("the INSERT ended before it could be stopped")
	}
	if _, err := m.Cancel(info.ID); err != nil {
		t.Fatal(err)
	}
	info = wait(info.ID, transfer.StateRunning)
	if info.State != transfer.StateFailed || info.Failure == nil || info.Failure.Code != string(engine.CodeNotStopped) {
		t.Fatalf("the stopped import ended %s with %+v; log %q", info.State, info.Failure, info.Log)
	}
	if !strings.Contains(strings.Join(info.Log, "\n"), "could not be confirmed ended on the server") {
		t.Errorf("the job's log does not say so: %q", info.Log)
	}
}
