// Package conformance is the suite every driver must pass, run against a real
// engine. A driver's own test builds a Harness (how to sign in to the test
// engine, how to make the fixture in that engine's own SQL) and calls Run.
//
// The suite is written against the contract only. It has one group of checks
// per shared feature, and grows with the list of shared features.
package conformance

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The fixture every harness builds, inside one container of its own:
//
//	people       id integer key; name text; note text, may be NULL
//	             (1,'Ada',''), (2,'Grace',NULL), (3,'Linus','kernel'),
//	             (4,'Ünsal','100%_sure'), (5,'O'Brien','quote')
//	people_view  a view: id and name of people
//	series       n integer key, 1 to 250; label text, 'row-001' to 'row-250'
//	nokey        a integer, b integer, no key of any kind; two rows (1,1)
//	kinds        id integer key, one row:
//	             big    64-bit integer    9223372036854775807
//	             exact  decimal(38,9)     12345678901234567890.123456789
//	             long   text              LongLength times the letter x
//	             bytes  binary            the three bytes 00 ff 10
//	             day    date              2024-02-29
//	             stamp  date and time     2024-02-29 13:14:15, without zone
//	OddTable     one column, OddColumn, an integer key; one row (7)
const (
	OddTable   = "Odd \"Ta`ble\" ığ"
	OddColumn  = "Odd \"Co`l\" ş"
	LongLength = 100000
	Big        = "9223372036854775807"
	Exact      = "12345678901234567890.123456789"
)

// Login is one way to sign in to the test engine.
type Login struct {
	Target  engine.Target
	Secrets engine.Secrets
}

// Harness is what a driver's test gives the suite.
type Harness struct {
	Driver engine.Driver
	// Login is a user who may build the fixture.
	Login Login
	// Plain is a user with no right on the fixture.
	Plain Login
	// Unreachable is a target nobody listens on.
	Unreachable engine.Target
	// NoPasswordCheck returns sign-ins that must be refused with
	// engine.CodeNoPasswordCheck (engine.Driver.Open): Login's target without
	// a password, and sign-ins the test engine lets through without asking
	// for and checking the password given, one for each way the engine has
	// of doing so that the harness can offer. It may start servers of its
	// own, stopped when t ends. Nil only for an engine that does not sign in
	// with a password.
	NoPasswordCheck func(t *testing.T) []Login
	// Prepare builds the fixture, replacing an older one, and returns the
	// container it is in.
	Prepare func(t *testing.T, s engine.Session) engine.Path
	// Sleep returns a statement that runs for about that many seconds and
	// then returns one row.
	Sleep func(seconds int) string
	// Rows returns a query that returns the numbers from 1 to n, one row
	// each, produced as they are sent.
	Rows func(n int) string
	// LongTexts returns statements that make, in the fixture's container, a
	// table named long_texts, replacing an older one, with one column, c,
	// whose default is a text of n times the given letter, and give the
	// table and the column comments of n times the letter, or as long as the
	// engine takes. The letter may take more than one byte. The suite drops
	// the table when it is done.
	LongTexts func(n int, letter string) []string
	// Crowd makes, quickly (in a few statements, not one per object), a
	// container of its own, at the innermost level, holding a table for each
	// name of tables and a view for each name of views, replacing an older
	// one, and returns its path. It removes the container when t ends.
	Crowd func(t *testing.T, s engine.Session, tables, views []string) engine.Path
	// Choices returns statements that make, in the fixture's container, a
	// table named choices, replacing an older one, with one column, c, of an
	// enum type whose labels are the given ones, in that order. The suite
	// drops the table when it is done.
	Choices func(labels []string) []string
	// Typed returns statements that make, in the fixture's container, a table
	// named typed with columns of the engine's types the grid must handle
	// (those without an order or a comparison included), and one row in
	// which no value is NULL. The suite drops the table when it is done.
	Typed []string
	// StatementBound is the most bytes of a running statement's text the test
	// engine keeps itself, or 0 when it keeps the whole text.
	StatementBound int
	// Forge returns an ID made of the statement part of running and the
	// connection part of other, both IDs of statements running on two
	// connections of the session: an ID that names no running statement.
	Forge func(running, other string) string
	// Moves returns ways, in the engine's own SQL, to change where a
	// console's statements run or as whom, each with the place the console
	// must report afterwards. Each is tried on a console of its own opened at
	// scope; start is what such a console reports before anything ran. The
	// statements may make objects in the fixture's container.
	Moves func(scope engine.Path, start engine.Place) []Move
	// Structure returns the statements that make the structure fixture
	// (Checks) in the fixture's container, replacing an older one, with
	// checks checks on the table checked, and those that remove it.
	Structure func(checks int) Fixture
	// SectionPage sets the most rows a page of a section holds and returns
	// a function that sets the driver's own again.
	SectionPage func(rows int) (restore func())
	// Lock returns statements that, run in a console at the fixture's
	// container, take a lock on the table of the kind a change of its
	// structure takes, held until the console closes.
	Lock func(table string) []string
	// LockedCalls are the calls that must answer engine.CodeLocked while
	// Lock's lock is held on the structure fixture's table children:
	// "describe", "kinds", "outline", "facts" or a section's feature.
	// The others must answer, or answer CodeLocked, within the time limit.
	LockedCalls []string
	// LockedFacts are the facts of children that must be NULL with the
	// note engine.NoteLocked while the lock is held.
	LockedFacts []string
	// Canary makes a hostile fixture (Canary), and removes it when t ends.
	Canary func(t *testing.T, s engine.Session) Canary
	// Cautions makes relations whose caution, for the harness's Login, the
	// suite checks (CheckCautions), and removes them when t ends.
	Cautions func(t *testing.T, s engine.Session) []CautionCase
	// Changes returns the fixture of the changes of rows (ChangeFixture),
	// for an engine whose sessions offer them.
	Changes func(t *testing.T) ChangeFixture
	// Budget returns the fixture of a sign-in's options (BudgetFixture).
	// Every driver gives one.
	Budget func(t *testing.T) BudgetFixture
	// Tables returns the fixture of the changes of structure
	// (TablesFixture), for an engine whose sessions offer them.
	Tables func(t *testing.T) TablesFixture
	// Definitions returns the fixture of the changes of definitions
	// (DefinitionsFixture), for an engine whose sessions offer them.
	Definitions func(t *testing.T) DefinitionsFixture
	// ReadThatWrites returns a read that writes (ReadThatWrites) in the
	// fixture's container. Every driver whose consoles run a read outside the
	// person's transaction read-only (engine.ReadWrote) gives one.
	ReadThatWrites func(scope engine.Path) ReadThatWrites
}

// ReadThatWrites is a statement the driver classes as a read that writes one
// row when it runs: it calls a function or reads a view that Setup makes,
// which writes a row into a table Setup makes.
type ReadThatWrites struct {
	// Setup makes the table and what writes into it, replacing older ones.
	Setup []string
	// Text is the statement, classed engine.EffectRead.
	Text string
	// Count is a query whose one cell is the number of rows written.
	Count string
	// Cleanup removes what Setup made.
	Cleanup []string
}

// Move is one way to change a console's place.
type Move struct {
	Name string
	// Statements are run in order; each must succeed.
	Statements []string
	// Want is the place the console reports after them.
	Want engine.Place
}

// MaxText is the bound the contract states for the texts List, Describe and
// Activity hand out and for error messages (Session.List): 16 KiB, and three
// bytes of the mark after a text that was cut.
const MaxText = 16 << 10

// Limits are the limits the suite works under where a check is not about them.
var Limits = engine.Limits{Timeout: 30 * time.Second, MaxRows: 1000, MaxCellBytes: 4096}

// Exec runs statements in a console and fails the test on the first error. A
// harness uses it to build its fixture. A statement the driver refuses as a
// read that would write (engine.ReadWrote, marked engine.DetailReadWrote) is
// run once more, as the person who confirms it would; any other error, also
// another engine.CodeStatement, fails at once.
func Exec(t *testing.T, c engine.Console, statements ...string) {
	t.Helper()
	for _, text := range statements {
		if err := execOne(c, text); err != nil {
			t.Fatalf("fixture statement failed: %v\n%s", err, text)
		}
	}
}

// execOne runs one statement of Exec, and once more when the driver refused
// it as a read that would write.
func execOne(c engine.Console, text string) error {
	_, err := run(c, context.Background(), text, Limits)
	if readWrote(err) {
		_, err = run(c, context.Background(), text, Limits)
	}
	return err
}

// readWrote reports whether err is a console's answer to a read the server
// refused for writing: engine.CodeStatement marked engine.DetailReadWrote.
func readWrote(err error) bool {
	var e *engine.Error
	return errors.As(err, &e) && e.Code == engine.CodeStatement && slices.Contains(e.Details, engine.DetailReadWrote)
}

// Run runs the whole suite.
func Run(t *testing.T, h Harness) {
	var reg engine.Registry
	if err := reg.Register(h.Driver); err != nil {
		t.Fatalf("the driver is refused at registration: %v", err)
	}

	ctx := context.Background()
	s, err := h.Driver.Open(ctx, h.Login.Target, h.Login.Secrets)
	if err != nil {
		t.Fatalf("sign-in to the test engine failed: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	scope := h.Prepare(t, s)
	if len(scope) != len(h.Driver.Hierarchy()) {
		t.Fatalf("the fixture's path %q does not have one name per level of the hierarchy", scope)
	}

	t.Run("SignIn", func(t *testing.T) { signIn(t, h, s) })
	t.Run("Tree", func(t *testing.T) { tree(t, h, s, scope) })
	t.Run("Describe", func(t *testing.T) { describe(t, s, scope) })
	t.Run("Read", func(t *testing.T) { read(t, s, scope) })
	t.Run("Count", func(t *testing.T) { count(t, s, scope) })
	t.Run("Console", func(t *testing.T) { console(t, h, s, scope) })
	t.Run("Place", func(t *testing.T) { place(t, h, s, scope) })
	t.Run("Limits", func(t *testing.T) { limits(t, h, s, scope) })
	t.Run("Activity", func(t *testing.T) { activity(t, h, s, scope) })
	t.Run("Bounds", func(t *testing.T) { bounds(t, h, s, scope) })
	t.Run("Pages", func(t *testing.T) { pages(t, h, s) })
	t.Run("Filters", func(t *testing.T) { filters(t, h, s, scope) })
	t.Run("Denied", func(t *testing.T) { denied(t, h, scope) })
	t.Run("Structure", func(t *testing.T) { structure(t, h, s, scope) })
	t.Run("Changes", func(t *testing.T) { changes(t, h, s, scope) })
	t.Run("Budget", func(t *testing.T) { budget(t, h) })
	t.Run("Tables", func(t *testing.T) { tablesSection(t, h, s, scope) })
	t.Run("Definitions", func(t *testing.T) { definitionsSection(t, h, s, scope) })
}

func signIn(t *testing.T, h Harness, s engine.Session) {
	server := s.Server()
	if server.Product == "" || server.Version == "" || server.User == "" {
		t.Errorf("the session does not say what it is connected to: %+v", server)
	}
	set := s.Features()
	if err := set.Narrows(h.Driver); err != nil {
		t.Error(err)
	}
	for _, f := range engine.Features() {
		if f.Class == engine.Common && !set.Has(f.ID) {
			t.Errorf("the session does not offer %q, which every engine must have", f.ID)
		}
	}

	t.Run("a wrong password is refused without being repeated", func(t *testing.T) {
		wrong := make(engine.Secrets)
		var values []string
		for key, secret := range h.Login.Secrets {
			value := "wrong-" + fmt.Sprint(time.Now().UnixNano())
			wrong[key] = engine.NewSecret(value)
			values = append(values, value, secret.Reveal())
		}
		bad, err := h.Driver.Open(context.Background(), h.Login.Target, wrong)
		if err == nil {
			_ = bad.Close()
			t.Fatal("a wrong password signed in")
		}
		if code := engine.CodeOf(err); code != engine.CodeSignIn {
			t.Errorf("code %q, want %q: %v", code, engine.CodeSignIn, err)
		}
		for _, value := range values {
			if value != "" && strings.Contains(fmt.Sprintf("%v %+v %#v", err, err, err), value) {
				t.Fatal("the error carries a password")
			}
		}
	})

	t.Run("a sign-in that does not rest on the password is refused", func(t *testing.T) {
		if h.NoPasswordCheck == nil {
			t.Skip("the engine does not sign in with a password")
		}
		// A sign-in without a password is refused before any connection
		// is made, so the form says beforehand that the password is
		// needed: every secret field is required.
		for _, f := range h.Driver.ConnectionForm() {
			if f.Kind == engine.FieldSecret && !f.Required {
				t.Errorf("the secret field %q of the connection form is not required, yet a sign-in without it is refused", f.Key)
			}
		}
		logins := h.NoPasswordCheck(t)
		if len(logins) == 0 {
			t.Fatal("the harness offers no sign-in to refuse")
		}
		for i, login := range logins {
			bad, err := h.Driver.Open(context.Background(), login.Target, login.Secrets)
			if bad != nil {
				_ = bad.Close()
				t.Errorf("sign-in %d (%v): a session came back", i, login.Target.Values)
			}
			if code := engine.CodeOf(err); code != engine.CodeNoPasswordCheck {
				t.Errorf("sign-in %d (%v): code %q, want %q: %v", i, login.Target.Values, code, engine.CodeNoPasswordCheck, err)
			}
			for _, secret := range login.Secrets {
				if value := secret.Reveal(); value != "" && strings.Contains(fmt.Sprintf("%v %+v %#v", err, err, err), value) {
					t.Fatalf("sign-in %d: the error carries the password", i)
				}
			}
		}
	})

	t.Run("an address nobody listens on is unreachable", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		bad, err := h.Driver.Open(ctx, h.Unreachable, h.Login.Secrets)
		if err == nil {
			_ = bad.Close()
			t.Fatal("signed in where nobody listens")
		}
		if code := engine.CodeOf(err); code != engine.CodeUnreachable {
			t.Errorf("code %q, want %q: %v", code, engine.CodeUnreachable, err)
		}
	})
}

func tree(t *testing.T, h Harness, s engine.Session, scope engine.Path) {
	ctx := context.Background()
	for i, level := range h.Driver.Hierarchy() {
		listing, err := s.List(ctx, scope[:i], "")
		if err != nil {
			t.Fatalf("listing %q: %v", scope[:i], err)
		}
		found := false
		for _, o := range listing.Objects {
			if o.Ref.Name == scope[i] && o.Ref.Kind == level.Kind {
				found = true
				if !o.Container {
					t.Errorf("%q is listed but cannot be opened", scope[i])
				}
				if strings.Join(o.Ref.Path, "\x00") != strings.Join(scope[:i], "\x00") {
					t.Errorf("%q is listed under the path %q, want %q", scope[i], o.Ref.Path, scope[:i])
				}
			}
		}
		if !found {
			t.Fatalf("level %d: %q is not listed as a %s", i, scope[i], level.Kind)
		}
	}

	listing, err := s.List(ctx, scope, "")
	if err != nil {
		t.Fatal(err)
	}
	if listing.More {
		t.Errorf("the fixture's container says more objects follow")
	}
	kinds := make(map[string]engine.Kind)
	for _, o := range listing.Objects {
		kinds[o.Ref.Name] = o.Ref.Kind
		if o.Container {
			t.Errorf("%q inside the innermost container is listed as a container", o.Ref.Name)
		}
	}
	for _, name := range []string{"people", "series", "nokey", "kinds", OddTable} {
		if kinds[name] != engine.KindTable {
			t.Errorf("table %q is listed as %q", name, kinds[name])
		}
	}
	if kinds["people_view"] != engine.KindView {
		t.Errorf("view people_view is listed as %q", kinds["people_view"])
	}

	views, err := s.List(ctx, scope, "", engine.KindView)
	if err != nil {
		t.Fatal(err)
	}
	if len(views.Objects) != 1 || views.Objects[0].Ref.Name != "people_view" || views.More {
		t.Errorf("asking for views only returned %+v", views)
	}

	missing := append(append(engine.Path{}, scope[:len(scope)-1]...), "no such container")
	if len(scope) > 0 {
		if _, err := s.List(ctx, missing, ""); engine.CodeOf(err) != engine.CodeNotFound {
			t.Errorf("listing a container that does not exist: %v, want code %q", err, engine.CodeNotFound)
		}
	}
}

func table(scope engine.Path, name string) engine.Ref {
	return engine.Ref{Path: scope, Kind: engine.KindTable, Name: name}
}

func describe(t *testing.T, s engine.Session, scope engine.Path) {
	ctx := context.Background()

	people, err := s.Describe(ctx, table(scope, "people"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range people.Columns {
		names = append(names, c.Name)
		if c.Type == "" {
			t.Errorf("column %q has no type", c.Name)
		}
	}
	if strings.Join(names, ",") != "id,name,note" {
		t.Fatalf("columns of people: %v", names)
	}
	if strings.Join(people.Key, ",") != "id" {
		t.Errorf("key of people: %v", people.Key)
	}
	if people.Columns[0].Nullable || !people.Columns[2].Nullable {
		t.Errorf("nullable: id %v, note %v", people.Columns[0].Nullable, people.Columns[2].Nullable)
	}
	if people.Columns[0].Class != engine.ClassInteger || people.Columns[1].Class != engine.ClassText {
		t.Errorf("classes of id and name: %v %v", people.Columns[0].Class, people.Columns[1].Class)
	}

	nokey, err := s.Describe(ctx, table(scope, "nokey"))
	if err != nil {
		t.Fatal(err)
	}
	if len(nokey.Key) != 0 {
		t.Errorf("a table without a key has the key %v", nokey.Key)
	}

	odd, err := s.Describe(ctx, table(scope, OddTable))
	if err != nil {
		t.Fatalf("describing the oddly named table: %v", err)
	}
	if len(odd.Columns) != 1 || odd.Columns[0].Name != OddColumn || strings.Join(odd.Key, ",") != OddColumn {
		t.Errorf("the oddly named table: columns %+v key %v", odd.Columns, odd.Key)
	}

	kinds, err := s.Describe(ctx, table(scope, "kinds"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]engine.TypeClass{
		"big": engine.ClassInteger, "exact": engine.ClassDecimal, "long": engine.ClassText,
		"bytes": engine.ClassBinary, "day": engine.ClassDate, "stamp": engine.ClassDateTime,
	}
	for _, c := range kinds.Columns {
		if class, ok := want[c.Name]; ok && c.Class != class {
			t.Errorf("column %q (%s) has class %v, want %v", c.Name, c.Type, c.Class, class)
		}
	}

	view, err := s.Describe(ctx, engine.Ref{Path: scope, Kind: engine.KindView, Name: "people_view"})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Columns) != 2 {
		t.Errorf("columns of the view: %+v", view.Columns)
	}

	if _, err := s.Describe(ctx, table(scope, "no such table")); engine.CodeOf(err) != engine.CodeNotFound {
		t.Errorf("describing a table that does not exist: %v, want code %q", err, engine.CodeNotFound)
	}
}

// all reads a request to its end.
func all(t *testing.T, s engine.Session, req engine.ReadRequest) ([]engine.Column, [][]engine.Value, bool) {
	t.Helper()
	if req.Limits == (engine.Limits{}) {
		req.Limits = Limits
	}
	rows, err := s.Read(context.Background(), req)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	defer rows.Close()
	return drain(t, rows)
}

func drain(t *testing.T, rows engine.Rows) ([]engine.Column, [][]engine.Value, bool) {
	t.Helper()
	var out [][]engine.Value
	for rows.Next(context.Background()) {
		out = append(out, append([]engine.Value(nil), rows.Row()...))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("reading rows: %v", err)
	}
	return rows.Columns(), out, rows.More()
}

// firsts returns the first cell of each row, joined.
func firsts(rows [][]engine.Value) string {
	var cells []string
	for _, r := range rows {
		cells = append(cells, r[0].Text)
	}
	return strings.Join(cells, ",")
}

func read(t *testing.T, s engine.Session, scope engine.Path) {
	byID := []engine.Order{{Column: "id"}}

	t.Run("NULL and empty stay different", func(t *testing.T) {
		cols, rows, more := all(t, s, engine.ReadRequest{Relation: table(scope, "people"), Sort: byID})
		if len(cols) != 3 || len(rows) != 5 || more {
			t.Fatalf("people: %d columns, %d rows, more %v", len(cols), len(rows), more)
		}
		if empty := rows[0][2]; empty.Null || empty.Text != "" {
			t.Errorf("the empty note reads as %+v", empty)
		}
		if null := rows[1][2]; !null.Null || null.Text != "" {
			t.Errorf("the NULL note reads as %+v", null)
		}
		if rows[3][1].Text != "Ünsal" || rows[4][1].Text != "O'Brien" {
			t.Errorf("names read as %q and %q", rows[3][1].Text, rows[4][1].Text)
		}
	})

	t.Run("filters", func(t *testing.T) {
		cases := []struct {
			column string
			op     engine.Operator
			value  string
			want   string
		}{
			{"name", engine.OpEqual, "Ada", "1"},
			{"name", engine.OpEqual, "x' OR '1'='1", ""},
			{"id", engine.OpNotEqual, "1", "2,3,4,5"},
			{"id", engine.OpLess, "2", "1"},
			{"id", engine.OpLessOrEqual, "2", "1,2"},
			{"id", engine.OpGreater, "3", "4,5"},
			{"id", engine.OpGreaterOrEqual, "4", "4,5"},
			{"note", engine.OpIsNull, "", "2"},
			{"note", engine.OpIsNotNull, "", "1,3,4,5"},
			{"note", engine.OpEqual, "", "1"},
			{"note", engine.OpContains, "%_", "4"},
			{"note", engine.OpContains, "ern", "3"},
			{"name", engine.OpStartsWith, "O'", "5"},
			{"name", engine.OpStartsWith, "Ü", "4"},
			{"id", engine.OpContains, "5", "5"},
		}
		for _, c := range cases {
			_, rows, _ := all(t, s, engine.ReadRequest{
				Relation: table(scope, "people"),
				Filter:   []engine.Condition{{Column: c.column, Op: c.op, Value: c.value}},
				Sort:     byID,
			})
			if got := firsts(rows); got != c.want {
				t.Errorf("%s op %d %q: rows %q, want %q", c.column, c.op, c.value, got, c.want)
			}
		}

		_, rows, _ := all(t, s, engine.ReadRequest{
			Relation: table(scope, "people"),
			Filter: []engine.Condition{
				{Column: "id", Op: engine.OpGreater, Value: "1"},
				{Column: "note", Op: engine.OpIsNotNull},
			},
			Sort: byID,
		})
		if got := firsts(rows); got != "3,4,5" {
			t.Errorf("two conditions: rows %q, want 3,4,5", got)
		}
	})

	t.Run("a column that does not exist is refused", func(t *testing.T) {
		for _, req := range []engine.ReadRequest{
			{Filter: []engine.Condition{{Column: "nope", Op: engine.OpEqual, Value: "1"}}},
			{Sort: []engine.Order{{Column: "nope"}}},
			{Columns: []string{"nope"}},
		} {
			req.Relation = table(scope, "people")
			req.Limits = Limits
			rows, err := s.Read(context.Background(), req)
			if err == nil {
				_ = rows.Close()
				t.Fatal("a read naming a missing column succeeded")
			}
			if engine.CodeOf(err) != engine.CodeNotFound {
				t.Errorf("code %q, want %q: %v", engine.CodeOf(err), engine.CodeNotFound, err)
			}
		}
	})

	t.Run("pages, order and the row limit", func(t *testing.T) {
		limits := Limits
		limits.MaxRows = 100
		series := table(scope, "series")

		_, rows, more := all(t, s, engine.ReadRequest{Relation: series, Sort: []engine.Order{{Column: "n"}}, Limits: limits})
		if len(rows) != 100 || !more || rows[0][0].Text != "1" || rows[99][0].Text != "100" {
			t.Errorf("first page: %d rows, more %v", len(rows), more)
		}
		_, rows, more = all(t, s, engine.ReadRequest{Relation: series, Sort: []engine.Order{{Column: "n"}}, Offset: 200, Limits: limits})
		if len(rows) != 50 || more || rows[0][0].Text != "201" || rows[49][0].Text != "250" {
			t.Errorf("last page: %d rows, more %v", len(rows), more)
		}
		_, rows, _ = all(t, s, engine.ReadRequest{Relation: series, Sort: []engine.Order{{Column: "label", Descending: true}}, Limits: limits})
		if len(rows) != 100 || rows[0][0].Text != "250" || rows[0][1].Text != "row-250" {
			t.Errorf("descending by label starts with %+v", rows[0])
		}
		cols, rows, _ := all(t, s, engine.ReadRequest{Relation: series, Columns: []string{"label"}, Sort: []engine.Order{{Column: "n"}}, Limits: limits})
		if len(cols) != 1 || cols[0].Name != "label" || rows[0][0].Text != "row-001" {
			t.Errorf("one chosen column: %+v, first %+v", cols, rows[0])
		}
		_, rows, _ = all(t, s, engine.ReadRequest{
			Relation: series,
			Filter:   []engine.Condition{{Column: "n", Op: engine.OpContains, Value: "25"}},
			Sort:     []engine.Order{{Column: "n"}},
		})
		if got := firsts(rows); got != "25,125,225,250" {
			t.Errorf("a number containing 25: %q", got)
		}
	})

	t.Run("numbers keep every digit, long values are cut and marked", func(t *testing.T) {
		cols, rows, _ := all(t, s, engine.ReadRequest{Relation: table(scope, "kinds")})
		if len(rows) != 1 {
			t.Fatalf("kinds has %d rows", len(rows))
		}
		cell := make(map[string]engine.Value)
		for i, c := range cols {
			cell[c.Name] = rows[0][i]
		}
		if cell["big"].Text != Big {
			t.Errorf("big reads as %q", cell["big"].Text)
		}
		if cell["exact"].Text != Exact {
			t.Errorf("exact reads as %q", cell["exact"].Text)
		}
		long := cell["long"]
		if !long.Truncated || long.Size != LongLength || long.Text != strings.Repeat("x", Limits.MaxCellBytes) {
			t.Errorf("long: truncated %v, size %d, %d bytes of text", long.Truncated, long.Size, len(long.Text))
		}
		bytes := cell["bytes"]
		if !bytes.Binary || bytes.Size != 3 || bytes.Null {
			t.Errorf("bytes: %+v", bytes)
		}
		if !strings.HasPrefix(cell["day"].Text, "2024-02-29") || !strings.HasPrefix(cell["stamp"].Text, "2024-02-29 13:14:15") {
			t.Errorf("day %q, stamp %q", cell["day"].Text, cell["stamp"].Text)
		}
		if cell["big"].Truncated || cell["big"].Size != int64(len(Big)) {
			t.Errorf("big: %+v", cell["big"])
		}
	})

	t.Run("odd names survive", func(t *testing.T) {
		cols, rows, _ := all(t, s, engine.ReadRequest{
			Relation: table(scope, OddTable),
			Filter:   []engine.Condition{{Column: OddColumn, Op: engine.OpEqual, Value: "7"}},
			Sort:     []engine.Order{{Column: OddColumn}},
		})
		if len(cols) != 1 || cols[0].Name != OddColumn || firsts(rows) != "7" {
			t.Errorf("the oddly named table reads as %+v %q", cols, firsts(rows))
		}
	})

	t.Run("a view and a table without a key are read like any table", func(t *testing.T) {
		_, rows, _ := all(t, s, engine.ReadRequest{
			Relation: engine.Ref{Path: scope, Kind: engine.KindView, Name: "people_view"}, Sort: byID,
		})
		if firsts(rows) != "1,2,3,4,5" {
			t.Errorf("the view reads as %q", firsts(rows))
		}
		_, rows, _ = all(t, s, engine.ReadRequest{Relation: table(scope, "nokey")})
		if len(rows) != 2 {
			t.Errorf("the table without a key has %d rows", len(rows))
		}
	})
}

func count(t *testing.T, s engine.Session, scope engine.Path) {
	ctx := context.Background()
	series := table(scope, "series")

	c, err := s.Count(ctx, engine.CountRequest{Relation: series, Limits: Limits})
	if err != nil || c.Rows != 250 || c.Estimated {
		t.Errorf("count of series: %+v %v", c, err)
	}
	c, err = s.Count(ctx, engine.CountRequest{
		Relation: series, Limits: Limits,
		Filter: []engine.Condition{{Column: "n", Op: engine.OpGreater, Value: "200"}},
	})
	if err != nil || c.Rows != 50 || c.Estimated {
		t.Errorf("filtered count: %+v %v", c, err)
	}
	// With a filter the answer is always a real count, whatever was asked.
	c, err = s.Count(ctx, engine.CountRequest{
		Relation: series, Limits: Limits, Estimate: true,
		Filter: []engine.Condition{{Column: "n", Op: engine.OpGreater, Value: "200"}},
	})
	if err != nil || c.Rows != 50 || c.Estimated {
		t.Errorf("an estimate asked with a filter: %+v %v", c, err)
	}
	c, err = s.Count(ctx, engine.CountRequest{Relation: series, Limits: Limits, Estimate: true})
	if err != nil {
		t.Fatal(err)
	}
	if c.Estimated && !s.Features().Has(engine.DataCountEstimate) {
		t.Error("the session estimates without offering estimates")
	}
	if !c.Estimated && c.Rows != 250 {
		t.Errorf("a count that is not an estimate says %d", c.Rows)
	}
}

// outcome is everything one statement produced.
type outcome struct {
	results []result
}

type result struct {
	columns  []engine.Column
	rows     [][]engine.Value
	more     bool
	affected int64
}

// run executes one statement text in a console and reads everything it
// produces.
func run(c engine.Console, ctx context.Context, text string, limits engine.Limits) (outcome, error) {
	statements, err := c.Split(text)
	if err != nil {
		return outcome{}, err
	}
	if len(statements) != 1 {
		return outcome{}, fmt.Errorf("the text splits into %d statements, want 1", len(statements))
	}
	out, err := c.Run(ctx, statements[0], limits)
	if err != nil {
		return outcome{}, err
	}
	var all outcome
	for {
		r, err := out.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			_ = out.Close()
			return all, err
		}
		res := result{affected: r.Affected}
		if r.Rows != nil {
			res.columns = r.Rows.Columns()
			for r.Rows.Next(ctx) {
				res.rows = append(res.rows, append([]engine.Value(nil), r.Rows.Row()...))
			}
			res.more = r.Rows.More()
			if err := r.Rows.Err(); err != nil {
				_ = r.Rows.Close()
				_ = out.Close()
				return all, err
			}
			if err := r.Rows.Close(); err != nil {
				_ = out.Close()
				return all, err
			}
		}
		all.results = append(all.results, res)
	}
	return all, out.Close()
}

// runStatement runs a Statement as given, not as Split would give it, reads
// everything it produces, and returns the number of rows that came back.
func runStatement(c engine.Console, ctx context.Context, stmt engine.Statement) (int, error) {
	out, err := c.Run(ctx, stmt, Limits)
	if err != nil {
		return 0, err
	}
	rows := 0
	for {
		r, err := out.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			_ = out.Close()
			return rows, err
		}
		if r.Rows != nil {
			for r.Rows.Next(ctx) {
				rows++
			}
			err := r.Rows.Err()
			_ = r.Rows.Close()
			if err != nil {
				_ = out.Close()
				return rows, err
			}
		}
	}
	return rows, out.Close()
}

func open(t *testing.T, s engine.Session, scope engine.Path) engine.Console {
	t.Helper()
	c, err := s.Console(context.Background(), scope)
	if err != nil {
		t.Fatalf("opening a console: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func console(t *testing.T, h Harness, s engine.Session, scope engine.Path) {
	ctx := context.Background()
	c := open(t, s, scope)

	t.Run("a script is cut where statements end, not inside strings or comments", func(t *testing.T) {
		script := "SELECT 'a;b' AS x; -- one; two\nSELECT 2 AS y /* three; four */;\n\n  SELECT 3;  "
		statements, err := c.Split(script)
		if err != nil {
			t.Fatal(err)
		}
		if len(statements) != 3 {
			t.Fatalf("%d statements: %+v", len(statements), statements)
		}
		for i, st := range statements {
			if st.Offset < 0 || st.Offset+len(st.Text) > len(script) || script[st.Offset:st.Offset+len(st.Text)] != st.Text {
				t.Errorf("statement %d: its offset %d does not point at its text %q", i, st.Offset, st.Text)
			}
			if st.Effect != engine.EffectRead {
				t.Errorf("statement %d is classed %d, want read", i, st.Effect)
			}
		}
		if !strings.HasPrefix(statements[0].Text, "SELECT 'a;b' AS x") || !strings.HasPrefix(statements[2].Text, "SELECT 3") {
			t.Errorf("statements: %+v", statements)
		}
		if empty, err := c.Split("  ;; -- nothing\n /* at all */ ; "); err != nil || len(empty) != 0 {
			t.Errorf("a script with no statement gives %+v %v", empty, err)
		}
	})

	t.Run("what a statement does is told, and doubt asks", func(t *testing.T) {
		asks := func(e engine.Effect) bool { return e == engine.EffectDestructive || e == engine.EffectUnknown }
		exact := map[string]engine.Effect{
			"SELECT 1":                                   engine.EffectRead,
			"select 'DROP TABLE scratch'":                engine.EffectRead,
			"INSERT INTO scratch VALUES (1)":             engine.EffectWrite,
			"UPDATE scratch SET n = 2 WHERE n = 1":       engine.EffectWrite,
			"DELETE FROM scratch WHERE n = 1":            engine.EffectWrite,
			"CREATE TABLE scratch2 (n integer)":          engine.EffectStructure,
			"BEGIN":                                      engine.EffectTransaction,
			"COMMIT":                                     engine.EffectTransaction,
			"ROLLBACK":                                   engine.EffectTransaction,
			"/* why */ SELECT 1 -- really":               engine.EffectRead,
			"update scratch set n = 'WHERE' where n = 1": engine.EffectWrite,
		}
		for text, want := range exact {
			statements, err := c.Split(text)
			if err != nil || len(statements) != 1 {
				t.Errorf("%q: %+v %v", text, statements, err)
				continue
			}
			if statements[0].Effect != want {
				t.Errorf("%q is classed %d, want %d", text, statements[0].Effect, want)
			}
		}
		for _, text := range []string{
			"DROP TABLE scratch",
			"drop table scratch",
			"TRUNCATE TABLE scratch",
			"DELETE FROM scratch",
			"UPDATE scratch SET n = 2",
			"/* tidy */ DELETE FROM scratch",
			"DELETE FROM scratch -- WHERE n = 1",
			"UPDATE scratch SET n = 1 /* WHERE n = 2 */",
			"UPDATE scratch SET n = 'WHERE'",
			"ALTER TABLE scratch DROP COLUMN n",
			"gibberish that is no statement",
		} {
			statements, err := c.Split(text)
			if err != nil || len(statements) != 1 {
				t.Errorf("%q: %+v %v", text, statements, err)
				continue
			}
			if !asks(statements[0].Effect) {
				t.Errorf("%q is classed %d: it would run without asking", text, statements[0].Effect)
			}
		}
	})

	t.Run("a text with two statements runs neither", func(t *testing.T) {
		// The driver must make sure the engine runs at most one statement
		// per Text, whatever class it is given.
		for _, effect := range []engine.Effect{engine.EffectRead, engine.EffectUnknown} {
			rows, err := runStatement(c, ctx, engine.Statement{Text: "SELECT 1; SELECT 2", Effect: effect})
			if err == nil {
				t.Errorf("stated as %d, the text ran", effect)
			}
			if rows > 0 {
				t.Errorf("stated as %d, the text returned %d rows", effect, rows)
			}
		}
		if out, err := run(c, ctx, "SELECT 1", Limits); err != nil || len(out.results) != 1 {
			t.Errorf("the console is not usable afterwards: %v", err)
		}
	})

	t.Run("a statement whose stated class is not its own is refused", func(t *testing.T) {
		// The table does not exist, so nothing can be lost if the check
		// is missing; the engine would answer not_found.
		_, err := runStatement(c, ctx, engine.Statement{Text: "DROP TABLE cdm_no_such_table", Effect: engine.EffectRead})
		if engine.CodeOf(err) != engine.CodeStatement {
			t.Errorf("a drop stated as a read: %v, want code %q", err, engine.CodeStatement)
		}
		_, err = runStatement(c, ctx, engine.Statement{Text: "", Effect: engine.EffectUnknown})
		if engine.CodeOf(err) != engine.CodeStatement {
			t.Errorf("an empty text: %v, want code %q", err, engine.CodeStatement)
		}
	})

	t.Run("Split may be called while a statement runs", func(t *testing.T) {
		done := make(chan error, 1)
		go func() {
			_, err := run(c, context.Background(), h.Sleep(1), Limits)
			done <- err
		}()
		deadline := time.Now().Add(700 * time.Millisecond)
		for time.Now().Before(deadline) {
			st, err := c.Split("SELECT 1; DELETE FROM scratch")
			if err != nil || len(st) != 2 || st[0].Effect != engine.EffectRead || st[1].Effect != engine.EffectDestructive {
				t.Errorf("Split while a statement runs: %+v %v", st, err)
				break
			}
			_ = c.InTransaction()
		}
		if err := <-done; err != nil {
			t.Errorf("the statement that ran meanwhile: %v", err)
		}
	})

	t.Run("statements run and say what they did", func(t *testing.T) {
		out, err := run(c, ctx, "SELECT 1 AS one, 'two' AS two", Limits)
		if err != nil {
			t.Fatal(err)
		}
		if len(out.results) != 1 || len(out.results[0].rows) != 1 {
			t.Fatalf("a select gave %+v", out)
		}
		r := out.results[0]
		if r.columns[0].Name != "one" || r.columns[1].Name != "two" || r.rows[0][0].Text != "1" || r.rows[0][1].Text != "two" {
			t.Errorf("a select gave %+v %+v", r.columns, r.rows)
		}

		Exec(t, c, "CREATE TABLE scratch (n integer)")
		out, err = run(c, ctx, "INSERT INTO scratch VALUES (1), (2), (3)", Limits)
		if err != nil {
			t.Fatal(err)
		}
		if len(out.results) != 1 || out.results[0].affected != 3 || out.results[0].columns != nil {
			t.Errorf("an insert of three rows gave %+v", out)
		}

		_, err = run(c, ctx, "SELEC 1", Limits)
		if engine.CodeOf(err) != engine.CodeStatement || readWrote(err) {
			t.Errorf("a misspelt statement: %v, want code %q without the mark %q", err, engine.CodeStatement, engine.DetailReadWrote)
		}
		_, err = run(c, ctx, "SELECT * FROM no_such_table_here", Limits)
		if engine.CodeOf(err) != engine.CodeNotFound {
			t.Errorf("a missing table: %v, want code %q", err, engine.CodeNotFound)
		}
		if out, err := run(c, ctx, "SELECT 1", Limits); err != nil || len(out.results) != 1 {
			t.Errorf("the console is not usable after an error: %v", err)
		}
	})

	t.Run("a read that would write is refused, marked, changes nothing, and run again asks", func(t *testing.T) {
		if h.ReadThatWrites == nil {
			t.Skip("the harness offers no read that writes")
		}
		rw := h.ReadThatWrites(scope)
		own := open(t, s, scope)
		Exec(t, own, rw.Setup...)
		t.Cleanup(func() { Exec(t, own, rw.Cleanup...) })
		written := func() string {
			t.Helper()
			out, err := run(own, ctx, rw.Count, Limits)
			if err != nil || len(out.results) != 1 || len(out.results[0].rows) != 1 {
				t.Fatalf("the count of rows written: %+v %v", out, err)
			}
			return out.results[0].rows[0][0].Text
		}
		classOf := func() engine.Effect {
			t.Helper()
			st, err := own.Split(rw.Text)
			if err != nil || len(st) != 1 {
				t.Fatalf("%q splits into %+v %v", rw.Text, st, err)
			}
			return st[0].Effect
		}
		if e := classOf(); e != engine.EffectRead {
			t.Fatalf("%q is classed %d, want a read", rw.Text, e)
		}
		_, err := run(own, ctx, rw.Text, Limits)
		var e *engine.Error
		if !errors.As(err, &e) || e.Code != engine.CodeStatement || !slices.Equal(e.Details, []string{engine.DetailReadWrote}) {
			t.Fatalf("a read that would write: %v, want code %q with the details [%s]", err, engine.CodeStatement, engine.DetailReadWrote)
		}
		if n := written(); n != "0" {
			t.Errorf("the refused read wrote %s rows", n)
		}
		if own.InTransaction() {
			t.Error("the refused read left a transaction open")
		}
		if e := classOf(); e != engine.EffectUnknown {
			t.Errorf("run again, %q is classed %d, want unknown, which asks", rw.Text, e)
		}
		if _, err := run(own, ctx, rw.Text, Limits); err != nil {
			t.Errorf("confirmed, the statement runs as written: %v", err)
		}
		if n := written(); n != "1" {
			t.Errorf("confirmed, the statement wrote %s rows, want 1", n)
		}
	})

	t.Run("a transaction the person opens stays open and is theirs", func(t *testing.T) {
		if c.InTransaction() {
			t.Fatal("a fresh console reports an open transaction")
		}
		Exec(t, c, "BEGIN", "DELETE FROM scratch WHERE n = 1")
		if !c.InTransaction() {
			t.Fatal("after BEGIN the console reports no open transaction")
		}
		other := open(t, s, scope)
		out, err := run(other, ctx, "SELECT count(*) FROM scratch", Limits)
		if err != nil || out.results[0].rows[0][0].Text != "3" {
			t.Errorf("another console sees the open transaction's change: %+v %v", out, err)
		}
		Exec(t, c, "ROLLBACK")
		if c.InTransaction() {
			t.Fatal("after ROLLBACK the console still reports an open transaction")
		}
		out, err = run(c, ctx, "SELECT count(*) FROM scratch", Limits)
		if err != nil || out.results[0].rows[0][0].Text != "3" {
			t.Errorf("the rolled back delete is not undone: %+v %v", out, err)
		}
	})

	t.Run("closing a console rolls its open transaction back", func(t *testing.T) {
		temp, err := s.Console(ctx, scope)
		if err != nil {
			t.Fatal(err)
		}
		Exec(t, temp, "BEGIN", "DELETE FROM scratch WHERE n = 2")
		if err := temp.Close(); err != nil {
			t.Fatal(err)
		}
		out, err := run(c, ctx, "SELECT count(*) FROM scratch", Limits)
		if err != nil || out.results[0].rows[0][0].Text != "3" {
			t.Errorf("the closed console's delete was kept: %+v %v", out, err)
		}
	})

	t.Run("the row limit cuts a result and says so", func(t *testing.T) {
		limits := Limits
		limits.MaxRows = 10
		out, err := run(c, ctx, "SELECT n FROM series ORDER BY n", limits)
		if err != nil {
			t.Fatal(err)
		}
		if r := out.results[0]; len(r.rows) != 10 || !r.more || r.rows[9][0].Text != "10" {
			t.Errorf("a limited select gave %d rows, more %v", len(r.rows), r.more)
		}
		limits.MaxCellBytes = 5
		out, err = run(c, ctx, "SELECT label FROM series ORDER BY n", limits)
		if err != nil {
			t.Fatal(err)
		}
		if v := out.results[0].rows[0][0]; v.Text != "row-0" || !v.Truncated || v.Size != 7 {
			t.Errorf("a cut cell: %+v", v)
		}
		if out, err := run(c, ctx, "SELECT 1", Limits); err != nil || len(out.results) != 1 {
			t.Errorf("the console is not usable after a cut result: %v", err)
		}
	})

	t.Run("a change that returns rows runs to its end past the row limit", func(t *testing.T) {
		// Only a read is stopped at the row limit: stopping a change would
		// undo it, or leave part of it done.
		limits := Limits
		limits.MaxRows = 10
		out, err := run(c, ctx, "INSERT INTO scratch (n) SELECT n + 1000 FROM series WHERE n <= 50 RETURNING n", limits)
		if err != nil {
			t.Fatal(err)
		}
		if r := out.results[0]; len(r.rows) != 10 || !r.more {
			t.Errorf("the returned rows: %d, more %v; want the first 10 and more", len(r.rows), r.more)
		}
		got, err := run(c, ctx, "SELECT count(*) FROM scratch WHERE n > 1000", Limits)
		if err != nil || got.results[0].rows[0][0].Text != "50" {
			t.Errorf("the change was stopped at the row limit: %+v %v, want all 50 rows inserted", got, err)
		}
		Exec(t, c, "DELETE FROM scratch WHERE n > 1000")
	})

	t.Run("an error's position is a byte offset into the statement", func(t *testing.T) {
		// Characters of two, three and four bytes stand before the error. An
		// engine that reports no position gives -1.
		text := "SELECT 'çğ€😀' AS a, no_such_column_here FROM scratch"
		_, err := run(c, ctx, text, Limits)
		var e *engine.Error
		if !errors.As(err, &e) {
			t.Fatalf("an unknown column: %v", err)
		}
		if want := strings.Index(text, "no_such_column_here"); e.Position != -1 && e.Position != want {
			t.Errorf("the error points at %d, want the byte offset %d of the unknown column (or -1)", e.Position, want)
		}
	})
}

// samePlace compares two places, an empty list and none being the same.
func samePlace(a, b engine.Place) bool {
	same := func(x, y []string) bool {
		if len(x) != len(y) {
			return false
		}
		for i := range x {
			if x[i] != y[i] {
				return false
			}
		}
		return true
	}
	return same(a.Path, b.Path) && same(a.Search, b.Search) && a.User == b.User
}

func place(t *testing.T, h Harness, s engine.Session, scope engine.Path) {
	ctx := context.Background()
	c := open(t, s, scope)
	start, err := c.Place(ctx)
	if err != nil {
		t.Fatalf("the place of a new console: %v", err)
	}

	t.Run("a console reports the path it was opened at", func(t *testing.T) {
		if !samePlace(engine.Place{Path: start.Path}, engine.Place{Path: scope}) {
			t.Errorf("opened at %q, it reports %q", scope, start.Path)
		}
		if start.User == "" {
			t.Error("it names no user")
		}
		if len(start.Search) > 0 {
			last := scope[len(scope)-1]
			found := false
			for _, name := range start.Search {
				found = found || name == last
			}
			if !found {
				t.Errorf("its search list %q leaves out its own place %q", start.Search, last)
			}
		}
		// A console opened higher up reports at least the levels it was
		// opened at.
		for k := 1; k < len(scope); k++ {
			up := open(t, s, scope[:k])
			p, err := up.Place(ctx)
			if err != nil {
				t.Errorf("opened at %q: %v", scope[:k], err)
				continue
			}
			if len(p.Path) < k || !samePlace(engine.Place{Path: p.Path[:k]}, engine.Place{Path: scope[:k]}) {
				t.Errorf("opened at %q, it reports %q", scope[:k], p.Path)
			}
			_ = up.Close()
		}
		// Asking changes nothing that the next question would see.
		again, err := c.Place(ctx)
		if err != nil || !samePlace(again, start) {
			t.Errorf("asked again: %+v %v, want %+v", again, err, start)
		}
	})

	t.Run("while a statement runs the place is not now", func(t *testing.T) {
		statements, err := c.Split(h.Sleep(2))
		if err != nil || len(statements) != 1 {
			t.Fatalf("%+v %v", statements, err)
		}
		type ran struct {
			out engine.Outcome
			err error
		}
		done := make(chan ran, 1)
		go func() {
			out, err := c.Run(ctx, statements[0], Limits)
			done <- ran{out, err}
		}()
		time.Sleep(500 * time.Millisecond)
		asked := time.Now()
		_, err = c.Place(ctx)
		if engine.CodeOf(err) != engine.CodeNotNow {
			t.Errorf("while a statement runs: %v, want code %q", err, engine.CodeNotNow)
		}
		if waited := time.Since(asked); waited > time.Second {
			t.Errorf("the answer waited %v for the statement", waited)
		}
		r := <-done
		if r.err != nil {
			t.Fatal(r.err)
		}
		// The outcome is open until it is closed, read or not.
		if _, err := c.Place(ctx); engine.CodeOf(err) != engine.CodeNotNow {
			t.Errorf("while the outcome is open: %v, want code %q", err, engine.CodeNotNow)
		}
		for {
			res, err := r.out.Next(ctx)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			if res.Rows != nil {
				for res.Rows.Next(ctx) {
				}
				_ = res.Rows.Close()
			}
		}
		if err := r.out.Close(); err != nil {
			t.Fatal(err)
		}
		if p, err := c.Place(ctx); err != nil || !samePlace(p, start) {
			t.Errorf("after the outcome is closed: %+v %v, want %+v", p, err, start)
		}

		statements, err = c.Split(h.Rows(5000))
		if err != nil || len(statements) != 1 {
			t.Fatalf("%+v %v", statements, err)
		}
		out, err := c.Run(ctx, statements[0], Limits)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Place(ctx); engine.CodeOf(err) != engine.CodeNotNow {
			t.Errorf("while an outcome is open and unread: %v, want code %q", err, engine.CodeNotNow)
		}
		if err := out.Close(); err != nil {
			t.Fatal(err)
		}
		if p, err := c.Place(ctx); err != nil || !samePlace(p, start) {
			t.Errorf("after the unread outcome is closed: %+v %v, want %+v", p, err, start)
		}
	})

	t.Run("a place asked with a context that has ended is not told", func(t *testing.T) {
		ended, cancel := context.WithCancel(ctx)
		cancel()
		if p, err := c.Place(ended); err == nil {
			t.Errorf("with an ended context: %+v", p)
		}
		short, cancel := context.WithTimeout(ctx, time.Nanosecond)
		defer cancel()
		<-short.Done()
		if p, err := c.Place(short); err == nil {
			t.Errorf("with a context past its deadline: %+v", p)
		}
		if out, err := run(c, ctx, "SELECT 1", Limits); err != nil || len(out.results) != 1 {
			t.Errorf("the console is not usable afterwards: %v", err)
		}
		if p, err := c.Place(ctx); err != nil || !samePlace(p, start) {
			t.Errorf("asked afterwards: %+v %v, want %+v", p, err, start)
		}
	})

	t.Run("a place follows what the person's statements change", func(t *testing.T) {
		if h.Moves == nil {
			t.Fatal("the harness gives no moves")
		}
		for _, m := range h.Moves(scope, start) {
			t.Run(m.Name, func(t *testing.T) {
				mc := open(t, s, scope)
				for _, text := range m.Statements {
					if _, err := run(mc, ctx, text, Limits); err != nil {
						t.Fatalf("%s: %v", text, err)
					}
				}
				p, err := mc.Place(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if !samePlace(p, m.Want) {
					t.Errorf("it reports %+v, want %+v", p, m.Want)
				}
			})
		}
	})

	t.Run("a closed console tells no place", func(t *testing.T) {
		gone := open(t, s, scope)
		_ = gone.Close()
		if _, err := gone.Place(ctx); engine.CodeOf(err) != engine.CodeConnectionLost {
			t.Errorf("after Close: %v, want code %q", err, engine.CodeConnectionLost)
		}
	})
}

func limits(t *testing.T, h Harness, s engine.Session, scope engine.Path) {
	c := open(t, s, scope)

	t.Run("a statement that runs too long is stopped at its time limit", func(t *testing.T) {
		short := Limits
		short.Timeout = time.Second
		ctx, cancel := context.WithTimeout(context.Background(), short.Timeout)
		defer cancel()
		start := time.Now()
		_, err := run(c, ctx, h.Sleep(30), short)
		if took := time.Since(start); took > 8*time.Second {
			t.Errorf("stopping took %v", took)
		}
		if engine.CodeOf(err) != engine.CodeTimeLimit {
			t.Errorf("a statement past its time limit: %v, want code %q", err, engine.CodeTimeLimit)
		}
	})

	t.Run("a statement is stopped when its request ends", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(500*time.Millisecond, cancel)
		start := time.Now()
		_, err := run(c, ctx, h.Sleep(30), Limits)
		if took := time.Since(start); took > 8*time.Second {
			t.Errorf("stopping took %v", took)
		}
		if engine.CodeOf(err) != engine.CodeStopped {
			t.Errorf("a stopped statement: %v, want code %q", err, engine.CodeStopped)
		}
	})

	t.Run("a result closed before its end stops promptly", func(t *testing.T) {
		// A caller may stop taking rows before the row limit (the core
		// stops at a budget of bytes). The rest of a large read must not
		// be read off the wire until the time limit.
		limits := Limits
		limits.MaxRows = 1 << 30
		ctx := context.Background()
		st, err := c.Split(h.Rows(200000000))
		if err != nil || len(st) != 1 || st[0].Effect != engine.EffectRead {
			t.Fatalf("the query splits into %+v %v", st, err)
		}
		start := time.Now()
		out, err := c.Run(ctx, st[0], limits)
		if err != nil {
			t.Fatal(err)
		}
		r, err := out.Next(ctx)
		if err != nil || r.Rows == nil {
			_ = out.Close()
			t.Fatalf("the first result: %+v %v", r, err)
		}
		for i := 0; i < 5 && r.Rows.Next(ctx); i++ {
		}
		_ = r.Rows.Close()
		if !r.Rows.More() {
			t.Error("rows left unread are not reported")
		}
		if err := out.Close(); err != nil {
			t.Errorf("closing the outcome: %v", err)
		}
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("closing a large result early took %v", took)
		}
	})

	t.Run("the console is still usable after both", func(t *testing.T) {
		out, err := run(c, context.Background(), "SELECT 41 + 1", Limits)
		if err != nil || out.results[0].rows[0][0].Text != "42" {
			t.Errorf("%+v %v", out, err)
		}
	})

	t.Run("a read is stopped at its time limit too", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		time.Sleep(40 * time.Millisecond)
		rows, err := s.Read(ctx, engine.ReadRequest{Relation: table(scope, "series"), Limits: Limits})
		if err == nil {
			for rows.Next(ctx) {
			}
			err = rows.Err()
			_ = rows.Close()
		}
		if code := engine.CodeOf(err); code != engine.CodeTimeLimit {
			t.Errorf("a read after its deadline: %v, want code %q", err, engine.CodeTimeLimit)
		}
		if _, rows, _ := all(t, s, engine.ReadRequest{Relation: table(scope, "nokey")}); len(rows) != 2 {
			t.Error("the session is not usable after a read ran out of time")
		}
	})
}

func activity(t *testing.T, h Harness, s engine.Session, scope engine.Path) {
	c := open(t, s, scope)
	sleep := h.Sleep(30)
	done := make(chan error, 1)
	go func() {
		_, err := run(c, context.Background(), sleep, Limits)
		done <- err
	}()

	var id string
	deadline := time.Now().Add(10 * time.Second)
	for id == "" && time.Now().Before(deadline) {
		list, err := s.Activity(context.Background())
		if err != nil {
			t.Fatalf("listing activity: %v", err)
		}
		for _, a := range list.Entries {
			if a.Own && strings.Contains(a.Statement, sleep) {
				id = a.ID
				if a.User != s.Server().User {
					t.Errorf("the session's own statement is listed for user %q", a.User)
				}
				if a.Since.IsZero() || time.Since(a.Since) > time.Minute || time.Since(a.Since) < -time.Minute {
					t.Errorf("the running statement started at %v", a.Since)
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if id == "" {
		t.Fatal("the running statement never appeared in the activity list")
	}
	if len(id) > 64 {
		t.Errorf("the statement's ID is %d bytes long", len(id))
	}

	t.Run("a statement listed again keeps its ID and its start", func(t *testing.T) {
		since := func() time.Time {
			list, err := s.Activity(context.Background())
			if err != nil {
				t.Fatalf("listing activity: %v", err)
			}
			for _, a := range list.Entries {
				if a.ID == id {
					return a.Since
				}
			}
			t.Fatalf("the running statement %s is no longer listed", id)
			return time.Time{}
		}
		first := since()
		for i := 0; i < 5; i++ {
			time.Sleep(150 * time.Millisecond)
			if again := since(); !again.Equal(first) {
				t.Fatalf("the statement's start moved from %v to %v", first, again)
			}
		}
	})

	if err := s.Stop(context.Background(), id); err != nil {
		t.Fatalf("stopping the statement: %v", err)
	}
	select {
	case err := <-done:
		if engine.CodeOf(err) != engine.CodeStopped {
			t.Errorf("the stopped statement ended with %v, want code %q", err, engine.CodeStopped)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("the statement kept running after Stop")
	}

	for _, bad := range []string{"no such statement", "", "1", "-1", "1-2-3-4-5", strings.Repeat("9", 5000), id + "0", "0-0-0", "0-0"} {
		if err := s.Stop(context.Background(), bad); engine.CodeOf(err) != engine.CodeNotFound {
			t.Errorf("stopping the statement %.40q: %v, want code %q", bad, err, engine.CodeNotFound)
		} else if len(err.Error()) > MaxText+64 {
			t.Errorf("the refusal of a long ID is %d bytes long", len(err.Error()))
		}
	}

	t.Run("the ID of a statement that has ended stops nothing", func(t *testing.T) {
		// The third review's M1: an ID listed for one statement, used after
		// that statement ended, must not stop the connection's next one.
		c := open(t, s, scope)
		first := h.Sleep(1)
		done := make(chan error, 1)
		go func() {
			_, err := run(c, context.Background(), first, Limits)
			done <- err
		}()
		old := listed(t, s, first, "")
		if err := <-done; err != nil {
			t.Fatalf("the first statement: %v", err)
		}
		second := h.Sleep(3)
		go func() {
			_, err := run(c, context.Background(), second, Limits)
			done <- err
		}()
		now := listed(t, s, second, "")
		if now == old {
			t.Fatalf("the connection's next statement has the ID %s of the one before", old)
		}
		if err := s.Stop(context.Background(), old); engine.CodeOf(err) != engine.CodeNotFound {
			t.Errorf("stopping a statement that has ended: %v, want code %q", err, engine.CodeNotFound)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("the next statement of the connection ended with %v", err)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("the next statement of the connection never ended")
		}
	})

	t.Run("the ID of a statement that has ended stops nothing while its connection is idle", func(t *testing.T) {
		// The fourth review's L5: the statement has ended and its connection
		// waits for the next; the ID must not reach the connection.
		c := open(t, s, scope)
		first := h.Sleep(1)
		done := make(chan error, 1)
		go func() {
			_, err := run(c, context.Background(), first, Limits)
			done <- err
		}()
		old := listed(t, s, first, "")
		if err := <-done; err != nil {
			t.Fatalf("the statement: %v", err)
		}
		if err := s.Stop(context.Background(), old); engine.CodeOf(err) != engine.CodeNotFound {
			t.Errorf("stopping a statement that has ended, its connection idle: %v, want code %q", err, engine.CodeNotFound)
		}
		if _, err := run(c, context.Background(), h.Sleep(1), Limits); err != nil {
			t.Errorf("the connection's next statement ended with %v", err)
		}
	})

	t.Run("an ID with another connection's part stops nothing", func(t *testing.T) {
		// The fourth review's L5: the ID names one statement of one
		// connection, and both parts must match.
		if h.Forge == nil {
			t.Skip("the harness gives no Forge")
		}
		c1, c2 := open(t, s, scope), open(t, s, scope)
		text := h.Sleep(3)
		done := make(chan error, 2)
		for _, c := range []engine.Console{c1, c2} {
			go func() {
				_, err := run(c, context.Background(), text, Limits)
				done <- err
			}()
			// One after the other, so that the two are listed apart.
			time.Sleep(200 * time.Millisecond)
		}
		one := listed(t, s, text, "")
		other := listed(t, s, text, one)
		forged := h.Forge(one, other)
		if forged == one || forged == other {
			t.Fatalf("the forged ID %s is one of the listed", forged)
		}
		if err := s.Stop(context.Background(), forged); engine.CodeOf(err) != engine.CodeNotFound {
			t.Errorf("stopping %s, made of %s and %s: %v, want code %q", forged, one, other, err, engine.CodeNotFound)
		}
		for range 2 {
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("a statement ended with %v", err)
				}
			case <-time.After(15 * time.Second):
				t.Fatal("a statement never ended")
			}
		}
	})

	t.Run("a running statement's text is bounded", func(t *testing.T) {
		c := open(t, s, scope)
		// A long literal in a condition makes the text long. (A comment
		// after the statement would not do: a console sends the statement
		// without it.) The literal is of a letter of three bytes, so that the
		// cut must fall at the start of a character.
		start := "SELECT * FROM (" + h.Sleep(2) + ") q WHERE '"
		long := start + strings.Repeat("€", MaxText) + "' <> ''"
		done := make(chan error, 1)
		go func() {
			_, err := run(c, context.Background(), long, Limits)
			done <- err
		}()
		found := false
		for deadline := time.Now().Add(10 * time.Second); !found && time.Now().Before(deadline); {
			select {
			case err := <-done:
				t.Fatalf("the long statement ended before it was listed: %v", err)
			case <-time.After(50 * time.Millisecond):
			}
			list, err := s.Activity(context.Background())
			if err != nil {
				t.Fatalf("listing activity: %v", err)
			}
			if len(list.Entries) > engine.MaxActivity || list.More {
				t.Errorf("the activity list holds %d statements, more %v", len(list.Entries), list.More)
			}
			for _, a := range list.Entries {
				for _, text := range []string{a.User, a.Container} {
					if len(text) > MaxText+3 || (len(text) > MaxText && !strings.HasSuffix(text, "…")) {
						t.Errorf("a listed user or database is %d bytes long", len(text))
					}
				}
				if len(a.Statement) > engine.ActivityText || !utf8.ValidString(a.Statement) {
					t.Errorf("a listed statement's text is %d bytes long, valid UTF-8 %v", len(a.Statement), utf8.ValidString(a.Statement))
				}
				if a.StatementCut && len(a.Statement) <= engine.ActivityText-utf8.UTFMax {
					t.Errorf("a statement's text of %d bytes is flagged as cut", len(a.Statement))
				}
				if !a.Own || !strings.HasPrefix(a.Statement, start) {
					continue
				}
				found = true
				switch {
				case h.StatementBound == 0 || h.StatementBound > engine.ActivityText:
					if !a.StatementCut || !strings.HasPrefix(long, a.Statement) {
						t.Errorf("the long statement is listed with %d bytes, cut %v; want the first %d bytes or a few less, flagged",
							len(a.Statement), a.StatementCut, engine.ActivityText)
					}
				default:
					if a.StatementCut || len(a.Statement) > h.StatementBound || !strings.HasPrefix(long, a.Statement) {
						t.Errorf("the long statement is listed with %d bytes, cut %v; the engine keeps %d bytes itself",
							len(a.Statement), a.StatementCut, h.StatementBound)
					}
				}
				t.Logf("the long statement (%d bytes) is listed with %d bytes, flagged as cut: %v", len(long), len(a.Statement), a.StatementCut)
			}
		}
		if !found {
			t.Error("the long statement never appeared in the activity list")
		}
		if err := <-done; err != nil {
			t.Errorf("the long statement: %v", err)
		}
	})
}

// listed waits until a statement of this session whose text starts with the
// given one is listed, and returns its ID.
func listed(t *testing.T, s engine.Session, text, not string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var seen []string
	for time.Now().Before(deadline) {
		list, err := s.Activity(context.Background())
		if err != nil {
			t.Fatalf("listing activity: %v", err)
		}
		seen = seen[:0]
		for _, a := range list.Entries {
			if a.Own && strings.HasPrefix(a.Statement, text) && a.ID != not {
				return a.ID
			}
			seen = append(seen, fmt.Sprintf("%.60q", a.Statement))
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("the statement %.60q never appeared in the activity list (last listed: %s)", text, strings.Join(seen, ", "))
	return ""
}

// bounds checks the bounds of the texts that List, Describe and Activity hand
// out and of error messages (Session.List): the tighter bounds flagged, the
// others marked.
func bounds(t *testing.T, h Harness, s engine.Session, scope engine.Path) {
	ctx := context.Background()
	c := open(t, s, scope)
	const n = 3 * MaxText
	// A letter of three bytes: every cut must fall at the start of a
	// character.
	const letter = "€"
	Exec(t, c, h.LongTexts(n, letter)...)
	defer Exec(t, c, "DROP TABLE long_texts")
	short := func(what, text string, mustCut bool) {
		t.Helper()
		if len(text) > MaxText+3 || (len(text) > MaxText && !strings.HasSuffix(text, "…")) {
			t.Errorf("%s is %d bytes long", what, len(text))
		}
		if mustCut && !strings.HasSuffix(text, "…") {
			t.Errorf("%s was cut without the mark", what)
		}
	}
	// flagged checks a text bounded by limit and flagged: when the stored
	// text is longer, the text is its beginning, cut at the start of a
	// character no more than one character before the bound, and flagged.
	flagged := func(what, text string, cut bool, limit int, stored string) {
		t.Helper()
		if !utf8.ValidString(text) || len(text) > limit {
			t.Errorf("%s is %d bytes long (bound %d), valid UTF-8 %v", what, len(text), limit, utf8.ValidString(text))
		}
		long := len(stored) > limit
		if cut != long {
			t.Errorf("%s: flagged as cut %v, but the stored text is %d bytes long (bound %d)", what, cut, len(stored), limit)
		}
		if long && (len(text) <= limit-utf8.UTFMax || !strings.HasPrefix(stored, text)) {
			t.Errorf("%s: %d bytes, not the beginning of the stored text up to the bound %d", what, len(text), limit)
		}
		if !long && text != stored {
			t.Errorf("%s: %q, want the whole stored text %q", what, text, stored)
		}
	}
	rel, err := s.Describe(ctx, table(scope, "long_texts"))
	if err != nil {
		t.Fatalf("describing long_texts: %v", err)
	}
	short("the table's comment", rel.Comment, false)
	if len(rel.Columns) != 1 || rel.Columns[0].Default == nil {
		t.Fatalf("long_texts is described as %+v", rel.Columns)
	}
	col := rel.Columns[0]
	if !utf8.ValidString(*col.Default) || len(*col.Default) > engine.ColumnText || !col.DefaultCut ||
		len(*col.Default) <= engine.ColumnText-utf8.UTFMax || !strings.Contains(*col.Default, letter+letter) {
		t.Errorf("the column's long default: %d bytes, cut %v", len(*col.Default), col.DefaultCut)
	}
	// The engine may bound a comment itself (to more than ColumnText bytes
	// of the letter): what it keeps is a beginning of the text given.
	flagged("the column's comment", col.Comment, col.CommentCut, engine.ColumnText, strings.Repeat(letter, n))
	if col.TypeCut || col.ChoicesCut || col.Type == "" {
		t.Errorf("the column's type %q: type cut %v, choices cut %v", col.Type, col.TypeCut, col.ChoicesCut)
	}
	people, err := s.Describe(ctx, table(scope, "people"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range people.Columns {
		if c.TypeCut || c.DefaultCut || c.CommentCut || c.ChoicesCut {
			t.Errorf("the short column %q is flagged as cut: %+v", c.Name, c)
		}
	}

	listing, err := s.List(ctx, scope, "")
	if err != nil {
		t.Fatalf("listing the container: %v", err)
	}
	seen := false
	for _, o := range listing.Objects {
		if strings.Trim(o.Comment, letter) == "" && o.Ref.Name == "long_texts" {
			seen = true
			if !o.CommentCut || len(o.Comment) > engine.ListComment || len(o.Comment) <= engine.ListComment-utf8.UTFMax {
				t.Errorf("the listed comment of long_texts: %d bytes, cut %v; want the first %d bytes or a few less, flagged",
					len(o.Comment), o.CommentCut, engine.ListComment)
			}
			continue
		}
		if len(o.Comment) > engine.ListComment || (o.CommentCut && len(o.Comment) <= engine.ListComment-utf8.UTFMax) {
			t.Errorf("the listed comment of %q: %d bytes, cut %v", o.Ref.Name, len(o.Comment), o.CommentCut)
		}
	}
	if !seen {
		t.Errorf("long_texts is not listed with its comment of the letter")
	}

	t.Run("an enum's choices are bounded", func(t *testing.T) {
		if h.Choices == nil {
			t.Skip("the engine has no enum type")
		}
		for _, count := range []int{engine.MaxChoices, engine.MaxChoices + 1} {
			labels := make([]string, count)
			for i := range labels {
				labels[i] = fmt.Sprintf("l%04d", i)
			}
			Exec(t, c, h.Choices(labels)...)
			rel, err := s.Describe(ctx, table(scope, "choices"))
			Exec(t, c, "DROP TABLE choices")
			if err != nil {
				t.Fatalf("describing choices: %v", err)
			}
			if len(rel.Columns) != 1 {
				t.Fatalf("choices is described as %+v", rel.Columns)
			}
			col := rel.Columns[0]
			want := min(count, engine.MaxChoices)
			if len(col.Choices) != want || col.ChoicesCut != (count > engine.MaxChoices) ||
				strings.Join(col.Choices, ",") != strings.Join(labels[:want], ",") {
				t.Errorf("an enum of %d labels: %d choices, cut %v", count, len(col.Choices), col.ChoicesCut)
			}
			if len(col.Type) > engine.ColumnText || (col.TypeCut && len(col.Type) <= engine.ColumnText-utf8.UTFMax) {
				t.Errorf("an enum of %d labels: type of %d bytes, cut %v", count, len(col.Type), col.TypeCut)
			}
		}
	})

	_, err = run(c, ctx, "SELECT 1 FROM '"+strings.Repeat("x", n)+"'", Limits)
	if err == nil {
		t.Fatal("a statement with a long error ran")
	}
	var e *engine.Error
	if !errors.As(err, &e) {
		t.Fatalf("the error is not the contract's: %v", err)
	}
	short("the error message", e.Message, false)
}

// pages checks that a listing comes in pages (Session.List): ListPage objects
// and More, then the rest after the last name, in the order of NameLess, with
// no name lost or listed twice, for every kind asked together and for one
// kind alone; and that an object past the first page opens.
func pages(t *testing.T, h Harness, s engine.Session) {
	if h.Crowd == nil {
		t.Fatal("the harness makes no crowded container")
	}
	ctx := context.Background()
	// Names that sort differently by bytes, by case and by a collation:
	// upper case before lower, a name before the same name continued,
	// quotes, and letters outside ASCII of two and three bytes.
	odd := []string{"A", "Z", "a", "a b", "a\"q", "a'q", "a`q", "ab", "ä", "é", "ı", "Ş", "z€", "zz", "~", "İ"}
	var tables, views []string
	for i := 0; len(tables)+len(views) < engine.ListPage+1-len(odd); i++ {
		name := fmt.Sprintf("t%04d", i)
		if i%1000 == 999 {
			views = append(views, name)
		} else {
			tables = append(tables, name)
		}
	}
	tables = append(tables, odd...)
	start := time.Now()
	scope := h.Crowd(t, s, tables, views)
	t.Logf("%d tables and %d views made in %v", len(tables), len(views), time.Since(start).Round(time.Millisecond))

	all := append(append([]string(nil), tables...), views...)
	sort.Slice(all, func(i, j int) bool { return engine.NameLess(all[i], all[j]) })
	walk := func(kinds ...engine.Kind) ([]string, []engine.Listing) {
		t.Helper()
		var names []string
		var listings []engine.Listing
		after := ""
		for range 4 {
			l, err := s.List(ctx, scope, after, kinds...)
			if err != nil {
				t.Fatalf("listing %q after %q: %v", scope, after, err)
			}
			listings = append(listings, l)
			for _, o := range l.Objects {
				names = append(names, o.Ref.Name)
			}
			if !l.More {
				break
			}
			if len(l.Objects) == 0 {
				t.Fatal("a listing with more to follow holds no object")
			}
			after = l.Objects[len(l.Objects)-1].Ref.Name
		}
		return names, listings
	}

	names, listings := walk()
	if len(listings) != 2 || len(listings[0].Objects) != engine.ListPage || !listings[0].More ||
		len(listings[1].Objects) != len(all)-engine.ListPage || listings[1].More {
		var shape []string
		for _, l := range listings {
			shape = append(shape, fmt.Sprintf("%d more %v", len(l.Objects), l.More))
		}
		t.Errorf("%d objects come in pages %v; want %d with more, then %d", len(all), shape, engine.ListPage, len(all)-engine.ListPage)
	}
	if strings.Join(names, "\x00") != strings.Join(all, "\x00") {
		for i := range min(len(names), len(all)) {
			if names[i] != all[i] {
				t.Errorf("listed name %d is %q, want %q (%d listed, %d made)", i, names[i], all[i], len(names), len(all))
				break
			}
		}
		if len(names) != len(all) {
			t.Errorf("%d names listed, %d made", len(names), len(all))
		}
	}

	both, _ := walk(engine.KindTable, engine.KindView)
	if strings.Join(both, "\x00") != strings.Join(all, "\x00") {
		t.Errorf("asking for tables and views: %d names, want the %d of every kind in the same order", len(both), len(all))
	}
	onlyViews, _ := walk(engine.KindView)
	if strings.Join(onlyViews, ",") != strings.Join(views, ",") {
		t.Errorf("asking for views: %q, want %q", onlyViews, views)
	}
	onlyTables, tablePages := walk(engine.KindTable)
	sorted := append([]string(nil), tables...)
	sort.Slice(sorted, func(i, j int) bool { return engine.NameLess(sorted[i], sorted[j]) })
	if strings.Join(onlyTables, "\x00") != strings.Join(sorted, "\x00") || len(tablePages) != 1 {
		t.Errorf("asking for tables: %d names in %d pages, want the %d tables in one", len(onlyTables), len(tablePages), len(tables))
	}

	last := all[len(all)-1]
	rel, err := s.Describe(ctx, engine.Ref{Path: scope, Kind: engine.KindTable, Name: last})
	if err != nil || len(rel.Columns) == 0 {
		t.Errorf("describing %q, past the first page: %+v %v", last, rel, err)
	}
	if l, err := s.List(ctx, scope, last); err != nil || len(l.Objects) != 0 || l.More {
		t.Errorf("listing after the last name: %+v %v", l, err)
	}
}

// filters checks a column's Filters and Sortable against what Read and Count
// do, for every column of the fixture: an operator in Filters runs, one
// outside is refused with CodeNotSupported; a sort by a column that is
// Sortable runs, one by a column that is not is refused the same way.
func filters(t *testing.T, h Harness, s engine.Session, scope engine.Path) {
	ctx := context.Background()
	c := open(t, s, scope)
	if len(h.Typed) > 0 {
		Exec(t, c, h.Typed...)
		defer Exec(t, c, "DROP TABLE typed")
	}
	refs := []engine.Ref{table(scope, "people"), table(scope, "series"), table(scope, "nokey"), table(scope, "kinds"),
		table(scope, OddTable), {Path: scope, Kind: engine.KindView, Name: "people_view"}}
	if len(h.Typed) > 0 {
		refs = append(refs, table(scope, "typed"))
	}
	offered, refused, unsorted := 0, 0, 0
	for _, ref := range refs {
		rel, err := s.Describe(ctx, ref)
		if err != nil {
			t.Fatalf("describing %q: %v", ref.Name, err)
		}
		_, rows, _ := all(t, s, engine.ReadRequest{Relation: ref, Limits: engine.Limits{Timeout: Limits.Timeout, MaxRows: 1, MaxCellBytes: 256}})
		for i, col := range rel.Columns {
			value := ""
			if len(rows) > 0 && !rows[0][i].Binary && !rows[0][i].Truncated {
				value = rows[0][i].Text
			}
			last := engine.Operator(0)
			for _, op := range col.Filters {
				if op <= last || op < engine.OpEqual || op > engine.OpIsNotNull {
					t.Errorf("%s.%s: Filters %v are not in the order of Operators", ref.Name, col.Name, col.Filters)
				}
				last = op
			}
			for _, op := range engine.Operators() {
				filter := []engine.Condition{{Column: col.Name, Op: op, Value: value}}
				rows, rerr := s.Read(ctx, engine.ReadRequest{Relation: ref, Filter: filter, Limits: Limits})
				if rerr == nil {
					for rows.Next(ctx) {
					}
					rerr = rows.Err()
					_ = rows.Close()
				}
				_, cerr := s.Count(ctx, engine.CountRequest{Relation: ref, Filter: filter, Limits: Limits})
				if col.Accepts(op) {
					offered++
					if rerr != nil || cerr != nil {
						t.Errorf("%s.%s (%s): operator %d with %.20q is offered, but Read gives %v and Count %v",
							ref.Name, col.Name, col.Type, op, value, rerr, cerr)
					}
				} else {
					refused++
					if engine.CodeOf(rerr) != engine.CodeNotSupported || engine.CodeOf(cerr) != engine.CodeNotSupported {
						t.Errorf("%s.%s (%s): operator %d is not offered, but Read gives %v and Count %v; want code %q",
							ref.Name, col.Name, col.Type, op, rerr, cerr, engine.CodeNotSupported)
					}
				}
			}
			for _, desc := range []bool{false, true} {
				rows, err := s.Read(ctx, engine.ReadRequest{Relation: ref, Sort: []engine.Order{{Column: col.Name, Descending: desc}}, Limits: Limits})
				if err == nil {
					for rows.Next(ctx) {
					}
					err = rows.Err()
					_ = rows.Close()
				}
				if col.Sortable && err != nil {
					t.Errorf("%s.%s (%s) is sortable, but the sort gives %v", ref.Name, col.Name, col.Type, err)
				}
				if !col.Sortable {
					if !desc {
						unsorted++
					}
					if engine.CodeOf(err) != engine.CodeNotSupported {
						t.Errorf("%s.%s (%s) is not sortable, but the sort gives %v; want code %q", ref.Name, col.Name, col.Type, err, engine.CodeNotSupported)
					}
				}
			}
		}
	}
	t.Logf("%d operators offered and run, %d refused, %d columns not sortable", offered, refused, unsorted)
}

func denied(t *testing.T, h Harness, scope engine.Path) {
	ctx := context.Background()
	plain, err := h.Driver.Open(ctx, h.Plain.Target, h.Plain.Secrets)
	if err != nil {
		t.Fatalf("the user without rights cannot sign in: %v", err)
	}
	defer plain.Close()

	rows, err := plain.Read(ctx, engine.ReadRequest{Relation: table(scope, "people"), Limits: Limits})
	if err == nil {
		for rows.Next(ctx) {
		}
		err = rows.Err()
		_ = rows.Close()
	}
	if err == nil {
		t.Fatal("a user without rights read the table")
	}
	if code := engine.CodeOf(err); code != engine.CodeDenied && code != engine.CodeNotFound {
		t.Errorf("code %q, want %q (or %q where the engine hides what one may not see): %v",
			code, engine.CodeDenied, engine.CodeNotFound, err)
	}
}
