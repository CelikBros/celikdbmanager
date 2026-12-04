package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
)

// Every answer about a value that is too long carries the bound as a number,
// "limit", beside the field it is about and the message: a connection's name
// (200, counted in characters), the administrator password (1024 bytes), and,
// below, a value, a secret, a secret stored by an older version and a whole
// connection.
func TestATooLongValueSaysItsBoundAsANumber(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	for _, c := range []struct {
		name   string
		rec    *httptest.ResponseRecorder
		status int
		code   string
		field  string
		limit  int
	}{
		{"the administrator password", e.do("POST", "/api/v1/sign-in", map[string]string{"password": strings.Repeat("p", standalone.MaxPasswordBytes+1)}),
			http.StatusUnprocessableEntity, codePasswordTooLong, "password", standalone.MaxPasswordBytes},
		{"a name", e.do("POST", "/api/v1/connections", map[string]any{"name": strings.Repeat("ş", nameLength+1), "driver": coretest.ID,
			"values": map[string]string{"via": "network", "host": "db", "port": "1", "user": "app"}}),
			http.StatusBadRequest, codeInvalidRequest, "name", nameLength},
	} {
		var out struct{ Error apiError }
		e.want(c.rec, c.status, c.code, &out)
		if out.Error.Field != c.field || out.Error.Limit != c.limit {
			t.Fatalf("%s: %s", c.name, c.rec.Body.String())
		}
	}
	// The other bounds the store's own errors carry.
	for _, c := range []struct {
		name    string
		err     error
		field   string
		limit   int
		message string
	}{
		{"a value", &standalone.TooLongError{Field: "host", Limit: standalone.MaxValueBytes}, "host", 1024, `the field "host" is longer than 1024 bytes`},
		{"a secret", &standalone.TooLongError{Field: "password", Limit: standalone.MaxSecretBytes}, "password", 4096, `the field "password" is longer than 4096 bytes`},
		{"a stored secret", &standalone.TooLongError{Field: "password", Limit: standalone.MaxSecretBytes, Stored: true}, "password", 4096,
			`the field "password" holds a stored secret longer than 4096 bytes, which this version no longer saves; type it again, at most 4096 bytes`},
		{"a whole connection", &standalone.TooLongError{Limit: standalone.MaxRecordBytes}, "", 65536,
			"the connection, as it would be stored, is longer than 64 KiB; shorten its values"},
	} {
		rec := e.failed(c.err)
		var out struct{ Error apiError }
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusBadRequest ||
			out.Error.Code != codeInvalidRequest || out.Error.Field != c.field || out.Error.Limit != c.limit || out.Error.Message != c.message {
			t.Fatalf("%s: %d %s", c.name, rec.Code, rec.Body.String())
		}
	}
	// An answer about anything else has no limit.
	rec := e.failed(standalone.ErrTooManyFields)
	if rec.Code != http.StatusBadRequest || strings.Contains(rec.Body.String(), `"limit"`) || !strings.Contains(rec.Body.String(), "64") {
		t.Fatalf("too many values: %d %s", rec.Code, rec.Body.String())
	}
}

// failed answers err as a route would and keeps the answer among the env's,
// so that the harness's checks (checkBounds, checkNoSecretLeaked) see it.
func (e *env) failed(err error) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	fail(rec, err)
	e.mu.Lock()
	e.bodies = append(e.bodies, rec.Body.String())
	e.mu.Unlock()
	return rec
}

// The screens read an invalid_request with "limit" as a value that is too
// long, so no other invalid_request carries one: every invalid_request the
// program answers, but for those about a value too long, is answered here
// without "limit", and every one about a value too long with it (the cases
// above and TestAValuePastItsBoundIsAFieldError; the harness's checkBounds
// holds the rule over every answer of every test).
func TestOnlyATooLongValueCarriesALimit(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	for _, err := range []error{
		&work.FieldError{Field: "name", Message: `the field "name" is required`},
		&work.FieldError{Field: "port", Message: `the field "port" must be a number`},
		standalone.ErrTooManyFields,
		&http.MaxBytesError{Limit: maxBody},
		invalid("the request body holds more than one JSON value"),
		work.ErrUnknownDriver,
		work.ErrEmptyScript,
	} {
		rec := e.failed(err)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"invalid_request"`) ||
			strings.Contains(rec.Body.String(), `"limit"`) {
			t.Fatalf("%v: %d %s", err, rec.Code, rec.Body.String())
		}
	}
	// Through the API too: a body that is not JSON, an unknown field, a
	// missing name, a value the form refuses.
	for _, body := range []any{"{", map[string]any{"name": "a", "nope": 1}, map[string]any{"driver": coretest.ID},
		map[string]any{"name": "a", "driver": coretest.ID, "values": map[string]string{"via": "network", "host": "db", "port": "x", "user": "app"}}} {
		rec := e.do("POST", "/api/v1/connections", body)
		if rec.Code != http.StatusBadRequest || strings.Contains(rec.Body.String(), `"limit"`) {
			t.Fatalf("%v: %d %s", body, rec.Code, rec.Body.String())
		}
	}
}

// store_full says which bound the store met, as "bound" ("count" or "size")
// and "limit" (the number of connections, or the bytes), beside its message.
func TestAFullStoreSaysWhichBound(t *testing.T) {
	e := newEnv(t, nil)
	for _, c := range []struct {
		err     error
		bound   string
		limit   int
		message string
	}{
		{standalone.ErrTooManySaved, "count", 200, "there are already 200 saved connections; delete one to save another"},
		{standalone.ErrStoreFull, "size", 16 << 20, "the saved connections together would pass 16 MiB; delete or shorten one first"},
	} {
		rec := e.failed(c.err)
		var out struct{ Error apiError }
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusConflict ||
			out.Error.Code != codeStoreFull || out.Error.Bound != c.bound || out.Error.Limit != c.limit ||
			out.Error.Message != c.message || out.Error.Field != "" {
			t.Fatalf("%v: %d %s", c.err, rec.Code, rec.Body.String())
		}
	}
}
