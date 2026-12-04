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
	var own *engine.Error
	if errors.As(err, &own) {
		return own
	}
	var large *pgproto3.ExceededMaxBodyLenErr
	if errors.As(err, &large) {
		return errRowTooLarge
	}
	out := &engine.Error{Code: engine.CodeEngine, Position: -1}

	var pgErr *pgconn.PgError
	isPg := errors.As(err, &pgErr)
	if isPg {
		out.Code = codeOfState(pgErr.Code)
		out.Message = bound(pgErr.Message)
		out.State = pgErr.Code
		if pgErr.Position > 0 {
			out.Position = int(pgErr.Position) - 1
		}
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
