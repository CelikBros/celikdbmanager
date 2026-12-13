package drivers_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/transfer"
	"github.com/CelikBros/celikdbmanager/internal/drivers"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// These tests prove each guard of the client programs by behaviour on the
// lab's engines, with the inspection left out: the command comes from the
// driver (its Import or Export), and the file goes straight to the core's
// local runner. Each guard is proven twice: the command as the driver
// describes it keeps the file from what the guard is for, and the same
// command with that guard taken out in the test lets the file do it. So a
// driver that drops a guard fails here, by behaviour or because the test
// finds the argument missing.
//
// The test accounts get their passwords as the engine's stored form only (a
// SCRAM verifier, a native hash), so that the password in clear never reaches
// a server, a statement or a log: only the client's sign-in exchange carries
// it.

// guardAdmin runs statements as an engine's administrator on the lab machine,
// where the tests run as root: PostgreSQL's postgres account through psql,
// MariaDB's root through the socket. The statements go on standard input.
func guardAdmin(env map[string]string, engineID, statements string) error {
	var cmd *exec.Cmd
	if engineID == "postgresql" {
		cmd = exec.Command("runuser", "-u", "postgres", "--", "psql", "-p", env["PG_PORT"], "-X", "-q", "-v", "ON_ERROR_STOP=1", "-f", "-")
	} else {
		cmd = exec.Command("mariadb", "-S", env["MARIADB_SOCKET"], "-u", "root", "--batch")
	}
	cmd.Dir = "/"
	cmd.Stdin = strings.NewReader(statements)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, out)
	}
	return nil
}

func guardAdminOK(t *testing.T, env map[string]string, engineID, statements string) {
	t.Helper()
	if err := guardAdmin(env, engineID, statements); err != nil {
		t.Fatalf("as the %s administrator: %v", engineID, err)
	}
}

// guardPassword is a long random password of a test account.
func guardPassword() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// scramVerifier is the form PostgreSQL stores a password in, which CREATE ROLE
// takes as it is ("Password Authentication": SCRAM-SHA-256$<iterations>:<salt>
// $<StoredKey>:<ServerKey>, RFC 7677 and RFC 5802).
func scramVerifier(password string) string {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	salted, err := pbkdf2.Key(sha256.New, password, salt, 4096, 32)
	if err != nil {
		panic(err)
	}
	mac := func(msg string) []byte {
		h := hmac.New(sha256.New, salted)
		h.Write([]byte(msg))
		return h.Sum(nil)
	}
	stored := sha256.Sum256(mac("Client Key"))
	b64 := base64.StdEncoding.EncodeToString
	return "SCRAM-SHA-256$4096:" + b64(salt) + "$" + b64(stored[:]) + ":" + b64(mac("Server Key"))
}

// nativeHash is the form MariaDB's mysql_native_password stores a password in:
// "*" and the SHA-1 of the SHA-1 of the password in upper-case hexadecimal
// ("Authentication Plugin - mysql_native_password").
func nativeHash(password string) string {
	first := sha1.Sum([]byte(password))
	second := sha1.Sum(first[:])
	return "*" + strings.ToUpper(hex.EncodeToString(second[:]))
}

func guardOpen(t *testing.T, target engine.Target, password string) engine.Session {
	t.Helper()
	reg, err := drivers.Registry()
	if err != nil {
		t.Fatal(err)
	}
	d, ok := reg.Driver(target.Driver)
	if !ok {
		t.Fatalf("no driver %s", target.Driver)
	}
	s, err := d.Open(context.Background(), target, secretOf(password))
	if err != nil {
		t.Fatalf("open as %s: %v", target.Values["user"], err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// guardAccount is a test account of one engine with a database of its own.
type guardAccount struct {
	user, password, db string
	s                  engine.Session
	tr                 engine.Transfers
}

// newGuardPG makes a PostgreSQL role (LOGIN, a long random password, nothing
// else) that owns a new database, and signs in as it over TLS. setup are
// further statements run as the administrator, %[1]s standing for the role.
func newGuardPG(t *testing.T, env map[string]string, setup ...string) *guardAccount {
	t.Helper()
	g := &guardAccount{user: "cdmtest_g_" + randomText(), password: guardPassword(), db: "cdmtest_g_" + randomText()}
	statements := "CREATE ROLE " + g.user + " LOGIN PASSWORD '" + scramVerifier(g.password) + "';\n" +
		"CREATE DATABASE " + g.db + " OWNER " + g.user + ";\n"
	for _, s := range setup {
		statements += fmt.Sprintf(s, g.user) + "\n"
	}
	t.Cleanup(func() {
		if err := guardAdmin(env, "postgresql", "DROP DATABASE IF EXISTS "+g.db+" WITH (FORCE);\nDROP ROLE IF EXISTS "+g.user+";\n"); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})
	guardAdminOK(t, env, "postgresql", statements)
	g.s = guardOpen(t, engine.Target{Driver: "postgresql", Values: map[string]string{"via": "network", "host": env["PG_HOST"],
		"port": env["PG_PORT"], "tls": "encrypt", "user": g.user, "database": g.db}}, g.password)
	g.tr = g.s.(engine.Transfers)
	return g
}

// newGuardMaria makes a MariaDB database and a user with rights on it alone,
// and signs in as it over the socket. setup are further statements run as
// root, %[1]s standing for the database.
func newGuardMaria(t *testing.T, env map[string]string, rights string, setup ...string) *guardAccount {
	t.Helper()
	g := &guardAccount{user: "cdmtest_g_" + randomText(), password: guardPassword(), db: "cdmtest_g_" + randomText()}
	// In a database name of GRANT, _ and % are patterns ("GRANT"): escaped,
	// the right is on this database alone.
	pattern := strings.NewReplacer(`_`, `\_`, `%`, `\%`).Replace(g.db)
	statements := "CREATE DATABASE `" + g.db + "` CHARACTER SET utf8mb4;\n" +
		"CREATE USER '" + g.user + "'@'%' IDENTIFIED VIA mysql_native_password USING '" + nativeHash(g.password) + "';\n" +
		"GRANT " + rights + " ON `" + pattern + "`.* TO '" + g.user + "'@'%';\n"
	for _, s := range setup {
		statements += fmt.Sprintf(s, g.db) + "\n"
	}
	t.Cleanup(func() {
		if err := guardAdmin(env, "mariadb", "DROP USER IF EXISTS '"+g.user+"'@'%';\nDROP DATABASE IF EXISTS `"+g.db+"`;\n"); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})
	guardAdminOK(t, env, "mariadb", statements)
	g.s = guardOpen(t, engine.Target{Driver: "mariadb", Values: map[string]string{"via": "socket", "socket": env["MARIADB_SOCKET"],
		"user": g.user}}, g.password)
	g.tr = g.s.(engine.Transfers)
	return g
}

// guardImport is the import's command as the driver describes it, and the key
// it was given.
func guardImport(t *testing.T, g *guardAccount) (engine.Command, string) {
	t.Helper()
	nonce := "k" + randomText()
	plan, err := g.tr.Import(context.Background(), engine.ImportRequest{Database: engine.Path{g.db}, Nonce: nonce, TimeLimit: 2 * time.Minute})
	if err != nil {
		t.Fatalf("import as %s: %v", g.user, err)
	}
	return plan.Command, nonce
}

// guardStart runs a command through the core's local runner, its working
// directory dir, with input on its standard input followed by the command's
// end of input, as the core feeds a whole file (engine.Command.InputEnd); the
// channel answers when it has ended, with its standard output, its log and
// its error.
func guardStart(ctx context.Context, cmd engine.Command, dir, input string) <-chan guardResult {
	return guardFeed(ctx, cmd, dir, strings.NewReader(input+cmd.InputEnd))
}

// guardFeed is guardStart with the program's whole input given as it is.
func guardFeed(ctx context.Context, cmd engine.Command, dir string, input io.Reader) <-chan guardResult {
	done := make(chan guardResult, 1)
	go func() {
		var mu sync.Mutex
		var lines []string
		var out bytes.Buffer
		err := labRunner(dir).Run(ctx, cmd, input, &out, func(l string) {
			mu.Lock()
			lines = append(lines, l)
			mu.Unlock()
		})
		mu.Lock()
		defer mu.Unlock()
		done <- guardResult{out: out.String(), log: strings.Join(lines, "\n"), err: err}
	}()
	return done
}

type guardResult struct {
	out, log string
	err      error
}

func guardRun(t *testing.T, cmd engine.Command, input string) guardResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return <-guardStart(ctx, cmd, t.TempDir(), input)
}

func guardArgs(cmd engine.Command) []string {
	_, args, _ := transfer.ShowCommand(cmd)
	return args
}

// guardWithout is cmd without the arguments whose texts are exactly texts. The
// test stops when the command has no such argument: a driver that dropped it.
func guardWithout(t *testing.T, cmd engine.Command, texts ...string) engine.Command {
	t.Helper()
	for _, text := range texts {
		var args []engine.Arg
		found := false
		for _, a := range cmd.Args {
			if !found && a.File == "" && a.Text == text {
				found = true
				continue
			}
			args = append(args, a)
		}
		if !found {
			t.Fatalf("the command has no argument %q: %q", text, guardArgs(cmd))
		}
		cmd.Args = args
	}
	return cmd
}

// guardWithoutEnv is cmd without the variable name, which it must have.
func guardWithoutEnv(t *testing.T, cmd engine.Command, name string) engine.Command {
	t.Helper()
	var env []engine.EnvVar
	for _, e := range cmd.Env {
		if e.Name != name {
			env = append(env, e)
		}
	}
	if len(env) == len(cmd.Env) {
		t.Fatalf("the command has no variable %s", name)
	}
	cmd.Env = env
	return cmd
}

func guardWithEnv(cmd engine.Command, name, value string) engine.Command {
	cmd.Env = append(append([]engine.EnvVar{}, cmd.Env...), engine.EnvVar{Name: name, Value: value})
	return cmd
}

func guardExit(err error) bool {
	var exit *transfer.ExitError
	return errors.As(err, &exit)
}

func guardExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// guardTarget is a path the file names: none exists before a run.
func guardTarget(t *testing.T) string { return filepath.Join(t.TempDir(), "made") }

// TestGuardPsqlRestrictedModeKeepsTheFileFromTheShellAndFiles feeds psql, as
// the import's command describes it, files whose backslash commands would run
// a program or reach a file of the tool's machine. psql's restricted mode,
// entered first with a key the file cannot know ("psql", \restrict: "the only
// allowed meta-command is \unrestrict"), refuses each, and ON_ERROR_STOP ends
// the run there. The same files with the \restrict argument taken out do make
// the file (or show the included file's marker), so the cases prove the guard.
func TestGuardPsqlRestrictedModeKeepsTheFileFromTheShellAndFiles(t *testing.T) {
	env := transferLab(t)
	g := newGuardPG(t, env)
	cmd, nonce := guardImport(t, g)
	open := guardWithout(t, cmd, `--command=\restrict `+nonce)
	mark := "cdmmark" + randomText()
	include := filepath.Join(t.TempDir(), "include.sql")
	if err := os.WriteFile(include, []byte("SELECT '"+mark+"';\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, file string
		mark       bool
	}{
		{"shell", `\! touch @TARGET@` + "\n", false},
		{"output", `\o @TARGET@` + "\nSELECT 1;\n", false},
		{"copy", `\copy (SELECT 1) TO '@TARGET@'` + "\n", false},
		{"write", "SELECT 1\n" + `\w @TARGET@` + "\n", false},
		{"include", `\i ` + include + "\n", true},
		{"setenv", `\setenv CDMTEST_TARGET @TARGET@` + "\n" + `\! touch "$CDMTEST_TARGET"` + "\n", false},
		{"unrestrict", `\unrestrict wrongkey` + "\n" + `\! touch @TARGET@` + "\n", false},
		{"large object", "SELECT pg_catalog.lo_create(424242);\n" + `\lo_export 424242 '@TARGET@'` + "\n", false},
	}
	for _, c := range cases {
		target := guardTarget(t)
		r := guardRun(t, cmd, strings.ReplaceAll(c.file, "@TARGET@", target))
		if !guardExit(r.err) {
			t.Errorf("%s: the restricted run ended %v; log %q", c.name, r.err, r.log)
		}
		if guardExists(target) {
			t.Errorf("%s: the file reached the tool's machine: %s was made", c.name, target)
		}
		if strings.Contains(r.log, mark) {
			t.Errorf("%s: the included file ran", c.name)
		}
		// psql 17.12's words for the refusal: the run ended at the guard, not
		// at some other error.
		if !strings.Contains(r.log, `backslash commands are restricted; only \unrestrict is allowed`) &&
			!strings.Contains(r.log, `\unrestrict: wrong key`) {
			t.Errorf("%s: the run did not end at restricted mode: %q", c.name, r.log)
		}
		t.Logf("%s: %v; %s", c.name, r.err, r.log)

		// The control: the same file with the guard taken out. For the wrong
		// key, the control is the right key with the guard kept: the key
		// lifts restricted mode, a wrong one does not.
		control, file := open, c.file
		if c.name == "unrestrict" {
			control, file = cmd, strings.ReplaceAll(file, "wrongkey", nonce)
		}
		target = guardTarget(t)
		r = guardRun(t, control, strings.ReplaceAll(file, "@TARGET@", target))
		if c.mark && !strings.Contains(r.log, mark) || !c.mark && !guardExists(target) {
			t.Errorf("%s: without the guard the file did not do it either (%v; log %q): the case proves nothing", c.name, r.err, r.log)
		}
	}
}

// TestGuardMariadbSandboxAndBinaryModeEachKeepTheFileFromTheShellAndFiles feeds
// the mariadb client, as the import's command describes it, files whose
// client commands would run a program (system, \!), write a file (tee) or read
// one (source). Each guard alone refuses them: --sandbox ("Disallow commands
// that access the file system"), and --binary-mode, under which the client
// takes no command of its own but DELIMITER and \C, so the lines go to the
// server as SQL and fail ("mariadb Command-Line Client"). With both taken out
// system, \! and source run. In batch mode tee writes nothing even unguarded
// (seen on the lab's 11.8.9), so its rows prove only that the line is refused.
func TestGuardMariadbSandboxAndBinaryModeEachKeepTheFileFromTheShellAndFiles(t *testing.T) {
	env := transferLab(t)
	g := newGuardMaria(t, env, "ALL PRIVILEGES")
	cmd, _ := guardImport(t, g)
	mark := "cdmmark" + randomText()
	include := filepath.Join(t.TempDir(), "include.sql")
	if err := os.WriteFile(include, []byte("SELECT '"+mark+"';\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	files := []struct {
		name, text, control string
	}{
		{"system", "system touch @TARGET@\nSELECT 1;\n", "made"},
		{"bang", `\! touch @TARGET@` + "\nSELECT 1;\n", "made"},
		{"tee", "tee @TARGET@\nSELECT 1;\n", "nothing"},
		{"source", "source " + include + "\nSELECT 1;\n", "mark"},
	}
	for _, guards := range []struct {
		name string
		drop []string
	}{
		{"both guards", nil},
		{"sandbox alone", []string{"--binary-mode"}},
		{"binary mode alone", []string{"--sandbox"}},
	} {
		c := guardWithout(t, cmd, guards.drop...)
		for _, f := range files {
			target := guardTarget(t)
			r := guardRun(t, c, strings.ReplaceAll(f.text, "@TARGET@", target))
			if !guardExit(r.err) || guardExists(target) || strings.Contains(r.log, mark) {
				t.Errorf("%s, %s: ended %v, made %v; log %q", guards.name, f.name, r.err, guardExists(target), r.log)
			}
			// The sandbox alone ends the run with its own words (11.8.9).
			if guards.name == "sandbox alone" && !strings.Contains(r.log, "Not allowed in the sandbox mode") {
				t.Errorf("sandbox alone, %s: the run did not end at the sandbox: %q", f.name, r.log)
			}
			t.Logf("%s, %s: %v; %s", guards.name, f.name, r.err, r.log)
		}
	}
	none := guardWithout(t, cmd, "--sandbox", "--binary-mode")
	for _, f := range files {
		target := guardTarget(t)
		r := guardRun(t, none, strings.ReplaceAll(f.text, "@TARGET@", target))
		switch f.control {
		case "made":
			if !guardExists(target) {
				t.Errorf("%s: without both guards the program did not run (%v; log %q): the case proves nothing", f.name, r.err, r.log)
			}
		case "mark":
			if !strings.Contains(r.log, mark) {
				t.Errorf("%s: without both guards the file was not read (%v; log %q): the case proves nothing", f.name, r.err, r.log)
			}
		default:
			t.Logf("%s without both guards: %v, made %v", f.name, r.err, guardExists(target))
		}
	}
}

// TestGuardMariadbSendsNoFileOfTheToolsMachine runs LOAD DATA LOCAL INFILE
// naming a file of the tool's machine: with --local-infile=0 the client
// refuses to send it ("mariadb Command-Line Client", --local-infile; "LOAD
// DATA INFILE": LOCAL reads the file on the client), and nothing is loaded.
// With the argument taken out the same file loads, --sandbox and
// --binary-mode notwithstanding.
func TestGuardMariadbSendsNoFileOfTheToolsMachine(t *testing.T) {
	env := transferLab(t)
	g := newGuardMaria(t, env, "ALL PRIVILEGES")
	execIn(t, g.s, engine.Path{g.db}, "CREATE TABLE t (a text)")
	local := filepath.Join(t.TempDir(), "local.txt")
	if err := os.WriteFile(local, []byte("a line of the tool's machine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	file := "LOAD DATA LOCAL INFILE '" + local + "' INTO TABLE t;\n"
	cmd, _ := guardImport(t, g)
	r := guardRun(t, cmd, file)
	if !guardExit(r.err) {
		t.Errorf("the run ended %v; log %q", r.err, r.log)
	}
	if n := value(t, g.s, engine.Path{g.db}, "SELECT COUNT(*) FROM t"); n != "0" {
		t.Errorf("%s rows of the tool's file were loaded", n)
	}
	t.Logf("guarded: %v; %s", r.err, r.log)
	r = guardRun(t, guardWithout(t, cmd, "--local-infile=0"), file)
	if n := value(t, g.s, engine.Path{g.db}, "SELECT COUNT(*) FROM t"); n != "1" {
		t.Errorf("without --local-infile=0 the file was not loaded either (%s rows; %v; log %q): the case proves nothing", n, r.err, r.log)
	}
}

// TestGuardPostgresImportIsOneTransactionThatStopsAtTheFirstError runs a file
// whose third statement fails: nothing of it stays, and the run ends with an
// exit error (the transaction the import opens, --command=BEGIN, and "psql
// returns ... 3 if an error occurred in a script and the variable
// ON_ERROR_STOP was set"). Without the BEGIN the first table stays; without
// ON_ERROR_STOP psql ends with status 0 though a statement failed, so the job
// would be called done.
func TestGuardPostgresImportIsOneTransactionThatStopsAtTheFirstError(t *testing.T) {
	env := transferLab(t)
	g := newGuardPG(t, env)
	cmd, _ := guardImport(t, g)
	scope := engine.Path{g.db, "public"}
	file := "CREATE TABLE a (x int);\nINSERT INTO a VALUES (1);\nSELECT 1/0;\nCREATE TABLE b (x int);\n"
	tables := func() string {
		return value(t, g.s, scope, "SELECT coalesce(string_agg(tablename, ',' ORDER BY tablename), '') FROM pg_tables WHERE schemaname = 'public'")
	}
	r := guardRun(t, cmd, file)
	var exit *transfer.ExitError
	if !errors.As(r.err, &exit) {
		t.Errorf("the run ended %v; log %q", r.err, r.log)
	}
	if got := tables(); got != "" {
		t.Errorf("the failed file left tables %q", got)
	}
	r = guardRun(t, guardWithout(t, cmd, "--command=BEGIN"), file)
	if got := tables(); got != "a" || !guardExit(r.err) {
		t.Errorf("without BEGIN: tables %q, %v: the case proves nothing", got, r.err)
	}
	execIn(t, g.s, scope, "DROP TABLE IF EXISTS a, b")
	r = guardRun(t, guardWithout(t, cmd, "--set=ON_ERROR_STOP=1"), file)
	if r.err != nil {
		t.Errorf("without ON_ERROR_STOP the run ended %v, not with status 0: the case proves nothing", r.err)
	}
}

// TestGuardPostgresReadsTheFilesStringsWithStandardConformingStrings imports,
// as a role whose own default is standard_conforming_strings = off, a string
// that ends with a backslash. The import sets it on at the connection's start
// (PGOPTIONS, "Environment Variables"; "String Constants": with it on a
// backslash in a plain string is an ordinary character), so the row is the
// one backslash the inspection read. Without PGOPTIONS the same file fails.
func TestGuardPostgresReadsTheFilesStringsWithStandardConformingStrings(t *testing.T) {
	env := transferLab(t)
	g := newGuardPG(t, env, "ALTER ROLE %[1]s SET standard_conforming_strings = off;")
	scope := engine.Path{g.db, "public"}
	if got := value(t, g.s, scope, "SELECT array_to_string(setconfig, ',') FROM pg_db_role_setting s JOIN pg_roles r ON r.oid = s.setrole WHERE r.rolname = current_user"); got != "standard_conforming_strings=off" {
		t.Fatalf("the role's default is %q", got)
	}
	file := "CREATE TABLE t (a text);\nINSERT INTO t VALUES ('x\\');\n"
	cmd, _ := guardImport(t, g)
	r := guardRun(t, cmd, file)
	if r.err != nil {
		t.Fatalf("the import ended %v; log %q", r.err, r.log)
	}
	if got := value(t, g.s, scope, "SELECT a FROM t"); got != `x\` {
		t.Errorf("the row is %q, want x and one backslash", got)
	}
	execIn(t, g.s, scope, "DROP TABLE t")
	r = guardRun(t, guardWithoutEnv(t, cmd, "PGOPTIONS"), file)
	if r.err == nil {
		if got := value(t, g.s, scope, "SELECT a FROM t"); got == `x\` {
			t.Errorf("without PGOPTIONS the file was read the same: the case proves nothing")
		}
		execIn(t, g.s, scope, "DROP TABLE IF EXISTS t")
	}
	t.Logf("without PGOPTIONS: %v; %s", r.err, r.log)
}

// TestGuardPsqlReadsNoStartFile gives the import's command a PSQLRC naming a
// start file that makes a table: --no-psqlrc keeps psql from reading it
// ("psql", -X: "Do not read the start-up file"; "Files": PSQLRC). Without the
// argument the table is made.
func TestGuardPsqlReadsNoStartFile(t *testing.T) {
	env := transferLab(t)
	g := newGuardPG(t, env)
	scope := engine.Path{g.db, "public"}
	rc := filepath.Join(t.TempDir(), "psqlrc")
	if err := os.WriteFile(rc, []byte("CREATE TABLE cdmtest_rc (a int);\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	marker := func() string {
		return value(t, g.s, scope, "SELECT count(*)::text FROM pg_tables WHERE tablename = 'cdmtest_rc'")
	}
	cmd, _ := guardImport(t, g)
	if r := guardRun(t, guardWithEnv(cmd, "PSQLRC", rc), "SELECT 1;\n"); r.err != nil {
		t.Errorf("the import ended %v; log %q", r.err, r.log)
	}
	if got := marker(); got != "0" {
		t.Errorf("the start file ran")
	}
	guardRun(t, guardWithEnv(guardWithout(t, cmd, "--no-psqlrc"), "PSQLRC", rc), "SELECT 1;\n")
	if got := marker(); got != "1" {
		t.Errorf("without --no-psqlrc the start file did not run either: the case proves nothing")
	}
}

// guardPGExportDatabase makes, as the lab's user, a database with the tables
// t and u, and returns the session, the database and its scope.
func guardPGExportDatabase(t *testing.T, env map[string]string) (engine.Session, string, engine.Path) {
	t.Helper()
	s := guardOpen(t, logins(env)["pg"].target, env["PASSWORD"])
	db := "cdmtest_g_" + randomText()
	execIn(t, s, nil, "CREATE DATABASE "+db)
	t.Cleanup(func() { execIn(t, s, nil, "DROP DATABASE IF EXISTS "+db+" WITH (FORCE)") })
	scope := engine.Path{db, "public"}
	execIn(t, s, scope, "CREATE TABLE t (x int)", "CREATE TABLE u (x int)")
	return s, db, scope
}

// TestGuardPgDumpWritesNoOwnerNorRights runs the export's command as the
// driver describes it: the file holds no owner and no rights (--no-owner,
// --no-privileges: "pg_dump"), which an import of this tool would refuse, for
// a table owned by the signed-in user and granted to another role. The
// controls, each argument taken out, write the owner and the right.
func TestGuardPgDumpWritesNoOwnerNorRights(t *testing.T) {
	env := transferLab(t)
	reader := "cdmtest_g_" + randomText()
	t.Cleanup(func() {
		if err := guardAdmin(env, "postgresql", "DROP ROLE IF EXISTS "+reader+";\n"); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})
	guardAdminOK(t, env, "postgresql", "CREATE ROLE "+reader+" NOLOGIN;\n")
	s, db, scope := guardPGExportDatabase(t, env)
	execIn(t, s, scope, "GRANT SELECT ON t TO "+reader)
	cmd, err := s.(engine.Transfers).Export(context.Background(), engine.ExportRequest{Database: engine.Path{db},
		Content: engine.ContentBoth, Options: map[string]string{"drop_first": "false"}})
	if err != nil {
		t.Fatal(err)
	}
	r := guardRun(t, cmd, "")
	if r.err != nil || !strings.Contains(r.out, "CREATE TABLE public.t") {
		t.Fatalf("the export ended %v; log %q", r.err, r.log)
	}
	for _, word := range []string{"OWNER TO", "GRANT ", "REVOKE "} {
		if strings.Contains(r.out, word) {
			t.Errorf("the file holds %q", word)
		}
	}
	if r := guardRun(t, guardWithout(t, cmd, "--no-owner"), ""); !strings.Contains(r.out, "OWNER TO") {
		t.Errorf("without --no-owner no owner was written either (%v): the case proves nothing", r.err)
	}
	if r := guardRun(t, guardWithout(t, cmd, "--no-privileges"), ""); !strings.Contains(r.out, "GRANT SELECT ON TABLE public.t TO "+reader) {
		t.Errorf("without --no-privileges no right was written either (%v): the case proves nothing", r.err)
	}
}

// TestGuardPgDumpFailsForAChosenTableGone describes an export of two chosen
// tables, drops one, and runs the command: it fails (--strict-names: "require
// that each ... table pattern match at least one" table) instead of writing
// an export without it. The control, the argument taken out, ends well with
// an export that silently lacks the table.
func TestGuardPgDumpFailsForAChosenTableGone(t *testing.T) {
	env := transferLab(t)
	s, db, scope := guardPGExportDatabase(t, env)
	table := func(name string) engine.Ref { return engine.Ref{Path: scope, Kind: engine.KindTable, Name: name} }
	cmd, err := s.(engine.Transfers).Export(context.Background(), engine.ExportRequest{Database: engine.Path{db},
		Tables: []engine.Ref{table("t"), table("u")}, Content: engine.ContentBoth, Options: map[string]string{"drop_first": "false"}})
	if err != nil {
		t.Fatalf("an export of chosen tables is refused: %v", err)
	}
	execIn(t, s, scope, "DROP TABLE u")
	r := guardRun(t, cmd, "")
	if !guardExit(r.err) {
		t.Errorf("an export of a table gone ended %v; log %q", r.err, r.log)
	}
	t.Logf("a table gone: %v; %s", r.err, r.log)
	r = guardRun(t, guardWithout(t, cmd, "--strict-names"), "")
	if r.err != nil || !strings.Contains(r.out, "CREATE TABLE public.t") || strings.Contains(r.out, "public.u") {
		t.Errorf("without --strict-names the export did not end well without the table (%v): the case proves nothing", r.err)
	}
}

// TestGuardMariadbDumpReadsWithoutLockingTables exports as a user with the
// rights a reading of its database needs (SELECT, SHOW VIEW, TRIGGER, EVENT)
// but not LOCK TABLES. The export's command ends well: --single-transaction
// reads in one transaction and turns off --lock-tables ("mariadb-dump":
// "--single-transaction ... dumps the consistent state of the database at
// the time when BEGIN was issued without blocking any applications"). Without
// it the dump locks the tables and fails asking for LOCK TABLES. This proves
// that the dump does not lock tables but reads in one transaction; it does
// not by itself show the snapshot (a change made while the dump runs).
func TestGuardMariadbDumpReadsWithoutLockingTables(t *testing.T) {
	env := transferLab(t)
	g := newGuardMaria(t, env, "SELECT, SHOW VIEW, TRIGGER, EVENT",
		"CREATE TABLE `%[1]s`.t (id int PRIMARY KEY, v varchar(20)) ENGINE=InnoDB;",
		"INSERT INTO `%[1]s`.t VALUES (1, 'one');")
	cmd, err := g.tr.Export(context.Background(), engine.ExportRequest{Database: engine.Path{g.db}, Content: engine.ContentBoth,
		Options: map[string]string{"drop_first": "false", "routines": "false", "events": "false"}})
	if err != nil {
		t.Fatal(err)
	}
	r := guardRun(t, cmd, "")
	if r.err != nil || !strings.Contains(r.out, "INSERT INTO `t` VALUES") {
		t.Errorf("the export ended %v; log %q", r.err, r.log)
	}
	r = guardRun(t, guardWithout(t, cmd, "--single-transaction"), "")
	if !guardExit(r.err) || !strings.Contains(r.log, "LOCK TABLES") {
		t.Errorf("without --single-transaction the dump did not ask for LOCK TABLES (%v; log %q): the case proves nothing", r.err, r.log)
	}
	t.Logf("without --single-transaction: %v; %s", r.err, r.log)
}

// guardChild waits for the process this test started whose program is name
// (its parent this process, its name in /proc/PID/comm, which an exec sets),
// and returns its process number.
func guardChild(t *testing.T, name string, done <-chan guardResult) int {
	t.Helper()
	me := strconv.Itoa(os.Getpid())
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		entries, _ := os.ReadDir("/proc")
		for _, e := range entries {
			pid, err := strconv.Atoi(e.Name())
			if err != nil {
				continue
			}
			stat, err := os.ReadFile(filepath.Join("/proc", e.Name(), "stat"))
			if err != nil {
				continue
			}
			s := string(stat)
			fields := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
			comm, _ := os.ReadFile(filepath.Join("/proc", e.Name(), "comm"))
			if len(fields) > 1 && fields[1] == me && strings.TrimSpace(string(comm)) == name {
				return pid
			}
		}
		select {
		case r := <-done:
			t.Fatalf("%s ended before it was seen: %v; log %q", name, r.err, r.log)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s was not seen", name)
	return 0
}

// TestGuardTheToolsEnvironmentDoesNotReachTheClient sets a variable in the
// test's own environment and, while an import runs, reads the environment of
// the client program: the variable is not there, and the names present are
// exactly the runner's own (PATH, LC_ALL, HOME on Linux) and the command's.
func TestGuardTheToolsEnvironmentDoesNotReachTheClient(t *testing.T) {
	env := transferLab(t)
	mark := "cdmtest-mark-" + randomText()
	t.Setenv("CDMTEST_GUARD_MARK", mark)
	pg := newGuardPG(t, env)
	maria := newGuardMaria(t, env, "ALL PRIVILEGES")
	for _, c := range []struct {
		program string
		g       *guardAccount
		file    string
	}{
		{"psql", pg, "SELECT pg_sleep(3);\n"},
		{"mariadb", maria, "SELECT SLEEP(3);\n"},
	} {
		t.Run(c.program, func(t *testing.T) {
			cmd, _ := guardImport(t, c.g)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			done := guardStart(ctx, cmd, t.TempDir(), c.file)
			pid := guardChild(t, c.program, done)
			environ, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "environ"))
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, kv := range strings.Split(strings.TrimRight(string(environ), "\x00"), "\x00") {
				name, _, _ := strings.Cut(kv, "=")
				names = append(names, name)
			}
			want := []string{"PATH", "LC_ALL", "HOME"}
			for _, e := range cmd.Env {
				want = append(want, e.Name)
			}
			slices.Sort(names)
			slices.Sort(want)
			if !slices.Equal(names, want) {
				t.Errorf("%s: the environment holds %q, want %q", c.program, names, want)
			}
			if bytes.Contains(environ, []byte(mark)) || bytes.Contains(environ, []byte("CDMTEST_GUARD_MARK")) {
				t.Errorf("%s: the tool's own variable reached the client", c.program)
			}
			if r := <-done; r.err != nil {
				t.Errorf("%s: the import ended %v; log %q", c.program, r.err, r.log)
			}
		})
	}
}

// guardHolds reports whether the file at path holds any of needles, read in
// pieces that overlap by the longest needle.
func guardHolds(path string, needles [][]byte) []bool {
	found := make([]bool, len(needles))
	f, err := os.Open(path)
	if err != nil {
		return found
	}
	defer f.Close()
	longest := 0
	for _, n := range needles {
		longest = max(longest, len(n))
	}
	buf := make([]byte, 1<<20)
	carry := 0
	for {
		n, err := f.Read(buf[carry:])
		window := buf[:carry+n]
		for i, needle := range needles {
			if bytes.Contains(window, needle) {
				found[i] = true
			}
		}
		if err != nil || n == 0 {
			return found
		}
		carry = min(longest, len(window))
		copy(buf, window[len(window)-carry:])
	}
}

// guardWalk reads the regular files of the lab machine's file systems that
// were modified at or after since, and every file under always regardless of
// time, and returns, for each needle, the files that hold it, and how many
// files were read. It leaves out /proc and /sys (the kernel's views, not
// files kept anywhere), /dev (devices; its one file system of files,
// /dev/shm, is walked), /mnt (the Windows drives and the system's own mounts)
// and /usr/lib/wsl (the Windows drivers, mounted from Windows).
func guardWalk(since time.Time, always []string, needles [][]byte) ([][]string, int) {
	skip := map[string]bool{"/proc": true, "/sys": true, "/dev": true, "/mnt": true, "/usr/lib/wsl": true}
	found := make([][]string, len(needles))
	read := 0
	for _, root := range []string{"/", "/dev/shm"} {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if root == "/" && skip[path] {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			kept := false
			for _, a := range always {
				if strings.HasPrefix(path, a+"/") {
					kept = true
				}
			}
			if !kept && info.ModTime().Before(since) {
				return nil
			}
			read++
			for i, holds := range guardHolds(path, needles) {
				if holds {
					found[i] = append(found[i], path)
				}
			}
			return nil
		})
	}
	return found, read
}

// guardPasswordFile is the path the client was told for its password file:
// PGPASSFILE in its environment, or the --defaults-file argument.
func guardPasswordFile(t *testing.T, pid int) string {
	t.Helper()
	environ, _ := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "environ"))
	for _, kv := range strings.Split(string(environ), "\x00") {
		if v, ok := strings.CutPrefix(kv, "PGPASSFILE="); ok {
			return v
		}
	}
	cmdline, _ := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
	for _, a := range strings.Split(string(cmdline), "\x00") {
		if v, ok := strings.CutPrefix(a, "--defaults-file="); ok {
			return v
		}
	}
	t.Fatalf("the client %d was told no password file", pid)
	return ""
}

// TestGuardNoFileHoldsThePasswordWhileTheClientRuns runs an import as a test
// account with a long random password and, while the client program runs
// (the file sleeps until the checks are done; the run is then stopped),
// checks that nothing holding the password is on any file system: the
// runner's directory is empty, no file modified since the run started holds
// the password, and neither does any file of the runner's directory or of
// the system's temporary directory, whatever its time (a file written there
// before, with the canary, shows those are read). The password file the
// client was told is a file in memory: its descriptor's link starts with
// /memfd:, and it holds the password.
func TestGuardNoFileHoldsThePasswordWhileTheClientRuns(t *testing.T) {
	env := transferLab(t)
	pg := newGuardPG(t, env)
	maria := newGuardMaria(t, env, "ALL PRIVILEGES")
	canary := "cdmtestcanary" + guardPassword()
	if err := os.WriteFile(filepath.Join(t.TempDir(), "canary"), []byte(canary), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		program string
		g       *guardAccount
		file    string
	}{
		{"psql", pg, "SELECT pg_sleep(120);\n"},
		{"mariadb", maria, "SELECT SLEEP(120);\n"},
	} {
		t.Run(c.program, func(t *testing.T) {
			cmd, _ := guardImport(t, c.g)
			dir := t.TempDir()
			since := time.Now()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := guardStart(ctx, cmd, dir, c.file)
			pid := guardChild(t, c.program, done)
			// Let the client sign in, so that it has read its password file.
			time.Sleep(time.Second)

			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
				t.Errorf("%s: the runner's directory holds %d entries (%v)", c.program, len(entries), err)
			}
			path := guardPasswordFile(t, pid)
			fd, ok := strings.CutPrefix(path, "/dev/fd/")
			if !ok {
				t.Errorf("%s: the password file is %s, not a descriptor", c.program, path)
			} else {
				link, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "fd", fd))
				if err != nil || !strings.HasPrefix(link, "/memfd:") {
					t.Errorf("%s: the password file's descriptor is %q (%v), not a file in memory", c.program, link, err)
				}
				content, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "fd", fd))
				if err != nil || !bytes.Contains(content, []byte(c.g.password)) {
					t.Errorf("%s: the descriptor does not hold the password (%v)", c.program, err)
				}
			}
			start := time.Now()
			found, read := guardWalk(since, []string{dir, filepath.Clean(os.TempDir())}, [][]byte{[]byte(c.g.password), []byte(canary)})
			t.Logf("%s: %d files read in %v", c.program, read, time.Since(start).Round(time.Millisecond))
			select {
			case r := <-done:
				t.Fatalf("%s: the program ended before the checks did: %v; log %q", c.program, r.err, r.log)
			default:
			}
			if len(found[0]) != 0 {
				t.Errorf("%s: files hold the password: %q", c.program, found[0])
			}
			if len(found[1]) == 0 {
				t.Errorf("%s: the canary of the temporary directory was not found: the walk proves nothing", c.program)
			}
			cancel()
			if r := <-done; !errors.Is(r.err, context.Canceled) {
				t.Errorf("%s: the stopped run ended %v; log %q", c.program, r.err, r.log)
			}
			if entries, _ := os.ReadDir(dir); len(entries) != 0 {
				t.Errorf("%s: the runner's directory holds %d entries after the run", c.program, len(entries))
			}
		})
	}
}
