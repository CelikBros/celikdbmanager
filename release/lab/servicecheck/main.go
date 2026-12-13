// Command servicecheck drives the program installed as a service, through
// its HTTP API as the screens do, against the engines of the lab machine:
// the first setup with the one-time code, a connection to each engine over
// the network and over its local socket, a sign-out and a sign-in, with -data
// an export and an import on each engine, which the service's sandbox must
// refuse as client_blocked (transfers.go), and the idle end.
// release/lab/service-check.sh runs it inside the lab machine.
//
//	servicecheck -base http://127.0.0.1:8480 -code-file F -env F -version 0.1.0 [-data DIR -pid PID] [-idle]
//
// It prints what it does and what the program answered, never a password, a
// setup code, a cookie or a page key. The administrator password is made
// here, used, and forgotten.
package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"strings"
	"time"
)

type client struct {
	base    string
	http    *http.Client
	pageKey string
	secrets []string
}

func (c *client) call(method, path string, body any) (int, []byte) {
	var r io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		r = bytes.NewReader(data)
	}
	return c.send(method, path, "application/json", r)
}

// send makes a request whose body (of the given type) is r, as the screens
// make it.
func (c *client) send(method, path, contentType string, r io.Reader) (int, []byte) {
	req, err := http.NewRequest(method, c.base+path, r)
	if err != nil {
		fail("%s %s: %v", method, path, err)
	}
	if method != http.MethodGet {
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("X-CDM-Request", "1")
		req.Header.Set("Origin", c.base)
	}
	if c.pageKey != "" {
		req.Header.Set("X-CDM-Key", c.pageKey)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		fail("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if key := resp.Header.Get("X-CDM-Key"); key != "" {
		c.pageKey = key
	}
	for _, s := range c.secrets {
		if s != "" && bytes.Contains(data, []byte(s)) {
			fail("%s %s: the answer carries a secret", method, path)
		}
	}
	return resp.StatusCode, data
}

func (c *client) must(method, path string, body any, status int, out any) {
	got, data := c.call(method, path, body)
	if got != status {
		fail("%s %s: status %d, want %d: %.300s", method, path, got, status, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			fail("%s %s: %v", method, path, err)
		}
	}
}

func fail(format string, args ...any) {
	fmt.Printf("servicecheck: FAILED: "+format+"\n", args...)
	os.Exit(1)
}

func say(format string, args ...any) {
	fmt.Printf("servicecheck: "+format+"\n", args...)
}

type state struct {
	Product           string `json:"product"`
	Version           string `json:"version"`
	SetupRequired     bool   `json:"setup_required"`
	SignedIn          bool   `json:"signed_in"`
	IdleRemaining     int    `json:"idle_remaining_seconds"`
	SetupCodeRequired bool   `json:"setup_code_required"`
}

func readEnv(path string) map[string]string {
	f, err := os.Open(path)
	if err != nil {
		fail("the lab's settings: %v", err)
	}
	defer f.Close()
	env := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "="); ok {
			env[strings.TrimPrefix(k, "CDM_LAB_")] = v
		}
	}
	return env
}

func main() {
	base := flag.String("base", "http://127.0.0.1:8480", "the program's address")
	codeFile := flag.String("code-file", "", "the setup code's file in the service's data folder")
	envFile := flag.String("env", "/root/celikdbmanager-lab.env", "the lab's settings")
	version := flag.String("version", "", "the version the program must report")
	idle := flag.Bool("idle", false, "wait for the idle end (about 15 minutes)")
	dataDir := flag.String("data", "", "the service's data folder: with it, export and import are tried and must be refused (transfers.go)")
	pid := flag.Int("pid", 0, "the service's process, whose open files are looked at after the refused transfers")
	flag.Parse()

	env := readEnv(*envFile)
	raw, err := os.ReadFile(*codeFile)
	if err != nil {
		fail("the setup code's file: %v", err)
	}
	code := strings.TrimSpace(string(raw))
	pw := make([]byte, 18)
	_, _ = rand.Read(pw)
	admin := "check-" + hex.EncodeToString(pw)

	jar, _ := cookiejar.New(nil)
	c := &client{base: *base, http: &http.Client{Jar: jar, Timeout: time.Minute},
		secrets: []string{env["PASSWORD"], env["PLAIN_PASSWORD"], admin, code}}

	var st state
	c.must("GET", "/api/v1/state", nil, http.StatusOK, &st)
	say("state: version %q, setup required %v, setup code required %v", st.Version, st.SetupRequired, st.SetupCodeRequired)
	if st.Version != *version {
		fail("the program reports version %q, not %q", st.Version, *version)
	}
	if !st.SetupRequired || !st.SetupCodeRequired {
		fail("a fresh service must ask for setup with the code from another account")
	}
	got, _ := c.call("POST", "/api/v1/setup", map[string]string{"password": admin})
	say("setup without the code: status %d (refused, as it must be)", got)
	if got == http.StatusNoContent {
		fail("setup without the code was taken")
	}
	c.must("POST", "/api/v1/setup", map[string]string{"setup_code": code, "password": admin}, http.StatusNoContent, nil)
	signedInAt := time.Now()
	say("setup with the code from the data folder: done, signed in")
	if _, err := os.Stat(*codeFile); !os.IsNotExist(err) {
		fail("the setup code's file is still there after setup")
	}
	say("the setup code's file is gone")

	targets := []struct {
		name, driver string
		values       map[string]string
	}{
		{"PostgreSQL over the network", "postgresql", map[string]string{"via": "network", "host": env["PG_HOST"],
			"port": env["PG_PORT"], "tls": "encrypt", "user": env["USER"], "database": "postgres"}},
		{"PostgreSQL over its socket", "postgresql", map[string]string{"via": "socket", "socket_dir": env["PG_SOCKET"],
			"port": env["PG_PORT"], "user": env["USER"], "database": "postgres"}},
		{"MariaDB over the network", "mariadb", map[string]string{"via": "network", "host": env["MARIADB_HOST"],
			"port": env["MARIADB_PORT"], "tls": "encrypt", "user": env["USER"]}},
		{"MariaDB over its socket", "mariadb", map[string]string{"via": "socket", "socket": env["MARIADB_SOCKET"],
			"user": env["USER"]}},
	}
	for _, tg := range targets {
		var saved struct{ ID string }
		c.must("POST", "/api/v1/connections", map[string]any{"name": tg.name, "driver": tg.driver,
			"values": tg.values, "secrets": map[string]string{"password": env["PASSWORD"]}}, http.StatusCreated, &saved)
		var opened struct {
			Server struct{ Product, Version, User string }
		}
		c.must("POST", "/api/v1/connections/"+saved.ID+"/open", nil, http.StatusOK, &opened)
		var listed struct {
			Objects []struct{ Name string }
		}
		c.must("POST", "/api/v1/connections/"+saved.ID+"/list", map[string]any{"path": nil}, http.StatusOK, &listed)
		say("%s: opened, server %s %s, signed in as %s, %d objects at the top", tg.name,
			opened.Server.Product, opened.Server.Version, opened.Server.User, len(listed.Objects))
		if opened.Server.User != env["USER"] {
			fail("%s: signed in as %q", tg.name, opened.Server.User)
		}
	}

	c.must("POST", "/api/v1/sign-out", map[string]string{}, http.StatusNoContent, nil)
	got, _ = c.call("GET", "/api/v1/connections", nil)
	say("after sign-out, the saved connections answer %d", got)
	if got != http.StatusUnauthorized {
		fail("after sign-out the connections answered %d", got)
	}
	c.must("POST", "/api/v1/sign-in", map[string]string{"password": admin}, http.StatusOK, nil)
	signedInAt = time.Now()
	var conns []struct{ ID string }
	c.must("GET", "/api/v1/connections", nil, http.StatusOK, &conns)
	say("signed in again: %d saved connections, read back from the encrypted store", len(conns))
	if len(conns) != len(targets) {
		fail("%d saved connections, want %d", len(conns), len(targets))
	}

	if *dataDir != "" {
		c.transfersRefused(env, *dataDir, *pid)
		signedInAt = time.Now()
	}

	if !*idle {
		return
	}
	c.must("GET", "/api/v1/state", nil, http.StatusOK, &st)
	say("waiting for the idle end, reading only the state (which keeps nothing alive): %d s left", st.IdleRemaining)
	deadline := signedInAt.Add(17 * time.Minute)
	last := time.Now()
	for {
		time.Sleep(20 * time.Second)
		c.must("GET", "/api/v1/state", nil, http.StatusOK, &st)
		if !st.SignedIn {
			break
		}
		if time.Since(last) > 3*time.Minute {
			say("still signed in, %d s left", st.IdleRemaining)
			last = time.Now()
		}
		if time.Now().After(deadline) {
			fail("still signed in 17 minutes after the sign-in")
		}
	}
	got, _ = c.call("GET", "/api/v1/connections", nil)
	say("idle end after %s untouched: the state says signed out, the saved connections answer %d",
		time.Since(signedInAt).Round(time.Second), got)
	if got != http.StatusUnauthorized {
		fail("after the idle end the connections answered %d", got)
	}
	say("all checks passed")
}
