package httpapi

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/panel"
	"github.com/CelikBros/celikdbmanager/internal/core/transfer"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// askedRunner is a runner that counts every time it is asked anything: a probe
// of a program's version or a run.
type askedRunner struct {
	transfer.Runner
	asked atomic.Int64
}

func (r *askedRunner) Probe(ctx context.Context, c engine.Command) (string, error) {
	r.asked.Add(1)
	return r.Runner.Probe(ctx, c)
}

func (r *askedRunner) Run(ctx context.Context, c engine.Command, in io.Reader, out io.Writer, log func(string)) error {
	r.asked.Add(1)
	return r.Runner.Run(ctx, c, in, out, log)
}

// The panel's way offers no export and no import even when it is given a
// runner and a folder: the forms say none is offered, the opened connection's
// features offer neither, every transfer route answers not_supported as it
// does where the program has no runner (a file sent is not read), the runner is
// never asked anything, no job is kept, and nothing is made in the folder.
func TestThePanelWayOffersNoTransferWhateverItIsGiven(t *testing.T) {
	drvs := new(engine.Registry)
	drv := coretest.New()
	if err := drvs.Register(drv); err != nil {
		t.Fatal(err)
	}
	clock := coretest.NewClock()
	reg, err := panel.New(panel.Options{Drivers: drvs, Now: clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	runner := &askedRunner{Runner: standIn("CREATE TABLE a (b int);\n")}
	e := &panelEnv{t: t, reg: reg, clock: clock, drv: drv, log: &lockedBuffer{}, secrets: []string{coretest.Password}}
	e.srv = New(Options{Registry: drvs, Panel: reg, Port: port, RequestLog: e.log, Now: clock.Now, ConsoleIdle: 2 * time.Minute,
		Transfer: TransferOptions{Dir: dir, Runner: runner}})
	e.log.settle = e.srv.log.settle
	t.Cleanup(func() {
		reg.EndAll()
		e.checkNoSecretLeaked()
		e.srv.Close()
	})
	p := e.add("app_one", "https://one.example", 15*time.Minute, time.Hour)

	var forms transferFormsJSON
	e.want(e.do(p, "GET", "/api/v1/transfers/forms", nil), http.StatusOK, "", &forms)
	if forms.Offered {
		t.Fatal("the panel's way's forms offer transfers")
	}
	var open openJSON
	e.want(e.do(p, "POST", p.conn+"/open", nil), http.StatusOK, "", &open)
	seen := 0
	for _, f := range open.Features {
		if f.ID == string(engine.TransferExport) || f.ID == string(engine.TransferImport) {
			seen++
			if f.Support != "not_supported" {
				t.Fatalf("the panel's way offers %s: %+v", f.ID, f)
			}
		}
	}
	if seen != 2 {
		t.Fatalf("the opened connection answers %d of the two transfer features", seen)
	}

	jid := strings.Repeat("a", 32)
	for _, r := range []struct {
		method, path string
		body         any
	}{
		{"POST", p.conn + "/exports", map[string]any{"path": []string{"shop"}}},
		{"POST", p.conn + "/imports", map[string]any{"path": []string{"shop"}}},
		{"GET", "/api/v1/transfers", nil},
		{"GET", "/api/v1/transfers/" + jid, nil},
		{"GET", "/api/v1/transfers/" + jid + "/file", nil},
		{"POST", "/api/v1/transfers/" + jid + "/run", map[string]string{"confirmation": "x"}},
		{"POST", "/api/v1/transfers/" + jid + "/cancel", map[string]any{}},
		{"DELETE", "/api/v1/transfers/" + jid, nil},
	} {
		rec := e.do(p, r.method, r.path, r.body)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s %s: %d %s", r.method, r.path, rec.Code, rec.Body.String())
			continue
		}
		e.want(rec, http.StatusUnprocessableEntity, codeNotSupported, nil)
	}
	file := "CREATE TABLE a (b int);\n"
	req := e.request(p, "PUT", "/api/v1/transfers/"+jid+"/file", nil)
	req.Body = io.NopCloser(strings.NewReader(file))
	req.ContentLength = int64(len(file))
	req.Header.Set("Content-Type", "application/octet-stream")
	rec := e.send(req)
	e.want(rec, http.StatusUnprocessableEntity, codeNotSupported, nil)
	if rec.Header().Get("Connection") != "close" {
		t.Fatal("a refused upload keeps the connection")
	}

	if n := runner.asked.Load(); n != 0 {
		t.Fatalf("the runner was asked %d times", n)
	}
	e.srv.transfer.mu.Lock()
	jobs := len(e.srv.transfer.jobs)
	e.srv.transfer.mu.Unlock()
	if jobs != 0 {
		t.Fatalf("%d sign-ins have a job manager", jobs)
	}
	if files := dirFiles(t, dir); len(files) != 0 {
		t.Fatalf("the folder holds %v", files)
	}
}
