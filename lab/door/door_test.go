package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// These tests run the door against stand-ins for the program's two sockets:
// what it registers and ends, and what it forwards. The door against the real
// program and the lab's engines is door_lab_linux_test.go.

type standIn struct {
	mu         sync.Mutex
	registered []map[string]any
	ended      []string
	seen       []http.Header
	hosts      []string
}

func serveUnix(t *testing.T, path string, h http.Handler) {
	t.Helper()
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Skipf("this system has no Unix sockets for the test: %v", err)
	}
	srv := &http.Server{Handler: h}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
}

func startStandIns(t *testing.T) (*standIn, map[string]string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "door")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	s := &standIn{}
	serveUnix(t, filepath.Join(dir, "c.sock"), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		s.mu.Lock()
		defer s.mu.Unlock()
		switch r.URL.Path {
		case "/v1/register":
			s.registered = append(s.registered, body)
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"connection":"c1","idle":1800,"life":43200}`)
		case "/v1/end":
			s.ended = append(s.ended, body["binding"].(string))
			_, _ = io.WriteString(w, `{"ended":1}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	serveUnix(t, filepath.Join(dir, "h.sock"), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.seen = append(s.seen, r.Header.Clone())
		s.hosts = append(s.hosts, r.Host)
		s.mu.Unlock()
		_, _ = io.WriteString(w, "program")
	}))
	env := map[string]string{
		"CDM_DOOR_CONTROL": filepath.Join(dir, "c.sock"), "CDM_DOOR_HTTP": filepath.Join(dir, "h.sock"),
		"CDM_DOOR_DRIVER": "postgresql", "CDM_DOOR_VALUES": `{"via":"network","host":"127.0.0.1","port":"5432","user":"u"}`,
		"CDM_DOOR_SECRET": "door-test-Pw-77",
	}
	return s, env
}

func (s *standIn) last() (http.Header, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seen[len(s.seen)-1], s.hosts[len(s.hosts)-1]
}

func TestTheDoorRegistersForwardsWithItsBindingOnlyAndEnds(t *testing.T) {
	s, env := startStandIns(t)
	stop := make(chan os.Signal, 1)
	out := &lockedWriter{}
	done := make(chan error, 1)
	go func() { done <- run(func(k string) string { return env[k] }, stop, out) }()
	base := waitReady(t, out)
	if !strings.HasPrefix(base, "http://127.0.0.1:") {
		t.Fatalf("the door's address: %q", base)
	}
	origin := strings.TrimSuffix(base, "/")

	s.mu.Lock()
	reg := s.registered[0]
	s.mu.Unlock()
	binding, _ := reg["binding"].(string)
	if len(binding) != 43 || reg["origin"] != origin || reg["driver"] != "postgresql" ||
		reg["secrets"].(map[string]any)["password"] != "door-test-Pw-77" {
		t.Fatalf("the registration: origin %v, driver %v, binding of %d characters", reg["origin"], reg["driver"], len(binding))
	}

	// Whatever binding headers the browser sends, the program sees the
	// door's alone, and the browser's Host.
	req, _ := http.NewRequest(http.MethodGet, base+"api/v1/state", nil)
	req.Header.Set("X-CDM-Binding", strings.Repeat("A", 43))
	req.Header.Add("x-cdm-binding", "forged")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "program" {
		t.Fatalf("forwarded: %d %s", resp.StatusCode, body)
	}
	h, host := s.last()
	if got := h.Values(bindingHeader); len(got) != 1 || got[0] != binding {
		t.Fatalf("the program saw the binding headers %q", got)
	}
	if host != strings.TrimPrefix(origin, "http://") {
		t.Fatalf("the program saw the host %q", host)
	}

	// Ended early, the next request carries no binding at all.
	if resp, err := http.Post(base+"__door/end", "text/plain", nil); err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("end: %v %v", resp, err)
	}
	s.mu.Lock()
	ended := append([]string{}, s.ended...)
	s.mu.Unlock()
	if len(ended) != 1 || ended[0] != binding {
		t.Fatal("the door did not end its sign-in")
	}
	req, _ = http.NewRequest(http.MethodGet, base+"api/v1/state", nil)
	req.Header.Set("X-CDM-Binding", binding)
	if resp, err := http.DefaultClient.Do(req); err == nil {
		resp.Body.Close()
	}
	if h, _ := s.last(); len(h.Values(bindingHeader)) != 0 {
		t.Fatalf("after the end the program saw %q", h.Values(bindingHeader))
	}

	// Again: a new sign-in, with a new binding.
	if resp, err := http.Post(base+"__door/again", "text/plain", nil); err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("again: %v %v", resp, err)
	}
	if resp, err := http.Get(base + "api/v1/state"); err == nil {
		resp.Body.Close()
	}
	h, _ = s.last()
	s.mu.Lock()
	second, _ := s.registered[1]["binding"].(string)
	s.mu.Unlock()
	if got := h.Values(bindingHeader); len(got) != 1 || got[0] != second || second == binding {
		t.Fatal("after again the program did not see the new binding")
	}

	// The stop ends the sign-in it holds.
	stop <- os.Interrupt
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.ended) != 2 || s.ended[1] != second {
		t.Fatal("the stop did not end the door's sign-in")
	}
	if strings.Contains(out.String(), "door-test-Pw-77") || strings.Contains(out.String(), binding) {
		t.Fatalf("the door printed a secret: %q", out.String())
	}
}

func TestTheDoorListensOnALoopbackAddressOnly(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:0", "192.0.2.1:0", ":0", "localhost:0"} {
		if l, _, err := loopbackListen(addr); err == nil {
			_ = l.Close()
			t.Fatalf("%s was taken", addr)
		}
	}
	l, origin, err := loopbackListen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if !strings.HasPrefix(origin, "http://127.0.0.1:") {
		t.Fatalf("origin %q", origin)
	}
}

func TestTheDoorNeedsItsEnvironment(t *testing.T) {
	_, env := startStandIns(t)
	for _, k := range []string{"CDM_DOOR_CONTROL", "CDM_DOOR_HTTP", "CDM_DOOR_DRIVER", "CDM_DOOR_VALUES", "CDM_DOOR_SECRET"} {
		if _, err := configFromEnv(func(n string) string {
			if n == k {
				return ""
			}
			return env[n]
		}); err == nil || !strings.Contains(err.Error(), k) {
			t.Fatalf("without %s: %v", k, err)
		}
	}
	bad := func(n string) string {
		if n == "CDM_DOOR_VALUES" {
			return `{"port":5432}`
		}
		return env[n]
	}
	if _, err := configFromEnv(bad); err == nil || strings.Contains(err.Error(), "5432") {
		t.Fatalf("values that are not strings: %v", err)
	}
}

type lockedWriter struct {
	mu sync.Mutex
	b  strings.Builder
}

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *lockedWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

func waitReady(t *testing.T, out *lockedWriter) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, line := range strings.Split(out.String(), "\n") {
			if rest, ok := strings.CutPrefix(line, "DOOR READY "); ok {
				return rest
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the door did not say it is ready: %q", out.String())
	return ""
}
