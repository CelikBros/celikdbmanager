package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// This file is the wire format: every JSON shape the API reads or writes, and
// how each is made from the contract's types. Field names are part of the API.

// Error codes of the tool itself. An engine's error passes its own
// engine.Code through instead, with status 422; engine.CodeNotNow ("not_now":
// the engine cannot answer at this moment, and nothing was changed) and
// engine.CodeLocked ("locked": another session holds a lock on the object
// past the tool's lock time limit, and nothing was changed) and
// engine.CodeCaution ("caution": a read, a count or a change that needs the
// person's acknowledgement of the relation's caution, nothing read or planned;
// the answer carries the caution) and engine.CodeRowChanged ("row_changed": a
// change's row is no longer what the page showed, and nothing was changed)
// with status 409. A change's request that does not fit the relation as
// described is invalid_request (400), with its field and index.
const (
	codeSetupRequired = "setup_required"
	// codeWrongSetupCode: setup without the code made at start (403).
	codeWrongSetupCode       = "wrong_setup_code"
	codeAlreadySetUp         = "already_set_up"
	codeSignInRequired       = "sign_in_required"
	codeWrongPassword        = "wrong_password"
	codeTooManyAttempts      = "too_many_attempts"
	codePasswordTooShort     = "password_too_short"
	codeInvalidRequest       = "invalid_request"
	codeNotFound             = "not_found"
	codeConfirmationRequired = "confirmation_required"
	codeBusy                 = "busy"
	codeForbidden            = "forbidden"
	// codeTooManyConsoles: the connection or the sign-in has as many open
	// consoles as it may (status 409).
	codeTooManyConsoles = "too_many_consoles"
	// codeScriptTooLong: the script holds more statements than one run may
	// (status 422); nothing of it ran.
	codeScriptTooLong = "script_too_long"
	// codeResultTooLarge is the error of the statement whose result used up
	// the run's byte budget, inside a run's answer.
	codeResultTooLarge = "result_too_large"
	// codeNotOpen: the request needs an open connection and may not open one
	// itself (status 409).
	codeNotOpen = "not_open"
	// codeSecretRequired: an edit changes a connection's driver or values and
	// does not carry again a secret stored for it (status 422, with field).
	codeSecretRequired = "secret_required"
	// codeWrongHost: the request named a host this program does not answer
	// for (status 421). Only a page served from another name, as in a DNS
	// rebinding attack, ever sees it.
	codeWrongHost = "wrong_host"
	// codeRequestTimeout: the request's body did not arrive within the time
	// for reading it (status 408).
	codeRequestTimeout = "request_timeout"
	// codeInternal: the tool itself failed, for example writing its store.
	codeInternal = "internal_error"
	// codePasswordTooLong: the password is longer than 1024 bytes (status
	// 422). It is refused before anything else is done with it.
	codePasswordTooLong = "password_too_long"
	// codeTooManyRequests: too many requests without a sign-in are under way
	// at once (status 429, with retry_after_seconds).
	codeTooManyRequests = "too_many_requests"
	// codeRecordDamaged: the saved connection does not open with the data
	// key: it was changed outside the program, or belongs to an older store
	// (status 409). Its password must be entered again.
	codeRecordDamaged = "record_damaged"
	// codeEditedElsewhere: the edit was made from a version of the
	// connection that is no longer the stored one (status 409).
	codeEditedElsewhere = "edited_elsewhere"
	// codeTooManyConnections: the sign-in has 16 connections open (status
	// 409).
	codeTooManyConnections = "too_many_connections"
	// codeTooManyTests: the sign-in has 2 connection tests under way
	// (status 409).
	codeTooManyTests = "too_many_tests"
	// codeStoreFull: the connection is not saved because the store holds
	// standalone.MaxSaved connections, or would pass
	// standalone.MaxStoreBytes (status 409).
	codeStoreFull = "store_full"
	// boundCount and boundSize are store_full's bound: the number of
	// saved connections, or their size together.
	boundCount = "count"
	boundSize  = "size"
	// codeTooManyAnswers: the sign-in has maxAnswers answers in the making
	// or being written (status 429, with retry_after_seconds).
	codeTooManyAnswers = "too_many_answers"
	// codePasswordOneCharacter and codePasswordFewCharacters: a new
	// administrator password (at setup or at a change) is one character
	// repeated, or holds fewer than standalone.MinDifferentCharacters
	// different characters (status 422, with field).
	codePasswordOneCharacter  = "password_one_character"
	codePasswordFewCharacters = "password_few_characters"
	// codeStoreChanged: the password is right, but the store of saved
	// connections was changed outside the program, and nothing of it was
	// opened (status 409).
	codeStoreChanged = "store_changed"
)

// Errors of the server itself, answered by fail.
var (
	// errAttemptsUnderWay: maxAttempts setup and sign-in requests are under
	// way already.
	errAttemptsUnderWay = errors.New("too many sign-in attempts are under way")
	// errTooManyRequests: maxAnonymous requests without a sign-in are under
	// way already.
	errTooManyRequests = errors.New("too many requests without a sign-in are under way")
	// errTooManyAnswers: maxAnswers answers are in the making or being
	// written already.
	errTooManyAnswers = errors.New("too many answers are under way")
)

// hostError refuses a request that names another host or port; its message
// names the address to open.
type hostError struct{ message string }

func (e *hostError) Error() string { return e.message }

// forbiddenError refuses a request that may change something and does not come
// from the screens.
type forbiddenError struct{ message string }

func (e *forbiddenError) Error() string { return e.message }

func forbidden(message string) error { return &forbiddenError{message} }

// tooLargeError refuses a request whose answer would pass its budget.
type tooLargeError struct{ message string }

func (e *tooLargeError) Error() string { return e.message }

// apiError is the body of every error answer: {"error": {...}}.
type apiError struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	State    string `json:"state"`
	Position int    `json:"position"`
	// Field names the input of the request the error is about, when the
	// error is about one (invalid_request from a form check, secret_required).
	// It is only ever a field key of plain lower-case letters and "_", or,
	// for a stored secret that is too long, the key of a secret field of the
	// driver's form (formKey).
	Field string `json:"field,omitempty"`
	// Limit is the bound a value passed, when the error is that one is too
	// long: in bytes (a value, a secret, the administrator password, a whole
	// connection as stored), except for a connection's name, whose bound
	// the screens count in characters (200). The message says it too. An
	// invalid_request carries it exactly when a value or the whole connection
	// is too long (Field names the value, or is absent for the whole
	// connection); no other invalid_request does. With store_full it is the
	// bound Bound names.
	Limit int `json:"limit,omitempty"`
	// Bound is set only with store_full: "count" when the store holds
	// MaxSaved connections already (Limit is that number), "size" when the
	// saved connections together would pass the store's bound (Limit is
	// that bound in bytes).
	Bound string `json:"bound,omitempty"`
	// RetryAfter is set only with too_many_attempts.
	RetryAfter *int `json:"retry_after_seconds,omitempty"`
	// Caution is set only with caution: the caution that refused the read,
	// the count or the change, as it stands now (see cautionJSON).
	Caution *cautionJSON `json:"caution,omitempty"`
	// Index is set only with an invalid_request about one entry of a list
	// of a change's plan (Field "rows" or "set"): its place in the list,
	// from 0.
	Index *int `json:"index,omitempty"`
	// Details are set only with connection_busy (what holds the sign-in's
	// connections: "console_transaction", "console", "request"),
	// privileged_user (each way the database user's rights reach further,
	// in the driver's words) and statement ("read_wrote": a read the server
	// refused for writing, which run again is asked about,
	// engine.DetailReadWrote): stable words of lower-case letters and "_",
	// never the engine's text (engine.Error.Details).
	Details []string `json:"details,omitempty"`
}

// cautionJSON is an engine.Caution: reading the relation's rows may run, with
// the reader's rights, code that the accounts in Owners wrote. Owners are at
// most engine.MaxCautionOwners names as the engine writes them (OwnersCut says
// that there are more); Reason is a text key of the connection's driver, shown
// in the person's language from the driver's texts; Token is what a read or a
// count sends back as "acknowledged" once the person has accepted it.
type cautionJSON struct {
	Owners    []string `json:"owners"`
	OwnersCut bool     `json:"owners_cut"`
	Reason    string   `json:"reason"`
	Token     string   `json:"token"`
}

// toCautionJSON writes a caution, or nil, holding the contract's bound on the
// number of owners.
func toCautionJSON(c *engine.Caution) *cautionJSON {
	if c == nil {
		return nil
	}
	out := &cautionJSON{Owners: nonNil(c.Owners), OwnersCut: c.OwnersCut, Reason: string(c.Reason), Token: c.Token}
	if len(out.Owners) > engine.MaxCautionOwners {
		out.Owners, out.OwnersCut = out.Owners[:engine.MaxCautionOwners], true
	}
	return out
}

type errorBody struct {
	Error apiError `json:"error"`
}

// confirmationBody is the answer to a script that needs confirmation. Target
// is what the statements would run on: the console's own (see
// work.ConfirmationRequired), never looked up again.
type confirmationBody struct {
	Error           apiError           `json:"error"`
	Statements      []confirmStatement `json:"statements"`
	StatementsTotal int                `json:"statements_total"`
	Target          targetJSON         `json:"target"`
	Confirmation    string             `json:"confirmation"`
}

// confirmStatement is one statement a confirmation shows, with its place in
// the script, counted from 1: one it asks about, or one before the last of
// those that changes the session or a transaction (its effect is "session" or
// "transaction"; see work.ConfirmationRequired).
type confirmStatement struct {
	statementJSON
	Index int `json:"index"`
}

// targetJSON is what a console runs on: the saved connection as its open work
// was opened with it, the place the console was opened in, and where a
// statement would run now as the server said when the confirmation was asked
// for (Place), or, when it did not say, why (PlaceUnknown: "not_now" or
// "error"). Exactly one of Place and PlaceUnknown is present. The opened path
// is never put in Place: a statement may have moved the console since.
type targetJSON struct {
	Connection   *connectionJSON `json:"connection"`
	OpenedPath   []string        `json:"opened_path"`
	Place        *placeJSON      `json:"place,omitempty"`
	PlaceUnknown string          `json:"place_unknown,omitempty"`
}

// placeJSON is an engine.Place: Path in the terms of the tree, Search the
// places an unqualified name is looked up in, in order (empty when the engine
// has no such list), User the user whose rights are checked.
type placeJSON struct {
	Path   []string `json:"path"`
	Search []string `json:"search"`
	User   string   `json:"user"`
}

// nonNil writes a missing list as an empty one.
func nonNil(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

func toTargetJSON(c *work.ConfirmationRequired) targetJSON {
	t := targetJSON{Connection: connectionOf(c.About), OpenedPath: nonNil(c.OpenedPath)}
	if c.Where.Known {
		p := c.Where.Place
		t.Place = &placeJSON{Path: nonNil(p.Path), Search: nonNil(p.Search), User: p.User}
	} else {
		// Only the marker: what the error said is not passed on.
		t.PlaceUnknown = work.PlaceError
		if c.Where.Unknown == work.PlaceNotNow {
			t.PlaceUnknown = work.PlaceNotNow
		}
	}
	return t
}

func toConfirmationBody(c *work.ConfirmationRequired) confirmationBody {
	statements := make([]confirmStatement, len(c.Statements))
	for i, st := range c.Statements {
		statements[i] = confirmStatement{statementJSON: statementOf(st)}
		if i < len(c.Indexes) {
			statements[i].Index = c.Indexes[i]
		}
	}
	return confirmationBody{
		Error:           coreError(codeConfirmationRequired, "the script holds a statement that removes data or that could not be classed; confirm it to run it"),
		Statements:      statements,
		StatementsTotal: c.Total,
		Target:          toTargetJSON(c),
		Confirmation:    c.Token,
	}
}

func coreError(code, message string) apiError {
	return apiError{Code: code, Message: message, Position: -1}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(true)
	if err := enc.Encode(v); err != nil {
		// Nothing the API writes fails to encode; a secret, which refuses
		// to be encoded, never reaches this point.
		status = http.StatusInternalServerError
		buf.Reset()
		_ = json.NewEncoder(&buf).Encode(errorBody{coreError(codeInternal, "the answer could not be written")})
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func writeError(w http.ResponseWriter, status int, e apiError) {
	writeJSON(w, status, errorBody{e})
}

func noContent(w http.ResponseWriter) { w.WriteHeader(http.StatusNoContent) }

// retryAfter sets the wait an answer tells the browser to keep.
func retryAfter(w http.ResponseWriter, e *apiError, seconds int) {
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	e.RetryAfter = &seconds
}

// sizeText writes a byte limit as the messages say it.
func sizeText(n int64) string {
	if n%(1<<20) == 0 {
		return strconv.FormatInt(n>>20, 10) + " MiB"
	}
	return strconv.FormatInt(n>>10, 10) + " KiB"
}

// fail answers an error with its status and code. Its messages are the tool's
// own or the engine's; neither ever holds a password (the drivers guarantee
// theirs; the tool never puts a value it was sent into one).
func fail(w http.ResponseWriter, err error) {
	var (
		ee       *engine.Error
		field    *work.FieldError
		locked   *standalone.LockedError
		confirm  *work.ConfirmationRequired
		tooBig   *http.MaxBytesError
		secret   *secretRequired
		forbid   *forbiddenError
		tooLarge *tooLargeError
		host     *hostError
		long     *standalone.TooLongError
		input    *engine.InputError
	)
	switch {
	case errors.As(err, &host):
		writeError(w, http.StatusMisdirectedRequest, coreError(codeWrongHost, host.message))
	case errors.As(err, &forbid):
		writeError(w, http.StatusForbidden, coreError(codeForbidden, forbid.message))
	case errors.Is(err, errAttemptsUnderWay):
		e := coreError(codeTooManyAttempts, "too many sign-in attempts are under way at once; wait before trying again")
		retryAfter(w, &e, 1)
		writeError(w, http.StatusTooManyRequests, e)
	case errors.Is(err, errTooManyRequests):
		e := coreError(codeTooManyRequests, "too many requests without a sign-in are under way at once; wait before trying again")
		retryAfter(w, &e, 1)
		writeError(w, http.StatusTooManyRequests, e)
	case errors.Is(err, errTooManyAnswers):
		n := maxAnswers
		var full *answersFullError
		if errors.As(err, &full) {
			n = full.n
		}
		e := coreError(codeTooManyAnswers, strconv.Itoa(n)+" answers that may be large (runs, pages of a table, "+
			"lists) are being made or sent already; wait for one of them, or stop a script that runs, and try again")
		retryAfter(w, &e, 1)
		writeError(w, http.StatusTooManyRequests, e)
	case errors.As(err, &tooLarge):
		writeError(w, http.StatusUnprocessableEntity, coreError(codeResultTooLarge, tooLarge.message))
	case errors.As(err, &secret):
		e := coreError(codeSecretRequired, "the field \""+secret.field+"\" holds a stored secret, which is not kept when "+
			"the connection's driver or values change; send it again, or send \"\" to clear it")
		if secret.required {
			// "" would be refused: a required secret is never cleared.
			e.Message = "the field \"" + secret.field + "\" holds a stored secret, which is not kept when " +
				"the connection's driver or values change; send it again: the field is required, so it cannot be cleared"
		}
		e.Field = secret.field
		writeError(w, http.StatusUnprocessableEntity, e)
	case errors.As(err, &confirm):
		writeJSON(w, http.StatusConflict, toConfirmationBody(confirm))
	case errors.As(err, &input):
		// A change's request that does not fit the relation as described,
		// refused before anything was sent: its message is the contract's
		// own, which never repeats what was sent.
		e := coreError(codeInvalidRequest, input.Error())
		if plainName.MatchString(input.Field) {
			e.Field = input.Field
		}
		if input.Index >= 0 {
			index := input.Index
			e.Index = &index
		}
		writeError(w, http.StatusBadRequest, e)
	case errors.As(err, &ee) && (ee.Code == engine.CodeNotNow || ee.Code == engine.CodeLocked || ee.Code == engine.CodeRowChanged ||
		ee.Code == engine.CodeStructureChanged):
		// The engine cannot answer at this moment, though it may later and
		// nothing was changed: a conflict with the present state, as busy
		// is, under the engine's own code.
		writeError(w, http.StatusConflict, apiError{Code: string(ee.Code), Message: work.EngineMessage(ee.Message), State: ee.State, Position: ee.Position})
	case errors.As(err, &ee) && ee.Code == engine.CodeConnectionBusy:
		// The sign-in's connections to the database server are all in use
		// (the budget of the panel's way): a conflict with the present
		// state, answered once what holds them is done. The driver's
		// message says what holds them in plain words; details say it in
		// words a screen can choose its guidance by.
		writeError(w, http.StatusConflict, apiError{Code: string(ee.Code), Message: work.EngineMessage(ee.Message),
			State: ee.State, Position: ee.Position, Details: stableWords(ee.Details)})
	case errors.As(err, &ee) && ee.Code == engine.CodeConnectionLimit:
		// The server refused a new connection at a limit on connections:
		// the database user's (which another program of the same user may
		// have spent), the database's or the server's. Not the person's
		// request and not the password: the service is unavailable for now.
		writeError(w, http.StatusServiceUnavailable, apiError{Code: string(ee.Code), Message: work.EngineMessage(ee.Message),
			State: ee.State, Position: ee.Position})
	case errors.As(err, &ee) && ee.Code == engine.CodeDatabaseNotListed:
		// Forbidden to this sign-in, which is bound to a list of databases:
		// either the request names a database outside the list, which the
		// driver refuses before anything is sent to the server, or the
		// driver found, on a new connection, that the database user holds a
		// right reaching a database outside the list (granted while the
		// sign-in stood), and closed that connection after asking the server
		// only for the user's rights. Nothing of the request ran.
		writeError(w, http.StatusForbidden, apiError{Code: string(ee.Code), Message: work.EngineMessage(ee.Message), Position: ee.Position})
	case errors.As(err, &ee) && ee.Code == engine.CodePrivileged:
		writeError(w, http.StatusUnprocessableEntity, apiError{Code: string(ee.Code), Message: work.EngineMessage(ee.Message),
			State: ee.State, Position: ee.Position, Details: stableWords(ee.Details)})
	case errors.As(err, &ee) && ee.Code == engine.CodeCaution:
		// Nothing was read: the request conflicts with what the relation
		// reaches now, and is answered once it carries the present caution's
		// token, as confirmation_required is once it carries its
		// confirmation. The caution travels with the refusal, so that the
		// screen asks with what holds now, without describing again.
		e := apiError{Code: string(ee.Code), Message: work.EngineMessage(ee.Message), State: ee.State, Position: ee.Position,
			Caution: toCautionJSON(ee.Caution)}
		writeError(w, http.StatusConflict, e)
	case errors.As(err, &ee):
		writeError(w, http.StatusUnprocessableEntity, apiError{Code: string(ee.Code), Message: work.EngineMessage(ee.Message), State: ee.State, Position: ee.Position,
			Details: stableWords(ee.Details)})
	case errors.As(err, &field):
		e := coreError(codeInvalidRequest, field.Message)
		if plainName.MatchString(field.Field) {
			e.Field = field.Field
		}
		e.Limit = field.Limit
		writeError(w, http.StatusBadRequest, e)
	case errors.As(err, &long):
		// A form's error, as the form's other errors are: the field and
		// the bound in the message, never the value.
		e := coreError(codeInvalidRequest, "a value is longer than "+strconv.Itoa(long.Limit)+" bytes")
		e.Limit = long.Limit
		switch {
		case long.Field == "":
			e.Message = "the connection, as it would be stored, is longer than " + sizeText(int64(long.Limit)) +
				"; shorten its values"
		case long.Stored && formKey.MatchString(long.Field):
			// A secret an older version stored, which the edit would
			// keep: the values sent are not the cause.
			e.Message = "the field \"" + long.Field + "\" holds a stored secret longer than " + strconv.Itoa(long.Limit) +
				" bytes, which this version no longer saves; type it again, at most " + strconv.Itoa(long.Limit) + " bytes"
			e.Field = long.Field
		case long.Stored:
			e.Message = "a stored secret is longer than " + strconv.Itoa(long.Limit) +
				" bytes, which this version no longer saves; type it again, at most " + strconv.Itoa(long.Limit) + " bytes"
		case plainName.MatchString(long.Field):
			e.Message = "the field \"" + long.Field + "\" is longer than " + strconv.Itoa(long.Limit) + " bytes"
			e.Field = long.Field
		}
		writeError(w, http.StatusBadRequest, e)
	case errors.Is(err, standalone.ErrTooManyFields):
		writeError(w, http.StatusBadRequest, coreError(codeInvalidRequest,
			"the connection holds more than "+strconv.Itoa(standalone.MaxFields)+" values and secrets"))
	case errors.Is(err, standalone.ErrTooManySaved):
		e := coreError(codeStoreFull,
			"there are already "+strconv.Itoa(standalone.MaxSaved)+" saved connections; delete one to save another")
		e.Bound, e.Limit = boundCount, standalone.MaxSaved
		writeError(w, http.StatusConflict, e)
	case errors.Is(err, standalone.ErrStoreFull):
		e := coreError(codeStoreFull,
			"the saved connections together would pass "+sizeText(standalone.MaxStoreBytes)+"; delete or shorten one first")
		e.Bound, e.Limit = boundSize, standalone.MaxStoreBytes
		writeError(w, http.StatusConflict, e)
	case errors.As(err, &locked):
		e := coreError(codeTooManyAttempts, "too many wrong passwords; wait before trying again")
		retryAfter(w, &e, int((locked.RetryAfter+time.Second-1)/time.Second))
		writeError(w, http.StatusTooManyRequests, e)
	case errors.As(err, &tooBig):
		writeError(w, http.StatusBadRequest, coreError(codeInvalidRequest, "the request body is larger than "+sizeText(tooBig.Limit)))
	case errors.Is(err, errBadRequest):
		writeError(w, http.StatusBadRequest, coreError(codeInvalidRequest, err.Error()))
	case errors.Is(err, work.ErrUnknownConnection), errors.Is(err, standalone.ErrUnknown):
		writeError(w, http.StatusNotFound, coreError(codeNotFound, "there is no such connection"))
	case errors.Is(err, work.ErrUnknownConsole):
		writeError(w, http.StatusNotFound, coreError(codeNotFound, "there is no such console; it may have been closed after 10 minutes without use"))
	case errors.Is(err, work.ErrUnknownPlan):
		writeError(w, http.StatusNotFound, coreError(codeNotFound, "there is no such plan: it has run already, it was made "+
			"more than 2 minutes ago, or it belongs to another connection or sign-in; plan the change again"))
	case errors.Is(err, work.ErrUnknownDriver):
		writeError(w, http.StatusBadRequest, coreError(codeInvalidRequest, "the connection names a driver this program does not have"))
	case errors.Is(err, work.ErrBusy):
		writeError(w, http.StatusConflict, coreError(codeBusy, "the console is running a script; wait for it or stop it"))
	case errors.Is(err, work.ErrEmptyScript):
		writeError(w, http.StatusBadRequest, coreError(codeInvalidRequest, "the script holds no statement"))
	case errors.Is(err, work.ErrScriptTooLong):
		writeError(w, http.StatusUnprocessableEntity, coreError(codeScriptTooLong,
			"the script holds more than 500 statements; nothing of it ran; run it in parts"))
	case errors.Is(err, work.ErrScriptTooLarge):
		writeError(w, http.StatusUnprocessableEntity, coreError(codeScriptTooLong,
			"the script's statements, as the answer would repeat them, pass 16 MiB; nothing of it ran; run it in parts"))
	case errors.Is(err, work.ErrTooManyConnections):
		writeError(w, http.StatusConflict, coreError(codeTooManyConnections,
			"there are already 16 connections open; close one to open another"))
	case errors.Is(err, work.ErrTooManyTests):
		writeError(w, http.StatusConflict, coreError(codeTooManyTests,
			"two connection tests are already under way; wait for one of them to finish"))
	case errors.Is(err, standalone.ErrDamaged):
		writeError(w, http.StatusConflict, coreError(codeRecordDamaged,
			"the saved connection was changed outside the program, or belongs to an older store, so its stored password "+
				"cannot be opened; enter the password again and save the connection"))
	case errors.Is(err, standalone.ErrEditedElsewhere):
		writeError(w, http.StatusConflict, coreError(codeEditedElsewhere,
			"the connection was changed since this edit began; load it again and make the change once more"))
	case errors.Is(err, standalone.ErrPasswordTooLong), errors.Is(err, standalone.ErrPasswordTooShort),
		errors.Is(err, standalone.ErrPasswordOneCharacter), errors.Is(err, standalone.ErrPasswordFewCharacters):
		failPassword(w, err, "password")
	case errors.Is(err, standalone.ErrStoreChanged):
		writeError(w, http.StatusConflict, coreError(codeStoreChanged,
			"the password is right, but the saved connections were changed outside the program since it last wrote "+
				"them (a name, a setting, a stored password, or which connections there are), so none of them was "+
				"opened; put back a copy of the store file that this program wrote, or move the store file out of the "+
				"data directory to start again without saved connections"))
	case errors.Is(err, work.ErrTooManyConsoles):
		writeError(w, http.StatusConflict, coreError(codeTooManyConsoles,
			"there are already 8 consoles open on this connection, or 24 in all; close one to open another"))
	case errors.Is(err, work.ErrNotOpen):
		writeError(w, http.StatusConflict, coreError(codeNotOpen, "the connection is not open; open it first"))
	case errors.Is(err, work.ErrEnded), errors.Is(err, standalone.ErrKeyDropped):
		writeError(w, http.StatusUnauthorized, coreError(codeSignInRequired, "sign in to continue"))
	case errors.Is(err, standalone.ErrNotSetUp):
		writeError(w, http.StatusConflict, coreError(codeSetupRequired, "set the administrator password first"))
	case errors.Is(err, standalone.ErrAlreadySetUp):
		writeError(w, http.StatusConflict, coreError(codeAlreadySetUp, "the administrator password is already set"))
	case errors.Is(err, standalone.ErrWrongPassword):
		writeError(w, http.StatusUnauthorized, coreError(codeWrongPassword, "the password is wrong"))
	case errors.Is(err, standalone.ErrWrongSetupCode):
		writeError(w, http.StatusForbidden, coreError(codeWrongSetupCode,
			"the setup code is missing or wrong; it is in the file setup-code.txt in the program's data directory, "+
				"and a new one is made each time the program starts until the password is set"))
	default:
		writeError(w, http.StatusInternalServerError, coreError(codeInternal, "the tool failed to do this; nothing more is known"))
	}
}

// failPassword answers a password the rules refuse (standalone's
// ErrPasswordTooLong, ErrPasswordTooShort, ErrPasswordOneCharacter,
// ErrPasswordFewCharacters) with status 422, its code, words that say why, and
// field, the request's field that holds it ("password", or "new_password" for
// the new one of a change).
func failPassword(w http.ResponseWriter, err error, field string) {
	what := "the password"
	if field == "new_password" {
		what = "the new password"
	}
	var e apiError
	switch {
	case errors.Is(err, standalone.ErrPasswordTooLong):
		e = coreError(codePasswordTooLong, what+" must be at most "+strconv.Itoa(standalone.MaxPasswordBytes)+" bytes long")
		e.Limit = standalone.MaxPasswordBytes
	case errors.Is(err, standalone.ErrPasswordTooShort):
		e = coreError(codePasswordTooShort, what+" must be at least "+strconv.Itoa(standalone.MinPasswordLength)+
			" characters long")
	case errors.Is(err, standalone.ErrPasswordOneCharacter):
		e = coreError(codePasswordOneCharacter, what+" is one character repeated, which is among the first guesses; "+
			"use at least "+strconv.Itoa(standalone.MinDifferentCharacters)+" different characters")
	case errors.Is(err, standalone.ErrPasswordFewCharacters):
		e = coreError(codePasswordFewCharacters, what+" has fewer than "+strconv.Itoa(standalone.MinDifferentCharacters)+
			" different characters, which makes it easy to guess however long it is; use at least "+
			strconv.Itoa(standalone.MinDifferentCharacters)+" different characters")
	default:
		fail(w, err)
		return
	}
	e.Field = field
	writeError(w, http.StatusUnprocessableEntity, e)
}

// engineFail answers an error that came from a driver. A driver must return
// *engine.Error; anything else is answered with the engine code and a fixed
// message, because its text was never checked to be free of secrets.
func engineFail(w http.ResponseWriter, err error) {
	var (
		ee      *engine.Error
		confirm *work.ConfirmationRequired
	)
	switch {
	case errors.As(err, &ee), errors.As(err, &confirm), errors.As(err, new(*engine.InputError)):
		fail(w, err)
	case errors.Is(err, work.ErrUnknownConnection), errors.Is(err, work.ErrUnknownConsole),
		errors.Is(err, work.ErrUnknownDriver), errors.Is(err, work.ErrBusy),
		errors.Is(err, work.ErrEmptyScript), errors.Is(err, work.ErrEnded),
		errors.Is(err, work.ErrScriptTooLong), errors.Is(err, work.ErrTooManyConsoles),
		errors.Is(err, work.ErrNotOpen), errors.Is(err, work.ErrScriptTooLarge),
		errors.Is(err, work.ErrTooManyConnections), errors.Is(err, work.ErrTooManyTests),
		errors.Is(err, standalone.ErrUnknown), errors.Is(err, standalone.ErrKeyDropped),
		errors.Is(err, standalone.ErrDamaged), errors.Is(err, work.ErrUnknownPlan):
		fail(w, err)
	default:
		writeError(w, http.StatusUnprocessableEntity, apiError{Code: string(engine.CodeEngine),
			Message: "the engine reported an error the driver did not describe", Position: -1})
	}
}

var errBadRequest = errors.New("invalid request")

type badRequest struct{ message string }

func (e badRequest) Error() string { return e.message }
func (e badRequest) Is(target error) bool {
	return target == errBadRequest
}

func invalid(message string) error { return badRequest{message} }

var plainName = regexp.MustCompile(`^[a-z_]{1,40}$`)

// formKey is the shape of a field key a driver's form declares (lower-case
// letters, digits and "_", a letter first; engine.Field). A stored secret's
// key is always one: the store keeps a secret only under a secret field of
// the form (standalone.Store.Update), never under a key a request chose, so a
// stored secret that is too long is named by its key even where it holds a
// digit.
var formKey = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// decode reads a request body into v. Unknown fields, a second value after the
// first, and a body over the limit are refused. An empty body counts as {} so
// that routes without parameters accept either.
//
// Messages never repeat what was sent. They name a field only when it is one of
// the route's own fixed fields (see fixedFields): a key the request chose (an
// unknown field, a key inside "values" or "secrets") may be a password pasted
// into the wrong place, and is never quoted.
func decode(r *http.Request, v any) error {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return err
		}
		return invalid("the request body could not be read")
	}
	if len(bytes.TrimSpace(data)) == 0 {
		data = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if strings.HasPrefix(err.Error(), "json: unknown field ") {
			return invalid("the request has a field this route does not take")
		}
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) {
			fixed := fixedFields(reflect.TypeOf(v))
			// encoding/json writes a list's index into the path
			// ("filter.0.op"); the route's own field is the path
			// without it.
			var parts []string
			for _, part := range strings.Split(typeErr.Field, ".") {
				if strings.Trim(part, "0123456789") != "" {
					parts = append(parts, part)
				}
			}
			if path := strings.Join(parts, "."); fixed[path] {
				return invalid("the field \"" + path + "\" has the wrong type")
			}
			if top, _, _ := strings.Cut(typeErr.Field, "."); fixed[top] {
				return invalid("the field \"" + top + "\" holds a value of the wrong type")
			}
		}
		return invalid("the request body is not the JSON this route takes")
	}
	if dec.More() {
		return invalid("the request body holds more than one JSON value")
	}
	if _, err := dec.Token(); err != io.EOF {
		return invalid("the request body holds more than one JSON value")
	}
	return nil
}

// fixedFields returns the dotted names of every field a request type declares,
// as encoding/json names them in its errors: "relation.name", "filter.op". A
// map's keys are the request's own, not the type's, so nothing below a map is
// named.
func fixedFields(t reflect.Type) map[string]bool {
	out := make(map[string]bool)
	var walk func(t reflect.Type, prefix string, depth int)
	walk = func(t reflect.Type, prefix string, depth int) {
		for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct || depth > 4 {
			return
		}
		for i := range t.NumField() {
			f := t.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if !f.IsExported() || name == "-" || !plainName.MatchString(name) {
				continue
			}
			out[prefix+name] = true
			walk(f.Type, prefix+name+".", depth+1)
		}
	}
	walk(t, "", 0)
	return out
}

// --- drivers --------------------------------------------------------------

type levelJSON struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
}

type choiceJSON struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type whenJSON struct {
	Key    string   `json:"key"`
	Values []string `json:"values"`
}

type fieldJSON struct {
	Key       string       `json:"key"`
	Kind      string       `json:"kind"`
	Label     string       `json:"label"`
	Help      string       `json:"help"`
	Required  bool         `json:"required"`
	Default   string       `json:"default"`
	Choices   []choiceJSON `json:"choices"`
	ShownWhen *whenJSON    `json:"shown_when"`
	// Database marks the field whose value names the database the connection
	// signs in to (engine.Field.Database); absent on every other field. A form
	// without it is a connection that signs in to no database of its own: the
	// screens say so where a console opens without a place.
	Database bool `json:"database,omitempty"`
}

type featureJSON struct {
	ID      string `json:"id"`
	Support string `json:"support"`
	Note    string `json:"note"`
}

type ownFeatureJSON struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Note  string `json:"note"`
}

// wordJSON is one of a driver's own words of a word column, with the key of
// its text.
type wordJSON struct {
	Word  string `json:"word"`
	Title string `json:"title"`
}

// sectionColumnJSON is one column of a section: its key in every row's cells,
// the kind of its cells, and for a column of the driver's own the key of its
// title ("" for a shared column, whose title is the screens' own); a word
// column lists the driver's own words it may hold besides the shared ones.
type sectionColumnJSON struct {
	Key   string     `json:"key"`
	Kind  string     `json:"kind"`
	Title string     `json:"title"`
	Words []wordJSON `json:"words"`
}

// sectionInfoJSON declares one section (engine.SectionInfo): its feature, the
// key of its title ("" for a shared section), the kinds of object it belongs
// to and its columns in order.
type sectionInfoJSON struct {
	ID      string              `json:"id"`
	Title   string              `json:"title"`
	Kinds   []string            `json:"kinds"`
	Columns []sectionColumnJSON `json:"columns"`
}

// ownKindJSON gives a driver's own kind the keys of its texts: one object of
// it, and the tree's group of them.
type ownKindJSON struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Group string `json:"group"`
}

type driverJSON struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Levels      []levelJSON       `json:"levels"`
	Form        []fieldJSON       `json:"form"`
	Features    []featureJSON     `json:"features"`
	OwnFeatures []ownFeatureJSON  `json:"own_features"`
	Sections    []sectionInfoJSON `json:"sections"`
	OwnKinds    []ownKindJSON     `json:"own_kinds"`
}

var fieldKinds = map[engine.FieldKind]string{
	engine.FieldText:   "text",
	engine.FieldNumber: "number",
	engine.FieldSecret: "secret",
	engine.FieldChoice: "choice",
	engine.FieldToggle: "toggle",
	engine.FieldPath:   "path",
}

var supports = map[engine.Support]string{
	engine.Supported:    "supported",
	engine.NotSupported: "not_supported",
	engine.Differs:      "differs",
}

func levelsJSON(d engine.Driver) []levelJSON {
	out := []levelJSON{}
	for _, l := range d.Hierarchy() {
		out = append(out, levelJSON{Kind: string(l.Kind), Title: string(l.Title)})
	}
	return out
}

func formJSON(d engine.Driver) []fieldJSON { return fieldsJSON(d.ConnectionForm()) }

// fieldsJSON writes the fields of a driver's form as the API gives them.
func fieldsJSON(fields []engine.Field) []fieldJSON {
	out := []fieldJSON{}
	for _, f := range fields {
		fj := fieldJSON{Key: f.Key, Kind: fieldKinds[f.Kind], Label: string(f.Label), Help: string(f.Help),
			Required: f.Required, Default: f.Default, Choices: []choiceJSON{}, Database: f.Database}
		for _, c := range f.Choices {
			fj.Choices = append(fj.Choices, choiceJSON{Value: c.Value, Label: string(c.Label)})
		}
		if f.ShownWhen != nil {
			fj.ShownWhen = &whenJSON{Key: f.ShownWhen.Key, Values: append([]string{}, f.ShownWhen.Values...)}
		}
		out = append(out, fj)
	}
	return out
}

func answerJSON(id engine.Feature, a engine.Answer) featureJSON {
	return featureJSON{ID: string(id), Support: supports[a.Support], Note: a.Note}
}

func driverInfoJSON(d engine.Driver) driverJSON {
	decl := d.Declaration()
	features := []featureJSON{}
	for _, f := range engine.Features() {
		features = append(features, answerJSON(f.ID, decl[f.ID]))
	}
	own := []ownFeatureJSON{}
	for _, f := range d.OwnFeatures() {
		own = append(own, ownFeatureJSON{ID: string(f.ID), Title: f.Title, Note: f.Note})
	}
	sections := []sectionInfoJSON{}
	for _, sec := range d.Sections() {
		sj := sectionInfoJSON{ID: string(sec.ID), Title: string(sec.Title), Kinds: []string{}, Columns: []sectionColumnJSON{}}
		for _, k := range sec.Kinds {
			sj.Kinds = append(sj.Kinds, string(k))
		}
		for _, c := range sec.Columns {
			cj := sectionColumnJSON{Key: c.Key, Kind: string(c.Kind), Title: string(c.Title), Words: []wordJSON{}}
			for _, w := range c.Words {
				cj.Words = append(cj.Words, wordJSON{Word: w.Word, Title: string(w.Title)})
			}
			sj.Columns = append(sj.Columns, cj)
		}
		sections = append(sections, sj)
	}
	kinds := []ownKindJSON{}
	for _, k := range d.OwnKinds() {
		kinds = append(kinds, ownKindJSON{Kind: string(k.Kind), Title: string(k.Title), Group: string(k.Group)})
	}
	info := d.Info()
	return driverJSON{ID: info.ID, Name: info.Name, Levels: levelsJSON(d), Form: formJSON(d), Features: features, OwnFeatures: own,
		Sections: sections, OwnKinds: kinds}
}

// setJSON lists a session's answers: the shared features in the order of the
// feature table, then the rest (the driver's own) by identifier.
func setJSON(set engine.Set) []featureJSON {
	out := []featureJSON{}
	shared := make(map[engine.Feature]bool)
	for _, f := range engine.Features() {
		shared[f.ID] = true
		if a, ok := set.Answer(f.ID); ok {
			out = append(out, answerJSON(f.ID, a))
		}
	}
	for _, id := range set.Features() {
		if !shared[id] {
			a, _ := set.Answer(id)
			out = append(out, answerJSON(id, a))
		}
	}
	return out
}

// --- connections ----------------------------------------------------------

type connectionJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Version is the connection's version; an edit names the version it
	// was made from.
	Version    uint64            `json:"version"`
	Driver     string            `json:"driver"`
	Values     map[string]string `json:"values"`
	SecretsSet []string          `json:"secrets_set"`
}

func toConnectionJSON(c standalone.Connection) connectionJSON {
	values := c.Values
	if values == nil {
		values = map[string]string{}
	}
	set := c.SecretsSet
	if set == nil {
		set = []string{}
	}
	return connectionJSON{ID: c.ID, Name: c.Name, Version: c.Version, Driver: c.Driver, Values: values, SecretsSet: set}
}

// connectionOf returns the saved connection a workspace keeps with an open
// work (see newWorkspace), or nil if about is not one.
func connectionOf(about any) *connectionJSON {
	c, ok := about.(connectionJSON)
	if !ok {
		return nil
	}
	return &c
}

// aboutCost is what the connection a workspace keeps with an open work counts
// against a run's budget: its length as the API writes it (writeJSON escapes
// as json.Marshal does).
func aboutCost(about any) int {
	c := connectionOf(about)
	if c == nil {
		return len("null")
	}
	data, err := json.Marshal(c)
	if err != nil {
		return 0
	}
	return len(data)
}

// connectionBody is what POST and PUT /connections take. Secrets arrive as
// plain strings and are wrapped as engine.Secret at once.
type connectionBody struct {
	Name    string            `json:"name"`
	Driver  string            `json:"driver"`
	Values  map[string]string `json:"values"`
	Secrets map[string]string `json:"secrets"`
}

// updateBody is what PUT /connections/{id} takes: a connection, and the version
// of it the edit was made from (required).
type updateBody struct {
	Name    string            `json:"name"`
	Driver  string            `json:"driver"`
	Values  map[string]string `json:"values"`
	Secrets map[string]string `json:"secrets"`
	Version *uint64           `json:"version"`
}

type testBody struct {
	Driver  string            `json:"driver"`
	Values  map[string]string `json:"values"`
	Secrets map[string]string `json:"secrets"`
}

func wrapSecrets(in map[string]string) engine.Secrets {
	out := make(engine.Secrets, len(in))
	for k, v := range in {
		out[k] = engine.NewSecret(v)
	}
	return out
}

type serverJSON struct {
	Product string `json:"product"`
	Version string `json:"version"`
	User    string `json:"user"`
}

func toServerJSON(s engine.Server) serverJSON {
	return serverJSON{Product: s.Product, Version: s.Version, User: s.User}
}

// --- browsing and reading -------------------------------------------------

type refJSON struct {
	Path []string `json:"path"`
	Kind string   `json:"kind"`
	Name string   `json:"name"`
}

func (r refJSON) ref() engine.Ref {
	return engine.Ref{Path: engine.Path(r.Path), Kind: engine.Kind(r.Kind), Name: r.Name}
}

func toRefJSON(r engine.Ref) *refJSON {
	return &refJSON{Path: nonNil(r.Path), Kind: string(r.Kind), Name: r.Name}
}

// --- structure ------------------------------------------------------------

// kindCountJSON is one group of a container: a kind and how many objects of it
// it holds.
type kindCountJSON struct {
	Kind  string `json:"kind"`
	Count int64  `json:"count"`
}

// outlinePartJSON is one section an object has, and how many rows it holds,
// or null where the engine does not count it cheaply.
type outlinePartJSON struct {
	Section string `json:"section"`
	Count   *int64 `json:"count"`
}

// sectionCellJSON is one value of a section or of a fact. Only the fields of
// its kind are written; a field that is absent is empty, false or null. null
// says the engine holds no value; text is the text of a text, code, number,
// bytes, word or time cell (cut says it was cut); flag a flag's value; names a
// names cell's list (names_cut says there are more); ref the object a
// reference cell names.
type sectionCellJSON struct {
	Null     bool     `json:"null,omitempty"`
	Text     string   `json:"text,omitempty"`
	Cut      bool     `json:"cut,omitempty"`
	Flag     bool     `json:"flag,omitempty"`
	Names    []string `json:"names,omitempty"`
	NamesCut bool     `json:"names_cut,omitempty"`
	Ref      *refJSON `json:"ref,omitempty"`
}

func toSectionCellJSON(c engine.Cell) sectionCellJSON {
	out := sectionCellJSON{Null: c.Null, Text: c.Text, Cut: c.Cut, Flag: c.Flag, Names: c.Names, NamesCut: c.NamesCut}
	if c.Ref != nil {
		out.Ref = toRefJSON(*c.Ref)
	}
	return out
}

// sectionRowJSON is one row of a section: its key, and its cells by column key.
type sectionRowJSON struct {
	Key   string                     `json:"key"`
	Cells map[string]sectionCellJSON `json:"cells"`
}

// factJSON is one fact of an object: its key, the kind of its value, the key
// of its title for a fact of the driver's own ("" for a shared one), its value,
// whether the heading shows it, and why the value is null when it is one the
// engine has and could not give ("locked", "time_limit", "denied", or the key
// of a text of the driver's).
type factJSON struct {
	Key     string          `json:"key"`
	Kind    string          `json:"kind"`
	Title   string          `json:"title"`
	Value   sectionCellJSON `json:"value"`
	Heading bool            `json:"heading"`
	Note    string          `json:"note"`
}

type objectJSON struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Container bool   `json:"container"`
	Comment   string `json:"comment"`
	// CommentCut says that Comment is only the beginning of the stored
	// comment (engine.ListComment).
	CommentCut bool `json:"comment_cut"`
}

type columnJSON struct {
	Name      string   `json:"name"`
	Type      string   `json:"type"`
	Class     string   `json:"class"`
	Nullable  bool     `json:"nullable"`
	Default   *string  `json:"default"`
	Generated bool     `json:"generated"`
	Choices   []string `json:"choices"`
	Comment   string   `json:"comment"`
	// The cut flags say that the text, or the list of choices, is only the
	// beginning of the engine's (engine.Column).
	TypeCut    bool `json:"type_cut"`
	DefaultCut bool `json:"default_cut"`
	CommentCut bool `json:"comment_cut"`
	ChoicesCut bool `json:"choices_cut"`
	// Filters are the operators a filter may use on the column, by their
	// names in a read's filter, in a fixed order; Sortable says that a read
	// may sort by it. A console's result columns have neither.
	Filters  []string `json:"filters"`
	Sortable bool     `json:"sortable"`
	// What a description adds (engine.Column): how the engine numbers the
	// column ("", "always", "by_default", "auto"); a generated column's
	// expression (null otherwise), cut and flagged as the other texts, and
	// whether its values are stored; the column's collation and character
	// set ("" where it has none); the keys it takes part in, at most 8, and
	// whether there are more. A read's and a console's columns leave them
	// empty.
	Identity      string          `json:"identity"`
	Expression    *string         `json:"expression"`
	ExpressionCut bool            `json:"expression_cut"`
	Stored        bool            `json:"stored"`
	Collation     string          `json:"collation"`
	Charset       string          `json:"charset"`
	Keys          []columnKeyJSON `json:"keys"`
	KeysCut       bool            `json:"keys_cut"`
	// Settable is what a change may give the column, in a description of a
	// connection that offers changes; null otherwise, and in a read's and a
	// console's columns.
	Settable *settableJSON `json:"settable"`
}

// columnKeyJSON is one key a column takes part in: "primary", "unique" or
// "foreign", the key's name, and for a foreign key the table it points at and
// the column of it this one matches (null and "" otherwise).
type columnKeyJSON struct {
	Kind         string   `json:"kind"`
	Constraint   string   `json:"constraint"`
	Target       *refJSON `json:"target"`
	TargetColumn string   `json:"target_column"`
}

var classes = map[engine.TypeClass]string{
	engine.ClassOther:        "other",
	engine.ClassText:         "text",
	engine.ClassInteger:      "integer",
	engine.ClassDecimal:      "decimal",
	engine.ClassFloat:        "float",
	engine.ClassBoolean:      "boolean",
	engine.ClassDate:         "date",
	engine.ClassTime:         "time",
	engine.ClassDateTime:     "datetime",
	engine.ClassDateTimeZone: "datetime_zone",
	engine.ClassInterval:     "interval",
	engine.ClassBinary:       "binary",
	engine.ClassJSON:         "json",
	engine.ClassUUID:         "uuid",
	engine.ClassEnum:         "enum",
	engine.ClassSet:          "set",
	engine.ClassArray:        "array",
}

func columnsJSON(cols []engine.Column) []columnJSON {
	out := []columnJSON{}
	for _, c := range cols {
		class, ok := classes[c.Class]
		if !ok {
			class = "other"
		}
		choices := c.Choices
		if choices == nil {
			choices = []string{}
		}
		filters := []string{}
		for _, op := range c.Filters {
			if name, ok := operatorNames[op]; ok {
				filters = append(filters, name)
			}
		}
		keys := []columnKeyJSON{}
		for _, k := range c.Keys {
			kj := columnKeyJSON{Kind: k.Kind, Constraint: k.Constraint, TargetColumn: k.TargetColumn}
			if k.Target != nil {
				kj.Target = toRefJSON(*k.Target)
			}
			keys = append(keys, kj)
		}
		out = append(out, columnJSON{Name: c.Name, Type: c.Type, Class: class, Nullable: c.Nullable,
			Default: c.Default, Generated: c.Generated, Choices: choices, Comment: c.Comment,
			TypeCut: c.TypeCut, DefaultCut: c.DefaultCut, CommentCut: c.CommentCut, ChoicesCut: c.ChoicesCut,
			Filters: filters, Sortable: c.Sortable, Identity: c.Identity, Expression: c.Expression,
			ExpressionCut: c.ExpressionCut, Stored: c.Stored, Collation: c.Collation, Charset: c.Charset,
			Keys: keys, KeysCut: c.KeysCut})
	}
	return out
}

type cellJSON struct {
	Null      bool   `json:"null"`
	Text      string `json:"text"`
	Binary    bool   `json:"binary"`
	Size      int64  `json:"size"`
	Truncated bool   `json:"truncated"`
}

func rowsJSON(rows [][]engine.Value) [][]cellJSON {
	out := [][]cellJSON{}
	for _, r := range rows {
		cells := make([]cellJSON, 0, len(r))
		for _, v := range r {
			cells = append(cells, cellJSON{Null: v.Null, Text: v.Text, Binary: v.Binary, Size: v.Size, Truncated: v.Truncated})
		}
		out = append(out, cells)
	}
	return out
}

type conditionJSON struct {
	Column string `json:"column"`
	Op     string `json:"op"`
	Value  string `json:"value"`
}

type orderJSON struct {
	Column     string `json:"column"`
	Descending bool   `json:"descending"`
}

var operators = map[string]engine.Operator{
	"eq":          engine.OpEqual,
	"ne":          engine.OpNotEqual,
	"lt":          engine.OpLess,
	"le":          engine.OpLessOrEqual,
	"gt":          engine.OpGreater,
	"ge":          engine.OpGreaterOrEqual,
	"contains":    engine.OpContains,
	"starts_with": engine.OpStartsWith,
	"is_null":     engine.OpIsNull,
	"is_not_null": engine.OpIsNotNull,
}

// operatorNames are the names of operators, for a column's filters.
var operatorNames = func() map[engine.Operator]string {
	out := make(map[engine.Operator]string, len(operators))
	for name, op := range operators {
		out[op] = name
	}
	return out
}()

func conditions(in []conditionJSON) ([]engine.Condition, error) {
	out := make([]engine.Condition, 0, len(in))
	for _, c := range in {
		op, ok := operators[c.Op]
		if !ok {
			return nil, invalid(`a filter has an "op" that is not one of eq, ne, lt, le, gt, ge, contains, starts_with, is_null, is_not_null`)
		}
		out = append(out, engine.Condition{Column: c.Column, Op: op, Value: c.Value})
	}
	return out, nil
}

func orders(in []orderJSON) []engine.Order {
	out := make([]engine.Order, 0, len(in))
	for _, o := range in {
		out = append(out, engine.Order{Column: o.Column, Descending: o.Descending})
	}
	return out
}

type activityJSON struct {
	ID        string `json:"id"`
	User      string `json:"user"`
	Container string `json:"container"`
	Statement string `json:"statement"`
	// StatementCut says that Statement is only the beginning of the text
	// the server gave (engine.ActivityText).
	StatementCut bool      `json:"statement_cut"`
	Since        time.Time `json:"since"`
	Own          bool      `json:"own"`
}

// --- consoles -------------------------------------------------------------

type statementJSON struct {
	Text   string `json:"text"`
	Offset int    `json:"offset"`
	Effect string `json:"effect"`
}

var effects = map[engine.Effect]string{
	engine.EffectUnknown:     "unknown",
	engine.EffectRead:        "read",
	engine.EffectWrite:       "write",
	engine.EffectStructure:   "structure",
	engine.EffectDestructive: "destructive",
	engine.EffectTransaction: "transaction",
	engine.EffectSession:     "session",
}

func statementOf(st engine.Statement) statementJSON {
	effect, ok := effects[st.Effect]
	if !ok {
		effect = "unknown"
	}
	return statementJSON{Text: st.Text, Offset: st.Offset, Effect: effect}
}

func statementsJSON(in []engine.Statement) []statementJSON {
	out := []statementJSON{}
	for _, st := range in {
		out = append(out, statementOf(st))
	}
	return out
}

// setJSONOut is one result of a statement. Columns is null for a result that
// carries no rows (an insert, a structure change), and a list, possibly empty,
// for one that does.
type setJSONOut struct {
	Columns  []columnJSON `json:"columns"`
	Rows     [][]cellJSON `json:"rows"`
	More     bool         `json:"more"`
	Affected int64        `json:"affected"`
	Messages []string     `json:"messages"`
}

type resultJSON struct {
	Statement statementJSON `json:"statement"`
	Sets      []setJSONOut  `json:"sets"`
	Error     *apiError     `json:"error"`
}

// runJSON is a run's answer. Statements is the number of statements the script
// was cut into; Results holds one entry for each statement that ran or was
// stopped before it ran, in order, so Statements - len(Results) statements
// followed and did not run.
type runJSON struct {
	Statements    int          `json:"statements"`
	Results       []resultJSON `json:"results"`
	InTransaction bool         `json:"in_transaction"`
}

// statementError is the error of one statement inside a run's answer.
func statementError(err error) *apiError {
	var ee *engine.Error
	if errors.As(err, &ee) {
		return &apiError{Code: string(ee.Code), Message: work.EngineMessage(ee.Message), State: ee.State, Position: ee.Position,
			Details: stableWords(ee.Details)}
	}
	if errors.Is(err, work.ErrResultTooLarge) {
		e := coreError(codeResultTooLarge, "the results of this script passed 16 MiB: this statement's results were cut here, "+
			"and the statements after this one were not run")
		return &e
	}
	return &apiError{Code: string(engine.CodeEngine), Message: "the engine reported an error the driver did not describe", Position: -1}
}

func toRunJSON(r *work.RunResult) runJSON {
	out := runJSON{Statements: r.Statements, Results: []resultJSON{}, InTransaction: r.InTransaction}
	for _, res := range r.Results {
		rj := resultJSON{Statement: statementOf(res.Statement), Sets: []setJSONOut{}}
		for _, set := range res.Sets {
			messages := set.Messages
			if messages == nil {
				messages = []string{}
			}
			sj := setJSONOut{Rows: rowsJSON(set.Rows), More: set.More, Affected: set.Affected, Messages: messages}
			if set.Columns != nil {
				sj.Columns = columnsJSON(set.Columns)
			}
			rj.Sets = append(rj.Sets, sj)
		}
		if res.Err != nil {
			rj.Error = statementError(res.Err)
		}
		out.Results = append(out.Results, rj)
	}
	return out
}
