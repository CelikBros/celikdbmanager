package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
	"github.com/CelikBros/celikdbmanager/internal/product"
)

// The data directory holds the store of saved connections. Before anything is
// kept there, openDataDir makes sure that it is the program's own and closed to
// every other account of the computer, on every system:
//
//   - The path is resolved once, at start, to the directory's real absolute
//     path: every link, junction or symbolic link in any part of it is
//     followed, and that one resolved path is then used for protecting,
//     checking, locking and the store. Resolving rather than refusing: a link
//     in a parent directory is ordinary on some systems (macOS's /var, a home
//     directory moved elsewhere), and once the real path is in use a link that
//     is changed later changes nothing for the running program. The resolved
//     path is checked to hold no link or other reparse point in any part; one
//     that resolving cannot take away (a cloud-synchronised folder, for
//     example) is refused.
//   - A volume root or file-system root is refused, as given and as resolved.
//   - A directory that does not exist is made, closed to other accounts from
//     its first moment. An existing directory must belong to the running
//     account (see checkOwner), and may hold only the program's own files
//     (the store, the lock file and the store's temporary files); one holding
//     anything else is refused before anything in it is changed, so that the
//     program never rewrites the access of a tree of somebody's files.
//   - The directory is then closed to other accounts, its contents checked
//     again (nothing may have come in meanwhile), and each of the program's
//     own files is checked (a plain file of the running account with no other
//     name) and brought under the directory's protection (see secureDataDir).
//   - On Unix, every directory above it must be closed to other accounts as
//     well, and the checks and changes are made through one handle of the
//     directory rather than by name (see datadir_unix.go).

// setupCodeFile holds the one-time setup code until setup has succeeded.
const setupCodeFile = "setup-code.txt"

// lockFile is the file in the data directory that a running program holds.
const lockFile = ".lock"

// ownFile reports whether a name in the data directory is one of the program's
// own files: the store, the lock file, the setup code, or a temporary file the
// store writes before it replaces itself (see standalone's Store.write).
func ownFile(name string) bool {
	return name == standalone.StoreFile || name == lockFile || name == setupCodeFile || leftover(name)
}

// leftover reports whether a name is one of the store's temporary files, which
// a program that was stopped while writing leaves behind.
func leftover(name string) bool {
	return strings.HasPrefix(name, ".store-") && strings.HasSuffix(name, ".tmp")
}

// isRoot reports whether a clean absolute path is the root of a volume or of
// the file system.
func isRoot(path string) bool {
	return filepath.Dir(path) == path
}

func errRoot(path string) error {
	return fmt.Errorf("%s keeps its data in a directory of its own, so %s, the root of a drive or file system, is refused; give a directory inside it",
		product.Name, path)
}

// openDataDir prepares the data directory given at start (see the comment at
// the top of this file) and returns the resolved path that everything after
// uses.
func openDataDir(given string) (dir string, err error) {
	abs, err := filepath.Abs(given)
	if err != nil {
		return "", fmt.Errorf("the data directory %s cannot be found: %w", given, err)
	}
	if isRoot(abs) {
		return "", errRoot(abs)
	}
	made := ""
	defer func() {
		if err != nil && made != "" {
			// A directory this start made, and so still empty, is not
			// left behind by a refusal.
			_ = os.Remove(made)
		}
	}()
	if _, err := os.Lstat(abs); errors.Is(err, fs.ErrNotExist) {
		// Made through the path as given; it is resolved below, with the
		// directory that already existed.
		if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
			return "", fmt.Errorf("the data directory %s cannot be made: %w", abs, err)
		}
		if err := createPrivateDir(abs); err != nil {
			return "", fmt.Errorf("the data directory %s cannot be made: %w", abs, err)
		}
		made = abs
	} else if err != nil {
		return "", fmt.Errorf("the data directory %s cannot be read: %w", abs, err)
	}

	dir, err = realPath(abs)
	if err != nil {
		return "", fmt.Errorf("the data directory %s cannot be found: %w", abs, err)
	}
	if isRoot(dir) {
		return "", errRoot(dir)
	}
	if err := checkNoLinks(dir); err != nil {
		return "", fmt.Errorf("the data directory %s is refused: %w; give a directory on a path without links", dir, err)
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return "", fmt.Errorf("the data directory %s is not a directory", dir)
	}
	if err := secureDataDir(dir); err != nil {
		return "", err
	}
	return dir, nil
}

func errUnreadable(dir string, err error) error {
	return fmt.Errorf("the data directory %s cannot be read: %w", dir, err)
}

func errOwner(dir string, err error) error {
	return fmt.Errorf("the data directory %s is refused: %w; give a directory of your own, or one that does not exist yet", dir, err)
}

func errProtect(dir string, err error) error {
	return fmt.Errorf("the data directory %s cannot be closed to other users: %w", dir, err)
}

func errProtectFile(path string, err error) error {
	return fmt.Errorf("the file %s cannot be closed to other users: %w", path, err)
}

// checkEntries refuses a directory that holds anything but the program's own
// files, and an own file that check refuses.
func checkEntries(dir string, names []string, check func(name string) error) error {
	for _, name := range names {
		if !ownFile(name) {
			return fmt.Errorf("the data directory %s holds files or directories that are not %s's own, so it is refused; "+
				"the data directory must be empty, not exist yet, or hold only what this program keeps there (%s, %s, %s and the store's temporary files)",
				dir, product.Name, standalone.StoreFile, lockFile, setupCodeFile)
		}
		if err := check(name); err != nil {
			return fmt.Errorf("the file %s in the data directory is refused: %w", filepath.Join(dir, name), err)
		}
	}
	return nil
}

// removeLeftovers removes the store's temporary files that a program stopped
// while writing left behind. It runs once the directory is held, so that no
// other program is writing one.
func removeLeftovers(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if leftover(e.Name()) {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}
