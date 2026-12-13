package app

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
	"github.com/CelikBros/celikdbmanager/internal/core/transfer"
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
//     its first moment, and so is each missing directory above it, one at a
//     time, after the deepest one that exists has been checked (see
//     dataDir.make); a refusal removes what the start made. An existing
//     directory must belong to the running account (on Windows, see
//     acceptedOwner), and may hold only the program's own files (the store,
//     the lock file, the setup code and the store's temporary files); one
//     holding anything else is refused before anything in it is changed, so
//     that the program never rewrites the access of a tree of somebody's
//     files.
//   - The directory is then closed to other accounts, its contents checked
//     again (nothing may have come in meanwhile), and each of the program's
//     own files is checked (a plain file of the running account with no other
//     name) and brought under the directory's protection (see secureDataDir).
//   - On Unix, every directory above it must be closed to other accounts as
//     well, and the checks and changes are made through one handle of the
//     directory rather than by name (see datadir_unix.go).
//   - On Windows, the directory is opened once, before it is first checked,
//     and that handle is held for as long as the program runs: the checks and
//     the change of its access list are made through it, and while it is held
//     neither the directory nor any directory above it can be renamed or
//     removed (see heldDir in datadir_windows.go).

// setupCodeFile holds the one-time setup code until setup has succeeded.
const setupCodeFile = "setup-code.txt"

// lockFile is the file in the data directory that a running program holds.
const lockFile = ".lock"

// clientHome is the home directory the client programs of exports and imports
// are given (transfer.LocalRunner.Home): on Windows a path under the lock file,
// which is a file the running program holds, so that nothing can be made
// beneath it; elsewhere "", the runner's own /nonexistent.
func clientHome(data string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(data, lockFile, "no-home")
	}
	return ""
}

// ownFile reports whether a name in the data directory is one of the program's
// own files: the store, the lock file, the setup code, or a temporary file the
// store writes before it replaces itself (see standalone's Store.write).
func ownFile(name string) bool {
	return name == standalone.StoreFile || name == lockFile || name == setupCodeFile || leftover(name)
}

// leftover reports whether a name is one of the store's temporary files, which
// a program that was stopped while writing leaves behind (the store removes
// them when it is opened, once the directory is held: standalone's
// OpenStore), or a file of an export or an import (see transfer.OwnFile),
// which does not outlive the program that made it (removeTransferFiles).
func leftover(name string) bool {
	return strings.HasPrefix(name, ".store-") && strings.HasSuffix(name, ".tmp") || transfer.OwnFile(name)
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

// dataDir is the data directory as the program holds it.
type dataDir struct {
	// path is the resolved path everything uses.
	path string
	// held is what keeps the directory where it is while the program runs
	// (on Windows, its handle, see heldDir); closing it lets it go.
	held io.Closer
	// made are the directories this start made, the data directory and the
	// missing ones above it, from the top down.
	made []string
}

// Close lets the directory go.
func (d *dataDir) Close() error {
	if d.held == nil {
		return nil
	}
	err := d.held.Close()
	d.held = nil
	return err
}

// removeMade removes the directories this start made, the deepest first. A
// directory that is not empty is left as it is.
func (d *dataDir) removeMade() {
	for i := len(d.made) - 1; i >= 0; i-- {
		_ = os.Remove(d.made[i])
	}
	d.made = nil
}

// afterStep, when set (by tests), is called between the steps of preparing the
// data directory, with the name of the step just done.
var afterStep func(step string)

func step(name string) {
	if afterStep != nil {
		afterStep(name)
	}
}

// openDataDir prepares the data directory given at start (see the comment at
// the top of this file) and returns it, held. On a refusal nothing this start
// made is left behind.
func openDataDir(given string) (_ *dataDir, err error) {
	abs, err := filepath.Abs(given)
	if err != nil {
		return nil, fmt.Errorf("the data directory %s cannot be found: %w", given, err)
	}
	if isRoot(abs) {
		return nil, errRoot(abs)
	}
	d := &dataDir{}
	defer func() {
		if err != nil {
			_ = d.Close()
			d.removeMade()
		}
	}()
	if _, err := os.Lstat(abs); errors.Is(err, fs.ErrNotExist) {
		if err := d.make(abs); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, fmt.Errorf("the data directory %s cannot be read: %w", abs, err)
	}

	dir, err := realPath(abs)
	if err != nil {
		return nil, fmt.Errorf("the data directory %s cannot be found: %w", abs, err)
	}
	if isRoot(dir) {
		return nil, errRoot(dir)
	}
	if err := checkNoLinks(dir); err != nil {
		return nil, fmt.Errorf("the data directory %s is refused: %w; give a directory on a path without links", dir, err)
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("the data directory %s is not a directory", dir)
	}
	step("resolved")
	held, err := secureDataDir(dir)
	if err != nil {
		return nil, err
	}
	d.path, d.held = dir, held
	return d, nil
}

// make makes a data directory that does not exist yet, and each missing
// directory above it, one at a time, each closed to other accounts from its
// first moment (see createPrivateDir). The deepest directory above it that
// exists is looked at first, before anything is made: it is resolved, it may
// hold no link that resolving leaves (see checkNoLinks), and on Unix it and
// every directory above it must keep to the rule for the directories above
// the data directory (see checkMadeUnder). What is made is recorded, so that a
// refusal removes it.
func (d *dataDir) make(abs string) error {
	var missing []string
	top := abs
	for {
		_, err := os.Lstat(top)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("the data directory %s cannot be made: %s cannot be read: %w", abs, top, err)
		}
		missing = append(missing, top)
		parent := filepath.Dir(top)
		if parent == top {
			return fmt.Errorf("the data directory %s cannot be made: %s does not exist", abs, top)
		}
		top = parent
	}
	real, err := realPath(top)
	if err != nil {
		return fmt.Errorf("the data directory %s cannot be made: %s cannot be found: %w", abs, top, err)
	}
	if info, err := os.Stat(real); err != nil || !info.IsDir() {
		return fmt.Errorf("the data directory %s cannot be made: %s is not a directory", abs, top)
	}
	if err := checkNoLinks(real); err != nil {
		return fmt.Errorf("the data directory %s is refused: %w; give a directory on a path without links", abs, err)
	}
	if err := checkMadeUnder(abs, real); err != nil {
		return err
	}
	for i := len(missing) - 1; i >= 0; i-- {
		rel, err := filepath.Rel(top, missing[i])
		if err != nil {
			return fmt.Errorf("the data directory %s cannot be made: %w", abs, err)
		}
		path := filepath.Join(real, rel)
		if err := createPrivateDir(path); err != nil {
			return fmt.Errorf("the data directory %s cannot be made: %s: %w", abs, path, err)
		}
		d.made = append(d.made, path)
	}
	return nil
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

// removeTransferFiles removes the files of exports and imports (transfer.OwnFile)
// that a program stopped while a job ran left behind: a job does not outlive
// the program that ran it, and a command's private file holds a password. It
// runs once the directory is held, so that no other program is using one. The
// store's own temporary files are the store's to remove (standalone's
// OpenStore).
func removeTransferFiles(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if transfer.OwnFile(e.Name()) {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}
