package engine

import (
	"strings"
	"testing"
)

func defKinds() []DefinitionKind {
	return []DefinitionKind{
		{Kind: KindView, Word: "VIEW", Start: "CREATE VIEW v AS SELECT 1", Replace: true, Rename: true},
		{Kind: KindTrigger, Word: "TRIGGER", Start: "CREATE TRIGGER tr ON t", OnTable: true},
	}
}

func defSet() Set { return NewSet(map[Feature]Answer{DefinitionChange: {Support: Supported}}) }

func view(name string) DefinitionRef {
	return DefinitionRef{Path: Path{"d"}, Kind: KindView, Name: name}
}

// A request is held to the operation's fields, the container's kinds and the
// bounds; what the session does not offer is not supported.
func TestCheckDefinitionRequest(t *testing.T) {
	trigger := DefinitionRef{Path: Path{"d"}, Kind: KindTrigger, Name: "tr", Table: "t"}
	newView := DefinitionRef{Path: Path{"d"}, Kind: KindView}
	for _, r := range []DefinitionRequest{
		{Op: DefinitionMake, Object: newView, Text: "CREATE VIEW v AS SELECT 1"},
		{Op: DefinitionReplace, Object: view("v"), Mark: "m", Text: "x"},
		{Op: DefinitionRename, Object: view("v"), Mark: "m", Name: "w"},
		{Op: DefinitionDrop, Object: view("v"), Mark: "m"},
		{Op: DefinitionDrop, Object: trigger, Mark: "m"},
		{Op: DefinitionMake, Object: newView, Text: strings.Repeat("x", MaxDefinitionText)},
	} {
		if err := CheckDefinitionRequest(defSet(), defKinds(), r); err != nil {
			t.Errorf("%+v: %v", r.Op, err)
		}
	}
	for field, r := range map[string]DefinitionRequest{
		"op":                       {Op: "alter", Object: view("v"), Mark: "m"},
		"object: another kind":     {Op: DefinitionDrop, Object: DefinitionRef{Path: Path{"d"}, Kind: KindTable, Name: "t"}, Mark: "m"},
		"object: a make names it":  {Op: DefinitionMake, Object: view("v"), Text: "x"},
		"object: a table for none": {Op: DefinitionDrop, Object: DefinitionRef{Path: Path{"d"}, Kind: KindView, Name: "v", Table: "t"}, Mark: "m"},
		"object: no table":         {Op: DefinitionDrop, Object: DefinitionRef{Path: Path{"d"}, Kind: KindTrigger, Name: "tr"}, Mark: "m"},
		"object: no name":          {Op: DefinitionDrop, Object: newView, Mark: "m"},
		"object: a bad place":      {Op: DefinitionDrop, Object: DefinitionRef{Path: Path{"d\x00"}, Kind: KindView, Name: "v"}, Mark: "m"},
		// A place whose name is not UTF-8 never reaches a plan (a
		// driver's SET LOCAL search_path names it).
		"object: a place not UTF-8":           {Op: DefinitionDrop, Object: DefinitionRef{Path: Path{"\xffA"}, Kind: KindView, Name: "v"}, Mark: "m"},
		"object: a make in a place not UTF-8": {Op: DefinitionMake, Object: DefinitionRef{Path: Path{"\xffA"}, Kind: KindView}, Text: "x"},
		"mark: none":                          {Op: DefinitionDrop, Object: view("v")},
		"mark: for a make":                    {Op: DefinitionMake, Object: newView, Mark: "m", Text: "x"},
		"mark: too long":                      {Op: DefinitionDrop, Object: view("v"), Mark: strings.Repeat("m", MaxDefinitionMark+1)},
		"mark: not printable":                 {Op: DefinitionDrop, Object: view("v"), Mark: "m m"},
		"text: none":                          {Op: DefinitionReplace, Object: view("v"), Mark: "m", Text: " \n"},
		"text: for a drop":                    {Op: DefinitionDrop, Object: view("v"), Mark: "m", Text: "x"},
		"text: too long":                      {Op: DefinitionMake, Object: newView, Text: strings.Repeat("x", MaxDefinitionText+1)},
		"text: not UTF-8":                     {Op: DefinitionMake, Object: newView, Text: "CREATE \xff"},
		"name: the same":                      {Op: DefinitionRename, Object: view("v"), Mark: "m", Name: "v"},
		"name: none":                          {Op: DefinitionRename, Object: view("v"), Mark: "m"},
		"name: for a drop":                    {Op: DefinitionDrop, Object: view("v"), Mark: "m", Name: "w"},
	} {
		err := CheckDefinitionRequest(defSet(), defKinds(), r)
		in, ok := err.(*InputError)
		want, _, _ := strings.Cut(field, ":")
		if !ok || in.Field != want {
			t.Errorf("%s: %v", field, err)
		}
	}
	rename := DefinitionRequest{Op: DefinitionRename, Object: DefinitionRef{Path: Path{"d"}, Kind: KindTrigger, Name: "tr", Table: "t"},
		Mark: "m", Name: "x"}
	if err := CheckDefinitionRequest(defSet(), defKinds(), rename); CodeOf(err) != CodeNotSupported {
		t.Errorf("a rename of a kind that does not rename: %v", err)
	}
	if err := CheckDefinitionRequest(NewSet(nil), defKinds(), DefinitionRequest{Op: DefinitionDrop, Object: view("v"), Mark: "m"}); CodeOf(err) != CodeNotSupported {
		t.Errorf("a session without the feature: %v", err)
	}
}

// A plan ends in the person's text as written, runs before it only the
// connection's own state (and, for a replace, a drop), classes the text no
// better than a change of structure, drops with a destructive statement, and
// says what is left where it is not all or nothing.
func TestCheckDefinitionPlan(t *testing.T) {
	d := stubDriver{info: Info{ID: "alpha", Name: "Alpha"}, texts: bothLanguages("alpha.note")}
	text := "CREATE OR REPLACE VIEW v AS SELECT 1"
	replace := DefinitionRequest{Op: DefinitionReplace, Object: view("v"), Mark: "m", Text: text}
	drop := DefinitionRequest{Op: DefinitionDrop, Object: view("v"), Mark: "m"}
	st := func(effect Effect, text string) PlannedStatement { return PlannedStatement{Text: text, Effect: effect} }
	plan := func(op DefinitionOp, all bool, notes []Text, sts ...PlannedStatement) DefinitionPlan {
		return DefinitionPlan{Op: op, Object: view("v"), Statements: sts, AllOrNothing: all, Notes: notes}
	}
	for i, c := range []struct {
		req DefinitionRequest
		p   DefinitionPlan
	}{
		{replace, plan(DefinitionReplace, true, nil, st(EffectSession, "USE d"), st(EffectStructure, text))},
		{replace, plan(DefinitionReplace, true, nil, st(EffectUnknown, "SET STATEMENT x=1 FOR "+text))},
		{replace, plan(DefinitionReplace, true, nil, st(EffectDestructive, "DROP VIEW v"), st(EffectSession, "USE d"), st(EffectStructure, text))},
		{replace, plan(DefinitionReplace, false, []Text{"alpha.note"}, st(EffectStructure, text))},
		{drop, plan(DefinitionDrop, true, []Text{"alpha.note"}, st(EffectDestructive, "DROP VIEW v"))},
	} {
		if err := CheckDefinitionPlan(d, c.req, c.p); err != nil {
			t.Errorf("valid plan %d: %v", i, err)
		}
	}
	mk := DefinitionRequest{Op: DefinitionMake, Object: DefinitionRef{Path: Path{"d"}, Kind: KindView}, Text: "CREATE VIEW v AS SELECT 1"}
	for i, c := range []struct {
		req DefinitionRequest
		p   DefinitionPlan
	}{
		{replace, plan(DefinitionReplace, true, nil)},
		{replace, plan(DefinitionDrop, true, nil, st(EffectStructure, text))},
		{replace, plan(DefinitionReplace, true, nil, st(EffectStructure, text+" "))},
		{replace, plan(DefinitionReplace, true, nil, st(EffectStructure, "CREATE OR REPLACE VIEW v AS SELECT 2"))},
		{replace, plan(DefinitionReplace, true, nil, st(EffectStructure, text), st(EffectStructure, "SELECT 1"))},
		{replace, plan(DefinitionReplace, true, nil, st(EffectRead, text))},
		{replace, plan(DefinitionReplace, true, nil, st(EffectWrite, text))},
		{replace, plan(DefinitionReplace, true, nil, st(EffectSession, text))},
		{replace, plan(DefinitionReplace, true, nil, st(EffectTransaction, text))},
		{replace, plan(DefinitionReplace, true, nil, st(EffectStructure, "GRANT ALL ON v TO x"), st(EffectStructure, text))},
		{mk, plan(DefinitionMake, true, nil, st(EffectDestructive, "DROP VIEW v"), st(EffectStructure, mk.Text))},
		{replace, plan(DefinitionReplace, false, nil, st(EffectStructure, text))},
		{replace, plan(DefinitionReplace, true, []Text{"alpha.other"}, st(EffectStructure, text))},
		{replace, plan(DefinitionReplace, true, nil, PlannedStatement{Text: text, Effect: EffectStructure, Params: []Param{{Role: RoleValue}}})},
		{replace, plan(DefinitionReplace, true, nil, st(EffectSession, " "), st(EffectStructure, text))},
		{drop, plan(DefinitionDrop, true, nil, st(EffectStructure, "DROP VIEW v"))},
	} {
		if err := CheckDefinitionPlan(d, c.req, c.p); err == nil {
			t.Errorf("plan %d breaks the contract unseen: %+v", i, c.p)
		}
	}
}

// A list of kinds holds shared kinds and the driver's own, each once, each
// with a word and a starting text; a definition holds a text and a mark the
// driver wrote, and notes it ships.
func TestCheckDefinitionKindsAndDefinition(t *testing.T) {
	d := stubDriver{info: Info{ID: "alpha", Name: "Alpha"}, texts: bothLanguages("alpha.note", "alpha.kind.event", "alpha.kind.events"),
		kinds: []OwnKind{{Kind: "alpha:event", Title: "alpha.kind.event", Group: "alpha.kind.events"}}}
	good := append(defKinds(), DefinitionKind{Kind: "alpha:event", Word: "EVENT", Start: "CREATE EVENT e"})
	if err := CheckDefinitionKinds(d, good); err != nil {
		t.Fatalf("valid kinds: %v", err)
	}
	for i, k := range [][]DefinitionKind{
		append(defKinds(), DefinitionKind{Kind: "beta:event", Word: "EVENT", Start: "x"}),
		append(defKinds(), defKinds()[0]),
		{{Kind: KindView, Start: "x"}},
		{{Kind: KindView, Word: "VIEW", Start: " "}},
		{{Kind: KindView, Word: "VIEW", Start: "\xff"}},
		make([]DefinitionKind, MaxDefinitionKinds+1),
	} {
		if err := CheckDefinitionKinds(d, k); err == nil {
			t.Errorf("kinds %d break the contract unseen", i)
		}
	}
	def := Definition{Object: view("v"), Text: "CREATE VIEW v AS SELECT 1", Mark: "m", Notes: []Text{"alpha.note"}}
	if err := CheckDefinition(d, def); err != nil {
		t.Fatalf("a valid definition: %v", err)
	}
	for i, b := range []func(*Definition){
		func(d *Definition) { d.Text = " " },
		func(d *Definition) { d.Text = "\xff" },
		func(d *Definition) { d.Text = strings.Repeat("x", MaxDefinitionText+1) },
		func(d *Definition) { d.Mark = "" },
		func(d *Definition) { d.Mark = "a b" },
		func(d *Definition) { d.Notes = []Text{"alpha.other"} },
		func(d *Definition) { d.Notes = []Text{"beta.note"} },
	} {
		got := def
		b(&got)
		if err := CheckDefinition(d, got); err == nil {
			t.Errorf("definition %d breaks the contract unseen", i)
		}
	}
}

// A refusal of a text says where, and that nothing was sent.
func TestTextRefused(t *testing.T) {
	err := TextRefused(7, "a %s here", "thing")
	e, ok := err.(*Error)
	if !ok || e.Code != CodeTextRefused || e.Position != 7 || e.Message != "a thing here; nothing was sent to the server" {
		t.Fatalf("%#v", err)
	}
}
