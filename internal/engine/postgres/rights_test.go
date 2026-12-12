package postgres

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

const rightsPort = 55483

// TestRightsOnSettingsAndFunctionsArePrivileged proves on a private cluster
// that a sign-in refusing privileged users refuses a role that may change the
// server's settings (ALTER SYSTEM on any parameter, SET on one only a
// superuser may set) or call a function only a superuser may call as the
// server was made, granted to it, to a role it is a member of (also without
// INHERIT) or to PUBLIC, each named; and that SET on a parameter every user
// may set, or nothing, signs in. It logs the functions of pg_catalog that
// this version restricts to superusers as it was made (functionsQuery).
func TestRightsOnSettingsAndFunctionsArePrivileged(t *testing.T) {
	if os.Getenv("CDM_LAB_PG_HOST") == "" && os.Getenv("CDM_LAB_REQUIRED") == "" {
		t.Skip("no lab engine: run lab/conformance.sh")
	}
	cl := startCluster(t, "cdmtest_rights_", rightsPort, "UTF8")
	s := cl.open(t)
	c := openIn(t, s, nil)
	ctx := context.Background()

	restricted := must(t, c, `SELECT pg_catalog.string_agg(f.oid::pg_catalog.regprocedure::text, ', ' ORDER BY 1)
		FROM pg_catalog.pg_proc f JOIN pg_catalog.pg_init_privs i
		  ON i.objoid = f.oid AND i.classoid = 'pg_catalog.pg_proc'::pg_catalog.regclass AND i.objsubid = 0
		WHERE f.pronamespace = 'pg_catalog'::pg_catalog.regnamespace
		  AND NOT EXISTS (SELECT 1 FROM pg_catalog.aclexplode(i.initprivs) d
		                  WHERE d.privilege_type = 'EXECUTE' AND d.grantee = 0)`)
	t.Logf("PostgreSQL %d, the functions of pg_catalog restricted to superusers as the server was made: %s", cl.major, restricted[0])

	pw := newPassword(t)
	cases := []struct {
		role, grant string
		details     []string
	}{
		{"cdmtest_r_plain", "", nil},
		{"cdmtest_r_setuser", "GRANT SET ON PARAMETER work_mem TO cdmtest_r_setuser", nil},
		{"cdmtest_r_alter", "GRANT ALTER SYSTEM ON PARAMETER work_mem TO cdmtest_r_alter", []string{rightSettings}},
		{"cdmtest_r_setsu", "GRANT SET ON PARAMETER log_statement TO cdmtest_r_setsu", []string{rightSettings}},
		{"cdmtest_r_read", "GRANT EXECUTE ON FUNCTION pg_catalog.pg_read_file(text) TO cdmtest_r_read", []string{rightFunctions}},
		{"cdmtest_r_lo", "GRANT EXECUTE ON FUNCTION pg_catalog.lo_export(oid, text) TO cdmtest_r_lo", []string{rightFunctions}},
		{"cdmtest_r_signal", "GRANT EXECUTE ON FUNCTION pg_catalog.pg_reload_conf() TO cdmtest_r_signal", []string{rightFunctions}},
		{"cdmtest_r_member", "GRANT EXECUTE ON FUNCTION pg_catalog.pg_ls_dir(text) TO cdmtest_r_group", []string{rightFunctions}},
		{"cdmtest_r_setmember", "GRANT SET ON PARAMETER log_statement TO cdmtest_r_group2", []string{rightSettings}},
		{"cdmtest_r_both", "GRANT ALTER SYSTEM ON PARAMETER work_mem TO cdmtest_r_both; GRANT EXECUTE ON FUNCTION pg_catalog.pg_stat_file(text) TO cdmtest_r_both",
			[]string{rightFunctions, rightSettings}},
	}
	must(t, c, "CREATE ROLE cdmtest_r_group")
	must(t, c, "CREATE ROLE cdmtest_r_group2")
	for _, cs := range cases {
		member := ""
		switch cs.role {
		case "cdmtest_r_member":
			member = " NOINHERIT IN ROLE cdmtest_r_group"
		case "cdmtest_r_setmember":
			member = " IN ROLE cdmtest_r_group2"
		}
		must(t, c, "CREATE ROLE "+cs.role+" LOGIN PASSWORD '"+pw+"'"+member)
		if cs.grant != "" {
			for _, g := range strings.Split(cs.grant, "; ") {
				must(t, c, g)
			}
		}
	}
	signIn := func(role string) error {
		target := engine.Target{Driver: ID, Values: map[string]string{
			fieldVia: viaSocket, fieldSocket: cl.dir, fieldPort: strconv.Itoa(cl.port), fieldUser: role, fieldDatabase: "postgres",
		}}
		s, err := engine.OpenWith(ctx, New(), target, password(pw), engine.OpenOptions{RefusePrivileged: true})
		if err == nil {
			_ = s.Close()
		}
		return err
	}
	check := func(role string, details []string) {
		t.Helper()
		err := signIn(role)
		if details == nil {
			if err != nil {
				t.Errorf("%s: %v, want a sign-in", role, err)
			}
			return
		}
		var e *engine.Error
		if engine.CodeOf(err) != engine.CodePrivileged || !errors.As(err, &e) || !slices.Equal(e.Details, details) {
			t.Errorf("%s: %v, want %s naming %q", role, err, engine.CodePrivileged, details)
		}
	}
	for _, cs := range cases {
		check(cs.role, cs.details)
	}

	// Granted to PUBLIC, it reaches every role.
	must(t, c, "GRANT EXECUTE ON FUNCTION pg_catalog.pg_rotate_logfile() TO PUBLIC")
	check("cdmtest_r_plain", []string{rightFunctions})
	must(t, c, "REVOKE EXECUTE ON FUNCTION pg_catalog.pg_rotate_logfile() FROM PUBLIC")
	must(t, c, "GRANT SET ON PARAMETER log_min_duration_statement TO PUBLIC")
	check("cdmtest_r_plain", []string{rightSettings})
	must(t, c, "REVOKE SET ON PARAMETER log_min_duration_statement FROM PUBLIC")
	check("cdmtest_r_plain", nil)

	// A role made as a carrier makes one: no attribute, member of no
	// predefined role, owning a database of its own, with EXECUTE on every
	// function of that database's own schemas. The defaults PUBLIC holds
	// (pg_cancel_backend and the like, which decide inside) are not counted.
	must(t, c, "CREATE ROLE cdmtest_r_carrier LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD '"+pw+"'")
	must(t, c, "CREATE DATABASE cdmtest_r_own OWNER cdmtest_r_carrier")
	own := openIn(t, cl.openDB(t, "cdmtest_r_own"), nil)
	must(t, own, "CREATE SCHEMA app")
	must(t, own, "CREATE FUNCTION app.f() RETURNS int LANGUAGE sql AS 'SELECT 1'")
	must(t, own, "CREATE FUNCTION public.g() RETURNS int LANGUAGE sql AS 'SELECT 2'")
	must(t, own, "GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA app TO cdmtest_r_carrier")
	must(t, own, "GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA public TO cdmtest_r_carrier")
	target := engine.Target{Driver: ID, Values: map[string]string{
		fieldVia: viaSocket, fieldSocket: cl.dir, fieldPort: strconv.Itoa(cl.port), fieldUser: "cdmtest_r_carrier", fieldDatabase: "cdmtest_r_own",
	}}
	carrier, err := engine.OpenWith(ctx, New(), target, password(pw), engine.OpenOptions{RefusePrivileged: true})
	if err != nil {
		t.Errorf("a role made as a carrier makes one: %v, want a sign-in", err)
	} else {
		_ = carrier.Close()
	}
}

const rightsElsewherePort = 55485

// TestAGrantInAnotherDatabaseIsAskedThere proves on a private cluster that a
// function's rights, which are each database's own (pg_proc), are asked in
// every database a sign-in that refuses privileged users connects to
// (privilegedThere): a role granted EXECUTE on pg_read_file in the second
// database of its list only signs in to the first, and is refused there with
// the privileged refusal at a console of the database, at a console of one of
// its schemas and at a listing of it. A refusal leaves no pool, no place and
// no connection behind: under a budget of one connection a console of the
// first database opens at once afterwards, and the server holds no session of
// the role in the second. Signed in to the second it is refused at once;
// without the refusal of privileged users its console opens.
func TestAGrantInAnotherDatabaseIsAskedThere(t *testing.T) {
	if os.Getenv("CDM_LAB_PG_HOST") == "" && os.Getenv("CDM_LAB_REQUIRED") == "" {
		t.Skip("no lab engine: run lab/conformance.sh")
	}
	cl := startCluster(t, "cdmtest_relse_", rightsElsewherePort, "UTF8")
	admin := openIn(t, cl.open(t), nil)
	pw := newPassword(t)
	const role, home, other = "cdmtest_re_role", "cdmtest_re_a", "cdmtest_re_b"
	must(t, admin, "CREATE ROLE "+role+" LOGIN PASSWORD '"+pw+"'")
	must(t, admin, "CREATE DATABASE "+home)
	must(t, admin, "CREATE DATABASE "+other)
	must(t, openIn(t, cl.openDB(t, other), nil), "GRANT EXECUTE ON FUNCTION pg_catalog.pg_read_file(text) TO "+role)
	ctx := context.Background()
	const wait = 2 * time.Second
	signIn := func(database string, refuse bool) (*session, error) {
		t.Helper()
		target := engine.Target{Driver: ID, Values: map[string]string{
			fieldVia: viaSocket, fieldSocket: cl.dir, fieldPort: strconv.Itoa(cl.port), fieldUser: role, fieldDatabase: database,
		}}
		opened, err := Driver{}.OpenWith(ctx, target, password(pw), engine.OpenOptions{
			RefusePrivileged: refuse, Databases: []string{home, other}, Connections: 1, Wait: wait})
		if err != nil {
			return nil, err
		}
		t.Cleanup(func() { _ = opened.Close() })
		return opened.(*session), nil
	}
	refused := func(what string, err error) {
		t.Helper()
		var e *engine.Error
		if engine.CodeOf(err) != engine.CodePrivileged || !errors.As(err, &e) || !slices.Equal(e.Details, []string{rightFunctions}) {
			t.Errorf("%s: %v, want %s naming %q", what, err, engine.CodePrivileged, rightFunctions)
		}
	}
	_, err := signIn(other, true)
	refused("a sign-in to "+other, err)

	s, err := signIn(home, true)
	if err != nil {
		t.Fatalf("a sign-in to %s, where nothing was granted: %v", home, err)
	}
	console := func(scope engine.Path) error {
		c, err := s.Console(ctx, scope)
		if c != nil {
			_ = c.Close()
		}
		return err
	}
	refused("a console in "+other, console(engine.Path{other}))
	refused("a console in a schema of "+other, console(engine.Path{other, "public"}))
	_, err = s.List(ctx, engine.Path{other}, "")
	refused("the listing of "+other, err)
	refused("a console in "+other+", asked again", console(engine.Path{other}))

	s.mu.Lock()
	_, kept := s.pools[other]
	s.mu.Unlock()
	if kept {
		t.Errorf("the pool of %s was kept after its refusal", other)
	}
	start := time.Now()
	if err := console(engine.Path{home}); err != nil {
		t.Errorf("a console in %s after the refusals: %v", home, err)
	} else if took := time.Since(start); took >= wait {
		t.Errorf("a console in %s after the refusals waited %v for the budget", home, took)
	}
	sessions := "0"
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		sessions = must(t, admin, "SELECT pg_catalog.count(*)::text FROM pg_catalog.pg_stat_activity WHERE usename = '"+role+"' AND datname = '"+other+"'")[0]
		if sessions == "0" || time.Now().After(deadline) {
			break
		}
	}
	if sessions != "0" {
		t.Errorf("the server holds %s sessions of the role in %s after the refusals", sessions, other)
	}

	free, err := signIn(home, false)
	if err != nil {
		t.Fatalf("a sign-in that does not refuse privileged users: %v", err)
	}
	c, err := free.Console(ctx, engine.Path{other})
	if err != nil {
		t.Errorf("without the refusal of privileged users, a console in %s: %v", other, err)
	} else {
		_ = c.Close()
	}
}
