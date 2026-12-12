package mariadb

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The databases the server lists to an account (information_schema.SCHEMATA),
// which the sign-in reads beside the grants (grantsQuery, "shown").

// socketTarget is the sign-in of user over the socket.
func socketTarget(socket, user string) engine.Target {
	return engine.Target{Driver: ID, Values: map[string]string{fieldVia: viaSocket, fieldSocket: socket, fieldUser: user}}
}

// shownTo is what the server lists to a sign-in with no option of the
// driver's, no check of the grants run: its databases, in order.
func shownTo(t *testing.T, target engine.Target, pw string) []string {
	t.Helper()
	ctx := context.Background()
	s, err := Driver{}.OpenWith(ctx, target, password(pw), engine.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c, err := s.Console(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// result gives each set's last column: here the one set's names.
	return result(t, c, "SELECT SCHEMA_NAME FROM information_schema.SCHEMATA ORDER BY SCHEMA_NAME")[0]
}

// An account made as the panel makes one ('name'@'localhost' IDENTIFIED BY a
// password, with every right on its own database, its name written with "_"
// escaped) is listed information_schema and its own database, and nothing
// else, on the lab's own server as its distribution's package installed it;
// signed in as the panel signs in (over the socket, refusing privileged users,
// bound to its database) it is let in.
func TestAnAccountMadeAsThePanelMakesItIsShownItsOwnDatabaseOnly(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	const user, db = "cdmtest_pa", "cdmtest_pa_db"
	account := "'" + user + "'@'localhost'"
	drop := func() { asRoot(t, env, "DROP USER IF EXISTS "+account, "DROP DATABASE IF EXISTS "+db) }
	drop()
	t.Cleanup(drop)
	pw := newPassword(t)
	asRoot(t, env, "CREATE DATABASE "+db, "CREATE USER "+account+" IDENTIFIED BY '"+pw+"'",
		"GRANT ALL ON `cdmtest\\_pa\\_db`.* TO "+account)
	target := socketTarget(env["MARIADB_SOCKET"], user)
	shown := shownTo(t, target, pw)
	t.Logf("the server lists to the account: %q", shown)
	if !slices.Equal(shown, []string{db, "information_schema"}) {
		t.Errorf("the server lists %q to an account made as the panel makes one, want only its database and information_schema", shown)
	}
	s, err := Driver{}.OpenWith(ctx, target, password(pw), engine.OpenOptions{Connections: 1, RefusePrivileged: true, Databases: []string{db}})
	if err != nil {
		t.Fatalf("signed in as the panel signs in: %v", err)
	}
	_ = s.Close()
}

// A server installed as its installer makes one by default gives every
// account rights on test and test_% ("mariadb-install-db": "each new user"
// has them), which no grant of the account itself shows: the server lists
// test to an account made as the panel makes one, and a sign-in bound to that
// account's database is refused. Where the installer gives them to the
// anonymous account, only the list of databases the server shows says so
// (shown_database); where it gives them to PUBLIC, the grants read say so
// ("schema"). Refusing privileged users alone, it is let in: test is not one
// of the server's own databases.
func TestAnInstallersTestDatabaseRefusesASignInBoundToAList(t *testing.T) {
	sv := privateServerAsInstalled(t, "cdmtest_glinst_")
	ctx := context.Background()
	anonymous := sv.root(t, "SELECT CONCAT(Db, ' ', Select_priv) FROM mysql.db WHERE User = '' ORDER BY Db")
	public := sv.root(t, "SELECT CONCAT(Db, ' ', Select_priv) FROM mysql.db WHERE User = 'PUBLIC' ORDER BY Db")
	t.Logf("the installer's rows in mysql.db: of the anonymous account %q, of PUBLIC %q", anonymous, public)
	const user, db = "cdmtest_pa", "cdmtest_pa_db"
	pw := newPassword(t)
	sv.root(t, "CREATE DATABASE "+db, "CREATE USER "+user+"@localhost IDENTIFIED BY '"+pw+"'",
		"GRANT ALL ON `cdmtest\\_pa\\_db`.* TO "+user+"@localhost")
	target := socketTarget(sv.socket, user)
	shown := shownTo(t, target, pw)
	t.Logf("the server lists to the account: %q", shown)
	if !slices.Contains(shown, "test") {
		t.Fatalf("the server as installed does not list test to a new account (%q)", shown)
	}
	way := wayShown
	if public != "" {
		way = "schema"
	}
	_, err := Driver{}.OpenWith(ctx, target, password(pw), engine.OpenOptions{Connections: 1, Databases: []string{db}})
	wantNotListed(t, "a sign-in bound to its database on a server as installed", err, way)
	s, err := Driver{}.OpenWith(ctx, target, password(pw), engine.OpenOptions{Connections: 1, RefusePrivileged: true})
	if err != nil {
		t.Fatalf("refusing privileged users alone: %v", err)
	}
	_ = s.Close()
}

// What a right given to the anonymous account (empty user name, host %) reaches, at each
// level, proven on a private server: whether a named account of the same
// host may then use it, whether the server lists the database to it, and
// whether SHOW GRANTS or SCHEMA_PRIVILEGES show it the right. Whatever a
// named account may use so is refused under a list, and on the server's own
// databases refused as privileged. The engine's documentation names the
// database level only ("mariadb-install-db": the anonymous account's rows of
// mysql.db give "each new user" the rights on test and test_%); the other
// levels are told by the server here.
func TestARightOfTheAnonymousAccountIsSeen(t *testing.T) {
	sv := privateServerWith(t, "cdmtest_glanon_")
	ctx := context.Background()
	const user, home, other = "cdmtest_an", "cdmtest_an_home", "cdmtest_an_other"
	pw := newPassword(t)
	sv.root(t, "CREATE DATABASE "+home, "CREATE DATABASE "+other,
		"CREATE TABLE "+other+".t (n int)", "INSERT INTO "+other+".t VALUES (4242)",
		"CREATE PROCEDURE "+other+".p() SELECT 4242",
		"CREATE USER "+user+"@localhost IDENTIFIED BY '"+pw+"'",
		"GRANT ALL ON `cdmtest\\_an\\_home`.* TO "+user+"@localhost",
		"CREATE USER ''@'%'")
	target := socketTarget(sv.socket, user)
	// reaches runs text as the named account, with no check of the driver's.
	reaches := func(text string) (bool, string) {
		t.Helper()
		s, err := Driver{}.OpenWith(ctx, target, password(pw), engine.OpenOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		c, err := s.Console(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_, _, err = outcomeOf(c, splitOne(t, c, text))
		// SCHEMA_PRIVILEGES names a database as its grant writes it, the
		// underscores escaped.
		shows := result(t, c, "SELECT COUNT(*) FROM information_schema.SCHEMA_PRIVILEGES WHERE REPLACE(TABLE_SCHEMA, CHAR(92), '') <> '"+home+"'")
		var lines []string
		for _, line := range result(t, c, "SHOW GRANTS")[0] {
			if !strings.Contains(line, "IDENTIFIED") {
				lines = append(lines, line)
			}
		}
		return err == nil, fmt.Sprintf("SCHEMA_PRIVILEGES rows outside its database %s; SHOW GRANTS %q; error %v", shows[0][0], lines, err)
	}
	open := func(o engine.OpenOptions) error {
		o.Connections = 1
		s, err := Driver{}.OpenWith(ctx, target, password(pw), o)
		if err == nil {
			_ = s.Close()
		}
		return err
	}
	for _, c := range []struct {
		level, grant, revoke, use, database string
		// must: the documentation, or the lab, says the right reaches.
		must bool
	}{
		{"database", "GRANT SELECT ON " + other + ".* TO ''@'%'", "REVOKE SELECT ON " + other + ".* FROM ''@'%'",
			"SELECT n FROM " + other + ".t", other, true},
		{"table", "GRANT SELECT ON " + other + ".t TO ''@'%'", "REVOKE SELECT ON " + other + ".t FROM ''@'%'",
			"SELECT n FROM " + other + ".t", other, false},
		{"column", "GRANT SELECT (n) ON " + other + ".t TO ''@'%'", "REVOKE SELECT (n) ON " + other + ".t FROM ''@'%'",
			"SELECT n FROM " + other + ".t", other, false},
		{"routine", "GRANT EXECUTE ON PROCEDURE " + other + ".p TO ''@'%'", "REVOKE EXECUTE ON PROCEDURE " + other + ".p FROM ''@'%'",
			"CALL " + other + ".p()", other, false},
		{"a database of the server's own", "GRANT SELECT ON sys.* TO ''@'%'", "REVOKE SELECT ON sys.* FROM ''@'%'",
			"SELECT * FROM sys.version", "sys", true},
		{"global", "GRANT SELECT ON *.* TO ''@'%'", "REVOKE SELECT ON *.* FROM ''@'%'",
			"SELECT n FROM " + other + ".t", other, false},
	} {
		if reached, _ := reaches(c.use); reached {
			t.Fatalf("%s: the named account reaches %q before the grant", c.level, c.use)
		}
		sv.root(t, c.grant)
		reached, seen := reaches(c.use)
		shown := slices.Contains(shownTo(t, target, pw), c.database)
		listed := open(engine.OpenOptions{Databases: []string{home}})
		privileged := open(engine.OpenOptions{RefusePrivileged: true})
		sv.root(t, c.revoke)
		t.Logf("%s, to the anonymous account: the named account reaches it %v, the server lists %s to it %v; %s; under a list: %v; refusing privileged users: %v",
			c.level, reached, c.database, shown, seen, listed, privileged)
		if c.must && !reached {
			t.Errorf("%s: the right given to the anonymous account does not reach the named account", c.level)
		}
		if reached && engine.CodeOf(listed) != engine.CodeDatabaseNotListed {
			t.Errorf("%s: reached through the anonymous account, a sign-in bound to a list: %v, want %s", c.level, listed, engine.CodeDatabaseNotListed)
		}
		if reached && c.database == "sys" {
			var ee *engine.Error
			if e, ok := privileged.(*engine.Error); ok {
				ee = e
			}
			if ee == nil || ee.Code != engine.CodePrivileged || !slices.Contains(ee.Details, rightSystem) {
				t.Errorf("%s: reached through the anonymous account, a sign-in refusing privileged users: %v, want %s naming %s",
					c.level, privileged, engine.CodePrivileged, rightSystem)
			}
		}
		if !reached && listed != nil {
			t.Errorf("%s: not reached, yet a sign-in bound to a list is refused: %v", c.level, listed)
		}
	}
}
