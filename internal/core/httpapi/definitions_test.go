package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

func stubView(name string) map[string]any {
	return map[string]any{"path": []string{"app"}, "kind": "view", "name": name, "table": ""}
}

// The routes of a change of a definition: the kinds and a definition in their
// wire shapes; a plan answered with its statements, its notes and whether its
// window is the confirmation; its run by identifier, once, which says what to
// read again; a definition changed elsewhere and a lock are conflicts; a text
// the driver refuses is refused with its position; a request the contract
// refuses is refused with its field; a plan of a table is not run as a change
// of a definition, nor the other way.
func TestADefinitionChangeIsPlannedShownAndRunOnce(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	base := "/api/v1/connections/" + id

	var kinds definitionKindsJSON
	e.want(e.do("POST", base+"/definitions/kinds", map[string]any{"path": []string{"app"}}), http.StatusOK, "", &kinds)
	if len(kinds.Kinds) != 2 || kinds.Kinds[0].Kind != "view" || kinds.Kinds[0].Word != "VIEW" || !kinds.Kinds[0].Replace ||
		!kinds.Kinds[0].Rename || kinds.Kinds[0].OnTable || kinds.Kinds[1].Kind != "trigger" || !kinds.Kinds[1].OnTable ||
		kinds.Kinds[0].Start == "" {
		t.Fatalf("kinds: %+v", kinds)
	}
	var def definitionJSON
	e.want(e.do("POST", base+"/definitions/read", map[string]any{"object": stubView("v")}), http.StatusOK, "", &def)
	if def.Object == nil || def.Object.Name != "v" || def.Text != "CREATE OR REPLACE VIEW v AS SELECT 1" || def.Mark != "m1" ||
		!def.InPlace || len(def.Notes) != 1 || def.Notes[0] != "stub.change.note" {
		t.Fatalf("definition: %+v", def)
	}
	raw := e.do("POST", base+"/definitions/read", map[string]any{"object": stubView("v")}).Body.Bytes()
	var shape map[string]any
	if err := json.Unmarshal(raw, &shape); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"object", "text", "mark", "in_place", "runs_as", "notes"} {
		if _, ok := shape[key]; !ok {
			t.Fatalf("the definition has no %q: %s", key, raw)
		}
	}

	t.Run("a replace shows the text as written and runs once", func(t *testing.T) {
		text := "CREATE OR REPLACE VIEW v AS SELECT 2 -- ;DROP"
		var p definitionPlanJSON
		e.want(e.do("POST", base+"/definitions/plan", map[string]any{"op": "replace", "object": stubView("v"), "mark": "m1",
			"text": text}), http.StatusOK, "", &p)
		if p.Plan == "" || p.ExpiresIn != 120 || p.Confirms || !p.AllOrNothing || p.Op != "replace" || len(p.Statements) != 2 ||
			p.Statements[0].Effect != "session" || p.Statements[1].Text != text || p.Statements[1].Effect != "structure" ||
			len(p.Statements[1].Params) != 0 || p.Object == nil || p.Object.Name != "v" || p.Notes == nil {
			t.Fatalf("plan: %+v", p)
		}
		runs := e.drv.DefinitionRuns()
		// A plan of a definition is neither a plan of rows nor of a table.
		e.want(e.do("POST", base+"/changes/run", map[string]string{"plan": p.Plan}), http.StatusNotFound, codeNotFound, nil)
		e.want(e.do("POST", base+"/tables/run", map[string]string{"plan": p.Plan}), http.StatusNotFound, codeNotFound, nil)
		var done definitionResultJSON
		e.want(e.do("POST", base+"/definitions/run", map[string]string{"plan": p.Plan}), http.StatusOK, "", &done)
		if len(done.Container) != 1 || done.Container[0] != "app" || done.Object == nil || done.Object.Name != "v" ||
			done.Warnings == nil || done.WarningsCut {
			t.Fatalf("result: %+v", done)
		}
		e.want(e.do("POST", base+"/definitions/run", map[string]string{"plan": p.Plan}), http.StatusNotFound, codeNotFound, nil)
		if got := e.drv.DefinitionRuns() - runs; got != 1 {
			t.Fatalf("the engine saw %d runs, want 1", got)
		}
	})

	t.Run("a text whose effect the driver cannot tell confirms", func(t *testing.T) {
		var p definitionPlanJSON
		e.want(e.do("POST", base+"/definitions/plan", map[string]any{"op": "replace", "object": stubView("v"), "mark": "m1",
			"text": "CREATE OR REPLACE VIEW v AS SELECT 1 -- UNKNOWN"}), http.StatusOK, "", &p)
		if !p.Confirms || len(p.Statements) != 2 || p.Statements[1].Effect != "unknown" {
			t.Fatalf("plan: %+v", p)
		}
	})

	t.Run("a drop confirms and names no object, a rename the new name, a make the object made", func(t *testing.T) {
		var p definitionPlanJSON
		e.want(e.do("POST", base+"/definitions/plan", map[string]any{"op": "drop", "object": stubView("v"), "mark": "m1"}),
			http.StatusOK, "", &p)
		if !p.Confirms || p.Statements[0].Effect != "destructive" || len(p.Notes) != 1 {
			t.Fatalf("plan: %+v", p)
		}
		var done definitionResultJSON
		e.want(e.do("POST", base+"/definitions/run", map[string]string{"plan": p.Plan}), http.StatusOK, "", &done)
		if done.Object != nil {
			t.Fatalf("a drop names an object: %+v", done)
		}
		e.want(e.do("POST", base+"/definitions/plan", map[string]any{"op": "rename", "object": stubView("v"), "mark": "m1",
			"name": "w"}), http.StatusOK, "", &p)
		if p.Confirms {
			t.Fatalf("a rename confirms: %+v", p)
		}
		e.want(e.do("POST", base+"/definitions/run", map[string]string{"plan": p.Plan}), http.StatusOK, "", &done)
		if done.Object == nil || done.Object.Name != "w" || done.Object.Kind != "view" {
			t.Fatalf("result: %+v", done)
		}
		e.want(e.do("POST", base+"/definitions/plan", map[string]any{"op": "make",
			"object": map[string]any{"path": []string{"app"}, "kind": "view"}, "text": "CREATE VIEW made AS SELECT 1"}),
			http.StatusOK, "", &p)
		if p.Object == nil || p.Object.Name != "made" {
			t.Fatalf("plan: %+v", p)
		}
	})

	t.Run("refusals", func(t *testing.T) {
		// The driver's refusal of a text, with its position.
		var bad errorBody
		rec := e.do("POST", base+"/definitions/plan", map[string]any{"op": "replace", "object": stubView("v"), "mark": "m1",
			"text": "DROP VIEW v"})
		e.want(rec, http.StatusUnprocessableEntity, string(engine.CodeTextRefused), &bad)
		if bad.Error.Position != 0 || !strings.Contains(bad.Error.Message, "nothing was sent") {
			t.Fatalf("refusal: %s", rec.Body.String())
		}
		// The contract's refusals, with their field.
		for field, body := range map[string]map[string]any{
			"op":     {"op": "alter", "object": stubView("v"), "mark": "m1"},
			"object": {"op": "drop", "object": map[string]any{"path": []string{"app"}, "kind": "table", "name": "t"}, "mark": "m1"},
			"mark":   {"op": "drop", "object": stubView("v")},
			"text":   {"op": "drop", "object": stubView("v"), "mark": "m1", "text": "CREATE VIEW v AS SELECT 1"},
			"name":   {"op": "rename", "object": stubView("v"), "mark": "m1", "name": "v"},
		} {
			rec := e.do("POST", base+"/definitions/plan", body)
			var refused errorBody
			e.want(rec, http.StatusBadRequest, codeInvalidRequest, &refused)
			if refused.Error.Field != field {
				t.Errorf("%s: %s", field, rec.Body.String())
			}
		}
		// A trigger is renamed nowhere on the stub.
		e.want(e.do("POST", base+"/definitions/plan", map[string]any{"op": "rename",
			"object": map[string]any{"path": []string{"app"}, "kind": "trigger", "name": "tr", "table": "t"}, "mark": "m1", "name": "x"}),
			http.StatusUnprocessableEntity, string(engine.CodeNotSupported), nil)
		// An unknown field of the body: the browser never sends SQL of its
		// own beside the text.
		e.want(e.do("POST", base+"/definitions/plan", map[string]any{"op": "drop", "object": stubView("v"), "mark": "m1",
			"sql": "DROP VIEW v CASCADE"}), http.StatusBadRequest, codeInvalidRequest, nil)
		// An object that is no longer what was read.
		e.want(e.do("POST", base+"/definitions/plan", map[string]any{"op": "drop", "object": stubView("v"), "mark": "m2"}),
			http.StatusConflict, "structure_changed", nil)
		// An object changed elsewhere between the plan and the run.
		var p definitionPlanJSON
		e.want(e.do("POST", base+"/definitions/plan", map[string]any{"op": "drop", "object": stubView(coretest.Stale), "mark": "m1"}),
			http.StatusOK, "", &p)
		e.want(e.do("POST", base+"/definitions/run", map[string]string{"plan": p.Plan}), http.StatusConflict, "structure_changed", nil)
		// A lock.
		e.want(e.do("POST", base+"/definitions/plan", map[string]any{"op": "drop", "object": stubView("locked"), "mark": "m1"}),
			http.StatusConflict, "locked", nil)
		e.want(e.do("POST", base+"/definitions/read", map[string]any{"object": stubView("locked")}), http.StatusConflict, "locked", nil)
		e.want(e.do("POST", base+"/definitions/kinds", map[string]any{"path": []string{"locked"}}), http.StatusConflict, "locked", nil)
		// A plan of a table is not run as a change of a definition.
		var table tablePlanJSON
		e.want(e.do("POST", base+"/tables/plan", map[string]any{"table": stubTable("t"),
			"ops": []any{map[string]any{"kind": "rename_table", "name": "u"}}}), http.StatusOK, "", &table)
		e.want(e.do("POST", base+"/definitions/run", map[string]string{"plan": table.Plan}), http.StatusNotFound, codeNotFound, nil)
		e.want(e.do("POST", base+"/tables/run", map[string]string{"plan": table.Plan}), http.StatusOK, "", nil)
	})
}

// A connection that does not offer changes of definitions refuses each of
// their routes, though its session implements them, and runs nothing.
func TestAConnectionWithoutDefinitionChangesRefusesThem(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	var c connectionJSON
	e.want(e.do("POST", "/api/v1/connections", map[string]any{"name": "narrow", "driver": coretest.ID,
		"values":  map[string]string{"via": "network", "host": "db", "port": "1", "user": coretest.NarrowUser},
		"secrets": map[string]string{"password": coretest.Password}}), http.StatusCreated, "", &c)
	base := "/api/v1/connections/" + c.ID
	for path, body := range map[string]any{
		"/definitions/kinds": map[string]any{"path": []string{"app"}},
		"/definitions/read":  map[string]any{"object": stubView("v")},
		"/definitions/plan":  map[string]any{"op": "drop", "object": stubView("v"), "mark": "m1"},
	} {
		e.want(e.do("POST", base+path, body), http.StatusUnprocessableEntity, string(engine.CodeNotSupported), nil)
	}
}
