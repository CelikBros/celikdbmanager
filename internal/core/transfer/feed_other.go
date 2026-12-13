//go:build !linux && !windows

package transfer

import "os"

// unreadInPipe cannot tell on this system how many bytes wait in a pipe: the
// runner then never says that a program read its whole input (UnreadError,
// Unknown).
func unreadInPipe(*os.File) (int, bool) { return 0, false }
