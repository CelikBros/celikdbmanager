package postgres

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"io"
	"math/big"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The tests in this file prove what the eighth independent review of 4
// December 2026 found in the drivers, and what was built after it. Those that
// need a private cluster start one under /tmp/cdmtest_fix8e_*.

const fix8Port = 55475

// standIn is a server that speaks the start of the protocol ("Message Flow",
// "Start-up"; "Message Formats") and asks for the password in clear text
// (AuthenticationCleartextPassword), as a server standing in for the real one
// would. With withTLS it accepts an SSLRequest with a certificate of its own,
// which no authority signed. It returns its address and what the client sent
// after the start-up, once the client has gone.
func standIn(t *testing.T, withTLS bool) (string, func() []byte) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var cert tls.Certificate
	if withTLS {
		key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "127.0.0.1"},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		cert = tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	}
	got := make(chan []byte, 1)
	go func() {
		defer l.Close()
		raw, err := l.Accept()
		if err != nil {
			got <- nil
			return
		}
		defer raw.Close()
		_ = raw.SetDeadline(time.Now().Add(3 * time.Second))
		var c net.Conn = raw
		message := func() []byte {
			var n uint32
			if binary.Read(c, binary.BigEndian, &n) != nil || n < 4 || n > 1<<16 {
				return nil
			}
			b := make([]byte, n-4)
			_, _ = io.ReadFull(c, b)
			return b
		}
		first := message()
		if len(first) == 4 && binary.BigEndian.Uint32(first) == 80877103 {
			if !withTLS {
				_, _ = c.Write([]byte("N"))
			} else {
				_, _ = c.Write([]byte("S"))
				c = tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{cert}})
			}
			message()
		}
		_, _ = c.Write([]byte{'R', 0, 0, 0, 8, 0, 0, 0, 3})
		var all bytes.Buffer
		_, _ = io.Copy(&all, c)
		got <- all.Bytes()
	}()
	return l.Addr().String(), func() []byte {
		select {
		case b := <-got:
			return b
		case <-time.After(15 * time.Second):
			t.Fatal("the stand-in server never finished")
			return nil
		}
	}
}

// TestACleartextPasswordGoesOnlyOverAProtectedConnection proves the eighth
// review's L3 closed: over a network connection without TLS, and over TLS
// whose certificate is not verified (the form's "encrypt"), a server that asks
// for the password in clear text gets nothing, and the sign-in is refused with
// the TLS code and a message that says what to do. A local socket and TLS
// with the certificate verified are the connections that accept the exchange
// (protected). With the exchange allowed, the same stand-in reads the
// password, so the test proves something.
func TestACleartextPasswordGoesOnlyOverAProtectedConnection(t *testing.T) {
	const secret = "cdmtest-fix8e-the-password"
	for _, mode := range []string{tlsOff, tlsEncrypt} {
		addr, sent := standIn(t, mode == tlsEncrypt)
		host, port, _ := net.SplitHostPort(addr)
		target := engine.Target{Driver: ID, Values: map[string]string{
			fieldVia: viaNetwork, fieldHost: host, fieldPort: port, fieldTLS: mode, fieldUser: "u", fieldDatabase: "d",
		}}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		s, err := New().Open(ctx, target, password(secret))
		cancel()
		if s != nil {
			_ = s.Close()
		}
		if b := sent(); bytes.Contains(b, []byte(secret)) {
			t.Errorf("TLS %s: the password went to the stand-in server in clear text", mode)
		}
		if engine.CodeOf(err) != engine.CodeTLS || !strings.Contains(err.Error(), "clear text") {
			t.Errorf("TLS %s: %v, want code %s and a message about the clear text", mode, err, engine.CodeTLS)
		}
	}

	for _, c := range []struct {
		values    map[string]string
		protected bool
	}{
		{map[string]string{fieldVia: viaSocket, fieldSocket: "/run/postgresql"}, true},
		{map[string]string{fieldVia: viaNetwork, fieldHost: "db.example", fieldTLS: tlsVerify}, true},
		{map[string]string{fieldVia: viaNetwork, fieldHost: "db.example", fieldTLS: tlsEncrypt}, false},
		{map[string]string{fieldVia: viaNetwork, fieldHost: "db.example", fieldTLS: tlsOff}, false},
	} {
		c.values[fieldUser], c.values[fieldPort], c.values[fieldDatabase] = "u", "5432", "d"
		st, err := readTarget(engine.Target{Driver: ID, Values: c.values}, password(secret))
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := pgconn.ParseConfig(placeholder)
		if err != nil {
			t.Fatal(err)
		}
		st.fill(cfg, "d", "a")
		if got := strings.Contains(cfg.RequireAuth, "password"); got != c.protected || !strings.Contains(cfg.RequireAuth, "scram-sha-256") {
			t.Errorf("%v: require_auth %q", c.values, cfg.RequireAuth)
		}
	}

	// The control: the exchange allowed, as over a protected connection.
	addr, sent := standIn(t, false)
	host, port, _ := net.SplitHostPort(addr)
	st, err := readTarget(engine.Target{Driver: ID, Values: map[string]string{
		fieldVia: viaNetwork, fieldHost: host, fieldPort: port, fieldTLS: tlsOff, fieldUser: "u", fieldDatabase: "d",
	}}, password(secret))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgconn.ParseConfig(placeholder)
	if err != nil {
		t.Fatal(err)
	}
	st.fill(cfg, "d", "a")
	cfg.RequireAuth = "password,md5,scram-sha-256"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if conn, err := pgconn.ConnectConfig(ctx, cfg); err == nil {
		_ = conn.Close(ctx)
	}
	if b := sent(); !bytes.Contains(b, []byte(secret)) {
		t.Fatal("with the exchange allowed the stand-in server read nothing: the test proves nothing")
	}
}

// TestTheEighthReviewsStatementsAsk proves on a private cluster, as its
// superuser, what the eighth review's C2, H1 and H2 and its surviving mutation
// did on the server, and that each of those statements now asks:
//   - a name qualified with the database as well (postgres.pg_catalog....)
//     wrote into the catalogue, made a plain role a member of a superuser
//     role, renamed, moved and replaced built-in functions and made a table in
//     the information schema; CREATE TABLE IF NOT EXISTS put a table there too;
//   - CREATE OR REPLACE VIEW dropped security_invoker, and a role refused the
//     table read it through the view; CREATE OR REPLACE TRIGGER switched a
//     disabled trigger on;
//   - with standard_conforming_strings off, 'pg\137catalog' names
//     pg_catalog in a search path.
func TestTheEighthReviewsStatementsAsk(t *testing.T) {
	cl := startCluster(t, "cdmtest_fix8e_", fix8Port, "UTF8")
	c := openIn(t, cl.open(t), nil)
	must(t, c, "CREATE ROLE cdmtest_fix8e_plain NOLOGIN")
	must(t, c, "CREATE ROLE cdmtest_fix8e_super SUPERUSER NOLOGIN")

	// C2 and H1: the database's name in front of a system schema.
	asks(t, c, "INSERT INTO postgres.pg_catalog.pg_auth_members (oid, roleid, member, grantor, admin_option, inherit_option, set_option) "+
		"VALUES (990001, 'cdmtest_fix8e_super'::regrole, 'cdmtest_fix8e_plain'::regrole, 10, false, true, true)")
	if got := one(t, c, "SELECT pg_has_role('cdmtest_fix8e_plain', 'cdmtest_fix8e_super', 'MEMBER')::text"); got != "true" {
		t.Errorf("the plain role is not a member of the superuser role: %s", got)
	}
	asks(t, c, "INSERT INTO postgres.information_schema.sql_features VALUES ('X1', 'cdmtest', '', '', 'NO', NULL, NULL)")
	asks(t, c, "ALTER FUNCTION postgres.pg_catalog.lower(text) RENAME TO cdmtest_lower")
	if got := one(t, c, "SELECT count(*)::text FROM pg_proc WHERE proname = 'cdmtest_lower' AND pronamespace = 'pg_catalog'::regnamespace"); got != "1" {
		t.Errorf("lower was not renamed: %s", got)
	}
	asks(t, c, "ALTER FUNCTION postgres.pg_catalog.length(text) SET SCHEMA public")
	if got := one(t, c, "SELECT pronamespace::regnamespace::text FROM pg_proc WHERE proname = 'length' AND proargtypes = '25'"); got != "public" {
		t.Errorf("length(text) was not moved: %s", got)
	}
	asks(t, c, "CREATE OR REPLACE FUNCTION postgres.pg_catalog.upper(text) RETURNS text LANGUAGE sql AS 'SELECT ''cdmtest'''")
	if got := one(t, c, "SELECT pg_catalog.upper('a')"); got != "cdmtest" {
		t.Errorf("the built-in upper was not replaced: %s", got)
	}
	asks(t, c, "COMMENT ON FUNCTION postgres.pg_catalog.abs(int4) IS 'cdmtest'")
	asks(t, c, `UPDATE "postgres"."pg_catalog"."pg_authid" SET rolcreatedb = true WHERE rolname = 'cdmtest_fix8e_plain'`)
	asks(t, c, "CREATE TABLE postgres.information_schema.cdmtest_t (a int)")
	asks(t, c, "CREATE TABLE IF NOT EXISTS information_schema.cdmtest_x (a int)")
	asks(t, c, "CREATE MATERIALIZED VIEW IF NOT EXISTS information_schema.cdmtest_mv AS SELECT 1")
	if got := one(t, c, "SELECT count(*)::text FROM pg_class WHERE relname LIKE 'cdmtest%' AND relnamespace = 'information_schema'::regnamespace"); got != "3" {
		t.Errorf("the tables were not made in the information schema: %s", got)
	}

	// The surviving mutation: a backslash in a search path's string.
	must(t, c, "SET standard_conforming_strings = off")
	asks(t, c, `SET search_path = 'pg\137catalog'`)
	if got := one(t, c, "SELECT current_setting('search_path')"); got != "pg_catalog" {
		t.Errorf("the escape did not name pg_catalog: %s", got)
	}
	must(t, c, "RESET search_path")
	must(t, c, "RESET standard_conforming_strings")

	// H2: CREATE OR REPLACE VIEW drops security_invoker.
	for _, st := range []string{
		"CREATE ROLE cdmtest_fix8e_reader NOLOGIN",
		"CREATE TABLE public.secret (v text)", "INSERT INTO public.secret VALUES ('hidden')",
		"CREATE VIEW public.v WITH (security_invoker = true) AS SELECT v FROM public.secret",
		"GRANT SELECT ON public.v TO cdmtest_fix8e_reader",
	} {
		must(t, c, st)
	}
	readAs := func() string {
		must(t, c, "SET ROLE cdmtest_fix8e_reader")
		defer must(t, c, "RESET ROLE")
		if err := try(c, "SELECT v FROM public.v"); err != nil {
			return "refused"
		}
		return one(t, c, "SELECT v FROM public.v")
	}
	if got := readAs(); got != "refused" {
		t.Fatalf("the reader reads %q through the invoker's view: the test proves nothing", got)
	}
	asks(t, c, "CREATE OR REPLACE VIEW public.v AS SELECT v FROM public.secret")
	if got := readAs(); got != "hidden" {
		t.Errorf("after CREATE OR REPLACE VIEW the reader reads %q", got)
	} else {
		t.Logf("after CREATE OR REPLACE VIEW the reader reads %q", got)
	}

	// H2: CREATE OR REPLACE TRIGGER switches a disabled trigger on.
	for _, st := range []string{
		"CREATE TABLE public.tg (a int)",
		"CREATE FUNCTION public.tf() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END'",
		"CREATE TRIGGER g BEFORE INSERT ON public.tg FOR EACH ROW EXECUTE FUNCTION public.tf()",
		"ALTER TABLE public.tg DISABLE TRIGGER g",
	} {
		must(t, c, st)
	}
	asks(t, c, "CREATE OR REPLACE TRIGGER g BEFORE INSERT ON public.tg FOR EACH ROW EXECUTE FUNCTION public.tf()")
	if got := one(t, c, "SELECT tgenabled::text FROM pg_trigger WHERE tgname = 'g'"); got != "O" {
		t.Errorf("the replaced trigger is %q, want switched on (O)", got)
	}

	// What CREATE OR REPLACE of a function, a procedure, an aggregate and a
	// rule keeps and resets (create): they keep their class.
	for _, st := range []string{
		"CREATE FUNCTION public.f() RETURNS text LANGUAGE sql SECURITY DEFINER SET work_mem = '8MB' AS 'SELECT v FROM public.secret'",
		"GRANT EXECUTE ON FUNCTION public.f() TO cdmtest_fix8e_reader",
		"CREATE TABLE public.rl (x text)", "CREATE RULE r AS ON INSERT TO public.tg DO ALSO INSERT INTO public.rl VALUES ('r1')",
		"ALTER TABLE public.tg DISABLE RULE r",
	} {
		must(t, c, st)
	}
	for _, text := range []string{
		"CREATE OR REPLACE FUNCTION public.f() RETURNS text LANGUAGE sql AS 'SELECT ''new'''",
		"CREATE OR REPLACE RULE r AS ON INSERT TO public.tg DO ALSO INSERT INTO public.rl VALUES ('r2')",
	} {
		if e := effectOf(t, text); e != engine.EffectStructure {
			t.Errorf("%q is classed %s, want a change of structure", text, effectNames[e])
		}
		must(t, c, text)
	}
	if got := one(t, c, "SELECT prosecdef::text || ' ' || coalesce(proconfig::text, '-') || ' ' || proacl::text FROM pg_proc WHERE proname = 'f'"); !strings.HasPrefix(got, "false - ") || !strings.Contains(got, "cdmtest_fix8e_reader=X") {
		t.Errorf("after CREATE OR REPLACE FUNCTION: %s, want SECURITY DEFINER and SET gone and the grant kept", got)
	}
	if got := one(t, c, "SELECT ev_enabled::text FROM pg_rewrite WHERE rulename = 'r'"); got != "D" {
		t.Errorf("the replaced rule is %q, want still disabled (D)", got)
	}
}

// TestADomainIsComparedAsAColumnOfItsBase proves the eighth review's M2
// closed: a filter on a domain over a type that takes a modifier answers the
// rows the same filter on a column of the base type answers, for every such
// base type and every comparison. The review's run: over bit(8), = 10000000
// also matched 11111111; over char(5), = abcde also matched axxxx.
func TestADomainIsComparedAsAColumnOfItsBase(t *testing.T) {
	cl := startCluster(t, "cdmtest_fix8e_", fix8Port, "UTF8")
	s := cl.open(t)
	c := openIn(t, s, nil)
	cases := []struct {
		base, a, b, literal string
	}{
		{"char(5)", "abcde", "axxxx", "abcde"},
		{"varchar(5)", "abcde", "axxxx", "abcdefg"},
		{"bit(8)", "10000000", "11111111", "10000000"},
		{"varbit(8)", "1000", "11111111", "1000"},
		{"numeric(5,2)", "1.24", "1.20", "1.239"},
		{"time(0)", "10:00:01", "10:00:00", "10:00:00.6"},
		{"timestamp(0)", "2024-01-01 10:00:01", "2024-01-01 10:00:00", "2024-01-01 10:00:00.6"},
		{"timestamptz(0)", "2024-01-01 10:00:01+00", "2024-01-01 10:00:00+00", "2024-01-01 10:00:00.6+00"},
		{"interval day to second(0)", "1 day 00:00:01", "1 day", "1 day 00:00:00.6"},
		{"interval year", "1 year", "2 years", "1 year 3 months"},
	}
	ctx := context.Background()
	for i, cs := range cases {
		table := "t" + strconv.Itoa(i)
		for _, st := range []string{
			"CREATE DOMAIN d" + strconv.Itoa(i) + " AS " + cs.base,
			"CREATE TABLE " + table + " (id int PRIMARY KEY, plain " + cs.base + ", dom d" + strconv.Itoa(i) + ")",
			"INSERT INTO " + table + " VALUES (1, '" + cs.a + "', '" + cs.a + "'), (2, '" + cs.b + "', '" + cs.b + "')",
		} {
			must(t, c, st)
		}
		ref := engine.Ref{Path: engine.Path{"postgres", "public"}, Kind: engine.KindTable, Name: table}
		ids := func(column string, op engine.Operator) string {
			rows, err := s.Read(ctx, engine.ReadRequest{Relation: ref, Filter: []engine.Condition{{Column: column, Op: op, Value: cs.literal}},
				Sort: []engine.Order{{Column: "id"}}, Limits: fix7Limits})
			if err != nil {
				return "error: " + err.Error()
			}
			defer rows.Close()
			var out []string
			for rows.Next(ctx) {
				out = append(out, rows.Row()[0].Text)
			}
			return strings.Join(out, ",")
		}
		for _, op := range []engine.Operator{engine.OpEqual, engine.OpNotEqual, engine.OpLess, engine.OpLessOrEqual,
			engine.OpGreater, engine.OpGreaterOrEqual} {
			if plain, dom := ids("plain", op), ids("dom", op); plain != dom {
				t.Errorf("over %s, comparison %d with %q: the domain reads rows [%s], the base type [%s]", cs.base, op, cs.literal, dom, plain)
			}
		}
	}
}

// TestTheSortNamesTheTablesColumn proves the eighth review's L1 closed: a
// column named as a column of the driver's select list (case, convert_to,
// coalesce, bytea, int8, bool) or as a function the read calls is sorted by
// its own values, page by page, beside a binary and a text column and alone.
func TestTheSortNamesTheTablesColumn(t *testing.T) {
	cl := startCluster(t, "cdmtest_fix8e_", fix8Port, "UTF8")
	s := cl.open(t)
	c := openIn(t, s, nil)
	ctx := context.Background()
	names := []string{"case", "convert_to", "coalesce", "bytea", "int8", "bool", "format", "left", "octet_length",
		"char_length", "num_nulls", "text"}
	for i, name := range names {
		for _, extra := range []string{"", ", b bytea, v text"} {
			table := "s" + strconv.Itoa(i) + map[string]string{"": "a", ", b bytea, v text": "b"}[extra]
			must(t, c, "CREATE TABLE "+table+" ("+quote(name)+" int PRIMARY KEY"+extra+")")
			must(t, c, "INSERT INTO "+table+" ("+quote(name)+") SELECT g FROM generate_series(1, 12) g ORDER BY random()")
			ref := engine.Ref{Path: engine.Path{"postgres", "public"}, Kind: engine.KindTable, Name: table}
			for _, sort := range [][]engine.Order{nil, {{Column: name}}, {{Column: name, Descending: true}}} {
				var got []string
				for offset := int64(0); offset < 12; offset += 5 {
					rows, err := s.Read(ctx, engine.ReadRequest{Relation: ref, Sort: sort, Offset: offset,
						Limits: engine.Limits{Timeout: fix7Limits.Timeout, MaxRows: 5, MaxCellBytes: 100}})
					if err != nil {
						t.Errorf("%s %v: %v", table, sort, err)
						break
					}
					for rows.Next(ctx) {
						got = append(got, rows.Row()[0].Text)
					}
					_ = rows.Close()
				}
				want := "1,2,3,4,5,6,7,8,9,10,11,12"
				if len(sort) == 1 && sort[0].Descending {
					want = "12,11,10,9,8,7,6,5,4,3,2,1"
				}
				if strings.Join(got, ",") != want {
					t.Errorf("column %q of %s sorted %v reads %s", name, table, sort, strings.Join(got, ","))
				}
			}
		}
	}
}
