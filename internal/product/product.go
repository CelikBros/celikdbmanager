// Package product holds the product's displayed name and version. Nothing else
// in the code spells the name: a test in this package checks that.
package product

// Name is the product's name as it is written on screens and pages.
const Name = "CelikDBManager"

// Version is the version of this build. It is a variable so that a release
// build can stamp it with the linker:
//
//	go build -ldflags "-X github.com/CelikBros/celikdbmanager/internal/product.Version=1.2.3" ./cmd/celikdbmanager
//
// A build that does not stamp it keeps the value below.
var Version = "0.0.0-dev"
