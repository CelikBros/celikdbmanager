package mariadb

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// likeEscaped writes a database name as a pattern of GRANT that matches it
// alone: "_" and "%" are wildcards there, "\" their escape ("GRANT": "the _
// and % wildcards are permitted when specifying database names").
func likeEscaped(name string) string {
	return strings.NewReplacer(`\`, `\\`, `_`, `\_`, `%`, `\%`).Replace(name)
}

// everyoneServer is a private server (privateServerWith) holding an account
// with every right on a database of its own and nothing else, as the panel
// makes a customer's: a right given to
// every account (PUBLIC, or the anonymous account) reaches every account of a
// server, so the tests that give one run on a server of their own and never on
// the lab's.
type everyoneServer struct {
	sv              server
	user, pw, home  string
	other, role     string
	login           conformance.Login
	before          string
	publicAtTheTime func(t *testing.T) string
}

func newEveryoneServer(t *testing.T, prefix string) everyoneServer {
	t.Helper()
	sv := privateServerWith(t, prefix)
	e := everyoneServer{sv: sv, user: prefix + "u", pw: newPassword(t), home: prefix + "home", other: prefix + "other", role: prefix + "role"}
	sv.root(t, "CREATE DATABASE "+e.home, "CREATE DATABASE "+e.other,
		"CREATE TABLE "+e.home+".t (a int)", "CREATE TABLE "+e.other+".t (a int)", "CREATE PROCEDURE "+e.other+".p() SELECT 1",
		"CREATE USER "+e.user+"@localhost IDENTIFIED BY '"+e.pw+"'",
		"GRANT ALL ON `"+likeEscaped(e.home)+"`.* TO "+e.user+"@localhost",
		"CREATE ROLE "+e.role)
	e.login = conformance.Login{Target: socketTarget(sv.socket, e.user), Secrets: password(e.pw)}
	e.publicAtTheTime = func(t *testing.T) string {
		t.Helper()
		return sv.root(t, "SHOW GRANTS FOR PUBLIC") + "|" + sv.root(t, "SELECT COUNT(*) FROM mysql.user WHERE User = ''")
	}
	e.before = e.publicAtTheTime(t)
	return e
}

// give gives a right with grant and takes it back with revoke, checking that
// the server's rights of every account are as they were before.
func (e everyoneServer) give(name, grant, revoke string) func(t *testing.T) func() {
	return func(t *testing.T) func() {
		t.Helper()
		e.sv.root(t, strings.Split(grant, "; ")...)
		done := false
		back := func() {
			if done {
				return
			}
			done = true
			e.sv.root(t, strings.Split(revoke, "; ")...)
			if after := e.publicAtTheTime(t); after != e.before {
				t.Errorf("%s: the rights of every account are %q after, %q before", name, after, e.before)
			}
		}
		t.Cleanup(back)
		return back
	}
}

// Rights given to every user (PUBLIC, "GRANT", MariaDB 10.11 and later), one
// at a time: a server-wide right, a right on a database of the server's own,
// on a routine of one, and a role refuse a sign-in of the panel way; a right
// on the user's own listed database does not, as the user's own does not.
// Last, a right on a database of the server's own given to the anonymous
// account, which reaches every account as well (conformance.EveryoneCounts).
func TestARightGivenToEveryUserCountsAsTheUsersOwn(t *testing.T) {
	e := newEveryoneServer(t, "cdmtest_ev_")
	var grants []conformance.EveryoneGrant
	for _, c := range []struct {
		name, grant, revoke string
		details             []string
	}{
		{"a server-wide right given to every user", "GRANT PROCESS ON *.* TO PUBLIC", "REVOKE PROCESS ON *.* FROM PUBLIC", []string{rightGlobal}},
		{"a right on a database of the server's own given to every user", "GRANT SELECT ON sys.* TO PUBLIC", "REVOKE SELECT ON sys.* FROM PUBLIC",
			[]string{rightSystem}},
		{"a right on a routine of the server's own given to every user", "GRANT EXECUTE ON FUNCTION sys.format_bytes TO PUBLIC",
			"REVOKE EXECUTE ON FUNCTION sys.format_bytes FROM PUBLIC", []string{rightSystem}},
		{"a role given to every user", "GRANT " + e.role + " TO PUBLIC", "REVOKE " + e.role + " FROM PUBLIC", []string{rightRole}},
		{"a right on the user's own listed database given to every user", "GRANT SELECT ON `" + likeEscaped(e.home) + "`.* TO PUBLIC",
			"REVOKE SELECT ON `" + likeEscaped(e.home) + "`.* FROM PUBLIC", nil},
		{"a right on a database of the server's own given to the anonymous account", "CREATE USER ''@'%' ACCOUNT LOCK; GRANT SELECT ON sys.* TO ''@'%'",
			"DROP USER ''@'%'", []string{rightSystem}},
	} {
		grants = append(grants, conformance.EveryoneGrant{Name: c.name, Details: c.details, Grant: e.give(c.name, c.grant, c.revoke)})
	}
	conformance.EveryoneCounts(t, Driver{}, e.login, engine.Path{e.home}, grants)
}

// An import runs only as an account whose rights are the database's own: each
// right given to every user beyond the database, and a right given to the
// anonymous account, refuses it as privileged, and taking it back lets it be
// planned again; a right given to every user on the database itself, beside
// the account's own on its objects, is taken (importReach). Moved here from
// the drivers' lab test of the import's rights, as no right is given to every
// account of the lab's own server.
func TestAMariadbImportCountsTheRightsOfEveryUser(t *testing.T) {
	e := newEveryoneServer(t, "cdmtest_evi_")
	ctx := context.Background()
	s, err := Driver{}.Open(ctx, e.login.Target, e.login.Secrets)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	tr := s.(engine.Transfers)
	plan := func() error {
		_, err := tr.Import(ctx, engine.ImportRequest{Database: engine.Path{e.home}, Nonce: "Key" + strings.Repeat("9", 8), TimeLimit: time.Minute})
		return err
	}
	if err := plan(); err != nil {
		t.Fatalf("an account with every right on its database alone is refused: %v", err)
	}
	for _, c := range []struct{ what, give, take string }{
		{"a global right given to every user", "GRANT PROCESS ON *.* TO PUBLIC", "REVOKE PROCESS ON *.* FROM PUBLIC"},
		{"a right on another database given to every user", "GRANT SELECT ON " + e.other + ".* TO PUBLIC", "REVOKE SELECT ON " + e.other + ".* FROM PUBLIC"},
		{"a right on a table of another database given to every user", "GRANT SELECT ON " + e.other + ".t TO PUBLIC",
			"REVOKE SELECT ON " + e.other + ".t FROM PUBLIC"},
		{"a right on a routine of another database given to every user", "GRANT EXECUTE ON PROCEDURE " + e.other + ".p TO PUBLIC",
			"REVOKE EXECUTE ON PROCEDURE " + e.other + ".p FROM PUBLIC"},
		{"a role given to every user", "GRANT " + e.role + " TO PUBLIC", "REVOKE " + e.role + " FROM PUBLIC"},
		// A right on a database given to the anonymous account reaches every
		// account, and neither SHOW GRANTS nor the tables of rights show it;
		// the server lists the database to the account (grantsQuery, "shown").
		{"a right on another database given to the anonymous account", "CREATE USER ''@'%' ACCOUNT LOCK; GRANT SELECT ON " + e.other + ".* TO ''@'%'",
			"DROP USER ''@'%'"},
		{"a right on the server's own database given to the anonymous account", "CREATE USER ''@'%' ACCOUNT LOCK; GRANT SELECT ON sys.* TO ''@'%'",
			"DROP USER ''@'%'"},
	} {
		back := e.give(c.what, c.give, c.take)(t)
		err := plan()
		back()
		if engine.CodeOf(err) != engine.CodePrivileged {
			t.Errorf("%s: the import is not refused as privileged: %v", c.what, err)
		}
		if err := plan(); err != nil {
			t.Errorf("%s taken back: the import is refused: %v", c.what, err)
		}
	}
	// Rights on the database's own objects, and one given to every user on
	// the database itself, are taken.
	back := e.give("the database's own", "GRANT SELECT (a), INSERT ON "+e.home+".t TO "+e.user+"@localhost; GRANT SELECT ON `"+
		likeEscaped(e.home)+"`.* TO PUBLIC", "REVOKE SELECT (a), INSERT ON "+e.home+".t FROM "+e.user+"@localhost; REVOKE SELECT ON `"+
		likeEscaped(e.home)+"`.* FROM PUBLIC")(t)
	err = plan()
	back()
	if err != nil {
		t.Errorf("rights on the database's own objects are refused: %v", err)
	}
}
