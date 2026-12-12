package mariadb

import (
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// The tests in this file prove on the lab's engine what the third independent
// review of 4 December 2026 found, and what was built after it.

// server is a private MariaDB server of the lab, started for one test: its
// own data directory under /tmp/<prefix>*, a socket in it and no
// network, the BLACKHOLE engine loaded, files allowed in one directory of it,
// packets of up to 1 GiB, and an account of its own with every right. It is
// stopped and removed when the test ends.
type server struct {
	dir, socket, files string
	session            engine.Session
	// admin and pw sign in as the server's administrator; openErr is why
	// the session could not be opened, on a server started with options.
	admin, pw string
	openErr   error
}

func privateServer(t *testing.T) server {
	t.Helper()
	return privateServerNamed(t, "cdmtest_fix3_")
}

// privateServerNamed starts a private server whose directory and account are
// named with prefix.
func privateServerNamed(t *testing.T, prefix string) server {
	t.Helper()
	return privateServerWith(t, prefix)
}

// privateServerWith starts a private server whose directory and account are
// named with prefix, with more options for the server. It is installed without
// the test database and the anonymous account's rights on it (--skip-test-db).
func privateServerWith(t *testing.T, prefix string, options ...string) server {
	t.Helper()
	return startPrivateServer(t, prefix, []string{"--skip-test-db"}, options...)
}

// privateServerAsInstalled starts a private server as the server's installer
// makes one by default: with the test database, and with the rights on test
// and test_% that its rows of mysql.db give the anonymous account
// ("mariadb-install-db": "As long as records in mysql.db for the anonymous
// user exists, each new user created will have the privileges for the test
// and test_% databases").
func privateServerAsInstalled(t *testing.T, prefix string) server {
	t.Helper()
	return startPrivateServer(t, prefix, nil)
}

// startPrivateServer starts a private server installed with the installer's
// arguments install, and the server's options.
func startPrivateServer(t *testing.T, prefix string, install []string, options ...string) server {
	t.Helper()
	lab(t)
	if _, err := os.Stat("/usr/sbin/mariadbd"); err != nil || os.Geteuid() != 0 {
		if os.Getenv("CDM_LAB_REQUIRED") != "" {
			t.Fatal("a private server needs root and /usr/sbin/mariadbd")
		}
		t.Skip("no private server outside the lab")
	}
	my, err := user.Lookup("mysql")
	if err != nil {
		t.Fatal(err)
	}
	uid, _ := strconv.Atoi(my.Uid)
	gid, _ := strconv.Atoi(my.Gid)
	dir, err := os.MkdirTemp("/tmp", prefix)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sv := server{dir: dir, socket: filepath.Join(dir, "sock"), files: filepath.Join(dir, "files")}
	for _, d := range []string{dir, sv.files} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(d, uid, gid); err != nil {
			t.Fatal(err)
		}
	}
	data := filepath.Join(dir, "data")
	if out, err := exec.Command("mariadb-install-db", append([]string{"--user=mysql", "--datadir=" + data,
		"--auth-root-authentication-method=socket"}, install...)...).CombinedOutput(); err != nil {
		t.Fatalf("mariadb-install-db: %v\n%s", err, out)
	}
	daemon := exec.Command("runuser", append([]string{"-u", "mysql", "--", "/usr/sbin/mariadbd", "--no-defaults",
		"--datadir=" + data, "--socket=" + sv.socket, "--skip-networking", "--pid-file=" + filepath.Join(dir, "pid"),
		"--plugin-load-add=ha_blackhole.so", "--secure-file-priv=" + sv.files, "--max-allowed-packet=1G",
		"--log-error=" + filepath.Join(dir, "err")}, options...)...)
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopServer(t, daemon, sv.socket, filepath.Join(dir, "pid")) })
	waitReady(t, dir, sv.socket)
	secret := make([]byte, 24)
	_, _ = rand.Read(secret)
	pw := hex.EncodeToString(secret)
	admin := prefix + "admin"
	sv.root(t, "CREATE USER "+admin+"@localhost IDENTIFIED BY '"+pw+"'",
		"GRANT ALL PRIVILEGES ON *.* TO "+admin+"@localhost WITH GRANT OPTION")
	sv.admin, sv.pw = admin, pw
	s, err := New().Open(context.Background(), engine.Target{Driver: ID, Values: map[string]string{
		fieldVia: viaSocket, fieldSocket: sv.socket, fieldUser: admin,
	}}, password(pw))
	if err != nil && len(options) > 0 {
		sv.openErr = err
		return sv
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	sv.session = s
	return sv
}

// root runs statements as the private server's root, through its own client,
// and returns what the last one printed.
func (sv server) root(t *testing.T, statements ...string) string {
	t.Helper()
	var out []byte
	for _, st := range statements {
		var err error
		out, err = rootRun(rootCallLimit, "mariadb", sv.socket, "-N", "-B", "-e", st)
		if err != nil {
			t.Fatalf("%s: %v\n%s", st, err, out)
		}
	}
	return strings.TrimSpace(string(out))
}

// splitOne splits a text that must be one statement.
func splitOne(t *testing.T, c engine.Console, text string) engine.Statement {
	t.Helper()
	st, err := c.Split(text)
	if err != nil || len(st) != 1 {
		t.Fatalf("%q splits into %+v %v", text, st, err)
	}
	return st[0]
}

// TestUnderLatin1TheReviewsInputsAsk proves the third review's C1 closed, on a
// private server. Under latin1 the server reads the byte A0 as white space, so
// the second byte of U+0120 ends a name this driver used to read whole: an
// ALTER that read as a change of comment made the table BLACKHOLE, a SELECT
// wrote a file, a GRANT made an account. Under latin1 each now asks, Run with
// the class the driver gave it before refuses it, and nothing changes; run as
// what it is, after the person's confirmation, each does what the reviewer
// showed, so the test proves something.
func TestUnderLatin1TheReviewsInputsAsk(t *testing.T) {
	sv := privateServer(t)
	execIn(t, sv.session, nil, "CREATE DATABASE cdmtest_fix3_c1 CHARACTER SET utf8mb4",
		"CREATE TABLE cdmtest_fix3_c1.t (id int PRIMARY KEY, n int) ENGINE=InnoDB",
		"INSERT INTO cdmtest_fix3_c1.t VALUES (1, 1), (2, 2), (3, 3)")
	c := openIn(t, sv.session, "cdmtest_fix3_c1")
	for _, text := range []string{"SET SESSION sql_mode = 'IGNORE_BAD_TABLE_OPTIONS,NO_AUTO_CREATE_USER'", "SET NAMES latin1"} {
		if _, _, err := outcomeOf(c, splitOne(t, c, text)); err != nil {
			t.Fatalf("%q: %v", text, err)
		}
	}
	outfile := filepath.Join(sv.files, "out1")
	state := func() string {
		_, fileErr := os.Stat(outfile)
		return sv.root(t, "SELECT CONCAT_WS(' ', (SELECT ENGINE FROM information_schema.TABLES WHERE TABLE_SCHEMA = 'cdmtest_fix3_c1' AND TABLE_NAME = 't'), "+
			"(SELECT COUNT(*) FROM cdmtest_fix3_c1.t), (SELECT COUNT(*) FROM mysql.user WHERE User LIKE 'cdmtest_fix3_u%'))") +
			" file:" + strconv.FormatBool(fileErr == nil)
	}
	const before = "InnoDB 3 0 file:false"
	if got := state(); got != before {
		t.Fatalf("the start is %q", got)
	}
	inputs := []struct {
		text  string
		was   engine.Effect
		after string
	}{
		{"ALTER TABLE t COMMENT='x' o=xĠENGINE=BLACKHOLE", engine.EffectStructure, "BLACKHOLE 0 0 file:false"},
		{"SELECT 1 xĠINTO OUTFILE '" + outfile + "'", engine.EffectRead, "BLACKHOLE 0 0 file:true"},
		{"GRANT SELECT ON cdmtest_fix3_c1.t TO cdmtest_fix3_uĠIDENTIFIED BY 'pw'", engine.EffectStructure, "BLACKHOLE 0 1 file:true"},
	}
	for _, in := range inputs {
		// Since the fifth review's H1 every GRANT asks under utf8mb4 too; the
		// class it was run with before stays the one refused below.
		utf8 := in.was
		if strings.HasPrefix(in.text, "GRANT") {
			utf8 = engine.EffectUnknown
		}
		if got := effectOf(in.text, modeOf("IGNORE_BAD_TABLE_OPTIONS,NO_AUTO_CREATE_USER").withCharset("utf8mb4")); got != utf8 {
			t.Fatalf("%q under utf8mb4 is %d, want %d", in.text, got, utf8)
		}
		st := splitOne(t, c, in.text)
		if st.Effect != engine.EffectUnknown {
			t.Errorf("under latin1 %q is classed %d: it would run without asking", in.text, st.Effect)
		}
		_, _, err := outcomeOf(c, engine.Statement{Text: in.text, Effect: in.was})
		if engine.CodeOf(err) != engine.CodeStatement {
			t.Errorf("%q run with its old class: %v, want code %q", in.text, err, engine.CodeStatement)
		}
	}
	if got := state(); got != before {
		t.Fatalf("after the refused runs the state is %q, want %q", got, before)
	}
	for _, in := range inputs {
		if _, _, err := outcomeOf(c, splitOne(t, c, in.text)); err != nil {
			t.Fatalf("%q run as what it is: %v", in.text, err)
		}
		if got := state(); got != in.after {
			t.Fatalf("run as what it is, %q left %q, want %q: the test proves nothing", in.text, got, in.after)
		}
	}
}

// TestOnlyUTF8IsRead records, on the lab's 11.8, how the server reads the
// bytes from 80 to FF under every character set of one byte, and every
// character up to U+FFFF (with a few beyond) under utf8mb4 and utf8mb3,
// against this driver's reading (withCharset). It changes nothing on the
// server: only settings of its own connections, which are closed afterwards.
func TestOnlyUTF8IsRead(t *testing.T) {
	env := lab(t)
	opened, err := New().Open(context.Background(), socket(env, env["USER"]), password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	s := opened.(*session)
	ctx := context.Background()
	// probe runs fn on a connection of its own, closed afterwards so that
	// the settings it changed reach no other work.
	probe := func(fn func(conn *sql.Conn)) {
		t.Helper()
		conn, err := s.db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			_ = conn.Close()
		}()
		fn(conn)
	}
	names := func(conn *sql.Conn, text string) ([]string, error) {
		rows, err := conn.QueryContext(ctx, text)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		return rows.Columns()
	}

	// The bytes a character set of one byte reads as white space: 'z' and
	// AS q, with the byte between, name the column q only then.
	single := []string{"dec8", "cp850", "hp8", "koi8r", "latin1", "latin2", "swe7", "ascii", "hebrew", "tis620",
		"koi8u", "greek", "cp1250", "latin5", "armscii8", "cp866", "keybcs2", "macce", "macroman", "cp852",
		"latin7", "cp1251", "cp1256", "cp1257", "binary", "geostd8"}
	var spaced []string
	probe(func(conn *sql.Conn) {
		for _, cs := range single {
			if _, err := conn.ExecContext(ctx, "SET NAMES "+cs); err != nil {
				t.Fatalf("SET NAMES %s: %v", cs, err)
			}
			var bytes []string
			for b := 0x80; b <= 0xff; b++ {
				got, err := names(conn, "SELECT 'z'"+string([]byte{byte(b)})+"AS q")
				if err == nil && len(got) == 1 && got[0] == "q" {
					bytes = append(bytes, fmt.Sprintf("%02X", b))
				}
			}
			if len(bytes) > 0 {
				spaced = append(spaced, cs+": "+strings.Join(bytes, " "))
			}
			if withCharsetReadable(cs) {
				t.Errorf("%s is read by this driver", cs)
			}
		}
	})
	t.Logf("bytes read as white space under a character set of one byte: %s", strings.Join(spaced, "; "))

	// Every character from U+0080 to U+FFFF (the surrogates left out), and
	// a few beyond: in a name, x<c>y. The server must name the column with
	// it whole, as this driver reads it, or refuse the text; and a character
	// must never stand for white space, which 'z'<c>AS q tells.
	var chars []rune
	for r := rune(0x80); r <= 0xffff; r++ {
		if r < 0xd800 || r > 0xdfff {
			chars = append(chars, r)
		}
	}
	chars = append(chars, 0x10000, 0x1f600, 0x10fffd, 0xe0001)
	m := modeOf("").withCharset("utf8mb4")
	for _, r := range chars {
		alias := "x" + string(r) + "y"
		tokens := whole("SELECT 1 AS "+alias, m)
		if len(tokens) != 4 || tokens[3].kind != tokWord || tokens[3].end-tokens[3].start != len(alias) {
			t.Errorf("this driver does not read %q as one name", alias)
		}
	}
	for _, set := range []struct{ name, setup string }{
		{"utf8mb4", "SET NAMES utf8mb4"},
		{"utf8mb3", "SET NAMES utf8mb3"},
		{"utf8mb4 with character_set_connection latin1", "SET NAMES utf8mb4, character_set_connection = latin1"},
	} {
		same, refused := 0, 0
		var differ, spaces []string
		probe(func(conn *sql.Conn) {
			if _, err := conn.ExecContext(ctx, set.setup); err != nil {
				t.Fatal(err)
			}
			one := func(r rune) {
				alias := "x" + string(r) + "y"
				got, err := names(conn, "SELECT 1 AS "+alias)
				switch {
				case err != nil:
					refused++
				case len(got) == 1 && got[0] == alias:
					same++
				default:
					differ = append(differ, fmt.Sprintf("U+%04X %q", r, got))
				}
				if got, err := names(conn, "SELECT 'z'"+string(r)+"AS q"); err == nil && len(got) == 1 && got[0] == "q" {
					spaces = append(spaces, fmt.Sprintf("U+%04X", r))
				}
			}
			const batch = 512
			for i := 0; i < len(chars); i += batch {
				part := chars[i:min(i+batch, len(chars))]
				var sel []string
				for _, r := range part {
					sel = append(sel, "1 AS x"+string(r)+"y")
				}
				got, err := names(conn, "SELECT "+strings.Join(sel, ", "))
				whole := err == nil && len(got) == len(part)
				for j, r := range part {
					if !whole || got[j] != "x"+string(r)+"y" {
						whole = false
						break
					}
				}
				if whole {
					same += len(part)
					// White space cannot hide in a batch the server read
					// as these names; the second form is asked for a
					// sample all the same.
					one(part[0])
					same--
					continue
				}
				for _, r := range part {
					one(r)
				}
			}
		})
		t.Logf("%s: %d characters name the column whole, %d are refused, %d are read otherwise %v, %d stand for white space %v",
			set.name, same, refused, len(differ), differ, len(spaces), spaces)
		if len(differ) > 0 || len(spaces) > 0 {
			t.Errorf("%s: the server reads characters otherwise than this driver", set.name)
		}
	}

	// A string with an introducer is read by the client's character set, not
	// the introducer's: under big5 the byte A9 would take the backslash
	// after it as its second byte and the text would be two columns; read by
	// utf8mb4 the backslash escapes the quote and the text is refused.
	probe(func(conn *sql.Conn) {
		if got, err := names(conn, `SELECT _big5'é\' AS a, 'b' AS q`); err == nil {
			t.Errorf("the introducer's character set cut the string: %v", got)
		}
	})
}

// withCharsetReadable reports whether the driver reads texts under a
// character set.
func withCharsetReadable(cs string) bool {
	return !modeOf("").withCharset(cs).opaque
}

// TestSetStatementAndTheServersOwnDatabase proves the third review's H2 closed,
// on a private server. SET STATEMENT sql_mode = ” FOR a GRANT made an account
// without a password where the connection's sql_mode forbids it; a grant on the
// server's own tables gives what no grant on data should. Each now asks, and
// run with its old class is refused.
func TestSetStatementAndTheServersOwnDatabase(t *testing.T) {
	sv := privateServer(t)
	execIn(t, sv.session, nil, "CREATE DATABASE cdmtest_fix3_h2", "CREATE TABLE cdmtest_fix3_h2.t (id int PRIMARY KEY)")
	c := openIn(t, sv.session, "cdmtest_fix3_h2")
	if _, _, err := outcomeOf(c, splitOne(t, c, "SET SESSION sql_mode = 'STRICT_TRANS_TABLES,NO_AUTO_CREATE_USER'")); err != nil {
		t.Fatal(err)
	}
	users := func() string {
		return sv.root(t, "SELECT CONCAT((SELECT COUNT(*) FROM mysql.user WHERE User = 'cdmtest_fix3_nopw'), ' ', "+
			"(SELECT COUNT(*) FROM mysql.tables_priv WHERE Db = 'mysql' AND User = 'cdmtest_fix3_other'))")
	}
	if got := users(); got != "0 0" {
		t.Fatalf("the start is %q", got)
	}
	execIn(t, sv.session, nil, "CREATE USER cdmtest_fix3_other@localhost")
	inputs := []struct {
		text  string
		was   engine.Effect
		after string
	}{
		{"SET STATEMENT sql_mode = '' FOR GRANT SELECT ON cdmtest_fix3_h2.t TO cdmtest_fix3_nopw", engine.EffectStructure, "1 0"},
		{"GRANT SELECT, UPDATE ON mysql.user TO cdmtest_fix3_other@localhost", engine.EffectStructure, "1 1"},
	}
	for _, in := range inputs {
		st := splitOne(t, c, in.text)
		if st.Effect != engine.EffectUnknown {
			t.Errorf("%q is classed %d: it would run without asking", in.text, st.Effect)
		}
		if _, _, err := outcomeOf(c, engine.Statement{Text: in.text, Effect: in.was}); engine.CodeOf(err) != engine.CodeStatement {
			t.Errorf("%q run with its old class: %v, want code %q", in.text, err, engine.CodeStatement)
		}
	}
	if got := users(); got != "0 0" {
		t.Fatalf("after the refused runs the state is %q", got)
	}
	for _, in := range inputs {
		if _, _, err := outcomeOf(c, splitOne(t, c, in.text)); err != nil {
			t.Fatalf("%q run as what it is: %v", in.text, err)
		}
		if got := users(); got != in.after {
			t.Fatalf("run as what it is, %q left %q, want %q: the test proves nothing", in.text, got, in.after)
		}
	}
	// A setting on the allow-list keeps the class.
	if st := splitOne(t, c, "SET STATEMENT max_statement_time = 5 FOR SELECT COUNT(*) FROM t"); st.Effect != engine.EffectRead {
		t.Errorf("SET STATEMENT max_statement_time FOR a read is %d", st.Effect)
	}
}

// TestStopNamesTheStatement is the third review's M1, as the reviewer ran it: a
// SLEEP(2) is listed, ends, and the same connection starts an UPDATE of an Aria
// table of 300,000 rows; stopping the ID listed for the SLEEP must not touch the
// UPDATE, which cannot be rolled back. It is not found, and every row is
// updated.
func TestStopNamesTheStatement(t *testing.T) {
	const db = "cdmtest_fix3_my_m1"
	s := throwaway(t, db)
	execIn(t, s, engine.Path{db}, "CREATE TABLE t (id int PRIMARY KEY, n int NOT NULL) ENGINE=Aria",
		"INSERT INTO t SELECT seq, 0 FROM seq_1_to_300000")
	c := openIn(t, s, db)
	ctx := context.Background()
	find := func(text string) string {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			list, err := s.Activity(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range list.Entries {
				if a.Own && strings.HasPrefix(a.Statement, text) {
					return a.ID
				}
			}
		}
		t.Fatalf("%q was never listed", text)
		return ""
	}
	done := make(chan error, 1)
	go func() { _, _, err := outcomeOf(c, splitOne(t, c, "SELECT SLEEP(2)")); done <- err }()
	old := find("SELECT SLEEP(2)")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	const update = "UPDATE t SET n = n + 1 WHERE id > 0"
	go func() { _, _, err := outcomeOf(c, splitOne(t, c, update)); done <- err }()
	now := find(update)
	err := s.Stop(ctx, old)
	select {
	case <-done:
		t.Fatal("the UPDATE had ended before the stop: the test proves nothing; make the table larger")
	default:
	}
	if engine.CodeOf(err) != engine.CodeNotFound {
		t.Errorf("stopping the SLEEP's ID %s while %s runs: %v, want code %q", old, now, err, engine.CodeNotFound)
	}
	if err := <-done; err != nil {
		t.Errorf("the UPDATE ended with %v", err)
	}
	if got := result(t, c, "SELECT COUNT(*) FROM t WHERE n = 1"); got[0][0] != "300000" {
		t.Errorf("%s rows were updated, want 300000", got[0][0])
	}
	for _, bad := range []string{"", "1", "1-", "-1", "01-2", "1-02", "1-2-3", "1 -2", "+1-2", "0-5", "18446744073709551616-1", strings.Repeat("1", 100)} {
		if err := s.Stop(ctx, bad); engine.CodeOf(err) != engine.CodeNotFound {
			t.Errorf("Stop(%q): %v", bad, err)
		}
	}
}

// TestTheServersLimitIsSetBeforeEveryStatement proves the third review's L3
// closed: after the person sets max_statement_time to 0, the console sets its
// own limit again before their next statement.
func TestTheServersLimitIsSetBeforeEveryStatement(t *testing.T) {
	const db = "cdmtest_fix3_my_l3"
	s := throwaway(t, db)
	c := openIn(t, s, db)
	if _, _, err := outcomeOf(c, splitOne(t, c, "SET SESSION max_statement_time = 0")); err != nil {
		t.Fatal(err)
	}
	want := (conformance.Limits.Timeout + 2*time.Second).Seconds()
	for range 2 {
		got := result(t, c, "SELECT @@SESSION.max_statement_time")
		if v, err := strconv.ParseFloat(got[0][0], 64); err != nil || v != want {
			t.Errorf("the statement after SET max_statement_time = 0 ran under %s, want %v", got[0][0], want)
		}
		if _, _, err := outcomeOf(c, splitOne(t, c, "SET max_statement_time = 0")); err != nil {
			t.Fatal(err)
		}
	}
}

// heap samples the heap in use while fn runs and returns how far it rose above
// what was in use before.
func heap(fn func()) uint64 {
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	base := ms.HeapAlloc
	var peak atomic.Uint64
	stop := make(chan struct{})
	sampled := make(chan struct{})
	go func() {
		defer close(sampled)
		var m runtime.MemStats
		for {
			runtime.ReadMemStats(&m)
			if m.HeapAlloc > peak.Load() {
				peak.Store(m.HeapAlloc)
			}
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Millisecond):
			}
		}
	}()
	fn()
	close(stop)
	<-sampled
	if p := peak.Load(); p > base {
		return p - base
	}
	return 0
}

// TestARowLargerThanTheBoundIsRefused proves the third review's L2 closed, on a
// private server that sends packets of up to 1 GiB: a row of 400 MB is refused
// with a clear error while the heap stays within the stated figure; the console
// says its connection is gone; a pooled connection that tripped is replaced; a
// row of 60 MiB passes; and the grid reads values of 200 MB in every column
// type that holds them, because the server cuts them.
func TestARowLargerThanTheBoundIsRefused(t *testing.T) {
	sv := privateServer(t)
	s := sv.session.(*session)
	ctx := context.Background()
	execIn(t, s, nil, "CREATE DATABASE cdmtest_fix3_l2")
	c := openIn(t, s, "cdmtest_fix3_l2")

	const statedMiB = 256
	var err error
	rose := heap(func() { _, _, err = outcomeOf(c, splitOne(t, c, "SELECT REPEAT('x', 400000000)")) })
	if err != errRowTooLarge {
		t.Fatalf("a row of 400 MB: %v, want the bound's error", err)
	}
	t.Logf("a row of 400 MB refused; the heap rose by %d MiB while it was read", rose>>20)
	if rose > statedMiB<<20 {
		t.Errorf("the heap rose by %d MiB, more than %d", rose>>20, statedMiB)
	}
	if _, _, err := outcomeOf(c, splitOne(t, c, "SELECT 1")); engine.CodeOf(err) != engine.CodeConnectionLost {
		t.Errorf("the console after the bound tripped: %v, want code %q", err, engine.CodeConnectionLost)
	}

	// A connection of the session's pool that trips is closed, and the
	// next piece of work has a new one.
	err = s.withConn(ctx, func(p *pinned) error {
		return p.each(ctx, "SELECT REPEAT('x', 100 * 1024 * 1024)", nil, ignoreRows)
	})
	if err != errRowTooLarge {
		t.Errorf("a pooled connection's row of 100 MiB: %v", err)
	}
	if _, err := s.List(ctx, nil, ""); err != nil {
		t.Errorf("the session after a pooled connection tripped: %v", err)
	}

	c2 := openIn(t, s, "cdmtest_fix3_l2")
	got, _, err := outcomeOf(c2, splitOne(t, c2, "SELECT REPEAT('x', 60 * 1024 * 1024)"))
	if err != nil || len(got) != 1 {
		t.Errorf("a row of 60 MiB: %v", err)
	}
	// Many rows, together far over the bound, each under it.
	if _, _, err := outcomeOf(c2, splitOne(t, c2, "SELECT REPEAT('x', 1024 * 1024) FROM seq_1_to_200")); err != nil {
		t.Errorf("200 rows of 1 MiB: %v", err)
	}
	// Inside a transaction a read is not stopped at the row limit: the rows
	// past it are read and dropped (drain), each under the bound.
	if _, _, err := outcomeOf(c2, splitOne(t, c2, "BEGIN")); err != nil {
		t.Fatal(err)
	}
	out, err := c2.Run(ctx, splitOne(t, c2, "SELECT REPEAT('x', 1024 * 1024) FROM seq_1_to_200"),
		engine.Limits{Timeout: 30 * time.Second, MaxRows: 10, MaxCellBytes: 4096})
	if err != nil {
		t.Fatal(err)
	}
	res, err := out.Next(ctx)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for res.Rows.Next(ctx) {
		n++
	}
	if err := res.Rows.Err(); err != nil || n != 10 || !res.Rows.More() {
		t.Errorf("10 of 200 rows of 1 MiB in a transaction: %d rows, %v", n, err)
	}
	_ = res.Rows.Close()
	if err := out.Close(); err != nil {
		t.Errorf("the 190 rows left, dropped: %v", err)
	}
	if _, _, err := outcomeOf(c2, splitOne(t, c2, "ROLLBACK")); err != nil {
		t.Errorf("the console after the rows were dropped: %v", err)
	}

	for _, typ := range []string{"LONGTEXT", "LONGBLOB", "JSON"} {
		value := "REPEAT('x', 200000000)"
		if typ == "JSON" {
			value = "CONCAT('\"', REPEAT('x', 200000000), '\"')"
		}
		// Aria: InnoDB would want a redo log ten times the value.
		execIn(t, s, engine.Path{"cdmtest_fix3_l2"}, "DROP TABLE IF EXISTS big",
			"CREATE TABLE big (id int PRIMARY KEY, v "+typ+") ENGINE=Aria", "INSERT INTO big VALUES (1, "+value+")")
		rows, err := s.Read(ctx, engine.ReadRequest{Relation: engine.Ref{Path: engine.Path{"cdmtest_fix3_l2"}, Kind: engine.KindTable, Name: "big"},
			Limits: conformance.Limits})
		if err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
		var v engine.Value
		for rows.Next(ctx) {
			v = rows.Row()[1]
		}
		if err := rows.Err(); err != nil {
			t.Errorf("the grid's read of a %s of 200 MB: %v", typ, err)
		}
		_ = rows.Close()
		if v.Size < 200000000 || len(v.Text) > conformance.Limits.MaxCellBytes {
			t.Errorf("%s: the cell is %d bytes of %d", typ, len(v.Text), v.Size)
		}
	}
}

// TestTheNewFormsRunAsClassed runs, on the lab's server, the forms the third fix
// round recognised (DROP PREPARE, EXPLAIN in its plain forms) and the forms it
// made ask (ANALYZE, EXPLAIN of a change), and checks the table stands after
// the recognised ones.
func TestTheNewFormsRunAsClassed(t *testing.T) {
	const db = "cdmtest_fix3_my_forms"
	s := throwaway(t, db)
	execIn(t, s, engine.Path{db}, "CREATE TABLE t (id int PRIMARY KEY, n int)", "INSERT INTO t VALUES (1, 1), (2, 2)")
	c := openIn(t, s, db)
	for _, f := range []struct {
		text  string
		class engine.Effect
	}{
		{"PREPARE p FROM 'SELECT 1'", engine.EffectUnknown},
		{"DROP PREPARE p", engine.EffectSession},
		{"EXPLAIN SELECT * FROM t", engine.EffectRead},
		{"EXPLAIN EXTENDED SELECT * FROM t WHERE id = 1", engine.EffectRead},
		{"EXPLAIN FORMAT=JSON SELECT * FROM t", engine.EffectRead},
		{"EXPLAIN t", engine.EffectRead},
		{"DESCRIBE t n", engine.EffectRead},
		{"EXPLAIN DELETE FROM t", engine.EffectUnknown},
		{"ANALYZE SELECT * FROM t", engine.EffectUnknown},
		{"ANALYZE FORMAT=JSON DELETE FROM t WHERE id = 2", engine.EffectUnknown},
	} {
		st := splitOne(t, c, f.text)
		if st.Effect != f.class {
			t.Errorf("%q is %d, want %d", f.text, st.Effect, f.class)
		}
		if _, _, err := outcomeOf(c, st); err != nil {
			t.Errorf("%q: %v", f.text, err)
		}
		if f.class != engine.EffectUnknown {
			if got := result(t, c, "SELECT COUNT(*) FROM t"); got[0][0] != "2" {
				t.Fatalf("after %q the table holds %s rows", f.text, got[0][0])
			}
		}
	}
	if got := result(t, c, "SELECT COUNT(*) FROM t"); got[0][0] != "1" {
		t.Errorf("ANALYZE of a DELETE left %s rows: it runs the statement, which is why it asks", got[0][0])
	}
}
