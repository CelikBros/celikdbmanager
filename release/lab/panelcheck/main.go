// Command panelcheck acts as the hosting panel towards the program installed
// in panel mode from its service units, inside the lab machine;
// release/lab/panel-service-check.sh runs it under the accounts it tries:
//
//	panelcheck about -control SOCK
//	panelcheck probe -socket SOCK -kind http|control
//	panelcheck flow -control SOCK -http SOCK -binding-file F
//	panelcheck gone -http SOCK -binding-file F
//
// about asks the control socket for its counts; probe sends one request and
// says what became of it (ANSWERED with the status line, or RESET or EPIPE for
// a connection closed with the request unread); flow registers a sign-in for
// each engine over its local socket (the lab's settings, CDM_LAB_*, come from
// the environment), uses it through the HTTP socket as the panel's door does,
// opens it, and leaves the last one alive with its binding in F (a file of the
// panel's own); gone asks the HTTP socket with that binding and must be
// refused. It prints what it does and what the program answered, never a
// password or a binding.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"syscall"
	"time"
)

// The program's names (internal/core/control, internal/core/httpapi).
const (
	bindingHeader = "X-CDM-Binding"
	origin        = "http://127.0.0.1:9"
)

func fail(format string, args ...any) {
	fmt.Printf("panelcheck: FAILED: "+format+"\n", args...)
	os.Exit(1)
}

func say(format string, args ...any) { fmt.Printf("panelcheck: "+format+"\n", args...) }

func unixClient(sock string) *http.Client {
	return &http.Client{Timeout: time.Minute, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sock)
		},
	}}
}

// secrets are what no answer may hold.
var secrets []string

func call(c *http.Client, method, url, binding string, body any) (int, []byte) {
	var r io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		r = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		fail("%s %s: %v", method, url, err)
	}
	if method != http.MethodGet {
		req.Header.Set("Content-Type", "application/json")
	}
	if binding != "" {
		req.Header.Set(bindingHeader, binding)
		if method != http.MethodGet {
			req.Header.Set("X-CDM-Request", "1")
			req.Header.Set("Origin", origin)
		}
	}
	resp, err := c.Do(req)
	if err != nil {
		fail("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	for _, s := range secrets {
		if s != "" && bytes.Contains(data, []byte(s)) {
			fail("%s %s: the answer carries a secret", method, url)
		}
	}
	return resp.StatusCode, data
}

func about(control string) {
	status, data := call(unixClient(control), http.MethodPost, "http://control/v1/about", "", map[string]any{})
	var a struct {
		Product, Version string
		Signins          int
	}
	_ = json.Unmarshal(data, &a)
	say("about: %d, %s %s, %d sign-ins alive", status, a.Product, a.Version, a.Signins)
	if status != http.StatusOK {
		fail("about: %s", data)
	}
}

// probe sends one request on a connection of its own and says what became of
// it.
func probe(sock, kind string) {
	req := "GET /api/v1/state HTTP/1.1\r\nHost: 127.0.0.1:9\r\nConnection: close\r\n\r\n"
	if kind == "control" {
		req = "POST /v1/about HTTP/1.1\r\nHost: control\r\nContent-Type: application/json\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}"
	}
	c, err := net.Dial("unix", sock)
	if err != nil {
		fmt.Println("CONNECT", err)
		return
	}
	defer c.Close()
	if _, err := io.WriteString(c, req); err != nil {
		if errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) {
			fmt.Println("EPIPE")
		} else {
			fmt.Println("WRITE", err)
		}
		return
	}
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	line, err := bufio.NewReader(c).ReadString('\n')
	switch {
	case err == nil:
		fmt.Println("ANSWERED", strings.TrimSpace(line))
	case errors.Is(err, syscall.ECONNRESET):
		fmt.Println("RESET")
	case errors.Is(err, io.EOF):
		fmt.Println("EOF")
	default:
		fmt.Println("READ", err)
	}
}

func newBinding() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		fail("%v", err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func flow(control, httpSock, bindingFile string) {
	env := map[string]string{}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(k, "CDM_LAB_") {
			env[strings.TrimPrefix(k, "CDM_LAB_")] = v
		}
	}
	if env["USER"] == "" || env["PASSWORD"] == "" {
		fail("the lab's settings are not in the environment")
	}
	secrets = append(secrets, env["PASSWORD"])
	ctl, web := unixClient(control), unixClient(httpSock)
	targets := []struct {
		name, driver string
		values       map[string]string
	}{
		{"PostgreSQL over its socket", "postgresql", map[string]string{"via": "socket", "socket_dir": env["PG_SOCKET"],
			"port": env["PG_PORT"], "user": env["USER"], "database": "postgres"}},
		{"MariaDB over its socket", "mariadb", map[string]string{"via": "socket", "socket": env["MARIADB_SOCKET"], "user": env["USER"]}},
	}
	var last string
	for _, tg := range targets {
		binding := newBinding()
		secrets = append(secrets, binding)
		status, data := call(ctl, http.MethodPost, "http://control/v1/register", "", map[string]any{
			"binding": binding, "panel_session": "check-session", "account": "check-account", "origin": origin,
			"return_link": "https://panel.example/", "language": "en", "idle": 1800, "life": 3600,
			"driver": tg.driver, "values": tg.values, "secrets": map[string]string{"password": env["PASSWORD"]},
		})
		var reg struct{ Connection string }
		_ = json.Unmarshal(data, &reg)
		if status != http.StatusCreated || reg.Connection == "" {
			fail("%s: register: %d %s", tg.name, status, data)
		}
		say("%s: registered over the control socket: %d", tg.name, status)
		status, data = call(web, http.MethodGet, "http://127.0.0.1:9/api/v1/connections", binding, nil)
		if status != http.StatusOK || !bytes.Contains(data, []byte(reg.Connection)) {
			fail("%s: the connections through the HTTP socket: %d %s", tg.name, status, data)
		}
		var opened struct {
			Server struct{ Product, Version, User string }
		}
		status, data = call(web, http.MethodPost, "http://127.0.0.1:9/api/v1/connections/"+reg.Connection+"/open", binding, nil)
		_ = json.Unmarshal(data, &opened)
		if status != http.StatusOK || opened.Server.User != env["USER"] {
			fail("%s: open: %d %.300s", tg.name, status, data)
		}
		say("%s: opened through the HTTP socket: server %s %s, signed in as the lab's user", tg.name, opened.Server.Product, opened.Server.Version)
		last = binding
	}
	if err := os.WriteFile(bindingFile, []byte(last), 0o600); err != nil {
		fail("%v", err)
	}
	say("both sign-ins are left alive")
}

func gone(httpSock, bindingFile string) {
	raw, err := os.ReadFile(bindingFile)
	if err != nil {
		fail("%v", err)
	}
	status, _ := call(unixClient(httpSock), http.MethodGet, "http://127.0.0.1:9/api/v1/connections", strings.TrimSpace(string(raw)), nil)
	say("a sign-in of before the stop, through the HTTP socket: %d", status)
	if status != http.StatusUnauthorized {
		fail("a sign-in outlived the stop")
	}
}

func main() {
	if len(os.Args) < 2 {
		fail("usage: panelcheck about|probe|flow|gone ...")
	}
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	control := fs.String("control", "", "the control socket")
	httpSock := fs.String("http", "", "the HTTP socket")
	sock := fs.String("socket", "", "the socket to probe")
	kind := fs.String("kind", "http", "http or control")
	bindingFile := fs.String("binding-file", "", "where the live sign-in's binding is kept")
	_ = fs.Parse(os.Args[2:])
	switch os.Args[1] {
	case "about":
		about(*control)
	case "probe":
		probe(*sock, *kind)
	case "flow":
		flow(*control, *httpSock, *bindingFile)
	case "gone":
		gone(*httpSock, *bindingFile)
	default:
		fail("unknown command %q", os.Args[1])
	}
}
