//go:build !windows && !linux

package app

import (
	"os"
	"testing"
)

// openTerminal: no terminal is opened on these systems; the test tries only
// what is not one.
func openTerminal(*testing.T) *os.File { return nil }
