package postgres

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// What the shared suite cannot name, on the lab's PostgreSQL: an unlogged
// table, an identity column and an index of another method, made from the
// form's choices and read back as given; the table made logged, the identity
// changed and dropped; and the time limit of a run stops a rewrite of the
// table, with nothing changed (statement_timeout, one transaction).
func TestTableOptionsAndTheRunLimitOnTheServer(t *testing.T) {
	const db = "cdmtest_tables"
	s, c := throwaway(t, db)
	tables := s.(engine.Tables)
	ctx := context.Background()
	scope := engine.Path{db, "public"}
	ref := engine.Ref{Path: scope, Kind: engine.KindTable, Name: "opts"}
	form, err := tables.TableForm(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(form.Index, func(f engine.Field) bool { return f.Key == optMethod }); i < 0 ||
		!slices.ContainsFunc(form.Index[i].Choices, func(c engine.Choice) bool { return c.Value == "hash" }) {
		t.Fatalf("the form does not offer the hash method: %+v", form.Index)
	}
	run := func(ops ...engine.TableOp) (engine.TablePlan, error) {
		t.Helper()
		change, err := tables.PlanTable(ctx, engine.TableRequest{Table: ref, Ops: ops})
		if err != nil {
			t.Fatalf("plan: %v", err)
		}
		_, err = change.Run(ctx)
		return change.Plan(), err
	}
	read := func() engine.TableDef {
		t.Helper()
		def, err := tables.TableDef(ctx, ref)
		if err != nil {
			t.Fatal(err)
		}
		return def
	}
	made := engine.TableDef{Name: "opts", Options: map[string]string{optUnlogged: "true"},
		Columns: []engine.ColumnDef{
			{Name: "id", Type: engine.ColumnType{Name: "bigint"}, Options: map[string]string{optIdentity: engine.IdentityAlways}},
			{Name: "amount", Type: engine.ColumnType{Name: "numeric", Precision: iptr(10), Scale: iptr(2)}, Nullable: true},
			{Name: "name", Type: engine.ColumnType{Name: "character varying", Length: iptr(20)}, Nullable: true},
		},
		Constraints: []engine.ConstraintDef{{Kind: engine.ConstraintPrimary, Name: "opts_pkey", Columns: []string{"id"}}},
		Indexes: []engine.IndexDef{{Name: "opts_name_hash", Parts: []engine.IndexPart{{Column: "name"}},
			Options: map[string]string{optMethod: "hash"}}},
	}
	if _, err := run(engine.TableOp{Kind: engine.OpMakeTable, Table: &made}); err != nil {
		t.Fatalf("make: %v", err)
	}
	def := read()
	id, _ := def.Find("id")
	amount, _ := def.Find("amount")
	ix := slices.IndexFunc(def.Indexes, func(x engine.IndexDef) bool { return x.Name == "opts_name_hash" })
	switch {
	case def.Options[optUnlogged] != "true":
		t.Errorf("the table reads back as %v", def.Options)
	case id.Options[optIdentity] != engine.IdentityAlways || id.Nullable:
		t.Errorf("the identity column reads back as %+v", id)
	case amount.Type.Precision == nil || *amount.Type.Precision != 10 || amount.Type.Scale == nil || *amount.Type.Scale != 2:
		t.Errorf("numeric(10,2) reads back as %+v", amount.Type)
	case ix < 0 || def.Indexes[ix].Options[optMethod] != "hash":
		t.Errorf("the index reads back as %+v", def.Indexes)
	}

	// Made logged: a rewrite of the table.
	p, err := run(engine.TableOp{Kind: engine.OpTableOptions, Options: map[string]string{optUnlogged: "false"}, WasOptions: def.Options})
	if err != nil {
		t.Fatalf("set logged: %v", err)
	}
	if !slices.Contains(p.Notes, noteRewrite) {
		t.Errorf("making the table logged does not say it rewrites it: %v", p.Notes)
	}
	def = read()
	if def.Options[optUnlogged] != "false" {
		t.Errorf("the table reads back as %v after SET LOGGED", def.Options)
	}

	// The identity changed, then dropped.
	id, _ = def.Find("id")
	byDefault := id
	byDefault.Options = map[string]string{optIdentity: engine.IdentityByDefault}
	if _, err := run(engine.TableOp{Kind: engine.OpChangeColumn, WasColumn: &id, Column: &byDefault}); err != nil {
		t.Fatalf("identity by default: %v", err)
	}
	id, _ = read().Find("id")
	if id.Options[optIdentity] != engine.IdentityByDefault {
		t.Fatalf("the identity reads back as %q", id.Options[optIdentity])
	}
	plain := id
	plain.Options = map[string]string{optIdentity: ""}
	if _, err := run(engine.TableOp{Kind: engine.OpChangeColumn, WasColumn: &id, Column: &plain}); err != nil {
		t.Fatalf("identity dropped: %v", err)
	}
	if id, _ = read().Find("id"); id.Options[optIdentity] != "" {
		t.Fatalf("the identity reads back as %q after it was dropped", id.Options[optIdentity])
	}

	// Enough rows that a rewrite outlasts a run limit of a millisecond.
	must(t, c, `INSERT INTO public.opts (id, name) SELECT g, 'row-' || g FROM generate_series(1, 200000) AS g`)
	def = read()
	change, err := tables.PlanTable(ctx, engine.TableRequest{Table: ref, Timeout: time.Millisecond, Ops: []engine.TableOp{{
		Kind: engine.OpTableOptions, Options: map[string]string{optUnlogged: "true"}, WasOptions: def.Options}}})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := change.Run(ctx); engine.CodeOf(err) != engine.CodeTimeLimit {
		t.Fatalf("a run past its limit answers %v (%s)", err, engine.CodeOf(err))
	}
	if took := time.Since(start); took > 30*time.Second {
		t.Errorf("the run stopped after %v", took)
	}
	if after := read(); !engine.SameTable(after, def) {
		t.Errorf("a run stopped by its limit changed the table: %v", after.Options)
	}
}

// A table dropped since the plan answers so in plain words at run, with
// structure_changed; a table made since a plan that makes it, too.
func TestARunOfATableDroppedOrMadeSinceThePlan(t *testing.T) {
	const db = "cdmtest_tables_run"
	s, c := throwaway(t, db)
	tables := s.(engine.Tables)
	ctx := context.Background()
	ref := engine.Ref{Path: engine.Path{db, "public"}, Kind: engine.KindTable, Name: "t"}
	made := engine.TableDef{Name: "t", Columns: []engine.ColumnDef{{Name: "id", Type: engine.ColumnType{Name: "integer"}}}}
	newTable := engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpMakeTable, Table: &made}}}
	first, err := tables.PlanTable(ctx, newTable)
	if err != nil {
		t.Fatal(err)
	}
	second, err := tables.PlanTable(ctx, newTable)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := second.Run(ctx); engine.CodeOf(err) != engine.CodeStructureChanged {
		t.Errorf("a plan that makes a table made since: %v", err)
	}
	change, err := tables.PlanTable(ctx, engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpTableComment, Comment: "late"}}})
	if err != nil {
		t.Fatal(err)
	}
	must(t, c, "DROP TABLE public.t")
	_, err = change.Run(ctx)
	if engine.CodeOf(err) != engine.CodeStructureChanged || !strings.Contains(err.Error(), "no longer exists") {
		t.Fatalf("a run of a table dropped since the plan: %v", err)
	}
	t.Logf("the answer: %v", err)
}
