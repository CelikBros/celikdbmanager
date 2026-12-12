package engine

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// No list reaches every database; a list reaches its names only, byte for
// byte, a place by its first level and a database object by its name; the
// refusal has its own code.
func TestTheListedDatabases(t *testing.T) {
	var none *Listed
	if NewListed(nil) != nil || !none.Allows("any") || none.Names() != nil || none.CheckPath(Path{"any", "s"}) != nil {
		t.Fatal("no list bounds something")
	}
	l := NewListed([]string{"shop", "blog"})
	for _, c := range []struct {
		err  error
		want bool
	}{
		{l.Check("shop"), true}, {l.Check("Shop"), false}, {l.Check("other"), false},
		{l.CheckPath(nil), true}, {l.CheckPath(Path{"blog", "public"}), true}, {l.CheckPath(Path{"other", "public"}), false},
		{l.CheckRef(Ref{Kind: KindDatabase, Name: "shop"}), true}, {l.CheckRef(Ref{Kind: KindDatabase, Name: "other"}), false},
		{l.CheckRef(Ref{Path: Path{"other"}, Kind: KindTable, Name: "shop"}), false},
		{l.CheckRef(Ref{Path: Path{"shop"}, Kind: KindTable, Name: "other"}), true},
	} {
		if (c.err == nil) != c.want || (c.err != nil && CodeOf(c.err) != CodeDatabaseNotListed) {
			t.Errorf("%v, want allowed %v", c.err, c.want)
		}
	}
	if got := l.Names(); len(got) != 2 || got[0] != "shop" {
		t.Fatalf("names: %v", got)
	}
	long := strings.Repeat("é", 300)
	if m := l.Check(long).(*Error).Message; !utf8.ValidString(m) || len(m) > 403 {
		t.Fatalf("the refusal of a long name: %d bytes", len(m))
	}
}

// A form marks at most one field as the database's, a text field; DatabaseOf
// reads its value, or its default.
func TestTheFormsDatabaseField(t *testing.T) {
	db := Field{Key: "database", Kind: FieldText, Label: "x.db", Database: true, Default: "main"}
	if err := checkForm("x", []Field{db}); err != nil {
		t.Fatal(err)
	}
	two := db
	two.Key = "other"
	if err := checkForm("x", []Field{db, two}); err == nil {
		t.Fatal("two database fields")
	}
	num := db
	num.Kind = FieldNumber
	if err := checkForm("x", []Field{num}); err == nil {
		t.Fatal("a database field that is not text")
	}
	if v, ok := DatabaseOf([]Field{db}, map[string]string{"database": " shop "}); v != "shop" || !ok {
		t.Fatalf("%q %v", v, ok)
	}
	if v, ok := DatabaseOf([]Field{db}, nil); v != "main" || !ok {
		t.Fatalf("%q %v", v, ok)
	}
	if _, ok := DatabaseOf([]Field{{Key: "host", Kind: FieldText, Label: "x.h"}}, nil); ok {
		t.Fatal("a form without a database field has one")
	}
}
