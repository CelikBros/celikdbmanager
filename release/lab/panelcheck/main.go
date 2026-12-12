// Command panelcheck acts as the hosting panel towards the program installed
// in panel mode from its service units, inside the lab machine;
// release/lab/panel-service-check.sh runs it under the accounts it tries:
//
//	panelcheck about -control SOCK
//	panelcheck probe -socket SOCK -kind http|control
//	panelcheck flow -control SOCK -http SOCK -binding-file F
//	panelcheck load -control SOCK -http SOCK -signins N -rounds R
//	panelcheck gone -http SOCK -binding-file F
//	panelcheck listen -addr IP:0 -addr-file F -for D
//	panelcheck reach -control SOCK -addr IP:PORT
//	panelcheck socketflow -control SOCK -http SOCK
//
// about asks the control socket for its counts; probe sends one request and
// says what became of it (ANSWERED with the status line, or RESET or EPIPE for
// a connection closed with the request unread); flow registers a sign-in for
// each engine over loopback TCP with a password (the lab's settings, CDM_LAB_*,
// and the MariaDB account panel-service-check.sh made, CDM_CHECK_MARIADB_*,
// come from the environment), uses it through the HTTP socket as the panel's
// door does, opens it, tries the registrations the program refuses, and
// leaves the last sign-in alive with its binding in F (a file of the panel's
// own); load registers N sign-ins and has each run R rounds of the largest
// answers the program's bounds allow, all at once; gone asks the HTTP socket
// with that binding and must be refused. listen listens on a TCP address,
// writes the address it got (the port chosen for it) to F, accepts and closes
// every connection for D, and then says how many came; reach registers a
// sign-in whose MariaDB server is at that address and says the answer;
// socketflow registers a sign-in to MariaDB over the server's own Unix socket
// (CDM_LAB_MARIADB_SOCKET), opens it and lists the databases, and ends it. It
// prints what it does and what the program answered, never a password or a
// binding.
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
	"sync"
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

// target is a database the panel registers a sign-in for.
type target struct {
	name, driver, password string
	values                 map[string]string
	// databases is the list a registration of the target sends, the only
	// databases the sign-in may reach.
	databases []string
	// big is a statement whose answer is as large as the program's bounds
	// allow: rows of two values of 4,096 characters (the most of a value an
	// answer holds) that each take six bytes written ("<" is written
	// \u003c), past the 16 MiB an answer may hold, so the answer is cut
	// there; huge is one row of one value of 15 MB, read whole from the
	// server (under the panel way's bound of a row, 16 MiB) before it is cut.
	big, huge string
}

// labTargets are the lab's databases over loopback TCP, as the panel reaches
// a customer's: PostgreSQL as the lab's plain user (its test user may make
// databases, and the panel way refuses it), listing the database the values
// name; MariaDB as the account panel-service-check.sh made for the check
// (CDM_CHECK_MARIADB_*), whose one grant names its database with "_" and "%"
// escaped, as the panel grants, listing that database. The lab's own MariaDB
// test user would not do: its grant is a pattern, which a sign-in bound to a
// list refuses.
func labTargets() []target {
	env := map[string]string{}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(k, "CDM_LAB_") {
			env[strings.TrimPrefix(k, "CDM_LAB_")] = v
		}
	}
	for _, k := range []string{"USER", "PASSWORD", "PLAIN_USER", "PLAIN_PASSWORD", "PG_HOST", "PG_PORT", "MARIADB_HOST", "MARIADB_PORT"} {
		if env[k] == "" {
			fail("the lab's settings are not in the environment")
		}
	}
	mUser, mPassword, mDatabase := os.Getenv("CDM_CHECK_MARIADB_USER"), os.Getenv("CDM_CHECK_MARIADB_PASSWORD"), os.Getenv("CDM_CHECK_MARIADB_DATABASE")
	if mUser == "" || mPassword == "" || mDatabase == "" {
		fail("the check's MariaDB account is not in the environment")
	}
	secrets = append(secrets, env["PASSWORD"], env["PLAIN_PASSWORD"], mPassword)
	return []target{
		{"PostgreSQL over loopback TCP", "postgresql", env["PLAIN_PASSWORD"], map[string]string{"via": "network",
			"host": env["PG_HOST"], "port": env["PG_PORT"], "tls": "off", "user": env["PLAIN_USER"], "database": "postgres"}, []string{"postgres"},
			"SELECT g, repeat('<', 4096) AS a, repeat('<', 4096) AS b FROM generate_series(1, 1000) g", "SELECT repeat('x', 15000000)"},
		{"MariaDB over loopback TCP", "mariadb", mPassword, map[string]string{"via": "network",
			"host": env["MARIADB_HOST"], "port": env["MARIADB_PORT"], "tls": "off", "user": mUser}, []string{mDatabase},
			"WITH RECURSIVE s(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM s WHERE n < 1000) SELECT n, REPEAT('<', 4096) AS a, REPEAT('<', 4096) AS b FROM s",
			"SELECT REPEAT('x', 15000000)"},
		// The lab's test user on PostgreSQL may make databases: refused.
		{"PostgreSQL as a user that may make databases", "postgresql", env["PASSWORD"], map[string]string{"via": "network",
			"host": env["PG_HOST"], "port": env["PG_PORT"], "tls": "off", "user": env["USER"], "database": "postgres"}, []string{"postgres"}, "", ""},
	}
}

func registration(binding string, tg target, password string) map[string]any {
	return map[string]any{
		// A panel session of its own for each sign-in, as for people on
		// several devices: the load may pass the sign-ins of one session.
		"binding": binding, "panel_session": "check-session-" + binding[:8], "account": "check-account", "origin": origin,
		"return_link": "https://panel.example/", "language": "en", "idle": 1800, "life": 3600,
		"driver": tg.driver, "values": tg.values, "secrets": map[string]string{"password": password},
		"databases": tg.databases,
	}
}

// register registers a sign-in and says its connection.
func register(ctl *http.Client, tg target, binding string) string {
	status, data := call(ctl, http.MethodPost, "http://control/v1/register", "", registration(binding, tg, tg.password))
	var reg struct{ Connection string }
	_ = json.Unmarshal(data, &reg)
	if status != http.StatusCreated || reg.Connection == "" {
		fail("%s: register: %d %s", tg.name, status, data)
	}
	return reg.Connection
}

// refused registers what the program must refuse, and says its answer.
func refused(ctl *http.Client, tg target, password string, status int, code string) {
	got, data := call(ctl, http.MethodPost, "http://control/v1/register", "", registration(newBinding(), tg, password))
	var a struct {
		Error struct {
			Code    string
			Message string
			Rights  []string
		}
	}
	_ = json.Unmarshal(data, &a)
	say("%s: refused: %d %s %v: %s", tg.name, got, a.Error.Code, a.Error.Rights, a.Error.Message)
	if got != status || a.Error.Code != code {
		fail("%s: want %d %s", tg.name, status, code)
	}
}

func flow(control, httpSock, bindingFile string) {
	ctl, web := unixClient(control), unixClient(httpSock)
	targets := labTargets()
	refused(ctl, targets[2], targets[2].password, http.StatusUnprocessableEntity, "privileged_user")
	refused(ctl, targets[0], "not-"+targets[0].password, http.StatusUnprocessableEntity, "password_refused")
	var last string
	for _, tg := range targets[:2] {
		binding := newBinding()
		secrets = append(secrets, binding)
		connection := register(ctl, tg, binding)
		say("%s: registered over the control socket, signed in", tg.name)
		status, data := call(web, http.MethodGet, "http://127.0.0.1:9/api/v1/connections", binding, nil)
		if status != http.StatusOK || !bytes.Contains(data, []byte(connection)) {
			fail("%s: the connections through the HTTP socket: %d %s", tg.name, status, data)
		}
		var opened struct {
			Server struct{ Product, Version, User string }
		}
		status, data = call(web, http.MethodPost, "http://127.0.0.1:9/api/v1/connections/"+connection+"/open", binding, nil)
		_ = json.Unmarshal(data, &opened)
		if status != http.StatusOK || opened.Server.User != tg.values["user"] {
			fail("%s: open: %d %.300s", tg.name, status, data)
		}
		say("%s: opened through the HTTP socket: server %s %s, signed in as %s", tg.name, opened.Server.Product, opened.Server.Version, opened.Server.User)
		last = binding
	}
	if err := os.WriteFile(bindingFile, []byte(last), 0o600); err != nil {
		fail("%v", err)
	}
	say("both sign-ins are left alive")
}

// load has n sign-ins, alternately on each engine, each run rounds of the
// largest answers at once: a page of many rows past the bound of an answer,
// and a row of one value of 15 MB. Every answer must come, whole; it says
// how long the answers took and how large they were.
func load(control, httpSock string, n, rounds int) {
	ctl, web := unixClient(control), unixClient(httpSock)
	targets := labTargets()[:2]
	type signin struct {
		tg                  target
		binding, connection string
	}
	var signins []signin
	for i := range n {
		tg := targets[i%len(targets)]
		binding := newBinding()
		secrets = append(secrets, binding)
		signins = append(signins, signin{tg, binding, register(ctl, tg, binding)})
	}
	say("load: %d sign-ins registered, %d rounds each, all at once", n, rounds)
	var mu sync.Mutex
	var sizes []int
	samples := map[string]string{}
	var failed []string
	start := time.Now()
	var wg sync.WaitGroup
	for _, si := range signins {
		wg.Add(1)
		go func() {
			defer wg.Done()
			conn := "http://127.0.0.1:9/api/v1/connections/" + si.connection
			if status, data := call(web, http.MethodPost, conn+"/open", si.binding, nil); status != http.StatusOK {
				mu.Lock()
				failed = append(failed, fmt.Sprintf("%s: open: %d %.200s", si.tg.name, status, data))
				mu.Unlock()
				return
			}
			for range rounds {
				for _, script := range []string{si.tg.big, si.tg.huge} {
					// A console of its own, closed after its answer: an open
					// console holds the sign-in's one connection.
					status, data := call(web, http.MethodPost, conn+"/consoles", si.binding, map[string]any{"path": nil})
					var c struct{ Console string }
					_ = json.Unmarshal(data, &c)
					if status != http.StatusCreated {
						mu.Lock()
						failed = append(failed, fmt.Sprintf("%s: console: %d %.200s", si.tg.name, status, data))
						mu.Unlock()
						return
					}
					status, data = call(web, http.MethodPost, conn+"/consoles/"+c.Console+"/run", si.binding, map[string]string{"script": script})
					mu.Lock()
					if status != http.StatusOK || !bytes.Contains(data, []byte(`"results"`)) {
						failed = append(failed, fmt.Sprintf("%s: run: %d %.200s", si.tg.name, status, data))
					} else {
						sizes = append(sizes, len(data))
						if _, ok := samples[si.tg.name+script]; !ok {
							failedAt := ""
							if i := bytes.Index(data, []byte(`"error":{`)); i >= 0 {
								failedAt = fmt.Sprintf(", the statement's error: %.160s", data[i:])
							}
							samples[si.tg.name+script] = fmt.Sprintf("%s, %.40s...: %d bytes, more: %v%s", si.tg.name, script, len(data),
								bytes.Contains(data, []byte(`"more":true`)), failedAt)
						}
					}
					mu.Unlock()
					call(web, http.MethodDelete, conn+"/consoles/"+c.Console, si.binding, nil)
				}
			}
		}()
	}
	wg.Wait()
	for _, si := range signins {
		call(ctl, http.MethodPost, "http://control/v1/end", "", map[string]any{"binding": si.binding})
	}
	least, most, total := 0, 0, 0
	for i, s := range sizes {
		if i == 0 || s < least {
			least = s
		}
		most = max(most, s)
		total += s
	}
	say("load: %d answers in %v, %d to %d bytes each, %d MiB in all", len(sizes), time.Since(start).Round(100*time.Millisecond), least, most, total>>20)
	for _, s := range samples {
		say("load: %s", s)
	}
	if len(failed) > 0 {
		fail("load: %d answers refused or lost: %s", len(failed), strings.Join(failed, "; "))
	}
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

// listen counts the connections that arrive at addr for d, closing each at
// once.
func listen(addr, addrFile string, d time.Duration) {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		fail("listen: %v", err)
	}
	defer l.Close()
	if err := os.WriteFile(addrFile, []byte(l.Addr().String()), 0o644); err != nil {
		fail("%v", err)
	}
	_ = l.(*net.TCPListener).SetDeadline(time.Now().Add(d))
	n := 0
	for {
		c, err := l.Accept()
		if err != nil {
			break
		}
		n++
		_ = c.Close()
	}
	fmt.Printf("listen: %s: %d connections\n", l.Addr(), n)
}

// reach registers a sign-in whose MariaDB server is at addr, and says the
// answer: its status and its error's code.
func reach(control, addr string) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		fail("%v", err)
	}
	tg := labTargets()[1]
	tg.name = "MariaDB at " + addr
	tg.values = map[string]string{"via": "network", "host": host, "port": port, "tls": "off", "user": tg.values["user"]}
	binding := newBinding()
	secrets = append(secrets, binding)
	status, data := call(unixClient(control), http.MethodPost, "http://control/v1/register", "", registration(binding, tg, tg.password))
	var a struct {
		Connection string
		Error      struct{ Code, Message string }
	}
	_ = json.Unmarshal(data, &a)
	if a.Connection != "" {
		call(unixClient(control), http.MethodPost, "http://control/v1/end", "", map[string]any{"binding": binding})
		fail("%s: registered: nothing listens there that is a database server", tg.name)
	}
	fmt.Printf("reach: %d %s: %s\n", status, a.Error.Code, a.Error.Message)
}

// socketflow signs in to MariaDB over its Unix socket and uses the sign-in.
func socketflow(control, httpSock string) {
	tg := labTargets()[1]
	sock := os.Getenv("CDM_LAB_MARIADB_SOCKET")
	if sock == "" {
		fail("the lab's settings name no MariaDB socket")
	}
	tg.name = "MariaDB over its socket"
	tg.values = map[string]string{"via": "socket", "socket": sock, "user": tg.values["user"]}
	ctl, web := unixClient(control), unixClient(httpSock)
	binding := newBinding()
	secrets = append(secrets, binding)
	connection := register(ctl, tg, binding)
	var opened struct {
		Server struct{ Product, Version, User string }
	}
	status, data := call(web, http.MethodPost, "http://127.0.0.1:9/api/v1/connections/"+connection+"/open", binding, nil)
	_ = json.Unmarshal(data, &opened)
	if status != http.StatusOK || opened.Server.User != tg.values["user"] {
		fail("%s: open: %d %.300s", tg.name, status, data)
	}
	status, data = call(web, http.MethodPost, "http://127.0.0.1:9/api/v1/connections/"+connection+"/list", binding, map[string]any{"path": []string{}})
	if status != http.StatusOK {
		fail("%s: list: %d %.300s", tg.name, status, data)
	}
	say("%s: registered, opened (server %s %s, signed in as %s) and listed", tg.name, opened.Server.Product, opened.Server.Version, opened.Server.User)
	call(ctl, http.MethodPost, "http://control/v1/end", "", map[string]any{"binding": binding})
}

func main() {
	if len(os.Args) < 2 {
		fail("usage: panelcheck about|probe|flow|load|gone|listen|reach|socketflow ...")
	}
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	control := fs.String("control", "", "the control socket")
	httpSock := fs.String("http", "", "the HTTP socket")
	sock := fs.String("socket", "", "the socket to probe")
	kind := fs.String("kind", "http", "http or control")
	bindingFile := fs.String("binding-file", "", "where the live sign-in's binding is kept")
	signins := fs.Int("signins", 4, "the sign-ins of the load")
	rounds := fs.Int("rounds", 3, "the rounds of each sign-in's load")
	addr := fs.String("addr", "", "the TCP address to listen on or to reach")
	addrFile := fs.String("addr-file", "", "where the address listened on is written")
	listenFor := fs.Duration("for", 20*time.Second, "how long to listen")
	_ = fs.Parse(os.Args[2:])
	switch os.Args[1] {
	case "about":
		about(*control)
	case "probe":
		probe(*sock, *kind)
	case "flow":
		flow(*control, *httpSock, *bindingFile)
	case "load":
		load(*control, *httpSock, *signins, *rounds)
	case "gone":
		gone(*httpSock, *bindingFile)
	case "listen":
		listen(*addr, *addrFile, *listenFor)
	case "reach":
		reach(*control, *addr)
	case "socketflow":
		socketflow(*control, *httpSock)
	default:
		fail("unknown command %q", os.Args[1])
	}
}
