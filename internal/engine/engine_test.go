package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// stubDriver answers the questions a driver is asked at registration. It opens
// nothing: these tests are about the contract's own rules, not about an engine.
type stubDriver struct {
	info     Info
	decl     Declaration
	own      []OwnFeature
	form     []Field
	texts    Texts
	levels   []Level
	sections []SectionInfo
	kinds    []OwnKind
}

func (d stubDriver) Info() Info                { return d.info }
func (d stubDriver) Declaration() Declaration  { return d.decl }
func (d stubDriver) OwnFeatures() []OwnFeature { return d.own }
func (d stubDriver) Hierarchy() []Level        { return d.levels }
func (d stubDriver) Texts() Texts              { return d.texts }
func (d stubDriver) ConnectionForm() []Field   { return d.form }
func (d stubDriver) Sections() []SectionInfo   { return d.sections }
func (d stubDriver) OwnKinds() []OwnKind       { return d.kinds }
func (d stubDriver) Open(context.Context, Target, Secrets) (Session, error) {
	return nil, &Error{Code: CodeNotSupported, Position: -1}
}

// fullDeclaration answers Supported for every shared feature.
func fullDeclaration() Declaration {
	decl := make(Declaration)
	for _, f := range Features() {
		decl[f.ID] = Answer{Support: Supported}
	}
	return decl
}

// bothLanguages gives every key a text in every language.
func bothLanguages(keys ...Text) Texts {
	texts := make(Texts)
	for _, lang := range Languages {
		texts[lang] = make(map[Text]string)
		for _, key := range keys {
			texts[lang][key] = lang + " " + string(key)
		}
	}
	return texts
}

func stub(id string) stubDriver {
	return stubDriver{info: Info{ID: id, Name: strings.ToUpper(id)}, decl: fullDeclaration(), sections: sharedSections()}
}

// sharedSections declares every shared section with its required columns, as
// a driver that answers all of them must.
func sharedSections() []SectionInfo {
	var out []SectionInfo
	for _, id := range SharedSections() {
		s := SectionInfo{ID: id, Kinds: []Kind{KindTable}}
		for _, key := range RequiredColumns(id) {
			s.Columns = append(s.Columns, SectionColumn{Key: key, Kind: SharedColumns()[key]})
		}
		out = append(out, s)
	}
	return out
}

func TestRegisterAcceptsACompleteDriver(t *testing.T) {
	var reg Registry
	d := stub("alpha")
	d.own = []OwnFeature{{ID: "alpha:pages", Title: "Pages of its own"}}
	d.form = []Field{
		{Key: "how", Kind: FieldChoice, Label: "alpha.how", Choices: []Choice{{Value: "socket", Label: "alpha.socket"}}},
		{Key: "path", Kind: FieldPath, Label: "alpha.path", ShownWhen: &When{Key: "how", Values: []string{"socket"}}},
		{Key: "password", Kind: FieldSecret, Label: "alpha.password"},
	}
	d.levels = []Level{{Kind: KindDatabase, Title: "alpha.database"}}
	d.texts = bothLanguages("alpha.how", "alpha.socket", "alpha.path", "alpha.password", "alpha.database")
	if err := reg.Register(d); err != nil {
		t.Fatalf("a complete driver was refused: %v", err)
	}
	if _, ok := reg.Driver("alpha"); !ok {
		t.Fatal("the registered driver is not found")
	}
}

func TestRegisterRefuses(t *testing.T) {
	cases := []struct {
		name   string
		change func(*stubDriver)
		want   string
	}{
		{"an upper-case identifier", func(d *stubDriver) { d.info.ID = "Alpha" }, "must be lower-case"},
		{"an empty name", func(d *stubDriver) { d.info.Name = "" }, "has no name"},
		{"a missing answer", func(d *stubDriver) { delete(d.decl, SQLCancel) }, "gives no answer"},
		{"an unanswered feature", func(d *stubDriver) { d.decl[SQLCancel] = Answer{} }, "gives no answer"},
		{"an answer outside the three", func(d *stubDriver) { d.decl[SQLCancel] = Answer{Support: 9} }, "unknown answer"},
		{"not supported for a common feature", func(d *stubDriver) { d.decl[DataRead] = Answer{Support: NotSupported} }, "every engine must have"},
		{"differs without a note", func(d *stubDriver) { d.decl[ActivityList] = Answer{Support: Differs, Note: " "} }, "without saying how"},
		{"an answer for an unknown feature", func(d *stubDriver) { d.decl["made.up"] = Answer{Support: Supported} }, "not a shared feature"},
		{"an own feature without its prefix", func(d *stubDriver) { d.own = []OwnFeature{{ID: "pages", Title: "Pages"}} }, "prefix"},
		{"an own feature that is only the prefix", func(d *stubDriver) { d.own = []OwnFeature{{ID: "alpha:", Title: "Pages"}} }, "prefix"},
		{"an own feature without a title", func(d *stubDriver) { d.own = []OwnFeature{{ID: "alpha:pages"}} }, "without a title"},
		{"an own feature twice", func(d *stubDriver) {
			d.own = []OwnFeature{{ID: "alpha:pages", Title: "Pages"}, {ID: "alpha:pages", Title: "Pages"}}
		}, "twice"},
		{"a malformed field key", func(d *stubDriver) { d.form = []Field{{Key: "Host", Kind: FieldText, Label: "alpha.l"}} }, "malformed key"},
		{"a field twice", func(d *stubDriver) {
			d.form = []Field{{Key: "host", Kind: FieldText, Label: "alpha.l"}, {Key: "host", Kind: FieldText, Label: "alpha.l"}}
		}, "twice"},
		{"a field of no kind", func(d *stubDriver) { d.form = []Field{{Key: "host", Label: "alpha.l"}} }, "unknown kind"},
		{"a field without a label", func(d *stubDriver) { d.form = []Field{{Key: "host", Kind: FieldText}} }, "without a label"},
		{"a choice without choices", func(d *stubDriver) { d.form = []Field{{Key: "how", Kind: FieldChoice, Label: "alpha.l"}} }, "without choices"},
		{"a secret with a default", func(d *stubDriver) {
			d.form = []Field{{Key: "password", Kind: FieldSecret, Label: "alpha.l", Default: "x"}}
		}, "default value"},
		{"a text missing in one language", func(d *stubDriver) { delete(d.texts["tr"], "alpha.l") }, `no "tr" text`},
		{"a text in an unknown language", func(d *stubDriver) { d.texts["xx"] = map[Text]string{"alpha.l": "x"} }, "unknown language"},
		{"a text outside its prefix", func(d *stubDriver) {
			for _, lang := range Languages {
				d.texts[lang]["beta.l"] = "x"
			}
		}, "prefix"},
		{"a label without a text", func(d *stubDriver) { d.form = []Field{{Key: "host", Kind: FieldText, Label: "alpha.missing"}} }, "does not ship"},
		{"a level without a text", func(d *stubDriver) { d.levels = []Level{{Kind: KindDatabase, Title: "alpha.level"}} }, "does not ship"},
		{"a field shown by a missing field", func(d *stubDriver) {
			d.form = []Field{{Key: "path", Kind: FieldPath, Label: "alpha.l", ShownWhen: &When{Key: "how"}}}
		}, "does not exist"},
		{"a field shown by a secret", func(d *stubDriver) {
			d.form = []Field{
				{Key: "password", Kind: FieldSecret, Label: "alpha.l"},
				{Key: "path", Kind: FieldPath, Label: "alpha.l", ShownWhen: &When{Key: "password", Values: []string{"x"}}},
			}
		}, "value of a secret"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var reg Registry
			d := stub("alpha")
			d.texts = bothLanguages("alpha.l")
			c.change(&d)
			err := reg.Register(d)
			if err == nil {
				t.Fatal("the driver was accepted")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("refused for another reason: %v", err)
			}
			if len(reg.Drivers()) != 0 {
				t.Fatal("a refused driver was kept")
			}
		})
	}
}

func TestRegisterRefusesTheSameIdentifierTwice(t *testing.T) {
	var reg Registry
	if err := reg.Register(stub("alpha")); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(stub("alpha")); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("the second registration was not refused: %v", err)
	}
}

func TestDriversAreOrderedByIdentifier(t *testing.T) {
	var reg Registry
	for _, id := range []string{"gamma", "alpha", "beta"} {
		if err := reg.Register(stub(id)); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	for _, d := range reg.Drivers() {
		got = append(got, d.Info().ID)
	}
	if strings.Join(got, ",") != "alpha,beta,gamma" {
		t.Fatalf("order: %v", got)
	}
}

func TestSetOffersOnlyWhatItAnswers(t *testing.T) {
	set := NewSet(map[Feature]Answer{
		DataRead:           {Support: Supported},
		ActivityList:       {Support: Differs, Note: "Only this tool's own statements."},
		SQLServerTimeLimit: {Support: NotSupported},
	})
	if !set.Has(DataRead) || !set.Has(ActivityList) {
		t.Fatal("a supported or differing feature is not offered")
	}
	if set.Has(SQLServerTimeLimit) {
		t.Fatal("a feature answered not supported is offered")
	}
	if set.Has(ConnectTLS) {
		t.Fatal("a feature the set does not know is offered")
	}
	if (Set{}).Has(DataRead) {
		t.Fatal("the empty set offers a feature")
	}
}

func TestNewSetCopiesItsAnswers(t *testing.T) {
	answers := map[Feature]Answer{DataRead: {Support: NotSupported}}
	set := NewSet(answers)
	answers[DataRead] = Answer{Support: Supported}
	if set.Has(DataRead) {
		t.Fatal("changing the caller's map changed the set")
	}
}

func TestASessionNeverOffersMoreThanItsDriverDeclares(t *testing.T) {
	d := stub("alpha")
	d.decl[SQLServerTimeLimit] = Answer{Support: NotSupported}
	d.own = []OwnFeature{{ID: "alpha:pages", Title: "Pages of its own"}}

	narrower := NewSet(map[Feature]Answer{
		DataRead:           {Support: Supported},
		ConnectTLS:         {Support: NotSupported},
		SQLServerTimeLimit: {Support: NotSupported},
		"alpha:pages":      {Support: Supported},
	})
	if err := narrower.Narrows(d); err != nil {
		t.Fatalf("a narrower session was refused: %v", err)
	}

	wider := NewSet(map[Feature]Answer{SQLServerTimeLimit: {Support: Supported}})
	if err := wider.Narrows(d); err == nil {
		t.Fatal("a session offering what its driver declares not supported was accepted")
	}

	foreign := NewSet(map[Feature]Answer{"beta:pages": {Support: Supported}})
	if err := foreign.Narrows(d); err == nil {
		t.Fatal("a session offering another driver's feature was accepted")
	}
}

func TestTableIsBuiltFromTheDriversAnswers(t *testing.T) {
	alpha := stub("alpha")
	alpha.decl[ActivityList] = Answer{Support: Differs, Note: "Only this tool's own statements."}
	alpha.decl[ConnectTLS] = Answer{Support: NotSupported, Note: "A file | no network."}
	alpha.own = []OwnFeature{{ID: "alpha:check", Title: "Integrity check"}}
	beta := stub("beta")
	beta.own = []OwnFeature{{ID: "beta:extensions", Title: "Extensions", Note: "Listed and switched on."}}

	// Given in the wrong order on purpose: the table orders the engines itself.
	got := Table([]Driver{beta, alpha})
	want := strings.Join([]string{
		`| Feature | ALPHA | BETA |`,
		`|---|---|---|`,
		`| Browse the tree of objects | yes | yes |`,
		`| Read a table: page, sort, filter | yes | yes |`,
		`| Run SQL under a time limit and a row limit | yes | yes |`,
		`| Stop a running statement | yes | yes |`,
		`| List the running statements | differs: Only this tool's own statements. | yes |`,
		`| Show an object's parts and facts, and the groups of a container with their counts | yes | yes |`,
		`| Row count without reading the whole table | yes | yes |`,
		`| Time limit enforced by the engine itself | yes | yes |`,
		`| Connect through a local socket | yes | yes |`,
		`| Connect over the network with TLS | no: A file \| no network. | yes |`,
		`| Show a table's indexes | yes | yes |`,
		`| Show a table's foreign keys | yes | yes |`,
		`| Show the foreign keys of other tables that point at a table | yes | yes |`,
		`| Show a table's check constraints | yes | yes |`,
		`| Insert, change and delete rows, each shown as SQL before it runs | yes | yes |`,
		`| Make, change and drop tables, columns, constraints and indexes, each shown as SQL before it runs | yes | yes |`,
		`| Choose a column's place among the table's columns | yes | yes |`,
		`| Make an index of only the rows that meet a condition | yes | yes |`,
		`| Make an index of only the beginning of a column's values | yes | yes |`,
		`| Rename an index | yes | yes |`,
		`| Make, replace, rename and drop views, functions, procedures, triggers and the other objects defined by a text, each shown as SQL before it runs | yes | yes |`,
		`| Export to an SQL file with the engine's own client program | yes | yes |`,
		`| Import an SQL file, after an inspection, with the engine's own client program | yes | yes |`,
		`| Integrity check | yes | no |`,
		`| Extensions | no | yes: Listed and switched on. |`,
		``,
	}, "\n")
	if got != want {
		t.Fatalf("table:\n%s\nwant:\n%s", got, want)
	}
}

func TestEverySharedFeatureIsListedOnceWithATitle(t *testing.T) {
	seen := make(map[Feature]bool)
	for _, f := range Features() {
		if seen[f.ID] {
			t.Errorf("%q is listed twice", f.ID)
		}
		seen[f.ID] = true
		if f.Title == "" {
			t.Errorf("%q has no title", f.ID)
		}
		if f.Class != Common && f.Class != Varying {
			t.Errorf("%q has no class", f.ID)
		}
		if strings.Contains(string(f.ID), ":") {
			t.Errorf("%q looks like a driver's own feature", f.ID)
		}
	}
}

// holder keeps a secret in an unexported field, where the fmt package cannot
// call the secret's own methods and prints by reflection instead.
type holder struct {
	name     string
	password Secret
}

func TestASecretIsNeverPrinted(t *testing.T) {
	const value = "s3cr3t-Parola-7731"
	secret := NewSecret(value)
	inStruct := holder{name: "main", password: secret}
	inMap := Secrets{"password": secret}
	exported := struct{ Password Secret }{secret}

	var outputs []string
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%T"} {
		for _, v := range []any{secret, &secret, inStruct, &inStruct, inMap, exported, []Secret{secret}} {
			outputs = append(outputs, fmt.Sprintf(verb, v))
		}
	}
	outputs = append(outputs, fmt.Sprint(secret), fmt.Sprintln(inStruct))
	outputs = append(outputs, fmt.Errorf("sign-in with %v failed: %w", secret, errors.New("refused")).Error())

	var log strings.Builder
	logger := slog.New(slog.NewTextHandler(&log, nil))
	logger.Info("connect", "password", secret, "holder", inStruct, "secrets", inMap)
	jsonLogger := slog.New(slog.NewJSONHandler(&log, nil))
	jsonLogger.Info("connect", "password", secret, "holder", inStruct, "secrets", inMap)
	outputs = append(outputs, log.String())

	hex := fmt.Sprintf("%x", value)
	for _, out := range outputs {
		if strings.Contains(out, value) || strings.Contains(strings.ToLower(out), hex) {
			t.Fatalf("the secret was printed: %s", out)
		}
	}

	if _, err := json.Marshal(secret); err == nil {
		t.Fatal("a secret was encoded as JSON")
	}
	if _, err := json.Marshal(inMap); err == nil {
		t.Fatal("a map of secrets was encoded as JSON")
	}
	if _, err := json.Marshal(exported); err == nil {
		t.Fatal("a struct holding a secret was encoded as JSON")
	}
	if out, err := json.Marshal(inStruct); err != nil || strings.Contains(string(out), value) {
		t.Fatalf("a struct hiding a secret was encoded with it: %s %v", out, err)
	}

	if secret.Reveal() != value {
		t.Fatal("Reveal does not return the value")
	}
	if secret.Empty() || !(Secret{}).Empty() || !NewSecret("").Empty() {
		t.Fatal("Empty is wrong")
	}
	if (Secret{}).Reveal() != "" {
		t.Fatal("the zero secret reveals something")
	}
}

func TestCodeOf(t *testing.T) {
	denied := &Error{Code: CodeDenied, Message: "permission denied for table t", State: "42501", Position: -1}
	if CodeOf(fmt.Errorf("reading: %w", denied)) != CodeDenied {
		t.Fatal("a wrapped engine error lost its code")
	}
	if CodeOf(errors.New("anything else")) != CodeEngine {
		t.Fatal("a foreign error got a specific code")
	}
	if denied.Error() != "permission_denied: permission denied for table t" {
		t.Fatalf("error text: %s", denied.Error())
	}
	if (&Error{Code: CodeStopped}).Error() != "stopped" {
		t.Fatal("an error without a message does not print its code")
	}
}

// The contract must stay free of engines: it imports the standard library only,
// so no driver and no database library can come in through it.
func TestTheContractImportsOnlyTheStandardLibrary(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no source files found: %v", err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(fset, name, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range file.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			if first, _, _ := strings.Cut(path, "/"); strings.Contains(first, ".") {
				t.Errorf("%s imports %q, which is not the standard library", name, path)
			}
		}
	}
}

// CutText cuts at the start of a character, never past the bound, and says
// whether it took anything off; a text within the bound is whole.
func TestCutTextCutsAtACharacter(t *testing.T) {
	for _, c := range []struct {
		in    string
		limit int
		want  string
		cut   bool
	}{
		{"abc", 3, "abc", false},
		{"abcd", 3, "abc", true},
		{"€€", 6, "€€", false},
		{"€€", 5, "€", true},
		{"€€", 4, "€", true},
		{"€€", 3, "€", true},
		{"€€", 2, "", true},
		{"a€", 3, "a", true},
		{"", 0, "", false},
		{"\xff\xfe", 1, "\xff", true},
	} {
		got, cut := CutText(c.in, c.limit)
		if got != c.want || cut != c.cut {
			t.Errorf("CutText(%q, %d) = %q, %v; want %q, %v", c.in, c.limit, got, cut, c.want, c.cut)
		}
	}
}

// Accepts answers from Filters alone.
func TestAColumnAcceptsItsFilters(t *testing.T) {
	c := Column{Filters: []Operator{OpContains, OpIsNull}}
	for _, op := range Operators() {
		if c.Accepts(op) != (op == OpContains || op == OpIsNull) {
			t.Errorf("Accepts(%d) = %v", op, c.Accepts(op))
		}
	}
	if len(Operators()) != int(OpIsNotNull) {
		t.Errorf("Operators lists %d operators", len(Operators()))
	}
}
