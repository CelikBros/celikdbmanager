package drivers_test

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/transfer"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// These tests prove, on the lab's engines, that an import runs only as an
// account whose rights are the database's own (each right and each
// membership alone refuses it, and taking it back lets the import run again),
// and that the files whose reading differed between the inspection and the
// client or the server are refused, or reach nothing beyond the database.

// rightsCheck asks for an import's plan, which checks the account's rights.
func rightsCheck(t *testing.T, g *guardAccount) error {
	t.Helper()
	_, err := g.tr.Import(context.Background(), engine.ImportRequest{Database: engine.Path{g.db}, Nonce: "k" + randomText(), TimeLimit: time.Minute})
	return err
}

// rightsCase gives a right, checks that the import is refused, takes the
// right back and checks that the import runs again.
func rightsCase(t *testing.T, env map[string]string, engineID string, g *guardAccount, what, give, take string) {
	t.Helper()
	labAdminOK(t, env, engineID, give)
	err := rightsCheck(t, g)
	labAdminOK(t, env, engineID, take)
	if engine.CodeOf(err) != engine.CodePrivileged {
		t.Errorf("%s: the import is not refused as privileged: %v", what, err)
	}
	if err := rightsCheck(t, g); err != nil {
		t.Errorf("%s taken back: the import is refused: %v", what, err)
	}
}

// pgPredefinedRoles are the server's own roles of the lab's PostgreSQL, read
// as its administrator: the roles made with the server (an object id below
// 16384, FirstNormalObjectId) or named pg_ (reserved), but pg_database_owner,
// whose membership is the database owner's alone ("Predefined Roles").
func pgPredefinedRoles(t *testing.T, env map[string]string) []string {
	t.Helper()
	out, err := exec.Command("runuser", "-u", "postgres", "--", "psql", "-p", env["PG_PORT"], "-X", "-qAt", "-c",
		`SELECT rolname FROM pg_catalog.pg_roles WHERE (oid < 16384 OR rolname LIKE 'pg\_%') AND rolname <> 'pg_database_owner' ORDER BY 1`).Output()
	if err != nil {
		t.Fatalf("the predefined roles: %v", err)
	}
	return strings.Fields(string(out))
}

func TestAPostgresImportRunsOnlyAsARoleWithTheDatabasesOwnRights(t *testing.T) {
	env := transferLab(t)
	const pg = "postgresql"
	g := newGuardPG(t, env)
	if err := rightsCheck(t, g); err != nil {
		t.Fatalf("a role with LOGIN alone that owns the database is refused: %v", err)
	}
	for _, attr := range []string{"SUPERUSER", "CREATEDB", "CREATEROLE", "REPLICATION", "BYPASSRLS"} {
		rightsCase(t, env, pg, g, attr, "ALTER ROLE "+g.user+" "+attr+";\n", "ALTER ROLE "+g.user+" NO"+attr+";\n")
	}
	roles := pgPredefinedRoles(t, env)
	if len(roles) < 10 {
		t.Fatalf("the server lists %d predefined roles: %q", len(roles), roles)
	}
	for _, role := range roles {
		rightsCase(t, env, pg, g, "a member of "+role, "GRANT "+pgQuote(role)+" TO "+g.user+";\n", "REVOKE "+pgQuote(role)+" FROM "+g.user+";\n")
	}
	// Through a role of the database's own, without inheriting the rights,
	// and with neither the rights nor the right to switch to the role.
	mid, plain := "cdmtest_m_"+randomText(), "cdmtest_m_"+randomText()
	labAdminOK(t, env, pg, "CREATE ROLE "+mid+" NOLOGIN;\nGRANT pg_read_server_files TO "+mid+";\nCREATE ROLE "+plain+" NOLOGIN;\n")
	t.Cleanup(func() {
		if err := labAdmin(env, pg, "DROP ROLE IF EXISTS "+mid+";\nDROP ROLE IF EXISTS "+plain+";\n"); err != nil {
			t.Error(err)
		}
	})
	rightsCase(t, env, pg, g, "a member through another role", "GRANT "+mid+" TO "+g.user+";\n", "REVOKE "+mid+" FROM "+g.user+";\n")
	rightsCase(t, env, pg, g, "a member without inheriting", "ALTER ROLE "+g.user+" NOINHERIT;\nGRANT pg_read_server_files TO "+g.user+";\n",
		"REVOKE pg_read_server_files FROM "+g.user+";\nALTER ROLE "+g.user+" INHERIT;\n")
	rightsCase(t, env, pg, g, "a member with neither inherit nor set",
		"GRANT pg_write_server_files TO "+g.user+" WITH INHERIT FALSE, SET FALSE;\n", "REVOKE pg_write_server_files FROM "+g.user+";\n")
	// A member of a role with no right beyond the database is taken.
	labAdminOK(t, env, pg, "GRANT "+plain+" TO "+g.user+";\n")
	if err := rightsCheck(t, g); err != nil {
		t.Errorf("a member of a plain role is refused: %v", err)
	}
}

func TestAMariadbImportRunsOnlyAsAUserWithTheDatabasesOwnRights(t *testing.T) {
	env := transferLab(t)
	const maria = "mariadb"
	g := newGuardMaria(t, env, "ALL PRIVILEGES")
	if err := rightsCheck(t, g); err != nil {
		t.Fatalf("a user with every right on its database alone is refused: %v", err)
	}
	account := "'" + g.user + "'@'%'"
	own := mariaQuote(grantPattern(g.db))
	// Another database with a table and a procedure, a role, and an account
	// to stand for, all made by the administrator.
	other, role, proxied := "cdmtest_o_"+randomText(), "cdmtest_r_"+randomText(), "cdmtest_p_"+randomText()
	labAdminOK(t, env, maria, "CREATE DATABASE "+other+";\nCREATE TABLE "+other+".t (a int);\nCREATE PROCEDURE "+other+".p() SELECT 1;\n"+
		"CREATE TABLE "+mariaQuote(g.db)+".t (a int);\nCREATE ROLE "+role+";\nCREATE USER '"+proxied+"'@'%' ACCOUNT LOCK;\n")
	t.Cleanup(func() {
		if err := labAdmin(env, maria, "DROP DATABASE IF EXISTS "+other+";\nDROP ROLE IF EXISTS "+role+";\nDROP USER IF EXISTS '"+proxied+"'@'%';\n"); err != nil {
			t.Error(err)
		}
	})
	for _, right := range []string{"SELECT", "INSERT", "EXECUTE", "PROCESS", "FILE", "SUPER", "CREATE USER", "SHOW DATABASES", "RELOAD",
		"SHUTDOWN", "CONNECTION ADMIN", "SET USER", "BINLOG ADMIN", "READ_ONLY ADMIN", "REPLICATION SLAVE", "CREATE TABLESPACE"} {
		rightsCase(t, env, maria, g, "global "+right, "GRANT "+right+" ON *.* TO "+account+";\n", "REVOKE "+right+" ON *.* FROM "+account+";\n")
	}
	for _, c := range []struct{ what, give, take string }{
		{"a right on another database", "GRANT SELECT ON " + other + ".* TO " + account, "REVOKE SELECT ON " + other + ".* FROM " + account},
		{"a right on a table of another database", "GRANT SELECT ON " + other + ".t TO " + account, "REVOKE SELECT ON " + other + ".t FROM " + account},
		{"a right on a column of another database", "GRANT SELECT (a) ON " + other + ".t TO " + account, "REVOKE SELECT (a) ON " + other + ".t FROM " + account},
		{"a right on a routine of another database", "GRANT EXECUTE ON PROCEDURE " + other + ".p TO " + account,
			"REVOKE EXECUTE ON PROCEDURE " + other + ".p FROM " + account},
		{"a right on a pattern that takes the database in", "GRANT SELECT ON `cdmtest\\_%`.* TO " + account,
			"REVOKE SELECT ON `cdmtest\\_%`.* FROM " + account},
		{"a right on the database's name read as a pattern", "GRANT SELECT ON " + mariaQuote(g.db) + ".* TO " + account,
			"REVOKE SELECT ON " + mariaQuote(g.db) + ".* FROM " + account},
		{"a right on the server's own database", "GRANT SELECT ON mysql.* TO " + account, "REVOKE SELECT ON mysql.* FROM " + account},
		// The rights given to every user (PUBLIC) and to the anonymous
		// account reach every account of a server: their cases run on a
		// private server of the driver's own tests
		// (TestAMariadbImportCountsTheRightsOfEveryUser), never on the lab's.
		{"a role", "GRANT " + role + " TO " + account, "REVOKE " + role + " FROM " + account},
		{"the right to grant", "GRANT SELECT ON " + own + ".* TO " + account + " WITH GRANT OPTION",
			"REVOKE GRANT OPTION ON " + own + ".* FROM " + account},
		{"the right to stand for another account", "GRANT PROXY ON '" + proxied + "'@'%' TO " + account,
			"REVOKE PROXY ON '" + proxied + "'@'%' FROM " + account},
	} {
		rightsCase(t, env, maria, g, c.what, c.give+";\n", c.take+";\n")
	}
	// Rights on the database's own objects are taken (and one given to every
	// user on the database itself: TestAMariadbImportCountsTheRightsOfEveryUser).
	labAdminOK(t, env, maria, "GRANT SELECT (a), INSERT ON "+mariaQuote(g.db)+".t TO "+account+";\n")
	if err := rightsCheck(t, g); err != nil {
		t.Errorf("rights on the database's own objects are refused: %v", err)
	}
}

// The files whose reading differed are refused, or, where the inspection
// cannot see that a name is another database's, the account's rights keep
// the file from it: the other database is left as it was.
func TestFilesThatReadOtherwiseReachNothingBeyondTheDatabase(t *testing.T) {
	env := transferLab(t)
	gm := newGuardMaria(t, env, "ALL PRIVILEGES")
	gp := newGuardPG(t, env)
	victim := "cdmtest_v_" + randomText()
	labAdminOK(t, env, "mariadb", "CREATE DATABASE "+victim+";\nCREATE TABLE "+victim+".v (a int);\nINSERT INTO "+victim+".v VALUES (42);\n")
	t.Cleanup(func() {
		if err := labAdmin(env, "mariadb", "DROP DATABASE IF EXISTS "+victim+";\n"); err != nil {
			t.Error(err)
		}
	})
	r := newTransferRig(t, nil, map[string]login{
		"gm": {engine.Target{Driver: "mariadb", Values: map[string]string{"via": "socket", "socket": env["MARIADB_SOCKET"], "user": gm.user}},
			secretOf(gm.password)},
		"gp": {engine.Target{Driver: "postgresql", Values: map[string]string{"via": "network", "host": env["PG_HOST"], "port": env["PG_PORT"],
			"tls": "encrypt", "user": gp.user, "database": gp.db}}, secretOf(gp.password)},
	})
	ms := r.session("maria")
	victimRows := func() string {
		return value(t, ms, engine.Path{victim}, "SELECT CAST(CONCAT(COUNT(*), ':', IFNULL(GROUP_CONCAT(a), '')) AS CHAR) FROM v")
	}
	for _, c := range []struct {
		name, conn, text string
		line             int64  // the refusal's line, or 0 where the file may run
		reason           string // the refusal's reason
	}{
		{"a mode restored from a variable the file changed", "gm", "CREATE TABLE t (a varchar(100));\nSET @a = @@sql_mode;\n" +
			"INSERT INTO t SELECT@a:='NO_BACKSLASH_ESCAPES';\nSET sql_mode = @a;\n" +
			"INSERT INTO t VALUES ('\\'); DROP DATABASE " + victim + "; -- ');\n", 5, "mariadb.transfer.refuse.restore"},
		{"the server's own database", "gm", "CREATE TABLE t (a text);\nINSERT INTO t SELECT user FROM mysql.user;\n", 2, ""},
		{"a trigger's body writes into another database", "gm", "CREATE TABLE t (a int);\n" +
			"CREATE TRIGGER tr BEFORE INSERT ON t FOR EACH ROW INSERT INTO " + victim + ".v VALUES (NEW.a);\nINSERT INTO t VALUES (7);\n", 0, ""},
		{"a partition exchanged with another database's table", "gm",
			"CREATE TABLE t (a int) PARTITION BY RANGE (a) (PARTITION p0 VALUES LESS THAN MAXVALUE);\nINSERT INTO t VALUES (1);\n" +
				"ALTER TABLE t EXCHANGE PARTITION p0 WITH TABLE " + victim + ".v;\n", 0, ""},
		{"another database's table taken in as a partition", "gm",
			"CREATE TABLE t (a int) PARTITION BY RANGE (a) (PARTITION p0 VALUES LESS THAN (10));\n" +
				"ALTER TABLE t CONVERT TABLE " + victim + ".v TO PARTITION p1 VALUES LESS THAN MAXVALUE;\n", 0, ""},
		{"rows read from another database", "gm", "CREATE TABLE t (a int);\nINSERT INTO t SELECT a FROM " + victim + ".v;\n", 0, ""},
		{"set_config spelled with Unicode escapes", "gp", "CREATE TABLE public.s (a int);\n" +
			"INSERT INTO public.s SELECT length(U&\"set\\005fconfig\"('role', 'x', false));\n", 2, "postgresql.transfer.refuse.unicode"},
		{"the rows of COPY ended where psql does not end them", "gp", "CREATE TABLE public.t7 (a text);\nCOPY public.t7 (a) FROM stdin;\n" +
			"\\.\rjunk\nINSERT INTO public.t7 VALUES ('\n\\.\nGRANT ALL ON public.t7 TO PUBLIC; -- ');\n", 3, "postgresql.transfer.refuse.copy_end"},
		{"an object handed to another role", "gp", "CREATE TABLE public.o (a int);\nALTER TABLE public.o OWNER TO postgres;\n", 2,
			"postgresql.transfer.refuse.owner"},
		{"a function that runs with the importer's rights", "gp",
			"CREATE FUNCTION public.h() RETURNS int LANGUAGE sql SECURITY DEFINER AS 'SELECT 1';\n", 1, "postgresql.transfer.refuse.definer"},
	} {
		// One case after another in this test: the rig stops the test it
		// was given.
		db := gm.db
		if c.conn == "gp" {
			db = gp.db
		}
		info := r.upload(c.conn, engine.Path{db}, strings.NewReader(c.text))
		switch {
		case c.line > 0:
			if info.State != transfer.StateRefused || info.Inspection == nil || len(info.Inspection.Refusals) == 0 {
				t.Errorf("%s: not refused: %s %+v %+v", c.name, info.State, info.Inspection, info.Failure)
				break
			}
			got := info.Inspection.Refusals[0]
			if got.Line != c.line || c.reason != "" && string(got.Reason) != c.reason {
				t.Errorf("%s: refused at %d for %s, want %d for %s", c.name, got.Line, got.Reason, c.line, c.reason)
			}
		case info.State == transfer.StateReady:
			// The inspection does not know the name for a database's: the
			// server refuses the account the other database.
			info = r.run(info)
			if info.State != transfer.StateFailed {
				t.Errorf("%s: the run ended %s: %q", c.name, info.State, info.Log)
			}
		case info.State != transfer.StateRefused:
			t.Errorf("%s: the import is %s: %+v", c.name, info.State, info.Failure)
		}
		if got := victimRows(); got != "1:42" {
			t.Errorf("%s: the other database's table holds %s", c.name, got)
		}
		if err := r.m.Delete(info.ID); err != nil {
			t.Fatal(err)
		}
	}
	// A function's body is not judged: it is counted as code, the plan says
	// so, and it runs with the account's own rights, which are the
	// database's.
	info := r.upload("gp", engine.Path{gp.db}, strings.NewReader("CREATE TABLE public.t (a int);\n"+
		"CREATE FUNCTION public.f() RETURNS int LANGUAGE plpgsql AS $$\nBEGIN\n  EXECUTE 'GRANT ALL ON TABLE public.t TO PUBLIC';\n  RETURN 1;\nEND $$;\n"+
		"INSERT INTO public.t SELECT public.f();\n"))
	if info.State != transfer.StateReady || info.Inspection.Code != 1 || info.Plan == nil || info.Plan.Code != "postgresql.transfer.code" || !info.Plan.Unknown {
		t.Fatalf("code in a function's body: %s %+v %+v", info.State, info.Inspection, info.Plan)
	}
	if info = r.run(info); info.State != transfer.StateDone {
		t.Errorf("the run ended %s: %q", info.State, info.Log)
	}
	r.noFiles()
}

// Wherever the inspection takes the rows of a COPY, psql and the server read
// them as it does: the same rows, and the statement after them run as a
// statement. The forms it refuses are run as well, and what psql made of each
// is logged.
func TestCopyRowsAreReadAsPsqlAndTheServerReadThem(t *testing.T) {
	env := transferLab(t)
	g := newGuardPG(t, env)
	cmd, _ := guardImport(t, g)
	for i, c := range []struct {
		name, rows string
		ok         bool
		count      int64
		marker     bool // the rows end before the file does, and a statement follows
	}{
		{"end with a line feed", "1\n2\n\\.\n", true, 2, true},
		{"end at the end of the file without a line feed", "1\n2\n\\.", false, 0, false},
		// psql would read the end the import writes after the file as rows.
		{"rows to the end of the file", "1\n2\n", false, 0, false},
		{"escaped backslash before a point", "a\\\\.\n\\.\n", true, 1, true},
		{"backslash point inside an escape run", "\\\\\\\\.x\n\\.\n", true, 1, true},
		{"end with a carriage return", "1\n\\.\r\n", false, 0, true},
		{"end with a space", "1\n\\. \n", false, 0, true},
		{"lone carriage return then more", "1\n\\.\rjunk\n\\.\n", false, 0, true},
		{"point after text", "x\\.\n\\.\n", false, 0, true},
		{"indented end", " \\.\n\\.\n", false, 0, true},
		{"backslash at the line's end", "x\\\n\\.\n", false, 0, true},
		{"rows ended by carriage returns", "1\r\n2\r\n\\.\n", false, 0, true},
	} {
		table := "c" + strings.Repeat("x", i)
		text := "CREATE TABLE public." + table + " (a text);\nCOPY public." + table + " (a) FROM stdin;\n" + c.rows
		if c.marker {
			text += "CREATE TABLE public." + table + "_after (a int);\n"
		}
		in, err := g.tr.Inspect(context.Background(), engine.ImportRequest{Database: engine.Path{g.db}}, strings.NewReader(text))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		res := guardRun(t, cmd, text)
		rows := value(t, g.s, engine.Path{g.db, "public"},
			"SELECT (SELECT count(*) FROM pg_catalog.pg_class WHERE relname = '"+table+"') || ':' || "+
				"(SELECT count(*) FROM pg_catalog.pg_class WHERE relname = '"+table+"_after')")
		if !c.ok {
			if len(in.Refusals) == 0 {
				t.Errorf("%s: taken: %+v", c.name, in)
			}
			t.Logf("%s: psql: %v; tables %s; %s", c.name, res.err, rows, strings.ReplaceAll(res.log, "\n", " | "))
			continue
		}
		if len(in.Refusals) != 0 || in.Rows != c.count {
			t.Errorf("%s: %+v", c.name, in)
			continue
		}
		if res.err != nil {
			t.Errorf("%s: psql: %v: %s", c.name, res.err, res.log)
			continue
		}
		after := "0"
		if c.marker {
			after = "1"
		}
		if got := value(t, g.s, engine.Path{g.db, "public"}, "SELECT count(*)::text FROM public."+table); got != strconv.FormatInt(c.count, 10) || rows != "1:"+after {
			t.Errorf("%s: psql read %s rows, tables %s; the inspection %d rows", c.name, got, rows, c.count)
		}
	}
}

// Each way the PostgreSQL check counts beyond the role attributes and the
// predefined roles, given to the import's role alone: each refuses the
// import, and taken back the import runs again. Rights on functions, foreign
// servers and user mappings are given in the import's database, whose
// catalog holds them.
func TestAPostgresImportCountsEachWayBeyondTheDatabase(t *testing.T) {
	env := transferLab(t)
	const pg = "postgresql"
	g := newGuardPG(t, env)
	u := g.user
	// What an ordinary owner does in its database is taken: a schema, a
	// table, a view, a function of its own, rights on them to another role.
	execIn(t, g.s, engine.Path{g.db, "public"},
		"CREATE SCHEMA own",
		"CREATE TABLE own.t (a int)",
		"CREATE VIEW own.v AS SELECT a FROM own.t",
		"CREATE FUNCTION own.f() RETURNS int LANGUAGE sql AS 'SELECT 1'",
		"GRANT SELECT ON own.t TO PUBLIC")
	if err := rightsCheck(t, g); err != nil {
		t.Fatalf("an ordinary owner of its database is refused: %v", err)
	}
	inDB := func(what, give, take string) {
		t.Helper()
		pgSuperuserIn(t, env, g.db, give)
		err := rightsCheck(t, g)
		pgSuperuserIn(t, env, g.db, take)
		if engine.CodeOf(err) != engine.CodePrivileged {
			t.Errorf("%s: the import is not refused as privileged: %v", what, err)
		}
		if err := rightsCheck(t, g); err != nil {
			t.Errorf("%s taken back: the import is refused: %v", what, err)
		}
	}
	x, p, other, made := "cdmtest_x_"+randomText(), "cdmtest_p_"+randomText(), "cdmtest_o_"+randomText(), "cdmtest_d_"+randomText()
	labAdminOK(t, env, pg, "CREATE ROLE "+x+" NOLOGIN;\nCREATE ROLE "+p+" NOLOGIN;\nCREATE DATABASE "+other+";\n")
	t.Cleanup(func() {
		if err := labAdmin(env, pg, "DROP DATABASE IF EXISTS "+other+" WITH (FORCE);\nDROP DATABASE IF EXISTS "+made+" WITH (FORCE);\n"+
			"DROP ROLE IF EXISTS "+x+";\nDROP ROLE IF EXISTS "+p+";\n"); err != nil {
			t.Error(err)
		}
	})
	// ADMIN OPTION on a role with no right of its own.
	rightsCase(t, env, pg, g, "ADMIN OPTION", "GRANT "+x+" TO "+u+" WITH ADMIN OPTION;\n", "REVOKE "+x+" FROM "+u+";\n")
	// EXECUTE on a function the server keeps from PUBLIC, to the role, to
	// PUBLIC, and to a role it is a member of.
	for _, f := range []string{"pg_catalog.pg_read_file(text)", "pg_catalog.lo_import(text)", "pg_catalog.lo_export(oid, text)", "pg_catalog.pg_ls_dir(text)"} {
		inDB("EXECUTE on "+f, "GRANT EXECUTE ON FUNCTION "+f+" TO "+u+";\n", "REVOKE EXECUTE ON FUNCTION "+f+" FROM "+u+";\n")
	}
	inDB("EXECUTE given to PUBLIC", "GRANT EXECUTE ON FUNCTION pg_catalog.pg_read_binary_file(text) TO PUBLIC;\n",
		"REVOKE EXECUTE ON FUNCTION pg_catalog.pg_read_binary_file(text) FROM PUBLIC;\n")
	labAdminOK(t, env, pg, "GRANT "+x+" TO "+u+";\n")
	inDB("EXECUTE given to a role it is a member of", "GRANT EXECUTE ON FUNCTION pg_catalog.pg_read_file(text) TO "+x+";\n",
		"REVOKE EXECUTE ON FUNCTION pg_catalog.pg_read_file(text) FROM "+x+";\n")
	labAdminOK(t, env, pg, "REVOKE "+x+" FROM "+u+";\n")
	// Foreign servers ("CREATE FOREIGN DATA WRAPPER" with neither handler nor
	// validator, which only a superuser may make, reaches nothing itself).
	w, sv := "cdmtest_w_"+randomText(), "cdmtest_s_"+randomText()
	pgSuperuserIn(t, env, g.db, "CREATE FOREIGN DATA WRAPPER "+w+";\nCREATE SERVER "+sv+" FOREIGN DATA WRAPPER "+w+";\n")
	inDB("USAGE on a foreign-data wrapper", "GRANT USAGE ON FOREIGN DATA WRAPPER "+w+" TO "+u+";\n", "REVOKE USAGE ON FOREIGN DATA WRAPPER "+w+" FROM "+u+";\n")
	inDB("USAGE on a foreign server", "GRANT USAGE ON FOREIGN SERVER "+sv+" TO "+u+";\n", "REVOKE USAGE ON FOREIGN SERVER "+sv+" FROM "+u+";\n")
	inDB("a user mapping for the role", "CREATE USER MAPPING FOR "+u+" SERVER "+sv+";\n", "DROP USER MAPPING FOR "+u+" SERVER "+sv+";\n")
	inDB("a user mapping for PUBLIC", "CREATE USER MAPPING FOR PUBLIC SERVER "+sv+";\n", "DROP USER MAPPING FOR PUBLIC SERVER "+sv+";\n")
	pgSuperuserIn(t, env, g.db, "DROP SERVER "+sv+";\nDROP FOREIGN DATA WRAPPER "+w+";\n")
	// Rights on a setting.
	rightsCase(t, env, pg, g, "SET on a setting", "GRANT SET ON PARAMETER work_mem TO "+u+";\n", "REVOKE SET ON PARAMETER work_mem FROM "+u+";\n")
	rightsCase(t, env, pg, g, "ALTER SYSTEM on a setting", "GRANT ALTER SYSTEM ON PARAMETER work_mem TO "+u+";\n",
		"REVOKE ALTER SYSTEM ON PARAMETER work_mem FROM "+u+";\n")
	// A stored role, for the role, for the role in the database, for the
	// database; the role is a member of the role it names.
	labAdminOK(t, env, pg, "GRANT "+p+" TO "+u+";\n")
	rightsCase(t, env, pg, g, "a role stored for the role", "ALTER ROLE "+u+" SET role = '"+p+"';\n", "ALTER ROLE "+u+" RESET role;\n")
	rightsCase(t, env, pg, g, "a role stored for the role in the database", "ALTER ROLE "+u+" IN DATABASE "+g.db+" SET role = '"+p+"';\n",
		"ALTER ROLE "+u+" IN DATABASE "+g.db+" RESET role;\n")
	rightsCase(t, env, pg, g, "a role stored for the database", "ALTER DATABASE "+g.db+" SET role = '"+p+"';\n", "ALTER DATABASE "+g.db+" RESET role;\n")
	labAdminOK(t, env, pg, "REVOKE "+p+" FROM "+u+";\n")
	// Another database: owned, or CREATE on it.
	rightsCase(t, env, pg, g, "another database owned", "CREATE DATABASE "+made+" OWNER "+u+";\n", "DROP DATABASE "+made+";\n")
	rightsCase(t, env, pg, g, "CREATE on another database", "GRANT CREATE ON DATABASE "+other+" TO "+u+";\n", "REVOKE CREATE ON DATABASE "+other+" FROM "+u+";\n")
}

// A role whose stored setting makes its sessions start as another role is
// judged as the role it signed in as (session_user), to which a session may
// switch back: a role with CREATEROLE that starts as a plain one is refused,
// and the plan names the role it signed in as.
func TestAPostgresImportJudgesTheRoleThatSignedIn(t *testing.T) {
	env := transferLab(t)
	const pg = "postgresql"
	g := newGuardPG(t, env)
	lo := "cdmtest_lo_" + randomText()
	labAdminOK(t, env, pg, "CREATE ROLE "+lo+" NOLOGIN;\nGRANT "+lo+" TO "+g.user+";\nALTER ROLE "+g.user+" SET role = '"+lo+"';\n")
	t.Cleanup(func() {
		if err := labAdmin(env, pg, "ALTER ROLE "+g.user+" RESET role;\nDROP ROLE IF EXISTS "+lo+";\n"); err != nil {
			t.Error(err)
		}
	})
	open := func() engine.Transfers {
		s := guardOpen(t, engine.Target{Driver: "postgresql", Values: map[string]string{"via": "network", "host": env["PG_HOST"],
			"port": env["PG_PORT"], "tls": "encrypt", "user": g.user, "database": g.db}}, g.password)
		return s.(engine.Transfers)
	}
	labAdminOK(t, env, pg, "ALTER ROLE "+g.user+" CREATEROLE;\n")
	_, err := open().Import(context.Background(), engine.ImportRequest{Database: engine.Path{g.db}, Nonce: "k" + randomText(), TimeLimit: time.Minute})
	labAdminOK(t, env, pg, "ALTER ROLE "+g.user+" NOCREATEROLE;\n")
	// The stored role alone is a way the check counts; CREATEROLE is named
	// only when the role that signed in is asked about.
	if engine.CodeOf(err) != engine.CodePrivileged || !strings.Contains(err.Error(), `"`+g.user+`"`) || !strings.Contains(err.Error(), "CREATEROLE") {
		t.Errorf("a role with CREATEROLE that starts as a plain role: %v", err)
	}
}

// The files that ran unseen before, through the tool's own manager as an
// account with the database's own rights: each is refused, and nothing of it
// ran. A file that would run code with a right the account was given beyond
// the database is refused for the account.
func TestTheFilesThatRanUnseenAreRefused(t *testing.T) {
	env := transferLab(t)
	pi, mi := newImporter(t, env, "postgresql"), newImporter(t, env, "mariadb")
	pdb, mdb := "cdmtest_u_"+randomText(), "cdmtest_u_"+randomText()
	pi.database(t, pdb)
	mi.database(t, mdb)
	labAdminOK(t, env, "mariadb", "CREATE TABLE "+mdb+".v (a int);\n")
	r := newTransferRig(t, nil, map[string]login{"p": pi.login(true), "m": mi.login(false)})
	pgTables := func() string {
		return labAsk(t, env, "postgresql", pdb, "SELECT coalesce(string_agg(tablename, ',' ORDER BY tablename), '') FROM pg_catalog.pg_tables WHERE schemaname = 'public'")
	}
	mariaObjects := func() string {
		return labAsk(t, env, "mariadb", "", "SELECT CONCAT((SELECT IFNULL(GROUP_CONCAT(TABLE_NAME ORDER BY TABLE_NAME), '') FROM information_schema.TABLES WHERE TABLE_SCHEMA = '"+mdb+
			"'), ':', (SELECT COUNT(*) FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = '"+mdb+"'))")
	}
	for _, c := range []struct{ name, conn, db, text string }{
		{"a setting changed through a function that runs text", "p", pdb, "CREATE TABLE public.t (a text);\n" +
			"INSERT INTO public.t SELECT pg_catalog.query_to_xml('SELECT pg_catalog.set_config(''standard_conforming_strings'', ''off'', false)', true, true, '')::text;\n" +
			"INSERT INTO public.t VALUES ('\\''); GRANT SELECT ON public.t TO PUBLIC; COMMIT; CREATE TABLE public.hidden (a int); --');\nSELECT 1/0;\n"},
		{"a setting changed through the settings view", "p", pdb, "CREATE TABLE public.t (a text);\n" +
			"UPDATE pg_catalog.pg_settings SET setting = 'off' WHERE name = 'standard_conforming_strings';\n" +
			"INSERT INTO public.t VALUES ('\\''); GRANT SELECT ON public.t TO PUBLIC; COMMIT; CREATE TABLE public.hidden (a int); --');\nSELECT 1/0;\n"},
		{"an end hidden in a function's text", "p", pdb, "CREATE TABLE public.a (x int);\n" +
			"CREATE FUNCTION public.f() RETURNS int LANGUAGE sql AS 'SELECT 1' SET search_path TO begin; END;\nCREATE TABLE public.b (x int);\nSELECT 1/0;\n"},
		{"begin as a column's name", "m", mdb, "CREATE TABLE t (`begin` int, a int);\nDELIMITER ;;\nINSERT INTO t (begin, a) VALUES (1,1); " +
			"CREATE TRIGGER tr BEFORE INSERT ON t FOR EACH ROW SET NEW.a = 2; DROP TABLE v; CREATE TABLE hidden (a int);;\nDELIMITER ;\n"},
	} {
		info := r.upload(c.conn, engine.Path{c.db}, strings.NewReader(c.text))
		if info.State != transfer.StateRefused || info.Inspection == nil || len(info.Inspection.Refusals) == 0 {
			t.Errorf("%s: not refused: %s %+v %+v", c.name, info.State, info.Inspection, info.Failure)
			if info.State == transfer.StateReady {
				info = r.run(info)
			}
		}
		if err := r.m.Delete(info.ID); err != nil {
			t.Fatal(err)
		}
	}
	if got := pgTables(); got != "" {
		t.Errorf("PostgreSQL holds the tables %q", got)
	}
	if got := mariaObjects(); got != "v:0" {
		t.Errorf("MariaDB holds the tables and triggers %q", got)
	}

	// Rights beyond the database: EXECUTE on a function the server keeps
	// from PUBLIC, and ADMIN OPTION on a role.
	x := "cdmtest_x_" + randomText()
	labAdminOK(t, env, "postgresql", "CREATE ROLE "+x+" NOLOGIN;\n")
	t.Cleanup(func() {
		if err := labAdmin(env, "postgresql", "DROP ROLE IF EXISTS "+x+";\n"); err != nil {
			t.Error(err)
		}
	})
	for _, c := range []struct{ name, give, take, text string }{
		{"EXECUTE on pg_read_file", "GRANT EXECUTE ON FUNCTION pg_catalog.pg_read_file(text) TO " + pi.user + ";\n",
			"REVOKE EXECUTE ON FUNCTION pg_catalog.pg_read_file(text) FROM " + pi.user + ";\n",
			"CREATE TABLE public.leak (a text);\nCREATE FUNCTION public.r() RETURNS text LANGUAGE sql AS $$SELECT pg_catalog.pg_read_file('PG_VERSION')$$;\n" +
				"INSERT INTO public.leak SELECT public.r();\n"},
		{"ADMIN OPTION on a role", "GRANT " + x + " TO " + pi.user + " WITH ADMIN OPTION;\n", "REVOKE " + x + " FROM " + pi.user + ";\n",
			"CREATE TABLE public.leak (a text);\nCREATE FUNCTION public.r() RETURNS text LANGUAGE plpgsql AS $$BEGIN EXECUTE 'GRANT " + x + " TO PUBLIC'; RETURN 'x'; END$$;\n" +
				"INSERT INTO public.leak SELECT public.r();\n"},
	} {
		pgSuperuserIn(t, env, pdb, c.give)
		info := r.upload("p", engine.Path{pdb}, strings.NewReader(c.text))
		pgSuperuserIn(t, env, pdb, c.take)
		if info.State != transfer.StateRefused || info.Failure == nil || info.Failure.Code != string(engine.CodePrivileged) {
			t.Errorf("%s: %s %+v", c.name, info.State, info.Failure)
			if info.State == transfer.StateReady {
				info = r.run(info)
			}
		}
		if err := r.m.Delete(info.ID); err != nil {
			t.Fatal(err)
		}
	}
	if got := pgTables(); got != "" {
		t.Errorf("PostgreSQL holds the tables %q", got)
	}
	r.noFiles()
}
