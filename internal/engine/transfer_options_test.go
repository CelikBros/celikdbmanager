package engine

import "testing"

// Under the options of a sign-in a transfer method asks the list first, for the
// database and for each table, then the budget; with neither, nothing is
// refused.
func TestTransferOptionsAskTheListThenTheBudget(t *testing.T) {
	listed := NewListed([]string{"shop"})
	in := Ref{Path: Path{"shop", "public"}, Kind: KindTable, Name: "t"}
	out := Ref{Path: Path{"other", "public"}, Kind: KindTable, Name: "t"}
	for _, c := range []struct {
		name     string
		listed   *Listed
		budgeted bool
		database Path
		tables   []Ref
		want     Code
	}{
		{"no options", nil, false, Path{"other"}, []Ref{out}, ""},
		{"the listed database", listed, false, Path{"shop"}, []Ref{in}, ""},
		{"a database outside the list", listed, false, Path{"other"}, nil, CodeDatabaseNotListed},
		{"a table outside the list", listed, false, Path{"shop"}, []Ref{in, out}, CodeDatabaseNotListed},
		{"a budget", nil, true, Path{"shop"}, nil, CodeNotSupported},
		{"a budget and the listed database", listed, true, Path{"shop"}, []Ref{in}, CodeNotSupported},
		{"a budget and a database outside the list", listed, true, Path{"other"}, nil, CodeDatabaseNotListed},
		{"a budget and a table outside the list", listed, true, Path{"shop"}, []Ref{out}, CodeDatabaseNotListed},
	} {
		err := CheckTransferOptions(c.listed, c.budgeted, c.database, c.tables)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && CodeOf(err) != c.want:
			t.Errorf("%s: %v, want %s", c.name, err, c.want)
		}
	}
}

// A session held to a budget offers neither transfer feature, whatever the
// driver answered, and keeps every other answer.
func TestWithoutTransfersTakesOnlyTheTransferFeatures(t *testing.T) {
	answers := map[Feature]Answer{
		TransferExport: {Support: Supported},
		TransferImport: {Support: Differs, Note: "In one transaction."},
		DataChange:     {Support: Supported},
	}
	WithoutTransfers(answers)
	set := NewSet(answers)
	if set.Has(TransferExport) || set.Has(TransferImport) {
		t.Fatalf("the set still offers a transfer: %+v", answers)
	}
	for _, f := range []Feature{TransferExport, TransferImport} {
		if a, _ := set.Answer(f); a.Support != NotSupported || a.Note == "" {
			t.Errorf("%s: %+v", f, a)
		}
	}
	if !set.Has(DataChange) || len(answers) != 3 {
		t.Fatalf("other answers changed: %+v", answers)
	}
}
