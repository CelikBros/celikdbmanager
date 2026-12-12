package mariadb

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// TestAColumnChangeKeepsWhatItCannotRestate shows on the lab's server that a
// CHANGE COLUMN restating a column without its own CHECK drops the check (the
// statement the driver wrote before such a column was described with it), and
// that the driver now refuses that change of the comment, the default or the
// name, also after a RENAME COLUMN, which keeps the check; that a COMPRESSED
// column, its type read whole, stays COMPRESSED through such a change; and
// that renaming a column a table's own CHECK reads, through either statement,
// keeps the check, which then reads the new name.
func TestAColumnChangeKeepsWhatItCannotRestate(t *testing.T) {
	const db = "cdmtest_fu_keep"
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
	var version string
	if err := raw.QueryRowContext(ctx, "SELECT VERSION()").Scan(&version); err != nil {
		t.Fatal(err)
	}
	t.Logf("server %s", version)

	show := func(t *testing.T, table string) string {
		t.Helper()
		var name, text string
		if err := raw.QueryRowContext(ctx, "SHOW CREATE TABLE "+db+"."+table).Scan(&name, &text); err != nil {
			t.Fatal(err)
		}
		return strings.Join(strings.Fields(text), " ")
	}
	checks := func(t *testing.T, table string) string {
		t.Helper()
		var got sql.NullString
		if err := raw.QueryRowContext(ctx, "SELECT GROUP_CONCAT(CONCAT(CONSTRAINT_NAME, ' ', LEVEL, ' ', CHECK_CLAUSE) ORDER BY CONSTRAINT_NAME SEPARATOR '; ') "+
			"FROM information_schema.CHECK_CONSTRAINTS WHERE CONSTRAINT_SCHEMA = ? AND TABLE_NAME = ?", db, table).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got.String
	}
	// refuses tells whether the server refuses a row that breaks n > 0.
	refuses := func(t *testing.T, table string, id int) bool {
		t.Helper()
		_, err := raw.ExecContext(ctx, "INSERT INTO "+db+"."+table+" (id, "+columnOf(t, raw, db, table)+") VALUES (?, -1)", id)
		return err != nil
	}
	column := func(t *testing.T, ref engine.Ref, name string) engine.ColumnDef {
		t.Helper()
		def, err := tables.TableDef(ctx, ref)
		if err != nil {
			t.Fatal(err)
		}
		col, ok := def.Find(name)
		if !ok {
			t.Fatalf("%s has no column %s", ref.Name, name)
		}
		return col
	}
	changes := []struct {
		about string
		f     func(*engine.ColumnDef)
	}{
		{"the comment", func(c *engine.ColumnDef) { c.Comment = "new" }},
		{"the default", func(c *engine.ColumnDef) { c.Default = &engine.ColumnDefault{Kind: engine.DefaultValue, Text: "7"} }},
		{"the name", func(c *engine.ColumnDef) { c.Name = "renamed" }},
	}
	// before runs the CHANGE COLUMN the driver wrote for a change when the
	// description did not carry the column's CHECK or COMPRESSED (Extra "").
	before := func(t *testing.T, ref engine.Ref, name string, f func(*engine.ColumnDef)) error {
		t.Helper()
		was := column(t, ref, name)
		was.Extra = ""
		col := was
		f(&col)
		w := &tableWriter{req: engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpChangeColumn, WasColumn: &was, Column: &col}}},
			m: modeOf(changeMode)}
		text, err := w.write()
		if err != nil {
			return fmt.Errorf("not written: %w", err)
		}
		t.Logf("  %s", text)
		_, err = raw.ExecContext(ctx, tableSet(engine.StructureRunTimeout)+text)
		return err
	}
	// refused asks the driver for the change and wants it refused.
	refused := func(t *testing.T, ref engine.Ref, name, about string, f func(*engine.ColumnDef)) {
		t.Helper()
		was := column(t, ref, name)
		col := was
		f(&col)
		col.Extra = ""
		_, err := tables.PlanTable(ctx, engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpChangeColumn, WasColumn: &was, Column: &col}}})
		if err == nil {
			t.Errorf("%s of %s (extra %q) was planned", about, ref.Name, was.Extra)
		} else {
			t.Logf("%s of %s (extra %q) is refused: %v", about, ref.Name, was.Extra, err)
		}
	}
	renameColumn := func(ref engine.Ref, from, to string) error {
		was, err := tables.TableDef(ctx, ref)
		if err != nil {
			return err
		}
		col, _ := was.Find(from)
		change, err := tables.PlanTable(ctx, engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpRenameColumn, WasColumn: &col, Name: to}}})
		if err != nil {
			return err
		}
		_, err = change.Run(ctx)
		return err
	}

	for _, storage := range []string{"InnoDB", "Aria"} {
		t.Run(storage, func(t *testing.T) {
			ref := func(name string) engine.Ref { return engine.Ref{Path: scope, Kind: engine.KindTable, Name: name} }

			// (a) A CHECK written with its column.
			for i, c := range changes {
				name := "k" + string(rune('1'+i)) + "_" + storage
				execIn(t, s, scope, "CREATE TABLE "+name+" (id int NOT NULL PRIMARY KEY, n int NULL COMMENT 'old' CHECK (n > 0)) ENGINE="+storage,
					"INSERT INTO "+name+" VALUES (1, 5)")
				if got := column(t, ref(name), "n").Extra; !strings.Contains(got, "CHECK (") {
					t.Errorf("the column's check is not in its description: extra %q", got)
				}
				refused(t, ref(name), "n", c.about, c.f)
				err := before(t, ref(name), "n", c.f)
				t.Logf("column check, %s, the statement written before: %v; checks now %q; %s", c.about, err, checks(t, name), show(t, name))
				if err == nil && refuses(t, name, 2) {
					t.Errorf("column check, %s: the restated column kept its check, so the refusal is not needed", c.about)
				}
			}
			// RENAME COLUMN restates nothing: the check stays, and the
			// renamed column is still described with it.
			name := "k0_" + storage
			execIn(t, s, scope, "CREATE TABLE "+name+" (id int NOT NULL PRIMARY KEY, n int NULL CHECK (n > 0)) ENGINE="+storage)
			if err := renameColumn(ref(name), "n", "m"); err != nil {
				t.Fatalf("RENAME COLUMN of a column with its own check: %v", err)
			}
			t.Logf("column check, RENAME COLUMN: checks now %q; %s", checks(t, name), show(t, name))
			if !refuses(t, name, 2) {
				t.Errorf("column check, RENAME COLUMN: the check is no longer enforced")
			}
			refused(t, ref(name), "m", "the comment after RENAME COLUMN", changes[0].f)

			// (b) A COMPRESSED column.
			for i, c := range changes {
				name := "z" + string(rune('1'+i)) + "_" + storage
				execIn(t, s, scope, "CREATE TABLE "+name+" (id int NOT NULL PRIMARY KEY, n varchar(100) COMPRESSED NULL COMMENT 'old') ENGINE="+storage,
					"INSERT INTO "+name+" VALUES (1, REPEAT('a', 50))")
				was := column(t, ref(name), "n")
				t.Logf("compressed column described as type %q, extra %q", was.Type.Name, was.Extra)
				col := was
				c.f(&col)
				change, err := tables.PlanTable(ctx, engine.TableRequest{Table: ref(name), Ops: []engine.TableOp{{Kind: engine.OpChangeColumn, WasColumn: &was, Column: &col}}})
				if err != nil {
					t.Fatalf("compressed, %s: %v", c.about, err)
				}
				for _, st := range change.Plan().Statements {
					t.Logf("  %s (%v)", st.Text, st.Effect)
				}
				if _, err := change.Run(ctx); err != nil {
					t.Fatalf("compressed, %s: %v", c.about, err)
				}
				after := show(t, name)
				t.Logf("compressed, %s: %s", c.about, after)
				var value string
				if err := raw.QueryRowContext(ctx, "SELECT "+columnOf(t, raw, db, name)+" FROM "+db+"."+name+" WHERE id = 1").Scan(&value); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(strings.ToUpper(after), "COMPRESSED") || value != strings.Repeat("a", 50) {
					t.Errorf("compressed, %s: the column is no longer COMPRESSED or its value changed (%d characters)", c.about, len(value))
				}
			}
			name = "z0_" + storage
			execIn(t, s, scope, "CREATE TABLE "+name+" (id int NOT NULL PRIMARY KEY, n varchar(100) COMPRESSED NULL) ENGINE="+storage)
			if err := renameColumn(ref(name), "n", "m"); err != nil {
				t.Fatalf("RENAME COLUMN of a COMPRESSED column: %v", err)
			}
			if after := show(t, name); !strings.Contains(strings.ToUpper(after), "COMPRESSED") {
				t.Errorf("compressed, RENAME COLUMN: %s", after)
			}

			// (c) A table's own CHECK that reads the column, on a rename
			// through RENAME COLUMN and through CHANGE COLUMN.
			for _, way := range []string{"RENAME COLUMN", "CHANGE COLUMN"} {
				name := "l" + strings.Fields(way)[0][:1] + "_" + storage
				execIn(t, s, scope, "CREATE TABLE "+name+" (id int NOT NULL PRIMARY KEY, n int NULL, CONSTRAINT pos CHECK (n > 0)) ENGINE="+storage)
				var err error
				if way == "RENAME COLUMN" {
					err = renameColumn(ref(name), "n", "m")
				} else {
					was := column(t, ref(name), "n")
					col := was
					col.Name = "m"
					var change engine.TableChange
					change, err = tables.PlanTable(ctx, engine.TableRequest{Table: ref(name), Ops: []engine.TableOp{{Kind: engine.OpChangeColumn, WasColumn: &was, Column: &col}}})
					if err == nil {
						_, err = change.Run(ctx)
					}
				}
				t.Logf("table check, %s: %v; checks now %q; %s", way, err, checks(t, name), show(t, name))
				if !strings.Contains(checks(t, name), "`m`") || !refuses(t, name, 2) {
					t.Errorf("table check, %s: the check is lost, no longer enforced or does not read the new name", way)
				}
			}
		})
	}
}

// columnOf names the second column of a table, whatever it is called now.
func columnOf(t *testing.T, raw *sql.DB, db, table string) string {
	t.Helper()
	var name string
	if err := raw.QueryRow("SELECT COLUMN_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? AND ORDINAL_POSITION = 2",
		db, table).Scan(&name); err != nil {
		t.Fatal(err)
	}
	return "`" + name + "`"
}
