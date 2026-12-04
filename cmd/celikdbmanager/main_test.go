package main

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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

// command is the real program, started with its output collected.
type command struct {
	cmd    *exec.Cmd
	lines  chan string
	out    []string
	stderr *syncBuffer
}

// startCommand starts the program with args and waits for its first two lines
// on standard output. It is stopped at the test's end, or by stop.
func startCommand(t *testing.T, args string) *command {
	t.Helper()
	c := &command{cmd: exec.Command(os.Args[0]), lines: make(chan string, 8), stderr: &syncBuffer{}}
	c.cmd.Env = append(os.Environ(), "CDM_RUN_MAIN=1", "CDM_MAIN_ARGS="+args)
	stdout, err := c.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	c.cmd.Stderr = c.stderr
	if err := c.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.stop)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			c.lines <- sc.Text()
		}
		close(c.lines)
	}()
	for len(c.out) < 2 {
		select {
		case l, ok := <-c.lines:
			if !ok {
				t.Fatalf("the program ended: %q %s", c.out, c.stderr.String())
			}
			c.out = append(c.out, l)
		case <-time.After(30 * time.Second):
			t.Fatalf("the program said %q", c.out)
		}
	}
	return c
}

// stop ends the program and waits until its output is all in.
func (c *command) stop() {
	if c.cmd.ProcessState == nil {
		_ = c.cmd.Process.Kill()
		_ = c.cmd.Wait()
	}
}

// addr is the address the program said it runs at.
func (c *command) addr(t *testing.T) string {
	t.Helper()
	_, rest, ok := strings.Cut(c.out[0], "is running at http://")
	addr, _, ok2 := strings.Cut(rest, "/")
	if !ok || !ok2 {
		t.Fatalf("first line: %q", c.out[0])
	}
	return addr
}

// flood is the second review's flood: for a while, over 16 connections at
// once, pipelined requests to a wrong host, each with a path of 60,000 bytes.
// It returns how many requests were answered.
func flood(t *testing.T, addr string, d time.Duration) int {
	t.Helper()
	req := "GET /" + strings.Repeat("%25", 20000) + " HTTP/1.1\r\nHost: evil.example\r\n\r\n"
	var answered atomic.Int64
	var wg sync.WaitGroup
	end := time.Now().Add(d)
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(end) {
				conn, err := net.Dial("tcp", addr)
				if err != nil {
					return
				}
				done := make(chan struct{})
				go func() {
					defer close(done)
					data, _ := io.ReadAll(conn)
					answered.Add(int64(bytes.Count(data, []byte("HTTP/1.1 421 "))))
				}()
				for range 100 {
					if _, err := io.WriteString(conn, req); err != nil {
						break
					}
				}
				_ = conn.(*net.TCPConn).CloseWrite()
				<-done
				conn.Close()
			}
		}()
	}
	wg.Wait()
	return int(answered.Load())
}

// Without -log-requests the program writes no line for a request, however many
// come; with it, the review's flood (which wrote about 190 MB a second before)
// writes a bounded log: at most 20 lines of at most 266 bytes a second, and a
// line that counts what was left out.
func TestTheRequestLogIsOffUnlessAskedForAndBoundedWhenOn(t *testing.T) {
	const perSecond = 20*266 + 128
	for _, on := range []bool{false, true} {
		args := "-listen 127.0.0.1:0 -data " + filepath.Join(t.TempDir(), "data")
		if on {
			args += " -log-requests"
		}
		c := startCommand(t, args)
		start := time.Now()
		answered := flood(t, c.addr(t), 2*time.Second)
		took := time.Since(start)
		// The count of the last second comes a second later at most.
		time.Sleep(1100 * time.Millisecond)
		c.stop()
		size := len(c.stderr.String())
		bound := (int(took/time.Second) + 2) * perSecond
		t.Logf("-log-requests %v: %d requests answered in %v, %d bytes on standard error", on, answered, took, size)
		if answered < 100 {
			t.Fatalf("only %d requests were answered; the flood proves nothing", answered)
		}
		if !on && size != 0 {
			t.Fatalf("without -log-requests, standard error holds %d bytes: %.300q", size, c.stderr.String())
		}
		if on && (size > bound || !strings.Contains(c.stderr.String(), "requests not logged")) {
			t.Fatalf("with -log-requests, %d bytes (at most %d): %.2000s", size, bound, c.stderr.String())
		}
	}
}

// The program started with its output collected (pipes, as a service manager
// or a redirect collects it): where it runs is on standard output, and the
// setup code in neither standard output nor standard error, only in its file.
func TestTheCommandKeepsTheSetupCodeOutOfCollectedOutput(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	c := startCommand(t, "-listen 127.0.0.1:0 -log-requests -data "+data)
	out, lines, stderr := c.out, c.lines, c.stderr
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
