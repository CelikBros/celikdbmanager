//go:build linux

package transfer

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// gone reports whether a process has ended: it is not there, or it is a
// zombie its new parent has not reaped yet.
func gone(pid int) bool {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return true
	}
	s := string(data)
	i := strings.LastIndexByte(s, ')')
	return i < 0 || i+2 >= len(s) || s[i+2] == 'Z'
}

func waitGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !gone(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("the process %d still runs", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// startPrinting starts cmd tied to the tool and reads the process id the
// program prints first.
func startPrinting(t *testing.T, cmd *exec.Cmd) (int, func()) {
	t.Helper()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	release := tieToTool(cmd)
	if err := cmd.Start(); err != nil {
		release()
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatal(err)
	}
	return pid, release
}

// A stop kills the client's whole process group, a program the client
// started included, at once. The command is set up as the runner sets up a
// client (a WaitDelay after which the library kills the client alone): were
// the client not the leader of a group of its own, the kill of the group
// would find none, the library would kill the client alone after the delay,
// and the program it started would go on.
func TestAStopKillsTheClientsWholeGroup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "sleep 300 & echo $!; wait")
	cmd.WaitDelay = time.Second
	pid, release := startPrinting(t, cmd)
	// The program left behind, were the stop to fail, is not left in the lab.
	t.Cleanup(func() {
		if !gone(pid) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	start := time.Now()
	cancel()
	_ = cmd.Wait()
	release()
	waitGone(t, pid)
	if took := time.Since(start); took > 900*time.Millisecond {
		t.Errorf("the client and its program ended %v after the stop, want at once", took)
	}
}

// A client dies with the tool: the helper below stands for the tool, starts a
// client tied to it and is killed.
func TestAClientDiesWithTheTool(t *testing.T) {
	if os.Getenv("CELIKDBMANAGER_TIE_HELPER") == "1" {
		child := exec.CommandContext(context.Background(), "/bin/sleep", "300")
		child.Stdout = nil
		release := tieToTool(child)
		defer release()
		if err := child.Start(); err != nil {
			fmt.Println("error", err)
			os.Exit(1)
		}
		fmt.Println(child.Process.Pid)
		select {}
	}
	tool := exec.Command(os.Args[0], "-test.run=^TestAClientDiesWithTheTool$")
	tool.Env = append(os.Environ(), "CELIKDBMANAGER_TIE_HELPER=1")
	out, err := tool.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := tool.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("the helper said %q", line)
	}
	if gone(pid) {
		t.Fatal("the client is not running")
	}
	_ = tool.Process.Kill()
	_ = tool.Wait()
	waitGone(t, pid)
}

// The program is found in the fixed search path it is given, not in the
// tool's own: a plain file some account may run.
func TestTheProgramIsFoundInTheFixedSearchPath(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	write := func(dir, name string, mode os.FileMode) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(dir, name), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(a, "notrun", 0o644)
	write(b, "notrun", 0o755)
	write(b, "prog", 0o755)
	if err := os.Mkdir(filepath.Join(a, "prog"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"notrun": filepath.Join(b, "notrun"), "prog": filepath.Join(b, "prog")} {
		got, err := lookIn([]string{a, b}, name)
		if err != nil || got != want {
			t.Fatalf("%s: %q %v, want %q", name, got, err, want)
		}
	}
	for _, name := range []string{"missing", "../b/prog", "/bin/sh"} {
		if got, err := lookIn([]string{a, b}, name); err == nil {
			t.Fatalf("%s found as %q", name, got)
		}
	}
	// The tool's own PATH is not searched.
	t.Setenv("PATH", b)
	if got, err := lookIn(searchPath, "prog"); err == nil {
		t.Fatalf("found in the tool's own path: %q", got)
	}
}
