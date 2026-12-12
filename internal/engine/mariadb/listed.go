package mariadb

import "strings"

// What a sign-in bound to a list of databases (engine.OpenOptions.Databases)
// holds on MariaDB.
//
// A connection is to the server, not to one database: a statement may name an
// object of any database with a qualified name, and USE changes the default
// database of the connection ("Identifier Qualifiers"; "USE"). What a person
// writes in a console is never parsed to find the databases it names, and
// nothing reads the console's default database after a statement. So the
// list holds in two ways:
//
//   - the driver holds everything it writes itself: the server's databases
//     are listed only where listed (listedOnly), the activity shows and Stop
//     stops only statements in a listed database or none (listedOrNone), and
//     a place, a plan or a console's scope naming another database is refused
//     with engine.CodeDatabaseNotListed before anything is sent (the Ref and
//     Path checks at each method's start);
//   - the account may reach only listed databases: every new connection
//     reads the account's grants and is refused with
//     engine.CodeDatabaseNotListed when one of them reaches a database
//     outside the list (grantsChecked, grants.go): a grant at the level of a
//     database, a table, a column or a routine, the account's own or
//     PUBLIC's, must name one listed database, and a global right, a role or
//     a proxy grant refuses the sign-in, also without the refusal of
//     privileged users. Behind the grants, every database the server lists
//     to the account (information_schema.SCHEMATA) must be a listed one
//     (wayShown), which catches a right this tool does not read.
//
// A qualified name or a USE in the console reaches what the account's rights
// let it reach, and the engine refuses the rest (a read, a write and a USE of
// a database the account holds no right on are refused with permission_denied,
// TestADatabaseMadeOutsideTheListEndsTheConsole). Those rights may reach a database that does not exist yet: a
// right of PUBLIC or of an anonymous account on a pattern (test\_% as an
// installer may leave it), which the account is not shown as its own, lets it
// make a database outside the list with CREATE DATABASE. So under a list,
// after every console statement that is not classed a read, and after a read
// the server refused as a write, the console asks the server again which
// databases it lists to the account on the console's own connection
// (listedStill); one outside the list ends the console with
// engine.CodeDatabaseNotListed (wayShown), and every later connection of the
// sign-in is refused by the backstop above
// (TestADatabaseMadeOutsideTheListEndsTheConsole).
//
// What stays:
//
//   - the one statement that makes the database runs before the check, and
//     a compound statement or a procedure (both asked before they run) may
//     make one and write into it before the check;
//   - the grants are read when a connection is made. A grant made while a
//     connection is open, a console's included, is seen only at the
//     session's next connection; the open one reaches what the new grant lets
//     it reach until it closes, or until a statement that is not a read
//     finds the database the grant names listed to it
//     (TestAGrantAddedAfterTheOpenRefusesTheNextConnection,
//     TestAUseOfADatabaseGrantedAfterTheOpenEndsTheConsole).

// listedOrNone is the condition, with its arguments, that a statement of the
// process list runs with a listed default database or with none (DB, "Information
// Schema PROCESSLIST Table"); "" when the sign-in has no list. Activity shows
// those statements, and Stop stops only those: a statement in a database
// outside the list is not found.
func (s *session) listedOrNone() (string, []any) {
	only, args := s.listedOnly("DB")
	if only == "" {
		return "", nil
	}
	return " AND (COALESCE(DB, '') = ''" + strings.Replace(only, " AND ", " OR ", 1) + ")", args
}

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
