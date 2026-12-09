package mariadb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// nopwPort is the TCP port of the private server of these tests, on 127.0.0.1.
const nopwPort = 53371

// nopwServer is a private server under /tmp/cdmtest_nopw_* that listens on its
// socket and on 127.0.0.1 and writes every command it receives to its general
// log.
type nopwServer struct {
	server
	general string
	// before116 is true on a server before MariaDB 11.6, whose unix_socket
	// does not set @@external_user and ignores the name after AS
	// (externalUserTells).
	before116 bool
}

func throwawayPassword() string {
	secret := make([]byte, 16)
	_, _ = rand.Read(secret)
	return hex.EncodeToString(secret)
}

func nopwOptions(dir string) []string {
	return []string{"--skip-networking=0", "--bind-address=127.0.0.1", "--port=" + strconv.Itoa(nopwPort),
		"--general-log=1", "--general-log-file=" + filepath.Join(dir, "general"), "--log-output=FILE"}
}

func startNoPasswordServer(t *testing.T) *nopwServer {
	t.Helper()
	// The general log's file is named after the directory, which is made
	// inside privateServerWith: it is set once the server runs.
	sv := &nopwServer{server: privateServerWith(t, "cdmtest_nopw_", "--skip-networking=0",
		"--bind-address=127.0.0.1", "--port="+strconv.Itoa(nopwPort))}
	if sv.openErr != nil {
		t.Fatal(sv.openErr)
	}
	sv.general = filepath.Join(sv.dir, "general")
	sv.before116 = !versionAtLeast(t, sv.root(t, "SELECT VERSION()"), 11, 6)
	sv.root(t, "SET GLOBAL log_output = 'FILE'", "SET GLOBAL general_log_file = '"+sv.general+"'",
		"SET GLOBAL general_log = ON")
	// mariadb-install-db may make anonymous accounts; a sign-in by a name
	// no account has would reach them.
	for _, host := range strings.Fields(sv.root(t, "SELECT Host FROM mysql.user WHERE User = ''")) {
		sv.root(t, "DROP USER ''@'"+host+"'")
	}
	return sv
}

func (sv *nopwServer) socketAs(user string) engine.Target {
	return engine.Target{Driver: ID, Values: map[string]string{fieldVia: viaSocket, fieldSocket: sv.socket, fieldUser: user}}
}

func (sv *nopwServer) networkAs(user string) engine.Target {
	return engine.Target{Driver: ID, Values: map[string]string{
		fieldVia: viaNetwork, fieldHost: "127.0.0.1", fieldPort: strconv.Itoa(nopwPort), fieldTLS: tlsOff, fieldUser: user,
	}}
}

func (sv *nopwServer) mark(t *testing.T) int {
	t.Helper()
	b, err := os.ReadFile(sv.general)
	if err != nil {
		t.Fatal(err)
	}
	return len(b)
}

// A command in the general log: "<time>\t<id> <command>\t<argument>", the time
// written only when it changed.
var generalLine = regexp.MustCompile(`^(?:\d{6}\s+\d{1,2}:\d{2}:\d{2})?\s+(\d+) (\w+(?: \w+)?)\t(.*)$`)

// nothingRan fails the test unless at least one connection was made since
// mark, and every connection made since then received nothing but the
// driver's questions of how it was signed in (passwordChecked: the second one
// only on a server before 11.6, on its socket). It returns the Connect lines.
func (sv *nopwServer) nothingRan(t *testing.T, from int) []string {
	t.Helper()
	time.Sleep(300 * time.Millisecond)
	b, err := os.ReadFile(sv.general)
	if err != nil {
		t.Fatal(err)
	}
	var connects []string
	ids := map[string]bool{}
	lines := strings.Split(string(b[from:]), "\n")
	for _, line := range lines {
		if m := generalLine.FindStringSubmatch(line); m != nil && m[2] == "Connect" {
			ids[m[1]] = true
			connects = append(connects, m[3])
		}
	}
	if len(ids) == 0 {
		t.Fatalf("the server logged no connection:\n%s", b[from:])
	}
	for _, line := range lines {
		m := generalLine.FindStringSubmatch(line)
		if m == nil || !ids[m[1]] {
			continue
		}
		switch {
		case m[2] == "Connect", m[2] == "Quit":
		case m[2] == "Query" && m[3] == "SELECT @@external_user, CURRENT_USER()":
		case m[2] == "Query" && m[3] == "SHOW CREATE USER CURRENT_USER" && sv.before116:
		default:
			t.Errorf("connection %s received %s %q", m[1], m[2], m[3])
		}
	}
	return connects
}

// TestASignInWithoutAPasswordIsRefused proves, on a private server of the
// lab's MariaDB (11.8 on the first machine, 10.11 on the second), that a
// sign-in the server let through without checking the password is refused
// with CodeNoPasswordCheck (unix_socket, an anonymous account, a server started
// with skip-grant-tables), at Open and on every later connection, that nothing
// but the driver's questions ran on it (the server's general log), and that
// the methods that check the password (mysql_native_password, ed25519) sign
// in.
//
// Before 11.6, unix_socket ignores the name after AS: the system user (root,
// as the tests run) passes it only for an account of its own name, so the
// server itself refuses the accounts named otherwise where only unix_socket
// would let them in; and an account whose methods include unix_socket is
// refused on the socket even when its password was right, as the server does
// not say which method signed it in (identifiedByPasswords).
func TestASignInWithoutAPasswordIsRefused(t *testing.T) {
	sv := startNoPasswordServer(t)
	ctx := context.Background()
	d := New()
	pw := map[string]string{}
	for _, name := range []string{"native", "ed", "either", "rev", "anon", "switch"} {
		pw[name] = throwawayPassword()
	}
	sv.root(t,
		"INSTALL SONAME 'auth_ed25519'",
		"CREATE USER cdmtest_nopw_native@'%' IDENTIFIED BY '"+pw["native"]+"'",
		"CREATE USER cdmtest_nopw_ed@'%' IDENTIFIED VIA ed25519 USING PASSWORD('"+pw["ed"]+"')",
		"CREATE USER cdmtest_nopw_sock@'%' IDENTIFIED VIA unix_socket AS 'root'",
		"CREATE USER cdmtest_nopw_either@'%' IDENTIFIED VIA unix_socket AS 'root' OR mysql_native_password USING PASSWORD('"+pw["either"]+"')",
		"CREATE USER cdmtest_nopw_rev@'%' IDENTIFIED VIA mysql_native_password USING PASSWORD('"+pw["rev"]+"') OR unix_socket AS 'root'",
		"CREATE USER cdmtest_nopw_empty@'%'",
		"CREATE USER cdmtest_nopw_switch@'%' IDENTIFIED BY '"+pw["switch"]+"'",
		"GRANT PROCESS ON *.* TO cdmtest_nopw_switch@'%'",
	)
	t.Logf("accounts: %s", sv.root(t, "SELECT CONCAT(User, '@', Host, ' ', JSON_EXTRACT(Priv, '$.plugin'), ' ', "+
		"IFNULL(JSON_EXTRACT(Priv, '$.auth_or'), '')) FROM mysql.global_priv WHERE User LIKE 'cdmtest_nopw_%' OR User = 'root'"))

	const (
		allowed = iota
		refused
		wrongPassword
	)
	// on116 is the answer from 11.6, before116 the one before.
	by := func(on116, before116 int) int {
		if sv.before116 {
			return before116
		}
		return on116
	}
	for _, cs := range []struct {
		name   string
		target engine.Target
		pw     string
		want   int
	}{
		{"mysql_native_password on the socket", sv.socketAs("cdmtest_nopw_native"), pw["native"], allowed},
		{"mysql_native_password on 127.0.0.1", sv.networkAs("cdmtest_nopw_native"), pw["native"], allowed},
		{"ed25519 on the socket", sv.socketAs("cdmtest_nopw_ed"), pw["ed"], allowed},
		{"ed25519 on 127.0.0.1", sv.networkAs("cdmtest_nopw_ed"), pw["ed"], allowed},
		{"unix_socket on the socket", sv.socketAs("cdmtest_nopw_sock"), throwawayPassword(), by(refused, wrongPassword)},
		{"unix_socket on 127.0.0.1", sv.networkAs("cdmtest_nopw_sock"), throwawayPassword(), wrongPassword},
		{"root (mysql_native_password 'invalid' OR unix_socket) on the socket", sv.socketAs("root"), throwawayPassword(), refused},
		{"unix_socket OR mysql_native_password on the socket, the right password", sv.socketAs("cdmtest_nopw_either"), pw["either"], refused},
		{"unix_socket OR mysql_native_password on 127.0.0.1, the right password", sv.networkAs("cdmtest_nopw_either"), pw["either"], allowed},
		{"unix_socket OR mysql_native_password on 127.0.0.1, a wrong password", sv.networkAs("cdmtest_nopw_either"), throwawayPassword(), wrongPassword},
		{"mysql_native_password OR unix_socket on the socket, the right password", sv.socketAs("cdmtest_nopw_rev"), pw["rev"], by(allowed, refused)},
		{"mysql_native_password OR unix_socket on the socket, a wrong password", sv.socketAs("cdmtest_nopw_rev"), throwawayPassword(), by(refused, wrongPassword)},
		{"an account without a password, a password given", sv.socketAs("cdmtest_nopw_empty"), throwawayPassword(), wrongPassword},
	} {
		from := sv.mark(t)
		s, err := d.Open(ctx, cs.target, password(cs.pw))
		switch cs.want {
		case allowed:
			if err != nil {
				t.Errorf("%s: %v", cs.name, err)
				continue
			}
			t.Logf("%s: signed in as %s", cs.name, s.Server().User)
			_ = s.Close()
			continue
		case wrongPassword:
			if s != nil {
				_ = s.Close()
			}
			if engine.CodeOf(err) != engine.CodeSignIn {
				t.Errorf("%s: %v, want code %q", cs.name, err, engine.CodeSignIn)
			}
			t.Logf("%s: the server refused the sign-in; the driver answered %v", cs.name, err)
			continue
		}
		if s != nil {
			_ = s.Close()
			t.Errorf("%s: a session came back", cs.name)
		}
		if engine.CodeOf(err) != engine.CodeNoPasswordCheck {
			t.Errorf("%s: %v, want code %q", cs.name, err, engine.CodeNoPasswordCheck)
		}
		connects := sv.nothingRan(t, from)
		t.Logf("%s: the server let %q in; the driver answered %v", cs.name, connects, err)
	}

	t.Run("no password is refused before any connection", func(t *testing.T) {
		from := sv.mark(t)
		for _, secrets := range []engine.Secrets{password(""), {}, nil} {
			s, err := d.Open(ctx, sv.socketAs("cdmtest_nopw_empty"), secrets)
			if s != nil {
				_ = s.Close()
				t.Error("a session came back")
			}
			if engine.CodeOf(err) != engine.CodeNoPasswordCheck {
				t.Errorf("%v, want code %q", err, engine.CodeNoPasswordCheck)
			}
		}
		time.Sleep(300 * time.Millisecond)
		b, _ := os.ReadFile(sv.general)
		if strings.Contains(string(b[from:]), "Connect") {
			t.Errorf("a connection was made:\n%s", b[from:])
		}
	})

	t.Run("an anonymous account", func(t *testing.T) {
		sv.root(t, "CREATE USER ''@'localhost' IDENTIFIED BY '"+pw["anon"]+"'")
		defer sv.root(t, "DROP USER ''@'localhost'")
		from := sv.mark(t)
		s, err := d.Open(ctx, sv.socketAs("cdmtest_nopw_nobody"), password(pw["anon"]))
		if s != nil {
			_ = s.Close()
			t.Error("a session came back")
		}
		if engine.CodeOf(err) != engine.CodeNoPasswordCheck {
			t.Errorf("%v, want code %q", err, engine.CodeNoPasswordCheck)
		}
		t.Logf("the server let %q in as the anonymous account; the driver answered %v", sv.nothingRan(t, from), err)
	})

	t.Run("a new connection after the account changed is refused", func(t *testing.T) {
		s, err := d.Open(ctx, sv.socketAs("cdmtest_nopw_switch"), password(pw["switch"]))
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if _, err := s.Activity(ctx); err != nil {
			t.Fatal(err)
		}
		if sv.before116 {
			// The name after AS is ignored: the account keeps its
			// password and gains unix_socket, which it cannot pass.
			sv.root(t, "ALTER USER cdmtest_nopw_switch@'%' IDENTIFIED VIA mysql_native_password USING PASSWORD('"+
				pw["switch"]+"') OR unix_socket")
		} else {
			sv.root(t, "ALTER USER cdmtest_nopw_switch@'%' IDENTIFIED VIA unix_socket AS 'root'")
		}
		for _, id := range strings.Fields(sv.root(t, "SELECT ID FROM information_schema.PROCESSLIST WHERE USER = 'cdmtest_nopw_switch'")) {
			sv.root(t, "KILL CONNECTION "+id)
		}
		time.Sleep(300 * time.Millisecond)
		from := sv.mark(t)
		if _, err := s.Activity(ctx); engine.CodeOf(err) != engine.CodeNoPasswordCheck {
			t.Errorf("Activity: %v, want code %q", err, engine.CodeNoPasswordCheck)
		}
		if err := s.Stop(ctx, "1-1"); engine.CodeOf(err) != engine.CodeNoPasswordCheck {
			t.Errorf("Stop: %v, want code %q", err, engine.CodeNoPasswordCheck)
		}
		if c, err := s.Console(ctx, nil); engine.CodeOf(err) != engine.CodeNoPasswordCheck {
			if c != nil {
				_ = c.Close()
			}
			t.Errorf("a console: %v, want code %q", err, engine.CodeNoPasswordCheck)
		}
		if _, err := s.List(ctx, nil, ""); engine.CodeOf(err) != engine.CodeNoPasswordCheck {
			t.Errorf("List: %v, want code %q", err, engine.CodeNoPasswordCheck)
		}
		if connects := sv.nothingRan(t, from); len(connects) < 4 {
			t.Errorf("the server let %d connections in, want at least 4: %q", len(connects), connects)
		}
	})

	t.Run("a server started with skip-grant-tables", func(t *testing.T) {
		sv.restart(t, "--skip-grant-tables")
		for _, cs := range []struct {
			name, pw string
		}{{"the account's password", pw["native"]}, {"a wrong password", throwawayPassword()}} {
			from := sv.mark(t)
			s, err := d.Open(ctx, sv.socketAs("cdmtest_nopw_native"), password(cs.pw))
			if s != nil {
				_ = s.Close()
				t.Errorf("%s: a session came back", cs.name)
			}
			if engine.CodeOf(err) != engine.CodeNoPasswordCheck {
				t.Errorf("%s: %v, want code %q", cs.name, err, engine.CodeNoPasswordCheck)
			}
			t.Logf("%s: the server let %q in; the driver answered %v", cs.name, sv.nothingRan(t, from), err)
		}
	})
}

// restart stops the private server and starts it again on the same data, with
// the given options more. The server started here is stopped when the test
// ends, before privateServerWith's own clean-up runs.
func (sv *nopwServer) restart(t *testing.T, options ...string) {
	t.Helper()
	if out, err := exec.Command("mariadb-admin", "-S", sv.socket, "-u", "root", "shutdown").CombinedOutput(); err != nil {
		t.Fatalf("shutdown: %v\n%s", err, out)
	}
	pid := filepath.Join(sv.dir, "pid")
	for deadline := time.Now().Add(30 * time.Second); ; {
		if _, err := os.Stat(pid); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the private server did not stop")
		}
		time.Sleep(100 * time.Millisecond)
	}
	args := append([]string{"-u", "mysql", "--", "/usr/sbin/mariadbd", "--no-defaults",
		"--datadir=" + filepath.Join(sv.dir, "data"), "--socket=" + sv.socket, "--pid-file=" + pid,
		"--plugin-load-add=ha_blackhole.so", "--secure-file-priv=" + sv.files, "--max-allowed-packet=1G",
		"--log-error=" + filepath.Join(sv.dir, "err")}, nopwOptions(sv.dir)...)
	daemon := exec.Command("runuser", append(args, options...)...)
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = exec.Command("mariadb-admin", "-S", sv.socket, "-u", "root", "shutdown").Run()
		_ = daemon.Wait()
	})
	for deadline := time.Now().Add(30 * time.Second); ; {
		if exec.Command("mariadb", "-S", sv.socket, "-u", "root", "-e", "SELECT 1").Run() == nil {
			break
		}
		if time.Now().After(deadline) {
			log, _ := os.ReadFile(filepath.Join(sv.dir, "err"))
			t.Fatalf("the private server did not start again:\n%s", log)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// noPasswordLogins are the sign-ins the conformance suite must see refused:
// the lab's sign-in without a password, and the lab server's root through its
// socket, which the lab's system user (the tests run as root) reaches through
// unix_socket, as Debian's package sets the account up.
func noPasswordLogins(env map[string]string, login engine.Target) func(t *testing.T) []conformance.Login {
	return func(t *testing.T) []conformance.Login {
		return []conformance.Login{
			{Target: login, Secrets: password("")},
			{Target: login, Secrets: engine.Secrets{}},
			{Target: socket(env, "root"), Secrets: password(throwawayPassword())},
		}
	}
}

// TestTheSystemAccountsOwnAccountIsRefused proves, on a private server, that
// the database account of the system user the tests run as (root) is refused
// on the socket where unix_socket is one of its methods: alone, after a
// password that is right or wrong, and before it. Before 11.6 the server does
// not say which method signed the connection in, and the driver asks how the
// account is identified (identifiedByPasswords): every one is refused. From
// 11.6 @@external_user tells, and a password tried first and right signs in,
// as the password was checked. It proves too that an account of a password alone signs in over the
// socket and over 127.0.0.1, that unix_socket does not sign in over TCP, and
// it counts the statements a sign-in sends before the session's own: each one
// is time inside the panel's deadline of a registration.
func TestTheSystemAccountsOwnAccountIsRefused(t *testing.T) {
	sv := startNoPasswordServer(t)
	ctx := context.Background()
	d := New()
	original := sv.root(t, "SHOW CREATE USER root@localhost")
	if !strings.HasPrefix(original, "CREATE USER ") {
		t.Fatalf("root's account reads %q", original)
	}
	t.Logf("root's account: %s", hashes.ReplaceAllString(original, "'<hash>'"))
	t.Cleanup(func() { sv.root(t, "ALTER USER "+strings.TrimPrefix(original, "CREATE USER ")) })
	pw := throwawayPassword()

	for _, cs := range []struct {
		name, identified, pw string
		// allowed: from 11.6 a password tried first and right signs in,
		// as @@external_user tells that it, not unix_socket, did.
		allowed bool
	}{
		{"unix_socket alone", "VIA unix_socket", throwawayPassword(), false},
		{"a password OR unix_socket, the right password", "VIA mysql_native_password USING PASSWORD('" + pw + "') OR unix_socket", pw, !sv.before116},
		{"a password OR unix_socket, a wrong password", "VIA mysql_native_password USING PASSWORD('" + pw + "') OR unix_socket", throwawayPassword(), false},
		{"unix_socket OR a password, the right password", "VIA unix_socket OR mysql_native_password USING PASSWORD('" + pw + "')", pw, false},
		{"unix_socket OR a password, a wrong password", "VIA unix_socket OR mysql_native_password USING PASSWORD('" + pw + "')", throwawayPassword(), false},
	} {
		sv.root(t, "ALTER USER root@localhost IDENTIFIED "+cs.identified)
		from := sv.mark(t)
		s, err := d.Open(ctx, sv.socketAs("root"), password(cs.pw))
		if cs.allowed {
			if err != nil {
				t.Errorf("%s: %v", cs.name, err)
			} else {
				_ = s.Close()
				t.Logf("%s: signed in", cs.name)
			}
			continue
		}
		if s != nil {
			_ = s.Close()
			t.Errorf("%s: a session came back", cs.name)
		}
		if engine.CodeOf(err) != engine.CodeNoPasswordCheck {
			t.Errorf("%s: %v, want code %q", cs.name, err, engine.CodeNoPasswordCheck)
		}
		t.Logf("%s: the server let %q in; the driver answered %v", cs.name, sv.nothingRan(t, from), err)
	}

	t.Run("unix_socket does not sign in over TCP", func(t *testing.T) {
		sv.root(t, "CREATE USER root@'127.0.0.1' IDENTIFIED VIA unix_socket")
		defer sv.root(t, "DROP USER root@'127.0.0.1'")
		s, err := d.Open(ctx, sv.networkAs("root"), password(throwawayPassword()))
		if s != nil {
			_ = s.Close()
			t.Fatal("a session came back")
		}
		if engine.CodeOf(err) != engine.CodeSignIn {
			t.Errorf("%v, want code %q", err, engine.CodeSignIn)
		}
		t.Logf("the server answered %v", err)
	})

	t.Run("a password alone signs in, and the statements of a sign-in", func(t *testing.T) {
		sv.root(t, "CREATE USER cdmtest_nopw_plain@'%' IDENTIFIED BY '"+pw+"'")
		defer sv.root(t, "DROP USER cdmtest_nopw_plain@'%'")
		for _, target := range []engine.Target{sv.socketAs("cdmtest_nopw_plain"), sv.networkAs("cdmtest_nopw_plain")} {
			via := target.Values[fieldVia]
			from := sv.mark(t)
			s, err := d.Open(ctx, target, password(pw))
			if err != nil {
				t.Errorf("%s: %v", via, err)
				continue
			}
			_ = s.Close()
			checks := sv.signInStatements(t, from)
			want := []string{"SELECT @@external_user, CURRENT_USER()"}
			if via == viaSocket && sv.before116 {
				want = append(want, "SHOW CREATE USER CURRENT_USER")
			}
			want = append(want, "SELECT @@character_set_client, @@character_set_connection, @@character_set_results")
			if !slices.Equal(checks, want) {
				t.Errorf("%s: the sign-in sent %q, want %q", via, checks, want)
			}
			t.Logf("%s: the checks of a new connection sent %d statements: %q", via, len(checks), checks)
		}
	})
}

// hashes matches a password's hash in an account's statement.
var hashes = regexp.MustCompile(`'[*][0-9A-F]{40}'|'[A-Za-z0-9+/]{43}'`)

// signInStatements returns the statements the first connection made since
// mark received before the session's own (passwordChecked and charsets, which
// every new connection sends before the pool hands it out).
func (sv *nopwServer) signInStatements(t *testing.T, from int) []string {
	t.Helper()
	time.Sleep(300 * time.Millisecond)
	b, err := os.ReadFile(sv.general)
	if err != nil {
		t.Fatal(err)
	}
	first := ""
	var statements []string
	for _, line := range strings.Split(string(b[from:]), "\n") {
		m := generalLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if first == "" && m[2] == "Connect" {
			first = m[1]
		}
		if m[1] != first || m[2] != "Query" {
			continue
		}
		statements = append(statements, m[3])
		if strings.HasPrefix(m[3], "SELECT @@character_set_client") {
			break
		}
	}
	return statements
}
