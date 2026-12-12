package httpapi

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// ran returns every statement the stub's consoles ran.
func (e *env) ran() []string {
	var out []string
	for _, s := range e.drv.Sessions() {
		for _, c := range s.Consoles() {
			out = append(out, c.Ran()...)
		}
	}
	return out
}

func TestAScriptOfTooManyStatementsIsRefusedBeforeAnythingRuns(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	console := e.console(e.connection())

	long := strings.Repeat("select 1;", work.MaxStatements+1)
	e.want(e.do("POST", console+"/run", map[string]string{"script": long}), http.StatusUnprocessableEntity, codeScriptTooLong, nil)
	// One that also asks for confirmation is refused the same way.
	e.want(e.do("POST", console+"/run", map[string]string{"script": long + "drop table t"}), http.StatusUnprocessableEntity, codeScriptTooLong, nil)
	if n := len(e.ran()); n != 0 {
		t.Fatalf("%d statements of a refused script ran", n)
	}

	var ran runJSON
	e.want(e.do("POST", console+"/run", map[string]string{"script": strings.Repeat("select 1;", work.MaxStatements)}), http.StatusOK, "", &ran)
	if len(ran.Results) != work.MaxStatements {
		t.Fatalf("%d results for %d statements", len(ran.Results), work.MaxStatements)
	}
}

func TestARunStopsWhereItsResultsPassTheBudget(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	console := e.console(e.connection())

	// Each statement returns 900 rows of one 4096-byte cell: about 3.6 MiB,
	// so the fifth passes the 16 MiB of a run.
	const rows, size = 900, 4096
	statement := "wide 900 4096"
	script := strings.Repeat(statement+";", 6) + "select 1"
	rec := e.do("POST", console+"/run", map[string]string{"script": script})
	var ran runJSON
	e.want(rec, http.StatusOK, "", &ran)

	// Everything in the answer counts: the texts of all seven statements,
	// and for each result its own cost, its column and its rows.
	rowCost := work.RowCost([]engine.Value{{Text: strings.Repeat("w", size)}})
	perResult := 128 + work.ColumnCost(engine.Column{Name: "w", Type: "text", Class: engine.ClassText})
	budget := work.RunBudget - (1024 + work.EngineMessageBytes) - 6*(160+len(statement)) - (160 + len("select 1"))
	fit := (budget - 4*(perResult+rows*rowCost) - perResult) / rowCost
	if ran.Statements != 7 || len(ran.Results) != 5 {
		t.Fatalf("%d results, want 5: the script went on after the budget was used up", len(ran.Results))
	}
	for i, r := range ran.Results[:4] {
		if r.Error != nil || len(r.Sets) != 1 || len(r.Sets[0].Rows) != rows || r.Sets[0].More {
			t.Fatalf("statement %d: %+v", i+1, r.Error)
		}
	}
	last := ran.Results[4]
	if last.Error == nil || last.Error.Code != codeResultTooLarge || last.Error.Position != -1 ||
		!strings.Contains(last.Error.Message, "not run") {
		t.Fatalf("the statement that passed the budget: %+v", last.Error)
	}
	if len(last.Sets) != 1 || len(last.Sets[0].Rows) != fit || !last.Sets[0].More || last.Sets[0].Columns == nil {
		t.Fatalf("the cut result: %d rows (want %d), more %v", len(last.Sets[0].Rows), fit, last.Sets[0].More)
	}
	for _, st := range e.ran() {
		if st == "select 1" {
			t.Fatal("a statement after the cut ran")
		}
	}
	if n := len(e.ran()); n != 5 {
		t.Fatalf("%d statements ran, want 5", n)
	}
	if rec.Body.Len() > work.RunBudget+1<<20 {
		t.Fatalf("the answer is %d bytes", rec.Body.Len())
	}

	// The console is usable afterwards, with a budget of its own per run.
	e.want(e.do("POST", console+"/run", map[string]string{"script": statement}), http.StatusOK, "", &ran)
	if ran.Results[0].Error != nil || len(ran.Results[0].Sets[0].Rows) != rows {
		t.Fatalf("the next run: %+v", ran.Results[0].Error)
	}
}

func TestAReadPageStopsAtItsBudgetAndSaysWhereToGoOn(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	base := "/api/v1/connections/" + e.connection()
	wide := map[string]any{"path": []string{"app"}, "kind": "table", "name": "wide"}

	row := make([]engine.Value, coretest.WideColumns)
	var cols []engine.Column
	for i := range row {
		row[i] = engine.Value{Text: strings.Repeat("w", coretest.WideCell)}
		cols = append(cols, engine.Column{Name: fmt.Sprintf("c%d", i), Type: "text", Class: engine.ClassText})
	}
	fit := (answerBudget - work.ColumnsCost(cols)) / work.RowCost(row)
	var page readJSON
	e.want(e.do("POST", base+"/read", map[string]any{"relation": wide, "page_size": 500}), http.StatusOK, "", &page)
	if len(page.Rows) != fit || !page.More || !page.SizeLimited || page.NextOffset != int64(fit) {
		t.Fatalf("a page past the budget: %d rows (want %d), more %v, size limited %v, next %d",
			len(page.Rows), fit, page.More, page.SizeLimited, page.NextOffset)
	}
	e.want(e.do("POST", base+"/read", map[string]any{"relation": wide, "page_size": 500, "offset": page.NextOffset}), http.StatusOK, "", &page)
	if len(page.Rows) != coretest.WideRows-fit || page.More || page.SizeLimited || page.NextOffset != coretest.WideRows {
		t.Fatalf("the page after: %d rows, more %v, size limited %v, next %d", len(page.Rows), page.More, page.SizeLimited, page.NextOffset)
	}

	// A page cut by its row count says more without size_limited.
	small := map[string]any{"path": []string{"app"}, "kind": "table", "name": "t"}
	e.want(e.do("POST", base+"/read", map[string]any{"relation": small, "page_size": 2, "offset": 0}), http.StatusOK, "", &page)
	if len(page.Rows) != 2 || !page.More || page.SizeLimited || page.NextOffset != 2 {
		t.Fatalf("a page cut by its size: %+v", page)
	}
	e.want(e.do("POST", base+"/read", map[string]any{"relation": small, "page_size": 2, "offset": 2}), http.StatusOK, "", &page)
	if len(page.Rows) != 1 || page.More || page.NextOffset != 3 || page.Rows[0][0].Text != "3" {
		t.Fatalf("the last page: %+v", page)
	}
}

func TestConsolesAreBoundedPerConnection(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	var consoles []string
	for range work.MaxConsolesPerConnection {
		consoles = append(consoles, e.console(id))
	}
	rec := e.do("POST", "/api/v1/connections/"+id+"/consoles", map[string]any{"path": []string{"app"}})
	var refused errorBody
	e.want(rec, http.StatusConflict, codeTooManyConsoles, &refused)
	if !strings.Contains(refused.Error.Message, "close one") {
		t.Fatalf("the message does not say what to do: %q", refused.Error.Message)
	}
	if n := e.drv.OpenConsoles(); n != work.MaxConsolesPerConnection {
		t.Fatalf("%d engine consoles open", n)
	}
	e.want(e.do("DELETE", consoles[0], nil), http.StatusNoContent, "", nil)
	e.console(id)
}

func TestAGetNeverSignsInToTheDatabase(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	e.want(e.do("GET", "/api/v1/connections/"+id+"/activity", nil), http.StatusConflict, codeNotOpen, nil)
	e.want(e.do("GET", "/api/v1/connections/nope/activity", nil), http.StatusNotFound, codeNotFound, nil)
	if n := len(e.drv.Sessions()); n != 0 {
		t.Fatalf("a GET signed in to the database %d times", n)
	}
	e.want(e.do("POST", "/api/v1/connections/"+id+"/open", nil), http.StatusOK, "", nil)
	e.want(e.do("GET", "/api/v1/connections/"+id+"/activity", nil), http.StatusOK, "", nil)
	e.want(e.do("POST", "/api/v1/connections/"+id+"/close", nil), http.StatusNoContent, "", nil)
	e.want(e.do("GET", "/api/v1/connections/"+id+"/activity", nil), http.StatusConflict, codeNotOpen, nil)
	if n := len(e.drv.Sessions()); n != 1 || e.drv.OpenSessions() != 0 {
		t.Fatalf("%d sign-ins, %d open", n, e.drv.OpenSessions())
	}
}
