package transfer

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// rig is one sign-in's job manager over a workspace with the stub driver,
// whose connections are named after the user they sign in as, and a stand-in
// runner.
type rig struct {
	t      *testing.T
	dir    string
	ws     *work.Workspace
	drv    coretest.Driver
	runner *StandIn
	m      *Manager
	clock  *coretest.Clock
}

func newRig(t *testing.T, limits Limits) *rig {
	t.Helper()
	reg := new(engine.Registry)
	drv := coretest.New()
	if err := reg.Register(drv); err != nil {
		t.Fatal(err)
	}
	src := func(id string) (engine.Target, engine.Secrets, any, error) {
		return engine.Target{Driver: coretest.ID, Values: map[string]string{"user": id}},
			engine.Secrets{"password": engine.NewSecret(coretest.Password)}, nil, nil
	}
	ws := work.New(work.Options{Registry: reg, Source: src})
	clock := coretest.NewClock()
	r := &rig{t: t, dir: t.TempDir(), ws: ws, drv: drv, clock: clock,
		runner: &StandIn{Versions: map[string]string{coretest.DumpProgram: "stub-dump 2.1", coretest.LoadProgram: "stub-load 3.0"}}}
	if limits == (Limits{}) {
		limits = DefaultLimits
	}
	r.m = NewManager(r.dir, r.runner, limits, clock.Now)
	t.Cleanup(func() {
		r.m.Close(5 * time.Second)
		_ = ws.Close()
	})
	return r
}

func (r *rig) open(conn string) Opener {
	return Opener{
		Start: func(ctx context.Context) (*work.Call, error) { return r.ws.Call(ctx, conn) },
		Work:  func(ctx context.Context) (*work.Call, error) { return r.ws.CallOpen(ctx, conn) },
	}
}

// files lists the transfer files in the rig's directory.
func (r *rig) files() []string {
	r.t.Helper()
	entries, err := os.ReadDir(r.dir)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func (r *rig) noFiles() {
	r.t.Helper()
	if f := r.files(); len(f) != 0 {
		r.t.Fatalf("files left behind: %v", f)
	}
}

// wait waits until the job leaves the given working state.
func (r *rig) wait(id string, working State) Info {
	r.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		info, err := r.m.Get(id)
		if err != nil {
			r.t.Fatal(err)
		}
		if info.State != working {
			return info
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("the job stays %s", working)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func (r *rig) export(conn string, req engine.ExportRequest, compress bool) (Info, error) {
	if req.Content == 0 {
		req.Content = engine.ContentBoth
	}
	if req.Database == nil {
		req.Database = engine.Path{"app"}
	}
	return r.m.Export(context.Background(), conn, r.open(conn), req, compress)
}

// ready makes an import of text and waits for its inspection.
func (r *rig) ready(conn, text string) Info {
	r.t.Helper()
	info, err := r.m.NewImport(context.Background(), conn, r.open(conn), engine.ImportRequest{Database: engine.Path{"app"}})
	if err != nil {
		r.t.Fatal(err)
	}
	if info.State != StateAwaitingFile {
		r.t.Fatalf("a new import is %s", info.State)
	}
	if _, err := r.m.Upload(info.ID, strings.NewReader(text), r.open(conn)); err != nil {
		r.t.Fatal(err)
	}
	return r.wait(info.ID, StateInspecting)
}

// noSecret checks that the stub password appears in no text of a job.
func noSecret(t *testing.T, info Info) {
	t.Helper()
	data, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), coretest.Password) {
		t.Fatalf("the password is in the job: %s", data)
	}
}

// commandHoldsNoSecret checks that the password reaches a command in a file
// only.
func commandHoldsNoSecret(t *testing.T, c engine.Command) {
	t.Helper()
	program, args, env := ShowCommand(c)
	all := append(append([]string{program}, args...), env...)
	for _, a := range c.Args {
		all = append(all, a.Text)
	}
	for _, e := range c.Env {
		all = append(all, e.Value)
	}
	for _, s := range all {
		if strings.Contains(s, coretest.Password) {
			t.Fatalf("the password is in a text of the command: %q", s)
		}
	}
	found := false
	for _, f := range c.Files {
		found = found || f.Content.Reveal() == coretest.Password
	}
	if !found {
		t.Fatal("the command carries the password in no file")
	}
}

func TestAnExportWritesTheProgramsOutputToAFileOfItsOwn(t *testing.T) {
	for _, compress := range []bool{false, true} {
		t.Run(fmt.Sprintf("compress=%v", compress), func(t *testing.T) {
			r := newRig(t, Limits{})
			const dump = "CREATE TABLE a (b int);\nINSERT INTO a VALUES (1);\n"
			r.runner.Do = func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
				if files["pw"] != coretest.Password {
					t.Errorf("the password file holds %q", files["pw"])
				}
				log("dumping")
				_, err := io.WriteString(out, dump)
				return err
			}
			info, err := r.export("app", engine.ExportRequest{Options: map[string]string{"pages": "false"}}, compress)
			if err != nil {
				t.Fatal(err)
			}
			if info.Kind != KindExport || info.State != StateRunning || len(info.ID) != 32 {
				t.Fatalf("started: %+v", info)
			}
			info = r.wait(info.ID, StateRunning)
			if info.State != StateDone || info.File == nil || info.Failure != nil {
				t.Fatalf("ended: %+v", info)
			}
			if len(info.Log) != 1 || info.Log[0] != "dumping" {
				t.Fatalf("log %q", info.Log)
			}
			runs := r.runner.Runs()
			if len(runs) != 1 || runs[0].Program != coretest.DumpProgram {
				t.Fatalf("runs %+v", runs)
			}
			commandHoldsNoSecret(t, runs[0])
			if a := runs[0].Args; a[len(a)-1].Text == "--pages" {
				t.Fatalf("the option pages=false was not followed: %+v", a)
			}
			noSecret(t, info)
			f, got, err := r.m.Download(info.ID)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(f)
			_ = f.Close()
			if err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(data)
			if got.File.SHA256 != hex.EncodeToString(sum[:]) || got.File.Size != int64(len(data)) || got.File.Compressed != compress {
				t.Fatalf("file %+v for %d bytes", got.File, len(data))
			}
			if compress {
				if !strings.HasSuffix(got.File.Name, EndingGzip) {
					t.Fatalf("name %q", got.File.Name)
				}
				zr, err := gzip.NewReader(bytes.NewReader(data))
				if err != nil {
					t.Fatal(err)
				}
				data, err = io.ReadAll(zr)
				if err != nil {
					t.Fatal(err)
				}
			} else if !strings.HasSuffix(got.File.Name, EndingSQL) || strings.HasSuffix(got.File.Name, EndingGzip) {
				t.Fatalf("name %q", got.File.Name)
			}
			if string(data) != dump {
				t.Fatalf("file %q", data)
			}
			if files := r.files(); len(files) != 1 || !OwnFile(files[0]) {
				t.Fatalf("files %v", files)
			}
			if err := r.m.Delete(info.ID); err != nil {
				t.Fatal(err)
			}
			r.noFiles()
			if _, err := r.m.Get(info.ID); !errors.Is(err, ErrNoJob) {
				t.Fatalf("a deleted job: %v", err)
			}
		})
	}
}

// Every way an export can end badly leaves no file, and says why.
func TestAnExportThatEndsBadlyLeavesNoFile(t *testing.T) {
	block := func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
		_, _ = io.WriteString(out, "partial")
		<-ctx.Done()
		return ctx.Err()
	}
	cases := []struct {
		name   string
		limits Limits
		do     func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error
		cancel bool
		state  State
		code   string
	}{
		{"the program fails", Limits{}, func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
			_, _ = io.WriteString(out, "partial")
			log("pg: no such table")
			return &ExitError{Program: c.Program, Status: 1}
		}, false, StateFailed, CodeClientFailed},
		{"the file grows past its bound", Limits{MaxFile: 1000}, func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
			for {
				if _, err := out.Write(make([]byte, 300)); err != nil {
					return err
				}
				if ctx.Err() != nil {
					return ctx.Err()
				}
			}
		}, false, StateFailed, CodeTooLarge},
		{"the time limit", Limits{ExportTime: 50 * time.Millisecond}, block, false, StateFailed, CodeTimeLimit},
		{"the person stops it", Limits{}, block, true, StateCancelled, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			limits := DefaultLimits
			if c.limits.MaxFile != 0 {
				limits.MaxFile = c.limits.MaxFile
			}
			if c.limits.ExportTime != 0 {
				limits.ExportTime = c.limits.ExportTime
			}
			r := newRig(t, limits)
			r.runner.Do = c.do
			info, err := r.export("app", engine.ExportRequest{}, false)
			if err != nil {
				t.Fatal(err)
			}
			if c.cancel {
				// The file exists while the program writes.
				deadline := time.Now().Add(5 * time.Second)
				for len(r.files()) == 0 && time.Now().Before(deadline) {
					time.Sleep(time.Millisecond)
				}
				if len(r.files()) == 0 {
					t.Fatal("no file while the export runs")
				}
				if info, err = r.m.Cancel(info.ID); err != nil {
					t.Fatal(err)
				}
			}
			info = r.wait(info.ID, StateRunning)
			if info.State != c.state || info.File != nil {
				t.Fatalf("ended: %+v", info)
			}
			if c.code != "" && (info.Failure == nil || info.Failure.Code != c.code) {
				t.Fatalf("failure %+v, want %s", info.Failure, c.code)
			}
			r.noFiles()
			if _, _, err := r.m.Download(info.ID); !errors.Is(err, ErrWrongState) {
				t.Fatalf("a download of a failed export: %v", err)
			}
		})
	}
}

// A client program that is missing or too old refuses the start, with the
// driver's fix, before any job is kept.
func TestAMissingOrOldClientRefusesTheStart(t *testing.T) {
	for _, c := range []struct {
		name, version, code, found string
	}{
		{"missing", "", CodeClientMissing, ""},
		{"too old", "stub-dump 1.9", CodeClientOld, "1.9"},
		{"unreadable version", "something else", CodeClientOld, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, Limits{})
			if c.version == "" {
				delete(r.runner.Versions, coretest.DumpProgram)
			} else {
				r.runner.Versions[coretest.DumpProgram] = c.version
			}
			_, err := r.export("app", engine.ExportRequest{}, false)
			f, ok := ClientFailure(err)
			if !ok {
				t.Fatalf("error %v", err)
			}
			if f.Code != c.code || f.Program != coretest.DumpProgram || f.Found != c.found || f.Fix != "stub.caution" {
				t.Fatalf("failure %+v", f)
			}
			if c.code == CodeClientOld && f.Least != "2.0" {
				t.Fatalf("least %q", f.Least)
			}
			if len(r.m.List()) != 0 || len(r.runner.Runs()) != 0 {
				t.Fatal("a job was kept, or a program ran")
			}
		})
	}
}

func TestARequestTheDriverDoesNotTakeIsRefused(t *testing.T) {
	r := newRig(t, Limits{})
	var fe *work.FieldError
	if _, err := r.export("app", engine.ExportRequest{Options: map[string]string{"color": "red"}}, false); !errors.As(err, &fe) {
		t.Fatalf("an unknown option: %v", err)
	}
	if _, err := r.export("app", engine.ExportRequest{Options: map[string]string{"pages": "yes"}}, false); !errors.As(err, &fe) {
		t.Fatalf("a toggle that is neither true nor false: %v", err)
	}
	if _, err := r.export("app", engine.ExportRequest{Database: engine.Path{"a", "b"}}, false); !errors.As(err, &fe) {
		t.Fatalf("two levels: %v", err)
	}
	if _, err := r.export("app", engine.ExportRequest{Tables: []engine.Ref{{Path: engine.Path{"other"}, Kind: engine.KindTable, Name: "t"}}}, false); !errors.As(err, &fe) {
		t.Fatalf("a table of another database: %v", err)
	}
	if _, err := r.export("app", engine.ExportRequest{Content: engine.Content(9)}, false); !errors.As(err, &fe) {
		t.Fatalf("an unknown content: %v", err)
	}
	if _, err := r.m.NewImport(context.Background(), "app", r.open("app"),
		engine.ImportRequest{Database: engine.Path{"app"}, Options: map[string]string{"engine": "warp"}}); !errors.As(err, &fe) {
		t.Fatalf("a choice that is not one: %v", err)
	}
	var de *DriverError
	if _, err := r.export("app", engine.ExportRequest{Database: engine.Path{"missing"}}, false); !errors.As(err, &de) || engine.CodeOf(err) != engine.CodeNotFound {
		t.Fatalf("a database the engine does not have: %v", err)
	}
	// A session that does not offer the feature.
	if _, err := r.export(coretest.BoxedUser, engine.ExportRequest{}, false); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("an export where it is not offered: %v", err)
	}
	if _, err := r.m.NewImport(context.Background(), coretest.BoxedUser, r.open(coretest.BoxedUser),
		engine.ImportRequest{Database: engine.Path{"app"}}); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("an import where it is not offered: %v", err)
	}
	if len(r.runner.Runs()) != 0 || len(r.m.List()) != 0 {
		t.Fatal("something ran or was kept")
	}
}

// The whole of an import: the file is inspected, the plan shown, the run
// confirmed with the job's present confirmation, which is spent; the program
// is fed the file with the lines the driver blanks emptied; nothing is left.
func TestAnImportRunsTheFileItShowedAfterTheConfirmation(t *testing.T) {
	r := newRig(t, Limits{})
	var fed bytes.Buffer
	var mu sync.Mutex
	r.runner.Do = func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
		mu.Lock()
		defer mu.Unlock()
		_, err := io.Copy(&fed, in)
		log("loaded")
		return err
	}
	const text = "\\restrict k1\nCREATE TABLE a (b int);\nDROP TABLE c;\n\\restrict k2\nINSERT INTO a VALUES (1);\n"
	info := r.ready("app", text)
	if info.State != StateReady || info.Plan == nil || info.Confirmation == "" || info.Inspection == nil {
		t.Fatalf("inspected: %+v", info)
	}
	in := info.Inspection
	if in.Statements != 3 || in.Destructive != 1 || len(in.Blank) != 2 || in.Blank[0] != 1 || in.Blank[1] != 4 {
		t.Fatalf("inspection %+v", in)
	}
	p := info.Plan
	if p.Program != coretest.LoadProgram || p.User != "app" || !p.Atomic || p.Note != "stub.size" || p.Database[0] != "app" {
		t.Fatalf("plan %+v", p)
	}
	if p.Args[0] != "--password-file=<file>" {
		t.Fatalf("the plan shows the file as %q", p.Args[0])
	}
	if info.File == nil || info.File.Size != int64(len(text)) || info.Total != int64(len(text)) {
		t.Fatalf("file %+v", info.File)
	}
	noSecret(t, info)
	if len(r.runner.Runs()) != 0 {
		t.Fatal("a program ran before the confirmation")
	}
	ctx := context.Background()
	if _, err := r.m.Run(ctx, info.ID, "not it", r.open("app")); !errors.Is(err, ErrWrongConfirmation) {
		t.Fatalf("a wrong confirmation: %v", err)
	}
	if _, err := r.m.Run(ctx, info.ID, "", r.open("app")); !errors.Is(err, ErrWrongConfirmation) {
		t.Fatalf("no confirmation: %v", err)
	}
	confirmation := info.Confirmation
	started, err := r.m.Run(ctx, info.ID, confirmation, r.open("app"))
	if err != nil {
		t.Fatal(err)
	}
	if started.Confirmation != "" {
		t.Fatal("the confirmation is still shown once spent")
	}
	if _, err := r.m.Run(ctx, info.ID, confirmation, r.open("app")); err == nil {
		t.Fatal("the confirmation ran the import twice")
	}
	info = r.wait(info.ID, StateRunning)
	if info.State != StateDone || info.Failure != nil {
		t.Fatalf("ended: %+v", info)
	}
	runs := r.runner.Runs()
	if len(runs) != 1 {
		t.Fatalf("runs %d", len(runs))
	}
	// What ran is what the plan showed.
	program, args, env := ShowCommand(runs[0])
	shown := &Plan{Program: program, Args: args, Env: env, Database: p.Database, User: p.User, Atomic: p.Atomic, Note: p.Note}
	if shown.digest() != p.digest() {
		t.Fatalf("ran %+v, showed %+v", shown, p)
	}
	commandHoldsNoSecret(t, runs[0])
	mu.Lock()
	got := fed.String()
	mu.Unlock()
	if want := "\nCREATE TABLE a (b int);\nDROP TABLE c;\n\nINSERT INTO a VALUES (1);\n"; got != want {
		t.Fatalf("fed %q, want %q", got, want)
	}
	if info.Bytes != int64(len(text)) {
		t.Fatalf("bytes %d", info.Bytes)
	}
	// The core described the plan with a nonce of its own making, the same
	// for the plan shown and the plan run.
	imports := r.drv.Transfers().Imports()
	if len(imports) != 2 || imports[0].Nonce != imports[1].Nonce || !engine.ValidNonce(imports[0].Nonce) {
		t.Fatalf("nonces %+v", imports)
	}
	r.noFiles()
}

func TestARefusedFileOrUserRunsNothing(t *testing.T) {
	r := newRig(t, Limits{})
	info := r.ready("app", "CREATE TABLE a (b int);\n\\! rm -rf /\n")
	if info.State != StateRefused || info.Plan != nil || info.Confirmation != "" || info.Failure == nil || info.Failure.Code != CodeRefused {
		t.Fatalf("a refused file: %+v", info)
	}
	if rf := info.Inspection.Refusals; len(rf) != 1 || rf[0].Line != 2 || rf[0].Rule != engine.RefuseShellOrFiles {
		t.Fatalf("refusals %+v", rf)
	}
	// A refused file asks the driver for no plan: nothing more is asked of
	// the server for a file that will not run.
	if n := len(r.drv.Transfers().Imports()); n != 0 {
		t.Fatalf("the driver was asked for %d plans of a refused file", n)
	}
	r.noFiles()
	if _, err := r.m.Run(context.Background(), info.ID, "x", r.open("app")); !errors.Is(err, ErrWrongState) {
		t.Fatalf("a run of a refused job: %v", err)
	}

	info = r.ready(coretest.MightyUser, "CREATE TABLE a (b int);\n")
	if info.State != StateRefused || info.Failure == nil || info.Failure.Code != string(engine.CodePrivileged) || info.Plan != nil {
		t.Fatalf("a privileged user: %+v", info)
	}
	// The driver's words go with the refusal, as the driver gave them.
	if d := info.Failure.Details; len(d) != 2 || d[0] != "beyond_database" {
		t.Fatalf("the refusal's words: %q", d)
	}
	r.noFiles()
	if len(r.runner.Runs()) != 0 {
		t.Fatal("a program ran")
	}
}

// A plan that changed since it was shown runs nothing: the job shows the new
// plan with a new confirmation.
func TestAPlanThatChangedRunsNothing(t *testing.T) {
	r := newRig(t, Limits{})
	info := r.ready("app", "CREATE TABLE a (b int);\n")
	r.drv.Transfers().ChangePlans()
	_, err := r.m.Run(context.Background(), info.ID, info.Confirmation, r.open("app"))
	if !errors.Is(err, ErrPlanChanged) {
		t.Fatalf("run: %v", err)
	}
	now, err := r.m.Get(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	if now.State != StateReady || now.Plan.Note != "stub.unread" || now.Confirmation == "" || now.Confirmation == info.Confirmation {
		t.Fatalf("after the change: %+v", now)
	}
	if len(r.runner.Runs()) != 0 {
		t.Fatal("a program ran")
	}
	if _, err := r.m.Run(context.Background(), info.ID, now.Confirmation, r.open("app")); err != nil {
		t.Fatal(err)
	}
	if done := r.wait(info.ID, StateRunning); done.State != StateDone {
		t.Fatalf("ended %+v", done)
	}
}

// A file changed on the disk after its inspection is not fed.
func TestAFileChangedAfterItsInspectionIsNotFed(t *testing.T) {
	r := newRig(t, Limits{})
	ran := false
	r.runner.Do = func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
		ran = true
		return nil
	}
	info := r.ready("app", "CREATE TABLE a (b int);\n")
	files := r.files()
	if len(files) != 1 {
		t.Fatalf("files %v", files)
	}
	if err := os.WriteFile(filepath.Join(r.dir, files[0]), []byte("GRANT ALL ON *.* TO x;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.Run(context.Background(), info.ID, info.Confirmation, r.open("app")); err != nil {
		t.Fatal(err)
	}
	info = r.wait(info.ID, StateRunning)
	if info.State != StateFailed || info.Failure.Code != CodeFileChanged || ran {
		t.Fatalf("ended %+v, ran %v", info, ran)
	}
	r.noFiles()
}

func TestAFileSentForImportIsBounded(t *testing.T) {
	limits := DefaultLimits
	limits.MaxFile = 100
	limits.MaxExpanded = 1000
	r := newRig(t, limits)
	info, err := r.m.NewImport(context.Background(), "app", r.open("app"), engine.ImportRequest{Database: engine.Path{"app"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.Upload(info.ID, strings.NewReader(strings.Repeat("x", 101)), r.open("app")); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("a file past the bound: %v", err)
	}
	r.noFiles()
	if _, err := r.m.Upload(info.ID, strings.NewReader(""), r.open("app")); !errors.Is(err, ErrEmpty) {
		t.Fatalf("an empty file: %v", err)
	}
	if now, _ := r.m.Get(info.ID); now.State != StateAwaitingFile || now.File != nil {
		t.Fatalf("after a refused file: %+v", now)
	}
	// A compressed file within the bound that expands past MaxExpanded.
	var z bytes.Buffer
	zw := gzip.NewWriter(&z)
	_, _ = zw.Write([]byte(strings.Repeat("INSERT INTO a VALUES (1);\n", 100)))
	_ = zw.Close()
	if z.Len() > 100 {
		t.Fatalf("the compressed file is %d bytes", z.Len())
	}
	if _, err := r.m.Upload(info.ID, bytes.NewReader(z.Bytes()), r.open("app")); err != nil {
		t.Fatal(err)
	}
	info = r.wait(info.ID, StateInspecting)
	if info.State != StateFailed || info.Failure.Code != CodeTooLarge || !info.File.Compressed {
		t.Fatalf("an expansion past the bound: %+v", info)
	}
	r.noFiles()
}

func TestACompressedFileIsInspectedAndFedExpanded(t *testing.T) {
	r := newRig(t, Limits{})
	var fed bytes.Buffer
	r.runner.Do = func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
		_, err := io.Copy(&fed, in)
		return err
	}
	var z bytes.Buffer
	zw := gzip.NewWriter(&z)
	_, _ = zw.Write([]byte("CREATE TABLE a (b int);\nINSERT INTO a VALUES (1);\n"))
	_ = zw.Close()
	info, err := r.m.NewImport(context.Background(), "app", r.open("app"), engine.ImportRequest{Database: engine.Path{"app"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.Upload(info.ID, bytes.NewReader(z.Bytes()), r.open("app")); err != nil {
		t.Fatal(err)
	}
	info = r.wait(info.ID, StateInspecting)
	if info.State != StateReady || info.Inspection.Statements != 2 {
		t.Fatalf("inspected %+v", info)
	}
	if _, err := r.m.Run(context.Background(), info.ID, info.Confirmation, r.open("app")); err != nil {
		t.Fatal(err)
	}
	if info = r.wait(info.ID, StateRunning); info.State != StateDone {
		t.Fatalf("ended %+v", info)
	}
	if fed.String() != "CREATE TABLE a (b int);\nINSERT INTO a VALUES (1);\n" {
		t.Fatalf("fed %q", fed.String())
	}
}

func TestAnImportThatEndsBadlyLeavesNoFile(t *testing.T) {
	block := func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
		<-ctx.Done()
		return ctx.Err()
	}
	for _, c := range []struct {
		name   string
		do     func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error
		limit  time.Duration
		cancel bool
		state  State
		code   string
	}{
		{"the program fails", func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
			return &ExitError{Program: c.Program, Status: 1}
		}, 0, false, StateFailed, CodeClientFailed},
		{"the time limit", block, 50 * time.Millisecond, false, StateFailed, CodeTimeLimit},
		{"the person stops it", block, 0, true, StateCancelled, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			limits := DefaultLimits
			if c.limit != 0 {
				limits.ImportTime = c.limit
			}
			r := newRig(t, limits)
			r.runner.Do = c.do
			info := r.ready("app", "CREATE TABLE a (b int);\n")
			if _, err := r.m.Run(context.Background(), info.ID, info.Confirmation, r.open("app")); err != nil {
				t.Fatal(err)
			}
			if c.cancel {
				if _, err := r.m.Cancel(info.ID); err != nil {
					t.Fatal(err)
				}
			}
			info = r.wait(info.ID, StateRunning)
			if info.State != c.state || (c.code != "" && info.Failure.Code != c.code) {
				t.Fatalf("ended %+v", info)
			}
			r.noFiles()
		})
	}
}

// An inspection can be stopped, and a job that waits for its file or its
// confirmation can be ended; each leaves no file.
func TestWaitingAndInspectingJobsCanBeStopped(t *testing.T) {
	r := newRig(t, Limits{})
	release := r.drv.Transfers().HoldInspections()
	defer release()
	info, err := r.m.NewImport(context.Background(), "app", r.open("app"), engine.ImportRequest{Database: engine.Path{"app"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.Upload(info.ID, strings.NewReader("CREATE TABLE a (b int);\n"), r.open("app")); err != nil {
		t.Fatal(err)
	}
	if err := r.m.Delete(info.ID); !errors.Is(err, ErrWrongState) {
		t.Fatalf("a delete while inspecting: %v", err)
	}
	stopped, err := r.m.Cancel(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stopped.State != StateCancelled {
		t.Fatalf("stopped %+v", stopped)
	}
	r.noFiles()
	release()

	waiting, err := r.m.NewImport(context.Background(), "app", r.open("app"), engine.ImportRequest{Database: engine.Path{"app"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.m.Cancel(waiting.ID); err != nil || got.State != StateCancelled {
		t.Fatalf("a waiting job: %+v %v", got, err)
	}
	ready := r.ready("app", "CREATE TABLE a (b int);\n")
	if got, err := r.m.Cancel(ready.ID); err != nil || got.State != StateCancelled || got.Confirmation != "" {
		t.Fatalf("a ready job: %+v %v", got, err)
	}
	r.noFiles()
	if _, err := r.m.Run(context.Background(), ready.ID, ready.Confirmation, r.open("app")); !errors.Is(err, ErrWrongState) {
		t.Fatalf("a cancelled job ran: %v", err)
	}
	if _, err := r.m.Cancel(ready.ID); !errors.Is(err, ErrWrongState) {
		t.Fatalf("a cancelled job cancelled again: %v", err)
	}
}

func TestTheJobsOfASignInAreBounded(t *testing.T) {
	limits := DefaultLimits
	limits.MaxJobs, limits.MaxWorking = 3, 1
	r := newRig(t, limits)
	gate := make(chan struct{})
	r.runner.Do = func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
		select {
		case <-gate:
		case <-ctx.Done():
		}
		return ctx.Err()
	}
	first, err := r.export("app", engine.ExportRequest{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.export("app", engine.ExportRequest{}, false); !errors.Is(err, ErrTooManyWorking) {
		t.Fatalf("a second working job: %v", err)
	}
	a, err := r.m.NewImport(context.Background(), "app", r.open("app"), engine.ImportRequest{Database: engine.Path{"app"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.Upload(a.ID, strings.NewReader("x\n"), r.open("app")); !errors.Is(err, ErrTooManyWorking) {
		t.Fatalf("an inspection beside a working job: %v", err)
	}
	if _, err := r.m.NewImport(context.Background(), "app", r.open("app"), engine.ImportRequest{Database: engine.Path{"app"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.NewImport(context.Background(), "app", r.open("app"), engine.ImportRequest{Database: engine.Path{"app"}}); !errors.Is(err, ErrTooManyJobs) {
		t.Fatalf("a fourth job: %v", err)
	}
	close(gate)
	r.wait(first.ID, StateRunning)
	if len(r.m.List()) != 3 {
		t.Fatalf("jobs %d", len(r.m.List()))
	}
}

// A job is removed, with its file, once its time has passed; the manager's
// Close stops what works and removes everything.
func TestJobsAreSweptAndClosed(t *testing.T) {
	r := newRig(t, Limits{})
	r.runner.Do = func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
		_, err := io.WriteString(out, "x")
		return err
	}
	done, err := r.export("app", engine.ExportRequest{}, false)
	if err != nil {
		t.Fatal(err)
	}
	r.wait(done.ID, StateRunning)
	if len(r.files()) != 1 {
		t.Fatal("no file")
	}
	r.clock.Add(DefaultLimits.Keep - time.Second)
	r.m.Sweep()
	if _, err := r.m.Get(done.ID); err != nil {
		t.Fatal("swept before its time")
	}
	r.clock.Add(2 * time.Second)
	r.m.Sweep()
	if _, err := r.m.Get(done.ID); !errors.Is(err, ErrNoJob) {
		t.Fatal("not swept")
	}
	r.noFiles()

	// Close: a working export, a ready import, a finished export.
	finished, err := r.export("app", engine.ExportRequest{}, false)
	if err != nil {
		t.Fatal(err)
	}
	r.wait(finished.ID, StateRunning)
	r.ready("app", "CREATE TABLE a (b int);\n")
	stop := make(chan struct{})
	r.runner.Do = func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
		_, _ = io.WriteString(out, "partial")
		select {
		case <-ctx.Done():
		case <-stop:
		}
		return ctx.Err()
	}
	defer close(stop)
	working, err := r.export("app", engine.ExportRequest{}, false)
	if err != nil {
		t.Fatal(err)
	}
	r.m.Close(5 * time.Second)
	r.noFiles()
	if _, err := r.m.Get(working.ID); !errors.Is(err, ErrNoJob) {
		t.Fatal("a job outlived Close")
	}
	if _, err := r.export("app", engine.ExportRequest{}, false); !errors.Is(err, ErrClosed) {
		t.Fatalf("an export after Close: %v", err)
	}
}

// An export that ends well right after Close took its job leaves no file.
func TestAnExportFinishingAfterCloseLeavesNoFile(t *testing.T) {
	r := newRig(t, Limits{})
	proceed := make(chan struct{})
	r.runner.Do = func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
		_, _ = io.WriteString(out, "whole")
		if !letGo(proceed) {
			return errNotLetGo
		}
		return nil
	}
	info, err := r.export("app", engine.ExportRequest{}, false)
	if err != nil {
		t.Fatal(err)
	}
	r.m.mu.Lock()
	done := r.m.jobs[info.ID].done
	r.m.mu.Unlock()
	// The program does not stop when told: Close gives up waiting, and the
	// program then ends well.
	r.m.Close(10 * time.Millisecond)
	close(proceed)
	within(t, done, "the end of the export")
	r.noFiles()
}

// Close waits at most its limit in all, however many programs do not stop
// when told.
func TestCloseWaitsAtMostItsLimitInAll(t *testing.T) {
	limits := DefaultLimits
	limits.MaxWorking = 3
	r := newRig(t, limits)
	proceed := make(chan struct{})
	r.runner.Do = func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
		if !letGo(proceed) {
			return errNotLetGo
		}
		return nil
	}
	var dones []chan struct{}
	for range 3 {
		info, err := r.export("app", engine.ExportRequest{}, false)
		if err != nil {
			t.Fatal(err)
		}
		r.m.mu.Lock()
		dones = append(dones, r.m.jobs[info.ID].done)
		r.m.mu.Unlock()
	}
	closed := make(chan struct{})
	go func() {
		r.m.Close(50 * time.Millisecond)
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(testWait / 2):
		t.Error("Close waits past its limit")
	}
	close(proceed)
	for _, d := range dones {
		within(t, d, "the end of an export")
	}
	within(t, closed, "the end of Close")
	r.noFiles()
}

// A sign-in that ends stops its jobs: the programs' calls end with the
// workspace.
func TestAnEndedSignInStopsItsJobs(t *testing.T) {
	r := newRig(t, Limits{})
	r.runner.Do = func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
		_, _ = io.WriteString(out, "partial")
		<-ctx.Done()
		return ctx.Err()
	}
	info, err := r.export("app", engine.ExportRequest{}, false)
	if err != nil {
		t.Fatal(err)
	}
	_ = r.ws.Close()
	info = r.wait(info.ID, StateRunning)
	if info.State != StateFailed || info.Failure.Code != CodeEnded {
		t.Fatalf("ended %+v", info)
	}
	r.noFiles()
}

func TestTheLogKeepsItsFirstAndLastLines(t *testing.T) {
	r := newRig(t, Limits{})
	r.runner.Do = func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
		for i := range 500 {
			log(fmt.Sprintf("line %d\x01%s", i, strings.Repeat("y", 600)))
		}
		return nil
	}
	info, err := r.export("app", engine.ExportRequest{}, false)
	if err != nil {
		t.Fatal(err)
	}
	info = r.wait(info.ID, StateRunning)
	if len(info.Log) != LogHead+LogTail || info.LogCut != 500-LogHead-LogTail {
		t.Fatalf("%d lines, %d cut", len(info.Log), info.LogCut)
	}
	if !strings.HasPrefix(info.Log[0], "line 0 ") || !strings.HasPrefix(info.Log[LogHead], "line 420 ") ||
		!strings.HasPrefix(info.Log[len(info.Log)-1], "line 499 ") || len(info.Log[0]) != LogLine {
		t.Fatalf("lines %q ... %q", info.Log[0][:10], info.Log[len(info.Log)-1][:10])
	}
}

func TestTheBlankerEmptiesExactlyItsLines(t *testing.T) {
	for _, c := range []struct {
		in    string
		blank []int64
		out   string
	}{
		{"a\nb\nc\n", []int64{2}, "a\n\nc\n"},
		{"a\nb\nc", []int64{1, 3}, "\nb\n"},
		{"a\r\nb\n", []int64{1}, "\nb\n"},
		{"", []int64{1}, ""},
		{"a\nb\n", nil, "a\nb\n"},
	} {
		b := &blanker{r: bufio.NewReader(strings.NewReader(c.in)), blank: c.blank, line: 1}
		got, _ := io.ReadAll(b)
		if string(got) != c.out {
			t.Errorf("%q blank %v: %q, want %q", c.in, c.blank, got, c.out)
		}
	}
}

// stubbornProbe is a runner whose probe does not stop when told, until it is
// let go.
type stubbornProbe struct {
	*StandIn
	release chan struct{}
	entered chan struct{}
}

func (s *stubbornProbe) Probe(ctx context.Context, c engine.Command) (string, error) {
	close(s.entered)
	if !letGo(s.release) {
		return "", errNotLetGo
	}
	return s.StandIn.Probe(context.Background(), c)
}

// testWait bounds every wait of these tests: a wait that passes it fails the
// test clearly instead of holding it.
const testWait = 10 * time.Second

// errNotLetGo is what a stand-in program answers when the test did not let it
// go within testWait.
var errNotLetGo = errors.New("the test did not let the stand-in program go in time")

// letGo waits for ch to be closed, at most testWait, and reports whether it
// was. A stand-in program calls it: it runs outside the test's goroutine,
// where a test cannot fail.
func letGo(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	case <-time.After(testWait):
		return false
	}
}

// within waits for ch to be closed, and fails the test when it is not within
// testWait.
func within(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(testWait):
		t.Fatalf("%s did not happen within %v", what, testWait)
	}
}

// An inspection that ends well right after Close took its job leaves no file
// and no ready job.
func TestAnInspectionFinishingAfterCloseLeavesNoFile(t *testing.T) {
	r := newRig(t, Limits{})
	probe := &stubbornProbe{StandIn: r.runner, release: make(chan struct{}), entered: make(chan struct{})}
	r.m.runner = probe
	info, err := r.m.NewImport(context.Background(), "app", r.open("app"), engine.ImportRequest{Database: engine.Path{"app"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.Upload(info.ID, strings.NewReader("CREATE TABLE a (b int);\n"), r.open("app")); err != nil {
		t.Fatal(err)
	}
	within(t, probe.entered, "the client check")
	r.m.mu.Lock()
	j := r.m.jobs[info.ID]
	r.m.mu.Unlock()
	r.m.Close(10 * time.Millisecond)
	close(probe.release)
	within(t, j.done, "the end of the inspection")
	r.m.mu.Lock()
	state := j.info.State
	r.m.mu.Unlock()
	if state == StateReady {
		t.Fatal("a closed manager's job became ready")
	}
	r.noFiles()
}

// endsWell is a runner whose program ends well even when it was told to stop:
// it had written its whole output and exited before the stop reached it.
type endsWell struct{ *StandIn }

func (e endsWell) Run(ctx context.Context, c engine.Command, in io.Reader, out io.Writer, log func(string)) error {
	return e.Do(context.WithoutCancel(ctx), c, nil, in, out, log)
}

// An export whose program ended well just as Close took its job leaves no
// file: nothing holds the job to remove the file later.
func TestAnExportEndingWellAfterCloseLeavesNoFile(t *testing.T) {
	r := newRig(t, Limits{})
	r.m = NewManager(r.dir, endsWell{r.runner}, DefaultLimits, r.clock.Now)
	proceed := make(chan struct{})
	r.runner.Do = func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
		_, err := io.WriteString(out, "whole")
		if !letGo(proceed) {
			return errNotLetGo
		}
		return err
	}
	info, err := r.export("app", engine.ExportRequest{}, false)
	if err != nil {
		t.Fatal(err)
	}
	r.m.mu.Lock()
	done := r.m.jobs[info.ID].done
	r.m.mu.Unlock()
	r.m.Close(10 * time.Millisecond)
	close(proceed)
	within(t, done, "the end of the export")
	r.noFiles()
}

// The manager runs an import only as a command that reads the file and writes
// no file of its own.
func TestAnImportIsRunOnlyAsACommandThatReadsTheFile(t *testing.T) {
	good := engine.Command{
		Program: coretest.LoadProgram,
		Args:    []engine.Arg{{Text: "--user=app"}},
		Version: engine.VersionCheck{Args: []string{"--version"}, Pattern: `([0-9]+)`, Least: []int{1}},
		Input:   engine.StreamFile,
		Output:  engine.StreamLog,
	}
	if err := checkImportCommand(good); err != nil {
		t.Fatalf("a good command refused: %v", err)
	}
	for name, change := range map[string]func(*engine.Command){
		"reads nothing":       func(c *engine.Command) { c.Input = engine.StreamNone },
		"writes a file":       func(c *engine.Command) { c.Output = engine.StreamFile },
		"a program not plain": func(c *engine.Command) { c.Program = "../load" },
	} {
		c := good
		change(&c)
		if err := checkImportCommand(c); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}
