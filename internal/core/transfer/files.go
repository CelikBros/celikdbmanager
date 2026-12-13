package transfer

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
)

// Every file of a transfer lives directly in the program's data directory,
// which is closed to every other account (see the app's data directory rules),
// under a name of this package's own making: "transfer-", 32 random hex
// digits, and one of a few endings. No part of a name ever comes from a
// request. The data directory accepts these names as the program's own
// (OwnFile), and removes them when the program starts (a job does not outlive
// the program that ran it).

// The endings of a transfer's files.
const (
	// EndingSQL: an export as the client program wrote it.
	EndingSQL = ".sql"
	// EndingGzip: an export the core compressed.
	EndingGzip = ".sql.gz"
	// EndingUpload: a file sent for import, as it was sent.
	EndingUpload = ".upload"
	// EndingPrivate: a file a command needs (a password file), on a system
	// other than Linux, where the runner hands it in memory (Runner.Run).
	EndingPrivate = ".private"
)

var ownName = regexp.MustCompile(`^transfer-[0-9a-f]{32}(\.sql|\.sql\.gz|\.upload|\.private)$`)

// OwnFile reports whether a name in the data directory is a transfer's file.
func OwnFile(name string) bool { return ownName.MatchString(name) }

// FileName makes a new name of a transfer's file with the given ending.
func FileName(ending string) string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on a supported system
	}
	return "transfer-" + hex.EncodeToString(b) + ending
}

// Create makes a new transfer file in dir, readable and writable by the tool's
// own account only, which must not exist yet.
func Create(dir, ending string) (*os.File, error) {
	for range 3 {
		f, err := os.OpenFile(filepath.Join(dir, FileName(ending)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		return f, err
	}
	return nil, fs.ErrExist
}

// WritePrivate writes content to a new private file in dir and returns its
// path. A file that could not be written whole is removed.
func WritePrivate(dir string, content []byte) (string, error) {
	f, err := Create(dir, EndingPrivate)
	if err != nil {
		return "", err
	}
	_, werr := f.Write(content)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		_ = os.Remove(f.Name())
		return "", errors.Join(werr, cerr)
	}
	return f.Name(), nil
}
