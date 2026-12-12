package mariadb

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// What the tests' private servers rest on, so that no clock, certificate or
// stopped process of the lab can hold a test run without end.
//
// The server's own client and administration program are run as root over a
// private server's socket without TLS: --skip-ssl ("mariadb Command-Line
// Client" and "mariadb-admin", MariaDB 10.11 and 11.8: "--ssl: Enable TLS for
// connection (automatically enabled with other TLS flags). Disable with
// --skip-ssl"). From MariaDB 11.4 the client asks for TLS by default and the
// server makes a certificate of its own when it has none; a lab clock that
// went back made that certificate "not yet valid" (ERROR 2026), and every
// root call failed. The driver's own connections are not made this way: they
// keep their TLS settings, and no test of TLS uses these calls. Each call has
// a time limit of its own (rootCallLimit), and the client a connection time
// limit (--connect-timeout, seconds).

// rootCallLimit bounds one call of the server's client or administration
// program in a fixture.
const rootCallLimit = 2 * time.Minute

// clientArgs are the arguments every fixture call of the server's own
// programs over a socket starts with, as user.
func clientArgs(socket, user string) []string {
	return []string{"--skip-ssl", "--connect-timeout=10", "-S", socket, "-u", user}
}

// rootCommand is the server's program (mariadb or mariadb-admin) as root over
// the socket, bounded by limit, with the arguments after the connection's.
func rootCommand(limit time.Duration, program, socket string, args ...string) (*exec.Cmd, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	cmd := exec.CommandContext(ctx, program, append(clientArgs(socket, "root"), args...)...)
	cmd.WaitDelay = 5 * time.Second
	return cmd, cancel
}

// rootRun runs the server's program as root over the socket and returns what
// it printed.
func rootRun(limit time.Duration, program, socket string, args ...string) ([]byte, error) {
	cmd, cancel := rootCommand(limit, program, socket, args...)
	defer cancel()
	return cmd.CombinedOutput()
}

// Bounds of stopping a private server (stopServer).
var (
	shutdownLimit = 30 * time.Second // the shutdown asked for, and the server's going after it
	termLimit     = 30 * time.Second // the server's going after SIGTERM
	killLimit     = 10 * time.Second // its going after SIGKILL
)

// stopServer stops a private server that daemon started (runuser, whose child
// is the server, whose process ID the server wrote to pidFile), within bounds:
// it asks for a shutdown as root over the socket and waits for the server to
// go; if the shutdown fails or the server has not gone in time, it resumes the
// server and its parent (a test may have stopped them with SIGSTOP), sends
// SIGTERM, and after a second bound SIGKILL. It never waits on the process
// without a bound. Having to signal is said with t.Log, and does not fail the
// test: the test's own result stands.
func stopServer(t *testing.T, daemon *exec.Cmd, socket, pidFile string) {
	t.Helper()
	exited := make(chan struct{})
	go func() {
		// The wait itself ends when the process does; what waits on it
		// below is bounded.
		_ = daemon.Wait()
		close(exited)
	}()
	gone := func(limit time.Duration) bool {
		select {
		case <-exited:
			return true
		case <-time.After(limit):
			return false
		}
	}
	out, err := rootRun(shutdownLimit, "mariadb-admin", socket, "shutdown")
	if err == nil && gone(shutdownLimit) {
		return
	}
	if gone(time.Second) {
		// The shutdown failed, and no server was there to stop (a test
		// stopped it already).
		return
	}
	pid := 0
	if b, rerr := os.ReadFile(pidFile); rerr == nil {
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	t.Logf("the private server did not stop when asked (%v %s); it is signalled", err, strings.TrimSpace(string(out)))
	// The signals are sent with kill(1), as the tests that stop a server
	// send theirs.
	signal := func(sig string, pids ...int) {
		args := []string{"-" + sig}
		for _, p := range pids {
			if p > 0 {
				args = append(args, strconv.Itoa(p))
			}
		}
		if len(args) > 1 {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			_ = exec.CommandContext(ctx, "kill", args...).Run()
			cancel()
		}
	}
	signal("CONT", pid, daemon.Process.Pid)
	if pid > 0 {
		signal("TERM", pid)
	} else {
		signal("TERM", daemon.Process.Pid)
	}
	if gone(termLimit) {
		t.Log("the private server ended after SIGTERM")
		return
	}
	signal("KILL", pid, daemon.Process.Pid)
	if gone(killLimit) {
		t.Log("the private server was killed (SIGKILL)")
		return
	}
	t.Logf("the private server (process %d) did not end after SIGKILL", pid)
}

// waitReady waits, at most 30 seconds, for a private server to answer root on
// its socket.
func waitReady(t *testing.T, dir, socket string) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; {
		if _, err := rootRun(10*time.Second, "mariadb", socket, "-e", "SELECT 1"); err == nil {
			return
		}
		if time.Now().After(deadline) {
			log, _ := os.ReadFile(filepath.Join(dir, "err"))
			t.Fatalf("the private server did not start:\n%s", log)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// TestTheFixturesRootCallsUseNoTLS proves on a private server that the
// fixtures' root calls over its socket negotiate no TLS (Ssl_cipher is empty
// in their session, "Server Status Variables"), and says what the server's
// client does by default on this version, without --skip-ssl.
func TestTheFixturesRootCallsUseNoTLS(t *testing.T) {
	sv := privateServerNamed(t, "cdmtest_fx_")
	if got := sv.root(t, "SELECT VARIABLE_VALUE FROM information_schema.SESSION_STATUS WHERE VARIABLE_NAME = 'SSL_CIPHER'"); got != "" {
		t.Errorf("a fixture's root call runs over TLS: Ssl_cipher %q", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), rootCallLimit)
	defer cancel()
	out, err := exec.CommandContext(ctx, "mariadb", "--connect-timeout=10", "-S", sv.socket, "-u", "root", "-N", "-B", "-e",
		"SELECT VARIABLE_VALUE FROM information_schema.SESSION_STATUS WHERE VARIABLE_NAME = 'SSL_CIPHER'").CombinedOutput()
	t.Logf("the client without --skip-ssl: Ssl_cipher %q, %v", strings.TrimSpace(string(out)), err)
}
