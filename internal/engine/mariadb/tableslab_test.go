package mariadb

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// What the shared suite cannot name, on the lab's MariaDB: a table made with
// a storage engine and a collation chosen from the form, both written as
// quoted names, read back as given; every collation a column reads back with
// is one of the form's choices (full names, uca1400 included); and the time
// limit of a run stops an ALTER TABLE that copies the table, with nothing
// changed (max_statement_time, atomic DDL).
func TestTableOptionsAndTheRunLimitOnTheServer(t *testing.T) {
	const db = "cdmtest_tables"
	s := throwaway(t, db)
	tables := s.(engine.Tables)
	ctx := context.Background()
	scope := engine.Path{db}
	ref := engine.Ref{Path: scope, Kind: engine.KindTable, Name: "opts"}
	form, err := tables.TableForm(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	choice := func(fields []engine.Field, key, value string) bool {
		for _, f := range fields {
			if f.Key == key {
				return slices.ContainsFunc(f.Choices, func(c engine.Choice) bool { return c.Value == value })
			}
		}
		return false
	}
	for _, want := range []string{"utf8mb4_bin", "utf8mb4_uca1400_ai_ci"} {
		if !choice(form.Column, optCollation, want) || !choice(form.Table, optCollation, want) {
			t.Fatalf("the form does not offer the collation %s", want)
		}
	}
	if !choice(form.Table, optEngine, "Aria") || !choice(form.Table, optEngine, "InnoDB") {
		t.Fatalf("the form does not offer Aria and InnoDB")
	}
	run := func(req engine.TableRequest) (engine.TablePlan, error) {
		t.Helper()
		change, err := tables.PlanTable(ctx, req)
		if err != nil {
			t.Fatalf("plan: %v", err)
		}
		_, err = change.Run(ctx)
		return change.Plan(), err
	}
	text := engine.ColumnType{Name: "varchar", Length: iptr(20)}
	made := engine.TableDef{Name: "opts", Comment: "options",
		Options: map[string]string{optEngine: "InnoDB", optCollation: "utf8mb4_bin"},
		Columns: []engine.ColumnDef{
			{Name: "id", Type: engine.ColumnType{Name: "int"}, Options: map[string]string{optUnsigned: "true", optAuto: "true"}},
			{Name: "plain", Type: text, Nullable: true, Options: map[string]string{optCollation: ""}},
			{Name: "sorted", Type: text, Nullable: true, Options: map[string]string{optCollation: "utf8mb4_uca1400_ai_ci"},
				Default: &engine.ColumnDefault{Kind: engine.DefaultValue, Text: `it's \ here`}},
		},
		Constraints: []engine.ConstraintDef{{Kind: engine.ConstraintPrimary, Columns: []string{"id"}}},
	}
	if _, err := run(engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpMakeTable, Table: &made}}}); err != nil {
		t.Fatalf("make: %v", err)
	}
	def, err := tables.TableDef(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	if def.Options[optEngine] != "InnoDB" || def.Options[optCollation] != "utf8mb4_bin" {
		t.Errorf("the table's options read back as %v", def.Options)
	}
	for _, c := range def.Columns {
		if coll, ok := c.Options[optCollation]; ok && !choice(form.Column, optCollation, coll) {
			t.Errorf("the column %s reads back with the collation %q, which the form does not offer", c.Name, coll)
		}
	}
	plain, _ := def.Find("plain")
	sorted, _ := def.Find("sorted")
	if plain.Options[optCollation] != "utf8mb4_bin" || sorted.Options[optCollation] != "utf8mb4_uca1400_ai_ci" {
		t.Errorf("the columns' collations read back as %q and %q", plain.Options[optCollation], sorted.Options[optCollation])
	}
	// A default holding a quote and a backslash reads back as the value made
	// (readDefault), and the same again plans nothing.
	if sorted.Default == nil || *sorted.Default != *made.Columns[2].Default {
		t.Errorf("the default with a quote and a backslash reads back as %+v", sorted.Default)
	}
	if _, err := tables.PlanTable(ctx, engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpChangeColumn,
		WasColumn: &sorted, Column: &sorted}}}); err == nil {
		t.Errorf("the default read back, given again, plans a change")
	}
	// Each escape a literal may hold reads back as the value made, or, where
	// the server's text of it does not say the value for certain, as an
	// expression of that text: never as another value.
	for i, v := range []string{`a\nb`, "nl\nx", "tab\tx", "cr\rx", "cz\x1ax", "bs\bx", `dq"x`, `%_x`, `\%\_`, `it''s`, `'`, `\`} {
		name := "esc" + strconv.Itoa(i)
		col := engine.ColumnDef{Name: name, Type: text, Nullable: true, Default: &engine.ColumnDefault{Kind: engine.DefaultValue, Text: v}}
		add, err := tables.PlanTable(ctx, engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpAddColumn, Column: &col}}})
		if err == nil {
			_, err = add.Run(ctx)
		}
		if err != nil {
			t.Errorf("add %q: %v", v, err)
			continue
		}
		def, err := tables.TableDef(ctx, ref)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := def.Find(name)
		switch {
		case got.Default == nil:
			t.Errorf("the default %q reads back as none", v)
		case got.Default.Kind == engine.DefaultExpression:
			t.Logf("the default %q reads back as the expression %s", v, got.Default.Text)
		case *got.Default != *col.Default:
			t.Errorf("the default %q reads back as %+v", v, *got.Default)
		}
		if _, err := tables.PlanTable(ctx, engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpChangeColumn,
			WasColumn: &got, Column: &got}}}); err == nil {
			t.Errorf("the default %q read back, given again, plans a change", v)
		}
		was := got
		if _, err := run(engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpDropColumn, WasColumn: &was}}}); err != nil {
			t.Fatalf("drop %s: %v", name, err)
		}
	}

	// Enough rows that copying the table outlasts a run limit of a
	// millisecond, from the Sequence storage engine ("Sequence Storage
	// Engine": seq_1_to_N).
	execIn(t, s, scope, `INSERT INTO opts (plain) SELECT CONCAT('row-', seq) FROM seq_1_to_200000`)
	def, err = tables.TableDef(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	limited := engine.TableRequest{Table: ref, Timeout: time.Millisecond, Ops: []engine.TableOp{{Kind: engine.OpTableOptions,
		Options: map[string]string{optEngine: "Aria", optCollation: "utf8mb4_bin"}, WasOptions: def.Options}}}
	start := time.Now()
	_, err = run(limited)
	if engine.CodeOf(err) != engine.CodeTimeLimit {
		t.Fatalf("a run past its limit answers %v (%s)", err, engine.CodeOf(err))
	}
	if took := time.Since(start); took > 30*time.Second {
		t.Errorf("the run stopped after %v", took)
	}
	after, err := tables.TableDef(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	if !engine.SameTable(after, def) {
		t.Errorf("a run stopped by its limit changed the table: %+v", after.Options)
	}
	// Within the default limit the same change runs.
	limited.Timeout = 0
	if _, err := run(limited); err != nil {
		t.Fatalf("the change within the default limit: %v", err)
	}
	if after, _ = tables.TableDef(ctx, ref); after.Options[optEngine] != "Aria" {
		t.Errorf("the engine reads back as %q", after.Options[optEngine])
	}
}

// The run of a plan answers what changed since the plan, with nothing
// changed: the table made since a plan that makes it; the connection that runs it reads SQL otherwise than the
// plan's did (NO_BACKSLASH_ESCAPES set on that connection alone, so that a
// comment holding a backslash is written otherwise); the table dropped. A
// new table is never made in a database of the server's own, which every
// account sees.
func TestARunAnswersWhatChangedSinceThePlan(t *testing.T) {
	const db = "cdmtest_tables_run"
	s := throwaway(t, db)
	tables := s.(engine.Tables)
	ss := s.(*session)
	ctx := context.Background()
	ref := engine.Ref{Path: engine.Path{db}, Kind: engine.KindTable, Name: "t"}
	made := engine.TableDef{Name: "t", Comment: "plain", Columns: []engine.ColumnDef{{Name: "id", Type: engine.ColumnType{Name: "int"}}}}
	newTable := engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpMakeTable, Table: &made}}}
	change, err := tables.PlanTable(ctx, newTable)
	if err != nil {
		t.Fatal(err)
	}
	second, err := tables.PlanTable(ctx, newTable)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := change.Run(ctx); err != nil {
		t.Fatal(err)
	}
	// A plan that makes a table made since.
	if _, err := second.Run(ctx); engine.CodeOf(err) != engine.CodeStructureChanged {
		t.Errorf("a plan that makes a table made since: %v", err)
	}

	t.Run("the run's connection reads otherwise", func(t *testing.T) {
		// One connection in the session's pool: the plan's and the run's.
		defer ss.db.SetMaxOpenConns(ss.db.Stats().MaxOpenConnections)
		ss.db.SetMaxOpenConns(1)
		change, err := tables.PlanTable(ctx, engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpTableComment,
			Comment: `a\b`, WasComment: "plain"}}})
		if err != nil {
			t.Fatal(err)
		}
		if text := change.Plan().Statements[0].Text; !strings.Contains(text, `'a\\b'`) {
			t.Fatalf("the plan's statement: %s", text)
		}
		p, err := ss.pin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		err = p.exec(ctx, "SET SESSION sql_mode = CONCAT(@@SESSION.sql_mode, ',NO_BACKSLASH_ESCAPES')")
		p.release()
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			p, err := ss.pin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer p.release()
			if err := p.exec(ctx, "SET SESSION sql_mode = REPLACE(@@SESSION.sql_mode, 'NO_BACKSLASH_ESCAPES', '')"); err != nil {
				t.Fatal(err)
			}
		}()
		if _, err := change.Run(ctx); engine.CodeOf(err) != engine.CodeStructureChanged {
			t.Fatalf("a run on a connection that reads otherwise: %v", err)
		}
		def, err := tables.TableDef(ctx, ref)
		if err != nil {
			t.Fatal(err)
		}
		if def.Comment != "plain" {
			t.Errorf("the refused run changed the comment to %q", def.Comment)
		}
	})

	t.Run("the table dropped", func(t *testing.T) {
		change, err := tables.PlanTable(ctx, engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpTableComment,
			Comment: "late", WasComment: "plain"}}})
		if err != nil {
			t.Fatal(err)
		}
		execIn(t, s, engine.Path{db}, "DROP TABLE t")
		_, err = change.Run(ctx)
		if engine.CodeOf(err) != engine.CodeStructureChanged || !strings.Contains(err.Error(), "no longer exists") {
			t.Fatalf("a run of a table dropped since the plan: %v", err)
		}
	})

	t.Run("no table in a database of the server's own", func(t *testing.T) {
		at := engine.Ref{Path: engine.Path{"information_schema"}, Kind: engine.KindTable, Name: "cdm_tables_never"}
		mine := engine.TableDef{Name: at.Name, Columns: []engine.ColumnDef{{Name: "id", Type: engine.ColumnType{Name: "int"}}}}
		_, err := tables.PlanTable(ctx, engine.TableRequest{Table: at, Ops: []engine.TableOp{{Kind: engine.OpMakeTable, Table: &mine}}})
		if engine.CodeOf(err) != engine.CodeNotFound {
			t.Fatalf("a table planned in information_schema: %v", err)
		}
	})
}
