// Package core holds nothing but this note and the test that keeps the core
// free of engines.
//
// The core is every package under internal/core: work (open engine sessions
// and consoles), standalone (setup, password, encrypted store, browser
// sign-in) and httpapi (the HTTP side that joins them). It never names an
// engine: it imports no driver package and no database library, and no
// driver's identifier appears in it. What it does with an engine it learns from
// the driver's answers through internal/engine. The only places that know
// which drivers exist are internal/drivers and the program's start-up
// (internal/app).
package core
