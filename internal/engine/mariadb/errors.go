package mariadb

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"

	"github.com/go-sql-driver/mysql"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Error numbers of the engine. The numbers and their meaning are those of
// "MariaDB Error Code Reference" and MySQL's "Server Error Message Reference".
const (
	errUnknownThread     = 1094 // ER_NO_SUCH_THREAD
	errUnknownQuery      = 1957 // ER_NO_SUCH_QUERY: KILL QUERY ID (MariaDB)
	errQueryInterrupted  = 1317 // ER_QUERY_INTERRUPTED: KILL QUERY
	errStatementTimeout  = 1969 // ER_STATEMENT_TIMEOUT: MariaDB's max_statement_time
	errExecutionTimeout  = 3024 // ER_QUERY_TIMEOUT: MySQL's max_execution_time
	errConnectionKilled  = 1927 // ER_CONNECTION_KILLED (MariaDB)
	errServerShutdown    = 1053 // ER_SERVER_SHUTDOWN
	errUnknownSystemVar  = 1193 // ER_UNKNOWN_SYSTEM_VARIABLE
	errTooManyConnection = 1040 // ER_CON_COUNT_ERROR
)

// codeOfNumber maps an error number to a code, then falls back on the class of
// the SQLSTATE the engine sent with it.
func codeOfNumber(number uint16, state string) engine.Code {
	switch number {
	case 1045, 1698, 1130: // access denied (using password), without password; host not allowed
		return engine.CodeSignIn
	case 1044, 1142, 1143, 1227, 1370, 1095, 1211, 1410: // denied on database, table, column, privilege, routine; not owner of thread; may not create user or grant
		return engine.CodeDenied
	case 1049, 1146, 1054, 1051, 1305, 1109, errUnknownThread: // unknown database, table, column, table to drop, routine, table in list; no such thread
		return engine.CodeNotFound
	case 1064, 1149: // syntax error
		return engine.CodeStatement
	case 1366, 1265:
		// ER_TRUNCATED_WRONG_VALUE_FOR_FIELD ("Incorrect integer value ...
		// for column"), WARN_DATA_TRUNCATED ("Data truncated for column"),
		// errors under strict mode: a value given that the column's type
		// refuses. Their SQLSTATEs (HY000, 01000) are of no class, while
		// the same refusal on other engines is a data exception (class 22,
		// as 1264 out of range and 1406 too long are here), so they are
		// answered as such.
		return engine.CodeStatement
	case 1062, 1451, 1452, 1048, 1216, 1217, 1586, 3819, 4025: // duplicate key, foreign keys, NULL not allowed, check constraints
		return engine.CodeConstraint
	case errQueryInterrupted:
		return engine.CodeStopped
	case errStatementTimeout, errExecutionTimeout:
		return engine.CodeTimeLimit
	case errConnectionKilled, errServerShutdown:
		return engine.CodeConnectionLost
	case errTooManyConnection, errTooManyUserConnections: // too many connections, the server's or the user's (connectionLimited)
		return engine.CodeConnectionLimit
	case 1129: // host blocked
		return engine.CodeUnreachable
	}
	if len(state) < 2 {
		return engine.CodeEngine
	}
	switch state[:2] {
	case "08":
		return engine.CodeConnectionLost
	case "22", "42":
		return engine.CodeStatement
	case "23":
		return engine.CodeConstraint
	case "28":
		return engine.CodeSignIn
	}
	return engine.CodeEngine
}

// engineError returns the engine's own error inside err, if there is one.
func engineError(err error) (*mysql.MySQLError, bool) {
	var my *mysql.MySQLError
	if errors.As(err, &my) {
		return my, true
	}
	return nil, false
}

// errorNumber returns the number of the engine's error inside err, or 0.
func errorNumber(err error) uint16 {
	if my, ok := engineError(err); ok {
		return my.Number
	}
	return 0
}

// isNumber reports whether err is the engine's error with that number.
func isNumber(err error, number uint16) bool {
	my, ok := engineError(err)
	return ok && my.Number == number
}

// wrap turns an error of the library into the contract's error. ctx is the
// request's context: when it has ended, that is why the work stopped, whatever
// the connection reported afterwards. It must be called before the driver
// cancels a context of its own derived from ctx.
func (s *session) wrap(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctx != nil && errors.Is(context.Cause(ctx), closedCause) {
		// Close ended the work (session.bind), whatever the connection
		// reported afterwards.
		return errSessionClosed
	}
	var own *engine.Error
	if errors.As(err, &own) {
		return own
	}
	if errors.Is(err, mysql.ErrCleartextPassword) {
		return errCleartext
	}
	out := &engine.Error{Code: engine.CodeEngine, Position: -1}

	my, isEngine := engineError(err)
	if isEngine && connectionLimited(my.Number, my.Message) {
		return connectionLimit(strconv.Itoa(int(my.Number)), s.scrub(my.Message))
	}
	if isEngine {
		state := string(my.SQLState[:])
		out.Code = codeOfNumber(my.Number, state)
		out.Message = bound(s.scrub(my.Message))
		out.State = strconv.Itoa(int(my.Number))
	} else {
		out.Message = bound(s.scrub(err.Error()))
	}

	switch {
	case ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
		out.Code = engine.CodeTimeLimit
	case ctx != nil && errors.Is(ctx.Err(), context.Canceled):
		out.Code = engine.CodeStopped
	case isEngine:
	case errors.Is(err, context.DeadlineExceeded):
		out.Code = engine.CodeTimeLimit
	case errors.Is(err, context.Canceled):
		out.Code = engine.CodeStopped
	case isTLS(err):
		out.Code = engine.CodeTLS
	case isDial(err):
		out.Code = engine.CodeUnreachable
	case isClosed(err):
		out.Code = engine.CodeConnectionLost
	}
	return out
}

// scrub removes the password from a text, in case a library ever put it there.
func (s *session) scrub(text string) string {
	if p := s.settings.password.Reveal(); p != "" {
		text = strings.ReplaceAll(text, p, "[secret]")
	}
	return text
}

func isTLS(err error) bool {
	var (
		verify   *tls.CertificateVerificationError
		unknown  x509.UnknownAuthorityError
		hostname x509.HostnameError
		invalid  x509.CertificateInvalidError
		record   tls.RecordHeaderError
		alert    tls.AlertError
	)
	return errors.As(err, &verify) || errors.As(err, &unknown) || errors.As(err, &hostname) ||
		errors.As(err, &invalid) || errors.As(err, &record) || errors.As(err, &alert) ||
		errors.Is(err, mysql.ErrNoTLS)
}

func isDial(err error) bool {
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		return true
	}
	var dns *net.DNSError
	return errors.As(err, &dns)
}

func isClosed(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) || errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, driver.ErrBadConn) ||
		errors.Is(err, sql.ErrConnDone) || errors.Is(err, mysql.ErrInvalidConn)
}

func notFound(format string, name string) error {
	return &engine.Error{Code: engine.CodeNotFound, Message: bound(strings.ReplaceAll(format, "%s", strconv.Quote(name))), Position: -1}
}

// errCleartext answers a server that asked for the password in clear text (the
// mysql_clear_password plugin, "Authentication Plugin - mysql_clear_password",
// MariaDB): the library refuses it, as the driver tells it to (config,
// AllowCleartextPasswords), with ErrCleartextPassword before anything is sent,
// and its own words tell the reader to change the connection string, which
// this tool has none of. TestACleartextPasswordIsNeverSent pins the library's
// error on a stand-in server.
var errCleartext = &engine.Error{Code: engine.CodeTLS, Position: -1, Message: "the server asked for the password in " +
	"clear text, and it was not sent: whoever answers on the way, or a server standing in for this one, would read " +
	"it. This tool never sends the password in clear text. Give the account a method that checks the password " +
	"without sending it, such as mysql_native_password, ed25519 or parsec"}

var errSessionClosed = &engine.Error{Code: engine.CodeConnectionLost, Message: "the session is closed", Position: -1}
