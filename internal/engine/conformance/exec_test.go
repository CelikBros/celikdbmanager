package conformance

import (
	"context"
	"io"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// answering is a console that answers each Run with the next of its errors,
// and counts the runs. It tests the suite's own helper, not a driver.
type answering struct {
	errs []error
	runs int
}

func (a *answering) Split(script string) ([]engine.Statement, error) {
	return []engine.Statement{{Text: script, Effect: engine.EffectRead}}, nil
}

func (a *answering) Run(context.Context, engine.Statement, engine.Limits) (engine.Outcome, error) {
	a.runs++
	if len(a.errs) == 0 {
		return done{}, nil
	}
	err := a.errs[0]
	a.errs = a.errs[1:]
	if err != nil {
		return nil, err
	}
	return done{}, nil
}

func (a *answering) InTransaction() bool                         { return false }
func (a *answering) Place(context.Context) (engine.Place, error) { return engine.Place{}, nil }
func (a *answering) Close() error                                { return nil }

// done is an outcome with no result.
type done struct{}

func (done) Next(context.Context) (engine.Result, error) { return engine.Result{}, io.EOF }
func (done) Close() error                                { return nil }

// Exec runs a statement once more only when the driver answered it as a read
// that would write (engine.DetailReadWrote); a statement that failed of itself,
// also with engine.CodeStatement, is not run twice.
func TestExecRunsAgainOnlyAReadThatWrote(t *testing.T) {
	for _, c := range []struct {
		name string
		errs []error
		runs int
		ok   bool
	}{
		{"a read that wrote, then confirmed", []error{engine.ReadWrote("refused", "25006"), nil}, 2, true},
		{"a read that wrote twice", []error{engine.ReadWrote("refused", "25006"), engine.ReadWrote("refused", "25006")}, 2, false},
		{"a plain mistake", []error{&engine.Error{Code: engine.CodeStatement, Message: "syntax", Position: -1}}, 1, false},
		{"another error", []error{&engine.Error{Code: engine.CodeNotFound, Message: "no table", Position: -1}}, 1, false},
		{"no error", nil, 1, true},
	} {
		a := &answering{errs: c.errs}
		err := execOne(a, "SELECT 1")
		if a.runs != c.runs || (err == nil) != c.ok {
			t.Errorf("%s: %d runs, %v; want %d runs, ok %v", c.name, a.runs, err, c.runs, c.ok)
		}
	}
}
