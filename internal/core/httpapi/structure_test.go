package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

func stubTable(name string) map[string]any {
	return map[string]any{"path": []string{"app"}, "kind": "table", "name": name}
}

func TestTheDriversDeclareTheirSectionsAndKinds(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	var drivers []driverJSON
	e.want(e.do("GET", "/api/v1/drivers", nil), http.StatusOK, "", &drivers)
	if len(drivers) != 1 || len(drivers[0].Sections) != 5 || len(drivers[0].OwnKinds) != 1 {
		t.Fatalf("drivers: %+v", drivers)
	}
	d := drivers[0]
	idx := d.Sections[0]
	if idx.ID != string(engine.StructureIndexes) || idx.Title != "" || strings.Join(idx.Kinds, ",") != "table,stub:shelf" ||
		idx.Columns[0].Key != "name" || idx.Columns[0].Kind != "text" || len(idx.Columns[1].Words) != 1 ||
		idx.Columns[1].Words[0].Word != "stub:hash" || idx.Columns[1].Words[0].Title != "stub.hash" ||
		idx.Columns[4].Key != "stub:size" || idx.Columns[4].Title != "stub.size" || idx.Columns[4].Kind != "bytes" {
		t.Errorf("the indexes section: %+v", idx)
	}
	if own := d.Sections[4]; own.ID != "stub:pages" || own.Title != "stub.pages" {
		t.Errorf("the own section: %+v", own)
	}
	if k := d.OwnKinds[0]; k.Kind != "stub:shelf" || k.Title != "stub.shelf" || k.Group != "stub.shelves" {
		t.Errorf("the own kind: %+v", k)
	}
	var texts map[string]string
	e.want(e.do("GET", "/api/v1/texts/tr", nil), http.StatusOK, "", &texts)
	for _, key := range []string{"stub.pages", "stub.size", "stub.shelf", "stub.shelves", "stub.hash", "stub.engine", "stub.unread"} {
		if texts[key] == "" {
			t.Errorf("the text %q is not served", key)
		}
	}
}

func TestTheStructureIsReadInParts(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	base := "/api/v1/connections/" + e.connection()

	var kinds kindsJSON
	e.want(e.do("POST", base+"/kinds", map[string]any{"path": []string{"app"}}), http.StatusOK, "", &kinds)
	if len(kinds.Kinds) != 3 || kinds.Kinds[0] != (kindCountJSON{"table", 1}) || kinds.Kinds[2] != (kindCountJSON{"stub:shelf", 0}) {
		t.Errorf("kinds: %+v", kinds)
	}

	var outline outlineJSON
	e.want(e.do("POST", base+"/outline", stubTable("t")), http.StatusOK, "", &outline)
	if len(outline.Parts) != 5 || outline.Parts[0].Section != "structure.indexes" || *outline.Parts[0].Count != 2 ||
		outline.Parts[2].Count != nil || outline.Parts[4].Section != "stub:pages" {
		t.Errorf("outline: %+v", outline)
	}
	rec := e.do("POST", base+"/outline", stubTable("t"))
	if !strings.Contains(rec.Body.String(), `{"section":"structure.referencing","count":null}`) {
		t.Errorf("a part without a count: %s", rec.Body.String())
	}
	e.want(e.do("POST", base+"/outline", stubTable("v")), http.StatusOK, "", &outline)
	if outline.Parts == nil || len(outline.Parts) != 0 {
		t.Errorf("a view's outline: %+v", outline)
	}

	var facts factsJSON
	e.want(e.do("POST", base+"/facts", stubTable("t")), http.StatusOK, "", &facts)
	if len(facts.Facts) != 6 || facts.Facts[0].Key != "owner" || facts.Facts[0].Value.Text != "ada" || !facts.Facts[0].Heading ||
		facts.Facts[1].Kind != "number" || facts.Facts[1].Value.Text != "48210" ||
		!facts.Facts[2].Value.Null || facts.Facts[2].Note != "locked" ||
		facts.Facts[4].Title != "stub.engine" || facts.Facts[5].Note != "stub.unread" {
		t.Errorf("facts: %+v", facts)
	}

	var page sectionJSON
	e.want(e.do("POST", base+"/section", map[string]any{"object": stubTable("t"), "section": "structure.indexes"}), http.StatusOK, "", &page)
	if len(page.Rows) != 2 || page.More || page.Rows[0].Key != "a" || page.Rows[0].Cells["kind"].Text != "primary" ||
		strings.Join(page.Rows[0].Cells["columns"].Names, ",") != "id" || page.Rows[0].Cells["stub:size"].Text != "8192" ||
		page.Rows[1].Cells["kind"].Text != "stub:hash" || !page.Rows[1].Cells["definition"].Null {
		t.Errorf("indexes: %+v", page)
	}
	e.want(e.do("POST", base+"/section", map[string]any{"object": stubTable("t"), "section": "structure.indexes", "after": "a"}),
		http.StatusOK, "", &page)
	if len(page.Rows) != 1 || page.Rows[0].Key != "b" {
		t.Errorf("the page after a: %+v", page)
	}
	e.want(e.do("POST", base+"/section", map[string]any{"object": stubTable("t"), "section": "structure.foreign_keys"}),
		http.StatusOK, "", &page)
	if ref := page.Rows[0].Cells["target"].Ref; ref == nil || ref.Name != "t" || strings.Join(ref.Path, "/") != "app" || ref.Kind != "table" {
		t.Errorf("a reference: %+v", page.Rows[0])
	}
	e.want(e.do("POST", base+"/section", map[string]any{"object": stubTable("t"), "section": "structure.checks"}),
		http.StatusOK, "", &page)
	if page.Rows == nil || len(page.Rows) != 0 || page.More {
		t.Errorf("an empty section: %+v", page)
	}
	e.want(e.do("POST", base+"/section", map[string]any{"object": stubTable("t"), "section": "stub:pages"}), http.StatusOK, "", &page)
	if len(page.Rows) != 3 {
		t.Errorf("the own section: %+v", page)
	}

	// What a description adds to a column.
	var described describeJSON
	e.want(e.do("POST", base+"/describe", stubTable("t")), http.StatusOK, "", &described)
	id := described.Columns[0]
	if id.Identity != "by_default" || id.Collation != "binary" || id.Charset != "bytes" || !id.KeysCut || len(id.Keys) != 2 ||
		id.Keys[0] != (columnKeyJSON{Kind: "primary", Constraint: "t_pkey"}) || id.Keys[1].Target == nil ||
		id.Keys[1].Target.Name != "t" || id.Keys[1].TargetColumn != "id" || id.Expression != nil {
		t.Errorf("the described id: %+v", id)
	}
	if name := described.Columns[1]; name.Keys == nil || len(name.Keys) != 0 || name.Identity != "" {
		t.Errorf("the described name: %+v", name)
	}

	// What the API refuses itself.
	e.want(e.do("POST", base+"/section", map[string]any{"object": stubTable("t")}), http.StatusBadRequest, codeInvalidRequest, nil)
	e.want(e.do("POST", base+"/section", map[string]any{"object": stubTable("t"), "section": "structure.indexes",
		"after": strings.Repeat("k", engine.MaxRowKey+1)}), http.StatusBadRequest, codeInvalidRequest, nil)
	for _, section := range []string{"stub:nothing", "structure.read", "tree.browse"} {
		e.want(e.do("POST", base+"/section", map[string]any{"object": stubTable("t"), "section": section}),
			http.StatusUnprocessableEntity, string(engine.CodeNotSupported), nil)
	}
}

func TestAPartTheSessionDoesNotOfferIsNeverShown(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	var c connectionJSON
	e.want(e.do("POST", "/api/v1/connections", map[string]any{"name": "narrow", "driver": coretest.ID,
		"values":  map[string]string{"via": "network", "host": "db", "port": "1", "user": coretest.NarrowUser},
		"secrets": map[string]string{"password": coretest.Password}}), http.StatusCreated, "", &c)
	base := "/api/v1/connections/" + c.ID
	var outline outlineJSON
	e.want(e.do("POST", base+"/outline", stubTable("t")), http.StatusOK, "", &outline)
	for _, p := range outline.Parts {
		if p.Section == string(engine.StructureChecks) {
			t.Errorf("the outline names a section the session does not offer: %+v", outline)
		}
	}
	if len(outline.Parts) != 4 {
		t.Errorf("outline: %+v", outline)
	}
	e.want(e.do("POST", base+"/section", map[string]any{"object": stubTable("t"), "section": "structure.checks"}),
		http.StatusUnprocessableEntity, string(engine.CodeNotSupported), nil)
}

func TestALockIsAConflictAndAnUndescribedErrorIsNotPassedOn(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	base := "/api/v1/connections/" + e.connection()
	calls := []struct{ path string }{{"/kinds"}, {"/outline"}, {"/facts"}, {"/section"}, {"/describe"}}
	body := func(path, name string) any {
		switch path {
		case "/kinds":
			return map[string]any{"path": []string{name}}
		case "/section":
			return map[string]any{"object": stubTable(name), "section": "structure.indexes"}
		}
		return stubTable(name)
	}
	for _, c := range calls {
		var refused errorBody
		e.want(e.do("POST", base+c.path, body(c.path, "locked")), http.StatusConflict, string(engine.CodeLocked), &refused)
		if refused.Error.State != "55P03" || refused.Error.Message == "" {
			t.Errorf("%s: %+v", c.path, refused)
		}
		if c.path == "/describe" {
			continue
		}
		rec := e.do("POST", base+c.path, body(c.path, "undescribed"))
		e.want(rec, http.StatusUnprocessableEntity, string(engine.CodeEngine), nil)
		if strings.Contains(rec.Body.String(), coretest.Undescribed) {
			t.Errorf("%s passed on an undescribed error: %s", c.path, rec.Body.String())
		}
	}
}

func TestASectionPastTheBudgetIsCutAndContinues(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	base := "/api/v1/connections/" + e.connection()
	const most = answerBudget + 64<<10
	seen := map[string]bool{}
	after, pages := "", 0
	for {
		rec := e.do("POST", base+"/section", map[string]any{"object": stubTable("crowd"), "section": "structure.foreign_keys", "after": after})
		var page sectionJSON
		e.want(rec, http.StatusOK, "", &page)
		if rec.Body.Len() > most || len(page.Rows) == 0 && page.More {
			t.Fatalf("page %d: %d bytes, %d rows, more %v", pages, rec.Body.Len(), len(page.Rows), page.More)
		}
		pages++
		for _, r := range page.Rows {
			if seen[r.Key] || r.Key <= after {
				t.Fatalf("the key %q comes twice or out of order", r.Key)
			}
			seen[r.Key] = true
			after = r.Key
			if c := r.Cells["name"]; len(c.Text) != engine.MaxCellText {
				t.Fatalf("a cell of %d bytes", len(c.Text))
			}
		}
		if !page.More {
			break
		}
		if pages > coretest.CrowdRows {
			t.Fatal("the pages do not end")
		}
	}
	if len(seen) != coretest.CrowdRows || pages < 3 {
		t.Errorf("%d rows in %d pages", len(seen), pages)
	}
	t.Logf("%d rows in %d pages", len(seen), pages)
}

// The overheads cost.go counts are at least what the API writes around the
// texts of a column, a key, a cell and a row, with every field at its longest.
func TestTheStructureOverheadsCoverTheirJSON(t *testing.T) {
	expr := ""
	col := columnsJSON([]engine.Column{{Class: engine.ClassDateTimeZone, Filters: engine.Operators(), Identity: engine.IdentityByDefault,
		Expression: &expr, Keys: []engine.ColumnKey{{Kind: engine.KeyPrimary, Target: &engine.Ref{}}}}})[0]
	key := col.Keys[0]
	col.Keys = []columnKeyJSON{}
	col.Settable = &settableJSON{}
	measure := func(v any) int {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return len(b) + 1
	}
	cell := sectionCellJSON{Null: true, Cut: true, Flag: true, Names: []string{}, NamesCut: true, Ref: &refJSON{Path: []string{}}}
	for name, c := range map[string]struct{ got, counted int }{
		"column": {measure(col), engine.ColumnText*0 + 512},
		"key":    {measure(key), 96},
		"cell":   {measure(map[string]sectionCellJSON{"": cell}) + 2, 112},
		"row":    {measure(sectionRowJSON{Cells: map[string]sectionCellJSON{}}), 24},
	} {
		if c.got > c.counted {
			t.Errorf("a %s writes %d bytes around its texts, and is counted %d", name, c.got, c.counted)
		}
	}
	// What a column's keys add to its JSON is at most what they add to its
	// cost, with texts every byte of which the API writes as six.
	long := strings.Repeat("<", 64)
	bare := engine.Column{Name: long}
	keyed := bare
	for range engine.MaxColumnKeys {
		keyed.Keys = append(keyed.Keys, engine.ColumnKey{Kind: engine.KeyForeign, Constraint: long, TargetColumn: long,
			Target: &engine.Ref{Path: engine.Path{long, long}, Kind: engine.KindTable, Name: long}})
	}
	if got, counted := measure(columnsJSON([]engine.Column{keyed})[0])-measure(columnsJSON([]engine.Column{bare})[0]),
		work.ColumnCost(keyed)-work.ColumnCost(bare); got > counted {
		t.Errorf("a column's keys write %d bytes, and are counted %d", got, counted)
	}
}

// The facts the API writes are bounded by the contract (engine.MaxFacts,
// engine.FactsBytes) even when a driver hands out more.
func TestFactsPastTheContractAreCut(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	var out factsJSON
	e.want(e.do("POST", "/api/v1/connections/"+e.connection()+"/facts", stubTable("flood")), http.StatusOK, "", &out)
	total := 0
	for _, f := range out.Facts {
		total += len(f.Key) + len(f.Title) + len(f.Note) + len(f.Value.Text)
	}
	if len(out.Facts) == 0 || len(out.Facts) > engine.MaxFacts || total > engine.FactsBytes || !out.Cut {
		t.Errorf("%d facts of %d bytes, cut %v; the contract allows %d of %d bytes", len(out.Facts), total, out.Cut, engine.MaxFacts, engine.FactsBytes)
	}
}
