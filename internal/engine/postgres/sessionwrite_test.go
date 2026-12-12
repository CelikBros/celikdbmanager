package postgres

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

const (
	sessionWritePort = 55487
	encodingsPort    = 55489
)

// TestEveryReadAndSessionStatementOfPostgreSQLRunsReadOnlyOrCannotEvaluate
// holds the table of readOnlyRun's comment: every kind the classifier classes
// a read or a change of the session either runs in the console's read-only
// transaction or evaluates no expression; what may do anything is asked.
func TestEveryReadAndSessionStatementOfPostgreSQLRunsReadOnlyOrCannotEvaluate(t *testing.T) {
	for _, c := range []struct {
		text     string
		effect   engine.Effect
		readOnly bool
	}{
		{"SELECT 1", engine.EffectRead, true},
		{"(SELECT 1)", engine.EffectRead, true},
		{"VALUES (1)", engine.EffectRead, true},
		{"TABLE t", engine.EffectRead, true},
		{"WITH x AS (SELECT 1) SELECT * FROM x", engine.EffectRead, true},
		{"EXPLAIN SELECT 1", engine.EffectRead, true},
		{"SHOW search_path", engine.EffectRead, true},
		{"SELECT pg_advisory_lock(1), w()", engine.EffectSession, true},
		{"(SELECT pg_advisory_lock(1), w())", engine.EffectSession, true},
		{"((SELECT set_config('cdm.a', 'b', false), w()))", engine.EffectSession, true},
		{"EXPLAIN SELECT pg_advisory_lock(1), w()", engine.EffectSession, true},
		{"VALUES (set_config('cdm.a', 'b', false), w())", engine.EffectSession, true},
		{"WITH x AS (SELECT w()) SELECT pg_advisory_lock(1) FROM x", engine.EffectSession, true},
		{"DECLARE c CURSOR WITH HOLD FOR SELECT w()", engine.EffectSession, true},
		{"DECLARE c CURSOR FOR SELECT w()", engine.EffectSession, false},
		{"FETCH 10 FROM c", engine.EffectSession, false},
		{"MOVE NEXT IN c", engine.EffectSession, false},
		{"CLOSE c", engine.EffectSession, false},
		{"SET search_path = a", engine.EffectSession, false},
		{"SET LOCAL statement_timeout = 1000", engine.EffectSession, false},
		{"RESET search_path", engine.EffectSession, false},
		{"SET ROLE r", engine.EffectSession, false},
		{"SET TRANSACTION READ ONLY", engine.EffectSession, false},
		{"LISTEN x", engine.EffectSession, false},
		{"UNLISTEN *", engine.EffectSession, false},
		{"DEALLOCATE ALL", engine.EffectSession, false},
		{"DISCARD PLANS", engine.EffectSession, false},
		{"DO $$BEGIN PERFORM w(); END$$", engine.EffectUnknown, false},
		{"CALL p()", engine.EffectUnknown, false},
		{"PREPARE s AS SELECT w()", engine.EffectUnknown, false},
		{"EXECUTE s", engine.EffectUnknown, false},
		{"EXPLAIN ANALYZE SELECT w()", engine.EffectUnknown, false},
		{"COPY (SELECT w()) TO STDOUT", engine.EffectUnknown, false},
		{"SELECT set_config(name, 'x', false) FROM t", engine.EffectUnknown, false},
	} {
		sts := statements(c.text, reading{})
		if len(sts) != 1 {
			t.Fatalf("%q splits into %d", c.text, len(sts))
		}
		if got := sts[0].Effect; got != c.effect {
			t.Errorf("%q is classed %s, want %s", c.text, effectNames[got], effectNames[c.effect])
			continue
		}
		if got := readOnlyRun(sts[0]); got != c.readOnly {
			t.Errorf("%q (%s): runs read-only %v, want %v", c.text, effectNames[c.effect], got, c.readOnly)
		}
	}
}

// TestAQueryInParenthesesThatWritesIsAsked proves on a private cluster the
// second review's case: a query that a call of an advisory lock or of
// set_config makes a change of the session, whose first token is not SELECT,
// runs in the console's read-only transaction; a writing function beside the
// call is refused there and changes nothing, the text is then classed
// unknown, and confirmed it writes.
func TestAQueryInParenthesesThatWritesIsAsked(t *testing.T) {
	if os.Getenv("CDM_LAB_PG_HOST") == "" && os.Getenv("CDM_LAB_REQUIRED") == "" {
		t.Skip("no lab engine: run lab/conformance.sh")
	}
	cl := startCluster(t, "cdmtest_sw_", sessionWritePort, "UTF8")
	s := cl.open(t)
	c := openIn(t, s, nil)
	must(t, c, "CREATE TABLE t (n int)")
	must(t, c, "CREATE FUNCTION w_table() RETURNS int LANGUAGE sql AS 'INSERT INTO public.t VALUES (1) RETURNING n'")
	count := func() string { return must(t, c, "SELECT count(*) FROM t")[0] }
	for _, text := range []string{
		"(SELECT pg_advisory_lock(1), w_table())",
		"((SELECT set_config('cdmtest.a', 'b', false), w_table()))",
	} {
		st := split1(t, c, text)
		if st.Effect != engine.EffectSession {
			t.Errorf("%q is classed %s, want session", text, effectNames[st.Effect])
			continue
		}
		before := count()
		_, _, _, err := outcomeOf(c, st)
		var e *engine.Error
		if !errors.As(err, &e) || e.State != "25006" {
			t.Errorf("%q: %v, want the read-only transaction's refusal (25006)", text, err)
		}
		if after := count(); after != before {
			t.Errorf("%q: the rows went from %s to %s", text, before, after)
		}
		if c.InTransaction() {
			t.Errorf("%q: the console is left in a transaction", text)
		}
		again := split1(t, c, text)
		if again.Effect != engine.EffectUnknown {
			t.Errorf("%q: run again, classed %s, want unknown", text, effectNames[again.Effect])
			continue
		}
		if _, _, _, err := outcomeOf(c, again); err != nil {
			t.Errorf("%q: confirmed: %v", text, err)
		}
		if after := count(); after == before {
			t.Errorf("%q: confirmed, it wrote nothing (%s)", text, after)
		}
		t.Logf("%q: refused (%s), then confirmed: %s -> %s rows", text, e.State, before, count())
	}
	must(t, c, "SELECT pg_advisory_unlock_all()")
}

// TestAStoredDefaultWithNoUTF8FormKeepsTheConsoleShut proves defaultsReportable
// for databases whose encoding is neither UTF8 nor SQL_ASCII, on a private
// cluster of 16 or 17 with the server's log of connections. It never runs on
// 18 or later: no default the server could not report is ever stored on such
// a server, and 18 is proven by what is not sent, with the version taken as
// 18 for the guard alone.
//
// Each default is stored through a client of the database's own encoding,
// as its owner may: in a WIN1252 database the bytes 0x81 0x41 as the search
// path (0x81 has no UTF-8 form, and a single-byte database stores it
// unchecked), in a LATIN1 database 0xE9 0x41 ("éA"); and, through a client of
// UTF-8, a default of the user for every database that holds "ā", whose
// UTF-8 bytes 0xC4 0x81 are checked in the database it was stored from and
// read as WIN1252 in a WIN1252 database. A MULE_INTERNAL database, which no
// conversion to UTF8 reaches, holds a default of plain ASCII.
//
// What the server answers before 18: a console opens in every database, and
// in the WIN1252 one the server refuses to send the stored value (SHOW gives
// 22P05). With the version taken as 18: the WIN1252 and the MULE_INTERNAL
// databases are refused with errDefaultNotUTF8, and the log shows no
// connection to them; the LATIN1 and the UTF8 ones open; once the WIN1252
// database's own default is reset, a console there with only the user's
// default is still refused, and once that is reset too it opens.
func TestAStoredDefaultWithNoUTF8FormKeepsTheConsoleShut(t *testing.T) {
	if os.Getenv("CDM_LAB_PG_HOST") == "" && os.Getenv("CDM_LAB_REQUIRED") == "" {
		t.Skip("no lab engine: run lab/conformance.sh")
	}
	if major := labMajor(t); major >= 18 {
		t.Skipf("the lab server is %d: no default without a UTF-8 form is ever stored on 18 or later", major)
	}
	cl := startCluster(t, "cdmtest_enc_", encodingsPort, "UTF8", "log_connections=on")
	if cl.major >= 18 {
		t.Fatalf("the private cluster is %d", cl.major)
	}
	s := cl.open(t)
	admin := openIn(t, s, nil)
	ctx := context.Background()
	const win, latin, mule, utf = "cdmtest_enc_w", "cdmtest_enc_l", "cdmtest_enc_m", "cdmtest_enc_u"
	for db, encoding := range map[string]string{win: "WIN1252", latin: "LATIN1", mule: "MULE_INTERNAL", utf: "UTF8"} {
		must(t, admin, "CREATE DATABASE "+db+" ENCODING '"+encoding+"' LC_COLLATE 'C' LC_CTYPE 'C' TEMPLATE template0")
	}
	// store sends text as its bytes, through a client of the database's
	// encoding: the server converts nothing and checks only that the bytes
	// are of that encoding.
	store := func(db, encoding, text string) {
		t.Helper()
		cfg, err := pgconn.ParseConfig("host=" + cl.dir + " port=" + strconv.Itoa(cl.port) + " dbname=" + db + " user=" + cl.user)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Password = cl.password
		cfg.RuntimeParams["client_encoding"] = encoding
		conn, err := pgconn.ConnectConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close(context.Background())
		if _, err := conn.Exec(ctx, text).ReadAll(); err != nil {
			t.Fatalf("%s through a client of %s: %v", db, encoding, err)
		}
	}
	store(win, "WIN1252", "ALTER DATABASE "+win+" SET search_path = '\x81A'")
	store(latin, "LATIN1", "ALTER DATABASE "+latin+" SET search_path = '\xe9A'")
	must(t, admin, "ALTER DATABASE "+mule+" SET cdmtest.v = 'a'")
	user := quote(cl.user)
	must(t, admin, "ALTER ROLE "+user+" SET cdmtest.v = 'ā'")
	stored := must(t, admin, "SELECT string_agg(encode(replace(c, chr(92), chr(92) || chr(92))::bytea, 'hex'), ' ') FROM pg_db_role_setting, unnest(setconfig) c")
	t.Logf("stored, as bytes: %s", stored[0])
	// The server keeps a search path quoted: search_path="<bytes>".
	if !strings.Contains(stored[0], "7365617263685f706174683d22814122") || !strings.Contains(stored[0], "7365617263685f706174683d22e94122") ||
		!strings.Contains(stored[0], "63646d746573742e763dc481") {
		t.Fatalf("the defaults are not stored as sent: %s", stored[0])
	}

	open := func(db string) (engine.Console, error) {
		c, err := s.Console(ctx, engine.Path{db})
		if c != nil {
			t.Cleanup(func() { _ = c.Close() })
		}
		return c, err
	}
	// What the server answers before 18.
	ses := s.(*session)
	for _, db := range []string{win, latin, mule, utf} {
		if err := ses.defaultsReportable(ctx, db); err != nil {
			t.Errorf("on %d the guard read %s: %v, want nothing read", cl.major, db, err)
		}
	}
	for _, db := range []string{win, latin, utf} {
		c, err := open(db)
		if err != nil {
			t.Errorf("on %d a console in %s: %v", cl.major, db, err)
			continue
		}
		for _, setting := range []string{"search_path", "cdmtest.v"} {
			cells, _, _, err := outcomeOf(c, split1(t, c, "SHOW "+setting))
			var e *engine.Error
			state := ""
			if errors.As(err, &e) {
				state = e.State
			}
			t.Logf("on %d, in %s, SHOW %s: %q %s", cl.major, db, setting, cells, state)
			if want := db == win; (state == "22P05") != want {
				t.Errorf("on %d, in %s, SHOW %s: %v, want the server's 22P05 %v", cl.major, db, setting, err, want)
			}
		}
	}

	// The guard with the version taken as 18.
	saved := ses.server.Version
	ses.server.Version = "18.0"
	defer func() { ses.server.Version = saved }()
	connections := func(db string) int {
		t.Helper()
		time.Sleep(300 * time.Millisecond)
		b, err := os.ReadFile(filepath.Join(cl.dir, "log"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(b), "database="+db)
	}
	if connections(win) == 0 {
		t.Fatal("the cluster logs no connection with its database")
	}
	refused := func(db string) {
		t.Helper()
		before := connections(db)
		if err := ses.defaultsReportable(ctx, db); err != errDefaultNotUTF8 {
			t.Errorf("the guard on %s: %v, want errDefaultNotUTF8", db, err)
		}
		if _, err := open(db); engine.CodeOf(err) != engine.CodeNotSupported || err.Error() != errDefaultNotUTF8.Error() {
			t.Errorf("a console in %s taken as 18: %v, want errDefaultNotUTF8", db, err)
		}
		if after := connections(db); after != before {
			t.Errorf("the refusals made %d connections to %s", after-before, db)
		}
	}
	refused(win)
	refused(mule)
	for _, db := range []string{latin, utf} {
		if err := ses.defaultsReportable(ctx, db); err != nil {
			t.Errorf("the guard on %s: %v, want it to pass", db, err)
		}
		if _, err := open(db); err != nil {
			t.Errorf("a console in %s taken as 18: %v", db, err)
		}
	}
	// The user's default alone, in its UTF-8 bytes, is what has no form in
	// WIN1252 once the database's own is reset.
	must(t, admin, "ALTER DATABASE "+win+" RESET ALL")
	refused(win)
	must(t, admin, "ALTER ROLE "+user+" RESET ALL")
	if _, err := open(win); err != nil {
		t.Errorf("a console in %s with no default left, taken as 18: %v", win, err)
	}
}
