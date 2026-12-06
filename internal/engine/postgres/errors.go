package postgres

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// codeOfState maps an SQLSTATE to a code. The classes and codes are those of
// "PostgreSQL Error Codes", appendix A of the documentation.
func codeOfState(state string) engine.Code {
	switch state {
	case "28P01", "28000": // invalid_password, invalid_authorization_specification
		return engine.CodeSignIn
	case "42501": // insufficient_privilege
		return engine.CodeDenied
	case "42P01", "42703", "42883", "42704", "3D000", "3F000": // undefined table, column, function, object; invalid catalog, schema name
		return engine.CodeNotFound
	case stateTooManyConnections: // too_many_connections (wrap gives it words of its own: connectionLimit)
		return engine.CodeConnectionLimit
	case "57014": // query_canceled
		return engine.CodeStopped
	case "57P01", "57P02", "57P03": // admin_shutdown, crash_shutdown, cannot_connect_now
		return engine.CodeConnectionLost
	}
	if len(state) < 2 {
		return engine.CodeEngine
	}
	switch state[:2] {
	case "08": // connection exception
		return engine.CodeConnectionLost
	case "22", "42": // data exception; syntax error or access rule violation
		return engine.CodeStatement
	case "23": // integrity constraint violation
		return engine.CodeConstraint
	}
	return engine.CodeEngine
}

// wrap turns an error of the library into the contract's error. ctx is the
// context the work ran under: when it has ended, that is why the work stopped,
// whatever the connection reported afterwards.
func (s *session) wrap(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctx != nil && errors.Is(context.Cause(ctx), errSessionClosed) {
		// Close ended the work (session.bind), whatever the connection
		// reported afterwards.
		return errClosed
	}
	var own *engine.Error
	if errors.As(err, &own) {
		return own
	}
	// A change's request refused by the contract (engine.CheckChange)
	// stays what it is: its field and place are the answer.
	var input *engine.InputError
	if errors.As(err, &input) {
		return input
	}
	var large *pgproto3.ExceededMaxBodyLenErr
	if errors.As(err, &large) {
		return s.settings.rowTooLarge()
	}
	if cleartextRefused(err) {
		return errCleartext
	}
	if noPasswordCheck(err) {
		return errNoPasswordCheck
	}
	out := &engine.Error{Code: engine.CodeEngine, Position: -1}

	var pgErr *pgconn.PgError
	isPg := errors.As(err, &pgErr)
	if isPg && pgErr.Code == stateTooManyConnections {
		return connectionLimit(pgErr.Message)
	}
	if isPg {
		out.Code = codeOfState(pgErr.Code)
		out.Message = bound(pgErr.Message)
		out.State = pgErr.Code
		// The position stays -1 here: the server's position counts the
		// characters of the text it was sent, which only the console knows
		// to be the person's statement (outcome.fail, inStatement). The
		// grid's and the tree's errors point into the driver's own SQL.
	} else {
		out.Message = bound(s.scrub(err.Error()))
	}

	switch {
	case ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
		out.Code = engine.CodeTimeLimit
	case ctx != nil && errors.Is(ctx.Err(), context.Canceled):
		out.Code = engine.CodeStopped
	case isPg:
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

// inStatement converts the position the server gives for an error, a 1-based
// count of characters of the statement's text (the ErrorResponse field P,
// "Error and Notice Message Fields": "the value is a decimal ASCII integer,
// indicating an error cursor position as an index into the original query
// string. The first character has index 1, and positions are measured in
// characters not bytes"), into the contract's byte offset into the
// statement's UTF-8 text (engine.Error.Position), or -1 where there is none or
// it lies outside the text. The internal position (field p) points into
// another text, the internal query of a function the statement called, and is
// not reported as a position of the statement.
//
// The server counts the characters of the text as it holds it, in the
// database's encoding (server). In a database whose encoding is SQL_ASCII
// every byte is a character to the server, so there the position is a count
// of bytes (the sixth review's G: for SELECT 'ééé', nosuchcol the server says
// 18, the byte offset of nosuchcol plus one; read as characters it pointed at
// byte 20). In every other encoding the text was converted from
// UTF-8 character by character, and the count of characters is the count of
// UTF-8 characters. While the connection's client_encoding is not UTF8 the
// server read the driver's UTF-8 bytes as another encoding's characters, and
// no position is given (-1).
func inStatement(text string, position int32, server, client string) int {
	if position <= 0 || client != "UTF8" {
		return -1
	}
	if server == "SQL_ASCII" {
		if int(position)-1 <= len(text) {
			return int(position) - 1
		}
		return -1
	}
	n := int32(1)
	for offset := range text {
		if n == position {
			return offset
		}
		n++
	}
	if n == position {
		// The server may point just past the last character (an
		// unexpected end of the text).
		return len(text)
	}
	return -1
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
	)
	if errors.As(err, &verify) || errors.As(err, &unknown) || errors.As(err, &hostname) ||
		errors.As(err, &invalid) || errors.As(err, &record) {
		return true
	}
	// The library's own words when the server answers that it has no TLS.
	return strings.Contains(err.Error(), "server refused TLS connection")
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
	return errors.As(err, &op) || errors.Is(err, net.ErrClosed) || strings.Contains(err.Error(), "conn closed")
}

// errNoPasswordCheck answers a sign-in the server let through without asking
// for the password, or for which it asked for something else (fill,
// RequireAuth). The connection is closed already.
var errNoPasswordCheck = &engine.Error{Code: engine.CodeNoPasswordCheck, Position: -1, Message: "the server let the sign-in " +
	"through without asking for the password, or asked for something other than the password; this tool signs in only " +
	"where the server checks the password. The server's rule for this user, database and address (pg_hba.conf) must " +
	"name scram-sha-256, md5 or password, not trust, peer, ident, cert, gss or sspi. Nothing was run on that connection"}

// errNoPassword answers a sign-in without a password, before any connection
// is made (Driver.Open). The server itself refuses an empty password under
// every method that asks for one ("CREATE ROLE": "Specifying an empty string
// will also set the password to null"; on the lab's 17 such a role is refused
// the empty password under scram-sha-256 with 28P01,
// TestASignInWithoutAPasswordIsRefused); under a rule that does not ask, it
// would let the sign-in through.
var errNoPassword = &engine.Error{Code: engine.CodeNoPasswordCheck, Position: -1, Message: "no password was given. This " +
	"tool signs in only with a password the server checks: the server's rule for this user, database and address " +
	"(pg_hba.conf) must name scram-sha-256, md5 or password, and the role must have a password"}

// errCleartext answers a server that asked for the password in clear text over
// a connection that is not protected (fill, RequireAuth): nothing was sent.
var errCleartext = &engine.Error{Code: engine.CodeTLS, Position: -1, Message: "the server asked for the password in clear " +
	"text over a connection that is not protected, and it was not sent: whoever answers on the way, or a server standing " +
	"in for this one, would read it. This tool sends the password in clear text only through a local socket or over TLS " +
	"with the server's certificate verified. Choose TLS with the certificate verified, or have the server's rule for this " +
	"user and address (pg_hba.conf) name scram-sha-256 instead of password"}

// cleartextRefused reports the library's refusal under RequireAuth of a
// request for the password in clear text ("authentication method requirement
// ... failed: server requested password authentication", require_auth.go,
// pgx v5.13.0), pinned by TestACleartextPasswordGoesOnlyOverAProtectedConnection.
func cleartextRefused(err error) bool {
	return noPasswordCheck(err) && strings.Contains(err.Error(), "server requested password authentication")
}

// noPasswordCheck reports the library's refusal under RequireAuth: its
// connect loop closes the connection and wraps the reason as "require_auth
// check failed" (pgconn's connect loop, pgx v5.13.0). The library has no
// type of its own for it; the words are pinned by
// TestASignInWithoutAPasswordIsRefused in the lab and by
// TestTheLibrarysRefusalIsRecognised.
func noPasswordCheck(err error) bool {
	var connect *pgconn.ConnectError
	return errors.As(err, &connect) && strings.Contains(err.Error(), "require_auth check failed")
}
