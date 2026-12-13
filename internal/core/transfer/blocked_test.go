package transfer

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// blockedWords is what a failure says of a program the system did not let the
// tool start, for the stub's dump program.
const blockedWords = "the program " + coretest.DumpProgram + " is on this computer, but the system did not let this tool start it; " +
	"a service whose sandbox lets nothing but the tool itself be started refuses it so, and the release's own service unit is one: " +
	"under it export and import do not work, and they work when a person starts the tool directly"

// A program the system did not let the tool start is its own failure: not
// missing, not failed, and with no fix of the driver (installing it again
// changes nothing), even where the caller hands one.
func TestABlockedProgramIsItsOwnFailureWithoutAFix(t *testing.T) {
	f := FailureOf(&BlockedError{Program: coretest.DumpProgram}, "stub.caution")
	if f.Code != CodeClientBlocked || f.Program != coretest.DumpProgram || f.Fix != "" || f.Found != "" || f.Least != "" ||
		f.Message != blockedWords {
		t.Fatalf("failure %+v", f)
	}
	// Carried in a client check's error, as a refused start is.
	f, ok := ClientFailure(&clientError{err: &BlockedError{Program: coretest.DumpProgram}, fix: "stub.caution"})
	if !ok || f.Code != CodeClientBlocked || f.Fix != "" {
		t.Fatalf("a refused start: %+v %v", f, ok)
	}
}

// An export whose program the system does not let the tool start is refused
// at its start, before any job is kept, and nothing runs.
func TestABlockedClientRefusesTheExportsStart(t *testing.T) {
	r := newRig(t, Limits{})
	r.runner.Blocked = map[string]bool{coretest.DumpProgram: true}
	_, err := r.export("app", engine.ExportRequest{}, false)
	f, ok := ClientFailure(err)
	if !ok || f.Code != CodeClientBlocked || f.Program != coretest.DumpProgram || f.Fix != "" || f.Message != blockedWords {
		t.Fatalf("error %v: %+v", err, f)
	}
	if len(r.m.List()) != 0 || len(r.runner.Runs()) != 0 {
		t.Fatal("a job was kept, or a program ran")
	}
	r.noFiles()
}

// An import whose program the system does not let the tool start fails at the
// end of its inspection, with the code and no fix; its file is removed, no job
// is left working, and nothing runs.
func TestABlockedClientFailsTheImportsInspection(t *testing.T) {
	r := newRig(t, Limits{})
	r.runner.Blocked = map[string]bool{coretest.LoadProgram: true}
	info := r.ready("app", "CREATE TABLE a (b int);\n")
	if info.State != StateFailed || info.Failure == nil || info.Failure.Code != CodeClientBlocked ||
		info.Failure.Program != coretest.LoadProgram || info.Failure.Fix != "" || info.Plan != nil || info.Confirmation != "" {
		t.Fatalf("inspected %+v", info)
	}
	if len(r.runner.Runs()) != 0 {
		t.Fatal("a program ran")
	}
	r.noFiles()
	for _, j := range r.m.List() {
		if j.State == StateRunning || j.State == StateInspecting {
			t.Fatalf("a job is left working: %+v", j)
		}
	}
}

// A ready import whose program the system no longer lets the tool start is
// refused at the run as a client check refuses it (the job is ready again with
// a new confirmation, nothing runs); one refused once the job runs fails with
// the code and no fix, and leaves no file. An export refused once its job
// runs fails so too.
func TestABlockedClientWhileTheJobStarts(t *testing.T) {
	t.Run("the run's check", func(t *testing.T) {
		r := newRig(t, Limits{})
		info := r.ready("app", "CREATE TABLE a (b int);\n")
		r.runner.Blocked = map[string]bool{coretest.LoadProgram: true}
		_, err := r.m.Run(context.Background(), info.ID, info.Confirmation, r.open("app"))
		f, ok := ClientFailure(err)
		if !ok || f.Code != CodeClientBlocked || f.Program != coretest.LoadProgram || f.Fix != "" {
			t.Fatalf("run: %v: %+v", err, f)
		}
		now, err := r.m.Get(info.ID)
		if err != nil || now.State != StateReady || now.Confirmation == "" || now.Confirmation == info.Confirmation {
			t.Fatalf("after the refusal: %+v %v", now, err)
		}
		if len(r.runner.Runs()) != 0 {
			t.Fatal("a program ran")
		}
	})
	refuse := func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
		return &BlockedError{Program: c.Program}
	}
	t.Run("an import's job", func(t *testing.T) {
		r := newRig(t, Limits{})
		r.runner.Do = refuse
		info := r.ready("app", "CREATE TABLE a (b int);\n")
		if _, err := r.m.Run(context.Background(), info.ID, info.Confirmation, r.open("app")); err != nil {
			t.Fatal(err)
		}
		info = r.wait(info.ID, StateRunning)
		if info.State != StateFailed || info.Failure.Code != CodeClientBlocked || info.Failure.Program != coretest.LoadProgram ||
			info.Failure.Fix != "" {
			t.Fatalf("ended %+v", info)
		}
		r.noFiles()
	})
	t.Run("an export's job", func(t *testing.T) {
		r := newRig(t, Limits{})
		r.runner.Do = refuse
		info, err := r.export("app", engine.ExportRequest{}, false)
		if err != nil {
			t.Fatal(err)
		}
		info = r.wait(info.ID, StateRunning)
		if info.State != StateFailed || info.File != nil || info.Failure.Code != CodeClientBlocked || info.Failure.Fix != "" ||
			info.Failure.Message != blockedWords {
			t.Fatalf("ended %+v", info)
		}
		r.noFiles()
	})
}

// The stand-in runner answers a program it is told is blocked as LocalRunner
// answers one under a sandbox, for a probe and for a run, and runs nothing.
func TestTheStandInAnswersABlockedProgramAsTheRunnerDoes(t *testing.T) {
	s := &StandIn{Versions: map[string]string{coretest.DumpProgram: "stub-dump 2.1"}, Blocked: map[string]bool{coretest.DumpProgram: true}}
	c := engine.Command{Program: coretest.DumpProgram, Output: engine.StreamFile,
		Version: engine.VersionCheck{Pattern: `x`, Least: []int{1}}}
	var blocked *BlockedError
	if _, err := s.Probe(context.Background(), c); !errors.As(err, &blocked) {
		t.Fatalf("probe: %v", err)
	}
	if err := s.Run(context.Background(), c, nil, io.Discard, func(string) {}); !errors.As(err, &blocked) {
		t.Fatalf("run: %v", err)
	}
	if len(s.Runs()) != 0 {
		t.Fatal("a blocked program ran")
	}
}

// A refused start is told by the start's error, and only by an error that
// says the system refused the right to run (startRefused); any other error of
// a start stays what it was.
func TestOnlyARefusedStartIsBlocked(t *testing.T) {
	for _, err := range []error{nil, errors.New("something else"), context.Canceled, io.EOF} {
		if startRefused(err, "") {
			t.Fatalf("%v was taken for a refused start", err)
		}
	}
}
