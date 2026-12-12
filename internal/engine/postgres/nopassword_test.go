package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// fakeSignIn answers one connection the way a server would for a sign-in
// method: after the start-up message it sends the given authentication
// request (nil for AuthenticationOk at once), reads the password message if
// it asked for one, then AuthenticationOk, client_encoding and
// ReadyForQuery. It reports every message it received after
// AuthenticationOk, until the client closes the connection.
func fakeSignIn(t *testing.T, ask pgproto3.BackendMessage) (port int, after chan []string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	after = make(chan []string, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			after <- []string{"accept: " + err.Error()}
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		b := pgproto3.NewBackend(conn, conn)
		if _, err := b.ReceiveStartupMessage(); err != nil {
			after <- []string{"startup: " + err.Error()}
			return
		}
		if ask != nil {
			b.Send(ask)
			if err := b.Flush(); err != nil {
				after <- []string{"flush: " + err.Error()}
				return
			}
			b.SetAuthType(pgproto3.AuthTypeCleartextPassword)
			if _, err := b.Receive(); err != nil {
				// The client closed the connection instead of answering.
				after <- nil
				return
			}
		}
		b.Send(&pgproto3.AuthenticationOk{})
		b.Send(&pgproto3.ParameterStatus{Name: "client_encoding", Value: "UTF8"})
		b.Send(&pgproto3.BackendKeyData{ProcessID: 1, SecretKey: []byte{0, 0, 0, 1}})
		b.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		_ = b.Flush()
		var got []string
		for {
			msg, err := b.Receive()
			if err != nil {
				break
			}
			got = append(got, typeName(msg))
		}
		after <- got
	}()
	return l.Addr().(*net.TCPAddr).Port, after
}

func typeName(m pgproto3.FrontendMessage) string {
	switch m.(type) {
	case *pgproto3.Query:
		return "Query"
	case *pgproto3.Parse:
		return "Parse"
	case *pgproto3.Terminate:
		return "Terminate"
	}
	return "other"
}

// TestTheLibrarysRefusalIsRecognised pins, without a server, the library's
// side of the rule that a sign-in must rest on the person's password: a
// server that sends AuthenticationOk at once is refused with
// CodeNoPasswordCheck, and nothing at all is sent after it; a server that
// asks for the password by md5 lets the connection stand. A request for the
// password in clear text over a connection without TLS is refused with
// CodeTLS and the password is not sent (the eighth review's L3;
// TestACleartextPasswordGoesOnlyOverAProtectedConnection holds the other
// choices). The lab's servers prove the methods themselves
// (TestASignInWithoutAPasswordIsRefused).
func TestTheLibrarysRefusalIsRecognised(t *testing.T) {
	for _, cs := range []struct {
		name    string
		ask     pgproto3.BackendMessage
		refused engine.Code
	}{
		{"AuthenticationOk at once (trust, peer, ident, cert)", nil, engine.CodeNoPasswordCheck},
		{"a request for GSS", &pgproto3.AuthenticationGSS{}, engine.CodeNoPasswordCheck},
		{"a request for the cleartext password without TLS", &pgproto3.AuthenticationCleartextPassword{}, engine.CodeTLS},
		{"a request for the md5 password", &pgproto3.AuthenticationMD5Password{Salt: [4]byte{1, 2, 3, 4}}, ""},
	} {
		port, after := fakeSignIn(t, cs.ask)
		st, err := readTarget(engine.Target{Driver: ID, Values: map[string]string{
			fieldVia: viaNetwork, fieldHost: "127.0.0.1", fieldPort: strconv.Itoa(port), fieldTLS: tlsOff,
			fieldUser: "someone", fieldDatabase: "postgres",
		}}, password("a password"))
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := st.connConfig("postgres", "cdmtest")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		conn, err := pgconn.ConnectConfig(ctx, &cfg.Config)
		cancel()
		s := newSession(st)
		if cs.refused != "" {
			if engine.CodeOf(s.wrap(nil, err)) != cs.refused {
				t.Errorf("%s: %v, want code %q", cs.name, err, cs.refused)
			}
			if got := received(t, after); len(got) != 0 {
				t.Errorf("%s: the client sent %v after the refusal", cs.name, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", cs.name, err)
			continue
		}
		_ = conn.Close(context.Background())
		received(t, after)
	}
}

// received is what the stand-in server (fakeSignIn) reports, waited for at most
// 15 seconds: a client that never reached it does not hold the test.
func received(t *testing.T, after chan []string) []string {
	t.Helper()
	select {
	case got := <-after:
		return got
	case <-time.After(15 * time.Second):
		t.Fatal("the stand-in server never finished")
		return nil
	}
}

// nopwPort is the port of the private cluster of these tests, on its socket and
// on 127.0.0.1.
const nopwPort = 55471

// nopwCluster is a private cluster under /tmp/cdmtest_nopw_* that listens on
// its socket and on 127.0.0.1 and logs, with the backend's process ID, every
// connection, how it was authenticated and every statement. Its roles, each
// with a throwaway password made here (pw), and the rules of its pg_hba.conf
// (hba):
//
//	cdmtest_nopw_admin  the superuser, scram-sha-256
//	cdmtest_nopw_user   scram-sha-256 on the socket and on 127.0.0.1
//	cdmtest_nopw_md5    a password stored as MD5, rule md5 on the socket
//	cdmtest_nopw_pw     rule password on the socket and on 127.0.0.1
//	cdmtest_nopw_trust  a password, but rule trust on the socket and on 127.0.0.1
//	root                the test's system user, rule peer on the socket
//	cdmtest_nopw_empty  created with the password '', rule scram-sha-256
//
// The database cdmtest_nopw_b has a rule of its own: trust, for every user but
// the superuser; cdmtest_nopw_a has none.
type nopwCluster struct {
	cluster
	data, log string
	pw        map[string]string
}

const nopwRules = `local all cdmtest_nopw_admin scram-sha-256
local all root peer
local cdmtest_nopw_b all trust
host cdmtest_nopw_b all 127.0.0.1/32 trust
local all cdmtest_nopw_trust trust
host all cdmtest_nopw_trust 127.0.0.1/32 trust
local all cdmtest_nopw_md5 md5
local all cdmtest_nopw_pw password
host all cdmtest_nopw_pw 127.0.0.1/32 password
local all all scram-sha-256
host all all 127.0.0.1/32 scram-sha-256
`

func startNoPasswordCluster(t *testing.T) *nopwCluster {
	t.Helper()
	cl := &nopwCluster{cluster: startCluster(t, "cdmtest_nopw_", nopwPort, "UTF8",
		"listen_addresses='127.0.0.1'", "log_connections=on", "log_disconnections=on",
		"log_statement=all", "log_line_prefix='%p '")}
	cl.data, cl.log = filepath.Join(cl.dir, "data"), filepath.Join(cl.dir, "log")
	cl.pw = map[string]string{}
	for _, role := range []string{"cdmtest_nopw_user", "cdmtest_nopw_md5", "cdmtest_nopw_pw", "cdmtest_nopw_trust", "root"} {
		secret := make([]byte, 16)
		_, _ = rand.Read(secret)
		cl.pw[role] = hex.EncodeToString(secret)
	}
	s := cl.open(t)
	c, err := s.Console(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, st := range []string{
		"CREATE ROLE cdmtest_nopw_user LOGIN PASSWORD '" + cl.pw["cdmtest_nopw_user"] + "'",
		"SET password_encryption = 'md5'",
		"CREATE ROLE cdmtest_nopw_md5 LOGIN PASSWORD '" + cl.pw["cdmtest_nopw_md5"] + "'",
		"RESET password_encryption",
		"CREATE ROLE cdmtest_nopw_pw LOGIN PASSWORD '" + cl.pw["cdmtest_nopw_pw"] + "'",
		"CREATE ROLE cdmtest_nopw_trust LOGIN PASSWORD '" + cl.pw["cdmtest_nopw_trust"] + "'",
		"CREATE ROLE root LOGIN",
		"CREATE ROLE cdmtest_nopw_empty LOGIN PASSWORD ''",
		"CREATE DATABASE cdmtest_nopw_a",
		"CREATE DATABASE cdmtest_nopw_b",
	} {
		must(t, c, st)
	}
	if got := must(t, c, "SELECT rolname || ':' || left(rolpassword, 3) FROM pg_authid WHERE rolname = 'cdmtest_nopw_md5'"); fmt.Sprint(got) != "[cdmtest_nopw_md5:md5]" {
		t.Fatalf("the md5 role's password is stored as %v", got)
	}
	if got := must(t, c, "SELECT (rolpassword IS NULL)::text FROM pg_authid WHERE rolname = 'cdmtest_nopw_empty'"); fmt.Sprint(got) != "[true]" {
		t.Fatalf("the empty password is stored: %v", got)
	}
	cl.rules(t, "")
	return cl
}

// rules writes pg_hba.conf, first the given lines and then nopwRules, and
// restarts the cluster: every connection open before is ended.
func (cl *nopwCluster) rules(t *testing.T, first string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(cl.data, "pg_hba.conf"), []byte(first+nopwRules), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), clusterCallLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, "runuser", "-u", "postgres", "--", cl.bin+"/pg_ctl", "-D", cl.data,
		"-l", cl.log, "-m", "fast", "-w", "-t", "60", "restart")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("restart: %v\n%s", err, out)
	}
}

func (cl *nopwCluster) socket(user, database string) engine.Target {
	return engine.Target{Driver: ID, Values: map[string]string{
		fieldVia: viaSocket, fieldSocket: cl.dir, fieldPort: strconv.Itoa(cl.port),
		fieldUser: user, fieldDatabase: database,
	}}
}

func (cl *nopwCluster) network(user, database string) engine.Target {
	return engine.Target{Driver: ID, Values: map[string]string{
		fieldVia: viaNetwork, fieldHost: "127.0.0.1", fieldPort: strconv.Itoa(cl.port), fieldTLS: tlsOff,
		fieldUser: user, fieldDatabase: database,
	}}
}

// mark is where the server's log ends now.
func (cl *nopwCluster) mark(t *testing.T) int {
	t.Helper()
	b, err := os.ReadFile(cl.log)
	if err != nil {
		t.Fatal(err)
	}
	return len(b)
}

var logLine = regexp.MustCompile(`^(\d+) (?:LOG|FATAL|ERROR|WARNING|DETAIL|STATEMENT|NOTICE):\s+(.*)$`)

// backends reads the server's log from mark on and returns, for every backend
// that authorized a connection for user to database, the lines it logged,
// once each of them has logged its disconnection.
func (cl *nopwCluster) backends(t *testing.T, from int, user, database string) map[string][]string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		b, err := os.ReadFile(cl.log)
		if err != nil {
			t.Fatal(err)
		}
		lines := map[string][]string{}
		for _, line := range strings.Split(string(b[from:]), "\n") {
			if m := logLine.FindStringSubmatch(line); m != nil {
				lines[m[1]] = append(lines[m[1]], m[2])
			}
		}
		out := map[string][]string{}
		done := true
		for pid, ls := range lines {
			for _, l := range ls {
				if strings.HasPrefix(l, "connection authorized: user="+user+" database="+database+" ") {
					out[pid] = ls
					if !strings.HasPrefix(ls[len(ls)-1], "disconnection:") {
						done = false
					}
					break
				}
			}
		}
		if done || time.Now().After(deadline) {
			return out
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// nothingRan fails the test unless at least one backend authorized a
// connection for user to database since mark, and none of them ran a
// statement before it ended; it returns the method each was authenticated
// with, as the server logged it ("connection authenticated", log_connections).
func (cl *nopwCluster) nothingRan(t *testing.T, from int, user, database string) []string {
	t.Helper()
	found := cl.backends(t, from, user, database)
	if len(found) == 0 {
		t.Fatalf("the server logged no connection of %s to %s", user, database)
	}
	var methods []string
	for pid, lines := range found {
		method := ""
		for _, l := range lines {
			switch {
			case strings.HasPrefix(l, "statement:"), strings.HasPrefix(l, "execute"), strings.Contains(l, "parse"),
				strings.Contains(l, "bind"):
				t.Errorf("backend %s of %s ran something: %q", pid, user, l)
			case strings.HasPrefix(l, "connection authenticated:"):
				if i := strings.Index(l, "method="); i >= 0 {
					method, _, _ = strings.Cut(l[i+len("method="):], " ")
				}
			}
		}
		if !strings.HasPrefix(lines[len(lines)-1], "disconnection:") {
			t.Errorf("backend %s of %s did not end: %q", pid, user, lines)
		}
		methods = append(methods, method)
	}
	return methods
}

// methods returns how the server authenticated every connection of user to
// database since mark.
func (cl *nopwCluster) methods(t *testing.T, from int, user, database string) []string {
	t.Helper()
	b, err := os.ReadFile(cl.log)
	if err != nil {
		t.Fatal(err)
	}
	pids := map[string]bool{}
	var out []string
	text := string(b[from:])
	for _, line := range strings.Split(text, "\n") {
		if m := logLine.FindStringSubmatch(line); m != nil && strings.HasPrefix(m[2], "connection authorized: user="+user+" database="+database+" ") {
			pids[m[1]] = true
		}
	}
	for _, line := range strings.Split(text, "\n") {
		if m := logLine.FindStringSubmatch(line); m != nil && pids[m[1]] && strings.HasPrefix(m[2], "connection authenticated:") {
			if i := strings.Index(m[2], "method="); i >= 0 {
				method, _, _ := strings.Cut(m[2][i+len("method="):], " ")
				out = append(out, method)
			}
		}
	}
	return out
}

// TestASignInWithoutAPasswordIsRefused proves, on a private cluster of the
// lab's PostgreSQL 17, that every connection the driver makes is refused with
// CodeNoPasswordCheck when the server let it through without asking for the
// password (trust, peer), whether at Open or later (a pool or a console for
// another database whose rule differs, a pool's new connection after the rule
// changed), that nothing ran on it (the server's own log: the backend logged
// its authorization and its disconnection, and no statement), and that the
// methods that check the password (scram-sha-256, md5, password) sign in.
func TestASignInWithoutAPasswordIsRefused(t *testing.T) {
	cl := startNoPasswordCluster(t)
	ctx := context.Background()
	d := New()

	for _, cs := range []struct {
		name, user, method string
		target             func(user, database string) engine.Target
		refused            bool
	}{
		{"trust on the socket", "cdmtest_nopw_trust", "trust", cl.socket, true},
		{"trust on 127.0.0.1", "cdmtest_nopw_trust", "trust", cl.network, true},
		{"peer on the socket", "root", "peer", cl.socket, true},
		{"scram-sha-256 on the socket", "cdmtest_nopw_user", "scram-sha-256", cl.socket, false},
		{"scram-sha-256 on 127.0.0.1", "cdmtest_nopw_user", "scram-sha-256", cl.network, false},
		{"md5 on the socket", "cdmtest_nopw_md5", "md5", cl.socket, false},
		{"password on the socket", "cdmtest_nopw_pw", "password", cl.socket, false},
	} {
		from := cl.mark(t)
		s, err := d.Open(ctx, cs.target(cs.user, "cdmtest_nopw_a"), password(cl.pw[cs.user]))
		if !cs.refused {
			if err != nil {
				t.Errorf("%s: %v", cs.name, err)
				continue
			}
			_ = s.Close()
			got := cl.methods(t, from, cs.user, "cdmtest_nopw_a")
			if len(got) == 0 || got[0] != cs.method {
				t.Errorf("%s: the server authenticated by %v, want %s", cs.name, got, cs.method)
			}
			t.Logf("%s: signed in (authenticated by %q)", cs.name, got)
			continue
		}
		if s != nil {
			_ = s.Close()
			t.Errorf("%s: a session came back", cs.name)
		}
		if engine.CodeOf(err) != engine.CodeNoPasswordCheck {
			t.Errorf("%s: %v, want code %q", cs.name, err, engine.CodeNoPasswordCheck)
		}
		methods := cl.nothingRan(t, from, cs.user, "cdmtest_nopw_a")
		t.Logf("%s: the server authorized the connection (authenticated by %q); the driver answered %v", cs.name, methods, err)
		// Before 17 the server logs no line of how a trust connection was
		// authenticated (PostgreSQL 17 release notes: "Add log_connections
		// log line for trust connections").
		want := cs.method
		if want == "trust" && cl.major < 17 {
			want = ""
		}
		for _, m := range methods {
			if m != want {
				t.Errorf("%s: the server authenticated by %q, want %q", cs.name, m, want)
			}
		}
	}

	// The eighth review's L3: the password is sent in clear text only over
	// a protected connection (the socket, above); over 127.0.0.1 without
	// TLS the request is refused and the server authenticates no one.
	t.Run("the password in clear text without TLS is not sent", func(t *testing.T) {
		from := cl.mark(t)
		s, err := d.Open(ctx, cl.network("cdmtest_nopw_pw", "cdmtest_nopw_a"), password(cl.pw["cdmtest_nopw_pw"]))
		if s != nil {
			_ = s.Close()
			t.Fatal("a session came back")
		}
		if engine.CodeOf(err) != engine.CodeTLS || !strings.Contains(err.Error(), "clear text") {
			t.Errorf("%v, want code %q and a word about the clear text", err, engine.CodeTLS)
		}
		time.Sleep(200 * time.Millisecond)
		b, _ := os.ReadFile(cl.log)
		if strings.Contains(string(b[from:]), "authorized: user=cdmtest_nopw_pw") {
			t.Errorf("the server authorized the connection:\n%s", b[from:])
		}
		t.Logf("refused: %v", err)
	})

	t.Run("no password is refused before any connection", func(t *testing.T) {
		from := cl.mark(t)
		for _, secrets := range []engine.Secrets{password(""), {}, nil} {
			s, err := d.Open(ctx, cl.socket("cdmtest_nopw_trust", "cdmtest_nopw_a"), secrets)
			if s != nil {
				_ = s.Close()
				t.Error("a session came back")
			}
			if engine.CodeOf(err) != engine.CodeNoPasswordCheck {
				t.Errorf("%v, want code %q", err, engine.CodeNoPasswordCheck)
			}
		}
		time.Sleep(200 * time.Millisecond)
		b, _ := os.ReadFile(cl.log)
		if strings.Contains(string(b[from:]), "connection received") {
			t.Errorf("a connection was made:\n%s", b[from:])
		}
	})

	t.Run("the server refuses an empty password under scram-sha-256", func(t *testing.T) {
		// Behind errNoPassword: a role cannot hold the empty password
		// (startNoPasswordCluster checks it is stored as none), and a
		// sign-in with it fails under a rule that asks for the password.
		st, err := readTarget(cl.socket("cdmtest_nopw_empty", "cdmtest_nopw_a"), password(""))
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := st.connConfig("cdmtest_nopw_a", "cdmtest")
		if err != nil {
			t.Fatal(err)
		}
		conn, err := pgconn.ConnectConfig(ctx, &cfg.Config)
		if err == nil {
			_ = conn.Close(ctx)
			t.Fatal("the empty password signed in")
		}
		t.Logf("the server answered the empty password: %v", err)
	})

	t.Run("a later connection to another database is refused", func(t *testing.T) {
		s, err := d.Open(ctx, cl.socket("cdmtest_nopw_user", "cdmtest_nopw_a"), password(cl.pw["cdmtest_nopw_user"]))
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		from := cl.mark(t)
		if _, err := s.List(ctx, engine.Path{"cdmtest_nopw_b"}, ""); engine.CodeOf(err) != engine.CodeNoPasswordCheck {
			t.Errorf("a pool for cdmtest_nopw_b: %v, want code %q", err, engine.CodeNoPasswordCheck)
		}
		if c, err := s.Console(ctx, engine.Path{"cdmtest_nopw_b"}); engine.CodeOf(err) != engine.CodeNoPasswordCheck {
			if c != nil {
				_ = c.Close()
			}
			t.Errorf("a console in cdmtest_nopw_b: %v, want code %q", err, engine.CodeNoPasswordCheck)
		}
		if methods := cl.nothingRan(t, from, "cdmtest_nopw_user", "cdmtest_nopw_b"); len(methods) != 2 {
			t.Errorf("the server authorized %d connections to cdmtest_nopw_b, want 2 (the pool's, the console's)", len(methods))
		}
		// The session's own database still works.
		if _, err := s.List(ctx, engine.Path{"cdmtest_nopw_a"}, ""); err != nil {
			t.Errorf("the session's own database: %v", err)
		}
	})

	t.Run("a new connection after the rule changed is refused", func(t *testing.T) {
		s, err := d.Open(ctx, cl.socket("cdmtest_nopw_user", "cdmtest_nopw_a"), password(cl.pw["cdmtest_nopw_user"]))
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		cl.rules(t, "local cdmtest_nopw_a cdmtest_nopw_user trust\n")
		defer cl.rules(t, "")
		// The pool checks a connection idle for more than a second before
		// handing it out (pgxpool), and the restart ended them all.
		time.Sleep(1500 * time.Millisecond)
		from := cl.mark(t)
		if _, err := s.Activity(ctx); engine.CodeOf(err) != engine.CodeNoPasswordCheck {
			t.Errorf("Activity: %v, want code %q", err, engine.CodeNoPasswordCheck)
		}
		if err := s.Stop(ctx, "1-1-1"); engine.CodeOf(err) != engine.CodeNoPasswordCheck {
			t.Errorf("Stop: %v, want code %q", err, engine.CodeNoPasswordCheck)
		}
		if c, err := s.Console(ctx, nil); engine.CodeOf(err) != engine.CodeNoPasswordCheck {
			if c != nil {
				_ = c.Close()
			}
			t.Errorf("a console: %v, want code %q", err, engine.CodeNoPasswordCheck)
		}
		if methods := cl.nothingRan(t, from, "cdmtest_nopw_user", "cdmtest_nopw_a"); len(methods) < 3 {
			t.Errorf("the server authorized %d connections, want at least 3", len(methods))
		}
	})
}

// noPasswordLogins are the sign-ins the conformance suite must see refused:
// the lab's sign-in without a password, and, on a private cluster, trust on
// 127.0.0.1 and peer on the socket (the lab's own cluster has no rule that lets
// the lab's system user in without a password).
func noPasswordLogins(login engine.Target) func(t *testing.T) []conformance.Login {
	return func(t *testing.T) []conformance.Login {
		cl := startNoPasswordCluster(t)
		return []conformance.Login{
			{Target: login, Secrets: password("")},
			{Target: login, Secrets: engine.Secrets{}},
			{Target: cl.network("cdmtest_nopw_trust", "cdmtest_nopw_a"), Secrets: password(cl.pw["cdmtest_nopw_trust"])},
			{Target: cl.socket("root", "cdmtest_nopw_a"), Secrets: password(cl.pw["root"])},
		}
	}
}
