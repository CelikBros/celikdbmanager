package engine

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Changes of a table's structure go through plan, show, run, as changes of rows
// do (docs/DRIVER-MODEL.md, "Changes: plan, show, run"):
//
//  1. The screen asks for what a form needs (Tables.TableForm: the column
//     types, the engine's own choices) and for the table as it is now
//     (Tables.TableDef), in the terms a request uses.
//  2. Plan. The core hands a TableRequest, one table and a list of
//     operations in order, to Tables.PlanTable. The driver reads the table
//     again, holds the request to it (CheckTableRequest), writes the
//     statements, and answers a TableChange whose Plan is what the person is
//     shown: the exact statements, each with its effect, whether the plan is
//     all-or-nothing, and the notes the driver must say before it runs.
//  3. Run. The core keeps the TableChange and runs it by its identity: the
//     browser never sends SQL back. TableChange.Run reads the table again,
//     refuses with CodeStructureChanged when it is no longer what the plan was
//     made from, writes the statements again and refuses where they are not
//     exactly the plan's, and then sends exactly the plan's statements, once.
//
// Every operation that changes or drops a part of the table that exists
// carries that part as the page read it (the Was fields of TableOp). Where
// the table no longer holds the part exactly so, the plan is refused with
// CodeStructureChanged, at plan time and again at run time.
//
// The core never writes SQL and never names an engine. Text the person writes
// that becomes part of a statement (a default's expression, a check's
// condition, an index's condition) is read by the driver with its own reading
// of the engine's SQL and taken only when it is one expression: balanced, with
// no statement end, no comment and nothing that leaves the place it is written
// into; the driver writes it in parentheses of its own. Text the driver cannot
// tell is refused, never passed on. A literal default is a value the driver
// quotes itself; names are always quoted by the driver.

// The structure-change features.
const (
	// StructureChange: tables, their columns, constraints and indexes can
	// be made, changed and dropped (Tables), each change planned, shown as
	// SQL and run by its plan.
	StructureChange Feature = "structure.change"
	// StructureColumnPlace: a column can be put at a chosen place among the
	// table's columns (ColumnPlace).
	StructureColumnPlace Feature = "structure.column_place"
	// StructureIndexCondition: an index can hold only the rows that meet a
	// condition (IndexDef.Condition).
	StructureIndexCondition Feature = "structure.index_condition"
	// StructureIndexPrefix: an index can hold only the beginning of a
	// column's values (IndexPart.Length).
	StructureIndexPrefix Feature = "structure.index_prefix"
	// StructureIndexRename: an index can be renamed (OpRenameIndex).
	StructureIndexRename Feature = "structure.index_rename"
)

// StructureRunTimeout is the time limit a run of a structure change gets when
// the request names none. The core sets the limit (TableRequest.Timeout).
const StructureRunTimeout = 5 * time.Minute

// Bounds of a structure change.
const (
	// MaxTableOps is the most operations one request holds.
	MaxTableOps = 64
	// MaxTableColumns is the most columns a table of a request or a
	// description holds: more than any of the program's engines allows
	// (4096 at most among their documented limits). Each driver holds its
	// engine's own bound.
	MaxTableColumns = 4096
	// MaxTableParts is the most constraints, and the most indexes, a table
	// of a request or a description holds, and the most columns one
	// constraint or index names.
	MaxTableParts = 1024
	// MaxTypeValues is the most values an enum or a set type of a request
	// lists.
	MaxTypeValues = 1024
	// MaxStructureText is the longest text (a default, an expression, a
	// condition, a comment, a value of a type) a request holds, in bytes. A
	// table whose description would hold a longer one is not described for
	// a change (CodeNotSupported): no text of a description is cut, so that
	// a part read can be compared whole.
	MaxStructureText = 64 << 10
	// MaxNameBytes is the longest name a request holds, in bytes. Each
	// driver holds its engine's own, shorter bound.
	MaxNameBytes = 1024
	// MaxTableTypes is the most types a form lists.
	MaxTableTypes = 2000
)

// Tables is what a session offers for changes of a table's structure. A
// session whose Features offer StructureChange implements it; the core refuses
// with CodeNotSupported where the feature is not offered.
type Tables interface {
	// TableForm describes what a form of a table in the container needs: the
	// column types and the engine's own choices, read from the server where
	// they are the server's (see TableForm).
	TableForm(ctx context.Context, container Path) (TableForm, error)

	// TableDef describes a table as it is now, in the terms a request uses.
	// A relation that is not a table the driver changes is refused with
	// CodeNotSupported, one that does not exist with CodeNotFound. It reads
	// the catalogue only, under the bounds of a structure read
	// (StructureLockWait, CodeLocked; StructureTimeout, CodeTimeLimit).
	TableDef(ctx context.Context, ref Ref) (TableDef, error)

	// PlanTable plans a change of a table's structure: it reads the table
	// again, holds the request to it and to the form (CheckTableRequest,
	// and the engine's own rules), and answers the plan without changing
	// anything. A part named as read that is no longer so answers
	// CodeStructureChanged. Where the change may run another account's
	// code with the session user's rights, the plan is refused with
	// CodeCaution (Error.Caution set) unless the request's Acknowledged is
	// the caution's token; the plan then carries the caution. A wait for a
	// lock another session holds past StructureLockWait answers CodeLocked.
	PlanTable(ctx context.Context, req TableRequest) (TableChange, error)
}

// TableChange is a planned change of a table's structure, held by the core
// until it runs.
type TableChange interface {
	// Plan is what Run will send. It does not change.
	Plan() TablePlan
	// Run reads the table again and refuses with CodeStructureChanged when
	// it is no longer what the plan was made from; it writes the statements
	// again and refuses with CodeStructureChanged where they are not exactly
	// the plan's; where a caution may apply it computes it again and refuses
	// with CodeCaution (the caution of now) where one holds that is not the
	// plan's, and with CodeStructureChanged where the plan's caution no
	// longer holds (the plan was shown under a caution that is no longer
	// true, so it is made again). Then it sends exactly
	// Plan().Statements, in order, each waiting at most StructureLockWait
	// for a lock another session holds (CodeLocked) and the whole within the
	// request's Timeout (CodeTimeLimit). Run runs at most once: a second call
	// answers CodeNotFound and sends nothing.
	Run(ctx context.Context) (TableResult, error)
}

// TableOpKind is what one operation of a structure change does.
type TableOpKind string

const (
	// OpMakeTable makes a new table (TableOp.Table). It is the request's only
	// operation.
	OpMakeTable TableOpKind = "make_table"
	// OpRenameTable gives the table a new name (TableOp.Name). It is the
	// request's last operation.
	OpRenameTable TableOpKind = "rename_table"
	// OpDropTable drops the table with its rows (TableOp.WasTable). It is
	// the request's only operation.
	OpDropTable TableOpKind = "drop_table"
	// OpTruncateTable removes every row of the table (TableOp.WasTable). It
	// is the request's only operation.
	OpTruncateTable TableOpKind = "truncate_table"
	// OpTableComment sets the table's comment (TableOp.Comment; "" removes
	// it), which was TableOp.WasComment.
	OpTableComment TableOpKind = "table_comment"
	// OpTableOptions sets the table's own choices (TableOp.Options, the
	// fields of TableForm.Table), which were TableOp.WasOptions.
	OpTableOptions TableOpKind = "table_options"
	// OpAddColumn adds a column (TableOp.Column), at TableOp.Place or last.
	OpAddColumn TableOpKind = "add_column"
	// OpDropColumn drops a column (TableOp.WasColumn) with its values.
	OpDropColumn TableOpKind = "drop_column"
	// OpRenameColumn gives a column (TableOp.WasColumn) a new name
	// (TableOp.Name).
	OpRenameColumn TableOpKind = "rename_column"
	// OpChangeColumn changes a column (TableOp.WasColumn) to TableOp.Column:
	// its type, whether it may be NULL, its default, its comment, its own
	// choices, its name, and with TableOp.Place its place.
	OpChangeColumn TableOpKind = "change_column"
	// OpAddConstraint adds a constraint (TableOp.Constraint).
	OpAddConstraint TableOpKind = "add_constraint"
	// OpDropConstraint drops a constraint (TableOp.WasConstraint).
	OpDropConstraint TableOpKind = "drop_constraint"
	// OpMakeIndex makes an index (TableOp.Index).
	OpMakeIndex TableOpKind = "make_index"
	// OpDropIndex drops an index (TableOp.WasIndex).
	OpDropIndex TableOpKind = "drop_index"
	// OpRenameIndex gives an index (TableOp.WasIndex) a new name
	// (TableOp.Name), where the session offers StructureIndexRename.
	OpRenameIndex TableOpKind = "rename_index"
)

// TableOpKinds lists the kinds of operation.
func TableOpKinds() []TableOpKind {
	return []TableOpKind{OpMakeTable, OpRenameTable, OpDropTable, OpTruncateTable, OpTableComment, OpTableOptions,
		OpAddColumn, OpDropColumn, OpRenameColumn, OpChangeColumn, OpAddConstraint, OpDropConstraint, OpMakeIndex,
		OpDropIndex, OpRenameIndex}
}

// TableRequest describes one change of a table's structure
// (Tables.PlanTable).
type TableRequest struct {
	// Table names the table (Kind KindTable): for OpMakeTable, the
	// container the new table goes into and its name.
	Table Ref
	// Ops are the operations, in order, at least one and at most
	// MaxTableOps.
	Ops []TableOp
	// Acknowledged is the Token of the caution that holds the change
	// (TablePlan.Caution), or "".
	Acknowledged string
	// Timeout bounds the run; StructureRunTimeout when zero.
	Timeout time.Duration
}

// TableOp is one operation of a structure change. Which fields it uses is said
// by its kind (TableOpKind); the others are left empty.
type TableOp struct {
	Kind TableOpKind
	// Table is the table OpMakeTable makes. Its Name is the request's.
	Table *TableDef
	// Name is the new name of OpRenameTable, OpRenameColumn and
	// OpRenameIndex.
	Name string
	// WasTable is the table as the page read it, for OpDropTable and
	// OpTruncateTable.
	WasTable *TableDef
	// Comment and WasComment are OpTableComment's new comment and the
	// comment as read.
	Comment, WasComment string
	// Options and WasOptions are OpTableOptions' new choices and the
	// choices as read, by the keys of TableForm.Table.
	Options, WasOptions map[string]string
	// Column is the column OpAddColumn adds, or what OpChangeColumn makes
	// of WasColumn.
	Column *ColumnDef
	// WasColumn is the column as read, for OpDropColumn, OpRenameColumn
	// and OpChangeColumn.
	WasColumn *ColumnDef
	// Place puts the column of OpAddColumn or OpChangeColumn, where the
	// session offers StructureColumnPlace; nil leaves an added column last
	// and a changed one where it is.
	Place *ColumnPlace
	// Constraint is the constraint OpAddConstraint adds; WasConstraint the
	// constraint as read, for OpDropConstraint.
	Constraint, WasConstraint *ConstraintDef
	// Index is the index OpMakeIndex makes; WasIndex the index as read, for
	// OpDropIndex and OpRenameIndex.
	Index, WasIndex *IndexDef
}

// ColumnPlace is a column's place: first, or after a column of the table.
type ColumnPlace struct {
	First bool
	After string
}

// TableDef is a table in the terms a request uses: as Tables.TableDef reads
// it, and as OpMakeTable makes it.
type TableDef struct {
	Name    string
	Columns []ColumnDef
	// Constraints are the table's primary key, unique keys, foreign keys and
	// checks, and, as read, the constraints of other kinds the engine has
	// (ConstraintOther).
	Constraints []ConstraintDef
	// Indexes are the indexes that do not belong to a constraint.
	Indexes []IndexDef
	Comment string
	// Options are the table's own choices, by the keys of TableForm.Table.
	// As read, every field of the form has its value.
	Options map[string]string
}

// ColumnDef is one column.
type ColumnDef struct {
	Name     string
	Type     ColumnType
	Nullable bool
	// Default is the column's default, or nil when it has none.
	//
	// A column without a default takes NULL where a row gives it no value,
	// so no default and a default of NULL are the same thing (PostgreSQL,
	// "CREATE TABLE", DEFAULT: "If there is no default for a column, then the
	// default is null"; MariaDB, "CREATE TABLE", DEFAULT: a column that may
	// be NULL and is given no default has DEFAULT NULL). As read, a driver
	// describes both with nil, never with DefaultNull. A request may give
	// either; they compare the same (SameDefault), so a request that gives
	// DefaultNull where the table has no default changes nothing.
	//
	// As read, a default is DefaultValue where the driver reads it with
	// certainty as a literal of the column's own type (the text the driver
	// would write for that value gives the same default back), and
	// DefaultExpression otherwise. A round trip (make, describe, plan the same
	// again) plans nothing.
	Default *ColumnDefault
	Comment string
	// Options are the column's own choices, by the keys of
	// TableForm.Column. As read, every field that applies to the column's
	// class has its value.
	Options map[string]string
	// Generated is, as read, the expression of a column the engine computes;
	// nil otherwise. A request does not make a computed column, nor change
	// one.
	Generated *string
	// Extra is, as read, the engine's own words for what the column has that
	// the tool does not edit (an attribute of the engine's, a collation the
	// form does not offer); "" otherwise. The driver refuses a change that
	// would lose it.
	Extra string
}

// ColumnType is a column's type: a type of the form's catalogue, with its
// parameters, or a type the database holds (TypeInfo.Schema). As read, a type
// that is neither is given by the engine's own name for it, without
// parameters; a change keeps it only unchanged.
type ColumnType struct {
	Schema string
	Name   string
	// Length, Precision and Scale are the type's parameters, nil where not
	// given.
	Length, Precision, Scale *int
	// Values are the values of an enum or a set type.
	Values []string
	// Array makes the type an array of it.
	Array bool
}

// The kinds of a column's default (ColumnDefault.Kind).
const (
	// DefaultValue is a literal value, which the driver quotes itself.
	DefaultValue = "value"
	// DefaultExpression is an expression in the engine's SQL, which the
	// driver reads and takes only as one expression.
	DefaultExpression = "expression"
	// DefaultNull is NULL, the same as no default (ColumnDef.Default): a
	// request may give it, a description never does.
	DefaultNull = "null"
)

// ColumnDefault is a column's default.
type ColumnDefault struct {
	Kind string
	Text string
}

// The kinds of a constraint (ConstraintDef.Kind).
const (
	ConstraintPrimary = KeyPrimary
	ConstraintUnique  = KeyUnique
	ConstraintForeign = KeyForeign
	ConstraintCheck   = "check"
	// ConstraintOther is a constraint of a kind the engine has and the tool
	// does not make (as read only; its Definition says what it is). It can
	// be dropped.
	ConstraintOther = "other"
)

// The actions of a foreign key (ConstraintDef.OnUpdate, OnDelete).
const (
	ActionNoAction   = "no_action"
	ActionRestrict   = "restrict"
	ActionCascade    = "cascade"
	ActionSetNull    = "set_null"
	ActionSetDefault = "set_default"
)

// ConstraintDef is one constraint of a table.
type ConstraintDef struct {
	Kind string
	// Name is the constraint's name; a request may leave it "" for the
	// engine to name it.
	Name string
	// Columns are the columns of a key, in order.
	Columns []string
	// Target, TargetColumns, OnUpdate and OnDelete are a foreign key's: the
	// table it points at, its columns matched in order, and the actions
	// (TableForm.Actions; "" is the engine's default).
	Target        *Ref
	TargetColumns []string
	OnUpdate      string
	OnDelete      string
	// Expression is a check's condition.
	Expression string
	// Definition is, as read, the engine's own text of the constraint, where
	// it gives one; a request leaves it "".
	Definition string
}

// IndexDef is one index of a table.
type IndexDef struct {
	// Name is the index's name; a request may leave it "" for the engine to
	// name it.
	Name   string
	Unique bool
	Parts  []IndexPart
	// Condition limits the index to the rows that meet it, where the session
	// offers StructureIndexCondition.
	Condition string
	// Options are the index's own choices, by the keys of TableForm.Index.
	Options map[string]string
	// Definition is, as read, the engine's own text of the index, where it
	// gives one; a request leaves it "".
	Definition string
}

// IndexPart is one part of an index: a column, or, as read, an expression.
type IndexPart struct {
	Column     string
	Descending bool
	// Length indexes only the first Length characters of the column's
	// values, where the session offers StructureIndexPrefix.
	Length *int
	// Expression is, as read, an expression the engine indexes in place of a
	// column. A request does not make one.
	Expression string
}

// TableForm is what a form of a table needs (Tables.TableForm).
type TableForm struct {
	// Types are the column types a request may use: the catalogue of the
	// engine's own types, then the types the database holds, at most
	// MaxTableTypes; TypesCut reports that the database holds more.
	Types    []TypeInfo
	TypesCut bool
	// Table, Column and Index are the engine's own choices for a table, a
	// column and an index. Each is a FieldChoice or a FieldToggle; a toggle
	// takes "true" or "false". A choice whose Label is "" is shown by its
	// value: the server's own names (a collation, a storage engine).
	Table, Column, Index []Field
	// ColumnFor names, for a key of Column, the classes of type the field
	// applies to; a field it does not name applies to every column.
	ColumnFor map[string][]TypeClass
	// Actions are the actions a foreign key may take.
	Actions []string
}

// TypeInfo is one type of a form.
type TypeInfo struct {
	// Schema is "" for a type of the engine's catalogue, and the schema of a
	// type the database holds where the engine has schemas.
	Schema string
	Name   string
	Class  TypeClass
	// Own reports a type the database holds (an enum, a domain), read from
	// it.
	Own bool
	// Length, Precision and Scale say which parameters the type takes, with
	// their bounds; nil where it takes none.
	Length, Precision, Scale *TypeParam
	// Values reports that the type takes a list of values (an enum, a set).
	Values bool
	// Array reports that a column may be an array of the type.
	Array bool
}

// TypeParam is one parameter of a type and its bounds.
type TypeParam struct {
	Min, Max int
	Required bool
}

// TablePlan is what a structure change will run, as the person is shown it.
type TablePlan struct {
	// Table is the table as the request names it.
	Table Ref
	// Statements run in this order; they carry no parameters.
	Statements []PlannedStatement
	// AllOrNothing says that either every statement takes effect or none.
	// Where it is false, Notes says what is left after a failure.
	AllOrNothing bool
	// Notes are texts the driver ships, each said before the plan runs: a
	// change that rewrites the table, a lock that keeps others out, a type
	// change that can lose data, rows that are checked.
	Notes []Text
	// Caution is the caution that holds the change, which the request
	// acknowledged; nil where none applies.
	Caution *Caution
}

// TableResult is what a structure change did, and what to read again.
type TableResult struct {
	// Container is the place in the tree that lists the table.
	Container Path
	// Table names the table as it is after the run: its new name after a
	// rename; nil after a drop.
	Table *Ref
	// Warnings are the engine's warnings after a statement ran, which do
	// not undo it, in its own words, bounded as an error's message is.
	Warnings []string
}

// Destructive reports whether an operation drops or empties something: its
// plan has a destructive statement (the tool's confirmation window).
func (k TableOpKind) Destructive() bool {
	switch k {
	case OpDropTable, OpTruncateTable, OpDropColumn, OpDropConstraint, OpDropIndex:
		return true
	}
	return false
}

// StructureChanged answers a part named as read that the table no longer
// holds so.
func StructureChanged(format string, args ...any) error {
	return &Error{Code: CodeStructureChanged, Position: -1,
		Message: fmt.Sprintf(format, args...) + "; read the table again"}
}

func opError(i int, format string, args ...any) error {
	return &InputError{Field: "ops", Index: i, Message: fmt.Sprintf(format, args...)}
}

// SameTable reports whether two descriptions of a table are the same.
func SameTable(a, b TableDef) bool {
	return a.Name == b.Name && a.Comment == b.Comment && sameMap(a.Options, b.Options) &&
		slices.EqualFunc(a.Columns, b.Columns, SameColumn) &&
		slices.EqualFunc(a.Constraints, b.Constraints, SameConstraint) &&
		slices.EqualFunc(a.Indexes, b.Indexes, SameIndex)
}

// SameColumn reports whether two columns are the same.
func SameColumn(a, b ColumnDef) bool {
	return a.Name == b.Name && SameType(a.Type, b.Type) && a.Nullable == b.Nullable &&
		sameDefault(a.Default, b.Default) && a.Comment == b.Comment && sameMap(a.Options, b.Options) &&
		samePtr(a.Generated, b.Generated) && a.Extra == b.Extra
}

// SameType reports whether two types are the same.
func SameType(a, b ColumnType) bool {
	return a.Schema == b.Schema && a.Name == b.Name && samePtr(a.Length, b.Length) &&
		samePtr(a.Precision, b.Precision) && samePtr(a.Scale, b.Scale) && slices.Equal(a.Values, b.Values) &&
		a.Array == b.Array
}

// SameConstraint reports whether two constraints are the same.
func SameConstraint(a, b ConstraintDef) bool {
	return a.Kind == b.Kind && a.Name == b.Name && slices.Equal(a.Columns, b.Columns) &&
		sameRef(a.Target, b.Target) && slices.Equal(a.TargetColumns, b.TargetColumns) &&
		a.OnUpdate == b.OnUpdate && a.OnDelete == b.OnDelete && a.Expression == b.Expression &&
		a.Definition == b.Definition
}

// SameIndex reports whether two indexes are the same.
func SameIndex(a, b IndexDef) bool {
	return a.Name == b.Name && a.Unique == b.Unique && a.Condition == b.Condition &&
		sameMap(a.Options, b.Options) && a.Definition == b.Definition &&
		slices.EqualFunc(a.Parts, b.Parts, func(x, y IndexPart) bool {
			return x.Column == y.Column && x.Descending == y.Descending && samePtr(x.Length, y.Length) &&
				x.Expression == y.Expression
		})
}

func sameMap(a, b map[string]string) bool { return maps.Equal(a, b) }

func samePtr[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func sameDefault(a, b *ColumnDefault) bool { return SameDefault(a, b) }

// SameDefault reports whether two defaults are the same, a default of NULL
// (DefaultNull) being the same as none (ColumnDef.Default).
func SameDefault(a, b *ColumnDefault) bool {
	return samePtr(effectiveDefault(a), effectiveDefault(b))
}

func effectiveDefault(d *ColumnDefault) *ColumnDefault {
	if d != nil && d.Kind == DefaultNull {
		return nil
	}
	return d
}

func sameRef(a, b *Ref) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Kind == b.Kind && a.Name == b.Name && slices.Equal(a.Path, b.Path)
}

// Find returns the column of the table with the given name.
func (t TableDef) Find(name string) (ColumnDef, bool) {
	for _, c := range t.Columns {
		if c.Name == name {
			return c, true
		}
	}
	return ColumnDef{}, false
}

// Type returns the form's type a column type names: by its schema and name.
func (f TableForm) Type(t ColumnType) (TypeInfo, bool) {
	for _, info := range f.Types {
		if info.Schema == t.Schema && info.Name == t.Name {
			return info, true
		}
	}
	return TypeInfo{}, false
}

// checkText refuses a text of a request that is not UTF-8, holds a NUL or
// passes its bound.
func checkText(text string, bound int) string {
	switch {
	case !utf8.ValidString(text):
		return "is not UTF-8"
	case strings.IndexByte(text, 0) >= 0:
		return "holds a NUL character"
	case len(text) > bound:
		return fmt.Sprintf("is longer than %d bytes", bound)
	}
	return ""
}

// checkName refuses a name of a request that is empty or not a name.
func checkName(name string) string {
	if name == "" {
		return "is empty"
	}
	return checkText(name, MaxNameBytes)
}

// CheckTableRequest holds a structure change to the session's features, the
// form and the table as it is now (nil for a table that does not exist):
// every operation of a known kind with the fields its kind uses and no other,
// in the order the kinds allow; names, texts and types well formed and known
// to the form; the engine's own choices among the form's; every part named as
// read exactly as the table holds it (CodeStructureChanged otherwise), and
// touched by one operation at most; every column a key or an index names a
// column of the table at that point of the request. A driver calls it with the
// form and the description it made for the plan. It returns an *InputError,
// an *Error with CodeStructureChanged, or an *Error with CodeNotSupported for
// what the session does not offer.
func CheckTableRequest(set Set, form TableForm, now *TableDef, req TableRequest) error {
	if !set.Has(StructureChange) {
		return &Error{Code: CodeNotSupported, Position: -1, Message: "this connection does not change the structure of tables"}
	}
	if req.Table.Kind != KindTable {
		return &InputError{Field: "table", Index: -1, Message: "names an object that is not a table"}
	}
	if m := checkName(req.Table.Name); m != "" {
		return &InputError{Field: "table", Index: -1, Message: "has a name that " + m}
	}
	for _, p := range req.Table.Path {
		if m := checkName(p); m != "" {
			return &InputError{Field: "table", Index: -1, Message: "has a place whose name " + m}
		}
	}
	if len(req.Ops) == 0 || len(req.Ops) > MaxTableOps {
		return &InputError{Field: "ops", Index: -1, Message: fmt.Sprintf("holds 1 to %d operations", MaxTableOps)}
	}
	c := &tableCheck{set: set, form: form, now: now, touched: map[string]bool{}, levels: req.Table.Path}
	if now != nil {
		c.columns = map[string]bool{}
		for _, col := range now.Columns {
			c.columns[col.Name] = true
		}
		c.indexes = map[string]bool{}
		for _, ix := range now.Indexes {
			c.indexes[ix.Name] = true
		}
		for _, k := range now.Constraints {
			c.primary = c.primary || k.Kind == ConstraintPrimary
		}
	}
	for i, op := range req.Ops {
		if err := c.op(i, op, req); err != nil {
			return err
		}
	}
	return nil
}

// tableCheck follows a request through its operations: the columns the table
// has at each point, and the parts of the table as read already touched.
type tableCheck struct {
	set     Set
	form    TableForm
	now     *TableDef
	columns map[string]bool
	indexes map[string]bool
	primary bool
	touched map[string]bool
	// levels is the request's place: a foreign key points at a table of
	// the same depth.
	levels Path
}

// uses lists the fields each kind of operation uses.
var uses = map[TableOpKind]string{
	OpMakeTable: "table", OpRenameTable: "name", OpDropTable: "was_table", OpTruncateTable: "was_table",
	OpTableComment: "comment", OpTableOptions: "options", OpAddColumn: "column place", OpDropColumn: "was_column",
	OpRenameColumn: "was_column name", OpChangeColumn: "column was_column place", OpAddConstraint: "constraint",
	OpDropConstraint: "was_constraint", OpMakeIndex: "index", OpDropIndex: "was_index", OpRenameIndex: "was_index name",
}

// given lists the fields an operation holds.
func given(op TableOp) []string {
	var out []string
	add := func(ok bool, name string) {
		if ok {
			out = append(out, name)
		}
	}
	add(op.Table != nil, "table")
	add(op.Name != "", "name")
	add(op.WasTable != nil, "was_table")
	add(op.Comment != "" || op.WasComment != "", "comment")
	add(op.Options != nil || op.WasOptions != nil, "options")
	add(op.Column != nil, "column")
	add(op.WasColumn != nil, "was_column")
	add(op.Place != nil, "place")
	add(op.Constraint != nil, "constraint")
	add(op.WasConstraint != nil, "was_constraint")
	add(op.Index != nil, "index")
	add(op.WasIndex != nil, "was_index")
	return out
}

func (c *tableCheck) op(i int, op TableOp, req TableRequest) error {
	allowed, known := uses[op.Kind]
	if !known {
		return opError(i, "is of no known kind")
	}
	fields := strings.Fields(allowed)
	for _, f := range given(op) {
		if !slices.Contains(fields, f) {
			return opError(i, "holds %q, which an operation of its kind does not take", f)
		}
	}
	alone := op.Kind == OpMakeTable || op.Kind == OpDropTable || op.Kind == OpTruncateTable
	switch {
	case alone && len(req.Ops) != 1:
		return opError(i, "is an operation that is the request's only one")
	case op.Kind == OpRenameTable && i != len(req.Ops)-1:
		return opError(i, "renames the table, which is the request's last operation")
	case op.Kind == OpMakeTable && c.now != nil:
		return opError(i, "makes a table that exists already")
	case op.Kind != OpMakeTable && c.now == nil:
		return &Error{Code: CodeNotFound, Position: -1, Message: "the table does not exist"}
	}
	switch op.Kind {
	case OpMakeTable:
		return c.makeTable(i, op.Table, req.Table.Name)
	case OpRenameTable:
		if m := checkName(op.Name); m != "" {
			return opError(i, "gives a new name that %s", m)
		}
		if op.Name == req.Table.Name {
			return opError(i, "gives the table the name it has")
		}
	case OpDropTable, OpTruncateTable:
		if op.WasTable == nil {
			return opError(i, "does not give the table as read")
		}
		if !SameTable(*op.WasTable, *c.now) {
			return StructureChanged("the table is no longer what the page showed")
		}
	case OpTableComment:
		if m := checkText(op.Comment, MaxStructureText); m != "" {
			return opError(i, "gives a comment that %s", m)
		}
		if op.WasComment != c.now.Comment {
			return StructureChanged("the table's comment is no longer what the page showed")
		}
		if !c.touch("comment") {
			return opError(i, "sets the comment a second time")
		}
	case OpTableOptions:
		if err := checkOptions(c.form.Table, op.Options, nil); err != "" {
			return opError(i, "gives options where %s", err)
		}
		if !sameMap(op.WasOptions, c.now.Options) {
			return StructureChanged("the table's options are no longer what the page showed")
		}
		if !c.touch("options") {
			return opError(i, "sets the options a second time")
		}
	case OpAddColumn:
		if op.Column == nil {
			return opError(i, "does not give the column")
		}
		if m := c.column(*op.Column, nil); m != "" {
			return opError(i, "gives a column that %s", m)
		}
		if c.columns[op.Column.Name] {
			return opError(i, "adds a column of a name the table has")
		}
		if m := c.place(op.Place, ""); m != "" {
			return opError(i, "gives a place that %s", m)
		}
		c.columns[op.Column.Name] = true
	case OpDropColumn, OpRenameColumn, OpChangeColumn:
		was, err := c.wasColumn(i, op.WasColumn)
		if err != nil {
			return err
		}
		name := was.Name
		switch op.Kind {
		case OpDropColumn:
			delete(c.columns, was.Name)
			return nil
		case OpRenameColumn:
			if m := checkName(op.Name); m != "" {
				return opError(i, "gives a new name that %s", m)
			}
			name = op.Name
		case OpChangeColumn:
			if op.Column == nil {
				return opError(i, "does not give the column")
			}
			if was.Generated != nil {
				return opError(i, "changes a column the engine computes, which the tool does not change; drop it, or change it in the console")
			}
			if m := c.column(*op.Column, &was); m != "" {
				return opError(i, "gives a column that %s", m)
			}
			if m := c.place(op.Place, was.Name); m != "" {
				return opError(i, "gives a place that %s", m)
			}
			name = op.Column.Name
		}
		if name != was.Name && c.columns[name] {
			return opError(i, "gives a column a name the table has")
		}
		delete(c.columns, was.Name)
		c.columns[name] = true
	case OpAddConstraint:
		if op.Constraint == nil {
			return opError(i, "does not give the constraint")
		}
		if m := c.constraint(*op.Constraint); m != "" {
			return opError(i, "gives a constraint that %s", m)
		}
	case OpDropConstraint:
		if op.WasConstraint == nil {
			return opError(i, "does not give the constraint as read")
		}
		found := false
		for _, k := range c.now.Constraints {
			found = found || (k.Name == op.WasConstraint.Name && SameConstraint(k, *op.WasConstraint))
		}
		if !found {
			return StructureChanged("the constraint is no longer what the page showed")
		}
		if !c.touch("constraint\x00" + op.WasConstraint.Name) {
			return opError(i, "names a constraint another operation names")
		}
		if op.WasConstraint.Kind == ConstraintPrimary {
			c.primary = false
		}
	case OpMakeIndex:
		if op.Index == nil {
			return opError(i, "does not give the index")
		}
		if m := c.index(*op.Index); m != "" {
			return opError(i, "gives an index that %s", m)
		}
		if op.Index.Name != "" {
			if c.indexes[op.Index.Name] {
				return opError(i, "makes an index of a name the table has")
			}
			c.indexes[op.Index.Name] = true
		}
	case OpDropIndex, OpRenameIndex:
		if op.Kind == OpRenameIndex && !c.set.Has(StructureIndexRename) {
			return &Error{Code: CodeNotSupported, Position: -1, Message: "this connection does not rename an index"}
		}
		if op.WasIndex == nil {
			return opError(i, "does not give the index as read")
		}
		found := false
		for _, ix := range c.now.Indexes {
			found = found || (ix.Name == op.WasIndex.Name && SameIndex(ix, *op.WasIndex))
		}
		if !found {
			return StructureChanged("the index is no longer what the page showed")
		}
		if !c.touch("index\x00" + op.WasIndex.Name) {
			return opError(i, "names an index another operation names")
		}
		delete(c.indexes, op.WasIndex.Name)
		if op.Kind == OpRenameIndex {
			if m := checkName(op.Name); m != "" {
				return opError(i, "gives a new name that %s", m)
			}
			if c.indexes[op.Name] {
				return opError(i, "gives an index a name the table has")
			}
			c.indexes[op.Name] = true
		}
	}
	return nil
}

// touch marks a part of the table as read as named by an operation, and
// reports whether no operation named it before.
func (c *tableCheck) touch(part string) bool {
	if c.touched[part] {
		return false
	}
	c.touched[part] = true
	return true
}

// wasColumn finds the column an operation names as read.
func (c *tableCheck) wasColumn(i int, was *ColumnDef) (ColumnDef, error) {
	if was == nil {
		return ColumnDef{}, opError(i, "does not give the column as read")
	}
	now, ok := c.now.Find(was.Name)
	if !ok || !SameColumn(now, *was) {
		return ColumnDef{}, StructureChanged("the column is no longer what the page showed")
	}
	if !c.touch("column\x00"+was.Name) || !c.columns[was.Name] {
		return ColumnDef{}, opError(i, "names a column another operation names")
	}
	return now, nil
}

func (c *tableCheck) makeTable(i int, t *TableDef, name string) error {
	if t == nil {
		return opError(i, "does not give the table")
	}
	if t.Name != name {
		return opError(i, "gives the table another name than the request's")
	}
	if len(t.Columns) == 0 || len(t.Columns) > MaxTableColumns {
		return opError(i, "gives a table of 1 to %d columns", MaxTableColumns)
	}
	if len(t.Constraints) > MaxTableParts || len(t.Indexes) > MaxTableParts {
		return opError(i, "gives a table of more than %d constraints or indexes", MaxTableParts)
	}
	if m := checkText(t.Comment, MaxStructureText); m != "" {
		return opError(i, "gives a comment that %s", m)
	}
	if err := checkOptions(c.form.Table, t.Options, nil); err != "" {
		return opError(i, "gives table options where %s", err)
	}
	c.columns = map[string]bool{}
	c.indexes = map[string]bool{}
	for j, col := range t.Columns {
		if m := c.column(col, nil); m != "" {
			return opError(i, "gives a column (%d) that %s", j, m)
		}
		if c.columns[col.Name] {
			return opError(i, "gives two columns of one name (%d)", j)
		}
		c.columns[col.Name] = true
	}
	for j, k := range t.Constraints {
		if m := c.constraint(k); m != "" {
			return opError(i, "gives a constraint (%d) that %s", j, m)
		}
	}
	for j, ix := range t.Indexes {
		if m := c.index(ix); m != "" {
			return opError(i, "gives an index (%d) that %s", j, m)
		}
		if ix.Name != "" {
			if c.indexes[ix.Name] {
				return opError(i, "gives two indexes of one name (%d)", j)
			}
			c.indexes[ix.Name] = true
		}
	}
	return nil
}

// column checks a column of a request: was is the column as read, for a
// change.
func (c *tableCheck) column(col ColumnDef, was *ColumnDef) string {
	if m := checkName(col.Name); m != "" {
		return "has a name that " + m
	}
	if col.Generated != nil || col.Extra != "" {
		return "is computed by the engine or has attributes of its own, which a request does not give"
	}
	if m := checkText(col.Comment, MaxStructureText); m != "" {
		return "has a comment that " + m
	}
	unchanged := was != nil && SameType(col.Type, was.Type)
	info, known := c.form.Type(col.Type)
	switch {
	case unchanged:
	case !known:
		return "has a type the form does not offer"
	default:
		if m := checkType(info, col.Type); m != "" {
			return m
		}
	}
	if d := col.Default; d != nil {
		switch d.Kind {
		case DefaultValue:
			if m := checkText(d.Text, MaxStructureText); m != "" {
				return "has a default value that " + m
			}
		case DefaultExpression:
			if strings.TrimSpace(d.Text) == "" {
				return "has a default expression that is empty"
			}
			if m := checkText(d.Text, MaxStructureText); m != "" {
				return "has a default expression that " + m
			}
		case DefaultNull:
			if d.Text != "" {
				return "has a NULL default that holds a text"
			}
			if !col.Nullable {
				return "may not be NULL and has NULL as its default"
			}
		default:
			return "has a default of no known kind"
		}
	}
	var class *TypeClass
	if known {
		class = &info.Class
	}
	if m := checkOptions(c.form.Column, col.Options, func(key string) bool {
		classes, limited := c.form.ColumnFor[key]
		return !limited || class == nil || slices.Contains(classes, *class)
	}); m != "" {
		return "has options where " + m
	}
	return ""
}

// checkType holds a type of a request to the form's.
func checkType(info TypeInfo, t ColumnType) string {
	param := func(what string, p *TypeParam, v *int) string {
		switch {
		case p == nil && v != nil:
			return "has a type that takes no " + what
		case p == nil:
		case v == nil && p.Required:
			return "has a type whose " + what + " is required"
		case v != nil && (*v < p.Min || *v > p.Max):
			return fmt.Sprintf("has a type whose %s is not between %d and %d", what, p.Min, p.Max)
		}
		return ""
	}
	for _, m := range []string{param("length", info.Length, t.Length), param("precision", info.Precision, t.Precision),
		param("scale", info.Scale, t.Scale)} {
		if m != "" {
			return m
		}
	}
	switch {
	case t.Array && !info.Array:
		return "has a type that is not taken as an array"
	case info.Values && (len(t.Values) == 0 || len(t.Values) > MaxTypeValues):
		return fmt.Sprintf("has a type that lists 1 to %d values", MaxTypeValues)
	case !info.Values && len(t.Values) > 0:
		return "has a type that takes no values"
	}
	seen := make(map[string]bool, len(t.Values))
	for _, v := range t.Values {
		if m := checkText(v, MaxStructureText); m != "" {
			return "has a value of its type that " + m
		}
		if seen[v] {
			return "has a value of its type twice"
		}
		seen[v] = true
	}
	return ""
}

// checkOptions holds the engine's own choices of a request to the form's
// fields: each key a field (that applies, where applies is given), each value
// one of a choice's values or, for a toggle, "true" or "false".
func checkOptions(fields []Field, options map[string]string, applies func(string) bool) string {
	for key, value := range options {
		i := slices.IndexFunc(fields, func(f Field) bool { return f.Key == key })
		if i < 0 {
			return "a key is not a field of the form"
		}
		if applies != nil && !applies(key) {
			return fmt.Sprintf("%q does not apply to the column's type", key)
		}
		f := fields[i]
		switch f.Kind {
		case FieldToggle:
			if value != "true" && value != "false" {
				return fmt.Sprintf("%q is not \"true\" or \"false\"", key)
			}
		default:
			if !slices.ContainsFunc(f.Choices, func(ch Choice) bool { return ch.Value == value }) {
				return fmt.Sprintf("%q is not one of its choices", key)
			}
		}
	}
	return ""
}

// place checks a column's place: of a session that offers it, first or after
// a column the table has at that point, other than the column itself.
func (c *tableCheck) place(p *ColumnPlace, self string) string {
	switch {
	case p == nil:
		return ""
	case !c.set.Has(StructureColumnPlace):
		return "this connection does not take"
	case p.First && p.After != "", !p.First && p.After == "":
		return "is neither first nor after one column"
	case p.After != "" && (!c.columns[p.After] || p.After == self):
		return "is after a column the table does not have there"
	}
	return ""
}

// keyColumns checks the columns a key or an index names.
func (c *tableCheck) keyColumns(names []string) string {
	if len(names) == 0 || len(names) > MaxTableParts {
		return fmt.Sprintf("names 1 to %d columns", MaxTableParts)
	}
	seen := make(map[string]bool, len(names))
	for _, n := range names {
		if !c.columns[n] {
			return "names a column the table does not have there"
		}
		if seen[n] {
			return "names a column twice"
		}
		seen[n] = true
	}
	return ""
}

func (c *tableCheck) constraint(k ConstraintDef) string {
	if k.Name != "" {
		if m := checkName(k.Name); m != "" {
			return "has a name that " + m
		}
	}
	if k.Definition != "" {
		return "gives the engine's text of it, which a request leaves empty"
	}
	plain := k.Target == nil && len(k.TargetColumns) == 0 && k.OnUpdate == "" && k.OnDelete == ""
	switch k.Kind {
	case ConstraintPrimary, ConstraintUnique:
		if !plain || k.Expression != "" {
			return "holds what only a foreign key or a check takes"
		}
		if k.Kind == ConstraintPrimary {
			if c.primary {
				return "is a second primary key"
			}
			c.primary = true
		}
		return c.keyColumns(k.Columns)
	case ConstraintForeign:
		if k.Expression != "" {
			return "holds what only a check takes"
		}
		if m := c.keyColumns(k.Columns); m != "" {
			return m
		}
		if k.Target == nil || k.Target.Kind != KindTable || k.Target.Name == "" || len(k.Target.Path) != len(c.levels) {
			return "points at no table of the same level"
		}
		for _, n := range append(append([]string{k.Target.Name}, k.Target.Path...), k.TargetColumns...) {
			if m := checkName(n); m != "" {
				return "names a target that " + m
			}
		}
		if len(k.TargetColumns) != len(k.Columns) {
			return "matches its columns with another number of the target's"
		}
		for _, a := range []string{k.OnUpdate, k.OnDelete} {
			if a != "" && !slices.Contains(c.form.Actions, a) {
				return "takes an action the form does not offer"
			}
		}
		return ""
	case ConstraintCheck:
		if !plain || len(k.Columns) > 0 {
			return "holds what only a key takes"
		}
		if !c.set.Has(StructureChecks) {
			return "is a check, which this connection does not make"
		}
		if strings.TrimSpace(k.Expression) == "" {
			return "is a check without a condition"
		}
		if m := checkText(k.Expression, MaxStructureText); m != "" {
			return "has a condition that " + m
		}
		return ""
	}
	return "is of a kind the tool does not make"
}

func (c *tableCheck) index(ix IndexDef) string {
	if ix.Name != "" {
		if m := checkName(ix.Name); m != "" {
			return "has a name that " + m
		}
	}
	if ix.Definition != "" {
		return "gives the engine's text of it, which a request leaves empty"
	}
	if len(ix.Parts) == 0 || len(ix.Parts) > MaxTableParts {
		return fmt.Sprintf("has 1 to %d parts", MaxTableParts)
	}
	names := make([]string, 0, len(ix.Parts))
	for _, p := range ix.Parts {
		if p.Expression != "" {
			return "indexes an expression, which a request does not make"
		}
		if p.Length != nil && (!c.set.Has(StructureIndexPrefix) || *p.Length < 1) {
			return "indexes the beginning of a column, which this connection does not take, or of no length"
		}
		names = append(names, p.Column)
	}
	if m := c.keyColumns(names); m != "" {
		return m
	}
	if ix.Condition != "" {
		if !c.set.Has(StructureIndexCondition) {
			return "has a condition, which this connection does not take"
		}
		if m := checkText(ix.Condition, MaxStructureText); m != "" {
			return "has a condition that " + m
		}
	}
	if m := checkOptions(c.form.Index, ix.Options, nil); m != "" {
		return "has options where " + m
	}
	return ""
}

// CheckTableForm reports how a form breaks the contract: a field of a kind
// other than a choice or a toggle, a label that is not a text the driver
// ships, a choice's label that is neither that nor "", a type without a name
// or twice, a parameter whose bounds are reversed, an action of no known kind,
// a class limit for no field, more than MaxTableTypes types.
func CheckTableForm(d Driver, f TableForm) error {
	id := d.Info().ID
	texts := shippedKeys(d)
	shipped := func(t Text) bool { return strings.HasPrefix(string(t), id+".") && texts[t] }
	for _, form := range [][]Field{f.Table, f.Column, f.Index} {
		if err := checkForm(id, form); err != nil {
			return err
		}
		for _, fl := range form {
			if fl.Kind != FieldChoice && fl.Kind != FieldToggle {
				return fmt.Errorf("the structure field %q is not a choice or a toggle", fl.Key)
			}
			if !shipped(fl.Label) || (fl.Help != "" && !shipped(fl.Help)) {
				return fmt.Errorf("the structure field %q has a label or help that is not a text the driver ships", fl.Key)
			}
			for _, ch := range fl.Choices {
				if ch.Label != "" && !shipped(ch.Label) {
					return fmt.Errorf("a choice of the structure field %q has the label %q, which the driver does not ship", fl.Key, ch.Label)
				}
			}
		}
	}
	for key := range f.ColumnFor {
		if !slices.ContainsFunc(f.Column, func(fl Field) bool { return fl.Key == key }) {
			return fmt.Errorf("the column field %q is limited to classes and is not a field", key)
		}
	}
	if len(f.Types) > MaxTableTypes {
		return fmt.Errorf("the form lists %d types, more than %d", len(f.Types), MaxTableTypes)
	}
	seen := map[[2]string]bool{}
	for _, t := range f.Types {
		key := [2]string{t.Schema, t.Name}
		if t.Name == "" || seen[key] {
			return fmt.Errorf("the type %q has no name or is listed twice", t.Name)
		}
		seen[key] = true
		if !t.Own && t.Schema != "" {
			return fmt.Errorf("the catalogue's type %q has a schema", t.Name)
		}
		for _, p := range []*TypeParam{t.Length, t.Precision, t.Scale} {
			if p != nil && p.Min > p.Max {
				return fmt.Errorf("the type %q has a parameter whose bounds are reversed", t.Name)
			}
		}
	}
	known := []string{ActionNoAction, ActionRestrict, ActionCascade, ActionSetNull, ActionSetDefault}
	for _, a := range f.Actions {
		if !slices.Contains(known, a) {
			return fmt.Errorf("the action %q is of no known kind", a)
		}
	}
	return nil
}

// CheckTablePlan reports how a plan breaks the contract: no statement, a
// statement without text or with parameters, a note or a caution's reason
// that is not a text the driver ships, a plan that drops or empties something
// without a destructive statement.
func CheckTablePlan(d Driver, req TableRequest, p TablePlan) error {
	if len(p.Statements) == 0 {
		return fmt.Errorf("the plan has no statement")
	}
	texts := shippedKeys(d)
	id := d.Info().ID
	for _, n := range p.Notes {
		if !strings.HasPrefix(string(n), id+".") || !texts[n] {
			return fmt.Errorf("the note %q is not a text the driver ships", n)
		}
	}
	if err := CheckCaution(d, p.Caution); err != nil {
		return err
	}
	destructive := false
	for i, st := range p.Statements {
		if strings.TrimSpace(st.Text) == "" {
			return fmt.Errorf("statement %d has no text", i)
		}
		if len(st.Params) > 0 {
			return fmt.Errorf("statement %d has parameters", i)
		}
		destructive = destructive || st.Effect == EffectDestructive
	}
	for _, op := range req.Ops {
		if op.Kind.Destructive() && !destructive {
			return fmt.Errorf("the plan drops or empties something and has no destructive statement")
		}
	}
	return nil
}
