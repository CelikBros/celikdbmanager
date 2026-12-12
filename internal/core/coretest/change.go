package coretest

import (
	"context"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Gone is a value of the column name that makes a planned change of the row
// answer engine.CodeRowChanged when it runs, as a row changed elsewhere does.
const Gone = "gone"

// UnknownEffect and StrangeEffect are texts that, given to the column name
// by a change, make the stub's statement of the plan one of unknown effect
// (engine.EffectUnknown), or of an effect no name is known for.
const (
	UnknownEffect = "unknown effect"
	StrangeEffect = "strange effect"
)

// ChangeRuns counts the runs of planned changes that reached the stub.
func (s *State) ChangeRuns() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.changeRuns
}

// Plan plans a change of the stub's table t, or of Cautioned, which takes an
// insert only and only with its caution's token; "locked" is locked and
// "wait" waits for its context.
func (s *Session) Plan(ctx context.Context, req engine.ChangeRequest) (engine.Change, error) {
	switch req.Relation.Name {
	case "wait":
		s.wait(ctx)
		return nil, stopped()
	case "locked":
		return nil, locked()
	}
	rel, err := s.Describe(ctx, req.Relation)
	if err != nil {
		return nil, err
	}
	if err := engine.CheckChange(rel, req); err != nil {
		return nil, err
	}
	var c *engine.Caution
	if rel.Caution != nil {
		if req.Acknowledged != rel.Caution.Token {
			return nil, &engine.Error{Code: engine.CodeCaution, Position: -1, Caution: rel.Caution,
				Message: "the stub's change needs its caution acknowledged"}
		}
		c = rel.Caution
	}
	var (
		params []engine.Param
		text   string
		effect = engine.EffectWrite
	)
	place := func(column string, role engine.ParamRole, null bool, value string) string {
		params = append(params, engine.Param{Column: column, Role: role, Null: null, Text: value})
		return "$" + strconv.Itoa(len(params))
	}
	var names, values []string
	for _, in := range req.Set {
		names = append(names, in.Column)
		switch {
		case in.Default:
			values = append(values, "DEFAULT")
		default:
			values = append(values, place(in.Column, engine.RoleValue, in.Null, in.Text))
		}
	}
	rows := len(req.Rows)
	switch req.Kind {
	case engine.ChangeInsert:
		rows = 1
		text = "INSERT INTO " + req.Relation.Name + " (" + strings.Join(names, ", ") + ") VALUES (" + strings.Join(values, ", ") + ")"
	case engine.ChangeUpdate:
		var sets []string
		for i := range names {
			sets = append(sets, names[i]+" = "+values[i])
		}
		text = "UPDATE " + req.Relation.Name + " SET " + strings.Join(sets, ", ") + " WHERE id = " +
			place("id", engine.RoleKey, false, req.Rows[0].Values["id"].Text)
	case engine.ChangeDelete:
		effect = engine.EffectDestructive
		var keys []string
		for _, r := range req.Rows {
			keys = append(keys, place("id", engine.RoleKey, false, r.Values["id"].Text))
		}
		text = "DELETE FROM " + req.Relation.Name + " WHERE id IN (" + strings.Join(keys, ", ") + ")"
	}
	for _, in := range req.Set {
		switch {
		case in.Column == "name" && in.Text == UnknownEffect:
			effect = engine.EffectUnknown
		case in.Column == "name" && in.Text == StrangeEffect:
			effect = engine.Effect(250)
		}
	}
	plan := engine.Plan{Relation: rel.Ref, Kind: req.Kind, Rows: rows, AllOrNothing: true, Notes: rel.Edit.Notes, Caution: c,
		Statements: []engine.PlannedStatement{{Text: text, Params: params, Effect: effect}}}
	return &stubChange{s: s, req: req, plan: plan, columns: rel.Columns}, nil
}

type stubChange struct {
	s       *Session
	req     engine.ChangeRequest
	plan    engine.Plan
	columns []engine.Column
	ran     atomic.Bool
}

func (c *stubChange) Plan() engine.Plan { return c.plan }

func (c *stubChange) Run(ctx context.Context) (engine.ChangeResult, error) {
	if !c.ran.CompareAndSwap(false, true) {
		return engine.ChangeResult{}, &engine.Error{Code: engine.CodeNotFound, Position: -1, Message: "the plan has run already"}
	}
	st := c.s.driver.State
	st.mu.Lock()
	st.changeRuns++
	st.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return engine.ChangeResult{}, stopped()
	}
	for _, r := range c.req.Rows {
		if v, ok := r.Values["name"]; ok && v.Text == Gone {
			return engine.ChangeResult{}, &engine.Error{Code: engine.CodeRowChanged, Position: -1,
				Message: "the row is no longer what the page showed"}
		}
	}
	if c.req.Kind == engine.ChangeDelete {
		return engine.ChangeResult{Deleted: int64(len(c.req.Rows))}, nil
	}
	row := make([]engine.Value, len(c.columns))
	for i, col := range c.columns {
		row[i] = engine.Value{Null: true}
		for _, in := range c.req.Set {
			if in.Column == col.Name && !in.Null && !in.Default {
				row[i] = engine.Value{Text: in.Text, Size: int64(len(in.Text))}
			}
		}
	}
	return engine.ChangeResult{Columns: c.columns, Row: row}, nil
}
