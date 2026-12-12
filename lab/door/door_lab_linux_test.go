//go:build linux

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The door in front of the real program, in the lab, as a browser test starts
// them (start.sh), against the lab's engines: the screens' API through the
// door, the browser's binding headers dropped, the Host checked, the sign-in
// ended early and registered again, and everything stopped and removed when
// the test closes start.sh's standard input. lab/door/check.sh runs it.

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

// browser is what the browser test does, over the door's address.
type browser struct {
	t      *testing.T
	base   string // "http://127.0.0.1:PORT/"
	origin string
}

func (b *browser) do(method, path string, body any, header map[string]string) (int, []byte) {
	b.t.Helper()
	var r io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		r = bytes.NewReader(data)
	}
	req, _ := http.NewRequest(method, b.base+strings.TrimPrefix(path, "/"), r)
	if method != http.MethodGet {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CDM-Request", "1")
		req.Header.Set("Origin", b.origin)
	}
	for k, v := range header {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Add(k, v)
	}
	resp, err := (&http.Client{Timeout: time.Minute}).Do(req)
	if err != nil {
		b.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, data
}

func (b *browser) connections() (int, string) {
	status, data := b.do(http.MethodGet, "/api/v1/connections", nil, nil)
	var list []struct{ ID string }
	_ = json.Unmarshal(data, &list)
	if status == http.StatusOK && len(list) == 1 {
		return status, list[0].ID
	}
	return status, ""
}

func (b *browser) open(id, user string) {
	b.t.Helper()
	status, data := b.do(http.MethodPost, "/api/v1/connections/"+id+"/open", nil, nil)
	var opened struct{ Server struct{ User string } }
	_ = json.Unmarshal(data, &opened)
	if status != http.StatusOK || opened.Server.User != user {
		b.t.Fatalf("open: %d %.300s", status, data)
	}
}

// The program's panel way refuses a database user whose rights reach beyond
// its own databases; the lab's test user may make databases on PostgreSQL, so
// there the door signs in as the lab's plain user. On MariaDB the test user's
// rights are on its own databases only.
func TestTheDoorInFrontOfTheRealProgram(t *testing.T) {
	env := labEnv(t)
	for _, c := range []struct {
		driver, password string
		values           map[string]string
	}{
		{"postgresql", env["PLAIN_PASSWORD"], map[string]string{"via": "network", "host": env["PG_HOST"], "port": env["PG_PORT"], "tls": "encrypt",
			"user": env["PLAIN_USER"], "database": "postgres"}},
		{"mariadb", env["PASSWORD"], map[string]string{"via": "socket", "socket": env["MARIADB_SOCKET"], "user": env["USER"]}},
	} {
		t.Run(c.driver, func(t *testing.T) { doorFlow(t, env, c.driver, c.values, c.password) })
	}
	for _, a := range []string{"cdmtest_dtool", "cdmtest_dpanel"} {
		if exec.Command("getent", "passwd", a).Run() == nil || exec.Command("getent", "group", a).Run() == nil {
			t.Errorf("the account %s is left behind", a)
		}
	}
}

func doorFlow(t *testing.T, env map[string]string, driver string, values map[string]string, password string) {
	user := values["user"]
	if user == "" || password == "" {
		t.Fatal("the lab's settings name no user or password for " + driver)
	}
	before := sessions(t, env, driver, user)
	valuesJSON, _ := json.Marshal(values)
	// Two databases, the one the values name among them where they name one.
	databases := "one,two"
	if db := values["database"]; db != "" {
		databases = db + ",two"
	}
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
	var base string
	timeout := time.After(time.Minute)
	for base == "" {
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatalf("start.sh ended: %q %s", out, stderr.String())
			}
			out = append(out, l)
			if rest, ok := strings.CutPrefix(l, "DOOR READY "); ok {
				base = rest
			}
		case <-timeout:
			t.Fatalf("no DOOR READY: %q %s", out, stderr.String())
		}
	}
	b := &browser{t: t, base: base, origin: strings.TrimSuffix(base, "/")}
	t.Logf("the browser opens %s", base)

	// The state answer names the panel's sign-in.
	status, data := b.do(http.MethodGet, "/api/v1/state", nil, nil)
	var st struct {
		Panel struct {
			ReturnLink string   `json:"return_link"`
			Databases  []string `json:"databases"`
		} `json:"panel"`
	}
	_ = json.Unmarshal(data, &st)
	if status != http.StatusOK || st.Panel.ReturnLink != "https://panel.example/" || len(st.Panel.Databases) != 2 {
		t.Fatalf("state: %d %s", status, data)
	}
	// Binding headers the browser sends are dropped: with one of them let
	// through beside the door's (two headers) or instead of it, the program
	// would answer 401.
	status, data = b.do(http.MethodGet, "/api/v1/connections", nil, map[string]string{
		"X-CDM-Binding": strings.Repeat("A", 43), "x-cdm-binding": "forged"})
	if status != http.StatusOK {
		t.Fatalf("connections with forged binding headers: %d %s", status, data)
	}
	// The program answers only at the sign-in's origin.
	if status, _ := b.do(http.MethodGet, "/api/v1/connections", nil, map[string]string{"Host": "localhost" + b.origin[len("http://127.0.0.1"):]}); status == http.StatusOK {
		t.Fatal("a request for another host was answered")
	}
	_, id := b.connections()
	if id == "" {
		t.Fatal("no connection")
	}
	b.open(id, user)
	if n := sessions(t, env, driver, user); n <= before {
		t.Fatalf("no engine session after open: %d, before %d", n, before)
	}

	// The test ends the sign-in early: the screens are refused, and its
	// engine session closes.
	if status, data := b.do(http.MethodPost, "/__door/end", nil, nil); status != http.StatusNoContent {
		t.Fatalf("end: %d %s", status, data)
	}
	if status, _ := b.connections(); status != http.StatusUnauthorized {
		t.Fatalf("after the end: %d", status)
	}
	if !eventually(15*time.Second, func() bool { return sessions(t, env, driver, user) == before }) {
		t.Fatal("the ended sign-in's engine session is left")
	}
	// Opened from the panel again: a new sign-in.
	if status, data := b.do(http.MethodPost, "/__door/again", nil, nil); status != http.StatusNoContent {
		t.Fatalf("again: %d %s", status, data)
	}
	status, id2 := b.connections()
	if status != http.StatusOK || id2 == "" || id2 == id {
		t.Fatalf("after again: %d %q", status, id2)
	}
	b.open(id2, user)

	// The test closes start.sh's input: the door ends its sign-in, the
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
	if strings.Contains(all, password) {
		t.Fatal("start.sh or the door printed the password")
	}
	if !eventually(15*time.Second, func() bool { return sessions(t, env, driver, user) == before }) {
		t.Fatal("an engine session is left after the stop")
	}
	t.Logf("%s: %s", driver, strings.Join(out, " | "))
}
