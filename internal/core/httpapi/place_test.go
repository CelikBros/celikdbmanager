package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The confirmation names where the statements would run now, as the server
// says, apart from where the console was opened.
func TestAConfirmationNamesThePlaceItWouldRunIn(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	console := e.console(e.connection())
	e.want(e.do("POST", console+"/run", map[string]string{"script": "move path other s2; move search s2 public; move user admin"}), http.StatusOK, "", nil)
	rec := e.do("POST", console+"/run", map[string]string{"script": "drop table t"})
	var asked targetAnswer
	e.want(rec, http.StatusConflict, codeConfirmationRequired, &asked)
	p := asked.Target.Place
	if p == nil || !slices.Equal(p.Path, []string{"other", "s2"}) || !slices.Equal(p.Search, []string{"s2", "public"}) || p.User != "admin" {
		t.Fatalf("the place: %+v", p)
	}
	if !slices.Equal(asked.Target.OpenedPath, []string{"app"}) {
		t.Fatalf("the opened path: %v", asked.Target.OpenedPath)
	}
	if strings.Contains(rec.Body.String(), "place_unknown") {
		t.Fatalf("a known place said as unknown too: %s", rec.Body.String())
	}
}

// When the server does not say where, the answer says why, and no place.
// What the driver's error said is not passed on (the stub's holds the
// password; the harness checks every answer for it).
func TestAConfirmationSaysWhenThePlaceIsNotKnown(t *testing.T) {
	for _, c := range []struct {
		mode coretest.PlaceMode
		want string
	}{{coretest.PlaceNotNow, "not_now"}, {coretest.PlaceFails, "error"}} {
		e := newEnv(t, nil)
		e.setUp()
		console := e.console(e.connection())
		e.drv.SetPlace(c.mode)
		rec := e.do("POST", console+"/run", map[string]string{"script": "drop table t"})
		var asked targetAnswer
		e.want(rec, http.StatusConflict, codeConfirmationRequired, &asked)
		var raw struct {
			Target map[string]json.RawMessage `json:"target"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &raw)
		if asked.Target.PlaceUnknown != c.want || raw.Target["place"] != nil || strings.Contains(rec.Body.String(), "could not ask") {
			t.Fatalf("%s: %s", c.want, rec.Body.String())
		}
		// Confirmed while it is still not known for the same reason, it runs:
		// the person was told it is not known.
		e.want(e.do("POST", console+"/run", map[string]string{"script": "drop table t", "confirmation": asked.Confirmation}), http.StatusOK, "", nil)
	}
}

// The review's run with the stub: a console moves, is asked to drop a table,
// and moves again before the confirmation is sent. The confirmed call is asked
// again with the place it moved to, and nothing is dropped; confirmed there,
// it runs.
func TestAConfirmedRunAfterAMoveIsAskedAgain(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	console := e.console(e.connection())
	e.want(e.do("POST", console+"/run", map[string]string{"script": "move path b"}), http.StatusOK, "", nil)
	var asked targetAnswer
	e.want(e.do("POST", console+"/run", map[string]string{"script": "drop table t"}), http.StatusConflict, codeConfirmationRequired, &asked)
	if asked.Target.Place == nil || !slices.Equal(asked.Target.Place.Path, []string{"b"}) {
		t.Fatalf("the place: %+v", asked.Target.Place)
	}
	e.want(e.do("POST", console+"/run", map[string]string{"script": "move path c"}), http.StatusOK, "", nil)
	var again targetAnswer
	e.want(e.do("POST", console+"/run", map[string]string{"script": "drop table t", "confirmation": asked.Confirmation}),
		http.StatusConflict, codeConfirmationRequired, &again)
	if again.Target.Place == nil || !slices.Equal(again.Target.Place.Path, []string{"c"}) {
		t.Fatalf("asked again with the place %+v", again.Target.Place)
	}
	for _, st := range e.ran() {
		if strings.HasPrefix(st, "drop") {
			t.Fatal("the table was dropped after the console moved")
		}
	}
	e.want(e.do("POST", console+"/run", map[string]string{"script": "drop table t", "confirmation": again.Confirmation}), http.StatusOK, "", nil)
}

// The wire says only one of the two markers, whatever the core's Where holds:
// nothing else it might carry is passed on.
func TestOnlyTheTwoMarkersAreSaid(t *testing.T) {
	for unknown, want := range map[string]string{
		work.PlaceNotNow: "not_now", work.PlaceError: "error", "": "error",
		"password authentication failed for " + coretest.Password: "error",
	} {
		got := toTargetJSON(&work.ConfirmationRequired{Where: work.Where{Unknown: unknown}})
		if got.Place != nil || got.PlaceUnknown != want {
			t.Fatalf("%q: %+v", unknown, got)
		}
	}
}

// The engine's "not now" is answered as a conflict under its own code, never
// as an engine error of no known kind.
func TestNotNowIsAConflict(t *testing.T) {
	rec := httptest.NewRecorder()
	fail(rec, &engine.Error{Code: engine.CodeNotNow, Message: "a statement of this console is running", Position: -1})
	var body struct{ Error apiError }
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != http.StatusConflict || body.Error.Code != "not_now" {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}
