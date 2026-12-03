// Package engine is the contract between the core and the engine drivers.
//
// The core owns everything that is the same for every engine and never names an
// engine. A driver owns everything that is particular to one engine family and
// answers through the types in this package. What a screen offers is decided by
// the driver's answers (see Feature and Answer), never by the engine's
// identifier.
//
// This package imports no driver and no database library. The design it follows,
// and the parts of the contract that are planned but not written yet, are in
// docs/DRIVER-MODEL.md.
package engine
