package engine

// Kind names a kind of container or object in an engine's tree.
//
// The kinds below are shared. A driver may use kinds of its own for what only
// its engine has; they carry the driver's identifier as a prefix, like an
// OwnFeature, and the core shows them as named groups without knowing them.
type Kind string

const (
	KindDatabase  Kind = "database"
	KindSchema    Kind = "schema"
	KindTable     Kind = "table"
	KindView      Kind = "view"
	KindSequence  Kind = "sequence"
	KindFunction  Kind = "function"
	KindProcedure Kind = "procedure"
	// KindTrigger is code the engine runs on a change of a table's rows; it
	// belongs to the table (DefinitionKind.OnTable).
	KindTrigger Kind = "trigger"
)

// SharedKinds returns the shared kinds.
func SharedKinds() []Kind {
	return []Kind{KindDatabase, KindSchema, KindTable, KindView, KindSequence, KindFunction, KindProcedure, KindTrigger}
}

// IsShared reports whether k is one of the shared kinds.
func (k Kind) IsShared() bool {
	for _, s := range SharedKinds() {
		if s == k {
			return true
		}
	}
	return false
}

// Path names a container: one name per level of the driver's Hierarchy,
// outermost first. The empty path is the server itself. Names are exactly as
// the engine stores them; quoting is the driver's work.
type Path []string

// Ref names one object inside a container.
type Ref struct {
	Path Path
	Kind Kind
	Name string
}

// Object is one entry of the tree.
type Object struct {
	Ref Ref
	// Container reports whether the entry can be opened with List.
	Container bool
	// Comment is the engine's stored comment on the object, if any: at most
	// ListComment bytes of it, cut at the start of a character, without a
	// mark.
	Comment string
	// CommentCut reports that Comment holds only the beginning of the
	// stored comment.
	CommentCut bool
}

// Relation describes a table or view.
type Relation struct {
	Ref     Ref
	Columns []Column
	// Key names the columns that identify one row: the primary key, or else
	// a unique key none of whose columns may be null. Without a key the rows
	// cannot be addressed one by one and the grid does not edit them.
	Key []string
	// Comment is the engine's stored comment on the relation, if any.
	Comment string
	// Caution is set when reading the relation's rows would run, with the
	// reader's rights, what another account wrote; nil otherwise. A Read or
	// a Count of the relation is then refused with CodeCaution unless it
	// carries the caution's Token (ReadRequest.Acknowledged).
	Caution *Caution
	// Edit says whether the relation's rows can be inserted, changed and
	// deleted one by one (Session.Plan), and if not, why. It is given by
	// Describe where the session offers DataChange, and is zero otherwise.
	Edit Editing
}

// Caution warns that reading a relation's rows may run code another account
// wrote, with the rights of the reader: a function in a view, a policy, an
// index expression, a generated column, a child table of theirs. Which
// readers and which objects it covers is the engine's matter; each driver
// says what it looks at, and the conformance suite proves it on the real
// engine. Where the driver could not find out within its own bounds or its
// time limit, the caution applies all the same, and Reason says so.
//
// The caution is for one moment: the driver computes it again, under the
// read's own lock where the engine has one, for every Read and Count that
// carries its Token, and refuses unless it is the same. The core keeps no
// acknowledgement.
type Caution struct {
	// Owners are the accounts whose code a read may run, as the engine
	// names them, at most MaxCautionOwners, each at most CautionOwnerBytes
	// and never cut, in the order of NameLess; OwnersCut reports that there
	// are more. Owners may be empty where the driver could not find them out
	// (Reason says so).
	Owners    []string
	OwnersCut bool
	// Reason is a text the driver ships (Driver.Texts) that says why the
	// caution applies.
	Reason Text
	// Token names this caution: the relation, the reason and the whole set
	// of owners, as the driver found them. It is at most MaxCautionToken
	// bytes of the letters a-z and the digits 0-9.
	Token string
}

// TypeClass is how the grid shows and edits a column. The engine's own type name
// stays in Column.Type; the class only picks the cell.
type TypeClass int

const (
	// ClassOther is shown as the text the engine renders and is not edited
	// in the cell. It is the zero value on purpose: a type the driver does
	// not classify is never edited by guesswork.
	ClassOther TypeClass = iota
	ClassText
	ClassInteger
	ClassDecimal
	ClassFloat
	ClassBoolean
	ClassDate
	ClassTime
	ClassDateTime
	// ClassDateTimeZone is a date and time that the engine stores as an
	// instant and shows in a time zone.
	ClassDateTimeZone
	ClassInterval
	ClassBinary
	ClassJSON
	ClassUUID
	// ClassEnum takes one of Column.Choices; ClassSet takes any number.
	ClassEnum
	ClassSet
	ClassArray
)

// Column describes one column of a relation or of a result.
//
// In a description (Describe, and the columns of a Read) the texts Type,
// Default and Comment are each at most ColumnText bytes, cut at the start of a
// character without a mark, and the matching Cut field says when one was cut;
// Choices holds at most MaxChoices entries. A console's result columns carry
// only Name, Type, Class and Nullable, and no Filters.
type Column struct {
	Name string
	// Type is the type exactly as the engine writes it.
	Type  string
	Class TypeClass
	// Nullable reports whether the column may hold NULL. For a result column
	// whose origin the engine does not report it is true.
	Nullable bool
	// Default is the default expression as the engine stores it; nil when
	// the column has none.
	Default *string
	// Generated reports that the engine computes the value: the grid does
	// not offer it for editing.
	Generated bool
	// Choices lists the allowed values of an enum or set column, in the
	// engine's order.
	Choices []string
	// Comment is the engine's stored comment on the column, if any.
	Comment string

	// TypeCut, DefaultCut and CommentCut report that Type, Default or
	// Comment holds only the beginning of the engine's text; ChoicesCut that
	// the column has more choices than Choices holds.
	TypeCut, DefaultCut, CommentCut, ChoicesCut bool

	// Filters are the operators a ReadRequest's or a CountRequest's
	// Condition may use on this column, in the order of Operators. A
	// condition with any other operator is refused with CodeNotSupported
	// before anything is sent to the server. The driver answers from the
	// same code that writes the condition, so the two cannot disagree.
	Filters []Operator
	// Sortable reports that a ReadRequest may sort by this column. A sort by
	// a column that is not is refused with CodeNotSupported before anything
	// is sent to the server.
	Sortable bool

	// The fields below are given by Describe only.

	// Identity says how the engine numbers the column by itself: "" when it
	// does not, else IdentityAlways, IdentityByDefault or IdentityAuto.
	Identity string
	// Expression is the expression a generated column is computed from, at
	// most ColumnText bytes of it, cut at the start of a character without a
	// mark (ExpressionCut); nil when the column is not generated or the
	// engine does not say.
	Expression    *string
	ExpressionCut bool
	// Stored reports that a generated column's values are stored, not
	// computed when read.
	Stored bool
	// Collation and Charset are the column's collation and character set
	// as the engine names them, where the engine gives the column one; ""
	// otherwise. Each engine bounds these names itself.
	Collation string
	Charset   string
	// Keys are the primary, unique and foreign keys the column takes part
	// in, at most MaxColumnKeys of them; KeysCut reports that there are more.
	Keys    []ColumnKey
	KeysCut bool
	// Settable says what a change may give the column. It is given by
	// Describe where the session offers DataChange, and is zero otherwise.
	Settable Settable
}

// The values of Column.Identity.
const (
	// IdentityAlways: the engine always gives the value; one given in an
	// insert is refused unless the statement says to override it.
	IdentityAlways = "always"
	// IdentityByDefault: the engine gives the value when none is given.
	IdentityByDefault = "by_default"
	// IdentityAuto: the engine's own counter gives the value when none (or,
	// as the engine decides, a zero or a NULL) is given.
	IdentityAuto = "auto"
)

// The values of ColumnKey.Kind.
const (
	KeyPrimary = "primary"
	KeyUnique  = "unique"
	KeyForeign = "foreign"
)

// ColumnKey is one key a column takes part in.
type ColumnKey struct {
	// Kind is KeyPrimary, KeyUnique or KeyForeign.
	Kind string
	// Constraint is the key's name as the engine stores it.
	Constraint string
	// Target is the table a foreign key points at, and TargetColumn the
	// column of it this column matches; nil and "" for the other kinds.
	Target       *Ref
	TargetColumn string
}

// Accepts reports whether op is among the column's Filters.
func (c Column) Accepts(op Operator) bool {
	for _, f := range c.Filters {
		if f == op {
			return true
		}
	}
	return false
}

// Value is one cell.
//
// NULL and the empty text are different values and stay different everywhere.
// Numbers travel as text, exactly as the engine renders them, so that no digit
// is lost on the way to the screen.
type Value struct {
	Null bool
	// Text is the value as text. For a binary value it is empty and the
	// bytes are fetched separately.
	Text string
	// Binary reports that the value is bytes, not text.
	Binary bool
	// Size is the full length of the value in bytes.
	Size int64
	// Truncated reports that Text holds only the beginning of the value
	// because it is longer than the request's cell limit.
	Truncated bool
}
