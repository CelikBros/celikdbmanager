package postgres

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The tests in this file prove what the contract round of 5 December 2026
// built: a session's calls may run at once and Close ends them, the bounds of
// Activity, the citext rule, and the facts behind a column's Filters and
// Sortable.

// stallingProxy forwards connections to the lab's server, but while stalled it
// holds every new connection unanswered: a server that is slow to let a
// sign-in through. The session's pools of the databases it already reached
// keep their connections.
type stallingProxy struct {
	l        net.Listener
	upstream string

	mu      sync.Mutex
	stall   chan struct{} // nil: not stalled; closed: let them through
	held    int
	clients []net.Conn
}

func newStallingProxy(t *testing.T, upstream string) *stallingProxy {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &stallingProxy{l: l, upstream: upstream}
	go p.serve()
	t.Cleanup(func() {
		_ = l.Close()
		p.release()
		p.mu.Lock()
		for _, c := range p.clients {
			_ = c.Close()
		}
		p.mu.Unlock()
	})
	return p
}

func (p *stallingProxy) serve() {
	for {
		c, err := p.l.Accept()
		if err != nil {
			return
		}
		p.mu.Lock()
		p.clients = append(p.clients, c)
		stall := p.stall
		if stall != nil {
			p.held++
		}
		p.mu.Unlock()
		go func() {
			if stall != nil {
				<-stall
			}
			up, err := net.Dial("tcp", p.upstream)
			if err != nil {
				_ = c.Close()
				return
			}
			p.mu.Lock()
			p.clients = append(p.clients, up)
			p.mu.Unlock()
			go func() { _, _ = io.Copy(up, c); _ = up.Close() }()
			_, _ = io.Copy(c, up)
			_ = c.Close()
		}()
	}
}

// hold stalls the connections that come from now on.
func (p *stallingProxy) hold() {
	p.mu.Lock()
	p.stall = make(chan struct{})
	p.held = 0
	p.mu.Unlock()
}

// release lets the stalled connections through, and the ones after them.
func (p *stallingProxy) release() {
	p.mu.Lock()
	if p.stall != nil {
		close(p.stall)
		p.stall = nil
	}
	p.mu.Unlock()
}

func (p *stallingProxy) holding() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.held
}

func (p *stallingProxy) port() string {
	_, port, _ := net.SplitHostPort(p.l.Addr().String())
	return port
}

// TestAPoolIsMadeOutsideTheLock is the fix of the round's part 3: making the
// pool of a database (a sign-in and a first round trip) held the session's
// lock, so a database slow to let a sign-in through held up every other call
// of the session, Close included. With a stand-in that stalls every new
// connection: a call to a database whose pool exists runs while another
// database's sign-in is stalled; a second caller for the stalled database
// waits for the same pool (one connection is held, not two) and both get it;
// and Close, while a sign-in is stalled, returns at once and the stalled call
// ends with CodeConnectionLost, as every call after it. (The race detector
// needs cgo, which the lab's build has off: the test shows the order of
// events instead, and the pool's map is only touched under the lock.)
func TestAPoolIsMadeOutsideTheLock(t *testing.T) {
	env := lab(t)
	_, c := throwaway(t, "cdmtest_fix9_pg_slow_a")
	must(t, c, "CREATE DATABASE cdmtest_fix9_pg_slow_b")
	must(t, c, "CREATE DATABASE cdmtest_fix9_pg_slow_c")
	t.Cleanup(func() {
		must(t, c, "DROP DATABASE IF EXISTS cdmtest_fix9_pg_slow_b WITH (FORCE)")
		must(t, c, "DROP DATABASE IF EXISTS cdmtest_fix9_pg_slow_c WITH (FORCE)")
	})

	proxy := newStallingProxy(t, net.JoinHostPort(env["PG_HOST"], env["PG_PORT"]))
	target := network(env, env["USER"], tlsEncrypt)
	target.Values[fieldHost], target.Values[fieldPort] = "127.0.0.1", proxy.port()
	target.Values[fieldDatabase] = "cdmtest_fix9_pg_slow_a"
	ctx := context.Background()
	opened, err := New().Open(ctx, target, password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	s := opened.(*session)
	defer s.Close()

	proxy.hold()
	type answer struct {
		pool *poolAnswer
		err  error
	}
	first := make(chan answer, 1)
	go func() {
		p, err := s.pool(ctx, "cdmtest_fix9_pg_slow_b")
		first <- answer{&poolAnswer{p}, err}
	}()
	waitFor(t, "the first sign-in to be held", func() bool { return proxy.holding() == 1 })

	start := time.Now()
	if _, err := s.List(ctx, engine.Path{"cdmtest_fix9_pg_slow_a"}, ""); err != nil {
		t.Fatalf("a listing of a database whose pool exists: %v", err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("a listing of a database whose pool exists took %v while another sign-in was stalled", took)
	}

	second := make(chan answer, 1)
	go func() {
		p, err := s.pool(ctx, "cdmtest_fix9_pg_slow_b")
		second <- answer{&poolAnswer{p}, err}
	}()
	time.Sleep(300 * time.Millisecond)
	if n := proxy.holding(); n != 1 {
		t.Errorf("two callers for the stalled database made %d sign-ins, want 1", n)
	}
	proxy.release()
	a, b := <-first, <-second
	if a.err != nil || b.err != nil || a.pool.p == nil || a.pool.p != b.pool.p {
		t.Fatalf("the two callers: %p %v and %p %v; want one pool", a.pool.p, a.err, b.pool.p, b.err)
	}

	proxy.hold()
	stalled := make(chan error, 1)
	go func() {
		_, err := s.List(ctx, engine.Path{"cdmtest_fix9_pg_slow_c"}, "")
		stalled <- err
	}()
	waitFor(t, "the third sign-in to be held", func() bool { return proxy.holding() == 1 })
	start = time.Now()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("Close took %v while a sign-in was stalled", took)
	}
	select {
	case err := <-stalled:
		if engine.CodeOf(err) != engine.CodeConnectionLost {
			t.Errorf("the stalled call ended with %v, want code %q", err, engine.CodeConnectionLost)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stalled call did not end after Close")
	}
	if _, err := s.List(ctx, engine.Path{"cdmtest_fix9_pg_slow_a"}, ""); engine.CodeOf(err) != engine.CodeConnectionLost {
		t.Errorf("a call after Close: %v, want code %q", err, engine.CodeConnectionLost)
	}
	proxy.release()
}

type poolAnswer struct{ p any }

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if done() {
			return
		}
	}
	t.Fatalf("waited in vain for %s", what)
}

// TestCloseEndsTheCallsThatRun: a count that runs on the server when the
// session is closed ends, with CodeConnectionLost, and its statement is
// cancelled on the server; Close does not wait for it to end by itself.
func TestCloseEndsTheCallsThatRun(t *testing.T) {
	env := lab(t)
	_, c := throwaway(t, "cdmtest_fix9_pg_close")
	must(t, c, "CREATE VIEW slow AS SELECT 1 AS x FROM pg_sleep(30)")
	target := network(env, env["USER"], tlsEncrypt)
	target.Values[fieldDatabase] = "cdmtest_fix9_pg_close"
	ctx := context.Background()
	s, err := New().Open(ctx, target, password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() {
		_, err := s.Count(ctx, engine.CountRequest{Relation: engine.Ref{Path: engine.Path{"cdmtest_fix9_pg_close", "public"},
			Kind: engine.KindView, Name: "slow"}, Limits: engine.Limits{Timeout: time.Minute, MaxRows: 10, MaxCellBytes: 100}})
		ended <- err
	}()
	running := "SELECT count(*)::text FROM pg_stat_activity WHERE state = 'active' AND query LIKE '%count(*)%slow%' AND pid <> pg_backend_pid()"
	waitFor(t, "the count to run", func() bool { return must(t, c, running)[0] == "1" })
	start := time.Now()
	_ = s.Close()
	select {
	case err := <-ended:
		if engine.CodeOf(err) != engine.CodeConnectionLost {
			t.Errorf("the count ended with %v, want code %q", err, engine.CodeConnectionLost)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the count did not end after Close")
	}
	t.Logf("Close and the count's end took %v", time.Since(start).Round(time.Millisecond))
	waitFor(t, "the count to end on the server", func() bool { return must(t, c, running)[0] == "0" })
}

// TestActivityIsBoundedOnTheServer: with the bound lowered to one, two running
// statements of the session list as one, the longest running, and more.
func TestActivityIsBoundedOnTheServer(t *testing.T) {
	s, c := throwaway(t, "cdmtest_fix9_pg_activity")
	defer func(n int) { maxActivity = n }(maxActivity)
	maxActivity = 1
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := range 2 {
		con, err := s.Console(ctx, engine.Path{"cdmtest_fix9_pg_activity"})
		if err != nil {
			t.Fatal(err)
		}
		defer con.Close()
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = try(con, fmt.Sprintf("SELECT pg_sleep(3), %d", i))
		}()
		time.Sleep(300 * time.Millisecond)
	}
	defer wg.Wait()
	_ = c
	waitFor(t, "both statements to be listed apart", func() bool {
		list, err := s.Activity(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return list.More && len(list.Entries) == 1 && strings.HasSuffix(list.Entries[0].Statement, ", 0")
	})
}

// TestOnlyTheExtensionsCitextIsText is the round's part 4(b): a column of the
// citext extension's type is classed as text; a type of a database user's that
// is only named citext is not (describe). Run on the lab's 17.12, whose
// contrib package has the extension; the extension is trusted ("citext":
// "This module is considered trusted"), so the owner of the database makes it.
func TestOnlyTheExtensionsCitextIsText(t *testing.T) {
	s, c := throwaway(t, "cdmtest_fix9_pg_citext")
	must(t, c, "CREATE EXTENSION citext")
	must(t, c, "CREATE SCHEMA other")
	must(t, c, "CREATE TYPE other.citext AS (a integer)")
	must(t, c, "CREATE TABLE t (id integer PRIMARY KEY, real public.citext, named other.citext)")
	rel, err := s.Describe(context.Background(), engine.Ref{Path: engine.Path{"cdmtest_fix9_pg_citext", "public"}, Kind: engine.KindTable, Name: "t"})
	if err != nil {
		t.Fatal(err)
	}
	classes := map[string]engine.TypeClass{}
	for _, col := range rel.Columns {
		classes[col.Name] = col.Class
		if col.Name != "id" && (col.Sortable || len(col.Filters) != 4 || col.Accepts(engine.OpEqual)) {
			t.Errorf("%s (%s): filters %v, sortable %v; want text and emptiness only, not sorted", col.Name, col.Type, col.Filters, col.Sortable)
		}
	}
	if classes["real"] != engine.ClassText || classes["named"] != engine.ClassOther {
		t.Errorf("the extension's citext is class %v, a user's type named citext %v; want text and other", classes["real"], classes["named"])
	}
}

// TestTheOperatorsOfEveryServerType holds a column's Filters and Sortable
// (comparable, sortableType) to what the server does, for every type of the
// lab's server a column can have (pg_type: oid under 16384, a base, range or
// multirange type, arrays among them): each comparison the driver offers is
// written as the driver writes it ("col OPERATOR(pg_catalog.op) $1", the
// parameter of no type) and must not be refused by the server; a sort the
// driver offers must not be either. Each column holds two rows with a value
// where the test can give one (an array of one NULL element, an empty range or
// multirange), so that an array's comparison runs and looks for its element's
// (array_eq, array_cmp); a refusal of the server's (42883, 42725) for an
// operator the driver does not offer is logged as a comparison the driver
// leaves out.
func TestTheOperatorsOfEveryServerType(t *testing.T) {
	s, _ := throwaway(t, "cdmtest_fix9_pg_types")
	ctx := context.Background()
	pool, err := s.(*session).pool(ctx, "cdmtest_fix9_pg_types")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := pool.Query(ctx, `SELECT t.oid::int8, format_type(t.oid, NULL), t.typtype::text, `+trueArray("t")+`
		FROM pg_type t WHERE t.oid < 16384 AND t.typtype IN ('b', 'r', 'm') AND t.typisdefined ORDER BY t.oid`)
	if err != nil {
		t.Fatal(err)
	}
	type column struct {
		name, typ, value string
		hasValue         bool
	}
	var cols []column
	for rows.Next() {
		var oid int64
		var name, typtype string
		var array bool
		if err := rows.Scan(&oid, &name, &typtype, &array); err != nil {
			t.Fatal(err)
		}
		c := column{name: fmt.Sprintf("c%d", oid), typ: name}
		switch {
		case array:
			c.value = "{NULL}"
		case typtype == "r":
			c.value = "empty"
		case typtype == "m":
			c.value = "{}"
		}
		cols = append(cols, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "CREATE TABLE public.t (id integer PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	var made []column
	var skipped []string
	for _, c := range cols {
		if _, err := pool.Exec(ctx, "ALTER TABLE public.t ADD COLUMN "+c.name+" "+c.typ); err != nil {
			skipped = append(skipped, c.typ)
			continue
		}
		made = append(made, c)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO public.t (id) VALUES (1), (2)"); err != nil {
		t.Fatal(err)
	}
	for i, c := range made {
		if c.value == "" {
			continue
		}
		if _, err := pool.Exec(ctx, "UPDATE public.t SET "+c.name+" = $1", c.value); err == nil {
			made[i].hasValue = true
		}
	}
	t.Logf("%d of the server's types as columns, %d with a value; not a column: %v", len(made), countTrue(made, func(c column) bool { return c.hasValue }), skipped)

	rel, err := s.Describe(ctx, engine.Ref{Path: engine.Path{"cdmtest_fix9_pg_types", "public"}, Kind: engine.KindTable, Name: "t"})
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]engine.Column{}
	for _, c := range rel.Columns {
		byName[c.Name] = c
	}
	refusedByServer := func(err error) bool {
		var pgErr *pgconn.PgError
		return errors.As(err, &pgErr) && (pgErr.Code == "42883" || pgErr.Code == "42725")
	}
	ops := map[engine.Operator]string{engine.OpEqual: "=", engine.OpNotEqual: "<>", engine.OpLess: "<",
		engine.OpLessOrEqual: "<=", engine.OpGreater: ">", engine.OpGreaterOrEqual: ">="}
	offered, other := 0, 0
	var leftOut []string
	for _, c := range made {
		col := byName[c.name]
		var param any
		if c.hasValue {
			param = c.value
		}
		for _, op := range engine.Operators()[:6] {
			_, err := pool.Exec(ctx, "SELECT count(*) FROM public.t WHERE "+quote(c.name)+" OPERATOR(pg_catalog."+ops[op]+") $1", param)
			switch {
			case col.Accepts(op) && err != nil:
				t.Errorf("%s: %s is offered, and the server says %v", c.typ, ops[op], err)
			case col.Accepts(op):
				offered++
			case refusedByServer(err):
			case err == nil:
				leftOut = append(leftOut, c.typ+" "+ops[op])
			default:
				other++
			}
		}
		_, err := pool.Exec(ctx, "SELECT "+quote(c.name)+" FROM public.t ORDER BY "+quote(c.name))
		switch {
		case col.Sortable && err != nil:
			t.Errorf("%s is sortable, and the server says %v", c.typ, err)
		case !col.Sortable && err == nil:
			leftOut = append(leftOut, c.typ+" ORDER BY")
		}
	}
	t.Logf("%d comparisons offered and taken by the server; %d comparisons or sorts the server takes are not offered: %v; %d other answers",
		offered, len(leftOut), leftOut, other)
}

func countTrue[T any](items []T, f func(T) bool) int {
	n := 0
	for _, i := range items {
		if f(i) {
			n++
		}
	}
	return n
}
