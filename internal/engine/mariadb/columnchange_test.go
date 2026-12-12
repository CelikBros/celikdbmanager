package mariadb

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// TestAColumnChangeIsClassedByWhatChanges plans and runs column changes on
// the lab's server, on a table of each storage engine the form offers first
// (InnoDB, which changes a column in place where it can, and Aria, which
// copies the table): the comment, the default, no default, the name and a
// wider length are planned as structure, not destructive, and keep every
// row; NOT NULL on a column holding a NULL is planned as structure too,
// because the plan's statement runs under STRICT_ALL_TABLES (changeMode) and
// the server refuses it with nothing changed instead of writing another value
// in the NULL's place ("SQL_MODE": strict mode, "Statements with invalid or
// missing data are aborted and rolled back"); a narrower length is planned as
// destructive; AUTO_INCREMENT turned on numbers the rows of 0 anew and is
// planned as destructive; kept on while the comment changes, or turned off, it
// keeps every value (a stored 0 too) and is planned as structure.
func TestAColumnChangeIsClassedByWhatChanges(t *testing.T) {
	const db = "cdmtest_fu_columns"
	s := throwaway(t, db)
	tables := s.(engine.Tables)
	ctx := context.Background()
	scope := engine.Path{db}
	env := lab(t)
	raw, err := rawConn(env, env["USER"], env["PASSWORD"])
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	// rows reads the table's two columns, whatever the second is named now.
	rows := func(t *testing.T, table string) string {
		t.Helper()
		r, err := raw.QueryContext(ctx, "SELECT * FROM "+db+"."+table+" ORDER BY 1")
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		var got []string
		for r.Next() {
			var id int
			var v sql.NullString
			if err := r.Scan(&id, &v); err != nil {
				t.Fatal(err)
			}
			text := "null"
			if v.Valid {
				text = v.String
			}
			got = append(got, strconv.Itoa(id)+"="+text)
		}
		if err := r.Err(); err != nil {
			t.Fatal(err)
		}
		return strings.Join(got, ",")
	}
	for _, storage := range []string{"InnoDB", "Aria"} {
		t.Run(storage, func(t *testing.T) {
			name := "t_" + storage
			ref := engine.Ref{Path: scope, Kind: engine.KindTable, Name: name}
			execIn(t, s, scope, "CREATE TABLE "+name+" (id int NOT NULL PRIMARY KEY, v varchar(10) NULL DEFAULT 'a' COMMENT 'old') ENGINE="+storage,
				"INSERT INTO "+name+" VALUES (1, NULL), (2, 'abcdefghij')")
			const kept = "1=null,2=abcdefghij"
			plan := func(f func(*engine.ColumnDef)) (engine.TableChange, engine.Effect) {
				t.Helper()
				def, err := tables.TableDef(ctx, ref)
				if err != nil {
					t.Fatal(err)
				}
				was, ok := def.Find("v")
				if !ok {
					was, ok = def.Find("label")
				}
				if !ok {
					t.Fatal("the column is gone")
				}
				col := was
				f(&col)
				change, err := tables.PlanTable(ctx, engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpChangeColumn, WasColumn: &was, Column: &col}}})
				if err != nil {
					t.Fatalf("plan: %v", err)
				}
				effect := engine.EffectStructure
				for _, st := range change.Plan().Statements {
					if st.Effect == engine.EffectDestructive || st.Effect == engine.EffectUnknown {
						effect = st.Effect
					}
				}
				return change, effect
			}
			for _, c := range []struct {
				about string
				f     func(*engine.ColumnDef)
			}{
				{"the comment", func(c *engine.ColumnDef) { c.Comment = "new" }},
				{"the default", func(c *engine.ColumnDef) { c.Default = &engine.ColumnDefault{Kind: engine.DefaultValue, Text: "b"} }},
				{"no default", func(c *engine.ColumnDef) { c.Default = nil }},
				{"a wider length", func(c *engine.ColumnDef) { c.Type.Length = iptr(20) }},
				{"the name", func(c *engine.ColumnDef) { c.Name = "label" }},
			} {
				change, effect := plan(c.f)
				if effect != engine.EffectStructure {
					t.Errorf("%s is planned as %v: %v", c.about, effect, change.Plan().Statements)
				}
				if _, err := change.Run(ctx); err != nil {
					t.Errorf("%s: %v", c.about, err)
				}
				if got := rows(t, name); got != kept {
					t.Errorf("after %s the rows are %s", c.about, got)
				}
			}
			execIn(t, s, scope, "ALTER TABLE "+name+" CHANGE label v varchar(10) NULL")
			change, effect := plan(func(c *engine.ColumnDef) { c.Nullable = false })
			if effect != engine.EffectStructure {
				t.Errorf("NOT NULL is planned as %v", effect)
			}
			_, err := change.Run(ctx)
			t.Logf("NOT NULL on a column holding a NULL: %v", err)
			if err == nil {
				t.Errorf("NOT NULL on a column holding a NULL ran")
			}
			def, _ := tables.TableDef(ctx, ref)
			if v, _ := def.Find("v"); !v.Nullable {
				t.Errorf("the column is NOT NULL after a refused run")
			}
			if got := rows(t, name); got != kept {
				t.Errorf("after the refused NOT NULL the rows are %s", got)
			}
			if _, effect := plan(func(c *engine.ColumnDef) { c.Type.Length = iptr(5) }); effect != engine.EffectDestructive {
				t.Errorf("a narrower length is planned as %v", effect)
			}

			// AUTO_INCREMENT turned on, under the plan's own sql_mode
			// (changeMode, without NO_AUTO_VALUE_ON_ZERO), numbers the rows
			// of 0 anew: planned as destructive; kept on while the comment
			// changes, or turned off, it changes no value: planned as
			// structure.
			autoName := "a_" + storage
			autoRef := engine.Ref{Path: scope, Kind: engine.KindTable, Name: autoName}
			execIn(t, s, scope, "CREATE TABLE "+autoName+" (id int NOT NULL PRIMARY KEY, n int NOT NULL, KEY (n)) ENGINE="+storage,
				"INSERT INTO "+autoName+" VALUES (1, 0), (2, 0), (3, 5), (4, 7)")
			const before = "1=0,2=0,3=5,4=7"
			setAuto := func(on, comment string) (engine.TableChange, engine.Effect) {
				t.Helper()
				def, err := tables.TableDef(ctx, autoRef)
				if err != nil {
					t.Fatal(err)
				}
				was, _ := def.Find("n")
				col := was
				col.Options = map[string]string{optUnsigned: was.Options[optUnsigned], optAuto: on}
				col.Comment = comment
				change, err := tables.PlanTable(ctx, engine.TableRequest{Table: autoRef, Ops: []engine.TableOp{{Kind: engine.OpChangeColumn, WasColumn: &was, Column: &col}}})
				if err != nil {
					t.Fatalf("plan: %v", err)
				}
				effect := engine.EffectStructure
				for _, st := range change.Plan().Statements {
					if st.Effect == engine.EffectDestructive || st.Effect == engine.EffectUnknown {
						effect = st.Effect
					}
				}
				return change, effect
			}
			change, effect = setAuto("true", "")
			if effect != engine.EffectDestructive {
				t.Errorf("AUTO_INCREMENT turned on is planned as %v: %v", effect, change.Plan().Statements)
			}
			if _, err := change.Run(ctx); err != nil {
				t.Fatalf("AUTO_INCREMENT turned on: %v", err)
			}
			numbered := rows(t, autoName)
			t.Logf("AUTO_INCREMENT turned on: the rows %s became %s", before, numbered)
			if numbered == before || !strings.HasSuffix(numbered, ",3=5,4=7") {
				t.Errorf("AUTO_INCREMENT turned on: the rows %s became %s; want the rows of 0 numbered anew, the others kept", before, numbered)
			}
			// A 0 stored in the column while it is AUTO_INCREMENT (only
			// possible under NO_AUTO_VALUE_ON_ZERO) stays 0 when the column
			// keeps AUTO_INCREMENT and only its comment changes.
			if _, err := raw.ExecContext(ctx, "SET STATEMENT sql_mode = 'NO_AUTO_VALUE_ON_ZERO' FOR INSERT INTO "+db+"."+autoName+" VALUES (5, 0)"); err != nil {
				t.Fatal(err)
			}
			numbered = rows(t, autoName)
			change, effect = setAuto("true", "noted")
			if effect != engine.EffectStructure {
				t.Errorf("an AUTO_INCREMENT column's comment is planned as %v: %v", effect, change.Plan().Statements)
			}
			if _, err := change.Run(ctx); err != nil {
				t.Fatalf("an AUTO_INCREMENT column's comment: %v", err)
			}
			if got := rows(t, autoName); got != numbered || !strings.HasSuffix(got, ",5=0") {
				t.Errorf("an AUTO_INCREMENT column's comment: the rows %s became %s", numbered, got)
			} else {
				t.Logf("an AUTO_INCREMENT column's comment: the rows stay %s", got)
			}
			change, effect = setAuto("false", "noted")
			if effect != engine.EffectStructure {
				t.Errorf("AUTO_INCREMENT turned off is planned as %v: %v", effect, change.Plan().Statements)
			}
			if _, err := change.Run(ctx); err != nil {
				t.Fatalf("AUTO_INCREMENT turned off: %v", err)
			}
			if got := rows(t, autoName); got != numbered {
				t.Errorf("AUTO_INCREMENT turned off: the rows %s became %s", numbered, got)
			} else {
				t.Logf("AUTO_INCREMENT turned off: the rows stay %s", got)
			}
		})
	}
}

// TestAColumnIsMovedByItsPlaceAlone moves a column changed in nothing but its
// place, first and then after another column, on the lab's server: the plan
// writes the move as a change of structure, it runs, the columns stand in the
// new order and every row is kept.
func TestAColumnIsMovedByItsPlaceAlone(t *testing.T) {
	const db = "cdmtest_fu_place"
	s := throwaway(t, db)
	tables := s.(engine.Tables)
	ctx := context.Background()
	ref := engine.Ref{Path: engine.Path{db}, Kind: engine.KindTable, Name: "t"}
	execIn(t, s, engine.Path{db}, "CREATE TABLE t (id int NOT NULL PRIMARY KEY, a varchar(10) NULL, b int NULL)",
		"INSERT INTO t VALUES (1, 'x', 10), (2, NULL, 20)")
	env := lab(t)
	raw, err := rawConn(env, env["USER"], env["PASSWORD"])
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	state := func() (order, rows string) {
		t.Helper()
		def, err := tables.TableDef(ctx, ref)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, c := range def.Columns {
			names = append(names, c.Name)
		}
		var got sql.NullString
		if err := raw.QueryRowContext(ctx, "SELECT GROUP_CONCAT(CONCAT_WS('/', id, IFNULL(a, 'null'), b) ORDER BY id) FROM "+db+".t").Scan(&got); err != nil {
			t.Fatal(err)
		}
		return strings.Join(names, ","), got.String
	}
	_, kept := state()
	for _, c := range []struct {
		place *engine.ColumnPlace
		order string
	}{
		{&engine.ColumnPlace{First: true}, "b,id,a"},
		{&engine.ColumnPlace{After: "a"}, "id,a,b"},
	} {
		def, err := tables.TableDef(ctx, ref)
		if err != nil {
			t.Fatal(err)
		}
		was, _ := def.Find("b")
		col := was
		change, err := tables.PlanTable(ctx, engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpChangeColumn, WasColumn: &was, Column: &col, Place: c.place}}})
		if err != nil {
			t.Fatalf("plan of a move to %s: %v", c.order, err)
		}
		statements := change.Plan().Statements
		if len(statements) != 1 || statements[0].Effect != engine.EffectStructure {
			t.Fatalf("a move to %s is planned as %v", c.order, statements)
		}
		if _, err := change.Run(ctx); err != nil {
			t.Fatalf("a move to %s: %v", c.order, err)
		}
		order, rows := state()
		t.Logf("%s: the columns are %s, the rows %s", statements[0].Text, order, rows)
		if order != c.order || rows != kept {
			t.Errorf("after a move to %s the columns are %s and the rows %s (were %s)", c.order, order, rows, kept)
		}
	}
}
