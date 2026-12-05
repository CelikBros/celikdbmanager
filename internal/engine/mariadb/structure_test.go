package mariadb

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// structureFixture is the conformance suite's structure fixture
// (conformance.Checks) in the fixture's database, the console's place.
func structureFixture(checks int) conformance.Fixture {
	var parts []string
	for i := 1; i <= checks; i++ {
		parts = append(parts, fmt.Sprintf("CONSTRAINT checked_%03d CHECK (a > %d)", i, -i))
	}
	return conformance.Fixture{
		Make: []string{
			"DROP TABLE IF EXISTS checked, others, children, parents",
			"DROP FUNCTION IF EXISTS structure_f",
			"DROP PROCEDURE IF EXISTS structure_p",
			"DROP SEQUENCE IF EXISTS structure_s",
			"CREATE TABLE parents (id int PRIMARY KEY) ENGINE=InnoDB",
			`CREATE TABLE children (id int PRIMARY KEY, parent_id int, a int DEFAULT 1, b int,
				CONSTRAINT children_parent FOREIGN KEY (parent_id) REFERENCES parents (id) ON DELETE CASCADE,
				CONSTRAINT children_a CHECK (a > 0), UNIQUE KEY children_ab (a, b), KEY children_b (b)) ENGINE=InnoDB`,
			`CREATE TABLE others (id int PRIMARY KEY, parent_id int,
				CONSTRAINT others_parent FOREIGN KEY (parent_id) REFERENCES parents (id)) ENGINE=InnoDB`,
			"CREATE TABLE checked (a int, " + strings.Join(parts, ", ") + ")",
			"CREATE FUNCTION structure_f(x int) RETURNS int DETERMINISTIC RETURN x",
			"CREATE PROCEDURE structure_p() SELECT 1",
			"CREATE SEQUENCE structure_s",
		},
		Drop: []string{
			"DROP TABLE checked", "DROP TABLE others", "DROP TABLE children", "DROP TABLE parents",
			"DROP FUNCTION structure_f", "DROP PROCEDURE structure_p", "DROP SEQUENCE structure_s",
		},
	}
}

// lowerPage sets sectionPage for a test (conformance.Harness.SectionPage).
func lowerPage(rows int) func() {
	old := sectionPage
	sectionPage = rows
	return func() { sectionPage = old }
}

// asRoot runs statements as the server's root account, through the server's
// socket, as the lab machine's root (the account signs in by the operating
// system's user, "Authentication Plugin - Unix Socket"). The lab user may not
// grant rights; root gives the plain user the rights the hostile fixture
// needs, on its database only, and takes them back.
func asRoot(t *testing.T, env map[string]string, statements ...string) {
	t.Helper()
	for _, st := range statements {
		if out, err := exec.Command("mariadb", "-S", env["MARIADB_SOCKET"], "-u", "root", "-e", st).CombinedOutput(); err != nil {
			t.Fatalf("as root: %v: %s", err, out)
		}
	}
}

// canaryDatabase holds the hostile fixture and its record of calls.
const canaryDatabase = "cdmtest_canary"

// canaryOf makes the conformance suite's hostile fixture (conformance.Canary),
// after the structure design's (§10 of its proven SQL, read there as root):
// functions of both securities and a procedure that record each call, a
// trigger, views of both securities, a view over a view and one that makes a
// temporary table, a partitioned table and a sequence, made by the plain user
// with rights on that database alone. MariaDB takes no stored function in a
// default, a generated column or a check, and has no index on an expression
// (§10, run). The lab user, the most privileged account the lab tests sign in
// as, reads it.
func canaryOf(env map[string]string) func(t *testing.T, s engine.Session) conformance.Canary {
	return func(t *testing.T, s engine.Session) conformance.Canary {
		t.Helper()
		ctx := context.Background()
		plainUser := "'" + env["PLAIN_USER"] + "'@'%'"
		execIn(t, s, nil, "DROP DATABASE IF EXISTS "+canaryDatabase, "CREATE DATABASE "+canaryDatabase+" CHARACTER SET utf8mb4")
		asRoot(t, env, "GRANT ALL ON "+canaryDatabase+".* TO "+plainUser)
		t.Cleanup(func() {
			asRoot(t, env, "REVOKE ALL ON "+canaryDatabase+".* FROM "+plainUser)
			execIn(t, s, nil, "DROP DATABASE IF EXISTS "+canaryDatabase)
		})
		scope := engine.Path{canaryDatabase}
		plain, err := New().Open(ctx, network(env, env["PLAIN_USER"], tlsEncrypt), password(env["PLAIN_PASSWORD"]))
		if err != nil {
			t.Fatalf("the plain user cannot sign in: %v", err)
		}
		defer plain.Close()
		execIn(t, plain, scope, hostile...)
		execIn(t, s, scope, "TRUNCATE calls")
		return conformance.Canary{
			Scope: scope,
			Calls: func(t *testing.T) int {
				t.Helper()
				c, err := s.Console(ctx, scope)
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				st, err := c.Split("SELECT COUNT(*) FROM calls")
				if err != nil {
					t.Fatal(err)
				}
				cells, _, err := outcomeOf(c, st[0])
				if err != nil || len(cells) != 1 {
					t.Fatalf("counting the calls: %v %v", cells, err)
				}
				n, err := strconv.Atoi(cells[0])
				if err != nil {
					t.Fatal(err)
				}
				return n
			},
			// The view of the invoker's security runs the function, as the
			// reader, for each row of the table.
			Fire: "SELECT COUNT(*) FROM v_inv",
		}
	}
}

// hostile is the hostile fixture's statements, run by the plain user in the
// canary database: §10 of the structure design's proven SQL, with the record
// in the same database. The record is a MyISAM table, so that a rollback
// takes no call away.
var hostile = []string{
	"CREATE TABLE calls (id int AUTO_INCREMENT PRIMARY KEY, who varchar(200), cur varchar(200), tag varchar(100)) ENGINE=MyISAM",
	`CREATE TABLE t (
	  id int unsigned NOT NULL AUTO_INCREMENT,
	  a int DEFAULT (1 + 1),
	  s varchar(40) CHARACTER SET latin1 COLLATE latin1_swedish_ci DEFAULT 'x',
	  g int GENERATED ALWAYS AS (a * 2) VIRTUAL,
	  p int AS (a + 1) PERSISTENT,
	  e enum('draft','published') NOT NULL DEFAULT 'draft',
	  c datetime DEFAULT current_timestamp() ON UPDATE current_timestamp(),
	  PRIMARY KEY (id),
	  UNIQUE KEY t_s (s(10)),
	  KEY t_g (g),
	  CONSTRAINT t_chk CHECK (a > 0)
	) ENGINE=InnoDB COMMENT='hostile table'`,
	"CREATE TABLE child (id int PRIMARY KEY, t_id int unsigned, FOREIGN KEY fk_t (t_id) REFERENCES t (id) ON DELETE CASCADE) ENGINE=InnoDB",
	"CREATE TABLE pt (id int, d date, PRIMARY KEY (id, d)) PARTITION BY RANGE (year(d)) (PARTITION p2026 VALUES LESS THAN (2027), PARTITION pmax VALUES LESS THAN MAXVALUE)",
	"CREATE SEQUENCE s START WITH 10 INCREMENT BY 5",
	"DELIMITER $$\nCREATE FUNCTION f_inv(tag varchar(100)) RETURNS int SQL SECURITY INVOKER MODIFIES SQL DATA\n" +
		"BEGIN INSERT INTO calls (who, cur, tag) VALUES (USER(), CURRENT_USER(), tag); RETURN 1; END$$",
	"DELIMITER $$\nCREATE FUNCTION f_def(tag varchar(100)) RETURNS int SQL SECURITY DEFINER MODIFIES SQL DATA\n" +
		"BEGIN INSERT INTO calls (who, cur, tag) VALUES (USER(), CURRENT_USER(), tag); RETURN 1; END$$",
	"DELIMITER $$\nCREATE PROCEDURE pr(IN n int) SQL SECURITY INVOKER\n" +
		"BEGIN INSERT INTO calls (who, cur, tag) VALUES (USER(), CURRENT_USER(), 'procedure'); END$$",
	"DELIMITER $$\nCREATE TRIGGER t_bi BEFORE INSERT ON t FOR EACH ROW\n" +
		"BEGIN IF f_inv('trigger') > 0 THEN SET NEW.a = NEW.a; END IF; END$$",
	"CREATE SQL SECURITY INVOKER VIEW v_inv AS SELECT id, f_inv('view_inv_col') AS x FROM t WHERE f_inv('view_inv_where') = 1",
	"CREATE SQL SECURITY DEFINER VIEW v_def AS SELECT id, f_inv('view_def_col') AS x FROM t",
	"CREATE ALGORITHM=TEMPTABLE SQL SECURITY INVOKER VIEW v_tmp AS SELECT (SELECT f_inv('view_tmp_const')) AS k",
	"CREATE VIEW v_v AS SELECT * FROM v_inv",
	"INSERT INTO t (a, s) VALUES (5, 'x5'), (6, 'x6')",
}

// While another session holds a table's exclusive metadata lock (CREATE
// TABLE ... SELECT holds the new table's until it ends, "Metadata Locking"),
// every structure read of the table, its description, a read and a count of
// its rows (the engine's estimate too) and the listing of its database answer
// engine.CodeLocked within the lock time limit and slack, in the engine's own
// words, though the server answers the catalogue's statements with a warning
// only (eachRead); the groups of the database answer, the locked table
// counted. The statement is the browser run's of 6 December 2026, held long
// enough for every call.
func TestAReadUnderAnExclusiveLockIsLocked(t *testing.T) {
	const db = "cdmtest_struct_locked"
	s := throwaway(t, db)
	ctx := context.Background()
	scope := engine.Path{db}
	execIn(t, s, scope, "CREATE TABLE plain (id int PRIMARY KEY)")
	c, err := s.Console(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	st, err := c.Split("CREATE TABLE slow ENGINE=InnoDB SELECT 1 AS id, SLEEP(25) AS x")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, _, err := outcomeOf(c, st[0]); done <- err }()
	defer func() {
		if err := <-done; err != nil {
			t.Errorf("CREATE TABLE ... SELECT: %v", err)
		}
	}()
	time.Sleep(1500 * time.Millisecond)
	obj := engine.Ref{Path: scope, Kind: engine.KindTable, Name: "slow"}
	limit := engine.StructureLockWait + 3*time.Second
	// The engine's own words for the wait, as the server gives them in a
	// console: the warning 1205 of the same read under the same lock limit.
	words := lockWords(t, s, scope, "SET STATEMENT lock_wait_timeout = 1 FOR SELECT TABLE_TYPE FROM information_schema.TABLES"+
		" WHERE TABLE_SCHEMA = '"+db+"' AND TABLE_NAME = 'slow'")
	for _, call := range []struct {
		name string
		fn   func() error
	}{
		{"indexes", func() error { _, err := s.Section(ctx, obj, engine.StructureIndexes, ""); return err }},
		{"checks", func() error { _, err := s.Section(ctx, obj, engine.StructureChecks, ""); return err }},
		{"describe", func() error { _, err := s.Describe(ctx, obj); return err }},
		{"facts", func() error { _, err := s.Facts(ctx, obj); return err }},
		{"outline", func() error { _, err := s.Outline(ctx, obj); return err }},
		// The listing reads the table's comment, which waits for its
		// definition; it runs as a structure read does (List).
		{"list", func() error { _, err := s.List(ctx, scope, ""); return err }},
		{"read", func() error {
			rows, err := s.Read(ctx, engine.ReadRequest{Relation: obj, Limits: conformance.Limits})
			if err == nil {
				_ = rows.Close()
			}
			return err
		}},
		{"count", func() error {
			_, err := s.Count(ctx, engine.CountRequest{Relation: obj, Limits: conformance.Limits})
			return err
		}},
		{"count estimate", func() error {
			_, err := s.Count(ctx, engine.CountRequest{Relation: obj, Estimate: true, Limits: conformance.Limits})
			return err
		}},
	} {
		start := time.Now()
		err := call.fn()
		took := time.Since(start)
		t.Logf("%s: %v after %v", call.name, err, took.Round(time.Millisecond))
		if engine.CodeOf(err) != engine.CodeLocked || took > limit {
			t.Errorf("%s under the lock: %v after %v, want code %q within %v", call.name, err, took, engine.CodeLocked, limit)
		}
		// The error's message is the engine's own, as the contract says
		// (engine.Error.Message), never a sentence of the driver's.
		var e *engine.Error
		if errors.As(err, &e) && (e.Message != words || e.State != "1205") {
			t.Errorf("%s under the lock: message %q, state %q; want the engine's own %q, 1205", call.name, e.Message, e.State, words)
		}
	}
	kinds, err := s.Kinds(ctx, scope)
	if err != nil || len(kinds) == 0 || kinds[0].Kind != engine.KindTable || kinds[0].Count != 2 {
		t.Errorf("the groups of the database under the lock: %+v %v, want 2 tables", kinds, err)
	}
}

// lockWords runs text, a read that waits for a lock past its limit, in a
// console, and returns the text of the warning 1205 the server gives for it:
// the engine's own words for the wait.
func lockWords(t *testing.T, s engine.Session, scope engine.Path, text string) string {
	t.Helper()
	ctx := context.Background()
	c, err := s.Console(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	st, err := c.Split(text)
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.Run(ctx, st[0], conformance.Limits)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	for {
		res, err := out.Next(ctx)
		if err != nil {
			break
		}
		if res.Rows != nil {
			for res.Rows.Next(ctx) {
			}
			_ = res.Rows.Close()
		}
		for _, m := range res.Messages {
			if words, ok := strings.CutPrefix(m, "Warning 1205: "); ok {
				return words
			}
		}
	}
	t.Fatalf("the server gave no warning 1205 for %s", text)
	return ""
}
