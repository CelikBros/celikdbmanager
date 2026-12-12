package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// writeCautionPort is the port of the private cluster of the write caution's
// tests.
const writeCautionPort = 55532

// writeFixture is made by the superuser of the private cluster in its database
// postgres: ownera, an account that is not a superuser, owns the schema a and
// the functions in it; the tables in s are the superuser's, each with one way
// a change of it runs a function of ownera's. Each of ownera's functions calls
// s.rec, the recorder of reachFixture: a session-level advisory lock whose key
// is the phase and whether the code ran with a superuser's rights (ranAs).
func writeFixture(secret string) []string {
	return []string{
		"CREATE ROLE ownera LOGIN PASSWORD '" + secret + "'",
		"CREATE SCHEMA a AUTHORIZATION ownera",
		"CREATE SCHEMA s",
		"GRANT USAGE ON SCHEMA s TO ownera",
		"CREATE TABLE s.phase (n int)",
		"INSERT INTO s.phase VALUES (1)",
		"GRANT SELECT ON s.phase TO PUBLIC",
		`CREATE FUNCTION s.rec() RETURNS void LANGUAGE plpgsql AS $$BEGIN PERFORM pg_advisory_lock_shared(4242,
			(SELECT n FROM s.phase) * 2 + CASE WHEN (SELECT rolsuper FROM pg_roles WHERE rolname = current_user) THEN 1 ELSE 0 END); END$$`,
		// ownera's functions: a trigger's, a WHEN's, a default's, a CHECK's
		// and an immutable one for an index and a generated column.
		`CREATE FUNCTION a.trg() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN PERFORM s.rec();
			IF TG_OP = 'DELETE' THEN RETURN OLD; END IF; RETURN NEW; END$$`,
		`CREATE FUNCTION a.fw(x int) RETURNS boolean LANGUAGE plpgsql AS $$BEGIN PERFORM s.rec(); RETURN true; END$$`,
		`CREATE FUNCTION a.fdef() RETURNS int LANGUAGE plpgsql AS $$BEGIN PERFORM s.rec(); RETURN 1; END$$`,
		`CREATE FUNCTION a.fchk(x int) RETURNS boolean LANGUAGE plpgsql AS $$BEGIN PERFORM s.rec(); RETURN true; END$$`,
		`CREATE FUNCTION a.fimm(x int) RETURNS int LANGUAGE plpgsql IMMUTABLE AS $$BEGIN PERFORM s.rec(); RETURN x; END$$`,
		"ALTER FUNCTION a.trg() OWNER TO ownera",
		"ALTER FUNCTION a.fw(int) OWNER TO ownera",
		"ALTER FUNCTION a.fdef() OWNER TO ownera",
		"ALTER FUNCTION a.fchk(int) OWNER TO ownera",
		"ALTER FUNCTION a.fimm(int) OWNER TO ownera",
		// The superuser's own trigger function, which runs nothing of ownera's.
		`CREATE FUNCTION s.strg() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN
			IF TG_OP = 'DELETE' THEN RETURN OLD; END IF; RETURN NEW; END$$`,
		"CREATE TABLE s.plain (id int PRIMARY KEY, x int)",
		"CREATE TRIGGER t BEFORE INSERT OR UPDATE OR DELETE ON s.plain FOR EACH ROW EXECUTE FUNCTION s.strg()",
		"CREATE TABLE s.trig (id int PRIMARY KEY, x int)",
		"CREATE TRIGGER t BEFORE INSERT OR UPDATE OR DELETE ON s.trig FOR EACH ROW EXECUTE FUNCTION a.trg()",
		"CREATE TABLE s.stmt (id int PRIMARY KEY, x int)",
		"CREATE TRIGGER t AFTER INSERT ON s.stmt FOR EACH STATEMENT EXECUTE FUNCTION a.trg()",
		"CREATE TABLE s.trwhen (id int PRIMARY KEY, x int)",
		"CREATE TRIGGER t BEFORE INSERT ON s.trwhen FOR EACH ROW WHEN (a.fw(NEW.x)) EXECUTE FUNCTION s.strg()",
		"CREATE DOMAIN s.ddef AS int DEFAULT a.fdef()",
		"CREATE TABLE s.domdef (id int PRIMARY KEY, d s.ddef)",
		"CREATE TABLE s.coldef (id int PRIMARY KEY, d int DEFAULT a.fdef())",
		"CREATE TABLE s.chk (id int PRIMARY KEY, x int CHECK (a.fchk(x)))",
		"CREATE TABLE s.idx (id int PRIMARY KEY, x int)",
		"CREATE INDEX ON s.idx (a.fimm(x))",
		"CREATE TABLE s.gen (id int PRIMARY KEY, x int, g int GENERATED ALWAYS AS (a.fimm(x)) STORED)",
		// A foreign key's action runs, in the referencing table, a trigger
		// of ownera's.
		"CREATE TABLE s.parent (id int PRIMARY KEY)",
		"CREATE TABLE s.child (id int PRIMARY KEY, p int REFERENCES s.parent ON DELETE CASCADE)",
		"CREATE TRIGGER t BEFORE DELETE ON s.child FOR EACH ROW EXECUTE FUNCTION a.trg()",
		"INSERT INTO s.parent VALUES (1)",
		"ALTER TABLE s.child DISABLE TRIGGER t",
		"INSERT INTO s.child VALUES (1, 1)",
		"ALTER TABLE s.child ENABLE TRIGGER t",
		// A table that a foreign key only refers to: its row is checked, and
		// a trigger of ownera's on it runs on no change of the referencing
		// table's.
		"CREATE TABLE s.target (id int PRIMARY KEY)",
		"CREATE TRIGGER t BEFORE INSERT OR UPDATE OR DELETE ON s.target FOR EACH ROW EXECUTE FUNCTION a.trg()",
		"CREATE TABLE s.refers (id int PRIMARY KEY, p int REFERENCES s.target)",
		// A partition with a trigger of ownera's, reached by an insert into
		// its partitioned table.
		"CREATE TABLE s.part (id int PRIMARY KEY) PARTITION BY RANGE (id)",
		"CREATE TABLE s.part1 PARTITION OF s.part FOR VALUES FROM (0) TO (100)",
		"CREATE TRIGGER t BEFORE INSERT ON s.part1 FOR EACH ROW EXECUTE FUNCTION a.trg()",
		// A foreign table, of a wrapper without a handler.
		"CREATE FOREIGN DATA WRAPPER nohandler",
		"CREATE SERVER nowhere FOREIGN DATA WRAPPER nohandler",
		"CREATE FOREIGN TABLE s.ft (id int) SERVER nowhere",
		"GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA s TO ownera",
		"UPDATE s.phase SET n = n + 1",
	}
}

// TestTheCautionForASuperusersChange proves the caution of a change on a
// private cluster whose superuser changes rows: every way a change runs a
// function of ownera's that the server knows of (a row trigger, a statement
// trigger, a trigger's WHEN, a domain's and a column's default, a CHECK, an
// index expression, a generated column, a trigger reached by a foreign key's
// action, a partition's trigger) gives a caution that names the account. A
// plan without the token is refused and nothing runs; with it, the change
// runs, and the recorder sees the account's code run with a superuser's
// rights: the control. The token of a read's caution acknowledges no change.
// What is wholly the superuser's, and a table a foreign key only refers to,
// has none; ownera itself never gets one; a caution that arises between the
// plan and the run refuses the run.
func TestTheCautionForASuperusersChange(t *testing.T) {
	cl := startCluster(t, "cdmtest_wcaution_", writeCautionPort, "UTF8")
	su := cl.open(t)
	secret := make([]byte, 16)
	_, _ = rand.Read(secret)
	plainPassword := hex.EncodeToString(secret)
	ctx := context.Background()
	admin, err := su.Console(ctx, engine.Path{"postgres"})
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	conformance.Exec(t, admin, writeFixture(plainPassword)...)
	at := func(name string) engine.Ref {
		return engine.Ref{Path: engine.Path{"postgres", "s"}, Kind: engine.KindTable, Name: name}
	}
	text := func(v string) engine.Value { return engine.Value{Text: v, Size: int64(len(v))} }
	insert := func(table string, set ...engine.Input) engine.ChangeRequest {
		return engine.ChangeRequest{Relation: at(table), Kind: engine.ChangeInsert,
			Set: append([]engine.Input{{Column: "id", Text: "1"}}, set...), Limits: conformance.Limits}
	}
	update := func(table string) engine.ChangeRequest {
		return engine.ChangeRequest{Relation: at(table), Kind: engine.ChangeUpdate,
			Rows: []engine.RowRef{{Values: map[string]engine.Value{"id": text("1"), "x": text("1")}}},
			Set:  []engine.Input{{Column: "x", Text: "2"}}, Limits: conformance.Limits}
	}
	del := func(table string) engine.ChangeRequest {
		return engine.ChangeRequest{Relation: at(table), Kind: engine.ChangeDelete,
			Rows: []engine.RowRef{{Values: map[string]engine.Value{"id": text("1")}}}, Limits: conformance.Limits}
	}
	x1 := engine.Input{Column: "x", Text: "1"}

	t.Run("each way a change runs the account's code gives a caution", func(t *testing.T) {
		readCautions := 0
		defer func() {
			// The read's token was tried where a read has a caution too.
			if readCautions == 0 {
				t.Error("no relation of the fixture has a read's caution, so no read's token was tried on a change")
			}
		}()
		for _, c := range []struct {
			name string
			req  engine.ChangeRequest
		}{
			{"an insert into a table with the account's row trigger", insert("trig", x1)},
			{"a change of it", update("trig")},
			{"a delete from it", del("trig")},
			{"an insert into a table with the account's statement trigger", insert("stmt", x1)},
			{"an insert into a table whose trigger's WHEN calls the account's function", insert("trwhen", x1)},
			{"an insert that takes a domain's default calling the account's function", insert("domdef")},
			{"an insert that takes a column's default calling the account's function", insert("coldef")},
			{"an insert into a table whose CHECK calls the account's function", insert("chk", x1)},
			{"an insert into a table with an index on the account's function", insert("idx", x1)},
			{"an insert into a table whose generated column calls the account's function", insert("gen", x1)},
			{"a delete whose foreign key's action fires the account's trigger", del("parent")},
			{"an insert into a partitioned table whose partition has the account's trigger", insert("part")},
		} {
			ranAs(t, admin)
			rel, err := su.Describe(ctx, c.req.Relation)
			if err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			_, err = su.Plan(ctx, c.req)
			var e *engine.Error
			if !errors.As(err, &e) || e.Code != engine.CodeCaution || e.Caution == nil {
				t.Errorf("%s: a plan without the token: %v", c.name, err)
				continue
			}
			if fmt.Sprint(e.Caution.Owners) != "[ownera]" || e.Caution.Reason != reasonWriteOwners {
				t.Errorf("%s: the caution %+v", c.name, e.Caution)
			}
			if err := engine.CheckCaution(New(), e.Caution); err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
			if rel.Caution != nil {
				// A read's token acknowledges no change.
				readCautions++
				req := c.req
				req.Acknowledged = rel.Caution.Token
				if _, err := su.Plan(ctx, req); engine.CodeOf(err) != engine.CodeCaution {
					t.Errorf("%s: a plan with the token of the read's caution: %v", c.name, err)
				}
			}
			if super, plain := ranAs(t, admin); super || plain {
				t.Errorf("%s: the refused plan ran the account's code (as a superuser %v, as the account %v)", c.name, super, plain)
			}
			req := c.req
			req.Acknowledged = e.Caution.Token
			change, err := su.Plan(ctx, req)
			if err != nil {
				t.Errorf("%s: a plan with the token: %v", c.name, err)
				continue
			}
			if p := change.Plan(); p.Caution == nil || p.Caution.Token != e.Caution.Token {
				t.Errorf("%s: the plan carries the caution %+v", c.name, p.Caution)
			}
			if err := engine.CheckPlan(New(), req, change.Plan()); err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
			if _, err := change.Run(ctx); err != nil {
				t.Errorf("%s: the run: %v", c.name, err)
			}
			super, _ := ranAs(t, admin)
			if !super {
				t.Errorf("%s: the control did not fire: the change ran none of the account's code with a superuser's rights", c.name)
			}
			t.Logf("%s: the read's caution %v; the acknowledged change ran the account's code as a superuser %v",
				c.name, rel.Caution != nil, super)
		}
	})

	t.Run("what runs nothing of the account's has none", func(t *testing.T) {
		for _, c := range []struct {
			name string
			req  engine.ChangeRequest
		}{
			{"an insert into a table wholly the superuser's", insert("plain", x1)},
			{"a change of it", update("plain")},
			{"a delete from it", del("plain")},
		} {
			ranAs(t, admin)
			change, err := su.Plan(ctx, c.req)
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
				continue
			}
			if change.Plan().Caution != nil {
				t.Errorf("%s: a caution %+v", c.name, change.Plan().Caution)
			}
			if _, err := change.Run(ctx); err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
			if super, plain := ranAs(t, admin); super || plain {
				t.Errorf("%s: the account's code ran (as a superuser %v, as the account %v)", c.name, super, plain)
			}
		}
		// A table a foreign key only refers to: an insert into the
		// referencing table checks the row there, and runs no trigger of it.
		conformance.Exec(t, admin, "ALTER TABLE s.target DISABLE TRIGGER t", "INSERT INTO s.target VALUES (1)",
			"ALTER TABLE s.target ENABLE TRIGGER t")
		ranAs(t, admin)
		change, err := su.Plan(ctx, insert("refers", engine.Input{Column: "p", Text: "1"}))
		if err != nil {
			t.Fatalf("an insert into a table that refers to another: %v", err)
		}
		if change.Plan().Caution != nil {
			t.Errorf("an insert into a table that refers to another: a caution %+v", change.Plan().Caution)
		}
		if _, err := change.Run(ctx); err != nil {
			t.Fatal(err)
		}
		if super, plain := ranAs(t, admin); super || plain {
			t.Errorf("the insert that refers to another table ran the account's code (as a superuser %v, as the account %v)", super, plain)
		}
	})

	t.Run("the account itself never gets one", func(t *testing.T) {
		as := cl.openAs(t, "ownera", plainPassword)
		req := insert("trig", x1)
		req.Set = []engine.Input{{Column: "id", Text: "7"}, x1}
		ranAs(t, admin)
		change, err := as.Plan(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if change.Plan().Caution != nil {
			t.Errorf("a caution %+v", change.Plan().Caution)
		}
		if _, err := change.Run(ctx); err != nil {
			t.Fatal(err)
		}
		if super, plain := ranAs(t, admin); super || !plain {
			t.Errorf("the account's change ran its code as a superuser %v, as the account %v", super, plain)
		}
	})

	t.Run("a caution that arises between the plan and the run refuses the run", func(t *testing.T) {
		req := insert("plain", x1)
		req.Set = []engine.Input{{Column: "id", Text: "5"}, x1}
		change, err := su.Plan(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		conformance.Exec(t, admin, "CREATE TRIGGER late BEFORE INSERT ON s.plain FOR EACH ROW EXECUTE FUNCTION a.trg()")
		defer conformance.Exec(t, admin, "DROP TRIGGER late ON s.plain")
		ranAs(t, admin)
		_, err = change.Run(ctx)
		if code := engine.CodeOf(err); code != engine.CodeCaution {
			t.Errorf("the run: %v, want %s", err, engine.CodeCaution)
		}
		if super, plain := ranAs(t, admin); super || plain {
			t.Errorf("the refused run ran the account's code (as a superuser %v, as the account %v)", super, plain)
		}
		if got := must(t, admin, "SELECT count(*) FROM s.plain WHERE id = 5"); got[0] != "0" {
			t.Errorf("the refused run inserted its row")
		}
	})

	t.Run("a foreign table is not changed", func(t *testing.T) {
		rel, err := su.Describe(ctx, at("ft"))
		if err != nil {
			t.Fatal(err)
		}
		if rel.Edit.Insert || rel.Edit.Update || rel.Edit.Delete || rel.Edit.Reason != editForeign {
			t.Errorf("the foreign table: %+v", rel.Edit)
		}
	})
}
