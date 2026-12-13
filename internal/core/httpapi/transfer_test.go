package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/transfer"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// standIn is a stand-in runner whose programs are the stub's: the dump writes
// dump, the load reads its input whole.
func standIn(dump string) *transfer.StandIn {
	return &transfer.StandIn{
		Versions: map[string]string{coretest.DumpProgram: "stub-dump 2.1", coretest.LoadProgram: "stub-load 3.0"},
		Do: func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
			if in != nil {
				_, err := io.Copy(io.Discard, in)
				return err
			}
			_, err := io.WriteString(out, dump)
			return err
		},
	}
}

// withTransfers gives an env's server a stand-in runner and a directory of its
// own for the jobs' files.
func (e *env) withTransfers(runner transfer.Runner, limits transfer.Limits) string {
	e.t.Helper()
	dir := e.t.TempDir()
	e.srv.transfer.options = TransferOptions{Dir: dir, Runner: runner, Limits: limits}
	return dir
}

// upload sends a file for import as the screens do.
func (e *env) upload(jid string, body string) *httptest.ResponseRecorder {
	req := e.request("PUT", "/api/v1/transfers/"+jid+"/file", body)
	req.Header.Set("Content-Type", "application/octet-stream")
	return e.send(req)
}

// job reads a job, waiting while it is in a working state.
func (e *env) job(jid string) jobJSON {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var j jobJSON
		e.want(e.do("GET", "/api/v1/transfers/"+jid, nil), http.StatusOK, "", &j)
		if j.State != string(transfer.StateRunning) && j.State != string(transfer.StateInspecting) {
			return j
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("the job stays %s", j.State)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func dirFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// keysOf returns the keys of a JSON object, sorted.
func sortedKeysOf(t *testing.T, data []byte) []string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("%v: %s", err, data)
	}
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var jobKeys = []string{"compress", "confirmation", "connection", "content", "created", "ended", "error", "expires", "file", "id",
	"inspection", "kind", "log", "log_cut", "options", "path", "plan", "progress", "started", "state", "tables"}

// Without a runner the program offers neither export nor import: the forms say
// so, the connection's features say so, and every transfer route answers
// not_supported before it reads anything of the request.
func TestWithoutARunnerTransfersAreNotOffered(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	var forms transferFormsJSON
	e.want(e.do("GET", "/api/v1/transfers/forms", nil), http.StatusOK, "", &forms)
	if forms.Offered {
		t.Fatal("the forms offer transfers without a runner")
	}
	var open openJSON
	e.want(e.do("POST", "/api/v1/connections/"+id+"/open", nil), http.StatusOK, "", &open)
	for _, f := range open.Features {
		if (f.ID == string(engine.TransferExport) || f.ID == string(engine.TransferImport)) && f.Support != "not_supported" {
			t.Fatalf("the connection offers %s without a runner: %+v", f.ID, f)
		}
	}
	jid := strings.Repeat("a", 32)
	for _, r := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/v1/connections/" + id + "/exports", map[string]any{"path": []string{"app"}}},
		{"POST", "/api/v1/connections/" + id + "/exports", "not json"},
		{"POST", "/api/v1/connections/nosuch/imports", map[string]any{"path": []string{"app"}}},
		{"GET", "/api/v1/transfers", nil},
		{"GET", "/api/v1/transfers/" + jid, nil},
		{"GET", "/api/v1/transfers/not-a-job", nil},
		{"GET", "/api/v1/transfers/" + jid + "/file", nil},
		{"POST", "/api/v1/transfers/" + jid + "/run", map[string]string{"confirmation": "x"}},
		{"POST", "/api/v1/transfers/" + jid + "/cancel", map[string]any{}},
		{"DELETE", "/api/v1/transfers/" + jid, nil},
	} {
		e.want(e.do(r.method, r.path, r.body), http.StatusUnprocessableEntity, codeNotSupported, nil)
	}
	rec := e.upload(jid, "CREATE TABLE a (b int);\n")
	e.want(rec, http.StatusUnprocessableEntity, codeNotSupported, nil)
	if rec.Header().Get("Connection") != "close" {
		t.Fatal("a refused upload keeps the connection")
	}
}

func TestAnExportOverHTTP(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	const dump = "CREATE TABLE a (b int);\n"
	dir := e.withTransfers(standIn(dump), transfer.Limits{})

	var forms transferFormsJSON
	e.want(e.do("GET", "/api/v1/transfers/forms", nil), http.StatusOK, "", &forms)
	if !forms.Offered || forms.Limits.MaxFile != transfer.DefaultLimits.MaxFile || forms.Limits.MaxJobs != transfer.DefaultLimits.MaxJobs ||
		forms.Limits.ImportSeconds != int64(transfer.DefaultLimits.ImportTime/time.Second) {
		t.Fatalf("forms %+v", forms)
	}
	if len(forms.Drivers) != 1 || forms.Drivers[0].Driver != coretest.ID || len(forms.Drivers[0].Export) != 1 ||
		forms.Drivers[0].Export[0].Key != "pages" || forms.Drivers[0].Import[0].Kind != "choice" {
		t.Fatalf("driver forms %+v", forms.Drivers)
	}

	rec := e.do("POST", "/api/v1/connections/"+id+"/exports", map[string]any{
		"path": []string{"app"}, "tables": []map[string]any{{"path": []string{"app"}, "kind": "table", "name": "t"}},
		"content": "structure", "options": map[string]string{"pages": "true"}})
	var started jobJSON
	e.want(rec, http.StatusAccepted, "", &started)
	if got := sortedKeysOf(t, rec.Body.Bytes()); !reflect.DeepEqual(got, jobKeys) {
		t.Fatalf("job keys %v, want %v", got, jobKeys)
	}
	if started.Kind != "export" || started.Connection != id || started.Content != "structure" || len(started.Tables) != 1 ||
		started.Options["pages"] != "true" || started.Path[0] != "app" {
		t.Fatalf("started %+v", started)
	}
	j := e.job(started.ID)
	if j.State != "done" || j.File == nil || j.Error != nil || j.Plan != nil || j.Inspection != nil || j.Ended == "" {
		t.Fatalf("done %+v", j)
	}
	rec = e.do("GET", "/api/v1/transfers/"+j.ID+"/file", nil)
	if rec.Code != http.StatusOK || rec.Body.String() != dump {
		t.Fatalf("download %d %q", rec.Code, rec.Body.String())
	}
	sum := sha256.Sum256([]byte(dump))
	h := rec.Header()
	if h.Get("Content-Type") != "application/octet-stream" || h.Get("Content-Disposition") != `attachment; filename="`+j.File.Name+`"` ||
		h.Get("Content-Length") != "24" || h.Get("Repr-Digest") != "sha-256=:"+base64.StdEncoding.EncodeToString(sum[:])+":" {
		t.Fatalf("headers %v", h)
	}
	var list jobsJSON
	e.want(e.do("GET", "/api/v1/transfers", nil), http.StatusOK, "", &list)
	if len(list.Jobs) != 1 || list.Jobs[0].ID != j.ID {
		t.Fatalf("list %+v", list)
	}
	e.want(e.do("DELETE", "/api/v1/transfers/"+j.ID, nil), http.StatusNoContent, "", nil)
	e.want(e.do("GET", "/api/v1/transfers/"+j.ID, nil), http.StatusNotFound, codeNotFound, nil)
	if f := dirFiles(t, dir); len(f) != 0 {
		t.Fatalf("files %v", f)
	}

	// What the request may not carry.
	e.want(e.do("POST", "/api/v1/connections/"+id+"/exports", map[string]any{"path": []string{"app"}, "content": "rows"}),
		http.StatusBadRequest, codeInvalidRequest, nil)
	e.want(e.do("POST", "/api/v1/connections/"+id+"/exports", map[string]any{"path": []string{"app"}, "options": map[string]string{"x": "1"}}),
		http.StatusBadRequest, codeInvalidRequest, nil)
	e.want(e.do("POST", "/api/v1/connections/nosuch/exports", map[string]any{"path": []string{"app"}}), http.StatusNotFound, codeNotFound, nil)
	e.want(e.do("GET", "/api/v1/transfers/not-a-job", nil), http.StatusNotFound, codeNotFound, nil)
	// A request that changes something carries JSON, except the file.
	req := e.request("POST", "/api/v1/connections/"+id+"/exports", `{"path":["app"]}`)
	req.Header.Set("Content-Type", "application/octet-stream")
	if rec := e.send(req); rec.Code < 400 || rec.Code >= 500 {
		t.Fatalf("a JSON route took application/octet-stream: %d", rec.Code)
	}
}

func TestAMissingClientIsSaidWithItsFix(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	runner := standIn("")
	runner.Versions[coretest.DumpProgram] = "stub-dump 1.0"
	e.withTransfers(runner, transfer.Limits{})
	rec := e.do("POST", "/api/v1/connections/"+id+"/exports", map[string]any{"path": []string{"app"}})
	e.want(rec, http.StatusUnprocessableEntity, transfer.CodeClientOld, nil)
	var body transferErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if b := body.Error; b.Program != coretest.DumpProgram || b.Found != "1.0" || b.Least != "2.0" || b.Fix != "stub.caution" {
		t.Fatalf("error %+v", b)
	}
	delete(runner.Versions, coretest.DumpProgram)
	e.want(e.do("POST", "/api/v1/connections/"+id+"/exports", map[string]any{"path": []string{"app"}}),
		http.StatusUnprocessableEntity, transfer.CodeClientMissing, nil)
}

func TestAnImportOverHTTP(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	dir := e.withTransfers(standIn(""), transfer.Limits{})

	var started jobJSON
	e.want(e.do("POST", "/api/v1/connections/"+id+"/imports", map[string]any{"path": []string{"app"}, "options": map[string]string{"engine": "fast"}}),
		http.StatusCreated, "", &started)
	if started.State != "awaiting_file" || started.Kind != "import" || started.Options["engine"] != "fast" {
		t.Fatalf("started %+v", started)
	}
	// Nothing to run yet.
	e.want(e.do("POST", "/api/v1/transfers/"+started.ID+"/run", map[string]string{"confirmation": "x"}), http.StatusConflict, codeWrongState, nil)
	e.want(e.do("GET", "/api/v1/transfers/"+started.ID+"/file", nil), http.StatusConflict, codeWrongState, nil)

	const text = "\\restrict k\nCREATE TABLE a (b int);\nDROP TABLE c;\n"
	var sent jobJSON
	e.want(e.upload(started.ID, text), http.StatusAccepted, "", &sent)
	e.want(e.upload(started.ID, text), http.StatusConflict, codeWrongState, nil)
	j := e.job(started.ID)
	if j.State != "ready" || j.Confirmation == "" || j.Plan == nil || j.Inspection == nil || j.File == nil {
		t.Fatalf("ready %+v", j)
	}
	if i := j.Inspection; i.Statements != 2 || i.Destructive != 1 || len(i.Blank) != 1 || i.Blank[0] != 1 || len(i.Refusals) != 0 {
		t.Fatalf("inspection %+v", i)
	}
	p := j.Plan
	if p.Program != coretest.LoadProgram || p.User != "app" || p.Database[0] != "app" || !p.Atomic || p.Note != "stub.size" ||
		p.Args[0] != "--password-file=<file>" || p.Args[len(p.Args)-1] != "--engine=fast" || p.Env[0] != "STUB_LANG=C" {
		t.Fatalf("plan %+v", p)
	}
	if j.File.Size != int64(len(text)) || j.Progress.Total != int64(len(text)) {
		t.Fatalf("file %+v progress %+v", j.File, j.Progress)
	}
	e.want(e.do("POST", "/api/v1/transfers/"+j.ID+"/run", map[string]string{"confirmation": "wrong"}),
		http.StatusConflict, codeWrongConfirmation, nil)
	var running jobJSON
	e.want(e.do("POST", "/api/v1/transfers/"+j.ID+"/run", map[string]string{"confirmation": j.Confirmation}),
		http.StatusAccepted, "", &running)
	if running.Confirmation != "" {
		t.Fatal("a spent confirmation is still shown")
	}
	done := e.job(j.ID)
	if done.State != "done" || done.Progress.Bytes != int64(len(text)) {
		t.Fatalf("done %+v", done)
	}
	e.want(e.do("POST", "/api/v1/transfers/"+j.ID+"/run", map[string]string{"confirmation": j.Confirmation}),
		http.StatusConflict, codeWrongState, nil)
	if f := dirFiles(t, dir); len(f) != 0 {
		t.Fatalf("files %v", f)
	}

	// A refused file, with its line.
	var second jobJSON
	e.want(e.do("POST", "/api/v1/connections/"+id+"/imports", map[string]any{"path": []string{"app"}}), http.StatusCreated, "", &second)
	e.want(e.upload(second.ID, "CREATE TABLE a (b int);\n\\! id\n"), http.StatusAccepted, "", nil)
	refused := e.job(second.ID)
	if refused.State != "refused" || refused.Error == nil || refused.Error.Code != transfer.CodeRefused || refused.Plan != nil ||
		len(refused.Inspection.Refusals) != 1 || refused.Inspection.Refusals[0].Line != 2 || refused.Inspection.Refusals[0].Reason != "stub.caution" {
		t.Fatalf("refused %+v", refused)
	}
	// A plan that changed is answered plan_changed, with the new one shown.
	var third jobJSON
	e.want(e.do("POST", "/api/v1/connections/"+id+"/imports", map[string]any{"path": []string{"app"}}), http.StatusCreated, "", &third)
	e.want(e.upload(third.ID, "CREATE TABLE a (b int);\n"), http.StatusAccepted, "", nil)
	ready := e.job(third.ID)
	e.drv.Transfers().ChangePlans()
	e.want(e.do("POST", "/api/v1/transfers/"+third.ID+"/run", map[string]string{"confirmation": ready.Confirmation}),
		http.StatusConflict, codePlanChanged, nil)
	again := e.job(third.ID)
	if again.State != "ready" || again.Plan.Note != "stub.unread" || again.Confirmation == ready.Confirmation {
		t.Fatalf("after the change %+v", again)
	}
	var cancelled jobJSON
	e.want(e.do("POST", "/api/v1/transfers/"+third.ID+"/cancel", map[string]any{}), http.StatusOK, "", &cancelled)
	if cancelled.State != "cancelled" {
		t.Fatalf("cancelled %+v", cancelled)
	}
	if f := dirFiles(t, dir); len(f) != 0 {
		t.Fatalf("files %v", f)
	}
}

func TestAFileSentPastItsBoundIsRefused(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	limits := transfer.DefaultLimits
	limits.MaxFile = 64
	dir := e.withTransfers(standIn(""), limits)
	var started jobJSON
	e.want(e.do("POST", "/api/v1/connections/"+id+"/imports", map[string]any{"path": []string{"app"}}), http.StatusCreated, "", &started)
	rec := e.upload(started.ID, strings.Repeat("x", 65))
	e.want(rec, http.StatusRequestEntityTooLarge, codeTooLarge, nil)
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error.Limit != 64 {
		t.Fatalf("limit %+v", body.Error)
	}
	// The same without a length said beforehand: the body is cut while it
	// streams.
	req := e.request("PUT", "/api/v1/transfers/"+started.ID+"/file", nil)
	req.Body = io.NopCloser(strings.NewReader(strings.Repeat("x", 65)))
	req.ContentLength = -1
	req.Header.Set("Content-Type", "application/octet-stream")
	e.want(e.send(req), http.StatusRequestEntityTooLarge, codeTooLarge, nil)
	e.want(e.upload(started.ID, ""), http.StatusBadRequest, codeInvalidRequest, nil)
	if f := dirFiles(t, dir); len(f) != 0 {
		t.Fatalf("files %v", f)
	}
	if j := e.job(started.ID); j.State != "awaiting_file" {
		t.Fatalf("after refused files %+v", j)
	}
}

// A sign-in reaches only its own jobs, and the jobs of a sign-in that ended
// are stopped and their files removed.
func TestASignInReachesOnlyItsOwnJobs(t *testing.T) {
	e := newHeaderEnv(t)
	e.way.add("one", "one.example", "app_one", 15*time.Minute, time.Hour)
	e.way.add("two", "two.example", "app_two", 15*time.Minute, time.Hour)
	dir := t.TempDir()
	e.srv.transfer.options = TransferOptions{Dir: dir, Runner: standIn("CREATE TABLE a (b int);\n")}
	var j jobJSON
	e.want(e.do("one", "POST", "/api/v1/connections/conn-one/exports", map[string]any{"path": []string{"app"}}), http.StatusAccepted, "", &j)
	deadline := time.Now().Add(5 * time.Second)
	for j.State != "done" && time.Now().Before(deadline) {
		e.want(e.do("one", "GET", "/api/v1/transfers/"+j.ID, nil), http.StatusOK, "", &j)
	}
	if j.State != "done" {
		t.Fatalf("job %+v", j)
	}
	// The other sign-in's own connection is not this one's.
	e.want(e.do("two", "POST", "/api/v1/connections/conn-one/exports", map[string]any{"path": []string{"app"}}), http.StatusNotFound, codeNotFound, nil)
	for _, r := range []struct{ method, path string }{
		{"GET", "/api/v1/transfers/" + j.ID},
		{"GET", "/api/v1/transfers/" + j.ID + "/file"},
		{"DELETE", "/api/v1/transfers/" + j.ID},
	} {
		e.want(e.do("two", r.method, r.path, nil), http.StatusNotFound, codeNotFound, nil)
	}
	e.want(e.do("two", "POST", "/api/v1/transfers/"+j.ID+"/cancel", map[string]any{}), http.StatusNotFound, codeNotFound, nil)
	var list jobsJSON
	e.want(e.do("two", "GET", "/api/v1/transfers", nil), http.StatusOK, "", &list)
	if len(list.Jobs) != 0 {
		t.Fatalf("the other sign-in lists %+v", list)
	}
	if f := dirFiles(t, dir); len(f) != 1 {
		t.Fatalf("files %v", f)
	}
	e.way.end("one")
	e.srv.Sweep()
	deadline = time.Now().Add(5 * time.Second)
	for len(dirFiles(t, dir)) != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if f := dirFiles(t, dir); len(f) != 0 {
		t.Fatalf("an ended sign-in's files stay: %v", f)
	}
	e.want(e.do("two", "GET", "/api/v1/transfers", nil), http.StatusOK, "", &list)
}

// The plan and the inspection on the wire: the inspection counts the code the
// file defines; the plan then carries the driver's words on code and asks for
// the run as a change the tool cannot class, and neither for a file without
// code.
func TestAnImportsPlanSaysWhenTheFileDefinesCode(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	e.withTransfers(standIn(""), transfer.Limits{})
	planKeys := []string{"args", "atomic", "code", "database", "env", "note", "program", "unknown", "user"}
	inspectionKeys := []string{"blank", "code", "destructive", "kinds", "kinds_cut", "refusals", "refusals_cut", "rows", "statements"}
	for _, c := range []struct {
		text    string
		count   int64
		code    string
		unknown bool
	}{
		{"CREATE TABLE a (b int);\n", 0, "", false},
		{"CREATE TABLE a (b int);\n" + coretest.CodeLine + " f() RETURNS int;\n", 1, "stub.code", true},
	} {
		var started jobJSON
		e.want(e.do("POST", "/api/v1/connections/"+id+"/imports", map[string]any{"path": []string{"app"}}), http.StatusCreated, "", &started)
		e.want(e.upload(started.ID, c.text), http.StatusAccepted, "", nil)
		if j := e.job(started.ID); j.State != "ready" {
			t.Fatalf("inspected %+v", j)
		}
		rec := e.do("GET", "/api/v1/transfers/"+started.ID, nil)
		var raw struct {
			Plan       json.RawMessage `json:"plan"`
			Inspection json.RawMessage `json:"inspection"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
			t.Fatal(err)
		}
		if got := sortedKeysOf(t, raw.Plan); !reflect.DeepEqual(got, planKeys) {
			t.Fatalf("plan keys %v, want %v", got, planKeys)
		}
		if got := sortedKeysOf(t, raw.Inspection); !reflect.DeepEqual(got, inspectionKeys) {
			t.Fatalf("inspection keys %v, want %v", got, inspectionKeys)
		}
		var j jobJSON
		e.want(rec, http.StatusOK, "", &j)
		if j.Inspection.Code != c.count || j.Plan.Code != c.code || j.Plan.Unknown != c.unknown {
			t.Fatalf("for %q: inspection %+v, plan %+v", c.text, j.Inspection, j.Plan)
		}
	}
}

// largeCall is one call of TestEveryRouteWhoseAnswerTheDataSizeIsLarge.
type largeCall struct {
	method, path string
	body         any
	late         int
}

// transferCalls gives the large-answer test its calls of the transfer routes,
// each at its largest: the sign-in keeps jobs whose logs are at their bound in
// characters JSON writes six bytes for, so that the list passes largeAnswer
// while one job, at its largest, does not.
func transferCalls(t *testing.T, e *env, conn string) map[string]largeCall {
	t.Helper()
	runner := standIn("CREATE TABLE a (b int);\n")
	load := runner.Do
	runner.Do = func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
		for range transfer.LogHead + transfer.LogTail + 10 {
			log(strings.Repeat("<", transfer.LogLine))
		}
		return load(ctx, c, files, in, out, log)
	}
	limits := transfer.DefaultLimits
	limits.MaxJobs, limits.MaxWorking = 16, 16
	e.withTransfers(runner, limits)
	const v1 = "/api/v1"
	exports := v1 + "/connections/" + conn + "/exports"
	imports := v1 + "/connections/" + conn + "/imports"
	var last jobJSON
	for range 8 {
		e.want(e.do("POST", exports, map[string]any{"path": []string{"app"}}), http.StatusAccepted, "", &last)
		e.job(last.ID)
	}
	var ready, waiting jobJSON
	e.want(e.do("POST", imports, map[string]any{"path": []string{"app"}}), http.StatusCreated, "", &ready)
	e.want(e.upload(ready.ID, "CREATE TABLE a (b int);\n"), http.StatusAccepted, "", nil)
	ready = e.job(ready.ID)
	e.want(e.do("POST", imports, map[string]any{"path": []string{"app"}}), http.StatusCreated, "", &waiting)
	job := v1 + "/transfers/" + last.ID
	return map[string]largeCall{
		"GET " + v1 + "/transfers/forms":           {"GET", v1 + "/transfers/forms", nil, 0},
		"POST " + v1 + "/connections/{id}/exports": {"POST", exports, map[string]any{"path": []string{"app"}}, 0},
		"POST " + v1 + "/connections/{id}/imports": {"POST", imports, map[string]any{"path": []string{"app"}}, 0},
		"GET " + v1 + "/transfers":                 {"GET", v1 + "/transfers", nil, 0},
		"GET " + v1 + "/transfers/{jid}":           {"GET", job, nil, 0},
		"GET " + v1 + "/transfers/{jid}/file":      {"GET", job + "/file", nil, 0},
		"PUT " + v1 + "/transfers/{jid}/file":      {"PUT", v1 + "/transfers/" + waiting.ID + "/file", nil, 0},
		"POST " + v1 + "/transfers/{jid}/run":      {"POST", v1 + "/transfers/" + ready.ID + "/run", map[string]string{"confirmation": ready.Confirmation}, 0},
		"POST " + v1 + "/transfers/{jid}/cancel":   {"POST", job + "/cancel", map[string]any{}, 0},
		"DELETE " + v1 + "/transfers/{jid}":        {"DELETE", job, nil, 1},
	}
}

// A job refused for the user's rights carries the driver's words in details,
// as every route's privileged_user does: the stable words only, never the
// engine's text; a failure without words carries an empty list.
func TestARefusedJobSaysTheRightsInWords(t *testing.T) {
	refused := toJobJSON(transfer.Info{Failure: &transfer.Failure{Code: string(engine.CodePrivileged), Message: "rights",
		Details: []string{"superuser", "beyond_database", "Not a word", "x y"}}})
	if d := refused.Error.Details; len(d) != 2 || d[0] != "superuser" || d[1] != "beyond_database" {
		t.Fatalf("details %q", d)
	}
	plain := toJobJSON(transfer.Info{Failure: &transfer.Failure{Code: transfer.CodeTimeLimit, Message: "late"}})
	if d := plain.Error.Details; d == nil || len(d) != 0 {
		t.Fatalf("details %#v", d)
	}
}
