package mariadb

import "strings"

// What a sign-in bound to a list of databases (engine.OpenOptions.Databases)
// holds on MariaDB, and what only the server's grants hold.
//
// A connection is to the server, not to one database: a statement may name an
// object of any database with a qualified name, and USE changes the default
// database of the connection ("Identifier Qualifiers"; "USE"). So:
//
//   - the driver holds everything it writes itself: the server's databases
//     are listed only where listed (listedOnly), and a place, a plan or a
//     console's scope naming another database is refused with
//     engine.CodeDatabaseNotListed before anything is sent (the Ref and Path
//     checks at each method's start), so the tree, the outline, the grid, a
//     change's plan and a console's default database never reach another
//     database;
//   - what a person writes in a console is never parsed to find the
//     databases it names: a qualified name or a USE in the console reaches
//     whatever the account's own grants let it reach ("GRANT", "Privilege
//     Levels"). In the panel way the account holds rights on its own
//     databases only (the refusal of a privileged user, privileged), which
//     are the ones the panel lists; the server's grants are the bound there.
//
// A cheap hold for the console's default database would be to read
// DATABASE() after each statement (one round trip, "DATABASE()") and, when a
// USE moved it outside the list, to answer the run with
// engine.CodeDatabaseNotListed and move it back with USE. It is proposed, not
// built: it would bound the default database only, not a qualified name.

// listedOnly is the condition, with its arguments, that the column names a
// listed database, compared byte for byte (nameKey); "" when the sign-in has
// no list.
func (s *session) listedOnly(column string) (string, []any) {
	names := s.settings.listed.Names()
	if names == nil {
		return "", nil
	}
	marks := make([]string, len(names))
	args := make([]any, len(names))
	for i, n := range names {
		marks[i] = "CAST(? AS BINARY)"
		args[i] = n
	}
	return " AND " + nameKey(column) + " IN (" + strings.Join(marks, ", ") + ")", args
}
