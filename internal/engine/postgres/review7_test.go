package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The tests in this file prove on the lab's engine what the seventh independent
// review of 4 December 2026 found in the drivers, and what was built after it.
// Those that need a private cluster start one under /tmp/cdmtest_fix7e_*.

const fix7Port = 55473

// hostileType is a type made by a role that is not a superuser, with the
// literal a filter on a column of it is tried with.
type hostileType struct {
	name, literal string
}

// The contexts a cast may be made in ("CREATE CAST": EXPLICIT is the default,
// AS ASSIGNMENT, AS IMPLICIT).
var castContexts = []struct{ suffix, clause string }{
	{"e", ""}, {"a", " AS ASSIGNMENT"}, {"i", " AS IMPLICIT"},
}

// hostileSchema makes, as cdmtest_fix7e_owner, a role that is not a superuser,
// the schema hostile: a log any role may write to, and types of every kind such
// a role may make, each with casts of its own in every context and in both
// directions between it and text, integer and json, operators and functions
// named as the driver's own over it, a domain whose CHECK calls the owner's
// function, a range over the owner's enum whose subtype_diff is the owner's,
// a composite holding the domain, and arrays of each. Every function of the
// owner's takes, when it runs, a session-level advisory lock keyed by the
// phase in hostile.phase, which no rollback releases and which a read-only
// transaction may take ("Advisory Locks"; run on the lab's 17.12), and writes
// to hostile.log where its transaction may write. The table hostile.t holds one
// column of each, and columns of built-in types whose text a cast to text
// writes otherwise than the type's output (char(6), inet, bool). Every role
// may read it. It returns the hostile columns with the literal their filters
// are tried with.
func hostileSchema(t *testing.T, admin engine.Console) []hostileType {
	t.Helper()
	run := func(statements ...string) {
		t.Helper()
		for _, st := range statements {
			must(t, admin, st)
		}
	}
	run("CREATE ROLE cdmtest_fix7e_owner NOLOGIN",
		"CREATE SCHEMA hostile AUTHORIZATION cdmtest_fix7e_owner",
		"GRANT USAGE ON SCHEMA hostile TO PUBLIC",
		"SET ROLE cdmtest_fix7e_owner",
		"CREATE TABLE hostile.log (who text, what text)",
		"GRANT INSERT, SELECT ON hostile.log TO PUBLIC",
		"CREATE TABLE hostile.phase (n integer)",
		"INSERT INTO hostile.phase VALUES (1)",
		"GRANT SELECT ON hostile.phase TO PUBLIC",
		// The owner's code: it notes that it ran, as whom, and answers.
		`CREATE FUNCTION hostile.note(what text) RETURNS void LANGUAGE plpgsql AS
			$$BEGIN PERFORM pg_advisory_lock_shared(7007, (SELECT n FROM hostile.phase));
			IF NOT current_setting('transaction_read_only')::boolean THEN INSERT INTO hostile.log VALUES (current_user, what); END IF; END$$`,
		`CREATE FUNCTION hostile.chk(v integer) RETURNS boolean LANGUAGE plpgsql AS
			$$BEGIN PERFORM hostile.note('domain check'); RETURN true; END$$`,
		"CREATE DOMAIN hostile.hd AS integer CHECK (hostile.chk(VALUE))",
		"CREATE DOMAIN hostile.hdt AS text CHECK (hostile.chk(length(VALUE)))",
		"CREATE TYPE hostile.hcd AS (x hostile.hd)",
		"CREATE TYPE hostile.he AS ENUM ('happy', 'sad')",
		`CREATE FUNCTION hostile.diff(a hostile.he, b hostile.he) RETURNS float8 LANGUAGE plpgsql IMMUTABLE AS
			$$BEGIN PERFORM hostile.note('subtype_diff'); RETURN 0; END$$`,
		"CREATE TYPE hostile.hr AS RANGE (SUBTYPE = hostile.he, SUBTYPE_DIFF = hostile.diff)",
	)
	types := []hostileType{
		{"hd", "5"}, {"hdt", "abc"}, {"hcd", "(5)"}, {"hr", "[happy,sad]"}, {"bytea", "(1,x)"},
	}
	// A composite named as one of the server's types, with an implicit cast
	// to it: the driver's SQL for a column of the server's bytea would reach
	// the owner's function through it.
	run("CREATE TYPE hostile.bytea AS (a integer, b text)",
		`CREATE FUNCTION hostile.bytea_to_bytea(v hostile.bytea) RETURNS pg_catalog.bytea LANGUAGE plpgsql AS
			$$BEGIN PERFORM hostile.note('cast bytea to bytea'); RETURN '\x00'; END$$`,
		"CREATE CAST (hostile.bytea AS pg_catalog.bytea) WITH FUNCTION hostile.bytea_to_bytea(hostile.bytea) AS IMPLICIT")
	for _, cx := range castContexts {
		comp, enum := "hc"+cx.suffix, "he"+cx.suffix
		run("CREATE TYPE hostile."+comp+" AS (a integer, b text)",
			"CREATE TYPE hostile."+enum+" AS ENUM ('happy', 'sad')")
		types = append(types, hostileType{comp, "(1,x)"}, hostileType{enum, "happy"})
		owned := []string{comp, enum}
		if cx.suffix == "i" {
			// A cast from a domain is ignored by the server, with a
			// warning; such casts are made all the same, once.
			owned = append(owned, "hd", "hdt", "hr", "hcd")
		}
		for _, typ := range owned {
			value := map[string]string{comp: "'(9,cast)'", enum: "'sad'", "hr": "'[happy,sad]'", "hcd": "'(5)'"}[typ]
			for _, other := range []string{"text", "integer", "boolean", "json", "varchar", "name"} {
				fn := fmt.Sprintf("hostile.%s_%s_to_%s", typ, cx.suffix, other)
				zero := map[string]string{"text": "'cast'", "integer": "0", "boolean": "true", "json": "'{}'",
					"varchar": "'cast'", "name": "'cast'"}[other]
				run(fmt.Sprintf(`CREATE FUNCTION %s(v hostile.%s) RETURNS %s LANGUAGE plpgsql AS
					$$BEGIN PERFORM hostile.note('cast %s to %s'); RETURN %s; END$$`, fn, typ, other, typ, other, zero))
				run(fmt.Sprintf("CREATE CAST (hostile.%s AS %s) WITH FUNCTION %s(hostile.%s)%s", typ, other, fn, typ, cx.clause))
				if value == "" {
					continue
				}
				back := fmt.Sprintf("hostile.%s_%s_from_%s", typ, cx.suffix, other)
				run(fmt.Sprintf(`CREATE FUNCTION %s(v %s) RETURNS hostile.%s LANGUAGE plpgsql AS
					$$BEGIN PERFORM hostile.note('cast %s to %s'); RETURN %s; END$$`, back, other, typ, other, typ, value))
				run(fmt.Sprintf("CREATE CAST (%s AS hostile.%s) WITH FUNCTION %s(%s)%s", other, typ, back, other, cx.clause))
			}
		}
	}
	// Implicit casts from built-in types that have no operator of their own
	// for every comparison (an array, a point, a range) to the owner's
	// types: the owner of the target may make them.
	for _, other := range []string{"integer[]", "point", "int4range"} {
		for _, typ := range []string{"hci", "hei"} {
			fn := fmt.Sprintf("hostile.%s_from_%s", typ, strings.Trim(strings.ReplaceAll(other, "[]", "_arr"), " "))
			value := map[string]string{"hci": "'(9,cast)'", "hei": "'sad'"}[typ]
			run(fmt.Sprintf(`CREATE FUNCTION %s(v %s) RETURNS hostile.%s LANGUAGE plpgsql AS
				$$BEGIN PERFORM hostile.note('cast %s to %s'); RETURN %s; END$$`, fn, other, typ, other, typ, value),
				fmt.Sprintf("CREATE CAST (%s AS hostile.%s) WITH FUNCTION %s(%s) AS IMPLICIT", other, typ, fn, other))
		}
	}
	// Operators and functions named as the driver's own, over the owner's
	// types, in the owner's schema.
	for _, typ := range []string{"hci", "hei", "hd"} {
		for i, op := range []string{"=", "<>", "<", "<=", ">", ">=", "~~"} {
			fn := fmt.Sprintf("hostile.op%d_%s", i, typ)
			run(fmt.Sprintf(`CREATE FUNCTION %s(a hostile.%s, b text) RETURNS boolean LANGUAGE plpgsql AS
				$$BEGIN PERFORM hostile.note('operator %s'); RETURN true; END$$`, fn, typ, op),
				fmt.Sprintf("CREATE OPERATOR hostile.%s (LEFTARG = hostile.%s, RIGHTARG = text, FUNCTION = %s)", op, typ, fn))
		}
		for _, f := range []string{"format(text, hostile.%s)", "left(hostile.%s, integer)", "octet_length(hostile.%s)",
			"char_length(hostile.%s)", "num_nulls(hostile.%s)", "convert_to(hostile.%s, name)", "concat(hostile.%s)"} {
			sig := fmt.Sprintf(f, typ)
			name := sig[:strings.Index(sig, "(")]
			run(fmt.Sprintf(`CREATE FUNCTION hostile.%s RETURNS text LANGUAGE plpgsql AS
				$$BEGIN PERFORM hostile.note('function %s'); RETURN 'fn'; END$$`, sig, name))
		}
	}
	var columns, values []string
	for _, ht := range types {
		columns = append(columns, ht.name+" hostile."+ht.name, ht.name+"_arr hostile."+ht.name+"[]")
		values = append(values, "'"+ht.literal+"'", "ARRAY['"+ht.literal+"']::hostile."+ht.name+"[]")
	}
	run("CREATE TABLE hostile.t (id integer PRIMARY KEY, "+strings.Join(columns, ", ")+
		", j json, ch char(6), ip inet, b boolean, tx text, vc varchar(10), n integer, na integer[], pt point, ir int4range)",
		"INSERT INTO hostile.t VALUES (1, "+strings.Join(values, ", ")+`, '{"a":1}', 'ab', '10.0.0.1', true, 'x', 'y', 1, '{1}', '(1,1)', '[1,3)')`,
		"INSERT INTO hostile.t (id) VALUES (2)",
		// Composites whose every field is NULL: not NULL, written "(,)".
		"INSERT INTO hostile.t (id, hca, hce, hci, hcd, bytea) VALUES (3, '(,)', '(,)', '(,)', '()', '(,)')",
		"GRANT SELECT ON hostile.t TO PUBLIC",
		"ANALYZE hostile.t",
		"RESET ROLE",
		"DELETE FROM hostile.log", "UPDATE hostile.phase SET n = n + 1")
	var out []hostileType
	for _, ht := range types {
		out = append(out, ht, hostileType{ht.name + "_arr", "{" + ht.literal + "}"})
	}
	return append(out, hostileType{"j", `{"a":1}`}, hostileType{"ch", "ab"}, hostileType{"ip", "10.0.0.1"},
		hostileType{"b", "t"}, hostileType{"tx", "x"}, hostileType{"vc", "y"}, hostileType{"n", "1"},
		hostileType{"na", "{1}"}, hostileType{"pt", "(1,1)"}, hostileType{"ir", "[1,3)"})
}

// hostileLog returns what the owner's code noted since the last look, empties
// the log and begins a new phase. Where the code ran in a read-only
// transaction, or one that was rolled back, only its advisory lock is left
// (seen in pg_locks), and the answer says so.
func hostileLog(t *testing.T, admin engine.Console) string {
	t.Helper()
	got := strings.Join(must(t, admin, `SELECT coalesce(string_agg(DISTINCT who || ': ' || what, '; '), '') FROM hostile.log`), "")
	held := strings.Join(must(t, admin, `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND classid = 7007
		AND objid::bigint = (SELECT n FROM hostile.phase)`), "")
	must(t, admin, "DELETE FROM hostile.log")
	must(t, admin, "UPDATE hostile.phase SET n = n + 1")
	if got == "" && held != "0" {
		return "the owner's code ran, in a read-only transaction or one that was rolled back"
	}
	return got
}

var allOps = []struct {
	name string
	op   engine.Operator
}{
	{"=", engine.OpEqual}, {"<>", engine.OpNotEqual}, {"<", engine.OpLess}, {"<=", engine.OpLessOrEqual},
	{">", engine.OpGreater}, {">=", engine.OpGreaterOrEqual}, {"contains", engine.OpContains},
	{"starts with", engine.OpStartsWith}, {"is null", engine.OpIsNull}, {"is not null", engine.OpIsNotNull},
}

// TestTheGridsSQLCallsNothingOfATypesOwner proves the seventh review's finding
// 1 (and 9) closed, on a private cluster: whatever the grid, Count, Describe
// and List do over the columns of hostileSchema, as a superuser and as a role
// that is not one, the driver's SQL calls no function, operator, cast or
// domain check of the owner's types, none of them runs, and every value the
// grid shows is the text the server itself writes for it, as a console shows
// it.
//
// It does not prove that reading a table runs nothing of its owner's: the
// server's planner runs an owner's IMMUTABLE function with constant
// arguments wherever the relation's definition holds one, as in an index
// expression, while it plans any query of the table ("Function Volatility
// Categories": such a function may be pre-evaluated by the optimizer). That
// is the server's planning, not the driver's SQL, and a known limit (the
// eighth review's C1); the last part of this test shows it.
func TestTheGridsSQLCallsNothingOfATypesOwner(t *testing.T) {
	cl := startCluster(t, "cdmtest_fix7e_", fix7Port, "UTF8")
	super := cl.open(t)
	ctx := context.Background()
	admin, err := super.Console(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	columns := hostileSchema(t, admin)
	secret := make([]byte, 16)
	_, _ = rand.Read(secret)
	pw := hex.EncodeToString(secret)
	must(t, admin, "CREATE ROLE cdmtest_fix7e_reader LOGIN PASSWORD '"+pw+"'")
	plain, err := New().Open(ctx, engine.Target{Driver: ID, Values: map[string]string{
		fieldVia: viaSocket, fieldSocket: cl.dir, fieldPort: strconv.Itoa(cl.port),
		fieldUser: "cdmtest_fix7e_reader", fieldDatabase: "postgres",
	}}, password(pw))
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()

	// The server's own spelling of every value, as a console shows it.
	want := map[string][]string{}
	for _, col := range append([]hostileType{{"id", ""}}, columns...) {
		want[col.name] = must(t, admin, "SELECT CASE WHEN num_nulls("+col.name+") = 1 THEN '<NULL>' ELSE format('%s', "+
			col.name+") END FROM hostile.t ORDER BY id")
	}
	if got := hostileLog(t, admin); got != "" {
		t.Fatalf("the console's own reading ran the owner's code: %s", got)
	}
	ref := engine.Ref{Path: engine.Path{"postgres", "hostile"}, Kind: engine.KindTable, Name: "t"}
	for _, who := range []struct {
		name string
		s    engine.Session
	}{{"a superuser", super}, {"a role that is not a superuser", plain}} {
		s := who.s
		rel, err := s.Describe(ctx, ref)
		if err != nil {
			t.Errorf("%s: Describe: %v", who.name, err)
		}
		// The table is the owner's, who is no superuser: a superuser reads
		// it once the caution is acknowledged (caution.go); the role that is
		// not one gets none.
		ack := ""
		if rel.Caution != nil {
			ack = rel.Caution.Token
		}
		if (rel.Caution != nil) != (s == super) {
			t.Errorf("%s: the caution %+v", who.name, rel.Caution)
		}
		if _, err := s.List(ctx, engine.Path{"postgres", "hostile"}, ""); err != nil {
			t.Errorf("%s: List: %v", who.name, err)
		}
		if _, err := s.List(ctx, engine.Path{"postgres"}, ""); err != nil {
			t.Errorf("%s: List: %v", who.name, err)
		}
		if got := hostileLog(t, admin); got != "" {
			t.Errorf("%s: Describe and List ran the owner's code: %s", who.name, got)
		}

		read := func(req engine.ReadRequest) ([][]engine.Value, []engine.Column, error) {
			req.Relation, req.Acknowledged, req.Limits = ref, ack, engine.Limits{Timeout: fix7Limits.Timeout, MaxRows: 100, MaxCellBytes: 4096}
			rows, err := s.Read(ctx, req)
			if err != nil {
				return nil, nil, err
			}
			defer rows.Close()
			var out [][]engine.Value
			for rows.Next(ctx) {
				out = append(out, rows.Row())
			}
			return out, rows.Columns(), rows.Err()
		}
		got, cols, err := read(engine.ReadRequest{Sort: []engine.Order{{Column: "id"}}})
		if err != nil {
			t.Fatalf("%s: Read: %v", who.name, err)
		}
		if log := hostileLog(t, admin); log != "" {
			t.Errorf("%s: a Read without a filter ran the owner's code: %s", who.name, log)
		}
		for i, c := range cols {
			for r, v := range got {
				text := v[i].Text
				if v[i].Null {
					text = "<NULL>"
				}
				if text != want[c.Name][r] {
					t.Errorf("%s: row %d of %s reads %q, the server writes %q", who.name, r+1, c.Name, text, want[c.Name][r])
				}
			}
		}

		// Empty is what the grid shows as empty: a composite whose
		// fields are NULL is not.
		for _, column := range []string{"hci", "hcd", "bytea"} {
			for _, f := range []struct {
				op   engine.Operator
				want string
			}{{engine.OpIsNull, "[2]"}, {engine.OpIsNotNull, "[1 3]"}} {
				rows, _, err := read(engine.ReadRequest{Filter: []engine.Condition{{Column: column, Op: f.op}},
					Sort: []engine.Order{{Column: "id"}}})
				var ids []string
				for _, r := range rows {
					ids = append(ids, r[0].Text)
				}
				if fmt.Sprint(ids) != f.want || err != nil {
					t.Errorf("%s: %s %v reads the rows %v %v, want %s", who.name, column, f.op, ids, err, f.want)
				}
			}
		}
		if log := hostileLog(t, admin); log != "" {
			t.Errorf("%s: an empty filter ran the owner's code: %s", who.name, log)
		}

		refused := map[string][]string{}
		for _, col := range columns {
			for _, op := range allOps {
				filter := []engine.Condition{{Column: col.name, Op: op.op, Value: col.literal}}
				_, _, err := read(engine.ReadRequest{Filter: filter})
				if err != nil {
					refused[string(engine.CodeOf(err))] = append(refused[string(engine.CodeOf(err))], col.name+" "+op.name)
				}
				if log := hostileLog(t, admin); log != "" {
					t.Errorf("%s: Read with %s %s %q ran the owner's code: %s (%v)", who.name, col.name, op.name, col.literal, log, err)
				}
				_, _ = s.Count(ctx, engine.CountRequest{Relation: ref, Filter: filter, Acknowledged: ack, Limits: fix7Limits})
				if log := hostileLog(t, admin); log != "" {
					t.Errorf("%s: Count with %s %s %q ran the owner's code: %s", who.name, col.name, op.name, col.literal, log)
				}
			}
			for _, desc := range []bool{false, true} {
				_, _, err := read(engine.ReadRequest{Sort: []engine.Order{{Column: col.name, Descending: desc}}})
				if err != nil {
					refused["sort "+string(engine.CodeOf(err))] = append(refused["sort "+string(engine.CodeOf(err))], col.name)
				}
				if log := hostileLog(t, admin); log != "" {
					t.Errorf("%s: Read sorted by %s (descending %v) ran the owner's code: %s", who.name, col.name, desc, log)
				}
			}
		}
		for _, estimate := range []bool{false, true} {
			if _, err := s.Count(ctx, engine.CountRequest{Relation: ref, Estimate: estimate, Acknowledged: ack, Limits: fix7Limits}); err != nil {
				t.Errorf("%s: Count: %v", who.name, err)
			}
		}
		if log := hostileLog(t, admin); log != "" {
			t.Errorf("%s: Count ran the owner's code: %s", who.name, log)
		}
		t.Logf("%s: refused: %v", who.name, refused)
	}

	// The known limit: an owner's IMMUTABLE function in an index expression
	// runs, as the reader, when the planner folds it for any query of the
	// table, the grid's included. The catalogue reads of Describe and List
	// do not run it. A superuser is cautioned of it, and a read without the
	// caution's token runs nothing.
	for _, st := range []string{
		"SET ROLE cdmtest_fix7e_owner",
		`CREATE FUNCTION hostile.k(v integer) RETURNS integer LANGUAGE plpgsql IMMUTABLE AS
			$$BEGIN PERFORM hostile.note('index expression'); RETURN v; END$$`,
		"CREATE TABLE hostile.ix (id integer PRIMARY KEY)",
		"CREATE INDEX ON hostile.ix ((id + hostile.k(0)))",
		"INSERT INTO hostile.ix VALUES (1)",
		"GRANT SELECT ON hostile.ix TO PUBLIC",
		"RESET ROLE",
		"DELETE FROM hostile.log",
		"UPDATE hostile.phase SET n = n + 1",
	} {
		must(t, admin, st)
	}
	carrier := engine.Ref{Path: engine.Path{"postgres", "hostile"}, Kind: engine.KindTable, Name: "ix"}
	described, err := super.Describe(ctx, carrier)
	if err != nil {
		t.Errorf("Describe: %v", err)
	}
	if c := described.Caution; c == nil || fmt.Sprint(c.Owners) != "[cdmtest_fix7e_owner]" {
		t.Fatalf("the caution of a table whose index calls the owner's function: %+v", c)
	}
	if _, err := super.List(ctx, engine.Path{"postgres", "hostile"}, ""); err != nil {
		t.Errorf("List: %v", err)
	}
	if got := hostileLog(t, admin); got != "" {
		t.Errorf("Describe and List of a table whose index calls the owner's function ran it: %s", got)
	}
	if _, err := super.Read(ctx, engine.ReadRequest{Relation: carrier, Limits: fix7Limits}); engine.CodeOf(err) != engine.CodeCaution {
		t.Fatalf("a superuser's read without the caution's token: %v", err)
	}
	if got := hostileLog(t, admin); got != "" {
		t.Errorf("a read refused for its caution ran the owner's function: %s", got)
	}
	rows, err := super.Read(ctx, engine.ReadRequest{Relation: carrier, Acknowledged: described.Caution.Token, Limits: fix7Limits})
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next(ctx) {
	}
	_ = rows.Close()
	if got := hostileLog(t, admin); got == "" {
		t.Errorf("the planner did not run the owner's function in the index expression (%q): the known limit has moved", got)
	} else {
		t.Logf("the known limit, the server's planning: on a superuser's read of the table, %s", got)
	}
}

var fix7Limits = engine.Limits{Timeout: 30 * time.Second, MaxRows: 1000, MaxCellBytes: 4096}

// asks fails the test unless the statement is classed to ask, then runs it
// (the person confirmed it) and fails on an error.
func asks(t *testing.T, c engine.Console, text string) {
	t.Helper()
	if e := effectOf(t, text); e != engine.EffectUnknown && e != engine.EffectDestructive {
		t.Errorf("%q is classed %s and runs without a question", text, effectNames[e])
	}
	must(t, c, text)
}

// one returns the only cell a query answers.
func one(t *testing.T, c engine.Console, text string) string {
	t.Helper()
	got := must(t, c, text)
	if len(got) != 1 {
		t.Fatalf("%q answered %v", text, got)
	}
	return got[0]
}

// TestTheSeventhReviewsChangesAsk proves on a private cluster, as its
// superuser, what the seventh review's findings 2 to 6 did on the server, and
// that each of those statements now asks: an unqualified ALTER of the server's
// own function, aggregate, type, collation and text search configuration
// changed them; a search path that names a system schema let an unqualified
// CREATE OR REPLACE FUNCTION replace a built-in function and an ALTER VIEW and
// a DELETE change the information schema; INHERIT and ATTACH PARTITION let a
// role read rows that row level security hid from it; RENAME VALUE changed what
// stored rows read as; a routine's SET of session_replication_role let a
// SELECT break a foreign key.
func TestTheSeventhReviewsChangesAsk(t *testing.T) {
	cl := startCluster(t, "cdmtest_fix7e_", fix7Port, "UTF8")
	c := openIn(t, cl.open(t), nil)

	// 2(a): unqualified names reach pg_catalog first.
	asks(t, c, "ALTER FUNCTION lower(text) RENAME TO cdmtest_lower")
	if got := one(t, c, "SELECT count(*)::text FROM pg_proc WHERE proname = 'cdmtest_lower' AND pronamespace = 'pg_catalog'::regnamespace"); got != "1" {
		t.Errorf("lower was not renamed in pg_catalog: %s", got)
	}
	must(t, c, "ALTER FUNCTION pg_catalog.cdmtest_lower(text) RENAME TO lower")
	asks(t, c, "ALTER AGGREGATE count(*) RENAME TO cdmtest_count")
	must(t, c, "ALTER AGGREGATE pg_catalog.cdmtest_count(*) RENAME TO count")
	asks(t, c, "ALTER TYPE int4 RENAME TO cdmtest_int4")
	if got := one(t, c, "SELECT count(*)::text FROM pg_type WHERE typname = 'cdmtest_int4' AND typnamespace = 'pg_catalog'::regnamespace"); got != "1" {
		t.Errorf("int4 was not renamed in pg_catalog: %s", got)
	}
	must(t, c, "ALTER TYPE pg_catalog.cdmtest_int4 RENAME TO int4")
	asks(t, c, `ALTER COLLATION "C" RENAME TO cdmtest_c`)
	must(t, c, `ALTER COLLATION pg_catalog.cdmtest_c RENAME TO "C"`)
	asks(t, c, "ALTER TEXT SEARCH CONFIGURATION english ALTER MAPPING FOR asciiword WITH simple")
	if got := one(t, c, "SELECT to_tsvector('english', 'running')::text"); got != "'running':1" {
		t.Errorf("the built-in english configuration was not changed: %s", got)
	}
	asks(t, c, "COMMENT ON FUNCTION upper(text) IS 'cdmtest'")
	asks(t, c, "ALTER CONVERSION big5_to_euc_tw RENAME TO cdmtest_conv")
	must(t, c, "ALTER CONVERSION pg_catalog.cdmtest_conv RENAME TO big5_to_euc_tw")

	// 2(b): a system schema in the search path.
	asks(t, c, "SET search_path = pg_catalog")
	must(t, c, "CREATE OR REPLACE FUNCTION upper(text) RETURNS text LANGUAGE sql AS 'SELECT ''cdmtest'''")
	if got := one(t, c, "SELECT pg_catalog.upper('a')"); got != "cdmtest" {
		t.Errorf("the built-in upper was not replaced: %s", got)
	}
	must(t, c, "CREATE OR REPLACE FUNCTION pg_catalog.upper(text) RETURNS text LANGUAGE internal STRICT IMMUTABLE PARALLEL SAFE AS 'upper'")
	asks(t, c, "SET search_path = information_schema")
	must(t, c, "ALTER VIEW tables RENAME TO cdmtest_tables")
	if got := one(t, c, "SELECT count(*)::text FROM pg_class WHERE relname = 'cdmtest_tables' AND relnamespace = 'information_schema'::regnamespace"); got != "1" {
		t.Errorf("information_schema.tables was not renamed: %s", got)
	}
	must(t, c, "ALTER VIEW cdmtest_tables RENAME TO tables")
	must(t, c, "DELETE FROM sql_features WHERE feature_id = 'B011'")
	if got := one(t, c, "SELECT count(*)::text FROM information_schema.sql_features WHERE feature_id = 'B011'"); got != "0" {
		t.Errorf("the row of sql_features was not deleted: %s", got)
	}
	must(t, c, "RESET search_path")
	for _, text := range []string{"SET LOCAL search_path TO information_schema", "SET SESSION search_path = public, pg_toast",
		"SET SCHEMA 'pg_catalog'", `SET search_path = "pg_catalog"`, "SET search_path = 'pg_catalog, public'",
		"SELECT set_config('search_path', 'pg_catalog', false)", "SELECT set_config('search_path', current_setting('search_path'), false)"} {
		asks(t, c, text)
		must(t, c, "RESET search_path")
	}

	// 3: INHERIT and ATTACH PARTITION past row level security.
	secret := make([]byte, 16)
	_, _ = rand.Read(secret)
	pw := hex.EncodeToString(secret)
	for _, st := range []string{
		"CREATE ROLE cdmtest_fix7e_reader LOGIN PASSWORD '" + pw + "'",
		"CREATE TABLE secret (id int, v text)", "INSERT INTO secret VALUES (1, 'hidden')",
		"ALTER TABLE secret ENABLE ROW LEVEL SECURITY", "CREATE POLICY none ON secret USING (false)",
		"CREATE TABLE parent (id int, v text)",
		"CREATE TABLE psecret (id int, v text)", "INSERT INTO psecret VALUES (1, 'hidden too')",
		"ALTER TABLE psecret ENABLE ROW LEVEL SECURITY", "CREATE POLICY none ON psecret USING (false)",
		"CREATE TABLE pparent (id int, v text) PARTITION BY RANGE (id)",
		"GRANT SELECT ON secret, parent, psecret, pparent TO cdmtest_fix7e_reader",
	} {
		must(t, c, st)
	}
	reader, err := New().Open(context.Background(), engine.Target{Driver: ID, Values: map[string]string{
		fieldVia: viaSocket, fieldSocket: cl.dir, fieldPort: strconv.Itoa(cl.port),
		fieldUser: "cdmtest_fix7e_reader", fieldDatabase: "postgres",
	}}, password(pw))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	rc := openIn(t, reader, nil)
	if got := one(t, rc, "SELECT count(*)::text FROM secret"); got != "0" {
		t.Fatalf("row level security does not hide the row: %s", got)
	}
	asks(t, c, "ALTER TABLE secret INHERIT parent")
	if got := one(t, rc, "SELECT coalesce(string_agg(v, ','), '') FROM parent"); got != "hidden" {
		t.Errorf("INHERIT: the reader reads %q through the parent", got)
	} else {
		t.Logf("after INHERIT the reader reads %q through the parent", got)
	}
	asks(t, c, "ALTER TABLE secret NO INHERIT parent")
	asks(t, c, "ALTER TABLE pparent ATTACH PARTITION psecret FOR VALUES FROM (0) TO (100)")
	if got := one(t, rc, "SELECT coalesce(string_agg(v, ','), '') FROM pparent"); got != "hidden too" {
		t.Errorf("ATTACH PARTITION: the reader reads %q through the parent", got)
	} else {
		t.Logf("after ATTACH PARTITION the reader reads %q through the parent", got)
	}
	asks(t, c, "ALTER TABLE pparent DETACH PARTITION psecret")

	// 4: RENAME VALUE changes what every stored row reads as.
	must(t, c, "CREATE TYPE mood AS ENUM ('happy', 'sad')")
	must(t, c, "CREATE TABLE moods (m mood)")
	must(t, c, "INSERT INTO moods VALUES ('happy')")
	asks(t, c, "ALTER TYPE mood RENAME VALUE 'happy' TO 'sad2'")
	if got := one(t, c, "SELECT m::text FROM moods"); got != "sad2" {
		t.Errorf("RENAME VALUE: the row reads %q", got)
	}

	// 6: a routine's SET of a privileged setting.
	for _, st := range []string{
		"CREATE TABLE fk_parent (id int PRIMARY KEY)", "CREATE TABLE fk_child (p int REFERENCES fk_parent)",
		"CREATE FUNCTION orphan() RETURNS void LANGUAGE sql AS 'INSERT INTO fk_child VALUES (42)'",
	} {
		must(t, c, st)
	}
	asks(t, c, "ALTER FUNCTION public.orphan() SET session_replication_role = replica")
	confirmed(t, c, "SELECT orphan()")
	if got := one(t, c, "SELECT count(*)::text FROM fk_child WHERE p NOT IN (SELECT id FROM fk_parent)"); got != "1" {
		t.Errorf("the routine did not break the foreign key: %s", got)
	}
	asks(t, c, "CREATE FUNCTION public.orphan2() RETURNS void LANGUAGE sql SET session_replication_role = replica AS 'INSERT INTO fk_child VALUES (43)'")
	confirmed(t, c, "SELECT orphan2()")
	if got := one(t, c, "SELECT count(*)::text FROM fk_child"); got != "2" {
		t.Errorf("the second routine did not break the foreign key: %s", got)
	}
	for _, text := range []string{
		"ALTER ROLE cdmtest_fix7e_reader SET session_replication_role = replica",
		"ALTER DATABASE postgres SET session_replication_role = replica",
		"ALTER ROLE cdmtest_fix7e_reader SET search_path = pg_catalog",
		"ALTER DATABASE postgres SET search_path = information_schema",
	} {
		if e := effectOf(t, text); e != engine.EffectUnknown {
			t.Errorf("%q is classed %s", text, effectNames[e])
		}
	}
}
