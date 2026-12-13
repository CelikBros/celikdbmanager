package transfer

import (
	"os"

	"golang.org/x/sys/unix"
)

// unreadInPipe answers how many bytes wait in the pipe r reads: the ioctl
// FIONREAD, named TIOCINQ in golang.org/x/sys/unix (the same request number,
// 0x541B; pipe(7) names FIONREAD as the way to learn the count of unread
// bytes in a pipe; seen in this package's tests in the lab,
// TestAProgramThatLeavesItsInputUnreadIsNotDone). The descriptor is reached
// without changing its mode.
func unreadInPipe(r *os.File) (int, bool) {
	rc, err := r.SyscallConn()
	if err != nil {
		return 0, false
	}
	n, ok := 0, false
	if cerr := rc.Control(func(fd uintptr) {
		v, ierr := unix.IoctlGetInt(int(fd), unix.TIOCINQ)
		n, ok = v, ierr == nil && v >= 0
	}); cerr != nil {
		return 0, false
	}
	return n, ok
}
