//go:build linux

package app

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The panel way signs in as a customer's database user, and refuses a user
// whose rights reach beyond its own databases, or beyond the databases the
// registration lists (the drivers' rules, at registration). The lab's test
// user may make databases on PostgreSQL, so it is refused there; its plain
// user, which may not, signs in instead, into a database the cluster's
// administrator made for it, as the panel makes a customer's database. On
// MariaDB the lab's test user holds rights on every cdmtest_ database, more
// than a registration lists, so the panel way signs in as an account made as
// the panel makes a customer's: the name at localhost with a password, every
// right on its one database, the database made by the administrator, over the
// server's own socket.

// panelDatabase is the database the administrator makes for the panel way's
// user on each engine; the engine case's scope names it.
const panelDatabase = "cdmtest_app"

// panelMariaUser is the MariaDB account the panel way signs in as.
const panelMariaUser = "cdmtest_pmaria"

// The MariaDB account's password and the server's socket, as
// makePanelDatabase sets them for the test and the processes it starts.
const (
	envPanelMariaPassword = "CDM_LAB_PANEL_MARIADB_PASSWORD"
	envPanelMariaSocket   = "CDM_LAB_PANEL_MARIADB_SOCKET"
)

// panelEngine is an engine case as the panel way signs in to it.
type panelEngine struct {
	engineCase
	password string
}

func plainUser() string { return os.Getenv("CDM_LAB_PLAIN_USER") }

// panelEngines are the engine cases of the panel way.
func panelEngines(t *testing.T, env map[string]string) []panelEngine {
	t.Helper()
	if plainUser() == "" || env["PLAIN_PASSWORD"] == "" {
		t.Fatal("the lab's plain user is not in the environment")
	}
	var out []panelEngine
	for _, e := range engines(env) {
		p := panelEngine{engineCase: e}
		switch e.driver {
		case "postgresql":
			values := make(map[string]string, len(e.values))
			for k, v := range e.values {
				values[k] = v
			}
			values["user"] = plainUser()
			p.values, p.password = values, env["PLAIN_PASSWORD"]
		case "mariadb":
			p.values = map[string]string{"via": "socket", "socket": os.Getenv(envPanelMariaSocket), "user": panelMariaUser}
			p.password = os.Getenv(envPanelMariaPassword)
		}
		out = append(out, p)
	}
	return out
}

// labPassword is a new password for an account a test makes.
func labPassword(t *testing.T) string {
	t.Helper()
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return "Lab-" + hex.EncodeToString(b)
}

// asMariaDBAdmin runs statements on the lab's MariaDB server as its
// administrator, over the server's socket. The statements go on the client's
// standard input, so that a password in them is on no command line.
func asMariaDBAdmin(t *testing.T, statements string) string {
	t.Helper()
	cmd := exec.Command("mariadb", "--protocol=socket", "-N")
	cmd.Stdin = strings.NewReader(statements)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("as the administrator: %v: %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

// mariaSocket is the path of the server's own socket, as the server says it
// (@@socket, "Server System Variables").
func mariaSocket(t *testing.T) string {
	t.Helper()
	sock := asMariaDBAdmin(t, "SELECT @@socket")
	if !strings.HasPrefix(sock, "/") {
		t.Fatalf("the server's socket: %q", sock)
	}
	return sock
}

// asPostgres runs one statement on the lab's cluster as its administrator.
func asPostgres(t *testing.T, env map[string]string, statement string) {
	t.Helper()
	out, err := exec.Command("runuser", "-u", "postgres", "--", "psql", "-X", "-q", "-v", "ON_ERROR_STOP=1",
		"-p", env["PG_PORT"], "-d", "postgres", "-c", statement).CombinedOutput()
	if err != nil {
		t.Fatalf("as the administrator: %v: %s", err, out)
	}
}

// makePanelDatabase makes the plain user's PostgreSQL database, and on MariaDB
// the panel way's account and its database, as the panel makes them: the
// account 'name'@'localhost' identified by a password, with no method named,
// and every right on its database, the name's underscores escaped so that the
// grant names that database alone ("GRANT", "Database Privileges"). The
// password and the server's socket are set in the environment, which the
// processes the test starts inherit. All of it is removed when the test ends,
// also when it fails.
func makePanelDatabase(t *testing.T, env map[string]string) {
	t.Helper()
	drop := func() {
		asPostgres(t, env, "DROP DATABASE IF EXISTS "+panelDatabase+" WITH (FORCE)")
		asMariaDBAdmin(t, "DROP USER IF EXISTS '"+panelMariaUser+"'@'localhost'; DROP DATABASE IF EXISTS "+panelDatabase)
	}
	drop()
	t.Cleanup(drop)
	asPostgres(t, env, "CREATE DATABASE "+panelDatabase+" OWNER "+plainUser())
	password := labPassword(t)
	asMariaDBAdmin(t, "CREATE DATABASE "+panelDatabase+";\n"+
		"CREATE USER '"+panelMariaUser+"'@'localhost' IDENTIFIED BY '"+password+"';\n"+
		"GRANT ALL PRIVILEGES ON `"+escapedName(panelDatabase)+"`.* TO '"+panelMariaUser+"'@'localhost'")
	t.Setenv(envPanelMariaPassword, password)
	t.Setenv(envPanelMariaSocket, mariaSocket(t))
}

// A registration whose database user has no connection left, because another
// program of the same user holds the only one the server allows it, is
// answered 503 connection_limit over the real control socket, on both engines,
// and registers nothing; the other program's session is untouched. The limit
// is the user's own: PostgreSQL's CONNECTION LIMIT ("CREATE ROLE"), MariaDB's
// MAX_USER_CONNECTIONS ("CREATE USER", "Resource Limit Options").
func TestThePanelWaysRegistrationAtASpentLimitRegistersNothing(t *testing.T) {
	needRoot(t)
	env := lab(t)
	tool, pnl, _ := labAccounts(t)
	fx := newLabFixture(t, tool, pnl)
	httpSock, ctlSock := filepath.Join(fx.sock, "http.sock"), filepath.Join(fx.sock, "control.sock")
	const user = "cdmtest_plimit"
	password := labPassword(t)
	mariadb := func(statement string) string {
		t.Helper()
		out, err := exec.Command("mariadb", "--protocol=socket", "-N", "-e", statement).CombinedOutput()
		if err != nil {
			t.Fatalf("as the administrator: %v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	postgres := func(statement string) string {
		t.Helper()
		out, err := exec.Command("runuser", "-u", "postgres", "--", "psql", "-X", "-qAt", "-v", "ON_ERROR_STOP=1",
			"-p", env["PG_PORT"], "-d", "postgres", "-c", statement).CombinedOutput()
		if err != nil {
			t.Fatalf("as the administrator: %v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	drop := func() {
		postgres("SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = '" + user + "'")
		postgres("DROP ROLE IF EXISTS " + user)
		mariadb("DROP USER IF EXISTS '" + user + "'@'%'")
	}
	drop()
	t.Cleanup(drop)
	postgres("CREATE ROLE " + user + " LOGIN CONNECTION LIMIT 1 PASSWORD '" + password + "'")
	mariadb("CREATE USER '" + user + "'@'%' IDENTIFIED BY '" + password + "' WITH MAX_USER_CONNECTIONS 1")

	srv := startLabChild(t, fx.exe, []string{"CDM_PANEL_CHILD=serve", "CDM_PANEL_ALLOWED=" + acctPanel,
		"CDM_PANEL_HTTP=" + httpSock, "CDM_PANEL_CONTROL=" + ctlSock}, tool.cred())
	if got := srv.wait(60*time.Second, "READY", "REFUSED"); !strings.HasPrefix(got, "READY") {
		t.Fatalf("start: %s", got)
	}
	defer func() {
		_ = srv.cmd.Process.Signal(syscall.SIGTERM)
		_ = srv.end(60 * time.Second)
	}()

	for _, c := range []struct {
		name, driver string
		values       map[string]string
		// holder is the other program, holding the user's only connection.
		holder   *exec.Cmd
		sessions func() string
	}{
		{"PostgreSQL", "postgresql",
			map[string]string{"via": "network", "host": env["PG_HOST"], "port": env["PG_PORT"], "tls": "encrypt", "user": user, "database": "postgres"},
			exec.Command("psql", "-X", "-qAt", "-c", "SELECT pg_sleep(120)",
				"host="+env["PG_HOST"]+" port="+env["PG_PORT"]+" user="+user+" dbname=postgres sslmode=require"),
			func() string {
				return postgres("SELECT count(*) FROM pg_stat_activity WHERE usename = '" + user + "'")
			}},
		{"MariaDB", "mariadb",
			map[string]string{"via": "network", "host": env["MARIADB_HOST"], "port": env["MARIADB_PORT"], "tls": "encrypt", "user": user},
			exec.Command("mariadb", "--protocol=tcp", "-h", env["MARIADB_HOST"], "-P", env["MARIADB_PORT"], "-u", user,
				"--skip-ssl-verify-server-cert", "-N", "-e", "SELECT SLEEP(120)"),
			func() string {
				return mariadb("SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE USER = '" + user + "'")
			}},
	} {
		// The password goes to the other program in its environment, never
		// on its command line.
		c.holder.Env = append(os.Environ(), "PGPASSWORD="+password, "MYSQL_PWD="+password)
		var holderOut bytes.Buffer
		c.holder.Stdout, c.holder.Stderr = &holderOut, &holderOut
		if err := c.holder.Start(); err != nil {
			t.Fatal(err)
		}
		stopHolder := func() { _ = c.holder.Process.Kill(); _ = c.holder.Wait() }
		if !waitFor(30*time.Second, func() bool { return c.sessions() == "1" }) {
			stopHolder()
			t.Fatalf("%s: the other program holds no session: %s", c.name, holderOut.String())
		}
		reg := panelRegistration(newBindingText(t), "lab")
		reg["driver"], reg["values"], reg["secrets"] = c.driver, c.values, map[string]string{"password": password}
		data, _ := json.Marshal(reg)
		child := startLabChild(t, fx.exe, []string{"CDM_PANEL_CHILD=register", "CDM_PANEL_CONTROL=" + ctlSock,
			"CDM_PANEL_REGISTRATION=" + string(data)}, pnl.cred())
		registered := child.wait(2*time.Minute, "REGISTERED")
		signins := child.wait(time.Minute, "SIGNINS")
		_ = child.end(time.Minute)
		held := c.sessions()
		stopHolder()
		if registered != "REGISTERED 503 connection_limit" || signins != "SIGNINS 0" {
			t.Errorf("%s: %s, %s; want 503 connection_limit and no sign-in (%q %s)", c.name, registered, signins, child.out, child.stderr)
		}
		if held != "1" {
			t.Errorf("%s: the user's sessions while the other program held its one: %s", c.name, held)
		}
		t.Logf("%s: %s, %s", c.name, registered, signins)
	}
}
