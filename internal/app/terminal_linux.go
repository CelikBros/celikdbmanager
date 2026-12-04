package app

import (
	"os"

	"golang.org/x/sys/unix"
)

// isTerminal: the TCGETS ioctl succeeds only on a terminal (Linux's
// ioctl_tty(2); tcgetattr(3) is the same request).
func isTerminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	return err == nil
}
