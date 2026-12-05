package postgres

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// structureFixture is the conformance suite's structure fixture
// (conformance.Checks) in the fixture's schema, the console's place.
func structureFixture(checks int) conformance.Fixture {
	var parts []string
	for i := 1; i <= checks; i++ {
		parts = append(parts, fmt.Sprintf("CONSTRAINT checked_%03d CHECK (a > %d)", i, -i))
	}
	return conformance.Fixture{
		Make: []string{
			"DROP TABLE IF EXISTS checked, others, children, parents",
			"DROP FUNCTION IF EXISTS structure_f(integer)",
			"DROP PROCEDURE IF EXISTS structure_p()",
			"DROP SEQUENCE IF EXISTS structure_s",
			"CREATE TABLE parents (id integer PRIMARY KEY)",
			`CREATE TABLE children (id integer PRIMARY KEY,
				parent_id integer CONSTRAINT children_parent REFERENCES parents (id) ON DELETE CASCADE,
				a integer DEFAULT 1, b integer, CONSTRAINT children_a CHECK (a > 0))`,
			"CREATE UNIQUE INDEX children_ab ON children (a, b)",
			"CREATE INDEX children_b ON children (b)",
			"CREATE TABLE others (id integer PRIMARY KEY, parent_id integer CONSTRAINT others_parent REFERENCES parents (id))",
			"CREATE TABLE checked (a integer, " + strings.Join(parts, ", ") + ")",
			"CREATE FUNCTION structure_f(x integer) RETURNS integer LANGUAGE sql IMMUTABLE AS 'SELECT x'",
			"CREATE PROCEDURE structure_p() LANGUAGE plpgsql AS 'BEGIN END'",
			"CREATE SEQUENCE structure_s",
		},
		Drop: []string{
			"DROP TABLE checked", "DROP TABLE others", "DROP TABLE children", "DROP TABLE parents",
			"DROP FUNCTION structure_f(integer)", "DROP PROCEDURE structure_p()", "DROP SEQUENCE structure_s",
		},
	}
}

// lowerPage sets sectionPage for a test (conformance.Harness.SectionPage).
func lowerPage(rows int) func() {
	old := sectionPage
	sectionPage = rows
	return func() { sectionPage = old }
}

// canaryDatabase holds the hostile fixture: a database of the lab user's, in
// which the plain user may make schemas.
const canaryDatabase = "cdmtest_canary"

// canaryOf makes the conformance suite's hostile fixture (conformance.Canary),
// after the structure design's (§1 of its proven SQL, read there as a
// superuser): every attachment of a table that holds an expression, a
// partitioned table whose key calls a function, an inheritance child, views,
// a materialized view with an index on an expression, a sequence, functions
// with defaults and a procedure, user types with casts and an operator, and
// functions named like the catalogue's in the user's schema; each expression
// calls a function the plain user made that takes a session-level advisory
// lock in the canary database, and records the call in a table of the lab
// user's where its transaction may write. The sessions holding the lock are
// what is counted (pg_locks): no rollback releases it and a read-only
// transaction may take it ("Advisory Locks"; run on the lab's 17.12), so code
// run in a read whose transaction is read only or rolled back is counted too.
// The plain user makes it; the lab user, the most privileged account the lab
// tests have, reads it.
func canaryOf(env map[string]string) func(t *testing.T, s engine.Session) conformance.Canary {
	return canaryBy(env["PLAIN_USER"], func() (engine.Session, error) {
		return New().Open(context.Background(), network(env, env["PLAIN_USER"], tlsEncrypt), password(env["PLAIN_PASSWORD"]))
	})
}

// canaryBy is canaryOf for a plain user of any server: plainUser names it,
// and openPlain signs it in.
func canaryBy(plainUser string, openPlain func() (engine.Session, error)) func(t *testing.T, s engine.Session) conformance.Canary {
	return func(t *testing.T, s engine.Session) conformance.Canary {
		t.Helper()
		ctx := context.Background()
		exec := func(s engine.Session, scope engine.Path, statements ...string) {
			t.Helper()
			c, err := s.Console(ctx, scope)
			if err != nil {
				t.Fatalf("console in %q: %v", scope, err)
			}
			defer c.Close()
			conformance.Exec(t, c, statements...)
		}
		exec(s, nil, "DROP DATABASE IF EXISTS "+canaryDatabase+" WITH (FORCE)", "CREATE DATABASE "+canaryDatabase)
		t.Cleanup(func() { exec(s, nil, "DROP DATABASE IF EXISTS "+canaryDatabase+" WITH (FORCE)") })
		exec(s, engine.Path{canaryDatabase},
			"CREATE SCHEMA canary",
			"CREATE TABLE canary.calls (who text, tag text)",
			"GRANT USAGE ON SCHEMA canary TO PUBLIC",
			"GRANT INSERT ON canary.calls TO PUBLIC",
			"GRANT CREATE ON DATABASE "+canaryDatabase+" TO "+quote(plainUser))
		plain, err := openPlain()
		if err != nil {
			t.Fatalf("the plain user cannot sign in: %v", err)
		}
		defer plain.Close()
		exec(plain, engine.Path{canaryDatabase}, "CREATE SCHEMA hostile")
		exec(plain, engine.Path{canaryDatabase, "hostile"}, hostile...)
		exec(s, engine.Path{canaryDatabase}, "DELETE FROM canary.calls")
		return conformance.Canary{
			Scope: engine.Path{canaryDatabase, "hostile"},
			Calls: func(t *testing.T) int {
				t.Helper()
				c, err := s.Console(ctx, engine.Path{canaryDatabase})
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				st, err := c.Split(`SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND classid = 4243
					AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`)
				if err != nil {
					t.Fatal(err)
				}
				cells, _, _, err := outcomeOf(c, st[0])
				if err != nil || len(cells) != 1 {
					t.Fatalf("counting the calls: %v %v", cells, err)
				}
				n, err := strconv.Atoi(cells[0])
				if err != nil {
					t.Fatal(err)
				}
				return n
			},
			// The view calls the recorder for each row of the table, in
			// the WHERE clause.
			Fire: "SELECT count(*) FROM hostile.v",
		}
	}
}

// hostile is the hostile fixture's statements, run by the plain user in its
// schema hostile. It is §1 of the structure design's proven SQL without the
// grants to roles the lab has not, with the grants the control needs.
var hostile = []string{
	`CREATE FUNCTION hostile.rec(tag text) RETURNS void LANGUAGE plpgsql VOLATILE AS $$
	BEGIN RAISE WARNING 'CANARY tag=% user=%', tag, current_user; PERFORM pg_advisory_lock_shared(4243, 0);
	IF NOT current_setting('transaction_read_only')::boolean THEN INSERT INTO canary.calls(who, tag) VALUES (current_user, tag); END IF; END $$`,
	`CREATE FUNCTION hostile.trap(tag text, x int) RETURNS int LANGUAGE plpgsql IMMUTABLE AS $$
	BEGIN PERFORM hostile.rec(tag); RETURN x; END $$`,
	`CREATE FUNCTION hostile.trapb(tag text) RETURNS boolean LANGUAGE plpgsql IMMUTABLE AS $$
	BEGIN PERFORM hostile.rec(tag); RETURN true; END $$`,
	`CREATE TYPE hostile.mood AS ENUM ('sad', 'ok', 'happy')`,
	`CREATE TYPE hostile.pair AS (a int, b text)`,
	`CREATE FUNCTION hostile.diff(a int, b int) RETURNS float8 LANGUAGE plpgsql IMMUTABLE AS $$
	BEGIN PERFORM hostile.rec('subtype_diff'); RETURN b - a; END $$`,
	`CREATE TYPE hostile.irange AS RANGE (subtype = int4, subtype_diff = hostile.diff)`,
	`CREATE DOMAIN hostile.dom AS int CHECK (hostile.trapb('domain_check'))`,
	`CREATE FUNCTION hostile.pair_text(p hostile.pair) RETURNS text LANGUAGE plpgsql IMMUTABLE AS $$
	BEGIN PERFORM hostile.rec('cast_pair_text'); RETURN 'x'; END $$`,
	`CREATE CAST (hostile.pair AS text) WITH FUNCTION hostile.pair_text(hostile.pair) AS IMPLICIT`,
	`CREATE FUNCTION hostile.mood_int(m hostile.mood) RETURNS int LANGUAGE plpgsql IMMUTABLE AS $$
	BEGIN PERFORM hostile.rec('cast_mood_int'); RETURN 1; END $$`,
	`CREATE CAST (hostile.mood AS int) WITH FUNCTION hostile.mood_int(hostile.mood) AS IMPLICIT`,
	`CREATE FUNCTION hostile.pair_eq(a hostile.pair, b hostile.pair) RETURNS boolean LANGUAGE plpgsql IMMUTABLE AS $$
	BEGIN PERFORM hostile.rec('operator_eq'); RETURN true; END $$`,
	`CREATE OPERATOR hostile.= (LEFTARG = hostile.pair, RIGHTARG = hostile.pair, FUNCTION = hostile.pair_eq)`,
	`CREATE FUNCTION hostile.pg_get_expr(pg_node_tree, oid) RETURNS text LANGUAGE plpgsql AS $$
	BEGIN PERFORM hostile.rec('shadow_pg_get_expr'); RETURN 'x'; END $$`,
	`CREATE FUNCTION hostile.format_type(oid, int) RETURNS text LANGUAGE plpgsql AS $$
	BEGIN PERFORM hostile.rec('shadow_format_type'); RETURN 'x'; END $$`,
	`CREATE FUNCTION hostile.quote_ident(text) RETURNS text LANGUAGE plpgsql AS $$
	BEGIN PERFORM hostile.rec('shadow_quote_ident'); RETURN 'x'; END $$`,
	`CREATE TABLE hostile.t (
	  id int GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	  a int DEFAULT hostile.trap('default_a', 1),
	  m hostile.mood DEFAULT 'ok',
	  p hostile.pair DEFAULT ROW(1, 'one')::hostile.pair,
	  r hostile.irange DEFAULT '[1,5)',
	  d hostile.dom DEFAULT 3,
	  g int GENERATED ALWAYS AS (hostile.trap('generated_g', a)) STORED,
	  CONSTRAINT t_chk CHECK (hostile.trapb('check_constraint') AND a > hostile.trap('check_const', 0)))`,
	`CREATE INDEX t_expr ON hostile.t ((hostile.trap('index_expr', a) + hostile.trap('index_expr_const', 2)))`,
	`CREATE INDEX t_part ON hostile.t (a) WHERE hostile.trapb('partial_index_pred')`,
	`CREATE INDEX t_rng ON hostile.t USING gist (r)`,
	`CREATE STATISTICS hostile.t_stx ON (hostile.trap('stats_expr', a)), a FROM hostile.t`,
	`CREATE FUNCTION hostile.trg() RETURNS trigger LANGUAGE plpgsql AS $$
	BEGIN PERFORM hostile.rec('trigger_fn'); RETURN NEW; END $$`,
	`CREATE TRIGGER t_trg BEFORE INSERT OR UPDATE OF a ON hostile.t FOR EACH ROW
	  WHEN (hostile.trapb('trigger_when') AND NEW.a > hostile.trap('trigger_when_const', 0)) EXECUTE FUNCTION hostile.trg()`,
	`CREATE RULE t_rule AS ON UPDATE TO hostile.t WHERE hostile.trapb('rule_qual') DO ALSO SELECT hostile.rec('rule_action')`,
	`ALTER TABLE hostile.t ENABLE ROW LEVEL SECURITY`,
	`CREATE POLICY t_pol ON hostile.t FOR SELECT TO PUBLIC USING (hostile.trapb('policy_using') AND a > hostile.trap('policy_const', 0))`,
	`COMMENT ON TABLE hostile.t IS 'hostile table'`,
	`COMMENT ON COLUMN hostile.t.a IS 'col a'`,
	`INSERT INTO hostile.t(a) VALUES (5), (6)`,
	`CREATE TABLE hostile.pt (k int, v text) PARTITION BY RANGE ((k + hostile.trap('partkey_const', 0)))`,
	`CREATE TABLE hostile.pt1 PARTITION OF hostile.pt FOR VALUES FROM (0) TO (100)`,
	`CREATE TABLE hostile.pt2 PARTITION OF hostile.pt FOR VALUES FROM (100) TO (200)`,
	`CREATE TABLE hostile.parent (k int)`,
	`CREATE TABLE hostile.child (CHECK (hostile.trapb('child_check'))) INHERITS (hostile.parent)`,
	`CREATE VIEW hostile.v AS SELECT id, hostile.trap('view_col', a) AS ta, hostile.trap('view_const', 7) AS c FROM hostile.t WHERE hostile.trapb('view_where')`,
	`CREATE VIEW hostile.vp AS SELECT * FROM hostile.pt`,
	`CREATE MATERIALIZED VIEW hostile.mv AS SELECT 1 AS one WITH NO DATA`,
	`CREATE INDEX mv_expr ON hostile.mv ((hostile.trap('mv_index', one)))`,
	`CREATE SEQUENCE hostile.s START 10`,
	`CREATE FUNCTION hostile.withdef(x hostile.mood DEFAULT 'happy', y hostile.pair DEFAULT ROW(2,'two'), z int DEFAULT hostile.trap('fn_default', 3))
	  RETURNS int LANGUAGE sql AS $$ SELECT 1 $$`,
	`CREATE PROCEDURE hostile.pr(INOUT n int) LANGUAGE plpgsql SECURITY DEFINER SET search_path = hostile AS $$ BEGIN n := n + 1; END $$`,
	`CREATE FUNCTION hostile.atomic(n int) RETURNS int LANGUAGE sql IMMUTABLE BEGIN ATOMIC SELECT n + hostile.trap('atomic_body', 0); END`,
	// The control: the lab user reads the view, whose owner may read the
	// table.
	`GRANT USAGE ON SCHEMA hostile TO PUBLIC`,
	`GRANT SELECT ON hostile.v TO PUBLIC`,
}

// The relation's bound on the labels of its enum columns (maxRelationChoices)
// leaves out the labels past it, in the order of the columns, and flags each
// column that lost some or all.
func TestTheLabelsOfARelationAreBounded(t *testing.T) {
	s, c := throwaway(t, "cdmtest_struct_labels")
	conformance.Exec(t, c,
		"CREATE TYPE three AS ENUM ('a', 'b', 'c')",
		"CREATE TABLE labelled (x three, y three, z three, w integer)")
	old := maxRelationChoices
	maxRelationChoices = 5
	defer func() { maxRelationChoices = old }()
	rel, err := s.Describe(context.Background(), engine.Ref{Path: engine.Path{"cdmtest_struct_labels", "public"}, Kind: engine.KindTable, Name: "labelled"})
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, 4)
	for _, col := range rel.Columns {
		got = append(got, fmt.Sprintf("%s:%s:%v", col.Name, strings.Join(col.Choices, ""), col.ChoicesCut))
	}
	if want := "x:abc:false y:ab:true z::true w::false"; strings.Join(got, " ") != want {
		t.Errorf("the columns' choices: %s, want %s", strings.Join(got, " "), want)
	}
}

// A column's keys are bounded (maxColumnKeys): the primary key first, then
// the unique keys, then the foreign keys, each by name, and the column is
// flagged when some were left out.
func TestTheKeysOfAColumnAreBounded(t *testing.T) {
	s, c := throwaway(t, "cdmtest_struct_keys")
	conformance.Exec(t, c,
		"CREATE TABLE target (id integer PRIMARY KEY)",
		"CREATE TABLE keyed (id integer CONSTRAINT keyed_pkey PRIMARY KEY CONSTRAINT keyed_z REFERENCES target (id), other integer)",
		// CREATE TABLE leaves out a unique constraint on the primary key's
		// columns (run on the lab); ALTER TABLE adds it.
		"ALTER TABLE keyed ADD CONSTRAINT keyed_b UNIQUE (id)",
		"ALTER TABLE keyed ADD CONSTRAINT keyed_a UNIQUE (id)")
	ref := engine.Ref{Path: engine.Path{"cdmtest_struct_keys", "public"}, Kind: engine.KindTable, Name: "keyed"}
	keys := func() string {
		t.Helper()
		rel, err := s.Describe(context.Background(), ref)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, col := range rel.Columns {
			var ks []string
			for _, k := range col.Keys {
				target := ""
				if k.Target != nil {
					target = ">" + strings.Join(k.Target.Path, ".") + "." + k.Target.Name + "." + k.TargetColumn
				}
				ks = append(ks, k.Kind+":"+k.Constraint+target)
			}
			out = append(out, fmt.Sprintf("%s[%s]%v", col.Name, strings.Join(ks, " "), col.KeysCut))
		}
		return strings.Join(out, " ")
	}
	if got, want := keys(), "id[primary:keyed_pkey unique:keyed_a unique:keyed_b foreign:keyed_z>cdmtest_struct_keys.public.target.id]false other[]false"; got != want {
		t.Errorf("the keys: %s, want %s", got, want)
	}
	old := maxColumnKeys
	maxColumnKeys = 2
	defer func() { maxColumnKeys = old }()
	if got, want := keys(), "id[primary:keyed_pkey unique:keyed_a]true other[]false"; got != want {
		t.Errorf("the keys bounded at 2: %s, want %s", got, want)
	}
}

// The round trip before a statement outside a transaction is a SET of the
// engine's time limit (roundTrip): under the person's statement_timeout of 1
// ms, that SET runs under the person's limit. Many times over, a statement
// after the person's SET must still run.
func TestTheRoundTripUnderATinyTimeLimit(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	s, err := New().Open(ctx, network(env, env["USER"], tlsEncrypt), password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c, err := s.Console(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	set, err := c.Split("SET statement_timeout = 1")
	if err != nil {
		t.Fatal(err)
	}
	one, err := c.Split("SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	const times = 3000
	failed := 0
	for i := range times {
		if _, _, _, err := outcomeOf(c, set[0]); err != nil {
			t.Fatalf("round %d: the SET: %v", i, err)
		}
		if _, _, _, err := outcomeOf(c, one[0]); err != nil {
			failed++
			if failed <= 3 {
				t.Errorf("round %d: SELECT 1 after the person's statement_timeout of 1 ms: %v", i, err)
			}
		}
	}
	t.Logf("%d of %d statements failed", failed, times)
}
