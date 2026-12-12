package postgres

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// The tests in this file prove on the lab's engine what the second independent
// review of 4 December 2026 found, and what was built after it.

// split1 splits a text that must be one statement.
func split1(t *testing.T, c engine.Console, text string) engine.Statement {
	t.Helper()
	st, err := c.Split(text)
	if err != nil || len(st) != 1 {
		t.Fatalf("%q splits into %+v %v", text, st, err)
	}
	return st[0]
}

// TestTheSecondReviewsInputsChangeNothing: each input asks, and Run with the
// class the code gave it before (which did not ask) refuses it; the data stand.
func TestTheSecondReviewsInputsChangeNothing(t *testing.T) {
	_, c := throwaway(t, "cdmtest_fix2_pg_inputs")
	must(t, c, "CREATE TABLE t (id int PRIMARY KEY, a int, n text)")
	must(t, c, "INSERT INTO t VALUES (1, 1, 'a'), (2, 2, 'b'), (3, 3, 'c')")
	must(t, c, "CREATE TABLE g (id int PRIMARY KEY, b int, g int GENERATED ALWAYS AS (b * 2) STORED)")
	must(t, c, "INSERT INTO g (id, b) VALUES (1, 1), (2, 2)")
	st := split1(t, c, "SELECT lo_create(424242001)")
	if _, _, _, err := outcomeOf(c, st); err != nil {
		t.Fatal(err)
	}
	must(t, c, "PREPARE p AS SELECT 1")
	state := func() string {
		t.Helper()
		rows := must(t, c, "SELECT concat_ws(';', (SELECT string_agg(id || ':' || a || n, ',' ORDER BY id) FROM t), "+
			"(SELECT string_agg(id || ':' || g, ',' ORDER BY id) FROM g), "+
			"(SELECT count(*) FROM pg_largeobject_metadata WHERE oid = 424242001), "+
			"(SELECT count(*) FROM pg_class WHERE relname = 'x'))")
		return rows[0]
	}
	before := state()
	if before != "1:1a,2:2b,3:3c;1:2,2:4;1;0" {
		t.Fatalf("the fixture: %s", before)
	}
	for _, in := range []struct {
		finding, text string
		old           engine.Effect
	}{
		{"C1", "CREATE TABLE x AS WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d", engine.EffectStructure},
		{"C1", "CREATE TEMP TABLE x AS WITH d AS (DELETE FROM t RETURNING *) SELECT 1", engine.EffectStructure},
		{"C1", "CREATE TABLE x AS WITH d AS (UPDATE t SET a = 0 RETURNING *) SELECT * FROM d", engine.EffectStructure},
		{"H1", "SELECT ts_rewrite('a'::tsquery, 'SELECT CASE WHEN lo_unlink(424242001) = 1 THEN ''a''::tsquery END, ''b''::tsquery')", engine.EffectRead},
		{"H5", "MERGE INTO t USING (SELECT 1 AS id WHERE false) s ON t.id = s.id WHEN NOT MATCHED BY SOURCE THEN DELETE", engine.EffectWrite},
		{"M1", "ALTER TABLE g ALTER COLUMN g SET EXPRESSION AS (0)", engine.EffectStructure},
		{"L5", "CREATE TABLE x AS EXECUTE p", engine.EffectStructure},
	} {
		st := split1(t, c, in.text)
		if st.Effect != engine.EffectUnknown && st.Effect != engine.EffectDestructive {
			t.Errorf("%s: %q is classed %d: it would run without asking", in.finding, in.text, st.Effect)
		}
		_, _, _, err := outcomeOf(c, engine.Statement{Text: in.text, Effect: in.old})
		if engine.CodeOf(err) != engine.CodeStatement {
			t.Errorf("%s: run as %d: %v, want code %q", in.finding, in.old, err, engine.CodeStatement)
		}
		if got := state(); got != before {
			t.Fatalf("%s: after %q the data are %s", in.finding, in.text, got)
		}
	}
}

// TestTheRoundTripChangesNoTransaction: the round trip Run makes before it
// reads the settings is taken in a failed transaction, and leaves it failed;
// the statement after it is refused by the engine as before.
func TestTheRoundTripChangesNoTransaction(t *testing.T) {
	_, c := throwaway(t, "cdmtest_fix2_pg_trip")
	ctx := context.Background()
	must(t, c, "BEGIN")
	if _, _, _, err := outcomeOf(c, split1(t, c, "SELECT 1 / 0")); err == nil {
		t.Fatal("division by zero gave no error")
	}
	c.run.Lock()
	status := c.conn.TxStatus()
	err := c.conn.Ping(ctx)
	after := c.conn.TxStatus()
	c.run.Unlock()
	if status != 'E' || err != nil || after != 'E' {
		t.Errorf("in a failed transaction: before %q, the round trip %v, after %q", status, err, after)
	}
	_, _, _, err = outcomeOf(c, split1(t, c, "SELECT 1"))
	var e *engine.Error
	if !errors.As(err, &e) || e.State != "25P02" {
		t.Errorf("a statement in the failed transaction: %v, want the engine's 25P02", err)
	}
	if !c.InTransaction() {
		t.Error("the failed transaction is no longer reported")
	}
	must(t, c, "ROLLBACK")
	if c.InTransaction() {
		t.Error("after ROLLBACK a transaction is reported")
	}
}

// TestTheClientEncodingIsAlwaysUTF8: a database's default client_encoding does
// not reach a connection of the driver, which sends UTF8 at start-up; RESET
// returns to UTF8. Without the start-up value, the same connection would start
// in the database's default.
func TestTheClientEncodingIsAlwaysUTF8(t *testing.T) {
	const name = "cdmtest_fix2_pg_enc"
	s, c := throwaway(t, name)
	ctx := context.Background()
	must(t, c, "ALTER DATABASE "+name+" SET client_encoding = 'SJIS'")
	c2, err := s.Console(ctx, engine.Path{name})
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	if got := must(t, c2, "SHOW client_encoding"); got[0] != "UTF8" {
		t.Errorf("a new console starts in %s", got[0])
	}
	must(t, c2, "RESET client_encoding")
	if got := must(t, c2, "SHOW client_encoding"); got[0] != "UTF8" {
		t.Errorf("after RESET the console reads %s", got[0])
	}
	if c2.(*console).known.reading.foreign {
		t.Error("the console's reading is foreign")
	}

	// The control: the same configuration without the start-up value and
	// without the check starts in the database's default.
	env := lab(t)
	st, err := readTarget(network(env, env["USER"], tlsEncrypt), password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := st.connConfig(name, "cdmtest")
	if err != nil {
		t.Fatal(err)
	}
	delete(cfg.RuntimeParams, "client_encoding")
	cfg.ValidateConnect = nil
	conn, err := pgconn.ConnectConfig(ctx, &cfg.Config)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if got := conn.ParameterStatus("client_encoding"); got != "SJIS" {
		t.Errorf("without the start-up value the connection starts in %s, want SJIS: the test proves nothing", got)
	}
}

// results runs one statement and returns every result as it came: its rows'
// first cells, its Affected, its Messages.
type gotResult struct {
	rows     []string
	hasRows  bool
	affected int64
	messages []string
}

func results(t *testing.T, c engine.Console, text string, limits engine.Limits) ([]gotResult, error) {
	t.Helper()
	ctx := context.Background()
	out, err := c.Run(ctx, split1(t, c, text), limits)
	if err != nil {
		return nil, err
	}
	defer out.Close()
	var all []gotResult
	for {
		r, err := out.Next(ctx)
		if errors.Is(err, io.EOF) {
			return all, nil
		}
		if err != nil {
			return all, err
		}
		g := gotResult{affected: r.Affected, messages: r.Messages, hasRows: r.Rows != nil}
		if r.Rows != nil {
			for r.Rows.Next(ctx) {
				g.rows = append(g.rows, r.Rows.Row()[0].Text)
			}
			if err := r.Rows.Err(); err != nil {
				return all, err
			}
			_ = r.Rows.Close()
		}
		all = append(all, g)
	}
}

// TestNoticesReachTheCaller: notices raised while rows are read come as a
// result of their own after the rows; a notice keeps its detail and hint; a
// statement's notices are bounded; notices before an error come before it.
func TestNoticesReachTheCaller(t *testing.T) {
	_, c := throwaway(t, "cdmtest_fix2_pg_notices")
	must(t, c, "CREATE FUNCTION noisy(i int) RETURNS int LANGUAGE plpgsql AS $$ BEGIN RAISE NOTICE 'row %', i; RETURN i; END $$")

	got, err := results(t, c, "SELECT noisy(g) FROM generate_series(1, 3) g", conformance.Limits)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || strings.Join(got[0].rows, ",") != "1,2,3" || len(got[0].messages) != 0 ||
		got[1].hasRows || got[1].affected != -1 ||
		strings.Join(got[1].messages, "|") != "NOTICE: row 1|NOTICE: row 2|NOTICE: row 3" {
		t.Errorf("a notice per row: %+v", got)
	}

	got, err = results(t, c, "DO $$ BEGIN RAISE NOTICE 'n1' USING DETAIL = 'd1', HINT = 'h1'; "+
		"RAISE WARNING 'w1' USING DETAIL = 'd2', HINT = 'h2'; END $$", conformance.Limits)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || strings.Join(got[0].messages, "|") != "NOTICE: n1\nDETAIL: d1\nHINT: h1|WARNING: w1\nDETAIL: d2\nHINT: h2" {
		t.Errorf("a notice and a warning with detail and hint: %+v", got)
	}

	// The bound holds over the whole statement, rows and late notices alike.
	got, err = results(t, c, "SELECT noisy(g) FROM generate_series(1, 150) g", conformance.Limits)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || len(got[0].rows) != 150 || len(got[1].messages) != 101 ||
		got[1].messages[99] != "NOTICE: row 100" || got[1].messages[100] != "50 more messages of the engine were left out" {
		t.Errorf("150 notices: %d results, %v", len(got), got[len(got)-1].messages[max(0, len(got[len(got)-1].messages)-2):])
	}
	got, err = results(t, c, "DO $$ BEGIN FOR i IN 1..150 LOOP RAISE NOTICE '%', repeat('x', 1000); END LOOP; END $$", conformance.Limits)
	if err != nil {
		t.Fatal(err)
	}
	size := 0
	for _, m := range got[0].messages {
		size += len(m)
	}
	if len(got) != 1 || size > 64<<10+100 || !strings.HasSuffix(got[0].messages[len(got[0].messages)-1], "more messages of the engine were left out") {
		t.Errorf("150 long notices: %d results, %d messages, %d bytes", len(got), len(got[0].messages), size)
	}

	// The notices raised before an error come before it.
	got, err = results(t, c, "DO $$ BEGIN RAISE NOTICE 'before'; RAISE EXCEPTION 'boom'; END $$", conformance.Limits)
	if err == nil || !strings.Contains(err.Error(), "boom") || len(got) != 1 || strings.Join(got[0].messages, "|") != "NOTICE: before" {
		t.Errorf("a notice before an error: %+v %v", got, err)
	}
	// Nothing of a statement's notices is left for the next.
	got, err = results(t, c, "SELECT 1", conformance.Limits)
	if err != nil || len(got) != 1 || len(got[0].messages) != 0 {
		t.Errorf("the next statement: %+v %v", got, err)
	}
}

// TestRowsClosedEarlyInATransaction: inside a transaction a result closed
// before its end is read to its end, not stopped: the transaction stays usable.
// Outside one the conformance suite proves that it stops promptly.
func TestRowsClosedEarlyInATransaction(t *testing.T) {
	_, c := throwaway(t, "cdmtest_fix2_pg_early")
	ctx := context.Background()
	must(t, c, "BEGIN")
	limits := conformance.Limits
	limits.MaxRows = 1 << 30
	out, err := c.Run(ctx, split1(t, c, "SELECT generate_series(1, 300000)"), limits)
	if err != nil {
		t.Fatal(err)
	}
	r, err := out.Next(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5 && r.Rows.Next(ctx); i++ {
	}
	_ = r.Rows.Close()
	if err := out.Close(); err != nil {
		t.Errorf("closing: %v", err)
	}
	if c.known.tx != 'T' {
		t.Errorf("the transaction is %q after a result closed early", c.known.tx)
	}
	if got := must(t, c, "SELECT 41 + 1"); got[0] != "42" {
		t.Errorf("the next statement: %v", got)
	}
	must(t, c, "ROLLBACK")
}

// TestBytesThatAreNotUTF8AreMarked: from a SQL_ASCII database a value that is
// not UTF-8 never arrives changed. The console reads UTF-8, and the server
// refuses to send it; where the bytes are sent as they are (a read, or a
// console the person set to SQL_ASCII), it comes as binary with its size. A
// value that is UTF-8 comes as text, also when the server's cut splits a
// character.
func TestBytesThatAreNotUTF8AreMarked(t *testing.T) {
	const name = "cdmtest_fix2_pg_ascii"
	env := lab(t)
	ctx := context.Background()
	s, err := New().Open(ctx, network(env, env["USER"], tlsEncrypt), password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	admin := func(statements ...string) {
		t.Helper()
		a, err := s.Console(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		conformance.Exec(t, a, statements...)
	}
	dropDatabaseIn(t, s, name)
	admin("CREATE DATABASE " + name + " TEMPLATE template0 ENCODING 'SQL_ASCII' LC_COLLATE 'C' LC_CTYPE 'C'")
	t.Cleanup(func() {
		dropDatabaseIn(t, s, name)
		_ = s.Close()
	})
	c, err := s.Console(ctx, engine.Path{name})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	must(t, c, "CREATE TABLE b (id int PRIMARY KEY, v text)")
	must(t, c, `INSERT INTO b VALUES (1, E'ok \xff\xfe end'), (2, 'plain'), (3, E'\xc3\xa9t\xc3\xa9')`)
	if got := must(t, c, "SELECT octet_length(v) FROM b ORDER BY id"); strings.Join(got, ",") != "9,5,5" {
		t.Fatalf("the stored bytes: %v", got)
	}

	values := func(stmt engine.Statement) ([]engine.Value, error) {
		t.Helper()
		out, err := c.Run(ctx, stmt, conformance.Limits)
		if err != nil {
			return nil, err
		}
		defer out.Close()
		r, err := out.Next(ctx)
		if err != nil {
			return nil, err
		}
		var got []engine.Value
		for r.Rows.Next(ctx) {
			got = append(got, r.Rows.Row()[0])
		}
		err = r.Rows.Err()
		_ = r.Rows.Close()
		return got, err
	}
	// The console reads UTF-8: the server refuses to send the value that is
	// not, and says why; nothing arrives changed.
	if got, err := values(split1(t, c, "SELECT v FROM b ORDER BY id")); err == nil || !strings.Contains(err.Error(), "invalid byte sequence") {
		t.Errorf("the console under UTF8: %+v %v", got, err)
	}
	want := []engine.Value{{Text: "plain", Size: 5}, {Text: "été", Size: 5}}
	if got, err := values(split1(t, c, "SELECT v FROM b WHERE id > 1 ORDER BY id")); err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("the console's UTF-8 values: %+v %v", got, err)
	}
	// The person may ask for the bytes as they are: then every statement
	// asks (the console no longer reads the text as the server does), and
	// the value that is not UTF-8 comes as binary with its size.
	must(t, c, "SET client_encoding = 'SQL_ASCII'")
	st := split1(t, c, "SELECT v FROM b ORDER BY id")
	if st.Effect != engine.EffectUnknown {
		t.Errorf("under SQL_ASCII a query is %d", st.Effect)
	}
	// While the session's client_encoding is not UTF8 every value comes as
	// binary, with a message that says why (the fourth review's M4).
	want = []engine.Value{{Binary: true, Size: 9}, {Binary: true, Size: 5}, {Binary: true, Size: 5}}
	if got, err := values(st); err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("the console under SQL_ASCII: %+v %v, want %+v", got, err, want)
	}
	if got, err := results(t, c, "SELECT v FROM b ORDER BY id", conformance.Limits); err != nil || len(got) != 1 ||
		strings.Join(got[0].messages, "|") != "the session's client_encoding is SQL_ASCII; values are shown as bytes until it is UTF8 again" {
		t.Errorf("the message under SQL_ASCII: %+v %v", got, err)
	}
	if _, _, _, err := outcomeOf(c, split1(t, c, "RESET client_encoding")); err != nil {
		t.Fatal(err)
	}
	if got := must(t, c, "SHOW client_encoding"); got[0] != "UTF8" {
		t.Errorf("after RESET: %s", got[0])
	}

	// A read takes the bytes as they are stored (convert_to to SQL_ASCII):
	// the value that is not UTF-8 comes as binary with its size.
	want = []engine.Value{{Binary: true, Size: 9}, {Text: "plain", Size: 5}, {Text: "été", Size: 5}}
	read := func(maxCell int) []engine.Value {
		t.Helper()
		limits := conformance.Limits
		limits.MaxCellBytes = maxCell
		rows, err := s.Read(ctx, engine.ReadRequest{
			Relation: engine.Ref{Path: engine.Path{name, "public"}, Kind: engine.KindTable, Name: "b"},
			Columns:  []string{"v"}, Limits: limits,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var got []engine.Value
		for rows.Next(ctx) {
			got = append(got, rows.Row()[0])
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := read(4096); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("a read: %+v, want %+v", got, want)
	}
	// left() counts bytes here: one keeps half of "é", and a cut never turns
	// a value into an empty text (the fourth review's M3): it is binary.
	want = []engine.Value{{Text: "o", Size: 9, Truncated: true}, {Text: "p", Size: 5, Truncated: true}, {Binary: true, Size: 5}}
	if got := read(1); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("a read cut to one byte: %+v, want %+v", got, want)
	}
	want = []engine.Value{{Binary: true, Size: 9}, {Text: "plai", Size: 5, Truncated: true}, {Text: "ét", Size: 5, Truncated: true}}
	if got := read(4); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("a read cut to four bytes: %+v, want %+v", got, want)
	}
}

// cluster is a private PostgreSQL cluster of the lab, started for one test.
type cluster struct {
	dir, user, password string
	port                int
	// bin holds the programs the cluster was made and started with, those
	// of the major version major.
	bin   string
	major int
}

// privateCluster starts a throwaway cluster under /tmp/cdmtest_fix2_*, with a
// superuser of its own, reachable only through a socket in its directory, and
// removes it when the test ends. It needs the lab machine's root and the
// programs of the lab server's own major version (labMajor).
func privateCluster(t *testing.T) cluster {
	t.Helper()
	return startCluster(t, "cdmtest_fix2_", 55499, "UTF8")
}

// startCluster starts a throwaway cluster under /tmp/<prefix>*, in the given
// encoding, with the superuser <prefix>admin, on the given port of a socket in
// its own directory. Each of settings ("name=value") is given to the server
// at its start as well.
func startCluster(t *testing.T, prefix string, port int, encoding string, settings ...string) cluster {
	t.Helper()
	major := labMajor(t)
	bin := fmt.Sprintf("/usr/lib/postgresql/%d/bin", major)
	if _, err := os.Stat(bin + "/initdb"); err != nil || os.Geteuid() != 0 {
		if os.Getenv("CDM_LAB_REQUIRED") != "" {
			t.Fatalf("a private cluster needs root and %s/initdb", bin)
		}
		t.Skip("no private cluster outside the lab")
	}
	pg, err := user.Lookup("postgres")
	if err != nil {
		t.Fatal(err)
	}
	uid, _ := strconv.Atoi(pg.Uid)
	gid, _ := strconv.Atoi(pg.Gid)
	dir, err := os.MkdirTemp("/tmp", prefix)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chown(dir, uid, gid); err != nil {
		t.Fatal(err)
	}
	secret := make([]byte, 24)
	_, _ = rand.Read(secret)
	c := cluster{dir: dir, user: prefix + "admin", password: hex.EncodeToString(secret), port: port, bin: bin, major: major}
	pwfile := filepath.Join(dir, "pw")
	if err := os.WriteFile(pwfile, []byte(c.password+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(pwfile, uid, gid); err != nil {
		t.Fatal(err)
	}
	as := func(args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), clusterCallLimit)
		defer cancel()
		cmd := exec.CommandContext(ctx, "runuser", append([]string{"-u", "postgres", "--"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", filepath.Base(args[0]), err, out)
		}
	}
	data := filepath.Join(dir, "data")
	as(bin+"/initdb", "-D", data, "-U", c.user, "--pwfile="+pwfile, "--auth=scram-sha-256",
		"--encoding="+encoding, "--locale=C", "--no-sync")
	_ = os.Remove(pwfile)
	options := fmt.Sprintf("-c listen_addresses='' -c unix_socket_directories='%s' -p %d -c fsync=off", dir, c.port)
	for _, setting := range settings {
		options += " -c " + setting
	}
	as(bin+"/pg_ctl", "-D", data, "-l", filepath.Join(dir, "log"), "-w", "-t", "60", "-o", options, "start")
	t.Cleanup(func() { stopCluster(t, bin, data) })
	return c
}

// clusterCallLimit bounds one call of a private cluster's programs (initdb,
// pg_ctl), whose own waits are bounded too (pg_ctl -t: "the maximum number of
// seconds to wait when waiting for an operation to complete"; its default is
// 60).
const clusterCallLimit = 2 * time.Minute

// stopCluster stops a private cluster within bounds: pg_ctl stop in immediate
// mode, waiting at most 30 seconds; if that fails, the postmaster named in
// postmaster.pid ("Database File Layout": its first line is the postmaster's
// process ID) and its children are resumed (a test may have stopped one with
// SIGSTOP), the postmaster is sent SIGQUIT, its immediate shutdown ("Shutting
// Down the Server"), and after 10 seconds more SIGKILL. Nothing waits without a
// bound. Having to signal is said with t.Log, and does not fail the test.
func stopCluster(t *testing.T, bin, data string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "runuser", "-u", "postgres", "--", bin+"/pg_ctl", "-D", data,
		"-m", "immediate", "-w", "-t", "30", "stop").CombinedOutput()
	if err == nil {
		return
	}
	b, rerr := os.ReadFile(filepath.Join(data, "postmaster.pid"))
	if rerr != nil {
		t.Logf("pg_ctl stop: %v %s; no postmaster.pid: %v", err, bytes.TrimSpace(out), rerr)
		return
	}
	first, _, _ := strings.Cut(string(b), "\n")
	pid := strings.TrimSpace(first)
	if _, perr := strconv.Atoi(pid); perr != nil {
		t.Logf("pg_ctl stop: %v %s; postmaster.pid names %q", err, bytes.TrimSpace(out), pid)
		return
	}
	t.Logf("the private cluster did not stop when asked (%v %s); its postmaster %s is signalled", err, bytes.TrimSpace(out), pid)
	run := func(name string, args ...string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return exec.CommandContext(ctx, name, args...).Run()
	}
	_ = run("pkill", "-CONT", "-P", pid)
	_ = run("kill", "-CONT", pid)
	_ = run("kill", "-QUIT", pid)
	alive := func(limit time.Duration) bool {
		for deadline := time.Now().Add(limit); time.Now().Before(deadline); {
			if run("kill", "-0", pid) != nil {
				return false
			}
			time.Sleep(100 * time.Millisecond)
		}
		return run("kill", "-0", pid) == nil
	}
	if !alive(10 * time.Second) {
		t.Log("the private cluster ended after SIGQUIT")
		return
	}
	_ = run("pkill", "-KILL", "-P", pid)
	_ = run("kill", "-KILL", pid)
	if alive(10 * time.Second) {
		t.Logf("the postmaster %s did not end after SIGKILL", pid)
		return
	}
	t.Log("the private cluster was killed (SIGKILL)")
}

// labMajor is the lab server's major version, so that a private cluster runs
// the version the suite is run on, with the programs Debian and Ubuntu
// install for each major version side by side under
// /usr/lib/postgresql/<major>/bin (the postgresql-common package's layout).
// The major version is the server's own server_version up to its first dot
// ("Versioning Policy": since 10 the first number is the major version).
func labMajor(t *testing.T) int {
	t.Helper()
	env := lab(t)
	s, err := New().Open(context.Background(), network(env, env["USER"], tlsEncrypt), password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	version := s.Server().Version
	_ = s.Close()
	first, _, _ := strings.Cut(version, ".")
	major, err := strconv.Atoi(first)
	if err != nil {
		t.Fatalf("the lab server's version %q has no major version", version)
	}
	return major
}

func (c cluster) open(t *testing.T) engine.Session {
	t.Helper()
	s, err := New().Open(context.Background(), engine.Target{Driver: ID, Values: map[string]string{
		fieldVia: viaSocket, fieldSocket: c.dir, fieldPort: strconv.Itoa(c.port),
		fieldUser: c.user, fieldDatabase: "postgres",
	}}, password(c.password))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// TestAReloadDoesNotChangeTheReading proves the second review's H2 closed, on a
// private cluster with a real reload: a console holds standard_conforming_strings
// and client_encoding over a reload; a console that gave the setting back to the
// configuration file (RESET) is refused the statement it was given, because Run
// notes the settings only after a round trip.
func TestAReloadDoesNotChangeTheReading(t *testing.T) {
	cl := privateCluster(t)
	s := cl.open(t)
	ctx := context.Background()
	openConsole := func() *console {
		t.Helper()
		c, err := s.Console(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c.(*console)
	}
	admin := openConsole()
	must(t, admin, "CREATE TABLE t (id int PRIMARY KEY, n text)")
	must(t, admin, "INSERT INTO t VALUES (1, 'a'), (2, 'b'), (3, 'c')")
	table := func() string { return strings.Join(must(t, admin, "SELECT n FROM t ORDER BY id"), ",") }

	pinned := openConsole()
	unpinned := openConsole()
	must(t, unpinned, "RESET standard_conforming_strings")
	withSet := openConsole()
	withAll := openConsole()
	withDiscard := openConsole()

	const update = `UPDATE t SET n = 'x\' WHERE id = 1 OR n = ' -- '`
	// Split before the reload, as a script is split before it runs.
	asWrite := split1(t, unpinned, update)
	if asWrite.Effect != engine.EffectWrite {
		t.Fatalf("under standard_conforming_strings on the update is %d", asWrite.Effect)
	}

	reload := func(statements ...string) {
		t.Helper()
		for _, text := range statements {
			if _, _, _, err := outcomeOf(admin, split1(t, admin, text)); err != nil {
				t.Fatalf("%q: %v", text, err)
			}
		}
		if _, _, _, err := outcomeOf(admin, split1(t, admin, "SELECT pg_reload_conf()")); err != nil {
			t.Fatal(err)
		}
	}
	reload("ALTER SYSTEM SET standard_conforming_strings = off")
	for deadline := time.Now().Add(10 * time.Second); ; {
		fresh := openConsole()
		if must(t, fresh, "SHOW standard_conforming_strings")[0] == "off" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the reload did not reach a new connection")
		}
		time.Sleep(100 * time.Millisecond)
	}

	// (a) The console that gave the setting back to the file: its record
	// predates the reload, the round trip brings the new value, and the
	// statement is refused. Without the round trip first, it changed every
	// row (the second review's H2).
	_, _, _, err := outcomeOf(unpinned, asWrite)
	if engine.CodeOf(err) != engine.CodeStatement {
		t.Errorf("after the reload the unpinned console ran the update: %v", err)
	}
	if got := table(); got != "a,b,c" {
		t.Fatalf("the table after the refused update: %s", got)
	}
	if again := split1(t, unpinned, update); again.Effect != engine.EffectDestructive {
		t.Errorf("split again under off: %d", again.Effect)
	}

	// (b) The pinned console reads as before: its session value outranks
	// the file.
	if got := must(t, pinned, "SHOW standard_conforming_strings"); got[0] != "on" {
		t.Errorf("the pinned console after the reload: %s", got[0])
	}
	st := split1(t, pinned, update)
	if _, affected, _, err := outcomeOf(pinned, st); st.Effect != engine.EffectWrite || err != nil || affected != 1 {
		t.Errorf("the pinned console's update: class %d, %d rows, %v", st.Effect, affected, err)
	}
	if got := table(); got != `x\,b,c` {
		t.Errorf("the table after the pinned update: %s", got)
	}

	// RESET, RESET ALL and DISCARD ALL give the setting back to the file's
	// value; the server reports it and Split reads by it.
	for c, text := range map[*console]string{withSet: "RESET standard_conforming_strings", withAll: "RESET ALL", withDiscard: "DISCARD ALL"} {
		must(t, c, text)
		if got := must(t, c, "SHOW standard_conforming_strings"); got[0] != "off" {
			t.Errorf("after %s: %s", text, got[0])
		}
		if again := split1(t, c, update); again.Effect != engine.EffectDestructive {
			t.Errorf("after %s the update is %d", text, again.Effect)
		}
	}

	// client_encoding: a default of the system, of the database and of the
	// role, and a reload, change no console, new or open.
	reload("ALTER SYSTEM SET client_encoding = 'SJIS'", "ALTER DATABASE postgres SET client_encoding = 'SJIS'",
		"ALTER ROLE "+cl.user+" SET client_encoding = 'SJIS'")
	time.Sleep(500 * time.Millisecond)
	fresh := openConsole()
	for _, c := range []*console{pinned, fresh} {
		if got := must(t, c, "SHOW client_encoding"); got[0] != "UTF8" {
			t.Errorf("client_encoding after the defaults and a reload: %s", got[0])
		}
	}
	must(t, fresh, "RESET ALL")
	if got := must(t, fresh, "SHOW client_encoding"); got[0] != "UTF8" {
		t.Errorf("client_encoding after RESET ALL: %s", got[0])
	}
}

// TestAnExtensionFunctionThatRunsTextAsks: xpath_table of the xml2 extension
// runs a query it builds from its arguments. On a private cluster, where the
// extension can be installed, the statement asks; run with the class a check
// that missed it would give (a read), it is refused and the other table keeps
// its rows. Run as what it is, after the person's confirmation, the engine
// removes them: the class is not too cautious.
func TestAnExtensionFunctionThatRunsTextAsks(t *testing.T) {
	cl := privateCluster(t)
	s := cl.open(t)
	opened, err := s.Console(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	c := opened.(*console)
	for _, text := range []string{
		"CREATE EXTENSION xml2",
		"CREATE TABLE t (id int PRIMARY KEY, doc text)",
		"INSERT INTO t VALUES (1, '<x>a</x>'), (2, '<x>b</x>')",
		"CREATE TABLE u (n int)",
		"INSERT INTO u VALUES (1), (2), (3)",
	} {
		if _, _, _, err := outcomeOf(c, split1(t, c, text)); err != nil {
			t.Fatalf("%q: %v", text, err)
		}
	}
	left := func() string { return must(t, c, "SELECT count(*) FROM u")[0] }
	const input = "SELECT * FROM xpath_table('id','doc','t','/x','true; delete from u; select id, doc from t') AS x(id int, v text)"
	for _, text := range []string{input, "(" + input + ")"} {
		st := split1(t, c, text)
		if st.Effect != engine.EffectUnknown {
			t.Errorf("%q is classed %d: it would run without asking", text, st.Effect)
		}
		_, _, _, err := outcomeOf(c, engine.Statement{Text: text, Effect: engine.EffectRead})
		if engine.CodeOf(err) != engine.CodeStatement {
			t.Errorf("%q run as a read: %v, want code %q", text, err, engine.CodeStatement)
		}
		if got := left(); got != "3" {
			t.Fatalf("after %q run as a read u holds %s rows", text, got)
		}
	}
	cells, _, _, err := outcomeOf(c, split1(t, c, input))
	if err != nil || len(cells) != 2 {
		t.Fatalf("the input run as what it is: %v %v", cells, err)
	}
	if got := left(); got != "0" {
		t.Errorf("run as what it is, the input left %s rows in u: the test proves nothing", got)
	}
}
