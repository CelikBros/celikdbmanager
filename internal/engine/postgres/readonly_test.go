package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

const readOnlyPort = 55479

// TestAReadThatWritesIsAsked proves on a private cluster what a console does
// with a statement classed a read that writes (readOnlyRun): outside a
// transaction of the person's own it runs in the console's read-only
// transaction; what the server refuses there changes nothing and is answered
// with ReadWrote; the same text then splits as a statement whose effect cannot
// be told, and run so (the person's yes) it does what it says. Inside the
// person's transaction nothing changes. Each case is also a record of what a
// read-only transaction refuses on this version and what it lets through,
// which readOnlyRun's comment states.
func TestAReadThatWritesIsAsked(t *testing.T) {
	if os.Getenv("CDM_LAB_PG_HOST") == "" && os.Getenv("CDM_LAB_REQUIRED") == "" {
		t.Skip("no lab engine: run lab/conformance.sh")
	}
	cl := startCluster(t, "cdmtest_ro_", readOnlyPort, "UTF8")
	s := cl.open(t)
	c := openIn(t, s, nil)
	ctx := context.Background()

	secret := make([]byte, 16)
	_, _ = rand.Read(secret)
	linkPW := hex.EncodeToString(secret)
	link := "host=" + cl.dir + " port=" + strconv.Itoa(cl.port) + " dbname=postgres user=cdmtest_ro_link password=" + linkPW
	copied := filepath.Join(cl.dir, "copied")
	for _, text := range []string{
		"CREATE TABLE t (n int)",
		"CREATE SEQUENCE q",
		"SELECT nextval('q')",
		"CREATE ROLE cdmtest_ro_other",
		"CREATE ROLE cdmtest_ro_link LOGIN PASSWORD '" + linkPW + "'",
		"GRANT INSERT, SELECT ON t TO cdmtest_ro_link",
		"CREATE TEMP TABLE tt (n int)",
		"CREATE FUNCTION w_table() RETURNS int LANGUAGE sql AS 'INSERT INTO public.t VALUES (1) RETURNING n'",
		"CREATE FUNCTION w_definer() RETURNS int LANGUAGE sql SECURITY DEFINER AS 'INSERT INTO public.t VALUES (2) RETURNING n'",
		"CREATE VIEW v AS SELECT w_table() AS n",
		"CREATE FUNCTION w_seq() RETURNS bigint LANGUAGE sql AS 'SELECT nextval(''public.q'')'",
		"CREATE FUNCTION w_grant() RETURNS int LANGUAGE plpgsql AS 'BEGIN GRANT SELECT ON public.t TO cdmtest_ro_other; RETURN 1; END'",
		"CREATE FUNCTION w_temp() RETURNS int LANGUAGE plpgsql AS 'BEGIN INSERT INTO pg_temp.tt VALUES (1); RETURN 1; END'",
		"CREATE FUNCTION w_notify() RETURNS int LANGUAGE plpgsql AS 'BEGIN PERFORM pg_notify(''cdmtest_ro'', ''x''); RETURN 1; END'",
		"CREATE FUNCTION w_lock() RETURNS int LANGUAGE plpgsql AS 'BEGIN PERFORM pg_advisory_lock(7); RETURN 1; END'",
		"CREATE FUNCTION w_copy() RETURNS int LANGUAGE plpgsql AS $$BEGIN EXECUTE format('COPY (SELECT 1) TO %L', '" + copied + "'); RETURN 1; END$$",
		"CREATE EXTENSION dblink",
		"CREATE FUNCTION w_link() RETURNS int LANGUAGE plpgsql AS $$BEGIN PERFORM dblink_exec('" + link + "', 'INSERT INTO public.t VALUES (9)'); RETURN 1; END$$",
		"CREATE EXTENSION postgres_fdw",
		"CREATE SERVER loop FOREIGN DATA WRAPPER postgres_fdw OPTIONS (host '" + cl.dir + "', port '" + strconv.Itoa(cl.port) + "', dbname 'postgres')",
		"CREATE USER MAPPING FOR CURRENT_USER SERVER loop OPTIONS (user 'cdmtest_ro_link', password '" + linkPW + "')",
		"CREATE FOREIGN TABLE ft (n int) SERVER loop OPTIONS (schema_name 'public', table_name 't')",
		"CREATE FOREIGN TABLE fv (n int) SERVER loop OPTIONS (schema_name 'public', table_name 'v')",
		"GRANT SELECT ON v TO cdmtest_ro_link",
		"CREATE FUNCTION w_foreign() RETURNS int LANGUAGE sql AS 'INSERT INTO public.ft VALUES (5) RETURNING n'",
	} {
		must(t, c, text)
	}

	listener := func() *pgconn.PgConn {
		cfg, err := pgconn.ParseConfig("host=" + cl.dir + " port=" + strconv.Itoa(cl.port) + " dbname=postgres user=" + cl.user)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Password = cl.password
		conn, err := pgconn.ConnectConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close(context.Background()) })
		if _, err := conn.Exec(ctx, "LISTEN cdmtest_ro").ReadAll(); err != nil {
			t.Fatal(err)
		}
		return conn
	}()
	notified := func() string {
		wctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if err := listener.WaitForNotification(wctx); err != nil {
			return "none"
		}
		return "one"
	}
	copiedFile := func() string {
		if _, err := os.Stat(copied); err != nil {
			return "no file"
		}
		return "a file"
	}

	count := "SELECT count(*) FROM t"
	for _, cs := range []struct {
		name, text string
		// refused: the server refuses the statement in the console's
		// read-only transaction; otherwise it lets it through.
		refused bool
		// state reads what the statement would change, before and after.
		state func() string
	}{
		{"a write to a table", "SELECT w_table()", true, func() string { return must(t, c, count)[0] }},
		{"a write of a function SECURITY DEFINER", "SELECT w_definer()", true, func() string { return must(t, c, count)[0] }},
		{"a view whose function writes", "SELECT * FROM v", true, func() string { return must(t, c, count)[0] }},
		{"a sequence", "SELECT w_seq()", true, func() string { return must(t, c, "SELECT last_value FROM q")[0] }},
		{"a grant", "SELECT w_grant()", true, func() string {
			return must(t, c, "SELECT has_table_privilege('cdmtest_ro_other', 't', 'SELECT')")[0]
		}},
		{"a write through a foreign table", "SELECT w_foreign()", true, func() string { return must(t, c, count)[0] }},
		{"a row lock", "SELECT * FROM t FOR UPDATE", true, func() string { return must(t, c, count)[0] }},
		{"a write to a temporary table", "SELECT w_temp()", false, func() string { return must(t, c, "SELECT count(*) FROM pg_temp.tt")[0] }},
		{"a notification", "SELECT w_notify()", false, notified},
		{"an advisory lock", "SELECT w_lock()", false, func() string {
			return must(t, c, "SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND pid = pg_backend_pid()")[0]
		}},
		{"COPY to a file of the server", "SELECT w_copy()", false, copiedFile},
		{"a write over another connection (dblink)", "SELECT w_link()", false, func() string { return must(t, c, count)[0] }},
		{"a read of a foreign table whose remote view writes", "SELECT * FROM fv", false, func() string { return must(t, c, count)[0] }},
	} {
		st := split1(t, c, cs.text)
		if st.Effect != engine.EffectRead {
			t.Errorf("%s: %q is classed %s, want read", cs.name, cs.text, effectNames[st.Effect])
			continue
		}
		before := cs.state()
		_, _, _, err := outcomeOf(c, st)
		after := cs.state()
		var e *engine.Error
		refused := errors.As(err, &e) && e.Code == engine.CodeStatement && e.State == "25006"
		t.Logf("%s: refused %v, %q -> %q, %v", cs.name, refused, before, after, err)
		if c.InTransaction() {
			t.Errorf("%s: the console is left in a transaction", cs.name)
		}
		if refused != cs.refused {
			t.Errorf("%s: refused %v, want %v (%v)", cs.name, refused, cs.refused, err)
		}
		if !refused && err != nil {
			t.Errorf("%s: %v", cs.name, err)
		}
		if refused == (before != after) {
			t.Errorf("%s: refused %v, and what it would change went from %q to %q", cs.name, refused, before, after)
		}
		if !refused {
			continue
		}
		again := split1(t, c, cs.text)
		if again.Effect != engine.EffectUnknown {
			t.Errorf("%s: run again, the text is classed %s, want unknown", cs.name, effectNames[again.Effect])
			continue
		}
		if _, _, _, err := outcomeOf(c, st); engine.CodeOf(err) != engine.CodeStatement {
			t.Errorf("%s: the statement with the class it had: %v, want code %q", cs.name, err, engine.CodeStatement)
		}
		if cs.name == "a row lock" {
			// Run as written outside a transaction, the lock ends with
			// the statement: nothing to see.
			if _, _, _, err := outcomeOf(c, again); err != nil {
				t.Errorf("%s: confirmed: %v", cs.name, err)
			}
			continue
		}
		before = cs.state()
		if _, _, _, err := outcomeOf(c, again); err != nil {
			t.Errorf("%s: confirmed: %v", cs.name, err)
		}
		if after = cs.state(); after == before {
			t.Errorf("%s: confirmed, it changed nothing (%q)", cs.name, after)
		}
	}

	// Inside the person's own transaction the statement runs as written.
	must(t, c, "BEGIN")
	st := split1(t, c, "SELECT w_definer() + 0")
	if st.Effect != engine.EffectRead {
		t.Fatalf("classed %s", effectNames[st.Effect])
	}
	before := must(t, c, count)[0]
	if _, _, _, err := outcomeOf(c, st); err != nil {
		t.Errorf("inside the person's transaction: %v", err)
	}
	if after := must(t, c, count)[0]; after == before {
		t.Error("inside the person's transaction the write did not happen")
	}
	if !c.InTransaction() {
		t.Error("the person's transaction ended")
	}
	must(t, c, "ROLLBACK")

	// A read that reads only ends as before, and the person's transaction
	// mode is untouched afterwards.
	if got := must(t, c, "SELECT current_setting('transaction_read_only')"); got[0] != "on" {
		t.Errorf("a read runs with transaction_read_only %q, want on", got[0])
	}
	must(t, c, "BEGIN")
	if got := must(t, c, "SELECT current_setting('transaction_read_only')"); got[0] != "off" {
		t.Errorf("the person's transaction is read-only: %q", got[0])
	}
	must(t, c, "ROLLBACK")
}
