package app

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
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
	if _, err := New(Config{Listen: "0.0.0.0:0", Data: t.TempDir()}); err == nil {
		t.Fatal("the program started on every address")
	}
}

// start runs the program in this process on a free loopback port.
func start(t *testing.T, log *lockedLog) (*App, string) {
	t.Helper()
	cheap := standalone.KDF{Time: 1, MemoryKiB: 64, Threads: 1}
	dir := filepath.Join(t.TempDir(), "data")
	a, err := New(Config{Listen: "127.0.0.1:0", Data: dir, Log: log, KDF: &cheap})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("serve: %v", err)
			}
		case <-time.After(20 * time.Second):
			t.Error("the program did not stop")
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

	req, _ := http.NewRequest("POST", base+"/api/v1/setup", strings.NewReader(`{"password":"a long enough password"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CDM-Request", "1")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("setup: %d", resp.StatusCode)
	}
	store := filepath.Join(a.DataDir(), standalone.StoreFile)
	if _, err := os.Stat(store); err != nil {
		t.Fatal(err)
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
	if lines := strings.Count(log.String(), "\n"); lines != 3 {
		t.Fatalf("%d log lines for 3 requests:\n%s", lines, log.String())
	}
}
