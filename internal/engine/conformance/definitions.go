package conformance

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The changes of the objects whose definition is a text (engine.Definitions),
// on the real engine: each kind the container takes is made from its own
// starting text, read back and dropped; each is made, replaced by the text as
// read, replaced by another, renamed where it renames and dropped; a text
// that is not one statement of the kind, named in the container, is refused
// at its place and nothing of it reaches the engine; a change elsewhere
// between the plan and the run is refused; another session's lock is answered
// in time; a drop that others depend on is refused where the engine refuses
// it, and nothing is dropped.

// DefinitionsFixture is what the section of the changes of definitions needs
// of a harness.
type DefinitionsFixture struct {
	// Setup are statements run in a console at the fixture's container
	// before the section, which make what the cases' texts use; Teardown
	// removes it when the section ends.
	Setup, Teardown []string
	// Complete completes a kind's starting text (engine.DefinitionKind.
	// Start) into a text that makes an object of the kind in the fixture's
	// container: it names what the starting text leaves to the person (a
	// trigger's table and column) and changes nothing else.
	Complete func(kind engine.Kind, start string) string
	// Cases holds one case for each kind the fixture's container takes.
	Cases []DefinitionCase
	// Refused are texts a make of a view must refuse before anything of them
	// is sent.
	Refused []RefusedText
	// Hold returns statements that, run in a console at the fixture's
	// container, take a lock on the view named that keeps a replace of it
	// waiting and lets reads of the catalogue go on, held until the console
	// closes.
	Hold func(view string) []string
	// Dependent returns statements that make, in the fixture's container, an
	// object that depends on the view named, and statements that remove it.
	// Nil for an engine that does not refuse a drop of what others depend on;
	// NoDependencies then says why, citing the engine's documentation.
	Dependent      func(view string) (make, remove []string)
	NoDependencies string
}

// DefinitionCase is one object of a kind the section makes, changes and drops.
type DefinitionCase struct {
	Kind engine.Kind
	// Name is the object's name as the tree lists it once made; Table is its
	// table, for a kind that is on a table.
	Name, Table string
	// Make is a text that makes the object in the fixture's container.
	Make string
	// Changed is a text that replaces the object with another definition:
	// in the form that replaces in place where the engine has one for the
	// kind, a plain make where it has none.
	Changed string
	// NewName is the name a rename gives, where the kind renames.
	NewName string
}

// RefusedText is a text a make of a view must refuse with
// engine.CodeTextRefused at a place of it.
type RefusedText struct {
	Name string
	Text string
	// Position is the byte offset of the text the refusal names.
	Position int
	// Absent are views of the fixture's container the text would make if
	// any of it ran; none must exist afterwards.
	Absent []string
}

func definitionsSection(t *testing.T, h Harness, s engine.Session, scope engine.Path) {
	if !s.Features().Has(engine.DefinitionChange) {
		t.Skip("the session does not offer changes of definitions")
	}
	defs, ok := s.(engine.Definitions)
	if !ok {
		t.Fatal("the session offers changes of definitions and does not implement engine.Definitions")
	}
	if h.Definitions == nil {
		t.Fatal("the session offers changes of definitions and the harness has no fixture for them")
	}
	fx := h.Definitions(t)
	ctx := context.Background()
	d := h.Driver
	console := func(t *testing.T, statements ...string) {
		t.Helper()
		c := open(t, s, scope)
		defer c.Close()
		Exec(t, c, statements...)
	}
	if len(fx.Teardown) > 0 {
		t.Cleanup(func() {
			c, err := s.Console(ctx, scope)
			if err != nil {
				return
			}
			defer c.Close()
			for _, text := range fx.Teardown {
				_, _ = run(c, ctx, text, Limits)
			}
		})
	}
	console(t, fx.Setup...)

	kinds, err := defs.DefinitionKinds(ctx, scope)
	if err != nil {
		t.Fatalf("the kinds: %v", err)
	}
	if err := engine.CheckDefinitionKinds(d, kinds); err != nil {
		t.Fatalf("the kinds break the contract: %v", err)
	}
	cases := map[engine.Kind]DefinitionCase{}
	for _, c := range fx.Cases {
		if _, ok := engine.FindKind(kinds, c.Kind); !ok {
			t.Fatalf("the fixture has a case of %q, which the container does not take", c.Kind)
		}
		cases[c.Kind] = c
	}
	for _, k := range kinds {
		if _, ok := cases[k.Kind]; !ok {
			t.Fatalf("the container takes %q and the fixture has no case of it", k.Kind)
		}
	}
	view, ok := cases[engine.KindView]
	if !ok {
		t.Fatal("the container takes no view")
	}

	ref := func(c DefinitionCase, name string) engine.DefinitionRef {
		return engine.DefinitionRef{Path: scope, Kind: c.Kind, Name: name, Table: c.Table}
	}
	read := func(t *testing.T, r engine.DefinitionRef) engine.Definition {
		t.Helper()
		def, err := defs.Definition(ctx, r)
		if err != nil {
			t.Fatalf("reading %s %s: %v", r.Kind, r.Name, err)
		}
		if err := engine.CheckDefinition(d, def); err != nil {
			t.Fatalf("the definition of %s breaks the contract: %v", r.Name, err)
		}
		if def.Object.Name != r.Name || def.Object.Kind != r.Kind || !slices.Equal(def.Object.Path, r.Path) {
			t.Fatalf("the definition names %+v, asked for %+v", def.Object, r)
		}
		return def
	}
	plan := func(t *testing.T, req engine.DefinitionRequest) (engine.PlannedDefinition, error) {
		t.Helper()
		req.Timeout = time.Minute
		c, err := defs.PlanDefinition(ctx, req)
		if err == nil {
			if err := engine.CheckDefinitionPlan(d, req, c.Plan()); err != nil {
				t.Fatalf("the plan breaks the contract: %v\n%+v", err, c.Plan())
			}
		}
		return c, err
	}
	apply := func(t *testing.T, req engine.DefinitionRequest) (engine.DefinitionPlan, engine.DefinitionResult) {
		t.Helper()
		c, err := plan(t, req)
		if err != nil {
			t.Fatalf("planning %s of %s: %v", req.Op, req.Object.Kind, err)
		}
		res, err := c.Run(ctx)
		if err != nil {
			t.Fatalf("running %s of %s: %v\n%+v", req.Op, req.Object.Kind, err, c.Plan().Statements)
		}
		if _, err := c.Run(ctx); engine.CodeOf(err) != engine.CodeNotFound {
			t.Fatalf("a second run of a plan answers %v, want not_found", err)
		}
		if !slices.Equal(res.Container, scope) {
			t.Errorf("the run says to read %q again", res.Container)
		}
		return c.Plan(), res
	}
	create := func(t *testing.T, kind engine.Kind, text string) (engine.DefinitionPlan, engine.DefinitionRef) {
		t.Helper()
		p, res := apply(t, engine.DefinitionRequest{Op: engine.DefinitionMake, Object: engine.DefinitionRef{Path: scope, Kind: kind},
			Text: text})
		if res.Object == nil || res.Object.Kind != kind || !slices.Equal(res.Object.Path, scope) {
			t.Fatalf("a make says to read %+v", res.Object)
		}
		made := *res.Object
		t.Cleanup(func() { dropDefinition(defs, made) })
		return p, made
	}
	drop := func(t *testing.T, r engine.DefinitionRef) engine.DefinitionPlan {
		t.Helper()
		def := read(t, r)
		p, res := apply(t, engine.DefinitionRequest{Op: engine.DefinitionDrop, Object: r, Mark: def.Mark})
		if res.Object != nil {
			t.Errorf("a drop says to read %+v", res.Object)
		}
		if _, err := defs.Definition(ctx, r); engine.CodeOf(err) != engine.CodeNotFound {
			t.Errorf("the object dropped is read: %v", err)
		}
		return p
	}
	destructive := func(p engine.DefinitionPlan) int {
		return slices.IndexFunc(p.Statements, func(st engine.PlannedStatement) bool { return st.Effect == engine.EffectDestructive })
	}

	t.Run("the kinds are the engine's, and each is made from its starting text, read back and dropped", func(t *testing.T) {
		missing := slices.Clone(scope)
		missing[len(missing)-1] = "cdm_no_such_container"
		if _, err := defs.DefinitionKinds(ctx, missing); engine.CodeOf(err) != engine.CodeNotFound {
			t.Errorf("the kinds of a container that does not exist: %v", err)
		}
		for _, k := range kinds {
			text := fx.Complete(k.Kind, k.Start)
			p, made := create(t, k.Kind, text)
			if destructive(p) >= 0 {
				t.Errorf("%s: a make drops something: %+v", k.Kind, p.Statements)
			}
			if last := p.Statements[len(p.Statements)-1]; !strings.HasSuffix(last.Text, text) {
				t.Errorf("%s: the plan does not end in the text: %q", k.Kind, last.Text)
			}
			def := read(t, made)
			if def.InPlace != k.Replace {
				t.Errorf("%s: the kind says replace %v, the object read says in place %v", k.Kind, k.Replace, def.InPlace)
			}
			drop(t, made)
		}
	})

	for _, c := range fx.Cases {
		k, _ := engine.FindKind(kinds, c.Kind)
		t.Run("a "+string(c.Kind)+" is made, replaced as read, changed, renamed where it renames, and dropped", func(t *testing.T) {
			_, made := create(t, c.Kind, c.Make)
			if made.Name != c.Name || made.Table != c.Table {
				t.Fatalf("the make says to read %+v, want %s on %q", made, c.Name, c.Table)
			}
			def := read(t, made)

			// The text as read makes the object again, as it was.
			p, res := apply(t, engine.DefinitionRequest{Op: engine.DefinitionReplace, Object: made, Mark: def.Mark, Text: def.Text})
			switch at := destructive(p); {
			case k.Replace && at >= 0:
				t.Errorf("a replace in place drops first: %+v", p.Statements)
			case !k.Replace && at != 0:
				t.Errorf("a replace of a kind not replaced in place does not drop first: %+v", p.Statements)
			}
			if res.Object == nil || res.Object.Name != c.Name {
				t.Fatalf("the replace says to read %+v", res.Object)
			}
			again := read(t, made)
			if again.Text != def.Text {
				t.Errorf("the text as read does not make the object again as it was:\n%s\n%s", def.Text, again.Text)
			}

			// Another definition.
			apply(t, engine.DefinitionRequest{Op: engine.DefinitionReplace, Object: made, Mark: again.Mark, Text: c.Changed})
			changed := read(t, made)
			if changed.Text == again.Text || changed.Mark == again.Mark {
				t.Errorf("the change does not read back as changed:\n%s", changed.Text)
			}
			if _, err := plan(t, engine.DefinitionRequest{Op: engine.DefinitionReplace, Object: made, Mark: again.Mark,
				Text: c.Changed}); engine.CodeOf(err) != engine.CodeStructureChanged {
				t.Errorf("a replace from a mark no longer the object's: %v", err)
			}

			at := made
			rename := engine.DefinitionRequest{Op: engine.DefinitionRename, Object: made, Mark: changed.Mark, Name: c.NewName}
			if k.Rename {
				p, res := apply(t, rename)
				if destructive(p) >= 0 {
					t.Errorf("a rename is destructive: %+v", p.Statements)
				}
				if res.Object == nil || !strings.HasPrefix(res.Object.Name, c.NewName) || res.Object.Kind != c.Kind {
					t.Fatalf("the rename says to read %+v", res.Object)
				}
				at = *res.Object
				t.Cleanup(func() { dropDefinition(defs, at) })
				if _, err := defs.Definition(ctx, made); engine.CodeOf(err) != engine.CodeNotFound {
					t.Errorf("the old name is read after the rename: %v", err)
				}
				if got := read(t, at); got.Text == changed.Text {
					t.Errorf("the definition read under the new name names the old one: %s", got.Text)
				}
			} else if _, err := plan(t, rename); engine.CodeOf(err) != engine.CodeNotSupported {
				t.Errorf("a rename of a kind that does not rename: %v", err)
			}

			p = drop(t, at)
			if p.Statements[len(p.Statements)-1].Effect != engine.EffectDestructive || len(p.Notes) == 0 {
				t.Errorf("a drop is not destructive, or says nothing: %+v", p)
			}
			for _, st := range p.Statements {
				if strings.Contains(strings.ToUpper(st.Text), "CASCADE") {
					t.Errorf("a drop adds CASCADE: %s", st.Text)
				}
			}
		})
	}

	t.Run("a text that is not one statement of the kind, named in the container, is refused before anything is sent", func(t *testing.T) {
		makeView := func(text string) error {
			_, err := plan(t, engine.DefinitionRequest{Op: engine.DefinitionMake, Object: engine.DefinitionRef{Path: scope, Kind: engine.KindView},
				Text: text})
			return err
		}
		for _, r := range fx.Refused {
			ee := wantCode(t, r.Name, makeView(r.Text), engine.CodeTextRefused)
			if ee.Position != r.Position {
				t.Errorf("%s: refused at %d, want %d: %s", r.Name, ee.Position, r.Position, ee.Message)
			}
			for _, name := range r.Absent {
				if _, err := defs.Definition(ctx, ref(view, name)); engine.CodeOf(err) != engine.CodeNotFound {
					t.Errorf("%s: the view %s exists after the refusal: %v", r.Name, name, err)
				}
			}
		}
		if len(fx.Refused) == 0 {
			t.Fatal("the fixture has no refused text")
		}
		// A text of another kind, and a make that would replace.
		for _, other := range fx.Cases {
			if other.Kind == engine.KindView {
				continue
			}
			wantCode(t, "a text of "+string(other.Kind)+" as a view", makeView(other.Make), engine.CodeTextRefused)
		}
		wantCode(t, "a make that would replace", makeView(view.Changed), engine.CodeTextRefused)
		if _, err := defs.Definition(ctx, ref(view, view.Name)); engine.CodeOf(err) != engine.CodeNotFound {
			t.Errorf("a refused text made the view: %v", err)
		}
		// A replace whose text names another object.
		_, made := create(t, engine.KindView, view.Make)
		def := read(t, made)
		other := strings.Replace(def.Text, view.Name, view.NewName, 1)
		if other == def.Text {
			t.Fatalf("the view's text does not hold its name: %s", def.Text)
		}
		_, err := plan(t, engine.DefinitionRequest{Op: engine.DefinitionReplace, Object: made, Mark: def.Mark, Text: other})
		wantCode(t, "a replace naming another object", err, engine.CodeTextRefused)
		if _, err := defs.Definition(ctx, ref(view, view.NewName)); engine.CodeOf(err) != engine.CodeNotFound {
			t.Errorf("the refused replace made %s: %v", view.NewName, err)
		}
		drop(t, made)
	})

	t.Run("a change elsewhere between the plan and the run is refused, and nothing is changed", func(t *testing.T) {
		_, made := create(t, engine.KindView, view.Make)
		def := read(t, made)
		c, err := plan(t, engine.DefinitionRequest{Op: engine.DefinitionDrop, Object: made, Mark: def.Mark})
		if err != nil {
			t.Fatal(err)
		}
		console(t, view.Changed)
		elsewhere := read(t, made)
		if elsewhere.Text == def.Text {
			t.Fatalf("the change elsewhere did not change the view")
		}
		if _, err := c.Run(ctx); engine.CodeOf(err) != engine.CodeStructureChanged {
			t.Fatalf("a plan run after a change elsewhere answers %v", err)
		}
		if got := read(t, made); got.Text != elsewhere.Text {
			t.Errorf("the refused run changed the view: %s", got.Text)
		}
		drop(t, made)
	})

	t.Run("a lock is answered in time, and nothing is changed", func(t *testing.T) {
		_, made := create(t, engine.KindView, view.Make)
		def := read(t, made)
		holder := open(t, s, scope)
		Exec(t, holder, fx.Hold(view.Name)...)
		c, err := plan(t, engine.DefinitionRequest{Op: engine.DefinitionReplace, Object: made, Mark: def.Mark, Text: view.Changed})
		if err != nil {
			_ = holder.Close()
			t.Fatalf("planning under a reader's lock: %v", err)
		}
		start := time.Now()
		_, err = c.Run(ctx)
		took := time.Since(start)
		_ = holder.Close()
		if engine.CodeOf(err) != engine.CodeLocked {
			t.Fatalf("a run behind another session's lock answers %v", err)
		}
		if took > engine.StructureLockWait+5*time.Second {
			t.Errorf("the run waited %v for the lock", took)
		}
		if got := read(t, made); got.Text != def.Text {
			t.Errorf("the run that waited changed the view: %s", got.Text)
		}
		drop(t, made)
	})

	t.Run("a drop that others depend on is refused, and nothing is dropped", func(t *testing.T) {
		if fx.Dependent == nil {
			if fx.NoDependencies == "" {
				t.Fatal("the fixture neither makes a dependent object nor says why the engine refuses no drop")
			}
			t.Skip(fx.NoDependencies)
		}
		_, made := create(t, engine.KindView, view.Make)
		dependent, remove := fx.Dependent(view.Name)
		console(t, dependent...)
		def := read(t, made)
		c, err := plan(t, engine.DefinitionRequest{Op: engine.DefinitionDrop, Object: made, Mark: def.Mark})
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Run(ctx)
		if err == nil || engine.CodeOf(err) == engine.CodeNotFound {
			t.Errorf("a drop of a view another depends on answers %v", err)
		}
		if got := read(t, made); got.Text != def.Text {
			t.Errorf("the refused drop changed the view")
		}
		console(t, remove...)
		drop(t, made)
	})
}

// dropDefinition drops an object a section made, where it still exists.
func dropDefinition(defs engine.Definitions, r engine.DefinitionRef) {
	ctx := context.Background()
	def, err := defs.Definition(ctx, r)
	if err != nil {
		return
	}
	c, err := defs.PlanDefinition(ctx, engine.DefinitionRequest{Op: engine.DefinitionDrop, Object: r, Mark: def.Mark})
	if err == nil {
		_, _ = c.Run(ctx)
	}
}
