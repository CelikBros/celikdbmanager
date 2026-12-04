//go:build !windows && !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package app

import "os"

// isTerminal: where the program cannot ask, nothing is a terminal, so the setup
// code is only in its file.
func isTerminal(*os.File) bool { return false }
