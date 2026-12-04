package main

import (
	"bufio"
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestMain runs the program itself when the test program is started with
// CDM_RUN_MAIN set, so that a test can start the real command.
func TestMain(m *testing.M) {
	if os.Getenv("CDM_RUN_MAIN") == "1" {
		os.Args = append([]string{"celikdbmanager"}, strings.Fields(os.Getenv("CDM_MAIN_ARGS"))...)
		main()
		return
	}
	os.Exit(m.Run())
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// The program started with its output collected (pipes, as a service manager
// or a redirect collects it): where it runs is on standard output, the request
// log on standard error, and the setup code in neither, only in its file.
func TestTheCommandKeepsTheSetupCodeOutOfCollectedOutput(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "CDM_RUN_MAIN=1", "CDM_MAIN_ARGS=-listen 127.0.0.1:0 -data "+data)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := &syncBuffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	lines := make(chan string, 8)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	var out []string
	for len(out) < 2 {
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatalf("the program ended: %q %s", out, stderr.String())
			}
			out = append(out, l)
		case <-time.After(30 * time.Second):
			t.Fatalf("the program said %q", out)
		}
	}
	if !strings.Contains(out[0], "is running at http://127.0.0.1:") {
		t.Fatalf("first line: %q", out[0])
	}
	resolved, err := filepath.EvalSymlinks(data)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(resolved, "setup-code.txt")
	if !strings.HasSuffix(out[1], file) {
		t.Fatalf("second line: %q, want the file %s", out[1], file)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	code := strings.TrimSpace(string(raw))
	if len(code) != 23 {
		t.Fatalf("the file holds %q", raw)
	}
	// Give the program a moment to write anything more.
	select {
	case l := <-lines:
		out = append(out, l)
	case <-time.After(300 * time.Millisecond):
	}
	for _, text := range []string{strings.Join(out, "\n"), stderr.String()} {
		if strings.Contains(text, code) || strings.Contains(text, strings.ReplaceAll(code, "-", "")) {
			t.Fatalf("the setup code was written to collected output: %q", text)
		}
	}
}
