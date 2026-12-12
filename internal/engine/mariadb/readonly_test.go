package mariadb

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// inTransaction pins every idle connection of the session's pool at once
// (the pool hands out its idle connections before it makes another) and
// counts those inside a transaction (@@in_transaction, MariaDB) or not in
// autocommit. With rollback, each such connection is rolled back.
func inTransaction(t *testing.T, s engine.Session, rollback bool) (found, looked int) {
	t.Helper()
	ss := s.(*session)
	ctx := context.Background()
	idle := ss.db.Stats().Idle
	var pins []*pinned
	defer func() {
		for _, p := range pins {
			p.release()
		}
	}()
	for range idle {
		p, err := ss.pin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		pins = append(pins, p)
		var in, auto int
		if err := p.conn.QueryRowContext(ctx, "SELECT @@in_transaction, @@autocommit").Scan(&in, &auto); err != nil {
			t.Fatal(err)
		}
		if in != 0 || auto != 1 {
			found++
			if rollback {
				if _, err := p.conn.ExecContext(ctx, "ROLLBACK"); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	return found, idle
}

// TestAReadChangesNothing: a Read, a Count and an estimated Count of a view
// whose condition calls a stored function that writes, to an InnoDB, a MyISAM
// and an Aria table, are each refused with the server's own words, and write
// nothing; the console runs the same view, and its function writes. A read
// inside the read's transaction still reads a temporary table. After a read
// that ends, one that fails and one cancelled at its time limit, no
// connection of the pool is left inside a transaction or out of autocommit;
// the control: a connection given back inside a transaction is seen.
func TestAReadChangesNothing(t *testing.T) {
	const db = "cdmtest_readonly"
	s := throwaway(t, db)
	ctx := context.Background()
	scope := engine.Path{db}
	execIn(t, s, scope,
		"CREATE TABLE t (id int PRIMARY KEY, x int) ENGINE = InnoDB",
		"INSERT INTO t VALUES (1, 1), (2, 2)",
		"CREATE TABLE w_innodb (n int) ENGINE = InnoDB",
		"CREATE TABLE w_myisam (n int) ENGINE = MyISAM",
		"CREATE TABLE w_aria (n int) ENGINE = Aria",
		"DELIMITER //\nCREATE FUNCTION wr_innodb(v int) RETURNS int MODIFIES SQL DATA BEGIN INSERT INTO w_innodb VALUES (v); RETURN v; END//\nDELIMITER ;",
		"DELIMITER //\nCREATE FUNCTION wr_myisam(v int) RETURNS int MODIFIES SQL DATA BEGIN INSERT INTO w_myisam VALUES (v); RETURN v; END//\nDELIMITER ;",
		"DELIMITER //\nCREATE FUNCTION wr_aria(v int) RETURNS int MODIFIES SQL DATA BEGIN INSERT INTO w_aria VALUES (v); RETURN v; END//\nDELIMITER ;",
		"CREATE VIEW v_innodb AS SELECT id, x FROM t WHERE wr_innodb(x) > 0",
		"CREATE VIEW v_myisam AS SELECT id, x FROM t WHERE wr_myisam(x) > 0",
		"CREATE VIEW v_aria AS SELECT id, x FROM t WHERE wr_aria(x) > 0",
		"CREATE VIEW v_slow AS SELECT id, SLEEP(2) AS z FROM t")
	c, err := s.Console(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	cell := func(text string) string {
		t.Helper()
		st, err := c.Split(text)
		if err != nil || len(st) != 1 {
			t.Fatalf("%q splits into %+v %v", text, st, err)
		}
		cells, _, err := outcomeOf(c, st[0])
		if err != nil || len(cells) != 1 {
			t.Fatalf("%q: %v %v", text, cells, err)
		}
		return cells[0]
	}
	read := func(ref engine.Ref, limits engine.Limits) error {
		rows, err := s.Read(ctx, engine.ReadRequest{Relation: ref, Limits: limits})
		if err != nil {
			return err
		}
		for rows.Next(ctx) {
		}
		err = rows.Err()
		_ = rows.Close()
		return err
	}
	clean := func(when string) {
		t.Helper()
		if found, looked := inTransaction(t, s, true); found != 0 {
			t.Errorf("after %s, %d of the pool's %d idle connections are inside a transaction", when, found, looked)
		}
	}
	refused := func(what string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "READ ONLY transaction") {
			t.Errorf("%s: %v, want the server's refusal in a READ ONLY transaction", what, err)
		}
	}

	for _, engineName := range []string{"innodb", "myisam", "aria"} {
		ref := engine.Ref{Path: scope, Kind: engine.KindView, Name: "v_" + engineName}
		refused("a read of the view over "+engineName, read(ref, conformance.Limits))
		clean("a refused read")
		_, err := s.Count(ctx, engine.CountRequest{Relation: ref, Limits: conformance.Limits})
		refused("a count of the view over "+engineName, err)
		clean("a refused count")
		_, err = s.Count(ctx, engine.CountRequest{Relation: ref, Estimate: true, Limits: conformance.Limits})
		refused("an estimated count of the view over "+engineName, err)
		clean("a refused estimated count")
		if got := cell("SELECT COUNT(*) FROM w_" + engineName); got != "0" {
			t.Errorf("the reads of the view over %s wrote %s rows", engineName, got)
		}
		// The control: the console runs the view once the person has
		// said yes (the first run, as a read, is refused and asks from
		// then on: readOnlyRun), and its function writes.
		text := "SELECT COUNT(*) FROM v_" + engineName
		st, err := c.Split(text)
		if err != nil || len(st) != 1 || st[0].Effect != engine.EffectRead {
			t.Fatalf("%q splits into %+v %v", text, st, err)
		}
		if _, _, err := outcomeOf(c, st[0]); engine.CodeOf(err) != engine.CodeStatement {
			t.Errorf("the console's read of the view over %s, as a read: %v, want code %q", engineName, err, engine.CodeStatement)
		}
		if st, err = c.Split(text); err != nil || len(st) != 1 || st[0].Effect != engine.EffectUnknown {
			t.Fatalf("%q splits into %+v %v, want it unknown", text, st, err)
		}
		if _, _, err := outcomeOf(c, st[0]); err != nil {
			t.Fatalf("%q, confirmed: %v", text, err)
		}
		if got := cell("SELECT COUNT(*) FROM w_" + engineName); got != "2" {
			t.Errorf("the console's read of the view over %s wrote %s rows, want 2", engineName, got)
		}
	}

	table := engine.Ref{Path: scope, Kind: engine.KindTable, Name: "t"}
	if err := read(table, conformance.Limits); err != nil {
		t.Errorf("a read of the table: %v", err)
	}
	clean("a read that ended")
	if n, err := s.Count(ctx, engine.CountRequest{Relation: table, Limits: conformance.Limits}); err != nil || n.Rows != 2 {
		t.Errorf("a count of the table: %+v %v", n, err)
	}
	clean("a count")

	start := time.Now()
	err = read(engine.Ref{Path: scope, Kind: engine.KindView, Name: "v_slow"},
		engine.Limits{Timeout: 500 * time.Millisecond, MaxRows: 10, MaxCellBytes: 64})
	if engine.CodeOf(err) != engine.CodeTimeLimit {
		t.Errorf("a read past its time limit: %v after %v, want %q", err, time.Since(start).Round(time.Millisecond), engine.CodeTimeLimit)
	}
	clean("a read cancelled at its time limit")

	// A temporary table is read inside the read's transaction, on the
	// connection that made it.
	ss := s.(*session)
	p, err := ss.pin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.conn.ExecContext(ctx, "CREATE TEMPORARY TABLE "+db+".tmp (n int)"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.conn.ExecContext(ctx, "INSERT INTO "+db+".tmp VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	if err := p.beginRead(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := p.conn.QueryRowContext(ctx, ss.limited("SELECT COUNT(*) FROM "+db+".tmp", time.Second)).Scan(&n); err != nil || n != 1 {
		t.Errorf("a temporary table read inside the read's transaction: %d %v", n, err)
	}
	p.endRead()
	if _, err := p.conn.ExecContext(ctx, "DROP TEMPORARY TABLE "+db+".tmp"); err != nil {
		t.Fatal(err)
	}
	p.release()
	clean("a read of a temporary table")

	// The control: a connection given back inside a transaction is seen.
	p, err = ss.pin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.beginRead(ctx); err != nil {
		t.Fatal(err)
	}
	p.release()
	if found, looked := inTransaction(t, s, true); found != 1 {
		t.Errorf("a connection given back inside a transaction: %d of %d idle connections seen inside one, want 1", found, looked)
	}
	clean("the control")
}
