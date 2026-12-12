package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

// runToEnd runs the real command with args until it ends, and returns its exit
// code, standard output and standard error.
func runToEnd(t *testing.T, args string) (int, string, string) {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "CDM_RUN_MAIN=1", "CDM_MAIN_ARGS="+args)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var err error
	select {
	case err = <-done:
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		t.Fatalf("%q did not end: %s %s", args, stdout.String(), stderr.String())
	}
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return code, stdout.String(), stderr.String()
}

// The two ways' flags do not mix, and each refusal is one line on standard
// error with nothing on standard output.
func TestTheWaysFlagsDoNotMix(t *testing.T) {
	for args, want := range map[string]string{
		"-panel -panel-user 1000 -listen 127.0.0.1:0":     "refuses -listen with -panel",
		"-panel -panel-user 1000 -data /nowhere":          "refuses -data with -panel",
		"-panel-user 1000":                                "takes -panel-user only with -panel",
		"-http-socket /run/x/h.sock":                      "takes -http-socket only with -panel",
		"-listen 127.0.0.1:0 -control-socket /run/c.sock": "takes -control-socket only with -panel",
		"-large-answers 1":                                "takes -large-answers only with -panel",
		"-panel -panel-user 1000 -large-answers 3":        "-large-answers must be 1 or 2",
		"-panel -panel-user 1000 -large-answers 0":        "-large-answers must be 1 or 2",
	} {
		code, stdout, stderr := runToEnd(t, args)
		if code != 2 || stdout != "" || !strings.Contains(stderr, want) || strings.Count(strings.TrimSpace(stderr), "\n") != 0 {
			t.Errorf("%q: exit %d, standard output %q, standard error %q", args, code, stdout, stderr)
		}
	}
}

// The panel way without the allowed user does not start, on any system; off
// Linux it does not start at all.
func TestThePanelWayRefusesToStartWithoutWhatItNeeds(t *testing.T) {
	code, stdout, stderr := runToEnd(t, "-panel -http-socket h.sock -control-socket c.sock")
	if code != 1 || stdout != "" || !strings.Contains(stderr, "-panel-user") {
		t.Fatalf("without -panel-user: exit %d %q %q", code, stdout, stderr)
	}
	if runtime.GOOS == "linux" {
		return // the lab proves the refusals on Linux
	}
	code, stdout, stderr = runToEnd(t, "-panel -panel-user 1000 -http-socket h.sock -control-socket c.sock")
	if code != 1 || stdout != "" || !strings.Contains(stderr, "only on Linux") {
		t.Fatalf("off Linux: exit %d %q %q", code, stdout, stderr)
	}
}
