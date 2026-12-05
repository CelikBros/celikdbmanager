package engine

import (
	"errors"
	"strings"
	"testing"
)

// editable is a relation whose rows change: a key of two columns, a text
// column, a column of bytes, a generated column, and a column an update may
// not set, which takes only NULL and DEFAULT.
func editable() Relation {
	all := Settable{Insert: true, Update: true, Text: true}
	return Relation{
		Ref:  Ref{Path: Path{"db"}, Kind: KindTable, Name: "t"},
		Key:  []string{"a", "b"},
		Edit: Editing{Insert: true, Update: true, Delete: true},
		Columns: []Column{
			{Name: "a", Class: ClassInteger, Settable: all},
			{Name: "b", Class: ClassText, Settable: all},
			{Name: "t", Class: ClassText, Nullable: true, Settable: all},
			{Name: "bin", Class: ClassBinary, Nullable: true, Settable: all},
			{Name: "gen", Class: ClassInteger, Generated: true},
			{Name: "fixed", Class: ClassOther, Nullable: true, Settable: Settable{Insert: true}},
		},
	}
}

func text(s string) Value { return Value{Text: s, Size: int64(len(s))} }

func key(a, b string) RowRef {
	return RowRef{Values: map[string]Value{"a": text(a), "b": text(b)}}
}

func withValue(r RowRef, column string, v Value) RowRef {
	values := map[string]Value{}
	for k, x := range r.Values {
		values[k] = x
	}
	values[column] = v
	return RowRef{Values: values}
}

// Every rule of CheckChange refuses a request that breaks it, with the field
// and the place, and lets a request that keeps them all through.
func TestCheckChangeHoldsARequestToTheDescription(t *testing.T) {
	rel := editable()
	readT := withValue(key("1", "x"), "t", text("old"))
	many := make([]RowRef, MaxChangeRows+1)
	for i := range many {
		many[i] = key(strings.Repeat("1", i+1), "x")
	}
	cases := []struct {
		name  string
		rel   func(Relation) Relation
		req   ChangeRequest
		field string
		index int
		code  Code
	}{
		{name: "an insert", req: ChangeRequest{Kind: ChangeInsert, Set: []Input{{Column: "a", Text: "1"}, {Column: "gen", Default: true},
			{Column: "t", Null: true}, {Column: "bin", Text: "00Ff"}, {Column: "fixed", Null: true}}}},
		{name: "an insert of defaults only", req: ChangeRequest{Kind: ChangeInsert}},
		{name: "an update", req: ChangeRequest{Kind: ChangeUpdate, Rows: []RowRef{readT}, Set: []Input{{Column: "t", Text: ""}}}},
		{name: "a delete of several", req: ChangeRequest{Kind: ChangeDelete, Rows: []RowRef{key("1", "x"), key("1", "y"), key("2", "x")}}},
		{name: "a delete comparing a cut value and bytes", req: ChangeRequest{Kind: ChangeDelete, Rows: []RowRef{
			withValue(withValue(key("1", "x"), "t", Value{Text: "beg", Size: 10, Truncated: true}), "bin", Value{Binary: true, Size: 3})}}},
		{name: "a kind not known", req: ChangeRequest{Kind: 9}, field: "kind", index: -1},
		{name: "an insert naming a row", req: ChangeRequest{Kind: ChangeInsert, Rows: []RowRef{key("1", "x")}}, field: "rows", index: -1},
		{name: "an update of no row", req: ChangeRequest{Kind: ChangeUpdate, Set: []Input{{Column: "t", Text: "1"}}}, field: "rows", index: -1},
		{name: "an update of two rows", req: ChangeRequest{Kind: ChangeUpdate, Rows: []RowRef{readT, readT},
			Set: []Input{{Column: "t", Text: "1"}}}, field: "rows", index: -1},
		{name: "an update setting nothing", req: ChangeRequest{Kind: ChangeUpdate, Rows: []RowRef{readT}}, field: "set", index: -1},
		{name: "a delete of no row", req: ChangeRequest{Kind: ChangeDelete}, field: "rows", index: -1},
		{name: "a delete of too many rows", req: ChangeRequest{Kind: ChangeDelete, Rows: many}, field: "rows", index: -1},
		{name: "a delete setting a column", req: ChangeRequest{Kind: ChangeDelete, Rows: []RowRef{key("1", "x")},
			Set: []Input{{Column: "t", Null: true}}}, field: "set", index: -1},
		{name: "an unknown column set", req: ChangeRequest{Kind: ChangeInsert, Set: []Input{{Column: "a", Text: "1"}, {Column: "zz", Text: "1"}}},
			field: "set", index: 1},
		{name: "a column set twice", req: ChangeRequest{Kind: ChangeInsert, Set: []Input{{Column: "a", Text: "1"}, {Column: "a", Text: "2"}}},
			field: "set", index: 1},
		{name: "NULL and a text", req: ChangeRequest{Kind: ChangeInsert, Set: []Input{{Column: "t", Null: true, Text: "x"}}}, field: "set", index: 0},
		{name: "NULL and DEFAULT", req: ChangeRequest{Kind: ChangeInsert, Set: []Input{{Column: "t", Null: true, Default: true}}}, field: "set", index: 0},
		{name: "DEFAULT and a text", req: ChangeRequest{Kind: ChangeInsert, Set: []Input{{Column: "t", Default: true, Text: "x"}}}, field: "set", index: 0},
		{name: "DEFAULT in an update", req: ChangeRequest{Kind: ChangeUpdate, Rows: []RowRef{readT}, Set: []Input{{Column: "t", Default: true}}},
			field: "set", index: 0},
		{name: "a generated column given a value", req: ChangeRequest{Kind: ChangeInsert, Set: []Input{{Column: "gen", Text: "1"}}}, field: "set", index: 0},
		{name: "a column an update may not set", req: ChangeRequest{Kind: ChangeUpdate,
			Rows: []RowRef{withValue(key("1", "x"), "fixed", Value{Null: true})}, Set: []Input{{Column: "fixed", Null: true}}}, field: "set", index: 0},
		{name: "a text for a column that takes none", req: ChangeRequest{Kind: ChangeInsert, Set: []Input{{Column: "fixed", Text: "x"}}},
			field: "set", index: 0},
		{name: "bytes not in hexadecimal", req: ChangeRequest{Kind: ChangeInsert, Set: []Input{{Column: "bin", Text: "0g"}}}, field: "set", index: 0},
		{name: "bytes of an odd number of digits", req: ChangeRequest{Kind: ChangeInsert, Set: []Input{{Column: "bin", Text: "abc"}}},
			field: "set", index: 0},
		{name: "a text that is not UTF-8", req: ChangeRequest{Kind: ChangeInsert, Set: []Input{{Column: "t", Text: "\xff"}}}, field: "set", index: 0},
		{name: "a row value of no column", req: ChangeRequest{Kind: ChangeDelete, Rows: []RowRef{withValue(key("1", "x"), "zz", text("1"))}},
			field: "rows", index: 0},
		{name: "a NULL holding a text", req: ChangeRequest{Kind: ChangeDelete, Rows: []RowRef{withValue(key("1", "x"), "t", Value{Null: true, Text: "x"})}},
			field: "rows", index: 0},
		{name: "bytes holding a text", req: ChangeRequest{Kind: ChangeDelete, Rows: []RowRef{withValue(key("1", "x"), "t", Value{Binary: true, Text: "x", Size: 1})}},
			field: "rows", index: 0},
		{name: "a text for a column of bytes", req: ChangeRequest{Kind: ChangeDelete, Rows: []RowRef{withValue(key("1", "x"), "bin", text("00"))}},
			field: "rows", index: 0},
		{name: "a value shorter than its text", req: ChangeRequest{Kind: ChangeDelete, Rows: []RowRef{withValue(key("1", "x"), "t", Value{Text: "abc", Size: 2})}},
			field: "rows", index: 0},
		{name: "a cut value without its beginning", req: ChangeRequest{Kind: ChangeDelete, Rows: []RowRef{withValue(key("1", "x"), "t", Value{Truncated: true, Size: 9})}},
			field: "rows", index: 0},
		{name: "a row value that is not UTF-8", req: ChangeRequest{Kind: ChangeDelete, Rows: []RowRef{withValue(key("1", "x"), "t", text("\xff"))}},
			field: "rows", index: 0},
		{name: "a key column missing", req: ChangeRequest{Kind: ChangeDelete, Rows: []RowRef{{Values: map[string]Value{"a": text("1")}}}},
			field: "rows", index: 0},
		{name: "a key value NULL", req: ChangeRequest{Kind: ChangeDelete, Rows: []RowRef{withValue(key("1", "x"), "b", Value{Null: true})}},
			field: "rows", index: 0},
		{name: "a key value cut", req: ChangeRequest{Kind: ChangeDelete, Rows: []RowRef{withValue(key("1", "x"), "b", Value{Text: "x", Size: 9, Truncated: true})}},
			field: "rows", index: 0},
		{name: "a key value of bytes", req: ChangeRequest{Kind: ChangeDelete, Rows: []RowRef{withValue(key("1", "x"), "b", Value{Binary: true, Size: 1})}},
			field: "rows", index: 0},
		{name: "two rows with one key", req: ChangeRequest{Kind: ChangeDelete, Rows: []RowRef{key("1", "x"), key("2", "x"), key("1", "x")}},
			field: "rows", index: 2},
		// Keys whose parts run together are told apart: ("1", "1x") and ("11", "x").
		{name: "keys whose parts run together", req: ChangeRequest{Kind: ChangeDelete, Rows: []RowRef{key("1", "1x"), key("11", "x")}}},
		{name: "keys whose parts hold what a joint could be", req: ChangeRequest{Kind: ChangeDelete, Rows: []RowRef{key("x0:y", "z"), key("x", "y0:z")}}},
		{name: "an update without the value read of what it sets", req: ChangeRequest{Kind: ChangeUpdate, Rows: []RowRef{key("1", "x")},
			Set: []Input{{Column: "t", Text: "new"}}}, field: "rows", index: 0},
		{name: "an insert into a relation that takes none", rel: func(r Relation) Relation { r.Edit.Insert = false; return r },
			req: ChangeRequest{Kind: ChangeInsert}, code: CodeNotSupported},
		{name: "an update of a relation that takes none", rel: func(r Relation) Relation { r.Edit.Update = false; return r },
			req: ChangeRequest{Kind: ChangeUpdate, Rows: []RowRef{readT}, Set: []Input{{Column: "t", Text: "1"}}}, code: CodeNotSupported},
		{name: "a delete from a relation that takes none", rel: func(r Relation) Relation { r.Edit.Delete = false; return r },
			req: ChangeRequest{Kind: ChangeDelete, Rows: []RowRef{key("1", "x")}}, code: CodeNotSupported},
		{name: "a delete from a relation without a key", rel: func(r Relation) Relation { r.Key = nil; return r },
			req: ChangeRequest{Kind: ChangeDelete, Rows: []RowRef{key("1", "x")}}, code: CodeNotSupported},
	}
	for _, c := range cases {
		r := rel
		if c.rel != nil {
			r = c.rel(editable())
		}
		err := CheckChange(r, c.req)
		var input *InputError
		switch {
		case c.code != "":
			if CodeOf(err) != c.code {
				t.Errorf("%s: %v, want %s", c.name, err, c.code)
			}
		case c.field == "":
			if err != nil {
				t.Errorf("%s: refused: %v", c.name, err)
			}
		case !errors.As(err, &input):
			t.Errorf("%s: %v, want an InputError of %s", c.name, err, c.field)
		case input.Field != c.field || input.Index != c.index:
			t.Errorf("%s: %s[%d], want %s[%d] (%v)", c.name, input.Field, input.Index, c.field, c.index, err)
		case strings.Contains(input.Message, "zz") || strings.Contains(input.Message, "new") || strings.Contains(input.Message, "\xff"):
			t.Errorf("%s: the message repeats what was sent: %v", c.name, err)
		}
	}
}

// CheckPlan and CheckEditing refuse what breaks the contract: texts the driver
// does not ship, a reason missing or given where none is due, a plan of
// another kind or number of rows, a statement without text, a parameter of no
// role or NULL with a text.
func TestCheckPlanAndCheckEditing(t *testing.T) {
	d := stub("alpha")
	d.texts = bothLanguages("alpha.note", "alpha.reason", "alpha.caution")
	ok := Plan{Kind: ChangeDelete, Rows: 2, Notes: []Text{"alpha.note"},
		Statements: []PlannedStatement{{Text: "DELETE", Effect: EffectDestructive, Params: []Param{{Column: "a", Role: RoleKey, Text: "1"}}}}}
	req := ChangeRequest{Kind: ChangeDelete, Rows: []RowRef{key("1", "x"), key("2", "x")}}
	if err := CheckPlan(d, req, ok); err != nil {
		t.Fatalf("a good plan: %v", err)
	}
	for name, change := range map[string]func(*Plan){
		"another kind":             func(p *Plan) { p.Kind = ChangeUpdate },
		"another number of rows":   func(p *Plan) { p.Rows = 1 },
		"no statement":             func(p *Plan) { p.Statements = nil },
		"a statement without text": func(p *Plan) { p.Statements = []PlannedStatement{{Text: " "}} },
		"a note not shipped":       func(p *Plan) { p.Notes = []Text{"alpha.other"} },
		"a note of another driver": func(p *Plan) { p.Notes = []Text{"beta.note"} },
		"a caution not shipped":    func(p *Plan) { p.Caution = &Caution{Reason: "alpha.other", Token: "x", Owners: []string{}} },
		"a parameter of no role": func(p *Plan) {
			p.Statements = []PlannedStatement{{Text: "x", Params: []Param{{Role: "other"}}}}
		},
		"a NULL parameter with a text": func(p *Plan) {
			p.Statements = []PlannedStatement{{Text: "x", Params: []Param{{Role: RoleValue, Null: true, Text: "x"}}}}
		},
	} {
		p := ok
		change(&p)
		if err := CheckPlan(d, req, p); err == nil {
			t.Errorf("%s: not refused", name)
		}
	}
	if err := CheckPlan(d, ChangeRequest{Kind: ChangeInsert}, Plan{Kind: ChangeInsert, Rows: 1, Statements: ok.Statements}); err != nil {
		t.Errorf("an insert's plan of one row: %v", err)
	}

	for _, c := range []struct {
		name string
		e    Editing
		ok   bool
	}{
		{"wholly editable", Editing{Insert: true, Update: true, Delete: true, Notes: []Text{"alpha.note"}}, true},
		{"not editable, with a reason", Editing{Reason: "alpha.reason"}, true},
		{"inserts only, with a reason", Editing{Insert: true, Reason: "alpha.reason"}, true},
		{"not editable, without a reason", Editing{}, false},
		{"a reason not shipped", Editing{Reason: "alpha.other"}, false},
		{"wholly editable, with a reason", Editing{Insert: true, Update: true, Delete: true, Reason: "alpha.reason"}, false},
		{"a note not shipped", Editing{Insert: true, Update: true, Delete: true, Notes: []Text{"alpha.other"}}, false},
	} {
		if err := CheckEditing(d, c.e); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestDecodeHex(t *testing.T) {
	for in, want := range map[string]string{"": "", "00ff": "\x00\xff", "AbCd": "\xab\xcd"} {
		got, ok := DecodeHex(in)
		if !ok || string(got) != want {
			t.Errorf("%q: %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"0", "0g", "\\x00", " 00"} {
		if _, ok := DecodeHex(in); ok {
			t.Errorf("%q was read", in)
		}
	}
}
