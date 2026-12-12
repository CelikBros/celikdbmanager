package mariadb

import (
	"slices"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// A database-level grant's pattern names one database only when it holds no
// unescaped wildcard; "\" takes the next character as itself.
func TestAGrantsPatternNamesOneDatabaseOrNone(t *testing.T) {
	for _, c := range []struct {
		pattern, name string
		one           bool
	}{
		{`shop`, "shop", true},
		{`shop\_1`, "shop_1", true},
		{`shop_1`, "", false},
		{`shop\%`, "shop%", true},
		{`shop%`, "", false},
		{`%`, "", false},
		{``, "", false},
		{`a\b`, "ab", true},
		{`a\\b`, `a\b`, true},
		{`a\\_b`, "", false},
		{`a\\\_b`, `a\_b`, true},
		{`shop\`, "", false},
		{`\`, "", false},
		{`müşteri\_bir`, "müşteri_bir", true},
	} {
		name, one := grantPattern(c.pattern)
		if name != c.name || one != c.one {
			t.Fatalf("%q: %q %v, want %q %v", c.pattern, name, one, c.name, c.one)
		}
	}
}

// What the account's grants say decides both refusals: privileged under
// RefusePrivileged, and outside the list under a list, with the way named.
func TestTheGrantsDecideBothRefusals(t *testing.T) {
	listed := engine.NewListed([]string{"shop_1", "shop_2"})
	for _, c := range []struct {
		name       string
		g          grants
		privileged []string
		outside    string
	}{
		{"nothing", grants{}, nil, ""},
		{"the listed databases", grants{named: []grant{{"schema", `shop\_1`, false}, {"schema", `shop\_2`, false},
			{"table", "shop_1", false}, {"column", "shop_2", false}, {"routine", "shop_1", false}}}, nil, ""},
		{"a pattern", grants{named: []grant{{"schema", "shop_1", false}}}, nil, "schema"},
		{"a pattern of all", grants{named: []grant{{"schema", "%", true}}}, []string{rightSystem}, "schema"},
		{"another database", grants{named: []grant{{"schema", "shop_3", false}}}, nil, "schema"},
		{"a name that differs in case", grants{named: []grant{{"schema", "SHOP\\_1", false}}}, nil, "schema"},
		{"a table outside", grants{named: []grant{{"table", "shop_3", false}}}, nil, "table"},
		{"a table named as a pattern", grants{named: []grant{{"table", `shop\_1`, false}}}, nil, "table"},
		{"a column outside", grants{named: []grant{{"column", "shop_3", false}}}, nil, "column"},
		{"a routine outside", grants{named: []grant{{"routine", "shop_3", false}}}, nil, "routine"},
		{"a system routine", grants{named: []grant{{"routine", "sys", true}}}, []string{rightSystem}, "routine"},
		{"a line unread", grants{unread: "GRANT EXECUTE ON PROCEDURE x"}, []string{rightSystem}, "unread"},
		{"a global right", grants{global: true}, []string{rightGlobal}, "global"},
		{"a role", grants{role: true}, []string{rightRole}, "role"},
		{"a proxy", grants{proxy: true}, []string{rightProxy}, "proxy"},
		{"other accounts", grants{other: true}, []string{rightSystem}, "other"},
		// What the server lists to the account, whatever grant shows it.
		{"the listed databases shown", grants{shown: []grant{{"shown", "shop_1", false}, {"shown", "shop_2", false}}}, nil, ""},
		{"another database shown", grants{shown: []grant{{"shown", "shop_3", false}}}, nil, wayShown},
		{"a system database shown", grants{shown: []grant{{"shown", "sys", true}}}, []string{rightSystem}, wayShown},
		{"a grant outside before what is shown", grants{named: []grant{{"schema", "shop_3", false}},
			shown: []grant{{"shown", "shop_3", false}}}, nil, "schema"},
		{"a global right that shows everything", grants{global: true, shown: []grant{{"shown", "mysql", true}}},
			[]string{rightGlobal, rightSystem}, "global"},
	} {
		err := c.g.privileged()
		if c.privileged == nil {
			if err != nil {
				t.Fatalf("%s: privileged: %v", c.name, err)
			}
		} else if ee, ok := err.(*engine.Error); !ok || ee.Code != engine.CodePrivileged || !slices.Equal(ee.Details, c.privileged) {
			t.Fatalf("%s: privileged: %v", c.name, err)
		}
		err = c.g.outsideTheList(listed)
		if c.outside == "" {
			if err != nil {
				t.Fatalf("%s: outside: %v", c.name, err)
			}
			continue
		}
		ee, ok := err.(*engine.Error)
		if !ok || ee.Code != engine.CodeDatabaseNotListed || !slices.Equal(ee.Details, []string{c.outside}) {
			t.Fatalf("%s: outside: %v", c.name, err)
		}
	}
}

// The refusal names the grant's schema as the server wrote it, its bytes
// beyond printable ASCII escaped and its length bounded.
func TestTheRefusalNamesTheGrantsSchema(t *testing.T) {
	g := grants{named: []grant{{"schema", "shop_ü‮\x1b[2J" + string(make([]byte, 300)), false}}}
	err := g.outsideTheList(engine.NewListed([]string{"shop"}))
	ee, ok := err.(*engine.Error)
	if !ok {
		t.Fatal(err)
	}
	if len(ee.Message) > 1200 {
		t.Fatalf("the message is %d bytes", len(ee.Message))
	}
	for _, r := range ee.Message {
		if r < 0x20 || r > 0x7e {
			t.Fatalf("the message holds %q: %s", r, ee.Message)
		}
	}
}

// Each line of SHOW GRANTS is read for what it grants and the database it
// names; a line that cannot be read is said so.
func TestALineOfShowGrantsIsRead(t *testing.T) {
	for _, c := range []struct {
		line          string
		level, schema string
		ok            bool
	}{
		{"GRANT USAGE ON *.* TO `x`@`%` IDENTIFIED BY PASSWORD '*0'", "usage", "", true},
		{"GRANT USAGE ON *.* TO `x`@`%` WITH GRANT OPTION", "global", "", true},
		{"GRANT PROCESS ON *.* TO `x`@`%`", "global", "", true},
		{"GRANT RELOAD, SELECT ON *.* TO 'x'@'%'", "global", "", true},
		{"GRANT ALL PRIVILEGES ON `shop\\_1`.* TO `x`@`%`", "schema", `shop\_1`, true},
		{"GRANT SELECT ON `shop_1`.* TO PUBLIC", "schema", "shop_1", true},
		{"GRANT SELECT ON `a``b`.* TO PUBLIC", "schema", "a`b", true},
		{"GRANT SELECT ON \"a\"\"b\".* TO \"x\"@\"%\"", "schema", `a"b`, true},
		{"GRANT SELECT ON shop.* TO x@%", "schema", "shop", true},
		{"GRANT SELECT ON `shop`.`t` TO `x`@`%`", "table", "shop", true},
		{"GRANT SELECT ON `shop`.`a.b` TO PUBLIC", "table", "shop", true},
		{"GRANT SELECT (`n`), INSERT (`n`, `m`) ON `shop`.`t` TO `x`@`%`", "column", "shop", true},
		{"GRANT SELECT (`a ON FUNCTION b`) ON `other`.`t` TO 'x'@'%'", "column", "other", true},
		{"GRANT SELECT (`a ON `` *.* TO `) ON `other`.`t` TO 'x'@'%'", "column", "other", true},
		{"GRANT EXECUTE ON PROCEDURE `mysql`.`AddGeometryColumn` TO 'x'@'%'", "routine", "mysql", true},
		{"GRANT EXECUTE ON FUNCTION `sys`.`format_bytes` TO 'x'@'%'", "routine", "sys", true},
		{"GRANT EXECUTE ON PACKAGE BODY `performance_schema`.`p` TO 'x'@'%'", "routine", "performance_schema", true},
		{"GRANT EXECUTE, ALTER ROUTINE ON PACKAGE `shop`.`p` TO PUBLIC", "routine", "shop", true},
		{"GRANT EXECUTE ON PROCEDURE shop.p TO x@%", "routine", "shop", true},
		{"GRANT PROXY ON 'y'@'%' TO 'x'@'%'", "proxy", "", true},
		{"GRANT `r` TO `x`@`%`", "role", "", true},
		{"GRANT `r`@`%` TO `x`@`%`", "role", "", true},
		{"SET DEFAULT ROLE `r` FOR `x`@`%`", "", "", true},
		{"REVOKE SELECT ON `mysql`.* FROM `x`@`%`", "", "", true},
		{"GRANT EXECUTE ON PROCEDURE `shop` TO 'x'@'%'", "", "", false},
		{"GRANT EXECUTE ON PROCEDURE `shop`.* TO 'x'@'%'", "", "", false},
		{"GRANT SELECT ON ``.* TO 'x'@'%'", "", "", false},
		{"GRANT SELECT ON `shop", "", "", false},
		{"GRANT SELECT ON 'shop'.* TO x@%", "", "", false},
		{"GRANT SELECT ON `shop`.*", "", "", false},
		{"GRANT SELECT ON `shop`.* TO ", "", "", false},
		{"GRANT SELECT ON * TO x", "", "", false},
		{"GRANT EXECUTE ON FUNCTION *.* TO x", "", "", false},
		{"GRANT ", "", "", false},
		{"something else", "", "", false},
	} {
		l, ok := grantLine(c.line)
		if l.level != c.level || l.schema != c.schema || ok != c.ok {
			t.Fatalf("%q: %+v %v", c.line, l, ok)
		}
	}
}

// A database-level pattern counts as a right on the server's own databases
// when it matches one of them, as the server's LIKE matches.
func TestAPatternThatMatchesAServerDatabaseIsSeen(t *testing.T) {
	for pattern, want := range map[string]bool{
		"mysql": true, "MySQL": true, "%": true, "s_s": true, "%schema": true, "my%": true, "sy_": true,
		`my\sql`: true, `s\_s`: false, `mysql\%`: false, "mysql_": false, "shop": false, "": false, `perf%\_schema`: true,
	} {
		if got := systemPattern(pattern); got != want {
			t.Fatalf("%q: %v", pattern, got)
		}
	}
}
