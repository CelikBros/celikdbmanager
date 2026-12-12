package control

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"

	"github.com/CelikBros/celikdbmanager/internal/core/panel"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// whole decodes a member that must be a small whole number. A number past
// any bound is held at a value past every bound, so that the registry refuses
// it with its own words.
func whole(f fields, field string) (int, error) {
	raw := f[field]
	if len(raw) == 0 || (raw[0] != '-' && (raw[0] < '0' || raw[0] > '9')) {
		return 0, wrongType(field, "a whole number")
	}
	var n int64
	if json.Unmarshal(raw, &n) != nil {
		return 0, wrongType(field, "a whole number")
	}
	const most = 1 << 20
	switch {
	case n > most:
		return most, nil
	case n < -most:
		return -most, nil
	}
	return int(n), nil
}

// stableWord is a word a driver gives with a code (engine.Error.Details), or
// a code itself: lower-case letters and "_".
var stableWord = regexp.MustCompile(`^[a-z_]{1,40}$`)

// stableDetails are the details of the engine error err (engine.Error.Details)
// that are stable words of lower-case letters and "_"; nil when none is.
func stableDetails(err error) []string {
	var ee *engine.Error
	if !errors.As(err, &ee) {
		return nil
	}
	var out []string
	for _, w := range ee.Details {
		if stableWord.MatchString(w) {
			out = append(out, w)
		}
	}
	return out
}

// signInAnswer is the answer refusing a registration whose sign-in to the
// database failed. The code is chosen by the driver's code; the message is the
// program's own, never the server's text.
func signInAnswer(e *panel.SignInError) (int, any) {
	code := engine.CodeOf(e.Err)
	answer := func(status int, ej errorJSON) (int, any) { return status, errorBody{ej} }
	switch {
	case errors.Is(e.Err, work.ErrEnded):
		return answer(http.StatusConflict, errorJSON{Code: CodeEnded, Message: panel.ErrEndedAtSignIn.Error()})
	case e.TimedOut || code == engine.CodeTimeLimit:
		return answer(http.StatusGatewayTimeout, errorJSON{Code: CodeTimeLimit, Limit: int(panel.SignInWait.Seconds()),
			Message: "the sign-in to the database did not finish in time; nothing was registered"})
	case code == engine.CodeSignIn:
		return answer(http.StatusUnprocessableEntity, errorJSON{Code: CodePasswordRefused,
			Message: "the database server refused the user name or the password; nothing was registered"})
	case code == engine.CodeNoPasswordCheck:
		return answer(http.StatusUnprocessableEntity, errorJSON{Code: CodeNoPasswordCheck,
			Message: "the database server let the user in without checking the password, or no password was given; " +
				"its rule for this user and address must ask for the password. Nothing was registered"})
	case code == engine.CodePrivileged:
		return answer(http.StatusUnprocessableEntity, errorJSON{Code: CodePrivilegedUser, Rights: stableDetails(e.Err),
			Message: "the database user's rights reach beyond its own databases, so it is not one customer's user; " +
				"this tool signs in only as a user without such rights. Nothing was registered"})
	case code == engine.CodeDatabaseNotListed:
		// The registration's databases hold the database the connection is
		// made to (register), so the driver refused the sign-in for a right
		// of the database user's that reaches a database outside them.
		return answer(http.StatusUnprocessableEntity, errorJSON{Code: CodeDatabaseNotListed, Rights: stableDetails(e.Err),
			Message: "the database user holds a right outside the databases this registration lists, so the sign-in could " +
				"reach a database that is not the customer's; this tool signs in under a list of databases only as a user " +
				"whose rights stay inside it. Nothing was registered"})
	case code == engine.CodeConnectionLimit:
		return answer(http.StatusServiceUnavailable, errorJSON{Code: CodeConnectionLimit,
			Message: "the database server refused the connection because a limit on connections is reached (the user's, " +
				"which the customer's own programs share, the database's or the server's); nothing is wrong with the password. " +
				"Nothing was registered"})
	case code == engine.CodeUnreachable:
		return answer(http.StatusBadGateway, errorJSON{Code: CodeUnreachable,
			Message: "no connection could be made to the database server's address; nothing was registered"})
	case code == engine.CodeTLS:
		return answer(http.StatusBadGateway, errorJSON{Code: CodeTLSFailed,
			Message: "the connection to the database server could not be protected as asked; nothing was registered"})
	}
	ej := errorJSON{Code: CodeSignInFailed, Message: "the sign-in to the database failed; nothing was registered"}
	var ee *engine.Error
	if errors.As(e.Err, &ee) && stableWord.MatchString(string(ee.Code)) {
		ej.EngineCode = string(ee.Code)
	}
	return answer(http.StatusBadGateway, ej)
}
