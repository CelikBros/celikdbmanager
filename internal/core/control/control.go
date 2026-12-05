// Package control is the control API of the way of running inside the hosting
// panel: the panel registers its people's sign-ins in the registry (package
// panel) and ends them, over a connection of its own that no browser ever
// reaches. It is JSON over HTTP; the program serves it on a socket of its own
// that only the panel's account may connect to (the program's composition root
// checks the peer of every connection, which is the only authentication this
// API has). So there is no cookie and no origin check, but a strict request:
//
//   - POST only, with Content-Type: application/json (see checkContentType);
//   - a body of at most MaxBody bytes, read into a buffer the package clears;
//   - one JSON object and nothing after it, each member of the route's own
//     and given once, each value of its own JSON type (null is no value of any
//     type), strings that are UTF-8 text;
//   - every answer is JSON: a route's answer, or {"error": {...}} with a code
//     the panel can act on (the codes below).
//
// Nothing a request carries or an answer holds is logged: the package writes
// no log line. A password or a binding is decoded into bytes only (never a Go
// string), handed to the registry, which takes a copy, and cleared; it never
// appears in an answer or an error.
//
// The routes and their shapes are a proposal the panel has not yet agreed to.
// They are kept in this file only: the paths, the members of each body and
// each answer, the codes.
package control

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/panel"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/product"
)

// The routes. Each takes POST with a JSON object.
const (
	// PathRegister registers a sign-in (see register).
	PathRegister = "/v1/register"
	// PathEnd ends one sign-in, named by its binding.
	PathEnd = "/v1/end"
	// PathEndPanelSession ends every sign-in of one panel session.
	PathEndPanelSession = "/v1/end-panel-session"
	// PathEndAll ends every sign-in.
	PathEndAll = "/v1/end-all"
	// PathAbout tells the product, its version, the counts and the limits.
	PathAbout = "/v1/about"
)

// MaxBody bounds a request's body. It holds the largest registration the
// registry accepts in its longest JSON spelling, where every byte of a text
// is written as a six-byte escape:
//
//   - the connection's fields, values and secrets together, at most
//     panel.MaxFields (64), each with a key of panel.MaxKeyBytes (64) and a
//     value of at most panel.MaxSecretBytes (4096): 64 × 6 × (64 + 4096) =
//     1,597,440 bytes;
//   - the databases, panel.MaxDatabases (256) names of panel.MaxDatabaseBytes
//     (255): 6 × 256 × 255 = 391,680 bytes;
//   - the return link (2048), the origin (267), the two opaque values (128
//     each), the name (200 characters of up to four bytes), the driver (64),
//     the binding (43) and the language, escaped: under 30,000 bytes;
//   - quotes, colons, commas and member names: under 4,000 bytes.
//
// That is under 2,030,000 bytes; 2 MiB is 2,097,152 (TestTheBodyBoundHoldsTheLargestRegistration
// does the sum from the registry's own constants). A real registration is a few
// hundred bytes. Only the panel's account reaches the API, through at most a few
// connections, so the bound costs little memory.
const MaxBody = 2 << 20

// The codes of an error answer.
const (
	// CodeNotFound: no such route.
	CodeNotFound = "not_found"
	// CodeMethodNotAllowed: the route takes POST only.
	CodeMethodNotAllowed = "method_not_allowed"
	// CodeUnsupportedContentType: the request does not carry exactly one
	// Content-Type: application/json.
	CodeUnsupportedContentType = "unsupported_content_type"
	// CodeTooLarge: the body is larger than MaxBody (limit holds it).
	CodeTooLarge = "too_large"
	// CodeBodyTimeout: the body did not arrive in time.
	CodeBodyTimeout = "body_timeout"
	// CodeUnreadableBody: the body could not be read.
	CodeUnreadableBody = "unreadable_body"
	// CodeInvalidJSON: the body is not one JSON object with nothing after it.
	CodeInvalidJSON = "invalid_json"
	// CodeUnknownField: the object holds a member the route does not take.
	// The member is not named: a key that is not one of the route's may be a
	// value put in the wrong place.
	CodeUnknownField = "unknown_field"
	// CodeDuplicateField: the object holds a member twice (field names it).
	CodeDuplicateField = "duplicate_field"
	// CodeInvalidField: a member is refused (field names it; limit holds the
	// bound it passed, when it is too long). field is one of the route's
	// members, or a key of the driver's connection form.
	CodeInvalidField = "invalid_field"
	// CodeBindingInUse: a sign-in with this binding is alive already.
	CodeBindingInUse = "binding_in_use"
	// CodeCapReached: a cap on the number of sign-ins is reached (cap names
	// it: "all", "account" or "panel_session"; limit holds its number).
	CodeCapReached = "cap_reached"
	// CodeInternal: the program failed; nothing was registered.
	CodeInternal = "internal"
)

// errorJSON is an error answer's one member, "error".
type errorJSON struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Field   string `json:"field,omitempty"`
	Limit   int    `json:"limit,omitempty"`
	Cap     string `json:"cap,omitempty"`
}

type errorBody struct {
	Error errorJSON `json:"error"`
}

// registerAnswer answers a registration: the sign-in's connection identifier
// (the one the screens use) and the limits that hold, in seconds.
type registerAnswer struct {
	Connection string `json:"connection"`
	Idle       int64  `json:"idle"`
	Life       int64  `json:"life"`
}

// endAnswer answers each of the three ends: how many sign-ins it ended.
type endAnswer struct {
	Ended int `json:"ended"`
}

// aboutAnswer answers about: no secret, only counts and limits.
type aboutAnswer struct {
	Product       string     `json:"product"`
	Version       string     `json:"version"`
	Signins       int        `json:"signins"`
	Accounts      int        `json:"accounts"`
	PanelSessions int        `json:"panel_sessions"`
	Limits        limitsJSON `json:"limits"`
}

// limitsJSON are the registry's caps, the bounds of the idle and life limits
// in seconds, and MaxBody in bytes.
type limitsJSON struct {
	MaxSignins         int   `json:"max_signins"`
	MaxPerAccount      int   `json:"max_per_account"`
	MaxPerPanelSession int   `json:"max_per_panel_session"`
	MinIdle            int64 `json:"min_idle"`
	MaxIdle            int64 `json:"max_idle"`
	MinLife            int64 `json:"min_life"`
	MaxLife            int64 `json:"max_life"`
	MaxBody            int   `json:"max_body"`
}

// The members of a registration, in the order they are decoded; the registry
// then checks their values in its own order. The first nine are required.
var registerMembers = []string{
	"binding", "panel_session", "account", "origin", "return_link", "language", "idle", "life", "driver",
	"name", "values", "secrets", "databases",
}

const requiredRegisterMembers = 9

// route is one route: the members its object may hold, and what it does.
type route struct {
	members map[string]bool
	run     func(h *Handler, f fields) (int, any)
}

func newRoute(run func(h *Handler, f fields) (int, any), members ...string) route {
	m := make(map[string]bool, len(members))
	for _, k := range members {
		m[k] = true
	}
	return route{members: m, run: run}
}

var routes = map[string]route{
	PathRegister:        newRoute((*Handler).register, registerMembers...),
	PathEnd:             newRoute((*Handler).end, "binding"),
	PathEndPanelSession: newRoute((*Handler).endPanelSession, "panel_session"),
	PathEndAll:          newRoute((*Handler).endAll),
	PathAbout:           newRoute((*Handler).about),
}

// Handler serves the control API over a registry.
type Handler struct {
	reg *panel.Registry
}

// New returns the control API over reg, which must not be nil.
func New(reg *panel.Registry) *Handler {
	if reg == nil {
		panic("control: no registry")
	}
	return &Handler{reg: reg}
}

// fields are the members of a request's object, by key.
type fields map[string][]byte

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	hdr := w.Header()
	hdr.Set("Cache-Control", "no-store")
	hdr.Set("X-Content-Type-Options", "nosniff")

	rt, ok := routes[r.URL.Path]
	if !ok {
		writeError(w, http.StatusNotFound, errorJSON{Code: CodeNotFound, Message: "there is no such route"})
		return
	}
	if r.Method != http.MethodPost {
		hdr.Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, errorJSON{Code: CodeMethodNotAllowed, Message: "this route takes POST only"})
		return
	}
	if !checkContentType(r) {
		writeError(w, http.StatusUnsupportedMediaType, errorJSON{Code: CodeUnsupportedContentType,
			Message: "a request must carry exactly one Content-Type: application/json"})
		return
	}
	body, err := readBody(r)
	if err != nil {
		switch {
		case errors.Is(err, errTooLarge):
			hdr.Set("Connection", "close")
			writeError(w, http.StatusRequestEntityTooLarge, errorJSON{Code: CodeTooLarge,
				Message: fmt.Sprintf("the body is larger than %d bytes", MaxBody), Limit: MaxBody})
		case errors.Is(err, errTimeout):
			hdr.Set("Connection", "close")
			writeError(w, http.StatusRequestTimeout, errorJSON{Code: CodeBodyTimeout, Message: errTimeout.Error()})
		default:
			hdr.Set("Connection", "close")
			writeError(w, http.StatusBadRequest, errorJSON{Code: CodeUnreadableBody, Message: errUnreadable.Error()})
		}
		return
	}
	defer clear(body)
	if !json.Valid(body) {
		writeError(w, http.StatusBadRequest, errorJSON{Code: CodeInvalidJSON,
			Message: "the body must be one JSON object with nothing after it"})
		return
	}
	list, ok := members(body)
	if !ok {
		writeError(w, http.StatusBadRequest, errorJSON{Code: CodeInvalidJSON,
			Message: "the body must be one JSON object with nothing after it"})
		return
	}
	f := make(fields, len(list))
	for _, m := range list {
		if !rt.members[m.key] {
			writeError(w, http.StatusBadRequest, errorJSON{Code: CodeUnknownField,
				Message: "the object holds a member this route does not take"})
			return
		}
		if _, dup := f[m.key]; dup {
			writeError(w, http.StatusBadRequest, errorJSON{Code: CodeDuplicateField, Field: m.key,
				Message: fmt.Sprintf("the member %q is given more than once", m.key)})
			return
		}
		f[m.key] = m.raw
	}
	status, answer := rt.run(h, f)
	writeJSON(w, status, answer)
}

// fieldError is the answer refusing one member.
func fieldError(field, format string, args ...any) (int, any) {
	return http.StatusUnprocessableEntity, errorBody{errorJSON{Code: CodeInvalidField, Field: field,
		Message: fmt.Sprintf(format, args...)}}
}

// errField refuses a member of a request: it is turned into its answer by
// answerOf. It never holds a member's value.
type errField struct {
	field string
	msg   string
}

func (e *errField) Error() string { return e.msg }

func wrongType(field, kind string) error {
	return &errField{field, fmt.Sprintf("the member %q must be %s", field, kind)}
}

// text decodes a member that must be a JSON string of UTF-8 text.
func text(f fields, field string) (string, error) {
	raw, ok := f[field]
	if !ok {
		return "", nil
	}
	b, ok := unquote(raw)
	if !ok {
		return "", wrongType(field, "a string of UTF-8 text")
	}
	defer clear(b)
	return string(b), nil
}

// seconds decodes a member that must be a whole number of seconds, as a
// duration. A number past any bound is held at a value past every bound, and
// a negative one at a negative duration, so that the registry refuses each
// with its own words.
func seconds(f fields, field string) (time.Duration, int64, error) {
	raw := f[field]
	if len(raw) == 0 || (raw[0] != '-' && (raw[0] < '0' || raw[0] > '9')) {
		return 0, 0, wrongType(field, "a whole number of seconds")
	}
	var n int64
	if json.Unmarshal(raw, &n) != nil {
		return 0, 0, wrongType(field, "a whole number of seconds")
	}
	const most = int64(1 << 32)
	switch {
	case n > most:
		return time.Duration(most) * time.Second, n, nil
	case n < 0:
		return -time.Second, n, nil
	}
	return time.Duration(n) * time.Second, n, nil
}

// binding decodes a binding: a JSON string holding the 32 bytes in base64url
// without padding (RFC 4648, section 5), 43 characters, in its one spelling,
// as the HTTP side reads it from its header (httpapi's bindingOf). The
// bytes are new; the caller clears them.
func binding(f fields) ([]byte, error) {
	const field = "binding"
	bad := &errField{field, fmt.Sprintf("the member %q must be %d bytes in base64url without padding (%d characters)",
		field, panel.BindingSize, base64.RawURLEncoding.EncodedLen(panel.BindingSize))}
	b, ok := unquote(f[field])
	defer clear(b)
	if !ok || len(b) != base64.RawURLEncoding.EncodedLen(panel.BindingSize) {
		return nil, bad
	}
	out := alloc(panel.BindingSize, panel.BindingSize)
	n, err := base64.RawURLEncoding.Strict().Decode(out, b)
	if err != nil || n != panel.BindingSize {
		clear(out)
		return nil, bad
	}
	return out, nil
}

// object returns the members of a member that must be a JSON object, each
// key once. A key is never named in an error: it may be a value put in the
// wrong place.
func object(f fields, field string) ([]member, error) {
	raw := f[field]
	if len(raw) == 0 || raw[0] != '{' {
		return nil, wrongType(field, "an object")
	}
	list, ok := members(raw)
	if !ok {
		return nil, wrongType(field, "an object")
	}
	seen := make(map[string]bool, len(list))
	for _, m := range list {
		if seen[m.key] {
			return nil, &errField{field, fmt.Sprintf("the member %q holds a key more than once", field)}
		}
		seen[m.key] = true
	}
	return list, nil
}

// values decodes the connection's values: an object of strings.
func values(f fields) (map[string]string, error) {
	list, err := object(f, "values")
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(list))
	for _, m := range list {
		b, ok := unquote(m.raw)
		if !ok {
			return nil, &errField{"values", `every value in "values" must be a string of UTF-8 text`}
		}
		out[m.key] = string(b)
		clear(b)
	}
	return out, nil
}

// secrets decodes the connection's secrets: an object of strings, each
// decoded into bytes only. On an error what was decoded is cleared.
func secrets(f fields) (map[string][]byte, error) {
	list, err := object(f, "secrets")
	if err != nil {
		return nil, err
	}
	out := make(map[string][]byte, len(list))
	for _, m := range list {
		b, ok := unquote(m.raw)
		if !ok {
			wipeSecrets(out)
			return nil, &errField{"secrets", `every value in "secrets" must be a string of UTF-8 text`}
		}
		out[m.key] = b
	}
	return out, nil
}

func wipeSecrets(s map[string][]byte) {
	for _, b := range s {
		clear(b)
	}
}

// databases decodes the list of databases: an array of strings.
func databases(f fields) ([]string, error) {
	const field = "databases"
	raw := f[field]
	if len(raw) == 0 || raw[0] != '[' {
		return nil, wrongType(field, "an array of strings")
	}
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return nil, wrongType(field, "an array of strings")
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		b, ok := unquote(item)
		if !ok {
			return nil, wrongType(field, "an array of strings of UTF-8 text")
		}
		out = append(out, string(b))
		clear(b)
	}
	return out, nil
}

// register registers a sign-in. The body:
//
//	{
//	  "binding":       "<the 32 bytes in base64url without padding, 43 characters>",
//	  "panel_session": "<opaque, 1 to 128 printable ASCII characters>",
//	  "account":       "<opaque, 1 to 128 printable ASCII characters>",
//	  "origin":        "https://tool.example",
//	  "return_link":   "https://panel.example/...",
//	  "language":      "en",
//	  "idle":          1800,
//	  "life":          43200,
//	  "driver":        "<a driver's identifier>",
//	  "name":          "<optional>",
//	  "values":        {"<form key>": "<value>", ...},
//	  "secrets":       {"<form key>": "<secret>", ...},
//	  "databases":     ["<optional, for display>", ...]
//	}
//
// The first nine members are required. idle and life are in seconds. The
// answer is 201 with registerAnswer; a refusal is invalid_field (422),
// binding_in_use (409) or cap_reached (409).
func (h *Handler) register(f fields) (int, any) {
	var in panel.Registration
	// The registry clears the binding and the secrets it is handed; a
	// refusal before it is reached clears them here.
	defer func() {
		clear(in.Binding)
		wipeSecrets(in.Secrets)
	}()
	for _, k := range registerMembers[:requiredRegisterMembers] {
		if _, ok := f[k]; !ok {
			return fieldError(k, "the member %q is required", k)
		}
	}
	var idle, life int64
	var err error
	steps := []func() error{
		func() (e error) { in.Binding, e = binding(f); return },
		func() (e error) { in.PanelSession, e = text(f, "panel_session"); return },
		func() (e error) { in.Account, e = text(f, "account"); return },
		func() (e error) { in.Origin, e = text(f, "origin"); return },
		func() (e error) { in.ReturnLink, e = text(f, "return_link"); return },
		func() (e error) { in.Language, e = text(f, "language"); return },
		func() (e error) { in.Idle, idle, e = seconds(f, "idle"); return },
		func() (e error) { in.Life, life, e = seconds(f, "life"); return },
		func() (e error) { in.Driver, e = text(f, "driver"); return },
		func() (e error) { in.Name, e = text(f, "name"); return },
	}
	if _, ok := f["values"]; ok {
		steps = append(steps, func() (e error) { in.Values, e = values(f); return })
	}
	if _, ok := f["secrets"]; ok {
		steps = append(steps, func() (e error) { in.Secrets, e = secrets(f); return })
	}
	if _, ok := f["databases"]; ok {
		steps = append(steps, func() (e error) { in.Databases, e = databases(f); return })
	}
	for _, step := range steps {
		if err = step(); err != nil {
			return answerOf(err)
		}
	}
	si, err := h.reg.Register(in)
	if err != nil {
		return answerOf(err)
	}
	return http.StatusCreated, registerAnswer{Connection: si.Connection().ID, Idle: idle, Life: life}
}

// answerOf is the answer refusing a request for err. No answer repeats a
// value of the request: errField and the registry's errors name a field at
// most.
func answerOf(err error) (int, any) {
	var (
		ef     *errField
		fe     *work.FieldError
		capErr *panel.CapError
	)
	switch {
	case errors.As(err, &ef):
		return fieldError(ef.field, "%s", ef.msg)
	case errors.As(err, &fe):
		return http.StatusUnprocessableEntity, errorBody{errorJSON{Code: CodeInvalidField, Field: fe.Field,
			Message: fe.Message, Limit: fe.Limit}}
	case errors.Is(err, panel.ErrBindingInUse):
		return http.StatusConflict, errorBody{errorJSON{Code: CodeBindingInUse, Message: panel.ErrBindingInUse.Error()}}
	case errors.As(err, &capErr):
		return http.StatusConflict, errorBody{errorJSON{Code: CodeCapReached, Message: capErr.Error(),
			Cap: string(capErr.Cap), Limit: capErr.Limit}}
	}
	return http.StatusInternalServerError, errorBody{errorJSON{Code: CodeInternal, Message: "the sign-in could not be registered"}}
}

// end ends the sign-in a binding names. The body: {"binding": "..."}. The
// answer is 200 with endAnswer: 1 when a sign-in was alive, 0 otherwise.
func (h *Handler) end(f fields) (int, any) {
	if _, ok := f["binding"]; !ok {
		return fieldError("binding", `the member "binding" is required`)
	}
	b, err := binding(f)
	if err != nil {
		return answerOf(err)
	}
	hash, _ := panel.HashOf(b)
	clear(b)
	n := 0
	if h.reg.End(hash) {
		n = 1
	}
	return http.StatusOK, endAnswer{Ended: n}
}

// endPanelSession ends every sign-in of a panel session. The body:
// {"panel_session": "..."}, written as at registration. The answer is 200
// with endAnswer.
func (h *Handler) endPanelSession(f fields) (int, any) {
	const field = "panel_session"
	if _, ok := f[field]; !ok {
		return fieldError(field, `the member "panel_session" is required`)
	}
	ps, err := text(f, field)
	if err != nil {
		return answerOf(err)
	}
	// The rule of the registration (the registry's checkOpaque): a value
	// outside it could match no sign-in, and is refused rather than
	// answered with nothing ended.
	if ps == "" || len(ps) > panel.MaxOpaqueBytes {
		return fieldError(field, `the member "panel_session" must be 1 to %d printable ASCII characters without spaces`, panel.MaxOpaqueBytes)
	}
	for i := 0; i < len(ps); i++ {
		if ps[i] < 0x21 || ps[i] > 0x7e {
			return fieldError(field, `the member "panel_session" must be 1 to %d printable ASCII characters without spaces`, panel.MaxOpaqueBytes)
		}
	}
	return http.StatusOK, endAnswer{Ended: h.reg.EndPanelSession(ps)}
}

// endAll ends every sign-in. The body: {}. The answer is 200 with endAnswer.
func (h *Handler) endAll(fields) (int, any) {
	return http.StatusOK, endAnswer{Ended: h.reg.EndAll()}
}

// about tells the product, its version, the counts and the limits. The body:
// {}. The answer is 200 with aboutAnswer.
func (h *Handler) about(fields) (int, any) {
	a := h.reg.About()
	secs := func(d time.Duration) int64 { return int64(d / time.Second) }
	return http.StatusOK, aboutAnswer{
		Product: product.Name, Version: product.Version,
		Signins: a.Signins, Accounts: a.Accounts, PanelSessions: a.PanelSessions,
		Limits: limitsJSON{
			MaxSignins: a.MaxSignins, MaxPerAccount: a.MaxPerAccount, MaxPerPanelSession: a.MaxPerPanelSession,
			MinIdle: secs(a.MinIdle), MaxIdle: secs(a.MaxIdle), MinLife: secs(a.MinLife), MaxLife: secs(a.MaxLife),
			MaxBody: MaxBody,
		},
	}
}

func writeError(w http.ResponseWriter, status int, e errorJSON) {
	writeJSON(w, status, errorBody{e})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		status = http.StatusInternalServerError
		data = []byte(`{"error":{"code":"internal","message":"the answer could not be written"}}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(append(data, '\n'))
}
