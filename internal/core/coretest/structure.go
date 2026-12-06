package coretest

import (
	"context"
	"fmt"
	"strings"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The stub's structure. Every shared section is declared for tables, with an
// own column and an own word on the indexes, and the stub's own feature
// "stub:pages" is a section of its own; the kind "stub:shelf" is the stub's
// own. The table "t" has two indexes, one foreign key, no check, three pages,
// and referencing keys it does not count; the relation "crowd" has sections
// whose pages pass any answer's budget (CrowdRows rows, each with every
// column's cell of engine.MaxCellText bytes of "<", which the API writes as
// six bytes each); "wait" waits for its context, "locked" answers
// engine.CodeLocked, and "undescribed" an error the core must not pass on.
const (
	// KindShelf is the stub's own kind.
	KindShelf engine.Kind = ID + ":shelf"
	// SectionPages is the stub's own section.
	SectionPages engine.Feature = ID + ":pages"
	// CrowdRows is how many rows each section of "crowd" has.
	CrowdRows = 2000
	// NarrowUser signs in to a session that does not offer the checks
	// section, though the driver declares it; its Outline still names it,
	// as a driver that forgets the session's answer would. Nor does it offer
	// changes of rows or of a table's structure.
	NarrowUser = "narrow"
)

func shared(id engine.Feature, extra ...engine.SectionColumn) engine.SectionInfo {
	s := engine.SectionInfo{ID: id, Kinds: []engine.Kind{engine.KindTable}}
	for _, key := range engine.RequiredColumns(id) {
		s.Columns = append(s.Columns, engine.SectionColumn{Key: key, Kind: engine.SharedColumns()[key]})
	}
	s.Columns = append(s.Columns, extra...)
	return s
}

func (Driver) Sections() []engine.SectionInfo {
	idx := shared(engine.StructureIndexes, engine.SectionColumn{Key: "definition", Kind: engine.CellCode},
		engine.SectionColumn{Key: ID + ":size", Kind: engine.CellBytes, Title: "stub.size"})
	idx.Columns[1].Words = []engine.Word{{Word: ID + ":hash", Title: "stub.hash"}}
	idx.Kinds = append(idx.Kinds, KindShelf)
	return []engine.SectionInfo{
		idx,
		shared(engine.StructureForeignKeys, engine.SectionColumn{Key: "on_delete", Kind: engine.CellWord}),
		shared(engine.StructureReferencing),
		shared(engine.StructureChecks),
		{ID: SectionPages, Title: "stub.pages", Kinds: []engine.Kind{engine.KindTable},
			Columns: []engine.SectionColumn{{Key: "name", Kind: engine.CellText}, {Key: ID + ":size", Kind: engine.CellBytes, Title: "stub.size"}}},
	}
}

func (Driver) OwnKinds() []engine.OwnKind {
	return []engine.OwnKind{{Kind: KindShelf, Title: "stub.shelf", Group: "stub.shelves"}}
}

func locked() error {
	return &engine.Error{Code: engine.CodeLocked, Message: "canceling statement due to lock timeout", State: "55P03", Position: -1}
}

// structureCall answers the special names every structure call shares.
func (s *Session) structureCall(ctx context.Context, name string) (bool, error) {
	switch name {
	case "wait":
		s.wait(ctx)
		return true, stopped()
	case "locked":
		return true, locked()
	case "undescribed":
		return true, undescribed()
	}
	return false, nil
}

func (s *Session) Kinds(ctx context.Context, parent engine.Path) ([]engine.KindCount, error) {
	if len(parent) == 1 {
		if done, err := s.structureCall(ctx, parent[0]); done {
			return nil, err
		}
	}
	switch {
	case len(parent) == 1 && parent[0] == "app":
		return []engine.KindCount{{Kind: engine.KindTable, Count: 1}, {Kind: engine.KindView, Count: 1}, {Kind: KindShelf, Count: 0}}, nil
	case len(parent) == 1 && parent[0] == "crowd":
		return []engine.KindCount{{Kind: engine.KindTable, Count: Crowd}}, nil
	}
	return nil, notFound("the container")
}

func count(n int64) *int64 { return &n }

func (s *Session) Outline(ctx context.Context, obj engine.Ref) (engine.Outline, error) {
	if done, err := s.structureCall(ctx, obj.Name); done {
		return engine.Outline{}, err
	}
	switch obj.Name {
	case "t":
		return engine.Outline{Parts: []engine.OutlinePart{
			{Section: engine.StructureIndexes, Count: count(2)},
			{Section: engine.StructureForeignKeys, Count: count(1)},
			{Section: engine.StructureReferencing},
			{Section: engine.StructureChecks, Count: count(0)},
			{Section: SectionPages, Count: count(3)},
		}}, nil
	case "v":
		return engine.Outline{Parts: []engine.OutlinePart{}}, nil
	case "crowd":
		return engine.Outline{Parts: []engine.OutlinePart{{Section: engine.StructureIndexes, Count: count(CrowdRows)}}}, nil
	}
	return engine.Outline{}, notFound("the object")
}

func (s *Session) Facts(ctx context.Context, obj engine.Ref) ([]engine.Fact, error) {
	if done, err := s.structureCall(ctx, obj.Name); done {
		return nil, err
	}
	switch obj.Name {
	case "t":
		return []engine.Fact{
			{Key: "owner", Kind: engine.CellText, Value: engine.TextCell("ada"), Heading: true},
			{Key: "rows_estimate", Kind: engine.CellNumber, Value: engine.NumberCell(48210), Heading: true},
			{Key: "table_bytes", Kind: engine.CellBytes, Value: engine.NullCell(), Note: engine.NoteLocked},
			{Key: "comment", Kind: engine.CellText, Value: engine.TextCell("a table <of> \"ours\"")},
			{Key: ID + ":engine", Kind: engine.CellText, Title: "stub.engine", Value: engine.TextCell("paper"), Heading: true},
			{Key: ID + ":unread", Kind: engine.CellText, Title: "stub.engine", Value: engine.NullCell(), Note: "stub.unread"},
		}, nil
	case "v":
		return []engine.Fact{{Key: "owner", Kind: engine.CellText, Value: engine.TextCell("ada")}}, nil
	case "crowd":
		// As many facts as the contract allows, their texts as long as it
		// allows together, every byte one the API writes as six.
		facts := make([]engine.Fact, engine.MaxFacts)
		each := engine.FactsBytes/engine.MaxFacts - len("stub:f00") - len("stub.engine")
		for i := range facts {
			facts[i] = engine.Fact{Key: fmt.Sprintf("%s:f%02d", ID, i), Kind: engine.CellText, Title: "stub.engine",
				Value: engine.Cell{Text: strings.Repeat("<", each)}}
		}
		return facts, nil
	case "flood":
		// More facts than the contract allows, of more bytes: what the core
		// writes must still hold to the contract.
		facts := make([]engine.Fact, 2*engine.MaxFacts)
		for i := range facts {
			facts[i] = engine.Fact{Key: fmt.Sprintf("%s:f%03d", ID, i), Kind: engine.CellText, Title: "stub.engine",
				Value: engine.Cell{Text: strings.Repeat("<", engine.FactsBytes/engine.MaxFacts)}}
		}
		return facts, nil
	}
	return nil, notFound("the object")
}

func (s *Session) Section(ctx context.Context, obj engine.Ref, section engine.Feature, after string) (engine.SectionPage, error) {
	var page engine.SectionPage
	if done, err := s.structureCall(ctx, obj.Name); done {
		return page, err
	}
	info, ok := engine.SectionOf(s.driver, section)
	if !ok || !s.Features().Has(section) {
		return page, &engine.Error{Code: engine.CodeNotSupported, Message: "the stub has no such section", Position: -1}
	}
	var rows []engine.SectionRow
	switch {
	case obj.Name == "crowd":
		big := strings.Repeat("<", engine.MaxCellText)
		names := strings.Repeat("<", engine.CellNamesBytes)
		for i := range CrowdRows {
			cells := map[string]engine.Cell{}
			for _, c := range info.Columns {
				switch c.Kind {
				case engine.CellNames:
					cells[c.Key] = engine.Cell{Names: []string{names}}
				case engine.CellRef:
					cells[c.Key] = engine.RefCell(engine.Ref{Path: engine.Path{big}, Kind: engine.KindTable, Name: big})
				case engine.CellWord:
					cells[c.Key] = engine.WordCell("primary")
				case engine.CellBytes:
					cells[c.Key] = engine.NumberCell(int64(i))
				default:
					cells[c.Key] = engine.Cell{Text: big}
				}
			}
			rows = append(rows, engine.SectionRow{Key: fmt.Sprintf("%05d", i), Cells: cells})
		}
	case obj.Name == "t" && section == engine.StructureIndexes:
		rows = []engine.SectionRow{
			{Key: "a", Cells: map[string]engine.Cell{"name": engine.TextCell("t_pkey"), "kind": engine.WordCell("primary"),
				"columns": engine.NamesCell([]string{"id"}), "definition": engine.TextCell("PRIMARY KEY (id)"),
				ID + ":size": engine.NumberCell(8192)}},
			{Key: "b", Cells: map[string]engine.Cell{"name": engine.TextCell("t_name_hash"), "kind": engine.WordCell(ID + ":hash"),
				"columns": engine.NamesCell([]string{"name"}), "definition": engine.NullCell(), ID + ":size": engine.NumberCell(0)}},
		}
	case obj.Name == "t" && section == engine.StructureForeignKeys:
		rows = []engine.SectionRow{{Key: "a", Cells: map[string]engine.Cell{"name": engine.TextCell("t_parent"),
			"columns": engine.NamesCell([]string{"parent"}), "target": engine.RefCell(engine.Ref{Path: obj.Path, Kind: engine.KindTable, Name: "t"}),
			"target_columns": engine.NamesCell([]string{"id"}), "on_delete": engine.WordCell("cascade")}}}
	case obj.Name == "t" && section == engine.StructureReferencing:
		rows = []engine.SectionRow{{Key: "a", Cells: map[string]engine.Cell{"name": engine.TextCell("t_parent"),
			"source":  engine.RefCell(engine.Ref{Path: obj.Path, Kind: engine.KindTable, Name: "t"}),
			"columns": engine.NamesCell([]string{"parent"}), "target_columns": engine.NamesCell([]string{"id"})}}}
	case obj.Name == "t" && section == engine.StructureChecks:
	case obj.Name == "t" && section == SectionPages:
		for i := range 3 {
			rows = append(rows, engine.SectionRow{Key: fmt.Sprint(i), Cells: map[string]engine.Cell{
				"name": engine.TextCell(fmt.Sprintf("page %d", i)), ID + ":size": engine.NumberCell(8192)}})
		}
	default:
		return page, notFound("the object")
	}
	for _, r := range rows {
		if after != "" && r.Key <= after {
			continue
		}
		if !page.Add(r) {
			break
		}
	}
	return page, nil
}
