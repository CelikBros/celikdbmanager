package mariadb

import (
	"context"
	"database/sql/driver"
	"errors"
	"io"
	"strings"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// errNoPasswordCheck answers a sign-in the server let through without
// checking the person's password (passwordChecked). The connection is closed
// already.
var errNoPasswordCheck = &engine.Error{Code: engine.CodeNoPasswordCheck, Position: -1, Message: "the server let the sign-in " +
	"through without checking the password: the account is identified by the system account of the program that " +
	"connects (unix_socket), has no password, is the anonymous account, or the server runs without its accounts " +
	"(skip-grant-tables). This tool signs in only where the server checks the password: the account for this user and " +
	"address must be identified by a password (mysql_native_password or ed25519), without unix_socket. Nothing was run " +
	"on that connection but the question of how it was signed in"}

// errNoPassword answers a sign-in without a password, before any connection
// is made (Driver.Open): an account without a password signs in with the
// empty one, and nothing the server says afterwards tells that apart from a
// checked password.
var errNoPassword = &engine.Error{Code: engine.CodeNoPasswordCheck, Position: -1, Message: "no password was given. This " +
	"tool signs in only with a password the server checks: the account for this user and address must be identified by " +
	"a password"}

// passwordChecked refuses a connection whose sign-in did not rest on the
// password the person gave. A session has a password (Driver.Open refuses
// an empty one before connecting). Nothing of the driver's has run on the
// connection yet: the
// library sends no statement on connecting (config: no Params, no SET NAMES),
// and this check runs before charsets.
//
// The packets of the sign-in do not tell. The server's first packet names its
// default method, and the library answers with the password scrambled for it;
// an account identified via unix_socket then signs in without asking for
// anything more, as an account of mysql_native_password does: the plugin needs
// no client part ("Authentication Plugin - Unix Socket", MariaDB: the server
// asks the operating system which user owns the other end of the socket). So
// the server is asked, in one SELECT that reads two values and nothing else:
//   - @@external_user is not NULL: a plugin that takes the user from outside
//     the server signed the connection in ("external_user": "External user
//     name set by the plugin used to authenticate the client. NULL if native
//     MariaDB authentication is used"; MySQL: "With native (built-in) MySQL
//     authentication, or if the plugin does not set the value, this
//     variable is NULL"). On the lab's MariaDB 11.8 it is the system user's
//     name after unix_socket, also for an account identified via
//     "unix_socket OR mysql_native_password" signed in with its right
//     password over the socket (the first method that succeeds wins), and
//     NULL after mysql_native_password and ed25519
//     (TestASignInWithoutAPasswordIsRefused). PAM and GSSAPI may set it too
//     (not run): the library cannot sign in with either, as it has no client
//     part for PAM's dialog nor for GSSAPI (auth_*.go, go-sql-driver/mysql
//     v1.11.0) and cleartext passwords are refused (config). The methods it
//     can sign in with are mysql_native_password, client_ed25519 and parsec
//     (MariaDB) and caching_sha2_password and sha256_password (MySQL), all of
//     which check a password;
//   - CURRENT_USER() names no user: the anonymous account (the empty user name at a host), which
//     a sign-in reaches when no account of the given name matches, or a server
//     started with skip-grant-tables, under which every sign-in is let
//     through and CURRENT_USER() is "@" (lab, 11.8; "CURRENT_USER");
//     MySQL names that user "skip-grants user" ("skip-grant-tables", MySQL;
//     not run: the lab has no MySQL).
func passwordChecked(ctx context.Context, conn driver.Conn) error {
	q, ok := conn.(driver.QueryerContext)
	if !ok {
		return &engine.Error{Code: engine.CodeEngine, Position: -1, Message: "how the connection was signed in could not be asked"}
	}
	rows, err := q.QueryContext(ctx, "SELECT @@external_user, CURRENT_USER()", nil)
	if err != nil {
		return err
	}
	defer rows.Close()
	values := make([]driver.Value, 2)
	if err := rows.Next(values); err != nil {
		if errors.Is(err, io.EOF) {
			err = &engine.Error{Code: engine.CodeEngine, Position: -1, Message: "the server did not say how the connection was signed in"}
		}
		return err
	}
	if values[0] != nil {
		return errNoPasswordCheck
	}
	var current string
	switch v := values[1].(type) {
	case []byte:
		current = string(v)
	case string:
		current = v
	default:
		return errNoPasswordCheck
	}
	user := current
	if i := strings.LastIndexByte(current, '@'); i >= 0 {
		user = current[:i]
	}
	if user == "" || user == "skip-grants user" {
		return errNoPasswordCheck
	}
	return nil
}
