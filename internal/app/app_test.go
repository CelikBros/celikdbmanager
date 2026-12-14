package app

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
	"github.com/CelikBros/celikdbmanager/internal/product"
)

func TestOnlyALoopbackAddressIsListenedOn(t *testing.T) {
	for addr, ok := range map[string]bool{
		"127.0.0.1:8480":  true,
		"[::1]:8480":      true,
		"localhost:8480":  true,
		"127.0.0.1:0":     true,
		"0.0.0.0:8480":    false,
		":8480":           false,
		"[::]:8480":       false,
		"192.168.1.5:80":  false,
		"127.0.0.2:8480":  false,
		"example.com:80":  false,
		"127.0.0.1":       false,
		"localhost.:8480": false,
	} {
		_, _, err := CheckListen(addr)
		if ok != (err == nil) {
			t.Errorf("%q: %v", addr, err)
		}
		if err != nil && (strings.Count(err.Error(), ". ") > 0 || !strings.Contains(err.Error(), product.Name)) {
			t.Errorf("not one plain sentence: %v", err)
		}
	}
	if _, err := newApp(t, Config{Listen: "0.0.0.0:0", Data: t.TempDir()}); err == nil {
		t.Fatal("the program started on every address")
	}
}

// start runs the program in this process on a free loopback port.
func start(t *testing.T, log *lockedLog) (*App, string) {
	t.Helper()
	cheap := standalone.KDF{Time: 1, MemoryKiB: 64, Threads: 1}
	dir := filepath.Join(t.TempDir(), "data")
	a, err := newApp(t, Config{Listen: "127.0.0.1:0", Data: dir, RequestLog: log, KDF: &cheap})
	if err != nil {
		t.Fatal(err)
	}
	s := serveApp(t, a)
	t.Cleanup(func() {
		if err := s.stop(t); err != nil {
			t.Errorf("serve: %v", err)
		}
	})
	return a, strings.TrimSuffix(a.URL(), "/")
}

func TestTheProgramStartsAndKeepsItsDataPrivate(t *testing.T) {
	log := &lockedLog{}
	a, base := start(t, log)
	resp, err := http.Get(base + "/api/v1/state")
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || st["setup_required"] != true || st["product"] != product.Name {
		t.Fatalf("state: %d %v", resp.StatusCode, st)
	}

	code := a.SetupCode()
	if len(code) != 23 {
		t.Fatalf("the setup code %q", code)
	}
	setUp := func(body string, proxied bool) int {
		t.Helper()
		req, _ := http.NewRequest("POST", base+"/api/v1/setup", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CDM-Request", "1")
		req.Header.Set("Origin", base)
		if proxied {
			req.Header.Set("X-Forwarded-For", "192.0.2.7")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	// Through a proxy the code is needed (a request from this account
	// without one: TestASetupFromThisAccountNeedsNoCode).
	if status := setUp(`{"password":"a long enough password"}`, true); status != http.StatusForbidden {
		t.Fatalf("setup without the code through a proxy: %d", status)
	}
	if status := setUp(`{"setup_code":"`+code+`","password":"a long enough password"}`, true); status != http.StatusNoContent {
		t.Fatalf("setup: %d", status)
	}
	if a.SetupCode() != "" {
		t.Fatal("the setup code outlived the setup")
	}
	store := filepath.Join(a.DataDir(), standalone.StoreFile)
	raw, err := os.ReadFile(store)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{string(raw), log.String()} {
		if strings.Contains(text, code) || strings.Contains(text, strings.ReplaceAll(code, "-", "")) {
			t.Fatal("the setup code was written to the store or the log")
		}
	}
	if runtime.GOOS != "windows" {
		for path, want := range map[string]os.FileMode{a.DataDir(): 0o700, store: 0o600} {
			info, _ := os.Stat(path)
			if info.Mode().Perm() != want {
				t.Errorf("%s has mode %v, want %v", path, info.Mode().Perm(), want)
			}
		}
	}
	resp, err = http.Get(base + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Security-Policy") == "" {
		t.Fatalf("the screens: %d", resp.StatusCode)
	}
	// The log is written by a goroutine of its own, after the answer was sent
	// (internal/core/httpapi/requestlog.go): the last line may come a moment
	// after its request was answered. The test waits up to 5 seconds for the
	// fourth line, then 100 ms more, and counts again: exactly one line a
	// request, so a missing line fails it, and so does a fifth line written a
	// moment after the fourth.
	lines := strings.Count(log.String(), "\n")
	for wait := time.Now().Add(5 * time.Second); lines < 4 && time.Now().Before(wait); lines = strings.Count(log.String(), "\n") {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	lines = strings.Count(log.String(), "\n")
	if lines != 4 {
		t.Fatalf("%d log lines for 4 requests:\n%s", lines, log.String())
	}
	// The check above, before the wait, read a log whose lines may still have
	// been queued: the setup code is looked for in the whole log once more.
	if text := log.String(); strings.Contains(text, code) || strings.Contains(text, strings.ReplaceAll(code, "-", "")) {
		t.Fatal("the setup code was written to the store or the log")
	}
}

func TestAStoreSetUpMakesNoSetupCode(t *testing.T) {
	cheap := standalone.KDF{Time: 1, MemoryKiB: 64, Threads: 1}
	dir := filepath.Join(t.TempDir(), "data")
	_ = os.MkdirAll(dir, 0o700)
	store, err := standalone.OpenStore(dir, cheap)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetUp("a long enough password"); err != nil {
		t.Fatal(err)
	}
	a, err := newApp(t, Config{Listen: "127.0.0.1:0", Data: dir, RequestLog: io.Discard, KDF: &cheap})
	if err != nil {
		t.Fatal(err)
	}
	serve(t, a)
	if a.SetupCode() != "" {
		t.Fatal("a setup code was made for a store that is set up")
	}
}

// serve runs a until the test ends.
func serve(t *testing.T, a *App) {
	t.Helper()
	serveApp(t, a)
}

func TestTwoProgramsDoNotShareADataDirectory(t *testing.T) {
	cheap := standalone.KDF{Time: 1, MemoryKiB: 64, Threads: 1}
	dir := filepath.Join(t.TempDir(), "data")
	first, err := newApp(t, Config{Listen: "127.0.0.1:0", Data: dir, RequestLog: io.Discard, KDF: &cheap})
	if err != nil {
		t.Fatal(err)
	}
	firstServed := serveApp(t, first)

	_, err = newApp(t, Config{Listen: "127.0.0.1:0", Data: dir, RequestLog: io.Discard, KDF: &cheap})
	if err == nil || !strings.Contains(err.Error(), "already running") || !strings.Contains(err.Error(), dir) {
		t.Fatalf("a second program on the same data directory: %v", err)
	}
	// Another directory is no matter.
	other, err := newApp(t, Config{Listen: "127.0.0.1:0", Data: filepath.Join(t.TempDir(), "other"), RequestLog: io.Discard, KDF: &cheap})
	if err != nil {
		t.Fatal(err)
	}
	serve(t, other)

	// Once the first has stopped, the directory is free.
	if err := firstServed.stop(t); err != nil {
		t.Fatal(err)
	}
	third, err := newApp(t, Config{Listen: "127.0.0.1:0", Data: dir, RequestLog: io.Discard, KDF: &cheap})
	if err != nil {
		t.Fatalf("the directory was not let go: %v", err)
	}
	serve(t, third)
}

// TestHoldTheDataDirectory is not a test of its own: the next test runs this
// test program again with CDM_HOLD_DATA_DIR set, as a program to be killed.
func TestHoldTheDataDirectory(t *testing.T) {
	dir := os.Getenv("CDM_HOLD_DATA_DIR")
	if dir == "" {
		t.Skip("only run by TestAKilledProgramLetsItsDataDirectoryGo")
	}
	if _, err := lockDataDir(dir); err != nil {
		fmt.Println("refused:", err)
		os.Exit(1)
	}
	fmt.Println("holding")
	time.Sleep(2 * time.Minute)
	os.Exit(1)
}

func TestAKilledProgramLetsItsDataDirectoryGo(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHoldTheDataDirectory$", "-test.count=1")
	cmd.Env = append(os.Environ(), "CDM_HOLD_DATA_DIR="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// Whatever the outcome, the other program does not outlive the test.
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	line, _ := bufio.NewReader(out).ReadString('\n')
	if strings.TrimSpace(line) != "holding" {
		_ = cmd.Process.Kill()
		t.Fatalf("the other program: %q", line)
	}
	if lock, err := lockDataDir(dir); err == nil {
		_ = lock.Close()
		_ = cmd.Process.Kill()
		t.Fatal("the directory was taken while another program held it")
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	var lock closer
	deadline := time.Now().Add(5 * time.Second)
	for {
		lock, err = lockDataDir(dir)
		if err == nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("the killed program's hold was not let go: %v", err)
	}
	_ = lock.Close()
}

// fakeListener is a listener on 127.0.0.1 that says it listens elsewhere, as
// one would where "localhost" resolves to another address.
type fakeListener struct {
	net.Listener
	addr   net.Addr
	closed bool
}

func (l *fakeListener) Addr() net.Addr { return l.addr }
func (l *fakeListener) Close() error {
	l.closed = true
	return l.Listener.Close()
}

func TestAListenerOffLoopbackIsRefused(t *testing.T) {
	var made []*fakeListener
	real := listenTCP
	listenTCP = func(ip string, port int) (net.Listener, error) {
		inner, err := real(ip, port)
		if err != nil {
			return nil, err
		}
		f := &fakeListener{Listener: inner, addr: inner.Addr()}
		if ip == loopbackV6 {
			f.addr = &net.TCPAddr{IP: net.ParseIP("192.0.2.10"), Port: 8480}
		}
		made = append(made, f)
		return f, nil
	}
	t.Cleanup(func() { listenTCP = real })
	dir := filepath.Join(t.TempDir(), "data")
	_, err := newApp(t, Config{Listen: "localhost:0", Data: dir, RequestLog: io.Discard})
	if hasIPv6Loopback() && (err == nil || !strings.Contains(err.Error(), "192.0.2.10")) {
		t.Fatalf("a listener off loopback: %v", err)
	}
	for _, l := range made {
		if !l.closed {
			t.Fatal("a listener was not closed")
		}
	}
	// The refusal let the data directory go.
	listenTCP = real
	a, err := newApp(t, Config{Listen: "localhost:0", Data: dir, RequestLog: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	serve(t, a)
	for _, addr := range []string{"127.0.0.1:1", "[::1]:1", "127.5.6.7:1"} {
		tcp, _ := net.ResolveTCPAddr("tcp", addr)
		if !boundToLoopback(tcp) {
			t.Errorf("%s is loopback", addr)
		}
	}
	for _, addr := range []string{"0.0.0.0:1", "[::]:1", "192.168.1.5:1", "[::ffff:192.168.1.5]:1"} {
		tcp, _ := net.ResolveTCPAddr("tcp", addr)
		if boundToLoopback(tcp) {
			t.Errorf("%s is not loopback", addr)
		}
	}
}
