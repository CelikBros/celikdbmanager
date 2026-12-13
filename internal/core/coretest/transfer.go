package coretest

import (
	"bufio"
	"context"
	"io"
	"strings"
	"sync"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The stub's transfers describe commands of the program DumpProgram (export)
// and LoadProgram (import), which the core's tests run with a stand-in runner.
// Each command carries the stub password in a file named "pw", never in a text.
const (
	DumpProgram = "stub-dump"
	LoadProgram = "stub-load"
)

// MightyUser is a user the stub refuses imports for, as a driver refuses a
// user whose rights reach beyond the database (engine.CodePrivileged).
const MightyUser = "mighty"

// BoxedUser signs in to a session that offers neither export nor import, as a
// session of a product the driver does not run the client programs for.
const BoxedUser = "boxed"

// transferAnswers narrows a session's answers by its user (see BoxedUser).
func transferAnswers(user string, answers map[engine.Feature]engine.Answer) {
	if user == BoxedUser {
		answers[engine.TransferExport] = engine.Answer{Support: engine.NotSupported, Note: "Not for this user."}
		answers[engine.TransferImport] = engine.Answer{Support: engine.NotSupported, Note: "Not for this user."}
	}
}

// The stub's inspection reads a file line by line. A line that starts with
// RefuseLine is refused (engine.RefuseShellOrFiles), one that starts with
// BlankLine is to be fed blank (engine.Inspection.Blank), and every other line
// that holds more than blanks is one statement, whose first word is its kind.
// A line "DROP ..." counts as destructive; one that starts with CodeLine
// defines code (engine.Inspection.Code), one that starts with UnknownLine is
// not classed (engine.Inspection.Unknown); the first of either is
// engine.Inspection.UnsureFrom.
const (
	RefuseLine  = "\\!"
	BlankLine   = "\\restrict"
	CodeLine    = "CREATE FUNCTION"
	UnknownLine = "UPDATE"
)

// TransferState is what the core's tests set of the stub's transfers.
type TransferState struct {
	mu sync.Mutex
	// planNote changes the note of every plan from now on, so that a plan is
	// no longer the one confirmed.
	planNote engine.Text
	// planCode, when set, is the words on code of every plan from now on.
	planCode engine.Text
	// breakExport, when set, changes every export command described.
	breakExport func(*engine.Command)
	// inspectGate, when set, holds every inspection until it is closed.
	inspectGate chan struct{}
	exports     []engine.ExportRequest
	imports     []engine.ImportRequest
	// inputEnd, when set, is the end of the input of every import command
	// from now on (engine.Command.InputEnd).
	inputEnd string
	// stops are the imports StopImport was called for.
	stops []engine.ImportRequest
	// stopAnswer is what StopImport answers from now on (nil: the
	// context's error); stopHook, when set, runs inside StopImport first.
	stopAnswer error
	stopHook   func()
}

// SetStopHook makes StopImport run hook first, from now on.
func (t *TransferState) SetStopHook(hook func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stopHook = hook
}

// SetStopAnswer makes StopImport answer err from now on.
func (t *TransferState) SetStopAnswer(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stopAnswer = err
}

// SetInputEnd makes every import command from now on end its input with end.
func (t *TransferState) SetInputEnd(end string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.inputEnd = end
}

// Stops returns the imports StopImport was called for so far.
func (t *TransferState) Stops() []engine.ImportRequest {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]engine.ImportRequest(nil), t.stops...)
}

var transferStates sync.Map // *State -> *TransferState

// Transfers returns the transfer state of a stub driver.
func (s *State) Transfers() *TransferState {
	t, _ := transferStates.LoadOrStore(s, &TransferState{})
	return t.(*TransferState)
}

// ChangePlans makes every plan from now on differ from those shown before.
func (t *TransferState) ChangePlans() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.planNote = "stub.unread"
}

// SetPlanCode makes every plan from now on give code as its words on code.
func (t *TransferState) SetPlanCode(code engine.Text) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.planCode = code
}

// BreakExports makes every export command from now on pass through change,
// as a driver that describes a command the core does not run.
func (t *TransferState) BreakExports(change func(*engine.Command)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.breakExport = change
}

// HoldInspections holds every inspection until release is called.
func (t *TransferState) HoldInspections() (release func()) {
	gate := make(chan struct{})
	t.mu.Lock()
	t.inspectGate = gate
	t.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			t.mu.Lock()
			t.inspectGate = nil
			t.mu.Unlock()
			close(gate)
		})
	}
}

// Exports returns the export requests the stub was asked for.
func (t *TransferState) Exports() []engine.ExportRequest {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]engine.ExportRequest(nil), t.exports...)
}

// Imports returns the import requests the stub described plans for.
func (t *TransferState) Imports() []engine.ImportRequest {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]engine.ImportRequest(nil), t.imports...)
}

// ExportForm implements engine.TransferForms.
func (Driver) ExportForm() []engine.Field {
	return []engine.Field{{Key: "pages", Kind: engine.FieldToggle, Label: "stub.pages", Default: "true"}}
}

// ImportForm implements engine.TransferForms.
func (Driver) ImportForm() []engine.Field {
	return []engine.Field{{Key: "engine", Kind: engine.FieldChoice, Label: "stub.engine", Default: "plain",
		Choices: []engine.Choice{{Value: "plain", Label: "stub.shelf"}, {Value: "fast", Label: "stub.shelves"}}}}
}

func (s *Session) live() error {
	if s.IsClosed() {
		return &engine.Error{Code: engine.CodeConnectionLost, Message: "the session is closed", Position: -1}
	}
	return nil
}

// stubCommand is the command of a stub program, signing in with the stub
// password through a file.
func (s *Session) stubCommand(program string) engine.Command {
	return engine.Command{
		Program: program,
		Args:    []engine.Arg{{Text: "--password-file=", File: "pw"}, {Text: "--user=" + s.user}},
		Env:     []engine.EnvVar{{Name: "STUB_LANG", Value: "C"}},
		Files:   []engine.CommandFile{{Name: "pw", Content: engine.NewSecret(Password)}},
		Version: engine.VersionCheck{Args: []string{"--version"}, Pattern: `^` + program + ` ([0-9]+)\.([0-9]+)`, Least: []int{2, 0}, Fix: "stub.caution"},
	}
}

// Export implements engine.Transfers.
func (s *Session) Export(ctx context.Context, req engine.ExportRequest) (engine.Command, error) {
	if err := s.live(); err != nil {
		return engine.Command{}, err
	}
	if len(req.Database) != 1 || req.Database[0] == "missing" {
		return engine.Command{}, notFound("database")
	}
	t := s.driver.Transfers()
	t.mu.Lock()
	t.exports = append(t.exports, req)
	change := t.breakExport
	t.mu.Unlock()
	c := s.stubCommand(DumpProgram)
	c.Args = append(c.Args, engine.Arg{Text: "--database=" + req.Database[0]})
	for _, tb := range req.Tables {
		c.Args = append(c.Args, engine.Arg{Text: "--table=" + tb.Name})
	}
	if req.Options["pages"] == "true" {
		c.Args = append(c.Args, engine.Arg{Text: "--pages"})
	}
	c.Output = engine.StreamFile
	if change != nil {
		change(&c)
	}
	return c, nil
}

// Inspect implements engine.Transfers.
func (s *Session) Inspect(ctx context.Context, req engine.ImportRequest, file io.Reader) (engine.Inspection, error) {
	if err := s.live(); err != nil {
		return engine.Inspection{}, err
	}
	t := s.driver.Transfers()
	t.mu.Lock()
	gate := t.inspectGate
	t.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return engine.Inspection{}, ctx.Err()
		}
	}
	var in engine.Inspection
	kinds := map[string]int64{}
	sc := bufio.NewScanner(file)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	var line int64
	for sc.Scan() {
		line++
		text := sc.Text()
		switch {
		case strings.HasPrefix(text, RefuseLine):
			in.Refusals = append(in.Refusals, engine.Refusal{Line: line, Rule: engine.RefuseShellOrFiles, Reason: "stub.caution", Excerpt: text})
		case strings.HasPrefix(text, BlankLine):
			in.Blank = append(in.Blank, line)
		case strings.TrimSpace(text) != "":
			in.Statements++
			word := strings.ToUpper(strings.Fields(text)[0])
			kinds[word]++
			if word == "DROP" {
				in.Destructive++
			}
			if strings.HasPrefix(text, CodeLine) {
				in.Code++
			}
			if strings.HasPrefix(text, UnknownLine) {
				in.Unknown++
			}
			if (strings.HasPrefix(text, CodeLine) || strings.HasPrefix(text, UnknownLine)) && in.UnsureFrom == 0 {
				in.UnsureFrom = line
			}
		}
		if err := ctx.Err(); err != nil {
			return engine.Inspection{}, err
		}
	}
	if err := sc.Err(); err != nil {
		return engine.Inspection{}, err
	}
	for w, n := range kinds {
		in.Kinds = append(in.Kinds, engine.StatementKind{Words: w, Count: n})
	}
	return in, nil
}

// Import implements engine.Transfers.
func (s *Session) Import(ctx context.Context, req engine.ImportRequest) (engine.ImportPlan, error) {
	if err := s.live(); err != nil {
		return engine.ImportPlan{}, err
	}
	if s.user == MightyUser {
		return engine.ImportPlan{}, &engine.Error{Code: engine.CodePrivileged, Position: -1,
			Message: "the user " + s.user + " holds rights beyond the database", Details: []string{"beyond_database", "Not a word"}}
	}
	if len(req.Database) != 1 || req.Database[0] == "missing" {
		return engine.ImportPlan{}, notFound("database")
	}
	if !engine.ValidNonce(req.Nonce) {
		return engine.ImportPlan{}, &engine.Error{Code: engine.CodeNotSupported, Message: "no nonce", Position: -1}
	}
	t := s.driver.Transfers()
	t.mu.Lock()
	t.imports = append(t.imports, req)
	note, code, end := t.planNote, t.planCode, t.inputEnd
	t.mu.Unlock()
	if note == "" {
		note = "stub.size"
	}
	if code == "" {
		code = "stub.code"
	}
	c := s.stubCommand(LoadProgram)
	c.Args = append(c.Args, engine.Arg{Text: "--database=" + req.Database[0]}, engine.Arg{Text: "--guard=" + req.Nonce},
		engine.Arg{Text: "--engine=" + req.Options["engine"]})
	c.Input = engine.StreamFile
	c.InputEnd = end
	c.Output = engine.StreamLog
	return engine.ImportPlan{Command: c, User: s.user, Atomic: true, Note: note, Code: code}, nil
}

// StopImport implements engine.Transfers: it records the call and answers
// what SetStopAnswer set.
func (s *Session) StopImport(ctx context.Context, req engine.ImportRequest) error {
	t := s.driver.Transfers()
	t.mu.Lock()
	hook := t.stopHook
	t.mu.Unlock()
	if hook != nil {
		hook()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stops = append(t.stops, req)
	if t.stopAnswer != nil {
		return t.stopAnswer
	}
	return ctx.Err()
}
