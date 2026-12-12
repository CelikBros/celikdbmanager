package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The routes of a structure change: the form and the table as it is now in
// their wire shapes; a plan answered with its statements, its notes and
// whether its window is the confirmation; its run by identifier, once, which
// says what to read again; a structure changed elsewhere and a lock are
// conflicts; a request the contract refuses is refused with its field and
// index; a plan of rows is not run as a structure change, nor the other way.
func TestAStructureChangeIsPlannedShownAndRunOnce(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	base := "/api/v1/connections/" + id

	var form tableFormJSON
	e.want(e.do("POST", base+"/tables/form", map[string]any{"path": []string{"app"}}), http.StatusOK, "", &form)
	if len(form.Types) != 2 || form.Types[1].Name != "text" || form.Types[1].Class != "text" || form.Types[1].Length == nil ||
		form.Types[1].Length.Max != 100 || form.Types[0].Length != nil || len(form.Table) != 1 || form.Table[0].Kind != "toggle" ||
		len(form.Index) != 1 || form.Index[0].Choices[0].Label != "" || len(form.ColumnFor["numbered"]) != 1 ||
		form.ColumnFor["numbered"][0] != "integer" || len(form.Actions) != 1 || form.Actions[0] != "cascade" {
		t.Fatalf("form: %+v", form)
	}
	var def tableDefJSON
	e.want(e.do("POST", base+"/tables/describe", stubTable("t")), http.StatusOK, "", &def)
	if def.Name != "t" || len(def.Columns) != 2 || def.Columns[0].Type.Name != "integer" || def.Columns[1].Default != nil ||
		len(def.Constraints) != 1 || def.Constraints[0].Kind != "primary" || len(def.Indexes) != 1 ||
		def.Indexes[0].Parts[0].Column != "name" || def.Options["fast"] != "false" {
		t.Fatalf("description: %+v", def)
	}
	raw := e.do("POST", base+"/tables/describe", stubTable("t")).Body.Bytes()
	var shape map[string]any
	if err := json.Unmarshal(raw, &shape); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"name", "columns", "constraints", "indexes", "comment", "options"} {
		if _, ok := shape[key]; !ok {
			t.Fatalf("the description has no %q: %s", key, raw)
		}
	}
	name, _ := json.Marshal(def.Columns[1])

	t.Run("a drop is confirmed in the plan's window and runs once", func(t *testing.T) {
		var was map[string]any
		_ = json.Unmarshal(name, &was)
		var p tablePlanJSON
		e.want(e.do("POST", base+"/tables/plan", map[string]any{"table": stubTable("t"),
			"ops": []any{map[string]any{"kind": "drop_column", "was_column": was}}}), http.StatusOK, "", &p)
		if p.Plan == "" || p.ExpiresIn != 120 || !p.Confirms || !p.AllOrNothing || len(p.Statements) != 1 ||
			p.Statements[0].Effect != "destructive" || p.Statements[0].Text != "ALTER t drop_column" ||
			len(p.Statements[0].Params) != 0 || len(p.Notes) != 1 || p.Table == nil || p.Table.Name != "t" {
			t.Fatalf("plan: %+v", p)
		}
		runs := e.drv.TableRuns()
		// A plan of a structure change is not a plan of rows.
		e.want(e.do("POST", base+"/changes/run", map[string]string{"plan": p.Plan}), http.StatusNotFound, codeNotFound, nil)
		var done tableResultJSON
		e.want(e.do("POST", base+"/tables/run", map[string]string{"plan": p.Plan}), http.StatusOK, "", &done)
		if len(done.Container) != 1 || done.Container[0] != "app" || done.Table == nil || done.Table.Name != "t" ||
			done.Warnings == nil || done.WarningsCut {
			t.Fatalf("result: %+v", done)
		}
		e.want(e.do("POST", base+"/tables/run", map[string]string{"plan": p.Plan}), http.StatusNotFound, codeNotFound, nil)
		if got := e.drv.TableRuns() - runs; got != 1 {
			t.Fatalf("the engine saw %d runs, want 1", got)
		}
	})

	t.Run("a rename says the new name, a drop no table", func(t *testing.T) {
		var p tablePlanJSON
		e.want(e.do("POST", base+"/tables/plan", map[string]any{"table": stubTable("t"),
			"ops": []any{map[string]any{"kind": "rename_table", "name": "u"}}}), http.StatusOK, "", &p)
		if p.Confirms || p.Statements[0].Effect != "structure" {
			t.Fatalf("plan: %+v", p)
		}
		var done tableResultJSON
		e.want(e.do("POST", base+"/tables/run", map[string]string{"plan": p.Plan}), http.StatusOK, "", &done)
		if done.Table == nil || done.Table.Name != "u" || done.Table.Kind != "table" {
			t.Fatalf("result: %+v", done)
		}
		var described tableDefJSON
		e.want(e.do("POST", base+"/tables/describe", stubTable("t")), http.StatusOK, "", &described)
		e.want(e.do("POST", base+"/tables/plan", map[string]any{"table": stubTable("t"),
			"ops": []any{map[string]any{"kind": "drop_table", "was_table": described}}}), http.StatusOK, "", &p)
		rec := e.do("POST", base+"/tables/run", map[string]string{"plan": p.Plan})
		e.want(rec, http.StatusOK, "", &done)
		if done.Table != nil {
			t.Fatalf("a drop names the table it dropped: %s", rec.Body.String())
		}
	})

	t.Run("a new table", func(t *testing.T) {
		var p tablePlanJSON
		e.want(e.do("POST", base+"/tables/plan", map[string]any{"table": stubTable("new"), "ops": []any{
			map[string]any{"kind": "make_table", "table": map[string]any{"name": "new", "columns": []any{
				map[string]any{"name": "id", "type": map[string]any{"name": "integer"}, "options": map[string]string{"numbered": "true"}},
			}}}}}), http.StatusOK, "", &p)
		if len(p.Statements) != 1 || p.Statements[0].Text != "ALTER new make_table" {
			t.Fatalf("plan: %+v", p)
		}
	})

	t.Run("refusals", func(t *testing.T) {
		// The contract's refusal, with the field and the operation's index.
		rec := e.do("POST", base+"/tables/plan", map[string]any{"table": stubTable("t"), "ops": []any{
			map[string]any{"kind": "table_comment", "comment": "a"},
			map[string]any{"kind": "add_column", "column": map[string]any{"name": "x", "type": map[string]any{"name": "money"}}}}})
		var bad errorBody
		e.want(rec, http.StatusBadRequest, codeInvalidRequest, &bad)
		if bad.Error.Field != "ops" || bad.Error.Index == nil || *bad.Error.Index != 1 {
			t.Fatalf("refusal: %s", rec.Body.String())
		}
		// An unknown field of the body.
		e.want(e.do("POST", base+"/tables/plan", map[string]any{"table": stubTable("t"), "sql": "DROP TABLE t",
			"ops": []any{map[string]any{"kind": "rename_table", "name": "u"}}}), http.StatusBadRequest, codeInvalidRequest, nil)
		// No operation, and too many.
		e.want(e.do("POST", base+"/tables/plan", map[string]any{"table": stubTable("t"), "ops": []any{}}),
			http.StatusBadRequest, codeInvalidRequest, nil)
		many := []any{}
		for range 65 {
			many = append(many, map[string]any{"kind": "table_comment", "comment": "a"})
		}
		var long errorBody
		e.want(e.do("POST", base+"/tables/plan", map[string]any{"table": stubTable("t"), "ops": many}),
			http.StatusBadRequest, codeInvalidRequest, &long)
		if long.Error.Field != "ops" || long.Error.Limit != 64 {
			t.Fatalf("too many operations: %+v", long.Error)
		}
		// A part that is no longer what the page showed.
		e.want(e.do("POST", base+"/tables/plan", map[string]any{"table": stubTable("t"), "ops": []any{
			map[string]any{"kind": "table_comment", "comment": "a", "was_comment": "not this"}}}),
			http.StatusConflict, "structure_changed", nil)
		// A table changed elsewhere between the plan and the run.
		var p tablePlanJSON
		e.want(e.do("POST", base+"/tables/plan", map[string]any{"table": stubTable(coretest.Stale), "ops": []any{
			map[string]any{"kind": "table_comment", "comment": "a"}}}), http.StatusOK, "", &p)
		e.want(e.do("POST", base+"/tables/run", map[string]string{"plan": p.Plan}), http.StatusConflict, "structure_changed", nil)
		// A lock.
		e.want(e.do("POST", base+"/tables/plan", map[string]any{"table": stubTable("locked"), "ops": []any{
			map[string]any{"kind": "table_comment", "comment": "a"}}}), http.StatusConflict, "locked", nil)
		e.want(e.do("POST", base+"/tables/describe", stubTable("locked")), http.StatusConflict, "locked", nil)
		// A plan of rows is not run as a structure change.
		var rows planJSON
		e.want(e.do("POST", base+"/changes/plan", map[string]any{"relation": stubTable("t"), "kind": "delete",
			"rows": []any{row("1", "a")}}), http.StatusOK, "", &rows)
		e.want(e.do("POST", base+"/tables/run", map[string]string{"plan": rows.Plan}), http.StatusNotFound, codeNotFound, nil)
		e.want(e.do("POST", base+"/changes/run", map[string]string{"plan": rows.Plan}), http.StatusOK, "", nil)
	})
}

// A connection that does not offer structure changes refuses each of their
// routes, though its session implements them.
func TestAConnectionWithoutStructureChangesRefusesThem(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	var c connectionJSON
	e.want(e.do("POST", "/api/v1/connections", map[string]any{"name": "narrow", "driver": coretest.ID,
		"values":  map[string]string{"via": "network", "host": "db", "port": "1", "user": coretest.NarrowUser},
		"secrets": map[string]string{"password": coretest.Password}}), http.StatusCreated, "", &c)
	base := "/api/v1/connections/" + c.ID
	for path, body := range map[string]any{
		"/tables/form":     map[string]any{"path": []string{"app"}},
		"/tables/describe": stubTable("t"),
		"/tables/plan":     map[string]any{"table": stubTable("t"), "ops": []any{map[string]any{"kind": "rename_table", "name": "u"}}},
	} {
		e.want(e.do("POST", base+path, body), http.StatusUnprocessableEntity, string(engine.CodeNotSupported), nil)
	}
}
