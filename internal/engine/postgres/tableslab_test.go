package postgres

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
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

// TestTheNotNullConstraintsOf18 proves, on PostgreSQL 18 and later, what the
// driver reads of the NOT NULL constraints the server keeps in pg_constraint
// (columnsNotNull): one the server named by itself, also on a table and a
// column whose names it shortens and after both were renamed, one a person
// named, and one a child table inherits, are the column's NOT NULL only; one
// NOT VALID and one NO INHERIT stay constraints of another kind, in the
// server's own words, with the column read as attnotnull says. Before 18 there are no such rows: the
// shared suite proves that a table's NOT NULL reads as the column's there.
func TestTheNotNullConstraintsOf18(t *testing.T) {
	const db = "cdmtest_tables_nn"
	s, c := throwaway(t, db)
	if !versionAtLeast18(s.Server().Version) {
		t.Skip("NOT NULL constraints are kept in pg_constraint from PostgreSQL 18; this server is " + s.Server().Version)
	}
	tables := s.(engine.Tables)
	ctx := context.Background()
	long := strings.Repeat("t", 60)
	longCol := strings.Repeat("ö", 30)
	conformance.Exec(t, c,
		"CREATE TABLE nn (a int NOT NULL, b int CONSTRAINT b_named NOT NULL, d int, e int NOT NULL NO INHERIT, f int)",
		"ALTER TABLE nn ADD CONSTRAINT d_not_valid NOT NULL d NOT VALID",
		"CREATE TABLE \""+long+"\" (\""+longCol+"\" int NOT NULL, x int NOT NULL)",
		"CREATE TABLE parent (p int CONSTRAINT p_from_parent NOT NULL)",
		"CREATE TABLE child () INHERITS (parent)",
		"CREATE TABLE before (a int NOT NULL)",
		"ALTER TABLE before RENAME a TO renamed",
		"ALTER TABLE before RENAME TO after",
	)
	def := func(name string) engine.TableDef {
		t.Helper()
		d, err := tables.TableDef(ctx, engine.Ref{Path: engine.Path{db, "public"}, Kind: engine.KindTable, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	nullable := func(d engine.TableDef) map[string]bool {
		out := map[string]bool{}
		for _, c := range d.Columns {
			out[c.Name] = c.Nullable
		}
		return out
	}
	others := func(d engine.TableDef) map[string]string {
		out := map[string]string{}
		for _, k := range d.Constraints {
			if k.Kind != engine.ConstraintOther {
				t.Errorf("%s: a constraint of kind %q: %+v", d.Name, k.Kind, k)
				continue
			}
			out[k.Name] = k.Definition
		}
		return out
	}

	nnDef := def("nn")
	t.Logf("nn: columns nullable %v; constraints %+v", nullable(nnDef), nnDef.Constraints)
	if got, want := nullable(nnDef), map[string]bool{"a": false, "b": false, "d": false, "e": false, "f": true}; !maps.Equal(got, want) {
		t.Errorf("nullable: %v, want %v", got, want)
	}
	got := others(nnDef)
	for name, words := range map[string]string{"d_not_valid": "NOT VALID", "nn_e_not_null": "NO INHERIT"} {
		if !strings.Contains(got[name], words) {
			t.Errorf("constraint %s reads %q, want it to say %q", name, got[name], words)
		}
	}
	if len(got) != 2 {
		t.Errorf("constraints of another kind: %v, want d_not_valid and nn_e_not_null", got)
	}

	after := def("after")
	if got := others(after); len(got) != 0 {
		t.Errorf("the NOT NULL of a table and a column renamed read as constraints: %v", got)
	}
	if got := nullable(after); len(got) != 1 || got["renamed"] {
		t.Errorf("nullable after the renames: %v", got)
	}

	longDef := def(long)
	if got := others(longDef); len(got) != 0 {
		t.Errorf("the NOT NULL the server named by itself on a long name read as constraints: %v", got)
	}
	if got := nullable(longDef); got[longCol] || got["x"] {
		t.Errorf("nullable: %v", got)
	}
	if got := others(def("child")); len(got) != 0 {
		t.Errorf("the NOT NULL a child inherits read as a constraint: %v", got)
	}
	if got := others(def("parent")); len(got) != 0 {
		t.Errorf("the NOT NULL a person named read as a constraint: %v", got)
	}
}

// versionAtLeast18 says whether server_version names 18 or later.
func versionAtLeast18(version string) bool {
	first, _, _ := strings.Cut(version, ".")
	major, err := strconv.Atoi(first)
	return err == nil && major >= 18
}
