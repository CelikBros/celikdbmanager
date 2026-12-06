package httpapi

import (
	"context"
	"net/http"

	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Changes of the objects whose definition is a text (views, functions,
// procedures, triggers and the engine's own kinds such as a materialized view
// or an event): the kinds a container takes, an object's definition as it is
// now, a plan, shown, then run by its identifier (engine.Definitions,
// work.PlanDefinition). The routes are offered where the connection offers
// the feature definition.change; elsewhere each answers 422 not_supported.
//
// POST /connections/{id}/definitions/kinds
//
//	request:  {"path": ["db", "schema"]}            the container
//	answer:   {"kinds": [{"kind": "view", "word": "VIEW", "start": "CREATE VIEW ...",
//	           "replace": true, "rename": true, "on_table": false}, ...]}
//
// kind is a shared kind (view, function, procedure, trigger) or one of the
// driver's own ("<driver>:<kind>", named in GET /drivers as
// own_kinds); word is the engine's own word for it; start is a
// text that makes a new object of the kind in the container, for the person to
// complete; replace says that the engine replaces such an object in place
// (otherwise a replace drops it first, and its plan says so); rename that the
// engine renames one; on_table that it belongs to a table of the container
// (a trigger), named in "table" of an object. Only the kinds the connected
// engine and version have are listed.
//
// POST /connections/{id}/definitions/read
//
//	request:  {"object": {"path": [...], "kind": "view", "name": "v", "table": ""}}
//	answer:   {"object": {...}, "text": "CREATE OR REPLACE VIEW ...", "mark": "...",
//	           "in_place": true, "runs_as": "", "notes": ["<driver>.definition.note.<name>", ...]}
//
// text is the whole statement that would make the object again, as the engine
// writes it, in the form that replaces in place where the engine has one
// (in_place); mark names what was read and goes back with a replace, a rename
// or a drop; runs_as is the account whose rights the object's code runs with
// where the object names one ("" otherwise); notes are text keys of the
// driver (GET /texts/{lang}) about what the text does not hold and what a
// replace does with it. table is "" for a kind that is not on_table.
//
// POST /connections/{id}/definitions/plan
//
//	request:  {"op": "make" | "replace" | "rename" | "drop",
//	           "object": {"path": [...], "kind": "...", "name": "...", "table": "..."},
//	           "mark": "...", "text": "...", "name": "..."}
//	answer:   {"plan": "<id>", "expires_in_seconds": 120, "op": "replace",
//	           "object": {...}, "statements": [{"text": "...", "effect": "structure", "params": []}, ...],
//	           "all_or_nothing": true, "notes": ["..."], "runs_as": "", "confirms": false}
//
// make takes the container and the kind in object (name and table "") and the
// person's text; replace the object as read, its mark and the text; rename the
// object as read, its mark and the new name (where the kind renames); drop the
// object as read and its mark. A field an operation does not use is refused.
// The text is at most engine.MaxDefinitionText bytes and is read by the
// driver before anything is sent: a text that is not exactly one statement
// making an object of the kind asked, named in the container asked, is
// refused with 422 text_refused, whose "position" is the byte offset in the
// text. An object that is no longer as read answers 409 structure_changed.
// The plan's statements are what the run sends, in order: the person's text
// is the last statement's end byte for byte (where the engine takes bounds
// written before a statement, they come before it), and a statement of the
// driver's own before it (setting the schema or database of names without
// one, effect "session"; dropping the object first, effect "destructive") is
// shown as its own. object is the object as the text names it for a make.
// runs_as is the account whose rights the code will run with, where the text
// names one the driver reads with certainty ("" otherwise; a note then says
// whose, or that the text decides). A plan with a destructive statement, or
// one whose effect is unknown, says so (confirms): the window that shows it
// is then the tool's confirmation, and its run asks nothing more.
//
// POST /connections/{id}/definitions/run
//
//	request:  {"plan": "<id>"}
//	answer:   {"container": [...], "object": {...} | null, "warnings": [], "warnings_cut": false}
//
// A plan runs once, on the connection and in the sign-in it was made in,
// within work.PlanLife and within definitionRunTimeout; the object is read
// again first and a difference answers 409 structure_changed; a lock another
// session holds past engine.StructureLockWait answers 409 locked. The answer
// says what to read again: the container that lists the object, and the
// object as it is named now (null after a drop), with the engine's warnings
// as a table run's.

// definitionRunTimeout is the time limit of a run of a change of a
// definition, as a structure change's.
const definitionRunTimeout = engine.StructureRunTimeout

// definitionRefJSON names an object whose definition is a text.
type definitionRefJSON struct {
	Path  []string `json:"path"`
	Kind  string   `json:"kind"`
	Name  string   `json:"name"`
	Table string   `json:"table"`
}

func (r definitionRefJSON) ref() engine.DefinitionRef {
	return engine.DefinitionRef{Path: engine.Path(r.Path), Kind: engine.Kind(r.Kind), Name: r.Name, Table: r.Table}
}

func toDefinitionRefJSON(r engine.DefinitionRef) *definitionRefJSON {
	return &definitionRefJSON{Path: nonNil(r.Path), Kind: string(r.Kind), Name: r.Name, Table: r.Table}
}

type definitionKindJSON struct {
	Kind    string `json:"kind"`
	Word    string `json:"word"`
	Start   string `json:"start"`
	Replace bool   `json:"replace"`
	Rename  bool   `json:"rename"`
	OnTable bool   `json:"on_table"`
}

type definitionKindsJSON struct {
	Kinds []definitionKindJSON `json:"kinds"`
}

type definitionBody struct {
	Object definitionRefJSON `json:"object"`
}

type definitionJSON struct {
	Object  *definitionRefJSON `json:"object"`
	Text    string             `json:"text"`
	Mark    string             `json:"mark"`
	InPlace bool               `json:"in_place"`
	RunsAs  string             `json:"runs_as"`
	Notes   []string           `json:"notes"`
}

type definitionPlanBody struct {
	Op     string            `json:"op"`
	Object definitionRefJSON `json:"object"`
	Mark   string            `json:"mark"`
	Text   string            `json:"text"`
	Name   string            `json:"name"`
}

type definitionPlanJSON struct {
	Plan         string             `json:"plan"`
	ExpiresIn    int                `json:"expires_in_seconds"`
	Op           string             `json:"op"`
	Object       *definitionRefJSON `json:"object"`
	Statements   []plannedJSON      `json:"statements"`
	AllOrNothing bool               `json:"all_or_nothing"`
	Notes        []string           `json:"notes"`
	RunsAs       string             `json:"runs_as"`
	Confirms     bool               `json:"confirms"`
}

type definitionResultJSON struct {
	Container   []string           `json:"container"`
	Object      *definitionRefJSON `json:"object"`
	Warnings    []string           `json:"warnings"`
	WarningsCut bool               `json:"warnings_cut"`
}

func (s *Server) definitionRoutes(v1 string) {
	s.handle("POST "+v1+"/connections/{id}/definitions/kinds", signedIn, s.definitionKinds)
	s.handleLarge("POST "+v1+"/connections/{id}/definitions/read", s.readDefinition)
	s.handleLarge("POST "+v1+"/connections/{id}/definitions/plan", s.planDefinition)
	s.handle("POST "+v1+"/connections/{id}/definitions/run", signedIn, s.runDefinition)
}

// definitionsCall starts an engine call on a session that offers changes of
// definitions, or answers not_supported.
func (s *Server) definitionsCall(c *call) (*work.Call, engine.Definitions, func(), bool) {
	ec, done, ok := s.engineCall(c)
	if !ok {
		return nil, nil, nil, false
	}
	defs, offered := ec.Session.(engine.Definitions)
	if !ec.Session.Features().Has(engine.DefinitionChange) || !offered {
		done()
		fail(c.w, notOffered(engine.DefinitionChange))
		return nil, nil, nil, false
	}
	return ec, defs, done, true
}

func (s *Server) definitionKinds(c *call) {
	var body containerBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	ec, defs, done, ok := s.definitionsCall(c)
	if !ok {
		return
	}
	defer done()
	kinds, err := defs.DefinitionKinds(ec.Ctx, engine.Path(body.Path))
	if err != nil {
		callFail(c.w, ec, err)
		return
	}
	if interrupted(c.w, ec) {
		return
	}
	out := definitionKindsJSON{Kinds: []definitionKindJSON{}}
	for i, k := range kinds {
		if i == engine.MaxDefinitionKinds {
			break
		}
		out.Kinds = append(out.Kinds, definitionKindJSON{Kind: string(k.Kind), Word: k.Word, Start: k.Start, Replace: k.Replace,
			Rename: k.Rename, OnTable: k.OnTable})
	}
	writeJSON(c.w, http.StatusOK, out)
}

func (s *Server) readDefinition(c *call) {
	var body definitionBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	ec, defs, done, ok := s.definitionsCall(c)
	if !ok {
		return
	}
	defer done()
	def, err := defs.Definition(ec.Ctx, body.Object.ref())
	if err != nil {
		callFail(c.w, ec, err)
		return
	}
	if interrupted(c.w, ec) {
		return
	}
	if len(def.Text) > engine.MaxDefinitionText {
		fail(c.w, &tooLargeError{"the definition of this object passes the longest text the tool changes, so it is not shown"})
		return
	}
	writeJSON(c.w, http.StatusOK, definitionJSON{Object: toDefinitionRefJSON(def.Object), Text: def.Text, Mark: def.Mark,
		InPlace: def.InPlace, RunsAs: def.RunsAs, Notes: texts(def.Notes)})
}

func (s *Server) planDefinition(c *call) {
	var body definitionPlanBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	// The contract holds the rest (engine.CheckDefinitionRequest), in the
	// driver, before anything is sent.
	req := engine.DefinitionRequest{Op: engine.DefinitionOp(body.Op), Object: body.Object.ref(), Mark: body.Mark, Text: body.Text,
		Name: body.Name, Timeout: definitionRunTimeout}
	ec, _, done, ok := s.definitionsCall(c)
	if !ok {
		return
	}
	defer done()
	planned, err := c.ws.PlanDefinition(ec, req)
	if err != nil {
		callFail(c.w, ec, err)
		return
	}
	if interrupted(c.w, ec) {
		return
	}
	p := planned.Plan
	out := definitionPlanJSON{Plan: planned.ID, ExpiresIn: int(work.PlanLife.Seconds()), Op: string(p.Op),
		Object: toDefinitionRefJSON(p.Object), Statements: []plannedJSON{}, AllOrNothing: p.AllOrNothing, Notes: texts(p.Notes),
		RunsAs: p.RunsAs}
	size := 0
	for _, st := range p.Statements {
		size += len(st.Text)
		effect, ok := effects[st.Effect]
		if !ok {
			effect = "unknown"
		}
		if st.Effect == engine.EffectDestructive || st.Effect == engine.EffectUnknown || !ok {
			out.Confirms = true
		}
		out.Statements = append(out.Statements, plannedJSON{Text: st.Text, Effect: effect, Params: []paramJSON{}})
	}
	if size > 2*engine.MaxDefinitionText {
		fail(c.w, &tooLargeError{"the plan of this change passes twice the longest text the tool changes, so it is not shown"})
		return
	}
	writeJSON(c.w, http.StatusOK, out)
}

func (s *Server) runDefinition(c *call) {
	var body planRunBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	if _, err := c.sess.connection(c.r.PathValue("id")); err != nil {
		fail(c.w, err)
		return
	}
	ctx, cancel := context.WithTimeout(c.r.Context(), definitionRunTimeout+engineTimeout)
	defer cancel()
	ec, change, err := c.ws.TakeDefinitionPlan(ctx, c.r.PathValue("id"), body.Plan)
	if err != nil {
		engineFail(c.w, err)
		return
	}
	defer ec.Done()
	result, err := change.Run(ec.Ctx)
	if err != nil {
		callFail(c.w, ec, err)
		return
	}
	if interrupted(c.w, ec) {
		return
	}
	out := definitionResultJSON{Container: nonNil([]string(result.Container)), Warnings: []string{}}
	// The warnings are bounded as a table run's are (maxWarningBytes).
	total := 0
	for _, w := range result.Warnings {
		if total += len(w); total > maxWarningBytes {
			out.WarningsCut = true
			break
		}
		out.Warnings = append(out.Warnings, w)
	}
	if result.Object != nil {
		out.Object = toDefinitionRefJSON(*result.Object)
	}
	writeJSON(c.w, http.StatusOK, out)
}
