package engine

import (
	"strings"
	"testing"
)

// A driver that answers the shared sections and declares an own section, an own
// kind, own columns and own words, with every text it uses.
func structured() stubDriver {
	d := stub("alpha")
	d.own = []OwnFeature{{ID: "alpha:rules", Title: "Rules"}}
	d.kinds = []OwnKind{{Kind: "alpha:matview", Title: "alpha.matview", Group: "alpha.matviews"}}
	idx := d.sections[0]
	idx.Kinds = []Kind{KindTable, "alpha:matview"}
	idx.Columns = append(idx.Columns,
		SectionColumn{Key: "method", Kind: CellText},
		SectionColumn{Key: "alpha:valid", Kind: CellFlag, Title: "alpha.valid"})
	idx.Columns[1].Words = []Word{{Word: "alpha:exclusion", Title: "alpha.exclusion"}}
	d.sections[0] = idx
	d.sections = append(d.sections, SectionInfo{ID: "alpha:rules", Title: "alpha.rules", Kinds: []Kind{KindTable},
		Columns: []SectionColumn{{Key: "name", Kind: CellText}, {Key: "alpha:event", Kind: CellText, Title: "alpha.event"}}})
	d.texts = bothLanguages("alpha.matview", "alpha.matviews", "alpha.valid", "alpha.exclusion", "alpha.rules", "alpha.event")
	return d
}

func TestRegisterAcceptsADriverWithSections(t *testing.T) {
	var reg Registry
	if err := reg.Register(structured()); err != nil {
		t.Fatalf("refused: %v", err)
	}
}

func TestRegisterRefusesSectionsThatBreakTheRules(t *testing.T) {
	cases := []struct {
		name   string
		change func(d *stubDriver)
		want   string
	}{
		{"a shared section answered and not declared", func(d *stubDriver) { d.sections = d.sections[1:] }, "does not declare it"},
		{"a shared section declared and answered not supported", func(d *stubDriver) {
			d.decl[StructureIndexes] = Answer{Support: NotSupported}
		}, "answers as not supported"},
		{"a required column missing", func(d *stubDriver) {
			d.sections[1].Columns = d.sections[1].Columns[1:]
		}, "without its column"},
		{"a shared column of another kind", func(d *stubDriver) { d.sections[0].Columns[0].Kind = CellCode }, "shared column"},
		{"a shared column with a title", func(d *stubDriver) { d.sections[0].Columns[0].Title = "alpha.valid" }, "shared column"},
		{"a shared section with a title", func(d *stubDriver) { d.sections[0].Title = "alpha.rules" }, "title of its own"},
		{"an own column without the prefix", func(d *stubDriver) {
			d.sections[0].Columns = append(d.sections[0].Columns, SectionColumn{Key: "valid", Kind: CellFlag, Title: "alpha.valid"})
		}, "prefix"},
		{"an own column without its text", func(d *stubDriver) { d.sections[0].Columns[4].Title = "alpha.nothing" }, "text of its title"},
		{"an own column of an unknown kind", func(d *stubDriver) { d.sections[0].Columns[4].Kind = "colour" }, "unknown kind"},
		{"a column twice", func(d *stubDriver) {
			d.sections[0].Columns = append(d.sections[0].Columns, d.sections[0].Columns[0])
		}, "twice"},
		{"too many columns", func(d *stubDriver) {
			for i := 0; len(d.sections[4].Columns) <= MaxSectionColumns; i++ {
				d.sections[4].Columns = append(d.sections[4].Columns,
					SectionColumn{Key: "alpha:c" + string(rune('a'+i)), Kind: CellText, Title: "alpha.event"})
			}
		}, "columns, not 1 to"},
		{"words on a column that is not a word column", func(d *stubDriver) {
			d.sections[0].Columns[0].Words = []Word{{Word: "alpha:x", Title: "alpha.exclusion"}}
		}, "not a word column"},
		{"an own word without the prefix", func(d *stubDriver) { d.sections[0].Columns[1].Words[0].Word = "exclusion" }, "prefix"},
		{"an own word without its text", func(d *stubDriver) { d.sections[0].Columns[1].Words[0].Title = "alpha.none" }, "text of its title"},
		{"a section that is no feature of the driver", func(d *stubDriver) { d.sections[4].ID = "alpha:policies" }, "neither a shared section"},
		{"a section of another driver's prefix", func(d *stubDriver) { d.sections[4].ID = "beta:rules" }, "neither a shared section"},
		{"the structure reader as a section", func(d *stubDriver) { d.sections[4].ID = StructureRead }, "neither a shared section"},
		{"an own section without its title", func(d *stubDriver) { d.sections[4].Title = "alpha.none" }, "title"},
		{"a section for an unknown kind", func(d *stubDriver) { d.sections[0].Kinds = []Kind{"beta:matview"} }, "neither shared nor its own"},
		{"a section for no kind", func(d *stubDriver) { d.sections[0].Kinds = nil }, "no kind"},
		{"a section twice", func(d *stubDriver) { d.sections = append(d.sections, d.sections[0]) }, "twice"},
		{"an own kind without the prefix", func(d *stubDriver) { d.kinds[0].Kind = "matview" }, "prefix"},
		{"an own kind without its texts", func(d *stubDriver) { d.kinds[0].Group = "alpha.none" }, "texts"},
		{"an own kind twice", func(d *stubDriver) { d.kinds = append(d.kinds, d.kinds[0]) }, "twice"},
	}
	for _, c := range cases {
		d := structured()
		c.change(&d)
		var reg Registry
		err := reg.Register(d)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want an error saying %q", c.name, err, c.want)
		}
	}
}

func TestCutNamesKeepsWholeNames(t *testing.T) {
	many := make([]string, MaxCellNames+1)
	for i := range many {
		many[i] = "c"
	}
	if got, cut := CutNames(many); len(got) != MaxCellNames || !cut {
		t.Errorf("%d names: kept %d, cut %v", len(many), len(got), cut)
	}
	long := []string{strings.Repeat("a", 1500), strings.Repeat("b", 600), "c"}
	if got, cut := CutNames(long); len(got) != 1 || !cut {
		t.Errorf("names past the bytes: kept %d, cut %v", len(got), cut)
	}
	if got, cut := CutNames(long[1:]); len(got) != 2 || cut {
		t.Errorf("names within the bounds: kept %d, cut %v", len(got), cut)
	}
	if c := NamesCell(nil); c.Names == nil || c.NamesCut {
		t.Errorf("no names: %+v", c)
	}
}

func TestAPageEndsAtItsBounds(t *testing.T) {
	var p SectionPage
	for i := 0; i < SectionPageRows; i++ {
		if !p.Add(SectionRow{Key: "k", Cells: map[string]Cell{"name": TextCell("x")}}) {
			t.Fatalf("row %d was refused", i)
		}
	}
	if p.Add(SectionRow{Key: "k"}) || !p.More || len(p.Rows) != SectionPageRows {
		t.Fatalf("the row past the bound: more %v, %d rows", p.More, len(p.Rows))
	}
	var b SectionPage
	big := SectionRow{Key: "k", Cells: map[string]Cell{"definition": {Text: strings.Repeat("x", 5<<20)}}}
	for i := 0; b.Add(big); i++ {
		if i > 3 {
			t.Fatal("rows past the byte bound were added")
		}
	}
	if !b.More || len(b.Rows) != 1 {
		t.Fatalf("the byte bound: more %v, %d rows", b.More, len(b.Rows))
	}
	var one SectionPage
	huge := SectionRow{Key: "k", Cells: map[string]Cell{"x": {Text: strings.Repeat("x", SectionPageBytes+1)}}}
	if !one.Add(huge) {
		t.Fatal("a first row larger than the byte bound was refused: no page could ever hold it")
	}
}

func TestCheckSectionPage(t *testing.T) {
	d := structured()
	row := func(key string) SectionRow {
		return SectionRow{Key: key, Cells: map[string]Cell{"name": TextCell(key), "kind": WordCell("primary"),
			"columns": NamesCell([]string{"id"}), "alpha:valid": FlagCell(true)}}
	}
	good := SectionPage{Rows: []SectionRow{row("a"), row("b")}}
	if err := CheckSectionPage(d, StructureIndexes, "", good); err != nil {
		t.Fatalf("a good page: %v", err)
	}
	bad := map[string]func(p *SectionPage){
		"a key out of order":   func(p *SectionPage) { p.Rows[1].Key = "a" },
		"an empty key":         func(p *SectionPage) { p.Rows[0].Key = "" },
		"a missing column":     func(p *SectionPage) { delete(p.Rows[0].Cells, "columns") },
		"an undeclared column": func(p *SectionPage) { p.Rows[0].Cells["alpha:other"] = TextCell("x") },
		"an unknown word":      func(p *SectionPage) { p.Rows[0].Cells["kind"] = WordCell("alpha:unique") },
		"a text past its bound": func(p *SectionPage) {
			p.Rows[0].Cells["name"] = Cell{Text: strings.Repeat("x", MaxCellText+1)}
		},
		"a names list as text": func(p *SectionPage) { p.Rows[0].Cells["columns"] = TextCell("id") },
		"a NULL with a value":  func(p *SectionPage) { p.Rows[0].Cells["name"] = Cell{Null: true, Text: "x"} },
	}
	for name, change := range bad {
		p := SectionPage{Rows: []SectionRow{row("a"), row("b")}}
		for i := range p.Rows {
			cells := make(map[string]Cell)
			for k, v := range p.Rows[i].Cells {
				cells[k] = v
			}
			p.Rows[i].Cells = cells
		}
		change(&p)
		if err := CheckSectionPage(d, StructureIndexes, "", p); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	own := SectionPage{Rows: []SectionRow{{Key: "a", Cells: map[string]Cell{"kind": WordCell("alpha:exclusion"),
		"name": TextCell("x"), "columns": NamesCell(nil)}}}}
	if err := CheckSectionPage(d, StructureIndexes, "", own); err != nil {
		t.Errorf("a declared own word: %v", err)
	}
	if err := CheckSectionPage(d, StructureIndexes, "b", good); err == nil {
		t.Error("a page whose first key does not come after its after was accepted")
	}
}

func TestCheckFactsKindsAndOutline(t *testing.T) {
	d := structured()
	good := []Fact{
		{Key: "owner", Kind: CellText, Value: TextCell("ada"), Heading: true},
		{Key: "table_bytes", Kind: CellBytes, Value: NullCell(), Note: NoteLocked},
		{Key: "alpha:valid", Kind: CellFlag, Title: "alpha.valid", Value: FlagCell(true)},
	}
	if err := CheckFacts(d, good); err != nil {
		t.Fatalf("good facts: %v", err)
	}
	for name, f := range map[string]Fact{
		"a shared key of another kind":  {Key: "owner", Kind: CellNumber, Value: NumberCell(1)},
		"an own key without the prefix": {Key: "valid", Kind: CellFlag, Title: "alpha.valid", Value: FlagCell(true)},
		"an own key without its title":  {Key: "alpha:valid", Kind: CellFlag, Value: FlagCell(true)},
		"an unknown note":               {Key: "index_bytes", Kind: CellBytes, Value: NullCell(), Note: "busy"},
		"a note beside a value":         {Key: "index_bytes", Kind: CellBytes, Value: NumberCell(1), Note: NoteLocked},
		"a number that is not one":      {Key: "rows_estimate", Kind: CellNumber, Value: Cell{Text: "about 10"}},
	} {
		if err := CheckFacts(d, []Fact{f}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := CheckFacts(d, []Fact{good[0], good[0]}); err == nil {
		t.Error("a fact twice was accepted")
	}

	if err := CheckKinds(d, []KindCount{{KindTable, 3}, {"alpha:matview", 0}, {KindFunction, 1}}); err != nil {
		t.Errorf("good groups: %v", err)
	}
	if err := CheckKinds(d, []KindCount{{"beta:matview", 1}}); err == nil {
		t.Error("an undeclared kind was accepted")
	}
	if err := CheckKinds(d, []KindCount{{KindTable, 1}, {KindTable, 1}}); err == nil {
		t.Error("a group twice was accepted")
	}

	all := map[Feature]Answer{}
	for id, a := range d.decl {
		all[id] = a
	}
	all["alpha:rules"] = Answer{Support: Supported}
	set := NewSet(all)
	two := int64(2)
	good2 := Outline{Parts: []OutlinePart{{Section: StructureIndexes, Count: &two}, {Section: StructureChecks}, {Section: "alpha:rules"}}}
	if err := CheckOutline(d, set, KindTable, good2); err != nil {
		t.Errorf("a good outline: %v", err)
	}
	if err := CheckOutline(d, set, KindTable, Outline{Parts: []OutlinePart{{Section: StructureChecks}, {Section: StructureIndexes}}}); err == nil {
		t.Error("an outline out of order was accepted")
	}
	if err := CheckOutline(d, set, "alpha:matview", Outline{Parts: []OutlinePart{{Section: StructureChecks}}}); err == nil {
		t.Error("a section of another kind was accepted")
	}
	delete(all, StructureChecks)
	if err := CheckOutline(d, NewSet(all), KindTable, Outline{Parts: []OutlinePart{{Section: StructureChecks}}}); err == nil {
		t.Error("a section the session does not offer was accepted")
	}
}

func TestCheckCaution(t *testing.T) {
	d := structured()
	if err := CheckCaution(d, nil); err != nil {
		t.Fatalf("no caution: %v", err)
	}
	good := Caution{Owners: []string{"ada", "bob"}, Reason: "alpha.valid", Token: "0a1b"}
	if err := CheckCaution(d, &good); err != nil {
		t.Fatalf("a good caution: %v", err)
	}
	many := make([]string, MaxCautionOwners+1)
	for i := range many {
		many[i] = strings.Repeat("o", i+1)
	}
	for name, c := range map[string]Caution{
		"a reason the driver does not ship": {Owners: []string{"ada"}, Reason: "alpha.unknown", Token: "0a"},
		"a reason of another driver":        {Owners: []string{"ada"}, Reason: "beta.valid", Token: "0a"},
		"owners out of order":               {Owners: []string{"bob", "ada"}, Reason: "alpha.valid", Token: "0a"},
		"an owner given twice":              {Owners: []string{"ada", "ada"}, Reason: "alpha.valid", Token: "0a"},
		"an empty owner":                    {Owners: []string{""}, Reason: "alpha.valid", Token: "0a"},
		"an owner too long":                 {Owners: []string{strings.Repeat("o", CautionOwnerBytes+1)}, Reason: "alpha.valid", Token: "0a"},
		"too many owners":                   {Owners: many, Reason: "alpha.valid", Token: "0a"},
		"no token":                          {Reason: "alpha.valid"},
		"a token with other characters":     {Reason: "alpha.valid", Token: "0A-"},
		"a token too long":                  {Reason: "alpha.valid", Token: strings.Repeat("a", MaxCautionToken+1)},
	} {
		if err := CheckCaution(d, &c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
