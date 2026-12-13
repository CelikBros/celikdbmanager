package postgres

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The stop of an import ends the sessions of the session's own user that
// carry the import's application name, and no other user's, also one whose
// sessions the user may end ("Server Signaling Functions": a role may end the
// sessions of a role it is a member of) and one it may not (there
// pg_terminate_backend fails, which would fail the stop). The stop is asked
// while the client runs (engine.Transfers.StopImport), so with no session of
// the user's own carrying the name (nothing running, or only other users'
// sessions) it answers not_stopped: it cannot confirm anything was stopped.
// With the user's own session there, it ends that one alone and answers nil.
func TestAStopEndsOnlyTheUsersOwnSessions(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	const (
		user     = "cdmtest_stop_user"
		member   = "cdmtest_stop_member"
		stranger = "cdmtest_stop_stranger"
		nonce    = "StopProof1"
	)
	drop := func() {
		asPostgres(t, env, "postgres",
			"SELECT count(pg_catalog.pg_terminate_backend(pid, 5000)) FROM pg_catalog.pg_stat_activity WHERE usename IN ('"+user+"', '"+member+"', '"+stranger+"')",
			"DROP ROLE IF EXISTS "+user, "DROP ROLE IF EXISTS "+member, "DROP ROLE IF EXISTS "+stranger)
	}
	drop()
	t.Cleanup(drop)
	pw := newPassword(t)
	asPostgres(t, env, "postgres",
		"CREATE ROLE "+user+" LOGIN PASSWORD '"+pw+"'",
		"CREATE ROLE "+member+" LOGIN PASSWORD '"+pw+"'",
		"CREATE ROLE "+stranger+" LOGIN PASSWORD '"+pw+"'",
		"GRANT "+member+" TO "+user)

	// lookalike is a session of role that carries the import's application
	// name, opened by the library alone.
	lookalike := func(role string) *pgconn.PgConn {
		c, err := pgconn.Connect(ctx, "host="+env["PG_HOST"]+" port="+env["PG_PORT"]+" dbname=postgres user="+role+
			" password="+pw+" sslmode=disable application_name="+importApp(nonce))
		if err != nil {
			t.Fatalf("a session of %s: %v", role, strings.ReplaceAll(err.Error(), pw, "[secret]"))
		}
		t.Cleanup(func() { _ = c.Close(context.Background()) })
		return c
	}
	alive := func(c *pgconn.PgConn) bool {
		_, err := c.Exec(ctx, "SELECT 1").ReadAll()
		return err == nil
	}

	s, err := engine.OpenWith(ctx, New(), network(env, user, tlsEncrypt), password(pw),
		engine.OpenOptions{RefusePrivileged: true, Databases: []string{"postgres"}})
	if err != nil {
		t.Fatalf("the sign-in: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	tr, ok := s.(engine.Transfers)
	if !ok {
		t.Fatal("the session has no transfers")
	}
	req := engine.ImportRequest{Database: engine.Path{"postgres"}, Nonce: nonce, TimeLimit: time.Minute}

	if err := tr.StopImport(ctx, req); engine.CodeOf(err) != engine.CodeNotStopped {
		t.Fatalf("a stop that found nothing: %v, want %s", err, engine.CodeNotStopped)
	}
	others := map[string]*pgconn.PgConn{member: lookalike(member), stranger: lookalike(stranger)}
	if err := tr.StopImport(ctx, req); engine.CodeOf(err) != engine.CodeNotStopped {
		t.Errorf("a stop with only other users' sessions of the import's name: %v, want %s as with nothing found", err, engine.CodeNotStopped)
	}
	for role, c := range others {
		if !alive(c) {
			t.Errorf("the stop ended a session of %s", role)
		}
	}
	own := lookalike(user)
	if err := tr.StopImport(ctx, req); err != nil {
		t.Errorf("a stop with the user's own session of the import's name: %v", err)
	}
	if alive(own) {
		t.Error("the stop left the user's own session of the import's name")
	}
	for role, c := range others {
		if !alive(c) {
			t.Errorf("the stop of the user's own session ended a session of %s", role)
		}
	}
}

// stopProofSession is a session of the user, opened by the library alone,
// with the application name given.
func stopProofSession(t *testing.T, env map[string]string, user, pw, app string) *pgconn.PgConn {
	t.Helper()
	c, err := pgconn.Connect(context.Background(), "host="+env["PG_HOST"]+" port="+env["PG_PORT"]+" dbname=postgres user="+user+
		" password="+pw+" sslmode=disable application_name="+app)
	if err != nil {
		t.Fatalf("a session of %s: %v", user, strings.ReplaceAll(err.Error(), pw, "[secret]"))
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

// A file that gives its session another application name (SET
// application_name) is not found by the stop: the stop answers not_stopped,
// and the statement the session runs goes on, which is what the answer says.
// A session of the user's own that does not end within the stop's wait (one
// that drops many temporary tables as it ends, with the wait made short) is
// answered not_stopped as well, never nil.
func TestAStopThatCannotConfirmTheEndSaysNotStopped(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	const (
		user  = "cdmtest_stop_renamed"
		nonce = "StopProof2"
	)
	drop := func() {
		asPostgres(t, env, "postgres",
			"SELECT count(pg_catalog.pg_terminate_backend(pid, 5000)) FROM pg_catalog.pg_stat_activity WHERE usename = '"+user+"'",
			"DROP ROLE IF EXISTS "+user)
	}
	drop()
	t.Cleanup(drop)
	pw := newPassword(t)
	asPostgres(t, env, "postgres", "CREATE ROLE "+user+" LOGIN PASSWORD '"+pw+"'")
	s, err := engine.OpenWith(ctx, New(), network(env, user, tlsEncrypt), password(pw),
		engine.OpenOptions{RefusePrivileged: true, Databases: []string{"postgres"}})
	if err != nil {
		t.Fatalf("the sign-in: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	tr := s.(engine.Transfers)
	req := engine.ImportRequest{Database: engine.Path{"postgres"}, Nonce: nonce, TimeLimit: time.Minute}

	t.Run("renamed", func(t *testing.T) {
		c := stopProofSession(t, env, user, pw, importApp(nonce))
		if _, err := c.Exec(ctx, "SET application_name = 'renamed by the file'").ReadAll(); err != nil {
			t.Fatal(err)
		}
		running := c.Exec(ctx, "SELECT pg_catalog.pg_sleep(3)")
		err := tr.StopImport(ctx, req)
		if engine.CodeOf(err) != engine.CodeNotStopped {
			t.Errorf("a stop that did not find the renamed session: %v, want %s", err, engine.CodeNotStopped)
		}
		if _, err := running.ReadAll(); err != nil {
			t.Errorf("the renamed session's statement did not run on: %v", err)
		}
	})

	t.Run("slow to end", func(t *testing.T) {
		was := stopWait
		stopWait = time.Millisecond
		t.Cleanup(func() { stopWait = was })
		c := stopProofSession(t, env, user, pw, importApp(nonce))
		if _, err := c.Exec(ctx, `DO $$BEGIN FOR i IN 1..400 LOOP
			EXECUTE pg_catalog.format('CREATE TEMPORARY TABLE cdmtest_slow_%s (a integer PRIMARY KEY, b text)', i);
			END LOOP; END$$`).ReadAll(); err != nil {
			t.Fatal(err)
		}
		err := tr.StopImport(ctx, req)
		if engine.CodeOf(err) != engine.CodeNotStopped {
			t.Errorf("a stop whose session did not end within the wait: %v, want %s", err, engine.CodeNotStopped)
		}
	})
}
