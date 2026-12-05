package mariadb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
// driver's question of how it was signed in. It returns the Connect lines.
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
		default:
			t.Errorf("connection %s received %s %q", m[1], m[2], m[3])
		}
	}
	return connects
}

// TestASignInWithoutAPasswordIsRefused proves, on a private server of the
// lab's MariaDB 11.8, that a sign-in the server let through without checking
// the password is refused with CodeNoPasswordCheck (unix_socket, an anonymous
// account, a server started with skip-grant-tables), at Open and on every later
// connection, that nothing but the driver's question ran on it (the server's
// general log), and that the methods that check the password
// (mysql_native_password, ed25519) sign in.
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
		{"unix_socket on the socket", sv.socketAs("cdmtest_nopw_sock"), throwawayPassword(), refused},
		{"unix_socket on 127.0.0.1", sv.networkAs("cdmtest_nopw_sock"), throwawayPassword(), wrongPassword},
		{"root (mysql_native_password 'invalid' OR unix_socket) on the socket", sv.socketAs("root"), throwawayPassword(), refused},
		{"unix_socket OR mysql_native_password on the socket, the right password", sv.socketAs("cdmtest_nopw_either"), pw["either"], refused},
		{"unix_socket OR mysql_native_password on 127.0.0.1, the right password", sv.networkAs("cdmtest_nopw_either"), pw["either"], allowed},
		{"unix_socket OR mysql_native_password on 127.0.0.1, a wrong password", sv.networkAs("cdmtest_nopw_either"), throwawayPassword(), wrongPassword},
		{"mysql_native_password OR unix_socket on the socket, the right password", sv.socketAs("cdmtest_nopw_rev"), pw["rev"], allowed},
		{"mysql_native_password OR unix_socket on the socket, a wrong password", sv.socketAs("cdmtest_nopw_rev"), throwawayPassword(), refused},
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
		sv.root(t, "ALTER USER cdmtest_nopw_switch@'%' IDENTIFIED VIA unix_socket AS 'root'")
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
