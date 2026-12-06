//go:build !linux

package app

// unitMemory: the panel way runs on Linux only (openPanelSockets), and no
// other system's limit is read.
func unitMemory() (int64, bool) { return 0, false }
