package engine

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// The structure of an object is read in parts, each by a call of its own with
// its own bound and time limit, so that a part the engine cannot answer now (a
// lock, a refusal) leaves the others standing:
//
//   - Session.Kinds: the groups of objects directly inside a container, with
//     their counts (the tree's groups).
//   - Session.Outline: the sections one object has, with their counts (the
//     tree's parts of a table, the tabs of its editor).
//   - Session.Facts: what is known of one object as a whole (its owner, its
//     size, its comment), for the editor's heading and its properties.
//   - Session.Section: one page of one section, a table of rows whose columns
//     the driver declares (SectionInfo).
//
// Describe stays the reader of a relation's columns.
//
// A section is a feature. A shared section is the shared feature of the same
// name (StructureIndexes and the others below StructureRead); its columns are
// fixed here in part (sharedColumns, requiredColumns), so that the screens can
// rely on them, and a driver may add its own. A driver's own section is an
// OwnFeature, declared with its own title and columns. What an engine lacks is
// absent: a section the driver does not declare, or the session does not offer,
// is never in an outline, and asking for it is refused with CodeNotSupported.

// The bounds of what the structure reads hand out. As for List, the driver
// applies them in the question it sends where the server can (one entry more
// than the bound, a text one character over its bound), and nothing past a
// bound is read and then dropped but for that.
const (
	// SectionPageRows is the most rows one page of a section holds
	// (SectionPage.More, the after argument of Session.Section).
	SectionPageRows = 500
	// SectionPageBytes is the most bytes of cells and keys one page holds, as
	// RowSize counts them: a page whose next row would pass it ends before
	// that row, with More set. One row is at most MaxSectionColumns cells of
	// MaxCellText and CellNamesBytes and a reference each (about 80 KiB), so a
	// page passes the bound by less than that.
	SectionPageBytes = 8 << 20
	// MaxCellText is the longest text, in bytes, a Cell carries (Cell.Cut).
	MaxCellText = 2 << 10
	// MaxCellNames is the most names a Cell carries, and CellNamesBytes the
	// most bytes of them together (Cell.NamesCut). A name is never cut: the
	// list ends before the first name that does not fit.
	MaxCellNames   = 32
	CellNamesBytes = 2 << 10
	// MaxSectionColumns is the most columns a section declares.
	MaxSectionColumns = 16
	// MaxRowKey is the longest key, in bytes, a row of a section carries.
	MaxRowKey = 2 << 10
	// MaxFacts is the most facts one Facts answers, and FactsBytes the most
	// bytes of their keys and texts together (a long comment and the short
	// figures beside it fit; a driver gives the comment first).
	MaxFacts   = 64
	FactsBytes = 16 << 10
	// MaxOutline is the most parts one Outline answers.
	MaxOutline = 32
	// MaxKinds is the most groups one Kinds answers.
	MaxKinds = 32
	// MaxColumnKeys is the most keys a Column carries (Column.KeysCut).
	MaxColumnKeys = 8
)

// The time limits of every structure read and of Describe. The driver puts them
// on the server where the engine lets it; the context's deadline holds as well.
const (
	// StructureLockWait is how long a read waits for a lock another session
	// holds on the object before it answers CodeLocked.
	StructureLockWait = 2 * time.Second
	// StructureTimeout is how long one statement of a read may run before
	// the server stops it (CodeTimeLimit).
	StructureTimeout = 15 * time.Second
)

// CellKind says what a Cell holds and how the screens show it.
type CellKind string

const (
	// CellText: Text is a text of the engine's (a name, a comment).
	CellText CellKind = "text"
	// CellCode: Text is SQL as the engine writes it (an expression, a
	// definition).
	CellCode CellKind = "code"
	// CellNumber: Text is a whole number in decimal digits, with a leading
	// "-" when it is negative.
	CellNumber CellKind = "number"
	// CellBytes: Text is a size in bytes, as CellNumber writes it.
	CellBytes CellKind = "bytes"
	// CellFlag: Flag holds a yes or a no.
	CellFlag CellKind = "flag"
	// CellNames: Names holds a list of names (columns, roles), in the
	// engine's order.
	CellNames CellKind = "names"
	// CellRef: Ref names an object the screen can open.
	CellRef CellKind = "ref"
	// CellWord: Text is one word of a fixed list: a shared word of the
	// column (sharedWords), or one of the driver's own words, declared with
	// the column (SectionColumn.Words).
	CellWord CellKind = "word"
	// CellTime: Text is an instant in RFC 3339 form.
	CellTime CellKind = "time"
)

var cellKinds = map[CellKind]bool{CellText: true, CellCode: true, CellNumber: true, CellBytes: true, CellFlag: true,
	CellNames: true, CellRef: true, CellWord: true, CellTime: true}

// Cell is one value of a section or of a fact. Only the fields of its kind are
// set; Null says that the engine holds no value.
type Cell struct {
	Null bool
	// Text is at most MaxCellText bytes, cut at the start of a character
	// without a mark; Cut reports that it was cut.
	Text string
	Cut  bool
	Flag bool
	// Names holds at most MaxCellNames names of at most CellNamesBytes
	// together; NamesCut reports that there are more.
	Names    []string
	NamesCut bool
	Ref      *Ref
}

// TextCell is a text or code cell of s, cut to MaxCellText and flagged.
func TextCell(s string) Cell {
	t, cut := CutText(s, MaxCellText)
	return Cell{Text: t, Cut: cut}
}

// NumberCell is a number or bytes cell of n.
func NumberCell(n int64) Cell { return Cell{Text: strconv.FormatInt(n, 10)} }

// FlagCell is a flag cell.
func FlagCell(b bool) Cell { return Cell{Flag: b} }

// WordCell is a word cell.
func WordCell(w string) Cell { return Cell{Text: w} }

// NamesCell is a names cell of names, cut as CutNames cuts.
func NamesCell(names []string) Cell {
	n, cut := CutNames(names)
	if n == nil {
		n = []string{}
	}
	return Cell{Names: n, NamesCut: cut}
}

// RefCell is a reference cell.
func RefCell(r Ref) Cell { return Cell{Ref: &r} }

// TimeCell is a time cell of t.
func TimeCell(t time.Time) Cell { return Cell{Text: t.Format(time.RFC3339Nano)} }

// NullCell is a cell without a value.
func NullCell() Cell { return Cell{Null: true} }

// CutNames shortens a list of names to at most MaxCellNames names of at most
// CellNamesBytes together, keeping the first ones whole, and reports whether
// it took anything off.
func CutNames(names []string) ([]string, bool) {
	total := 0
	for i, n := range names {
		total += len(n)
		if i == MaxCellNames || total > CellNamesBytes {
			return names[:i], true
		}
	}
	return names, false
}

// CellSize is what a cell counts against SectionPageBytes: the bytes of its
// texts and names.
func CellSize(c Cell) int {
	n := len(c.Text)
	for _, name := range c.Names {
		n += len(name)
	}
	if c.Ref != nil {
		n += len(c.Ref.Name) + len(c.Ref.Kind)
		for _, p := range c.Ref.Path {
			n += len(p)
		}
	}
	return n
}

// RowSize is what a row counts against SectionPageBytes: its key and its cells.
func RowSize(r SectionRow) int {
	n := len(r.Key)
	for k, c := range r.Cells {
		n += len(k) + CellSize(c)
	}
	return n
}

// SectionColumn is one column of a section.
type SectionColumn struct {
	// Key names the column in every row's Cells. A shared key (sharedColumns)
	// has its fixed kind and the core's title; any other key starts with the
	// driver's identifier and a colon and has a Title.
	Key   string
	Kind  CellKind
	Title Text
	// Words are the driver's own words of a word column, each with the
	// driver's prefix and a title; a shared word column takes the shared
	// words (sharedWords) as well.
	Words []Word
}

// Word is one word a word column may hold.
type Word struct {
	Word  string
	Title Text
}

// SectionInfo declares one section.
type SectionInfo struct {
	// ID is the section's feature: a shared section (StructureIndexes,
	// StructureForeignKeys, StructureReferencing, StructureChecks) or one of
	// the driver's own features.
	ID Feature
	// Title is the section's name on the screens: the driver's text for its
	// own section; empty for a shared one, whose title is the core's.
	Title Text
	// Kinds are the kinds of object the section belongs to.
	Kinds []Kind
	// Columns are the section's columns in the order the screens show them.
	Columns []SectionColumn
}

// SectionRow is one row of a section.
type SectionRow struct {
	// Key is the row's place in the section's order, written by the driver:
	// at most MaxRowKey bytes of valid UTF-8, unique in the section. The
	// next page is asked for with the last row's key; the core never reads
	// it.
	Key string
	// Cells holds a cell for each column the row has a value or a NULL for,
	// by SectionColumn.Key. A shared section's required columns are in every
	// row.
	Cells map[string]Cell
}

// SectionPage is one page of a section.
type SectionPage struct {
	// Rows are at most SectionPageRows rows of at most SectionPageBytes, in the
	// order of their keys.
	Rows []SectionRow
	// More reports that rows follow the last one: Section with its key as
	// after answers the next page.
	More bool

	size int
}

// Add appends a row unless the page is full: SectionPageRows rows, or a size
// (RowSize) that the row would take past SectionPageBytes. It reports whether
// the row was added; when it was not, More is set, and the row is the first of
// the next page.
func (p *SectionPage) Add(r SectionRow) bool {
	n := RowSize(r)
	if len(p.Rows) == SectionPageRows || (len(p.Rows) > 0 && p.size+n > SectionPageBytes) {
		p.More = true
		return false
	}
	p.size += n
	p.Rows = append(p.Rows, r)
	return true
}

// KindCount is one group of objects directly inside a container: a kind the
// engine has at that place and how many objects of it there are. A kind the
// engine does not have is absent; one it has without objects is present with
// Count 0.
type KindCount struct {
	Kind  Kind
	Count int64
}

// Outline is the sections one object has, in the order of the driver's
// Sections, with their counts.
type Outline struct {
	Parts []OutlinePart
}

// OutlinePart is one section of an outline. Count is the number of rows the
// section answers, or nil where counting them is not cheap on this engine; the
// screens then show the part without a number.
type OutlinePart struct {
	Section Feature
	Count   *int64
}

// Fact is one thing known of an object as a whole.
type Fact struct {
	// Key names the fact: a shared key (sharedFacts), or one with the
	// driver's identifier and a colon.
	Key string
	// Kind is the kind of Value; a shared key has its fixed kind.
	Kind CellKind
	// Title is the driver's text for its own key; empty for a shared one.
	Title Text
	Value Cell
	// Heading asks that the fact be shown in the editor's heading line, not
	// only among the properties.
	Heading bool
	// Note says why Value is NULL when the engine has a value it could not
	// give: a shared note (NoteLocked, NoteTimeLimit, NoteDenied) or a text
	// of the driver's.
	Note string
}

// The shared notes of a Fact.
const (
	NoteLocked    = "locked"
	NoteTimeLimit = "time_limit"
	NoteDenied    = "denied"
)

var sharedNotes = map[string]bool{NoteLocked: true, NoteTimeLimit: true, NoteDenied: true}

// OwnKind gives a driver's own kind its texts.
type OwnKind struct {
	// Kind starts with the driver's identifier and a colon.
	Kind Kind
	// Title names one object of the kind, Group the tree's group of them.
	Title, Group Text
}

// sharedColumns are the column keys whose kind and title are fixed, in every
// section that uses them.
var sharedColumns = map[string]CellKind{
	"name":           CellText,
	"kind":           CellWord,
	"columns":        CellNames,
	"method":         CellText,
	"included":       CellNames,
	"predicate":      CellCode,
	"expression":     CellCode,
	"definition":     CellCode,
	"comment":        CellText,
	"target":         CellRef,
	"target_columns": CellNames,
	"source":         CellRef,
	"on_update":      CellWord,
	"on_delete":      CellWord,
}

// The shared words of a foreign key's actions.
var keyActions = []string{"no_action", "restrict", "cascade", "set_null", "set_default"}

// sharedWords are the words a shared word column may hold besides the driver's
// own.
var sharedWords = map[string][]string{
	"kind":      {"primary", "unique", "index"},
	"on_update": keyActions,
	"on_delete": keyActions,
}

// requiredColumns are the columns every row of a shared section carries.
var requiredColumns = map[Feature][]string{
	// An index: its name, primary, unique or index (or a word of the
	// driver's), and its key's parts in order: column names, or for a part
	// that is an expression the engine's text of it.
	StructureIndexes: {"name", "kind", "columns"},
	// A foreign key: its name, its columns, the table it points at and that
	// table's columns, in the same order.
	StructureForeignKeys: {"name", "columns", "target", "target_columns"},
	// A foreign key of another table that points at this one: its name, the
	// table it belongs to (source) and that table's columns, and this
	// table's columns they match.
	StructureReferencing: {"name", "source", "columns", "target_columns"},
	// A check constraint: its name, its expression, and the columns it
	// reads; columns is NULL where the engine does not say.
	StructureChecks: {"name", "expression", "columns"},
}

// sharedFacts are the fact keys whose kind and title are fixed.
var sharedFacts = map[string]CellKind{
	"owner":         CellText,
	"rows_estimate": CellNumber,
	"table_bytes":   CellBytes,
	"index_bytes":   CellBytes,
	"total_bytes":   CellBytes,
	"comment":       CellText,
	"created":       CellTime,
	"updated":       CellTime,
}

// SharedSections returns the shared sections, in the order of the feature
// table.
func SharedSections() []Feature {
	var out []Feature
	for _, f := range sharedFeatures {
		if _, ok := requiredColumns[f.ID]; ok {
			out = append(out, f.ID)
		}
	}
	return out
}

// RequiredColumns returns the columns every row of a shared section carries.
func RequiredColumns(id Feature) []string { return append([]string(nil), requiredColumns[id]...) }

// SharedColumns returns the shared column keys with their kinds.
func SharedColumns() map[string]CellKind {
	out := make(map[string]CellKind, len(sharedColumns))
	for k, v := range sharedColumns {
		out[k] = v
	}
	return out
}

// SharedWords returns the shared words of a shared word column.
func SharedWords(key string) []string { return append([]string(nil), sharedWords[key]...) }

// SharedFacts returns the shared fact keys with their kinds.
func SharedFacts() map[string]CellKind {
	out := make(map[string]CellKind, len(sharedFacts))
	for k, v := range sharedFacts {
		out[k] = v
	}
	return out
}

// SharedNotes returns the shared notes of a fact.
func SharedNotes() []string { return []string{NoteLocked, NoteTimeLimit, NoteDenied} }

// SectionOf returns the driver's declaration of a section.
func SectionOf(d Driver, id Feature) (SectionInfo, bool) {
	for _, s := range d.Sections() {
		if s.ID == id {
			return s, true
		}
	}
	return SectionInfo{}, false
}

func shippedKeys(d Driver) map[Text]bool {
	keys := make(map[Text]bool)
	texts := d.Texts()
	for key := range texts[Languages[0]] {
		ok := true
		for _, lang := range Languages {
			ok = ok && strings.TrimSpace(texts[lang][key]) != ""
		}
		if ok {
			keys[key] = true
		}
	}
	return keys
}

func ownName(id, name string) bool {
	return strings.HasPrefix(name, id+":") && len(name) > len(id)+1
}

// checkStructure refuses a driver whose sections or own kinds break the rules
// of SectionInfo and OwnKind, or use a text the driver does not ship.
func checkStructure(d Driver) error {
	id := d.Info().ID
	texts := shippedKeys(d)
	decl := d.Declaration()
	own := make(map[Feature]bool)
	for _, f := range d.OwnFeatures() {
		own[f.ID] = true
	}

	ownKinds := make(map[Kind]bool)
	for _, k := range d.OwnKinds() {
		switch {
		case !ownName(id, string(k.Kind)):
			return fmt.Errorf("driver %q declares its own kind %q without its %q prefix", id, k.Kind, id+":")
		case ownKinds[k.Kind]:
			return fmt.Errorf("driver %q declares its own kind %q twice", id, k.Kind)
		case !texts[k.Title] || !texts[k.Group]:
			return fmt.Errorf("driver %q declares its own kind %q without the texts of its title and group", id, k.Kind)
		}
		ownKinds[k.Kind] = true
	}

	declared := make(map[Feature]bool)
	for _, s := range d.Sections() {
		if declared[s.ID] {
			return fmt.Errorf("driver %q declares the section %q twice", id, s.ID)
		}
		declared[s.ID] = true
		_, shared := requiredColumns[s.ID]
		switch {
		case shared && s.Title != "":
			return fmt.Errorf("driver %q gives the shared section %q a title of its own", id, s.ID)
		case shared && !decl[s.ID].Available():
			return fmt.Errorf("driver %q declares the section %q, which it answers as not supported", id, s.ID)
		case !shared && !own[s.ID]:
			return fmt.Errorf("driver %q declares the section %q, which is neither a shared section nor one of its own features", id, s.ID)
		case !shared && !texts[s.Title]:
			return fmt.Errorf("driver %q declares its own section %q without the text of its title", id, s.ID)
		}
		if len(s.Kinds) == 0 {
			return fmt.Errorf("driver %q declares the section %q for no kind of object", id, s.ID)
		}
		for _, k := range s.Kinds {
			if !k.IsShared() && !ownKinds[k] {
				return fmt.Errorf("driver %q declares the section %q for the kind %q, which is neither shared nor its own", id, s.ID, k)
			}
		}
		if len(s.Columns) == 0 || len(s.Columns) > MaxSectionColumns {
			return fmt.Errorf("driver %q declares the section %q with %d columns, not 1 to %d", id, s.ID, len(s.Columns), MaxSectionColumns)
		}
		keys := make(map[string]bool)
		for _, c := range s.Columns {
			if keys[c.Key] {
				return fmt.Errorf("driver %q declares the column %q of the section %q twice", id, c.Key, s.ID)
			}
			keys[c.Key] = true
			if kind, ok := sharedColumns[c.Key]; ok {
				if c.Kind != kind || c.Title != "" {
					return fmt.Errorf("driver %q declares the shared column %q of the section %q as %q with a title %q; it is %q, and its title is the core's",
						id, c.Key, s.ID, c.Kind, c.Title, kind)
				}
			} else {
				switch {
				case !ownName(id, c.Key):
					return fmt.Errorf("driver %q declares the column %q of the section %q without its %q prefix", id, c.Key, s.ID, id+":")
				case !cellKinds[c.Kind]:
					return fmt.Errorf("driver %q declares the column %q of the section %q of the unknown kind %q", id, c.Key, s.ID, c.Kind)
				case !texts[c.Title]:
					return fmt.Errorf("driver %q declares the column %q of the section %q without the text of its title", id, c.Key, s.ID)
				}
			}
			if len(c.Words) > 0 && c.Kind != CellWord {
				return fmt.Errorf("driver %q gives words to the column %q of the section %q, which is not a word column", id, c.Key, s.ID)
			}
			words := make(map[string]bool)
			for _, w := range c.Words {
				switch {
				case !ownName(id, w.Word):
					return fmt.Errorf("driver %q declares the word %q of the column %q without its %q prefix", id, w.Word, c.Key, id+":")
				case words[w.Word]:
					return fmt.Errorf("driver %q declares the word %q of the column %q twice", id, w.Word, c.Key)
				case !texts[w.Title]:
					return fmt.Errorf("driver %q declares the word %q of the column %q without the text of its title", id, w.Word, c.Key)
				}
				words[w.Word] = true
			}
		}
		for _, key := range requiredColumns[s.ID] {
			if !keys[key] {
				return fmt.Errorf("driver %q declares the shared section %q without its column %q", id, s.ID, key)
			}
		}
	}
	for _, sid := range SharedSections() {
		if decl[sid].Available() && !declared[sid] {
			return fmt.Errorf("driver %q answers for the section %q and does not declare it", id, sid)
		}
	}
	return nil
}

// CheckCell reports how a cell breaks the rules of its kind and of the bounds,
// or nil.
func CheckCell(kind CellKind, c Cell) error {
	if c.Null {
		if c.Text != "" || c.Cut || c.Flag || c.Names != nil || c.NamesCut || c.Ref != nil {
			return fmt.Errorf("a NULL cell holds a value")
		}
		return nil
	}
	if len(c.Text) > MaxCellText || !utf8.ValidString(c.Text) {
		return fmt.Errorf("a cell's text is %d bytes or not UTF-8", len(c.Text))
	}
	if total := CellSize(Cell{Names: c.Names}); len(c.Names) > MaxCellNames || total > CellNamesBytes {
		return fmt.Errorf("a cell holds %d names of %d bytes", len(c.Names), total)
	}
	switch kind {
	case CellText, CellCode:
	case CellNumber, CellBytes:
		if _, err := strconv.ParseInt(c.Text, 10, 64); err != nil {
			return fmt.Errorf("a number cell holds %q", c.Text)
		}
	case CellFlag:
	case CellNames:
		if c.Names == nil {
			return fmt.Errorf("a names cell holds no list")
		}
	case CellRef:
		if c.Ref == nil || c.Ref.Name == "" {
			return fmt.Errorf("a reference cell names nothing")
		}
	case CellWord:
		if c.Text == "" {
			return fmt.Errorf("a word cell holds no word")
		}
	case CellTime:
		if _, err := time.Parse(time.RFC3339Nano, c.Text); err != nil {
			return fmt.Errorf("a time cell holds %q", c.Text)
		}
	default:
		return fmt.Errorf("the kind %q is unknown", kind)
	}
	if kind != CellText && kind != CellCode && c.Cut {
		return fmt.Errorf("a %s cell is marked cut", kind)
	}
	return nil
}

// CheckSectionPage reports how one page of a section breaks the contract: rows
// or bytes past the bounds, a key missing, repeated, too long or out of order
// (after the page's after), a column the section does not declare, a required
// column missing, a cell against its column's kind, a word that is neither
// shared nor declared.
func CheckSectionPage(d Driver, id Feature, after string, page SectionPage) error {
	info, ok := SectionOf(d, id)
	if !ok {
		return fmt.Errorf("the section %q is not declared", id)
	}
	if len(page.Rows) > SectionPageRows {
		return fmt.Errorf("the page holds %d rows", len(page.Rows))
	}
	cols := make(map[string]SectionColumn)
	for _, c := range info.Columns {
		cols[c.Key] = c
	}
	size, last := 0, after
	for i, r := range page.Rows {
		if r.Key == "" || len(r.Key) > MaxRowKey || !utf8.ValidString(r.Key) {
			return fmt.Errorf("row %d has the key %q", i, r.Key)
		}
		if !(last < r.Key) {
			return fmt.Errorf("row %d's key %q does not come after %q", i, r.Key, last)
		}
		last = r.Key
		if i > 0 && size+RowSize(r) > SectionPageBytes {
			return fmt.Errorf("the page passes %d bytes at row %d", SectionPageBytes, i)
		}
		size += RowSize(r)
		for _, key := range requiredColumns[id] {
			if _, ok := r.Cells[key]; !ok {
				return fmt.Errorf("row %d has no cell %q", i, key)
			}
		}
		for key, cell := range r.Cells {
			col, ok := cols[key]
			if !ok {
				return fmt.Errorf("row %d has the undeclared cell %q", i, key)
			}
			if err := CheckCell(col.Kind, cell); err != nil {
				return fmt.Errorf("row %d, cell %q: %v", i, key, err)
			}
			if col.Kind == CellWord && !cell.Null && !knownWord(col, cell.Text) {
				return fmt.Errorf("row %d, cell %q: the word %q is neither shared nor declared", i, key, cell.Text)
			}
		}
	}
	return nil
}

func knownWord(col SectionColumn, w string) bool {
	for _, s := range sharedWords[col.Key] {
		if s == w {
			return true
		}
	}
	for _, o := range col.Words {
		if o.Word == w {
			return true
		}
	}
	return false
}

// CheckFacts reports how the facts of one object break the contract.
func CheckFacts(d Driver, facts []Fact) error {
	id := d.Info().ID
	if len(facts) > MaxFacts {
		return fmt.Errorf("%d facts", len(facts))
	}
	texts := shippedKeys(d)
	seen := make(map[string]bool)
	total := 0
	for _, f := range facts {
		total += len(f.Key) + len(f.Title) + len(f.Note) + CellSize(f.Value)
		if total > FactsBytes {
			return fmt.Errorf("the facts pass %d bytes at %q", FactsBytes, f.Key)
		}
		if seen[f.Key] {
			return fmt.Errorf("the fact %q is given twice", f.Key)
		}
		seen[f.Key] = true
		if kind, ok := sharedFacts[f.Key]; ok {
			if f.Kind != kind || f.Title != "" {
				return fmt.Errorf("the shared fact %q is given as %q with a title %q", f.Key, f.Kind, f.Title)
			}
		} else if !ownName(id, f.Key) || !texts[f.Title] || !cellKinds[f.Kind] {
			return fmt.Errorf("the fact %q is not the driver's own with a title it ships and a known kind", f.Key)
		}
		if f.Note != "" && !sharedNotes[f.Note] && !(strings.HasPrefix(f.Note, id+".") && texts[Text(f.Note)]) {
			return fmt.Errorf("the fact %q has the note %q, which is neither shared nor a text the driver ships", f.Key, f.Note)
		}
		if f.Note != "" && !f.Value.Null {
			return fmt.Errorf("the fact %q has a note and a value", f.Key)
		}
		if err := CheckCell(f.Kind, f.Value); err != nil {
			return fmt.Errorf("the fact %q: %v", f.Key, err)
		}
	}
	return nil
}

// CheckCaution reports how a relation's caution breaks the contract; a nil
// caution breaks nothing.
func CheckCaution(d Driver, c *Caution) error {
	if c == nil {
		return nil
	}
	id := d.Info().ID
	if !strings.HasPrefix(string(c.Reason), id+".") || !shippedKeys(d)[c.Reason] {
		return fmt.Errorf("the caution's reason %q is not a text the driver ships", c.Reason)
	}
	if len(c.Owners) > MaxCautionOwners {
		return fmt.Errorf("the caution names %d owners", len(c.Owners))
	}
	for i, o := range c.Owners {
		if o == "" || len(o) > CautionOwnerBytes {
			return fmt.Errorf("the caution's owner %d is empty or longer than %d bytes", i, CautionOwnerBytes)
		}
		if i > 0 && !NameLess(c.Owners[i-1], o) {
			return fmt.Errorf("the caution's owners are not in order, or given twice, at %q", o)
		}
	}
	if c.Token == "" || len(c.Token) > MaxCautionToken || strings.Trim(c.Token, "abcdefghijklmnopqrstuvwxyz0123456789") != "" {
		return fmt.Errorf("the caution's token %q is not 1 to %d letters and digits", c.Token, MaxCautionToken)
	}
	return nil
}

// CheckKinds reports how the groups of a container break the contract.
func CheckKinds(d Driver, kinds []KindCount) error {
	if len(kinds) > MaxKinds {
		return fmt.Errorf("%d groups", len(kinds))
	}
	own := make(map[Kind]bool)
	for _, k := range d.OwnKinds() {
		own[k.Kind] = true
	}
	seen := make(map[Kind]bool)
	for _, k := range kinds {
		switch {
		case seen[k.Kind]:
			return fmt.Errorf("the group %q is given twice", k.Kind)
		case !k.Kind.IsShared() && !own[k.Kind]:
			return fmt.Errorf("the group %q is neither a shared kind nor one the driver declares", k.Kind)
		case k.Count < 0:
			return fmt.Errorf("the group %q counts %d", k.Kind, k.Count)
		}
		seen[k.Kind] = true
	}
	return nil
}

// CheckOutline reports how an object's outline breaks the contract: a part that
// is not a section the driver declares for the object's kind and the session
// offers, a part given twice or out of the driver's order, a negative count.
func CheckOutline(d Driver, set Set, kind Kind, o Outline) error {
	if len(o.Parts) > MaxOutline {
		return fmt.Errorf("%d parts", len(o.Parts))
	}
	order := make(map[Feature]int)
	for i, s := range d.Sections() {
		for _, k := range s.Kinds {
			if k == kind {
				order[s.ID] = i + 1
			}
		}
	}
	last := 0
	for _, p := range o.Parts {
		at := order[p.Section]
		switch {
		case at == 0:
			return fmt.Errorf("the part %q is not a section of a %s", p.Section, kind)
		case !set.Has(p.Section):
			return fmt.Errorf("the part %q is a section the session does not offer", p.Section)
		case at <= last:
			return fmt.Errorf("the part %q is given twice or out of order", p.Section)
		case p.Count != nil && *p.Count < 0:
			return fmt.Errorf("the part %q counts %d", p.Section, *p.Count)
		}
		last = at
	}
	return nil
}
