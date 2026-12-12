//go:build !windows

package standalone

import "os"

// replaceFile renames from over to in one step (rename(2)); the store's write
// then flushes the directory, which makes the rename itself durable.
func replaceFile(from, to string) error { return os.Rename(from, to) }

// removeFile removes name; nothing on these systems keeps a file that another
// program holds open from being removed.
func removeFile(name string) error { return os.Remove(name) }
