package httpapi

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/transfer"
)

// blockedMessage is what the program says of a client program the system did
// not let it start, for the stub's program p.
func blockedMessage(p string) string {
	return "the program " + p + " is on this computer, but the system did not let this tool start it; " +
		"a service whose sandbox lets nothing but the tool itself be started refuses it so, and the release's own service unit is one: " +
		"under it export and import do not work, and they work when a person starts the tool directly"
}

// A client program the system does not let the tool start is said as such:
// an export is refused with 422 client_blocked naming the program, with no
// fix, no version and no job; an import fails at the end of its inspection
// with the same code as the job's error, and leaves no file.
func TestABlockedClientIsSaidWithoutAFix(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	runner := standIn("")
	runner.Blocked = map[string]bool{coretest.DumpProgram: true, coretest.LoadProgram: true}
	dir := e.withTransfers(runner, transfer.Limits{})

	rec := e.do("POST", "/api/v1/connections/"+id+"/exports", map[string]any{"path": []string{"app"}})
	e.want(rec, http.StatusUnprocessableEntity, transfer.CodeClientBlocked, nil)
	var raw struct{ Error json.RawMessage }
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if got, want := sortedKeysOf(t, raw.Error), []string{"code", "message", "position", "program", "state"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("the refusal's members %v, want %v: %s", got, want, rec.Body.Bytes())
	}
	var body transferErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if b := body.Error; b.Program != coretest.DumpProgram || b.Fix != "" || b.Found != "" || b.Least != "" ||
		b.Message != blockedMessage(coretest.DumpProgram) || b.State != "" || b.Position != -1 {
		t.Fatalf("error %+v", b)
	}
	var list jobsJSON
	e.want(e.do("GET", "/api/v1/transfers", nil), http.StatusOK, "", &list)
	if len(list.Jobs) != 0 {
		t.Fatalf("a refused export kept a job: %+v", list.Jobs)
	}

	var started jobJSON
	e.want(e.do("POST", "/api/v1/connections/"+id+"/imports", map[string]any{"path": []string{"app"}}), http.StatusCreated, "", &started)
	e.want(e.upload(started.ID, "CREATE TABLE a (b int);\n"), http.StatusAccepted, "", nil)
	j := e.job(started.ID)
	want := failureJSON{Code: transfer.CodeClientBlocked, Message: blockedMessage(coretest.LoadProgram), Program: coretest.LoadProgram,
		Details: []string{}}
	if j.State != "failed" || j.Error == nil || !reflect.DeepEqual(*j.Error, want) || j.Plan != nil || j.Confirmation != "" {
		t.Fatalf("the import %+v, error %+v", j, j.Error)
	}
	if f := dirFiles(t, dir); len(f) != 0 {
		t.Fatalf("files %v", f)
	}
	if len(runner.Runs()) != 0 {
		t.Fatal("a program ran")
	}
}
