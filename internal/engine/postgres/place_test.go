package postgres

import (
	"context"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The tests in this file prove on the lab's engine what Console.Place reports
// and that asking changes nothing the person can see.

func placeOf(t *testing.T, c engine.Console) engine.Place {
	t.Helper()
	p, err := c.Place(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func try(c engine.Console, text string) error {
	st, err := c.Split(text)
	if err != nil {
		return err
	}
	_, _, _, err = outcomeOf(c, st[0])
	return err
}

func openIn(t *testing.T, s engine.Session, scope engine.Path) engine.Console {
	t.Helper()
	c, err := s.Console(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// TestAPlaceIsNotAskedWhereItWouldChangeTheTransaction: in a failed transaction
// the server answers nothing, and under REPEATABLE READ or SERIALIZABLE a query
// would fix the transaction's snapshot; in both the place is not now. Under
// READ COMMITTED it is told, and it assigns the transaction no ID.
func TestAPlaceIsNotAskedWhereItWouldChangeTheTransaction(t *testing.T) {
	s, c := throwaway(t, "cdmtest_fix5e_place_tx")
	ctx := context.Background()
	must(t, c, "CREATE TABLE t (n int)")
	must(t, c, "INSERT INTO t VALUES (1), (2), (3)")
	start := placeOf(t, c)

	must(t, c, "BEGIN")
	if err := try(c, "SELECT 1 / 0"); err == nil {
		t.Fatal("the division by zero ran")
	}
	if _, err := c.Place(ctx); engine.CodeOf(err) != engine.CodeNotNow {
		t.Errorf("in a failed transaction: %v, want code %q", err, engine.CodeNotNow)
	}
	must(t, c, "ROLLBACK")
	if p := placeOf(t, c); p.User != start.User {
		t.Errorf("after the ROLLBACK: %+v", p)
	}

	other := openIn(t, s, engine.Path{"cdmtest_fix5e_place_tx"})
	for i, level := range []string{"REPEATABLE READ", "SERIALIZABLE"} {
		must(t, c, "BEGIN ISOLATION LEVEL "+level)
		if _, err := c.Place(ctx); engine.CodeOf(err) != engine.CodeNotNow {
			t.Errorf("under %s: %v, want code %q", level, err, engine.CodeNotNow)
		}
		must(t, other, "INSERT INTO t VALUES (100)")
		// The transaction's first read comes after the other's insert: it
		// sees the row unless the place fixed the snapshot before.
		if got := must(t, c, "SELECT count(*) FROM t")[0]; got != []string{"4", "5"}[i] {
			t.Errorf("under %s the first read sees %s rows: the snapshot was fixed earlier", level, got)
		}
		// Now the snapshot is fixed; the place is still not asked.
		if _, err := c.Place(ctx); engine.CodeOf(err) != engine.CodeNotNow {
			t.Errorf("under %s after a read: %v, want code %q", level, err, engine.CodeNotNow)
		}
		must(t, c, "COMMIT")
	}
	// SET TRANSACTION after BEGIN is seen as well.
	must(t, c, "BEGIN")
	must(t, c, "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ")
	if _, err := c.Place(ctx); engine.CodeOf(err) != engine.CodeNotNow {
		t.Errorf("after SET TRANSACTION: %v, want code %q", err, engine.CodeNotNow)
	}
	must(t, c, "ROLLBACK")

	must(t, c, "BEGIN")
	if p := placeOf(t, c); p.User != start.User || !c.InTransaction() {
		t.Errorf("under READ COMMITTED: %+v, in a transaction %v", p, c.InTransaction())
	}
	if got := must(t, c, "SELECT coalesce(pg_catalog.pg_current_xact_id_if_assigned()::text, 'none')")[0]; got != "none" {
		t.Errorf("after a place the transaction has the ID %s", got)
	}
	must(t, c, "COMMIT")
}

// TestAPlaceIsTheServersOwn: the names come right whatever client_encoding and
// bytea_output the person set, and a function of the person's own named like
// the server's cannot answer for it.
func TestAPlaceIsTheServersOwn(t *testing.T) {
	_, c := throwaway(t, "cdmtest_fix5e_place_own")
	must(t, c, `CREATE SCHEMA "Şema ğ"`)
	must(t, c, `SET search_path TO "Şema ğ"`)
	want := placeOf(t, c)
	if len(want.Path) != 2 || want.Path[0] != "cdmtest_fix5e_place_own" || want.Path[1] != "Şema ğ" {
		t.Fatalf("the place: %+v", want)
	}
	same := func(a, b engine.Place) bool {
		return strings.Join(a.Path, "/") == strings.Join(b.Path, "/") &&
			strings.Join(a.Search, "/") == strings.Join(b.Search, "/") && a.User == b.User
	}
	must(t, c, "SET bytea_output TO escape")
	must(t, c, "SET client_encoding TO LATIN5")
	if p := placeOf(t, c); !same(p, want) {
		t.Errorf("under LATIN5 and bytea escape: %+v, want %+v", p, want)
	}
	must(t, c, "RESET client_encoding")
	must(t, c, "RESET bytea_output")

	must(t, c, `CREATE FUNCTION "Şema ğ".current_schemas(boolean) RETURNS name[] LANGUAGE sql AS $$ SELECT ARRAY['forged']::name[] $$`)
	must(t, c, `CREATE FUNCTION "Şema ğ".current_schema() RETURNS name LANGUAGE sql AS $$ SELECT 'forged'::name $$`)
	must(t, c, `CREATE FUNCTION "Şema ğ".encode(bytea, text) RETURNS text LANGUAGE sql AS $$ SELECT '666f72676564' $$`)
	must(t, c, `SET search_path TO "Şema ğ", pg_catalog`)
	p := placeOf(t, c)
	if len(p.Search) != 2 || p.Search[0] != "Şema ğ" || p.Search[1] != "pg_catalog" || p.Path[1] != "Şema ğ" {
		t.Errorf("with the person's functions first: %+v", p)
	}
	if got := must(t, c, "SELECT current_schemas(true)::text")[0]; got != "{forged}" {
		t.Errorf("the forged function is not found first (%s): the test proves nothing", got)
	}
}

// TestATemporarySchemaIsSearchedFirst: once the session has a temporary table,
// its schema is searched before every other, and an unqualified DROP TABLE
// finds the temporary table first.
func TestATemporarySchemaIsSearchedFirst(t *testing.T) {
	s, c := throwaway(t, "cdmtest_fix5e_place_temp")
	must(t, c, "CREATE TABLE public.t (n int)")
	before := placeOf(t, c)
	for _, name := range before.Search {
		if strings.HasPrefix(name, "pg_temp") {
			t.Errorf("before any temporary object: %+v", before)
		}
	}
	must(t, c, "CREATE TEMPORARY TABLE t (n int)")
	p := placeOf(t, c)
	if len(p.Search) < 3 || !strings.HasPrefix(p.Search[0], "pg_temp_") || p.Search[1] != "pg_catalog" ||
		p.Path[len(p.Path)-1] != "public" {
		t.Errorf("with a temporary table: %+v", p)
	}
	temp := p.Search[0]
	must(t, c, "DROP TABLE t")
	if got := must(t, c, "SELECT count(*) FROM pg_catalog.pg_tables WHERE schemaname = 'public' AND tablename = 't'")[0]; got != "1" {
		t.Errorf("the unqualified DROP did not drop the temporary table first")
	}

	// pg_temp named first: new objects go there, and current_schema() says
	// so once the schema exists; pg_catalog, not named, is searched before
	// it.
	must(t, c, "SET search_path TO pg_temp, public")
	if p := placeOf(t, c); p.Path[len(p.Path)-1] != temp || strings.Join(p.Search, ",") != "pg_catalog,"+temp+",public" {
		t.Errorf("with pg_temp named first: %+v", p)
	}
	// A new console has no temporary schema yet. With pg_temp named before
	// any schema that exists, current_schema() would make one (seen on the
	// lab's 17.12: the first run of this test found pg_temp_34 made by the
	// question itself), so the place is not now, and no schema is made.
	ctx := context.Background()
	for _, path := range []string{"pg_temp, public", "cdm_no_such_schema, PG_TEMP, public", `public, "pg_temp"`} {
		fresh := openIn(t, s, engine.Path{"cdmtest_fix5e_place_temp"})
		must(t, fresh, "SET search_path TO "+path)
		for _, inTx := range []bool{false, true} {
			if inTx {
				must(t, fresh, "BEGIN")
			}
			if p, err := fresh.Place(ctx); engine.CodeOf(err) != engine.CodeNotNow {
				t.Errorf("search path %s, no temporary schema yet, in a transaction %v: %+v %v, want code %q", path, inTx, p, err, engine.CodeNotNow)
			}
			if got := must(t, fresh, "SELECT pg_catalog.pg_my_temp_schema()::pg_catalog.int8")[0]; got != "0" {
				t.Errorf("search path %s: asking made the temporary schema %s", path, got)
			}
		}
		must(t, fresh, "ROLLBACK")
		_ = fresh.Close()
	}
	// Without pg_temp in the search path the place is told, and still no
	// temporary schema is made.
	fresh := openIn(t, s, engine.Path{"cdmtest_fix5e_place_temp"})
	if p := placeOf(t, fresh); len(p.Path) != 2 || strings.Join(p.Search, ",") != "pg_catalog,public" {
		t.Errorf("a new console: %+v", p)
	}
	if got := must(t, fresh, "SELECT pg_catalog.pg_my_temp_schema()::pg_catalog.int8")[0]; got != "0" {
		t.Errorf("asking made the temporary schema %s", got)
	}
}

// TestAPlaceNamesTheRole: SET ROLE and SET SESSION AUTHORIZATION change the
// user the place names, and RESET gives it back. On a private cluster, whose
// superuser may make roles.
func TestAPlaceNamesTheRole(t *testing.T) {
	cl := privateCluster(t)
	s := cl.open(t)
	c := openIn(t, s, nil)
	must(t, c, "CREATE ROLE cdmtest_fix5e_reader")
	must(t, c, "CREATE ROLE cdmtest_fix5e_other")
	if p := placeOf(t, c); p.User != cl.user {
		t.Errorf("signed in: %+v, want %s", p, cl.user)
	}
	for _, step := range []struct{ text, user string }{
		{"SET ROLE cdmtest_fix5e_reader", "cdmtest_fix5e_reader"},
		{"RESET ROLE", cl.user},
		{"SET SESSION AUTHORIZATION cdmtest_fix5e_other", "cdmtest_fix5e_other"},
		{"RESET SESSION AUTHORIZATION", cl.user},
		{"BEGIN", cl.user},
		{"SET LOCAL ROLE cdmtest_fix5e_reader", "cdmtest_fix5e_reader"},
		{"ROLLBACK", cl.user},
	} {
		must(t, c, step.text)
		if p := placeOf(t, c); p.User != step.user {
			t.Errorf("after %s: %+v, want the user %s", step.text, p, step.user)
		}
	}
}

// TestAPlaceNotInUTF8IsRefusedFrom18 proves placeable: from PostgreSQL 18, or
// when the version cannot be read, a schema whose name is not valid UTF-8 is
// refused with not_supported; a valid name is never refused, and before 18
// nothing is refused.
func TestAPlaceNotInUTF8IsRefusedFrom18(t *testing.T) {
	for _, cs := range []struct {
		version, schema string
		refused         bool
	}{
		{"18.7 (Ubuntu 18.7-1.pgdg24.04+1)", "\xffA", true},
		{"19devel", "\xffA", true},
		{"19.0", "a\xc3", true},
		{"", "\xffA", true},
		{"devel", "\xffA", true},
		{"18.7 (Ubuntu 18.7-1.pgdg24.04+1)", "öffentlich", false},
		{"18.7", "public", false},
		{"17.12 (Debian 17.12-1.pgdg13+1)", "\xffA", false},
		{"16.15 (Ubuntu 16.15-0ubuntu0.24.04.1)", "\xffA", false},
		{"16.15", "public", false},
	} {
		err := placeable(cs.version, cs.schema)
		if cs.refused != (err != nil) || err != nil && engine.CodeOf(err) != engine.CodeNotSupported {
			t.Errorf("%q in %q: %v, want refused %v", cs.version, cs.schema, err, cs.refused)
		}
	}
}
