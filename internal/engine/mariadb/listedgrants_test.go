package mariadb

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The lab's objects of the list's grant tests, removed by the test that made
// them, also when it fails. home's name holds "_", which an unescaped
// database-level grant takes as a wildcard: it then matches near as well.
const (
	listedHome  = "cdmtest_gl_home"
	listedNear  = "cdmtest_glxhome"
	listedOther = "cdmtest_gl_other"
	listedRole  = "cdmtest_gl_role"
	listedProxy = "cdmtest_gl_proxied"
)

// listedLab makes the databases of the list's grant tests and returns a
// function that makes an account with the given grants ("%s" is the account)
// and returns its password.
func listedLab(t *testing.T, env map[string]string) func(user string, grants ...string) string {
	var users []string
	drop := func() {
		statements := []string{"DROP DATABASE IF EXISTS " + listedHome, "DROP DATABASE IF EXISTS " + listedNear,
			"DROP DATABASE IF EXISTS " + listedOther, "DROP ROLE IF EXISTS " + listedRole,
			"DROP USER IF EXISTS '" + listedProxy + "'@'%'"}
		for _, u := range users {
			statements = append(statements, "DROP USER IF EXISTS '"+u+"'@'%'")
		}
		asRoot(t, env, statements...)
	}
	drop()
	t.Cleanup(drop)
	asRoot(t, env,
		"CREATE DATABASE "+listedHome, "CREATE DATABASE "+listedNear, "CREATE DATABASE "+listedOther,
		"CREATE TABLE "+listedHome+".kept (n int)", "INSERT INTO "+listedHome+".kept VALUES (1)",
		"CREATE TABLE "+listedNear+".kept (n int)", "INSERT INTO "+listedNear+".kept VALUES (2)",
		"CREATE TABLE "+listedOther+".kept (n int)", "INSERT INTO "+listedOther+".kept VALUES (4242)",
		"CREATE PROCEDURE "+listedHome+".p() SELECT 1", "CREATE PROCEDURE "+listedOther+".p() SELECT 4242",
		"CREATE ROLE "+listedRole, "CREATE USER '"+listedProxy+"'@'%' ACCOUNT LOCK")
	return func(user string, grants ...string) string {
		users = append(users, user)
		pw := newPassword(t)
		account := "'" + user + "'@'%'"
		asRoot(t, env, "DROP USER IF EXISTS "+account, "CREATE USER "+account+" IDENTIFIED BY '"+pw+"'")
		for _, g := range grants {
			asRoot(t, env, strings.ReplaceAll(g, "%s", account))
		}
		return pw
	}
}

// wantNotListed checks that err is a refusal of a grant outside the list,
// with the way named.
func wantNotListed(t *testing.T, what string, err error, way string) {
	t.Helper()
	ee, ok := err.(*engine.Error)
	if !ok || ee.Code != engine.CodeDatabaseNotListed || !slices.Equal(ee.Details, []string{way}) {
		t.Fatalf("%s: want %s (%s), got %v", what, engine.CodeDatabaseNotListed, way, err)
	}
	if strings.Contains(ee.Message, "@") {
		t.Fatalf("%s: the refusal names an account or a host: %s", what, ee.Message)
	}
	t.Logf("%s: %s", what, ee.Message)
}

// An account with a right on a database outside the registration's list is
// refused, with or without the refusal of privileged users, and so its console
// never reads, enters or changes that database. The account's rights all
// inside a list let it in, and its console then reads that list's databases.
func TestAGrantOutsideTheListRefusesTheSignIn(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	newAccount := listedLab(t, env)
	const user = "cdmtest_gl_outside"
	pw := newAccount(user, "GRANT ALL ON `cdmtest\\_gl\\_home`.* TO %s",
		"GRANT SELECT, INSERT, DELETE ON `cdmtest\\_gl\\_other`.* TO %s")
	for _, refuse := range []bool{true, false} {
		s, err := Driver{}.OpenWith(ctx, network(env, user, tlsEncrypt), password(pw),
			engine.OpenOptions{Connections: 1, RefusePrivileged: refuse, Databases: []string{listedHome}})
		if err == nil {
			c, cerr := s.Console(ctx, engine.Path{listedHome})
			if cerr == nil {
				got := result(t, c, "SELECT n FROM "+listedOther+".kept")
				_ = c.Close()
				t.Errorf("the console read outside the list: %v", got)
			}
			_ = s.Close()
		}
		wantNotListed(t, "a grant outside the list", err, "schema")
	}
	s, err := Driver{}.OpenWith(ctx, network(env, user, tlsEncrypt), password(pw),
		engine.OpenOptions{Connections: 1, RefusePrivileged: true, Databases: []string{listedHome, listedOther}})
	if err != nil {
		t.Fatalf("the account's rights all inside the list: %v", err)
	}
	defer s.Close()
	c, err := s.Console(ctx, engine.Path{listedHome})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if got := result(t, c, "SELECT n FROM "+listedOther+".kept"); fmt.Sprint(got) != "[[4242]]" {
		t.Fatalf("a read inside the list: %v", got)
	}
}

// The panel's grant, written with "_" escaped, names one database and lets
// the sign-in in; the same grant with "_" unescaped is a pattern that matches
// the neighbour's database as well, and is refused.
func TestThePanelsGrantPassesAndAnUnescapedOneIsRefused(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	newAccount := listedLab(t, env)
	opts := engine.OpenOptions{Connections: 1, RefusePrivileged: true, Databases: []string{listedHome}}

	const escaped = "cdmtest_gl_escaped"
	pw := newAccount(escaped, "GRANT ALL ON `cdmtest\\_gl\\_home`.* TO %s")
	shown(t, env, escaped, pw)
	s, err := Driver{}.OpenWith(ctx, network(env, escaped, tlsEncrypt), password(pw), opts)
	if err != nil {
		t.Fatalf("the panel's grant: %v", err)
	}
	c, err := s.Console(ctx, engine.Path{listedHome})
	if err != nil {
		t.Fatal(err)
	}
	if got := result(t, c, "SELECT n FROM kept"); fmt.Sprint(got) != "[[1]]" {
		t.Fatalf("a read in the listed database: %v", got)
	}
	_ = c.Close()
	_ = s.Close()

	const unescaped = "cdmtest_gl_unescaped"
	pw = newAccount(unescaped, "GRANT ALL ON `"+listedHome+"`.* TO %s")
	shown(t, env, unescaped, pw)
	// What the pattern reaches, read outside the driver: the neighbour's
	// table.
	raw, err := rawConn(env, unescaped, pw)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := raw.QueryRowContext(ctx, "SELECT n FROM "+listedNear+".kept").Scan(&n); err != nil || n != 2 {
		t.Fatalf("the unescaped grant does not reach the neighbour (%d, %v): the test shows nothing", n, err)
	}
	_ = raw.Close()
	_, err = Driver{}.OpenWith(ctx, network(env, unescaped, tlsEncrypt), password(pw), opts)
	wantNotListed(t, "an unescaped grant", err, "schema")
}

// shown logs the schemas of the account's database-level grants as the
// server shows them to the account.
func shown(t *testing.T, env map[string]string, user, pw string) {
	t.Helper()
	raw, err := rawConn(env, user, pw)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	rows, err := raw.QueryContext(context.Background(), "SELECT DISTINCT TABLE_SCHEMA FROM information_schema.SCHEMA_PRIVILEGES")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: SCHEMA_PRIVILEGES shows %q", user, s)
	}
	lines, err := raw.QueryContext(context.Background(), "SHOW GRANTS")
	if err != nil {
		t.Fatal(err)
	}
	defer lines.Close()
	for lines.Next() {
		var s string
		if err := lines.Scan(&s); err != nil {
			t.Fatal(err)
		}
		// The USAGE line holds the password's hash: not logged.
		if !strings.HasPrefix(s, "GRANT USAGE ON *.* ") {
			t.Logf("%s: SHOW GRANTS shows %q", user, s)
		}
	}
}

// A grant on a table, a column or a routine outside the list, a global right,
// a role and a proxy grant each refuse a sign-in bound to a list, also without
// the refusal of privileged users; the same levels inside the list let it in.
func TestEveryLevelOfAGrantOutsideTheListRefuses(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	newAccount := listedLab(t, env)
	home := "GRANT ALL ON `cdmtest\\_gl\\_home`.* TO %s"
	for _, c := range []struct {
		user  string
		grant string
		way   string
	}{
		{"cdmtest_gl_table", "GRANT SELECT ON " + listedOther + ".kept TO %s", "table"},
		{"cdmtest_gl_column", "GRANT SELECT (n) ON " + listedOther + ".kept TO %s", "column"},
		{"cdmtest_gl_routine", "GRANT EXECUTE ON PROCEDURE " + listedOther + ".p TO %s", "routine"},
		{"cdmtest_gl_global", "GRANT PROCESS ON *.* TO %s", "global"},
		{"cdmtest_gl_role", "GRANT " + listedRole + " TO %s", "role"},
		{"cdmtest_gl_proxy", "GRANT PROXY ON '" + listedProxy + "'@'%' TO %s", "proxy"},
		{"cdmtest_gl_tablein", "GRANT SELECT ON " + listedHome + ".kept TO %s", ""},
		{"cdmtest_gl_columnin", "GRANT SELECT (n) ON " + listedHome + ".kept TO %s", ""},
		{"cdmtest_gl_routinein", "GRANT EXECUTE ON PROCEDURE " + listedHome + ".p TO %s", ""},
	} {
		pw := newAccount(c.user, home, c.grant)
		s, err := Driver{}.OpenWith(ctx, network(env, c.user, tlsEncrypt), password(pw),
			engine.OpenOptions{Connections: 1, Databases: []string{listedHome}})
		if c.way == "" {
			if err != nil {
				t.Fatalf("%s: a grant inside the list: %v", c.user, err)
			}
			_ = s.Close()
			continue
		}
		wantNotListed(t, c.user, err, c.way)
	}
}

// A grant to PUBLIC holds for every account (MariaDB 10.11 and later, both
// lab servers), so one outside the list refuses every sign-in bound to it.
//
// It holds for every account of the server while it stands, and the server
// keeps a role row PUBLIC for it, so the test makes its grants
// on a private server it throws away, never on the lab's own. The server
// starts as installed (mariadb-install-db), as a carrier's servers are: it
// holds no PUBLIC row, and on it an account whose grants all name a listed
// database signs in under the list.
func TestAGrantToPublicOutsideTheListRefuses(t *testing.T) {
	sv := privateServerWith(t, "cdmtest_glpub_")
	if n := sv.root(t, "SELECT COUNT(*) FROM mysql.global_priv WHERE User = 'PUBLIC'"); n != "0" {
		t.Fatalf("the server as installed holds %s rows of PUBLIC", n)
	}
	ctx := context.Background()
	const user = "cdmtest_gl_public"
	pw := newPassword(t)
	sv.root(t, "CREATE DATABASE "+listedHome, "CREATE DATABASE "+listedOther,
		"CREATE TABLE "+listedOther+".kept (n int)", "CREATE PROCEDURE "+listedOther+".p() SELECT 4242",
		"CREATE USER "+user+"@localhost IDENTIFIED BY '"+pw+"'",
		"GRANT ALL ON `cdmtest\\_gl\\_home`.* TO "+user+"@localhost")
	open := func() error {
		s, err := Driver{}.OpenWith(ctx, engine.Target{Driver: ID, Values: map[string]string{
			fieldVia: viaSocket, fieldSocket: sv.socket, fieldUser: user,
		}}, password(pw), engine.OpenOptions{Connections: 1, Databases: []string{listedHome}})
		if err == nil {
			_ = s.Close()
		}
		return err
	}
	if err := open(); err != nil {
		t.Fatalf("on the server as installed, before the grant to PUBLIC: %v", err)
	}
	for _, c := range []struct{ grant, revoke, way string }{
		{"GRANT SELECT ON " + listedOther + ".* TO PUBLIC", "REVOKE SELECT ON " + listedOther + ".* FROM PUBLIC", "schema"},
		{"GRANT SELECT ON " + listedOther + ".kept TO PUBLIC", "REVOKE SELECT ON " + listedOther + ".kept FROM PUBLIC", "table"},
		{"GRANT EXECUTE ON PROCEDURE " + listedOther + ".p TO PUBLIC", "REVOKE EXECUTE ON PROCEDURE " + listedOther + ".p FROM PUBLIC", "routine"},
	} {
		if out, err := rootRun(rootCallLimit, "mariadb", sv.socket, "-e", c.grant); err != nil {
			t.Skipf("the server takes no grant to PUBLIC: %v: %s", err, out)
		}
		err := open()
		sv.root(t, c.revoke)
		wantNotListed(t, c.grant, err, c.way)
	}
	if err := open(); err != nil {
		t.Fatalf("after the grants to PUBLIC were revoked: %v", err)
	}
}

// Stop under a list stops only a statement whose default database is listed
// or none (listedOrNone). A console could once reach a statement in another
// database by a grant outside the list made after it opened, and a change of
// its default database to the one granted; the listed sign-in's Stop did not
// find the statement there. Since a console asks the server again, after
// every statement that is not a read, which databases it lists (listedStill),
// that USE ends the console with database_not_listed (shown_database), no
// statement runs in the other database, and the sign-in's next console is
// refused by its check of the grants (schema).
func TestAUseOfADatabaseGrantedAfterTheOpenEndsTheConsole(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	newAccount := listedLab(t, env)
	const user = "cdmtest_gl_stop"
	pw := newAccount(user, "GRANT ALL ON `cdmtest\\_gl\\_home`.* TO %s")
	opened, err := Driver{}.OpenWith(ctx, network(env, user, tlsEncrypt), password(pw),
		engine.OpenOptions{Databases: []string{listedHome}})
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	c, err := opened.Console(ctx, engine.Path{listedHome})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	asRoot(t, env, "GRANT SELECT ON "+listedOther+".* TO '"+user+"'@'%'")
	_, _, err = outcomeOf(c, splitOne(t, c, "USE "+listedOther))
	wantNotListed(t, "a change of the console's database to the one granted after the open", err, wayShown)
	if _, _, err := outcomeOf(c, splitOne(t, c, "SELECT 1")); err == nil {
		t.Error("the console runs a statement after the refusal")
	}
	// The next connection reads the account's grants, and the grant on the
	// other database refuses it before the databases shown are asked.
	_, err = opened.Console(ctx, engine.Path{listedHome})
	wantNotListed(t, "the sign-in's next console", err, "schema")
}

// A grant made after the sign-in is seen at the next connection: the
// connection open when it was made goes on as before (the limit listed.go
// states), and the next one is refused.
func TestAGrantAddedAfterTheOpenRefusesTheNextConnection(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	newAccount := listedLab(t, env)
	const user = "cdmtest_gl_later"
	pw := newAccount(user, "GRANT ALL ON `cdmtest\\_gl\\_home`.* TO %s")
	opened, err := Driver{}.OpenWith(ctx, network(env, user, tlsEncrypt), password(pw),
		engine.OpenOptions{Databases: []string{listedHome}})
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	s := opened.(*session)
	if _, err := s.List(ctx, engine.Path{listedHome}, ""); err != nil {
		t.Fatal(err)
	}
	asRoot(t, env, "GRANT SELECT ON "+listedOther+".* TO '"+user+"'@'%'")
	if _, err := s.List(ctx, engine.Path{listedHome}, ""); err != nil {
		t.Fatalf("on the connection open before the grant: %v", err)
	}
	// The pool's idle connections are closed, as the budget's eviction does.
	s.db.SetMaxIdleConns(0)
	s.db.SetMaxIdleConns(4)
	_, err = s.List(ctx, engine.Path{listedHome}, "")
	wantNotListed(t, "the next connection after the grant", err, "schema")
}
