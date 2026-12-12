package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// A relation's caution comes with its description, its owners cut to the
// contract's bound; a read and a count without its token are refused with
// caution (409), carrying the caution; with the token they are answered, the
// token passed to the driver as sent; a token longer than any is refused
// before the driver is asked. A relation without a caution describes with
// "caution": null.
func TestACautionHoldsAReadUntilItsTokenIsSent(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	base := "/api/v1/connections/" + e.connection()
	rel := stubTable(coretest.Cautioned)

	var described describeJSON
	e.want(e.do("POST", base+"/describe", rel), http.StatusOK, "", &described)
	c := described.Caution
	if c == nil || len(c.Owners) != engine.MaxCautionOwners || !c.OwnersCut || c.Owners[0] != coretest.CautionOwners[0] ||
		c.Reason != "stub.caution" || c.Token != coretest.CautionToken {
		t.Fatalf("the caution: %+v", c)
	}

	var refused errorBody
	e.want(e.do("POST", base+"/read", map[string]any{"relation": rel}), http.StatusConflict, string(engine.CodeCaution), &refused)
	if r := refused.Error.Caution; r == nil || r.Token != coretest.CautionToken || len(r.Owners) != engine.MaxCautionOwners || !r.OwnersCut {
		t.Fatalf("the refusal's caution: %+v", r)
	}
	e.want(e.do("POST", base+"/count", map[string]any{"relation": rel}), http.StatusConflict, string(engine.CodeCaution), &refused)
	if refused.Error.Caution == nil {
		t.Fatal("the count's refusal carries no caution")
	}
	e.want(e.do("POST", base+"/read", map[string]any{"relation": rel, "acknowledged": "other"}),
		http.StatusConflict, string(engine.CodeCaution), nil)

	var read readJSON
	e.want(e.do("POST", base+"/read", map[string]any{"relation": rel, "acknowledged": coretest.CautionToken}), http.StatusOK, "", &read)
	if len(read.Rows) != 1 {
		t.Fatalf("the acknowledged read: %+v", read)
	}
	sessions := e.drv.Sessions()
	if got := sessions[len(sessions)-1].LastRead().Acknowledged; got != coretest.CautionToken {
		t.Fatalf("the driver was asked with the acknowledgement %q", got)
	}
	var count countJSON
	e.want(e.do("POST", base+"/count", map[string]any{"relation": rel, "acknowledged": coretest.CautionToken}), http.StatusOK, "", &count)
	if count.Rows != 1 {
		t.Fatalf("the acknowledged count: %+v", count)
	}

	long := strings.Repeat("a", engine.MaxCautionToken+1)
	var tooLong errorBody
	e.want(e.do("POST", base+"/read", map[string]any{"relation": rel, "acknowledged": long}), http.StatusBadRequest, codeInvalidRequest, &tooLong)
	if tooLong.Error.Field != "acknowledged" || tooLong.Error.Limit != engine.MaxCautionToken {
		t.Fatalf("a token too long: %+v", tooLong.Error)
	}
	e.want(e.do("POST", base+"/count", map[string]any{"relation": rel, "acknowledged": long}), http.StatusBadRequest, codeInvalidRequest, nil)

	rec := e.do("POST", base+"/describe", stubTable("t"))
	e.want(rec, http.StatusOK, "", nil)
	if !strings.Contains(rec.Body.String(), `"caution":null`) {
		t.Fatalf("a relation without a caution: %s", rec.Body.String())
	}
}

// Every reading route asked with "open_only" answers not_open on a connection
// that is not open, and signs in to nothing; on an unknown connection it
// answers not_found; once the connection is open, the same requests are
// answered, still without a second sign-in.
func TestOpenOnlyNeverSignsIn(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	base := "/api/v1/connections/" + id
	table := stubTable("t")
	with := func(body map[string]any) map[string]any {
		out := map[string]any{"open_only": true}
		for k, v := range body {
			out[k] = v
		}
		return out
	}
	routes := []struct {
		route string
		body  map[string]any
	}{
		{"list", map[string]any{"path": []string{"app"}}},
		{"kinds", map[string]any{"path": []string{"app"}}},
		{"outline", table},
		{"facts", table},
		{"section", map[string]any{"object": table, "section": string(engine.StructureIndexes)}},
		{"describe", table},
		{"read", map[string]any{"relation": table}},
		{"count", map[string]any{"relation": table}},
	}
	for _, r := range routes {
		e.want(e.do("POST", base+"/"+r.route, with(r.body)), http.StatusConflict, codeNotOpen, nil)
		e.want(e.do("POST", "/api/v1/connections/unknown/"+r.route, with(r.body)), http.StatusNotFound, codeNotFound, nil)
	}
	if n := e.drv.Opens(); n != 0 {
		t.Fatalf("asked with open_only, the tool signed in %d times", n)
	}
	e.want(e.do("POST", base+"/open", nil), http.StatusOK, "", nil)
	for _, r := range routes {
		e.want(e.do("POST", base+"/"+r.route, with(r.body)), http.StatusOK, "", nil)
	}
	if n := e.drv.Opens(); n != 1 {
		t.Fatalf("the open connection was signed in to %d times", n)
	}
}

// secret_required says what is true of the field: a required secret is sent
// again, and cannot be cleared; another may be cleared with "". A stored
// secret that is too long is named by its key, also where the key holds a
// digit, as a driver's form key may.
func TestTheSecretMessagesSayWhatIsTrue(t *testing.T) {
	rec := httptest.NewRecorder()
	fail(rec, &secretRequired{field: "password", required: true})
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "cannot be cleared") ||
		strings.Contains(rec.Body.String(), `send \"\"`) || !strings.Contains(rec.Body.String(), `"field":"password"`) {
		t.Fatalf("a required secret: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	fail(rec, &secretRequired{field: "key", required: false})
	if !strings.Contains(rec.Body.String(), `send \"\" to clear it`) {
		t.Fatalf("a secret that is not required: %s", rec.Body.String())
	}
	rec = httptest.NewRecorder()
	fail(rec, &standalone.TooLongError{Field: "key2", Limit: standalone.MaxSecretBytes, Stored: true})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"field":"key2"`) ||
		!strings.Contains(rec.Body.String(), `the field \"key2\" holds a stored secret`) {
		t.Fatalf("a stored secret too long under a key with a digit: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	fail(rec, &standalone.TooLongError{Field: "Not A Key", Limit: standalone.MaxSecretBytes, Stored: true})
	if strings.Contains(rec.Body.String(), `"field"`) || strings.Contains(rec.Body.String(), "Not A Key") {
		t.Fatalf("a key that is no form key is named: %s", rec.Body.String())
	}
}

// The longest routine names an engine can have, nearly all quotes that JSON
// writes as two bytes each, are held to the answer's budget like any listing:
// each page is cut within it and says so, and the pages together hold every
// name once, in order.
func TestTheLongestNamesAreHeldToTheBudget(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	base := "/api/v1/connections/" + e.connection()
	const most = answerBudget + 64<<10
	var names []string
	after := ""
	for pages := 0; ; pages++ {
		if pages > coretest.LongestNames {
			t.Fatal("the pages do not end")
		}
		rec := e.do("POST", base+"/list", map[string]any{"path": []string{"longest names"}, "after": after})
		var list listJSON
		e.want(rec, http.StatusOK, "", &list)
		if rec.Body.Len() > most || len(list.Objects) == 0 {
			t.Fatalf("a page of the longest names: %d objects, %d bytes", len(list.Objects), rec.Body.Len())
		}
		for _, o := range list.Objects {
			if len(o.Name) != coretest.LongestName {
				t.Fatalf("a name of %d bytes", len(o.Name))
			}
			names = append(names, o.Name)
		}
		if pages == 0 && !list.More {
			t.Fatal("the first page holds every longest name, past the budget")
		}
		if !list.More {
			break
		}
		after = list.Objects[len(list.Objects)-1].Name
	}
	if len(names) != coretest.LongestNames {
		t.Fatalf("%d names in all, want %d", len(names), coretest.LongestNames)
	}
	for i := 1; i < len(names); i++ {
		if !engine.NameLess(names[i-1], names[i]) {
			t.Fatalf("the names are out of order at %d", i)
		}
	}
}
