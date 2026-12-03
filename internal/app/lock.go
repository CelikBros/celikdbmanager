package app

import (
	"fmt"
	"io"

	"github.com/CelikBros/celikdbmanager/internal/product"
)

// lockFile is the file in the data directory that a running program holds.
const lockFile = ".lock"

type closer = io.Closer

// errInUse refuses a data directory another running program holds. Two
// programs on one directory would each overwrite what the other saved: a
// connection deleted in one would come back from the other.
func errInUse(dir string) error {
	return fmt.Errorf("another %s is already running with the data directory %s; stop it, or give this one another directory", product.Name, dir)
}
