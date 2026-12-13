package mariadb

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The lab's dump is plain but for its code: no statement of it is outside the
// closed grammar.
func TestTheLabsDumpHasNoUnclassedStatement(t *testing.T) {
	file, err := os.ReadFile(filepath.Join("testdata", "dump-11.8.9.sql"))
	if err != nil {
		t.Fatal(err)
	}
	got := inspectText(t, string(file))
	if len(got.Refusals) != 0 || got.Unknown != 0 || got.Code != 4 || got.UnsureFrom == 0 {
		t.Fatalf("%+v", got)
	}
	got = inspectText(t, dumpSample)
	if len(got.Refusals) != 0 || got.Unknown != 0 {
		t.Fatalf("%+v", got)
	}
}

// Plain is given only by the closed grammar.
func TestPlainIsGivenOnlyByTheClosedGrammar(t *testing.T) {
	for _, c := range []struct {
		name, text string
		plain      bool
	}{
		{"insert of literals", "INSERT INTO `t` VALUES (1,'a',NULL,-2.5,0x00FF,X'ff',b'01',_binary 'x',N'y',TRUE),(2,'b',3,4,5,6,7,8,9,FALSE);", true},
		{"insert ignore with columns", "INSERT IGNORE INTO `t` (`a`, `b`) VALUES (1,2);", true},
		{"replace", "REPLACE INTO `t` VALUES (1);", true},
		{"insert of a select", "INSERT INTO t SELECT 1;", false},
		{"insert calling a function", "INSERT INTO t VALUES (SLEEP(1));", false},
		{"insert with an operator", "INSERT INTO t VALUES (1+1);", false},
		{"insert on duplicate key", "INSERT INTO t VALUES (1) ON DUPLICATE KEY UPDATE a = 2;", false},
		{"insert with a sub-select in values", "INSERT INTO t VALUES ((SELECT 1));", false},
		{"insert set", "INSERT INTO t SET a = 1;", false},
		{"update", "UPDATE t SET a = 1 WHERE a = 2;", false},
		{"delete", "DELETE FROM t WHERE a = 1;", false},
		{"truncate", "TRUNCATE TABLE t;", false},
		{"setval of the dump", "DO SETVAL(`s`, 1001, 0);", true},
		{"setval with a query", "DO SETVAL(`s`, (SELECT 1), 0);", false},
		{"table", "CREATE TABLE `t` (`id` int(11) NOT NULL, `c` timestamp NOT NULL DEFAULT current_timestamp() ON UPDATE current_timestamp(), `j` longtext CHECK (json_valid(`j`)), PRIMARY KEY (`id`), UNIQUE KEY `k` (`c`), CONSTRAINT `f` FOREIGN KEY (`id`) REFERENCES `u` (`id`)) ENGINE=InnoDB;", true},
		{"table calling a stored function", "CREATE TABLE t (a int DEFAULT f());", false},
		{"table calling a quoted function", "CREATE TABLE t (a int DEFAULT `f`());", false},
		{"table as a select", "CREATE TABLE t AS SELECT 1;", false},
		{"view", "CREATE VIEW v AS SELECT count(*) AS n FROM t;", true},
		{"view calling sleep", "CREATE VIEW v AS SELECT SLEEP(1);", false},
		{"alter table calling", "ALTER TABLE t ADD COLUMN b int DEFAULT f();", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := inspectText(t, "CREATE TABLE before (a int);\n"+c.text+"\nCREATE TABLE after (a int);\n")
			if len(got.Refusals) != 0 {
				t.Fatalf("refused: %+v", got.Refusals)
			}
			if got.Plain() != c.plain {
				t.Fatalf("plain %v, want %v: %+v", got.Plain(), c.plain, got)
			}
			if !c.plain && got.UnsureFrom != 2 || c.plain && got.UnsureFrom != 0 {
				t.Fatalf("unsure from %d", got.UnsureFrom)
			}
		})
	}
}

func refusedWith(t *testing.T, text, reason string) engine.Inspection {
	t.Helper()
	got := inspectText(t, text)
	for _, r := range got.Refusals {
		if string(r.Reason) == "mariadb.transfer.refuse."+reason {
			return got
		}
	}
	t.Fatalf("not refused with %s: %+v", reason, got)
	return got
}

// One text the client sends is one statement: a definition's compound body
// or a BEGIN NOT ATOMIC block, whose BEGIN opens a block only where the
// server's grammar opens one.
func TestOneClientTextIsOneStatement(t *testing.T) {
	// BEGIN as a column's name made the inspection keep everything after the
	// INSERT in one statement, which the server ran as four.
	refusedWith(t, "CREATE TABLE t (`begin` int, a int);\nDELIMITER ;;\nINSERT INTO t (begin, a) VALUES (1,1); "+
		"CREATE TRIGGER tr BEFORE INSERT ON t FOR EACH ROW SET NEW.a = 2; DROP TABLE v; CREATE TABLE hidden (a int);;\nDELIMITER ;\n", "pieces")
	refusedWith(t, "DELIMITER ;;\nSET @@SESSION.`sql_mode` = 'NO_BACKSLASH_ESCAPES'; CREATE TABLE a (b int);;\nDELIMITER ;\n", "pieces")
	for _, body := range []string{
		"CREATE PROCEDURE p() BEGIN INSERT INTO t (begin) VALUES (1); END",
		"CREATE PROCEDURE p() BEGIN SELECT 1 AS end; SELECT 2; END",
		"CREATE PROCEDURE p() BEGIN SELECT 1; END; DROP TABLE t",
		"CREATE PROCEDURE p() BEGIN SELECT (1; 2); END",
		"CREATE PROCEDURE p() BEGIN IF a THEN SELECT 1; END WHILE; END",
		"CREATE PACKAGE k AS PROCEDURE p(); END",
		"SELECT 1; SELECT 2",
		"BEGIN NOT ATOMIC SELECT 1; END; SELECT 2",
	} {
		t.Run(body, func(t *testing.T) { refusedWith(t, "DELIMITER ;;\n"+body+";;\nDELIMITER ;\n", "pieces") })
	}
	for _, body := range []string{
		"CREATE PROCEDURE p(IN n INT) BEGIN DECLARE i INT DEFAULT 0; WHILE i < n DO INSERT INTO t (a) VALUES (i); SET i = i + 1; END WHILE; END",
		"CREATE PROCEDURE p() lbl: BEGIN DECLARE done INT DEFAULT 0; DECLARE CONTINUE HANDLER FOR NOT FOUND, SQLSTATE '02000' SET done = 1; " +
			"l2: LOOP IF done THEN LEAVE l2; ELSEIF done > 1 THEN SELECT 1; ELSE SELECT CASE WHEN done THEN 1 ELSE 2 END; END IF; END LOOP l2; " +
			"REPEAT SET done = done + 1; UNTIL done > 3 END REPEAT; CASE done WHEN 1 THEN SELECT IF(done, 1, 2); ELSE BEGIN END; END CASE; END lbl",
		"CREATE FUNCTION f(x INT) RETURNS int(11) DETERMINISTIC BEGIN DECLARE EXIT HANDLER FOR SQLEXCEPTION BEGIN RETURN 0; END; RETURN x * 2; END",
		"/*!50003 CREATE*/ /*!50017 DEFINER=CURRENT_USER*/ /*!50003 TRIGGER `t_bi` BEFORE INSERT ON `t` FOR EACH ROW BEGIN\n  IF NEW.a IS NULL THEN\n    SET NEW.a = 1;\n  END IF;\nEND */",
		"CREATE EVENT e ON SCHEDULE EVERY 1 DAY DO BEGIN DELETE FROM t WHERE a > 1; DELETE FROM t WHERE a < 0; END",
		"CREATE PROCEDURE p() BEGIN FOR i IN 1..3 DO SELECT i; END FOR; END",
		"BEGIN NOT ATOMIC SELECT 1; SELECT 2; END",
	} {
		t.Run(body, func(t *testing.T) {
			got := inspectText(t, "DELIMITER ;;\n"+body+";;\nDELIMITER ;\n")
			for _, r := range got.Refusals {
				if r.Reason == "mariadb.transfer.refuse.pieces" {
					t.Fatalf("%+v", got.Refusals)
				}
			}
		})
	}
}

// A statement that names the time limit the import gives is refused, in a
// body as well.
func TestTheTimeLimitCannotBeLifted(t *testing.T) {
	refusedWith(t, "SET max_statement_time = 0;\n", "timeout")
	refusedWith(t, "SET SESSION `max_statement_time` = 0;\n", "timeout")
	refusedWith(t, "DELIMITER ;;\nCREATE PROCEDURE p() BEGIN SET max_statement_time = 0; SELECT 1; END;;\nDELIMITER ;\n", "timeout")
}

// A statement that gives back the named lock the import finds its connection
// by is refused, in a body and quoted as well.
func TestTheImportsLockCannotBeGivenBack(t *testing.T) {
	refusedWith(t, "DO RELEASE_LOCK('x');\n", "lock")
	refusedWith(t, "DO RELEASE_ALL_LOCKS();\n", "lock")
	refusedWith(t, "DO `release_lock`('x');\n", "lock")
	refusedWith(t, "DELIMITER ;;\nCREATE PROCEDURE p() BEGIN DO RELEASE_ALL_LOCKS(); END;;\nDELIMITER ;\n", "lock")
}

// repeated is a reader of n bytes of b, made as it is read.
type repeated struct {
	b byte
	n int64
}

func (r *repeated) Read(p []byte) (int, error) {
	if r.n <= 0 {
		return 0, io.EOF
	}
	k := min(int64(len(p)), r.n)
	for i := range p[:k] {
		p[i] = r.b
	}
	r.n -= k
	return int(k), nil
}

// A line longer than the bound is refused, a comment line too: the client
// cuts a line at its buffer's end and reads the rest as a new line.
func TestALineLongerThanTheBoundIsRefused(t *testing.T) {
	for _, head := range []string{"# ", "-- ", "CREATE TABLE a (b int); # "} {
		file := io.MultiReader(strings.NewReader(head), &repeated{b: ' ', n: maxLine}, strings.NewReader("\nCREATE TABLE leak (a int);\n"))
		got, err := inspect(t.Context(), file, testInspect)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, r := range got.Refusals {
			found = found || r.Reason == "mariadb.transfer.refuse.line" && r.Line == 1
		}
		if !found {
			t.Fatalf("%q: %+v", head, got.Refusals)
		}
	}
	file := io.MultiReader(strings.NewReader("#"), &repeated{b: ' ', n: maxLine - 1}, strings.NewReader("\nCREATE TABLE a (b int);\n"))
	got, err := inspect(t.Context(), file, testInspect)
	if err != nil || len(got.Refusals) != 0 {
		t.Fatalf("%v %+v", err, got.Refusals)
	}
}
