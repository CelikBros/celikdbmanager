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
}

func (e *FieldError) Error() string { return e.Message }

func fieldError(field, format string, args ...any) *FieldError {
	return &FieldError{Field: field, Message: fmt.Sprintf(format, args...)}
}

var number = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)

// fieldKey is the shape of a field key: plain lower-case letters and "_", the
// same shape the API's JSON decoding names in its own errors.
var fieldKey = regexp.MustCompile(`^[a-z_]{1,40}$`)

// keyError refuses a key the request sent under values or secrets. The key is
// named only when it has the shape of a field key: anything else may be a
// password pasted into the wrong place, and is never repeated.
func keyError(where, key, named, unnamed string) *FieldError {
	if fieldKey.MatchString(key) {
		return &FieldError{Field: key, Message: fmt.Sprintf(named, key)}
	}
	return &FieldError{Field: where, Message: unnamed}
}

// CheckConnection checks a connection's values and secrets against the
// connection form of its driver, the same form the screens draw:
//
//   - the driver must be registered;
//   - every key of values must be a field of the form that is not a secret,
//     every key of secrets a field that is;
//   - a required field that the form shows, by its own ShownWhen, must not be
//     empty;
//   - a choice must be one of its choices, a number a number, a toggle "true"
//     or "false".
//
// secrets holds the keys of the secrets the request carries; their values are
// not looked at here. With keep, a required secret counts as given (an edit
// that leaves a stored password in place).
func CheckConnection(reg *engine.Registry, driverID string, values map[string]string, secrets []string, keep func(key string) bool) (engine.Driver, error) {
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
			return nil, keyError("values", key, "the field %q is not part of this driver's form",
				`a field in "values" is not part of this driver's form`)
		}
		if f.Kind == engine.FieldSecret {
			return nil, keyError("values", key, "the field %q is a secret and belongs in secrets, not in values",
				`a field in "values" is a secret and belongs in secrets`)
		}
	}
	given := make(map[string]bool)
	sort.Strings(secrets)
	for _, key := range secrets {
		f, ok := fields[key]
		if !ok {
			return nil, keyError("secrets", key, "the field %q is not part of this driver's form",
				`a field in "secrets" is not part of this driver's form`)
		}
		if f.Kind != engine.FieldSecret {
			return nil, keyError("secrets", key, "the field %q is not a secret and belongs in values, not in secrets",
				`a field in "secrets" is not a secret and belongs in values`)
		}
		given[key] = true
	}

	// What a field controlling ShownWhen holds: the value given, or else the
	// value an untouched field has, as the screen would show it.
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
		v := strings.TrimSpace(values[f.Key])
		if f.Kind == engine.FieldSecret {
			if f.Required && shown(f) && !given[f.Key] && (keep == nil || !keep(f.Key)) {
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
				found = found || c.Value == values[f.Key]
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
