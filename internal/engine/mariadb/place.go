package mariadb

import (
	"context"
	"database/sql"
	"encoding/hex"
	"strings"
	"unicode/utf8"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// placeQuery asks for the connection's default database, the account whose
// rights are checked, and the role set with SET ROLE ("DATABASE",
// "CURRENT_USER", "CURRENT_ROLE", MariaDB; "Information Functions", MySQL).
//
// Each value comes as the hexadecimal digits of its utf8mb4 bytes: the person
// may have changed character_set_results, and the server would then send the
// names in that set (unconverted); hexadecimal digits are the same bytes in
// every set the server sends results in. A stored function of the same name as
// a built-in one is reached only with its database's name ("Function Name
// Parsing and Resolution", MySQL; "CREATE FUNCTION", MariaDB), so the names
// below are the server's own. HEX writes its digits in the connection's
// character set, and character_set_results would convert them again (under
// utf16 every digit arrives as two bytes): each comes as CONVERT(... USING
// binary), unconverted, and the question carries LIMIT 1 against
// sql_select_limit (owntexts.go; the sixth review's H).
const placeQuery = "SELECT CONVERT(HEX(CONVERT(DATABASE() USING utf8mb4)) USING binary), " +
	"CONVERT(HEX(CONVERT(CURRENT_USER() USING utf8mb4)) USING binary), " +
	"CONVERT(HEX(CONVERT(CURRENT_ROLE() USING utf8mb4)) USING binary) LIMIT 1"

// Place reports where a statement run now would run, as the server says.
//
// Path is the default database, DATABASE(), or empty when the connection has
// none: a console opened without a database, or one whose default database
// was dropped ("DATABASE": NULL when there is no default database). A
// statement that names no database then fails with "No database selected"
// unless it names one.
//
// Search is empty: an unqualified name is looked up in the default database
// only. A temporary table there hides a table of the same name for the
// connection that made it ("CREATE TABLE", "CREATE TEMPORARY TABLE"), so a
// DROP TABLE t without a database drops the temporary t first; that is still
// the place Path names.
//
// User is CURRENT_USER(), the account the server checks rights for, as
// user@host. When a role is set (SET ROLE, or a default role), its rights are
// added to the account's ("Roles Overview", MariaDB), and User is the account
// followed by " + " and CURRENT_ROLE(). On MySQL, CURRENT_ROLE() names every
// active role, separated by commas, or NONE (untested: the lab has no MySQL).
// Inside a routine of SQL SECURITY DEFINER the server checks its definer's
// rights; between statements, when Place may be asked, no routine runs.
//
// What the question costs: it is one SELECT of one row that reads no table,
// the same kind of query as the one refresh runs after every statement of the
// console. After it, ROW_COUNT() is -1 and FOUND_ROWS() is 1, as refresh left
// them ("ROW_COUNT", "FOUND_ROWS"); it raises no warning, and a SELECT that
// reads no table and raises none leaves the list of warnings as it was
// (refresh, checked on the lab's 11.8), which refresh has already emptied. It
// reads no table, so under autocommit=0 it opens no transaction, and inside a
// transaction it takes no consistent snapshot: InnoDB makes the read view at
// the first consistent read of a table ("Consistent Nonlocking Reads", MySQL;
// "InnoDB Isolation Levels", MariaDB). TestAPlaceDisturbsNothing checks the
// lot. The context is honoured, bounded by engine.PlaceTimeout, as the
// driver's other questions honour theirs (guard: KILL QUERY, and the
// connection only five seconds later). A server that does not answer at all
// within that costs the console its connection, and with it an open
// transaction: Place answers CodeTimeLimit, and every later call
// errConsoleLost (lose; TestFALostConsoleSaysSo).
func (c *console) Place(ctx context.Context) (engine.Place, error) {
	if !c.run.TryLock() {
		return engine.Place{}, notNow("a statement of this console is running, or its result is still open")
	}
	defer c.run.Unlock()
	c.mu.Lock()
	gone := c.closed || c.broken
	c.mu.Unlock()
	if gone {
		return engine.Place{}, errConsoleLost
	}
	ctx, cancel := context.WithTimeout(ctx, engine.PlaceTimeout)
	defer cancel()

	var database, user, role sql.NullString
	found, err := c.p.one(ctx, c.placeText(), nil, &database, &user, &role)
	if err != nil {
		// A server that does not answer within the bound is sent KILL QUERY,
		// and five seconds later the library closes the connection (guard):
		// the console is lost from then on (engine.Console.Place).
		return engine.Place{}, c.failed(c.s.wrap(ctx, err))
	}
	unexpected := &engine.Error{Code: engine.CodeEngine, Message: "the server's answer about the place has an unexpected form", Position: -1}
	if !found || !user.Valid {
		return engine.Place{}, unexpected
	}
	var p engine.Place
	name := func(v sql.NullString) (string, bool) {
		b, err := hex.DecodeString(v.String)
		if err != nil {
			return "", false
		}
		return validName(string(b)), true
	}
	if database.Valid {
		db, ok := name(database)
		if !ok {
			return engine.Place{}, unexpected
		}
		p.Path = engine.Path{db}
	}
	if p.User, found = name(user); !found {
		return engine.Place{}, unexpected
	}
	if role.Valid {
		r, ok := name(role)
		if !ok {
			return engine.Place{}, unexpected
		}
		if r != "" && r != "NONE" {
			p.User += " + " + r
		}
	}
	return p, nil
}

// validName makes a name the server sent valid UTF-8. Names are stored in
// utf8mb3 ("Identifier Names"), so this changes nothing the server keeps; it
// guards the tool's own texts all the same.
func validName(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return strings.ToValidUTF8(s, "�")
}

func notNow(message string) error {
	return &engine.Error{Code: engine.CodeNotNow, Message: message, Position: -1}
}
