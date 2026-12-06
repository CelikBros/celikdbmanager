package work

import (
	"context"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Planned changes of a definition (engine.PlannedDefinition) are kept and run
// as planned changes of rows and of tables are (change.go): on the
// connection's entry, by an identifier, at most once, within PlanLife, sharing
// MaxPlans with them.

// PlannedDefinition is a change of a definition the workspace keeps: its
// identifier, the plan, and when it expires.
type PlannedDefinition struct {
	ID      string
	Plan    engine.DefinitionPlan
	Expires time.Time
}

// PlanDefinition plans a change of a definition on the session of a call and
// keeps the plan on the call's connection. A session that does not implement
// engine.Definitions is refused with engine.CodeNotSupported. The call stays
// the caller's to end.
func (w *Workspace) PlanDefinition(call *Call, req engine.DefinitionRequest) (PlannedDefinition, error) {
	defs, ok := call.Session.(engine.Definitions)
	if !ok {
		return PlannedDefinition{}, &engine.Error{Code: engine.CodeNotSupported, Position: -1,
			Message: "this connection does not change definitions"}
	}
	change, err := defs.PlanDefinition(call.Ctx, req)
	if err != nil {
		return PlannedDefinition{}, err
	}
	if cut := call.Interrupted(); cut != nil {
		return PlannedDefinition{}, cut
	}
	id, expires := w.keep(call, &heldPlan{definition: change})
	return PlannedDefinition{ID: id, Plan: change.Plan(), Expires: expires}, nil
}

// TakeDefinitionPlan takes a kept change of a definition out of the
// connection's entry and starts a call for its run, as TakePlan does a change
// of rows. A plan of another kind is not taken by it, nor a change of a
// definition by TakePlan or TakeTablePlan.
func (w *Workspace) TakeDefinitionPlan(ctx context.Context, connID, planID string) (*Call, engine.PlannedDefinition, error) {
	call, p, err := w.take(ctx, connID, planID, func(p *heldPlan) bool { return p.definition != nil })
	if err != nil {
		return nil, nil, err
	}
	return call, p.definition, nil
}
