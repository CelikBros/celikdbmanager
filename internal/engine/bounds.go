package engine

import "unicode/utf8"

// The bounds of what List, Describe and Activity hand out. Each answer is
// bounded in the number of its entries and in the length of its texts, and the
// driver applies the bounds in the question it sends: the server sends at most
// one entry more than the bound (so that the driver can tell there were more),
// and texts already cut to a little over their bound (so that the driver can
// tell they were cut). Nothing past a bound is read and then dropped, but for
// that one entry and the few bytes of a text's last characters.
const (
	// ListPage is the most objects one List answers. A container that holds
	// more is read page by page (Listing.More, the after argument of List).
	ListPage = 5000
	// ListComment is the longest comment, in bytes, an Object of a listing
	// carries (Object.CommentCut).
	ListComment = 256
	// ColumnText is the longest type, default and comment, in bytes, a
	// Column of a description carries (Column.TypeCut, DefaultCut,
	// CommentCut).
	ColumnText = 1 << 10
	// MaxChoices is the most choices a Column carries (Column.ChoicesCut).
	MaxChoices = 1000
	// MaxActivity is the most statements one Activity answers
	// (Running.More).
	MaxActivity = 1000
	// ActivityText is the longest statement text, in bytes, an Activity
	// entry carries (Activity.StatementCut).
	ActivityText = 2 << 10
	// MaxCautionOwners is the most owners a Caution names
	// (Caution.OwnersCut); CautionOwnerBytes the longest name of one, which
	// is never cut; MaxCautionToken the longest token.
	MaxCautionOwners  = 32
	CautionOwnerBytes = 1 << 10
	MaxCautionToken   = 128
)

// Listing is one page of the objects inside a container (Session.List).
type Listing struct {
	// Objects are at most ListPage objects, ordered by name (see
	// Session.List).
	Objects []Object
	// More reports that objects whose names come after the last one follow:
	// List with that name as after answers the next page.
	More bool
}

// Running is the statements running on the server (Session.Activity).
type Running struct {
	// Entries are at most MaxActivity statements, the longest running
	// first.
	Entries []Activity
	// More reports that more statements run than Entries holds.
	More bool
}

// CutText shortens a text to at most limit bytes, at the start of a character,
// and reports whether it took anything off. A text that is not UTF-8 is cut at
// a byte that does not continue a character. No mark is added: the caller
// flags the cut (the Cut fields of Object, Column and Activity).
func CutText(s string, limit int) (string, bool) {
	if len(s) <= limit {
		return s, false
	}
	if limit < 0 {
		limit = 0
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit], true
}

// NameLess reports whether name a comes before name b in the order of every
// listing (Session.List): the order of their bytes, which for UTF-8 is the
// order of their characters' code points. It is Go's own order of strings,
// written out so that a driver and a test name the same rule.
func NameLess(a, b string) bool { return a < b }

// Operators returns every filter operator, in the order of their values.
func Operators() []Operator {
	return []Operator{OpEqual, OpNotEqual, OpLess, OpLessOrEqual, OpGreater, OpGreaterOrEqual,
		OpContains, OpStartsWith, OpIsNull, OpIsNotNull}
}
