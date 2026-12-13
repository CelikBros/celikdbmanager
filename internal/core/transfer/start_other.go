//go:build !linux

package transfer

// startRefused tells a refused start only on Linux, where the start's error
// number says it surely (start_linux.go). Elsewhere a program that could not
// be started is answered as before: Probe says it is missing, Run gives the
// start's own error.
func startRefused(error, string) bool { return false }
