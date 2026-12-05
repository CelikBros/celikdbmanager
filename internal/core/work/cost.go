package work

import (
	"unicode/utf8"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// What one piece of an answer counts against a byte budget. Every answer whose
// size the engine or the data decide (a run, a read page, a listing, a
// description, the activity list) is bounded this way: each piece is counted
// before it is taken in, and what does not fit is not taken.
//
// The counts are what the API's JSON writes for the piece, rounded up: every
// text as the API escapes it (escapedLen) and its quotes, and a fixed cost for
// the keys, punctuation and numbers around it. So an answer is never larger
// than its budget plus the fixed part around the whole answer.

// The fixed costs. Each is at least the JSON that the API writes around the
// piece's texts, measured on the longest values it can hold (a 20-digit
// number, the longest class or effect name).
const (
	// cellOverhead: {"null":false,"text":"","binary":false,"size":-9223372036854775808,"truncated":false},
	cellOverhead = 96
	// rowOverhead: the brackets and comma of one row.
	rowOverhead = 4
	// columnOverhead: {"name":"","type":"","class":"datetime_zone","nullable":false,
	// "default":null,"generated":false,"choices":[],"comment":"","type_cut":false,
	// "default_cut":false,"comment_cut":false,"choices_cut":false,"filters":["eq",
	// "ne","lt","le","gt","ge","contains","starts_with","is_null","is_not_null"],
	// "sortable":false,"identity":"by_default","expression":null,
	// "expression_cut":false,"stored":false,"collation":"","charset":"",
	// "keys":[],"keys_cut":false,"settable":{"insert":false,"update":false,
	// "text":false}}, (499 bytes)
	columnOverhead = 512
	// keyOverhead: one key of a column, its texts aside:
	// {"kind":"primary","constraint":"","target":{"path":[],"kind":"","name":""},
	// "target_column":""}, (89 bytes)
	keyOverhead = 96
	// sectionCellOverhead: one cell of a section, its key and texts aside,
	// with every field written: "":{"null":true,"text":"","cut":true,
	// "flag":true,"names":[],"names_cut":true,"ref":{"path":[],"kind":"",
	// "name":""}}, (108 bytes)
	sectionCellOverhead = 112
	// sectionRowOverhead: {"key":"","cells":{}}, (22 bytes)
	sectionRowOverhead = 24
	// resultOverhead: one result of a statement without columns, rows or
	// messages: {"columns":null,"rows":[],"more":false,"affected":-9223372036854775808,"messages":[]},
	resultOverhead = 128
	// statementOverhead: one statement's entry in a run's answer, its text
	// aside: {"statement":{"text":"","offset":-9223372036854775808,"effect":"destructive"},"sets":[],"error":null},
	statementOverhead = 160
	// runOverhead: the rest of a run's answer, its one statement error
	// included (whose engine message is bounded by EngineMessageBytes).
	// (A statement's entry in a confirmation answer,
	// {"text":"","offset":-9223372036854775808,"effect":"destructive","index":500},
	// is shorter than statementOverhead, so the same count bounds it.)
	runOverhead = 1024 + EngineMessageBytes
	// targetOverhead: what a confirmation answer writes around the
	// console's target, its connection, opened path and place aside:
	// "target":{"connection":,"opened_path":[],"place":{"path":[],"search":[],"user":""},
	// "place_unknown":"not_now"},"statements_total":500,
	targetOverhead = 192
	// objectOverhead: {"name":"","kind":"","container":false,"comment":"",
	// "comment_cut":false}, (73 bytes)
	objectOverhead = 96
	// activityOverhead: {"id":"","user":"","container":"","statement":"",
	// "statement_cut":false,"since":"2026-12-04T10:00:00.123456789+14:00",
	// "own":false}, (130 bytes)
	activityOverhead = 160
)

// EngineMessageBytes is the longest engine message an answer carries (see
// EngineMessage).
const EngineMessageBytes = 16 << 10

// EngineMessage returns an engine's message as an answer carries it: whole when
// it is at most EngineMessageBytes long, otherwise cut there, at a character's
// start, and ended with "…" so that the cut shows.
func EngineMessage(m string) string {
	if len(m) <= EngineMessageBytes {
		return m
	}
	cut := EngineMessageBytes - len("…")
	for cut > 0 && !utf8.RuneStart(m[cut]) {
		cut--
	}
	return m[:cut] + "…"
}

// escapedLen is the length of s as the API's JSON writes it: every character
// escaped as encoding/json escapes it with HTML escaping on, an invalid byte
// written as the replacement character's escape.
func escapedLen(s string) int {
	n := 0
	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			switch {
			case b == '"' || b == '\\' || b == '\n' || b == '\r' || b == '\t':
				n += 2
			case b < 0x20 || b == '<' || b == '>' || b == '&':
				n += 6
			default:
				n++
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && size == 1) || r == ' ' || r == ' ' {
			n += 6
		} else {
			n += size
		}
		i += size
	}
	return n
}

// TextCost is what one text counts: its escaped length, its quotes and a
// comma.
func TextCost(s string) int { return escapedLen(s) + 3 }

// CellCost is what one value counts.
func CellCost(v engine.Value) int { return cellOverhead + escapedLen(v.Text) }

// RowCost is what one row counts: its cells and its brackets.
func RowCost(row []engine.Value) int {
	n := rowOverhead
	for _, v := range row {
		n += CellCost(v)
	}
	return n
}

// ColumnCost is what the description of one column counts.
func ColumnCost(c engine.Column) int {
	n := columnOverhead + escapedLen(c.Name) + escapedLen(c.Type) + escapedLen(c.Comment) +
		escapedLen(c.Collation) + escapedLen(c.Charset)
	if c.Default != nil {
		n += TextCost(*c.Default)
	}
	if c.Expression != nil {
		n += TextCost(*c.Expression)
	}
	for _, choice := range c.Choices {
		n += TextCost(choice)
	}
	for _, k := range c.Keys {
		n += keyOverhead + escapedLen(k.Constraint) + escapedLen(k.TargetColumn)
		if k.Target != nil {
			n += refCost(*k.Target)
		}
	}
	return n
}

// refCost is what a reference to an object counts, its fixed part aside.
func refCost(r engine.Ref) int {
	return pathCost(r.Path) + escapedLen(string(r.Kind)) + escapedLen(r.Name)
}

// SectionCellCost is what one cell of a section, or a fact's value, counts,
// under its key.
func SectionCellCost(key string, c engine.Cell) int {
	n := sectionCellOverhead + escapedLen(key) + escapedLen(c.Text)
	for _, name := range c.Names {
		n += TextCost(name)
	}
	if c.Ref != nil {
		n += refCost(*c.Ref)
	}
	return n
}

// SectionRowCost is what one row of a section counts.
func SectionRowCost(r engine.SectionRow) int {
	n := sectionRowOverhead + escapedLen(r.Key)
	for key, c := range r.Cells {
		n += SectionCellCost(key, c)
	}
	return n
}

// ColumnsCost is the sum of ColumnCost over columns.
func ColumnsCost(cols []engine.Column) int {
	n := 0
	for _, c := range cols {
		n += ColumnCost(c)
	}
	return n
}

// ObjectCost is what one entry of the tree counts.
func ObjectCost(o engine.Object) int {
	return objectOverhead + escapedLen(o.Ref.Name) + escapedLen(string(o.Ref.Kind)) + escapedLen(o.Comment)
}

// ActivityCost is what one entry of the activity list counts.
func ActivityCost(a engine.Activity) int {
	return activityOverhead + escapedLen(a.ID) + escapedLen(a.User) + escapedLen(a.Container) + escapedLen(a.Statement)
}

// pathCost is what a path counts, written as a list of texts.
func pathCost(p engine.Path) int {
	n := 0
	for _, part := range p {
		n += TextCost(part)
	}
	return n
}

// statementCost is what one statement's entry in a run's answer counts, its
// results aside.
func statementCost(st engine.Statement) int { return statementOverhead + escapedLen(st.Text) }
