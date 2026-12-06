package work

import (
	"context"
	"errors"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Planned changes of rows (engine.Change): the workspace keeps each plan the
// person was shown until it runs, and runs it by its identifier, so that the
// SQL that runs is the SQL that was shown and the browser never sends SQL
// back.
//
// A plan belongs to one connection's open work: it is kept on the
// connection's entry, the one that holds the engine session it was made on,
// and found only by that connection's identifier in that person's workspace
// (another sign-in has another workspace). It runs at most once: it is taken
// out before it runs, so a second request for it does not find it, also while
// the first still runs. It expires PlanLife after it was made. An entry holds
// one engine session for its whole life (closing the connection's open work
// removes the entry, and opening it again makes a new one), so a plan always
// runs on the session it was made on, and closing the connection's open work,
// or the workspace, drops every plan of it with the entry.

const (
	// PlanLife is how long a plan may wait for its run.
	PlanLife = 2 * time.Minute
	// MaxPlans bounds the plans one connection keeps; making one more drops
	// the expired ones and then the oldest.
	MaxPlans = 16
)

// ErrUnknownPlan: there is no such plan on the connection. It ran already, it
// expired, it was dropped for newer ones, it belongs to another connection or
// sign-in, or the connection's open work was closed since.
var ErrUnknownPlan = errors.New("there is no such plan")

// heldPlan is a plan kept on a connection's entry: a change of rows, or a
// change of a table's structure (tables.go). Both kinds share the entry's
// bound (MaxPlans), and a plan is taken only as its own kind.
type heldPlan struct {
	change     engine.Change
	table      engine.TableChange
	definition engine.PlannedDefinition
	made       time.Time
}

// Planned is a plan the workspace keeps: its identifier, the plan, and when it
// expires.
type Planned struct {
	ID      string
	Plan    engine.Plan
	Expires time.Time
}

// PlanChange plans a change on the session of a call (Call or CallOpen) and
// keeps the plan on the call's connection. The call stays the caller's to end.
func (w *Workspace) PlanChange(call *Call, req engine.ChangeRequest) (Planned, error) {
	change, err := call.Session.Plan(call.Ctx, req)
	if err != nil {
		return Planned{}, err
	}
	if cut := call.Interrupted(); cut != nil {
		return Planned{}, cut
	}
	id, expires := w.keep(call, &heldPlan{change: change})
	return Planned{ID: id, Plan: change.Plan(), Expires: expires}, nil
}

// keep keeps a plan on the call's connection, after dropping the expired ones
// and then the oldest beyond MaxPlans, and answers its identifier and when it
// expires.
func (w *Workspace) keep(call *Call, p *heldPlan) (string, time.Time) {
	now := w.now()
	p.made = now
	id := randomID()
	w.mu.Lock()
	defer w.mu.Unlock()
	// An entry closed meanwhile is no longer in the workspace: a plan kept
	// on it is never found (TakePlan), and goes with it.
	c := call.c
	if c.plans == nil {
		c.plans = make(map[string]*heldPlan)
	}
	for pid, p := range c.plans {
		if now.Sub(p.made) >= PlanLife {
			delete(c.plans, pid)
		}
	}
	for len(c.plans) >= MaxPlans {
		var oldest string
		for pid, p := range c.plans {
			if oldest == "" || p.made.Before(c.plans[oldest].made) {
				oldest = pid
			}
		}
		delete(c.plans, oldest)
	}
	c.plans[id] = p
	return id, now.Add(PlanLife)
}

// TakePlan takes a kept plan out of the connection's entry and starts a call
// for its run on the session it was made on: the plan is spent from here on,
// whatever the run does. It answers ErrUnknownPlan for a plan the connection
// does not keep (see there), and ErrNotOpen when the connection is not open.
// The caller runs the change under the call's context and ends the call.
func (w *Workspace) TakePlan(ctx context.Context, connID, planID string) (*Call, engine.Change, error) {
	call, p, err := w.take(ctx, connID, planID, func(p *heldPlan) bool { return p.change != nil })
	if err != nil {
		return nil, nil, err
	}
	return call, p.change, nil
}

// take takes a kept plan of the kind mine says out of the connection's entry
// and starts a call for its run (TakePlan). A plan of the other kind is left
// where it is and answered ErrUnknownPlan.
func (w *Workspace) take(ctx context.Context, connID, planID string, mine func(*heldPlan) bool) (*Call, *heldPlan, error) {
	now := w.now()
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil, nil, ErrEnded
	}
	c := w.conns[connID]
	if c == nil || c.session == nil {
		w.mu.Unlock()
		return nil, nil, ErrUnknownPlan
	}
	p, ok := c.plans[planID]
	ok = ok && mine(p)
	if ok {
		delete(c.plans, planID)
	}
	s, d, about := c.session, c.driver, c.about
	w.mu.Unlock()
	if !ok || now.Sub(p.made) >= PlanLife {
		return nil, nil, ErrUnknownPlan
	}
	call, err := w.track(ctx, c, s, d, about)
	if err != nil {
		return nil, nil, err
	}
	return call, p, nil
}
