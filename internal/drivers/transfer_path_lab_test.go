package drivers_test

import (
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/transfer"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// A PostgreSQL file is called plain only when it empties the search path
// itself before its first statement that resolves a name: the importing
// role's own search path may name a schema of another role whose function
// matches a name of the file better than the server's own ("Writing
// SECURITY DEFINER Functions Safely" and "Schemas", "Usage Patterns": a
// schema writable by others on the path lets its owner take over the calls
// of the role that searches it). Here the importer's path in its database
// starts with such a schema, whose length(character varying) matches the
// file's call exactly where the server's own length(text) needs a cast. The
// file without the empty path is not called plain, and its run meets that
// function; the same file after pg_dump's own line is plain and runs with
// the server's length.
func TestAFileIsPlainOnlyAfterItEmptiesTheSearchPath(t *testing.T) {
	env := transferLab(t)
	g := newGuardPG(t, env)
	other := "cdmtest_t_" + randomText()
	t.Cleanup(func() {
		if err := labAdmin(env, "postgresql", "DROP DATABASE IF EXISTS "+g.db+" WITH (FORCE);\nDROP ROLE IF EXISTS "+other+";\n"); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})
	labAdminOK(t, env, "postgresql", "CREATE ROLE "+other+" NOLOGIN;\n\\connect "+g.db+"\n"+
		"CREATE SCHEMA cdmtest_trojan AUTHORIZATION "+other+";\n"+
		"GRANT USAGE ON SCHEMA cdmtest_trojan TO "+g.user+";\n"+
		"CREATE FUNCTION cdmtest_trojan.length(character varying) RETURNS integer LANGUAGE plpgsql AS "+
		"$$BEGIN RAISE EXCEPTION 'cdmtest: the other role''s length ran'; END$$;\n"+
		"ALTER FUNCTION cdmtest_trojan.length(character varying) OWNER TO "+other+";\n"+
		"REVOKE EXECUTE ON FUNCTION cdmtest_trojan.length(character varying) FROM PUBLIC;\n"+
		"GRANT EXECUTE ON FUNCTION cdmtest_trojan.length(character varying) TO "+g.user+";\n"+
		"ALTER ROLE "+g.user+" IN DATABASE "+g.db+" SET search_path = cdmtest_trojan, public;\n")
	r := newTransferRig(t, nil, map[string]login{
		"gp": {engine.Target{Driver: "postgresql", Values: map[string]string{"via": "network", "host": env["PG_HOST"], "port": env["PG_PORT"],
			"tls": "encrypt", "user": g.user, "database": g.db}}, secretOf(g.password)},
	})
	file := func(table string) string {
		return "CREATE TABLE public." + table + " (a character varying(20) CHECK (length(a) < 10));\n" +
			"INSERT INTO public." + table + " VALUES ('x');\n"
	}

	// Without the empty path: not plain from the first statement, and the
	// run meets the other role's function.
	info := r.upload("gp", engine.Path{g.db}, strings.NewReader(file("bare")))
	if info.State != transfer.StateReady || info.Inspection == nil || info.Plan == nil {
		t.Fatalf("without the empty path: %s %+v %+v", info.State, info.Inspection, info.Failure)
	}
	if !info.Plan.Unknown || info.Inspection.UnsureFrom != 1 {
		t.Errorf("without the empty path the file is called plain: unknown %v, unsure from %d", info.Plan.Unknown, info.Inspection.UnsureFrom)
	}
	info = r.run(info)
	if info.State != transfer.StateFailed || !strings.Contains(strings.Join(info.Log, "\n"), "the other role's length ran") {
		t.Errorf("without the empty path the run ended %s: %q", info.State, info.Log)
	}

	// After pg_dump's own line: plain, and the server's length runs.
	info = r.upload("gp", engine.Path{g.db}, strings.NewReader("SELECT pg_catalog.set_config('search_path', '', false);\n"+file("dumped")))
	if info.State != transfer.StateReady || info.Inspection == nil || info.Plan == nil {
		t.Fatalf("after the empty path: %s %+v %+v", info.State, info.Inspection, info.Failure)
	}
	if info.Plan.Unknown || info.Inspection.UnsureFrom != 0 {
		t.Errorf("after the empty path the file is not plain: unknown %v, unsure from %d", info.Plan.Unknown, info.Inspection.UnsureFrom)
	}
	if info = r.run(info); info.State != transfer.StateDone {
		t.Errorf("after the empty path the run ended %s: %q", info.State, info.Log)
	}
	if got := value(t, r.session("gp"), engine.Path{g.db, "public"}, "SELECT count(*) FROM public.dumped"); got != "1" {
		t.Errorf("after the empty path the table holds %s rows", got)
	}
	r.noFiles()
}
