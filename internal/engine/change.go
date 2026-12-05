package engine

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Changes of rows go through plan, show, run (docs/DRIVER-MODEL.md, "Changes:
// plan, show, run").
//
//  1. Plan. The core describes a change in the contract's terms
//     (ChangeRequest) and hands it to Session.Plan. The driver describes the
//     relation, holds the request to what the description says may be changed
//     (CheckChange), and answers a Change whose Plan is what the person is
//     shown: the exact statements with their placeholders, their parameters
//     beside them (never pasted into the text), whether the plan is
//     all-or-nothing, each statement's effect, the notes the driver must say
//     before it runs, and the caution, where one applies.
//  2. Run. The core keeps the Change, and runs it by its identity once the
//     person says so: the browser never sends SQL back. Change.Run sends
//     exactly the texts of Plan().Statements, with exactly their parameters,
//     and runs at most once.
//
// A row is named by the relation's key as Describe gives it (Relation.Key):
// the values the page read of the key's columns, whole. A change of one row,
// and a delete of one or several, that does not act on exactly the rows it
// names is rolled back and answered with CodeRowChanged. To see a row changed
// elsewhere, the statement's condition names the key and, for every column
// the change sets, the value the page read of it (RowRef).

// ChangeKind is what a change does.
type ChangeKind int

const (
	// ChangeInsert adds one row.
	ChangeInsert ChangeKind = iota + 1
	// ChangeUpdate changes one row.
	ChangeUpdate
	// ChangeDelete removes one row or several, at most MaxChangeRows.
	ChangeDelete
)

// MaxChangeRows is the most rows one delete may name: one plan, one
// statement, at most this many rows.
const MaxChangeRows = 100

// Input is what a change gives one column. Exactly one of three is meant:
// Null (the column becomes NULL), Default (an insert leaves the column to the
// engine: its default, its identity or computed value, or NULL where it has
// none), or Text (the value written as text, in the form the grid reads it:
// the engine's own text of a value of the column's type). NULL, the empty text
// and DEFAULT are three different inputs: Text "" with Null and Default false
// is the empty text.
//
// For a column of ClassBinary the text is the bytes written in hexadecimal,
// two digits a byte, in either case, and nothing else (the grid reads no
// text of bytes, only their length). The driver hands the bytes to the
// engine as bytes.
//
// A value always travels to the engine as a parameter of the statement, never
// as part of its text, and the engine reads it as a value of the column's type
// on its own side; each driver says how.
type Input struct {
	Column  string
	Null    bool
	Default bool
	Text    string
}

// RowRef names one row as the page read it: the values of its columns by
// name, as Read gave them (Value), at least every column of the relation's
// key, each whole (not NULL, not cut, not binary), and for a change every
// column the change sets. A value given for a column is compared with the row
// as it is when the change runs: a whole value by its text, as the engine
// writes it, a cut value by its beginning and its length, a value of bytes by
// its length, NULL by being NULL. Each driver says how, and a plan with a
// value that cannot be compared whole says so in a note.
type RowRef struct {
	Values map[string]Value
}

// ChangeRequest describes a change of rows (Session.Plan).
type ChangeRequest struct {
	Relation Ref
	Kind     ChangeKind
	// Rows names the rows: none for an insert, one for a change, one to
	// MaxChangeRows for a delete, each a different key.
	Rows []RowRef
	// Set gives the columns an insert or a change sets, each column at
	// most once: for an insert, columns left out take their default; a
	// change sets at least one column and takes no Default; a delete sets
	// none.
	Set []Input
	// Acknowledged is the Token of the caution that holds a change of the
	// relation (Plan.Caution), or "". A plan the caution holds is refused with
	// CodeCaution, the caution in the error, until the request carries its
	// present token.
	Acknowledged string
	// Limits bound the run: its time (Timeout) and the cells of the row it
	// answers (MaxCellBytes), as a read's are.
	Limits Limits
}

// ParamRole says what a parameter of a planned statement is, for the screen
// that shows it.
type ParamRole string

const (
	// RoleValue is a value the change gives a column.
	RoleValue ParamRole = "value"
	// RoleKey is the value the page read of a column of the key, which names
	// the row.
	RoleKey ParamRole = "key"
	// RoleRead is the value the page read of a column, compared whole.
	RoleRead ParamRole = "read"
	// RoleReadStart is the beginning of a value the page read cut, and
	// RoleReadLength the length in bytes of a value read cut or of bytes,
	// compared instead of the whole value.
	RoleReadStart  ParamRole = "read_start"
	RoleReadLength ParamRole = "read_length"
)

// Param is one parameter of a planned statement, in the order of the
// statement's placeholders.
type Param struct {
	// Column is the column the parameter is given to or compared with.
	Column string
	Role   ParamRole
	// Null says the parameter is NULL; Text is otherwise the value sent, as
	// text (for bytes, the hexadecimal form of Input).
	Null bool
	Text string
}

// PlannedStatement is one statement of a plan.
type PlannedStatement struct {
	// Text is exactly what is sent to the engine, with the engine's own
	// placeholders.
	Text string
	// Params are the values of the placeholders, in order.
	Params []Param
	// Effect is what the statement does: EffectWrite for an insert and a
	// change, EffectDestructive for a delete (the window that shows the plan
	// is then the tool's confirmation), EffectRead for a statement that only
	// reads or locks the row.
	Effect Effect
}

// Plan is what a change will run, as the person is shown it.
type Plan struct {
	Relation Ref
	Kind     ChangeKind
	// Rows is how many rows the plan acts on: 1, or the number of rows a
	// delete names.
	Rows int
	// Statements run in this order, in one transaction where AllOrNothing.
	Statements []PlannedStatement
	// AllOrNothing says that the plan runs in one transaction and either
	// every statement takes effect or none: the engine can roll the change
	// back. Where it is false, Notes says what is left after a failure.
	AllOrNothing bool
	// Notes are texts the driver ships (Driver.Texts), each said before the
	// plan runs: a table that cannot roll back, triggers that will run, a
	// value that can be compared only in part.
	Notes []Text
	// Caution is the caution that holds a change of the relation, which the
	// request acknowledged; nil where none applies.
	Caution *Caution
}

// Change is a planned change, held by the core until it runs.
type Change interface {
	// Plan is what Run will send. It does not change.
	Plan() Plan
	// Run sends Plan().Statements, exactly, with their parameters, under the
	// request's limits: each statement under the engine's own lock limit
	// (StructureLockWait at most; CodeLocked) and time limit (CodeTimeLimit).
	// Where a caution may apply it is computed again, under the change's own
	// lock where the engine has one, and the run is refused with CodeCaution
	// unless it is the plan's. A change or delete that does not act on
	// exactly the rows it names, and an insert that does not insert exactly
	// one row, is rolled back: CodeRowChanged for a change or a delete. Run
	// runs at most once: a second call answers CodeNotFound and sends
	// nothing.
	Run(ctx context.Context) (ChangeResult, error)
}

// ChangeResult is what a change did.
type ChangeResult struct {
	// Columns and Row are the row as it is after an insert or a change, read
	// in the same transaction and bounded as a read's cells are
	// (Limits.MaxCellBytes): every column of the relation, in its order. Row
	// is nil after a delete, and where the row could not be read back.
	Columns []Column
	Row     []Value
	// Deleted is the number of rows a delete removed.
	Deleted int64
}

// Editing says whether the rows of a relation can be changed one by one
// (Session.Plan), as Describe gives it where the session offers DataChange.
type Editing struct {
	Insert, Update, Delete bool
	// Reason is a text the driver ships that says why rows cannot be
	// inserted, changed or deleted, set where any of the three is false.
	Reason Text
	// Notes are texts the driver ships that every plan of a change of the
	// relation carries as well (Plan.Notes).
	Notes []Text
}

// Settable says what a change may give a column, as Describe gives it where
// the session offers DataChange.
type Settable struct {
	// Insert and Update say that an insert, or a change, may give the column
	// a value of its own (Null, or Text where Text is true). A generated
	// column takes neither; an insert may always leave a column to the engine
	// (Input.Default).
	Insert, Update bool
	// Text says that a value written as text is taken (Input.Text); where it
	// is false, only NULL and DEFAULT are.
	Text bool
}

// InputError refuses a change request that does not fit the relation as
// described, before anything is sent to the engine. Field is the request's
// field ("kind", "rows", "set"), Index the place in that list, from 0, or -1.
// Its message is written by this package and never repeats what the request
// sent.
type InputError struct {
	Field   string
	Index   int
	Message string
}

func (e *InputError) Error() string {
	if e.Index >= 0 {
		return e.Field + "[" + strconv.Itoa(e.Index) + "]: " + e.Message
	}
	return e.Field + ": " + e.Message
}

func inputError(field string, index int, format string, args ...any) error {
	return &InputError{Field: field, Index: index, Message: fmt.Sprintf(format, args...)}
}

// errNotEditable refuses a change the relation's description does not allow.
func errNotEditable(what string) error {
	return &Error{Code: CodeNotSupported, Position: -1,
		Message: "rows of this relation are not " + what + " by the tool; its description says why"}
}

// DecodeHex reads the text of an Input for a column of bytes.
func DecodeHex(text string) ([]byte, bool) {
	if len(text)%2 != 0 {
		return nil, false
	}
	out := make([]byte, len(text)/2)
	for i := 0; i < len(text); i += 2 {
		hi, ok1 := hexDigit(text[i])
		lo, ok2 := hexDigit(text[i+1])
		if !ok1 || !ok2 {
			return nil, false
		}
		out[i/2] = hi<<4 | lo
	}
	return out, true
}

func hexDigit(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

// CheckChange holds a request to the relation as described: the kind the
// description allows (Relation.Edit), each column known and settable as its
// Settable says, the rows as many as the kind takes, each naming the whole
// key, a change naming the value read of every column it sets, no two rows of
// a delete with the same key, every value well formed. A driver calls it with
// the description it made for the plan, in the plan's own transaction. It
// returns an *InputError, or an *Error with CodeNotSupported where the
// relation does not take the kind of change.
func CheckChange(rel Relation, req ChangeRequest) error {
	byName := make(map[string]Column, len(rel.Columns))
	for _, c := range rel.Columns {
		byName[c.Name] = c
	}
	switch req.Kind {
	case ChangeInsert:
		if !rel.Edit.Insert {
			return errNotEditable("inserted")
		}
		if len(req.Rows) != 0 {
			return inputError("rows", -1, "an insert names no row")
		}
	case ChangeUpdate:
		if !rel.Edit.Update {
			return errNotEditable("changed")
		}
		if len(req.Rows) != 1 {
			return inputError("rows", -1, "a change names exactly one row")
		}
		if len(req.Set) == 0 {
			return inputError("set", -1, "a change sets at least one column")
		}
	case ChangeDelete:
		if !rel.Edit.Delete {
			return errNotEditable("deleted")
		}
		if len(req.Rows) == 0 || len(req.Rows) > MaxChangeRows {
			return inputError("rows", -1, "a delete names 1 to %d rows", MaxChangeRows)
		}
		if len(req.Set) != 0 {
			return inputError("set", -1, "a delete sets no column")
		}
	default:
		return inputError("kind", -1, "the kind of change is not insert, update or delete")
	}
	if len(rel.Key) == 0 && req.Kind != ChangeInsert {
		return errNotEditable("changed")
	}

	set := make(map[string]bool, len(req.Set))
	for i, in := range req.Set {
		c, ok := byName[in.Column]
		switch {
		case !ok:
			return inputError("set", i, "names no column of the relation")
		case set[in.Column]:
			return inputError("set", i, "names a column set before")
		case in.Null && in.Default, (in.Null || in.Default) && in.Text != "":
			return inputError("set", i, "gives more than one of NULL, DEFAULT and a text")
		case in.Default && req.Kind != ChangeInsert:
			return inputError("set", i, "gives DEFAULT, which only an insert takes")
		case in.Default:
		case req.Kind == ChangeInsert && !c.Settable.Insert, req.Kind == ChangeUpdate && !c.Settable.Update:
			return inputError("set", i, "sets a column the engine gives its value itself, or that this change may not set")
		case !in.Null && !c.Settable.Text:
			return inputError("set", i, "gives a text to a column whose type the tool does not edit as text; only NULL or DEFAULT")
		case !in.Null && c.Class == ClassBinary:
			if _, ok := DecodeHex(in.Text); !ok {
				return inputError("set", i, "gives bytes that are not written as pairs of hexadecimal digits")
			}
		case !in.Null && !utf8.ValidString(in.Text):
			return inputError("set", i, "gives a text that is not UTF-8")
		}
		set[in.Column] = true
	}

	keys := make(map[string]int, len(req.Rows))
	for i, r := range req.Rows {
		for name, v := range r.Values {
			c, ok := byName[name]
			if !ok {
				return inputError("rows", i, "gives a value of no column of the relation")
			}
			switch {
			case !v.Null && c.Class == ClassBinary && !v.Binary:
				return inputError("rows", i, "gives a text for a column of bytes, which a read gives only the length of")
			case v.Null && (v.Text != "" || v.Binary || v.Truncated || v.Size != 0):
				return inputError("rows", i, "gives a value that is NULL and holds something")
			case v.Binary && (v.Text != "" || v.Truncated):
				return inputError("rows", i, "gives a value of bytes that holds a text")
			case !v.Null && v.Size < int64(len(v.Text)):
				return inputError("rows", i, "gives a value shorter than its text")
			case v.Truncated && v.Text == "":
				return inputError("rows", i, "gives a value read cut without its beginning")
			case !utf8.ValidString(v.Text):
				return inputError("rows", i, "gives a text that is not UTF-8")
			}
		}
		var key strings.Builder
		for _, k := range rel.Key {
			v, ok := r.Values[k]
			if !ok || v.Null || v.Binary || v.Truncated {
				return inputError("rows", i, "does not give the whole value of every column of the key")
			}
			key.WriteString(strconv.Itoa(len(v.Text)))
			key.WriteByte(':')
			key.WriteString(v.Text)
		}
		if j, seen := keys[key.String()]; seen {
			return inputError("rows", i, "names the same row as rows[%d]", j)
		}
		keys[key.String()] = i
		for name := range set {
			if _, ok := r.Values[name]; !ok {
				return inputError("rows", i, "does not give the value read of every column the change sets")
			}
		}
	}
	return nil
}

// CheckPlan reports how a plan breaks the contract: a kind or a number of rows
// other than the request's, no statement, a statement without text, a note or
// a caution's reason that is not a text the driver ships, a parameter of no
// known role.
func CheckPlan(d Driver, req ChangeRequest, p Plan) error {
	if p.Kind != req.Kind {
		return fmt.Errorf("the plan is of kind %d, the request of %d", p.Kind, req.Kind)
	}
	want := len(req.Rows)
	if req.Kind == ChangeInsert {
		want = 1
	}
	if p.Rows != want {
		return fmt.Errorf("the plan acts on %d rows, the request names %d", p.Rows, want)
	}
	if len(p.Statements) == 0 {
		return fmt.Errorf("the plan has no statement")
	}
	texts := shippedKeys(d)
	id := d.Info().ID
	for _, n := range p.Notes {
		if !strings.HasPrefix(string(n), id+".") || !texts[n] {
			return fmt.Errorf("the note %q is not a text the driver ships", n)
		}
	}
	if err := CheckCaution(d, p.Caution); err != nil {
		return err
	}
	roles := map[ParamRole]bool{RoleValue: true, RoleKey: true, RoleRead: true, RoleReadStart: true, RoleReadLength: true}
	for i, st := range p.Statements {
		if strings.TrimSpace(st.Text) == "" {
			return fmt.Errorf("statement %d has no text", i)
		}
		for j, prm := range st.Params {
			if !roles[prm.Role] {
				return fmt.Errorf("statement %d, parameter %d has the role %q", i, j, prm.Role)
			}
			if prm.Null && prm.Text != "" {
				return fmt.Errorf("statement %d, parameter %d is NULL and holds a text", i, j)
			}
		}
	}
	return nil
}

// CheckEditing reports how a relation's Editing breaks the contract: a reason
// missing where a kind of change is not offered, or a reason or a note that is
// not a text the driver ships.
func CheckEditing(d Driver, e Editing) error {
	texts := shippedKeys(d)
	id := d.Info().ID
	shipped := func(t Text) bool { return strings.HasPrefix(string(t), id+".") && texts[t] }
	if (!e.Insert || !e.Update || !e.Delete) && !shipped(e.Reason) {
		return fmt.Errorf("the relation is not wholly editable and its reason %q is not a text the driver ships", e.Reason)
	}
	if e.Insert && e.Update && e.Delete && e.Reason != "" {
		return fmt.Errorf("the relation is wholly editable and gives the reason %q", e.Reason)
	}
	for _, n := range e.Notes {
		if !shipped(n) {
			return fmt.Errorf("the note %q is not a text the driver ships", n)
		}
	}
	return nil
}
