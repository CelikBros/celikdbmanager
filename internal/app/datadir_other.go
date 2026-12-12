//go:build !windows && !unix

package app

import (
	"errors"
	"io"

	"github.com/CelikBros/celikdbmanager/internal/product"
)

// errUnsupported refuses to start on a system where the data directory cannot
// be closed to other accounts.
var errUnsupported = errors.New(product.Name + " cannot close its data directory to other accounts on this system")

func createPrivateDir(string) error             { return errUnsupported }
func realPath(string) (string, error)           { return "", errUnsupported }
func checkNoLinks(string) error                 { return errUnsupported }
func checkMadeUnder(string, string) error       { return errUnsupported }
func secureDataDir(string) (io.Closer, error)   { return nil, errUnsupported }
func writeOwnFile(string, string, []byte) error { return errUnsupported }
func removeOwnFile(string, string) error        { return errUnsupported }
func userDataDir() (string, error)              { return "", errUnsupported }
