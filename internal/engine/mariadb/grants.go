package mariadb

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The account's grants, read on every new connection of a sign-in that
// refuses a privileged user (engine.OpenOptions.RefusePrivileged) or that is
// bound to a list of databases (engine.OpenOptions.Databases), by the
// connector (checked) before the pool hands the connection out. One reading
// serves both: what makes a user privileged (privileged), and whether every
// right of the account names one listed database (outsideTheList).
//
// What the account may reach is what the server's grants let it reach
// ("GRANT", "Privilege Levels"), and a statement a person writes in a console
// is never parsed (listed.go), so a sign-in bound to a list holds only when
// the account's rights name only listed databases: each of its grants at the
// level of a database, a table, a column or a routine names one listed
// database, and it holds no global right, no role and no proxy grant.

// grantsQuery reads the account's grants as the INFORMATION_SCHEMA tables of
// privileges show them ("Information Schema USER_PRIVILEGES Table",
// "SCHEMA_PRIVILEGES", "TABLE_PRIVILEGES", "COLUMN_PRIVILEGES",
// "APPLICABLE_ROLES", MariaDB). They show an account its own grants, and an
// account that may read the mysql database everybody's, PUBLIC's as the
// account PUBLIC with an empty host (seen on the lab's 11.8). The grants to PUBLIC, which hold for
// every account (MariaDB 10.11 and later, "GRANT": "GRANT ... TO PUBLIC grants
// privileges to all users with access to the server"), are not shown to an
// account without that right (seen on the lab's 11.8 and 10.11), and are read
// from SHOW GRANTS (grantsOf); the rows of PUBLIC are asked here as well, in
// case a server shows them. The rows asked are the account's own, whose
// GRANTEE is CURRENT_USER() written 'user'@'host', and PUBLIC's; a row of any
// other grantee means the account reads the accounts' table, a right on the
// server's own database, and an account whose own GRANTEE were written
// otherwise would show its own rows so: either way the account is refused
// rather than let through. One row per kind and schema:
//
//   - global: a global right other than USAGE (USAGE is "no privileges"), or
//     any right held WITH GRANT OPTION globally;
//   - other: a row of another grantee;
//   - role: a role granted to the account;
//   - schema, table, column: the schema a grant names at that level, as the
//     server stores it (for a database-level grant a pattern, grantPattern),
//     and whether it names or matches one of the server's own databases,
//     mysql (the accounts and their rights), performance_schema and sys (for
//     a pattern, by the server's own LIKE);
//   - shown: each database the server lists to the account
//     ("Information Schema SCHEMATA Table": the databases the account has
//     some right in), other than information_schema, which every account
//     sees, and whether it is one of the server's own. This is the backstop
//     behind the reading of the grants: a right that no table of rights and
//     no line of SHOW GRANTS shows the account still makes the server list
//     the database it reaches: a database-level grant to the anonymous
//     account, the account whose user name is empty, reaches every named
//     account of a matching host, and is shown to none of them by SHOW
//     GRANTS or SCHEMA_PRIVILEGES, while the server lists the database to
//     each (TestARightOfTheAnonymousAccountIsSeen).
//
// The schema is sent as bytes (CAST AS BINARY), compared byte for byte as
// listedOnly compares a listed name. At most maxGrantRows rows are read; an
// account with more is refused (grantsOf).
const grantsQuery = `WITH me AS (
  SELECT CONCAT('''', LEFT(CURRENT_USER(), CHAR_LENGTH(CURRENT_USER()) - CHAR_LENGTH(SUBSTRING_INDEX(CURRENT_USER(), '@', -1)) - 1),
                '''@''', SUBSTRING_INDEX(CURRENT_USER(), '@', -1), '''') AS grantee
)
SELECT 'global', CAST('' AS BINARY), 0 FROM DUAL WHERE EXISTS (SELECT 1 FROM information_schema.USER_PRIVILEGES p, me
  WHERE p.GRANTEE IN (me.grantee, 'PUBLIC', '''PUBLIC''') AND (p.PRIVILEGE_TYPE <> 'USAGE' OR p.IS_GRANTABLE = 'YES'))
UNION ALL SELECT 'other', CAST('' AS BINARY), 0 FROM DUAL WHERE EXISTS (SELECT 1 FROM information_schema.USER_PRIVILEGES p, me
  WHERE p.GRANTEE NOT IN (me.grantee, 'PUBLIC', '''PUBLIC'''))
UNION ALL SELECT 'role', CAST('' AS BINARY), 0 FROM DUAL WHERE EXISTS (SELECT 1 FROM information_schema.APPLICABLE_ROLES)
UNION ALL SELECT DISTINCT 'schema', CAST(p.TABLE_SCHEMA AS BINARY),
  'mysql' LIKE p.TABLE_SCHEMA OR 'performance_schema' LIKE p.TABLE_SCHEMA OR 'sys' LIKE p.TABLE_SCHEMA
  FROM information_schema.SCHEMA_PRIVILEGES p, me WHERE p.GRANTEE IN (me.grantee, 'PUBLIC', '''PUBLIC''')
UNION ALL SELECT DISTINCT 'table', CAST(p.TABLE_SCHEMA AS BINARY), p.TABLE_SCHEMA IN ('mysql', 'performance_schema', 'sys')
  FROM information_schema.TABLE_PRIVILEGES p, me WHERE p.GRANTEE IN (me.grantee, 'PUBLIC', '''PUBLIC''')
UNION ALL SELECT DISTINCT 'column', CAST(p.TABLE_SCHEMA AS BINARY), p.TABLE_SCHEMA IN ('mysql', 'performance_schema', 'sys')
  FROM information_schema.COLUMN_PRIVILEGES p, me WHERE p.GRANTEE IN (me.grantee, 'PUBLIC', '''PUBLIC''')
UNION ALL SELECT 'shown', CAST(s.SCHEMA_NAME AS BINARY), s.SCHEMA_NAME IN ('mysql', 'performance_schema', 'sys')
  FROM information_schema.SCHEMATA s WHERE s.SCHEMA_NAME <> 'information_schema'
LIMIT 1001`

// maxGrantRows is the most rows of grantsQuery, and lines of SHOW GRANTS, read.
const maxGrantRows = 1000

// grant is one schema a grant names (grantsQuery, grantLine).
type grant struct {
	// level is "schema", "table", "column" or "routine".
	level string
	// schema is the schema as the server writes it: for "schema" a pattern.
	schema string
	// system: the grant names or matches a server's own database.
	system bool
}

// grants is what grantsOf read.
type grants struct {
	global, other, role, proxy bool
	// unread is a line of SHOW GRANTS that could not be read (grantLine),
	// "" when there is none.
	unread string
	named  []grant
	// shown are the databases the server lists to the account (level
	// "shown"), information_schema not among them.
	shown []grant
	// option: a line of SHOW GRANTS gives a right WITH GRANT OPTION, at any
	// level (readLine.option). Neither privileged nor outsideTheList counts
	// it (a global grant option is global already); an import does
	// (importReach, transfer.go).
	option bool
}

// grantsOf reads the account's grants on a new connection: grantsQuery, then
// SHOW GRANTS, read line by line (grantLine).
//
// SHOW GRANTS shows what no INFORMATION_SCHEMA table shows the account: a
// proxy grant, a grant on a routine, and the grants to PUBLIC ("GRANT",
// MariaDB: "When running SHOW GRANTS, a user also sees all privileges
// inherited from PUBLIC"). Seen on the lab's 11.8 and 10.11: the tables of
// privileges show an account without rights on the mysql database none of
// PUBLIC's rows, and SHOW GRANTS shows it each grant to PUBLIC as a line
// "GRANT ... TO PUBLIC". Every line counts as the tables' rows do, the
// account's own (which the tables show as well) and PUBLIC's alike; a line
// that cannot be read counts as a right outside every list.
func grantsOf(ctx context.Context, q driver.QueryerContext) (grants, error) {
	var g grants
	n := 0
	err := eachRow(ctx, q, grantsQuery, 3, func(v []driver.Value) error {
		if n++; n > maxGrantRows {
			return tooManyGrants
		}
		kind, ok1 := text(v[0])
		schema, ok2 := text(v[1])
		system, ok3 := truth(v[2])
		if !ok1 || !ok2 || !ok3 {
			return errGrantsUnread
		}
		switch kind {
		case "global":
			g.global = true
		case "other":
			g.other = true
		case "role":
			g.role = true
		case "schema", "table", "column":
			g.named = append(g.named, grant{level: kind, schema: schema, system: system})
		case "shown":
			g.shown = append(g.shown, grant{level: kind, schema: schema, system: system})
		default:
			return errGrantsUnread
		}
		return nil
	})
	if err != nil {
		return g, err
	}
	n = 0
	err = eachRow(ctx, q, "SHOW GRANTS", 1, func(v []driver.Value) error {
		if n++; n > maxGrantRows {
			return tooManyGrants
		}
		line, ok := text(v[0])
		if !ok {
			return errGrantsUnread
		}
		g.add(line)
		return nil
	})
	return g, err
}

// add counts one line of SHOW GRANTS (grantLine) into g.
func (g *grants) add(line string) {
	l, ok := grantLine(line)
	g.option = g.option || ok && l.option
	switch {
	case !ok:
		if g.unread == "" {
			g.unread = line
		}
	case l.level == "proxy":
		g.proxy = true
	case l.level == "role":
		g.role = true
	case l.level == "global":
		g.global = true
	case l.level == "schema":
		g.named = append(g.named, grant{level: l.level, schema: l.schema, system: systemPattern(l.schema)})
	case l.level != "" && l.level != "usage":
		g.named = append(g.named, grant{level: l.level, schema: l.schema, system: systemSchema(l.schema)})
	}
}

var (
	errGrantsUnread = &engine.Error{Code: engine.CodeEngine, Position: -1, Message: "the database user's grants could not be read"}
	tooManyGrants   = &engine.Error{Code: engine.CodeEngine, Position: -1, Message: fmt.Sprintf(
		"the database user holds more than %d grants, more than this tool checks; this sign-in is refused", maxGrantRows)}
)

// systemDatabases are the server's own databases: mysql (the accounts and
// their rights), performance_schema and sys.
var systemDatabases = []string{"mysql", "performance_schema", "sys"}

// systemSchema reports whether a schema named as itself (at the level of a
// table, a column or a routine) is one of the server's own databases, its
// letters compared without their case, the stricter reading.
func systemSchema(schema string) bool {
	for _, s := range systemDatabases {
		if strings.EqualFold(schema, s) {
			return true
		}
	}
	return false
}

// systemPattern reports whether a database-level grant's pattern
// (grantPattern) matches one of the server's own databases, its letters
// compared without their case, as the server's LIKE does in grantsQuery.
func systemPattern(pattern string) bool {
	for _, s := range systemDatabases {
		if likeMatches(pattern, s) {
			return true
		}
	}
	return false
}

// likeMatches matches a name against a pattern in which "_" is one
// character, "%" any run of them and "\" takes the next character as itself,
// letters compared without their case (ASCII; the server's own databases'
// names are).
func likeMatches(pattern, name string) bool {
	if pattern == "" {
		return name == ""
	}
	switch c := pattern[0]; {
	case c == '%':
		for i := 0; i <= len(name); i++ {
			if likeMatches(pattern[1:], name[i:]) {
				return true
			}
		}
		return false
	case c == '_':
		return name != "" && likeMatches(pattern[1:], name[1:])
	case c == '\\' && len(pattern) > 1:
		return name != "" && strings.EqualFold(pattern[1:2], name[:1]) && likeMatches(pattern[2:], name[1:])
	default:
		return name != "" && strings.EqualFold(pattern[:1], name[:1]) && likeMatches(pattern[1:], name[1:])
	}
}

// readLine is what a line of SHOW GRANTS grants (grantLine).
type readLine struct {
	// level is "proxy", "role", "global" (a global right other than USAGE,
	// or one WITH GRANT OPTION), "usage" (USAGE alone), "schema", "table",
	// "column" or "routine"; "" for a line that grants nothing (SET DEFAULT
	// ROLE).
	level string
	// schema is the database the grant names, unquoted: for "schema" a
	// pattern as the server stores it (grantPattern).
	schema string
	// option: the line gives its rights WITH GRANT OPTION, at whatever level:
	// GRANT OPTION after the grantee, outside its quoted names and strings
	// (the server writes "WITH GRANT OPTION" there, before any limit of the
	// account's resources: "SHOW GRANTS"; a password's text in quotes is not
	// read).
	option bool
}

// grantLine reads a line of SHOW GRANTS ("SHOW GRANTS", both manuals: each line
// is a statement that would make the grant): GRANT privileges ON target TO
// grantee, GRANT PROXY ON account TO grantee, or GRANT roles TO grantee. The
// target is *.* (global), schema.* (the database level), schema.name (a table,
// or its columns when the privileges hold a column list), or FUNCTION,
// PROCEDURE, PACKAGE or PACKAGE BODY schema.name (a routine) ("GRANT",
// MariaDB: "Privilege Levels"). The server writes a name in backquotes, or in
// double quotes under the sql_mode ANSI_QUOTES, with the quote doubled inside
// it, and without quotes when sql_quote_show_create is off and the name needs
// none ("SHOW CREATE TABLE", "sql_quote_show_create"); then the name holds no
// space, quote or ".". ok is false for a line that cannot be read so.
func grantLine(line string) (readLine, bool) {
	rest, isGrant := strings.CutPrefix(line, "GRANT ")
	if !isGrant {
		// SET DEFAULT ROLE, and MySQL's REVOKE of a partial revoke, which
		// only takes a right away.
		return readLine{}, strings.HasPrefix(line, "SET DEFAULT ROLE ") || strings.HasPrefix(line, "REVOKE ")
	}
	if strings.HasPrefix(rest, "PROXY ON ") {
		return readLine{level: "proxy"}, true
	}
	on, found := outsideNames(rest, " ON ")
	if !found {
		// GRANT roles TO grantee.
		if _, to := outsideNames(rest, " TO "); to {
			return readLine{level: "role"}, true
		}
		return readLine{}, false
	}
	privileges, rest := rest[:on], rest[on+len(" ON "):]
	columns := strings.Contains(privileges, "(")
	routine := false
	for _, k := range []string{"FUNCTION ", "PROCEDURE ", "PACKAGE BODY ", "PACKAGE "} {
		if after, is := strings.CutPrefix(rest, k); is {
			rest, routine = after, true
			break
		}
	}
	var l readLine
	switch {
	case strings.HasPrefix(rest, "*.* TO ") && !routine:
		rest = rest[len("*.*"):]
		l.level = "usage"
		if privileges != "USAGE" {
			l.level = "global"
		}
	default:
		schema, after, ok := grantName(rest)
		if !ok || !strings.HasPrefix(after, ".") {
			return readLine{}, false
		}
		l.schema = schema
		if after, ok = strings.CutPrefix(after, ".*"); ok && !routine {
			l.level, rest = "schema", after
			break
		}
		if _, after, ok = grantName(after[1:]); !ok {
			return readLine{}, false
		}
		rest = after
		switch {
		case routine:
			l.level = "routine"
		case columns:
			l.level = "column"
		default:
			l.level = "table"
		}
	}
	grantee, ok := strings.CutPrefix(rest, " TO ")
	if !ok || grantee == "" {
		return readLine{}, false
	}
	if l.level == "usage" && strings.Contains(grantee, " WITH GRANT OPTION") {
		l.level = "global"
	}
	_, l.option = outsideNames(grantee, " GRANT OPTION")
	return l, true
}

// grantName reads one name at the start of s as SHOW GRANTS writes it
// (grantLine) and returns it unquoted, with what follows it.
func grantName(s string) (name, rest string, ok bool) {
	if s == "" {
		return "", "", false
	}
	if q := s[0]; q == '`' || q == '"' {
		var b strings.Builder
		for j := 1; j < len(s); j++ {
			if s[j] != q {
				b.WriteByte(s[j])
				continue
			}
			if j+1 < len(s) && s[j+1] == q {
				b.WriteByte(q)
				j++
				continue
			}
			if b.Len() == 0 {
				return "", "", false
			}
			return b.String(), s[j+1:], true
		}
		return "", "", false
	}
	j := strings.IndexAny(s, ". ")
	if j < 0 {
		j = len(s)
	}
	if j == 0 || strings.ContainsAny(s[:j], "`\"'\\(),") {
		return "", "", false
	}
	return s[:j], s[j:], true
}

// outsideNames finds sep in s outside quoted names and parentheses (a column
// list), and reports whether it was found.
func outsideNames(s, sep string) (int, bool) {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '`', '"', '\'':
			// Skip the quoted name or string; a doubled quote stays inside.
			for i++; i < len(s); i++ {
				if s[i] == c {
					if i+1 < len(s) && s[i+1] == c {
						i++
						continue
					}
					break
				}
			}
		case '(':
			depth++
		case ')':
			depth--
		default:
			if depth == 0 && strings.HasPrefix(s[i:], sep) {
				return i, true
			}
		}
	}
	return 0, false
}

// grantPattern reads the schema of a database-level grant as the server
// matches it: "_" and "%" are wildcards, and "\" takes the character after it
// as itself. MariaDB: "GRANT" ("database names in GRANT can contain % and _
// wildcards"); MySQL: "GRANT Statement" ("The _ and % wildcards are permitted
// when specifying database names in GRANT statements that grant privileges at
// the database level ... specify it using the \ escape character as \_";
// under partial_revokes they are taken as themselves, which only makes this
// reading stricter there). At the level of a table, a column or a routine the
// database's name is taken as written (MySQL, the same page: "MySQL
// interprets occurrences of unescaped _ and % SQL wildcard characters in
// database names as literal characters ... as a qualifier for granting
// privileges to some other object such as a table or routine"), and so
// compared as it is.
//
// It returns the one name the pattern matches, or false when it may match more
// than one (an unescaped wildcard), matches none, or cannot be read: an empty
// pattern, or one that ends in a "\" with nothing to take.
func grantPattern(pattern string) (string, bool) {
	if pattern == "" {
		return "", false
	}
	var b strings.Builder
	for i := 0; i < len(pattern); i++ {
		switch c := pattern[i]; c {
		case '\\':
			if i+1 == len(pattern) {
				return "", false
			}
			i++
			b.WriteByte(pattern[i])
		case '_', '%':
			return "", false
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), true
}

// privileged refuses an account whose rights reach beyond its own databases,
// with each way named (engine.CodePrivileged, the words of budget.go):
//
//   - a global right (grantsQuery);
//   - a right on the server's own databases at the level of a database (a
//     pattern that matches one counts), a table, a column or a routine, a
//     row of another grantee, a line of SHOW GRANTS that could not be
//     read, or one of the server's own databases that the server lists to
//     the account, whatever right makes it list it and whether or not a table
//     of rights shows that right (an account with a global right the server
//     lists every database for is named both ways);
//   - a role granted to the account, whatever the role holds: a role's rights
//     change without the account's grants changing, and the account may SET
//     ROLE to it at any time;
//   - a PROXY grant, with which the account acts as another account
//     ("GRANT", MariaDB: "Global Privileges", "Database Privileges", "Roles",
//     "Proxy Privileges").
func (g grants) privileged() error {
	system := g.other || g.unread != ""
	for _, n := range g.named {
		system = system || n.system
	}
	for _, n := range g.shown {
		system = system || n.system
	}
	return refusal([]string{rightGlobal, rightSystem, rightRole, rightProxy}, []bool{g.global, system, g.role, g.proxy})
}

// outsideTheList refuses an account whose rights reach a database outside the
// list, with engine.CodeDatabaseNotListed: a global right, a role, a proxy
// grant or a row of another grantee (each of which reaches beyond any one
// database), a line of SHOW GRANTS that could not be read, a
// database-level pattern that does not name one database (grantPattern), and
// a grant whose database, its escapes taken off, is not a listed name byte for
// byte, and, behind those, a database the server lists to the account that is
// not a listed name (wayShown). The message names the schema as the server
// wrote it, quoted and bounded, and no account or host. Details holds the one
// word of the way (a level of grantsQuery or grantLine, "other", "unread" or
// wayShown).
func (g grants) outsideTheList(l *engine.Listed) error {
	way := func(word, what string) error {
		return &engine.Error{Code: engine.CodeDatabaseNotListed, Position: -1, Details: []string{word}, Message: bound(
			"the database user's rights reach beyond the databases this sign-in is bound to (" + what +
				"); this sign-in is only for a user whose every right names one of its databases, and the connection was closed")}
	}
	switch {
	case g.global:
		return way("global", "a global right")
	case g.role:
		return way("role", "a role")
	case g.proxy:
		return way("proxy", "a proxy grant")
	case g.other:
		return way("other", "the grants of other accounts are shown to it")
	case g.unread != "":
		return way("unread", "a grant this tool could not read")
	}
	for _, n := range g.named {
		name, ok := n.schema, true
		if n.level == "schema" {
			name, ok = grantPattern(n.schema)
		}
		if ok && l.Allows(name) {
			continue
		}
		what := "a grant at the level of a " + n.level + " in the database " + quoteSchema(n.schema)
		switch {
		case n.level == "schema" && ok:
			what = "a grant on the database " + quoteSchema(n.schema)
		case n.level == "schema":
			what = "a grant on the databases the pattern " + quoteSchema(n.schema) + " matches"
		}
		return way(n.level, what)
	}
	// The backstop: a database the server lists to the account, which no
	// grant read above explains, is reached by a right this tool does not
	// read, and refuses the sign-in.
	for _, n := range g.shown {
		if !l.Allows(n.schema) {
			return way(wayShown, "the server lists the database "+quoteSchema(n.schema)+
				" to it, by a right that no grant of the account shows")
		}
	}
	return nil
}

// wayShown is the word of engine.Error.Details with engine.CodeDatabaseNotListed
// for a database outside the list that the server lists to the account while
// no grant the account is shown names it (outsideTheList).
const wayShown = "shown_database"

// quoteSchema writes a schema's text quoted, with its bytes beyond printable
// ASCII escaped and its length bounded.
func quoteSchema(s string) string {
	if len(s) > 192 {
		s = s[:192]
	}
	return strconv.QuoteToASCII(s)
}

// grantsChecked reads the account's grants on a new connection and refuses
// it when the sign-in refuses a privileged user and the account is one, or
// when the sign-in is bound to a list and the account's rights reach outside
// it (checked).
func grantsChecked(ctx context.Context, conn driver.Conn, refuse bool, listed *engine.Listed) error {
	if !refuse && listed == nil {
		return nil
	}
	q, ok := conn.(driver.QueryerContext)
	if !ok {
		return errGrantsUnread
	}
	g, err := grantsOf(ctx, q)
	if err != nil {
		return err
	}
	if refuse {
		if err := g.privileged(); err != nil {
			return err
		}
	}
	if listed != nil {
		return g.outsideTheList(listed)
	}
	return nil
}

// eachRow runs a statement on a new connection and calls row with each row's n
// values.
func eachRow(ctx context.Context, q driver.QueryerContext, statement string, n int, row func([]driver.Value) error) error {
	rows, err := q.QueryContext(ctx, statement, nil)
	if err != nil {
		return err
	}
	defer rows.Close()
	if len(rows.Columns()) != n {
		return errGrantsUnread
	}
	values := make([]driver.Value, n)
	for {
		if err := rows.Next(values); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if err := row(values); err != nil {
			return err
		}
	}
}

// truth is a value the server sent as 0 or 1.
func truth(v driver.Value) (bool, bool) {
	switch v := v.(type) {
	case int64:
		return v != 0, true
	case []byte:
		switch string(v) {
		case "0":
			return false, true
		case "1":
			return true, true
		}
	}
	return false, false
}
