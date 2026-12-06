package coretest

import (
	"context"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The stub's changes of structure (engine.Tables), for the HTTP side's tests:
// the stub's table t has the columns id (integer, the primary key) and name
// (text); Wide names a container whose form, and a table whose description
// and plans, are large; Stale is a table whose plans answer
// engine.CodeStructureChanged when they run. The contract's own check
// (engine.CheckTableRequest) holds every request.
const (
	Wide  = "wide"
	Stale = "stale"
)

// TableRuns counts the runs of planned structure changes that reached the
// stub.
func (s *State) TableRuns() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tableRuns
}

func stubForm(container engine.Path) engine.TableForm {
	f := engine.TableForm{
		Types: []engine.TypeInfo{
			{Name: "integer", Class: engine.ClassInteger},
			{Name: "text", Class: engine.ClassText, Length: &engine.TypeParam{Min: 1, Max: 100}},
		},
		Table:     []engine.Field{{Key: "fast", Kind: engine.FieldToggle, Label: "stub.table.fast"}},
		Column:    []engine.Field{{Key: "numbered", Kind: engine.FieldToggle, Label: "stub.column.numbered"}},
		Index:     []engine.Field{{Key: "method", Kind: engine.FieldChoice, Label: "stub.index.method", Choices: []engine.Choice{{Value: "tree"}}}},
		ColumnFor: map[string][]engine.TypeClass{"numbered": {engine.ClassInteger}},
		Actions:   []string{engine.ActionCascade},
	}
	if len(container) == 1 && container[0] == Wide {
		for i := range engine.MaxTableTypes - 2 {
			f.Types = append(f.Types, engine.TypeInfo{Schema: strings.Repeat("<", 60), Name: strings.Repeat("<", 60) + strconv.Itoa(i), Own: true})
		}
	}
	return f
}

func stubDef(name string) engine.TableDef {
	def := engine.TableDef{Name: name, Options: map[string]string{"fast": "false"},
		Columns: []engine.ColumnDef{
			{Name: "id", Type: engine.ColumnType{Name: "integer"}, Options: map[string]string{"numbered": "false"}},
			{Name: "name", Type: engine.ColumnType{Name: "text"}, Nullable: true},
		},
		Constraints: []engine.ConstraintDef{{Kind: engine.ConstraintPrimary, Name: "t_pkey", Columns: []string{"id"}}},
		Indexes: []engine.IndexDef{{Name: "t_name", Parts: []engine.IndexPart{{Column: "name"}},
			Options: map[string]string{"method": "tree"}}},
	}
	if name == Wide {
		for i := range 40 {
			def.Columns = append(def.Columns, engine.ColumnDef{Name: "c" + strconv.Itoa(i), Type: engine.ColumnType{Name: "text"},
				Nullable: true, Comment: strings.Repeat("<", 60<<10)})
		}
	}
	return def
}

func (s *Session) TableForm(ctx context.Context, container engine.Path) (engine.TableForm, error) {
	if len(container) == 1 && container[0] == "locked" {
		return engine.TableForm{}, locked()
	}
	return stubForm(container), nil
}

func (s *Session) TableDef(ctx context.Context, ref engine.Ref) (engine.TableDef, error) {
	if stop, err := s.structureCall(ctx, ref.Name); stop {
		return engine.TableDef{}, err
	}
	if ref.Name == "new" {
		return engine.TableDef{}, &engine.Error{Code: engine.CodeNotFound, Position: -1, Message: "there is no table new"}
	}
	return stubDef(ref.Name), nil
}

func (s *Session) PlanTable(ctx context.Context, req engine.TableRequest) (engine.TableChange, error) {
	switch req.Table.Name {
	case "wait":
		s.wait(ctx)
		return nil, stopped()
	case "locked":
		return nil, locked()
	}
	var now *engine.TableDef
	if req.Table.Name != "new" {
		d := stubDef(req.Table.Name)
		now = &d
	}
	if err := engine.CheckTableRequest(s.Features(), stubForm(req.Table.Path), now, req); err != nil {
		return nil, err
	}
	plan := engine.TablePlan{Table: req.Table, AllOrNothing: true}
	for _, op := range req.Ops {
		effect := engine.EffectStructure
		if op.Kind.Destructive() {
			effect = engine.EffectDestructive
			plan.Notes = append(plan.Notes, "stub.change.note")
		}
		plan.Statements = append(plan.Statements, engine.PlannedStatement{Text: "ALTER " + req.Table.Name + " " + string(op.Kind), Effect: effect})
	}
	if req.Table.Name == Wide {
		for range 40 {
			plan.Statements = append(plan.Statements, engine.PlannedStatement{Text: strings.Repeat("<", 60<<10), Effect: engine.EffectStructure})
		}
	}
	return &stubTableChange{s: s, req: req, plan: plan}, nil
}

type stubTableChange struct {
	s    *Session
	req  engine.TableRequest
	plan engine.TablePlan
	ran  atomic.Bool
}

func (c *stubTableChange) Plan() engine.TablePlan { return c.plan }

func (c *stubTableChange) Run(ctx context.Context) (engine.TableResult, error) {
	if !c.ran.CompareAndSwap(false, true) {
		return engine.TableResult{}, &engine.Error{Code: engine.CodeNotFound, Position: -1, Message: "the plan has run already"}
	}
	st := c.s.driver.State
	st.mu.Lock()
	st.tableRuns++
	st.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return engine.TableResult{}, stopped()
	}
	if c.req.Table.Name == Stale {
		return engine.TableResult{}, engine.StructureChanged("the table is no longer what the plan was made from")
	}
	out := engine.TableResult{Container: c.req.Table.Path}
	table := c.req.Table
	for _, op := range c.req.Ops {
		switch op.Kind {
		case engine.OpRenameTable:
			table.Name = op.Name
		case engine.OpDropTable:
			return out, nil
		}
	}
	if c.req.Table.Name == Wide {
		for range 20 {
			out.Warnings = append(out.Warnings, strings.Repeat("<", 16<<10))
		}
	}
	out.Table = &table
	return out, nil
}
