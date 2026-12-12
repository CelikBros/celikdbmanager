package conformance

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The changes of a table's structure (engine.Tables), on the real engine: a
// table of every class of type the catalogue offers is made, read back
// through the structure reads and through the description a change starts
// from, each part changed and dropped, and the table dropped; a part that is
// no longer what was read is refused at plan time and at run time; a lock
// another session holds is answered in time, with the statement that reached
// the engine the plan's exactly; an expression the driver cannot take as one
// never reaches the engine.

// TablesFixture is what the section of the changes of structure needs of a
// harness.
type TablesFixture struct {
	// Hold returns statements that, run in a console at the fixture's
	// container, take a lock on the table that keeps a change of its
	// structure waiting and lets reads of the catalogue go on, held until
	// the console closes.
	Hold func(table string) []string
	// Expression is an expression of a text, in the engine's SQL, that a
	// column's default may hold.
	Expression string
}

// tableName is the prefix of the tables the section makes; it drops them.
const tableName = "cdm_tables"

func tablesSection(t *testing.T, h Harness, s engine.Session, scope engine.Path) {
	if !s.Features().Has(engine.StructureChange) {
		t.Skip("the session does not offer changes of structure")
	}
	tables, ok := s.(engine.Tables)
	if !ok {
		t.Fatal("the session offers changes of structure and does not implement engine.Tables")
	}
	if h.Tables == nil {
		t.Fatal("the session offers changes of structure and the harness has no fixture for them")
	}
	fx := h.Tables(t)
	ctx := context.Background()
	d := h.Driver
	set := s.Features()

	form, err := tables.TableForm(ctx, scope)
	if err != nil {
		t.Fatalf("the form: %v", err)
	}
	if err := engine.CheckTableForm(d, form); err != nil {
		t.Fatalf("the form breaks the contract: %v", err)
	}

	read := func(t *testing.T, name string) engine.TableDef {
		t.Helper()
		def, err := tables.TableDef(ctx, table(scope, name))
		if err != nil {
			t.Fatalf("describing %s for a change: %v", name, err)
		}
		return def
	}
	plan := func(t *testing.T, name string, ops ...engine.TableOp) (engine.TableChange, error) {
		t.Helper()
		req := engine.TableRequest{Table: table(scope, name), Ops: ops, Timeout: time.Minute}
		c, err := tables.PlanTable(ctx, req)
		if err == nil {
			if err := engine.CheckTablePlan(d, req, c.Plan()); err != nil {
				t.Fatalf("the plan breaks the contract: %v", err)
			}
		}
		return c, err
	}
	apply := func(t *testing.T, name string, ops ...engine.TableOp) (engine.TablePlan, engine.TableResult) {
		t.Helper()
		c, err := plan(t, name, ops...)
		if err != nil {
			t.Fatalf("planning %s: %v", ops[0].Kind, err)
		}
		res, err := c.Run(ctx)
		if err != nil {
			t.Fatalf("running %s: %v\n%v", ops[0].Kind, err, c.Plan().Statements)
		}
		if _, err := c.Run(ctx); engine.CodeOf(err) != engine.CodeNotFound {
			t.Fatalf("a second run of a plan answers %v, want not_found", err)
		}
		return c.Plan(), res
	}
	drop := func(name string) {
		def, err := tables.TableDef(ctx, table(scope, name))
		if err != nil {
			return
		}
		c, err := tables.PlanTable(ctx, engine.TableRequest{Table: table(scope, name), Ops: []engine.TableOp{{Kind: engine.OpDropTable, WasTable: &def}}})
		if err == nil {
			_, _ = c.Run(ctx)
		}
	}
	main := tableName + "_main"
	nn := tableName + "_nn"
	for _, n := range []string{main, main + "_renamed", nn, nn + "_moved", nn + "_again"} {
		drop(n)
		t.Cleanup(func() { drop(n) })
	}

	// One column for each type of the catalogue, its parameters given.
	n := func(v int) *int { return &v }
	var columns []engine.ColumnDef
	var key, text *engine.TypeInfo
	classes := map[engine.TypeClass]bool{}
	for i, info := range form.Types {
		if info.Own {
			continue
		}
		classes[info.Class] = true
		ct := engine.ColumnType{Name: info.Name}
		if p := info.Length; p != nil {
			ct.Length = n(min(p.Max, max(p.Min, 10)))
		}
		if p := info.Precision; p != nil {
			ct.Precision = n(min(p.Max, max(p.Min, 6)))
			if info.Scale != nil {
				ct.Precision = n(min(p.Max, max(p.Min, 10)))
			}
		}
		if p := info.Scale; p != nil {
			ct.Scale = n(min(p.Max, max(p.Min, 2)))
		}
		if info.Values {
			ct.Values = []string{"a", "b c", "it's"}
		}
		columns = append(columns, engine.ColumnDef{Name: "c" + string(rune('a'+i/26)) + string(rune('a'+i%26)), Type: ct,
			Nullable: true, Comment: "of " + info.Name})
		if key == nil && info.Class == engine.ClassInteger {
			key = &form.Types[i]
		}
		if text == nil && info.Class == engine.ClassText && info.Length != nil {
			text = &form.Types[i]
		}
	}
	if key == nil || text == nil {
		t.Fatal("the catalogue has no integer type, or no text type with a length")
	}
	for _, class := range []engine.TypeClass{engine.ClassInteger, engine.ClassDecimal, engine.ClassFloat, engine.ClassText,
		engine.ClassDate, engine.ClassTime, engine.ClassDateTime, engine.ClassBinary} {
		if !classes[class] {
			t.Errorf("the catalogue offers no type of class %d", class)
		}
	}
	id := engine.ColumnDef{Name: "id", Type: engine.ColumnType{Name: key.Name}, Comment: "the key"}
	label := engine.ColumnDef{Name: "label", Type: engine.ColumnType{Name: text.Name, Length: n(10)}, Nullable: true,
		Default: &engine.ColumnDefault{Kind: engine.DefaultValue, Text: "it's"}}
	made := engine.TableDef{Name: main, Comment: "made by the suite",
		Columns:     append([]engine.ColumnDef{id, label}, columns...),
		Constraints: []engine.ConstraintDef{{Kind: engine.ConstraintPrimary, Columns: []string{"id"}}},
		Indexes:     []engine.IndexDef{{Name: main + "_label", Parts: []engine.IndexPart{{Column: "label", Descending: true}}}},
	}
	if set.Has(engine.StructureChecks) {
		made.Constraints = append(made.Constraints, engine.ConstraintDef{Kind: engine.ConstraintCheck, Name: main + "_positive",
			Expression: "id > 0"})
	}

	t.Run("a table of every class of type is made and read back", func(t *testing.T) {
		p, res := apply(t, main, engine.TableOp{Kind: engine.OpMakeTable, Table: &made})
		if !p.AllOrNothing {
			t.Errorf("a plan that makes a table is not all-or-nothing")
		}
		for _, st := range p.Statements {
			if st.Effect == engine.EffectDestructive || st.Effect == engine.EffectUnknown {
				t.Errorf("making a table is confirmed as destructive: %v", st)
			}
		}
		if res.Table == nil || res.Table.Name != main || !slices.Equal(res.Container, scope) {
			t.Errorf("the run says to read %+v again", res)
		}
		def := read(t, main)
		if len(def.Columns) != len(made.Columns) || def.Comment != made.Comment {
			t.Fatalf("read back: %d columns, comment %q", len(def.Columns), def.Comment)
		}
		for i, c := range made.Columns {
			got := def.Columns[i]
			if got.Name != c.Name || !engine.SameType(got.Type, c.Type) || got.Nullable != c.Nullable || got.Comment != c.Comment {
				t.Errorf("column %d read back as %+v, made as %+v", i, got, c)
			}
		}
		if lab := def.Columns[1].Default; lab == nil || *lab != *label.Default {
			t.Errorf("the default of label reads back as %+v, made as %+v", lab, label.Default)
		}
		if !slices.ContainsFunc(def.Constraints, func(k engine.ConstraintDef) bool {
			return k.Kind == engine.ConstraintPrimary && slices.Equal(k.Columns, []string{"id"})
		}) {
			t.Errorf("no primary key on id: %+v", def.Constraints)
		}
		if set.Has(engine.StructureChecks) && !slices.ContainsFunc(def.Constraints, func(k engine.ConstraintDef) bool {
			return k.Kind == engine.ConstraintCheck && k.Name == main+"_positive"
		}) {
			t.Errorf("no check: %+v", def.Constraints)
		}
		if len(def.Indexes) != 1 || def.Indexes[0].Name != main+"_label" || !def.Indexes[0].Parts[0].Descending {
			t.Errorf("indexes read back as %+v", def.Indexes)
		}
		rel, err := s.Describe(ctx, table(scope, main))
		if err != nil {
			t.Fatal(err)
		}
		if len(rel.Columns) != len(made.Columns) || rel.Columns[0].Name != "id" || !slices.Equal(rel.Key, []string{"id"}) {
			t.Errorf("Describe: %d columns, key %v", len(rel.Columns), rel.Key)
		}
		page, err := s.Section(ctx, table(scope, main), engine.StructureIndexes, "")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(page.Rows, func(r engine.SectionRow) bool { return r.Cells["name"].Text == main+"_label" }) {
			t.Errorf("the indexes section does not show the index made")
		}
	})

	// A value default is read back as the value it was made with, a default
	// of NULL as none (engine.ColumnDef.Default), and the column as read,
	// asked for again, plans nothing. A change of a column's comment, default
	// or name alone touches no value and is not planned as destructive. (Taking
	// a default away is the engine's: a driver's classifier may count the
	// statement that removes a part of a column's definition as destructive.)
	t.Run("defaults read back as made, the same again plans nothing, and a change of no value destroys nothing", func(t *testing.T) {
		nothing := func(t *testing.T, what string, was, now engine.ColumnDef) {
			t.Helper()
			_, err := plan(t, main, engine.TableOp{Kind: engine.OpChangeColumn, WasColumn: &was, Column: &now})
			var in *engine.InputError
			if !errors.As(err, &in) || !strings.Contains(in.Message, "changes nothing") {
				t.Errorf("%s planned again: %v, want that it changes nothing", what, err)
			}
		}
		def := read(t, main)
		lab, _ := def.Find("label")
		nothing(t, "label as read", lab, lab)
		// A column of the text type made with no default (a date or time
		// type may be given one by the engine itself).
		at := slices.IndexFunc(def.Columns[2:], func(c engine.ColumnDef) bool { return c.Type.Name == text.Name })
		if at < 0 {
			t.Fatalf("no column of the type %s was made", text.Name)
		}
		plain := def.Columns[2+at]
		if plain.Default != nil {
			t.Errorf("a column made with no default reads back with %+v", plain.Default)
		}
		nulled := plain
		nulled.Default = &engine.ColumnDefault{Kind: engine.DefaultNull}
		nothing(t, "a column without a default given NULL as its default", plain, nulled)

		added := engine.ColumnDef{Name: "nulled", Type: engine.ColumnType{Name: text.Name, Length: n(10)}, Nullable: true,
			Default: &engine.ColumnDefault{Kind: engine.DefaultNull}}
		apply(t, main, engine.TableOp{Kind: engine.OpAddColumn, Column: &added})
		got, _ := read(t, main).Find("nulled")
		if got.Default != nil {
			t.Errorf("a column made with DEFAULT NULL reads back with %+v, want none", got.Default)
		}
		nothing(t, "a column made with DEFAULT NULL as read", got, got)

		for _, c := range []struct {
			what   string
			change func(*engine.ColumnDef)
		}{
			{"the comment", func(c *engine.ColumnDef) { c.Comment = "another comment" }},
			{"the default", func(c *engine.ColumnDef) { c.Default = &engine.ColumnDefault{Kind: engine.DefaultValue, Text: "other"} }},
			{"the name", func(c *engine.ColumnDef) { c.Name = "relabelled" }},
		} {
			now := lab
			c.change(&now)
			p, err := plan(t, main, engine.TableOp{Kind: engine.OpChangeColumn, WasColumn: &lab, Column: &now})
			if err != nil {
				t.Errorf("a change of %s: %v", c.what, err)
				continue
			}
			for _, st := range p.Plan().Statements {
				if st.Effect == engine.EffectDestructive || st.Effect == engine.EffectUnknown {
					t.Errorf("a change of %s alone is planned as %v: %s", c.what, st.Effect, st.Text)
				}
			}
		}
		apply(t, main, engine.TableOp{Kind: engine.OpDropColumn, WasColumn: &got})
	})

	t.Run("each part is changed and dropped", func(t *testing.T) {
		def := read(t, main)
		comment := def.Comment
		apply(t, main, engine.TableOp{Kind: engine.OpTableComment, Comment: "changed", WasComment: comment})
		if got := read(t, main).Comment; got != "changed" {
			t.Errorf("comment: %q", got)
		}

		added := engine.ColumnDef{Name: "added", Type: engine.ColumnType{Name: text.Name, Length: n(10)}, Nullable: true,
			Default: &engine.ColumnDefault{Kind: engine.DefaultExpression, Text: fx.Expression}}
		var place *engine.ColumnPlace
		if set.Has(engine.StructureColumnPlace) {
			place = &engine.ColumnPlace{After: "id"}
		}
		apply(t, main, engine.TableOp{Kind: engine.OpAddColumn, Column: &added, Place: place})
		def = read(t, main)
		at := slices.IndexFunc(def.Columns, func(c engine.ColumnDef) bool { return c.Name == "added" })
		switch {
		case at < 0:
			t.Fatalf("the column added is not there")
		case place != nil && at != 1, place == nil && at != len(def.Columns)-1:
			t.Errorf("the column added is at %d", at)
		}
		if def.Columns[at].Default == nil {
			t.Errorf("the default expression was not kept")
		}

		was := def.Columns[at]
		apply(t, main, engine.TableOp{Kind: engine.OpRenameColumn, WasColumn: &was, Name: "renamed"})
		def = read(t, main)
		was, _ = def.Find("renamed")

		// A wider type keeps every value. Whether its plan confirms is the
		// engine's: a driver plans it as structure where it knows from the
		// engine's documentation that the type holds every value of the
		// old one, and as destructive where its statement changes the
		// type in a way it cannot vouch for (a rewrite of the values).
		wider := was
		wider.Type.Length = n(20)
		wider.Nullable = false
		wider.Default = &engine.ColumnDefault{Kind: engine.DefaultValue, Text: "z"}
		wider.Comment = "wider"
		apply(t, main, engine.TableOp{Kind: engine.OpChangeColumn, WasColumn: &was, Column: &wider})
		def = read(t, main)
		got, _ := def.Find("renamed")
		if *got.Type.Length != 20 || got.Nullable || got.Comment != "wider" || got.Default == nil {
			t.Errorf("the column changed reads back as %+v", got)
		}
		// A narrower type may lose data: destructive, with a note.
		narrower := got
		narrower.Type.Length = n(5)
		p, _ := apply(t, main, engine.TableOp{Kind: engine.OpChangeColumn, WasColumn: &got, Column: &narrower})
		if !slices.ContainsFunc(p.Statements, func(st engine.PlannedStatement) bool { return st.Effect == engine.EffectDestructive }) ||
			len(p.Notes) == 0 {
			t.Errorf("a narrower type is not planned as destructive with a note: %+v", p)
		}

		def = read(t, main)
		unique := engine.ConstraintDef{Kind: engine.ConstraintUnique, Name: main + "_u", Columns: []string{"renamed"}}
		self := engine.ConstraintDef{Kind: engine.ConstraintForeign, Name: main + "_fk", Columns: []string{"id"},
			Target: &engine.Ref{Path: scope, Kind: engine.KindTable, Name: main}, TargetColumns: []string{"id"},
			OnDelete: engine.ActionCascade}
		apply(t, main, engine.TableOp{Kind: engine.OpAddConstraint, Constraint: &unique},
			engine.TableOp{Kind: engine.OpAddConstraint, Constraint: &self})
		def = read(t, main)
		hasUnique := slices.ContainsFunc(def.Constraints, func(k engine.ConstraintDef) bool { return k.Name == unique.Name }) ||
			slices.ContainsFunc(def.Indexes, func(ix engine.IndexDef) bool { return ix.Name == unique.Name && ix.Unique })
		fk := slices.IndexFunc(def.Constraints, func(k engine.ConstraintDef) bool { return k.Name == self.Name })
		if !hasUnique || fk < 0 || def.Constraints[fk].OnDelete != engine.ActionCascade {
			t.Fatalf("the keys added read back as %+v, %+v", def.Constraints, def.Indexes)
		}
		fkDef := def.Constraints[fk]
		p, _ = apply(t, main, engine.TableOp{Kind: engine.OpDropConstraint, WasConstraint: &fkDef})
		if !slices.ContainsFunc(p.Statements, func(st engine.PlannedStatement) bool { return st.Effect == engine.EffectDestructive }) {
			t.Errorf("dropping a constraint is not destructive")
		}

		ix := engine.IndexDef{Name: main + "_ix", Parts: []engine.IndexPart{{Column: "id"}, {Column: "renamed", Descending: true}}}
		apply(t, main, engine.TableOp{Kind: engine.OpMakeIndex, Index: &ix})
		def = read(t, main)
		i := slices.IndexFunc(def.Indexes, func(x engine.IndexDef) bool { return x.Name == ix.Name })
		if i < 0 || len(def.Indexes[i].Parts) != 2 || !def.Indexes[i].Parts[1].Descending {
			t.Fatalf("the index made reads back as %+v", def.Indexes)
		}
		made := def.Indexes[i]
		if set.Has(engine.StructureIndexRename) {
			apply(t, main, engine.TableOp{Kind: engine.OpRenameIndex, WasIndex: &made, Name: main + "_ix2"})
			def = read(t, main)
			i = slices.IndexFunc(def.Indexes, func(x engine.IndexDef) bool { return x.Name == main+"_ix2" })
			if i < 0 {
				t.Fatalf("the index renamed is not there: %+v", def.Indexes)
			}
			made = def.Indexes[i]
		}
		apply(t, main, engine.TableOp{Kind: engine.OpDropIndex, WasIndex: &made})
		if slices.ContainsFunc(read(t, main).Indexes, func(x engine.IndexDef) bool { return x.Name == made.Name }) {
			t.Errorf("the index dropped is still there")
		}

		def = read(t, main)
		gone, _ := def.Find("renamed")
		apply(t, main, engine.TableOp{Kind: engine.OpDropColumn, WasColumn: &gone})
		if _, ok := read(t, main).Find("renamed"); ok {
			t.Errorf("the column dropped is still there")
		}
	})

	t.Run("a part no longer as read is refused at plan time and at run time", func(t *testing.T) {
		def := read(t, main)
		col := def.Columns[len(def.Columns)-1]
		// Planned from what was read, run after another change.
		stale, err := plan(t, main, engine.TableOp{Kind: engine.OpDropColumn, WasColumn: &col})
		if err != nil {
			t.Fatal(err)
		}
		apply(t, main, engine.TableOp{Kind: engine.OpTableComment, Comment: "between", WasComment: def.Comment})
		if _, err := stale.Run(ctx); engine.CodeOf(err) != engine.CodeStructureChanged {
			t.Fatalf("a plan run after the table changed answers %v", err)
		}
		if _, ok := read(t, main).Find(col.Name); !ok {
			t.Fatalf("the refused run dropped the column")
		}
		// Planned from a part read before a change.
		changed := col
		changed.Comment = "not what the page showed"
		if _, err := plan(t, main, engine.TableOp{Kind: engine.OpDropColumn, WasColumn: &changed}); engine.CodeOf(err) != engine.CodeStructureChanged {
			t.Fatalf("a part no longer as read is planned: %v", err)
		}
		if _, err := plan(t, main, engine.TableOp{Kind: engine.OpTableComment, Comment: "x", WasComment: def.Comment}); engine.CodeOf(err) != engine.CodeStructureChanged {
			t.Fatalf("a comment no longer as read is planned: %v", err)
		}
	})

	t.Run("an expression that is not one is refused before anything runs", func(t *testing.T) {
		def := read(t, main)
		for _, expr := range []string{"1); DROP TABLE x; --", "1 -- x", "1 /* x */", "(1", "1)", "1; SELECT 2", "'open"} {
			c := engine.ColumnDef{Name: "bad", Type: engine.ColumnType{Name: key.Name}, Nullable: true,
				Default: &engine.ColumnDefault{Kind: engine.DefaultExpression, Text: expr}}
			_, err := plan(t, main, engine.TableOp{Kind: engine.OpAddColumn, Column: &c})
			var in *engine.InputError
			if !errors.As(err, &in) {
				t.Errorf("the default expression %q is planned: %v", expr, err)
			}
			if set.Has(engine.StructureChecks) {
				k := engine.ConstraintDef{Kind: engine.ConstraintCheck, Expression: expr}
				if _, err := plan(t, main, engine.TableOp{Kind: engine.OpAddConstraint, Constraint: &k}); !errors.As(err, &in) {
					t.Errorf("the check %q is planned: %v", expr, err)
				}
			}
		}
		if !engine.SameTable(def, read(t, main)) {
			t.Errorf("a refused plan changed the table")
		}
	})

	t.Run("a lock is answered in time, and the statement that waited is the plan's", func(t *testing.T) {
		def := read(t, main)
		holder := open(t, s, scope)
		Exec(t, holder, fx.Hold(main)...)
		c, err := plan(t, main, engine.TableOp{Kind: engine.OpTableComment, Comment: "locked out", WasComment: def.Comment},
			engine.TableOp{Kind: engine.OpAddColumn, Column: &engine.ColumnDef{Name: "late", Type: engine.ColumnType{Name: key.Name}, Nullable: true}})
		if err != nil {
			t.Fatalf("planning under a reader's lock: %v", err)
		}
		statements := map[string]bool{}
		for _, st := range c.Plan().Statements {
			statements[st.Text] = true
		}
		type ran struct {
			err  error
			took time.Duration
		}
		done := make(chan ran, 1)
		start := time.Now()
		go func() {
			_, err := c.Run(ctx)
			done <- ran{err, time.Since(start)}
		}()
		seen := ""
		var out ran
	wait:
		for {
			select {
			case out = <-done:
				break wait
			case <-time.After(20 * time.Millisecond):
			}
			if seen != "" {
				continue
			}
			list, err := s.Activity(ctx)
			if err != nil {
				continue
			}
			for _, a := range list.Entries {
				if statements[a.Statement] && !a.StatementCut {
					seen = a.Statement
				}
			}
		}
		_ = holder.Close()
		if engine.CodeOf(out.err) != engine.CodeLocked {
			t.Fatalf("a run behind another session's lock answers %v", out.err)
		}
		if out.took > engine.StructureLockWait+5*time.Second {
			t.Errorf("the run waited %v for the lock", out.took)
		}
		if seen == "" {
			t.Errorf("no statement of the plan was seen waiting on the engine")
		}
		if !engine.SameTable(def, read(t, main)) {
			t.Errorf("the run that waited changed the table")
		}
	})

	t.Run("a table is renamed, emptied and dropped", func(t *testing.T) {
		apply(t, main, engine.TableOp{Kind: engine.OpRenameTable, Name: main + "_renamed"})
		def := read(t, main+"_renamed")
		p, _ := apply(t, main+"_renamed", engine.TableOp{Kind: engine.OpTruncateTable, WasTable: &def})
		if !slices.ContainsFunc(p.Statements, func(st engine.PlannedStatement) bool { return st.Effect == engine.EffectDestructive }) {
			t.Errorf("emptying a table is not destructive")
		}
		def = read(t, main+"_renamed")
		_, res := apply(t, main+"_renamed", engine.TableOp{Kind: engine.OpDropTable, WasTable: &def})
		if res.Table != nil {
			t.Errorf("a drop says to read the table again")
		}
		if _, err := tables.TableDef(ctx, table(scope, main+"_renamed")); engine.CodeOf(err) != engine.CodeNotFound {
			t.Errorf("the table dropped is described: %v", err)
		}
	})

	// A column's NOT NULL is the column's: an engine that keeps it as a
	// constraint of its own too (PostgreSQL from 18) reads it as the
	// column's Nullable, not as a constraint of another kind that could be
	// dropped, also after the table and the column were renamed (the
	// engine keeps the name it gave the NOT NULL). And a table as read,
	// without the engine's own texts of its parts, is made again as it was:
	// every constraint read is one a request takes.
	t.Run("a NOT NULL is the column's, and a table read back is made again as it was", func(t *testing.T) {
		made := engine.TableDef{Name: nn, Columns: []engine.ColumnDef{
			{Name: "id", Type: engine.ColumnType{Name: key.Name}},
			{Name: "must", Type: engine.ColumnType{Name: text.Name, Length: n(10)}},
			{Name: "may", Type: engine.ColumnType{Name: text.Name, Length: n(10)}, Nullable: true},
		}, Constraints: []engine.ConstraintDef{{Kind: engine.ConstraintPrimary, Columns: []string{"id"}}}}
		apply(t, nn, engine.TableOp{Kind: engine.OpMakeTable, Table: &made})
		check := func(when string, def engine.TableDef) {
			t.Helper()
			for i, c := range def.Columns {
				if c.Nullable != made.Columns[i].Nullable {
					t.Errorf("%s: column %s reads back nullable %v, made %v", when, c.Name, c.Nullable, made.Columns[i].Nullable)
				}
			}
			for _, k := range def.Constraints {
				if k.Kind != engine.ConstraintPrimary {
					t.Errorf("%s: a table made with a primary key alone reads back with a constraint of kind %q: %+v", when, k.Kind, k)
				}
			}
		}
		check("made", read(t, nn))
		must, _ := read(t, nn).Find("must")
		apply(t, nn, engine.TableOp{Kind: engine.OpRenameColumn, WasColumn: &must, Name: "kept"})
		apply(t, nn, engine.TableOp{Kind: engine.OpRenameTable, Name: nn + "_moved"})
		def := read(t, nn+"_moved")
		if _, ok := def.Find("kept"); !ok {
			t.Fatalf("the column renamed is not read: %+v", def.Columns)
		}
		check("renamed", def)

		again := def
		again.Name = nn + "_again"
		again.Constraints = nil
		for _, k := range def.Constraints {
			// The engine names the key of the table made again itself;
			// its own text of a constraint is read only.
			k.Name, k.Definition = "", ""
			again.Constraints = append(again.Constraints, k)
		}
		again.Indexes = nil
		for _, ix := range def.Indexes {
			ix.Name += "_again"
			ix.Definition = ""
			again.Indexes = append(again.Indexes, ix)
		}
		c, err := plan(t, again.Name, engine.TableOp{Kind: engine.OpMakeTable, Table: &again})
		if err != nil {
			t.Fatalf("the table as read is not made again: %v", err)
		}
		if _, err := c.Run(ctx); err != nil {
			t.Fatalf("making the table as read: %v\n%v", err, c.Plan().Statements)
		}
		got := read(t, again.Name)
		if len(got.Columns) != len(def.Columns) || len(got.Constraints) != len(def.Constraints) || len(got.Indexes) != len(def.Indexes) {
			t.Fatalf("made again from what was read: %+v, read %+v", got, def)
		}
		for i, c := range def.Columns {
			g := got.Columns[i]
			if g.Name != c.Name || !engine.SameType(g.Type, c.Type) || g.Nullable != c.Nullable || g.Comment != c.Comment {
				t.Errorf("column %d made again as %+v, read %+v", i, g, c)
			}
		}
		for i, k := range def.Constraints {
			if g := got.Constraints[i]; g.Kind != k.Kind || !slices.Equal(g.Columns, k.Columns) {
				t.Errorf("constraint %d made again as %+v, read %+v", i, g, k)
			}
		}
	})
}
