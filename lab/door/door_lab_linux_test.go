//go:build linux

package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The door in front of the real program, in the lab, as a browser test starts
// them (start.sh), against the lab's engines: the screen files, a window
// entered and started, the screens' API through the door with the window's
// key and its set's cookie, the browser's binding header dropped, the Host
// checked, the window's clock and its panel user, a second window entered, the
// first ended by the door (its engine session closes, the second goes on),
// the second ended by a request for presence, and everything stopped and
// removed when the test closes start.sh's standard input. lab/door/check.sh
// runs it.

func labEnv(t *testing.T) map[string]string {
	t.Helper()
	env := map[string]string{}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(k, "CDM_LAB_") {
			env[strings.TrimPrefix(k, "CDM_LAB_")] = v
		}
	}
	if env["USER"] == "" || os.Getenv("CDM_DOOR_BIN") == "" || os.Getenv("CDM_DOOR_START") == "" {
		if os.Getenv("CDM_LAB_REQUIRED") == "1" {
			t.Fatal("the lab's settings, CDM_DOOR_BIN or CDM_DOOR_START are missing")
		}
		t.Skip("run by lab/door/check.sh inside the lab machine")
	}
	if os.Geteuid() != 0 {
		t.Fatal("needs root")
	}
	return env
}

// sessions counts a user's sessions on an engine, as the engine lists them
// (PostgreSQL's pg_stat_activity, MariaDB's PROCESSLIST).
func sessions(t *testing.T, env map[string]string, driver, user string) int {
	t.Helper()
	var cmd *exec.Cmd
	if driver == "postgresql" {
		cmd = exec.Command("runuser", "-u", "postgres", "--", "psql", "-X", "-p", env["PG_PORT"], "-qAt", "-c",
			"SELECT count(*) FROM pg_stat_activity WHERE usename = '"+user+"'")
	} else {
		cmd = exec.Command("mariadb", "--protocol=socket", "-N", "-e",
			"SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE USER = '"+user+"'")
	}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s sessions: %v", driver, err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("%s sessions: %q", driver, out)
	}
	return n
}

func eventually(d time.Duration, ok func() bool) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if ok() {
			return true
		}
		time.Sleep(200 * time.Millisecond)
	}
	return ok()
}

// labWindow is what a browser's window does, over the door's address: its
// set's cookie and its key (browser), and the screens' headers.
type labWindow struct {
	*browser
	origin string
}

func (b *labWindow) do(method, path string, header map[string]string) answer {
	b.t.Helper()
	h := map[string]string{}
	var body []byte
	if method != http.MethodGet {
		body = []byte("{}")
		h["Content-Type"] = "application/json"
		h["X-CDM-Request"] = "1"
		h["Origin"] = b.origin
	}
	for k, v := range header {
		h[k] = v
	}
	return b.browser.send(method, strings.TrimPrefix(path, "/"), h, body)
}

// labEnter is a new browser that enters a window and takes its key.
func labEnter(t *testing.T, base string) *labWindow {
	t.Helper()
	return &labWindow{browser: open(t, base), origin: strings.TrimSuffix(base, "/")}
}

func (b *labWindow) connection() (int, string) {
	a := b.do(http.MethodGet, "/api/v1/connections", nil)
	var list []struct{ ID string }
	_ = json.Unmarshal([]byte(a.body), &list)
	if a.status == http.StatusOK && len(list) == 1 {
		return a.status, list[0].ID
	}
	return a.status, ""
}

func (b *labWindow) open(id, user string) {
	b.t.Helper()
	a := b.do(http.MethodPost, "/api/v1/connections/"+id+"/open", nil)
	var opened struct{ Server struct{ User string } }
	_ = json.Unmarshal([]byte(a.body), &opened)
	if a.status != http.StatusOK || opened.Server.User != user {
		b.t.Fatalf("open: %d %.300s", a.status, a.body)
	}
}

// mariadbRoot runs statements as the lab's MariaDB root, over its socket, with
// the text on standard input (never on the command line), and returns what
// they print.
func mariadbRoot(t *testing.T, statements string) string {
	t.Helper()
	cmd := exec.Command("mariadb", "--protocol=socket", "-N")
	cmd.Stdin = strings.NewReader(statements)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("mariadb as root: %v %s", err, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

// doorPrefix begins the names of the MariaDB database and account the door's
// test makes for itself.
const doorPrefix = "cdmtest_door_"

// mariadbCustomer makes, on the lab's MariaDB, what a customer's account
// holds when the panel made it: a database, and an account whose one grant
// names that database with "_" and "%" escaped by a backslash ("GRANT",
// "Database Privileges": at that level "_" and "%" are wildcards, and a
// backslash makes them plain characters), with a password of the test's own.
// Both are removed when the test ends, also when it fails. It returns the
// account's name, which is the database's as well, and its password.
func mariadbCustomer(t *testing.T) (string, string) {
	t.Helper()
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	name := doorPrefix + hex.EncodeToString(b[:4])
	password := hex.EncodeToString(b[4:])
	account := "'" + name + "'@'%'"
	t.Cleanup(func() {
		mariadbRoot(t, "DROP USER IF EXISTS "+account+";\nDROP DATABASE IF EXISTS `"+name+"`;\n")
	})
	pattern := strings.NewReplacer(`_`, `\_`, `%`, `\%`).Replace(name)
	mariadbRoot(t, "CREATE DATABASE `"+name+"`;\n"+
		"CREATE USER "+account+" IDENTIFIED BY '"+password+"';\n"+
		"GRANT ALL PRIVILEGES ON `"+pattern+"`.* TO "+account+";\n")
	return name, password
}

// The program's panel way refuses a database user whose rights reach beyond
// the databases of its list: on PostgreSQL the lab's test user may make
// databases, so there the door signs in as the lab's plain user; on MariaDB
// the lab's test user's grant is a pattern (cdmtest\_%), which a sign-in bound
// to a list refuses, so there the door signs in as an account of the test's
// own (mariadbCustomer), whose one grant names one listed database, as the
// panel grants.
func TestTheDoorInFrontOfTheRealProgram(t *testing.T) {
	env := labEnv(t)
	t.Run("postgresql", func(t *testing.T) {
		doorFlow(t, env, "postgresql", map[string]string{"via": "network", "host": env["PG_HOST"], "port": env["PG_PORT"], "tls": "encrypt",
			"user": env["PLAIN_USER"], "database": "postgres"}, env["PLAIN_PASSWORD"], "postgres,two")
	})
	t.Run("mariadb", func(t *testing.T) {
		name, password := mariadbCustomer(t)
		doorFlow(t, env, "mariadb", map[string]string{"via": "socket", "socket": env["MARIADB_SOCKET"], "user": name}, password, name+",two")
	})
	for _, a := range []string{"cdmtest_dtool", "cdmtest_dpanel"} {
		if exec.Command("getent", "passwd", a).Run() == nil || exec.Command("getent", "group", a).Run() == nil {
			t.Errorf("the account %s is left behind", a)
		}
	}
	like := strings.ReplaceAll(doorPrefix, "_", `\_`) + "%"
	if left := mariadbRoot(t, "SELECT CONCAT((SELECT COUNT(*) FROM mysql.global_priv WHERE User LIKE '"+like+"'), ' ', "+
		"(SELECT COUNT(*) FROM information_schema.SCHEMATA WHERE SCHEMA_NAME LIKE '"+like+"'));\n"); left != "0 0" {
		t.Errorf("MariaDB accounts and databases of the test left behind: %s", left)
	}
}

func doorFlow(t *testing.T, env map[string]string, driver string, values map[string]string, password, databases string) {
	user := values["user"]
	if user == "" || password == "" {
		t.Fatal("no user or password for " + driver)
	}
	before := sessions(t, env, driver, user)
	valuesJSON, _ := json.Marshal(values)
	cmd := exec.Command("bash", os.Getenv("CDM_DOOR_START"), os.Getenv("CDM_DOOR_BIN"))
	cmd.Env = append(os.Environ(), "CDM_DOOR_DRIVER="+driver, "CDM_DOOR_VALUES="+string(valuesJSON),
		"CDM_DOOR_SECRET="+password, "CDM_DOOR_LISTEN=127.0.0.1:0", "CDM_DOOR_DATABASES="+databases)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			// Closing start.sh's input ends it; if it has not ended
			// within two minutes it is killed, and the test says so.
			_ = stdin.Close()
			exited := make(chan struct{})
			go func() { _ = cmd.Wait(); close(exited) }()
			select {
			case <-exited:
			case <-time.After(2 * time.Minute):
				_ = cmd.Process.Kill()
				t.Log("start.sh did not end within two minutes of its input closing, and was killed")
				select {
				case <-exited:
				case <-time.After(10 * time.Second):
				}
			}
		}
	})
	lines := make(chan string, 64)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	var out []string
	var base, hooks string
	timeout := time.After(time.Minute)
	for base == "" {
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatalf("start.sh ended: %q %s", out, stderr.String())
			}
			out = append(out, l)
			if m := readyLine.FindStringSubmatch(l); m != nil {
				base, hooks = m[1], m[2]
			}
		case <-timeout:
			t.Fatalf("no DOOR READY: %q %s", out, stderr.String())
		}
	}
	t.Logf("the browser opens %s", base)

	// The screen files, with the policy.
	page := do(t, http.MethodGet, base+"databases/anything", nil, nil)
	if page.status != http.StatusOK || !strings.Contains(page.body, "door check") {
		t.Fatalf("the screens: %d %q", page.status, page.body)
	}
	checkCommon(t, "the screens", page)
	// Without a window the program is not reached.
	if a := do(t, http.MethodGet, base+"api/v1/state", nil, nil); a.status != http.StatusUnauthorized || !a.marked() {
		t.Fatalf("the state without a window: %d", a.status)
	}

	b := labEnter(t, base)
	// The door's clock: the registered idle (1800) less 120 seconds.
	if m := clockOf(t, b.do(http.MethodGet, "/.celikpanel/state", nil)); m["idle_seconds_left"].(float64) < 1670 || m["idle_minutes"] != float64(28) ||
		m["panel_user"] != "panel-user" {
		t.Fatalf("the window's clock: %v", m)
	}
	// The program's state answer names the panel's sign-in and its databases.
	a := b.do(http.MethodGet, "/api/v1/state", nil)
	var st struct {
		SignedIn bool `json:"signed_in"`
		Panel    struct {
			Databases []string `json:"databases"`
		} `json:"panel"`
	}
	_ = json.Unmarshal([]byte(a.body), &st)
	if a.status != http.StatusOK || a.marked() || !st.SignedIn || strings.Join(st.Panel.Databases, ",") != databases {
		t.Fatalf("state: %d %s", a.status, a.body)
	}
	checkCommon(t, "the program's state", a)
	// A binding header the browser sends is dropped: let through beside the
	// door's (two headers) or instead of it, the program would answer 401.
	if a := b.do(http.MethodGet, "/api/v1/connections", map[string]string{"X-CDM-Binding": strings.Repeat("A", 43)}); a.status != http.StatusOK {
		t.Fatalf("connections with a forged binding header: %d %s", a.status, a.body)
	}
	// Another host is refused before the program.
	if a := b.do(http.MethodGet, "/api/v1/connections", map[string]string{"Host": "localhost" + b.origin[len("http://127.0.0.1"):]}); a.status != http.StatusMisdirectedRequest {
		t.Fatalf("a request for another host: %d", a.status)
	}
	_, id := b.connection()
	if id == "" {
		t.Fatal("no connection")
	}
	b.open(id, user)
	if n := sessions(t, env, driver, user); n <= before {
		t.Fatalf("no engine session after open: %d, before %d", n, before)
	}
	// Activity is the door's, and the program is touched: its answer, which
	// the door keeps, is a live sign-in with its idle limit restarted (the
	// registered 1800 seconds, less what passed since) and its life; presence
	// is refused (at the end, as it ends its window).
	if m := clockOf(t, b.do(http.MethodPost, "/.celikpanel/activity", nil)); m["idle_seconds_left"].(float64) < 1670 {
		t.Fatalf("activity: %v", m)
	}
	var touched []struct {
		Touches, Touched int
		Idle             int `json:"touch_idle"`
		Life             int `json:"touch_life"`
	}
	if a := do(t, http.MethodGet, hooks+"windows", hookHeaders, nil); a.status != http.StatusOK || json.Unmarshal([]byte(a.body), &touched) != nil || len(touched) != 1 {
		t.Fatalf("windows: %d %s", a.status, a.body)
	}
	if x := touched[0]; x.Touches != 1 || x.Touched != 1 || x.Idle < 1795 || x.Idle > 1800 || x.Life < 43000 || x.Life > 43200 {
		t.Fatalf("the program's answer to the touch: %+v", x)
	}

	// A second window, of another browser, is a sign-in of its own.
	b2 := labEnter(t, base)
	_, id2 := b2.connection()
	if id2 == "" || id2 == id {
		t.Fatalf("the second window's connection: %q", id2)
	}
	b2.open(id2, user)
	both := sessions(t, env, driver, user)

	// The door ends the first window: it is refused with the door's code, its
	// engine session closes, and the second window goes on.
	if a := do(t, http.MethodPost, hooks+"end?n=1&code=DBM_ENDED_REFUSED", hookHeaders, nil); a.status != http.StatusNoContent {
		t.Fatalf("end: %d %s", a.status, a.body)
	}
	if a := b.do(http.MethodGet, "/api/v1/connections", nil); a.status != http.StatusGone || !a.marked() || a.code() != "DBM_ENDED_REFUSED" {
		t.Fatalf("after the end: %d %s", a.status, a.body)
	}
	if !eventually(15*time.Second, func() bool { return sessions(t, env, driver, user) < both }) {
		t.Fatalf("the ended window's engine session is left: %d, with both %d", sessions(t, env, driver, user), both)
	}
	if n := sessions(t, env, driver, user); n <= before {
		t.Fatalf("the second window's engine session went with the first: %d, before %d", n, before)
	}
	if status, got := b2.connection(); status != http.StatusOK || got != id2 {
		t.Fatalf("the second window after the first one's end: %d", status)
	}
	// Presence is the door's own: refused with 404, and the window ends at
	// the door and at the program (its engine session closes).
	if a := b2.do(http.MethodPost, "/api/v1/presence", nil); a.status != http.StatusNotFound || !a.marked() || a.code() != "DBM_PRESENCE" {
		t.Fatalf("presence: %d %s", a.status, a.body)
	}
	if status, _ := b2.connection(); status != http.StatusGone {
		t.Fatalf("the window after presence: %d", status)
	}
	if !eventually(15*time.Second, func() bool { return sessions(t, env, driver, user) == before }) {
		t.Fatalf("the window's engine session is left after presence: %d, before %d", sessions(t, env, driver, user), before)
	}

	// The test closes start.sh's input: the door ends its windows, the
	// program stops, and what start.sh made is removed.
	_ = stdin.Close()
	done := make(chan error, 1)
	go func() {
		for l := range lines {
			out = append(out, l)
		}
		done <- cmd.Wait()
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("start.sh: %v %q %s", err, out, stderr.String())
		}
	case <-time.After(2 * time.Minute):
		t.Fatalf("start.sh did not end: %q", out)
	}
	all := strings.Join(out, "\n") + stderr.String()
	if !strings.Contains(all, "DOOR STOPPED") || !strings.Contains(all, "start.sh: gone:") || strings.Contains(all, "STILL THERE") {
		t.Fatalf("the stop: %s", all)
	}
	if strings.Contains(all, password) || strings.Contains(all, b.key) || strings.Contains(all, b2.key) {
		t.Fatal("start.sh or the door printed the password or a window's key")
	}
	if !eventually(15*time.Second, func() bool { return sessions(t, env, driver, user) == before }) {
		t.Fatal("an engine session is left after the stop")
	}
	t.Logf("%s: %s", driver, strings.Join(out, " | "))
}
