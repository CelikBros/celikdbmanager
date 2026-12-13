package transfer

import (
	"errors"
	"os"
	"syscall"
	"unsafe"
)

// peekNamedPipe is kernel32's PeekNamedPipe, which answers, for a pipe's
// read end, the anonymous pipes of os.Pipe included, the count of bytes
// waiting in it (its lpTotalBytesAvail) without reading them (Windows API
// documentation, PeekNamedPipe; seen in this package's tests on Windows 11,
// TestAProgramThatLeavesItsInputUnreadIsNotDone). kernel32.dll is one of the
// system's known DLLs, loaded from the system's own directory.
var peekNamedPipe = syscall.NewLazyDLL("kernel32.dll").NewProc("PeekNamedPipe")

// unreadInPipe answers how many bytes wait in the pipe r reads. Once every
// write end is closed and nothing is left, PeekNamedPipe fails with
// ERROR_BROKEN_PIPE, which is then no byte left (seen in the same tests: a
// pipe whose write end was closed with bytes left still answers their count).
// The runner's writer holds the only write end (feed), so this happens only
// after it closed it.
func unreadInPipe(r *os.File) (int, bool) {
	if peekNamedPipe.Find() != nil {
		return 0, false
	}
	rc, err := r.SyscallConn()
	if err != nil {
		return 0, false
	}
	n, ok := 0, false
	if cerr := rc.Control(func(h uintptr) {
		var avail uint32
		ret, _, callErr := peekNamedPipe.Call(h, 0, 0, 0, uintptr(unsafe.Pointer(&avail)), 0)
		switch {
		case ret != 0:
			n, ok = int(avail), true
		case errors.Is(callErr, syscall.ERROR_BROKEN_PIPE):
			n, ok = 0, true
		}
	}); cerr != nil {
		return 0, false
	}
	return n, ok
}
