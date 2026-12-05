package httpapi

import (
	"net/http"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// row names a row of the stub's table by its key, and the name read of it.
func row(id, name string) map[string]any {
	return map[string]any{"values": []map[string]any{
		{"column": "id", "text": id, "size": len(id)},
		{"column": "name", "text": name, "size": len(name)},
	}}
}

// A description says whether and how rows change where the connection offers
// changes, and null where it does not. A plan is answered with its statements
// and parameters exactly as the driver wrote them, its notes and whether its
// window is the confirmation; it runs once by its identifier, on its own
// connection and in its own sign-in; a field the request gets wrong is
// refused with the field, its index and its bound; a row changed elsewhere
// and a lock are conflicts; a change a caution holds is refused with the
// caution until its token is sent.
func TestAChangeIsPlannedShownAndRunOnce(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	base := "/api/v1/connections/" + id

	var described describeJSON
	e.want(e.do("POST", base+"/describe", stubTable("t")), http.StatusOK, "", &described)
	if ed := described.Editing; ed == nil || !ed.Insert || !ed.Update || !ed.Delete || ed.Reason != "" ||
		len(ed.Notes) != 1 || ed.Notes[0] != "stub.change.note" {
		t.Fatalf("editing: %+v", described.Editing)
	}
	for _, c := range described.Columns {
		if c.Settable == nil || !c.Settable.Insert || !c.Settable.Update || !c.Settable.Text {
			t.Fatalf("the column %s: settable %+v", c.Name, c.Settable)
		}
	}
	e.want(e.do("POST", base+"/describe", stubTable(coretest.Cautioned)), http.StatusOK, "", &described)
	if ed := described.Editing; ed == nil || !ed.Insert || ed.Update || ed.Delete || ed.Reason != "stub.edit.no_key" {
		t.Fatalf("editing of a relation that takes inserts only: %+v", described.Editing)
	}
	var read readJSON
	e.want(e.do("POST", base+"/read", map[string]any{"relation": stubTable("t")}), http.StatusOK, "", &read)
	if rec := e.do("POST", base+"/read", map[string]any{"relation": stubTable("t")}); strings.Contains(rec.Body.String(), `"settable":{`) {
		t.Fatalf("a read's columns say what a change may give them: %s", rec.Body.String())
	}

	t.Run("a delete", func(t *testing.T) {
		var p planJSON
		e.want(e.do("POST", base+"/changes/plan", map[string]any{"relation": stubTable("t"), "kind": "delete",
			"rows": []any{row("1", "a"), row("2", "b")}}), http.StatusOK, "", &p)
		if p.Plan == "" || p.ExpiresIn != 120 || p.Kind != "delete" || p.Rows != 2 || !p.Confirms || !p.AllOrNothing ||
			len(p.Statements) != 1 || p.Statements[0].Effect != "destructive" ||
			p.Statements[0].Text != "DELETE FROM t WHERE id IN ($1, $2)" || len(p.Statements[0].Params) != 2 ||
			p.Statements[0].Params[1] != (paramJSON{Column: "id", Role: "key", Text: "2"}) ||
			len(p.Notes) != 1 || p.Caution != nil || p.Relation == nil || p.Relation.Name != "t" {
			t.Fatalf("plan: %+v", p)
		}
		runs := e.drv.ChangeRuns()
		var done changeResultJSON
		e.want(e.do("POST", base+"/changes/run", map[string]string{"plan": p.Plan}), http.StatusOK, "", &done)
		if done.Kind != "delete" || done.Deleted != 2 || done.Row != nil {
			t.Fatalf("result: %+v", done)
		}
		e.want(e.do("POST", base+"/changes/run", map[string]string{"plan": p.Plan}), http.StatusNotFound, codeNotFound, nil)
		if got := e.drv.ChangeRuns() - runs; got != 1 {
			t.Fatalf("the engine saw %d runs, want 1", got)
		}
	})

	t.Run("an update", func(t *testing.T) {
		var p planJSON
		e.want(e.do("POST", base+"/changes/plan", map[string]any{"relation": stubTable("t"), "kind": "update",
			"rows": []any{row("1", "a")}, "set": []map[string]any{{"column": "name", "text": "b"}}}), http.StatusOK, "", &p)
		if p.Confirms || p.Statements[0].Effect != "write" {
			t.Fatalf("an update's plan: %+v", p)
		}
		var done changeResultJSON
		e.want(e.do("POST", base+"/changes/run", map[string]string{"plan": p.Plan}), http.StatusOK, "", &done)
		if done.Kind != "update" || len(done.Row) != 2 || done.Row[1].Text != "b" || len(done.Columns) != 2 ||
			done.Columns[0].Settable != nil {
			t.Fatalf("result: %+v", done)
		}
	})

	t.Run("a statement of unknown effect", func(t *testing.T) {
		// A statement the driver could not class, and one of an effect the
		// program has no name for, are shown as "unknown", and the plan's
		// window is the confirmation, as for a destructive one.
		for _, text := range []string{coretest.UnknownEffect, coretest.StrangeEffect} {
			var p planJSON
			e.want(e.do("POST", base+"/changes/plan", map[string]any{"relation": stubTable("t"), "kind": "update",
				"rows": []any{row("1", "a")}, "set": []map[string]any{{"column": "name", "text": text}}}), http.StatusOK, "", &p)
			if !p.Confirms || len(p.Statements) != 1 || p.Statements[0].Effect != "unknown" {
				t.Errorf("%s: %+v", text, p)
			}
		}
	})

	t.Run("another connection or sign-in", func(t *testing.T) {
		var p planJSON
		e.want(e.do("POST", base+"/changes/plan", map[string]any{"relation": stubTable("t"), "kind": "delete",
			"rows": []any{row("1", "a")}}), http.StatusOK, "", &p)
		other := "/api/v1/connections/" + e.connection()
		e.want(e.do("POST", other+"/open", nil), http.StatusOK, "", nil)
		runs := e.drv.ChangeRuns()
		e.want(e.do("POST", other+"/changes/run", map[string]string{"plan": p.Plan}), http.StatusNotFound, codeNotFound, nil)
		e.want(e.do("POST", "/api/v1/sign-out", nil), http.StatusNoContent, "", nil)
		e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": adminPassword}), http.StatusNoContent, "", nil)
		e.want(e.do("POST", base+"/open", nil), http.StatusOK, "", nil)
		e.want(e.do("POST", base+"/changes/run", map[string]string{"plan": p.Plan}), http.StatusNotFound, codeNotFound, nil)
		e.want(e.do("POST", base+"/changes/run", map[string]string{"plan": strings.Repeat("a", 65)}), http.StatusNotFound, codeNotFound, nil)
		// A connection the sign-in does not have is answered as such.
		var refused errorBody
		e.want(e.do("POST", "/api/v1/connections/nosuch/changes/run", map[string]string{"plan": p.Plan}), http.StatusNotFound, codeNotFound, &refused)
		if !strings.Contains(refused.Error.Message, "no such connection") {
			t.Errorf("a run on a connection that does not exist: %+v", refused.Error)
		}
		if e.drv.ChangeRuns() != runs {
			t.Fatal("a refused run reached the engine")
		}
	})

	t.Run("the request", func(t *testing.T) {
		var refused errorBody
		plan := func(body map[string]any, status int, code string) {
			t.Helper()
			body["relation"] = stubTable("t")
			refused = errorBody{}
			e.want(e.do("POST", base+"/changes/plan", body), status, code, &refused)
		}
		plan(map[string]any{"kind": "upsert"}, http.StatusBadRequest, codeInvalidRequest)
		if refused.Error.Field != "kind" {
			t.Errorf("a kind not known: %+v", refused.Error)
		}
		var many []any
		for range engine.MaxChangeRows + 1 {
			many = append(many, row("1", "a"))
		}
		plan(map[string]any{"kind": "delete", "rows": many}, http.StatusBadRequest, codeInvalidRequest)
		if refused.Error.Field != "rows" || refused.Error.Limit != engine.MaxChangeRows {
			t.Errorf("too many rows: %+v", refused.Error)
		}
		plan(map[string]any{"kind": "update", "rows": []any{row("1", "a")},
			"set": []map[string]any{{"column": "name", "text": "x"}, {"column": "nosuch", "text": "secret value"}}},
			http.StatusBadRequest, codeInvalidRequest)
		if refused.Error.Field != "set" || refused.Error.Index == nil || *refused.Error.Index != 1 ||
			strings.Contains(refused.Error.Message, "nosuch") || strings.Contains(refused.Error.Message, "secret") {
			t.Errorf("an unknown column: %+v", refused.Error)
		}
		plan(map[string]any{"kind": "delete", "rows": []any{map[string]any{"values": []map[string]any{
			{"column": "id", "text": "1", "size": 1}, {"column": "id", "text": "2", "size": 1}}}}},
			http.StatusBadRequest, codeInvalidRequest)
		if refused.Error.Field != "rows" {
			t.Errorf("a column's value twice: %+v", refused.Error)
		}
		plan(map[string]any{"kind": "insert", "acknowledged": strings.Repeat("a", engine.MaxCautionToken+1)},
			http.StatusBadRequest, codeInvalidRequest)
		if refused.Error.Field != "acknowledged" {
			t.Errorf("a token too long: %+v", refused.Error)
		}
	})

	t.Run("conflicts", func(t *testing.T) {
		var p planJSON
		e.want(e.do("POST", base+"/changes/plan", map[string]any{"relation": stubTable("t"), "kind": "delete",
			"rows": []any{row("1", coretest.Gone)}}), http.StatusOK, "", &p)
		e.want(e.do("POST", base+"/changes/run", map[string]string{"plan": p.Plan}), http.StatusConflict, string(engine.CodeRowChanged), nil)
		e.want(e.do("POST", base+"/changes/run", map[string]string{"plan": p.Plan}), http.StatusNotFound, codeNotFound, nil)
		e.want(e.do("POST", base+"/changes/plan", map[string]any{"relation": stubTable("locked"), "kind": "insert"}),
			http.StatusConflict, string(engine.CodeLocked), nil)
	})

	t.Run("a caution", func(t *testing.T) {
		var refused errorBody
		insert := map[string]any{"relation": stubTable(coretest.Cautioned), "kind": "insert",
			"set": []map[string]any{{"column": "id", "text": "1"}}}
		e.want(e.do("POST", base+"/changes/plan", insert), http.StatusConflict, string(engine.CodeCaution), &refused)
		if refused.Error.Caution == nil || refused.Error.Caution.Token != coretest.CautionToken {
			t.Fatalf("the refusal's caution: %+v", refused.Error)
		}
		insert["acknowledged"] = coretest.CautionToken
		var p planJSON
		e.want(e.do("POST", base+"/changes/plan", insert), http.StatusOK, "", &p)
		if p.Caution == nil || p.Caution.Token != coretest.CautionToken || len(p.Caution.Owners) != engine.MaxCautionOwners {
			t.Fatalf("the plan's caution: %+v", p.Caution)
		}
	})
}

// A connection that does not offer changes describes without "editing" and
// its columns without "settable", and refuses a plan.
func TestAConnectionWithoutChangesOffersNone(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	var c connectionJSON
	e.want(e.do("POST", "/api/v1/connections", map[string]any{"name": "narrow", "driver": coretest.ID,
		"values":  map[string]string{"via": "network", "host": "db", "port": "1", "user": coretest.NarrowUser},
		"secrets": map[string]string{"password": coretest.Password}}), http.StatusCreated, "", &c)
	base := "/api/v1/connections/" + c.ID
	rec := e.do("POST", base+"/describe", stubTable("t"))
	e.want(rec, http.StatusOK, "", nil)
	if !strings.Contains(rec.Body.String(), `"editing":null`) || strings.Contains(rec.Body.String(), `"settable":{`) {
		t.Fatalf("a description without changes: %s", rec.Body.String())
	}
	e.want(e.do("POST", base+"/changes/plan", map[string]any{"relation": stubTable("t"), "kind": "insert"}),
		http.StatusUnprocessableEntity, string(engine.CodeNotSupported), nil)
}
