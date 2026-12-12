package conformance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// ChangeFixture is what a harness makes for the changes of rows (Changes), in
// the fixture's container, replacing older ones:
//
//	chg       id integer key; t text, may be NULL, no default; d text whose
//	          default reads as Default; g integer computed from id, which no
//	          change may set; and one column for each of Values
//	chg_trig  id integer key, x text; a trigger refuses every insert
//	chg_keys  a key of the columns of Keys; v text, may be NULL
//	chg_seen  id integer key, x text; a trigger adds, for each row
//	          inserted, changed or deleted, one row to chg_seen_log
//	chg_seen_log
//	          q, the text of the statement that fired the trigger, as the
//	          engine holds it while it runs (SeenStatement); l, the limits
//	          it runs under (Seen); and a key of its own
//	chg_slow  id integer key; a trigger makes every insert last SlowFor
//
// The tables start empty.
type ChangeFixture struct {
	Make, Drop []string
	// Seen is what chg_seen_log's l holds for a change planned under the
	// suite's Limits: the engine's own time limit of the statement and its
	// wait for a lock, as the engine writes them.
	Seen string
	// SeenStatement says that q holds the text of the statement that fired
	// the trigger. Where the engine shows a trigger only the text of its own
	// statement, it is false, q is not compared, and the driver's own tests
	// prove that the statement that runs is the one shown.
	SeenStatement bool
	// Default is the text a read gives of d's default.
	Default string
	// Values are values of the engine's types, each given as text to its
	// column of chg and read back.
	Values []ChangeValue
	// Keys are the columns of chg_keys's key, each with the text of its
	// value in a row the suite inserts, changes by its key and deletes.
	Keys []ChangeValue
}

// ChangeValue is a value given to a column as text.
type ChangeValue struct {
	Column string
	Input  string
	// Want is the text a read gives of the value afterwards. For a column of
	// bytes, Input is hexadecimal and the read gives the length only.
	Want string
	// Code, when set, says that the engine refuses the value: the run
	// answers this code, and nothing is changed.
	Code engine.Code
}

// SlowFor is how long an insert into chg_slow lasts (ChangeFixture).
const SlowFor = 8 * time.Second

// pasted is a text no statement of the driver's may hold: a value travels
// as a parameter, never in the statement's text.
const pasted = `it's "q" ` + "`b`" + ` \ ; -- /* $1 ? %s`

func changes(t *testing.T, h Harness, s engine.Session, scope engine.Path) {
	if !s.Features().Has(engine.DataChange) {
		t.Skip("the session does not offer changes of rows")
	}
	if h.Changes == nil {
		t.Fatal("the session offers changes of rows and the harness has no fixture for them")
	}
	ctx := context.Background()
	f := h.Changes(t)
	admin, err := s.Console(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	Exec(t, admin, f.Make...)
	t.Cleanup(func() {
		c, err := s.Console(context.Background(), scope)
		if err == nil {
			for _, text := range f.Drop {
				_, _ = run(c, context.Background(), text, Limits)
			}
			_ = c.Close()
		}
	})
	chg := table(scope, "chg")
	d := h.Driver

	// plan plans a change and holds the plan to the contract.
	plan := func(t *testing.T, req engine.ChangeRequest) (engine.Change, error) {
		t.Helper()
		if req.Limits == (engine.Limits{}) {
			req.Limits = Limits
		}
		change, err := s.Plan(ctx, req)
		if err != nil {
			return nil, err
		}
		if err := engine.CheckPlan(d, req, change.Plan()); err != nil {
			t.Errorf("the plan breaks the contract: %v", err)
		}
		return change, nil
	}
	// do plans and runs a change that must succeed.
	do := func(t *testing.T, req engine.ChangeRequest) engine.ChangeResult {
		t.Helper()
		change, err := plan(t, req)
		if err != nil {
			t.Fatalf("plan: %v", err)
		}
		r, err := change.Run(ctx)
		if err != nil {
			t.Fatalf("run: %v\n%+v", err, change.Plan())
		}
		return r
	}
	// rowsOf reads a table whole, by its key.
	rowsOf := func(t *testing.T, ref engine.Ref) ([]engine.Column, [][]engine.Value) {
		t.Helper()
		rows, err := s.Read(ctx, engine.ReadRequest{Relation: ref, Limits: Limits})
		if err != nil {
			t.Fatalf("reading %s: %v", ref.Name, err)
		}
		defer rows.Close()
		var out [][]engine.Value
		for rows.Next(ctx) {
			out = append(out, append([]engine.Value(nil), rows.Row()...))
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return rows.Columns(), out
	}
	// rowOf reads the row of chg whose id is given, as a RowRef with every
	// value, and its values by column; nil where there is none.
	rowOf := func(t *testing.T, ref engine.Ref, keyColumn, id string) (*engine.RowRef, map[string]engine.Value) {
		t.Helper()
		cols, rows := rowsOf(t, ref)
		for _, r := range rows {
			values := make(map[string]engine.Value)
			for i, c := range cols {
				values[c.Name] = r[i]
			}
			if values[keyColumn].Text == id {
				return &engine.RowRef{Values: values}, values
			}
		}
		return nil, nil
	}
	// only keeps of a row's values those of the given columns.
	only := func(r *engine.RowRef, columns ...string) engine.RowRef {
		out := engine.RowRef{Values: map[string]engine.Value{}}
		for _, c := range columns {
			out.Values[c] = r.Values[c]
		}
		return out
	}
	text := func(v string) engine.Value { return engine.Value{Text: v, Size: int64(len(v))} }
	byID := func(ids ...string) []engine.RowRef {
		var out []engine.RowRef
		for _, id := range ids {
			out = append(out, engine.RowRef{Values: map[string]engine.Value{"id": text(id)}})
		}
		return out
	}
	insert := func(t *testing.T, id string, set ...engine.Input) engine.ChangeResult {
		t.Helper()
		return do(t, engine.ChangeRequest{Relation: chg, Kind: engine.ChangeInsert,
			Set: append([]engine.Input{{Column: "id", Text: id}}, set...)})
	}
	valueOf := func(r engine.ChangeResult, column string) engine.Value {
		for i, c := range r.Columns {
			if c.Name == column && i < len(r.Row) {
				return r.Row[i]
			}
		}
		return engine.Value{Text: "<no such column in the answer>"}
	}

	t.Run("a table says what a change may do, a view and a table without a key that it may not", func(t *testing.T) {
		rel, err := s.Describe(ctx, chg)
		if err != nil {
			t.Fatal(err)
		}
		if !rel.Edit.Insert || !rel.Edit.Update || !rel.Edit.Delete {
			t.Errorf("chg: %+v", rel.Edit)
		}
		if err := engine.CheckEditing(d, rel.Edit); err != nil {
			t.Error(err)
		}
		for _, c := range rel.Columns {
			want := c.Name != "g"
			if c.Settable.Insert != want || c.Settable.Update != want {
				t.Errorf("the column %s: %+v", c.Name, c.Settable)
			}
		}
		for _, name := range []string{"people_view", "nokey"} {
			ref := table(scope, name)
			if name == "people_view" {
				ref.Kind = engine.KindView
			}
			rel, err := s.Describe(ctx, ref)
			if err != nil {
				t.Fatal(err)
			}
			if rel.Edit.Insert || rel.Edit.Update || rel.Edit.Delete || rel.Edit.Reason == "" {
				t.Errorf("%s: %+v", name, rel.Edit)
			}
			if err := engine.CheckEditing(d, rel.Edit); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			_, err = s.Plan(ctx, engine.ChangeRequest{Relation: ref, Kind: engine.ChangeInsert, Limits: Limits})
			if code := engine.CodeOf(err); code != engine.CodeNotSupported {
				t.Errorf("%s: an insert planned: %v", name, err)
			}
		}
	})

	t.Run("an insert, a change and a delete, the values as parameters", func(t *testing.T) {
		r := insert(t, "1", engine.Input{Column: "t", Text: pasted}, engine.Input{Column: "d", Default: true},
			engine.Input{Column: "g", Default: true})
		if v := valueOf(r, "t"); v.Text != pasted || v.Null {
			t.Errorf("t: %+v", v)
		}
		if v := valueOf(r, "d"); v.Text != f.Default {
			t.Errorf("d took %+v, want its default %q", v, f.Default)
		}
		if v := valueOf(r, "g"); v.Text != "2" {
			t.Errorf("g: %+v", v)
		}
		ref, values := rowOf(t, chg, "id", "1")
		if ref == nil || values["t"].Text != pasted {
			t.Fatalf("the row read back: %+v", values)
		}
		change, err := plan(t, engine.ChangeRequest{Relation: chg, Kind: engine.ChangeUpdate,
			Rows: []engine.RowRef{only(ref, "id", "t")}, Set: []engine.Input{{Column: "t", Text: pasted + "2"}}})
		if err != nil {
			t.Fatal(err)
		}
		for _, st := range change.Plan().Statements {
			if strings.Contains(st.Text, "it's") {
				t.Errorf("a value is part of a statement's text: %s", st.Text)
			}
		}
		r, err = change.Run(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if v := valueOf(r, "t"); v.Text != pasted+"2" {
			t.Errorf("the changed row: %+v", v)
		}

		// NULL, the empty text and DEFAULT are three inputs.
		insert(t, "2", engine.Input{Column: "t", Null: true}, engine.Input{Column: "d", Text: ""})
		insert(t, "3", engine.Input{Column: "t", Text: ""}, engine.Input{Column: "d", Null: true})
		_, two := rowOf(t, chg, "id", "2")
		_, three := rowOf(t, chg, "id", "3")
		if !two["t"].Null || two["d"].Null || two["d"].Text != "" || three["t"].Null || three["t"].Text != "" || !three["d"].Null {
			t.Errorf("NULL and empty: row 2 %+v, row 3 %+v", two, three)
		}
		// An update of a NULL to the empty text, by the NULL read.
		ref2, _ := rowOf(t, chg, "id", "2")
		if v := valueOf(do(t, engine.ChangeRequest{Relation: chg, Kind: engine.ChangeUpdate, Rows: []engine.RowRef{only(ref2, "id", "t")},
			Set: []engine.Input{{Column: "t", Text: ""}}}), "t"); v.Null || v.Text != "" {
			t.Errorf("NULL changed to empty: %+v", v)
		}

		r = do(t, engine.ChangeRequest{Relation: chg, Kind: engine.ChangeDelete, Rows: byID("2", "3")})
		if r.Deleted != 2 || r.Row != nil {
			t.Errorf("the delete: %+v", r)
		}
		if ref, _ := rowOf(t, chg, "id", "2"); ref != nil {
			t.Error("a deleted row is still there")
		}
		if ref, _ := rowOf(t, chg, "id", "1"); ref == nil {
			t.Error("a row the delete did not name is gone")
		}
	})

	t.Run("values of every kind are typed by the engine and compared as read", func(t *testing.T) {
		for i, v := range f.Values {
			id := strconv.Itoa(100 + i)
			change, err := plan(t, engine.ChangeRequest{Relation: chg, Kind: engine.ChangeInsert,
				Set: []engine.Input{{Column: "id", Text: id}, {Column: v.Column, Text: v.Input}}})
			if err != nil {
				t.Errorf("%s %q: plan: %v", v.Column, v.Input, err)
				continue
			}
			r, err := change.Run(ctx)
			if v.Code != "" {
				if code := engine.CodeOf(err); code != v.Code {
					t.Errorf("%s %q: %v, want %s", v.Column, v.Input, err, v.Code)
				}
				if ref, _ := rowOf(t, chg, "id", id); ref != nil {
					t.Errorf("%s %q: a refused value left its row", v.Column, v.Input)
				}
				continue
			}
			if err != nil {
				t.Errorf("%s %q: %v", v.Column, v.Input, err)
				continue
			}
			got := valueOf(r, v.Column)
			binary := got.Binary && got.Size == int64(len(v.Input)/2) && v.Want == ""
			if !binary && (got.Null || got.Text != v.Want) {
				t.Errorf("%s %q: the answer holds %+v, want %q", v.Column, v.Input, got, v.Want)
			}
			// Changed again by the value read: the read value compares
			// equal to the row as it is.
			ref, values := rowOf(t, chg, "id", id)
			if ref == nil {
				t.Errorf("%s %q: the row is not there", v.Column, v.Input)
				continue
			}
			if values[v.Column] != got {
				t.Errorf("%s %q: the read gives %+v, the answer %+v", v.Column, v.Input, values[v.Column], got)
			}
			_, err = do2(ctx, plan, t, engine.ChangeRequest{Relation: chg, Kind: engine.ChangeUpdate,
				Rows: []engine.RowRef{only(ref, "id", v.Column, "t")}, Set: []engine.Input{{Column: "t", Text: "seen"}}})
			if err != nil {
				t.Errorf("%s %q: a change by the value read: %v", v.Column, v.Input, err)
			}
			// Deleted by the value read again: t is "seen" now.
			if ref, _ = rowOf(t, chg, "id", id); ref == nil {
				t.Errorf("%s %q: the changed row is not there", v.Column, v.Input)
				continue
			}
			_, err = do2(ctx, plan, t, engine.ChangeRequest{Relation: chg, Kind: engine.ChangeDelete,
				Rows: []engine.RowRef{only(ref, "id", v.Column)}})
			if err != nil {
				t.Errorf("%s %q: a delete by the value read: %v", v.Column, v.Input, err)
			}
		}
	})

	t.Run("a row is named by every kind of key", func(t *testing.T) {
		keys := table(scope, "chg_keys")
		set := []engine.Input{{Column: "v", Text: "one"}}
		for _, k := range f.Keys {
			set = append(set, engine.Input{Column: k.Column, Text: k.Input})
		}
		r := do(t, engine.ChangeRequest{Relation: keys, Kind: engine.ChangeInsert, Set: set})
		for _, k := range f.Keys {
			if v := valueOf(r, k.Column); v.Text != k.Want {
				t.Errorf("the key's %s: %+v, want %q", k.Column, v, k.Want)
			}
		}
		_, rows := rowsOf(t, keys)
		cols, _ := rowsOf(t, keys)
		if len(rows) != 1 {
			t.Fatalf("chg_keys holds %d rows", len(rows))
		}
		ref := engine.RowRef{Values: map[string]engine.Value{}}
		for i, c := range cols {
			ref.Values[c.Name] = rows[0][i]
		}
		r = do(t, engine.ChangeRequest{Relation: keys, Kind: engine.ChangeUpdate, Rows: []engine.RowRef{ref},
			Set: []engine.Input{{Column: "v", Text: "two"}}})
		if v := valueOf(r, "v"); v.Text != "two" {
			t.Errorf("the row changed by its key: %+v", v)
		}
		delete(ref.Values, "v")
		if r := do(t, engine.ChangeRequest{Relation: keys, Kind: engine.ChangeDelete, Rows: []engine.RowRef{ref}}); r.Deleted != 1 {
			t.Errorf("the row deleted by its key: %+v", r)
		}
	})

	t.Run("names are quoted", func(t *testing.T) {
		odd := table(scope, OddTable)
		do(t, engine.ChangeRequest{Relation: odd, Kind: engine.ChangeInsert, Set: []engine.Input{{Column: OddColumn, Text: "8"}}})
		ref, _ := rowOf(t, odd, OddColumn, "8")
		if ref == nil {
			t.Fatal("the row inserted into the odd table is not there")
		}
		// The key itself changed, by the key read.
		r := do(t, engine.ChangeRequest{Relation: odd, Kind: engine.ChangeUpdate, Rows: []engine.RowRef{*ref},
			Set: []engine.Input{{Column: OddColumn, Text: "9"}}})
		if v := valueOf(r, OddColumn); v.Text != "9" {
			t.Errorf("the changed key: %+v", v)
		}
		if r := do(t, engine.ChangeRequest{Relation: odd, Kind: engine.ChangeDelete,
			Rows: []engine.RowRef{{Values: map[string]engine.Value{OddColumn: text("9")}}}}); r.Deleted != 1 {
			t.Errorf("the delete: %+v", r)
		}
	})

	t.Run("a row changed or deleted elsewhere is not changed, and nothing is", func(t *testing.T) {
		insert(t, "10", engine.Input{Column: "t", Text: "a"})
		insert(t, "11", engine.Input{Column: "t", Text: "a"})
		insert(t, "12", engine.Input{Column: "t", Text: "a"})
		ref, _ := rowOf(t, chg, "id", "10")
		change, err := plan(t, engine.ChangeRequest{Relation: chg, Kind: engine.ChangeUpdate,
			Rows: []engine.RowRef{only(ref, "id", "t")}, Set: []engine.Input{{Column: "t", Text: "mine"}}})
		if err != nil {
			t.Fatal(err)
		}
		Exec(t, admin, "UPDATE chg SET t = 'theirs' WHERE id = 10")
		if _, err := change.Run(ctx); engine.CodeOf(err) != engine.CodeRowChanged {
			t.Errorf("a change of a row changed elsewhere: %v, want %s", err, engine.CodeRowChanged)
		}
		if _, v := rowOf(t, chg, "id", "10"); v["t"].Text != "theirs" {
			t.Errorf("the row changed elsewhere holds %+v", v["t"])
		}
		change, err = plan(t, engine.ChangeRequest{Relation: chg, Kind: engine.ChangeDelete, Rows: byID("11", "12")})
		if err != nil {
			t.Fatal(err)
		}
		Exec(t, admin, "DELETE FROM chg WHERE id = 12")
		if _, err := change.Run(ctx); engine.CodeOf(err) != engine.CodeRowChanged {
			t.Errorf("a delete of a row deleted elsewhere: %v, want %s", err, engine.CodeRowChanged)
		}
		if ref, _ := rowOf(t, chg, "id", "11"); ref == nil {
			t.Error("the delete took a row, though another it named was gone: it was not rolled back")
		}
	})

	t.Run("a relation altered between the plan and the run is not changed", func(t *testing.T) {
		insert(t, "13", engine.Input{Column: "t", Text: "a"})
		ref, _ := rowOf(t, chg, "id", "13")
		change, err := plan(t, engine.ChangeRequest{Relation: chg, Kind: engine.ChangeUpdate,
			Rows: []engine.RowRef{only(ref, "id", "t")}, Set: []engine.Input{{Column: "t", Text: "mine"}}})
		if err != nil {
			t.Fatal(err)
		}
		Exec(t, admin, "ALTER TABLE chg ADD COLUMN extra int")
		defer Exec(t, admin, "ALTER TABLE chg DROP COLUMN extra")
		if _, err := change.Run(ctx); engine.CodeOf(err) != engine.CodeRowChanged {
			t.Errorf("a change of a relation altered since its plan: %v, want %s", err, engine.CodeRowChanged)
		}
		if _, v := rowOf(t, chg, "id", "13"); v["t"].Text != "a" {
			t.Errorf("the row of the altered relation holds %+v", v["t"])
		}
	})

	t.Run("the statement that runs is the statement shown, under its limits", func(t *testing.T) {
		seen, log := table(scope, "chg_seen"), table(scope, "chg_seen_log")
		ran := func(t *testing.T, req engine.ChangeRequest) {
			t.Helper()
			req.Relation = seen
			change, err := plan(t, req)
			if err != nil {
				t.Fatalf("plan: %v", err)
			}
			// The statements that change rows fire the trigger; the
			// ones that only read or lock a row do not.
			var shown []string
			for _, st := range change.Plan().Statements {
				if st.Effect != engine.EffectRead {
					shown = append(shown, st.Text)
				}
			}
			if _, err := change.Run(ctx); err != nil {
				t.Fatalf("run: %v", err)
			}
			cols, rows := rowsOf(t, log)
			var got []string
			for _, r := range rows {
				for i, c := range cols {
					switch {
					case c.Name == "q" && (r[i].Null || r[i].Truncated):
						t.Errorf("the engine's text of the statement: %+v", r[i])
					case c.Name == "q":
						got = append(got, r[i].Text)
					case c.Name == "l" && r[i].Text != f.Seen:
						t.Errorf("the statement ran under the limits %q, want %q", r[i].Text, f.Seen)
					}
				}
			}
			if f.SeenStatement && !slices.Equal(got, shown) {
				t.Errorf("the engine ran %q, the plan showed %q", got, shown)
			}
			Exec(t, admin, "DELETE FROM chg_seen_log")
		}
		ran(t, engine.ChangeRequest{Kind: engine.ChangeInsert, Set: []engine.Input{{Column: "id", Text: "1"}, {Column: "x", Text: pasted}}})
		ran(t, engine.ChangeRequest{Kind: engine.ChangeUpdate,
			Rows: []engine.RowRef{{Values: map[string]engine.Value{"id": text("1"), "x": text(pasted)}}},
			Set:  []engine.Input{{Column: "x", Text: "b"}}})
		ran(t, engine.ChangeRequest{Kind: engine.ChangeDelete, Rows: []engine.RowRef{{Values: map[string]engine.Value{"id": text("1")}}}})
	})

	t.Run("a statement that runs past the time limit is stopped, and nothing is changed", func(t *testing.T) {
		limits := Limits
		limits.Timeout = time.Second
		change, err := plan(t, engine.ChangeRequest{Relation: table(scope, "chg_slow"), Kind: engine.ChangeInsert,
			Set: []engine.Input{{Column: "id", Text: "1"}}, Limits: limits})
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		_, err = change.Run(ctx)
		if code := engine.CodeOf(err); code != engine.CodeTimeLimit {
			t.Errorf("a change past its time limit: %v, want %s", err, engine.CodeTimeLimit)
		}
		if took := time.Since(start); took > limits.Timeout+3*time.Second || took >= SlowFor {
			t.Errorf("the change took %v", took)
		}
		if _, rows := rowsOf(t, table(scope, "chg_slow")); len(rows) != 0 {
			t.Errorf("a change stopped at its time limit left %d rows", len(rows))
		}
	})

	t.Run("a plan runs once", func(t *testing.T) {
		change, err := plan(t, engine.ChangeRequest{Relation: chg, Kind: engine.ChangeInsert, Set: []engine.Input{{Column: "id", Text: "20"}}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := change.Run(ctx); err != nil {
			t.Fatal(err)
		}
		Exec(t, admin, "DELETE FROM chg WHERE id = 20")
		if _, err := change.Run(ctx); engine.CodeOf(err) != engine.CodeNotFound {
			t.Errorf("a second run: %v, want %s", err, engine.CodeNotFound)
		}
		if ref, _ := rowOf(t, chg, "id", "20"); ref != nil {
			t.Error("a second run inserted the row again")
		}
	})

	t.Run("a plan of a closed session does not run", func(t *testing.T) {
		other, err := d.Open(ctx, h.Login.Target, h.Login.Secrets)
		if err != nil {
			t.Fatal(err)
		}
		change, err := other.Plan(ctx, engine.ChangeRequest{Relation: chg, Kind: engine.ChangeInsert,
			Set: []engine.Input{{Column: "id", Text: "21"}}, Limits: Limits})
		if err != nil {
			t.Fatal(err)
		}
		_ = other.Close()
		if _, err := change.Run(ctx); err == nil {
			t.Error("a plan ran after its session closed")
		}
		if ref, _ := rowOf(t, chg, "id", "21"); ref != nil {
			t.Error("a plan of a closed session inserted its row")
		}
	})

	t.Run("a trigger that fails changes nothing", func(t *testing.T) {
		trig := table(scope, "chg_trig")
		change, err := plan(t, engine.ChangeRequest{Relation: trig, Kind: engine.ChangeInsert,
			Set: []engine.Input{{Column: "id", Text: "1"}, {Column: "x", Text: "a"}}})
		if err != nil {
			t.Fatal(err)
		}
		if len(change.Plan().Notes) == 0 {
			t.Error("the plan of a table with a trigger says nothing of it")
		}
		_, err = change.Run(ctx)
		var e *engine.Error
		if !errors.As(err, &e) || e.Message == "" {
			t.Errorf("a failing trigger: %v", err)
		}
		if _, rows := rowsOf(t, trig); len(rows) != 0 {
			t.Errorf("a failing trigger left %d rows", len(rows))
		}
	})

	t.Run("a row another session holds is answered locked within the lock limit", func(t *testing.T) {
		insert(t, "30", engine.Input{Column: "t", Text: "a"})
		holder, err := s.Console(ctx, scope)
		if err != nil {
			t.Fatal(err)
		}
		defer holder.Close()
		Exec(t, holder, "BEGIN", "UPDATE chg SET t = 'held' WHERE id = 30")
		for _, req := range []engine.ChangeRequest{
			{Relation: chg, Kind: engine.ChangeUpdate, Rows: []engine.RowRef{{Values: map[string]engine.Value{"id": text("30"), "t": text("a")}}},
				Set: []engine.Input{{Column: "t", Text: "mine"}}},
			{Relation: chg, Kind: engine.ChangeDelete, Rows: byID("30")},
		} {
			change, err := plan(t, req)
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			_, err = change.Run(ctx)
			if engine.CodeOf(err) != engine.CodeLocked {
				t.Errorf("a change of a held row: %v, want %s", err, engine.CodeLocked)
			}
			if took := time.Since(start); took > engine.StructureLockWait+3*time.Second {
				t.Errorf("the change waited %v", took)
			}
		}
		Exec(t, holder, "ROLLBACK")
	})

	t.Run("what the description refuses is refused before anything is sent", func(t *testing.T) {
		_, err := plan(t, engine.ChangeRequest{Relation: chg, Kind: engine.ChangeInsert,
			Set: []engine.Input{{Column: "id", Text: "40"}, {Column: "g", Text: "1"}}})
		var input *engine.InputError
		if !errors.As(err, &input) || input.Field != "set" {
			t.Errorf("a value for a computed column: %v", err)
		}
		var many []string
		for i := range engine.MaxChangeRows + 1 {
			many = append(many, strconv.Itoa(1000+i))
		}
		if _, err := plan(t, engine.ChangeRequest{Relation: chg, Kind: engine.ChangeDelete, Rows: byID(many...)}); !errors.As(err, &input) {
			t.Errorf("a delete of %d rows: %v", len(many), err)
		}
		if _, err := plan(t, engine.ChangeRequest{Relation: chg, Kind: engine.ChangeUpdate, Rows: byID("1"),
			Set: []engine.Input{{Column: "t", Text: "x"}}}); !errors.As(err, &input) {
			t.Errorf("a change without the value read of what it sets: %v", err)
		}
	})
}

// do2 plans and runs a change, answering the error of either.
func do2(ctx context.Context, plan func(*testing.T, engine.ChangeRequest) (engine.Change, error), t *testing.T,
	req engine.ChangeRequest) (engine.ChangeResult, error) {
	t.Helper()
	change, err := plan(t, req)
	if err != nil {
		return engine.ChangeResult{}, fmt.Errorf("plan: %w", err)
	}
	return change.Run(ctx)
}
