package app

import (
	"os"

	"golang.org/x/sys/windows"
)

// isTerminal: GetConsoleMode succeeds only on a console's handle (Microsoft's
// documentation of GetConsoleMode: it fails on a handle that is not a
// console's input or screen buffer).
func isTerminal(f *os.File) bool {
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(f.Fd()), &mode) == nil
}
