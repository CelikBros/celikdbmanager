// Command door is a stand-in for the hosting panel's door, for tests only, so
// that the browser tests of the panel way's screens can run against the real
// program. It is never part of the product's build or release: the release
// builds ./cmd/celikdbmanager alone, and nothing of the product imports it.
//
// It does what the panel's door does for one person, in the simplest way:
//
//   - it registers one sign-in over the program's control socket, for one
//     connection given in its environment (never on its command line);
//   - it listens on a loopback address of its own, and forwards every request
//     to the program's HTTP socket with the sign-in's binding added in the
//     binding header, having taken away every such header the browser sent;
//   - it keeps the browser's Host header, which is the origin's host and port
//     the program checks (internal/core/httpapi/panelway.go, checkHost), and
//     passes the browser's Origin header as it is;
//   - it ends the sign-in when it stops.
//
// Two paths of its own let a test act as the panel: POST /__door/end ends the
// sign-in early; POST /__door/again ends it if it is alive and registers a new
// one (GET /__door/again does the same and then sends the browser to "/"), as
// opening the tool from the panel again does.
//
// The environment:
//
//	CDM_DOOR_CONTROL   the program's control socket (required)
//	CDM_DOOR_HTTP      the program's HTTP socket (required)
//	CDM_DOOR_DRIVER    the driver's identifier, e.g. postgresql (required)
//	CDM_DOOR_VALUES    the connection's values, a JSON object of strings (required)
//	CDM_DOOR_SECRET    the connection's password (required; read, then unset)
//	CDM_DOOR_SECRET_KEY  the secret's key in the driver's form (default password)
//	CDM_DOOR_LISTEN    a loopback address and port (default 127.0.0.1:0)
//	CDM_DOOR_NAME, CDM_DOOR_LANGUAGE (default en), CDM_DOOR_DATABASES (comma-separated),
//	CDM_DOOR_IDLE, CDM_DOOR_LIFE (seconds; default 1800 and 43200),
//	CDM_DOOR_RETURN_LINK (default https://panel.example/)
//
// It prints "DOOR READY <address>" once it listens and has registered the
// sign-in, and "DOOR STOPPED" when it has ended it; never the secret or the
// binding.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// bindingHeader is the program's binding header (httpapi.BindingHeader).
const bindingHeader = "X-CDM-Binding"

// config is what the door is started with.
type config struct {
	control, http string
	listen        string
	registration  map[string]any // without binding and origin
	secretKey     string
	secret        []byte
}

func configFromEnv(getenv func(string) string) (*config, error) {
	c := &config{
		control: getenv("CDM_DOOR_CONTROL"), http: getenv("CDM_DOOR_HTTP"),
		listen: getenv("CDM_DOOR_LISTEN"), secretKey: getenv("CDM_DOOR_SECRET_KEY"),
		secret: []byte(getenv("CDM_DOOR_SECRET")),
	}
	if c.listen == "" {
		c.listen = "127.0.0.1:0"
	}
	if c.secretKey == "" {
		c.secretKey = "password"
	}
	driver := getenv("CDM_DOOR_DRIVER")
	for name, v := range map[string]string{"CDM_DOOR_CONTROL": c.control, "CDM_DOOR_HTTP": c.http, "CDM_DOOR_DRIVER": driver,
		"CDM_DOOR_VALUES": getenv("CDM_DOOR_VALUES"), "CDM_DOOR_SECRET": string(c.secret)} {
		if v == "" {
			return nil, fmt.Errorf("%s is not set", name)
		}
	}
	var values map[string]string
	if err := json.Unmarshal([]byte(getenv("CDM_DOOR_VALUES")), &values); err != nil {
		return nil, errors.New("CDM_DOOR_VALUES is not a JSON object of strings")
	}
	seconds := func(name string, def int) (int, error) {
		v := getenv(name)
		if v == "" {
			return def, nil
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			return 0, fmt.Errorf("%s is not a number of seconds", name)
		}
		return n, nil
	}
	idle, err := seconds("CDM_DOOR_IDLE", 1800)
	if err != nil {
		return nil, err
	}
	life, err := seconds("CDM_DOOR_LIFE", 43200)
	if err != nil {
		return nil, err
	}
	language := getenv("CDM_DOOR_LANGUAGE")
	if language == "" {
		language = "en"
	}
	returnLink := getenv("CDM_DOOR_RETURN_LINK")
	if returnLink == "" {
		returnLink = "https://panel.example/"
	}
	c.registration = map[string]any{
		"panel_session": "door-session", "account": "door-account", "return_link": returnLink,
		"language": language, "idle": idle, "life": life, "driver": driver, "values": values,
	}
	if name := getenv("CDM_DOOR_NAME"); name != "" {
		c.registration["name"] = name
	}
	if dbs := getenv("CDM_DOOR_DATABASES"); dbs != "" {
		c.registration["databases"] = strings.Split(dbs, ",")
	}
	return c, nil
}

// loopbackListen listens on addr, which must be a loopback address with a
// port that is not 80 (a browser leaves the default port out of its Origin
// header, and the program takes no origin written with it), and returns the
// origin a browser writes for it.
func loopbackListen(addr string) (net.Listener, string, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, "", fmt.Errorf("CDM_DOOR_LISTEN: %v", err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, "", fmt.Errorf("CDM_DOOR_LISTEN must be a loopback address, not %q", host)
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, "", err
	}
	a := l.Addr().(*net.TCPAddr)
	if a.Port == 80 {
		_ = l.Close()
		return nil, "", errors.New("CDM_DOOR_LISTEN may not use port 80")
	}
	return l, "http://" + net.JoinHostPort(a.IP.String(), strconv.Itoa(a.Port)), nil
}

// door is the running door.
type door struct {
	cfg     *config
	origin  string
	control *http.Client
	proxy   *httputil.ReverseProxy

	mu      sync.Mutex
	binding string // the live sign-in's binding, "" when none
}

func unixTransport(sock string) *http.Transport {
	return &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}
}

func newDoor(cfg *config, origin string) *door {
	d := &door{cfg: cfg, origin: origin, control: &http.Client{Timeout: time.Minute, Transport: unixTransport(cfg.control)}}
	d.proxy = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(&url.URL{Scheme: "http", Host: "door"})
			// The program checks the Host header against the origin.
			pr.Out.Host = pr.In.Host
			for k := range pr.Out.Header {
				if strings.EqualFold(k, bindingHeader) {
					delete(pr.Out.Header, k)
				}
			}
			if b := d.current(); b != "" {
				pr.Out.Header.Set(bindingHeader, b)
			}
		},
		Transport:     unixTransport(cfg.http),
		FlushInterval: -1,
		ErrorLog:      log.New(io.Discard, "", 0),
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			http.Error(w, "the door could not reach the program", http.StatusBadGateway)
		},
	}
	return d
}

func (d *door) current() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.binding
}

// post sends a control request and returns its status and answer.
func (d *door) post(path string, body []byte) (int, []byte, error) {
	resp, err := d.control.Post("http://control"+path, "application/json", bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, answer, nil
}

// register ends the live sign-in, if any, and registers a new one.
func (d *door) register() error {
	d.end()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	binding := base64.RawURLEncoding.EncodeToString(raw)
	clear(raw)
	reg := map[string]any{"binding": binding, "origin": d.origin}
	for k, v := range d.cfg.registration {
		reg[k] = v
	}
	reg["secrets"] = map[string]string{d.cfg.secretKey: string(d.cfg.secret)}
	body, err := json.Marshal(reg)
	if err != nil {
		return err
	}
	status, answer, err := d.post("/v1/register", body)
	clear(body)
	if err != nil {
		return fmt.Errorf("the control socket: %v", err)
	}
	if status != http.StatusCreated {
		// The program's answers never hold a secret or a binding.
		return fmt.Errorf("the program refused the registration: %d %s", status, answer)
	}
	d.mu.Lock()
	d.binding = binding
	d.mu.Unlock()
	return nil
}

// end ends the live sign-in, if any.
func (d *door) end() {
	d.mu.Lock()
	binding := d.binding
	d.binding = ""
	d.mu.Unlock()
	if binding == "" {
		return
	}
	body, _ := json.Marshal(map[string]string{"binding": binding})
	if status, answer, err := d.post("/v1/end", body); err != nil || status != http.StatusOK {
		fmt.Fprintf(os.Stderr, "door: the end of the sign-in: %d %s %v\n", status, answer, err)
	}
}

func (d *door) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/__door/end":
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		d.end()
		w.WriteHeader(http.StatusNoContent)
	case "/__door/again":
		if r.Method != http.MethodPost && r.Method != http.MethodGet {
			http.Error(w, "GET or POST only", http.StatusMethodNotAllowed)
			return
		}
		if err := d.register(); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		if r.Method == http.MethodGet {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		d.proxy.ServeHTTP(w, r)
	}
}

func run(getenv func(string) string, stop <-chan os.Signal, out io.Writer) error {
	cfg, err := configFromEnv(getenv)
	if err != nil {
		return err
	}
	l, origin, err := loopbackListen(cfg.listen)
	if err != nil {
		return err
	}
	d := newDoor(cfg, origin)
	if err := d.register(); err != nil {
		_ = l.Close()
		return err
	}
	srv := &http.Server{Handler: d, ReadHeaderTimeout: 30 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(l) }()
	fmt.Fprintf(out, "DOOR READY %s/\n", origin)
	select {
	case <-stop:
	case err = <-served:
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	d.end()
	clear(cfg.secret)
	fmt.Fprintln(out, "DOOR STOPPED")
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}

func main() {
	getenv := os.Getenv
	secret := os.Getenv("CDM_DOOR_SECRET")
	_ = os.Unsetenv("CDM_DOOR_SECRET")
	env := func(k string) string {
		if k == "CDM_DOOR_SECRET" {
			return secret
		}
		return getenv(k)
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	if err := run(env, stop, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "door:", err)
		os.Exit(1)
	}
}
