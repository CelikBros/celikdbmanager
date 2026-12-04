//go:build !unix

package app

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// secureDataDir checks the resolved data directory and closes it to other
// accounts, by its path (see the comment at the top of datadir.go). On Windows
// the directory's access list, set here and passed on to everything made
// inside it, is what keeps other accounts out.
func secureDataDir(dir string) error {
	if err := checkOwner(dir); err != nil {
		return errOwner(dir, err)
	}
	if err := checkContents(dir); err != nil {
		return err
	}
	if err := protectDataDir(dir); err != nil {
		return errProtect(dir, err)
	}
	// What came in before the directory was closed is looked at as well.
	if err := checkContents(dir); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if err := protectOwnFile(path); err != nil {
			return errProtectFile(path, err)
		}
	}
	return nil
}

// checkContents refuses a directory that holds anything but the program's own
// files, and an own file that is not a plain file of the running account.
func checkContents(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return errUnreadable(dir, err)
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return checkEntries(dir, names, func(name string) error { return checkOwnFile(filepath.Join(dir, name)) })
}

// writeOwnFile writes one of the program's own files in the data directory
// anew: whatever had the name is removed first, and the file is made new
// (never opened through a link or another file that had the name), then
// checked and brought under the directory's protection like the program's
// other files.
func writeOwnFile(dir, name string, data []byte) error {
	path := filepath.Join(dir, name)
	if err := removeOwnFile(dir, name); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	if err := f.Close(); werr == nil {
		werr = err
	}
	if werr != nil {
		_ = os.Remove(path)
		return werr
	}
	if err := checkOwnFile(path); err != nil {
		return err
	}
	return protectOwnFile(path)
}

// removeOwnFile removes one of the program's own files from the data
// directory, if it is there.
func removeOwnFile(dir, name string) error {
	err := os.Remove(filepath.Join(dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
