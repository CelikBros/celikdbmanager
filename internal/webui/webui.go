// Package webui holds the built web screens, embedded into the program.
//
// The screens are built into the directory dist by their own build. Until they
// are, dist holds only a placeholder file, and the program answers with a plain
// page that says the screens are not part of this build.
package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// FS returns the built screens, with index.html at its root when they exist.
func FS() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		// fs.Sub fails only for a malformed directory name, and "dist" is
		// not one.
		panic(err)
	}
	return sub
}
