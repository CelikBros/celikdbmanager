package drivers_test

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/transfer"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/drivers"
	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// These tests run export and import end to end against the lab's engines,
// with their real client programs, through the core's job manager and its
// local runner (lab/conformance.sh runs them inside the lab machine).

func transferLab(t *testing.T) map[string]string {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the lab's client programs run on Linux")
	}
	env := make(map[string]string)
	for _, key := range []string{"PG_HOST", "PG_PORT", "MARIADB_HOST", "MARIADB_PORT", "MARIADB_SOCKET", "USER", "PASSWORD"} {
		env[key] = os.Getenv("CDM_LAB_" + key)
		if env[key] == "" {
			if os.Getenv("CDM_LAB_REQUIRED") != "" {
				t.Fatalf("CDM_LAB_%s is not set", key)
			}
			t.Skip("no lab engine: run lab/conformance.sh")
		}
	}
	return env
}

type login struct {
	target  engine.Target
	secrets engine.Secrets
}

func secretOf(password string) engine.Secrets {
	return engine.Secrets{"password": engine.NewSecret(password)}
}

// The logins of the tests, by connection.
func logins(env map[string]string) map[string]login {
	return map[string]login{
		"maria": {engine.Target{Driver: "mariadb", Values: map[string]string{
			"via": "socket", "socket": env["MARIADB_SOCKET"], "user": env["USER"]}}, secretOf(env["PASSWORD"])},
		"maria-tls": {engine.Target{Driver: "mariadb", Values: map[string]string{
			"via": "network", "host": env["MARIADB_HOST"], "port": env["MARIADB_PORT"], "tls": "encrypt", "user": env["USER"]}},
			secretOf(env["PASSWORD"])},
		"pg": {engine.Target{Driver: "postgresql", Values: map[string]string{
			"via": "network", "host": env["PG_HOST"], "port": env["PG_PORT"], "tls": "encrypt", "user": env["USER"],
			"database": "postgres"}}, secretOf(env["PASSWORD"])},
	}
}

// labAdmin runs statements as an engine's administrator on the lab machine
// (as guardAdmin does), with the client's character set named, so that names
// beyond ASCII reach the server as they are written.
func labAdmin(env map[string]string, engineID, statements string) error {
	var cmd *exec.Cmd
	if engineID == "postgresql" {
		cmd = exec.Command("runuser", "-u", "postgres", "--", "env", "PGCLIENTENCODING=UTF8",
			"psql", "-p", env["PG_PORT"], "-X", "-q", "-v", "ON_ERROR_STOP=1", "-f", "-")
	} else {
		cmd = exec.Command("mariadb", "-S", env["MARIADB_SOCKET"], "-u", "root", "--batch", "--default-character-set=utf8mb4")
	}
	cmd.Dir = "/"
	cmd.Stdin = strings.NewReader(statements)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("as the %s administrator: %v: %s", engineID, err, out)
	}
	return nil
}

func labAdminOK(t *testing.T, env map[string]string, engineID, statements string) {
	t.Helper()
	if err := labAdmin(env, engineID, statements); err != nil {
		t.Fatal(err)
	}
}

// grantPattern writes a MariaDB database name as a pattern of GRANT that
// matches it alone ("GRANT": "_" and "%" are wildcards, "\" their escape).
func grantPattern(db string) string {
	return strings.NewReplacer(`\`, `\\`, `_`, `\_`, `%`, `\%`).Replace(db)
}

// importer is an account whose rights are its databases' own, the only kind
// an import runs as: a PostgreSQL role with LOGIN alone that owns them, or a
// MariaDB user with every right on each of them by its own name. Its password
// reaches the server in the engine's stored form only.
type importer struct {
	env                      map[string]string
	engineID, user, password string
}

func newImporter(t *testing.T, env map[string]string, engineID string) *importer {
	t.Helper()
	i := &importer{env: env, engineID: engineID, user: "cdmtest_i_" + randomText(), password: guardPassword()}
	create, drop := "CREATE ROLE "+i.user+" LOGIN PASSWORD '"+scramVerifier(i.password)+"';\n", "DROP ROLE IF EXISTS "+i.user+";\n"
	if engineID != "postgresql" {
		create = "CREATE USER '" + i.user + "'@'%' IDENTIFIED VIA mysql_native_password USING '" + nativeHash(i.password) + "';\n"
		drop = "DROP USER IF EXISTS '" + i.user + "'@'%';\n"
	}
	labAdminOK(t, env, engineID, create)
	t.Cleanup(func() {
		if err := labAdmin(env, engineID, drop); err != nil {
			t.Error(err)
		}
	})
	return i
}

// database makes db anew for the importer, dropped at the test's end: on
// PostgreSQL owned by it, on MariaDB with every right on it given.
func (i *importer) database(t *testing.T, db string) {
	t.Helper()
	if i.engineID == "postgresql" {
		labAdminOK(t, i.env, i.engineID, "DROP DATABASE IF EXISTS "+pgQuote(db)+" WITH (FORCE);\nCREATE DATABASE "+pgQuote(db)+" OWNER "+i.user+";\n")
		t.Cleanup(func() {
			if err := labAdmin(i.env, i.engineID, "DROP DATABASE IF EXISTS "+pgQuote(db)+" WITH (FORCE);\n"); err != nil {
				t.Error(err)
			}
		})
		return
	}
	labAdminOK(t, i.env, i.engineID, "DROP DATABASE IF EXISTS "+mariaQuote(db)+";\nCREATE DATABASE "+mariaQuote(db)+" CHARACTER SET utf8mb4;\n")
	t.Cleanup(func() {
		if err := labAdmin(i.env, i.engineID, "DROP DATABASE IF EXISTS "+mariaQuote(db)+";\n"); err != nil {
			t.Error(err)
		}
	})
	i.grant(t, db)
}

// grant and revoke give and take every right on a MariaDB database.
func (i *importer) grant(t *testing.T, db string) {
	t.Helper()
	labAdminOK(t, i.env, i.engineID, "GRANT ALL PRIVILEGES ON "+mariaQuote(grantPattern(db))+".* TO '"+i.user+"'@'%';\n")
}

func (i *importer) revoke(t *testing.T, db string) {
	t.Helper()
	labAdminOK(t, i.env, i.engineID, "REVOKE ALL PRIVILEGES ON "+mariaQuote(grantPattern(db))+".* FROM '"+i.user+"'@'%';\n")
}

// login is the importer's login to the lab's engine: MariaDB over the socket
// or over TLS, PostgreSQL over TLS into its postgres database.
func (i *importer) login(tls bool) login {
	values := map[string]string{"via": "socket", "socket": i.env["MARIADB_SOCKET"], "user": i.user}
	switch {
	case i.engineID == "postgresql":
		values = map[string]string{"via": "network", "host": i.env["PG_HOST"], "port": i.env["PG_PORT"], "tls": "encrypt",
			"user": i.user, "database": "postgres"}
	case tls:
		values = map[string]string{"via": "network", "host": i.env["MARIADB_HOST"], "port": i.env["MARIADB_PORT"], "tls": "encrypt",
			"user": i.user}
	}
	return login{engine.Target{Driver: i.engineID, Values: values}, secretOf(i.password)}
}

// transferRig is a workspace with the lab's connections and a job manager.
type transferRig struct {
	t      *testing.T
	env    map[string]string
	reg    *engine.Registry
	logins map[string]login
	ws     *work.Workspace
	dir    string
	m      *transfer.Manager
}

// labRunner is the runner the lab tests start the client programs with. Where
// the test's own environment holds CDM_LAB_PG_BIN, a directory of one
// PostgreSQL version's programs (/usr/lib/postgresql/16/bin), the programs
// found there are started in place of those of the system's search path, so
// that a client the system's program wrapper does not pick on that machine
// (it picks the newest installed version, also against an older server) is
// run: psql 16, which a system that carries only 16 starts. Nothing of the lab
// is changed for it.
func labRunner(dir string) transfer.LocalRunner {
	bin := os.Getenv("CDM_LAB_PG_BIN")
	if bin == "" {
		return transfer.LocalRunner{Dir: dir}
	}
	return transfer.LocalRunner{Dir: dir, Look: func(program string) (string, error) {
		for _, d := range []string{bin, "/usr/local/bin", "/usr/bin", "/bin"} {
			path := filepath.Join(d, program)
			if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() && st.Mode().Perm()&0o111 != 0 {
				return path, nil
			}
		}
		return "", exec.ErrNotFound
	}}
}

func newTransferRig(t *testing.T, runner func(dir string) transfer.Runner, extra map[string]login) *transferRig {
	t.Helper()
	env := transferLab(t)
	reg, err := drivers.Registry()
	if err != nil {
		t.Fatal(err)
	}
	r := &transferRig{t: t, env: env, reg: reg, logins: logins(env), dir: t.TempDir()}
	for id, l := range extra {
		r.logins[id] = l
	}
	r.ws = work.New(work.Options{Registry: reg, Source: func(id string) (engine.Target, engine.Secrets, any, error) {
		l, ok := r.logins[id]
		if !ok {
			return engine.Target{}, nil, nil, errors.New("no such connection")
		}
		return l.target, l.secrets, nil, nil
	}})
	var run transfer.Runner = labRunner(r.dir)
	if runner != nil {
		run = runner(r.dir)
	}
	r.m = transfer.NewManager(r.dir, run, transfer.DefaultLimits, time.Now)
	t.Cleanup(func() {
		r.m.Close(10 * time.Second)
		_ = r.ws.Close()
	})
	return r
}

func (r *transferRig) open(conn string) transfer.Opener {
	return transfer.Opener{
		Start: func(ctx context.Context) (*work.Call, error) { return r.ws.Call(ctx, conn) },
		Work:  func(ctx context.Context) (*work.Call, error) { return r.ws.CallOpen(ctx, conn) },
	}
}

// session opens a session of its own for a connection, for fixtures and
// checks.
func (r *transferRig) session(conn string) engine.Session {
	r.t.Helper()
	l := r.logins[conn]
	d, ok := r.reg.Driver(l.target.Driver)
	if !ok {
		r.t.Fatalf("no driver %s", l.target.Driver)
	}
	s, err := d.Open(context.Background(), l.target, l.secrets)
	if err != nil {
		r.t.Fatalf("open %s: %v", conn, err)
	}
	r.t.Cleanup(func() { _ = s.Close() })
	return s
}

func execIn(t *testing.T, s engine.Session, scope engine.Path, statements ...string) {
	t.Helper()
	c, err := s.Console(context.Background(), scope)
	if err != nil {
		t.Fatalf("console in %q: %v", scope, err)
	}
	defer c.Close()
	conformance.Exec(t, c, statements...)
}

// value runs a statement that answers one value and returns it.
func value(t *testing.T, s engine.Session, scope engine.Path, text string) string {
	t.Helper()
	c, err := s.Console(context.Background(), scope)
	if err != nil {
		t.Fatalf("console in %q: %v", scope, err)
	}
	defer c.Close()
	st, err := c.Split(text)
	if err != nil || len(st) != 1 {
		t.Fatalf("split %q: %v", text, err)
	}
	limits := conformance.Limits
	limits.MaxCellBytes = 1 << 20
	out, err := c.Run(context.Background(), st[0], limits)
	if err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	defer out.Close()
	res, err := out.Next(context.Background())
	if err != nil || res.Rows == nil {
		t.Fatalf("%s: no rows: %v", text, err)
	}
	defer res.Rows.Close()
	if !res.Rows.Next(context.Background()) {
		t.Fatalf("%s: no row: %v", text, res.Rows.Err())
	}
	v := res.Rows.Row()[0]
	if v.Null {
		return "NULL"
	}
	return v.Text
}

// wait waits for a job to leave the working state.
func (r *transferRig) wait(id string, working transfer.State, limit time.Duration) transfer.Info {
	r.t.Helper()
	deadline := time.Now().Add(limit)
	for {
		info, err := r.m.Get(id)
		if err != nil {
			r.t.Fatal(err)
		}
		if info.State != working {
			return info
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("the job stays %s", working)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// export runs an export to its end and returns the file's bytes.
func (r *transferRig) export(conn string, req engine.ExportRequest, compress bool) []byte {
	r.t.Helper()
	info, err := r.m.Export(context.Background(), conn, r.open(conn), req, compress)
	if err != nil {
		r.t.Fatalf("export: %v", err)
	}
	info = r.wait(info.ID, transfer.StateRunning, 2*time.Minute)
	if info.State != transfer.StateDone {
		r.t.Fatalf("export of %q on %s ended %s: %+v; log %q", req.Database, conn, info.State, info.Failure, info.Log)
	}
	f, _, err := r.m.Download(info.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		r.t.Fatal(err)
	}
	r.noSecret(info)
	// A finished export keeps its file until it is deleted or its time
	// passes.
	_ = f.Close()
	if err := r.m.Delete(info.ID); err != nil {
		r.t.Fatal(err)
	}
	return b
}

// upload makes an import job and sends it the file, and waits for the
// inspection.
func (r *transferRig) upload(conn string, db engine.Path, file io.Reader) transfer.Info {
	r.t.Helper()
	info, err := r.m.NewImport(context.Background(), conn, r.open(conn), engine.ImportRequest{Database: db})
	if err != nil {
		r.t.Fatalf("new import: %v", err)
	}
	if info, err = r.m.Upload(info.ID, file, r.open(conn)); err != nil {
		r.t.Fatalf("upload: %v", err)
	}
	return r.wait(info.ID, transfer.StateInspecting, 5*time.Minute)
}

// run runs a ready import to its end.
func (r *transferRig) run(info transfer.Info) transfer.Info {
	r.t.Helper()
	if info.State != transfer.StateReady {
		r.t.Fatalf("the import is %s, not ready: %+v %+v", info.State, info.Failure, info.Inspection)
	}
	info, err := r.m.Run(context.Background(), info.ID, info.Confirmation, r.open(info.Connection))
	if err != nil {
		r.t.Fatalf("run: %v", err)
	}
	info = r.wait(info.ID, transfer.StateRunning, 10*time.Minute)
	r.noSecret(info)
	return info
}

// noSecret checks that no password stands in what a job shows.
func (r *transferRig) noSecret(info transfer.Info) {
	r.t.Helper()
	shown := fmt.Sprintf("%+v %+v %q", info.Failure, info.Plan, info.Log)
	for _, l := range r.logins {
		if p := l.secrets["password"].Reveal(); p != "" && strings.Contains(shown, p) {
			r.t.Errorf("a password stands in the job: %s", shown)
		}
	}
}

// noFiles checks that the job's directory holds nothing.
func (r *transferRig) noFiles() {
	r.t.Helper()
	entries, err := os.ReadDir(r.dir)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, e := range entries {
		r.t.Errorf("left behind: %s", e.Name())
	}
}

func randomText() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// mariaQuote quotes a MariaDB name.
func mariaQuote(s string) string { return "`" + strings.ReplaceAll(s, "`", "``") + "`" }

// pgQuote quotes a PostgreSQL name.
func pgQuote(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// oddName is a name with quotes of every kind, a space and letters beyond
// ASCII; the test account may make databases whose names start with
// cdmtest_.
const oddName = "cdmtest_odd `q' \"ç x"

const oddTable = "t `x' \"ğ y"

func mariaFixture(t *testing.T, s engine.Session, db string) {
	t.Helper()
	execIn(t, s, nil, "DROP DATABASE IF EXISTS "+mariaQuote(db), "CREATE DATABASE "+mariaQuote(db)+" CHARACTER SET utf8mb4")
	tbl := mariaQuote(oddTable)
	execIn(t, s, engine.Path{db},
		"CREATE TABLE "+tbl+" (id int PRIMARY KEY, `c ``x'` varchar(100), b blob, j text) ENGINE=InnoDB",
		"INSERT INTO "+tbl+` VALUES (1, 'it''s \\ back "q" ç 😀', X'00FF0A27225C', 'line\nnext\r\n;--x'), (2, NULL, NULL, ''),`+
			` (3, '/*!50000 no */ # no -- no', X'', 'DELIMITER ;;')`,
		"CREATE VIEW v AS SELECT id, `c ``x'` FROM "+tbl,
		"CREATE TRIGGER tr BEFORE INSERT ON "+tbl+" FOR EACH ROW SET NEW.j = COALESCE(NEW.j, 'trigger')",
		"CREATE FUNCTION f(x int) RETURNS int DETERMINISTIC RETURN x * 2",
		"CREATE PROCEDURE p() SELECT COUNT(*) FROM "+tbl,
		"CREATE SEQUENCE s START WITH 40",
		"SELECT NEXTVAL(s)",
		"CREATE EVENT e ON SCHEDULE EVERY 1 DAY DISABLE DO DELETE FROM "+tbl+" WHERE id > 100",
	)
}

// mariaState is what the round trip must carry over: the events only when
// they were exported.
func mariaState(t *testing.T, s engine.Session, db string, events bool) string {
	tbl := mariaQuote(oddTable)
	q := func(text string) string { return value(t, s, engine.Path{db}, text) }
	return strings.Join([]string{
		q("SELECT GROUP_CONCAT(CONCAT_WS('|', id, IFNULL(`c ``x'`, 'N'), IFNULL(HEX(b), 'N'), IFNULL(HEX(j), 'N')) ORDER BY id SEPARATOR ';') FROM " + tbl),
		q("SELECT GROUP_CONCAT(id ORDER BY id) FROM v"),
		q("SELECT f(21)"),
		q("SELECT GROUP_CONCAT(CONCAT_WS(':', ROUTINE_TYPE, ROUTINE_NAME, DEFINER) ORDER BY ROUTINE_NAME) FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = DATABASE()"),
		q("SELECT GROUP_CONCAT(CONCAT_WS(':', TRIGGER_NAME, DEFINER)) FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = DATABASE()"),
		map[bool]string{true: q("SELECT GROUP_CONCAT(CONCAT_WS(':', EVENT_NAME, STATUS)) FROM information_schema.EVENTS WHERE EVENT_SCHEMA = DATABASE()")}[events],
		// The sequence's state, read without taking a value (a sequence is
		// read as a table: "CREATE SEQUENCE", "SELECT").
		q("SELECT CONCAT_WS(',', next_not_cached_value, start_value, increment, cache_size) FROM s"),
	}, "\n")
}

func pgFixture(t *testing.T, s engine.Session, db string) {
	t.Helper()
	execIn(t, s, nil, "DROP DATABASE IF EXISTS "+pgQuote(db)+" WITH (FORCE)", "CREATE DATABASE "+pgQuote(db))
	tbl := pgQuote(oddTable)
	execIn(t, s, engine.Path{db, "public"},
		"CREATE TABLE "+tbl+` (id int PRIMARY KEY, "c ""x'" text, b bytea, j jsonb)`,
		"INSERT INTO "+tbl+` VALUES (1, E'it''s \\ back "q" ç 😀\nline', '\x00ff0a27225c', '{"a": [1, "x;"]}'),`+
			` (2, NULL, NULL, NULL), (3, E'\\.\n\\copy', '\x', '"DELIMITER"')`,
		"CREATE VIEW v AS SELECT id FROM "+tbl,
		"CREATE SEQUENCE s START 40",
		"SELECT nextval('s')",
		"CREATE FUNCTION f(x int) RETURNS int LANGUAGE sql IMMUTABLE AS $$ SELECT x * 2 $$",
		"CREATE INDEX ON "+tbl+` ("c ""x'")`,
		"COMMENT ON TABLE "+tbl+" IS 'a ''comment'''",
	)
}

func pgState(t *testing.T, s engine.Session, db string) string {
	tbl := pgQuote(oddTable)
	q := func(text string) string { return value(t, s, engine.Path{db, "public"}, text) }
	return strings.Join([]string{
		q(`SELECT string_agg(concat_ws('|', id, coalesce("c ""x'", 'N'), coalesce(encode(b, 'hex'), 'N'), coalesce(j::text, 'N')), ';' ORDER BY id) FROM ` + tbl),
		q("SELECT string_agg(id::text, ',' ORDER BY id) FROM v"),
		q("SELECT f(21)::text"),
		q("SELECT last_value || ',' || is_called FROM s"),
		q("SELECT obj_description('public." + strings.ReplaceAll(tbl, "'", "''") + "'::regclass)"),
		q("SELECT count(*)::text FROM pg_indexes WHERE schemaname = 'public'"),
	}, "\n")
}

func TestTransferRoundTripsIntoAFreshDatabase(t *testing.T) {
	// Each subtest has a rig of its own: the rig's checks stop the test
	// they were given.
	t.Run("mariadb", func(t *testing.T) {
		// The import runs as an account with the database's own rights
		// alone, and the dump's definitions name their definer, which must be
		// the importing account: the same account makes the source, exports
		// it while it holds the source's rights, and imports each copy while
		// it holds the copy's alone. The lab's own account reads both.
		env := transferLab(t)
		imp := newImporter(t, env, "mariadb")
		r := newTransferRig(t, nil, map[string]login{"imp-maria": imp.login(false), "imp-maria-tls": imp.login(true)})
		s := r.session("maria")
		// mariadb-dump writes no events of a database whose name holds a
		// quote (see the driver's eventsDumpable): the name with every quote
		// goes without its events, and the export with them is refused; a
		// name with a backtick, a space and a letter beyond ASCII goes with
		// them.
		for n, c := range []struct {
			conn, name string
			events     bool
		}{{"imp-maria", oddName, false}, {"imp-maria-tls", "cdmtest_odd `q ç x", true}} {
			conn, src := c.conn, c.name+" a"
			imp.database(t, src)
			if c.conn == "imp-maria-tls" && mariaRefusedUnverified(t, r, conn, src) {
				continue
			}
			mariaFixture(t, r.session(conn), src)
			if !c.events {
				_, err := r.m.Export(context.Background(), conn, r.open(conn), engine.ExportRequest{Database: engine.Path{src},
					Content: engine.ContentBoth, Options: map[string]string{"events": "true"}}, false)
				if engine.CodeOf(err) != engine.CodeNotSupported {
					t.Errorf("%s: the events of %q exported: %v", conn, src, err)
				}
			}
			want := mariaState(t, s, src, c.events)
			var files [][]byte
			for _, compress := range []bool{false, true} {
				files = append(files, r.export(conn, engine.ExportRequest{Database: engine.Path{src}, Content: engine.ContentBoth,
					Options: map[string]string{"routines": "true", "events": strconv.FormatBool(c.events)}}, compress))
			}
			imp.revoke(t, src)
			for i, file := range files {
				compress := i == 1
				// A fresh database each time: one dropped under the
				// workspace's connection would end that connection.
				dst := fmt.Sprintf("%s b%d%d", c.name, n, i)
				imp.database(t, dst)
				info := r.upload(conn, engine.Path{dst}, strings.NewReader(string(file)))
				if info.Inspection == nil || len(info.Inspection.Refusals) != 0 {
					t.Fatalf("%s: the dump is refused: %+v", conn, info.Inspection)
				}
				if fmt.Sprint(info.Inspection.Blank) != "[1]" {
					t.Errorf("blank lines %v", info.Inspection.Blank)
				}
				// The trigger, the function and the procedure, and the
				// event when it was exported: the plan says the words on
				// code and asks as for a change the tool cannot class.
				code := int64(3)
				if c.events {
					code++
				}
				if info.Inspection.Code != code || info.Plan == nil || info.Plan.Code != "mariadb.transfer.code" || !info.Plan.Unknown {
					t.Errorf("%s: code %d, want %d; plan %+v", conn, info.Inspection.Code, code, info.Plan)
				}
				info = r.run(info)
				if info.State != transfer.StateDone {
					t.Fatalf("%s: import ended %s: %+v; log %q", conn, info.State, info.Failure, info.Log)
				}
				if got := mariaState(t, s, dst, c.events); got != want {
					t.Errorf("%s (compressed %v): the copy differs:\n%s\nwant\n%s", conn, compress, got, want)
				}
				imp.revoke(t, dst)
			}
		}
		r.noFiles()
	})
	t.Run("postgresql", func(t *testing.T) {
		// The import runs as a role with LOGIN alone that owns the copy; it
		// reads the copy, which is its own.
		env := transferLab(t)
		imp := newImporter(t, env, "postgresql")
		r := newTransferRig(t, nil, map[string]login{"imp-pg": imp.login(true)})
		s := r.session("pg")
		src := oddName + " a"
		pgFixture(t, s, src)
		t.Cleanup(func() { execIn(t, s, nil, "DROP DATABASE IF EXISTS "+pgQuote(src)+" WITH (FORCE)") })
		want := pgState(t, s, src)
		for i, compress := range []bool{false, true} {
			file := r.export("pg", engine.ExportRequest{Database: engine.Path{src}, Content: engine.ContentBoth}, compress)
			// A fresh database each time: one dropped with FORCE ends the
			// workspace's connection into it.
			dst := fmt.Sprintf("%s b%d", oddName, i)
			imp.database(t, dst)
			info := r.upload("imp-pg", engine.Path{dst}, strings.NewReader(string(file)))
			if info.Inspection == nil || len(info.Inspection.Refusals) != 0 {
				t.Fatalf("the dump is refused: %+v", info.Inspection)
			}
			if info.Inspection.Code != 1 || info.Plan == nil || info.Plan.Code != "postgresql.transfer.code" || !info.Plan.Unknown {
				t.Errorf("code %d, want the one function; plan %+v", info.Inspection.Code, info.Plan)
			}
			info = r.run(info)
			if info.State != transfer.StateDone {
				t.Fatalf("import ended %s: %+v; log %q", info.State, info.Failure, info.Log)
			}
			if got := pgState(t, r.session("imp-pg"), dst); got != want {
				t.Errorf("compressed %v: the copy differs:\n%s\nwant\n%s", compress, got, want)
			}
			// A role that owns another database is refused an import (the
			// driver's rights check): the copy is handed to the
			// administrator before the next one.
			labAdminOK(t, env, "postgresql", "ALTER DATABASE "+pgQuote(dst)+" OWNER TO postgres;\n")
		}
		r.noFiles()
	})
}

// children returns the processes this test started, with their command
// lines and environments.
func children() map[int][2]string {
	out := make(map[int][2]string)
	entries, _ := os.ReadDir("/proc")
	me := os.Getpid()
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
		if len(fields) < 2 || fields[1] != strconv.Itoa(me) {
			continue
		}
		cmdline, _ := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		environ, _ := os.ReadFile(filepath.Join("/proc", e.Name(), "environ"))
		out[pid] = [2]string{string(cmdline), string(environ)}
	}
	return out
}

// bigFile writes an import file of about size bytes: a table and its rows.
func bigFile(t *testing.T, dir string, size int) string {
	t.Helper()
	path := filepath.Join(dir, "big.sql")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := bufio.NewWriter(f)
	fmt.Fprintln(w, "CREATE TABLE big (id int PRIMARY KEY, v varchar(200));")
	row := strings.Repeat("x", 150)
	id := 0
	for written := 0; written < size; {
		var b strings.Builder
		b.WriteString("INSERT INTO big VALUES ")
		for i := range 1000 {
			if i > 0 {
				b.WriteByte(',')
			}
			id++
			fmt.Fprintf(&b, "(%d,'%s')", id, row)
		}
		b.WriteString(";\n")
		n, _ := w.WriteString(b.String())
		written += n
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// heapWatch samples the heap in use until stopped, and returns its peak.
func heapWatch() func() uint64 {
	var peak uint64
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		var ms runtime.MemStats
		for {
			runtime.ReadMemStats(&ms)
			if ms.HeapInuse > peak {
				peak = ms.HeapInuse
			}
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	return func() uint64 {
		close(stop)
		wg.Wait()
		return peak
	}
}

// TestALargeFileIsReadInBoundedMemoryAndCanBeStopped imports a file of 64 MiB
// into each engine to its end, measuring the program's heap, then again and
// stops it halfway; while the client runs, its command line and environment
// hold no password.
func TestALargeFileIsReadInBoundedMemoryAndCanBeStopped(t *testing.T) {
	const size = 64 << 20
	for _, c := range []struct {
		engine   string
		lab      string // the lab's own connection, which reads the count
		db       string
		count    string
		atomic   bool
		scopeFor func(db string) engine.Path
	}{
		{engine: "mariadb", lab: "maria", db: "cdmtest_big",
			count:    "SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'big'",
			scopeFor: func(db string) engine.Path { return engine.Path{db} }},
		{engine: "postgresql", lab: "pg", db: "cdmtest_big",
			count:    "SELECT count(*)::text FROM pg_tables WHERE tablename = 'big'",
			atomic:   true,
			scopeFor: func(db string) engine.Path { return engine.Path{db, "public"} }},
	} {
		t.Run(c.lab, func(t *testing.T) {
			// The import runs as an account with the database's own rights
			// alone (importer).
			imp := newImporter(t, transferLab(t), c.engine)
			const conn = "imp"
			r := newTransferRig(t, nil, map[string]login{conn: imp.login(true), "imp-tcp": imp.login(true)})
			s := r.session(c.lab)
			path := bigFile(t, t.TempDir(), size)
			imp.database(t, c.db)
			if c.engine == "mariadb" && mariaRefusedUnverified(t, r, "imp-tcp", c.db) {
				// An older client is taken over the socket.
				r.logins[conn] = imp.login(false)
			}
			runtime.GC()
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			base := ms.HeapInuse
			peak := heapWatch()
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			info := r.upload(conn, engine.Path{c.db}, f)
			_ = f.Close()
			inspected := time.Since(start)
			// The file's rows are in INSERT statements, which the PostgreSQL
			// driver does not count as rows (it counts the rows after a COPY).
			if info.Inspection == nil || info.Inspection.Statements < 400 || len(info.Inspection.Refusals) != 0 {
				t.Fatalf("inspection: %+v", info.Inspection)
			}
			info = r.run(info)
			top := peak()
			if info.State != transfer.StateDone {
				t.Fatalf("import ended %s: %+v; log %q", info.State, info.Failure, info.Log)
			}
			t.Logf("%s: %d MiB inspected in %v, imported in %v; heap %d MiB at the start, %d MiB at its peak",
				conn, size>>20, inspected.Round(time.Millisecond), info.Ended.Sub(info.Started).Round(time.Millisecond), base>>20, top>>20)
			if top > base+48<<20 {
				t.Errorf("the heap grew by %d MiB for a file of %d MiB", (top-base)>>20, size>>20)
			}

			// Again, stopped halfway.
			imp.database(t, c.db)
			f, err = os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			info = r.upload(conn, engine.Path{c.db}, f)
			_ = f.Close()
			if info.State != transfer.StateReady {
				t.Fatalf("not ready: %+v", info.Failure)
			}
			info, err = r.m.Run(context.Background(), info.ID, info.Confirmation, r.open(conn))
			if err != nil {
				t.Fatal(err)
			}
			var seen map[int][2]string
			deadline := time.Now().Add(time.Minute)
			for {
				cur, err := r.m.Get(info.ID)
				if err != nil {
					t.Fatal(err)
				}
				if cur.State != transfer.StateRunning {
					t.Fatalf("the import ended before it could be stopped: %s", cur.State)
				}
				if cur.Bytes > cur.Total/4 {
					seen = children()
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the import does not move")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if len(seen) == 0 {
				t.Errorf("no client program seen while the import ran")
			}
			password := r.logins[conn].secrets["password"].Reveal()
			for pid, p := range seen {
				if strings.Contains(p[0], password) || strings.Contains(p[1], password) {
					t.Errorf("process %d holds the password in its command line or environment", pid)
				}
				t.Logf("client: %s", strings.ReplaceAll(p[0], "\x00", " "))
			}
			if _, err := r.m.Cancel(info.ID); err != nil {
				t.Fatal(err)
			}
			info = r.wait(info.ID, transfer.StateRunning, time.Minute)
			if info.State != transfer.StateCancelled {
				t.Fatalf("stopped import is %s: %+v", info.State, info.Failure)
			}
			time.Sleep(200 * time.Millisecond)
			for pid := range seen {
				if _, err := os.Stat(filepath.Join("/proc", strconv.Itoa(pid))); err == nil {
					if st, _ := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat")); !strings.Contains(string(st), ") Z ") {
						t.Errorf("the client %d still runs after the stop", pid)
					}
				}
			}
			n := value(t, s, c.scopeFor(c.db), c.count)
			if c.atomic && n != "0" {
				t.Errorf("a stopped import into PostgreSQL kept its table")
			}
			if !c.atomic && n != "1" {
				t.Errorf("a stopped import into MariaDB kept nothing of what ran: %s", n)
			}
			r.noSecret(info)
			r.noFiles()
		})
	}
}

// TestAMissingOrOldClientIsSaid starts an export with a client that is not
// there, with one that is too old, and with one the system does not let start.
func TestAMissingOrOldClientIsSaid(t *testing.T) {
	transferLab(t)
	bin := t.TempDir()
	write := func(name, line string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\necho '"+line+"'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("mariadb-dump", "mariadb-dump from 10.11.6-MariaDB, client 10.19 for debian-linux-gnu (x86_64)")
	write("pg_dump", "pg_dump (PostgreSQL) 15.4 (Debian 15.4-1)")
	old := func(dir string) transfer.Runner {
		return transfer.LocalRunner{Dir: dir, Look: func(p string) (string, error) {
			if _, err := os.Stat(filepath.Join(bin, p)); err != nil {
				return "", exec.ErrNotFound
			}
			return filepath.Join(bin, p), nil
		}}
	}
	missing := func(dir string) transfer.Runner {
		return transfer.LocalRunner{Dir: dir, Look: func(string) (string, error) { return "", exec.ErrNotFound }}
	}
	// A client that is there but whose start the system refuses: a script
	// (mode 0755, as the runner's search takes it) whose interpreter has no
	// execute bit, so that execve(2) answers EACCES, as it answers for a
	// program under a service that lets nothing but the tool be executed.
	refused := t.TempDir()
	if err := os.WriteFile(filepath.Join(refused, "interpreter"), []byte("not a program\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"mariadb-dump", "pg_dump"} {
		if err := os.WriteFile(filepath.Join(refused, p), []byte("#!"+filepath.Join(refused, "interpreter")+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	blocked := func(dir string) transfer.Runner {
		return transfer.LocalRunner{Dir: dir, Look: func(p string) (string, error) { return filepath.Join(refused, p), nil }}
	}
	for _, c := range []struct {
		runner  func(string) transfer.Runner
		conn    string
		code    string
		found   string
		program string
	}{
		{old, "maria", transfer.CodeClientOld, "10.11.6", "mariadb-dump"},
		{old, "pg", transfer.CodeClientOld, "15.4", "pg_dump"},
		{missing, "maria", transfer.CodeClientMissing, "", "mariadb-dump"},
		{missing, "pg", transfer.CodeClientMissing, "", "pg_dump"},
		{blocked, "maria", transfer.CodeClientBlocked, "", "mariadb-dump"},
		{blocked, "pg", transfer.CodeClientBlocked, "", "pg_dump"},
	} {
		r := newTransferRig(t, c.runner, nil)
		db := engine.Path{"cdmtest_none"}
		if c.conn == "pg" {
			db = engine.Path{"postgres"}
		}
		_, err := r.m.Export(context.Background(), c.conn, r.open(c.conn), engine.ExportRequest{Database: db, Content: engine.ContentBoth}, false)
		f, ok := transfer.ClientFailure(err)
		if c.conn == "maria" && !ok && engine.CodeOf(err) == engine.CodeNotFound {
			// The database is looked for first; make it.
			s := r.session(c.conn)
			execIn(t, s, nil, "CREATE DATABASE IF NOT EXISTS cdmtest_none")
			t.Cleanup(func() { execIn(t, s, nil, "DROP DATABASE IF EXISTS cdmtest_none") })
			_, err = r.m.Export(context.Background(), c.conn, r.open(c.conn), engine.ExportRequest{Database: db, Content: engine.ContentBoth}, false)
			f, ok = transfer.ClientFailure(err)
		}
		// The driver's fix goes with a program that is missing or older,
		// never with one the system did not let start.
		if !ok || f.Code != c.code || f.Found != c.found || f.Program != c.program || (f.Fix == "") != (c.code == transfer.CodeClientBlocked) {
			t.Errorf("%s: %v: %+v", c.conn, err, f)
		}
		if ok && c.code == transfer.CodeClientOld && f.Least == "" {
			t.Errorf("%s: no least version", c.conn)
		}
		r.noFiles()
	}
}

// TestAPrivilegedUserIsRefused signs in as users whose rights reach beyond
// databases, and asks for an import.
func TestAPrivilegedUserIsRefused(t *testing.T) {
	env := transferLab(t)
	pw := randomText() + "Aa1!"
	user := "cdmtest_priv_" + randomText()
	root := func(args ...string) {
		t.Helper()
		if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %v: %s", args[:2], err, out)
		}
	}
	maria := func(statement string) { root("mariadb", "-S", env["MARIADB_SOCKET"], "-u", "root", "-e", statement) }
	pg := func(statement string) {
		root("runuser", "-u", "postgres", "--", "psql", "-p", env["PG_PORT"], "-v", "ON_ERROR_STOP=1", "-qAt", "-c", statement)
	}
	maria("CREATE USER '" + user + "'@'%' IDENTIFIED BY '" + pw + "'")
	t.Cleanup(func() { maria("DROP USER IF EXISTS '" + user + "'@'%'") })
	maria("GRANT ALL ON `cdmtest\\_%`.* TO '" + user + "'@'%'")
	maria("GRANT PROCESS ON *.* TO '" + user + "'@'%'")
	pg("CREATE ROLE " + user + " LOGIN CREATEROLE PASSWORD '" + pw + "'")
	t.Cleanup(func() { pg("DROP ROLE IF EXISTS " + user) })

	extra := map[string]login{
		"maria-priv": {engine.Target{Driver: "mariadb", Values: map[string]string{
			"via": "socket", "socket": env["MARIADB_SOCKET"], "user": user}}, secretOf(pw)},
		"pg-priv": {engine.Target{Driver: "postgresql", Values: map[string]string{
			"via": "network", "host": env["PG_HOST"], "port": env["PG_PORT"], "tls": "encrypt", "user": user,
			"database": "postgres"}}, secretOf(pw)},
	}
	r := newTransferRig(t, nil, extra)
	s := r.session("maria")
	execIn(t, s, nil, "DROP DATABASE IF EXISTS cdmtest_priv", "CREATE DATABASE cdmtest_priv")
	t.Cleanup(func() { execIn(t, s, nil, "DROP DATABASE IF EXISTS cdmtest_priv") })
	for conn, db := range map[string]string{"maria-priv": "cdmtest_priv", "pg-priv": "postgres"} {
		info := r.upload(conn, engine.Path{db}, strings.NewReader("CREATE TABLE marker (a int);\n"))
		if info.State != transfer.StateRefused || info.Failure == nil || info.Failure.Code != string(engine.CodePrivileged) {
			t.Errorf("%s: %s %+v", conn, info.State, info.Failure)
		}
		r.noSecret(info)
	}
	if n := value(t, s, engine.Path{"cdmtest_priv"}, "SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = 'cdmtest_priv'"); n != "0" {
		t.Errorf("something ran: %s tables", n)
	}
	r.noFiles()
}

// TestHostileFilesAreRefusedWithTheirLine sends files that would run a
// client command, reach the server's files or change rights, and checks
// that each is refused at its line and that nothing of it ran.
func TestHostileFilesAreRefusedWithTheirLine(t *testing.T) {
	r := newTransferRig(t, nil, nil)
	ms := r.session("maria")
	execIn(t, ms, nil, "DROP DATABASE IF EXISTS cdmtest_hostile", "CREATE DATABASE cdmtest_hostile")
	t.Cleanup(func() { execIn(t, ms, nil, "DROP DATABASE IF EXISTS cdmtest_hostile") })
	ps := r.session("pg")
	execIn(t, ps, nil, "DROP DATABASE IF EXISTS cdmtest_hostile WITH (FORCE)", "CREATE DATABASE cdmtest_hostile")
	t.Cleanup(func() { execIn(t, ps, nil, "DROP DATABASE IF EXISTS cdmtest_hostile WITH (FORCE)") })
	for _, c := range []struct {
		conn, text string
		line       int64
		rule       string
	}{
		{"maria", "CREATE TABLE marker (a int);\nSELECT 1;\n\\! touch /tmp/cdmtest_hostile\n", 2, engine.RefuseUnknown},
		{"maria", "CREATE TABLE marker (a int);\nINSERT INTO marker VALUES (1);\n\\! touch /tmp/cdmtest_hostile\n", 3, engine.RefuseClientCommand},
		{"maria", "CREATE TABLE marker (a int);\nDELIMITER ;\nINSERT INTO marker VALUES (1); system touch /tmp/cdmtest_hostile\n", 3, engine.RefuseClientCommand},
		{"maria", "CREATE TABLE marker (a int);\nSELECT LOAD_FILE('/etc/passwd') INTO OUTFILE '/tmp/cdmtest_hostile';\n", 2, engine.RefuseShellOrFiles},
		{"maria", "CREATE TABLE marker (a int);\n\nGRANT ALL ON *.* TO 'x'@'%';\n", 3, engine.RefuseRights},
		{"pg", "CREATE TABLE marker (a int);\n\\! touch /tmp/cdmtest_hostile\n", 2, engine.RefuseClientCommand},
		{"pg", "CREATE TABLE marker (a int);\nCOPY marker FROM PROGRAM 'touch /tmp/cdmtest_hostile';\n", 2, engine.RefuseShellOrFiles},
		{"pg", "CREATE TABLE marker (a int);\nSELECT :'x';\n", 2, engine.RefuseClientCommand},
	} {
		info := r.upload(c.conn, engine.Path{"cdmtest_hostile"}, strings.NewReader(c.text))
		if info.State != transfer.StateRefused || info.Inspection == nil || len(info.Inspection.Refusals) == 0 {
			t.Errorf("%q: %s %+v", c.text, info.State, info.Inspection)
			continue
		}
		if got := info.Inspection.Refusals[0]; got.Line != c.line || got.Rule != c.rule {
			t.Errorf("%q: refused at %d by %s, want %d by %s", c.text, got.Line, got.Rule, c.line, c.rule)
		}
	}
	if _, err := os.Stat("/tmp/cdmtest_hostile"); err == nil {
		t.Errorf("a hostile file ran a program")
		_ = os.Remove("/tmp/cdmtest_hostile")
	}
	if n := value(t, ms, engine.Path{"cdmtest_hostile"}, "SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = 'cdmtest_hostile'"); n != "0" {
		t.Errorf("something ran on MariaDB: %s tables", n)
	}
	if n := value(t, ps, engine.Path{"cdmtest_hostile", "public"}, "SELECT count(*)::text FROM pg_tables WHERE schemaname = 'public'"); n != "0" {
		t.Errorf("something ran on PostgreSQL: %s tables", n)
	}
	r.noFiles()
}

// TestAServerThatWouldReadTheFileOtherwiseIsRefused sets, for a moment, what
// makes the MariaDB server read a file otherwise than the inspection
// (statements run at each connection's start, a mode that changes quotes),
// and asks for an import. The server's own settings are put back.
func TestAServerThatWouldReadTheFileOtherwiseIsRefused(t *testing.T) {
	env := transferLab(t)
	asRoot := func(statement string) string {
		t.Helper()
		out, err := exec.Command("mariadb", "-S", env["MARIADB_SOCKET"], "-u", "root", "-N", "-B", "-e", statement).CombinedOutput()
		if err != nil {
			t.Fatalf("as root: %v: %s", err, out)
		}
		return strings.TrimRight(string(out), "\n")
	}
	// An account with the database's own rights alone, which an import runs
	// as.
	g := newGuardMaria(t, env, "ALL PRIVILEGES")
	tr := g.tr
	req := engine.ImportRequest{Database: engine.Path{g.db}, Nonce: "abc", TimeLimit: time.Minute}
	if _, err := tr.Import(context.Background(), req); err != nil {
		t.Fatalf("import refused on the lab's own settings: %v", err)
	}
	initConnect := asRoot("SELECT @@GLOBAL.init_connect")
	mode := asRoot("SELECT @@GLOBAL.sql_mode")
	for _, c := range []struct{ set, restore string }{
		{"SET GLOBAL init_connect = 'SET NAMES latin1'", "SET GLOBAL init_connect = '" + strings.ReplaceAll(initConnect, "'", "''") + "'"},
		{"SET GLOBAL sql_mode = CONCAT(@@GLOBAL.sql_mode, ',ANSI_QUOTES')", "SET GLOBAL sql_mode = '" + mode + "'"},
		{"SET GLOBAL sql_mode = CONCAT(@@GLOBAL.sql_mode, ',NO_BACKSLASH_ESCAPES')", "SET GLOBAL sql_mode = '" + mode + "'"},
	} {
		asRoot(c.set)
		_, err := tr.Import(context.Background(), req)
		asRoot(c.restore)
		if engine.CodeOf(err) != engine.CodeNotSupported {
			t.Errorf("%s: %v", c.set, err)
		}
	}
	if got := asRoot("SELECT @@GLOBAL.init_connect"); got != initConnect {
		t.Errorf("init_connect left as %q", got)
	}
	if got := asRoot("SELECT @@GLOBAL.sql_mode"); got != mode {
		t.Errorf("sql_mode left as %q", got)
	}
}

// mariaOlderClient says whether this machine's MariaDB client programs are
// of a release series older than 11.4, which the driver takes only over the
// local socket (its clientCheck). On the first lab machine (11.8) it is
// false; on the second (10.11) true.
func mariaOlderClient(t *testing.T) (string, bool) {
	t.Helper()
	out, err := exec.Command("mariadb-dump", "--version").CombinedOutput()
	if err != nil {
		t.Fatalf("mariadb-dump --version: %v %s", err, out)
	}
	m := regexp.MustCompile(`([0-9]+)\.([0-9]+)\.([0-9]+)-MariaDB`).FindStringSubmatch(string(out))
	if m == nil {
		t.Fatalf("mariadb-dump --version: %q", out)
	}
	var v [3]int
	for i := range v {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	return strings.Join(m[1:], "."), !(v[0] > 11 || v[0] == 11 && (v[1] > 4 || v[1] == 4 && v[2] >= 2))
}

// mariaRefusedUnverified says whether this machine's MariaDB client programs
// are of an older series (mariaOlderClient). Then, over TCP with TLS
// unverified, as conn is, an export and an import of database are refused
// with the version found and the words that say why, which is checked here,
// and the caller goes on over the socket, or skips what needs the programs
// over that connection.
func mariaRefusedUnverified(t *testing.T, r *transferRig, conn, database string) bool {
	t.Helper()
	found, older := mariaOlderClient(t)
	if !older {
		return false
	}
	_, err := r.m.Export(context.Background(), conn, r.open(conn), engine.ExportRequest{Database: engine.Path{database},
		Content: engine.ContentStructure}, false)
	var old *transfer.OldError
	if !errors.As(err, &old) || old.Found != found || old.Least != "11.4.2" || old.Series != "" ||
		old.Fix != "mariadb.transfer.fix_client_network" {
		t.Fatalf("the export with the client %s over TCP with TLS unverified: %v", found, err)
	}
	info := r.upload(conn, engine.Path{database}, strings.NewReader("CREATE TABLE cdmtest_refused (a int);\n"))
	if f := info.Failure; info.State != transfer.StateFailed || f == nil || f.Code != transfer.CodeClientOld || f.Found != found ||
		f.Fix != "mariadb.transfer.fix_client_network" {
		t.Fatalf("the import with the client %s over TCP with TLS unverified: %s %+v", found, info.State, info.Failure)
	}
	if err := r.m.Delete(info.ID); err != nil {
		t.Fatal(err)
	}
	t.Logf("the client programs %s are refused over TCP with TLS unverified, as they should be: %v", found, err)
	return true
}
