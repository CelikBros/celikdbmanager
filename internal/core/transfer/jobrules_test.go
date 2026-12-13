package transfer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// A file that defines code gets a plan that carries the driver's words on code
// and asks for the run as a change the tool cannot class; a file without code
// gets neither. The plan described again at the run is shown from the same
// inspection, so the run of a file with code is the one confirmed.
func TestThePlanSaysWhenTheFileDefinesCode(t *testing.T) {
	r := newRig(t, Limits{})
	plain := r.ready("app", "CREATE TABLE a (b int);\n")
	if plain.State != StateReady || plain.Inspection.Code != 0 || plain.Plan.Code != "" || plain.Plan.Unknown {
		t.Fatalf("a file without code: %+v %+v", plain.Inspection, plain.Plan)
	}
	code := r.ready("app", "CREATE TABLE a (b int);\n"+coretest.CodeLine+" f() RETURNS int;\n"+coretest.CodeLine+" g() RETURNS int;\n")
	if code.State != StateReady || code.Inspection.Code != 2 || code.Plan.Code != "stub.code" || !code.Plan.Unknown {
		t.Fatalf("a file with code: %+v %+v", code.Inspection, code.Plan)
	}
	// The words and the question are part of what is confirmed.
	without := *code.Plan
	without.Code, without.Unknown = "", false
	if without.digest() == code.Plan.digest() {
		t.Fatal("the words on code are not part of the plan confirmed")
	}
	if _, err := r.m.Run(context.Background(), code.ID, code.Confirmation, r.open("app")); err != nil {
		t.Fatalf("the run of the plan shown: %v", err)
	}
	if done := r.wait(code.ID, StateRunning); done.State != StateDone {
		t.Fatalf("ended %+v", done)
	}
}

// The plan's JSON, as the HTTP side and the digest see it, names code and
// unknown.
func TestThePlansWireNamesCodeAndUnknown(t *testing.T) {
	data, err := json.Marshal(planOf(engine.ImportPlan{Note: "stub.size", Code: "stub.code"}, engine.Path{"app"}, engine.Inspection{Code: 1}))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if m["code"] != "stub.code" || m["unknown"] != true || m["note"] != "stub.size" {
		t.Fatalf("plan %s", data)
	}
}

// textsDriver is the stub driver shipping one more text, in the languages
// given.
type textsDriver struct {
	coretest.Driver
	key   engine.Text
	langs []string
}

func (d textsDriver) Texts() engine.Texts {
	texts := d.Driver.Texts()
	for _, lang := range d.langs {
		texts[lang][d.key] = "words"
	}
	return texts
}

// A plan's note and words on code are texts the driver ships, in every
// language, under its own name.
func TestAPlansWordsAreTextsTheDriverShips(t *testing.T) {
	d := coretest.New()
	good := engine.ImportPlan{Note: "stub.size", Code: "stub.code"}
	if err := checkPlanTexts(d, good); err != nil {
		t.Fatalf("a good plan: %v", err)
	}
	for name, c := range map[string]struct {
		d engine.Driver
		p engine.ImportPlan
	}{
		"no note":                    {d, engine.ImportPlan{Code: "stub.code"}},
		"no words on code":           {d, engine.ImportPlan{Note: "stub.size"}},
		"a note not shipped":         {d, engine.ImportPlan{Note: "stub.other", Code: "stub.code"}},
		"words on code not shipped":  {d, engine.ImportPlan{Note: "stub.size", Code: "stub.other"}},
		"words in one language only": {textsDriver{d, "stub.other", engine.Languages[:1]}, engine.ImportPlan{Note: "stub.size", Code: "stub.other"}},
		"words of another name":      {textsDriver{d, "other.code", engine.Languages}, engine.ImportPlan{Note: "stub.size", Code: "other.code"}},
	} {
		if err := checkPlanTexts(c.d, c.p); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	// The same shipped text under the driver's own name is taken.
	if err := checkPlanTexts(textsDriver{d, "stub.other", engine.Languages}, engine.ImportPlan{Note: "stub.size", Code: "stub.other"}); err != nil {
		t.Fatalf("a text shipped in every language: %v", err)
	}
}

// A plan whose words the driver does not ship is not shown, at the inspection
// or at the run; nothing runs.
func TestAPlanWithWordsNotShippedRunsNothing(t *testing.T) {
	r := newRig(t, Limits{})
	r.drv.Transfers().SetPlanCode("stub.missing")
	info := r.ready("app", "CREATE TABLE a (b int);\n")
	if info.State != StateFailed || info.Plan != nil || info.Confirmation != "" || info.Failure.Code != CodeInternal {
		t.Fatalf("at the inspection: %+v", info)
	}
	r.noFiles()

	r.drv.Transfers().SetPlanCode("")
	info = r.ready("app", "CREATE TABLE a (b int);\n")
	if info.State != StateReady {
		t.Fatalf("inspected %+v", info)
	}
	r.drv.Transfers().SetPlanCode("stub.missing")
	if _, err := r.m.Run(context.Background(), info.ID, info.Confirmation, r.open("app")); err == nil {
		t.Fatal("a plan with words not shipped ran")
	}
	now, _ := r.m.Get(info.ID)
	if now.State != StateReady || len(r.runner.Runs()) != 0 {
		t.Fatalf("after the refused run: %+v, %d runs", now, len(r.runner.Runs()))
	}
}

// fileContents reads the files of the rig's directory, by name.
func (r *rig) fileContents() map[string]string {
	r.t.Helper()
	out := map[string]string{}
	for _, name := range r.files() {
		data, err := os.ReadFile(filepath.Join(r.dir, name))
		if err != nil {
			r.t.Fatal(err)
		}
		out[name] = string(data)
	}
	return out
}

// A file sent to an import that is no longer waiting for one (inspected and
// ready, refused, run, cancelled) is refused and changes nothing: not the job,
// not the file kept, and nothing is inspected again.
func TestASecondFileForAnImportThatHasOneIsRefused(t *testing.T) {
	r := newRig(t, Limits{})
	ready := r.ready("app", "CREATE TABLE a (b int);\n")
	refused := r.ready("app", "\\! id\n")
	run := r.ready("app", "CREATE TABLE a (b int);\n")
	if _, err := r.m.Run(context.Background(), run.ID, run.Confirmation, r.open("app")); err != nil {
		t.Fatal(err)
	}
	r.wait(run.ID, StateRunning)
	cancelled := r.ready("app", "CREATE TABLE a (b int);\n")
	if _, err := r.m.Cancel(cancelled.ID); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]string{"ready": ready.ID, "refused": refused.ID, "run": run.ID, "cancelled": cancelled.ID} {
		before, err := r.m.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		files := r.fileContents()
		plans := len(r.drv.Transfers().Imports())
		if _, err := r.m.Upload(id, strings.NewReader("GRANT ALL ON *.* TO x;\n"), r.open("app")); !errors.Is(err, ErrWrongState) {
			t.Fatalf("%s: a second file: %v", name, err)
		}
		after, err := r.m.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(before)
		a, _ := json.Marshal(after)
		if string(a) != string(b) {
			t.Fatalf("%s: the job changed:\n%s\n%s", name, b, a)
		}
		if got := r.fileContents(); len(got) != len(files) {
			t.Fatalf("%s: the files changed: %v, were %v", name, got, files)
		} else {
			for n, c := range files {
				if got[n] != c {
					t.Fatalf("%s: the file %s changed", name, n)
				}
			}
		}
		time.Sleep(20 * time.Millisecond) // an inspection, had one started, would have asked for a plan
		if len(r.drv.Transfers().Imports()) != plans {
			t.Fatalf("%s: the second file was inspected", name)
		}
	}
	if len(r.runner.Runs()) != 1 {
		t.Fatalf("runs %d", len(r.runner.Runs()))
	}
}

// The core runs an export only as a command that passes the contract's check,
// writes the file on its standard output and reads nothing: a driver that
// describes another gets no job, and no program runs.
func TestAnExportCommandTheCoreDoesNotRunGetsNoJob(t *testing.T) {
	for name, change := range map[string]func(*engine.Command){
		"a program not plain": func(c *engine.Command) { c.Program = "../stub-dump" },
		"output to the log":   func(c *engine.Command) { c.Output = engine.StreamLog },
		"no output":           func(c *engine.Command) { c.Output = engine.StreamNone },
		"reads the file":      func(c *engine.Command) { c.Input = engine.StreamFile },
		"reads the log":       func(c *engine.Command) { c.Input = engine.StreamLog },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, Limits{})
			r.drv.Transfers().BreakExports(change)
			_, err := r.export("app", engine.ExportRequest{}, false)
			if err == nil {
				t.Fatal("the export started")
			}
			if _, ok := ClientFailure(err); ok {
				t.Fatalf("refused as a client's failure: %v", err)
			}
			if len(r.m.List()) != 0 || len(r.runner.Runs()) != 0 {
				t.Fatal("a job was kept, or a program ran")
			}
			r.noFiles()
		})
	}
}

// Only an export that ended well is downloaded: not one that runs, one that
// was stopped, nor an import's file.
func TestADownloadOfWhatIsNotAFinishedExportIsRefused(t *testing.T) {
	r := newRig(t, Limits{})
	release := make(chan struct{})
	r.runner.Do = func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
		if in != nil {
			_, err := io.Copy(io.Discard, in)
			return err
		}
		if _, err := io.WriteString(out, "partial"); err != nil {
			return err
		}
		if w, ok := out.(interface{ Flush() error }); ok {
			_ = w.Flush()
		}
		select {
		case <-release:
		case <-ctx.Done():
		case <-time.After(testWait):
			return errNotLetGo
		}
		return ctx.Err()
	}
	info, err := r.export("app", engine.ExportRequest{}, false)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(testWait)
	for len(r.fileContents()) == 0 || r.fileContents()[r.files()[0]] == "" {
		if time.Now().After(deadline) {
			t.Fatal("the running export wrote nothing")
		}
		time.Sleep(time.Millisecond)
	}
	if _, _, err := r.m.Download(info.ID); !errors.Is(err, ErrWrongState) {
		t.Fatalf("a download of a running export: %v", err)
	}
	if _, err := r.m.Cancel(info.ID); err != nil {
		t.Fatal(err)
	}
	close(release)
	if got := r.wait(info.ID, StateRunning); got.State != StateCancelled {
		t.Fatalf("stopped %+v", got)
	}
	if _, _, err := r.m.Download(info.ID); !errors.Is(err, ErrWrongState) {
		t.Fatalf("a download of a stopped export: %v", err)
	}
	ready := r.ready("app", "CREATE TABLE a (b int);\n")
	if len(r.files()) != 1 {
		t.Fatalf("the ready import keeps %v", r.files())
	}
	if _, _, err := r.m.Download(ready.ID); !errors.Is(err, ErrWrongState) {
		t.Fatalf("a download of an import's file: %v", err)
	}
}

// A job deleted, swept or closed while its export is being downloaded keeps
// its file until the last download is closed, and then the file is gone (a
// system may refuse to remove a file that is open). The downloads read the
// whole file meanwhile.
func TestADownloadKeepsItsFileUntilItIsClosed(t *testing.T) {
	const dump = "CREATE TABLE a (b int);\n"
	for _, how := range []string{"delete", "sweep", "close"} {
		t.Run(how, func(t *testing.T) {
			r := newRig(t, Limits{})
			r.runner.Do = func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
				_, err := io.WriteString(out, dump)
				return err
			}
			info, err := r.export("app", engine.ExportRequest{}, false)
			if err != nil {
				t.Fatal(err)
			}
			r.wait(info.ID, StateRunning)
			first, _, err := r.m.Download(info.ID)
			if err != nil {
				t.Fatal(err)
			}
			second, _, err := r.m.Download(info.ID)
			if err != nil {
				t.Fatal(err)
			}
			switch how {
			case "delete":
				if err := r.m.Delete(info.ID); err != nil {
					t.Fatal(err)
				}
			case "sweep":
				r.clock.Add(DefaultLimits.Keep + time.Second)
				r.m.Sweep()
			case "close":
				r.m.Close(time.Second)
			}
			if _, err := r.m.Get(info.ID); !errors.Is(err, ErrNoJob) {
				t.Fatalf("the job outlived %s: %v", how, err)
			}
			if len(r.files()) != 1 {
				t.Fatalf("the file of an open download is gone: %v", r.files())
			}
			for _, d := range []io.ReadCloser{first, second} {
				data, err := io.ReadAll(d)
				if err != nil || string(data) != dump {
					t.Fatalf("read %q (%v)", data, err)
				}
			}
			if err := first.Close(); err != nil {
				t.Fatal(err)
			}
			if len(r.files()) != 1 {
				t.Fatal("the file is gone while a download is still open")
			}
			_ = first.Close() // a second close changes nothing
			if len(r.files()) != 1 {
				t.Fatal("a second close of one download removed the file")
			}
			if err := second.Close(); err != nil {
				t.Fatal(err)
			}
			r.noFiles()
		})
	}
}
