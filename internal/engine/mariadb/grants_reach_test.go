package mariadb

import (
	"context"
	"database/sql/driver"
	"io"
	"slices"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// grantsOfLines is what the one reader of an account's grants (grantsOf) makes
// of lines of SHOW GRANTS alone, read as it reads them (grants.add).
func grantsOfLines(lines ...string) grants {
	var g grants
	for _, l := range lines {
		g.add(l)
	}
	return g
}

// signInWords are the ways a sign-in that refuses a privileged user names for
// g (grants.privileged), nil for none.
func signInWords(t *testing.T, g grants) []string {
	t.Helper()
	err := g.privileged()
	if err == nil {
		return nil
	}
	ee, ok := err.(*engine.Error)
	if !ok || ee.Code != engine.CodePrivileged {
		t.Fatalf("the refusal: %v", err)
	}
	return ee.Details
}

// A sign-in reads every line of SHOW GRANTS, the account's own and those
// given to PUBLIC, for its ways (grants.privileged): what PUBLIC holds counts
// as the account's own. A right on a database that is not the server's own is
// no way of a sign-in, whoever holds it. The lines have the forms the lab's
// 11.8 answers. The cases are those of the import's own reader of 6 December,
// now read by the one reader; where the two answered differently the case
// says so.
func TestEachLineOfShowGrantsIsReadForTheSignIn(t *testing.T) {
	for _, c := range []struct {
		line string
		want []string
	}{
		{"GRANT PROCESS ON *.* TO PUBLIC", []string{rightGlobal}},
		{"GRANT USAGE, RELOAD ON *.* TO PUBLIC", []string{rightGlobal}},
		{"GRANT USAGE ON *.* TO PUBLIC WITH GRANT OPTION", []string{rightGlobal}},
		{"GRANT SELECT ON `sys`.* TO PUBLIC", []string{rightSystem}},
		{"GRANT SELECT ON `mysql`.`user` TO PUBLIC", []string{rightSystem}},
		{"GRANT SELECT (`Host`) ON `mysql`.`db` TO PUBLIC", []string{rightSystem}},
		{"GRANT EXECUTE ON FUNCTION `sys`.`format_bytes` TO PUBLIC", []string{rightSystem}},
		{`GRANT SELECT ON ` + "`PERFORMANCE\\_SCHEMA`" + `.* TO PUBLIC`, []string{rightSystem}},
		{"GRANT SELECT ON `%`.* TO PUBLIC", []string{rightSystem}},
		{"GRANT SELECT ON `s_s`.* TO PUBLIC", []string{rightSystem}},
		{"GRANT SELECT ON `my%`.* TO PUBLIC", []string{rightSystem}},
		{"GRANT SELECT ON `sys`.`x` TO PUBLIC", []string{rightSystem}},
		{"GRANT `cdmtest_role` TO PUBLIC", []string{rightRole}},
		{"GRANT PROXY ON 'cdmtest_budget'@'%' TO PUBLIC", []string{rightProxy}},
		// The account's own lines are read the same way.
		{"GRANT PROCESS ON *.* TO `u`@`%`", []string{rightGlobal}},
		{"GRANT SELECT ON `mysql`.* TO `u`@`%`", []string{rightSystem}},
		{"GRANT `r` TO `u`@`%` WITH ADMIN OPTION", []string{rightRole}},
		// No way of a sign-in: USAGE alone, the user's own database and other
		// databases, patterns that match none of the server's own, the right
		// to grant below *.*, lines of no grant.
		{"GRANT USAGE ON *.* TO `u`@`%` IDENTIFIED BY PASSWORD '*0123456789ABCDEF'", nil},
		{"GRANT SELECT ON `cdmtest\\_budget`.* TO PUBLIC", nil},
		{"GRANT ALL PRIVILEGES ON `cdmtest\\_budget`.* TO `u`@`%` WITH GRANT OPTION", nil},
		{"GRANT SELECT ON `victim`.`t` TO PUBLIC", nil},
		{"GRANT SELECT ON `my\\_ql`.* TO PUBLIC", nil},
		{"GRANT SELECT ON `sy`.* TO PUBLIC", nil},
		{"GRANT SELECT ON `sys_`.* TO PUBLIC", nil},
		{"SET DEFAULT ROLE `r` FOR `u`@`%`", nil},
		// A line that cannot be read counts (the one reader names it a right
		// on the server's own databases; the import's reader of 6 December
		// named both a global right).
		{"GRANT SELECT ON `cdmtest\\_budget` TO PUBLIC", []string{rightSystem}},
		{"GRANT", []string{rightSystem}},
		// An empty line, which the server does not write, counts nothing:
		// the one reader keeps the first line it cannot read as its text, and
		// an empty text there means none (grants.unread).
		{"", nil},
	} {
		if got := signInWords(t, grantsOfLines(c.line)); !slices.Equal(got, c.want) {
			t.Errorf("%q: the sign-in names %v, want %v", c.line, got, c.want)
		}
	}
	for _, c := range []struct {
		pattern, name string
		ok            bool
	}{
		{"mysql", "mysql", true}, {"MySQL", "mysql", true}, {"m_sql", "mysql", true}, {`m\_sql`, "mysql", false},
		{"%", "sys", true}, {"%s", "sys", true}, {"s%s", "sys", true}, {"sy", "sys", false}, {"sys%", "sys", true},
		{"sys_", "sys", false}, {`performance\_schema`, "performance_schema", true}, {"p%a", "performance_schema", true},
		{`\%`, "%", true}, {`\%`, "sys", false},
	} {
		if got := likeMatches(c.pattern, c.name); got != c.ok {
			t.Errorf("%q matches %q: %v", c.pattern, c.name, got)
		}
	}
}

// The import takes a user whose lines of SHOW GRANTS give nothing beyond the
// database: USAGE on *.*, rights on the database or on its objects, without
// the right to grant (importReach). The lines here have the forms the lab's
// 11.8 answers, and the cases are those of the import's own reader of 6
// December, now read by the one reader; where the two answered differently
// the case says so.
func TestOnlyTheDatabasesOwnGrantsAreTaken(t *testing.T) {
	const db = "cdmtest_in"
	for _, c := range []struct {
		line string
		ok   bool
	}{
		{"GRANT USAGE ON *.* TO `u`@`%` IDENTIFIED BY PASSWORD '*0123456789ABCDEF'", true},
		{"GRANT USAGE ON *.* TO `u`@`localhost` IDENTIFIED VIA ed25519 USING 'x GRANT OPTION'", true},
		{"GRANT ALL PRIVILEGES ON `cdmtest\\_in`.* TO `u`@`%`", true},
		{"GRANT SELECT (`a`), INSERT ON `cdmtest_in`.`t` TO `u`@`%`", true},
		{"GRANT EXECUTE, ALTER ROUTINE ON PROCEDURE `cdmtest_in`.`p` TO `u`@`%`", true},
		{"GRANT EXECUTE ON FUNCTION `cdmtest_in`.`f` TO `u`@`%`", true},
		{"GRANT EXECUTE ON PACKAGE BODY `cdmtest_in`.`k` TO `u`@`%`", true},
		// The import's reader of 6 December took these two; the one reader
		// cannot read them (the server writes no TABLE there, and writes
		// GRANT in capitals), and a line it cannot read refuses.
		{"GRANT SELECT ON TABLE `cdmtest_in`.`t` TO PUBLIC", false},
		{"grant select on `cdmtest\\_in`.* to `u`@`%`", false},
		// An escape of a plain letter is the letter, as the server matches
		// it; the import's reader of 6 December took only the name escaped
		// exactly so (likeEscaped) and refused this one.
		{"GRANT ALL PRIVILEGES ON `cdmtest\\_\\in`.* TO `u`@`%`", true},

		// A global right, alone or beside USAGE's place.
		{"GRANT PROCESS ON *.* TO `u`@`%`", false},
		{"GRANT FILE ON *.* TO `u`@`%` IDENTIFIED BY PASSWORD '*0'", false},
		{"GRANT SELECT ON *.* TO `u`@`%`", false},
		{"GRANT USAGE, SELECT ON *.* TO `u`@`%`", false},
		{"GRANT USAGE ON *.* TO `u`@`%` WITH GRANT OPTION", false},
		// A right on another database, a table or a routine of one, a pattern.
		{"GRANT ALL PRIVILEGES ON `victim`.* TO `u`@`%`", false},
		{"GRANT SELECT ON `victim`.`t` TO `u`@`%`", false},
		{"GRANT SELECT (`a`) ON `victim`.`t` TO `u`@`%`", false},
		{"GRANT EXECUTE ON PROCEDURE `victim`.`p` TO `u`@`%`", false},
		{"GRANT ALL PRIVILEGES ON `cdmtest%`.* TO `u`@`%`", false},
		{"GRANT ALL PRIVILEGES ON `cdmtest_i_`.* TO `u`@`%`", false},
		// The database's name read as a pattern, and a table of a database
		// whose name is the pattern's text.
		{"GRANT ALL PRIVILEGES ON `cdmtest_in`.* TO `u`@`%`", false},
		{"GRANT SELECT ON `cdmtest\\_in`.`t` TO `u`@`%`", false},
		{"GRANT ALL PRIVILEGES ON `mysql`.* TO `u`@`%`", false},
		// Rights every account holds.
		{"GRANT PROCESS ON *.* TO PUBLIC", false},
		{"GRANT SELECT ON `victim`.`v` TO PUBLIC", false},
		{"GRANT SELECT ON `victim`.* TO PUBLIC", false},
		// A role, PROXY, the right to grant.
		{"GRANT `r` TO `u`@`%`", false},
		{"GRANT `r` TO `u`@`%` WITH ADMIN OPTION", false},
		{"GRANT PROXY ON ''@'%' TO 'u'@'%'", false},
		{"GRANT PROXY ON `cdmtest\\_in`.* TO `u`@`%`", false},
		{"GRANT ALL PRIVILEGES ON `cdmtest\\_in`.* TO `u`@`%` WITH GRANT OPTION", false},
		{"GRANT SELECT ON `cdmtest\\_in`.* TO `u`@`%` WITH MAX_QUERIES_PER_HOUR 1 GRANT OPTION", false},
		{"GRANT SELECT ON `cdmtest\\_in`.`t` TO `u`@`%` WITH GRANT OPTION", false},
		{"GRANT EXECUTE ON PROCEDURE `cdmtest_in`.`p` TO PUBLIC WITH GRANT OPTION", false},
		// Lines of other forms. SET DEFAULT ROLE grants nothing: the one
		// reader takes it (the role it names is granted on a line of its own,
		// which refuses); the import's reader of 6 December refused it.
		{"SET DEFAULT ROLE `r` FOR `u`@`%`", true},
		// An empty line, which the server does not write, counts nothing
		// (grants.unread); the import's reader of 6 December refused it.
		{"", true},
		{"GRANT", false},
		{"GRANT ON `cdmtest\\_in`.* TO `u`", false},
		{"GRANT SELECT ON `cdmtest\\_in` TO `u`", false},
		{"GRANT SELECT ON `cdmtest\\_in`.*", false},
		{"`GRANT` SELECT ON `cdmtest\\_in`.* TO `u`", false},
		{"GRANT SELECT ON cdmtest_in.* TO `u`", false},
		{"GRANT SELECT ON *.`t` TO `u`", false},
		{"GRANT `r` TO `u`@`%` ON `cdmtest\\_in`.*", false},
	} {
		if got := importReach(grantsOfLines(c.line), db); (len(got) == 0) != c.ok {
			t.Errorf("%q: the import's check names %v, want taken %v", c.line, got, c.ok)
		}
	}
	// What the server's tables of rights and its list of databases show,
	// beside SHOW GRANTS (grantsQuery): another database listed to the
	// account, the grants of other accounts, a grant on another database.
	own := grant{level: "schema", schema: `cdmtest\_in`}
	for name, g := range map[string]grants{
		"another database the server lists": {named: []grant{own}, shown: []grant{{level: "shown", schema: "victim"}}},
		"the grants of other accounts":      {named: []grant{own}, other: true},
		"a grant on another database":       {named: []grant{own, {level: "table", schema: "victim"}}},
	} {
		if got := importReach(g, db); !slices.Equal(got, []string{rightBeyond}) && !slices.Equal(got, []string{rightSystem, rightBeyond}) {
			t.Errorf("%s: the import's check names %v", name, got)
		}
	}
	if got := importReach(grants{named: []grant{own}, shown: []grant{{level: "shown", schema: db}}}, db); got != nil {
		t.Errorf("the database's own grant and listing: %v", got)
	}
}

// The one reader cuts a line as the server writes its names and strings: a
// quote doubled inside a name, a string with an escaped quote after the
// grantee; the right to grant is read outside the quoted names and strings
// only.
func TestGrantLinesAreCutAsTheServerWritesThem(t *testing.T) {
	l, ok := grantLine("GRANT SELECT ON `a``b`.* TO 'it''s'@'h\\'x' -- (")
	if !ok || l.level != "schema" || l.schema != "a`b" || l.option {
		t.Fatalf("%+v %v", l, ok)
	}
	for line, option := range map[string]bool{
		"GRANT SELECT ON `d`.* TO `u`@`%` WITH GRANT OPTION":                              true,
		"GRANT SELECT ON `d`.* TO `u`@`%` WITH MAX_QUERIES_PER_HOUR 1 GRANT OPTION":       true,
		"GRANT SELECT ON `d`.* TO `u WITH GRANT OPTION`@`%`":                              false,
		"GRANT USAGE ON *.* TO `u`@`%` IDENTIFIED VIA ed25519 USING ' WITH GRANT OPTION'": false,
		"GRANT SELECT ON `d`.`t` TO PUBLIC WITH GRANT OPTION":                             true,
	} {
		if l, ok := grantLine(line); !ok || l.option != option {
			t.Errorf("%q: %+v %v, want the right to grant %v", line, l, ok, option)
		}
	}
}

// recorder is a connection that answers every statement with no rows, and
// keeps the statements asked.
type recorder struct{ asked []string }

func (r *recorder) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	r.asked = append(r.asked, query)
	n := 3
	if query == "SHOW GRANTS" {
		n = 1
	}
	return noRows(n), nil
}

// noRows are rows of n columns, none of them.
type noRows int

func (r noRows) Columns() []string       { return make([]string, r) }
func (noRows) Close() error              { return nil }
func (noRows) Next([]driver.Value) error { return io.EOF }

// The check of the grants asks the server two statements, in this order and
// nothing else: grantsQuery and SHOW GRANTS (each is time within the panel's
// registration deadline, on every new connection of a sign-in). The import
// asks the same two, through the same reader (grantsOn): it adds none of its
// own.
func TestASignInAsksTheServerTwoStatements(t *testing.T) {
	var r recorder
	g, err := grantsOf(context.Background(), &r)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.asked, []string{grantsQuery, "SHOW GRANTS"}) {
		t.Fatalf("the check asks %q", r.asked)
	}
	if got := importReach(g, "d"); got != nil {
		t.Fatalf("an account with no grant: %v", got)
	}
}
