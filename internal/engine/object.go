package engine

// Kind names a kind of container or object in an engine's tree.
//
// The kinds below are shared. A driver may use kinds of its own for what only
// its engine has; they carry the driver's identifier as a prefix, like an
// OwnFeature, and the core shows them as named groups without knowing them.
type Kind string

const (
	KindDatabase Kind = "database"
	KindSchema   Kind = "schema"
	KindTable    Kind = "table"
	KindView     Kind = "view"
)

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
	// Comment is the engine's stored comment on the object, if any.
	Comment string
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
	// Choices lists the allowed values of an enum or set column.
	Choices []string
	// Comment is the engine's stored comment on the column, if any.
	Comment string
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
