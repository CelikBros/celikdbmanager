//go:build windows || unix

package app

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// readSetupCode reads the setup code file of a data directory.
func readSetupCode(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, setupCodeFile))
	if err != nil {
		t.Fatalf("the setup code file: %v", err)
	}
	return strings.TrimSpace(string(data))
}

func setupCodeGone(t *testing.T, dir string) bool {
	t.Helper()
	_, err := os.Lstat(filepath.Join(dir, setupCodeFile))
	return errors.Is(err, fs.ErrNotExist)
}

// setUpOver sets the administrator password through the API.
func setUpOver(t *testing.T, a *App, code string) int {
	t.Helper()
	base := strings.TrimSuffix(a.URL(), "/")
	req, _ := http.NewRequest("POST", base+"/api/v1/setup",
		strings.NewReader(`{"setup_code":"`+code+`","password":"a long enough password"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CDM-Request", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// runUntil serves a until stop is called.
func runUntil(t *testing.T, a *App) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Serve(ctx) }()
	return func() {
		cancel()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Fatal("the program did not stop")
		}
	}
}

func TestTheSetupCodeIsKeptInAFileUntilSetup(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	log := &lockedLog{}
	start := func() *App {
		t.Helper()
		a, err := New(Config{Listen: "127.0.0.1:0", Data: dir, RequestLog: log, KDF: &cheapKDF})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}

	// A start before setup writes the code to the file, closed like the
	// program's other files.
	first := start()
	code := first.SetupCode()
	if len(code) != 23 || readSetupCode(t, first.DataDir()) != code || first.SetupCodeFile() != filepath.Join(first.DataDir(), setupCodeFile) {
		t.Fatalf("the setup code %q, the file holds %q", code, readSetupCode(t, first.DataDir()))
	}
	checkOwnFileClosed(t, first.SetupCodeFile())
	stopNow(t, first)

	// A new start before setup writes a new code and replaces the file.
	second := start()
	newCode := second.SetupCode()
	if newCode == code || readSetupCode(t, dir) != newCode {
		t.Fatalf("a new start: code %q, file %q, the old code %q", newCode, readSetupCode(t, dir), code)
	}
	checkOwnFileClosed(t, second.SetupCodeFile())

	// Setup removes it.
	stop := runUntil(t, second)
	if status := setUpOver(t, second, code); status != http.StatusForbidden {
		t.Fatalf("setup with the old code: %d", status)
	}
	if setupCodeGone(t, dir) {
		t.Fatal("a refused setup removed the file")
	}
	if status := setUpOver(t, second, newCode); status != http.StatusNoContent {
		t.Fatalf("setup: %d", status)
	}
	if !setupCodeGone(t, dir) {
		t.Fatal("the setup code file outlived the setup")
	}
	stop()

	// A start where the password is set removes a file left there.
	if err := os.WriteFile(filepath.Join(dir, setupCodeFile), []byte("AAAAA-AAAAA-AAAAA-AAAAA\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	third := start()
	if third.SetupCode() != "" || !setupCodeGone(t, dir) {
		t.Fatal("a start after setup kept a setup code file")
	}
	stopNow(t, third)

	// The request log never holds a code.
	for _, c := range []string{code, newCode} {
		if strings.Contains(log.String(), c) || strings.Contains(log.String(), strings.ReplaceAll(c, "-", "")) {
			t.Fatal("the request log holds a setup code")
		}
	}
}

// A setup code file that is not a plain file of the program's own is refused
// at start like the program's other files, before anything is written.
func TestASetupCodeFileThatIsNotAFileIsRefused(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(filepath.Join(dir, setupCodeFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Config{Listen: "127.0.0.1:0", Data: dir, RequestLog: &lockedLog{}, KDF: &cheapKDF}); err == nil {
		t.Fatal("a directory in the setup code file's place was taken")
	}
	// Anything else in the directory names the setup code file among the
	// program's own.
	if err := os.Remove(filepath.Join(dir, setupCodeFile)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := New(Config{Listen: "127.0.0.1:0", Data: dir, RequestLog: &lockedLog{}, KDF: &cheapKDF})
	if err == nil || !strings.Contains(err.Error(), setupCodeFile) {
		t.Fatalf("a foreign file: %v", err)
	}
}

func TestTheSetupCodeIsShownOnlyOnATerminal(t *testing.T) {
	a, err := startAt(t, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	code := a.SetupCode()
	var collected, terminal bytes.Buffer
	a.Announce(&collected, false)
	a.Announce(&terminal, true)
	for name, out := range map[string]string{"collected": collected.String(), "terminal": terminal.String()} {
		if !strings.Contains(out, "is running at "+a.URL()) || !strings.Contains(out, a.SetupCodeFile()) {
			t.Errorf("%s output: %q", name, out)
		}
	}
	if strings.Contains(collected.String(), code) || strings.Contains(collected.String(), strings.ReplaceAll(code, "-", "")) {
		t.Fatalf("the setup code was written to output that is not a terminal: %q", collected.String())
	}
	if !strings.Contains(terminal.String(), "Setup code: "+code+"\n") {
		t.Fatalf("the setup code was not shown on a terminal: %q", terminal.String())
	}
	// After setup, neither says anything of a code.
	if status := setUpOver(t, a, code); status != http.StatusNoContent {
		t.Fatalf("setup: %d", status)
	}
	collected.Reset()
	a.Announce(&collected, true)
	if strings.Contains(collected.String(), setupCodeFile) || strings.Contains(collected.String(), "Setup code") || strings.Count(collected.String(), "\n") != 1 {
		t.Fatalf("after setup: %q", collected.String())
	}

	// A file or a pipe is not a terminal.
	f, err := os.Create(filepath.Join(t.TempDir(), "out.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if IsTerminal(f) || IsTerminal(w) {
		t.Fatal("a file or a pipe was taken for a terminal")
	}
}
