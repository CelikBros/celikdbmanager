package engine

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func tableSet(without ...Feature) Set {
	answers := map[Feature]Answer{}
	for _, f := range Features() {
		answers[f.ID] = Answer{Support: Supported}
	}
	for _, f := range without {
		answers[f] = Answer{Support: NotSupported}
	}
	return NewSet(answers)
}

func testForm() TableForm {
	return TableForm{
		Types: []TypeInfo{
			{Name: "int", Class: ClassInteger},
			{Name: "varchar", Class: ClassText, Length: &TypeParam{Min: 1, Max: 100, Required: true}},
			{Name: "enum", Class: ClassEnum, Values: true},
			{Name: "num", Class: ClassDecimal, Precision: &TypeParam{Min: 1, Max: 10}, Scale: &TypeParam{Min: 0, Max: 5}},
			{Name: "int", Schema: "s", Class: ClassInteger, Own: true, Array: true},
		},
		Table:     []Field{{Key: "fast", Kind: FieldToggle, Label: "alpha.fast"}},
		Column:    []Field{{Key: "auto", Kind: FieldToggle, Label: "alpha.auto"}},
		Index:     []Field{{Key: "method", Kind: FieldChoice, Label: "alpha.method", Choices: []Choice{{Value: "tree"}}}},
		ColumnFor: map[string][]TypeClass{"auto": {ClassInteger}},
		Actions:   []string{ActionCascade},
	}
}

func ptr(v int) *int { return &v }

func testTable() TableDef {
	return TableDef{Name: "t", Comment: "c", Options: map[string]string{"fast": "false"},
		Columns: []ColumnDef{
			{Name: "id", Type: ColumnType{Name: "int"}},
			{Name: "name", Type: ColumnType{Name: "varchar", Length: ptr(10)}, Nullable: true},
			{Name: "geo", Type: ColumnType{Name: "geometry"}, Nullable: true},
		},
		Constraints: []ConstraintDef{{Kind: ConstraintPrimary, Name: "pk", Columns: []string{"id"}}},
		Indexes:     []IndexDef{{Name: "ix", Parts: []IndexPart{{Column: "name"}}}},
	}
}

func req(ops ...TableOp) TableRequest {
	return TableRequest{Table: Ref{Path: Path{"db"}, Kind: KindTable, Name: "t"}, Ops: ops}
}

func code(err error) string {
	var in *InputError
	if errors.As(err, &in) {
		return "input:" + in.Field
	}
	if err == nil {
		return ""
	}
	return string(CodeOf(err))
}

// Each rule of CheckTableRequest refuses what breaks it, and a request that
// keeps every rule passes.
func TestCheckTableRequest(t *testing.T) {
	now := testTable()
	col := func(name, typ string) *ColumnDef {
		c := ColumnDef{Name: name, Type: ColumnType{Name: typ}, Nullable: true}
		if typ == "varchar" {
			c.Type.Length = ptr(5)
		}
		return &c
	}
	id, name, geo := now.Columns[0], now.Columns[1], now.Columns[2]
	changedName := name
	changedName.Comment = "elsewhere"
	pk, ix := now.Constraints[0], now.Indexes[0]
	cases := []struct {
		about string
		set   Set
		now   *TableDef
		req   TableRequest
		want  string
	}{
		{"a valid change", tableSet(), &now, req(TableOp{Kind: OpAddColumn, Column: col("x", "int")}), ""},
		{"no feature", tableSet(StructureChange), &now, req(TableOp{Kind: OpAddColumn, Column: col("x", "int")}), "not_supported"},
		{"not a table", tableSet(), &now, TableRequest{Table: Ref{Kind: KindView, Name: "t"}, Ops: []TableOp{{Kind: OpTableComment, Comment: "x", WasComment: "c"}}}, "input:table"},
		{"a name with NUL", tableSet(), &now, TableRequest{Table: Ref{Kind: KindTable, Name: "t\x00"}, Ops: []TableOp{{Kind: OpTableComment, Comment: "x", WasComment: "c"}}}, "input:table"},
		{"no ops", tableSet(), &now, req(), "input:ops"},
		{"too many ops", tableSet(), &now, req(make([]TableOp, MaxTableOps+1)...), "input:ops"},
		{"an unknown kind", tableSet(), &now, req(TableOp{Kind: "explode"}), "input:ops"},
		{"a field the kind does not take", tableSet(), &now, req(TableOp{Kind: OpRenameTable, Name: "u", Column: col("x", "int")}), "input:ops"},
		{"make with another op", tableSet(), nil, TableRequest{Table: Ref{Kind: KindTable, Name: "t"}, Ops: []TableOp{{Kind: OpMakeTable, Table: &TableDef{Name: "t", Columns: []ColumnDef{*col("a", "int")}}}, {Kind: OpTableComment, Comment: "x"}}}, "input:ops"},
		{"make a table that exists", tableSet(), &now, req(TableOp{Kind: OpMakeTable, Table: &TableDef{Name: "t", Columns: []ColumnDef{*col("a", "int")}}}), "input:ops"},
		{"make with another name", tableSet(), nil, req(TableOp{Kind: OpMakeTable, Table: &TableDef{Name: "u", Columns: []ColumnDef{*col("a", "int")}}}), "input:ops"},
		{"make with two columns of a name", tableSet(), nil, req(TableOp{Kind: OpMakeTable, Table: &TableDef{Name: "t", Columns: []ColumnDef{*col("a", "int"), *col("a", "int")}}}), "input:ops"},
		{"make with no column", tableSet(), nil, req(TableOp{Kind: OpMakeTable, Table: &TableDef{Name: "t"}}), "input:ops"},
		{"make with a key of no column", tableSet(), nil, req(TableOp{Kind: OpMakeTable, Table: &TableDef{Name: "t", Columns: []ColumnDef{*col("a", "int")}, Constraints: []ConstraintDef{{Kind: ConstraintPrimary, Columns: []string{"b"}}}}}), "input:ops"},
		{"a valid make", tableSet(), nil, req(TableOp{Kind: OpMakeTable, Table: &TableDef{Name: "t", Columns: []ColumnDef{*col("a", "int")}, Constraints: []ConstraintDef{{Kind: ConstraintPrimary, Columns: []string{"a"}}}, Indexes: []IndexDef{{Parts: []IndexPart{{Column: "a"}}}}}}), ""},
		{"a change of a table that does not exist", tableSet(), nil, req(TableOp{Kind: OpTableComment, Comment: "x"}), "not_found"},
		{"rename not last", tableSet(), &now, req(TableOp{Kind: OpRenameTable, Name: "u"}, TableOp{Kind: OpTableComment, Comment: "x", WasComment: "c"}), "input:ops"},
		{"rename to its name", tableSet(), &now, req(TableOp{Kind: OpRenameTable, Name: "t"}), "input:ops"},
		{"drop with another op", tableSet(), &now, req(TableOp{Kind: OpDropTable, WasTable: &now}, TableOp{Kind: OpTableComment, Comment: "x", WasComment: "c"}), "input:ops"},
		{"drop of a stale table", tableSet(), &now, req(TableOp{Kind: OpDropTable, WasTable: &TableDef{Name: "t"}}), "structure_changed"},
		{"a valid drop", tableSet(), &now, req(TableOp{Kind: OpDropTable, WasTable: &now}), ""},
		{"a stale comment", tableSet(), &now, req(TableOp{Kind: OpTableComment, Comment: "x", WasComment: "d"}), "structure_changed"},
		{"the comment twice", tableSet(), &now, req(TableOp{Kind: OpTableComment, Comment: "x", WasComment: "c"}, TableOp{Kind: OpTableComment, Comment: "y", WasComment: "c"}), "input:ops"},
		{"stale options", tableSet(), &now, req(TableOp{Kind: OpTableOptions, Options: map[string]string{"fast": "true"}, WasOptions: map[string]string{"fast": "true"}}), "structure_changed"},
		{"an option of no field", tableSet(), &now, req(TableOp{Kind: OpTableOptions, Options: map[string]string{"slow": "true"}, WasOptions: now.Options}), "input:ops"},
		{"a toggle not true or false", tableSet(), &now, req(TableOp{Kind: OpTableOptions, Options: map[string]string{"fast": "yes"}, WasOptions: now.Options}), "input:ops"},
		{"a column of a name the table has", tableSet(), &now, req(TableOp{Kind: OpAddColumn, Column: col("id", "int")}), "input:ops"},
		{"a type the form does not offer", tableSet(), &now, req(TableOp{Kind: OpAddColumn, Column: col("x", "money")}), "input:ops"},
		{"a required length missing", tableSet(), &now, req(TableOp{Kind: OpAddColumn, Column: &ColumnDef{Name: "x", Type: ColumnType{Name: "varchar"}}}), "input:ops"},
		{"a length out of bounds", tableSet(), &now, req(TableOp{Kind: OpAddColumn, Column: &ColumnDef{Name: "x", Type: ColumnType{Name: "varchar", Length: ptr(101)}}}), "input:ops"},
		{"a parameter the type does not take", tableSet(), &now, req(TableOp{Kind: OpAddColumn, Column: &ColumnDef{Name: "x", Type: ColumnType{Name: "int", Length: ptr(1)}}}), "input:ops"},
		{"an array of a type that is not one", tableSet(), &now, req(TableOp{Kind: OpAddColumn, Column: &ColumnDef{Name: "x", Type: ColumnType{Name: "int", Array: true}}}), "input:ops"},
		{"an array of a database type", tableSet(), &now, req(TableOp{Kind: OpAddColumn, Column: &ColumnDef{Name: "x", Type: ColumnType{Schema: "s", Name: "int", Array: true}, Nullable: true}}), ""},
		{"an enum without values", tableSet(), &now, req(TableOp{Kind: OpAddColumn, Column: col("x", "enum")}), "input:ops"},
		{"an enum value twice", tableSet(), &now, req(TableOp{Kind: OpAddColumn, Column: &ColumnDef{Name: "x", Type: ColumnType{Name: "enum", Values: []string{"a", "a"}}}}), "input:ops"},
		{"values for a type without", tableSet(), &now, req(TableOp{Kind: OpAddColumn, Column: &ColumnDef{Name: "x", Type: ColumnType{Name: "int", Values: []string{"a"}}}}), "input:ops"},
		{"a NULL default on NOT NULL", tableSet(), &now, req(TableOp{Kind: OpAddColumn, Column: &ColumnDef{Name: "x", Type: ColumnType{Name: "int"}, Default: &ColumnDefault{Kind: DefaultNull}}}), "input:ops"},
		{"an empty expression", tableSet(), &now, req(TableOp{Kind: OpAddColumn, Column: &ColumnDef{Name: "x", Type: ColumnType{Name: "int"}, Default: &ColumnDefault{Kind: DefaultExpression, Text: " "}}}), "input:ops"},
		{"a default of no kind", tableSet(), &now, req(TableOp{Kind: OpAddColumn, Column: &ColumnDef{Name: "x", Type: ColumnType{Name: "int"}, Default: &ColumnDefault{Kind: "guess"}}}), "input:ops"},
		{"a generated column", tableSet(), &now, req(TableOp{Kind: OpAddColumn, Column: &ColumnDef{Name: "x", Type: ColumnType{Name: "int"}, Generated: new(string)}}), "input:ops"},
		{"an option for another class", tableSet(), &now, req(TableOp{Kind: OpAddColumn, Column: &ColumnDef{Name: "x", Type: ColumnType{Name: "varchar", Length: ptr(3)}, Options: map[string]string{"auto": "true"}}}), "input:ops"},
		{"a place the session does not take", tableSet(StructureColumnPlace), &now, req(TableOp{Kind: OpAddColumn, Column: col("x", "int"), Place: &ColumnPlace{First: true}}), "input:ops"},
		{"a place after no column", tableSet(), &now, req(TableOp{Kind: OpAddColumn, Column: col("x", "int"), Place: &ColumnPlace{After: "zz"}}), "input:ops"},
		{"a place both first and after", tableSet(), &now, req(TableOp{Kind: OpAddColumn, Column: col("x", "int"), Place: &ColumnPlace{First: true, After: "id"}}), "input:ops"},
		{"a valid place", tableSet(), &now, req(TableOp{Kind: OpAddColumn, Column: col("x", "int"), Place: &ColumnPlace{After: "id"}}), ""},
		{"a drop of a stale column", tableSet(), &now, req(TableOp{Kind: OpDropColumn, WasColumn: &changedName}), "structure_changed"},
		{"a drop of no column", tableSet(), &now, req(TableOp{Kind: OpDropColumn, WasColumn: col("zz", "int")}), "structure_changed"},
		{"a column named twice", tableSet(), &now, req(TableOp{Kind: OpRenameColumn, WasColumn: &name, Name: "n"}, TableOp{Kind: OpDropColumn, WasColumn: &name}), "input:ops"},
		{"a rename to a name the table has", tableSet(), &now, req(TableOp{Kind: OpRenameColumn, WasColumn: &name, Name: "id"}), "input:ops"},
		{"a change of a generated column", tableSet(), &TableDef{Name: "t", Columns: []ColumnDef{{Name: "g", Type: ColumnType{Name: "int"}, Generated: new(string)}}}, req(TableOp{Kind: OpChangeColumn, WasColumn: &ColumnDef{Name: "g", Type: ColumnType{Name: "int"}, Generated: new(string)}, Column: col("g", "int")}), "input:ops"},
		{"a change that keeps a type outside the form", tableSet(), &now, req(TableOp{Kind: OpChangeColumn, WasColumn: &geo, Column: &ColumnDef{Name: "geo", Type: geo.Type, Comment: "kept"}}), ""},
		{"a change to a type outside the form", tableSet(), &now, req(TableOp{Kind: OpChangeColumn, WasColumn: &name, Column: &ColumnDef{Name: "name", Type: ColumnType{Name: "geometry"}}}), "input:ops"},
		{"a key on a column dropped before", tableSet(), &now, req(TableOp{Kind: OpDropColumn, WasColumn: &name}, TableOp{Kind: OpAddConstraint, Constraint: &ConstraintDef{Kind: ConstraintUnique, Columns: []string{"name"}}}), "input:ops"},
		{"a key on a column added before", tableSet(), &now, req(TableOp{Kind: OpAddColumn, Column: col("x", "int")}, TableOp{Kind: OpAddConstraint, Constraint: &ConstraintDef{Kind: ConstraintUnique, Columns: []string{"x"}}}), ""},
		{"a second primary key", tableSet(), &now, req(TableOp{Kind: OpAddConstraint, Constraint: &ConstraintDef{Kind: ConstraintPrimary, Columns: []string{"name"}}}), "input:ops"},
		{"a primary key after the old is dropped", tableSet(), &now, req(TableOp{Kind: OpDropConstraint, WasConstraint: &pk}, TableOp{Kind: OpAddConstraint, Constraint: &ConstraintDef{Kind: ConstraintPrimary, Columns: []string{"name"}}}), ""},
		{"a key naming a column twice", tableSet(), &now, req(TableOp{Kind: OpAddConstraint, Constraint: &ConstraintDef{Kind: ConstraintUnique, Columns: []string{"id", "id"}}}), "input:ops"},
		{"a foreign key of another depth", tableSet(), &now, req(TableOp{Kind: OpAddConstraint, Constraint: &ConstraintDef{Kind: ConstraintForeign, Columns: []string{"id"}, Target: &Ref{Kind: KindTable, Name: "p"}, TargetColumns: []string{"id"}}}), "input:ops"},
		{"a foreign key of unmatched columns", tableSet(), &now, req(TableOp{Kind: OpAddConstraint, Constraint: &ConstraintDef{Kind: ConstraintForeign, Columns: []string{"id"}, Target: &Ref{Path: Path{"db"}, Kind: KindTable, Name: "p"}}}), "input:ops"},
		{"an action the form does not offer", tableSet(), &now, req(TableOp{Kind: OpAddConstraint, Constraint: &ConstraintDef{Kind: ConstraintForeign, Columns: []string{"id"}, Target: &Ref{Path: Path{"db"}, Kind: KindTable, Name: "p"}, TargetColumns: []string{"id"}, OnDelete: ActionSetNull}}), "input:ops"},
		{"a valid foreign key", tableSet(), &now, req(TableOp{Kind: OpAddConstraint, Constraint: &ConstraintDef{Kind: ConstraintForeign, Columns: []string{"id"}, Target: &Ref{Path: Path{"db"}, Kind: KindTable, Name: "p"}, TargetColumns: []string{"id"}, OnDelete: ActionCascade}}), ""},
		{"a check the session does not make", tableSet(StructureChecks), &now, req(TableOp{Kind: OpAddConstraint, Constraint: &ConstraintDef{Kind: ConstraintCheck, Expression: "id > 0"}}), "input:ops"},
		{"a check with columns", tableSet(), &now, req(TableOp{Kind: OpAddConstraint, Constraint: &ConstraintDef{Kind: ConstraintCheck, Columns: []string{"id"}, Expression: "id > 0"}}), "input:ops"},
		{"a check without a condition", tableSet(), &now, req(TableOp{Kind: OpAddConstraint, Constraint: &ConstraintDef{Kind: ConstraintCheck}}), "input:ops"},
		{"a constraint of another kind", tableSet(), &now, req(TableOp{Kind: OpAddConstraint, Constraint: &ConstraintDef{Kind: ConstraintOther, Name: "x"}}), "input:ops"},
		{"a constraint with the engine's text", tableSet(), &now, req(TableOp{Kind: OpAddConstraint, Constraint: &ConstraintDef{Kind: ConstraintUnique, Columns: []string{"id"}, Definition: "UNIQUE"}}), "input:ops"},
		{"a drop of a stale constraint", tableSet(), &now, req(TableOp{Kind: OpDropConstraint, WasConstraint: &ConstraintDef{Kind: ConstraintPrimary, Name: "pk", Columns: []string{"name"}}}), "structure_changed"},
		{"an index of an expression", tableSet(), &now, req(TableOp{Kind: OpMakeIndex, Index: &IndexDef{Parts: []IndexPart{{Expression: "lower(name)"}}}}), "input:ops"},
		{"an index of a prefix the session does not take", tableSet(StructureIndexPrefix), &now, req(TableOp{Kind: OpMakeIndex, Index: &IndexDef{Parts: []IndexPart{{Column: "name", Length: ptr(3)}}}}), "input:ops"},
		{"an index with a condition the session does not take", tableSet(StructureIndexCondition), &now, req(TableOp{Kind: OpMakeIndex, Index: &IndexDef{Parts: []IndexPart{{Column: "name"}}, Condition: "id > 0"}}), "input:ops"},
		{"an index of a name the table has", tableSet(), &now, req(TableOp{Kind: OpMakeIndex, Index: &IndexDef{Name: "ix", Parts: []IndexPart{{Column: "name"}}}}), "input:ops"},
		{"an index of no part", tableSet(), &now, req(TableOp{Kind: OpMakeIndex, Index: &IndexDef{Name: "i2"}}), "input:ops"},
		{"an index option not a choice", tableSet(), &now, req(TableOp{Kind: OpMakeIndex, Index: &IndexDef{Parts: []IndexPart{{Column: "id"}}, Options: map[string]string{"method": "heap"}}}), "input:ops"},
		{"a valid index", tableSet(), &now, req(TableOp{Kind: OpMakeIndex, Index: &IndexDef{Name: "i2", Parts: []IndexPart{{Column: "id", Descending: true}, {Column: "name", Length: ptr(2)}}, Condition: "id > 0", Options: map[string]string{"method": "tree"}}}), ""},
		{"a rename of an index the session does not rename", tableSet(StructureIndexRename), &now, req(TableOp{Kind: OpRenameIndex, WasIndex: &ix, Name: "i2"}), "not_supported"},
		{"a drop of a stale index", tableSet(), &now, req(TableOp{Kind: OpDropIndex, WasIndex: &IndexDef{Name: "ix", Unique: true, Parts: ix.Parts}}), "structure_changed"},
		{"an index named twice", tableSet(), &now, req(TableOp{Kind: OpRenameIndex, WasIndex: &ix, Name: "i2"}, TableOp{Kind: OpDropIndex, WasIndex: &ix}), "input:ops"},
		{"a rename of an index to a name taken", tableSet(), &now, req(TableOp{Kind: OpMakeIndex, Index: &IndexDef{Name: "i2", Parts: []IndexPart{{Column: "id"}}}}, TableOp{Kind: OpRenameIndex, WasIndex: &ix, Name: "i2"}), "input:ops"},
		{"a text past its bound", tableSet(), &now, req(TableOp{Kind: OpTableComment, Comment: strings.Repeat("x", MaxStructureText+1), WasComment: "c"}), "input:ops"},
		{"a text that is not UTF-8", tableSet(), &now, req(TableOp{Kind: OpTableComment, Comment: "\xff", WasComment: "c"}), "input:ops"},
		{"a change of a column read", tableSet(), &now, req(TableOp{Kind: OpChangeColumn, WasColumn: &id, Column: &ColumnDef{Name: "id", Type: ColumnType{Name: "num", Precision: ptr(5), Scale: ptr(6)}}}), "input:ops"},
	}
	for _, c := range cases {
		if got := code(CheckTableRequest(c.set, testForm(), c.now, c.req)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.about, got, c.want)
		}
	}
	// Too many operations is the request's fault, not one operation's: each
	// of the 65 below is valid alone.
	many := make([]TableOp, MaxTableOps+1)
	for i := range many {
		many[i] = TableOp{Kind: OpAddColumn, Column: &ColumnDef{Name: fmt.Sprintf("c%d", i), Type: ColumnType{Name: "int"}, Nullable: true}}
	}
	var in *InputError
	if err := CheckTableRequest(tableSet(), testForm(), &now, req(many...)); !errors.As(err, &in) || in.Index != -1 {
		t.Errorf("65 operations: %v", err)
	}
	if err := CheckTableRequest(tableSet(), testForm(), &now, req(many[:MaxTableOps]...)); err != nil {
		t.Errorf("64 operations: %v", err)
	}
}

// The comparisons see every field of a part.
func TestSameTableSeesEveryField(t *testing.T) {
	a := testTable()
	changes := []func(*TableDef){
		func(d *TableDef) { d.Comment = "x" },
		func(d *TableDef) { d.Options["fast"] = "true" },
		func(d *TableDef) { d.Columns[0].Nullable = true },
		func(d *TableDef) { d.Columns[1].Type.Length = ptr(11) },
		func(d *TableDef) { d.Columns[1].Default = &ColumnDefault{Kind: DefaultValue} },
		func(d *TableDef) { d.Columns[1].Extra = "x" },
		func(d *TableDef) { d.Columns[1].Options = map[string]string{"a": ""} },
		func(d *TableDef) { d.Constraints[0].Columns = []string{"name"} },
		func(d *TableDef) { d.Constraints[0].Definition = "x" },
		func(d *TableDef) { d.Indexes[0].Parts[0].Descending = true },
		func(d *TableDef) { d.Indexes[0].Condition = "x" },
		func(d *TableDef) { d.Indexes = nil },
	}
	for i, change := range changes {
		b := testTable()
		change(&b)
		if SameTable(a, b) {
			t.Errorf("change %d is not seen", i)
		}
	}
	if !SameTable(a, testTable()) {
		t.Errorf("a table is not the same as itself")
	}
}

// A default of NULL is the same as none (ColumnDef.Default); every other
// default is the same only as itself.
func TestADefaultOfNullIsTheSameAsNone(t *testing.T) {
	null := &ColumnDefault{Kind: DefaultNull}
	value := &ColumnDefault{Kind: DefaultValue, Text: "NULL"}
	expr := &ColumnDefault{Kind: DefaultExpression, Text: "NULL"}
	for _, c := range []struct {
		a, b *ColumnDefault
		same bool
	}{
		{nil, nil, true},
		{null, nil, true},
		{nil, null, true},
		{null, &ColumnDefault{Kind: DefaultNull}, true},
		{value, nil, false},
		{value, null, false},
		{expr, null, false},
		{value, expr, false},
		{value, &ColumnDefault{Kind: DefaultValue, Text: "NULL"}, true},
	} {
		if got := SameDefault(c.a, c.b); got != c.same {
			t.Errorf("SameDefault(%+v, %+v) = %v", c.a, c.b, got)
		}
	}
	a, b := testTable(), testTable()
	a.Columns[1].Default, b.Columns[1].Default = nil, null
	if !SameTable(a, b) {
		t.Errorf("a column with a default of NULL is not the same as one with none")
	}
}

// A form breaks the contract with a field of another kind, a label not
// shipped, a type twice, reversed bounds, an unknown action, a class limit for
// no field.
func TestCheckTableForm(t *testing.T) {
	d := stubDriver{info: Info{ID: "alpha", Name: "Alpha"}, texts: bothLanguages("alpha.fast", "alpha.auto", "alpha.method")}
	if err := CheckTableForm(d, testForm()); err != nil {
		t.Fatalf("a valid form: %v", err)
	}
	breaks := []func(*TableForm){
		func(f *TableForm) { f.Table[0].Kind = FieldText },
		func(f *TableForm) { f.Table[0].Label = "alpha.unshipped" },
		func(f *TableForm) { f.Index[0].Choices[0].Label = "alpha.unshipped" },
		func(f *TableForm) { f.Types = append(f.Types, f.Types[0]) },
		func(f *TableForm) { f.Types[1].Length = &TypeParam{Min: 5, Max: 1} },
		func(f *TableForm) { f.Actions = []string{"explode"} },
		func(f *TableForm) { f.ColumnFor["nothing"] = nil },
		func(f *TableForm) { f.Types[0].Schema = "s" },
	}
	for i, b := range breaks {
		f := testForm()
		b(&f)
		if err := CheckTableForm(d, f); err == nil {
			t.Errorf("break %d is not seen", i)
		}
	}
}

// A plan breaks the contract without statements, with parameters, with a note
// not shipped, or when it drops something without a destructive statement.
func TestCheckTablePlan(t *testing.T) {
	d := stubDriver{info: Info{ID: "alpha", Name: "Alpha"}, texts: bothLanguages("alpha.note")}
	r := req(TableOp{Kind: OpDropColumn})
	good := TablePlan{Statements: []PlannedStatement{{Text: "x", Effect: EffectDestructive}}, Notes: []Text{"alpha.note"}}
	if err := CheckTablePlan(d, r, good); err != nil {
		t.Fatalf("a valid plan: %v", err)
	}
	for i, p := range []TablePlan{
		{},
		{Statements: []PlannedStatement{{Text: " ", Effect: EffectDestructive}}},
		{Statements: []PlannedStatement{{Text: "x", Effect: EffectDestructive, Params: []Param{{Role: RoleValue}}}}},
		{Statements: []PlannedStatement{{Text: "x", Effect: EffectDestructive}}, Notes: []Text{"alpha.other"}},
		{Statements: []PlannedStatement{{Text: "x", Effect: EffectStructure}}},
	} {
		if err := CheckTablePlan(d, r, p); err == nil {
			t.Errorf("plan %d breaks the contract unseen", i)
		}
	}
}
