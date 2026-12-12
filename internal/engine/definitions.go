package engine

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// The objects whose definition is a text the person writes (views, functions,
// procedures, triggers and the like) are made, replaced, renamed and dropped
// through plan, show, run, as a table's structure is (tables.go;
// docs/DRIVER-MODEL.md, "Changes: plan, show, run"):
//
//  1. The screen asks which kinds a container takes (Definitions.
//     DefinitionKinds: each with the engine's own word, a starting text for a
//     new object, whether a replace runs in place, whether it renames) and
//     for an object's definition as it is now (Definitions.Definition: the
//     whole statement that would make it again, a mark of what was read, and
//     notes on what the text does not hold).
//  2. Plan. The core hands a DefinitionRequest to Definitions.PlanDefinition.
//     For a text the person wrote, the driver reads it with its own lexer and
//     classifier (the console's) before anything of it is sent: it must be
//     exactly one statement the driver reads whole, that makes (or replaces)
//     an object of the kind asked, named as asked, in the container asked;
//     anything else is refused with CodeTextRefused and the place in the text.
//     The driver never rewrites the person's text: the plan's statement is
//     that text byte for byte, with at most the driver's own bounds written
//     in front of it where the engine takes them that way, and a statement
//     the driver needs before it (a drop where the engine does not replace in
//     place) is a statement of the plan of its own, shown with its own
//     effect. For an object that exists, the definition is read again and its
//     mark compared with the request's: a difference answers
//     CodeStructureChanged.
//  3. Run. The core keeps the PlannedDefinition and runs it by its identity:
//     the definition is read again and compared with the plan's mark
//     (CodeStructureChanged), and the plan's statements are sent, each
//     waiting at most StructureLockWait for a lock another session holds
//     (CodeLocked), the whole within the request's Timeout.
//
// The core never writes SQL and never names an engine; it never reads the
// person's text either. No CASCADE is ever added: a drop that others depend
// on is refused by the server, and the refusal is answered as it is.

// DefinitionChange: views, functions, procedures, triggers and the other
// objects whose definition is a text can be made, replaced, renamed and
// dropped (Definitions), each change planned, shown as SQL and run by its
// plan.
const DefinitionChange Feature = "definition.change"

// Bounds of a change of a definition.
const (
	// MaxDefinitionText is the longest text a request holds, and the longest
	// definition the driver hands out for a change, in bytes: half the
	// largest request body the API reads, so that a definition as read fits
	// a request again once written in JSON, unless most of it must be
	// escaped. A longer definition is refused with CodeNotSupported: no
	// definition is cut, so that what was read can be compared whole.
	MaxDefinitionText = 512 << 10
	// MaxDefinitionMark is the longest mark of a definition, in bytes.
	MaxDefinitionMark = 128
	// MaxDefinitionKinds is the most kinds a container takes.
	MaxDefinitionKinds = 32
)

// Definitions is what a session offers for the objects whose definition is a
// text. A session whose Features offer DefinitionChange implements it; the
// core refuses with CodeNotSupported where the feature is not offered.
type Definitions interface {
	// DefinitionKinds lists the kinds the container takes, in the order a
	// screen shows them: only those the connected engine and version have.
	// A container that does not exist answers CodeNotFound.
	DefinitionKinds(ctx context.Context, container Path) ([]DefinitionKind, error)

	// Definition reads an object's definition as it is now, under the bounds
	// of a structure read (StructureLockWait, CodeLocked; StructureTimeout,
	// CodeTimeLimit). An object that does not exist answers CodeNotFound.
	Definition(ctx context.Context, object DefinitionRef) (Definition, error)

	// PlanDefinition plans a change without changing anything. A text that
	// is not what the change asks is refused with CodeTextRefused before any
	// of it is sent; an object no longer as read answers
	// CodeStructureChanged.
	PlanDefinition(ctx context.Context, req DefinitionRequest) (PlannedDefinition, error)
}

// PlannedDefinition is a planned change of a definition, held by the core until
// it runs.
type PlannedDefinition interface {
	// Plan is what Run will send. It does not change.
	Plan() DefinitionPlan
	// Run reads the object again and refuses with CodeStructureChanged when
	// it is no longer what the plan was made from; then it sends exactly
	// Plan().Statements, in order, each waiting at most StructureLockWait for
	// a lock another session holds (CodeLocked) and the whole within the
	// request's Timeout (CodeTimeLimit). Run runs at most once: a second call
	// answers CodeNotFound and sends nothing.
	Run(ctx context.Context) (DefinitionResult, error)
}

// DefinitionKind is one kind of object a container takes.
type DefinitionKind struct {
	// Kind is a shared kind or one of the driver's own.
	Kind Kind
	// Word is the engine's own word for the kind, as its statements write
	// it ("VIEW", "MATERIALIZED VIEW", "FUNCTION").
	Word string
	// Start is a text that makes a new object of the kind in the container,
	// written by the driver in the engine's SQL, for the person to complete.
	Start string
	// Replace reports that the engine replaces an object of the kind in
	// place; where it does not, a replace drops the object first
	// (Definition.InPlace says it of one object).
	Replace bool
	// Rename reports that the engine renames an object of the kind.
	Rename bool
	// OnTable reports that an object of the kind belongs to a table of the
	// container (DefinitionRef.Table).
	OnTable bool
}

// DefinitionRef names an object whose definition is a text.
type DefinitionRef struct {
	// Path is the container.
	Path Path
	Kind Kind
	// Name is the object's name as the tree lists it.
	Name string
	// Table is the table of the container the object belongs to, for a kind
	// that is OnTable; "" otherwise.
	Table string
}

// Definition is an object's definition as it is now.
type Definition struct {
	Object DefinitionRef
	// Text is the whole statement that would make the object again, as the
	// engine writes it, in the form that replaces in place where the engine
	// has one for this object.
	Text string
	// Mark names what was read, for the comparison at plan and at run time.
	// It is opaque, at most MaxDefinitionMark bytes.
	Mark string
	// InPlace reports that a replace of this object runs in place.
	InPlace bool
	// RunsAs is the account whose rights the object's code runs with, as the
	// engine names it, where the object names one (a definer, an owner whose
	// rights the code takes) and the driver reads it with certainty; ""
	// otherwise.
	RunsAs string
	// Notes are texts the driver ships about what the text does not hold
	// (an owner, rights, a comment, a definer) and what a replace does with
	// each.
	Notes []Text
}

// DefinitionOp is what a change of a definition does.
type DefinitionOp string

const (
	// DefinitionMake makes a new object from a text (DefinitionRequest.Text).
	DefinitionMake DefinitionOp = "make"
	// DefinitionReplace replaces the object as read (Mark) with a text.
	DefinitionReplace DefinitionOp = "replace"
	// DefinitionRename gives the object as read a new name (Name), where its
	// kind renames.
	DefinitionRename DefinitionOp = "rename"
	// DefinitionDrop drops the object as read.
	DefinitionDrop DefinitionOp = "drop"
)

// DefinitionOps lists the operations.
func DefinitionOps() []DefinitionOp {
	return []DefinitionOp{DefinitionMake, DefinitionReplace, DefinitionRename, DefinitionDrop}
}

// DefinitionRequest describes one change of a definition.
type DefinitionRequest struct {
	Op DefinitionOp
	// Object names the object as read; for DefinitionMake only its
	// container and kind, Name and Table left "": the text names the object.
	Object DefinitionRef
	// Mark is Definition.Mark as read, for every operation but
	// DefinitionMake.
	Mark string
	// Text is the person's text, for DefinitionMake and DefinitionReplace.
	Text string
	// Name is the new name of DefinitionRename.
	Name string
	// Timeout bounds the run; StructureRunTimeout when zero.
	Timeout time.Duration
}

// DefinitionPlan is what a change of a definition will run, as the person is
// shown it.
type DefinitionPlan struct {
	Op DefinitionOp
	// Object is the object as the request names it; for DefinitionMake, as
	// the text names it.
	Object DefinitionRef
	// Statements run in this order; they carry no parameters.
	Statements []PlannedStatement
	// AllOrNothing says that either every statement takes effect or none.
	// Where it is false, Notes says what is left after a failure.
	AllOrNothing bool
	// Notes are texts the driver ships, each said before the plan runs.
	Notes []Text
	// RunsAs is the account whose rights the object's code will run with,
	// as the engine names it, where the text or the object names one and the
	// driver reads it with certainty; "" otherwise. Where the text names one
	// the driver cannot read with certainty, a note says that the text
	// decides it.
	RunsAs string
}

// DefinitionResult is what a change of a definition did, and what to read
// again.
type DefinitionResult struct {
	// Container is the place in the tree that lists the object.
	Container Path
	// Object names the object as it is after the run; nil after a drop.
	Object *DefinitionRef
	// Warnings are the engine's warnings after a statement ran, which do not
	// undo it, in its own words, bounded as an error's message is.
	Warnings []string
}

// TextRefused refuses a text the person wrote, at a byte offset of it.
func TextRefused(position int, format string, args ...any) error {
	return &Error{Code: CodeTextRefused, Position: position,
		Message: fmt.Sprintf(format, args...) + "; nothing was sent to the server"}
}

// FindKind returns the kind of a list.
func FindKind(kinds []DefinitionKind, kind Kind) (DefinitionKind, bool) {
	i := slices.IndexFunc(kinds, func(k DefinitionKind) bool { return k.Kind == kind })
	if i < 0 {
		return DefinitionKind{}, false
	}
	return kinds[i], true
}

// checkMark refuses a mark that is empty, too long or not printable ASCII.
func checkMark(mark string) string {
	if mark == "" || len(mark) > MaxDefinitionMark {
		return fmt.Sprintf("is not 1 to %d bytes", MaxDefinitionMark)
	}
	for i := 0; i < len(mark); i++ {
		if mark[i] <= ' ' || mark[i] > '~' {
			return "is not one the driver wrote"
		}
	}
	return ""
}

// CheckDefinitionRequest holds a change of a definition to the session's
// features and kinds: an operation of a known kind with the fields it uses and
// no other; a kind the container takes, renamed only where it renames; the
// table given exactly for a kind that belongs to one; names, the mark and the
// text well formed and within their bounds. It returns an *InputError, or an
// *Error with CodeNotSupported for what the session does not offer. The text
// itself is the driver's to read.
func CheckDefinitionRequest(set Set, kinds []DefinitionKind, req DefinitionRequest) error {
	if !set.Has(DefinitionChange) {
		return &Error{Code: CodeNotSupported, Position: -1, Message: "this connection does not change definitions"}
	}
	in := func(field, format string, args ...any) error {
		return &InputError{Field: field, Index: -1, Message: fmt.Sprintf(format, args...)}
	}
	if !slices.Contains(DefinitionOps(), req.Op) {
		return in("op", "is of no known kind")
	}
	for _, p := range req.Object.Path {
		if m := checkName(p); m != "" {
			return in("object", "has a place whose name %s", m)
		}
	}
	kind, ok := FindKind(kinds, req.Object.Kind)
	if !ok {
		return in("object", "is of a kind this container does not take")
	}
	isMake := req.Op == DefinitionMake
	switch {
	case isMake && (req.Object.Name != "" || req.Object.Table != ""):
		return in("object", "names the object to make, which its text names")
	case !isMake:
		if m := checkName(req.Object.Name); m != "" {
			return in("object", "has a name that %s", m)
		}
		if kind.OnTable != (req.Object.Table != "") {
			return in("object", "names a table where the kind belongs to none, or none where it belongs to one")
		}
		if kind.OnTable {
			if m := checkName(req.Object.Table); m != "" {
				return in("object", "has a table whose name %s", m)
			}
		}
	}
	text := req.Op == DefinitionMake || req.Op == DefinitionReplace
	switch {
	case isMake && req.Mark != "":
		return in("mark", "is given for a new object")
	case !isMake:
		if m := checkMark(req.Mark); m != "" {
			return in("mark", "%s", m)
		}
	}
	switch {
	case text && strings.TrimSpace(req.Text) == "":
		return in("text", "is empty")
	case text:
		if m := checkText(req.Text, MaxDefinitionText); m != "" {
			return in("text", "%s", m)
		}
	case req.Text != "":
		return in("text", "is given for an operation that takes none")
	}
	switch {
	case req.Op == DefinitionRename:
		if !kind.Rename {
			return &Error{Code: CodeNotSupported, Position: -1, Message: "the engine does not rename an object of this kind"}
		}
		if m := checkName(req.Name); m != "" {
			return in("name", "gives a new name that %s", m)
		}
		if req.Name == req.Object.Name {
			return in("name", "gives the object the name it has")
		}
	case req.Name != "":
		return in("name", "is given for an operation that takes none")
	}
	return nil
}

// CheckDefinitionKinds reports how a list of kinds breaks the contract: a kind
// that is neither shared nor the driver's own, or listed twice; a kind without
// a word or a starting text; a starting text that is not UTF-8 or passes
// MaxDefinitionText; more than MaxDefinitionKinds.
func CheckDefinitionKinds(d Driver, kinds []DefinitionKind) error {
	if len(kinds) > MaxDefinitionKinds {
		return fmt.Errorf("%d kinds, more than %d", len(kinds), MaxDefinitionKinds)
	}
	own := map[Kind]bool{}
	for _, k := range d.OwnKinds() {
		own[k.Kind] = true
	}
	seen := map[Kind]bool{}
	for _, k := range kinds {
		switch {
		case !k.Kind.IsShared() && !own[k.Kind]:
			return fmt.Errorf("the kind %q is neither shared nor the driver's own", k.Kind)
		case seen[k.Kind]:
			return fmt.Errorf("the kind %q is listed twice", k.Kind)
		case strings.TrimSpace(k.Word) == "" || strings.TrimSpace(k.Start) == "":
			return fmt.Errorf("the kind %q has no word or no starting text", k.Kind)
		case !utf8.ValidString(k.Start) || len(k.Start) > MaxDefinitionText:
			return fmt.Errorf("the starting text of %q is not UTF-8 or longer than %d bytes", k.Kind, MaxDefinitionText)
		}
		seen[k.Kind] = true
	}
	return nil
}

// CheckDefinition reports how a definition breaks the contract: no text, a
// text that is not UTF-8 or passes MaxDefinitionText, a mark that is not one,
// a note that is not a text the driver ships.
func CheckDefinition(d Driver, def Definition) error {
	if strings.TrimSpace(def.Text) == "" || !utf8.ValidString(def.Text) || len(def.Text) > MaxDefinitionText {
		return fmt.Errorf("the definition's text is empty, not UTF-8 or longer than %d bytes", MaxDefinitionText)
	}
	if m := checkMark(def.Mark); m != "" {
		return fmt.Errorf("the mark %s", m)
	}
	return checkNotes(d, def.Notes)
}

func checkNotes(d Driver, notes []Text) error {
	texts := shippedKeys(d)
	id := d.Info().ID
	for _, n := range notes {
		if !strings.HasPrefix(string(n), id+".") || !texts[n] {
			return fmt.Errorf("the note %q is not a text the driver ships", n)
		}
	}
	return nil
}

// CheckDefinitionPlan reports how a plan breaks the contract: no statement, a
// statement without text or with parameters, a note that is not a text the
// driver ships, an operation other than the request's, a plan that is not
// all-or-nothing without a note; a drop whose last statement is not
// destructive; a make or a replace whose last statement does not end in the
// person's text as written, or before which the driver runs a statement that
// neither sets the connection's own state (EffectSession: the schema or
// database unqualified names are taken from) nor, for a replace, drops the
// object (EffectDestructive); a make that drops anything; a statement of the
// text's own with a class more optimistic than the driver's for its kind
// (EffectStructure at least).
func CheckDefinitionPlan(d Driver, req DefinitionRequest, p DefinitionPlan) error {
	if len(p.Statements) == 0 {
		return fmt.Errorf("the plan has no statement")
	}
	if p.Op != req.Op {
		return fmt.Errorf("the plan is of %q, the request of %q", p.Op, req.Op)
	}
	if err := checkNotes(d, p.Notes); err != nil {
		return err
	}
	if !p.AllOrNothing && len(p.Notes) == 0 {
		return fmt.Errorf("the plan is not all-or-nothing and says nothing of what is left after a failure")
	}
	for i, st := range p.Statements {
		if strings.TrimSpace(st.Text) == "" {
			return fmt.Errorf("statement %d has no text", i)
		}
		if len(st.Params) > 0 {
			return fmt.Errorf("statement %d has parameters", i)
		}
	}
	last := p.Statements[len(p.Statements)-1]
	switch req.Op {
	case DefinitionDrop:
		if last.Effect != EffectDestructive {
			return fmt.Errorf("the plan drops something and its statement is not destructive")
		}
	case DefinitionReplace, DefinitionMake:
		if !strings.HasSuffix(last.Text, req.Text) {
			return fmt.Errorf("the plan's last statement does not end in the person's text as it was written")
		}
		if last.Effect == EffectRead || last.Effect == EffectWrite || last.Effect == EffectTransaction || last.Effect == EffectSession {
			return fmt.Errorf("the person's text is classed %d, more optimistic than a change of structure", last.Effect)
		}
		for i, st := range p.Statements[:len(p.Statements)-1] {
			switch {
			case st.Effect == EffectSession:
			case st.Effect == EffectDestructive && req.Op == DefinitionReplace:
			default:
				return fmt.Errorf("statement %d is the driver's own before the text, and neither sets the connection's state nor drops the object", i)
			}
		}
	}
	return nil
}
