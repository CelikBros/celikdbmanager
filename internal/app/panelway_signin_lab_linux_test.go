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
// whose rights reach beyond its own databases (the drivers' rule, at
// registration). The lab's test user may make databases on PostgreSQL, so it
// is refused there; its plain user, which may not, signs in instead, into a
// database the cluster's administrator made for it, as the panel makes a
// customer's database. On MariaDB the lab's test user holds rights on its own
// databases only (the cdmtest_ ones) and signs in as it is.

// panelDatabase is the PostgreSQL database the administrator makes for the
// plain user; the engine case's scope names it.
const panelDatabase = "cdmtest_app"

// panelEngine is an engine case as the panel way signs in to it.
type panelEngine struct {
	engineCase
	password string
	// makes says whether the user makes and removes its database itself.
	makes bool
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
		p := panelEngine{engineCase: e, password: env["PASSWORD"], makes: true}
		if e.driver == "postgresql" {
			values := make(map[string]string, len(e.values))
			for k, v := range e.values {
				values[k] = v
			}
			values["user"] = plainUser()
			p.values, p.password, p.makes = values, env["PLAIN_PASSWORD"], false
		}
		out = append(out, p)
	}
	return out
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

// makePanelDatabase makes the plain user's PostgreSQL database, and removes it
// when the test ends, also when it fails.
func makePanelDatabase(t *testing.T, env map[string]string) {
	t.Helper()
	drop := func() { asPostgres(t, env, "DROP DATABASE IF EXISTS "+panelDatabase+" WITH (FORCE)") }
	drop()
	t.Cleanup(drop)
	asPostgres(t, env, "CREATE DATABASE "+panelDatabase+" OWNER "+plainUser())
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
	pw := make([]byte, 16)
	if _, err := rand.Read(pw); err != nil {
		t.Fatal(err)
	}
	password := "Lab-" + hex.EncodeToString(pw)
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
