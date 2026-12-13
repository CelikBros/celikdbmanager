package transfer

import (
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// MaxOptions bounds the options a request may carry.
const MaxOptions = 32

// CheckOptions checks a request's engine options against the driver's form
// (engine.TransferForms) and returns them complete: every field of the form
// with its value, a field left out with its Default (a toggle's default is
// "false" when the form gives none). A key that is not a field of the form is
// refused without being repeated; a choice must be one of its choices, a
// toggle "true" or "false". A form shown only for some values of another
// field takes part as every field does: no option reaches a command line
// unless the driver's form names it. field is the name of the request's
// options for the errors ("options").
func CheckOptions(form []engine.Field, opts map[string]string, field string) (map[string]string, error) {
	if len(opts) > MaxOptions {
		return nil, &work.FieldError{Field: field, Message: "too many options"}
	}
	byKey := make(map[string]engine.Field, len(form))
	for _, f := range form {
		byKey[f.Key] = f
	}
	keys := make([]string, 0, len(opts))
	for k := range opts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, ok := byKey[k]; !ok {
			return nil, &work.FieldError{Field: field, Message: "an option is not one this connection's engine takes"}
		}
	}
	out := make(map[string]string, len(form))
	for _, f := range form {
		v, given := opts[f.Key]
		if !given {
			v = f.Default
			if v == "" && f.Kind == engine.FieldToggle {
				v = "false"
			}
		}
		switch f.Kind {
		case engine.FieldToggle:
			if v != "true" && v != "false" {
				return nil, &work.FieldError{Field: field + "." + f.Key, Message: "the option " + f.Key + " must be true or false"}
			}
		case engine.FieldChoice:
			ok := false
			for _, c := range f.Choices {
				ok = ok || c.Value == v
			}
			if !ok {
				return nil, &work.FieldError{Field: field + "." + f.Key, Message: "the option " + f.Key + " must be one of its choices"}
			}
		default:
			// Register refuses such a form (engine.TransferForms).
			return nil, &work.FieldError{Field: field + "." + f.Key, Message: "the option " + f.Key + " is not one this tool sends"}
		}
		out[f.Key] = v
	}
	return out, nil
}

// Forms returns a driver's export and import forms; none where the driver has
// no choices of its own.
func Forms(d engine.Driver) (export, imp []engine.Field) {
	if f, ok := d.(engine.TransferForms); ok {
		return f.ExportForm(), f.ImportForm()
	}
	return nil, nil
}

// The bounds of a request's names.
const (
	// MaxTables bounds the tables one export names.
	MaxTables = 1000
	// MaxName bounds a container's or a table's name, in bytes: past what
	// any engine allows.
	MaxName = 1024
)

// checkName refuses a name that no engine has: empty, longer than MaxName,
// not UTF-8, or holding a NUL byte (which no command line can carry).
func checkName(name, field string) error {
	if name == "" || len(name) > MaxName || !utf8.ValidString(name) || strings.ContainsRune(name, 0) {
		return &work.FieldError{Field: field, Message: "the field \"" + field + "\" holds a name no database has"}
	}
	return nil
}

// checkDatabase refuses a database path that is not one of the first level of
// the driver's hierarchy (none where it has no levels).
func checkDatabase(d engine.Driver, db engine.Path) error {
	want := min(1, len(d.Hierarchy()))
	if len(db) != want {
		return &work.FieldError{Field: "path", Message: "the field \"path\" must name one database"}
	}
	for _, n := range db {
		if err := checkName(n, "path"); err != nil {
			return err
		}
	}
	return nil
}

// CheckExport checks an export request against the connection's driver: the
// database, the tables (each a table of that database at the deepest level of
// the hierarchy, named once), what it holds, and the options (see
// CheckOptions). It returns the request with its options complete.
func CheckExport(d engine.Driver, req engine.ExportRequest) (engine.ExportRequest, error) {
	if err := checkDatabase(d, req.Database); err != nil {
		return req, err
	}
	if len(req.Tables) > MaxTables {
		return req, &work.FieldError{Field: "tables", Message: "an export names at most " + strconv.Itoa(MaxTables) + " tables"}
	}
	depth := len(d.Hierarchy())
	seen := make(map[string]bool, len(req.Tables))
	for _, t := range req.Tables {
		if t.Kind != engine.KindTable || len(t.Path) != depth || !slices.Equal(t.Path[:min(len(req.Database), len(t.Path))], req.Database) {
			return req, &work.FieldError{Field: "tables", Message: "the field \"tables\" must name tables of the database exported"}
		}
		for _, n := range append(append([]string{}, t.Path...), t.Name) {
			if err := checkName(n, "tables"); err != nil {
				return req, err
			}
		}
		key := strings.Join(append(append([]string{}, t.Path...), t.Name), "\x00")
		if seen[key] {
			return req, &work.FieldError{Field: "tables", Message: "the field \"tables\" names a table twice"}
		}
		seen[key] = true
	}
	switch req.Content {
	case engine.ContentBoth, engine.ContentStructure, engine.ContentData:
	default:
		return req, &work.FieldError{Field: "content", Message: "the field \"content\" must be both, structure or data"}
	}
	form, _ := Forms(d)
	opts, err := CheckOptions(form, req.Options, "options")
	if err != nil {
		return req, err
	}
	req.Options = opts
	return req, nil
}

// CheckImport checks an import request against the connection's driver: the
// database and the options. It returns the request with its options complete.
func CheckImport(d engine.Driver, req engine.ImportRequest) (engine.ImportRequest, error) {
	if err := checkDatabase(d, req.Database); err != nil {
		return req, err
	}
	_, form := Forms(d)
	opts, err := CheckOptions(form, req.Options, "options")
	if err != nil {
		return req, err
	}
	req.Options = opts
	return req, nil
}
