// Package drivers is the one place that knows which engine drivers the program
// is built with. The core never imports a driver; it is handed the registry
// made here.
package drivers

import (
	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/mariadb"
	"github.com/CelikBros/celikdbmanager/internal/engine/postgres"
)

// All returns every driver the program is built with.
func All() []engine.Driver {
	return []engine.Driver{mariadb.New(), postgres.New()}
}

// Registry returns a registry holding every driver. It fails when one of them
// breaks the rules of the contract.
func Registry() (*engine.Registry, error) {
	reg := new(engine.Registry)
	for _, d := range All() {
		if err := reg.Register(d); err != nil {
			return nil, err
		}
	}
	return reg, nil
}

// FeaturesDocument is the content of docs/FEATURES.md: the feature-by-engine
// table as the drivers themselves answer it.
func FeaturesDocument() string {
	return "# Features by engine\n\n" +
		"This file is generated from the drivers' own answers. Do not edit it: run\n" +
		"`go test ./internal/drivers -update` after a driver's answers change.\n\n" +
		"\"yes\" and \"differs\" mean the feature works; \"differs\" says how it is different on\n" +
		"that engine. \"no\" means the engine does not have it and the screens leave it out.\n" +
		"An answer is what the driver declares for its engine family; which engine versions\n" +
		"the drivers have been proven on is written in `docs/DRIVER-MODEL.md`.\n\n" +
		engine.Table(All())
}
