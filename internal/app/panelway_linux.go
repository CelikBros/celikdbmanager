//go:build linux

package app

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/CelikBros/celikdbmanager/internal/product"
)

// On Linux the peer of a Unix socket connection is read with SO_PEERCRED
// (socket(7), unix(7)): the kernel keeps the credentials of the process that
// called connect(2), as they were at that call, and reports its user id as it
// is seen from the user namespace of the process that asks. Nothing the peer
// sends can change them.

// listenFDsStart is the first descriptor the service manager hands over
// (sd_listen_fds(3): SD_LISTEN_FDS_START); maxHanded bounds how many are read.
const (
	listenFDsStart = 3
	maxHanded      = 64
)

// sunPathMax is the room for a socket's path in sockaddr_un, its closing NUL
// included (unix(7): sun_path is 108 bytes on Linux).
const sunPathMax = 108

// overflowUID is the kernel's default overflow user id (the sysctl
// kernel.overflowuid): the id SO_PEERCRED reports for a peer whose own id has
// no mapping in the asker's user namespace (user_namespaces(7), "Unmapped user
// and group IDs").
const overflowUID = 65534

// processIDs are the ids and capability sets of the running process.
type processIDs struct {
	ruid, euid, suid int
	rgid, egid, sgid int
	// capEff and capPrm are the effective and permitted capability sets
	// (proc(5), /proc/pid/status: CapEff, CapPrm).
	capEff, capPrm uint64
}

// readProcessIDs reads the running process's ids and capability sets. Tests
// replace it.
var readProcessIDs = func() (processIDs, error) {
	var ids processIDs
	ids.ruid, ids.euid, ids.suid = unix.Getresuid()
	ids.rgid, ids.egid, ids.sgid = unix.Getresgid()
	f, err := os.Open("/proc/self/status")
	if err != nil {
		return ids, err
	}
	defer f.Close()
	ids.capEff, ids.capPrm, err = capabilities(f)
	return ids, err
}

// capabilities reads CapEff and CapPrm from a file of the form of
// /proc/self/status (proc(5)): each a line "Name:\t<hexadecimal>".
func capabilities(r io.Reader) (eff, prm uint64, err error) {
	var seenEff, seenPrm bool
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		name, value, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		var dst *uint64
		switch name {
		case "CapEff":
			dst, seenEff = &eff, true
		case "CapPrm":
			dst, seenPrm = &prm, true
		default:
			continue
		}
		v, perr := strconv.ParseUint(strings.TrimSpace(value), 16, 64)
		if perr != nil {
			return 0, 0, perr
		}
		*dst = v
	}
	if err := sc.Err(); err != nil {
		return 0, 0, err
	}
	if !seenEff || !seenPrm {
		return 0, 0, errors.New("the capability sets are not listed")
	}
	return eff, prm, nil
}

// checkProcess refuses to run the panel way with any privilege: as root
// (any of the real, effective and saved user ids 0), with a setuid or setgid
// bit in effect (the three user ids, or the three group ids, not all the
// same: execve(2) sets the effective and saved ids from such a bit and leaves
// the real one), or with any capability effective or permitted (a process
// without root's id may still hold root's powers, capabilities(7)).
func checkProcess(ids processIDs) error {
	switch {
	case ids.ruid == 0 || ids.euid == 0 || ids.suid == 0:
		return fmt.Errorf("%s does not run the panel way as root; start it as an account of its own", product.Name)
	case ids.ruid != ids.euid || ids.euid != ids.suid || ids.rgid != ids.egid || ids.egid != ids.sgid:
		return fmt.Errorf("%s does not run the panel way with a setuid or setgid bit in effect (user ids %d/%d/%d, group ids %d/%d/%d); "+
			"start it as an account of its own, from a file without those bits", product.Name, ids.ruid, ids.euid, ids.suid, ids.rgid, ids.egid, ids.sgid)
	case ids.capEff != 0 || ids.capPrm != 0:
		return fmt.Errorf("%s does not run the panel way with capabilities (effective %#x, permitted %#x); start it without any", product.Name, ids.capEff, ids.capPrm)
	}
	return nil
}

// checkPeerCredentials proves at start that this system reports the peer of a
// Unix socket connection: over a pair of connected sockets, SO_PEERCRED must
// name this very process. The program does not start in the panel way where
// it cannot, since it has nothing weaker to put in the check's place.
func checkPeerCredentials() error {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err == nil {
		defer unix.Close(fds[0])
		defer unix.Close(fds[1])
		var cred *unix.Ucred
		cred, err = unix.GetsockoptUcred(fds[0], unix.SOL_SOCKET, unix.SO_PEERCRED)
		if err == nil && (int(cred.Uid) != os.Geteuid() || int(cred.Pid) != os.Getpid()) {
			err = fmt.Errorf("it named user id %d and process %d", cred.Uid, cred.Pid)
		}
	}
	if err != nil {
		return fmt.Errorf("%s does not run the panel way here: this system does not report who made a connection to a socket (%v)", product.Name, err)
	}
	return nil
}

// allowedUID reads the allowed user: a user id in decimal, or else a user
// name, looked up in the system's account database.
func allowedUID(s string) (uint32, error) {
	if strings.Trim(s, "0123456789") == "" {
		n, err := strconv.ParseUint(s, 10, 32)
		if err != nil || n == 1<<32-1 {
			return 0, fmt.Errorf("%s cannot use %q as the allowed user id: a user id is a number from 0 to 4294967294", product.Name, s)
		}
		return uint32(n), nil
	}
	u, err := user.Lookup(s)
	if err != nil {
		return 0, fmt.Errorf("%s cannot find the allowed user %q on this system: %v", product.Name, s, err)
	}
	n, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("%s cannot read the user id of the allowed user %q", product.Name, s)
	}
	return uint32(n), nil
}

// checkAllowedUID refuses an allowed user id that would let other accounts in:
// the overflow user id, which SO_PEERCRED reports for every peer whose id the
// program's user namespace does not map (overflow is the system's own value,
// or 0 when it cannot be read), and an id the program's user namespace does
// not map, whose connections would come with the overflow id. uidMap is the
// namespace's /proc/self/uid_map (user_namespaces(7)): lines of "first id
// inside, first id outside, count".
func checkAllowedUID(allowed uint32, uidMap string, overflow uint32) error {
	if allowed == overflowUID || (overflow != 0 && allowed == overflow) {
		return fmt.Errorf("%s does not take user id %d as the allowed user: it is the id the system gives a peer whose own id it cannot show", product.Name, allowed)
	}
	for _, line := range strings.Split(uidMap, "\n") {
		f := strings.Fields(line)
		if len(f) != 3 {
			continue
		}
		inside, err1 := strconv.ParseUint(f[0], 10, 32)
		count, err2 := strconv.ParseUint(f[2], 10, 33)
		if err1 != nil || err2 != nil {
			continue
		}
		if uint64(allowed) >= inside && uint64(allowed) < inside+count {
			return nil
		}
	}
	return fmt.Errorf("%s does not run the panel way here: the allowed user id %d has no mapping in the user namespace the program runs in "+
		"(as with a private user namespace, PrivateUsers=), so the system would show every other account's connection under one id; run it without one",
		product.Name, allowed)
}

// readOverflowUID reads kernel.overflowuid, or 0 when it cannot be read (a
// service's /proc may hide /proc/sys).
func readOverflowUID() uint32 {
	b, err := os.ReadFile("/proc/sys/kernel/overflowuid")
	if err != nil {
		return 0
	}
	n, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 32)
	if err != nil {
		return 0
	}
	return uint32(n)
}

// openPanelSockets refuses to start where the panel way does not hold, then
// opens its two sockets: each handed over by the service manager, or else made
// at its path.
func openPanelSockets(cfg PanelConfig) (*panelSockets, error) {
	ids, err := readProcessIDs()
	if err != nil {
		return nil, fmt.Errorf("%s does not run the panel way here: it cannot read its own ids and capabilities (%v)", product.Name, err)
	}
	if err := checkProcess(ids); err != nil {
		return nil, err
	}
	if err := checkPeerCredentials(); err != nil {
		return nil, err
	}
	allowed, err := allowedUID(cfg.AllowedUser)
	if err != nil {
		return nil, err
	}
	uidMap, err := os.ReadFile("/proc/self/uid_map")
	if err != nil {
		return nil, fmt.Errorf("%s does not run the panel way here: it cannot read the user namespace it runs in (%v)", product.Name, err)
	}
	if err := checkAllowedUID(allowed, string(uidMap), readOverflowUID()); err != nil {
		return nil, err
	}

	handed, err := handedSockets(os.Getenv, os.Getpid(), listenFDsStart)
	// What the service manager handed over is for this process alone.
	for _, k := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"} {
		_ = os.Unsetenv(k)
	}
	if err != nil {
		return nil, err
	}
	socks := &panelSockets{allowed: allowed, peerUID: peerUID}
	for _, s := range []struct {
		name  string
		path  string
		flag  string
		l     *net.Listener
		where *string
	}{
		{socketHTTP, cfg.HTTPSocket, "-http-socket", &socks.http, &socks.httpWhere},
		{socketControl, cfg.ControlSocket, "-control-socket", &socks.control, &socks.controlWhere},
	} {
		l, isHanded := handed[s.name]
		switch {
		case isHanded && s.path != "":
			err = fmt.Errorf("%s was handed the %s socket by the service manager and given %s as well; give one", product.Name, s.name, s.flag)
		case isHanded:
			*s.l, *s.where = l, "handed over by the service manager"
			delete(handed, s.name)
		case s.path != "":
			var made string
			*s.l, made, err = makeSocket(s.name, s.path)
			*s.where = made
		default:
			err = fmt.Errorf("%s has no %s socket: give %s, or let the service manager hand one over named %q", product.Name, s.name, s.flag, s.name)
		}
		if err != nil {
			socks.close()
			for _, l := range handed {
				_ = l.Close()
			}
			return nil, err
		}
	}
	return socks, nil
}

// handedSockets takes the sockets the service manager handed over, by the
// protocol of sd_listen_fds(3): when LISTEN_PID names this process, LISTEN_FDS
// descriptors from start on are its, named in order by LISTEN_FDNAMES
// (colon-separated). Each must be a listening Unix stream socket named "http"
// or "control", each name once; anything else is a refusal, never passed over.
// When LISTEN_PID is not set or names another process, nothing was handed to
// this one, with one exception: a process that is process 1 of its process
// namespace takes what LISTEN_PID names whatever its number. With
// PrivatePIDs=yes the program is process 1 of a namespace of its own
// (systemd.exec(5), PrivatePIDs=: "Each executed process is now PID 1"), and
// the service manager, which sees it under its number outside, sets
// LISTEN_PID to that number (seen on the lab's systemd 257: the program was
// handed both sockets and found no LISTEN_PID of its own). LISTEN_PID keeps a
// process the program starts from taking what was handed to the program
// (sd_listen_fds(3)); no process the program starts can be process 1 of its
// namespace, so the exception lets nothing pass down. What is taken is still
// checked descriptor by descriptor (checkHandedFD).
func handedSockets(getenv func(string) string, pid, start int) (out map[string]net.Listener, err error) {
	out = map[string]net.Listener{}
	if p := getenv("LISTEN_PID"); p == "" || (p != strconv.Itoa(pid) && pid != 1) {
		return out, nil
	}
	defer func() {
		if err != nil {
			for _, l := range out {
				_ = l.Close()
			}
			out = nil
		}
	}()
	n, perr := strconv.Atoi(getenv("LISTEN_FDS"))
	if perr != nil || n < 1 || n > maxHanded {
		return out, fmt.Errorf("%s was handed sockets by the service manager, but LISTEN_FDS does not say how many (1 to %d)", product.Name, maxHanded)
	}
	names := strings.Split(getenv("LISTEN_FDNAMES"), ":")
	if len(names) != n {
		return out, fmt.Errorf("%s was handed %d sockets by the service manager, but LISTEN_FDNAMES names %d; name them %q and %q (FileDescriptorName=)",
			product.Name, n, len(names), socketHTTP, socketControl)
	}
	for i, name := range names {
		fd := start + i
		if name != socketHTTP && name != socketControl {
			return out, fmt.Errorf("%s was handed a socket named %q by the service manager; it takes only %q and %q", product.Name, name, socketHTTP, socketControl)
		}
		if _, dup := out[name]; dup {
			return out, fmt.Errorf("%s was handed two sockets named %q by the service manager", product.Name, name)
		}
		if err := checkHandedFD(fd); err != nil {
			return out, fmt.Errorf("%s was handed a %s socket (descriptor %d) by the service manager that it cannot use: %v", product.Name, name, fd, err)
		}
		// The listener holds a copy of the descriptor, made close-on-exec
		// (net.FileListener duplicates it so); the one handed over is closed,
		// so nothing of it is left to a program started later.
		f := os.NewFile(uintptr(fd), name)
		l, lerr := net.FileListener(f)
		_ = f.Close()
		if lerr != nil {
			return out, fmt.Errorf("%s was handed a %s socket (descriptor %d) by the service manager that it cannot use: %v", product.Name, name, fd, lerr)
		}
		out[name] = l
	}
	return out, nil
}

// checkHandedFD fails unless a descriptor is a Unix stream socket that
// listens (socket(7): SO_DOMAIN, SO_TYPE, SO_ACCEPTCONN).
func checkHandedFD(fd int) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFSOCK {
		return errors.New("it is not a socket")
	}
	domain, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_DOMAIN)
	if err != nil {
		return err
	}
	if domain != unix.AF_UNIX {
		return errors.New("it is not a Unix socket (the panel way has no network listener)")
	}
	typ, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil {
		return err
	}
	if typ != unix.SOCK_STREAM {
		return errors.New("it is not a stream socket")
	}
	listening, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_ACCEPTCONN)
	if err != nil {
		return err
	}
	if listening != 1 {
		return errors.New("it does not listen")
	}
	return nil
}

// socketMode is the mode of a socket the program makes: its owner (the
// program's account) and its group may connect, nobody else (connecting to a
// Unix socket needs write permission on its file, unix(7)). The group is the
// folder's when the folder has the setgid bit, the program's own otherwise
// (open(2), "O_CREAT", and mkdir(2) on the group of a new file): an installer
// that gives the folder the panel's group and the setgid bit lets the panel
// connect and nobody else. The peer check stands behind the mode all the same.
const socketMode = 0o660

// socketBound is called with a socket's path between its making and its
// change of mode (tests only look at it there).
var socketBound = func(string) {}

// makeSocket makes a listening socket at path, in a folder that only the
// program's account or root can change (see checkSocketDir). A socket file of
// the program's own left at the path by a program that is gone (it refuses
// connections) is replaced; anything else there is a refusal. The socket is
// made with no permission for anyone but its owner (the umask), then given
// socketMode, then read back. It returns the listener, which removes the file
// when it is closed, and the path it is at.
func makeSocket(name, path string) (net.Listener, string, error) {
	refuse := func(format string, args ...any) (net.Listener, string, error) {
		return nil, "", fmt.Errorf("%s cannot make its %s socket at %s: %s", product.Name, name, path, fmt.Sprintf(format, args...))
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return refuse("%v", err)
	}
	dir, err := checkSocketDir(filepath.Dir(abs))
	if err != nil {
		return refuse("%v", err)
	}
	sock := filepath.Join(dir, filepath.Base(abs))
	if len(sock) >= sunPathMax {
		return refuse("its path is longer than the %d bytes the system allows", sunPathMax-1)
	}
	var st unix.Stat_t
	switch err := unix.Lstat(sock, &st); {
	case errors.Is(err, unix.ENOENT):
	case err != nil:
		return refuse("%v", err)
	case st.Mode&unix.S_IFMT != unix.S_IFSOCK:
		return refuse("something that is not a socket is there")
	case int(st.Uid) != os.Geteuid():
		return refuse("a socket of another user (uid %d) is there", st.Uid)
	default:
		c, derr := net.DialTimeout("unix", sock, 2*time.Second)
		if derr == nil {
			_ = c.Close()
			return refuse("another program is listening there")
		}
		if !errors.Is(derr, unix.ECONNREFUSED) {
			return refuse("a socket is there that cannot be told to be unused (%v)", derr)
		}
		if err := unix.Unlink(sock); err != nil {
			return refuse("the old socket cannot be removed (%v)", err)
		}
	}
	// The umask is the process's, and nothing else makes a file while the
	// panel way starts.
	old := unix.Umask(0o177)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	unix.Umask(old)
	if err != nil {
		return refuse("%v", err)
	}
	socketBound(sock)
	if err := unix.Chmod(sock, socketMode); err != nil {
		_ = l.Close()
		return refuse("its mode cannot be set (%v)", err)
	}
	if err := unix.Lstat(sock, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFSOCK || int(st.Uid) != os.Geteuid() ||
		st.Mode&0o7777 != socketMode {
		_ = l.Close()
		return refuse("it is not the program's own socket of mode %#o once made", socketMode)
	}
	return l, sock, nil
}

// checkSocketDir resolves the folder a socket is made in and checks that no
// other account can change it: the folder belongs to the program's account or
// to root and neither its group nor others may write to it, and every folder
// above it belongs to one of the two and may be written to by others only with
// the sticky bit (as /tmp is), so that nobody else can rename it or put another
// in its place (the data directory's rule, see datadir_unix.go). It returns the
// resolved path.
func checkSocketDir(dir string) (string, error) {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("its folder cannot be read (%v)", err)
	}
	euid := os.Geteuid()
	owned := func(st *unix.Stat_t) bool { return st.Uid == 0 || int(st.Uid) == euid }
	for _, anc := range ancestors(real) {
		var st unix.Stat_t
		if err := unix.Lstat(anc, &st); err != nil {
			return "", fmt.Errorf("the folder %s above it cannot be read (%v)", anc, err)
		}
		if !owned(&st) {
			return "", fmt.Errorf("the folder %s above it belongs to another user (uid %d)", anc, st.Uid)
		}
		if st.Mode&unix.S_ISVTX == 0 && st.Mode&0o022 != 0 {
			return "", fmt.Errorf("the folder %s above it can be changed by other users and has no sticky bit", anc)
		}
	}
	var st unix.Stat_t
	if err := unix.Lstat(real, &st); err != nil {
		return "", fmt.Errorf("its folder %s cannot be read (%v)", real, err)
	}
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFDIR:
		return "", fmt.Errorf("%s is not a folder", real)
	case !owned(&st):
		return "", fmt.Errorf("its folder %s belongs to another user (uid %d)", real, st.Uid)
	case st.Mode&0o022 != 0:
		return "", fmt.Errorf("its folder %s can be written to by other users; give a folder only this account can change", real)
	}
	return real, nil
}

// peerUID returns the user id of the process at the other end of a Unix
// socket connection, as the kernel recorded it at connect(2) (SO_PEERCRED).
func peerUID(c net.Conn) (uint32, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return 0, errors.New("not a Unix socket connection")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *unix.Ucred
	var cerr error
	if err := raw.Control(func(fd uintptr) {
		cred, cerr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if cerr != nil {
		return 0, cerr
	}
	return cred.Uid, nil
}
