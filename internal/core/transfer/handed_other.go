//go:build !linux

package transfer

import "github.com/CelikBros/celikdbmanager/internal/engine"

// handFiles hands a command's files to the program as private files in dir,
// the data directory (see Runner.Run): this system offers no file in memory
// that a program can be handed and open by a path.
func handFiles(dir string, files []engine.CommandFile) (*handedFiles, error) {
	return writeFiles(dir, files)
}
