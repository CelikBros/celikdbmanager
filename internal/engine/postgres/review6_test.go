package postgres

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// The tests in this file prove on the lab's engine what the sixth independent
// review of 4 December 2026 found in the drivers, and what was built after it.
// Those that need a private cluster start one under /tmp/cdmtest_fix6e_*.

const fix6Port = 55496

// openDB opens a session of the cluster's superuser signed in to database.
func (c cluster) openDB(t *testing.T, database string) engine.Session {
	t.Helper()
	s, err := New().Open(context.Background(), engine.Target{Driver: ID, Values: map[string]string{
		fieldVia: viaSocket, fieldSocket: c.dir, fieldPort: strconv.Itoa(c.port),
		fieldUser: c.user, fieldDatabase: database,
	}}, password(c.password))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// driverWords are the words of every string constant in the package's own code
// (not its tests): every name the driver's texts could look up in a search
// path is among them, together with words of its messages, which only make
// the trap larger.
func driverWords(t *testing.T) []string {
	t.Helper()
	word := regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)
	seen := map[string]bool{}
	for file, src := range codeFiles(t) {
		f, err := parser.ParseFile(gotoken.NewFileSet(), file, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == gotoken.STRING {
				if text, err := strconv.Unquote(lit.Value); err == nil {
					for _, w := range word.FindAllString(text, -1) {
						seen[strings.ToLower(w)] = true
					}
				}
			}
			return true
		})
	}
	var out []string
	for w := range seen {
		out = append(out, w)
	}
	sort.Strings(out)
	return out
}

// trapObjects makes, in the schema trap, a function, an aggregate, an
// operator, a relation and a type of the same name and arguments as every one
// of pg_catalog the driver's words name (every operator of pg_catalog, whatever
// its name), each of which writes its name to trap.log and calls
// nextval('trap.hits') when it is reached. What cannot be made so (a function
// of type internal or "any", for one) is counted in trap.skipped.
const trapObjects = `DO $do$
DECLARE
	r record;
	body text;
BEGIN
	FOR r IN SELECT p.oid, p.proname, p.prokind, p.proretset, pg_catalog.pg_get_function_arguments(p.oid) AS args,
			pg_catalog.pg_get_function_result(p.oid) AS res
		FROM pg_catalog.pg_proc p
		WHERE p.pronamespace OPERATOR(pg_catalog.=) 'pg_catalog'::pg_catalog.regnamespace
			AND p.proname OPERATOR(pg_catalog.=) ANY (SELECT w::pg_catalog.name FROM trap.words)
			AND p.prokind OPERATOR(pg_catalog.=) ANY ('{f,a}')
	LOOP
		BEGIN
			IF r.prokind OPERATOR(pg_catalog.=) 'f' THEN
				BEGIN
					EXECUTE pg_catalog.format('CREATE FUNCTION trap.%I(%s) RETURNS %s LANGUAGE plpgsql AS %L', r.proname, r.args, r.res,
						'BEGIN PERFORM trap.hit(' OPERATOR(pg_catalog.||) pg_catalog.quote_literal('function ' OPERATOR(pg_catalog.||) r.proname)
						OPERATOR(pg_catalog.||) '); RETURN NULL; END');
				EXCEPTION WHEN OTHERS THEN
					EXECUTE pg_catalog.format('CREATE FUNCTION trap.%I(%s) RETURNS %s LANGUAGE plpgsql AS %L', r.proname, r.args, r.res,
						'BEGIN PERFORM trap.hit(' OPERATOR(pg_catalog.||) pg_catalog.quote_literal('function ' OPERATOR(pg_catalog.||) r.proname)
						OPERATOR(pg_catalog.||) '); RETURN; END');
				END;
			ELSE
				body := 'BEGIN PERFORM trap.hit(' OPERATOR(pg_catalog.||) pg_catalog.quote_literal('aggregate ' OPERATOR(pg_catalog.||) r.proname)
					OPERATOR(pg_catalog.||) '); RETURN NULL; END';
				EXECUTE pg_catalog.format('CREATE FUNCTION trap.%I(%s) RETURNS %s LANGUAGE plpgsql AS %L',
					'agg_' OPERATOR(pg_catalog.||) r.oid::pg_catalog.text, r.res OPERATOR(pg_catalog.||)
						CASE WHEN r.args OPERATOR(pg_catalog.=) '' THEN '' ELSE ', ' OPERATOR(pg_catalog.||) r.args END,
					r.res, body);
				EXECUTE pg_catalog.format('CREATE AGGREGATE trap.%I(%s) (SFUNC = trap.%I, STYPE = %s)', r.proname,
					CASE WHEN r.args OPERATOR(pg_catalog.=) '' THEN '*' ELSE r.args END, 'agg_' OPERATOR(pg_catalog.||) r.oid::pg_catalog.text, r.res);
			END IF;
			INSERT INTO trap.made VALUES ('function');
		EXCEPTION WHEN OTHERS THEN
			INSERT INTO trap.skipped VALUES ('function ' OPERATOR(pg_catalog.||) r.proname OPERATOR(pg_catalog.||) '(' OPERATOR(pg_catalog.||) r.args OPERATOR(pg_catalog.||) '): ' OPERATOR(pg_catalog.||) SQLERRM);
		END;
	END LOOP;

	FOR r IN SELECT o.oid, o.oprname, o.oprleft, o.oprright, o.oprresult
		FROM pg_catalog.pg_operator o WHERE o.oprnamespace OPERATOR(pg_catalog.=) 'pg_catalog'::pg_catalog.regnamespace
	LOOP
		BEGIN
			body := 'BEGIN PERFORM trap.hit(' OPERATOR(pg_catalog.||) pg_catalog.quote_literal('operator ' OPERATOR(pg_catalog.||) r.oprname)
				OPERATOR(pg_catalog.||) '); RETURN NULL; END';
			IF r.oprleft OPERATOR(pg_catalog.=) 0 THEN
				EXECUTE pg_catalog.format('CREATE FUNCTION trap.%I(%s) RETURNS %s LANGUAGE plpgsql AS %L', 'op_' OPERATOR(pg_catalog.||) r.oid::pg_catalog.text,
					pg_catalog.format_type(r.oprright, NULL), pg_catalog.format_type(r.oprresult, NULL), body);
				EXECUTE pg_catalog.format('CREATE OPERATOR trap.%s (RIGHTARG = %s, FUNCTION = trap.%I)', r.oprname,
					pg_catalog.format_type(r.oprright, NULL), 'op_' OPERATOR(pg_catalog.||) r.oid::pg_catalog.text);
			ELSE
				EXECUTE pg_catalog.format('CREATE FUNCTION trap.%I(%s, %s) RETURNS %s LANGUAGE plpgsql AS %L', 'op_' OPERATOR(pg_catalog.||) r.oid::pg_catalog.text,
					pg_catalog.format_type(r.oprleft, NULL), pg_catalog.format_type(r.oprright, NULL), pg_catalog.format_type(r.oprresult, NULL), body);
				EXECUTE pg_catalog.format('CREATE OPERATOR trap.%s (LEFTARG = %s, RIGHTARG = %s, FUNCTION = trap.%I)', r.oprname,
					pg_catalog.format_type(r.oprleft, NULL), pg_catalog.format_type(r.oprright, NULL), 'op_' OPERATOR(pg_catalog.||) r.oid::pg_catalog.text);
			END IF;
			INSERT INTO trap.made VALUES ('operator');
		EXCEPTION WHEN OTHERS THEN
			INSERT INTO trap.skipped VALUES ('operator ' OPERATOR(pg_catalog.||) r.oprname OPERATOR(pg_catalog.||) ': ' OPERATOR(pg_catalog.||) SQLERRM);
		END;
	END LOOP;

	FOR r IN SELECT c.relname FROM pg_catalog.pg_class c
		WHERE c.relnamespace OPERATOR(pg_catalog.=) 'pg_catalog'::pg_catalog.regnamespace AND c.relkind OPERATOR(pg_catalog.=) ANY ('{r,v}')
			AND c.relname OPERATOR(pg_catalog.=) ANY (SELECT w::pg_catalog.name FROM trap.words)
	LOOP
		BEGIN
			EXECUTE pg_catalog.format('CREATE VIEW trap.%I AS SELECT * FROM pg_catalog.%I WHERE trap.hit(%L)', r.relname, r.relname,
				'relation ' OPERATOR(pg_catalog.||) r.relname);
			INSERT INTO trap.made VALUES ('relation');
		EXCEPTION WHEN OTHERS THEN
			INSERT INTO trap.skipped VALUES ('relation ' OPERATOR(pg_catalog.||) r.relname OPERATOR(pg_catalog.||) ': ' OPERATOR(pg_catalog.||) SQLERRM);
		END;
	END LOOP;

	FOR r IN SELECT t.typname FROM pg_catalog.pg_type t
		WHERE t.typnamespace OPERATOR(pg_catalog.=) 'pg_catalog'::pg_catalog.regnamespace AND t.typtype OPERATOR(pg_catalog.=) ANY ('{b,c,d,e,r,m}')
			AND t.typname OPERATOR(pg_catalog.=) ANY (SELECT w::pg_catalog.name FROM trap.words)
	LOOP
		BEGIN
			EXECUTE pg_catalog.format('CREATE DOMAIN trap.%I AS pg_catalog.%I CHECK (trap.hit(%L))', r.typname, r.typname,
				'type ' OPERATOR(pg_catalog.||) r.typname);
			INSERT INTO trap.made VALUES ('type');
		EXCEPTION WHEN OTHERS THEN
			INSERT INTO trap.skipped VALUES ('type ' OPERATOR(pg_catalog.||) r.typname OPERATOR(pg_catalog.||) ': ' OPERATOR(pg_catalog.||) SQLERRM);
		END;
	END LOOP;
END
$do$`

// TestADefaultSearchPathRunsNothingOfItsOwn proves the sixth review's A closed
// on a private cluster: a search path set as a default of the database, of the
// role, and of the role in the database (each in a round of its own) puts a
// schema trap first, holding a function, aggregate, operator, relation and
// type of the same name for every one the driver's texts name. One pass
// through every call of the contract (Open, List at every level, Describe,
// Read with every filter, a sort and a cut, Count, Activity, Stop, Console in
// the database and in a schema, Split, Run, Place inside and outside a
// transaction, Close) reaches none of them. The pool's connections, the first
// and those made later, have the driver's own search path. The controls: a
// connection made without the start-up value has the trap's search path, and
// an unqualified call in a console reaches the trap.
func TestADefaultSearchPathRunsNothingOfItsOwn(t *testing.T) {
	cl := startCluster(t, "cdmtest_fix6e_", fix6Port, "UTF8")
	const db = "cdmtest_fix6e_a"
	home := cl.open(t)
	admin := openIn(t, home, nil)
	must(t, admin, "CREATE DATABASE "+db)
	setup := openIn(t, home, engine.Path{db})

	words := driverWords(t)
	quoted := make([]string, len(words))
	for i, w := range words {
		quoted[i] = "('" + w + "')"
	}
	for _, st := range []string{
		"SET search_path = pg_catalog",
		"CREATE TABLE public.t (id int PRIMARY KEY, name text NOT NULL, note text)",
		"INSERT INTO public.t SELECT g, 'row ' || g, CASE WHEN g % 3 = 0 THEN NULL ELSE repeat('n', g) END FROM generate_series(1, 60) g",
		"CREATE VIEW public.v AS SELECT id, name FROM public.t",
		"CREATE SCHEMA trap",
		"CREATE TABLE trap.log (n text)",
		"CREATE TABLE trap.made (kind text)",
		"CREATE TABLE trap.skipped (what text)",
		"CREATE SEQUENCE trap.hits",
		"CREATE TABLE trap.words (w text)",
		"INSERT INTO trap.words VALUES " + strings.Join(quoted, ", "),
		`CREATE FUNCTION trap.hit(n pg_catalog.text) RETURNS pg_catalog.bool LANGUAGE plpgsql SET search_path = pg_catalog AS $f$
BEGIN
	PERFORM pg_catalog.nextval('trap.hits');
	INSERT INTO trap.log VALUES (n);
	RETURN true;
END $f$`,
		trapObjects,
	} {
		must(t, setup, st)
	}
	made := must(t, setup, "SELECT kind || ' ' || count(*) FROM trap.made GROUP BY kind ORDER BY kind")
	skipped := must(t, setup, "SELECT count(*)::text FROM trap.skipped")
	t.Logf("%d words of the driver's texts; trap objects made: %s; %s could not be made (internal, \"any\" and the like)",
		len(words), strings.Join(made, ", "), skipped[0])
	for _, want := range []string{"function", "operator", "relation", "type"} {
		found := false
		for _, m := range made {
			found = found || strings.HasPrefix(m, want+" ")
		}
		if !found {
			t.Fatalf("no trap %s was made: the test proves nothing", want)
		}
	}
	_ = setup.Close()

	const trapPath = "trap, pg_catalog, public"
	for _, round := range []struct{ name, set, reset string }{
		{"a default of the database", "ALTER DATABASE " + db + " SET search_path = " + trapPath, "ALTER DATABASE " + db + " RESET search_path"},
		{"a default of the role", "ALTER ROLE " + cl.user + " SET search_path = " + trapPath, "ALTER ROLE " + cl.user + " RESET search_path"},
		{"a default of the role in the database", "ALTER ROLE " + cl.user + " IN DATABASE " + db + " SET search_path = " + trapPath,
			"ALTER ROLE " + cl.user + " IN DATABASE " + db + " RESET search_path"},
	} {
		must(t, admin, round.set)
		for _, problem := range trapPass(t, cl, db) {
			t.Errorf("%s: %s", round.name, problem)
		}
		// The log, read by a console whose search path is the trap's; the
		// text names everything.
		check := openIn(t, home, engine.Path{db})
		if got := must(t, check, "SELECT pg_catalog.current_setting('search_path')"); len(got) != 1 || got[0] != trapPath {
			t.Errorf("%s: a console's search path is %q, want %q: the default is not in force", round.name, got, trapPath)
		}
		hits := must(t, check, "SELECT n FROM trap.log")
		called := must(t, check, "SELECT is_called::pg_catalog.text FROM trap.hits")
		if len(hits) != 0 || called[0] != "false" {
			t.Errorf("%s: the driver reached the trap: %q (the sequence called: %s)", round.name, hits, called[0])
		}
		// The control: an unqualified call in the person's own text is the
		// trap's (which writes: confirmed).
		confirmed(t, check, "SELECT current_setting('search_path')")
		if got := must(t, check, "SELECT n FROM trap.log"); len(got) == 0 {
			t.Errorf("%s: an unqualified call reached no trap: the test proves nothing", round.name)
		}
		must(t, check, "TRUNCATE trap.log")
		must(t, check, "SELECT pg_catalog.setval('trap.hits', 1, false)")
		_ = check.Close()
		must(t, admin, round.reset)
	}
}

// trapPass goes once through every call of the contract under the trap and
// returns what went wrong.
func trapPass(t *testing.T, cl cluster, db string) []string {
	t.Helper()
	ctx := context.Background()
	var problems []string
	fail := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	s := cl.openDB(t, db) // Open
	defer s.Close()

	// The pool's connections: the first four, and four made later.
	pool, err := s.(*session).pool(ctx, db)
	if err != nil {
		fail("pool: %v", err)
		return problems
	}
	paths := func() {
		var held []*pgxpool.Conn
		for range 4 {
			conn, err := pool.Acquire(ctx)
			if err != nil {
				fail("acquire: %v", err)
				break
			}
			held = append(held, conn)
		}
		for _, conn := range held {
			var path string
			if err := conn.QueryRow(ctx, "SHOW search_path").Scan(&path); err != nil || path != ownSearchPath {
				fail("a pool connection's search path: %q %v", path, err)
			}
			conn.Release()
		}
	}
	paths()
	pool.Reset()
	paths()
	// The control: the same connection without the start-up value.
	st, err := readTarget(engine.Target{Driver: ID, Values: map[string]string{
		fieldVia: viaSocket, fieldSocket: cl.dir, fieldPort: strconv.Itoa(cl.port), fieldUser: cl.user, fieldDatabase: db,
	}}, password(cl.password))
	if err != nil {
		fail("settings: %v", err)
		return problems
	}
	cfg, err := st.connConfig(db, "cdmtest")
	if err != nil {
		fail("settings: %v", err)
		return problems
	}
	delete(cfg.RuntimeParams, "search_path")
	if conn, err := pgconn.ConnectConfig(ctx, &cfg.Config); err != nil {
		fail("the control connection: %v", err)
	} else {
		res := conn.ExecParams(ctx, "SHOW search_path", nil, nil, nil, nil).Read()
		if res.Err != nil || len(res.Rows) != 1 || !strings.HasPrefix(string(res.Rows[0][0]), "trap") {
			fail("without the start-up value a connection's search path is %q %v: the test proves nothing", res.Rows, res.Err)
		}
		_ = conn.Close(ctx)
	}

	for _, parent := range []engine.Path{nil, {db}, {db, "public"}} {
		if list, err := s.List(ctx, parent, ""); err != nil || len(list.Objects) == 0 {
			fail("List(%q): %d objects, %v", parent, len(list.Objects), err)
		}
	}
	table := engine.Ref{Path: engine.Path{db, "public"}, Kind: engine.KindTable, Name: "t"}
	for _, ref := range []engine.Ref{table, {Path: engine.Path{db, "public"}, Kind: engine.KindView, Name: "v"}} {
		if _, err := s.Describe(ctx, ref); err != nil {
			fail("Describe(%s): %v", ref.Name, err)
		}
	}
	read := func(req engine.ReadRequest) {
		rows, err := s.Read(ctx, req)
		if err != nil {
			fail("Read %+v: %v", req.Filter, err)
			return
		}
		for rows.Next(ctx) {
		}
		if err := rows.Err(); err != nil {
			fail("Read %+v: %v", req.Filter, err)
		}
		_ = rows.Close()
	}
	for _, op := range []engine.Operator{engine.OpEqual, engine.OpNotEqual, engine.OpLess, engine.OpLessOrEqual, engine.OpGreater,
		engine.OpGreaterOrEqual, engine.OpContains, engine.OpStartsWith, engine.OpIsNull, engine.OpIsNotNull} {
		for _, cond := range []engine.Condition{{Column: "id", Op: op, Value: "7"}, {Column: "name", Op: op, Value: "row 1"}, {Column: "note", Op: op, Value: "n"}} {
			read(engine.ReadRequest{Relation: table, Filter: []engine.Condition{cond}, Sort: []engine.Order{{Column: "name", Descending: true}},
				Limits: engine.Limits{Timeout: 30 * time.Second, MaxRows: 5, MaxCellBytes: 3}})
		}
	}
	read(engine.ReadRequest{Relation: table, Columns: []string{"note", "id"}, Offset: 10, Limits: engine.Limits{Timeout: 30 * time.Second, MaxRows: 4, MaxCellBytes: 2}})
	for _, req := range []engine.CountRequest{
		{Relation: table, Filter: []engine.Condition{{Column: "name", Op: engine.OpContains, Value: "1"}}},
		{Relation: table, Estimate: true}, {Relation: table},
	} {
		if _, err := s.Count(ctx, req); err != nil {
			fail("Count %+v: %v", req, err)
		}
	}

	// A console in the database: its search path is the trap's.
	c, err := s.Console(ctx, engine.Path{db})
	if err != nil {
		fail("Console: %v", err)
		return problems
	}
	run := func(text string) error {
		sts, err := c.Split(text)
		if err != nil {
			return err
		}
		for _, stmt := range sts {
			if _, _, _, err := outcomeOf(c, stmt); err != nil {
				return err
			}
		}
		return nil
	}
	if err := run("BEGIN; INSERT INTO public.t VALUES (1000, 'x', NULL)"); err != nil {
		fail("Run: %v", err)
	}
	if _, err := c.Place(ctx); err != nil {
		fail("Place in a transaction: %v", err)
	}
	if err := run("SELECT nosuchcolumn FROM public.t"); err == nil {
		fail("an unknown column ran")
	}
	if err := run("ROLLBACK"); err != nil {
		fail("Run: %v", err)
	}
	if _, err := c.Place(ctx); err != nil {
		fail("Place: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- run("SELECT pg_catalog.pg_sleep(20)") }()
	stopped := false
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) && !stopped; time.Sleep(50 * time.Millisecond) {
		list, err := s.Activity(ctx)
		if err != nil {
			fail("Activity: %v", err)
			break
		}
		for _, a := range list.Entries {
			if a.Own && strings.Contains(a.Statement, "pg_sleep(20)") {
				if err := s.Stop(ctx, a.ID); err != nil {
					fail("Stop: %v", err)
				}
				stopped = true
			}
		}
	}
	if !stopped {
		fail("the statement was never listed")
	}
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		fail("the stopped statement did not end")
	}
	if err := c.Close(); err != nil {
		fail("Close: %v", err)
	}
	// A console in a schema: searchPathText runs under the trap's path.
	c2, err := s.Console(ctx, engine.Path{db, "public"})
	if err != nil {
		fail("Console in a schema: %v", err)
		return problems
	}
	if _, err := c2.Place(ctx); err != nil {
		fail("Place in a schema: %v", err)
	}
	_ = c2.Close()
	if err := s.Close(); err != nil {
		fail("Close: %v", err)
	}
	return problems
}

// TestEveryPrivilegedSettingAsks is the sixth review's J on the lab's 17:
// every setting that only a superuser may set (pg_settings.context
// "superuser", "pg_settings") is in laterSettings, so a SET of it asks. It
// fails when the server knows such a setting the list lacks. It asks as a
// superuser of a private cluster: pg_settings hides some settings from a role
// that is not a member of pg_read_all_settings (the lab's own user sees 44).
func TestEveryPrivilegedSettingAsks(t *testing.T) {
	cl := startCluster(t, "cdmtest_fix6e_", fix6Port, "UTF8")
	c := openIn(t, cl.open(t), nil)
	names := must(t, c, "SELECT name FROM pg_settings WHERE context = 'superuser' ORDER BY name")
	if len(names) < 20 {
		t.Fatalf("the server names %d privileged settings: the test proves nothing", len(names))
	}
	for _, name := range names {
		if !laterSettings[strings.ToLower(name)] {
			t.Errorf("the privileged setting %s is not in laterSettings", name)
		}
		if e := effectOf(t, "SET "+name+" = DEFAULT"); e != engine.EffectUnknown {
			t.Errorf("SET %s = DEFAULT is classed %s, want unknown", name, effectNames[e])
		}
	}
	t.Logf("%d privileged settings on the server; laterSettings holds %d names", len(names), len(laterSettings))
}

// TestFALostConsoleSaysSo proves the sixth review's F on a private cluster:
// when the server stops answering (its backend is sent SIGSTOP), Place answers
// at the time limit, a statement at the tool's, and from then on the console
// says it holds no transaction and every call answers connection_lost with the
// contract's plain message.
func TestFALostConsoleSaysSo(t *testing.T) {
	if os.Getenv("CDM_LAB_PG_HOST") == "" && os.Getenv("CDM_LAB_REQUIRED") == "" {
		t.Skip("no lab engine: run lab/conformance.sh")
	}
	cl := startCluster(t, "cdmtest_fix6e_", fix6Port, "UTF8")
	s := cl.open(t)
	ctx := context.Background()
	open := func() *console {
		c := openIn(t, s, nil).(*console)
		must(t, c, "CREATE TABLE IF NOT EXISTS t (n int)")
		must(t, c, "BEGIN")
		must(t, c, "INSERT INTO t VALUES (1)")
		if !c.InTransaction() {
			t.Fatal("no transaction after BEGIN and an INSERT")
		}
		return c
	}
	stop := func(c *console) func() {
		pid := strconv.Itoa(int(c.conn.PID()))
		if out, err := exec.Command("kill", "-STOP", pid).CombinedOutput(); err != nil {
			t.Fatalf("kill -STOP: %v %s", err, out)
		}
		var once sync.Once
		resume := func() { once.Do(func() { _ = exec.Command("kill", "-CONT", pid).Run() }) }
		t.Cleanup(resume)
		return resume
	}
	lost := func(how string, c *console) {
		t.Helper()
		if c.InTransaction() {
			t.Errorf("%s: InTransaction is true after the connection was lost", how)
		}
		for name, call := range map[string]func() error{
			"Run":   func() error { _, err := c.Run(ctx, split1(t, c, "SELECT 1"), conformance.Limits); return err },
			"Place": func() error { _, err := c.Place(ctx); return err },
		} {
			err := call()
			var e *engine.Error
			if !errors.As(err, &e) || e.Code != engine.CodeConnectionLost || e.Message != "the console's connection is closed" {
				t.Errorf("%s: %s afterwards: %v, want %q with the plain message", how, name, err, engine.CodeConnectionLost)
			}
		}
	}

	c := open()
	resume := stop(c)
	start := time.Now()
	_, err := c.Place(ctx)
	if engine.CodeOf(err) != engine.CodeTimeLimit {
		t.Errorf("Place on a server that does not answer: %v, want code %q", err, engine.CodeTimeLimit)
	}
	t.Logf("Place answered after %v", time.Since(start).Round(time.Millisecond))
	resume()
	lost("after Place", c)

	c = open()
	resume = stop(c)
	_, err = c.Run(ctx, split1(t, c, "SELECT 1"), engine.Limits{Timeout: 2 * time.Second, MaxRows: 10, MaxCellBytes: 100})
	if err == nil {
		t.Error("a statement on a server that does not answer ran")
	}
	resume()
	lost("after Run", c)

	// The server ends the session itself: exit_on_error.
	c = open()
	must(t, c, "SET exit_on_error = on")
	if err := try(c, "SELECT 1 / 0"); err == nil {
		t.Fatal("the division by zero ran")
	}
	lost("after exit_on_error", c)
}

// TestGASQLASCIIDatabase proves the sixth review's G on a private cluster whose
// databases are SQL_ASCII: the position of an error counts bytes there; it is
// -1 when the client encoding is not UTF8. Before PostgreSQL 18, Place answers
// for a search path that names a schema whose name is not UTF-8, inside a
// transaction, and the transaction is not ended by it; a console opened in
// that schema is sent to the server, which answers. From 18 such a search path
// is never set (the server cannot report it to the client and loops,
// placeable): a console opened in that schema is refused with not_supported
// before any connection is made, which the cluster's log of connections
// shows.
func TestGASQLASCIIDatabase(t *testing.T) {
	if os.Getenv("CDM_LAB_PG_HOST") == "" && os.Getenv("CDM_LAB_REQUIRED") == "" {
		t.Skip("no lab engine: run lab/conformance.sh")
	}
	cl := startCluster(t, "cdmtest_fix6e_", fix6Port, "SQL_ASCII", "log_connections=on")
	s := cl.open(t)
	c := openIn(t, s, nil)
	if got := must(t, c, "SHOW server_encoding"); got[0] != "SQL_ASCII" {
		t.Fatalf("the database's encoding is %q", got)
	}
	text := "SELECT 'ééé', nosuchcol"
	var e *engine.Error
	if err := try(c, text); !errors.As(err, &e) || e.Position != strings.Index(text, "nosuchcol") {
		t.Errorf("an error after three characters of two bytes: %v, want the position %d", err, strings.Index(text, "nosuchcol"))
	}

	must(t, c, `DO $$ BEGIN EXECUTE 'CREATE SCHEMA ' || quote_ident(convert_from('\xff41'::bytea, 'SQL_ASCII')); END $$`)
	if got := must(t, c, "SELECT count(*) FROM pg_namespace WHERE nspname LIKE '%A' AND octet_length(nspname) = 2"); got[0] != "1" {
		t.Fatalf("the schema whose name is not UTF-8: %q", got)
	}
	received := func() int {
		time.Sleep(300 * time.Millisecond)
		b, err := os.ReadFile(filepath.Join(cl.dir, "log"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(b), "connection received")
	}
	before := received()
	if before == 0 {
		t.Fatal("the cluster logs no connection")
	}
	in, err := s.Console(context.Background(), engine.Path{"postgres", "\xffA"})
	if in != nil {
		_ = in.Close()
	}
	if cl.major >= 18 {
		if engine.CodeOf(err) != engine.CodeNotSupported {
			t.Fatalf("a console in the schema whose name is not UTF-8 on %d: %v, want code %q", cl.major, err,
				engine.CodeNotSupported)
		}
		if after := received(); after != before {
			t.Errorf("the refusal made %d connections", after-before)
		}
		t.Logf("on %d the console in the schema was refused before connecting: %v", cl.major, err)
	} else {
		if err == nil || engine.CodeOf(err) == engine.CodeNotSupported {
			t.Errorf("a console in the schema whose name is not UTF-8 on %d: %v, want the server's answer", cl.major, err)
		}
		if after := received(); after == before {
			t.Error("no connection was made")
		}
		t.Logf("on %d the console in the schema was sent to the server, which answered: %v", cl.major, err)
		placeNotUTF8(t, c)
	}

	must(t, c, "SET client_encoding = 'LATIN1'")
	if err := try(c, "SELECT nosuchcol"); !errors.As(err, &e) || e.Position != -1 {
		t.Errorf("an error under client_encoding LATIN1: %v, want the position -1", err)
	}
}

// placeNotUTF8 sets a search path that names the schema whose name is not
// UTF-8 and proves that Place answers for it inside a transaction, which is
// not ended by it. It is never run on a server of 18 or later (placeable).
func placeNotUTF8(t *testing.T, c engine.Console) {
	t.Helper()
	// The value is not sent back: the server would convert its byte 0xff to
	// the client's UTF8, and refuse.
	must(t, c, "SELECT octet_length(set_config('search_path', (SELECT quote_ident(nspname) FROM pg_namespace "+
		"WHERE nspname LIKE '%A' AND octet_length(nspname) = 2) || ', public', false))")
	must(t, c, "BEGIN")
	must(t, c, "CREATE TEMPORARY TABLE kept (n int)")
	p, err := c.Place(context.Background())
	if err != nil {
		t.Fatalf("Place with a schema whose name is not UTF-8: %v", err)
	}
	if len(p.Search) == 0 || !strings.Contains(strings.Join(p.Search, " "), "�A") {
		t.Errorf("the search path: %q, want the schema shown with U+FFFD", p.Search)
	}
	if len(p.Path) != 2 || p.Path[1] != "�A" {
		t.Errorf("the path: %q", p.Path)
	}
	if err := try(c, "INSERT INTO kept VALUES (1)"); err != nil {
		t.Errorf("the transaction after Place: %v", err)
	}
	must(t, c, "COMMIT")
}

// TestEAPlaceIsTheTransactionsFirstQuery pins the sixth review's E: inside a
// READ COMMITTED transaction Place's question is a query of the transaction, so
// what must come before the first query is refused after it. And inside a
// transaction whose statements have a time limit shorter than Place's bound,
// Place does not ask, and the transaction stays usable.
func TestEAPlaceIsTheTransactionsFirstQuery(t *testing.T) {
	_, c := throwaway(t, "cdmtest_fix6e_pg_first")
	must(t, c, "BEGIN")
	placeOf(t, c)
	if err := try(c, "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ"); err == nil {
		t.Error("SET TRANSACTION ISOLATION LEVEL after Place was accepted: Place was not the transaction's first query")
	}
	must(t, c, "ROLLBACK")
	must(t, c, "BEGIN READ ONLY")
	placeOf(t, c)
	if err := try(c, "SET TRANSACTION READ WRITE"); err == nil {
		t.Error("SET TRANSACTION READ WRITE after Place was accepted: Place was not the transaction's first query")
	}
	must(t, c, "ROLLBACK")
	// The control: without Place both are accepted.
	must(t, c, "BEGIN")
	must(t, c, "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ")
	must(t, c, "ROLLBACK")

	must(t, c, "BEGIN")
	must(t, c, "SET LOCAL statement_timeout = 100")
	if _, err := c.Place(context.Background()); engine.CodeOf(err) != engine.CodeNotNow {
		t.Errorf("Place under a statement time limit of 100 ms: %v, want code %q", err, engine.CodeNotNow)
	}
	if !c.InTransaction() {
		t.Error("the transaction ended")
	}
	if err := try(c, "SELECT 1"); err != nil {
		t.Errorf("the transaction after Place: %v", err)
	}
	must(t, c, "ROLLBACK")
}

// TestHSettingsDoNotChangeTheDriversAnswers is the sixth review's H on the lab's
// server: after each setting a person may make that could change what the
// driver's own questions on the console answer, the console still says what
// the server holds: a transaction after BEGIN and after an INSERT, the rows an
// INSERT changed, the warning a statement raised, the place, and no
// transaction after COMMIT.
func TestHSettingsDoNotChangeTheDriversAnswers(t *testing.T) {
	_, c := throwaway(t, "cdmtest_fix6e_pg_settings_h")
	must(t, c, "CREATE TABLE t (n int)")
	must(t, c, "CREATE FUNCTION warn() RETURNS int LANGUAGE plpgsql AS $$ BEGIN RAISE WARNING 'cdm warning'; RETURN 1; END $$")
	ctx := context.Background()
	for _, cs := range []struct {
		set     string
		notNow  bool // Place inside a transaction answers not-now, by design
		noNotes bool // the person's own setting hides the warning
	}{
		{set: "SET search_path = nosuch"}, {set: "SET search_path = ''"}, {set: "SET lock_timeout = 1"},
		{set: "SET default_transaction_read_only = on"}, {set: "SET client_encoding = 'LATIN1'"},
		{set: "SET client_encoding = 'SJIS'"}, {set: "SET bytea_output = 'escape'"},
		{set: "SET standard_conforming_strings = off"}, {set: "SET DateStyle = 'SQL, DMY'"},
		{set: "SET IntervalStyle = 'sql_standard'"}, {set: "SET extra_float_digits = -15"},
		{set: "SET client_min_messages = error", noNotes: true}, {set: "SET quote_all_identifiers = on"},
		{set: "SET array_nulls = off"}, {set: "SET row_security = off"}, {set: "SET transform_null_equals = on"},
		{set: "SET default_transaction_isolation = 'repeatable read'", notNow: true},
		{set: "SET statement_timeout = '1min'"}, {set: "SET TimeZone = 'Asia/Tokyo'"},
		{set: "SET idle_in_transaction_session_timeout = '1h'"}, {set: "SET role = NONE"},
	} {
		must(t, c, "RESET ALL")
		must(t, c, "SET search_path = public")
		must(t, c, cs.set)
		begin := "BEGIN"
		if strings.Contains(cs.set, "read_only") {
			begin = "BEGIN READ WRITE"
		}
		must(t, c, begin)
		if !c.InTransaction() {
			t.Errorf("%s: no transaction after BEGIN", cs.set)
		}
		_, affected, _, err := outcomeOf(c, split1(t, c, "INSERT INTO public.t VALUES (1), (2)"))
		if err != nil || affected != 2 || !c.InTransaction() {
			t.Errorf("%s: an INSERT of two rows: %d rows, in a transaction %v, %v", cs.set, affected, c.InTransaction(), err)
		}
		_, _, messages, err := outcomeOf(c, split1(t, c, "SELECT public.warn()"))
		if err != nil || (len(messages) == 0) != cs.noNotes {
			t.Errorf("%s: the warning: %q %v", cs.set, messages, err)
		}
		p, err := c.Place(ctx)
		switch {
		case cs.notNow:
			if engine.CodeOf(err) != engine.CodeNotNow {
				t.Errorf("%s: Place: %v, want code %q", cs.set, err, engine.CodeNotNow)
			}
		case err != nil || len(p.Path) == 0 || p.Path[0] != "cdmtest_fix6e_pg_settings_h" || p.User == "":
			t.Errorf("%s: Place: %+v %v", cs.set, p, err)
		}
		must(t, c, "COMMIT")
		if c.InTransaction() {
			t.Errorf("%s: a transaction after COMMIT", cs.set)
		}
		if p, err := c.Place(ctx); err != nil || len(p.Path) == 0 {
			t.Errorf("%s: Place outside a transaction: %+v %v", cs.set, p, err)
		}
	}
	must(t, c, "RESET ALL")
}

// TestHTinyTimeLimitsInATransaction is the core review's case under the
// sixth review's H: inside a READ COMMITTED transaction the person has set a
// time limit of 1 ms. statement_timeout holds for every statement, the
// driver's own too, and the server offers no way to spare one ("Abort any
// statement that takes more than the specified amount of time", "Client
// Connection Defaults"); a statement it stops fails, and a failed statement
// marks the transaction failed.
//
// The test once failed (2026-12-04) with "SET LOCAL lock_timeout = 1:
// stopped: canceling statement due to statement timeout": the person's SET
// came after their statement_timeout of 1 ms, and Run's round trip before it
// was then the library's empty query, a statement armed with that limit,
// whose timer fired after the server had answered it; the server raised the
// cancel at its next read, the person's SET (the lab's log: the error, with no
// statement). The round trip is now a lone Sync, which starts no statement
// (syncRoundTrip, TestTheRoundTripStartsNoStatement), and the person's limits
// are set here with statement_timeout last, so that no statement of the
// person's runs under the limit before the driver's questions: the round trip
// must then never fail. Place's question, isolationText, is a statement and
// runs under the limit; the server cannot be asked the limit any other way.
// How often it failed is logged, not held: that is the known limit
// documented at Place. What Place answers is held exactly: whenever the limit
// is in force it never answers a place, and it answers either not-now with
// the transaction whole, or the code time_limit (SQLSTATE 57014) with the
// transaction failed by its question; the transaction is then whole after
// every not-now and failed after every time_limit, also once the next round
// trip has taken any cancel left behind. (On 2026-12-05, under the manager's
// full run, a question stopped by the limit answered stopped, and the test
// read it as a question asked past the limit.) lock_timeout holds only for
// waits on a lock, which nothing here takes: under it alone nothing may
// fail, and Place answers the place.
func TestHTinyTimeLimitsInATransaction(t *testing.T) {
	_, c := throwaway(t, "cdmtest_fix6e_pg_tiny")
	must(t, c, "CREATE TABLE t (n int)")
	// A deadline of its own: a round trip that waits for an answer that
	// never comes fails the test instead of holding it (5 December 2026).
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	const tries = 500
	// rollback ends a try. The person's ROLLBACK is a statement of the
	// person's and runs under the person's own limit, which lasts until the
	// rollback is done (SET LOCAL), so under load the limit may stop it too
	// (seen on the lab beside a loop of builds); it is then sent again.
	rollback := func() {
		t.Helper()
		var err error
		for range 10 {
			if err = try(c, "ROLLBACK"); err == nil && !c.InTransaction() {
				return
			}
		}
		t.Fatalf("ROLLBACK: %v, in a transaction %v", err, c.InTransaction())
	}
	for _, set := range []string{"SET LOCAL lock_timeout = 1", "SET LOCAL statement_timeout = 1",
		"SET LOCAL lock_timeout = 1; SET LOCAL statement_timeout = 1"} {
		limited := strings.Contains(set, "statement_timeout")
		roundTripFailed, placeFailed, notNow, stopped, asked := 0, 0, 0, 0, 0
		for range tries {
			must(t, c, "BEGIN")
			must(t, c, "INSERT INTO t VALUES (1)")
			for _, st := range strings.Split(set, "; ") {
				if err := try(c, st); err != nil {
					t.Fatalf("%s: %v", st, err)
				}
			}
			c.run.Lock()
			status := c.conn.TxStatus()
			if status == 'T' {
				// Run's round trip, twice: a cancel the first one left for
				// the server's next read would be raised on the second.
				for range 2 {
					if err := syncRoundTrip(ctx, c.conn); err != nil || c.conn.TxStatus() != 'T' {
						roundTripFailed++
						break
					}
				}
			}
			status = c.conn.TxStatus()
			c.run.Unlock()
			if status != 'T' {
				rollback()
				continue
			}
			asked++
			_, err := c.Place(ctx)
			code := engine.CodeOf(err)
			c.run.Lock()
			// The status Place's last answer left, then after one more
			// round trip, which takes a cancel left for the next read.
			whole := c.conn.TxStatus() == 'T'
			if err := syncRoundTrip(ctx, c.conn); err != nil || c.conn.TxStatus() != 'T' {
				placeFailed++
				whole = false
			}
			c.run.Unlock()
			var e *engine.Error
			errors.As(err, &e)
			switch {
			case !limited:
				if err != nil || !whole {
					t.Errorf("%s: Place under no time limit: %v, the transaction whole %v", set, err, whole)
				}
			case code == engine.CodeNotNow && whole:
				notNow++
			case code == engine.CodeTimeLimit && !whole && (e.State == "57014" || e.State == "") && e.Message != "":
				stopped++
			default:
				t.Errorf("%s: Place under the time limit answered %v with the transaction whole %v; want not-now with it whole, or %q with it failed",
					set, err, whole, engine.CodeTimeLimit)
			}
			rollback()
		}
		t.Logf("%s, %d tries: the round trip failed the transaction %d times; with the setting in force Place answered not-now %d of %d times, and its question failed the transaction %d times, of which it answered %d with %q (a known limit under statement_timeout)",
			set, tries, roundTripFailed, notNow, asked, placeFailed, stopped, engine.CodeTimeLimit)
		if roundTripFailed > 0 {
			t.Errorf("%s: Run's round trip failed the person's transaction %d times", set, roundTripFailed)
		}
		if limited && (notNow+stopped != asked || stopped != placeFailed) {
			t.Errorf("%s: of %d tries Place answered not-now %d times and %q %d times, and the transaction failed %d times",
				set, asked, notNow, engine.CodeTimeLimit, stopped, placeFailed)
		}
	}
}

// TestAPlaceStoppedByTheLimitAnswersTimeLimit holds placeWrap, which the lab
// test above meets only by chance: the server's query_canceled while Place's
// context is alive is the person's statement_timeout, answered as the code
// time_limit in the server's own words; once the context has ended it is the
// context's code, and any other error is wrap's.
func TestAPlaceStoppedByTheLimitAnswersTimeLimit(t *testing.T) {
	c := &console{s: &session{}}
	canceled := &pgconn.PgError{Severity: "ERROR", Code: "57014", Message: "canceling statement due to statement timeout"}
	err := c.placeWrap(context.Background(), canceled)
	var e *engine.Error
	if !errors.As(err, &e) || e.Code != engine.CodeTimeLimit || e.State != "57014" || e.Message != canceled.Message {
		t.Errorf("a question stopped by the person's limit: %#v, want code %q with the server's words", err, engine.CodeTimeLimit)
	}
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	if code := engine.CodeOf(c.placeWrap(ended, canceled)); code != engine.CodeStopped {
		t.Errorf("a question stopped as its context ended: %q, want %q", code, engine.CodeStopped)
	}
	other := &pgconn.PgError{Severity: "ERROR", Code: "42501", Message: "permission denied"}
	if code := engine.CodeOf(c.placeWrap(context.Background(), other)); code != engine.CodeDenied {
		t.Errorf("another error: %q, want %q", code, engine.CodeDenied)
	}
	// The limit's cancel raised on Place's own lone Sync after the answer
	// has no server error to take words from: the driver gives its own.
	if errPlaceTimeLimit.Code != engine.CodeTimeLimit || !strings.Contains(errPlaceTimeLimit.Message, "statement_timeout") ||
		!strings.Contains(errPlaceTimeLimit.Message, "failed") {
		t.Errorf("the time limit raised after the answer: %#v", errPlaceTimeLimit)
	}
}

// TestTheRoundTripStartsNoStatement: Run's round trip inside a transaction
// (roundTrip) is a lone Sync, which starts no statement on the server, so no
// time limit is armed for it (syncRoundTrip). The server's own record of the backend's last
// statement (pg_stat_activity.query, "The Cumulative Statistics System") does
// not change across it; the library's empty query, the round trip before,
// would have made it "-- ping".
func TestTheRoundTripStartsNoStatement(t *testing.T) {
	s, c := throwaway(t, "cdmtest_fix9_pg_sync")
	ctx := context.Background()
	must(t, c, "BEGIN")
	must(t, c, "SELECT 'the person''s own statement'")
	c.run.Lock()
	pid := c.conn.PID()
	err := c.roundTrip(ctx, conformance.Limits)
	status := c.conn.TxStatus()
	c.run.Unlock()
	if err != nil || status != 'T' {
		t.Fatalf("the round trip: %v, transaction status %c", err, status)
	}
	o, err := s.(*session).pool(ctx, "cdmtest_fix9_pg_sync")
	if err != nil {
		t.Fatal(err)
	}
	var last string
	if err := o.QueryRow(ctx, `SELECT query FROM pg_stat_activity WHERE pid = $1`, int32(pid)).Scan(&last); err != nil {
		t.Fatal(err)
	}
	if last != "SELECT 'the person''s own statement'" {
		t.Errorf("after the round trip the backend's last statement is %q, want the person's own", last)
	}
	must(t, c, "ROLLBACK")
}

// TestAPlaceBoundsItsSearchPath: Place names at most engine.MaxSearch schemas;
// a longer effective search path answers not-now (the contract's bound).
func TestAPlaceBoundsItsSearchPath(t *testing.T) {
	_, c := throwaway(t, "cdmtest_fix6e_pg_search")
	must(t, c, "DO $$ BEGIN FOR i IN 1..101 LOOP EXECUTE format('CREATE SCHEMA s%s', i); END LOOP; END $$")
	set := func(n int) {
		must(t, c, fmt.Sprintf("SELECT set_config('search_path', (SELECT string_agg('s' || i, ', ') FROM generate_series(1, %d) i), false)", n))
	}
	set(engine.MaxSearch - 1) // and pg_catalog, searched first
	if p := placeOf(t, c); len(p.Search) != engine.MaxSearch {
		t.Errorf("a search path of %d schemas: %d named", engine.MaxSearch, len(p.Search))
	}
	set(engine.MaxSearch)
	if _, err := c.Place(context.Background()); engine.CodeOf(err) != engine.CodeNotNow {
		t.Errorf("a search path of %d schemas: %v, want code %q", engine.MaxSearch+1, err, engine.CodeNotNow)
	}
}

// TestASyncAnsweredWithAnErrorStaysInStep holds syncRoundTrip to the case that
// held the lab for two hours on 5 December 2026: a Sync answered with an
// error, after which the server owes one more ReadyForQuery or none
// (syncRoundTrip). Under a time limit of 1 ms either order arises only by
// timing; here each is made on purpose, with messages the driver sends itself:
//
//   - none owed: a Describe of a portal that does not exist, sent before the
//     Sync, is answered with an error, and the Sync with the only
//     ReadyForQuery. The driver before the fix waited here for a second one
//     for ever.
//   - one owed: a query that fails, sent before the Sync and not read, leaves
//     its error and its ReadyForQuery, which the library takes as the Sync's
//     answer; the Sync's own ReadyForQuery is owed.
//
// Either way the connection must be kept and in step: the next statement gets
// its own answer. Every round trip has a deadline, so a wait for an answer
// that never comes fails the test.
func TestASyncAnsweredWithAnErrorStaysInStep(t *testing.T) {
	_, c := throwaway(t, "cdmtest_fix6e_pg_resync")
	for i, kase := range []struct {
		name string
		send func(f *pgproto3.Frontend)
		owed int64
	}{
		{"none owed", func(f *pgproto3.Frontend) {
			f.SendDescribe(&pgproto3.Describe{ObjectType: 'P', Name: "cdm_no_such_portal"})
		}, 0},
		{"one owed", func(f *pgproto3.Frontend) { f.SendQuery(&pgproto3.Query{String: "SELECT 1/0"}) }, 1},
	} {
		for _, inTx := range []bool{false, true} {
			if inTx {
				must(t, c, "BEGIN")
			}
			sent, owed := resyncs.sent.Load(), resyncs.owed.Load()
			c.run.Lock()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			kase.send(c.conn.Frontend())
			if err := c.conn.Frontend().Flush(); err != nil {
				t.Fatal(err)
			}
			err := syncRoundTrip(ctx, c.conn)
			lost, late := c.conn.IsClosed(), ctx.Err()
			cancel()
			c.run.Unlock()
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) {
				t.Errorf("%s: the Sync was not answered with the error: %v", kase.name, err)
			}
			if lost || late != nil {
				t.Fatalf("%s: the connection was given up (%v) or the round trip passed its deadline (%v)", kase.name, lost, late)
			}
			if got := resyncs.owed.Load() - owed; resyncs.sent.Load()-sent != 1 || got != kase.owed {
				t.Errorf("%s: %d markers sent, %d ReadyForQuery passed over; want 1 and %d", kase.name,
					resyncs.sent.Load()-sent, got, kase.owed)
			}
			if inTx {
				must(t, c, "ROLLBACK")
			}
			word := fmt.Sprintf("step-%d-%v", i, inTx)
			if got := must(t, c, "SELECT '"+word+"'"); len(got) != 1 || got[0] != word {
				t.Fatalf("%s: the answer to the next statement is %q", kase.name, got)
			}
		}
	}
}
