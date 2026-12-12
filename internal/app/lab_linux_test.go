//go:build linux

package app

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// These tests need root (the lab runs its tests so): a network namespace of
// their own, files of another user, another user to run as.

func needRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() != 0 {
		if os.Getenv("CDM_LAB_REQUIRED") != "" {
			t.Fatal("the lab runs its tests as root")
		}
		t.Skip("needs root")
	}
}

// self is the running test program's own absolute path, however it was
// started: os.Args[0] may be relative ("./app.test"), and a child started in
// another directory would not find it.
func self(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

// child runs a test program (exe, made absolute) again, running only the named
// test, with the environment given and the process attributes given, in the
// directory "/".
func child(t *testing.T, exe, test string, env []string, attr *syscall.SysProcAttr) string {
	t.Helper()
	exe, err := filepath.Abs(exe)
	if err != nil {
		t.Fatal(err)
	}
	// The child's own time limit bounds the wait for it.
	cmd := exec.Command(exe, "-test.run=^"+test+"$", "-test.count=1", "-test.v", "-test.timeout=5m")
	cmd.Env = append(os.Environ(), env...)
	cmd.SysProcAttr = attr
	cmd.Dir = "/"
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: "+test) {
		t.Fatalf("%s: %v\n%s", test, err, out)
	}
	return string(out)
}

// A machine without an IPv6 loopback, for real: a network namespace whose
// loopback interface has IPv6 turned off. Binding ::1 fails there with the
// system's own error, and the program runs on 127.0.0.1 alone, answering to it
// only.
func TestInANetworkWithoutIPv6TheProgramRunsOnIPv4Alone(t *testing.T) {
	needRoot(t)
	out := child(t, self(t), "TestInsideANetworkWithoutIPv6", []string{"CDM_NO_IPV6=1"},
		&syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNET})
	t.Log(strings.TrimSpace(out))
}

// TestInsideANetworkWithoutIPv6 is not a test of its own: the test above runs
// it in a network namespace of its own.
func TestInsideANetworkWithoutIPv6(t *testing.T) {
	if os.Getenv("CDM_NO_IPV6") == "" {
		t.Skip("only run by TestInANetworkWithoutIPv6TheProgramRunsOnIPv4Alone")
	}
	if err := os.WriteFile("/proc/sys/net/ipv6/conf/lo/disable_ipv6", []byte("1"), 0); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	ifr, err := unix.NewIfreq("lo")
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.IoctlIfreq(fd, unix.SIOCGIFFLAGS, ifr); err != nil {
		t.Fatal(err)
	}
	ifr.SetUint16(ifr.Uint16() | unix.IFF_UP)
	if err := unix.IoctlIfreq(fd, unix.SIOCSIFFLAGS, ifr); err != nil {
		t.Fatal(err)
	}

	_, v6err := net.Listen("tcp6", "[::1]:0")
	if v6err == nil || !addrAbsent(v6err) {
		t.Fatalf("binding ::1 without IPv6: %v", v6err)
	}
	t.Logf("binding ::1 without IPv6: %v", v6err)
	a, err := startAt(t, "localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	ps := strconv.Itoa(portOf(t, a))
	if len(a.listeners) != 1 || a.URL() != "http://127.0.0.1:"+ps+"/" {
		t.Fatalf("%d listeners at %s", len(a.listeners), a.URL())
	}
	if status, _ := get(t, "127.0.0.1:"+ps, ""); status != http.StatusOK {
		t.Fatalf("127.0.0.1: %d", status)
	}
	if status, msg := get(t, "127.0.0.1:"+ps, "localhost:"+ps); status != http.StatusMisdirectedRequest {
		t.Fatalf("Host localhost: %d %s", status, msg)
	}
}

// The reviewer's swap: in a parent the swapper may write to, the data
// directory and a symbolic link to another directory change places again and
// again while the program starts. However the starts end, the other directory's
// mode and its file's mode never change: the program changes modes only
// through the handle it opened and checked, never by name.
//
// (A parent that another user may write to is refused outright now, see
// TestADataDirectoryUnderAnOpenParentIsRefused; here the swapper is the running
// user itself, so that the race between the check and the change can be tried.)
func TestASwapDuringStartNeverChangesAnotherDirectory(t *testing.T) {
	checkSwap(t, t.TempDir(), 500)
}

func checkSwap(t *testing.T, base string, tries int) {
	t.Helper()
	data := filepath.Join(base, "data")
	victim := filepath.Join(base, "victim")
	link := filepath.Join(base, "link")
	for _, dir := range []string{data, victim} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// The other directory holds a file of its own, and one under a name the
	// program keeps in its directory, which a change made by name would
	// reach.
	notes := filepath.Join(victim, "notes.txt")
	lock := filepath.Join(victim, lockFile)
	for _, f := range []string{notes, lock} {
		if err := os.WriteFile(f, []byte("not the program's"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(f, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(victim, link); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	var swaps atomic.Int64
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if err := unix.Renameat2(unix.AT_FDCWD, data, unix.AT_FDCWD, link, unix.RENAME_EXCHANGE); err == nil {
				swaps.Add(1)
			}
		}
	}()
	started, refused := 0, 0
	for range tries {
		a, err := newApp(t, Config{Listen: "127.0.0.1:0", Data: data, RequestLog: io.Discard, KDF: &cheapKDF})
		if err != nil {
			refused++
			continue
		}
		started++
		stopNow(t, a)
	}
	close(stop)
	<-done
	for path, want := range map[string]os.FileMode{victim: 0o755, notes: 0o644, lock: 0o644} {
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Fatalf("%s has the mode %v, not %v: the program changed a directory that was not its own", path, info.Mode().Perm(), want)
		}
	}
	t.Logf("%d starts during %d swaps: %d started, %d refused; the other directory kept its modes", tries, swaps.Load(), started, refused)
}

// The same as another user: the ancestor rules and the swap, run by an
// unprivileged user (nobody) in a child process. The directories of another
// user and of root it needs are prepared here, as root.
func TestTheDataDirectoryRulesHoldForAnUnprivilegedUser(t *testing.T) {
	needRoot(t)
	const nobody = 65534
	fixture := t.TempDir()
	for _, dir := range []string{filepath.Dir(fixture), fixture} {
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// The test program, where nobody may run it.
	exe := filepath.Join(fixture, "app.test")
	src, err := os.ReadFile(self(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, src, 0o755); err != nil {
		t.Fatal(err)
	}
	// nobody's own place, under root's.
	home := filepath.Join(fixture, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(home, nobody, nobody); err != nil {
		t.Fatal(err)
	}
	// A place of nobody's own under a directory of another user.
	foreign := filepath.Join(fixture, "foreign")
	mine := filepath.Join(foreign, "mine")
	if err := os.MkdirAll(mine, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(mine, nobody, nobody); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(foreign, 4242, 4242); err != nil {
		t.Fatal(err)
	}
	out := child(t, exe, "TestAsAnUnprivilegedUser",
		[]string{"CDM_UNPRIVILEGED_HOME=" + home, "CDM_UNPRIVILEGED_FOREIGN=" + mine, "TMPDIR=" + home},
		&syscall.SysProcAttr{Credential: &syscall.Credential{Uid: nobody, Gid: nobody}})
	t.Log(strings.TrimSpace(out))
}

// TestAsAnUnprivilegedUser is not a test of its own: the test above runs it as
// nobody.
func TestAsAnUnprivilegedUser(t *testing.T) {
	home := os.Getenv("CDM_UNPRIVILEGED_HOME")
	if home == "" {
		t.Skip("only run by TestTheDataDirectoryRulesHoldForAnUnprivilegedUser")
	}
	if os.Geteuid() == 0 {
		t.Fatal("this runs as root")
	}
	fmt.Println("running as uid", os.Geteuid())
	base, err := os.MkdirTemp(home, "rules")
	if err != nil {
		t.Fatal(err)
	}
	checkAncestorRules(t, base, false)
	_, err = startOn(t, filepath.Join(os.Getenv("CDM_UNPRIVILEGED_FOREIGN"), "data"))
	if err == nil || !strings.Contains(err.Error(), "belongs to another user (uid 4242)") {
		t.Fatalf("under a directory of another user: %v", err)
	}
	swap, err := os.MkdirTemp(home, "swap")
	if err != nil {
		t.Fatal(err)
	}
	checkSwap(t, swap, 300)
	// The program runs as this user in its own place, under root's.
	a, err := startOn(t, filepath.Join(home, "data"))
	if err != nil {
		t.Fatal(err)
	}
	checkClosed(t, a.DataDir())
}
