package app

import (
	"os"
	"testing"
)

// openTerminal opens this process's console screen buffer, or returns nil when
// the process has no console.
func openTerminal(t *testing.T) *os.File {
	f, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		t.Logf("no console to try: %v", err)
		return nil
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}
