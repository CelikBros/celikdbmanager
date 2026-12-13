//go:build linux

package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/CelikBros/celikdbmanager/internal/core/control"
	"github.com/CelikBros/celikdbmanager/internal/core/httpapi"
)

// The panel way on the real system, in the lab, as root: three accounts of
// its own (the program's, the panel's and another one that is a member of the
// panel's group, so that only the peer check keeps it out), the program in a
// process of its own under its account, clients in processes of their own
// under each account, the sockets handed over for real, and the real engines.
// The accounts are made for the test and removed after it.

const (
	acctTool  = "cdmtest_ptool"
	acctPanel = "cdmtest_ppanel"
	acctOther = "cdmtest_pother"
)

type labAccount struct {
	name     string
	uid, gid uint32
	groups   []uint32
}

func (a *labAccount) cred() *syscall.SysProcAttr {
	if a == nil {
		return nil // root, as the test runs
	}
	return &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: a.uid, Gid: a.gid, Groups: a.groups}}
}

func runQuiet(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %v: %v: %s", name, args, err, out)
	}
	return nil
}

func removeAccount(name string) {
	_ = runQuiet("userdel", name)
	_ = runQuiet("groupdel", name)
}

// labAccounts makes the three accounts, and removes them at the test's end,
// checking that they are gone.
func labAccounts(t *testing.T) (tool, pnl, other *labAccount) {
	t.Helper()
	names := []string{acctOther, acctPanel, acctTool}
	for _, n := range names {
		removeAccount(n) // a run that was cut short
	}
	t.Cleanup(func() {
		for _, n := range names {
			removeAccount(n)
			if runQuiet("getent", "passwd", n) == nil || runQuiet("getent", "group", n) == nil {
				t.Errorf("the account %s is left behind", n)
			}
		}
	})
	common := []string{"--system", "--user-group", "--no-create-home", "--shell", "/usr/sbin/nologin"}
	for _, c := range []struct {
		name  string
		extra []string
	}{{acctTool, nil}, {acctPanel, nil}, {acctOther, []string{"-G", acctPanel}}} {
		if err := runQuiet("useradd", append(append(common, c.extra...), c.name)...); err != nil {
			t.Fatal(err)
		}
	}
	look := func(name string) *labAccount {
		u, err := user.Lookup(name)
		if err != nil {
			t.Fatal(err)
		}
		uid, _ := strconv.ParseUint(u.Uid, 10, 32)
		gid, _ := strconv.ParseUint(u.Gid, 10, 32)
		return &labAccount{name: name, uid: uint32(uid), gid: uint32(gid), groups: []uint32{uint32(gid)}}
	}
	tool, pnl, other = look(acctTool), look(acctPanel), look(acctOther)
	other.groups = append(other.groups, pnl.gid)
	return tool, pnl, other
}

// labFixture is a folder every account may enter, holding a copy of the test
// program every account may run, and the folder the program makes its sockets
// in: the program's own, in the panel's group, with the setgid bit, so that
// the sockets are the panel's group's and nobody else's.
type labFixture struct {
	dir, exe, sock string
}

func newLabFixture(t *testing.T, tool, pnl *labAccount) *labFixture {
	t.Helper()
	dir, err := os.MkdirTemp("", "cdmtest-panel-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	fx := &labFixture{dir: dir, exe: filepath.Join(dir, "app.test"), sock: filepath.Join(dir, "sock")}
	src, err := os.ReadFile(self(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fx.exe, src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(fx.sock, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(fx.sock, int(tool.uid), int(pnl.gid)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(fx.sock, 0o750|os.ModeSetgid); err != nil {
		t.Fatal(err)
	}
	return fx
}

// labChild is a test program running TestPanelLabChild in a process of its
// own, its standard output read line by line.
type labChild struct {
	t      *testing.T
	cmd    *exec.Cmd
	lines  chan string
	stderr *bytes.Buffer
	out    []string
	done   chan error
}

func startLabChild(t *testing.T, exe string, env []string, attr *syscall.SysProcAttr, files ...*os.File) *labChild {
	t.Helper()
	c := &labChild{t: t, lines: make(chan string, 64), stderr: &bytes.Buffer{}, done: make(chan error, 1)}
	c.cmd = exec.Command(exe, "-test.run=^TestPanelLabChild$", "-test.count=1", "-test.v", "-test.timeout=5m")
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "LISTEN_") && !strings.HasPrefix(kv, "CDM_PANEL_") {
			c.cmd.Env = append(c.cmd.Env, kv)
		}
	}
	c.cmd.Env = append(c.cmd.Env, env...)
	c.cmd.SysProcAttr = attr
	c.cmd.Dir = "/"
	c.cmd.ExtraFiles = files
	c.cmd.Stderr = c.stderr
	stdout, err := c.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			c.lines <- sc.Text()
		}
		close(c.lines)
		c.done <- c.cmd.Wait()
	}()
	t.Cleanup(func() {
		if c.cmd.ProcessState == nil {
			_ = c.cmd.Process.Kill()
		}
	})
	return c
}

// wait returns the first line that starts with one of the prefixes.
func (c *labChild) wait(d time.Duration, prefixes ...string) string {
	c.t.Helper()
	timer := time.After(d)
	for {
		select {
		case l, ok := <-c.lines:
			if !ok {
				c.t.Fatalf("the child ended without %q: %q %s", prefixes, c.out, c.stderr)
			}
			c.out = append(c.out, l)
			for _, p := range prefixes {
				if strings.HasPrefix(l, p) {
					return l
				}
			}
		case <-timer:
			c.t.Fatalf("the child did not say %q: %q %s", prefixes, c.out, c.stderr)
		}
	}
}

// end waits for the child to end, reading what is left of its output.
func (c *labChild) end(d time.Duration) error {
	c.t.Helper()
	timer := time.After(d)
	for {
		select {
		case l, ok := <-c.lines:
			if ok {
				c.out = append(c.out, l)
				continue
			}
			return <-c.done
		case <-timer:
			c.t.Fatalf("the child did not end: %q %s", c.out, c.stderr)
		}
	}
}

// clientResult runs a client in a process of its own under acct (nil: root)
// that sends one request to a socket, and returns what became of it:
// "ANSWERED <status line>", or "RESET" or "EPIPE" for a connection closed
// with the request unread, or something else.
func clientResult(t *testing.T, fx *labFixture, acct *labAccount, sock, kind string) string {
	t.Helper()
	c := startLabChild(t, fx.exe, []string{"CDM_PANEL_CHILD=client", "CDM_PANEL_SOCKET=" + sock, "CDM_PANEL_REQUEST=" + kind}, acct.cred())
	line := c.wait(30*time.Second, "RESULT ")
	_ = c.end(30 * time.Second)
	return strings.TrimPrefix(line, "RESULT ")
}

// checkOnlyThePanelIsServed asks each socket from each account.
func checkOnlyThePanelIsServed(t *testing.T, fx *labFixture, httpSock, ctlSock string, tool, pnl, other *labAccount) {
	t.Helper()
	for _, s := range []struct{ path, kind string }{{httpSock, "http"}, {ctlSock, "control"}} {
		if got := clientResult(t, fx, pnl, s.path, s.kind); !strings.HasPrefix(got, "ANSWERED HTTP/1.1 200") {
			t.Fatalf("the panel's account on the %s socket: %s", s.kind, got)
		}
		for name, acct := range map[string]*labAccount{"another account of the panel's group": other, "root": nil, "the program's own account": tool} {
			got := clientResult(t, fx, acct, s.path, s.kind)
			if got != "RESET" && got != "EPIPE" {
				t.Fatalf("%s on the %s socket: %s (want the connection closed with the request unread)", name, s.kind, got)
			}
			t.Logf("%s on the %s socket: %s", name, s.kind, got)
		}
	}
}

// engineSessions counts the sessions of the users the panel way signs in as
// (panelEngines) on each engine, as the engines themselves list them.
func engineSessions(t *testing.T, env map[string]string) (pg, maria int) {
	t.Helper()
	count := func(name string, args ...string) int {
		out, err := exec.Command(name, args...).Output()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		n, err := strconv.Atoi(strings.TrimSpace(string(out)))
		if err != nil {
			t.Fatalf("%s: %q", name, out)
		}
		return n
	}
	// PostgreSQL's pg_stat_activity, one row per server process
	// (monitoring-stats.html, "pg_stat_activity"); MariaDB's
	// information_schema.PROCESSLIST, one row per connection.
	pg = count("runuser", "-u", "postgres", "--", "psql", "-p", env["PG_PORT"], "-qAt", "-c",
		"SELECT count(*) FROM pg_stat_activity WHERE usename = '"+plainUser()+"'")
	maria = count("mariadb", "--protocol=socket", "-N", "-e",
		"SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE USER = '"+panelMariaUser+"'")
	return pg, maria
}

func waitFor(d time.Duration, ok func() bool) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if ok() {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return ok()
}

// The whole path, with sockets the program makes: the sockets' files, the
// peer check on both from four accounts, a sign-in registered over the control
// socket and used through the HTTP socket against both engines, ended over the
// control socket; then the stop, with a statement running and sessions open:
// it is quick, removes the sockets and closes every engine session.
func TestThePanelWayOnTheRealSystem(t *testing.T) {
	needRoot(t)
	env := lab(t)
	tool, pnl, other := labAccounts(t)
	fx := newLabFixture(t, tool, pnl)
	httpSock, ctlSock := filepath.Join(fx.sock, "http.sock"), filepath.Join(fx.sock, "control.sock")
	makePanelDatabase(t, env)
	pg0, maria0 := engineSessions(t, env)

	srv := startLabChild(t, fx.exe, []string{"CDM_PANEL_CHILD=serve", "CDM_PANEL_ALLOWED=" + strconv.Itoa(int(pnl.uid)),
		"CDM_PANEL_HTTP=" + httpSock, "CDM_PANEL_CONTROL=" + ctlSock}, tool.cred())
	ready := srv.wait(60*time.Second, "READY", "REFUSED")
	if !strings.HasPrefix(ready, "READY") || !strings.Contains(ready, "the HTTP socket "+httpSock) ||
		!strings.Contains(ready, fmt.Sprintf("only user id %d may connect", pnl.uid)) {
		t.Fatalf("start: %s", ready)
	}
	for _, s := range []string{httpSock, ctlSock} {
		var st unix.Stat_t
		if err := unix.Lstat(s, &st); err != nil {
			t.Fatal(err)
		}
		if st.Mode&unix.S_IFMT != unix.S_IFSOCK || st.Mode&0o7777 != 0o660 || st.Uid != tool.uid || st.Gid != pnl.gid {
			t.Fatalf("%s: mode %#o, owner %d:%d", s, st.Mode, st.Uid, st.Gid)
		}
	}
	checkOnlyThePanelIsServed(t, fx, httpSock, ctlSock, tool, pnl, other)

	flow := startLabChild(t, fx.exe, []string{"CDM_PANEL_CHILD=flow", "CDM_PANEL_HTTP=" + httpSock, "CDM_PANEL_CONTROL=" + ctlSock}, pnl.cred())
	flow.wait(5*time.Minute, "HOLDING")
	checkThePanelWayWroteNothing(t, tool, srv.cmd.Process.Pid, fx.sock, httpSock, ctlSock)
	pg1, maria1 := engineSessions(t, env)
	if pg1 <= pg0 || maria1 <= maria0 {
		t.Fatalf("the held sign-ins have no engine sessions: PostgreSQL %d then %d, MariaDB %d then %d", pg0, pg1, maria0, maria1)
	}

	start := time.Now()
	if err := srv.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := srv.end(60 * time.Second); err != nil {
		t.Fatalf("the program's end: %v %q %s", err, srv.out, srv.stderr)
	}
	took := time.Since(start)
	if !strings.Contains(strings.Join(srv.out, "\n"), "STOPPED <nil>") {
		t.Fatalf("the stop: %q", srv.out)
	}
	// Ending every sign-in first cuts the running statement, so the stop
	// does not wait for it, nor for the server's 10 seconds.
	if took > 8*time.Second {
		t.Fatalf("the stop took %v with a statement running", took)
	}
	for _, s := range []string{httpSock, ctlSock} {
		if _, err := os.Lstat(s); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s is left after the stop: %v", s, err)
		}
	}
	if err := flow.end(2 * time.Minute); err != nil || !strings.Contains(strings.Join(flow.out, "\n"), "--- PASS: TestPanelLabChild") {
		t.Fatalf("the flow: %v %q %s", err, flow.out, flow.stderr)
	}
	if !waitFor(10*time.Second, func() bool { pg, maria := engineSessions(t, env); return pg == pg0 && maria == maria0 }) {
		pg, maria := engineSessions(t, env)
		t.Fatalf("engine sessions left after the stop: PostgreSQL %d (before %d), MariaDB %d (before %d)", pg, pg0, maria, maria0)
	}
	t.Logf("stopped in %v; engine sessions PostgreSQL %d→%d→%d, MariaDB %d→%d→%d", took, pg0, pg1, pg0, maria0, maria1, maria0)
}

// Socket activation with real descriptors: this test is the service manager.
// It makes the two listening sockets, and starts the program with them as
// descriptors 3 and 4, LISTEN_FDS and LISTEN_FDNAMES set; the program's
// process sets LISTEN_PID to its own id and runs itself again with exec(2),
// which keeps its id and its descriptors, so that LISTEN_PID names the process
// as it starts, as the service manager sets it between fork(2) and exec(2).
func TestThePanelWayTakesTheSocketsTheServiceManagerHandsOver(t *testing.T) {
	needRoot(t)
	tool, pnl, other := labAccounts(t)
	fx := newLabFixture(t, tool, pnl)
	act := filepath.Join(fx.dir, "act")
	if err := os.Mkdir(act, 0o755); err != nil {
		t.Fatal(err)
	}
	listen := func(name string) (*net.UnixListener, *os.File, string) {
		path := filepath.Join(act, name)
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		// Anyone may connect: only the peer check keeps them out.
		if err := os.Chmod(path, 0o666); err != nil {
			t.Fatal(err)
		}
		f, err := l.File()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close(); _ = l.Close() })
		return l, f, path
	}
	_, ctlFile, ctlSock := listen("control.sock")
	_, httpFile, httpSock := listen("http.sock")

	srv := startLabChild(t, fx.exe, []string{"CDM_PANEL_CHILD=serve", "CDM_PANEL_ALLOWED=" + acctPanel, "CDM_PANEL_SET_LISTEN_PID=1",
		"LISTEN_FDS=2", "LISTEN_FDNAMES=control:http"}, tool.cred(), ctlFile, httpFile)
	ready := srv.wait(60*time.Second, "READY", "REFUSED")
	if !strings.HasPrefix(ready, "READY") || strings.Count(ready, "handed over by the service manager") != 2 {
		t.Fatalf("start: %s", ready)
	}
	// What was handed over is for the program alone: the variables are gone.
	if !strings.Contains(strings.Join(srv.out, "\n"), "LISTEN_ENV=\n") {
		t.Fatalf("the service manager's variables are left: %q", srv.out)
	}
	checkOnlyThePanelIsServed(t, fx, httpSock, ctlSock, tool, pnl, other)
	if err := srv.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := srv.end(60 * time.Second); err != nil || !strings.Contains(strings.Join(srv.out, "\n"), "STOPPED <nil>") {
		t.Fatalf("the stop: %v %q", err, srv.out)
	}
	// The sockets are the service manager's: the program leaves their files.
	for _, s := range []string{httpSock, ctlSock} {
		if _, err := os.Lstat(s); err != nil {
			t.Fatalf("%s was removed by the program: %v", s, err)
		}
	}
	// Handed a socket that is not a Unix one, it does not start.
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tcpFile, _ := tcp.(*net.TCPListener).File()
	t.Cleanup(func() { _ = tcpFile.Close(); _ = tcp.Close() })
	srv = startLabChild(t, fx.exe, []string{"CDM_PANEL_CHILD=serve", "CDM_PANEL_ALLOWED=" + acctPanel, "CDM_PANEL_SET_LISTEN_PID=1",
		"LISTEN_FDS=2", "LISTEN_FDNAMES=control:http"}, tool.cred(), ctlFile, tcpFile)
	if got := srv.wait(60*time.Second, "READY", "REFUSED"); !strings.Contains(got, "not a Unix socket") {
		t.Fatalf("a TCP socket handed over: %s", got)
	}
	_ = srv.end(30 * time.Second)

	// Handed a socket and given a path for it as well, it does not start,
	// and makes nothing at the path.
	made := filepath.Join(fx.sock, "h.sock")
	srv = startLabChild(t, fx.exe, []string{"CDM_PANEL_CHILD=serve", "CDM_PANEL_ALLOWED=" + acctPanel, "CDM_PANEL_SET_LISTEN_PID=1",
		"LISTEN_FDS=2", "LISTEN_FDNAMES=control:http", "CDM_PANEL_HTTP=" + made}, tool.cred(), ctlFile, httpFile)
	got := srv.wait(60*time.Second, "READY", "REFUSED")
	if !strings.HasPrefix(got, "REFUSED") || !strings.Contains(got, "handed the http socket by the service manager and given -http-socket as well") {
		t.Fatalf("a socket handed over and a path for it: %s", got)
	}
	_ = srv.end(30 * time.Second)
	if _, err := os.Lstat(made); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused start made %s: %v", made, err)
	}
}

// What the start refuses, for real: a setuid bit in effect, a capability, a
// user namespace in which the allowed user has no id (so that every other
// account's connection would come with the overflow id), and the overflow id
// itself named as the allowed user.
func TestThePanelWayRefusesPrivilegeAndBlindnessForReal(t *testing.T) {
	needRoot(t)
	tool, pnl, other := labAccounts(t)
	fx := newLabFixture(t, tool, pnl)
	base := []string{"CDM_PANEL_CHILD=serve", "CDM_PANEL_ALLOWED=" + strconv.Itoa(int(pnl.uid)),
		"CDM_PANEL_HTTP=" + filepath.Join(fx.sock, "h.sock"), "CDM_PANEL_CONTROL=" + filepath.Join(fx.sock, "c.sock")}
	refused := func(name string, env []string, attr *syscall.SysProcAttr, exe, want string) {
		t.Helper()
		c := startLabChild(t, exe, env, attr)
		got := c.wait(60*time.Second, "READY", "REFUSED")
		_ = c.cmd.Process.Signal(syscall.SIGTERM)
		_ = c.end(30 * time.Second)
		if !strings.HasPrefix(got, "REFUSED") || !strings.Contains(got, want) {
			t.Fatalf("%s: %s, want a refusal saying %q", name, got, want)
		}
		t.Logf("%s: %s", name, got)
	}

	suid := filepath.Join(setuidDir(t, fx.dir), "suid.test")
	src, err := os.ReadFile(fx.exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(suid, src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(suid, int(tool.uid), int(tool.gid)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(suid, 0o755|os.ModeSetuid); err != nil {
		t.Fatal(err)
	}
	refused("a setuid bit", base, other.cred(), suid, "setuid")

	caps := tool.cred()
	caps.AmbientCaps = []uintptr{unix.CAP_NET_BIND_SERVICE}
	refused("a capability", base, caps, fx.exe, "capabilities")

	userns := &syscall.SysProcAttr{
		Cloneflags:                 syscall.CLONE_NEWUSER,
		UidMappings:                []syscall.SysProcIDMap{{ContainerID: int(tool.uid), HostID: int(tool.uid), Size: 1}},
		GidMappings:                []syscall.SysProcIDMap{{ContainerID: int(tool.gid), HostID: int(tool.gid), Size: 1}},
		GidMappingsEnableSetgroups: false,
		Credential:                 &syscall.Credential{Uid: tool.uid, Gid: tool.gid, NoSetGroups: true},
	}
	refused("a private user namespace", base, userns, fx.exe, "no mapping in the user namespace")

	refused("the overflow id", append(base[:1:1], "CDM_PANEL_ALLOWED=65534", base[2], base[3]), tool.cred(), fx.exe, "cannot show")
	refused("no socket", base[:2], tool.cred(), fx.exe, "has no http socket")
	if entries, _ := os.ReadDir(fx.sock); len(entries) != 0 {
		t.Fatalf("a refused start left %v", entries)
	}
}

// setuidDir gives a folder, readable by every account, on a file system where
// a setuid bit takes effect: the fixture's own when it is one, otherwise a new
// one in a common place (a temporary-files folder is often mounted nosuid).
func setuidDir(t *testing.T, own string) string {
	t.Helper()
	honoured := func(dir string) bool {
		var fs unix.Statfs_t
		return unix.Statfs(dir, &fs) == nil && fs.Flags&unix.ST_NOSUID == 0
	}
	if honoured(own) {
		return own
	}
	for _, parent := range []string{"/var/tmp", "/var/lib", "/opt"} {
		if !honoured(parent) {
			continue
		}
		dir, err := os.MkdirTemp(parent, "cdmtest-panel-suid-")
		if err != nil {
			continue
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	t.Fatalf("no folder on a file system that honours a setuid bit; the setuid case cannot be tried")
	return ""
}

// An idle sign-in is ended by the program's own sweep with no request at all:
// its engine session closes, as the engine itself lists its sessions, while
// nothing is asked of the program; a request after it is refused. The
// program's registry runs on a clock sixty times as fast (CDM_PANEL_CLOCK_RATE),
// so that the shortest idle limit, two minutes, passes in two seconds.
func TestThePanelWaySweepsAnIdleSigninForReal(t *testing.T) {
	needRoot(t)
	env := lab(t)
	tool, pnl, _ := labAccounts(t)
	fx := newLabFixture(t, tool, pnl)
	httpSock, ctlSock := filepath.Join(fx.sock, "http.sock"), filepath.Join(fx.sock, "control.sock")
	pg0, _ := engineSessions(t, env)
	srv := startLabChild(t, fx.exe, []string{"CDM_PANEL_CHILD=serve", "CDM_PANEL_ALLOWED=" + acctPanel, "CDM_PANEL_CLOCK_RATE=60",
		"CDM_PANEL_HTTP=" + httpSock, "CDM_PANEL_CONTROL=" + ctlSock}, tool.cred())
	if got := srv.wait(60*time.Second, "READY", "REFUSED"); !strings.HasPrefix(got, "READY") {
		t.Fatalf("start: %s", got)
	}
	swept := filepath.Join(fx.dir, "swept")
	idle := startLabChild(t, fx.exe, []string{"CDM_PANEL_CHILD=idle", "CDM_PANEL_HTTP=" + httpSock, "CDM_PANEL_CONTROL=" + ctlSock,
		"CDM_PANEL_SWEPT=" + swept}, pnl.cred())
	idle.wait(2*time.Minute, "OPENED")
	opened := time.Now()
	if pg, _ := engineSessions(t, env); pg <= pg0 {
		t.Fatalf("the opened sign-in has no engine session: %d, before %d", pg, pg0)
	}
	if !waitFor(30*time.Second, func() bool { pg, _ := engineSessions(t, env); return pg == pg0 }) {
		t.Fatal("the idle sign-in's engine session was not closed without a request")
	}
	t.Logf("the engine session closed %v after the sign-in fell idle, with no request", time.Since(opened).Round(100*time.Millisecond))
	if err := os.WriteFile(swept, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := idle.end(2 * time.Minute); err != nil || !strings.Contains(strings.Join(idle.out, "\n"), "--- PASS: TestPanelLabChild") {
		t.Fatalf("the idle sign-in's side: %v %q %s", err, idle.out, idle.stderr)
	}
	if err := srv.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := srv.end(60 * time.Second); err != nil || !strings.Contains(strings.Join(srv.out, "\n"), "STOPPED <nil>") {
		t.Fatalf("the stop: %v %q", err, srv.out)
	}
}

// TestPanelLabChild is not a test of its own: the tests above run it in
// processes of their own, as the program, a client, or the panel's flow.
func TestPanelLabChild(t *testing.T) {
	switch os.Getenv("CDM_PANEL_CHILD") {
	case "serve":
		childServe(t)
	case "client":
		childClient()
	case "flow":
		childFlow(t, lab(t))
	case "idle":
		childIdle(t, lab(t))
	case "register":
		childRegister(t)
	case "shapes":
		childShapes(t)
	default:
		t.Skip("only run by the panel way's lab tests")
	}
}

func childServe(t *testing.T) {
	if os.Getenv("CDM_PANEL_SET_LISTEN_PID") == "1" {
		_ = os.Unsetenv("CDM_PANEL_SET_LISTEN_PID")
		_ = os.Setenv("LISTEN_PID", strconv.Itoa(os.Getpid()))
		exe, err := os.Executable()
		if err == nil {
			err = syscall.Exec(exe, os.Args, os.Environ())
		}
		t.Fatalf("exec: %v", err)
	}
	if r := os.Getenv("CDM_PANEL_CLOCK_RATE"); r != "" {
		rate, err := strconv.Atoi(r)
		if err != nil || rate < 1 {
			t.Fatalf("CDM_PANEL_CLOCK_RATE: %q", r)
		}
		start := time.Now()
		panelClock = func() time.Time { return start.Add(time.Since(start) * time.Duration(rate)) }
		panelSweepEvery = 200 * time.Millisecond
	}
	a, err := NewPanel(PanelConfig{AllowedUser: os.Getenv("CDM_PANEL_ALLOWED"),
		HTTPSocket: os.Getenv("CDM_PANEL_HTTP"), ControlSocket: os.Getenv("CDM_PANEL_CONTROL")})
	if err != nil {
		fmt.Println("REFUSED:", err)
		return
	}
	fmt.Println("LISTEN_ENV=" + os.Getenv("LISTEN_PID") + os.Getenv("LISTEN_FDS") + os.Getenv("LISTEN_FDNAMES"))
	var said strings.Builder
	a.Announce(&said)
	fmt.Print("READY ", said.String())
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	fmt.Println("STOPPED", a.Serve(ctx))
}

// childClient sends one request and says what became of it.
func childClient() {
	req := "GET /api/v1/state HTTP/1.1\r\nHost: 127.0.0.1:9\r\nConnection: close\r\n\r\n"
	if os.Getenv("CDM_PANEL_REQUEST") == "control" {
		req = "POST " + control.PathAbout + " HTTP/1.1\r\nHost: control\r\nContent-Type: application/json\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}"
	}
	c, err := net.Dial("unix", os.Getenv("CDM_PANEL_SOCKET"))
	if err != nil {
		fmt.Println("RESULT CONNECT", err)
		return
	}
	defer c.Close()
	if _, err := io.WriteString(c, req); err != nil {
		if errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) {
			fmt.Println("RESULT EPIPE")
		} else {
			fmt.Println("RESULT WRITE", err)
		}
		return
	}
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	line, err := bufio.NewReader(c).ReadString('\n')
	switch {
	case err == nil:
		fmt.Println("RESULT ANSWERED", strings.TrimSpace(line))
	case errors.Is(err, syscall.ECONNRESET):
		fmt.Println("RESULT RESET")
	case errors.Is(err, io.EOF):
		fmt.Println("RESULT EOF")
	default:
		fmt.Println("RESULT READ", err)
	}
}

// childRegister sends one registration (CDM_PANEL_REGISTRATION, JSON) over the
// control socket and says its answer, then how many sign-ins the program holds.
func childRegister(t *testing.T) {
	ctl := unixClient(os.Getenv("CDM_PANEL_CONTROL"))
	post := func(path, body string) (int, map[string]any) {
		resp, err := ctl.Post("http://control"+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return resp.StatusCode, out
	}
	status, out := post(control.PathRegister, os.Getenv("CDM_PANEL_REGISTRATION"))
	code := ""
	if e, ok := out["error"].(map[string]any); ok {
		code, _ = e["code"].(string)
	}
	fmt.Println("REGISTERED", status, code)
	_, about := post(control.PathAbout, "{}")
	fmt.Println("SIGNINS", about["signins"])
}

// unixClient is an HTTP client whose every connection goes to sock.
func unixClient(sock string) *http.Client {
	return &http.Client{Timeout: 2 * time.Minute, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sock)
		},
	}}
}

// bindingTransport adds a sign-in's binding to every request, as the panel's
// door does.
type bindingTransport struct {
	base    http.RoundTripper
	binding string
}

func (b *bindingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set(httpapi.BindingHeader, b.binding)
	return b.base.RoundTrip(r)
}

// panelBrowser is the screens of one sign-in, through the panel's door: its
// origin is http://127.0.0.1:9, which the program checks the Host and
// Origin headers against.
func panelBrowser(t *testing.T, sock, binding string) *browser {
	b := newBrowser(t, "http://127.0.0.1:9")
	b.client = &http.Client{Timeout: 2 * time.Minute, Transport: &bindingTransport{base: unixClient(sock).Transport, binding: binding}}
	return b
}

// childIdle registers a sign-in on PostgreSQL with the shortest idle limit,
// opens it, says OPENED, and then asks nothing until the test has seen its
// engine session closed (the file CDM_PANEL_SWEPT appears); then a request
// with its binding must be refused.
func childIdle(t *testing.T, env map[string]string) {
	httpSock, ctlSock := os.Getenv("CDM_PANEL_HTTP"), os.Getenv("CDM_PANEL_CONTROL")
	var pg panelEngine
	for _, e := range panelEngines(t, env) {
		if e.driver == "postgresql" {
			pg = e
		}
	}
	binding := newBindingText(t)
	reg := panelRegistration(binding, "lab")
	reg["driver"], reg["values"], reg["idle"] = pg.driver, pg.values, 120
	reg["secrets"] = map[string]string{"password": pg.password}
	data, _ := json.Marshal(reg)
	resp, err := unixClient(ctlSock).Post("http://control"+control.PathRegister, "application/json", bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register: %d %v", resp.StatusCode, out)
	}
	b := panelBrowser(t, httpSock, binding)
	b.must("POST", "/api/v1/connections/"+out["connection"].(string)+"/open", nil, http.StatusOK, nil)
	fmt.Println("OPENED")
	deadline := time.Now().Add(90 * time.Second)
	for {
		if _, err := os.Stat(os.Getenv("CDM_PANEL_SWEPT")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the test did not see the engine session closed")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if status, body := b.call("GET", "/api/v1/connections", nil); status != http.StatusUnauthorized {
		t.Fatalf("a request after the sweep: %d %s", status, body)
	}
}

// childFlow is the panel and its people: for each engine, a sign-in
// registered over the control socket, used through the HTTP socket (open, a
// table made in the user's database, listed, read, removed), and ended; the
// registrations the drivers refuse, with their codes; then two sign-ins held
// open, one with a statement running, until the program stops. Each sign-in
// has one connection to its server (the registration's default), so each
// console is closed before the next piece of work: an open console holds it.
func childFlow(t *testing.T, env map[string]string) {
	httpSock, ctlSock := os.Getenv("CDM_PANEL_HTTP"), os.Getenv("CDM_PANEL_CONTROL")
	ctl := unixClient(ctlSock)
	var answers []string
	post := func(path string, body any) (int, map[string]any) {
		t.Helper()
		data, _ := json.Marshal(body)
		resp, err := ctl.Post("http://control"+path, "application/json", bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		answers = append(answers, string(raw))
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s: %v %s", path, err, raw)
		}
		return resp.StatusCode, out
	}
	register := func(e panelEngine, binding string) string {
		t.Helper()
		reg := panelRegistration(binding, "lab")
		reg["driver"], reg["values"] = e.driver, e.values
		reg["secrets"] = map[string]string{"password": e.password}
		status, out := post(control.PathRegister, reg)
		if status != http.StatusCreated {
			t.Fatalf("register %s: %d %v", e.name, status, out)
		}
		return out["connection"].(string)
	}
	var browsers []*browser
	var bindings []string
	// run runs a script in a console of its own, closed after it.
	run := func(b *browser, id string, path []string, script string) {
		t.Helper()
		c := b.console(id, path)
		b.run(c, script)
		b.must("DELETE", c, nil, http.StatusNoContent, nil)
	}
	for _, e := range panelEngines(t, env) {
		binding := newBindingText(t)
		bindings = append(bindings, binding)
		id := register(e, binding)
		b := panelBrowser(t, httpSock, binding)
		browsers = append(browsers, b)
		conn := "/api/v1/connections/" + id
		status, list := b.call("GET", "/api/v1/connections", nil)
		if status != http.StatusOK || !strings.Contains(string(list), id) {
			t.Fatalf("%s: the connections: %d %s", e.name, status, list)
		}
		var opened struct {
			Server struct{ User string }
		}
		b.must("POST", conn+"/open", nil, http.StatusOK, &opened)
		if opened.Server.User != e.values["user"] {
			t.Fatalf("%s: open: %+v", e.name, opened)
		}
		checkThePanelWayRefusesTransfers(t, b, id, e.scope)
		run(b, id, e.scope, e.table+";\nINSERT INTO items VALUES (1, 'alpha', NULL), (2, 'beta', 'b')")
		var objects struct {
			Objects []struct{ Name, Kind string }
		}
		b.must("POST", conn+"/list", map[string]any{"path": e.scope}, http.StatusOK, &objects)
		found := false
		for _, o := range objects.Objects {
			found = found || o.Name == "items" && o.Kind == "table"
		}
		if !found {
			t.Fatalf("%s: list: %+v", e.name, objects)
		}
		var read struct {
			Rows [][]struct{ Text string }
		}
		b.must("POST", conn+"/read", map[string]any{"relation": map[string]any{"path": e.scope, "kind": "table", "name": "items"},
			"sort": []map[string]any{{"column": "id"}}}, http.StatusOK, &read)
		if len(read.Rows) != 2 || read.Rows[1][1].Text != "beta" {
			t.Fatalf("%s: read: %+v", e.name, read)
		}
		run(b, id, e.scope, "DROP TABLE items")
		if status, out := post(control.PathEnd, map[string]any{"binding": binding}); status != http.StatusOK || out["ended"] != float64(1) {
			t.Fatalf("%s: end: %d %v", e.name, status, out)
		}
		if status, body := b.call("GET", "/api/v1/connections", nil); status != http.StatusUnauthorized {
			t.Fatalf("%s: after the end: %d %s", e.name, status, body)
		}
	}

	// The registrations the drivers refuse register nothing and say why: a
	// user that may make databases (the lab's test user on PostgreSQL), and a
	// password the server does not accept.
	pg := panelEngines(t, env)[0]
	refused := pg
	refused.values = engines(env)[0].values
	refused.password = env["PASSWORD"]
	reg := panelRegistration(newBindingText(t), "lab")
	reg["driver"], reg["values"], reg["secrets"] = refused.driver, refused.values, map[string]string{"password": refused.password}
	if status, out := post(control.PathRegister, reg); status != http.StatusUnprocessableEntity || out["error"].(map[string]any)["code"] != "privileged_user" ||
		fmt.Sprint(out["error"].(map[string]any)["rights"]) != "[create_database]" {
		t.Fatalf("a privileged user's registration: %d %v", status, out)
	}
	reg = panelRegistration(newBindingText(t), "lab")
	reg["driver"], reg["values"], reg["secrets"] = pg.driver, pg.values, map[string]string{"password": "not-" + pg.password}
	if status, out := post(control.PathRegister, reg); status != http.StatusUnprocessableEntity || out["error"].(map[string]any)["code"] != "password_refused" {
		t.Fatalf("a refused password's registration: %d %v", status, out)
	}
	if status, out := post(control.PathAbout, map[string]any{}); status != http.StatusOK || out["signins"] != float64(0) {
		t.Fatalf("refused registrations left sign-ins: %d %v", status, out)
	}

	// Held until the program stops: one sign-in on each engine, open, and a
	// statement running on the first.
	running := make(chan string, 1)
	for i, e := range panelEngines(t, env) {
		binding := newBindingText(t)
		bindings = append(bindings, binding)
		id := register(e, binding)
		b := panelBrowser(t, httpSock, binding)
		browsers = append(browsers, b)
		b.must("POST", "/api/v1/connections/"+id+"/open", nil, http.StatusOK, nil)
		if i == 0 {
			// The statement's request ends however the stop ends it: with
			// an answer, or with its connection closed.
			console := b.console(id, nil)
			go func() {
				data, _ := json.Marshal(map[string]string{"script": e.sleep})
				req, _ := http.NewRequest(http.MethodPost, b.base+console+"/run", bytes.NewReader(data))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-CDM-Request", "1")
				req.Header.Set("Origin", b.base)
				resp, err := b.client.Do(req)
				if err != nil {
					running <- "no answer"
					return
				}
				body, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				b.mu.Lock()
				b.bodies = append(b.bodies, string(body))
				b.mu.Unlock()
				running <- resp.Status
			}()
		}
	}
	time.Sleep(time.Second)
	if status, out := post(control.PathAbout, map[string]any{}); status != http.StatusOK || out["signins"] != float64(2) {
		t.Fatalf("about: %d %v", status, out)
	}
	fmt.Println("HOLDING")
	select {
	case r := <-running:
		fmt.Println("the running statement's request ended:", r)
	case <-time.After(2 * time.Minute):
		t.Fatal("the running statement did not end with the program")
	}

	// Nothing answered holds a password or a binding.
	all := answers
	for _, b := range browsers {
		b.mu.Lock()
		all = append(all, b.bodies...)
		b.mu.Unlock()
	}
	for _, secret := range append(bindings, env["PASSWORD"], env["PLAIN_PASSWORD"], os.Getenv(envPanelMariaPassword)) {
		for _, text := range all {
			if strings.Contains(text, secret) {
				t.Fatal("a binding or a password appears in an answer")
			}
		}
	}
}
