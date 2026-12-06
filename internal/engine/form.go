package engine

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Text is the key of a product text. Every key has an English and a Turkish
// entry; a driver ships the entries for its own keys, which start with the
// driver's identifier and a dot.
type Text string

// Field is one input a driver asks the core to draw: on the connection screen
// now, and later wherever a driver brings options of its own. The core knows
// how to draw each FieldKind and nothing about what a field means.
type Field struct {
	// Key names the value in Target.Values, or in Secrets for a FieldSecret.
	Key  string
	Kind FieldKind
	// Label is the field's name on the screen; Help is an optional sentence
	// under it.
	Label Text
	Help  Text
	// Required: the form cannot be saved with the field empty.
	Required bool
	// Default is the value an untouched field has.
	Default string
	// Choices are the options of a FieldChoice.
	Choices []Choice
	// ShownWhen, if set, shows the field only while another field has one of
	// the given values (a socket path only for a socket connection).
	ShownWhen *When
	// Database marks the field whose value names the database the
	// connection is made to (its default when empty): a sign-in bound to a
	// list of databases (OpenOptions.Databases) must list it. At most one
	// field of a form, a text field.
	Database bool
}

// FieldKind is how a field is drawn.
type FieldKind int

const (
	FieldText FieldKind = iota + 1
	FieldNumber
	// FieldSecret is typed hidden, travels in Secrets and is never shown
	// again.
	FieldSecret
	FieldChoice
	FieldToggle
	// FieldPath is a path on the machine the tool runs on.
	FieldPath
)

// Choice is one option of a FieldChoice.
type Choice struct {
	Value string
	Label Text
}

// When is the condition of Field.ShownWhen.
type When struct {
	Key    string
	Values []string
}

var fieldKey = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func checkForm(driver string, fields []Field) error {
	keys := make(map[string]FieldKind, len(fields))
	databaseKey := ""
	for _, f := range fields {
		if !fieldKey.MatchString(f.Key) {
			return fmt.Errorf("driver %q has a form field with the malformed key %q", driver, f.Key)
		}
		if _, twice := keys[f.Key]; twice {
			return fmt.Errorf("driver %q has the form field %q twice", driver, f.Key)
		}
		if f.Kind < FieldText || f.Kind > FieldPath {
			return fmt.Errorf("driver %q has the form field %q of an unknown kind", driver, f.Key)
		}
		if f.Label == "" {
			return fmt.Errorf("driver %q has the form field %q without a label", driver, f.Key)
		}
		if f.Kind == FieldChoice && len(f.Choices) == 0 {
			return fmt.Errorf("driver %q has the choice field %q without choices", driver, f.Key)
		}
		if f.Kind == FieldSecret && f.Default != "" {
			return fmt.Errorf("driver %q gives the secret field %q a default value", driver, f.Key)
		}
		if f.Database {
			if f.Kind != FieldText {
				return fmt.Errorf("driver %q marks the field %q, which is not a text field, as the database's", driver, f.Key)
			}
			if databaseKey != "" {
				return fmt.Errorf("driver %q marks two fields as the database's", driver)
			}
			databaseKey = f.Key
		}
		keys[f.Key] = f.Kind
	}
	for _, f := range fields {
		if f.ShownWhen == nil {
			continue
		}
		kind, ok := keys[f.ShownWhen.Key]
		if !ok || f.ShownWhen.Key == f.Key {
			return fmt.Errorf("driver %q shows the form field %q by a field that does not exist", driver, f.Key)
		}
		if kind == FieldSecret {
			return fmt.Errorf("driver %q shows the form field %q by the value of a secret", driver, f.Key)
		}
	}
	return nil
}

// Secret is a password or key. It exists so that a secret cannot reach a log, an
// error or a stored record by accident: printing it, formatting it with any
// verb, or encoding it as JSON or text yields a fixed mark or a refusal. Only
// Reveal returns the value.
type Secret struct {
	// The value is held behind a pointer on purpose. The fmt package cannot
	// call the methods below on a Secret that sits in an unexported field of
	// another struct; it prints such a field by reflection instead. Behind a
	// pointer that prints an address, never the value.
	value *string
}

// NewSecret wraps a secret value.
func NewSecret(value string) Secret { return Secret{value: &value} }

// Reveal returns the secret itself. Call it only where the value is handed to
// the engine's sign-in.
func (s Secret) Reveal() string {
	if s.value == nil {
		return ""
	}
	return *s.value
}

// Empty reports whether no value was given.
func (s Secret) Empty() bool { return s.value == nil || *s.value == "" }

const secretMark = "[secret]"

// String implements fmt.Stringer.
func (Secret) String() string { return secretMark }

// GoString implements fmt.GoStringer, so that %#v shows the mark too.
func (Secret) GoString() string { return secretMark }

// Format implements fmt.Formatter, so that no verb reaches the value.
func (Secret) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(secretMark)) }

var errSecretEncoded = errors.New("a secret is never encoded")

// MarshalJSON refuses: a secret is not written into a record or a reply.
func (Secret) MarshalJSON() ([]byte, error) { return nil, errSecretEncoded }

// MarshalText refuses, for the encoders that use it.
func (Secret) MarshalText() ([]byte, error) { return nil, errSecretEncoded }

// Secrets holds the values of a form's secret fields, by Field.Key.
type Secrets map[string]Secret

// DatabaseOf returns the database a target's values name through the form's
// database field (Field.Database), its default when the value is empty, and
// whether the form has such a field. "" with true: the form has the field and
// neither a value nor a default names a database.
func DatabaseOf(fields []Field, values map[string]string) (string, bool) {
	for _, f := range fields {
		if f.Database {
			if v := strings.TrimSpace(values[f.Key]); v != "" {
				return v, true
			}
			return f.Default, true
		}
	}
	return "", false
}
