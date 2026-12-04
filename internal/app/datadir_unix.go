//go:build !windows

package app

import "os"

// protectDataDir gives the data directory the mode 0700: only its owner may
// look into it. The store file inside is written with the mode 0600.
func protectDataDir(dir string) error {
	return os.Chmod(dir, 0o700)
}

// userDataDir is the user's configuration directory, the system's place for a
// program's own files ($XDG_CONFIG_HOME, ~/.config, ~/Library/Application
// Support).
func userDataDir() (string, error) {
	return os.UserConfigDir()
}
