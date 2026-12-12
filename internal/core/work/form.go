package work

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// FieldError says which input of a request is wrong. Its message names the
// field and never repeats the value: the value may be a password typed into the
// wrong box.
type FieldError struct {
	Field   string
	Message string
	// Limit is the bound the value passed, when it is too long; 0
	// otherwise.
	Limit int
}

func (e *FieldError) Error() string { return e.Message }

func fieldError(field, format string, args ...any) *FieldError {
	return &FieldError{Field: field, Message: fmt.Sprintf(format, args...)}
}

var number = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)

// CheckConnection checks a connection's values and secrets against the
// connection form of its driver, the same form the screens draw:
//
//   - the driver must be registered;
//   - every key of values must be a field of the form that is not a secret,
//     every key of secrets a field that is;
//   - a required field that the form shows, by its own ShownWhen, must not be
//     empty: a value must hold more than blanks, a secret must be sent and
//     not be "" (or, with keep, be kept as stored);
//   - a choice must be one of its choices, a number a number, a toggle "true"
//     or "false".
//
// A field left out of values takes its Default, as an untouched field does on
// the screen: for deciding what the form shows, whether a required field is
// given, and what the value must be.
//
// An error names a key only when it is a field of the driver's form. A key
// that is not one is never repeated, whatever its shape: it may be a password
// pasted into the wrong place.
//
// secrets holds the keys of the secrets the request carries, each with whether
// it holds a value: false for one sent as "". The values themselves are never
// handed here. Only "" is no value: a secret of blanks is a secret (a password
// may be blanks), which is the drivers' own rule, whose Open refuses only an
// empty password (engine.CodeNoPasswordCheck, before any connection is made).
// A required secret sent as "" is refused as one left out is: for an edit, ""
// clears a stored secret, and a required one may not be cleared. With keep, a
// required secret not sent counts as given (an edit that leaves a stored
// password in place).
func CheckConnection(reg *engine.Registry, driverID string, values map[string]string, secrets map[string]bool, keep func(key string) bool) (engine.Driver, error) {
	d, ok := reg.Driver(driverID)
	if !ok {
		return nil, fieldError("driver", `the field "driver" names no driver this program has`)
	}
	fields := make(map[string]engine.Field)
	for _, f := range d.ConnectionForm() {
		fields[f.Key] = f
	}

	for _, key := range sortedKeys(values) {
		f, ok := fields[key]
		if !ok {
			return nil, fieldError("values", `a field in "values" is not part of this driver's form`)
		}
		if f.Kind == engine.FieldSecret {
			return nil, fieldError(key, "the field %q is a secret and belongs in secrets, not in values", key)
		}
	}
	given := make(map[string]bool)
	for _, key := range sortedKeys(secrets) {
		f, ok := fields[key]
		if !ok {
			return nil, fieldError("secrets", `a field in "secrets" is not part of this driver's form`)
		}
		if f.Kind != engine.FieldSecret {
			return nil, fieldError(key, "the field %q is not a secret and belongs in values, not in secrets", key)
		}
		given[key] = secrets[key]
	}

	// What a field holds: the value given, or else the value an untouched
	// field has, as the screen would show it.
	current := func(key string) string {
		if v, ok := values[key]; ok {
			return v
		}
		return fields[key].Default
	}
	shown := func(f engine.Field) bool {
		if f.ShownWhen == nil {
			return true
		}
		v := current(f.ShownWhen.Key)
		for _, want := range f.ShownWhen.Values {
			if v == want {
				return true
			}
		}
		return false
	}

	for _, f := range d.ConnectionForm() {
		raw := current(f.Key)
		v := strings.TrimSpace(raw)
		if f.Kind == engine.FieldSecret {
			// Sent as "" it is not given, and not kept either, whatever keep
			// says: "" clears a stored secret.
			_, sent := secrets[f.Key]
			kept := !sent && keep != nil && keep(f.Key)
			if f.Required && shown(f) && !given[f.Key] && !kept {
				return nil, fieldError(f.Key, "the field %q is required", f.Key)
			}
			continue
		}
		if v == "" {
			if f.Required && shown(f) {
				return nil, fieldError(f.Key, "the field %q is required", f.Key)
			}
			continue
		}
		switch f.Kind {
		case engine.FieldChoice:
			found := false
			for _, c := range f.Choices {
				found = found || c.Value == raw
			}
			if !found {
				return nil, fieldError(f.Key, "the field %q holds a value that is not one of its choices", f.Key)
			}
		case engine.FieldNumber:
			if !number.MatchString(v) {
				return nil, fieldError(f.Key, "the field %q is not a number", f.Key)
			}
		case engine.FieldToggle:
			if v != "true" && v != "false" {
				return nil, fieldError(f.Key, `the field %q must be "true" or "false"`, f.Key)
			}
		}
	}
	return d, nil
}

// SecretKeys returns the keys of a driver's secret fields.
func SecretKeys(d engine.Driver) map[string]bool {
	keys := make(map[string]bool)
	for _, f := range d.ConnectionForm() {
		if f.Kind == engine.FieldSecret {
			keys[f.Key] = true
		}
	}
	return keys
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
