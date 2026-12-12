package mariadb

import (
	"context"
	"database/sql/driver"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
)

// TestTheAccountsMethodsAreRead proves the reading of SHOW CREATE USER's
// answer (identifiedMethods) on the forms MariaDB 10.11 answers (the lab's,
// TestTheAccountStatementAsTheServerWritesIt) and MySQL's documented form, and
// that what does not follow them is not read.
func TestTheAccountsMethodsAreRead(t *testing.T) {
	for _, cs := range []struct {
		statement string
		methods   []string
		ok        bool
	}{
		{"CREATE USER `a`@`localhost` IDENTIFIED BY PASSWORD '*0123456789ABCDEF0123456789ABCDEF01234567'",
			[]string{"mysql_native_password"}, true},
		{"CREATE USER `b`@`localhost` IDENTIFIED VIA ed25519 USING 'abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG'",
			[]string{"ed25519"}, true},
		{"CREATE USER `c`@`localhost` IDENTIFIED VIA unix_socket", []string{"unix_socket"}, true},
		{"CREATE USER `d`@`localhost` IDENTIFIED VIA mysql_native_password USING '*0123' OR unix_socket AS 'root'",
			[]string{"mysql_native_password", "unix_socket"}, true},
		{"CREATE USER `e`@`localhost` IDENTIFIED VIA unix_socket OR mysql_native_password USING '*0123'",
			[]string{"unix_socket", "mysql_native_password"}, true},
		{"CREATE USER `e`@`localhost`", nil, true},
		{"CREATE USER `f`@`localhost` IDENTIFIED BY PASSWORD '*0123' REQUIRE SSL WITH MAX_QUERIES_PER_HOUR 5 " +
			"PASSWORD EXPIRE INTERVAL 30 DAY ACCOUNT LOCK", []string{"mysql_native_password"}, true},
		{"CREATE USER 'g'@'%' IDENTIFIED WITH 'caching_sha2_password' AS '$A$005$x' REQUIRE NONE",
			[]string{"caching_sha2_password"}, true},
		{"CREATE USER 'h'@'%' IDENTIFIED WITH 'auth_socket' REQUIRE NONE", []string{"auth_socket"}, true},
		// A keyword inside a quoted name is not a keyword.
		{"CREATE USER `IDENTIFIED VIA ed25519`@`localhost` IDENTIFIED VIA unix_socket", []string{"unix_socket"}, true},
		{"CREATE USER 'it''s'@'local\\'host' IDENTIFIED VIA pam USING 'mariadb'", []string{"pam"}, true},
		{"CREATE USER `x`@`localhost` IDENTIFIED VIA", nil, false},
		{"CREATE USER `x`@`localhost` IDENTIFIED VIA ed25519 USING", nil, false},
		{"CREATE USER `x`@`localhost` IDENTIFIED VIA ed25519 USING PASSWORD('x')", nil, false},
		{"CREATE USER `x`@`localhost` IDENTIFIED VIA ed25519 OR", nil, false},
		{"CREATE USER `x`@`localhost` IDENTIFIED BY 'x'", nil, false},
		{"CREATE USER `x`@`localhost` IDENTIFIED SOMEHOW", nil, false},
		{"CREATE USER `x`@`localhost IDENTIFIED VIA ed25519", nil, false},
		{"CREATE USER `x`@`localhost` IDENTIFIED VIA ed25519 USING 'abc", nil, false},
		{"CREATE USER `x`@`localhost` IDENTIFIED VIA (ed25519)", nil, false},
		// An empty method, quoted, is not read.
		{"CREATE USER 'x'@'%' IDENTIFIED WITH '' AS 'x'", nil, false},
		{"CREATE USER 'x'@'%' IDENTIFIED VIA ed25519 OR ``", nil, false},
	} {
		methods, ok := identifiedMethods(cs.statement, modeOf("STRICT_TRANS_TABLES"))
		if ok != cs.ok || !slices.Equal(methods, cs.methods) {
			t.Errorf("%q: %q %v, want %q %v", cs.statement, methods, ok, cs.methods, cs.ok)
		}
	}
}

// fakeAnswers is a connection that answers each statement from a table, and
// records what it was sent.
type fakeAnswers struct {
	driver.Conn
	answers map[string]fakeAnswer
	sent    []string
}

type fakeAnswer struct {
	columns []string
	row     []driver.Value // nil: no row
	err     error
}

func (f *fakeAnswers) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	f.sent = append(f.sent, query)
	a, ok := f.answers[query]
	if !ok {
		return nil, errors.New("not answered: " + query)
	}
	if a.err != nil {
		return nil, a.err
	}
	return &fakeRows{columns: a.columns, row: a.row}, nil
}

type fakeRows struct {
	columns []string
	row     []driver.Value
	read    bool
}

func (r *fakeRows) Columns() []string { return r.columns }
func (r *fakeRows) Close() error      { return nil }
func (r *fakeRows) Next(dest []driver.Value) error {
	if r.read || r.row == nil {
		return io.EOF
	}
	r.read = true
	copy(dest, r.row)
	return nil
}

// TestTheAccountIsReadUnderTheConnectionsMode proves that the statement is
// read as the server writes it under the connection's sql_mode
// (accountTokens): a name in double quotes under ANSI_QUOTES takes no
// backslash escape, and a name built so that a reader that took one would see
// a password method is read as the account it is; what the reader cannot be
// sure of is not read.
func TestTheAccountIsReadUnderTheConnectionsMode(t *testing.T) {
	// The account's name is  a\" IDENTIFIED VIA mysql_native_password "  and
	// its method unix_socket, as the server writes it under ANSI_QUOTES.
	forged := `CREATE USER "a\"" IDENTIFIED VIA mysql_native_password """@"localhost" IDENTIFIED VIA unix_socket`
	for _, cs := range []struct {
		statement, mode string
		methods         []string
		ok              bool
	}{
		{forged, "ANSI_QUOTES", []string{"unix_socket"}, true},
		{forged, "REAL_AS_FLOAT,PIPES_AS_CONCAT,ANSI_QUOTES,IGNORE_SPACE,ANSI", []string{"unix_socket"}, true},
		{forged, "ANSI_QUOTES,NO_BACKSLASH_ESCAPES", []string{"unix_socket"}, true},
		{forged, "", nil, false},
		{forged, "NO_BACKSLASH_ESCAPES", nil, false},
		{"CREATE USER `a\\`@`localhost` IDENTIFIED VIA unix_socket", "", []string{"unix_socket"}, true},
		{"CREATE USER `a``b`@`localhost` IDENTIFIED BY PASSWORD '*00'", "NO_BACKSLASH_ESCAPES", []string{"mysql_native_password"}, true},
		{"CREATE USER `a`@`localhost` IDENTIFIED VIA pam USING 'x\\\\' OR unix_socket", "", []string{"pam", "unix_socket"}, true},
		{"CREATE USER `a`@`localhost` IDENTIFIED VIA pam USING 'x\\' OR unix_socket' OR mysql_native_password", "", []string{"pam", "mysql_native_password"}, true},
		{"CREATE USER `a`@`localhost` IDENTIFIED VIA pam USING 'x\\' OR unix_socket", "NO_BACKSLASH_ESCAPES", nil, false},
		// Read with the backslash as an escape, the string would end at the
		// second quote and the methods would be pam and
		// mysql_native_password; under NO_BACKSLASH_ESCAPES the server
		// wrote no such string, and the answer is not read.
		{"CREATE USER `a`@`localhost` IDENTIFIED VIA pam USING 'x\\' OR unix_socket' OR mysql_native_password", "NO_BACKSLASH_ESCAPES", nil, false},
		{"CREATE USER `a`@`localhost` IDENTIFIED VIA pam USING 'x''y' OR unix_socket", "NO_BACKSLASH_ESCAPES", []string{"pam", "unix_socket"}, true},
		{"CREATE USER `a`@`localhost` IDENTIFIED VIA pam USING 'x\\", "", nil, false},
	} {
		methods, ok := identifiedMethods(cs.statement, modeOf(cs.mode))
		if ok != cs.ok || !slices.Equal(methods, cs.methods) {
			t.Errorf("%q under %q: %q %v, want %q %v", cs.statement, cs.mode, methods, ok, cs.methods, cs.ok)
		}
	}
}

// TestTheCheckAsksWhereItCannotTell proves passwordChecked's decisions on a
// connection whose answers are given: which statements it sends on which
// connection to which server, and that an account it cannot read, or a
// refusal of the question, refuses the sign-in.
func TestTheCheckAsksWhereItCannotTell(t *testing.T) {
	const (
		first = firstQuestion
		ask   = "SHOW CREATE USER CURRENT_USER"
	)
	answered := func(mode, results any) fakeAnswer {
		return fakeAnswer{columns: []string{"a", "b", "c", "d"}, row: []driver.Value{nil, []byte("u@localhost"), mode, results}}
	}
	signedIn := answered([]byte("STRICT_TRANS_TABLES"), []byte("utf8mb4"))
	account := func(statement string) fakeAnswer {
		return fakeAnswer{columns: []string{"CREATE USER for u@localhost"}, row: []driver.Value{[]byte(statement)}}
	}
	for _, cs := range []struct {
		name    string
		network string
		// first is the answer to the first question; signedIn when nil.
		first   *fakeAnswer
		answer  *fakeAnswer
		sent    []string
		refused bool
	}{
		{"a socket, a password", "unix", nil, ptr(account("CREATE USER `u`@`localhost` IDENTIFIED BY PASSWORD '*00'")), []string{first, ask}, false},
		{"a socket, ed25519", "unix", nil, ptr(account("CREATE USER `u`@`localhost` IDENTIFIED VIA ed25519 USING 'x'")), []string{first, ask}, false},
		{"a socket, unix_socket", "unix", nil, ptr(account("CREATE USER `u`@`localhost` IDENTIFIED VIA unix_socket")), []string{first, ask}, true},
		{"a socket, a password OR unix_socket", "unix", nil, ptr(account("CREATE USER `u`@`localhost` IDENTIFIED VIA mysql_native_password USING '*00' OR unix_socket")), []string{first, ask}, true},
		{"a socket, pam", "unix", nil, ptr(account("CREATE USER `u`@`localhost` IDENTIFIED VIA pam")), []string{first, ask}, true},
		{"a socket, no method", "unix", nil, ptr(account("CREATE USER `u`@`localhost`")), []string{first, ask}, true},
		{"a socket, an answer not read", "unix", nil, ptr(account("CREATE USER `u`@`localhost` IDENTIFIED VIA")), []string{first, ask}, true},
		{"a socket, a NULL answer", "unix", nil, &fakeAnswer{columns: []string{"x"}, row: []driver.Value{nil}}, []string{first, ask}, true},
		{"a socket, no row", "unix", nil, &fakeAnswer{columns: []string{"x"}}, []string{first, ask}, true},
		{"a socket, two columns", "unix", nil, &fakeAnswer{columns: []string{"x", "y"}, row: []driver.Value{[]byte("a"), []byte("b")}}, []string{first, ask}, true},
		{"a socket, the question refused", "unix", nil, &fakeAnswer{err: errors.New("Error 1227: Access denied")}, []string{first, ask}, true},
		{"a socket, MySQL", "unix", nil, ptr(account("CREATE USER 'u'@'localhost' IDENTIFIED WITH 'auth_socket'")), []string{first, ask}, true},
		{"a socket, MySQL's password", "unix", nil, ptr(account("CREATE USER 'u'@'localhost' IDENTIFIED WITH 'caching_sha2_password' AS '$A$005$x'")), []string{first, ask}, false},
		{"a socket under ANSI_QUOTES", "unix", ptr(answered([]byte("ANSI_QUOTES"), []byte("utf8mb4"))),
			ptr(account(`CREATE USER "a\"" IDENTIFIED VIA mysql_native_password """@"localhost" IDENTIFIED VIA unix_socket`)), []string{first, ask}, true},
		{"a socket under ANSI_QUOTES, a password", "unix", ptr(answered([]byte("ANSI_QUOTES"), []byte("utf8mb4"))),
			ptr(account(`CREATE USER "u"@"localhost" IDENTIFIED BY PASSWORD '*00'`)), []string{first, ask}, false},
		{"a socket under a mode whose writing is not known", "unix", ptr(answered([]byte("ORACLE"), []byte("utf8mb4"))), nil, []string{first}, true},
		{"a socket, no sql_mode", "unix", ptr(answered(nil, []byte("utf8mb4"))), nil, []string{first}, true},
		{"a socket, results in latin1", "unix", ptr(answered([]byte(""), []byte("latin1"))), nil, []string{first}, true},
		{"a socket, results unconverted", "unix", ptr(answered([]byte(""), nil)), nil, []string{first}, true},
		{"TCP", "tcp", nil, nil, []string{first}, false},
		{"TCP under a mode whose writing is not known", "tcp", ptr(answered([]byte("ORACLE"), []byte("latin1"))), nil, []string{first}, false},
	} {
		f := &fakeAnswers{answers: map[string]fakeAnswer{first: signedIn}}
		if cs.first != nil {
			f.answers[first] = *cs.first
		}
		if cs.answer != nil {
			f.answers[ask] = *cs.answer
		}
		err := passwordChecked(context.Background(), f, cs.network)
		// Results not in utf8mb4 are refused as charsets refuses them,
		// naming the character set.
		want := errNoPasswordCheck.Error()
		if strings.HasPrefix(cs.name, "a socket, results") {
			want = "after sign-in the server sends results in "
		}
		if cs.refused != (err != nil) || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want refused %v", cs.name, err, cs.refused)
		}
		if !slices.Equal(f.sent, cs.sent) {
			t.Errorf("%s: sent %q, want %q", cs.name, f.sent, cs.sent)
		}
	}

	// A question that ends with the context's end answers that, not the
	// refusal.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f := &fakeAnswers{answers: map[string]fakeAnswer{first: signedIn, ask: {err: context.Canceled}}}
	if err := passwordChecked(ctx, f, "unix"); !errors.Is(err, context.Canceled) {
		t.Errorf("a question cut short: %v", err)
	}
	// What the first question answers is decided before anything else is
	// asked.
	for name, row := range map[string][]driver.Value{
		"external_user set": {[]byte("root"), []byte("root@localhost")},
		"anonymous":         {nil, []byte("@localhost")},
		"skip-grant-tables": {nil, []byte("@")},
	} {
		row = append(row, []byte(""), []byte("utf8mb4"))
		f := &fakeAnswers{answers: map[string]fakeAnswer{first: {columns: []string{"a", "b", "c", "d"}, row: row}}}
		if err := passwordChecked(context.Background(), f, "unix"); err != errNoPasswordCheck {
			t.Errorf("%s: %v", name, err)
		}
		if !slices.Equal(f.sent, []string{first}) {
			t.Errorf("%s: sent %q", name, f.sent)
		}
	}
}

func ptr[T any](v T) *T { return &v }
