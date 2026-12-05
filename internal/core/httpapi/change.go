package httpapi

import (
	"context"
	"math"
	"net/http"
	"strconv"

	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Changes of rows: plan, show, run (engine.Change, work.PlanChange).
//
// POST /connections/{id}/changes/plan describes a change; the driver writes
// its statements, and the answer is the plan as the person is to be shown it,
// with its identifier. POST /connections/{id}/changes/run runs a plan by that
// identifier: the browser never sends SQL. A plan runs once, on the
// connection and in the sign-in it was made in, within work.PlanLife. A plan
// whose statements include a destructive one (a delete) or one whose effect
// is unknown says so (confirms): the window that shows the plan is then the
// tool's confirmation, and its run asks nothing more.

// changeKinds are the kinds of change by their names on the wire.
var changeKinds = map[string]engine.ChangeKind{
	"insert": engine.ChangeInsert, "update": engine.ChangeUpdate, "delete": engine.ChangeDelete,
}

var changeKindNames = map[engine.ChangeKind]string{
	engine.ChangeInsert: "insert", engine.ChangeUpdate: "update", engine.ChangeDelete: "delete",
}

// maxChangeValues bounds the values one row of a change request names and the
// columns it sets: more than the columns a table of any of the program's
// engines may have (4096 at most among their documented limits).
const maxChangeValues = 4096

// rowValueJSON is a value the page read of one column of a row, as a read's
// cell gave it (cellJSON), named by its column.
type rowValueJSON struct {
	Column    string `json:"column"`
	Null      bool   `json:"null"`
	Text      string `json:"text"`
	Binary    bool   `json:"binary"`
	Size      int64  `json:"size"`
	Truncated bool   `json:"truncated"`
}

// rowRefJSON names one row by the values the page read of it: at least every
// column of the relation's key, and for a change every column it sets.
type rowRefJSON struct {
	Values []rowValueJSON `json:"values"`
}

// inputJSON is what a change gives one column: null, default (an insert
// only), or text; bytes as hexadecimal digits (engine.Input).
type inputJSON struct {
	Column  string `json:"column"`
	Null    bool   `json:"null"`
	Default bool   `json:"default"`
	Text    string `json:"text"`
}

// changeBody asks for the plan of a change: kind "insert", "update" or
// "delete", the relation, the rows it names (none for an insert, one for an
// update, 1 to 100 for a delete), the columns it sets, and the token of a
// caution the person accepted (as a read's "acknowledged").
type changeBody struct {
	Relation     refJSON      `json:"relation"`
	Kind         string       `json:"kind"`
	Rows         []rowRefJSON `json:"rows"`
	Set          []inputJSON  `json:"set"`
	Acknowledged string       `json:"acknowledged"`
}

// paramJSON is one parameter of a planned statement, in the order of its
// placeholders: the column it is given to or compared with, its role
// ("value", "key", "read", "read_start", "read_length"), and its value as
// text, or null.
type paramJSON struct {
	Column string `json:"column"`
	Role   string `json:"role"`
	Null   bool   `json:"null"`
	Text   string `json:"text"`
}

// plannedJSON is one statement of a plan: its text exactly as it runs, with
// the engine's placeholders, its parameters beside it, and its effect
// ("read", "write", "destructive").
type plannedJSON struct {
	Text   string      `json:"text"`
	Effect string      `json:"effect"`
	Params []paramJSON `json:"params"`
}

// planJSON is a plan as the person is shown it. Plan is what a run sends
// back; ExpiresIn the seconds it may wait. Rows is the number of rows it acts
// on. AllOrNothing says that the engine rolls the whole plan back on a
// failure; where it is false, the notes say what is left. Notes are text keys
// of the connection's driver. Caution is the caution the request
// acknowledged, or null. Confirms says that the plan's window is the tool's
// confirmation of a destructive change: the run asks nothing more.
type planJSON struct {
	Plan         string        `json:"plan"`
	ExpiresIn    int           `json:"expires_in_seconds"`
	Kind         string        `json:"kind"`
	Relation     *refJSON      `json:"relation"`
	Rows         int           `json:"rows"`
	Statements   []plannedJSON `json:"statements"`
	AllOrNothing bool          `json:"all_or_nothing"`
	Notes        []string      `json:"notes"`
	Caution      *cautionJSON  `json:"caution"`
	Confirms     bool          `json:"confirms"`
}

// planRunBody runs a plan by its identifier.
type planRunBody struct {
	Plan string `json:"plan"`
}

// changeResultJSON is what a change did: for an insert and an update the row
// as it is after it, every column of the relation in its order (row is null
// where it could not be read back), for a delete how many rows it deleted.
type changeResultJSON struct {
	Kind    string       `json:"kind"`
	Columns []columnJSON `json:"columns"`
	Row     []cellJSON   `json:"row"`
	Deleted int64        `json:"deleted"`
}

// editingJSON is whether the rows of a described relation can be changed
// (engine.Editing): reason is a text key of the driver, set where a kind is
// not offered; notes are text keys every plan of the relation carries.
type editingJSON struct {
	Insert bool     `json:"insert"`
	Update bool     `json:"update"`
	Delete bool     `json:"delete"`
	Reason string   `json:"reason"`
	Notes  []string `json:"notes"`
}

// settableJSON is what a change may give a column (engine.Settable).
type settableJSON struct {
	Insert bool `json:"insert"`
	Update bool `json:"update"`
	Text   bool `json:"text"`
}

func texts(in []engine.Text) []string {
	out := []string{}
	for _, t := range in {
		out = append(out, string(t))
	}
	return out
}

// changeRequest reads a change body into the contract's request, or refuses
// it with the field it is about. Messages never repeat what was sent.
func changeRequest(body changeBody) (engine.ChangeRequest, error) {
	req := engine.ChangeRequest{Relation: body.Relation.ref(), Acknowledged: body.Acknowledged,
		Limits: engine.Limits{Timeout: engineTimeout, MaxCellBytes: cellBytes}}
	kind, ok := changeKinds[body.Kind]
	if !ok {
		return req, &work.FieldError{Field: "kind", Message: `the field "kind" must be "insert", "update" or "delete"`}
	}
	req.Kind = kind
	if err := checkAcknowledged(body.Acknowledged); err != nil {
		return req, err
	}
	if len(body.Rows) > engine.MaxChangeRows {
		return req, &work.FieldError{Field: "rows", Limit: engine.MaxChangeRows,
			Message: `the field "rows" is longer than ` + strconv.Itoa(engine.MaxChangeRows) + ` rows; delete them in parts`}
	}
	if len(body.Set) > maxChangeValues {
		return req, &work.FieldError{Field: "set", Limit: maxChangeValues,
			Message: `the field "set" is longer than ` + strconv.Itoa(maxChangeValues) + ` columns`}
	}
	for i, r := range body.Rows {
		if len(r.Values) > maxChangeValues {
			return req, &work.FieldError{Field: "rows", Limit: maxChangeValues,
				Message: `rows[` + strconv.Itoa(i) + `] is longer than ` + strconv.Itoa(maxChangeValues) + ` values`}
		}
		values := make(map[string]engine.Value, len(r.Values))
		for _, v := range r.Values {
			if _, seen := values[v.Column]; seen {
				return req, &work.FieldError{Field: "rows",
					Message: `rows[` + strconv.Itoa(i) + `] gives a column's value twice`}
			}
			if v.Size < 0 || v.Size > math.MaxInt64/2 {
				return req, &work.FieldError{Field: "rows",
					Message: `rows[` + strconv.Itoa(i) + `] gives a value with a size out of bounds`}
			}
			values[v.Column] = engine.Value{Null: v.Null, Text: v.Text, Binary: v.Binary, Size: v.Size, Truncated: v.Truncated}
		}
		req.Rows = append(req.Rows, engine.RowRef{Values: values})
	}
	for _, in := range body.Set {
		req.Set = append(req.Set, engine.Input{Column: in.Column, Null: in.Null, Default: in.Default, Text: in.Text})
	}
	return req, nil
}

// planCost is what a plan's answer counts against answerBudget.
func planCost(p engine.Plan) int {
	n := 256
	for _, st := range p.Statements {
		n += work.TextCost(st.Text) + 32
		for _, prm := range st.Params {
			n += work.TextCost(prm.Column) + work.TextCost(prm.Text) + 48
		}
	}
	for _, t := range p.Notes {
		n += work.TextCost(string(t))
	}
	return n
}

func (s *Server) planChange(c *call) {
	var body changeBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	req, err := changeRequest(body)
	if err != nil {
		fail(c.w, err)
		return
	}
	ec, done, ok := s.engineCall(c)
	if !ok {
		return
	}
	defer done()
	if !ec.Session.Features().Has(engine.DataChange) {
		fail(c.w, notOffered(engine.DataChange))
		return
	}
	planned, err := c.ws.PlanChange(ec, req)
	if err != nil {
		callFail(c.w, ec, err)
		return
	}
	if interrupted(c.w, ec) {
		return
	}
	p := planned.Plan
	if planCost(p) > answerBudget {
		fail(c.w, &tooLargeError{"the plan of this change passes 16 MiB, so it is not shown"})
		return
	}
	out := planJSON{Plan: planned.ID, ExpiresIn: int(work.PlanLife.Seconds()), Kind: changeKindNames[p.Kind],
		Relation: toRefJSON(p.Relation), Rows: p.Rows, Statements: []plannedJSON{}, AllOrNothing: p.AllOrNothing,
		Notes: texts(p.Notes), Caution: toCautionJSON(p.Caution)}
	for _, st := range p.Statements {
		effect, ok := effects[st.Effect]
		if !ok {
			effect = "unknown"
		}
		if st.Effect == engine.EffectDestructive || st.Effect == engine.EffectUnknown || !ok {
			out.Confirms = true
		}
		pj := plannedJSON{Text: st.Text, Effect: effect, Params: []paramJSON{}}
		for _, prm := range st.Params {
			pj.Params = append(pj.Params, paramJSON{Column: prm.Column, Role: string(prm.Role), Null: prm.Null, Text: prm.Text})
		}
		out.Statements = append(out.Statements, pj)
	}
	writeJSON(c.w, http.StatusOK, out)
}

func (s *Server) runChange(c *call) {
	var body planRunBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	if _, err := c.sess.connection(c.r.PathValue("id")); err != nil {
		fail(c.w, err)
		return
	}
	ctx, cancel := context.WithTimeout(c.r.Context(), engineTimeout)
	defer cancel()
	ec, change, err := c.ws.TakePlan(ctx, c.r.PathValue("id"), body.Plan)
	if err != nil {
		engineFail(c.w, err)
		return
	}
	defer ec.Done()
	kind := changeKindNames[change.Plan().Kind]
	result, err := change.Run(ec.Ctx)
	if err != nil {
		callFail(c.w, ec, err)
		return
	}
	if interrupted(c.w, ec) {
		return
	}
	out := changeResultJSON{Kind: kind, Columns: columnsJSON(result.Columns), Deleted: result.Deleted}
	if result.Row != nil {
		if work.ColumnsCost(result.Columns)+work.RowCost(result.Row) > answerBudget {
			// The change was made; only its answer is too large to show.
			out.Row = nil
		} else {
			out.Row = rowsJSON([][]engine.Value{result.Row})[0]
		}
	}
	writeJSON(c.w, http.StatusOK, out)
}
