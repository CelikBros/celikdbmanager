//go:build darwin || freebsd || netbsd || openbsd || dragonfly

package app

import (
	"os"

	"golang.org/x/sys/unix"
)

// isTerminal: the TIOCGETA ioctl succeeds only on a terminal (termios(4);
// tcgetattr(3) is the same request).
func isTerminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TIOCGETA)
	return err == nil
}
