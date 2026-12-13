package drivers_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/transfer"
	"github.com/CelikBros/celikdbmanager/internal/drivers"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// These tests prove, on the lab's engines, how an import ends: a stop or the
// time limit ends its statement on the server, and an import into PostgreSQL
// commits nothing unless the whole file reached the client, also when the
// tool dies in the middle of it.

// labAsk runs one query as an engine's administrator and returns its answer,
// without its last line end. On PostgreSQL it runs in the database db, or in
// postgres when db is empty.
func labAsk(t *testing.T, env map[string]string, engineID, db, query string) string {
	t.Helper()
	var cmd *exec.Cmd
	if engineID == "postgresql" {
		if db == "" {
			db = "postgres"
		}
		cmd = exec.Command("runuser", "-u", "postgres", "--", "psql", "-p", env["PG_PORT"], "-d", db, "-X", "-qAt", "-v", "ON_ERROR_STOP=1", "-c", query)
	} else {
		cmd = exec.Command("mariadb", "-S", env["MARIADB_SOCKET"], "-u", "root", "-N", "-B", "-e", query)
	}
	cmd.Dir = "/"
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("as the %s administrator: %v: %s", engineID, err, out)
	}
	return strings.TrimRight(string(out), "\n")
}

// pgSuperuserIn runs statements as the PostgreSQL administrator in the database
// db: rights on functions, foreign servers and user mappings are each
// database's own.
func pgSuperuserIn(t *testing.T, env map[string]string, db, statements string) {
	t.Helper()
	cmd := exec.Command("runuser", "-u", "postgres", "--", "psql", "-p", env["PG_PORT"], "-d", db, "-X", "-q", "-v", "ON_ERROR_STOP=1", "-f", "-")
	cmd.Dir = "/"
	cmd.Stdin = strings.NewReader(statements)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("as the administrator in %s: %v: %s", db, err, out)
	}
}

// waitFor waits until ask answers want.
func waitFor(t *testing.T, what string, limit time.Duration, ask func() string, want string) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for {
		got := ask()
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: %q, want %q", what, got, want)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// endSessions ends, as the administrator, every session of an account.
func endSessions(t *testing.T, env map[string]string, engineID, user string) {
	t.Helper()
	if engineID == "postgresql" {
		labAsk(t, env, engineID, "", "SELECT count(pg_catalog.pg_terminate_backend(pid, 5000)) FROM pg_catalog.pg_stat_activity WHERE usename = '"+user+"'")
		return
	}
	for _, id := range strings.Fields(labAsk(t, env, engineID, "", "SELECT ID FROM information_schema.PROCESSLIST WHERE USER = '"+user+"'")) {
		labAsk(t, env, engineID, "", "KILL CONNECTION "+id)
	}
}

// sleepers are, by engine, a file whose second statement runs for ten
// minutes, and the administrator's query that counts the statements of an
// account (%s) that are running it.
var sleepers = map[string][2]string{
	"postgresql": {"CREATE TABLE public.t (a int);\nINSERT INTO public.t SELECT 1 FROM pg_catalog.pg_sleep(600);\n",
		"SELECT count(*) FROM pg_catalog.pg_stat_activity WHERE usename = '%s' AND state = 'active' AND query LIKE '%%pg_sleep%%'"},
	"mariadb": {"CREATE TABLE t (a int);\nINSERT INTO t SELECT SLEEP(600);\n",
		"SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE USER = '%s' AND INFO LIKE '%%SLEEP(600)%%'"},
}

// A stop, and the time limit, end the import's statement on the server: once
// the job has ended nothing of it runs there. The control: the client killed
// alone, its statement goes on running on the server.
func TestAStoppedImportLeavesNothingRunningOnTheServer(t *testing.T) {
	env := transferLab(t)
	for _, engineID := range []string{"postgresql", "mariadb"} {
		t.Run(engineID, func(t *testing.T) {
			file, running := sleepers[engineID][0], sleepers[engineID][1]
			imp := newImporter(t, env, engineID)
			db := "cdmtest_stop_" + randomText()
			ask := func() string { return labAsk(t, env, engineID, "", fmt.Sprintf(running, imp.user)) }
			for _, how := range []string{"stop", "time limit"} {
				imp.database(t, db)
				r := newTransferRig(t, nil, map[string]login{"imp": imp.login(true), "imp-tcp": imp.login(true)})
				if engineID == "mariadb" && mariaRefusedUnverified(t, r, "imp-tcp", db) {
					// An older client is taken over the socket.
					r.logins["imp"] = imp.login(false)
				}
				if how == "time limit" {
					r.m.Close(10 * time.Second)
					limits := transfer.DefaultLimits
					limits.ImportTime = 4 * time.Second
					r.m = transfer.NewManager(r.dir, labRunner(r.dir), limits, time.Now)
				}
				info := r.upload("imp", engine.Path{db}, strings.NewReader(file))
				if info.State != transfer.StateReady {
					t.Fatalf("%s: not ready: %s %+v %+v", how, info.State, info.Failure, info.Inspection)
				}
				info, err := r.m.Run(context.Background(), info.ID, info.Confirmation, r.open("imp"))
				if err != nil {
					t.Fatal(err)
				}
				waitFor(t, how+": the statement on the server", 30*time.Second, ask, "1")
				if how == "stop" {
					if _, err := r.m.Cancel(info.ID); err != nil {
						t.Fatal(err)
					}
				}
				info = r.wait(info.ID, transfer.StateRunning, time.Minute)
				if info.State == transfer.StateDone {
					t.Fatalf("%s: the import ended done", how)
				}
				if got := ask(); got != "0" {
					t.Errorf("%s: %s statements of the import still run on the server after the job ended %s", how, got, info.State)
					endSessions(t, env, engineID, imp.user)
				}
				if engineID == "postgresql" {
					if n := labAsk(t, env, engineID, "", "SELECT count(*) FROM pg_catalog.pg_stat_activity WHERE usename = '"+imp.user+"' AND application_name LIKE 'celikdbmanager-import-%'"); n != "0" {
						t.Errorf("%s: %s sessions of the import's client are left", how, n)
					}
				}
				r.noFiles()
			}
		})
	}

	// The control, with the command as the driver describes it but for the
	// limits it gives the server: the client killed, the statement stays.
	for _, engineID := range []string{"postgresql", "mariadb"} {
		t.Run("control "+engineID, func(t *testing.T) {
			file, running := sleepers[engineID][0], sleepers[engineID][1]
			var g *guardAccount
			if engineID == "postgresql" {
				g = newGuardPG(t, env)
			} else {
				g = newGuardMaria(t, env, "ALL PRIVILEGES")
			}
			cmd, _ := guardImport(t, g)
			if engineID == "postgresql" {
				cmd = guardWithoutEnv(t, cmd, "PGOPTIONS")
			} else {
				var args []engine.Arg
				for _, a := range cmd.Args {
					if !strings.HasPrefix(a.Text, "--init-command=") {
						args = append(args, a)
					}
				}
				if len(args) == len(cmd.Args) {
					t.Fatalf("the command has no --init-command: %q", guardArgs(cmd))
				}
				cmd.Args = args
			}
			ask := func() string { return labAsk(t, env, engineID, "", fmt.Sprintf(running, g.user)) }
			ctx, cancel := context.WithCancel(context.Background())
			done := guardStart(ctx, cmd, t.TempDir(), file)
			waitFor(t, "the statement on the server", 30*time.Second, ask, "1")
			cancel()
			<-done
			time.Sleep(2 * time.Second)
			got := ask()
			// The administrator ends what is left.
			endSessions(t, env, engineID, g.user)
			waitFor(t, "the administrator's end of the statement", 30*time.Second, ask, "0")
			if got != "1" {
				t.Errorf("the client killed alone left %s statements running: the case proves nothing", got)
			}
		})
	}
}

// An import into PostgreSQL commits nothing when its input ends before the
// whole file and the end the tool writes after it: the client opens the
// transaction and only the end commits it. The control: the client's own
// single-transaction switch commits what it read.
func TestAPostgresImportCommitsNothingWhenItsInputEndsEarly(t *testing.T) {
	env := transferLab(t)
	g := newGuardPG(t, env)
	cmd, _ := guardImport(t, g)
	scope := engine.Path{g.db, "public"}
	tables := func() string {
		return value(t, g.s, scope, "SELECT coalesce(string_agg(tablename, ',' ORDER BY tablename), '') FROM pg_tables WHERE schemaname = 'public'")
	}
	part := "CREATE TABLE a (x int);\nINSERT INTO a VALUES (1);\n"
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	r := <-guardFeed(ctx, cmd, t.TempDir(), strings.NewReader(part))
	if got := tables(); got != "" {
		t.Errorf("an input that ended early left tables %q (%v; %q)", got, r.err, r.log)
	}
	// The whole file and the end: committed.
	r = <-guardFeed(ctx, cmd, t.TempDir(), strings.NewReader(part+cmd.InputEnd))
	if got := tables(); got != "a" || r.err != nil {
		t.Errorf("the whole file: tables %q, %v; %q", got, r.err, r.log)
	}
	execIn(t, g.s, scope, "DROP TABLE a")
	// A whole file that ends with the rows of a COPY, as pg_dump's rows
	// alone do, and the end: committed.
	r = <-guardFeed(ctx, cmd, t.TempDir(), strings.NewReader("CREATE TABLE c (x int);\nCOPY c (x) FROM stdin;\n7\n\\.\n"+cmd.InputEnd))
	if got := value(t, g.s, scope, "SELECT coalesce((SELECT sum(x)::text FROM c), 'none')"); got != "7" || r.err != nil {
		t.Errorf("a file that ends with COPY rows: %q, %v; %q", got, r.err, r.log)
	}
	execIn(t, g.s, scope, "DROP TABLE c")
	// A file whose last line is a comment without a line break: the
	// inspection lets it through, and the end's line break ends the comment,
	// so that the COMMIT runs and the file is committed (never done with
	// nothing committed).
	commented := "CREATE TABLE d (x int);\nINSERT INTO d VALUES (5);\n-- the last line, without a line break"
	insp, err := g.tr.Inspect(ctx, engine.ImportRequest{Database: engine.Path{g.db}, Nonce: "k" + randomText(), TimeLimit: time.Minute},
		strings.NewReader(commented))
	if err != nil || len(insp.Refusals) != 0 {
		t.Fatalf("the inspection of a file that ends with a comment: %v %+v", err, insp.Refusals)
	}
	r = <-guardFeed(ctx, cmd, t.TempDir(), strings.NewReader(commented+cmd.InputEnd))
	if got := value(t, g.s, scope, "SELECT coalesce((SELECT sum(x)::text FROM d), 'none')"); got != "5" || r.err != nil {
		t.Errorf("a file that ends with a comment without a line break: %q, %v; %q", got, r.err, r.log)
	}
	execIn(t, g.s, scope, "DROP TABLE d")
	control := guardWithout(t, cmd, "--command=BEGIN")
	control.Args = append(control.Args, engine.Arg{Text: "--single-transaction"})
	r = <-guardFeed(ctx, control, t.TempDir(), strings.NewReader(part))
	if got := tables(); got != "a" {
		t.Errorf("with the client's own switch: tables %q (%v; %q): the case proves nothing", got, r.err, r.log)
	}
}

// dieRequest is what the test hands its helper, which stands for the tool, on
// the helper's standard input: never in a file, an argument or the
// environment.
type dieRequest struct {
	Target   engine.Target
	Password string
	Database string
	// Dir is the runner's directory, the test's own.
	Dir string
}

// blockForever is a reader that gives nothing and never ends.
type blockForever struct{}

func (blockForever) Read([]byte) (int, error) { select {} }

// dieHelper stands for the tool: it plans an import as the account it is
// given, feeds the client the first part of a file and waits, to be killed.
func dieHelper() {
	var req dieRequest
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		fmt.Println("error", err)
		os.Exit(1)
	}
	reg, err := drivers.Registry()
	if err != nil {
		fmt.Println("error", err)
		os.Exit(1)
	}
	d, _ := reg.Driver(req.Target.Driver)
	s, err := d.Open(context.Background(), req.Target, engine.Secrets{"password": engine.NewSecret(req.Password)})
	if err != nil {
		fmt.Println("error", err)
		os.Exit(1)
	}
	plan, err := s.(engine.Transfers).Import(context.Background(), engine.ImportRequest{Database: engine.Path{req.Database}, Nonce: "k" + randomText(),
		TimeLimit: 2 * time.Minute})
	if err != nil {
		fmt.Println("error", err)
		os.Exit(1)
	}
	part := strings.NewReader("CREATE TABLE a (x int);\nINSERT INTO a VALUES (1);\n")
	_ = labRunner(req.Dir).Run(context.Background(), plan.Command, io.MultiReader(part, blockForever{}), io.Discard, func(string) {})
}

// An import into PostgreSQL commits nothing when the tool dies in the middle
// of the file: the helper that stands for the tool is killed while the client
// holds the open transaction.
func TestAPostgresImportCommitsNothingWhenTheToolDies(t *testing.T) {
	if os.Getenv("CELIKDBMANAGER_DIE_HELPER") == "1" {
		dieHelper()
		return
	}
	env := transferLab(t)
	g := newGuardPG(t, env)
	req, err := json.Marshal(dieRequest{Target: engine.Target{Driver: "postgresql", Values: map[string]string{"via": "network", "host": env["PG_HOST"],
		"port": env["PG_PORT"], "tls": "encrypt", "user": g.user, "database": g.db}}, Password: g.password, Database: g.db, Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	helper := exec.Command(os.Args[0], "-test.run=^TestAPostgresImportCommitsNothingWhenTheToolDies$")
	helper.Env = append(os.Environ(), "CELIKDBMANAGER_DIE_HELPER=1")
	helper.Stdin = strings.NewReader(string(req))
	var out strings.Builder
	helper.Stdout, helper.Stderr = &out, &out
	if err := helper.Start(); err != nil {
		t.Fatal(err)
	}
	inTransaction := func() string {
		return labAsk(t, env, "postgresql", "", "SELECT count(*) FROM pg_catalog.pg_stat_activity WHERE usename = '"+g.user+
			"' AND application_name LIKE 'celikdbmanager-import-%' AND state = 'idle in transaction' AND query LIKE 'INSERT%'")
	}
	deadline := time.Now().Add(30 * time.Second)
	for inTransaction() != "1" {
		if time.Now().After(deadline) {
			_ = helper.Process.Kill()
			_ = helper.Wait()
			t.Fatalf("the client did not reach the open transaction: %s", out.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = helper.Process.Kill()
	_ = helper.Wait()
	waitFor(t, "the client's session after the tool died", 30*time.Second, func() string {
		return labAsk(t, env, "postgresql", "", "SELECT count(*) FROM pg_catalog.pg_stat_activity WHERE usename = '"+g.user+"' AND application_name LIKE 'celikdbmanager-import-%'")
	}, "0")
	if got := labAsk(t, env, "postgresql", g.db, "SELECT count(*) FROM pg_catalog.pg_tables WHERE schemaname = 'public'"); got != "0" {
		t.Errorf("the tool died mid-file and %s tables were committed", got)
	}
}

// The server ends a statement of the import that runs past the import's time
// limit, which the driver gives the client's session from outside the file
// (PostgreSQL's statement_timeout through PGOPTIONS, MariaDB's
// max_statement_time through --init-command): without the tool's own stop.
func TestTheServerEndsAStatementPastTheImportsTimeLimit(t *testing.T) {
	env := transferLab(t)
	for _, engineID := range []string{"postgresql", "mariadb"} {
		t.Run(engineID, func(t *testing.T) {
			var g *guardAccount
			if engineID == "postgresql" {
				g = newGuardPG(t, env)
			} else {
				g = newGuardMaria(t, env, "ALL PRIVILEGES")
			}
			plan, err := g.tr.Import(context.Background(), engine.ImportRequest{Database: engine.Path{g.db}, Nonce: "k" + randomText(), TimeLimit: 3 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			start := time.Now()
			r := <-guardStart(ctx, plan.Command, t.TempDir(), sleepers[engineID][0])
			took := time.Since(start)
			if ctx.Err() != nil || !guardExit(r.err) || took > 30*time.Second {
				t.Errorf("the run ended %v after %v: %q", r.err, took.Round(time.Millisecond), r.log)
			}
			if got := labAsk(t, env, engineID, "", fmt.Sprintf(sleepers[engineID][1], g.user)); got != "0" {
				t.Errorf("%s statements still run", got)
			}
		})
	}
}

// shortStatements is, by engine, a file of very many short statements: the
// client's session waits between two of them almost all the time.
func shortStatements(engineID string, n int) string {
	table := "public.t"
	if engineID != "postgresql" {
		table = "t"
	}
	var b strings.Builder
	b.WriteString("CREATE TABLE " + table + " (a int);\n")
	for i := range n {
		fmt.Fprintf(&b, "INSERT INTO %s VALUES (%d);\n", table, i)
	}
	return b.String()
}

// A stop in the middle of an import of very many short statements ends the
// job cancelled. The stop is asked of the server while the client still runs,
// so the driver finds the client's session, which waits between two
// statements almost all the time, and ends it. Were the client ended first,
// its session would end with it at once and the stop would find none: the job
// would end failed, its statement not confirmed stopped.
func TestAStopBetweenShortStatementsFindsTheClientsSession(t *testing.T) {
	env := transferLab(t)
	for _, engineID := range []string{"postgresql", "mariadb"} {
		t.Run(engineID, func(t *testing.T) {
			imp := newImporter(t, env, engineID)
			db := "cdmtest_short_" + randomText()
			file := shortStatements(engineID, 400000)
			// The server shows the client at the file's INSERT statements.
			inserting := func() string {
				if engineID == "postgresql" {
					return labAsk(t, env, engineID, "", "SELECT count(*) FROM pg_catalog.pg_stat_activity WHERE usename = '"+imp.user+
						"' AND application_name LIKE 'celikdbmanager-import-%' AND query LIKE 'INSERT%'")
				}
				return labAsk(t, env, engineID, "", "SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = '"+db+"' AND TABLE_NAME = 't'")
			}
			for round := 1; round <= 3; round++ {
				imp.database(t, db)
				r := newTransferRig(t, nil, map[string]login{"imp": imp.login(true), "imp-tcp": imp.login(true)})
				if engineID == "mariadb" && mariaRefusedUnverified(t, r, "imp-tcp", db) {
					// An older client is taken over the socket.
					r.logins["imp"] = imp.login(false)
				}
				info := r.upload("imp", engine.Path{db}, strings.NewReader(file))
				if info.State != transfer.StateReady {
					t.Fatalf("round %d: not ready: %s %+v %+v", round, info.State, info.Failure, info.Inspection)
				}
				info, err := r.m.Run(context.Background(), info.ID, info.Confirmation, r.open("imp"))
				if err != nil {
					t.Fatal(err)
				}
				// The client runs the file's INSERT statements.
				waitFor(t, fmt.Sprintf("round %d: the client's INSERT statements", round), time.Minute, inserting, "1")
				if cur, err := r.m.Get(info.ID); err != nil {
					t.Fatal(err)
				} else if cur.State != transfer.StateRunning {
					t.Fatalf("round %d: the import ended %s before it could be stopped: %+v; log %q", round, cur.State, cur.Failure, cur.Log)
				}
				if _, err := r.m.Cancel(info.ID); err != nil {
					t.Fatal(err)
				}
				info = r.wait(info.ID, transfer.StateRunning, time.Minute)
				if info.State != transfer.StateCancelled {
					t.Fatalf("round %d: the stopped import ended %s: %+v; log %q", round, info.State, info.Failure, info.Log)
				}
				r.noFiles()
			}
		})
	}
}
