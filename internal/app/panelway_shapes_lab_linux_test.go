//go:build linux

package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/control"
)

// The panel's own registration shapes, end to end over the real sockets, with
// accounts made as the panel makes a customer's:
//
//   - PostgreSQL: a role LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE
//     NOREPLICATION NOBYPASSRLS with a password, owning its database,
//     registered over the network to 127.0.0.1 at the cluster's port without
//     TLS;
//   - MariaDB: an account 'name'@'localhost' identified by a password, with no
//     method named, holding every right on its one database (the name's
//     underscores escaped, so that the grant names that database alone),
//     registered over the server's own socket, whose path is read from the
//     server (@@socket), never written here.
//
// Each registration lists the user's database. Through the HTTP socket, one
// statement runs in the listed database, and a console in another database of
// the same server is refused 403 database_not_listed. A MariaDB account that
// also holds a right on a database outside the list is answered 422
// database_not_listed, its rights ["schema"], and registers nothing. No
// server setting is changed; the accounts and databases are removed at the
// end, also when the test fails.
//
// PostgreSQL has no registration of its own for a right outside the list: a
// connection there is to one database, so the list is kept on every
// connection the sign-in makes, whatever the role may reach elsewhere.

const (
	shapeUser      = "cdmtest_shape"
	shapeWideUser  = "cdmtest_shapew"
	shapeDatabase  = "cdmtest_shape_a"
	shapeElsewhere = "cdmtest_shape_b"
)

// shapeCase is one registration of the shapes child, given to it as JSON.
type shapeCase struct {
	Name, Driver string
	Values       map[string]string
	Password     string
	Databases    []string
	// Refused, when set, is the registration's answer: status, code and
	// rights, as "422 database_not_listed [schema]".
	Refused string
	// Inside is a console's path in the list, where Statement runs and
	// answers Want; Outside is one in a database outside the list.
	Inside, Outside []string
	Statement, Want string
}

// escapedName is a database's name as a grant names that database alone: its
// underscores escaped ("GRANT", "Database Privileges": "_" and "%" are
// wildcards in a database name of a grant).
func escapedName(name string) string { return strings.ReplaceAll(name, "_", `\_`) }

func TestThePanelsRegistrationShapesEndToEnd(t *testing.T) {
	needRoot(t)
	env := lab(t)
	tool, pnl, _ := labAccounts(t)
	fx := newLabFixture(t, tool, pnl)
	httpSock, ctlSock := filepath.Join(fx.sock, "http.sock"), filepath.Join(fx.sock, "control.sock")

	postgres := func(database, statements string) string {
		t.Helper()
		cmd := exec.Command("runuser", "-u", "postgres", "--", "psql", "-X", "-qAt", "-v", "ON_ERROR_STOP=1",
			"-p", env["PG_PORT"], "-d", database)
		cmd.Stdin = strings.NewReader(statements)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("as the administrator: %v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	drop := func() {
		postgres("postgres", "DROP DATABASE IF EXISTS "+shapeDatabase+" WITH (FORCE);\n"+
			"DROP DATABASE IF EXISTS "+shapeElsewhere+" WITH (FORCE);\nDROP ROLE IF EXISTS "+shapeUser)
		asMariaDBAdmin(t, "DROP USER IF EXISTS '"+shapeUser+"'@'localhost', '"+shapeWideUser+"'@'localhost';\n"+
			"DROP DATABASE IF EXISTS "+shapeDatabase+";\nDROP DATABASE IF EXISTS "+shapeElsewhere)
	}
	drop()
	t.Cleanup(func() {
		drop()
		left := postgres("postgres", "SELECT count(*) FROM pg_roles WHERE rolname LIKE 'cdmtest_shape%'")
		left += " " + asMariaDBAdmin(t, "SELECT COUNT(*) FROM mysql.global_priv WHERE User LIKE 'cdmtest\\_shape%'")
		if left != "0 0" {
			t.Errorf("accounts left behind: %s", left)
		}
	})

	pgPassword, mariaPassword, widePassword := labPassword(t), labPassword(t), labPassword(t)
	postgres("postgres", "CREATE ROLE "+shapeUser+" LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD '"+pgPassword+"';\n"+
		"CREATE DATABASE "+shapeDatabase+" OWNER "+shapeUser+";\nCREATE DATABASE "+shapeElsewhere)
	asMariaDBAdmin(t, "CREATE DATABASE "+shapeDatabase+";\nCREATE DATABASE "+shapeElsewhere+";\n"+
		"CREATE USER '"+shapeUser+"'@'localhost' IDENTIFIED BY '"+mariaPassword+"';\n"+
		"GRANT ALL PRIVILEGES ON `"+escapedName(shapeDatabase)+"`.* TO '"+shapeUser+"'@'localhost';\n"+
		"CREATE USER '"+shapeWideUser+"'@'localhost' IDENTIFIED BY '"+widePassword+"';\n"+
		"GRANT ALL PRIVILEGES ON `"+escapedName(shapeDatabase)+"`.* TO '"+shapeWideUser+"'@'localhost';\n"+
		"GRANT ALL PRIVILEGES ON `"+escapedName(shapeElsewhere)+"`.* TO '"+shapeWideUser+"'@'localhost'")
	sock := mariaSocket(t)
	t.Logf("MariaDB %s, its socket as it says it: %s; the accounts' methods: %s", asMariaDBAdmin(t, "SELECT VERSION()"), sock,
		strings.ReplaceAll(asMariaDBAdmin(t, "SELECT CONCAT(User, ' ', JSON_VALUE(Priv, '$.plugin')) FROM mysql.global_priv WHERE User LIKE 'cdmtest\\_shape%' ORDER BY User"), "\n", ", "))
	t.Logf("PostgreSQL %s", postgres("postgres", "SHOW server_version"))

	mariaValues := func(user string) map[string]string {
		return map[string]string{"via": "socket", "socket": sock, "user": user}
	}
	cases := []shapeCase{
		{Name: "PostgreSQL", Driver: "postgresql", Password: pgPassword, Databases: []string{shapeDatabase},
			Values: map[string]string{"via": "network", "host": "127.0.0.1", "port": env["PG_PORT"], "tls": "off",
				"user": shapeUser, "database": shapeDatabase},
			Inside: []string{shapeDatabase, "public"}, Outside: []string{shapeElsewhere, "public"},
			Statement: "SELECT current_database()", Want: shapeDatabase},
		{Name: "MariaDB", Driver: "mariadb", Password: mariaPassword, Databases: []string{shapeDatabase},
			Values: mariaValues(shapeUser), Inside: []string{shapeDatabase}, Outside: []string{shapeElsewhere},
			Statement: "SELECT DATABASE()", Want: shapeDatabase},
		{Name: "MariaDB, a right outside the list", Driver: "mariadb", Password: widePassword, Databases: []string{shapeDatabase},
			Values: mariaValues(shapeWideUser), Refused: "422 database_not_listed [schema]"},
	}
	data, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}

	srv := startLabChild(t, fx.exe, []string{"CDM_PANEL_CHILD=serve", "CDM_PANEL_ALLOWED=" + acctPanel,
		"CDM_PANEL_HTTP=" + httpSock, "CDM_PANEL_CONTROL=" + ctlSock}, tool.cred())
	if got := srv.wait(60*time.Second, "READY", "REFUSED"); !strings.HasPrefix(got, "READY") {
		t.Fatalf("start: %s", got)
	}
	defer func() {
		_ = srv.cmd.Process.Signal(syscall.SIGTERM)
		_ = srv.end(60 * time.Second)
	}()
	// The cases, passwords among them, go to the panel's process in its
	// environment, never on its command line, and it prints none of them.
	child := startLabChild(t, fx.exe, []string{"CDM_PANEL_CHILD=shapes", "CDM_PANEL_HTTP=" + httpSock,
		"CDM_PANEL_CONTROL=" + ctlSock, "CDM_PANEL_SHAPES=" + string(data)}, pnl.cred())
	err = child.end(5 * time.Minute)
	for _, l := range child.out {
		if strings.HasPrefix(l, "SHAPE ") {
			t.Log(l)
		}
	}
	if err != nil || !strings.Contains(strings.Join(child.out, "\n"), "--- PASS: TestPanelLabChild") {
		t.Fatalf("the panel's side: %v %q %s", err, child.out, child.stderr)
	}
	for _, secret := range []string{pgPassword, mariaPassword, widePassword} {
		if strings.Contains(strings.Join(child.out, "\n")+child.stderr.String()+strings.Join(srv.out, "\n")+srv.stderr.String(), secret) {
			t.Fatal("a password appears in a process's output")
		}
	}
	// The ended sign-ins leave no session on either server.
	if !waitFor(10*time.Second, func() bool {
		return postgres("postgres", "SELECT count(*) FROM pg_stat_activity WHERE usename = '"+shapeUser+"'") == "0" &&
			asMariaDBAdmin(t, "SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE USER LIKE 'cdmtest\\_shape%'") == "0"
	}) {
		t.Fatal("the ended sign-ins left sessions on the servers")
	}
}

// childShapes is the panel: each case of CDM_PANEL_SHAPES registered over the
// control socket and, when it is taken, used through the HTTP socket and
// ended. It prints what each answered, and no password.
func childShapes(t *testing.T) {
	httpSock, ctlSock := os.Getenv("CDM_PANEL_HTTP"), os.Getenv("CDM_PANEL_CONTROL")
	var cases []shapeCase
	if err := json.Unmarshal([]byte(os.Getenv("CDM_PANEL_SHAPES")), &cases); err != nil || len(cases) == 0 {
		t.Fatalf("CDM_PANEL_SHAPES: %v", err)
	}
	ctl := unixClient(ctlSock)
	post := func(path string, body any) (int, []byte) {
		t.Helper()
		data, _ := json.Marshal(body)
		resp, err := ctl.Post("http://control"+path, "application/json", bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, raw
	}
	signins := func() any {
		t.Helper()
		_, raw := post(control.PathAbout, map[string]any{})
		var about map[string]any
		_ = json.Unmarshal(raw, &about)
		return about["signins"]
	}
	for _, c := range cases {
		binding := newBindingText(t)
		reg := panelRegistration(binding, "shape")
		reg["driver"], reg["values"], reg["databases"] = c.Driver, c.Values, c.Databases
		reg["secrets"] = map[string]string{"password": c.Password}
		status, raw := post(control.PathRegister, reg)
		var out struct {
			Connection string
			Error      struct {
				Code   string
				Rights []string
			}
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s: register: %d %s", c.Name, status, raw)
		}
		if c.Refused != "" {
			if got := fmt.Sprintf("%d %s %v", status, out.Error.Code, out.Error.Rights); got != c.Refused {
				t.Fatalf("%s: register: %s, want %s: %s", c.Name, got, c.Refused, raw)
			}
			if n := signins(); n != float64(0) {
				t.Fatalf("%s: a refused registration left %v sign-ins", c.Name, n)
			}
			fmt.Printf("SHAPE %s: registration answered %d %s\n", c.Name, status, raw)
			continue
		}
		if status != http.StatusCreated {
			t.Fatalf("%s: register: %d %s", c.Name, status, raw)
		}
		conn := "/api/v1/connections/" + out.Connection
		b := panelBrowser(t, httpSock, binding)
		var opened struct {
			Server struct{ User, Version string }
		}
		b.must("POST", conn+"/open", nil, http.StatusOK, &opened)
		if opened.Server.User != c.Values["user"] {
			t.Fatalf("%s: open: %+v", c.Name, opened)
		}
		console := b.console(out.Connection, c.Inside)
		got := summary(b.run(console, c.Statement))
		if got != "value "+c.Want {
			t.Fatalf("%s: %s in %v answered %s, want %s", c.Name, c.Statement, c.Inside, got, c.Want)
		}
		b.must("DELETE", console, nil, http.StatusNoContent, nil)
		status, raw = b.call("POST", conn+"/consoles", map[string]any{"path": c.Outside})
		var refused struct{ Error apiErr }
		_ = json.Unmarshal(raw, &refused)
		if status != http.StatusForbidden || refused.Error.Code != "database_not_listed" {
			t.Fatalf("%s: a console in %v: %d %s, want 403 database_not_listed", c.Name, c.Outside, status, raw)
		}
		if status, raw := post(control.PathEnd, map[string]any{"binding": binding}); status != http.StatusOK {
			t.Fatalf("%s: end: %d %s", c.Name, status, raw)
		}
		fmt.Printf("SHAPE %s: registered 201; signed in as %s; %s in %v: %s; a console in %v: %d %s; ended\n",
			c.Name, opened.Server.User, c.Statement, c.Inside, got, c.Outside, status, refused.Error.Code)
	}
	if n := signins(); n != float64(0) {
		t.Fatalf("sign-ins left: %v", n)
	}
}
