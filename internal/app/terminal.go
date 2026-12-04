package app

import "os"

// IsTerminal reports whether f is a terminal, by asking the system the
// question only a terminal answers: on Windows, whether f is a console
// (GetConsoleMode succeeds on its handle); on Linux and the BSDs, whether it
// has terminal settings (the termios ioctl succeeds). A file, a pipe, a socket
// and a character device that is not a terminal (the null device among them)
// are not. On a system where the question cannot be asked, nothing is a
// terminal.
//
// What remains: output to a terminal can still be kept by something else. A
// container that gives the program a pseudo-terminal and keeps its log, a
// program that records a terminal session, or a terminal's own scrollback
// file receives what a terminal does, the setup code included. The code is
// for one use and is replaced at every start until the password is set.
func IsTerminal(f *os.File) bool {
	return isTerminal(f)
}
