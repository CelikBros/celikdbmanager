package mariadb

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// seenLog is the body of chg_seen's triggers (conformance.ChangeFixture).
const seenLog = "INSERT INTO chg_seen_log (q, l) SELECT INFO, CONCAT(@@max_statement_time, ' ', @@lock_wait_timeout, ' ', " +
	"@@innodb_lock_wait_timeout) FROM information_schema.PROCESSLIST WHERE ID = CONNECTION_ID()"

// changeFixture is the conformance suite's fixture of the changes of rows.
// The tables are InnoDB, which rolls a change back whole.
func changeFixture(*testing.T) conformance.ChangeFixture {
	long := strings.Repeat("x", 10000)
	statement, warning, constraint := engine.CodeStatement, engine.CodeWarning, engine.CodeConstraint
	return conformance.ChangeFixture{
		Make: []string{
			"DROP TABLE IF EXISTS chg, chg_trig, chg_keys, chg_seen, chg_seen_log, chg_slow",
			`CREATE TABLE chg (id int PRIMARY KEY, t text, d varchar(20) DEFAULT 'dflt', g int AS (id * 2) PERSISTENT,
				i2 smallint, i8 bigint, num decimal(10,3), fl double, dt date, ts datetime(6), tm time,
				js json, mood enum('calm', 'glad'), st set('a', 'b'), bn varbinary(16), u uuid, ch char(5), vc varchar(5),
				yr year, ip inet6) ENGINE=InnoDB CHARACTER SET utf8mb4`,
			"CREATE TABLE chg_trig (id int PRIMARY KEY, x text) ENGINE=InnoDB",
			"DELIMITER $$\nCREATE TRIGGER chg_refuse BEFORE INSERT ON chg_trig FOR EACH ROW\n" +
				"BEGIN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'refused by the trigger'; END$$",
			`CREATE TABLE chg_keys (k1 varchar(40), k2 decimal(12,4), k3 datetime(6), k4 uuid, k5 enum('calm', 'glad'), v text,
				PRIMARY KEY (k1, k2, k3, k4, k5)) ENGINE=InnoDB CHARACTER SET utf8mb4`,
			"CREATE TABLE chg_seen (id int PRIMARY KEY, x text) ENGINE=InnoDB CHARACTER SET utf8mb4",
			"CREATE TABLE chg_seen_log (n int AUTO_INCREMENT PRIMARY KEY, q longtext, l text) ENGINE=InnoDB CHARACTER SET utf8mb4",
			// A SET STATEMENT's values are the session's while the
			// statement runs ("SET STATEMENT"). The INFO of the thread
			// is, inside a trigger, the trigger's own statement (run on the
			// lab's 11.8.9), so q is not compared here:
			// TestTheStatementThatRunsIsTheStatementShown proves the text.
			"DELIMITER $$\nCREATE TRIGGER chg_seen_i AFTER INSERT ON chg_seen FOR EACH ROW\n" + seenLog + "$$",
			"DELIMITER $$\nCREATE TRIGGER chg_seen_u AFTER UPDATE ON chg_seen FOR EACH ROW\n" + seenLog + "$$",
			"DELIMITER $$\nCREATE TRIGGER chg_seen_d AFTER DELETE ON chg_seen FOR EACH ROW\n" + seenLog + "$$",
			"CREATE TABLE chg_slow (id int PRIMARY KEY) ENGINE=InnoDB",
			"DELIMITER $$\nCREATE TRIGGER chg_slow BEFORE INSERT ON chg_slow FOR EACH ROW\nSET @chg_slow = SLEEP(" +
				strconv.Itoa(int(conformance.SlowFor.Seconds())) + ")$$",
		},
		Drop:    []string{"DROP TABLE IF EXISTS chg, chg_trig, chg_keys, chg_seen, chg_seen_log, chg_slow"},
		Default: "dflt",
		// max_statement_time: the request's limit of 30 seconds and 2 more;
		// lock_wait_timeout and innodb_lock_wait_timeout: lockWait.
		Seen: "32.000000 1 1",
		Values: []conformance.ChangeValue{
			{Column: "t", Input: "ığüşöç 😀 'q'", Want: "ığüşöç 😀 'q'"},
			{Column: "t", Input: long, Want: long[:conformance.Limits.MaxCellBytes]},
			{Column: "i2", Input: "32767", Want: "32767"},
			{Column: "i2", Input: "-32768", Want: "-32768"},
			// Strict mode refuses a value out of the column's range
			// ("SQL_MODE": STRICT_ALL_TABLES).
			{Column: "i2", Input: "32768", Code: statement},
			{Column: "i2", Input: "abc", Code: statement},
			{Column: "i8", Input: conformance.Big, Want: conformance.Big},
			{Column: "num", Input: "1234567.125", Want: "1234567.125"},
			// A decimal rounded to its scale is a note, not an error, also in
			// strict mode ("DECIMAL": run on the lab's 11.8.9); the driver
			// takes every note and warning as a failure, and rolls back.
			{Column: "num", Input: "1.2345", Code: warning},
			{Column: "num", Input: "12345678.1", Code: statement},
			{Column: "fl", Input: "0.1", Want: "0.1"},
			{Column: "fl", Input: "1e308", Want: "1e308"},
			{Column: "dt", Input: "2024-02-29", Want: "2024-02-29"},
			{Column: "dt", Input: "2023-02-29", Code: statement},
			{Column: "ts", Input: "2024-02-29 13:14:15.123456", Want: "2024-02-29 13:14:15.123456"},
			{Column: "tm", Input: "13:14:15", Want: "13:14:15"},
			{Column: "js", Input: `{"b":1,  "a":2}`, Want: `{"b":1,  "a":2}`},
			// JSON is a text checked by JSON_VALID ("JSON Data Type").
			{Column: "js", Input: "not json", Code: constraint},
			{Column: "mood", Input: "glad", Want: "glad"},
			{Column: "mood", Input: "sad", Code: statement},
			{Column: "st", Input: "b,a", Want: "a,b"},
			{Column: "bn", Input: "00ff10"},
			{Column: "bn", Input: ""},
			{Column: "u", Input: "A0EEBC99-9C0B-4EF8-BB6D-6BB9BD380A11", Want: "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"},
			// A CHAR is read without its padding ("CHAR": "trailing spaces
			// are removed" unless PAD_CHAR_TO_FULL_LENGTH).
			{Column: "ch", Input: "ab", Want: "ab"},
			{Column: "vc", Input: "abcde", Want: "abcde"},
			{Column: "vc", Input: "abcdef", Code: statement},
			{Column: "yr", Input: "2024", Want: "2024"},
			{Column: "ip", Input: "::ffff:192.168.0.1", Want: "::ffff:192.168.0.1"},
		},
		Keys: []conformance.ChangeValue{
			{Column: "k1", Input: `a'b "c" \ ş`, Want: `a'b "c" \ ş`},
			{Column: "k2", Input: "12.5", Want: "12.5000"},
			{Column: "k3", Input: "2024-02-29 13:14:15.5", Want: "2024-02-29 13:14:15.500000"},
			{Column: "k4", Input: "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11", Want: "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"},
			{Column: "k5", Input: "calm", Want: "calm"},
		},
	}
}

// changeRig is a session on a throwaway database with helpers for the tests
// of this file.
type changeRig struct {
	t     *testing.T
	s     engine.Session
	scope engine.Path
}

func (r changeRig) ref(name string, kind engine.Kind) engine.Ref {
	return engine.Ref{Path: r.scope, Kind: kind, Name: name}
}

func (r changeRig) plan(req engine.ChangeRequest) (engine.Change, error) {
	r.t.Helper()
	if req.Limits == (engine.Limits{}) {
		req.Limits = conformance.Limits
	}
	c, err := r.s.Plan(context.Background(), req)
	if err == nil {
		if err := engine.CheckPlan(New(), req, c.Plan()); err != nil {
			r.t.Errorf("the plan breaks the contract: %v", err)
		}
	}
	return c, err
}

func (r changeRig) do(req engine.ChangeRequest) (engine.ChangeResult, error) {
	r.t.Helper()
	c, err := r.plan(req)
	if err != nil {
		return engine.ChangeResult{}, err
	}
	return c.Run(context.Background())
}

// query runs a query through a console and answers the last column of each
// row it gives.
func (r changeRig) query(text string) []string {
	r.t.Helper()
	c, err := r.s.Console(context.Background(), r.scope)
	if err != nil {
		r.t.Fatal(err)
	}
	defer c.Close()
	cells, _, err := outcomeOf(c, splitOne(r.t, c, text))
	if err != nil {
		r.t.Fatalf("%s: %v", text, err)
	}
	return cells
}

func textValue(v string) engine.Value { return engine.Value{Text: v, Size: int64(len(v))} }

func byIDs(ids ...string) []engine.RowRef {
	var out []engine.RowRef
	for _, id := range ids {
		out = append(out, engine.RowRef{Values: map[string]engine.Value{"id": textValue(id)}})
	}
	return out
}

// TestWhichRelationsAreChanged describes a relation of each kind the driver
// decides on and holds each to its editability, reason and notes; then holds
// a table whose storage engine cannot roll back to what its plans say, a
// warning to a rollback, and a column a text cannot be given to.
func TestWhichRelationsAreChanged(t *testing.T) {
	const db = "cdmtest_edit"
	s := throwaway(t, db)
	r := changeRig{t: t, s: s, scope: engine.Path{db}}
	ctx := context.Background()
	execIn(t, s, r.scope,
		"CREATE TABLE plain (id int PRIMARY KEY, t text, g int AS (id + 1) VIRTUAL) ENGINE=InnoDB",
		"CREATE TABLE uniq (a int NOT NULL, b text, UNIQUE KEY (a)) ENGINE=InnoDB",
		"CREATE TABLE nullable_uniq (a int, UNIQUE KEY (a)) ENGINE=InnoDB",
		"CREATE VIEW v AS SELECT id FROM plain",
		"CREATE SEQUENCE sq",
		"CREATE TABLE nokey (a int) ENGINE=InnoDB",
		"CREATE TABLE floatkey (k double PRIMARY KEY) ENGINE=InnoDB",
		"CREATE TABLE bitkey (k bit(4) PRIMARY KEY) ENGINE=InnoDB",
		"CREATE TABLE yearkey (k year PRIMARY KEY, t text) ENGINE=InnoDB",
		"CREATE TABLE versioned (id int PRIMARY KEY, t text) ENGINE=InnoDB WITH SYSTEM VERSIONING",
		"CREATE TABLE triggered (id int PRIMARY KEY) ENGINE=InnoDB",
		"CREATE TRIGGER tr BEFORE INSERT ON triggered FOR EACH ROW SET @x = 1",
		"CREATE TABLE referenced (id int PRIMARY KEY) ENGINE=InnoDB",
		"CREATE TABLE referencing (id int PRIMARY KEY, r int, FOREIGN KEY (r) REFERENCES referenced (id) ON DELETE CASCADE) ENGINE=InnoDB",
		"CREATE TABLE lasting (id int PRIMARY KEY, n decimal(5,1)) ENGINE=MyISAM",
		"CREATE TABLE warned (id int PRIMARY KEY, n decimal(5,1), t varchar(5)) ENGINE=InnoDB",
		"CREATE TABLE bits (id int PRIMARY KEY, b bit(4), p point) ENGINE=InnoDB",
	)

	for _, c := range []struct {
		name   string
		kind   engine.Kind
		reason engine.Text
		notes  []engine.Text
	}{
		{name: "plain", kind: engine.KindTable},
		{name: "uniq", kind: engine.KindTable},
		{name: "nullable_uniq", kind: engine.KindTable, reason: editNoKey},
		{name: "v", kind: engine.KindView, reason: editView},
		{name: "sq", kind: engine.KindTable, reason: editSequence},
		{name: "nokey", kind: engine.KindTable, reason: editNoKey},
		{name: "floatkey", kind: engine.KindTable, reason: editKeyType},
		{name: "bitkey", kind: engine.KindTable, reason: editKeyType},
		{name: "yearkey", kind: engine.KindTable},
		{name: "versioned", kind: engine.KindTable, notes: []engine.Text{noteVersioned}},
		{name: "triggered", kind: engine.KindTable, notes: []engine.Text{noteTriggers}},
		{name: "referenced", kind: engine.KindTable, notes: []engine.Text{noteCascade}},
		{name: "lasting", kind: engine.KindTable, notes: []engine.Text{noteNoRollback}},
	} {
		ref := r.ref(c.name, c.kind)
		rel, err := s.Describe(ctx, ref)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		e := rel.Edit
		editable := c.reason == ""
		if e.Insert != editable || e.Update != editable || e.Delete != editable || e.Reason != c.reason || !slices.Equal(e.Notes, c.notes) {
			t.Errorf("%s: %+v, want reason %q notes %v", c.name, e, c.reason, c.notes)
		}
		if err := engine.CheckEditing(New(), e); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if !editable {
			if _, err := r.plan(engine.ChangeRequest{Relation: ref, Kind: engine.ChangeInsert}); engine.CodeOf(err) != engine.CodeNotSupported {
				t.Errorf("%s: an insert planned: %v", c.name, err)
			}
		}
	}

	t.Run("an insert says nothing of the foreign keys a delete or a change cascades through", func(t *testing.T) {
		ref := r.ref("referenced", engine.KindTable)
		for _, c := range []struct {
			req  engine.ChangeRequest
			want bool
		}{
			{engine.ChangeRequest{Relation: ref, Kind: engine.ChangeInsert, Set: []engine.Input{{Column: "id", Text: "1"}}}, false},
			{engine.ChangeRequest{Relation: ref, Kind: engine.ChangeUpdate, Rows: byIDs("1"), Set: []engine.Input{{Column: "id", Text: "2"}}}, true},
			{engine.ChangeRequest{Relation: ref, Kind: engine.ChangeDelete, Rows: byIDs("1")}, true},
		} {
			change, err := r.plan(c.req)
			if err != nil {
				t.Fatalf("kind %d: %v", c.req.Kind, err)
			}
			if got := slices.Contains(change.Plan().Notes, noteCascade); got != c.want {
				t.Errorf("kind %d: the cascade note %v, want %v (notes %v)", c.req.Kind, got, c.want, change.Plan().Notes)
			}
		}
	})

	t.Run("a table of the server's own is not changed", func(t *testing.T) {
		rel, err := s.Describe(ctx, engine.Ref{Path: engine.Path{"mysql"}, Kind: engine.KindTable, Name: "time_zone_name"})
		if err != nil {
			t.Skipf("the lab user cannot describe a table of the server's own: %v", err)
		}
		if rel.Edit.Insert || rel.Edit.Reason != editSystem {
			t.Errorf("mysql.time_zone_name: %+v", rel.Edit)
		}
	})

	t.Run("a table by a unique key, a year key and a versioned table are changed", func(t *testing.T) {
		if _, err := r.do(engine.ChangeRequest{Relation: r.ref("uniq", engine.KindTable), Kind: engine.ChangeInsert,
			Set: []engine.Input{{Column: "a", Text: "1"}, {Column: "b", Text: "x"}}}); err != nil {
			t.Fatal(err)
		}
		res, err := r.do(engine.ChangeRequest{Relation: r.ref("uniq", engine.KindTable), Kind: engine.ChangeUpdate,
			Rows: []engine.RowRef{{Values: map[string]engine.Value{"a": textValue("1"), "b": textValue("x")}}},
			Set:  []engine.Input{{Column: "b", Text: "y"}}})
		if err != nil || len(res.Row) != 2 || res.Row[1].Text != "y" {
			t.Errorf("a change by a unique key: %+v %v", res, err)
		}
		for _, req := range []engine.ChangeRequest{
			{Kind: engine.ChangeInsert, Set: []engine.Input{{Column: "k", Text: "2024"}, {Column: "t", Text: "a"}}},
			{Kind: engine.ChangeUpdate, Rows: []engine.RowRef{{Values: map[string]engine.Value{"k": textValue("2024"), "t": textValue("a")}}},
				Set: []engine.Input{{Column: "t", Text: "b"}}},
			{Kind: engine.ChangeDelete, Rows: []engine.RowRef{{Values: map[string]engine.Value{"k": textValue("2024")}}}},
		} {
			req.Relation = r.ref("yearkey", engine.KindTable)
			if _, err := r.do(req); err != nil {
				t.Errorf("yearkey, kind %d: %v", req.Kind, err)
			}
		}
		ver := r.ref("versioned", engine.KindTable)
		if _, err := r.do(engine.ChangeRequest{Relation: ver, Kind: engine.ChangeInsert,
			Set: []engine.Input{{Column: "id", Text: "1"}, {Column: "t", Text: "a"}}}); err != nil {
			t.Fatal(err)
		}
		res, err = r.do(engine.ChangeRequest{Relation: ver, Kind: engine.ChangeUpdate,
			Rows: []engine.RowRef{{Values: map[string]engine.Value{"id": textValue("1"), "t": textValue("a")}}},
			Set:  []engine.Input{{Column: "t", Text: "b"}}})
		if err != nil || res.Row == nil {
			t.Fatalf("a change of a versioned table: %+v %v", res, err)
		}
		if got := r.query("SELECT COUNT(*) FROM versioned FOR SYSTEM_TIME ALL"); len(got) != 1 || got[0] != "2" {
			t.Errorf("the history of the versioned table holds %v rows, want 2", got)
		}
	})

	t.Run("a note or a warning rolls the change back and is shown", func(t *testing.T) {
		w := r.ref("warned", engine.KindTable)
		_, err := r.do(engine.ChangeRequest{Relation: w, Kind: engine.ChangeInsert,
			Set: []engine.Input{{Column: "id", Text: "1"}, {Column: "n", Text: "1.25"}}})
		var e *engine.Error
		if !errors.As(err, &e) || e.Code != engine.CodeWarning || !strings.Contains(e.Message, "n") {
			t.Fatalf("an insert with a rounded value: %v", err)
		}
		if got := r.query("SELECT COUNT(*) FROM warned"); got[0] != "0" {
			t.Errorf("the insert that warned left %v rows", got)
		}
		if _, err := r.do(engine.ChangeRequest{Relation: w, Kind: engine.ChangeInsert,
			Set: []engine.Input{{Column: "id", Text: "2"}, {Column: "n", Text: "1.5"}}}); err != nil {
			t.Fatal(err)
		}
		_, err = r.do(engine.ChangeRequest{Relation: w, Kind: engine.ChangeUpdate,
			Rows: []engine.RowRef{{Values: map[string]engine.Value{"id": textValue("2"), "n": textValue("1.5")}}},
			Set:  []engine.Input{{Column: "n", Text: "2.25"}}})
		if engine.CodeOf(err) != engine.CodeWarning {
			t.Errorf("a change with a rounded value: %v", err)
		}
		if got := r.query("SELECT n FROM warned WHERE id = 2"); got[0] != "1.5" {
			t.Errorf("the change that warned left %v", got)
		}
	})

	t.Run("a table that cannot roll back is changed one row at a time, and its plan says so", func(t *testing.T) {
		l := r.ref("lasting", engine.KindTable)
		for _, id := range []string{"1", "2"} {
			c, err := r.plan(engine.ChangeRequest{Relation: l, Kind: engine.ChangeInsert,
				Set: []engine.Input{{Column: "id", Text: id}, {Column: "n", Text: "1.5"}}})
			if err != nil {
				t.Fatal(err)
			}
			if p := c.Plan(); p.AllOrNothing || !slices.Contains(p.Notes, noteNoRollback) {
				t.Errorf("the plan: %+v", p)
			}
			if _, err := c.Run(ctx); err != nil {
				t.Fatal(err)
			}
		}
		var input *engine.InputError
		if _, err := r.plan(engine.ChangeRequest{Relation: l, Kind: engine.ChangeDelete, Rows: byIDs("1", "2")}); !errors.As(err, &input) || input.Field != "rows" {
			t.Errorf("a delete of two rows: %v", err)
		}
		if res, err := r.do(engine.ChangeRequest{Relation: l, Kind: engine.ChangeDelete, Rows: byIDs("1")}); err != nil || res.Deleted != 1 {
			t.Errorf("a delete of one row: %+v %v", res, err)
		}
		// What a failed change did there stays, and the error says so.
		_, err := r.do(engine.ChangeRequest{Relation: l, Kind: engine.ChangeInsert,
			Set: []engine.Input{{Column: "id", Text: "3"}, {Column: "n", Text: "1.25"}}})
		var e *engine.Error
		if !errors.As(err, &e) || e.Code != engine.CodeWarning || !strings.Contains(e.Message, "cannot roll back") {
			t.Errorf("a warned insert into a table that cannot roll back: %v", err)
		}
		if got := r.query("SELECT COUNT(*) FROM lasting WHERE id = 3"); got[0] != "1" {
			t.Errorf("the row of the warned insert: %v, want it left as the error says", got)
		}
	})

	t.Run("a column a text cannot be given to takes NULL only", func(t *testing.T) {
		b := r.ref("bits", engine.KindTable)
		rel, err := s.Describe(ctx, b)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range rel.Columns {
			want := engine.Settable{Insert: true, Update: true, Text: c.Name == "id"}
			if c.Settable != want {
				t.Errorf("%s: %+v, want %+v", c.Name, c.Settable, want)
			}
		}
		var input *engine.InputError
		for _, col := range []string{"b", "p"} {
			if _, err := r.plan(engine.ChangeRequest{Relation: b, Kind: engine.ChangeInsert,
				Set: []engine.Input{{Column: "id", Text: "1"}, {Column: col, Text: "1"}}}); !errors.As(err, &input) || input.Field != "set" {
				t.Errorf("a text for %s: %v", col, err)
			}
		}
		if _, err := r.do(engine.ChangeRequest{Relation: b, Kind: engine.ChangeInsert,
			Set: []engine.Input{{Column: "id", Text: "1"}, {Column: "b", Null: true}, {Column: "p", Null: true}}}); err != nil {
			t.Error(err)
		}
	})
}

// A trigger runs with the rights of its definer ("CREATE TRIGGER": "the
// privileges of the DEFINER account"; "Stored Routine Privileges"), and so do
// the functions of the invoker's security it calls: a change by the lab's most
// privileged account, of a table whose trigger the plain user wrote, runs that
// trigger as the plain user, and the plan carries no caution. A foreign key's
// action fires no trigger ("Foreign Keys": "Triggers are not activated by
// foreign key actions"), and a stored function cannot stand in a DEFAULT, a
// CHECK or a generated column (caution.go): nothing else of another account's
// runs on a change of a table.
func TestAChangeRunsAnotherAccountsTriggerAsThatAccount(t *testing.T) {
	env := lab(t)
	const db = "cdmtest_edit_definer"
	s := throwaway(t, db)
	ctx := context.Background()
	plainUser := "'" + env["PLAIN_USER"] + "'@'%'"
	asRoot(t, env, "GRANT ALL ON "+db+".* TO "+plainUser)
	t.Cleanup(func() { asRoot(t, env, "REVOKE ALL ON "+db+".* FROM "+plainUser) })
	scope := engine.Path{db}
	plain, err := New().Open(ctx, network(env, env["PLAIN_USER"], tlsEncrypt), password(env["PLAIN_PASSWORD"]))
	if err != nil {
		t.Fatalf("the plain user cannot sign in: %v", err)
	}
	defer plain.Close()
	execIn(t, plain, scope,
		"CREATE TABLE calls (id int AUTO_INCREMENT PRIMARY KEY, cur varchar(200), tag varchar(100)) ENGINE=MyISAM",
		"DELIMITER $$\nCREATE FUNCTION f_inv(tag varchar(100)) RETURNS int SQL SECURITY INVOKER MODIFIES SQL DATA\n"+
			"BEGIN INSERT INTO calls (cur, tag) VALUES (CURRENT_USER(), tag); RETURN 1; END$$",
		"CREATE TABLE t (id int PRIMARY KEY, a int) ENGINE=InnoDB",
		"DELIMITER $$\nCREATE TRIGGER t_bi BEFORE INSERT ON t FOR EACH ROW\nBEGIN IF f_inv('insert') > 0 THEN SET NEW.a = NEW.a; END IF; END$$",
		"DELIMITER $$\nCREATE TRIGGER t_bu BEFORE UPDATE ON t FOR EACH ROW\nBEGIN IF f_inv('update') > 0 THEN SET NEW.a = NEW.a; END IF; END$$",
		"DELIMITER $$\nCREATE TRIGGER t_bd BEFORE DELETE ON t FOR EACH ROW\nBEGIN IF f_inv('delete') > 0 THEN SET @x = 1; END IF; END$$",
	)
	r := changeRig{t: t, s: s, scope: scope}
	tbl := r.ref("t", engine.KindTable)
	for _, req := range []engine.ChangeRequest{
		{Kind: engine.ChangeInsert, Set: []engine.Input{{Column: "id", Text: "1"}, {Column: "a", Text: "1"}}},
		{Kind: engine.ChangeUpdate, Rows: []engine.RowRef{{Values: map[string]engine.Value{"id": textValue("1"), "a": textValue("1")}}},
			Set: []engine.Input{{Column: "a", Text: "2"}}},
		{Kind: engine.ChangeDelete, Rows: byIDs("1")},
	} {
		req.Relation = tbl
		c, err := r.plan(req)
		if err != nil {
			t.Fatalf("kind %d: %v", req.Kind, err)
		}
		if c.Plan().Caution != nil {
			t.Errorf("kind %d: a caution: %+v", req.Kind, c.Plan().Caution)
		}
		if _, err := c.Run(ctx); err != nil {
			t.Fatalf("kind %d: %v", req.Kind, err)
		}
	}
	whom := r.query("SELECT CONCAT(tag, ' ', cur) FROM calls ORDER BY id")
	plainAccount := env["PLAIN_USER"] + "@%"
	want := []string{"insert " + plainAccount, "update " + plainAccount, "delete " + plainAccount}
	if !slices.Equal(whom, want) {
		t.Errorf("the trigger ran as %v, want %v", whom, want)
	}
}

// A value the person gave that the column's type refuses is a statement error
// (engine.CodeStatement), as a data exception (SQLSTATE class 22) is on other
// engines: also the two refusals of strict mode whose SQLSTATEs have no class.
func TestAValueTheColumnRefusesIsAStatementError(t *testing.T) {
	for _, c := range []struct {
		number uint16
		state  string
	}{
		{1366, "HY000"}, // incorrect integer value for a column
		{1265, "01000"}, // data truncated for a column (an enum's unknown value)
		{1264, "22003"}, // out of range
		{1406, "22001"}, // too long
		{1292, "22007"}, // incorrect date value
	} {
		if got := codeOfNumber(c.number, c.state); got != engine.CodeStatement {
			t.Errorf("%d (%s): %s, want %s", c.number, c.state, got, engine.CodeStatement)
		}
	}
}

// The statement that runs is the statement the plan showed, byte for byte:
// while a change waits for a row another session holds, the thread's INFO in
// the process list is the text it runs ("Information Schema PROCESSLIST
// Table": "the statement the thread is executing"), read from another
// session; the driver's own reads of the description, which run under a SET
// STATEMENT of their own without changeMode, are left out. The change then answers locked, within the lock limit, and
// changes nothing.
func TestTheStatementThatRunsIsTheStatementShown(t *testing.T) {
	const db = "cdmtest_edit_shown"
	s := throwaway(t, db)
	r := changeRig{t: t, s: s, scope: engine.Path{db}}
	ctx := context.Background()
	execIn(t, s, r.scope, "CREATE TABLE t (id int PRIMARY KEY, x text) ENGINE=InnoDB CHARACTER SET utf8mb4",
		"INSERT INTO t VALUES (1, 'a')")
	holder, err := s.Console(ctx, r.scope)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	conformance.Exec(t, holder, "BEGIN", "UPDATE t SET x = 'held' WHERE id = 1", "INSERT INTO t VALUES (2, 'held')")
	watcher, err := s.Console(ctx, r.scope)
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Close()
	tbl := r.ref("t", engine.KindTable)
	for _, c := range []struct {
		name string
		req  engine.ChangeRequest
		// waits is the statement of the plan that waits for the held row.
		waits int
	}{
		{"an insert of a key another session inserts", engine.ChangeRequest{Relation: tbl, Kind: engine.ChangeInsert,
			Set: []engine.Input{{Column: "id", Text: "2"}, {Column: "x", Text: "it's"}}}, 0},
		{"a change of a held row", engine.ChangeRequest{Relation: tbl, Kind: engine.ChangeUpdate,
			Rows: []engine.RowRef{{Values: map[string]engine.Value{"id": textValue("1"), "x": textValue("a")}}},
			Set:  []engine.Input{{Column: "x", Text: "b"}}}, 0},
		{"a delete of a held row", engine.ChangeRequest{Relation: tbl, Kind: engine.ChangeDelete, Rows: byIDs("1")}, 0},
	} {
		change, err := r.plan(c.req)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		want := change.Plan().Statements[c.waits].Text
		done := make(chan error, 1)
		go func() {
			_, err := change.Run(ctx)
			done <- err
		}()
		var seen []string
	watch:
		for {
			select {
			case err := <-done:
				if engine.CodeOf(err) != engine.CodeLocked {
					t.Errorf("%s: %v, want %s", c.name, err, engine.CodeLocked)
				}
				break watch
			default:
			}
			cells, _, err := outcomeOf(watcher, splitOne(t, watcher,
				"SELECT INFO FROM information_schema.PROCESSLIST WHERE ID <> CONNECTION_ID() AND INFO LIKE '%sql_mode = ''"+changeMode+"'' FOR %'"))
			if err != nil {
				t.Fatalf("%s: the process list: %v", c.name, err)
			}
			seen = append(seen, cells...)
		}
		if len(seen) == 0 {
			t.Errorf("%s: the waiting statement was never seen", c.name)
		}
		for _, text := range seen {
			if text != want {
				t.Errorf("%s: the server ran %q, the plan showed %q", c.name, text, want)
				break
			}
		}
	}
	conformance.Exec(t, holder, "ROLLBACK")
	if got := r.query("SELECT CONCAT(id, x) FROM t ORDER BY id"); !slices.Equal(got, []string{"1a"}) {
		t.Errorf("the table holds %v", got)
	}
}

// A row changed elsewhere in a way the column's collation calls equal is not
// the row the page read: a value read is compared byte for byte (CAST ... AS
// BINARY, rowCondition), whole or by the beginning of a value read cut, so a
// change of letter case only, in a column whose collation ignores case, and
// of trailing spaces only, in a column whose collation pads them ("Character
// Sets and Collations": the _ci collations and PAD SPACE), answers
// row_changed and changes nothing. Untouched, the same plans run: the
// comparison finds the row as it was read.
func TestARowTheCollationCallsEqualIsNotTheRowRead(t *testing.T) {
	const db = "cdmtest_edit_coll"
	s := throwaway(t, db)
	r := changeRig{t: t, s: s, scope: engine.Path{db}}
	ctx := context.Background()
	execIn(t, s, r.scope, "CREATE TABLE c (id int PRIMARY KEY, v varchar(20) CHARACTER SET utf8mb4 COLLATE utf8mb4_general_ci, "+
		"l text CHARACTER SET utf8mb4 COLLATE utf8mb4_general_ci, w text) ENGINE=InnoDB")
	if got := r.query("SELECT CONCAT(STRCMP('abc' COLLATE utf8mb4_general_ci, 'ABC'), ' ', " +
		"STRCMP('abc' COLLATE utf8mb4_general_ci, 'abc  '))"); !slices.Equal(got, []string{"0 0"}) {
		t.Fatalf("the collation does not call the values equal (%v), so this test proves nothing", got)
	}
	long := strings.Repeat("a", conformance.Limits.MaxCellBytes+10)
	cut := engine.Value{Text: long[:conformance.Limits.MaxCellBytes], Size: int64(len(long)), Truncated: true}
	tbl := r.ref("c", engine.KindTable)
	for i, c := range []struct {
		name, column, stored, elsewhere string
		read                            engine.Value
		// after is the value changed elsewhere, its first five characters.
		after string
	}{
		{"letter case only", "v", "'abc'", "'ABC'", textValue("abc"), "ABC"},
		{"trailing spaces only", "v", "'abc'", "'abc  '", textValue("abc"), "abc  "},
		{"letter case only at the beginning of a value read cut", "l", "'" + long + "'", "CONCAT('A', SUBSTRING(l, 2))", cut, "Aaaaa"},
	} {
		for _, kind := range []engine.ChangeKind{engine.ChangeUpdate, engine.ChangeDelete} {
			id := strconv.Itoa(10*i + int(kind))
			execIn(t, s, r.scope, "INSERT INTO c (id, "+c.column+", w) VALUES ("+id+", "+c.stored+", 'x')")
			read := engine.RowRef{Values: map[string]engine.Value{"id": textValue(id), c.column: c.read}}
			req := engine.ChangeRequest{Relation: tbl, Kind: kind, Rows: []engine.RowRef{read}}
			if kind == engine.ChangeUpdate {
				req.Rows[0].Values["w"] = textValue("x")
				req.Set = []engine.Input{{Column: "w", Text: "mine"}}
			}
			change, err := r.plan(req)
			if err != nil {
				t.Fatalf("%s, kind %d: %v", c.name, kind, err)
			}
			execIn(t, s, r.scope, "UPDATE c SET "+c.column+" = "+c.elsewhere+" WHERE id = "+id)
			if _, err := change.Run(ctx); engine.CodeOf(err) != engine.CodeRowChanged {
				t.Errorf("%s, kind %d: %v, want %s", c.name, kind, err, engine.CodeRowChanged)
			}
			if got := r.query("SELECT CONCAT('[', LEFT(" + c.column + ", 5), '] ', w) FROM c WHERE id = " + id); !slices.Equal(got, []string{"[" + c.after + "] x"}) {
				t.Errorf("%s, kind %d: the row holds %v", c.name, kind, got)
			}
			// The control: the same request, on the row as read, runs.
			execIn(t, s, r.scope, "UPDATE c SET "+c.column+" = "+c.stored+" WHERE id = "+id)
			if _, err := r.do(req); err != nil {
				t.Errorf("%s, kind %d: the row as read: %v", c.name, kind, err)
			}
		}
	}
}
