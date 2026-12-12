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
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// cautionsOf makes the conformance suite's relations for the caution, on the
// shared lab, whose user is not a superuser: a view of the plain user's that
// calls the plain user's function, and the plain user's table. An account
// that is not a superuser never gets a caution, so each must read without
// one.
func cautionsOf(env map[string]string) func(t *testing.T, s engine.Session) []conformance.CautionCase {
	return func(t *testing.T, s engine.Session) []conformance.CautionCase {
		t.Helper()
		const db = "cdmtest_caution"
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
		dropDatabaseIn(t, s, db)
		exec(s, nil, "CREATE DATABASE "+db)
		t.Cleanup(func() { dropDatabaseIn(t, s, db) })
		exec(s, engine.Path{db}, "GRANT CREATE ON DATABASE "+db+" TO "+quote(env["PLAIN_USER"]))
		plain, err := New().Open(ctx, network(env, env["PLAIN_USER"], tlsEncrypt), password(env["PLAIN_PASSWORD"]))
		if err != nil {
			t.Fatalf("the plain user cannot sign in: %v", err)
		}
		defer plain.Close()
		exec(plain, engine.Path{db},
			"CREATE SCHEMA theirs",
			"CREATE FUNCTION theirs.f(x int) RETURNS int LANGUAGE sql IMMUTABLE AS 'SELECT x'",
			"CREATE TABLE theirs.t (id int PRIMARY KEY, x int)",
			"INSERT INTO theirs.t VALUES (1, 1), (2, 2)",
			"CREATE VIEW theirs.v AS SELECT id, theirs.f(x) AS y FROM theirs.t",
			"GRANT USAGE ON SCHEMA theirs TO PUBLIC",
			"GRANT SELECT ON theirs.t, theirs.v TO PUBLIC")
		var super string
		c, err := s.Console(ctx, engine.Path{db})
		if err != nil {
			t.Fatal(err)
		}
		st, _ := c.Split("SELECT rolsuper::text FROM pg_roles WHERE rolname = current_user")
		cells, _, _, err := outcomeOf(c, st[0])
		_ = c.Close()
		if err != nil || len(cells) != 1 {
			t.Fatalf("asking whether the reader is a superuser: %v %v", cells, err)
		}
		if super = cells[0]; super != "false" {
			t.Fatalf("the lab's reader is a superuser (%s); the suite expects an account that is not", super)
		}
		at := func(name string, kind engine.Kind) engine.Ref {
			return engine.Ref{Path: engine.Path{db, "theirs"}, Kind: kind, Name: name}
		}
		return []conformance.CautionCase{
			{Name: "another account's view, read by an account that is not a superuser", Ref: at("v", engine.KindView)},
			{Name: "another account's table, read by an account that is not a superuser", Ref: at("t", engine.KindTable)},
		}
	}
}

// ranAs reads reachFixture's record: whether ownera's code ran since the last
// look with a superuser's rights, and with an account's that is not one. Then
// it begins a new phase.
func ranAs(t *testing.T, admin engine.Console) (super, plain bool) {
	t.Helper()
	got := strings.Join(must(t, admin, `SELECT coalesce(string_agg(DISTINCT (objid::bigint % 2)::text, ','), '')
		FROM pg_locks WHERE locktype = 'advisory' AND classid = 4242 AND objid::bigint / 2 = (SELECT n FROM s.phase)`), "")
	must(t, admin, "UPDATE s.phase SET n = n + 1")
	return strings.Contains(got, "1"), strings.Contains(got, "0")
}

// readAll reads a relation through to its last row, with an acknowledged
// caution's token.
func readAll(s engine.Session, ref engine.Ref, ack string) error {
	rows, err := s.Read(context.Background(), engine.ReadRequest{Relation: ref, Acknowledged: ack, Limits: conformance.Limits})
	if err != nil {
		return err
	}
	for rows.Next(context.Background()) {
	}
	err = rows.Err()
	_ = rows.Close()
	return err
}

// cautionPort is the port of the private cluster of the caution's tests.
const cautionPort = 55531

// openAs signs in to a private cluster as another user.
func (c cluster) openAs(t *testing.T, user, secret string) engine.Session {
	t.Helper()
	s, err := New().Open(context.Background(), engine.Target{Driver: ID, Values: map[string]string{
		fieldVia: viaSocket, fieldSocket: c.dir, fieldPort: strconv.Itoa(c.port),
		fieldUser: user, fieldDatabase: "postgres",
	}}, password(secret))
	if err != nil {
		t.Fatalf("signing in as %s: %v", user, err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// cautionFixture is made by the superuser of the private cluster in its
// database postgres: ownera, an account that is not a superuser, owns the
// schema a, its functions (one SECURITY DEFINER), a view and two child
// tables; everything in the schema s is the superuser's.
func cautionFixture(secret string) []string {
	return []string{
		"CREATE ROLE ownera LOGIN PASSWORD '" + secret + "'",
		"CREATE ROLE ownerb NOLOGIN",
		"CREATE SCHEMA a AUTHORIZATION ownera",
		"CREATE SCHEMA s",
		"GRANT USAGE ON SCHEMA s TO ownera",
		"CREATE FUNCTION a.f(x int) RETURNS int LANGUAGE sql IMMUTABLE AS 'SELECT x'",
		"CREATE FUNCTION a.f2(x int) RETURNS int LANGUAGE sql IMMUTABLE AS 'SELECT x'",
		"CREATE FUNCTION a.fb(x int) RETURNS boolean LANGUAGE sql IMMUTABLE AS 'SELECT true'",
		"CREATE FUNCTION a.fsec(x int) RETURNS int LANGUAGE sql IMMUTABLE SECURITY DEFINER AS 'SELECT x'",
		"ALTER FUNCTION a.f(int) OWNER TO ownera",
		"ALTER FUNCTION a.f2(int) OWNER TO ownera",
		"ALTER FUNCTION a.fb(int) OWNER TO ownera",
		"ALTER FUNCTION a.fsec(int) OWNER TO ownera",
		"CREATE TABLE s.plain (id int PRIMARY KEY, x int)",
		"INSERT INTO s.plain VALUES (1, 1), (2, 2)",
		"CREATE TABLE s.plain2 (id int PRIMARY KEY)",
		"CREATE VIEW s.v_fn AS SELECT id, a.f(x) AS y FROM s.plain",
		"CREATE VIEW s.v_fn2 AS SELECT id, a.f2(x) AS y FROM s.plain",
		"CREATE VIEW s.v_secdef AS SELECT id, a.fsec(x) AS y FROM s.plain",
		"CREATE VIEW s.v_two AS SELECT p.id FROM s.plain p JOIN s.plain2 q ON q.id = p.id",
		"CREATE VIEW s.v_mid AS SELECT id FROM s.plain",
		"GRANT SELECT ON s.plain TO ownera",
		"CREATE VIEW a.v_own AS SELECT id, x FROM s.plain",
		"ALTER VIEW a.v_own OWNER TO ownera",
		"CREATE TABLE s.pol (id int, x int)",
		"INSERT INTO s.pol VALUES (1, 1)",
		"ALTER TABLE s.pol ENABLE ROW LEVEL SECURITY",
		"CREATE POLICY p ON s.pol USING (a.fb(x))",
		"CREATE TABLE s.gen (id int, x int, g int GENERATED ALWAYS AS (a.f(x)) STORED)",
		"INSERT INTO s.gen (id, x) VALUES (1, 1)",
		"CREATE TABLE s.parent (id int)",
		"CREATE TABLE a.child () INHERITS (s.parent)",
		"ALTER TABLE a.child OWNER TO ownera",
		"CREATE TABLE s.parent2 (id int)",
		"CREATE TABLE a.child2a () INHERITS (s.parent2)",
		"ALTER TABLE a.child2a OWNER TO ownera",
		"CREATE TABLE s.wide (id int)",
		"DO $$ BEGIN FOR i IN 1..3000 LOOP EXECUTE format('CREATE TABLE s.%I () INHERITS (s.wide)', 'wide_' || i); END LOOP; END $$",
		"GRANT SELECT ON ALL TABLES IN SCHEMA s TO ownera",
	}
}

// reachFixture is made after cautionFixture: what a superuser's read runs of
// ownera's through a way the reach must follow. s.rec records each run with a
// session-level advisory lock, which no rollback releases and which a read-only
// transaction may take ("Advisory Locks"; "pg_locks"): its key is the phase of
// s.phase and whether the code ran with a superuser's rights. Each of ownera's
// functions calls it.
var reachFixture = []string{
	"CREATE TABLE s.phase (n int)",
	"INSERT INTO s.phase VALUES (1)",
	"GRANT SELECT ON s.phase TO PUBLIC",
	`CREATE FUNCTION s.rec() RETURNS void LANGUAGE plpgsql AS $$BEGIN PERFORM pg_advisory_lock_shared(4242,
		(SELECT n FROM s.phase) * 2 + CASE WHEN (SELECT rolsuper FROM pg_roles WHERE rolname = current_user) THEN 1 ELSE 0 END); END$$`,
	// A SECURITY DEFINER function its owner may make INVOKER at any time.
	`CREATE FUNCTION a.sd(x int) RETURNS int LANGUAGE plpgsql SECURITY DEFINER AS $$BEGIN PERFORM s.rec(); RETURN x; END$$`,
	`CREATE FUNCTION a.sd2(x int) RETURNS int LANGUAGE plpgsql SECURITY DEFINER AS $$BEGIN PERFORM s.rec(); RETURN x; END$$`,
	"ALTER FUNCTION a.sd(int) OWNER TO ownera",
	"ALTER FUNCTION a.sd2(int) OWNER TO ownera",
	"CREATE VIEW s.v_sd AS SELECT id, a.sd(x) AS y FROM s.plain",
	"CREATE VIEW s.v_sd2 AS SELECT id, a.sd2(x) AS y FROM s.plain",
	// Domains: one whose CHECK calls ownera's function, one of ownera's
	// whose CHECK calls nothing, the superuser's over ownera's, an array of
	// one and the superuser's composite holding one.
	`CREATE FUNCTION a.dchk(v int) RETURNS boolean LANGUAGE plpgsql AS $$BEGIN PERFORM s.rec(); RETURN true; END$$`,
	"ALTER FUNCTION a.dchk(int) OWNER TO ownera",
	"CREATE DOMAIN a.dom AS int CHECK (a.dchk(VALUE))",
	"ALTER DOMAIN a.dom OWNER TO ownera",
	"CREATE DOMAIN a.dom2 AS int CHECK (VALUE > 0)",
	"ALTER DOMAIN a.dom2 OWNER TO ownera",
	"CREATE DOMAIN s.domdom AS a.dom",
	"CREATE TYPE s.comp AS (v a.dom)",
	"CREATE VIEW s.v_dom AS SELECT id, x::a.dom AS y FROM s.plain",
	"CREATE VIEW s.v_dom2 AS SELECT id, x::a.dom2 AS y FROM s.plain",
	"CREATE VIEW s.v_domdom AS SELECT id, x::s.domdom AS y FROM s.plain",
	"CREATE VIEW s.v_domarr AS SELECT id, ARRAY[x]::a.dom[] AS y FROM s.plain",
	"CREATE VIEW s.v_domcomp AS SELECT id, ROW(x)::s.comp AS y FROM s.plain",
	"CREATE TABLE s.tdom (id int, v s.domdom)",
	// The superuser's domain whose CHECK calls ownera's function, ownera's
	// composite, and the superuser's composites read from text, whose
	// attributes the server reads with their own input: one holding ownera's
	// domain, one holding an array of the superuser's domain above.
	"CREATE DOMAIN s.domck AS int CHECK (a.dchk(VALUE))",
	"CREATE TYPE a.comp2 AS (v int)",
	"ALTER TYPE a.comp2 OWNER TO ownera",
	"CREATE TYPE s.comp3 AS (v s.domck[])",
	"CREATE VIEW s.v_domck AS SELECT id, x::s.domck AS y FROM s.plain",
	"CREATE VIEW s.v_comp2 AS SELECT id, ROW(x)::a.comp2 AS y FROM s.plain",
	`CREATE VIEW s.v_compio AS SELECT id, ('(' || x || ')')::s.comp AS y FROM s.plain`,
	`CREATE VIEW s.v_comparr AS SELECT id, ('("{' || x || '}")')::s.comp3 AS y FROM s.plain`,
	// The superuser's aggregates over ownera's transition and final
	// functions.
	`CREATE FUNCTION a.sfn(st int, v int) RETURNS int LANGUAGE plpgsql AS $$BEGIN PERFORM s.rec(); RETURN coalesce(st, 0) + v; END$$`,
	`CREATE FUNCTION a.ffn(st int) RETURNS int LANGUAGE plpgsql AS $$BEGIN PERFORM s.rec(); RETURN st; END$$`,
	"ALTER FUNCTION a.sfn(int, int) OWNER TO ownera",
	"ALTER FUNCTION a.ffn(int) OWNER TO ownera",
	"CREATE AGGREGATE s.agg(int) (SFUNC = a.sfn, STYPE = int)",
	"CREATE AGGREGATE s.aggf(int) (SFUNC = int4pl, STYPE = int, INITCOND = '0', FINALFUNC = a.ffn)",
	"CREATE VIEW s.v_agg AS SELECT s.agg(x) AS y FROM s.plain",
	"CREATE VIEW s.v_aggf AS SELECT s.aggf(x) AS y FROM s.plain",
	// The superuser's range type whose subtype_diff is ownera's, a table of
	// it with statistics, and a view whose condition the planner estimates
	// with them.
	`CREATE FUNCTION a.diff(l int, r int) RETURNS float8 LANGUAGE plpgsql IMMUTABLE AS $$BEGIN PERFORM s.rec(); RETURN r - l; END$$`,
	"ALTER FUNCTION a.diff(int, int) OWNER TO ownera",
	"CREATE TYPE s.rng AS RANGE (SUBTYPE = int, SUBTYPE_DIFF = a.diff)",
	"CREATE TABLE s.rt (id int PRIMARY KEY, r s.rng)",
	"INSERT INTO s.rt SELECT i, s.rng(i, i + (i % 7) + 1) FROM generate_series(1, 2000) i",
	"ANALYZE s.rt",
	"CREATE VIEW s.v_rng AS SELECT id FROM s.rt WHERE r && s.rng(1, 5)",
	// The superuser's view calling the superuser's function that writes.
	"CREATE TABLE s.written (n int)",
	`CREATE FUNCTION s.w(x int) RETURNS int LANGUAGE plpgsql AS $$BEGIN INSERT INTO s.written VALUES (x); RETURN x; END$$`,
	"CREATE VIEW s.v_write AS SELECT id, s.w(x) AS y FROM s.plain",
	// The superuser's function whose result is ownera's domain, its value
	// cast to a built-in type in the view; the superuser's range and its
	// multirange over ownera's domain, read from text.
	`CREATE FUNCTION s.mkdom(x int) RETURNS a.dom LANGUAGE plpgsql AS $$BEGIN RETURN x; END$$`,
	"CREATE VIEW s.v_sig AS SELECT id, s.mkdom(x)::int AS y FROM s.plain",
	`CREATE FUNCTION s.outdom(x int, OUT v a.dom, OUT w int) LANGUAGE plpgsql AS $$BEGIN v := x; w := x; END$$`,
	"CREATE VIEW s.v_out AS SELECT id, s.outdom(x) IS NOT NULL AS y FROM s.plain",
	// The superuser's aggregate of int whose state is ownera's domain.
	`CREATE FUNCTION s.sdom(st a.dom, v int) RETURNS a.dom LANGUAGE plpgsql AS $$BEGIN RETURN coalesce(st, 0) + v; END$$`,
	`CREATE FUNCTION s.fdom(st a.dom) RETURNS int LANGUAGE plpgsql AS $$BEGIN RETURN st; END$$`,
	"CREATE AGGREGATE s.aggd(int) (SFUNC = s.sdom, STYPE = a.dom, FINALFUNC = s.fdom)",
	"CREATE VIEW s.v_aggd AS SELECT s.aggd(x) AS y FROM s.plain",
	"CREATE TYPE s.rngd AS RANGE (SUBTYPE = a.dom, MULTIRANGE_TYPE_NAME = s.mrngd)",
	`CREATE VIEW s.v_rngd AS SELECT id, ('[' || x || ',' || x + 1 || ')')::s.rngd::text AS y FROM s.plain`,
	`CREATE VIEW s.v_mrngd AS SELECT id, ('{[' || x || ',' || x + 1 || ')}')::s.mrngd::text AS y FROM s.plain`,
	// The superuser's view of the read's own settings.
	"CREATE VIEW s.v_set AS SELECT current_setting('jit') AS j",
	// A table of the superuser's, which another session alters.
	"CREATE TABLE s.lk (id int PRIMARY KEY)",
	"GRANT SELECT ON s.lk TO ownera",
	"UPDATE s.phase SET n = n + 1",
}

// TestTheCautionForASuperuser proves the caution on a private cluster whose
// superuser reads: a view calling a function of ownera's, ownera's own view, a
// policy and a generated column calling the account's function, and the account's child table
// each give a caution that names the account; a read and a count without the token are
// refused, with it they are answered; a function's owner replaced or a child
// added between the description and the read makes the token stale; a view
// calling only the account's SECURITY DEFINER function has one too, for its
// owner may make it INVOKER at any time; what is wholly the superuser's has
// none; what a read runs of the account's through a domain, an aggregate or a
// range type is in the caution; ownera itself never gets one; a reach past its bounds or its time
// limit gives the caution all the same, with its reason. Then the conformance
// suite's hostile fixture is read through every structure call by the
// superuser with nothing recorded, and the control fires.
func TestTheCautionForASuperuser(t *testing.T) {
	cl := startCluster(t, "cdmtest_caution_", cautionPort, "UTF8")
	su := cl.open(t)
	secret := make([]byte, 16)
	_, _ = rand.Read(secret)
	plainPassword := hex.EncodeToString(secret)
	ctx := context.Background()
	exec := func(statements ...string) {
		t.Helper()
		c, err := su.Console(ctx, engine.Path{"postgres"})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		conformance.Exec(t, c, statements...)
	}
	start := time.Now()
	exec(cautionFixture(plainPassword)...)
	exec(reachFixture...)
	t.Logf("the fixture made in %v", time.Since(start).Round(time.Millisecond))
	at := func(schema, name string, kind engine.Kind) engine.Ref {
		return engine.Ref{Path: engine.Path{"postgres", schema}, Kind: kind, Name: name}
	}
	owner := []string{"ownera"}

	t.Run("the superuser reads", func(t *testing.T) {
		conformance.CheckCautions(t, New(), su, []conformance.CautionCase{
			{Name: "a view calling the account's function", Ref: at("s", "v_fn", engine.KindView), Owners: owner, Reason: reasonOwners},
			{Name: "the account's view", Ref: at("a", "v_own", engine.KindView), Owners: owner, Reason: reasonOwners},
			{Name: "a policy calling the account's function", Ref: at("s", "pol", engine.KindTable), Owners: owner, Reason: reasonOwners},
			{Name: "a generated column calling the account's function", Ref: at("s", "gen", engine.KindTable), Owners: owner, Reason: reasonOwners},
			{Name: "the account's child table", Ref: at("s", "parent", engine.KindTable), Owners: owner, Reason: reasonOwners},
			{Name: "a function's owner replaced", Ref: at("s", "v_fn2", engine.KindView), Owners: owner, Reason: reasonOwners,
				Change: func(t *testing.T) { exec("ALTER FUNCTION a.f2(int) OWNER TO ownerb") }},
			{Name: "a child added", Ref: at("s", "parent2", engine.KindTable), Owners: owner, Reason: reasonOwners,
				Change: func(t *testing.T) {
					exec("CREATE TABLE a.child2b () INHERITS (s.parent2)", "ALTER TABLE a.child2b OWNER TO ownera")
				}},
			{Name: "a table wholly the superuser's", Ref: at("s", "plain", engine.KindTable)},
			{Name: "a view calling only the account's SECURITY DEFINER function", Ref: at("s", "v_secdef", engine.KindView), Owners: owner, Reason: reasonOwners},
		})
	})

	t.Run("what a read runs of the account's is in the caution", func(t *testing.T) {
		admin, err := su.Console(ctx, engine.Path{"postgres"})
		if err != nil {
			t.Fatal(err)
		}
		defer admin.Close()
		for _, c := range []struct{ name, view string }{
			{"a view calling the account's SECURITY DEFINER function", "v_sd"},
			{"a view casting to the account's domain whose CHECK calls the account's function", "v_dom"},
			{"a view casting to the account's domain whose CHECK calls nothing", "v_dom2"},
			{"a view casting to the superuser's domain over the account's", "v_domdom"},
			{"a view casting to an array of the account's domain", "v_domarr"},
			{"a view casting to the superuser's composite holding the account's domain", "v_domcomp"},
			{"a view casting to the superuser's domain whose CHECK calls the account's function", "v_domck"},
			{"a view casting to the account's composite", "v_comp2"},
			{"a view reading from text the superuser's composite holding the account's domain", "v_compio"},
			{"a view reading from text the superuser's composite holding an array of a domain whose CHECK calls the account's function", "v_comparr"},
			{"a view of the superuser's aggregate over the account's transition function", "v_agg"},
			{"a view of the superuser's aggregate over the account's final function", "v_aggf"},
			{"a view the planner estimates with the account's subtype_diff", "v_rng"},
			{"a view casting away the result of the superuser's function, the account's domain", "v_sig"},
			{"a view of the superuser's function with an OUT parameter of the account's domain", "v_out"},
			{"a view of the superuser's aggregate whose state is the account's domain", "v_aggd"},
			{"a view reading from text the superuser's range over the account's domain", "v_rngd"},
			{"a view reading from text the superuser's multirange over the account's domain", "v_mrngd"},
		} {
			ref := at("s", c.view, engine.KindView)
			ranAs(t, admin)
			rel, err := su.Describe(ctx, ref)
			if err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			ack := ""
			if rel.Caution == nil {
				t.Errorf("%s: no caution", c.name)
			} else {
				ack = rel.Caution.Token
				if fmt.Sprint(rel.Caution.Owners) != "[ownera]" {
					t.Errorf("%s: the caution names %v, want [ownera]", c.name, rel.Caution.Owners)
				}
			}
			if err := readAll(su, ref, ack); err != nil {
				t.Errorf("%s: the read: %v", c.name, err)
			}
			super, plain := ranAs(t, admin)
			t.Logf("%s: caution %v; the read ran the account's code with a superuser's rights %v, with the account's %v",
				c.name, rel.Caution != nil, super, plain)
		}
	})

	t.Run("a SECURITY DEFINER function made INVOKER under the read's lock", func(t *testing.T) {
		admin, err := su.Console(ctx, engine.Path{"postgres"})
		if err != nil {
			t.Fatal(err)
		}
		defer admin.Close()
		owner, err := cl.openAs(t, "ownera", plainPassword).Console(ctx, engine.Path{"postgres"})
		if err != nil {
			t.Fatal(err)
		}
		defer owner.Close()
		ref := at("s", "v_sd2", engine.KindView)
		ranAs(t, admin)
		rel, err := su.Describe(ctx, ref)
		if err != nil {
			t.Fatal(err)
		}
		ack := ""
		if rel.Caution == nil {
			t.Error("no caution")
		} else {
			ack = "0"
		}
		// Between the caution and the rows, under the read's ACCESS SHARE
		// lock, the owner makes the function INVOKER: the lock does not
		// hold it off.
		flipped := false
		guardedHook = func() {
			start := time.Now()
			must(t, owner, "SET lock_timeout = '2s'")
			must(t, owner, "ALTER FUNCTION a.sd2(int) SECURITY INVOKER")
			flipped = true
			t.Logf("the owner made the function INVOKER under the read's lock in %v", time.Since(start).Round(time.Millisecond))
		}
		defer func() { guardedHook = nil }()
		err = readAll(su, ref, ack)
		super, _ := ranAs(t, admin)
		switch {
		case !flipped && engine.CodeOf(err) == engine.CodeCaution:
		case super:
			t.Errorf("a read with no caution acknowledged ran the account's code with a superuser's rights (flipped %v, %v)", flipped, err)
		default:
			t.Errorf("the read: flipped %v, %v", flipped, err)
		}
	})

	t.Run("a read changes nothing", func(t *testing.T) {
		admin, err := su.Console(ctx, engine.Path{"postgres"})
		if err != nil {
			t.Fatal(err)
		}
		defer admin.Close()
		ref := at("s", "v_write", engine.KindView)
		if rel, err := su.Describe(ctx, ref); err != nil || rel.Caution != nil {
			t.Fatalf("Describe: %+v %v", rel.Caution, err)
		}
		readOnly := func(what string, err error) {
			t.Helper()
			if err == nil || !strings.Contains(err.Error(), "read-only transaction") {
				t.Errorf("%s of a view whose function writes: %v, want the server's refusal in a read-only transaction", what, err)
			}
		}
		readOnly("a read", readAll(su, ref, ""))
		_, err = su.Count(ctx, engine.CountRequest{Relation: ref, Limits: conformance.Limits})
		readOnly("a count", err)
		_, err = su.Count(ctx, engine.CountRequest{Relation: ref, Estimate: true, Limits: conformance.Limits})
		readOnly("an estimated count", err)
		if got := strings.Join(must(t, admin, "SELECT count(*) FROM s.written"), ""); got != "0" {
			t.Errorf("the reads wrote %s rows", got)
		}
		// The control: the console runs the view once the person has said
		// yes (the first run, as a read, is refused and asks from then on:
		// readOnlyRun), and its function writes.
		if err := try(admin, "SELECT count(*) FROM s.v_write"); engine.CodeOf(err) != engine.CodeStatement {
			t.Errorf("the console's read of the view, as a read: %v, want code %q", err, engine.CodeStatement)
		}
		must(t, admin, "SELECT count(*) FROM s.v_write")
		if got := strings.Join(must(t, admin, "SELECT count(*) FROM s.written"), ""); got != "2" {
			t.Errorf("the console's read of the view wrote %s rows, want 2", got)
		}
	})

	t.Run("the read's lock holds off a change of the relation until the read ends", func(t *testing.T) {
		admin, err := su.Console(ctx, engine.Path{"postgres"})
		if err != nil {
			t.Fatal(err)
		}
		defer admin.Close()
		must(t, admin, "SET lock_timeout = '500ms'")
		alter := func() error {
			st, err := admin.Split("ALTER TABLE s.lk OWNER TO ownerb")
			if err != nil {
				return err
			}
			_, _, _, err = outcomeOf(admin, st[0])
			return err
		}
		ref := at("s", "lk", engine.KindTable)
		defer func() { guardedHook = nil }()
		for _, who := range []struct {
			name string
			s    engine.Session
			lock bool
		}{{"the superuser", su, true}, {"an account that is not a superuser", cl.openAs(t, "ownera", plainPassword), false}} {
			var during error
			ran := false
			guardedHook = func() { during, ran = alter(), true }
			if err := readAll(who.s, ref, ""); err != nil {
				t.Fatalf("%s: the read: %v", who.name, err)
			}
			guardedHook = nil
			switch {
			case !ran:
				t.Errorf("%s: the change was not tried under the read", who.name)
			case who.lock && during == nil:
				t.Errorf("%s: under the read, ALTER TABLE ... OWNER TO did not wait for the read's lock", who.name)
			case !who.lock && during != nil:
				t.Errorf("%s: under a read that takes no lock, ALTER TABLE ... OWNER TO: %v", who.name, during)
			}
			if who.lock {
				t.Logf("%s: under the read, the change: %v", who.name, during)
				if err := alter(); err != nil {
					t.Errorf("%s: the change once the read ended: %v", who.name, err)
				}
			}
			must(t, admin, "ALTER TABLE s.lk OWNER TO CURRENT_USER")
		}
	})

	t.Run("the caution leaves the read's settings as they were", func(t *testing.T) {
		rows, err := su.Read(ctx, engine.ReadRequest{Relation: at("s", "v_set", engine.KindView), Limits: conformance.Limits})
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		if !rows.Next(ctx) || rows.Row()[0].Text != "on" {
			t.Errorf("jit in the read's own SELECT: %+v %v, want the session's on", rows.Row(), rows.Err())
		}
	})

	t.Run("an account that is not a superuser never gets one", func(t *testing.T) {
		as := cl.openAs(t, "ownera", plainPassword)
		conformance.CheckCautions(t, New(), as, []conformance.CautionCase{
			{Name: "a view calling the account's function", Ref: at("s", "v_fn", engine.KindView)},
			{Name: "the account's view", Ref: at("a", "v_own", engine.KindView)},
			{Name: "a generated column calling the account's function", Ref: at("s", "gen", engine.KindTable)},
		})
	})

	t.Run("a reach past its bounds or its time limit gives the caution", func(t *testing.T) {
		defer func(relations, depth int, timeout time.Duration) {
			cautionRelations, cautionDepth, cautionTimeout = relations, depth, timeout
		}(cautionRelations, cautionDepth, cautionTimeout)
		cautionRelations = 2
		conformance.CheckCautions(t, New(), su, []conformance.CautionCase{
			{Name: "three relations past a bound of two", Ref: at("s", "v_two", engine.KindView), Owners: []string{}, Reason: reasonBound},
		})
		cautionRelations, cautionDepth = 10000, 1
		conformance.CheckCautions(t, New(), su, []conformance.CautionCase{
			{Name: "a view's table past a depth of one", Ref: at("s", "v_mid", engine.KindView), Owners: []string{}, Reason: reasonBound},
		})
		conformance.CheckCautions(t, New(), su, []conformance.CautionCase{
			{Name: "a domain inside a domain past a depth of one", Ref: at("s", "tdom", engine.KindTable), Owners: owner, Reason: reasonBound},
		})
		cautionDepth, cautionTimeout = 8, time.Millisecond
		conformance.CheckCautions(t, New(), su, []conformance.CautionCase{
			{Name: "3,000 children past a time limit of 1 ms", Ref: at("s", "wide", engine.KindTable), Owners: []string{}, Reason: reasonTimeLimit},
		})
	})

	t.Run("the hostile fixture is read by the superuser without running its code", func(t *testing.T) {
		conformance.HostileRead(t, conformance.Harness{
			Driver: New(),
			Canary: canaryBy("ownera", func() (engine.Session, error) {
				return New().Open(ctx, engine.Target{Driver: ID, Values: map[string]string{
					fieldVia: viaSocket, fieldSocket: cl.dir, fieldPort: strconv.Itoa(cl.port),
					fieldUser: "ownera", fieldDatabase: "postgres",
				}}, password(plainPassword))
			}),
		}, su)
	})
}
