//go:build linux

package app

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// These tests run the panel way's Linux side in the test process itself, with
// the system's real calls: what the start refuses, the sockets handed over and
// made, and SO_PEERCRED. The lab proves the same with other accounts and
// other processes (panelway_lab_linux_test.go).

func TestThePanelWayRefusesAnyPrivilege(t *testing.T) {
	plain := processIDs{ruid: 1000, euid: 1000, suid: 1000, rgid: 1000, egid: 1000, sgid: 1000}
	if err := checkProcess(plain); err != nil {
		t.Fatalf("an ordinary account: %v", err)
	}
	for name, c := range map[string]struct {
		change func(*processIDs)
		want   string
	}{
		"root":                    {func(p *processIDs) { p.ruid, p.euid, p.suid = 0, 0, 0 }, "as root"},
		"effective root":          {func(p *processIDs) { p.euid = 0 }, "as root"},
		"saved root":              {func(p *processIDs) { p.suid = 0 }, "as root"},
		"real root":               {func(p *processIDs) { p.ruid = 0 }, "as root"},
		"setuid":                  {func(p *processIDs) { p.euid, p.suid = 1001, 1001 }, "setuid"},
		"setuid, saved only":      {func(p *processIDs) { p.suid = 1001 }, "setuid"},
		"setgid":                  {func(p *processIDs) { p.egid, p.sgid = 1001, 1001 }, "setgid"},
		"setgid, real only":       {func(p *processIDs) { p.rgid = 1001 }, "setgid"},
		"setgid, saved only":      {func(p *processIDs) { p.sgid = 1001 }, "setgid"},
		"an effective capability": {func(p *processIDs) { p.capEff = 1 << 10 }, "capabilities"},
		"a permitted capability":  {func(p *processIDs) { p.capPrm = 1 << 21 }, "capabilities"},
	} {
		ids := plain
		c.change(&ids)
		err := checkProcess(ids)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTheCapabilitySetsAreRead(t *testing.T) {
	eff, prm, err := capabilities(strings.NewReader("Name:\tx\nCapInh:\t0000000000000000\nCapPrm:\t00000000a80425fb\nCapEff:\t0000000000000400\nCapBnd:\t000001ffffffffff\n"))
	if err != nil || eff != 0x400 || prm != 0xa80425fb {
		t.Fatalf("%#x %#x %v", eff, prm, err)
	}
	for _, bad := range []string{"CapPrm:\t0\n", "CapEff:\t0\n", "CapEff:\tzz\nCapPrm:\t0\n", ""} {
		if _, _, err := capabilities(strings.NewReader(bad)); err == nil {
			t.Errorf("%q was read", bad)
		}
	}
	// This process's own.
	ids, err := readProcessIDs()
	if err != nil || ids.euid != os.Geteuid() || ids.egid != os.Getegid() {
		t.Fatalf("%+v %v", ids, err)
	}
	if os.Geteuid() == 0 && ids.capEff == 0 {
		t.Fatal("root without effective capabilities")
	}
}

func TestTheAllowedUserIDMustBeVisible(t *testing.T) {
	identity := "         0          0 4294967295\n"
	private := "         0          0          1\n      1000       1000          1\n"
	for _, c := range []struct {
		allowed  uint32
		uidMap   string
		overflow uint32
		want     string
	}{
		{4321, identity, 65534, ""},
		{0, identity, 65534, ""},
		{65534, identity, 65534, "cannot show"},
		{4000, identity, 4000, "cannot show"},
		{65534, identity, 0, "cannot show"},
		{1000, private, 0, ""},
		{4321, private, 0, "no mapping"},
		{4321, "", 0, "no mapping"},
		{4321, "garbage\n1 2\n", 0, "no mapping"},
		{1004, "1000 5000 5\n", 0, ""},
		{1005, "1000 5000 5\n", 0, "no mapping"},
		{999, "1000 5000 5\n", 0, "no mapping"},
	} {
		err := checkAllowedUID(c.allowed, c.uidMap, c.overflow)
		if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%d in %q (overflow %d): %v", c.allowed, c.uidMap, c.overflow, err)
		}
	}
}

func TestTheAllowedUserIsAnIDOrAName(t *testing.T) {
	for s, want := range map[string]uint32{"0": 0, "1000": 1000, "4294967294": 4294967294, "root": 0} {
		if got, err := allowedUID(s); err != nil || got != want {
			t.Errorf("%q: %d %v", s, got, err)
		}
	}
	for _, s := range []string{"4294967295", "4294967296", "99999999999999999999", "cdmtest-no-such-user"} {
		if _, err := allowedUID(s); err == nil {
			t.Errorf("%q was taken", s)
		}
	}
}

func TestThisSystemTellsThePeer(t *testing.T) {
	if err := checkPeerCredentials(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := net.Dial("unix", filepath.Join(dir, "s"))
		if err == nil {
			time.Sleep(time.Second)
			c.Close()
		}
	}()
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	uid, err := peerUID(c)
	if err != nil || int(uid) != os.Geteuid() {
		t.Fatalf("peer %d %v", uid, err)
	}
	// A connection that is not a Unix one has no peer to tell.
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if _, err := peerUID(a); err == nil {
		t.Fatal("a pipe's peer was told")
	}
}

// handedFixture holds files whose descriptors the test hands over, each put
// again at its own number before each call (see place): a call that takes a
// descriptor closes it.
type handedFixture struct {
	t     *testing.T
	start int
	files []*os.File
}

// place puts a copy of each file's descriptor at start, start+1, ...
func (h *handedFixture) place() {
	h.t.Helper()
	for i, f := range h.files {
		if err := unix.Dup2(int(f.Fd()), h.start+i); err != nil {
			h.t.Fatal(err)
		}
	}
}

func (h *handedFixture) add(f *os.File) int {
	h.files = append(h.files, f)
	return h.start + len(h.files) - 1
}

func unixListenerFile(t *testing.T, path string) *os.File {
	t.Helper()
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	f, err := l.File()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close(); _ = f.Close() })
	return f
}

// The protocol of the service manager, with real descriptors: what names this
// process is taken, by name, and anything that is not a listening Unix stream
// socket named "http" or "control" is refused.
func TestHandedSocketsAreTakenByTheirNames(t *testing.T) {
	dir := t.TempDir()
	h := &handedFixture{t: t, start: 300}
	ctlFD := h.add(unixListenerFile(t, filepath.Join(dir, "c.sock")))
	h.add(unixListenerFile(t, filepath.Join(dir, "h.sock")))

	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tcpFile, _ := tcp.(*net.TCPListener).File()
	t.Cleanup(func() { _ = tcp.Close(); _ = tcpFile.Close() })
	tcpFD := h.add(tcpFile)
	conn, err := net.Dial("unix", filepath.Join(dir, "c.sock"))
	if err != nil {
		t.Fatal(err)
	}
	connFile, _ := conn.(*net.UnixConn).File()
	t.Cleanup(func() { _ = conn.Close(); _ = connFile.Close() })
	connFD := h.add(connFile)
	plain, err := os.Create(filepath.Join(dir, "plain"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = plain.Close() })
	plainFD := h.add(plain)
	dgram, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: filepath.Join(dir, "d.sock"), Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	dgramFile, _ := dgram.File()
	t.Cleanup(func() { _ = dgram.Close(); _ = dgramFile.Close() })
	dgramFD := h.add(dgramFile)
	absent := h.start + len(h.files)
	t.Cleanup(func() {
		for fd := h.start; fd <= absent; fd++ {
			_ = unix.Close(fd)
		}
	})

	pid := os.Getpid()
	me := strconv.Itoa(pid)
	call := func(env map[string]string, at int) (map[string]net.Listener, error) {
		h.place()
		_ = unix.Close(absent)
		return handedSockets(func(k string) string { return env[k] }, pid, at)
	}

	// Nothing handed to this process.
	for _, env := range []map[string]string{{}, {"LISTEN_FDS": "2", "LISTEN_FDNAMES": "control:http"},
		{"LISTEN_PID": "1", "LISTEN_FDS": "2", "LISTEN_FDNAMES": "control:http"}} {
		got, err := call(env, h.start)
		if err != nil || len(got) != 0 {
			t.Fatalf("%v: %v %v", env, got, err)
		}
	}

	// Process 1 of its own process namespace (PrivatePIDs=yes) takes what
	// the service manager handed it under its number outside.
	h.place()
	_ = unix.Close(absent)
	got, err := handedSockets(func(k string) string {
		return map[string]string{"LISTEN_PID": "153672", "LISTEN_FDS": "2", "LISTEN_FDNAMES": "control:http"}[k]
	}, 1, h.start)
	if err != nil || len(got) != 2 {
		t.Fatalf("process 1 of its namespace: %v %v", got, err)
	}
	for _, l := range got {
		_ = l.Close()
	}

	got, err = call(map[string]string{"LISTEN_PID": me, "LISTEN_FDS": "2", "LISTEN_FDNAMES": "control:http"}, h.start)
	if err != nil || len(got) != 2 {
		t.Fatalf("%v %v", got, err)
	}
	for name, file := range map[string]string{socketControl: "c.sock", socketHTTP: "h.sock"} {
		if addr := got[name].Addr().String(); addr != filepath.Join(dir, file) {
			t.Errorf("%s is at %s", name, addr)
		}
		// The listener's own descriptor is closed when a program is
		// started; the one handed over is closed already.
		raw, err := got[name].(*net.UnixListener).SyscallConn()
		if err != nil {
			t.Fatal(err)
		}
		var flags int
		var ferr error
		_ = raw.Control(func(fd uintptr) { flags, ferr = unix.FcntlInt(fd, unix.F_GETFD, 0) })
		if ferr != nil || flags&unix.FD_CLOEXEC == 0 {
			t.Errorf("the %s listener's descriptor is left open to programs started later: %v %v", name, flags, ferr)
		}
		_ = got[name].Close()
	}
	for fd := ctlFD; fd <= ctlFD+1; fd++ {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); !errors.Is(err, unix.EBADF) {
			t.Errorf("the handed descriptor %d is still open: %v", fd, err)
		}
	}
	// One handed over, the other not.
	got, err = call(map[string]string{"LISTEN_PID": me, "LISTEN_FDS": "1", "LISTEN_FDNAMES": "http"}, h.start)
	if err != nil || len(got) != 1 || got[socketHTTP] == nil {
		t.Fatalf("%v %v", got, err)
	}
	_ = got[socketHTTP].Close()

	for _, c := range []struct {
		fds, names string
		at         int
		want       string
	}{
		{"", "control:http", h.start, "LISTEN_FDS"},
		{"x", "control:http", h.start, "LISTEN_FDS"},
		{"0", "", h.start, "LISTEN_FDS"},
		{"65", "", h.start, "LISTEN_FDS"},
		{"2", "control", h.start, "names 1"},
		{"2", "", h.start, "names 1"},
		{"2", "control:http:x", h.start, "names 3"},
		{"2", "control:web", h.start, `named "web"`},
		{"2", "control:control", h.start, `two sockets named "control"`},
		{"1", "http", tcpFD, "not a Unix socket"},
		{"1", "http", connFD, "does not listen"},
		{"1", "http", plainFD, "not a socket"},
		{"1", "http", dgramFD, "not a stream socket"},
		{"1", "http", absent, "bad file descriptor"},
		// The first is taken, the second refused: the first is let go.
		{"2", "control:http", tcpFD - 1, "not a Unix socket"},
	} {
		got, err := call(map[string]string{"LISTEN_PID": me, "LISTEN_FDS": c.fds, "LISTEN_FDNAMES": c.names}, c.at)
		if err == nil || !strings.Contains(err.Error(), c.want) || got != nil {
			t.Errorf("%s %q at %d: %v %v, want %q", c.fds, c.names, c.at, got, err, c.want)
		}
	}
}

// A socket the program makes: mode 0660, the program's own, in a folder no
// other account can change; what is in the way is refused, but a socket of the
// program's own that nothing listens on any more; closing removes it.
func TestASocketIsMadeOnlyInAClosedFolder(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "run")
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "c.sock")
	// Before its mode is set, the socket is its owner's alone, whatever the
	// process's umask was.
	var madeMode uint32
	socketBound = func(p string) {
		var st unix.Stat_t
		if unix.Lstat(p, &st) == nil {
			madeMode = st.Mode & 0o7777
		}
	}
	t.Cleanup(func() { socketBound = func(string) {} })
	old := unix.Umask(0)
	l, where, err := makeSocket(socketControl, path)
	after := unix.Umask(old)
	if err != nil {
		t.Fatal(err)
	}
	if where != path {
		t.Fatalf("made at %s", where)
	}
	if madeMode != 0o600 {
		t.Fatalf("the socket was made with the mode %#o before it was set", madeMode)
	}
	if after != 0 {
		t.Fatalf("the umask was left at %#o", after)
	}
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFSOCK || st.Mode&0o7777 != 0o660 || int(st.Uid) != os.Geteuid() {
		t.Fatalf("the socket: mode %#o uid %d %v", st.Mode, st.Uid, err)
	}
	// A second program on the same path is refused while the first listens.
	if _, _, err := makeSocket(socketControl, path); err == nil || !strings.Contains(err.Error(), "another program is listening") {
		t.Fatalf("a live socket: %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the socket is left after the close: %v", err)
	}

	// A socket of a program that is gone is replaced.
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	_ = stale.Close()
	l, _, err = makeSocket(socketControl, path)
	if err != nil {
		t.Fatalf("a stale socket: %v", err)
	}
	_ = l.Close()

	// Something else in the way.
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := makeSocket(socketControl, path); err == nil || !strings.Contains(err.Error(), "not a socket") {
		t.Fatalf("a file in the way: %v", err)
	}
	_ = os.Remove(path)

	// A folder others may write to, itself or above it.
	for _, mode := range []os.FileMode{0o770, 0o757, 0o1777} {
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		if _, _, err := makeSocket(socketControl, path); err == nil || !strings.Contains(err.Error(), "can be written to by other users") {
			t.Fatalf("a folder of mode %v: %v", mode, err)
		}
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	open := filepath.Join(base, "open")
	inner := filepath.Join(open, "run")
	if err := os.MkdirAll(inner, 0o700); err != nil {
		t.Fatal(err)
	}
	// Open to everybody, or to its group only: either may put another
	// folder in the place of the one below.
	for _, mode := range []os.FileMode{0o775, 0o757, 0o777} {
		if err := os.Chmod(open, mode); err != nil {
			t.Fatal(err)
		}
		if _, _, err := makeSocket(socketControl, filepath.Join(inner, "c.sock")); err == nil || !strings.Contains(err.Error(), "no sticky bit") {
			t.Fatalf("under a folder of mode %v: %v", mode, err)
		}
	}
	// Through a link, the folder is checked where it really is.
	link := filepath.Join(base, "link")
	if err := os.Symlink(inner, link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := makeSocket(socketControl, filepath.Join(link, "c.sock")); err == nil || !strings.Contains(err.Error(), "no sticky bit") {
		t.Fatalf("through a link to a folder under an open one: %v", err)
	}
	// Not a folder, missing, too long.
	if _, _, err := makeSocket(socketControl, filepath.Join(base, "missing", "c.sock")); err == nil {
		t.Fatal("a missing folder was taken")
	}
	long := filepath.Join(dir, strings.Repeat("s", sunPathMax))
	if _, _, err := makeSocket(socketControl, long); err == nil || !strings.Contains(err.Error(), "longer than") {
		t.Fatalf("a path too long: %v", err)
	}
	// Another user's folder.
	if os.Geteuid() == 0 {
		if err := os.Chown(dir, 4242, 4242); err != nil {
			t.Fatal(err)
		}
		if _, _, err := makeSocket(socketControl, path); err == nil || !strings.Contains(err.Error(), "belongs to another user (uid 4242)") {
			t.Fatalf("another user's folder: %v", err)
		}
		if err := os.Chown(dir, 0, 0); err != nil {
			t.Fatal(err)
		}
		// Another user's socket in the way.
		other, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Lchown(path, 4242, 4242); err != nil {
			t.Fatal(err)
		}
		if _, _, err := makeSocket(socketControl, path); err == nil || !strings.Contains(err.Error(), "another user (uid 4242)") {
			t.Fatalf("another user's socket: %v", err)
		}
		_ = other.Close()
		_ = os.Remove(path)

		// Another user's socket put in the place of the one just made, before
		// its mode is set: the read-back refuses it. (Only the owner can be
		// shown so: the mode is set on whatever is there, so a mode other than
		// socketMode would need a hook after the change of mode.)
		var swapped *net.UnixListener
		socketBound = func(p string) {
			_ = os.Remove(p)
			l, err := net.ListenUnix("unix", &net.UnixAddr{Name: p, Net: "unix"})
			if err != nil {
				t.Error(err)
				return
			}
			l.SetUnlinkOnClose(false)
			swapped = l
			if err := os.Lchown(p, 4242, 4242); err != nil {
				t.Error(err)
			}
		}
		_, _, err = makeSocket(socketControl, path)
		socketBound = func(string) {}
		if swapped != nil {
			_ = swapped.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "not the program's own socket") {
			t.Fatalf("a socket of another user put in its place: %v", err)
		}
		_ = os.Remove(path)
	}
}

// As root the panel way does not start, for real.
func TestThePanelWayDoesNotStartAsRoot(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	dir := t.TempDir()
	_, err := NewPanel(PanelConfig{AllowedUser: "4321", HTTPSocket: filepath.Join(dir, "h"), ControlSocket: filepath.Join(dir, "c")})
	if err == nil || !strings.Contains(err.Error(), "as root") {
		t.Fatalf("as root: %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("a refused start left %v", entries)
	}
}
