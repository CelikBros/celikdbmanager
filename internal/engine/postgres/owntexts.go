package postgres

import "strconv"

// The texts below are every SQL text the driver itself sends on a console's
// connection; placeQuery (place.go) and isolationText are the others, and the
// library's Ping sends a comment ("-- ping"). On that connection the search
// path is the person's: a default of the database or the role (ALTER
// DATABASE ... SET search_path, ALTER ROLE ... SET, which their owners may
// set), or the person's own SET, may put a schema before pg_catalog, and a
// function, operator, type or relation of the same name there would then be
// found first and run with the rights of whoever opened the console ("Schemas",
// "The System Catalog Schema"; "Writing SECURITY DEFINER Functions Safely";
// the sixth review's A). So every function, type and relation is named with
// pg_catalog, and every operator as OPERATOR(pg_catalog.x) ("Operator
// Invocation"). A string constant here holds no backslash and is a plain
// '...' string, which reads the same whether standard_conforming_strings is
// on or off ("String Constants"). TestTheDriversOwnConsoleTextsNameEverything
// reads each of them with the lexer and checks it, and checks that the
// package sends nothing else on a console's connection.
//
// The connections of a session's pool are not a console's: they start with
// the search path fixed (fill), so their texts may name the catalog without
// pg_catalog.
const (
	// searchPathText makes the schema a console is opened in the first
	// place of the search path ("set_config", "Configuration Settings
	// Functions").
	searchPathText = `SELECT pg_catalog.set_config('search_path', $1, false)`
	// holdStringsText holds standard_conforming_strings at its present value
	// as a setting of the session (Console).
	holdStringsText = `SELECT pg_catalog.set_config('standard_conforming_strings', ` +
		`pg_catalog.current_setting('standard_conforming_strings'), false)`
	// isolationText asks a transaction's isolation level and the time limit
	// the person's statements have; SHOW takes no snapshot (Place).
	isolationText = "SHOW transaction_isolation; SHOW statement_timeout"
	// beginReadOnlyText, commitText and rollbackText begin and end the
	// console's own read-only transaction around a read (readOnlyRun). They
	// name nothing the search path reaches.
	beginReadOnlyText = "BEGIN READ ONLY"
	commitText        = "COMMIT"
	rollbackText      = "ROLLBACK"
)

// watchClientText sets client_connection_check_interval on a connection of a
// session's pool made before the session knew the server has it
// (watchClientLate). SET takes a value, not an expression.
const watchClientText = "SET client_connection_check_interval = '" + clientCheckInterval + "'"

// timeoutText sets the engine's own time limit, in milliseconds (Run). SET
// takes a value, not an expression, so nothing in it is looked up.
func timeoutText(ms int64) string {
	return "SET statement_timeout = " + strconv.FormatInt(ms, 10)
}
