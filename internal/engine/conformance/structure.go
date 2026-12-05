package conformance

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The structure fixture (Harness.Structure), inside the fixture's container:
//
//	parents   id integer key
//	children  id integer key; parent_id integer, a foreign key named
//	          children_parent to parents(id), ON DELETE CASCADE; a integer
//	          with the default 1; b integer; a unique index children_ab on
//	          (a, b); an index children_b on (b); a check named children_a,
//	          a > 0
//	others    id integer key; parent_id integer, a foreign key named
//	          others_parent to parents(id)
//	checked   a integer; Checks checks, checked_001 and on, each a > -i
//	structure_f      a function of one integer argument returning it
//	structure_p      a procedure of no argument doing nothing
//	structure_s      a sequence
//
// The routines and the sequence are made only where the engine has them.
const Checks = 120

// Fixture is a set of statements that makes objects and the statements that
// remove them again.
type Fixture struct {
	Make []string
	Drop []string
}

// Canary is a fixture of hostile objects (Harness.Canary): objects whose
// expressions, defaults, checks, indexes, views and routines call code that
// records each call, made by an account that is not the one reading them.
type Canary struct {
	// Scope is the container of the hostile objects.
	Scope engine.Path
	// Calls returns how many calls were recorded since the fixture was made,
	// or how many sessions recorded one: zero only when nothing ran.
	Calls func(t *testing.T) int
	// Fire is a statement that, run by the harness's Login in a console at
	// Scope, runs the recorded code: the control that proves the record
	// works.
	Fire string
}

// HostileRead makes the harness's hostile fixture (Harness.Canary) and reads
// its whole structure through the session: nothing may be recorded. Every
// relation whose description carries a caution is then read and counted
// without its token, which must be refused, again with nothing recorded.
// Last, the control: the fixture's Fire, run in a console, must record a
// call. A driver's own test may call it with a session of another account
// (a superuser on a private server, for example).
func HostileRead(t *testing.T, h Harness, s engine.Session) {
	if h.Canary == nil {
		t.Fatal("the harness makes no hostile fixture")
	}
	start := time.Now()
	canary := h.Canary(t, s)
	t.Logf("the hostile fixture made in %v", time.Since(start).Round(time.Millisecond))
	if n := canary.Calls(t); n != 0 {
		t.Fatalf("%d calls recorded before anything was read", n)
	}
	read := walk(t, h, s, canary.Scope)
	if n := canary.Calls(t); n != 0 {
		t.Errorf("reading the hostile fixture's structure ran its code %d times", n)
	}
	t.Logf("%d objects read", read)
	refusals := 0
	ctx := context.Background()
	for _, k := range []engine.Kind{engine.KindTable, engine.KindView} {
		for _, o := range listAll(t, s, canary.Scope, k) {
			rel, err := s.Describe(ctx, o.Ref)
			if err != nil || rel.Caution == nil {
				continue
			}
			refusals++
			if engine.CodeOf(readAll(s, o.Ref, "")) != engine.CodeCaution || engine.CodeOf(countAll(s, o.Ref, "")) != engine.CodeCaution {
				t.Errorf("the %s %q has a caution, and a read or count without its token was not refused", o.Ref.Kind, o.Ref.Name)
			}
		}
	}
	if n := canary.Calls(t); n != 0 {
		t.Errorf("reads refused for their caution ran the fixture's code %d times", n)
	}
	t.Logf("%d relations with a caution refused a read without its token", refusals)
	Exec(t, open(t, s, canary.Scope), canary.Fire)
	if n := canary.Calls(t); n == 0 {
		t.Errorf("the control %q recorded no call: the record does not work", canary.Fire)
	}
}

// structureLimit is how long a structure read may take while another session
// holds a lock on its object: the contract's lock time limit and slack for
// the statements around the wait.
const structureLimit = engine.StructureLockWait + 3*time.Second

// noSecret fails the test when an error carries one of the harness's
// passwords.
func noSecret(t *testing.T, h Harness, what string, err error) {
	t.Helper()
	if err == nil {
		return
	}
	text := fmt.Sprintf("%v %+v %#v", err, err, err)
	for _, login := range []Login{h.Login, h.Plain} {
		for _, secret := range login.Secrets {
			if value := secret.Reveal(); value != "" && strings.Contains(text, value) {
				t.Fatalf("%s: the error carries a password", what)
			}
		}
	}
}

// readSection reads every page of a section and checks each page against
// the contract.
func readSection(t *testing.T, h Harness, s engine.Session, obj engine.Ref, id engine.Feature) ([]engine.SectionRow, int, error) {
	t.Helper()
	ctx := context.Background()
	var rows []engine.SectionRow
	after := ""
	pages := 0
	for {
		page, err := s.Section(ctx, obj, id, after)
		noSecret(t, h, "a section", err)
		if err != nil {
			return rows, pages, err
		}
		pages++
		if err := engine.CheckSectionPage(h.Driver, id, after, page); err != nil {
			t.Errorf("%s of %q after %q: %v", id, obj.Name, after, err)
		}
		rows = append(rows, page.Rows...)
		if !page.More {
			return rows, pages, nil
		}
		if len(page.Rows) == 0 {
			t.Fatalf("%s of %q after %q: a page with more to follow holds no row", id, obj.Name, after)
		}
		if pages > 10000 {
			t.Fatalf("%s of %q: more than 10,000 pages", id, obj.Name)
		}
		after = page.Rows[len(page.Rows)-1].Key
	}
}

// offered returns the sections the driver declares for a kind and the session
// offers, in the driver's order.
func offered(d engine.Driver, set engine.Set, kind engine.Kind) []engine.Feature {
	var out []engine.Feature
	for _, sec := range d.Sections() {
		for _, k := range sec.Kinds {
			if k == kind && set.Has(sec.ID) {
				out = append(out, sec.ID)
			}
		}
	}
	return out
}

// listAll lists every object of a kind at a place, page by page.
func listAll(t *testing.T, s engine.Session, place engine.Path, kind engine.Kind) []engine.Object {
	t.Helper()
	var out []engine.Object
	after := ""
	for range 1000 {
		l, err := s.List(context.Background(), place, after, kind)
		if err != nil {
			t.Fatalf("listing the %ss of %q: %v", kind, place, err)
		}
		out = append(out, l.Objects...)
		if !l.More || len(l.Objects) == 0 {
			return out
		}
		after = l.Objects[len(l.Objects)-1].Ref.Name
	}
	t.Fatalf("listing the %ss of %q: more than 1,000 pages", kind, place)
	return nil
}

func byName(rows []engine.SectionRow, name string) (engine.SectionRow, bool) {
	for _, r := range rows {
		if r.Cells["name"].Text == name {
			return r, true
		}
	}
	return engine.SectionRow{}, false
}

func names(c engine.Cell) string { return strings.Join(c.Names, ",") }

// structure checks the structure answers (Session.Kinds, Outline, Facts,
// Section) on the structure fixture: what the outline says against what the
// sections answer, paging, the counts of the groups against the listings,
// the facts, the time limit under another session's lock, a hostile fixture
// read without running its code, a user without rights, and no password in
// any error.
func structure(t *testing.T, h Harness, s engine.Session, scope engine.Path) {
	if h.Structure == nil {
		t.Fatal("the harness makes no structure fixture")
	}
	ctx := context.Background()
	set := s.Features()
	if !set.Has(engine.StructureRead) {
		t.Fatalf("the session does not offer %q", engine.StructureRead)
	}
	c := open(t, s, scope)
	fixture := h.Structure(Checks)
	start := time.Now()
	Exec(t, c, fixture.Make...)
	t.Logf("the structure fixture made in %v", time.Since(start).Round(time.Millisecond))
	defer func() {
		start := time.Now()
		Exec(t, c, fixture.Drop...)
		t.Logf("the structure fixture removed in %v", time.Since(start).Round(time.Millisecond))
	}()

	tables := []string{"parents", "children", "others", "checked"}
	// whole holds every row of every section of the fixture's tables, read
	// with the driver's own page.
	whole := make(map[string]map[engine.Feature][]engine.SectionRow)
	outlines := make(map[string]engine.Outline)

	t.Run("an outline lists the sections that apply, counted as the sections answer", func(t *testing.T) {
		for _, name := range tables {
			obj := table(scope, name)
			o, err := s.Outline(ctx, obj)
			noSecret(t, h, "an outline", err)
			if err != nil {
				t.Fatalf("the outline of %q: %v", name, err)
			}
			outlines[name] = o
			if err := engine.CheckOutline(h.Driver, set, engine.KindTable, o); err != nil {
				t.Errorf("the outline of %q: %v", name, err)
			}
			var got []engine.Feature
			for _, p := range o.Parts {
				got = append(got, p.Section)
			}
			if want := offered(h.Driver, set, engine.KindTable); !reflect.DeepEqual(got, want) {
				t.Errorf("the outline of %q lists %v, want every section declared for a table and offered: %v", name, got, want)
			}
			whole[name] = make(map[engine.Feature][]engine.SectionRow)
			for _, p := range o.Parts {
				rows, _, err := readSection(t, h, s, obj, p.Section)
				if err != nil {
					t.Errorf("%s of %q: %v", p.Section, name, err)
					continue
				}
				whole[name][p.Section] = rows
				if p.Count != nil && *p.Count != int64(len(rows)) {
					t.Errorf("the outline of %q counts %d in %s, the section answers %d rows", name, *p.Count, p.Section, len(rows))
				}
			}
		}
		zero := func(name string, id engine.Feature) {
			t.Helper()
			for _, p := range outlines[name].Parts {
				if p.Section == id && p.Count != nil && *p.Count != 0 {
					t.Errorf("%q has no row in %s, but its outline counts %d", name, id, *p.Count)
				}
			}
		}
		zero("parents", engine.StructureForeignKeys)
		zero("parents", engine.StructureChecks)
		zero("checked", engine.StructureReferencing)
	})

	t.Run("the shared sections say what the fixture holds", func(t *testing.T) {
		if set.Has(engine.StructureIndexes) {
			rows := whole["children"][engine.StructureIndexes]
			primary := false
			for _, r := range rows {
				if r.Cells["kind"].Text == "primary" && names(r.Cells["columns"]) == "id" {
					primary = true
				}
			}
			if !primary {
				t.Errorf("the indexes of children have no primary key on id: %+v", rows)
			}
			if r, ok := byName(rows, "children_ab"); !ok || r.Cells["kind"].Text != "unique" || names(r.Cells["columns"]) != "a,b" {
				t.Errorf("children_ab, a unique index on (a, b): %+v (found %v)", r.Cells, ok)
			}
			if r, ok := byName(rows, "children_b"); !ok || r.Cells["kind"].Text != "index" || names(r.Cells["columns"]) != "b" {
				t.Errorf("children_b, an index on b: %+v (found %v)", r.Cells, ok)
			}
		}
		if set.Has(engine.StructureForeignKeys) {
			rows := whole["children"][engine.StructureForeignKeys]
			r, ok := byName(rows, "children_parent")
			want := table(scope, "parents")
			if !ok || names(r.Cells["columns"]) != "parent_id" || names(r.Cells["target_columns"]) != "id" ||
				r.Cells["target"].Ref == nil || !reflect.DeepEqual(*r.Cells["target"].Ref, want) ||
				r.Cells["on_delete"].Text != "cascade" {
				t.Errorf("children_parent, a foreign key from parent_id to parents(id), on delete cascade: %+v (found %v)", r.Cells, ok)
			}
			if len(rows) != 1 {
				t.Errorf("children has %d foreign keys, want 1", len(rows))
			}
		}
		if set.Has(engine.StructureReferencing) {
			rows := whole["parents"][engine.StructureReferencing]
			sources := map[string]string{}
			for _, r := range rows {
				if r.Cells["source"].Ref != nil {
					sources[r.Cells["name"].Text] = r.Cells["source"].Ref.Name
				}
			}
			if len(rows) != 2 || sources["children_parent"] != "children" || sources["others_parent"] != "others" {
				t.Errorf("the keys pointing at parents: %v in %d rows, want children_parent from children and others_parent from others", sources, len(rows))
			}
		}
		if set.Has(engine.StructureChecks) {
			rows := whole["children"][engine.StructureChecks]
			if r, ok := byName(rows, "children_a"); !ok || !strings.Contains(r.Cells["expression"].Text, "0") {
				t.Errorf("children_a, a check a > 0: %+v (found %v)", r.Cells, ok)
			}
			if n := len(whole["checked"][engine.StructureChecks]); n != Checks {
				t.Errorf("checked has %d checks, want %d", n, Checks)
			}
		}
	})

	t.Run("a section comes in pages, with nothing lost or given twice", func(t *testing.T) {
		if h.SectionPage == nil {
			t.Fatal("the harness cannot lower the page of a section")
		}
		for _, size := range []int{1, 7} {
			restore := h.SectionPage(size)
			for _, name := range tables {
				for id, want := range whole[name] {
					got, pages, err := readSection(t, h, s, table(scope, name), id)
					if err != nil {
						t.Errorf("%s of %q in pages of %d: %v", id, name, size, err)
						continue
					}
					if wantPages := max(1, (len(want)+size-1)/size); pages != wantPages {
						t.Errorf("%s of %q: %d rows in %d pages of %d, want %d pages", id, name, len(want), pages, size, wantPages)
					}
					if !reflect.DeepEqual(got, want) {
						t.Errorf("%s of %q in pages of %d: %d rows, unlike the %d of one page", id, name, size, len(got), len(want))
					}
				}
			}
			restore()
		}
		for name, sections := range whole {
			for id, rows := range sections {
				if len(rows) == 0 {
					continue
				}
				last := rows[len(rows)-1].Key
				page, err := s.Section(ctx, table(scope, name), id, last)
				if err != nil || len(page.Rows) != 0 || page.More {
					t.Errorf("%s of %q after its last row: %+v %v", id, name, page, err)
				}
			}
		}
	})

	t.Run("what a section cannot answer is refused", func(t *testing.T) {
		obj := table(scope, "children")
		some := offered(h.Driver, set, engine.KindTable)
		if len(some) == 0 {
			t.Skip("the session offers no section of a table")
		}
		for _, after := range []string{"not a key the driver wrote", strings.Repeat("0", engine.MaxRowKey+2)} {
			_, err := s.Section(ctx, obj, some[0], after)
			noSecret(t, h, "a bad key", err)
			if engine.CodeOf(err) != engine.CodeNotFound {
				t.Errorf("%s after %.20q: %v, want code %q", some[0], after, err, engine.CodeNotFound)
			}
		}
		_, err := s.Section(ctx, table(scope, "no such table"), some[0], "")
		noSecret(t, h, "a missing table", err)
		if engine.CodeOf(err) != engine.CodeNotFound {
			t.Errorf("a section of a table that does not exist: %v, want code %q", err, engine.CodeNotFound)
		}
		_, err = s.Section(ctx, obj, engine.Feature("no.such_section"), "")
		if engine.CodeOf(err) != engine.CodeNotSupported {
			t.Errorf("a section nobody declares: %v, want code %q", err, engine.CodeNotSupported)
		}
		view := engine.Ref{Path: scope, Kind: engine.KindView, Name: "people_view"}
		o, err := s.Outline(ctx, view)
		if err != nil {
			t.Fatalf("the outline of a view: %v", err)
		}
		if err := engine.CheckOutline(h.Driver, set, engine.KindView, o); err != nil {
			t.Errorf("the outline of a view: %v", err)
		}
		listed := make(map[engine.Feature]bool)
		for _, p := range o.Parts {
			listed[p.Section] = true
		}
		for _, id := range some {
			if listed[id] {
				continue
			}
			if _, err := s.Section(ctx, view, id, ""); engine.CodeOf(err) != engine.CodeNotSupported {
				t.Errorf("%s of a view, which its outline does not list: %v, want code %q", id, err, engine.CodeNotSupported)
			}
		}
	})

	t.Run("the groups count what the listings hold", func(t *testing.T) {
		kindsAt(t, h, s, scope, true)
	})

	t.Run("facts", func(t *testing.T) {
		facts, err := s.Facts(ctx, table(scope, "children"))
		if err != nil {
			t.Fatalf("the facts of children: %v", err)
		}
		if err := engine.CheckFacts(h.Driver, facts); err != nil {
			t.Errorf("the facts of children: %v", err)
		}
		estimate := false
		for _, f := range facts {
			if f.Key == "rows_estimate" {
				estimate = true
			}
			if f.Kind == engine.CellBytes && f.Value.Null && f.Note == "" {
				t.Errorf("the size %q is NULL without a note", f.Key)
			}
			t.Logf("%s (%s) = %+v %s", f.Key, f.Kind, f.Value, f.Note)
		}
		if !estimate {
			t.Errorf("a table's facts have no rows_estimate: %+v", facts)
		}
	})

	t.Run("under another session's lock every read answers within its limit", func(t *testing.T) {
		if h.Lock == nil {
			t.Fatal("the harness cannot hold a lock")
		}
		holder := open(t, s, scope)
		// The lock is held until the console closes, at the end of this
		// test (open).
		Exec(t, holder, h.Lock("children")...)
		obj := table(scope, "children")
		must := make(map[string]bool)
		for _, call := range h.LockedCalls {
			must[call] = true
		}
		timed := func(call string, fn func() error) {
			t.Helper()
			start := time.Now()
			err := fn()
			took := time.Since(start)
			noSecret(t, h, call, err)
			t.Logf("%s under the lock: %v after %v", call, err, took.Round(time.Millisecond))
			if took > structureLimit {
				t.Errorf("%s took %v under the lock, past %v", call, took, structureLimit)
			}
			switch code := engine.CodeOf(err); {
			case must[call] && code != engine.CodeLocked:
				t.Errorf("%s under the lock: %v, want code %q", call, err, engine.CodeLocked)
			case err != nil && code != engine.CodeLocked:
				t.Errorf("%s under the lock: %v, want an answer or code %q", call, err, engine.CodeLocked)
			}
		}
		timed("describe", func() error { _, err := s.Describe(ctx, obj); return err })
		timed("kinds", func() error { _, err := s.Kinds(ctx, scope); return err })
		timed("outline", func() error { _, err := s.Outline(ctx, obj); return err })
		var facts []engine.Fact
		timed("facts", func() error {
			var err error
			facts, err = s.Facts(ctx, obj)
			return err
		})
		for _, key := range h.LockedFacts {
			found := false
			for _, f := range facts {
				if f.Key == key {
					found = true
					if !f.Value.Null || f.Note != engine.NoteLocked {
						t.Errorf("the fact %q under the lock: %+v, want NULL with the note %q", key, f, engine.NoteLocked)
					}
				}
			}
			if !found {
				t.Errorf("the fact %q is missing under the lock", key)
			}
		}
		for _, id := range offered(h.Driver, set, engine.KindTable) {
			timed(string(id), func() error { _, err := s.Section(ctx, obj, id, ""); return err })
		}
		timed("list", func() error { _, err := s.List(ctx, scope, ""); return err })
		timed("read", func() error {
			rows, err := s.Read(ctx, engine.ReadRequest{Relation: obj, Limits: Limits})
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next(ctx) {
			}
			return rows.Err()
		})
		timed("count", func() error {
			_, err := s.Count(ctx, engine.CountRequest{Relation: obj, Limits: Limits})
			return err
		})
		// The engine's estimate reads the catalogue, not the rows, and is
		// held to the same bound.
		timed("count estimate", func() error {
			_, err := s.Count(ctx, engine.CountRequest{Relation: obj, Estimate: true, Limits: Limits})
			return err
		})
	})

	t.Run("a hostile fixture is read without running its code", func(t *testing.T) { HostileRead(t, h, s) })

	t.Run("a caution is given where a read may run another account's code, and holds until acknowledged", func(t *testing.T) {
		if h.Cautions == nil {
			t.Fatal("the harness makes no fixture for the caution")
		}
		CheckCautions(t, h.Driver, s, h.Cautions(t, s))
	})

	t.Run("a user without rights is refused or sees what the owner sees", func(t *testing.T) {
		plain, err := h.Driver.Open(ctx, h.Plain.Target, h.Plain.Secrets)
		if err != nil {
			t.Fatalf("the user without rights cannot sign in: %v", err)
		}
		defer plain.Close()
		refused := func(what string, err error) bool {
			t.Helper()
			noSecret(t, h, what, err)
			if err == nil {
				return false
			}
			switch engine.CodeOf(err) {
			case engine.CodeNotFound, engine.CodeDenied:
				return true
			}
			t.Errorf("%s for the user without rights: %v, want an answer or code %q or %q", what, err, engine.CodeDenied, engine.CodeNotFound)
			return true
		}
		kindsAt(t, h, plain, scope, false)
		for _, name := range tables {
			obj := table(scope, name)
			o, err := plain.Outline(ctx, obj)
			if refused("the outline of "+name, err) {
				continue
			}
			if !reflect.DeepEqual(o, outlines[name]) {
				t.Errorf("the outline of %q for the user without rights: %+v, the owner's %+v", name, o, outlines[name])
			}
			for id, want := range whole[name] {
				got, _, err := readSection(t, h, plain, obj, id)
				if refused(string(id)+" of "+name, err) {
					continue
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s of %q for the user without rights: %d rows, the owner sees %d", id, name, len(got), len(want))
				}
			}
			own, err := s.Facts(ctx, obj)
			if err != nil {
				t.Fatal(err)
			}
			facts, err := plain.Facts(ctx, obj)
			if refused("the facts of "+name, err) {
				continue
			}
			got := make(map[string]engine.Fact)
			for _, f := range facts {
				got[f.Key] = f
			}
			for _, f := range own {
				p, ok := got[f.Key]
				if !ok || (!reflect.DeepEqual(p.Value, f.Value) && (!p.Value.Null || p.Note == "")) {
					t.Errorf("the fact %q of %q for the user without rights: %+v (given %v), the owner's %+v", f.Key, name, p, ok, f)
				}
			}
		}
	})
}

// kindsAt checks the groups of every place from the top to scope against the
// listings, and, at scope, that every object listed opens. With owner, the
// fixture's routines and sequence must be among them where the engine has
// those kinds; without, a place the session may not see may be refused with
// CodeNotFound or CodeDenied.
func kindsAt(t *testing.T, h Harness, s engine.Session, scope engine.Path, owner bool) {
	t.Helper()
	ctx := context.Background()
	for i := 0; i <= len(scope); i++ {
		place := scope[:i]
		kinds, err := s.Kinds(ctx, place)
		noSecret(t, h, "the groups", err)
		if code := engine.CodeOf(err); !owner && (code == engine.CodeNotFound || code == engine.CodeDenied) {
			t.Logf("the groups of %q are refused: %v", place, err)
			break
		}
		if err != nil {
			t.Fatalf("the groups of %q: %v", place, err)
		}
		if err := engine.CheckKinds(h.Driver, kinds); err != nil {
			t.Errorf("the groups of %q: %v", place, err)
		}
		for _, k := range kinds {
			listed := listAll(t, s, place, k.Kind)
			if int64(len(listed)) != k.Count {
				t.Errorf("the group %s of %q counts %d, the listing holds %d", k.Kind, place, k.Count, len(listed))
			}
			if i < len(scope) {
				continue
			}
			for _, o := range listed {
				if _, err := s.Facts(ctx, o.Ref); err != nil {
					t.Errorf("the %s %q is listed, but its facts give %v", o.Ref.Kind, o.Ref.Name, err)
				}
				if _, err := s.Outline(ctx, o.Ref); err != nil {
					t.Errorf("the %s %q is listed, but its outline gives %v", o.Ref.Kind, o.Ref.Name, err)
				}
			}
			if owner && k.Count == 0 &&
				(k.Kind == engine.KindFunction || k.Kind == engine.KindProcedure || k.Kind == engine.KindSequence) {
				t.Errorf("the fixture's container holds no %s, but the structure fixture made one", k.Kind)
			}
		}
	}
	if _, err := s.Kinds(ctx, append(append(engine.Path{}, scope[:len(scope)-1]...), "no such container")); engine.CodeOf(err) != engine.CodeNotFound {
		t.Errorf("the groups of a container that does not exist: %v, want code %q", err, engine.CodeNotFound)
	}
}

// walk reads everything the structure answers say of every object in a
// container, each object as listed: its outline, every page of every section,
// its facts and, for what has columns, its description. It returns how many
// objects it read.
func walk(t *testing.T, h Harness, s engine.Session, scope engine.Path) int {
	t.Helper()
	ctx := context.Background()
	set := s.Features()
	kinds, err := s.Kinds(ctx, scope)
	if err != nil {
		t.Fatalf("the groups of %q: %v", scope, err)
	}
	read := 0
	for _, k := range kinds {
		for _, o := range listAll(t, s, scope, k.Kind) {
			read++
			outline, err := s.Outline(ctx, o.Ref)
			if err != nil {
				t.Errorf("the outline of the %s %q: %v", o.Ref.Kind, o.Ref.Name, err)
			} else if err := engine.CheckOutline(h.Driver, set, o.Ref.Kind, outline); err != nil {
				t.Errorf("the outline of the %s %q: %v", o.Ref.Kind, o.Ref.Name, err)
			}
			for _, p := range outline.Parts {
				if _, _, err := readSection(t, h, s, o.Ref, p.Section); err != nil {
					t.Errorf("%s of the %s %q: %v", p.Section, o.Ref.Kind, o.Ref.Name, err)
				}
			}
			facts, err := s.Facts(ctx, o.Ref)
			if err != nil {
				t.Errorf("the facts of the %s %q: %v", o.Ref.Kind, o.Ref.Name, err)
			} else if err := engine.CheckFacts(h.Driver, facts); err != nil {
				t.Errorf("the facts of the %s %q: %v", o.Ref.Kind, o.Ref.Name, err)
			}
			rel, err := s.Describe(ctx, o.Ref)
			if err != nil && engine.CodeOf(err) != engine.CodeNotFound &&
				engine.CodeOf(err) != engine.CodeNotSupported {
				t.Errorf("describing the %s %q: %v", o.Ref.Kind, o.Ref.Name, err)
			}
			if err := engine.CheckCaution(h.Driver, rel.Caution); err != nil {
				t.Errorf("the caution of the %s %q: %v", o.Ref.Kind, o.Ref.Name, err)
			}
		}
	}
	return read
}
