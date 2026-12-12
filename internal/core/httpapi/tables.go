package httpapi

import (
	"context"
	"net/http"
	"strconv"

	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Changes of a table's structure: the form, the table as it is now, a plan,
// shown, then run by its identifier (engine.Tables, work.PlanTable).
//
// POST /connections/{id}/tables/form answers what a form of a table needs in
// a container; POST /connections/{id}/tables/describe a table as it is now, in
// the terms a plan's request uses; POST /connections/{id}/tables/plan plans a
// change, and the answer is the plan as the person is to be shown it, with its
// identifier; POST /connections/{id}/tables/run runs a plan by that
// identifier: the browser never sends SQL. A plan runs once, on the connection
// and in the sign-in it was made in, within work.PlanLife, and within
// tableRunTimeout. A plan with a destructive statement, or one whose effect is
// unknown, says so (confirms): the window that shows it is then the tool's
// confirmation, and its run asks nothing more. The answer of a run says what
// to read again: the container that lists the table, and the table as it is
// named now (null after a drop).

// tableRunTimeout is the time limit of a run of a structure change: longer
// than a read's, since a change may rewrite a whole table
// (engine.StructureRunTimeout).
const tableRunTimeout = engine.StructureRunTimeout

type typeParamJSON struct {
	Min      int  `json:"min"`
	Max      int  `json:"max"`
	Required bool `json:"required"`
}

type typeInfoJSON struct {
	Schema    string         `json:"schema"`
	Name      string         `json:"name"`
	Class     string         `json:"class"`
	Own       bool           `json:"own"`
	Length    *typeParamJSON `json:"length"`
	Precision *typeParamJSON `json:"precision"`
	Scale     *typeParamJSON `json:"scale"`
	Values    bool           `json:"values"`
	Array     bool           `json:"array"`
}

// tableFormJSON is what a form of a table needs (engine.TableForm).
type tableFormJSON struct {
	Types     []typeInfoJSON      `json:"types"`
	TypesCut  bool                `json:"types_cut"`
	Table     []fieldJSON         `json:"table"`
	Column    []fieldJSON         `json:"column"`
	Index     []fieldJSON         `json:"index"`
	ColumnFor map[string][]string `json:"column_for"`
	Actions   []string            `json:"actions"`
}

type columnTypeJSON struct {
	Schema    string   `json:"schema"`
	Name      string   `json:"name"`
	Length    *int     `json:"length"`
	Precision *int     `json:"precision"`
	Scale     *int     `json:"scale"`
	Values    []string `json:"values"`
	Array     bool     `json:"array"`
}

type columnDefaultJSON struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

type columnDefJSON struct {
	Name      string             `json:"name"`
	Type      columnTypeJSON     `json:"type"`
	Nullable  bool               `json:"nullable"`
	Default   *columnDefaultJSON `json:"default"`
	Comment   string             `json:"comment"`
	Options   map[string]string  `json:"options"`
	Generated *string            `json:"generated"`
	Extra     string             `json:"extra"`
}

type constraintDefJSON struct {
	Kind          string   `json:"kind"`
	Name          string   `json:"name"`
	Columns       []string `json:"columns"`
	Target        *refJSON `json:"target"`
	TargetColumns []string `json:"target_columns"`
	OnUpdate      string   `json:"on_update"`
	OnDelete      string   `json:"on_delete"`
	Expression    string   `json:"expression"`
	Definition    string   `json:"definition"`
}

type indexPartJSON struct {
	Column     string `json:"column"`
	Descending bool   `json:"descending"`
	Length     *int   `json:"length"`
	Expression string `json:"expression"`
}

type indexDefJSON struct {
	Name       string            `json:"name"`
	Unique     bool              `json:"unique"`
	Parts      []indexPartJSON   `json:"parts"`
	Condition  string            `json:"condition"`
	Options    map[string]string `json:"options"`
	Definition string            `json:"definition"`
}

// tableDefJSON is a table in a request's terms (engine.TableDef).
type tableDefJSON struct {
	Name        string              `json:"name"`
	Columns     []columnDefJSON     `json:"columns"`
	Constraints []constraintDefJSON `json:"constraints"`
	Indexes     []indexDefJSON      `json:"indexes"`
	Comment     string              `json:"comment"`
	Options     map[string]string   `json:"options"`
}

type columnPlaceJSON struct {
	First bool   `json:"first"`
	After string `json:"after"`
}

// tableOpJSON is one operation of a structure change (engine.TableOp): kind
// is one of engine.TableOpKinds, and the other fields are those its kind
// uses.
type tableOpJSON struct {
	Kind          string             `json:"kind"`
	Table         *tableDefJSON      `json:"table"`
	Name          string             `json:"name"`
	WasTable      *tableDefJSON      `json:"was_table"`
	Comment       string             `json:"comment"`
	WasComment    string             `json:"was_comment"`
	Options       map[string]string  `json:"options"`
	WasOptions    map[string]string  `json:"was_options"`
	Column        *columnDefJSON     `json:"column"`
	WasColumn     *columnDefJSON     `json:"was_column"`
	Place         *columnPlaceJSON   `json:"place"`
	Constraint    *constraintDefJSON `json:"constraint"`
	WasConstraint *constraintDefJSON `json:"was_constraint"`
	Index         *indexDefJSON      `json:"index"`
	WasIndex      *indexDefJSON      `json:"was_index"`
}

// tablePlanBody asks for the plan of a structure change: the table (for a new
// table, its container and name), the operations in order, and the token of a
// caution the person accepted.
type tablePlanBody struct {
	Table        refJSON       `json:"table"`
	Ops          []tableOpJSON `json:"ops"`
	Acknowledged string        `json:"acknowledged"`
}

// tablePlanJSON is a structure change's plan as the person is shown it: as
// planJSON, without a kind and a count of rows; statements carry no
// parameters.
type tablePlanJSON struct {
	Plan         string        `json:"plan"`
	ExpiresIn    int           `json:"expires_in_seconds"`
	Table        *refJSON      `json:"table"`
	Statements   []plannedJSON `json:"statements"`
	AllOrNothing bool          `json:"all_or_nothing"`
	Notes        []string      `json:"notes"`
	Caution      *cautionJSON  `json:"caution"`
	Confirms     bool          `json:"confirms"`
}

// tableResultJSON is what a structure change did and what to read again: the
// container that lists the table, the table as it is named now (null after a
// drop), and the engine's warnings after a statement that ran, at most
// maxWarningBytes of them (warnings_cut says that more were left out).
type tableResultJSON struct {
	Container   []string `json:"container"`
	Table       *refJSON `json:"table"`
	Warnings    []string `json:"warnings"`
	WarningsCut bool     `json:"warnings_cut"`
}

// maxWarningBytes bounds the warnings a run's answer holds: written as six
// bytes a character at the worst, under 100 KiB, so that the route is not
// counted against maxAnswers.
const maxWarningBytes = 16 << 10

// containerBody names a container, for the form.
type containerBody struct {
	Path []string `json:"path"`
}

func (s *Server) tableRoutes(v1 string) {
	s.handleLarge("POST "+v1+"/connections/{id}/tables/form", s.tableForm)
	s.handleLarge("POST "+v1+"/connections/{id}/tables/describe", s.tableDescribe)
	s.handleLarge("POST "+v1+"/connections/{id}/tables/plan", s.planTable)
	s.handle("POST "+v1+"/connections/{id}/tables/run", signedIn, s.runTable)
}

// tablesCall starts an engine call on a session that offers structure changes,
// or answers not_supported.
func (s *Server) tablesCall(c *call) (*work.Call, engine.Tables, func(), bool) {
	ec, done, ok := s.engineCall(c)
	if !ok {
		return nil, nil, nil, false
	}
	tables, offered := ec.Session.(engine.Tables)
	if !ec.Session.Features().Has(engine.StructureChange) || !offered {
		done()
		fail(c.w, notOffered(engine.StructureChange))
		return nil, nil, nil, false
	}
	return ec, tables, done, true
}

func toParamJSON(p *engine.TypeParam) *typeParamJSON {
	if p == nil {
		return nil
	}
	return &typeParamJSON{Min: p.Min, Max: p.Max, Required: p.Required}
}

func (s *Server) tableForm(c *call) {
	var body containerBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	ec, tables, done, ok := s.tablesCall(c)
	if !ok {
		return
	}
	defer done()
	f, err := tables.TableForm(ec.Ctx, engine.Path(body.Path))
	if err != nil {
		callFail(c.w, ec, err)
		return
	}
	if interrupted(c.w, ec) {
		return
	}
	out := tableFormJSON{Types: []typeInfoJSON{}, TypesCut: f.TypesCut, Table: fieldsJSON(f.Table), Column: fieldsJSON(f.Column),
		Index: fieldsJSON(f.Index), ColumnFor: map[string][]string{}, Actions: nonNil(f.Actions)}
	for i, t := range f.Types {
		if i == engine.MaxTableTypes {
			out.TypesCut = true
			break
		}
		out.Types = append(out.Types, typeInfoJSON{Schema: t.Schema, Name: t.Name, Class: classes[t.Class], Own: t.Own,
			Length: toParamJSON(t.Length), Precision: toParamJSON(t.Precision), Scale: toParamJSON(t.Scale),
			Values: t.Values, Array: t.Array})
	}
	for key, list := range f.ColumnFor {
		names := []string{}
		for _, cl := range list {
			names = append(names, classes[cl])
		}
		out.ColumnFor[key] = names
	}
	writeJSON(c.w, http.StatusOK, out)
}

func copyOptions(m map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

func toColumnDefJSON(col engine.ColumnDef) columnDefJSON {
	out := columnDefJSON{Name: col.Name, Nullable: col.Nullable, Comment: col.Comment, Options: copyOptions(col.Options),
		Generated: col.Generated, Extra: col.Extra,
		Type: columnTypeJSON{Schema: col.Type.Schema, Name: col.Type.Name, Length: col.Type.Length,
			Precision: col.Type.Precision, Scale: col.Type.Scale, Values: nonNil(col.Type.Values), Array: col.Type.Array}}
	if col.Default != nil {
		out.Default = &columnDefaultJSON{Kind: col.Default.Kind, Text: col.Default.Text}
	}
	return out
}

func toConstraintDefJSON(k engine.ConstraintDef) constraintDefJSON {
	out := constraintDefJSON{Kind: k.Kind, Name: k.Name, Columns: nonNil(k.Columns), TargetColumns: nonNil(k.TargetColumns),
		OnUpdate: k.OnUpdate, OnDelete: k.OnDelete, Expression: k.Expression, Definition: k.Definition}
	if k.Target != nil {
		out.Target = toRefJSON(*k.Target)
	}
	return out
}

func toIndexDefJSON(ix engine.IndexDef) indexDefJSON {
	out := indexDefJSON{Name: ix.Name, Unique: ix.Unique, Parts: []indexPartJSON{}, Condition: ix.Condition,
		Options: copyOptions(ix.Options), Definition: ix.Definition}
	for _, p := range ix.Parts {
		out.Parts = append(out.Parts, indexPartJSON{Column: p.Column, Descending: p.Descending, Length: p.Length, Expression: p.Expression})
	}
	return out
}

func toTableDefJSON(t engine.TableDef) tableDefJSON {
	out := tableDefJSON{Name: t.Name, Columns: []columnDefJSON{}, Constraints: []constraintDefJSON{}, Indexes: []indexDefJSON{},
		Comment: t.Comment, Options: copyOptions(t.Options)}
	for _, col := range t.Columns {
		out.Columns = append(out.Columns, toColumnDefJSON(col))
	}
	for _, k := range t.Constraints {
		out.Constraints = append(out.Constraints, toConstraintDefJSON(k))
	}
	for _, ix := range t.Indexes {
		out.Indexes = append(out.Indexes, toIndexDefJSON(ix))
	}
	return out
}

// tableDefCost is what a description of a table counts against answerBudget.
func tableDefCost(t engine.TableDef) int {
	n := 256 + work.TextCost(t.Name) + work.TextCost(t.Comment)
	opts := func(m map[string]string) {
		for k, v := range m {
			n += work.TextCost(k) + work.TextCost(v) + 16
		}
	}
	opts(t.Options)
	for _, c := range t.Columns {
		n += 256 + work.TextCost(c.Name) + work.TextCost(c.Comment) + work.TextCost(c.Type.Name) + work.TextCost(c.Type.Schema) +
			work.TextCost(c.Extra)
		for _, v := range c.Type.Values {
			n += work.TextCost(v) + 8
		}
		if c.Default != nil {
			n += work.TextCost(c.Default.Text)
		}
		if c.Generated != nil {
			n += work.TextCost(*c.Generated)
		}
		opts(c.Options)
	}
	for _, k := range t.Constraints {
		n += 256 + work.TextCost(k.Name) + work.TextCost(k.Expression) + work.TextCost(k.Definition)
		for _, x := range append(append([]string{}, k.Columns...), k.TargetColumns...) {
			n += work.TextCost(x) + 8
		}
	}
	for _, ix := range t.Indexes {
		n += 256 + work.TextCost(ix.Name) + work.TextCost(ix.Condition) + work.TextCost(ix.Definition)
		for _, p := range ix.Parts {
			n += 64 + work.TextCost(p.Column) + work.TextCost(p.Expression)
		}
		opts(ix.Options)
	}
	return n
}

func (s *Server) tableDescribe(c *call) {
	var body objectBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	if body.OpenOnly {
		fail(c.w, invalid(`the field "open_only" is not taken here`))
		return
	}
	ec, tables, done, ok := s.tablesCall(c)
	if !ok {
		return
	}
	defer done()
	def, err := tables.TableDef(ec.Ctx, body.ref())
	if err != nil {
		callFail(c.w, ec, err)
		return
	}
	if interrupted(c.w, ec) {
		return
	}
	if tableDefCost(def) > answerBudget {
		fail(c.w, &tooLargeError{"the description of this table passes 16 MiB, so it is not shown"})
		return
	}
	writeJSON(c.w, http.StatusOK, toTableDefJSON(def))
}

func (j *columnDefJSON) def() *engine.ColumnDef {
	if j == nil {
		return nil
	}
	out := &engine.ColumnDef{Name: j.Name, Nullable: j.Nullable, Comment: j.Comment, Options: j.Options,
		Generated: j.Generated, Extra: j.Extra,
		Type: engine.ColumnType{Schema: j.Type.Schema, Name: j.Type.Name, Length: j.Type.Length, Precision: j.Type.Precision,
			Scale: j.Type.Scale, Values: j.Type.Values, Array: j.Type.Array}}
	if len(out.Type.Values) == 0 {
		out.Type.Values = nil
	}
	if j.Default != nil {
		out.Default = &engine.ColumnDefault{Kind: j.Default.Kind, Text: j.Default.Text}
	}
	if len(out.Options) == 0 {
		out.Options = nil
	}
	return out
}

func emptyNil(list []string) []string {
	if len(list) == 0 {
		return nil
	}
	return list
}

func emptyMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	return m
}

func (j *constraintDefJSON) def() *engine.ConstraintDef {
	if j == nil {
		return nil
	}
	out := &engine.ConstraintDef{Kind: j.Kind, Name: j.Name, Columns: emptyNil(j.Columns), TargetColumns: emptyNil(j.TargetColumns),
		OnUpdate: j.OnUpdate, OnDelete: j.OnDelete, Expression: j.Expression, Definition: j.Definition}
	if j.Target != nil {
		t := j.Target.ref()
		out.Target = &t
	}
	return out
}

func (j *indexDefJSON) def() *engine.IndexDef {
	if j == nil {
		return nil
	}
	out := &engine.IndexDef{Name: j.Name, Unique: j.Unique, Condition: j.Condition, Options: emptyMap(j.Options),
		Definition: j.Definition}
	for _, p := range j.Parts {
		out.Parts = append(out.Parts, engine.IndexPart{Column: p.Column, Descending: p.Descending, Length: p.Length, Expression: p.Expression})
	}
	return out
}

func (j *tableDefJSON) def() *engine.TableDef {
	if j == nil {
		return nil
	}
	out := &engine.TableDef{Name: j.Name, Comment: j.Comment, Options: emptyMap(j.Options)}
	for i := range j.Columns {
		out.Columns = append(out.Columns, *j.Columns[i].def())
	}
	for i := range j.Constraints {
		out.Constraints = append(out.Constraints, *j.Constraints[i].def())
	}
	for i := range j.Indexes {
		out.Indexes = append(out.Indexes, *j.Indexes[i].def())
	}
	return out
}

// tableRequest reads a plan's body into the contract's request, or refuses it
// with the field it is about. The contract holds the rest
// (engine.CheckTableRequest), in the driver, before anything is sent. Messages
// never repeat what was sent.
func tableRequest(body tablePlanBody) (engine.TableRequest, error) {
	req := engine.TableRequest{Table: body.Table.ref(), Acknowledged: body.Acknowledged, Timeout: tableRunTimeout}
	if err := checkAcknowledged(body.Acknowledged); err != nil {
		return req, err
	}
	if len(body.Ops) == 0 {
		return req, &work.FieldError{Field: "ops", Message: `the field "ops" holds no operation`}
	}
	if len(body.Ops) > engine.MaxTableOps {
		return req, &work.FieldError{Field: "ops", Limit: engine.MaxTableOps,
			Message: `the field "ops" is longer than ` + strconv.Itoa(engine.MaxTableOps) + ` operations; plan the change in parts`}
	}
	for _, o := range body.Ops {
		op := engine.TableOp{Kind: engine.TableOpKind(o.Kind), Table: o.Table.def(), Name: o.Name, WasTable: o.WasTable.def(),
			Comment: o.Comment, WasComment: o.WasComment, Options: o.Options, WasOptions: o.WasOptions,
			Column: o.Column.def(), WasColumn: o.WasColumn.def(), Constraint: o.Constraint.def(),
			WasConstraint: o.WasConstraint.def(), Index: o.Index.def(), WasIndex: o.WasIndex.def()}
		if o.Place != nil {
			op.Place = &engine.ColumnPlace{First: o.Place.First, After: o.Place.After}
		}
		// A table's options as read are a map, empty or not; nil only where
		// the operation leaves them out.
		if o.WasOptions != nil && len(o.WasOptions) == 0 {
			op.WasOptions = map[string]string{}
		}
		req.Ops = append(req.Ops, op)
	}
	return req, nil
}

// tablePlanCost is what a plan's answer counts against answerBudget.
func tablePlanCost(p engine.TablePlan) int {
	n := 256
	for _, st := range p.Statements {
		n += work.TextCost(st.Text) + 32
	}
	for _, t := range p.Notes {
		n += work.TextCost(string(t))
	}
	return n
}

func (s *Server) planTable(c *call) {
	var body tablePlanBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	req, err := tableRequest(body)
	if err != nil {
		fail(c.w, err)
		return
	}
	ec, _, done, ok := s.tablesCall(c)
	if !ok {
		return
	}
	defer done()
	planned, err := c.ws.PlanTable(ec, req)
	if err != nil {
		callFail(c.w, ec, err)
		return
	}
	if interrupted(c.w, ec) {
		return
	}
	p := planned.Plan
	if tablePlanCost(p) > answerBudget {
		fail(c.w, &tooLargeError{"the plan of this change passes 16 MiB, so it is not shown"})
		return
	}
	out := tablePlanJSON{Plan: planned.ID, ExpiresIn: int(work.PlanLife.Seconds()), Table: toRefJSON(p.Table),
		Statements: []plannedJSON{}, AllOrNothing: p.AllOrNothing, Notes: texts(p.Notes), Caution: toCautionJSON(p.Caution)}
	for _, st := range p.Statements {
		effect, ok := effects[st.Effect]
		if !ok {
			effect = "unknown"
		}
		if st.Effect == engine.EffectDestructive || st.Effect == engine.EffectUnknown || !ok {
			out.Confirms = true
		}
		out.Statements = append(out.Statements, plannedJSON{Text: st.Text, Effect: effect, Params: []paramJSON{}})
	}
	writeJSON(c.w, http.StatusOK, out)
}

func (s *Server) runTable(c *call) {
	var body planRunBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	if _, err := c.sess.connection(c.r.PathValue("id")); err != nil {
		fail(c.w, err)
		return
	}
	ctx, cancel := context.WithTimeout(c.r.Context(), tableRunTimeout+engineTimeout)
	defer cancel()
	ec, change, err := c.ws.TakeTablePlan(ctx, c.r.PathValue("id"), body.Plan)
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
	out := tableResultJSON{Container: nonNil([]string(result.Container)), Warnings: []string{}}
	// The warnings are bounded here, so that the answer stays small: at
	// most maxWarningBytes of them, whole warnings only.
	total := 0
	for _, w := range result.Warnings {
		if total += len(w); total > maxWarningBytes {
			out.WarningsCut = true
			break
		}
		out.Warnings = append(out.Warnings, w)
	}
	if result.Table != nil {
		out.Table = toRefJSON(*result.Table)
	}
	writeJSON(c.w, http.StatusOK, out)
}
