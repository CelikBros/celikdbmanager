//go:build linux

package transfer

import (
	"errors"
	"syscall"

	"golang.org/x/sys/unix"
)

// startRefused reports whether a program that was found (a plain file that
// some account may run, in the search path) could not be started because the
// system refused the tool the right to run it, so that its start's error says
// "blocked", not "missing". err is the start's error (exec.Cmd.Start), dir the
// program's working directory.
//
// Go's start reports, as the start's error, the error number of whichever step
// of the new process failed before the program ran (os.StartProcess). Of those
// steps, execve(2) answers EACCES when "execute permission is denied for the
// file or a script or ELF interpreter" or "the file system is mounted noexec"
// (what a service's NoExecPaths= makes of every path it names, systemd.exec(5),
// "NoExecPaths="), and EPERM when the system refuses the start otherwise (a
// set-user-ID file on a mount without that right, a system-call filter whose
// answer is EPERM, as the release's unit gives its filter, or a security
// module), both read in execve(2), "ERRORS". The one other step that can fail
// with either is entering the working directory (chdir(2): "search permission
// is denied"); so a refusal is the program's only when the tool may enter that
// directory itself (access(2) with X_OK: search permission on a directory).
// Any other error (the file vanished, a wrong format, a stop that came first)
// is not a refusal and stays what it was.
func startRefused(err error, dir string) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) || (errno != syscall.EACCES && errno != syscall.EPERM) {
		return false
	}
	return dir == "" || unix.Access(dir, unix.X_OK) == nil
}
