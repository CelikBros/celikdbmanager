package work

import (
	"context"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Planned changes of a table's structure (engine.TableChange) are kept and run
// as planned changes of rows are (change.go): on the connection's entry, by an
// identifier, at most once, within PlanLife, sharing MaxPlans with them.

// PlannedTable is a structure change the workspace keeps: its identifier, the
// plan, and when it expires.
type PlannedTable struct {
	ID      string
	Plan    engine.TablePlan
	Expires time.Time
}

// PlanTable plans a change of a table's structure on the session of a call and
// keeps the plan on the call's connection. A session that does not implement
// engine.Tables is refused with engine.CodeNotSupported. The call stays the
// caller's to end.
func (w *Workspace) PlanTable(call *Call, req engine.TableRequest) (PlannedTable, error) {
	tables, ok := call.Session.(engine.Tables)
	if !ok {
		return PlannedTable{}, &engine.Error{Code: engine.CodeNotSupported, Position: -1,
			Message: "this connection does not change the structure of tables"}
	}
	change, err := tables.PlanTable(call.Ctx, req)
	if err != nil {
		return PlannedTable{}, err
	}
	if cut := call.Interrupted(); cut != nil {
		return PlannedTable{}, cut
	}
	id, expires := w.keep(call, &heldPlan{table: change})
	return PlannedTable{ID: id, Plan: change.Plan(), Expires: expires}, nil
}

// TakeTablePlan takes a kept structure change out of the connection's entry
// and starts a call for its run, as TakePlan does a change of rows. A plan of
// rows is not taken by it, nor a structure change by TakePlan.
func (w *Workspace) TakeTablePlan(ctx context.Context, connID, planID string) (*Call, engine.TableChange, error) {
	call, p, err := w.take(ctx, connID, planID, func(p *heldPlan) bool { return p.table != nil })
	if err != nil {
		return nil, nil, err
	}
	return call, p.table, nil
}
