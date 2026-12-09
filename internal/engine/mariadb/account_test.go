package mariadb

import (
	"bytes"
	"context"
	"database/sql/driver"
	"errors"
	"io"
	"net"
	"slices"
	"testing"
)

// TestTheAccountsMethodsAreRead proves the reading of SHOW CREATE USER's
// answer (identifiedMethods) on the forms MariaDB 10.11 answers (the lab's,
// TestAnAccountOnTheSocketIsAskedBefore116) and MySQL's documented form, and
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
		methods, ok := identifiedMethods(cs.statement)
		if ok != cs.ok || !slices.Equal(methods, cs.methods) {
			t.Errorf("%q: %q %v, want %q %v", cs.statement, methods, ok, cs.methods, cs.ok)
		}
	}
}

// TestTheGateOfExternalUser proves the versions on which @@external_user is
// taken to tell (externalUserTells): MariaDB from 11.6, and nothing else.
func TestTheGateOfExternalUser(t *testing.T) {
	for version, want := range map[string]bool{
		"11.8.3-MariaDB-0+deb13u1 from Debian":    true,
		"11.6.0-MariaDB":                          true,
		"12.0.2-MariaDB":                          true,
		"5.5.5-11.6.2-MariaDB":                    true,
		"11.5.2-MariaDB":                          false,
		"11.4.8-MariaDB-log":                      false,
		"5.5.5-10.11.14-MariaDB-0ubuntu0.24.04.1": false,
		"10.11.14-MariaDB-0ubuntu0.24.04.1":       false,
		"8.4.6":                                   false,
		"9.4.0":                                   false,
		"":                                        false,
		"MariaDB":                                 false,
		"x.y-MariaDB":                             false,
		"11.6.0":                                  false,
		"12.0.1":                                  false,
	} {
		if got := externalUserTells(version); got != want {
			t.Errorf("%q: %v, want %v", version, got, want)
		}
	}
}

// TestTheGreetingNamesTheVersion proves that the version is read from the
// server's first packet however the reads cut it, and that a packet that is
// not a greeting names none.
func TestTheGreetingNamesTheVersion(t *testing.T) {
	packet := append([]byte{0x5b, 0, 0, 0, 10}, "5.5.5-10.11.14-MariaDB-0ubuntu0.24.04.1\x00\x01\x02\x03\x04rest"...)
	for cut := 1; cut <= len(packet); cut++ {
		var g greeting
		for p := packet; len(p) > 0; {
			n := min(cut, len(p))
			g.take(p[:n])
			p = p[n:]
		}
		m := &meter{greeting: g}
		if v := m.version(); v != "5.5.5-10.11.14-MariaDB-0ubuntu0.24.04.1" {
			t.Fatalf("reads of %d bytes: %q", cut, v)
		}
	}
	for name, packet := range map[string][]byte{
		"an error packet":       append([]byte{10, 0, 0, 0, 0xff}, "\x15\x04denied\x00"...),
		"no end of the version": append([]byte{0xff, 0, 0, 0, 10}, bytes.Repeat([]byte{'1'}, 300)...),
		"cut short":             {5, 0, 0, 0, 10, '1', '1'},
	} {
		var g greeting
		g.take(packet)
		m := &meter{greeting: g}
		if v := m.version(); v != "" {
			t.Errorf("%s: %q", name, v)
		}
	}
	if v := (*meter)(nil).version(); v != "" {
		t.Errorf("no meter: %q", v)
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

// TestTheCheckAsksWhereItCannotTell proves passwordChecked's decisions on a
// connection whose answers are given: which statements it sends on which
// connection to which server, and that an account it cannot read, or a
// refusal of the question, refuses the sign-in.
func TestTheCheckAsksWhereItCannotTell(t *testing.T) {
	const (
		first = "SELECT @@external_user, CURRENT_USER()"
		ask   = "SHOW CREATE USER CURRENT_USER"
	)
	signedIn := fakeAnswer{columns: []string{"a", "b"}, row: []driver.Value{nil, []byte("u@localhost")}}
	account := func(statement string) fakeAnswer {
		return fakeAnswer{columns: []string{"CREATE USER for u@localhost"}, row: []driver.Value{[]byte(statement)}}
	}
	const before116, from116 = "5.5.5-10.11.14-MariaDB-0ubuntu0.24.04.1", "11.8.3-MariaDB-0+deb13u1"
	for _, cs := range []struct {
		name             string
		network, version string
		answer           *fakeAnswer
		sent             []string
		refused          bool
	}{
		{"a socket before 11.6, a password", "unix", before116, ptr(account("CREATE USER `u`@`localhost` IDENTIFIED BY PASSWORD '*00'")), []string{first, ask}, false},
		{"a socket before 11.6, ed25519", "unix", before116, ptr(account("CREATE USER `u`@`localhost` IDENTIFIED VIA ed25519 USING 'x'")), []string{first, ask}, false},
		{"a socket before 11.6, unix_socket", "unix", before116, ptr(account("CREATE USER `u`@`localhost` IDENTIFIED VIA unix_socket")), []string{first, ask}, true},
		{"a socket before 11.6, a password OR unix_socket", "unix", before116, ptr(account("CREATE USER `u`@`localhost` IDENTIFIED VIA mysql_native_password USING '*00' OR unix_socket")), []string{first, ask}, true},
		{"a socket before 11.6, pam", "unix", before116, ptr(account("CREATE USER `u`@`localhost` IDENTIFIED VIA pam")), []string{first, ask}, true},
		{"a socket before 11.6, no method", "unix", before116, ptr(account("CREATE USER `u`@`localhost`")), []string{first, ask}, true},
		{"a socket before 11.6, an answer not read", "unix", before116, ptr(account("CREATE USER `u`@`localhost` IDENTIFIED VIA")), []string{first, ask}, true},
		{"a socket before 11.6, a NULL answer", "unix", before116, &fakeAnswer{columns: []string{"x"}, row: []driver.Value{nil}}, []string{first, ask}, true},
		{"a socket before 11.6, no row", "unix", before116, &fakeAnswer{columns: []string{"x"}}, []string{first, ask}, true},
		{"a socket before 11.6, two columns", "unix", before116, &fakeAnswer{columns: []string{"x", "y"}, row: []driver.Value{[]byte("a"), []byte("b")}}, []string{first, ask}, true},
		{"a socket before 11.6, the question refused", "unix", before116, &fakeAnswer{err: errors.New("Error 1227: Access denied")}, []string{first, ask}, true},
		{"a socket, the version not read", "unix", "", ptr(account("CREATE USER `u`@`localhost` IDENTIFIED VIA unix_socket")), []string{first, ask}, true},
		{"a socket, MySQL", "unix", "8.4.6", ptr(account("CREATE USER 'u'@'localhost' IDENTIFIED WITH 'auth_socket'")), []string{first, ask}, true},
		{"a socket from 11.6", "unix", from116, nil, []string{first}, false},
		{"TCP before 11.6", "tcp", before116, nil, []string{first}, false},
	} {
		f := &fakeAnswers{answers: map[string]fakeAnswer{first: signedIn}}
		if cs.answer != nil {
			f.answers[ask] = *cs.answer
		}
		err := passwordChecked(context.Background(), f, cs.network, cs.version)
		if cs.refused != (err != nil) || err != nil && err != errNoPasswordCheck {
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
	if err := passwordChecked(ctx, f, "unix", before116); !errors.Is(err, context.Canceled) {
		t.Errorf("a question cut short: %v", err)
	}
	// What the first question answers is decided before anything else is
	// asked.
	for name, row := range map[string][]driver.Value{
		"external_user set": {[]byte("root"), []byte("root@localhost")},
		"anonymous":         {nil, []byte("@localhost")},
		"skip-grant-tables": {nil, []byte("@")},
	} {
		f := &fakeAnswers{answers: map[string]fakeAnswer{first: {columns: []string{"a", "b"}, row: row}}}
		if err := passwordChecked(context.Background(), f, "unix", before116); err != errNoPasswordCheck {
			t.Errorf("%s: %v", name, err)
		}
		if !slices.Equal(f.sent, []string{first}) {
			t.Errorf("%s: sent %q", name, f.sent)
		}
	}
}

func ptr[T any](v T) *T { return &v }

// TestTheMeteredConnectionTakesTheGreeting proves that the connection the
// driver dials (meteredConn) keeps the version of the first packet the server
// sends, whatever comes after it.
func TestTheMeteredConnectionTakesTheGreeting(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()
	m := &meter{limit: maxRow}
	c := &meteredConn{Conn: client, m: m}
	defer c.Close()
	go func() {
		_, _ = server.Write(append([]byte{0x5b, 0, 0, 0, 10}, "11.8.3-MariaDB\x00"...))
		_, _ = server.Write([]byte{9, 0, 0, 1, 10, '9', '.', '9', 0})
	}()
	buf := make([]byte, 64)
	for read := 0; read < 5+15+9; {
		n, err := c.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		read += n
	}
	if v := m.version(); v != "11.8.3-MariaDB" {
		t.Errorf("the version: %q", v)
	}
}
