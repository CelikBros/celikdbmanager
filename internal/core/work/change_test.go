package work

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// deleteOne is a change of the stub's table: the delete of one row.
func deleteOne(id string) engine.ChangeRequest {
	return engine.ChangeRequest{Relation: engine.Ref{Path: engine.Path{"app"}, Kind: engine.KindTable, Name: "t"},
		Kind: engine.ChangeDelete, Rows: []engine.RowRef{{Values: map[string]engine.Value{"id": {Text: id, Size: int64(len(id))}}}},
		Limits: limits}
}

// keepPlan plans a change on a connection of the workspace.
func keepPlan(t *testing.T, w *Workspace, conn string, req engine.ChangeRequest) Planned {
	t.Helper()
	call, err := w.Call(context.Background(), conn)
	if err != nil {
		t.Fatal(err)
	}
	defer call.Done()
	p, err := w.PlanChange(call, req)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// runPlan runs a kept plan.
func runPlan(w *Workspace, conn, id string) (engine.ChangeResult, error) {
	call, change, err := w.TakePlan(context.Background(), conn, id)
	if err != nil {
		return engine.ChangeResult{}, err
	}
	defer call.Done()
	return change.Run(call.Ctx)
}

// A kept plan runs once, on its own connection, within its life, and not
// after its connection's open work was closed; a connection keeps at most
// MaxPlans, the oldest dropped first.
func TestAPlanRunsOnceOnItsConnectionWithinItsLife(t *testing.T) {
	w, d, clock := workspace(t)

	t.Run("once", func(t *testing.T) {
		p := keepPlan(t, w, "c1", deleteOne("1"))
		if p.Plan.Kind != engine.ChangeDelete || p.Plan.Rows != 1 || len(p.Plan.Statements) != 1 {
			t.Fatalf("plan: %+v", p.Plan)
		}
		if !p.Expires.Equal(clock.Now().Add(PlanLife)) {
			t.Errorf("the plan expires at %v, want %v", p.Expires, clock.Now().Add(PlanLife))
		}
		before := d.ChangeRuns()
		if r, err := runPlan(w, "c1", p.ID); err != nil || r.Deleted != 1 {
			t.Fatalf("the run: %+v %v", r, err)
		}
		if _, err := runPlan(w, "c1", p.ID); !errors.Is(err, ErrUnknownPlan) {
			t.Fatalf("the second run: %v, want ErrUnknownPlan", err)
		}
		if got := d.ChangeRuns() - before; got != 1 {
			t.Errorf("the engine saw %d runs, want 1", got)
		}
	})

	t.Run("another connection", func(t *testing.T) {
		p := keepPlan(t, w, "c1", deleteOne("1"))
		other, err := w.Call(context.Background(), "c2")
		if err != nil {
			t.Fatal(err)
		}
		other.Done()
		before := d.ChangeRuns()
		if _, err := runPlan(w, "c2", p.ID); !errors.Is(err, ErrUnknownPlan) {
			t.Fatalf("a run on another connection: %v, want ErrUnknownPlan", err)
		}
		if _, err := runPlan(w, "c3", p.ID); !errors.Is(err, ErrUnknownPlan) {
			t.Fatalf("a run on a connection that is not open: %v, want ErrUnknownPlan", err)
		}
		if d.ChangeRuns() != before {
			t.Fatal("a refused run reached the engine")
		}
		// The refusals did not spend it.
		if _, err := runPlan(w, "c1", p.ID); err != nil {
			t.Fatalf("the run on its own connection: %v", err)
		}
	})

	t.Run("expired", func(t *testing.T) {
		p := keepPlan(t, w, "c1", deleteOne("1"))
		clock.Add(PlanLife - time.Second)
		q := keepPlan(t, w, "c1", deleteOne("2"))
		clock.Add(time.Second)
		before := d.ChangeRuns()
		if _, err := runPlan(w, "c1", p.ID); !errors.Is(err, ErrUnknownPlan) {
			t.Fatalf("an expired plan: %v, want ErrUnknownPlan", err)
		}
		if d.ChangeRuns() != before {
			t.Fatal("an expired plan reached the engine")
		}
		if _, err := runPlan(w, "c1", q.ID); err != nil {
			t.Fatalf("a plan within its life: %v", err)
		}
	})

	t.Run("closed", func(t *testing.T) {
		p := keepPlan(t, w, "c1", deleteOne("1"))
		w.CloseConnection("c1")
		before := d.ChangeRuns()
		if _, err := runPlan(w, "c1", p.ID); !errors.Is(err, ErrUnknownPlan) {
			t.Fatalf("a plan of open work that was closed, before it opens again: %v, want ErrUnknownPlan", err)
		}
		again, err := w.Call(context.Background(), "c1")
		if err != nil {
			t.Fatal(err)
		}
		again.Done()
		if _, err := runPlan(w, "c1", p.ID); !errors.Is(err, ErrUnknownPlan) {
			t.Fatalf("a plan of open work that was closed: %v, want ErrUnknownPlan", err)
		}
		if d.ChangeRuns() != before {
			t.Fatal("a plan of closed open work reached the engine")
		}
		// The open work made again keeps plans of its own.
		q := keepPlan(t, w, "c1", deleteOne("1"))
		if _, err := runPlan(w, "c1", q.ID); err != nil {
			t.Fatalf("a plan made after the connection opened again: %v", err)
		}
	})

	t.Run("bounded", func(t *testing.T) {
		var ids []string
		for range MaxPlans + 2 {
			ids = append(ids, keepPlan(t, w, "c1", deleteOne("1")).ID)
			clock.Add(time.Millisecond)
		}
		for i, id := range ids {
			_, err := runPlan(w, "c1", id)
			if dropped := i < 2; dropped != errors.Is(err, ErrUnknownPlan) || !dropped && err != nil {
				t.Errorf("plan %d of %d: %v", i, len(ids), err)
			}
		}
	})

	t.Run("refused by the driver", func(t *testing.T) {
		call, err := w.Call(context.Background(), "c1")
		if err != nil {
			t.Fatal(err)
		}
		defer call.Done()
		req := deleteOne("1")
		req.Rows = append(req.Rows, req.Rows[0])
		var input *engine.InputError
		if _, err := w.PlanChange(call, req); !errors.As(err, &input) || input.Field != "rows" || input.Index != 1 {
			t.Fatalf("a delete naming one row twice: %v", err)
		}
		req = deleteOne("1")
		req.Relation.Name = coretest.Cautioned
		if _, err := w.PlanChange(call, req); engine.CodeOf(err) != engine.CodeNotSupported {
			t.Fatalf("a delete of a relation that takes inserts only: %v", err)
		}
	})
}

// Closing the workspace (the sign-in ends) drops every plan: none of them
// reaches the engine afterwards.
func TestTheEndOfTheWorkDropsItsPlans(t *testing.T) {
	w, d, _ := workspace(t)
	p := keepPlan(t, w, "c1", deleteOne("1"))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	before := d.ChangeRuns()
	if _, err := runPlan(w, "c1", p.ID); !errors.Is(err, ErrEnded) {
		t.Fatalf("a plan of ended work: %v, want ErrEnded", err)
	}
	if d.ChangeRuns() != before {
		t.Fatal("a plan of ended work reached the engine")
	}
}
