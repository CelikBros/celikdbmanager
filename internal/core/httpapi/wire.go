package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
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
// engine.Code through instead, with status 422.
const (
	codeSetupRequired = "setup_required"
	// codeWrongSetupCode: setup without the code printed at start (403).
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
)

// apiError is the body of every error answer: {"error": {...}}.
type apiError struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	State    string `json:"state"`
	Position int    `json:"position"`
	// Field names the input of the request the error is about, when the
	// error is about one (invalid_request from a form check, secret_required).
	// It is only ever a field key of plain lower-case letters and "_".
	Field string `json:"field,omitempty"`
	// RetryAfter is set only with too_many_attempts.
	RetryAfter *int `json:"retry_after_seconds,omitempty"`
}

type errorBody struct {
	Error apiError `json:"error"`
}

// confirmationBody is the answer to a script that needs confirmation.
type confirmationBody struct {
	Error        apiError        `json:"error"`
	Statements   []statementJSON `json:"statements"`
	Confirmation string          `json:"confirmation"`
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

// fail answers an error with its status and code. Its messages are the tool's
// own or the engine's; neither ever holds a password (the drivers guarantee
// theirs; the tool never puts a value it was sent into one).
func fail(w http.ResponseWriter, err error) {
	var (
		ee      *engine.Error
		field   *work.FieldError
		locked  *standalone.LockedError
		confirm *work.ConfirmationRequired
		tooBig  *http.MaxBytesError
		secret  *secretRequired
	)
	switch {
	case errors.As(err, &secret):
		e := coreError(codeSecretRequired, "the field \""+secret.field+"\" holds a stored secret, which is not kept when "+
			"the connection's driver or values change; send it again, or send \"\" to clear it")
		e.Field = secret.field
		writeError(w, http.StatusUnprocessableEntity, e)
	case errors.As(err, &confirm):
		writeJSON(w, http.StatusConflict, confirmationBody{
			Error:        coreError(codeConfirmationRequired, "the script holds a statement that removes data or that could not be classed; confirm it to run it"),
			Statements:   statementsJSON(confirm.Statements),
			Confirmation: confirm.Token,
		})
	case errors.As(err, &ee):
		writeError(w, http.StatusUnprocessableEntity, apiError{Code: string(ee.Code), Message: ee.Message, State: ee.State, Position: ee.Position})
	case errors.As(err, &field):
		e := coreError(codeInvalidRequest, field.Message)
		if plainName.MatchString(field.Field) {
			e.Field = field.Field
		}
		writeError(w, http.StatusBadRequest, e)
	case errors.As(err, &locked):
		seconds := int((locked.RetryAfter + time.Second - 1) / time.Second)
		w.Header().Set("Retry-After", strconv.Itoa(seconds))
		e := coreError(codeTooManyAttempts, "too many wrong passwords; wait before trying again")
		e.RetryAfter = &seconds
		writeError(w, http.StatusTooManyRequests, e)
	case errors.As(err, &tooBig):
		writeError(w, http.StatusBadRequest, coreError(codeInvalidRequest, "the request body is larger than 1 MiB"))
	case errors.Is(err, errBadRequest):
		writeError(w, http.StatusBadRequest, coreError(codeInvalidRequest, err.Error()))
	case errors.Is(err, work.ErrUnknownConnection), errors.Is(err, standalone.ErrUnknown):
		writeError(w, http.StatusNotFound, coreError(codeNotFound, "there is no such connection"))
	case errors.Is(err, work.ErrUnknownConsole):
		writeError(w, http.StatusNotFound, coreError(codeNotFound, "there is no such console; it may have been closed after 10 minutes without use"))
	case errors.Is(err, work.ErrUnknownDriver):
		writeError(w, http.StatusBadRequest, coreError(codeInvalidRequest, "the connection names a driver this program does not have"))
	case errors.Is(err, work.ErrBusy):
		writeError(w, http.StatusConflict, coreError(codeBusy, "the console is running a script; wait for it or stop it"))
	case errors.Is(err, work.ErrEmptyScript):
		writeError(w, http.StatusBadRequest, coreError(codeInvalidRequest, "the script holds no statement"))
	case errors.Is(err, work.ErrScriptTooLong):
		writeError(w, http.StatusUnprocessableEntity, coreError(codeScriptTooLong,
			"the script holds more than 500 statements; nothing of it ran; run it in parts"))
	case errors.Is(err, work.ErrTooManyConsoles):
		writeError(w, http.StatusConflict, coreError(codeTooManyConsoles,
			"there are already 8 consoles open on this connection, or 24 in all; close one to open another"))
	case errors.Is(err, work.ErrNotOpen):
		writeError(w, http.StatusConflict, coreError(codeNotOpen, "the connection is not open; open it first"))
	case errors.Is(err, errTwoCookies):
		writeError(w, http.StatusForbidden, coreError(codeForbidden, "the browser sent the sign-in cookie twice; clear this site's cookies and sign in again"))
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
			"the setup code is missing or wrong; it is printed where the program was started"))
	case errors.Is(err, standalone.ErrPasswordTooShort):
		writeError(w, http.StatusUnprocessableEntity, coreError(codePasswordTooShort, "the password must be at least 12 characters long"))
	default:
		writeError(w, http.StatusInternalServerError, coreError(codeInternal, "the tool failed to do this; nothing more is known"))
	}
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
	case errors.As(err, &ee), errors.As(err, &confirm):
		fail(w, err)
	case errors.Is(err, work.ErrUnknownConnection), errors.Is(err, work.ErrUnknownConsole),
		errors.Is(err, work.ErrUnknownDriver), errors.Is(err, work.ErrBusy),
		errors.Is(err, work.ErrEmptyScript), errors.Is(err, work.ErrEnded),
		errors.Is(err, work.ErrScriptTooLong), errors.Is(err, work.ErrTooManyConsoles),
		errors.Is(err, work.ErrNotOpen),
		errors.Is(err, standalone.ErrUnknown), errors.Is(err, standalone.ErrKeyDropped),
		errors.Is(err, standalone.ErrDamaged):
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

// decode reads a request body into v. Unknown fields, a second value after the
// first, and a body over the limit are refused. An empty body counts as {} so
// that routes without parameters accept either. Messages never repeat what was
// sent, except a field name of plain letters.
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
		if name, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			name = strings.Trim(name, `"`)
			if plainName.MatchString(name) {
				return invalid("the request has the field \"" + name + "\", which this route does not take")
			}
			return invalid("the request has a field this route does not take")
		}
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) && plainName.MatchString(lastPart(typeErr.Field)) {
			return invalid("the field \"" + lastPart(typeErr.Field) + "\" has the wrong type")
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

func lastPart(field string) string {
	if i := strings.LastIndex(field, "."); i >= 0 {
		return field[i+1:]
	}
	return field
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

type driverJSON struct {
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	Levels      []levelJSON      `json:"levels"`
	Form        []fieldJSON      `json:"form"`
	Features    []featureJSON    `json:"features"`
	OwnFeatures []ownFeatureJSON `json:"own_features"`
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

func formJSON(d engine.Driver) []fieldJSON {
	out := []fieldJSON{}
	for _, f := range d.ConnectionForm() {
		fj := fieldJSON{Key: f.Key, Kind: fieldKinds[f.Kind], Label: string(f.Label), Help: string(f.Help),
			Required: f.Required, Default: f.Default, Choices: []choiceJSON{}}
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
	info := d.Info()
	return driverJSON{ID: info.ID, Name: info.Name, Levels: levelsJSON(d), Form: formJSON(d), Features: features, OwnFeatures: own}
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
	ID         string            `json:"id"`
	Name       string            `json:"name"`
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
	return connectionJSON{ID: c.ID, Name: c.Name, Driver: c.Driver, Values: values, SecretsSet: set}
}

// connectionBody is what POST and PUT /connections take. Secrets arrive as
// plain strings and are wrapped as engine.Secret at once.
type connectionBody struct {
	Name    string            `json:"name"`
	Driver  string            `json:"driver"`
	Values  map[string]string `json:"values"`
	Secrets map[string]string `json:"secrets"`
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

type objectJSON struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Container bool   `json:"container"`
	Comment   string `json:"comment"`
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
		out = append(out, columnJSON{Name: c.Name, Type: c.Type, Class: class, Nullable: c.Nullable,
			Default: c.Default, Generated: c.Generated, Choices: choices, Comment: c.Comment})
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
	ID        string    `json:"id"`
	User      string    `json:"user"`
	Container string    `json:"container"`
	Statement string    `json:"statement"`
	Since     time.Time `json:"since"`
	Own       bool      `json:"own"`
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

type runJSON struct {
	Results       []resultJSON `json:"results"`
	InTransaction bool         `json:"in_transaction"`
}

// statementError is the error of one statement inside a run's answer.
func statementError(err error) *apiError {
	var ee *engine.Error
	if errors.As(err, &ee) {
		return &apiError{Code: string(ee.Code), Message: ee.Message, State: ee.State, Position: ee.Position}
	}
	if errors.Is(err, work.ErrResultTooLarge) {
		e := coreError(codeResultTooLarge, "the results of this script passed 16 MiB: this result was cut here, "+
			"and the statements after this one were not run")
		return &e
	}
	return &apiError{Code: string(engine.CodeEngine), Message: "the engine reported an error the driver did not describe", Position: -1}
}

func toRunJSON(r *work.RunResult) runJSON {
	out := runJSON{Results: []resultJSON{}, InTransaction: r.InTransaction}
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
