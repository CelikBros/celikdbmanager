package coretest

import (
	"context"
	"strings"
	"sync/atomic"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The stub's changes of definitions (engine.Definitions), for the HTTP side's
// tests: every container takes views and triggers; the view v reads "SELECT 1"
// under the mark "m1"; Wide names a view whose definition, and whose plans,
// are large; Stale a view whose plans answer engine.CodeStructureChanged when
// they run. A text is refused (engine.CodeTextRefused) unless it begins with
// "CREATE", at the place of its first byte; a text that holds "UNKNOWN" is
// classed engine.EffectUnknown, as a driver's classifier may class a text it
// cannot tell. The contract's own check
// (engine.CheckDefinitionRequest) holds every request.

// stubKinds are the kinds every container of the stub takes.
func stubKinds() []engine.DefinitionKind {
	return []engine.DefinitionKind{
		{Kind: engine.KindView, Word: "VIEW", Start: "CREATE VIEW new AS SELECT 1", Replace: true, Rename: true},
		{Kind: engine.KindTrigger, Word: "TRIGGER", Start: "CREATE TRIGGER new ON t", OnTable: true},
	}
}

// DefinitionRuns counts the runs of planned changes of definitions that
// reached the stub.
func (s *State) DefinitionRuns() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.definitionRuns
}

func stubDefinition(ref engine.DefinitionRef) engine.Definition {
	def := engine.Definition{Object: ref, Text: "CREATE OR REPLACE VIEW " + ref.Name + " AS SELECT 1", Mark: "m1", InPlace: true,
		Notes: []engine.Text{"stub.change.note"}}
	if ref.Name == Wide {
		def.Text = "CREATE OR REPLACE VIEW wide AS SELECT '" + strings.Repeat("<", engine.MaxDefinitionText-64) + "'"
	}
	return def
}

func (s *Session) DefinitionKinds(ctx context.Context, container engine.Path) ([]engine.DefinitionKind, error) {
	if len(container) == 1 && container[0] == "locked" {
		return nil, locked()
	}
	return stubKinds(), nil
}

func (s *Session) Definition(ctx context.Context, ref engine.DefinitionRef) (engine.Definition, error) {
	if stop, err := s.structureCall(ctx, ref.Name); stop {
		return engine.Definition{}, err
	}
	if ref.Name == "new" {
		return engine.Definition{}, &engine.Error{Code: engine.CodeNotFound, Position: -1, Message: "there is no view new"}
	}
	return stubDefinition(ref), nil
}

func (s *Session) PlanDefinition(ctx context.Context, req engine.DefinitionRequest) (engine.PlannedDefinition, error) {
	switch req.Object.Name {
	case "wait":
		s.wait(ctx)
		return nil, stopped()
	case "locked":
		return nil, locked()
	}
	if err := engine.CheckDefinitionRequest(s.Features(), stubKinds(), req); err != nil {
		return nil, err
	}
	if req.Op != engine.DefinitionMake && req.Mark != stubDefinition(req.Object).Mark {
		return nil, engine.StructureChanged("the object is no longer what was read")
	}
	plan := engine.DefinitionPlan{Op: req.Op, Object: req.Object, AllOrNothing: true}
	switch req.Op {
	case engine.DefinitionMake, engine.DefinitionReplace:
		if !strings.HasPrefix(req.Text, "CREATE") {
			return nil, engine.TextRefused(0, "the text does not begin with CREATE")
		}
		if req.Op == engine.DefinitionMake {
			plan.Object.Name = "made"
		}
		effect := engine.EffectStructure
		if strings.Contains(req.Text, "UNKNOWN") {
			effect = engine.EffectUnknown
		}
		plan.Statements = []engine.PlannedStatement{{Text: "USE stub", Effect: engine.EffectSession},
			{Text: req.Text, Effect: effect}}
	case engine.DefinitionRename:
		plan.Statements = []engine.PlannedStatement{{Text: "RENAME " + req.Object.Name + " TO " + req.Name, Effect: engine.EffectStructure}}
	case engine.DefinitionDrop:
		plan.Statements = []engine.PlannedStatement{{Text: "DROP VIEW " + req.Object.Name, Effect: engine.EffectDestructive}}
		plan.Notes = []engine.Text{"stub.change.note"}
	}
	if req.Object.Name == Wide {
		plan.Statements[len(plan.Statements)-1].Text += " -- " + strings.Repeat("<", engine.MaxDefinitionText-64)
	}
	return &stubDefinitionChange{s: s, req: req, plan: plan}, nil
}

type stubDefinitionChange struct {
	s    *Session
	req  engine.DefinitionRequest
	plan engine.DefinitionPlan
	ran  atomic.Bool
}

func (c *stubDefinitionChange) Plan() engine.DefinitionPlan { return c.plan }

func (c *stubDefinitionChange) Run(ctx context.Context) (engine.DefinitionResult, error) {
	if !c.ran.CompareAndSwap(false, true) {
		return engine.DefinitionResult{}, &engine.Error{Code: engine.CodeNotFound, Position: -1, Message: "the plan has run already"}
	}
	st := c.s.driver.State
	st.mu.Lock()
	st.definitionRuns++
	st.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return engine.DefinitionResult{}, stopped()
	}
	if c.req.Object.Name == Stale {
		return engine.DefinitionResult{}, engine.StructureChanged("the object is no longer what the plan was made from")
	}
	out := engine.DefinitionResult{Container: c.req.Object.Path}
	object := c.plan.Object
	switch c.req.Op {
	case engine.DefinitionRename:
		object.Name = c.req.Name
	case engine.DefinitionDrop:
		return out, nil
	}
	if c.req.Object.Name == Wide {
		for range 20 {
			out.Warnings = append(out.Warnings, strings.Repeat("<", 16<<10))
		}
	}
	out.Object = &object
	return out, nil
}
