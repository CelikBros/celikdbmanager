package mariadb

import (
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The two tables below are the specification of classify.go: every form that
// runs without a window, with its class and examples, and the forms that ask.
// A form missing from the first table asks. The examples are read under the
// lab's default sql_mode, which holds NO_AUTO_CREATE_USER (grantMode).

type form struct {
	form     string
	class    engine.Effect
	examples []string
}

// grantMode is MariaDB 11.8's default sql_mode, read as the server reports it.
var grantMode = modeOf("STRICT_TRANS_TABLES,ERROR_FOR_DIVISION_BY_ZERO,NO_AUTO_CREATE_USER,NO_ENGINE_SUBSTITUTION").withCharset("utf8mb4")

// recognised are the forms that run without the confirmation window.
var recognised = []form{
	{"SELECT, VALUES, TABLE, WITH ... SELECT", engine.EffectRead, []string{
		"SELECT * FROM t", "select a, b from d.t where c in (select c from u) order by a limit 5",
		"SELECT * FROM t FOR UPDATE", "SELECT * FROM t LOCK IN SHARE MODE", "SELECT t.delete, `update`, `delete` FROM t",
		"SELECT INSERT('abc', 1, 1, 'x'), REPLACE('a', 'a', 'b')", "SELECT LOAD_FILE('/etc/hostname')",
		"VALUES (1), (2)", "WITH x AS (SELECT 1) SELECT * FROM x", "SELECT PREVIOUS VALUE FOR s", "SELECT LAST_INSERT_ID()",
		"SELECT 1 /*! + 1 */", "/*! SELECT 1 */",
	}},
	{"SELECT ... INTO @variable", engine.EffectSession, []string{"SELECT a INTO @x FROM t", "SELECT a FROM t INTO @x, @y"}},
	{"SHOW, every form", engine.EffectRead, []string{
		"SHOW TABLES", "SHOW FULL PROCESSLIST", "SHOW GLOBAL STATUS", "SHOW CREATE TABLE t", "SHOW WARNINGS",
		"SHOW GRANTS FOR CURRENT_USER", "SHOW ENGINE INNODB STATUS", "SHOW SESSION VARIABLES LIKE 'a%'",
	}},
	{"HELP, HANDLER, CHECK TABLE, CHECKSUM TABLE", engine.EffectRead, []string{
		"HELP 'SELECT'", "HANDLER t OPEN", "HANDLER t READ FIRST", "CHECK TABLE t", "CHECKSUM TABLE t",
	}},
	{"EXPLAIN and DESCRIBE of what changes nothing", engine.EffectRead, []string{
		"EXPLAIN SELECT 1", "DESCRIBE t", "DESC t", "EXPLAIN t", "EXPLAIN FORMAT=JSON SELECT * FROM t",
	}},
	{"ANALYZE TABLE, OPTIMIZE TABLE", engine.EffectStructure, []string{
		"ANALYZE TABLE t", "ANALYZE NO_WRITE_TO_BINLOG TABLE t", "OPTIMIZE LOCAL TABLE t",
	}},
	{"INSERT and REPLACE, upserts included (the contract's EffectWrite)", engine.EffectWrite, []string{
		"INSERT INTO t VALUES (1)", "INSERT t (a) VALUES (1), (2)", "INSERT INTO t SET a = 1",
		"INSERT INTO t (a) SELECT a FROM u WHERE c", "INSERT IGNORE INTO t VALUES (1)",
		"INSERT INTO t VALUES (1) ON DUPLICATE KEY UPDATE a = 1", "REPLACE INTO t VALUES (1)",
		"INSERT INTO t VALUES (NEXTVAL(s))", "INSERT INTO t VALUES (INSERT('abc', 1, 1, 'x')) RETURNING id",
		// The second review's H4: these stay a write by the owner's decision.
		"INSERT INTO t SELECT * FROM t ON DUPLICATE KEY UPDATE a = 0, c = 'gone'",
		"REPLACE INTO t SELECT id, 0, 'gone', NULL FROM t",
	}},
	{"UPDATE and DELETE with a WHERE of their own", engine.EffectWrite, []string{
		"UPDATE t SET a = 1 WHERE id = 1", "UPDATE t JOIN u ON t.id = u.id SET t.a = u.a WHERE u.b = 1",
		"DELETE FROM t WHERE id = 1", "DELETE t FROM t JOIN u ON t.id = u.id WHERE u.a = 1",
		"DELETE FROM t WHERE `where` = 1", "UPDATE t SET a = 9 /*! WHERE id = 1 */",
		"DELETE FROM t WHERE id = 1 RETURNING *",
	}},
	{"CREATE TABLE", engine.EffectStructure, []string{
		"CREATE TABLE t (a int)", "CREATE TEMPORARY TABLE IF NOT EXISTS t (a int) ENGINE = InnoDB",
		"CREATE TABLE t (a int, FOREIGN KEY (a) REFERENCES u (id) ON DELETE CASCADE ON UPDATE CASCADE)",
		"CREATE TABLE t (a timestamp DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP)",
		"CREATE TABLE t LIKE u", "CREATE TABLE t ENGINE=Aria AS SELECT * FROM u", "CREATE TABLE t SELECT * FROM u",
		"CREATE TABLE t (a int) ENGINE = MyISAM", "CREATE TABLE t (a int) ENGINE `MEMORY`",
		"CREATE TABLE t (a int) PARTITION BY HASH (a) PARTITIONS 4", "CREATE TABLE t (a int) WITH SYSTEM VERSIONING",
	}},
	{"CREATE INDEX, DATABASE, SCHEMA, SEQUENCE (without OR REPLACE)", engine.EffectStructure, []string{
		"CREATE INDEX k ON t (a)", "CREATE UNIQUE INDEX k ON t (a)", "CREATE FULLTEXT INDEX k ON t (b)",
		"CREATE OR REPLACE VIEW v AS SELECT 1", "CREATE DATABASE d", "CREATE SCHEMA IF NOT EXISTS d CHARACTER SET utf8mb4",
		"CREATE SEQUENCE s START WITH 1",
	}},
	{"CREATE VIEW, PROCEDURE, FUNCTION, TRIGGER, PACKAGE: definitions that run later", engine.EffectStructure, []string{
		"CREATE VIEW v AS SELECT * FROM t", "CREATE ALGORITHM = MERGE DEFINER = CURRENT_USER SQL SECURITY INVOKER VIEW v AS SELECT 1",
		"CREATE PROCEDURE p() BEGIN DELETE FROM t; END", "CREATE DEFINER = `u`@`localhost` PROCEDURE p() SELECT 1",
		"CREATE DEFINER = 'u'@'%' FUNCTION f() RETURNS int RETURN 1", "CREATE FUNCTION f(a int) RETURNS int DETERMINISTIC RETURN a",
		"CREATE AGGREGATE FUNCTION f(a int) RETURNS int BEGIN RETURN 1; END",
		"CREATE TRIGGER g BEFORE INSERT ON t FOR EACH ROW SET NEW.a = 1",
		"CREATE OR REPLACE PROCEDURE p() DELETE FROM t",
	}},
	{"ALTER TABLE actions that keep every row and value", engine.EffectStructure, []string{
		"ALTER TABLE t ADD COLUMN c int", "ALTER TABLE t ADD c int AFTER a, ADD INDEX k (c)",
		"ALTER TABLE t ADD CONSTRAINT f FOREIGN KEY (a) REFERENCES u (id) ON DELETE CASCADE",
		"ALTER TABLE t ADD PRIMARY KEY (id)", "ALTER TABLE t RENAME TO u", "ALTER TABLE t RENAME COLUMN a TO b",
		"ALTER TABLE t RENAME INDEX k TO k2", "ALTER TABLE t ORDER BY a", "ALTER TABLE t COMMENT = 'x'",
		"ALTER TABLE t AUTO_INCREMENT = 5", "ALTER TABLE t ROW_FORMAT = DYNAMIC", "ALTER TABLE t DEFAULT CHARACTER SET utf8mb4",
		"ALTER TABLE t CHARACTER SET = utf8mb4 COLLATE utf8mb4_bin", "ALTER TABLE t DISABLE KEYS", "ALTER TABLE t FORCE",
		"ALTER TABLE t ALTER COLUMN a SET DEFAULT 5", "ALTER TABLE t ALTER a SET DEFAULT (1 + 1)",
		"ALTER TABLE t ALTER INDEX k IGNORED", "ALTER TABLE t ALTER KEY k NOT IGNORED",
		"ALTER TABLE IF EXISTS d.t ADD c int, ALGORITHM = INPLACE, LOCK = NONE", "ALTER ONLINE TABLE t ADD c int",
		"ALTER TABLE t WAIT 5 ADD c int", "ALTER TABLE t ADD SYSTEM VERSIONING", "ALTER TABLE t ADD PARTITION (PARTITION p2 VALUES LESS THAN (10))",
		"ALTER TABLE t ANALYZE PARTITION p1", "ALTER TABLE t PARTITION BY HASH (a) PARTITIONS 4",
	}},
	{"ALTER DATABASE options, VIEW, FUNCTION, PROCEDURE, SEQUENCE", engine.EffectStructure, []string{
		"ALTER DATABASE d CHARACTER SET utf8mb4", "ALTER SCHEMA DEFAULT COLLATE utf8mb4_bin", "ALTER DATABASE d COMMENT = 'x'",
		"ALTER VIEW v AS SELECT 2", "ALTER DEFINER = CURRENT_USER VIEW v AS SELECT 2", "ALTER PROCEDURE p COMMENT 'x'",
		"ALTER FUNCTION f SQL SECURITY INVOKER", "ALTER SEQUENCE s RESTART WITH 5",
	}},
	{"RENAME TABLE", engine.EffectStructure, []string{"RENAME TABLE t TO u", "RENAME TABLES t TO u, v TO w"}},
	{"GRANT and REVOKE of rights on objects, under NO_AUTO_CREATE_USER", engine.EffectStructure, []string{
		"GRANT SELECT ON d.t TO u@localhost", "GRANT SELECT, INSERT ON d.* TO 'u'@'%'", "GRANT EXECUTE ON PROCEDURE d.p TO u",
		"REVOKE SELECT ON d.t FROM u@localhost", "GRANT ALL ON * TO u", "REVOKE ALL PRIVILEGES ON d.* FROM `u`@`localhost`",
	}},
	{"transactions", engine.EffectTransaction, []string{
		"BEGIN", "BEGIN WORK", "START TRANSACTION", "START TRANSACTION READ ONLY", "COMMIT", "COMMIT WORK AND CHAIN",
		"ROLLBACK", "ROLLBACK TO SAVEPOINT a", "SAVEPOINT a", "RELEASE SAVEPOINT a", "XA START 'x'", "XA END 'x'",
	}},
	{"SET of the session, USE, DEALLOCATE PREPARE, UNLOCK TABLES", engine.EffectSession, []string{
		"SET autocommit = 0", "SET @@SESSION.sql_mode = ''", "SET SESSION max_statement_time = 5", "SET @a = 1",
		"SET NAMES utf8mb4", "SET CHARACTER SET utf8mb4", "SET TRANSACTION ISOLATION LEVEL READ COMMITTED", "SET ROLE r",
		"USE d", "DEALLOCATE PREPARE s", "UNLOCK TABLES",
		"SELECT GET_LOCK('a', 1)", "SELECT RELEASE_LOCK('a')", "SELECT LAST_INSERT_ID(5)", "SELECT @a := 1",
	}},
	{"SET STATEMENT ... FOR a statement that changes no data: that statement's class", engine.EffectRead, []string{
		"SET STATEMENT max_statement_time = 1 FOR SELECT 1", "SET STATEMENT a=(SELECT 1 FOR UPDATE) FOR SELECT 1",
	}},
	{"a query that takes a sequence's value", engine.EffectWrite, []string{
		"SELECT NEXTVAL(s)", "SELECT NEXT VALUE FOR s", "SELECT SETVAL(s, 1)", "SELECT GET_LOCK('a', 1), NEXTVAL(s)",
	}},
}

// asking are the forms that ask: destructive ones and unknown ones.
var asking = []form{
	{"UPDATE and DELETE without a WHERE of their own", engine.EffectDestructive, []string{
		"UPDATE t SET a = 1", "UPDATE t SET a = (SELECT b FROM u WHERE u.id = 1)", "DELETE FROM t", "DELETE FROM t LIMIT 1",
		"DELETE t FROM t JOIN u ON t.id = u.id", "DELETE FROM t # WHERE a = 1",
	}},
	{"the second review's C2: a second opener inside an executed comment", engine.EffectUnknown, []string{
		"UPDATE t SET a = 9 /*! /*! */ */* WHERE id = 1 */ 1",
		"UPDATE t SET a = 9 /*!/*!*/*/* WHERE id = 1 */ 1",
		"DELETE FROM t ORDER BY id /*! /*! */ */* WHERE id = 1 */ 1",
		"SELECT 2 /*! /*! */ */* + 5 */ 3", "SELECT 2 /*! + 1 /*! + 5 */ + 1 */",
		"UPDATE t SET a = 1 /*! WHERE id = 1", // the text ends inside it
	}},
	{"versioned executed comments (sql.go)", engine.EffectUnknown, []string{
		"/*!40101 SET NAMES utf8mb4 */", "/*M!100100 TRUNCATE t */", "SELECT 1 /*!99999 + 1 */",
	}},
	{"TRUNCATE, DROP", engine.EffectDestructive, []string{"TRUNCATE t", "TRUNCATE TABLE t", "DROP TABLE t", "DROP DATABASE d", "DROP USER u"}},
	{"CREATE OR REPLACE of a table, a database, an index, a sequence", engine.EffectDestructive, []string{
		"CREATE OR REPLACE TABLE t (a int)", "CREATE OR REPLACE DATABASE d", "CREATE OR REPLACE INDEX k ON t (a)",
		"CREATE OR REPLACE SEQUENCE s",
	}},
	{"ALTER TABLE actions that can lose rows or values", engine.EffectDestructive, []string{
		"ALTER TABLE t DROP COLUMN c", "ALTER TABLE t DROP INDEX k", "ALTER TABLE t MODIFY c tinyint",
		"ALTER TABLE t CHANGE c d varchar(1)", "ALTER TABLE t ENGINE = BLACKHOLE", "ALTER TABLE t ENGINE = InnoDB",
		"ALTER TABLE t CONVERT TO CHARACTER SET latin1", "ALTER TABLE t TRUNCATE PARTITION p1",
		"ALTER TABLE t DROP PARTITION p1", "ALTER TABLE t COALESCE PARTITION 2", "ALTER TABLE t REMOVE PARTITIONING",
		"ALTER TABLE t EXCHANGE PARTITION p1 WITH TABLE u", "ALTER TABLE t REORGANIZE PARTITION p1 INTO (PARTITION p2 VALUES LESS THAN (5))",
		"ALTER IGNORE TABLE t ADD UNIQUE (a)", "ALTER TABLE t DROP SYSTEM VERSIONING",
		"ALTER TABLE t ALTER COLUMN c DROP DEFAULT", "ALTER TABLE t ADD c int, DROP d",
	}},
	{"ALTER TABLE actions not listed, or reaching files and servers", engine.EffectUnknown, []string{
		"ALTER TABLE t IMPORT TABLESPACE", "ALTER TABLE t DISCARD TABLESPACE", "ALTER TABLE t CONNECTION = 'mysql://h/d/t'", "ALTER TABLE t UNION = (a, b)",
		"ALTER TABLE t DATA DIRECTORY = '/tmp'", "ALTER TABLE t REPAIR PARTITION p1", "ALTER TABLE t ALTER COLUMN c SET NOT NULL",
		"ALTER TABLE t SOMETHING", "ALTER TABLE", "ALTER TABLE t",
	}},
	{"a query that changes data, writes a file or calls what acts", engine.EffectUnknown, []string{
		"WITH x AS (SELECT 1) DELETE FROM t", "WITH x AS (SELECT 1) UPDATE t SET a = 1",
		"SELECT * FROM t INTO OUTFILE '/tmp/x'", "SELECT * INTO DUMPFILE '/tmp/x' FROM t",
		// The second review's M3 (MySQL; MariaDB refuses it).
		"SELECT 1 UNION (SELECT 2 INTO OUTFILE '/tmp/x')",
		"SELECT 1 /*! , (DELETE FROM t) */", "SELECT SPIDER_DIRECT_SQL('x', '', '')", "SELECT group_replication_set_as_primary('x')",
		"SELECT delete FROM t", "(SELECT 1)",
	}},
	{"EXPLAIN that runs, ANALYZE of a statement", engine.EffectUnknown, []string{
		"EXPLAIN ANALYZE SELECT 1", "EXPLAIN DELETE FROM t", "ANALYZE DELETE FROM t", "ANALYZE SELECT 1",
	}},
	{"an INSERT or REPLACE that runs another changing statement", engine.EffectUnknown, []string{
		"INSERT INTO t SELECT * FROM u WHERE a IN (SELECT 1) RETURNING (DELETE)", "REPLACE INTO t VALUES (1) ; DELETE FROM t",
	}},
	{"SET STATEMENT ... FOR a statement that changes data", engine.EffectUnknown, []string{
		"SET STATEMENT max_statement_time = 1 FOR DELETE FROM t", "SET STATEMENT a=1 FOR SET STATEMENT b=2 FOR DELETE FROM t",
		"SET STATEMENT a=1 FOR UPDATE t SET a = 1 WHERE id = 1", "SET STATEMENT a=1",
	}},
	{"PREPARE, EXECUTE, CALL, DO, LOAD, LOCK and the server's own statements", engine.EffectUnknown, []string{
		"PREPARE s FROM 'DROP TABLE t'", "PREPARE s FROM @q", "EXECUTE s", "CALL p()", "DO SLEEP(1)",
		"LOAD DATA INFILE 'x' INTO TABLE t", "LOCK TABLES t WRITE", "KILL 5", "FLUSH TABLES", "RESET MASTER",
		"PURGE BINARY LOGS TO 'x'", "INSTALL SONAME 'ha_connect'", "UNINSTALL PLUGIN p", "REPAIR TABLE t", "BACKUP STAGE START",
		"CHANGE MASTER TO MASTER_HOST = 'h'", "START SLAVE", "STOP REPLICA", "SHUTDOWN", "SIGNAL SQLSTATE '45000'",
		"BINLOG 'x'", "CACHE INDEX t IN c", "XA COMMIT 'x'", "XA ROLLBACK 'x'", "XA PREPARE 'x'", "XA RECOVER",
		"BEGIN NOT ATOMIC DELETE FROM t; END", "IF 1 THEN DELETE FROM t; END IF", "SHOW SOMETHING",
	}},
	{"events: their body may run at once (the second review's H3 and L1)", engine.EffectUnknown, []string{
		"CREATE EVENT e ON SCHEDULE AT CURRENT_TIMESTAMP DO DELETE FROM t",
		"ALTER EVENT e ON SCHEDULE AT CURRENT_TIMESTAMP ON COMPLETION PRESERVE ENABLE DO DELETE FROM t",
		"CREATE DEFINER = function@localhost EVENT e ON SCHEDULE AT CURRENT_TIMESTAMP DO DELETE FROM t",
		"CREATE DEFINER = procedure EVENT e ON SCHEDULE AT CURRENT_TIMESTAMP DO DELETE FROM t",
		"CREATE DEFINER = 'view'@'%' EVENT e ON SCHEDULE AT CURRENT_TIMESTAMP DO DELETE FROM t",
		"ALTER DEFINER = table EVENT e ENABLE",
	}},
	{"accounts, other servers, server-wide switches (the second review's L4)", engine.EffectUnknown, []string{
		"GRANT SELECT ON d.* TO u IDENTIFIED BY 'x'", "GRANT SELECT ON d.* TO u REQUIRE SSL",
		"GRANT SELECT ON d.* TO u WITH MAX_QUERIES_PER_HOUR 1", "GRANT ALL ON *.* TO u", "GRANT r TO u", "REVOKE r FROM u",
		"GRANT PROXY ON a TO b", "REVOKE ALL PRIVILEGES, GRANT OPTION FROM u", "ALTER USER u IDENTIFIED BY 'x'",
		"ALTER USER u ACCOUNT LOCK", "CREATE USER u", "CREATE ROLE r", "RENAME USER a TO b", "SET PASSWORD = PASSWORD('x')",
		"SET PASSWORD FOR u = PASSWORD('x')", "SET DEFAULT ROLE r", "SET GLOBAL max_connections = 1",
		"SET @@global.max_connections = 1", "SET PERSIST max_connections = 1", "SET RESOURCE GROUP g FOR 5",
		"ALTER INSTANCE ROTATE INNODB MASTER KEY", "CREATE SERVER s FOREIGN DATA WRAPPER mysql OPTIONS (HOST 'h')",
		"ALTER SERVER s OPTIONS (HOST 'h')", "CREATE TABLE t (a int) ENGINE=CONNECT TABLE_TYPE=MYSQL CONNECTION='mysql://h/d/t'",
		"CREATE TABLE t (a int) ENGINE=FEDERATED CONNECTION='mysql://h/d/t'", "CREATE TABLE t (a int) ENGINE=SPIDER",
		"CREATE TABLE t (a int) ENGINE = S3", "CREATE TABLE t (a int) DATA DIRECTORY = '/tmp'",
		"CREATE TABLE t (a int) ENGINE=MRG_MyISAM UNION=(a, b)", "CREATE FUNCTION f RETURNS STRING SONAME 'x.so'",
		"ALTER DATABASE d UPGRADE DATA DIRECTORY NAME", "CREATE TABLESPACE s ADD DATAFILE 'x'",
	}},
	{"CREATE TABLE from a query that changes data", engine.EffectUnknown, []string{
		"CREATE TABLE t AS SELECT * FROM u WHERE a IN (SELECT a FROM v) UNION SELECT 1 FROM (DELETE FROM w RETURNING 1) x",
		"CREATE TABLE t (a int); DROP TABLE x", "CREATE TABLE begin (a int); DROP TABLE x",
	}},
	{"anything else", engine.EffectUnknown, []string{"", "1", "WHAT IS THIS", "DELIMITER2 x", "XA", "RENAME", "CHECK", "ANALYZE"}},
}

func effectOf(text string, m mode) engine.Effect {
	st := split(text, m)
	if len(st) != 1 {
		return engine.EffectUnknown
	}
	return st[0].Effect
}

func TestRecognisedForms(t *testing.T) {
	for _, f := range recognised {
		if len(f.examples) == 0 {
			t.Errorf("%s: no example", f.form)
		}
		for _, text := range f.examples {
			if got := effectOf(text, grantMode); got != f.class {
				t.Errorf("%s: %q is %d, want %d", f.form, text, got, f.class)
			}
		}
	}
}

func TestFormsThatAsk(t *testing.T) {
	for _, f := range asking {
		for _, text := range f.examples {
			if got := effectOf(text, grantMode); got != f.class {
				t.Errorf("%s: %q is %d, want %d", f.form, text, got, f.class)
			}
		}
	}
}

// TestGrantAsksWithoutNoAutoCreateUser: without NO_AUTO_CREATE_USER, GRANT to an
// account that does not exist creates it with no password (checked on the
// lab's MariaDB 11.8), so every GRANT asks. REVOKE creates nothing.
func TestGrantAsksWithoutNoAutoCreateUser(t *testing.T) {
	for _, text := range []string{"GRANT SELECT ON d.t TO u@localhost", "GRANT SELECT ON d.* TO u"} {
		if got := effectOf(text, plainMode); got != engine.EffectUnknown {
			t.Errorf("%q without NO_AUTO_CREATE_USER is %d", text, got)
		}
	}
	if got := effectOf("REVOKE SELECT ON d.t FROM u", plainMode); got != engine.EffectStructure {
		t.Errorf("REVOKE without NO_AUTO_CREATE_USER is %d", got)
	}
}

// TestALongDelimiterIsRefused, the second review's L2: a DELIMITER longer than
// maxDelimiter refuses the script; nothing of it runs.
func TestALongDelimiterIsRefused(t *testing.T) {
	long := strings.Repeat("$", 333000)
	script := "DELIMITER " + long + "\n" + strings.Repeat("x", 666000)
	start := time.Now()
	st, err := splitScript(script, plainMode)
	if engine.CodeOf(err) != engine.CodeStatement || len(st) != 0 {
		t.Errorf("a delimiter of %d characters: %d statements, %v", len(long), len(st), err)
	}
	if took := time.Since(start); took > time.Second/2 {
		t.Errorf("refusing took %v", took)
	}
	at := "DELIMITER " + strings.Repeat("$", maxDelimiter) + "\nSELECT 1" + strings.Repeat("$", maxDelimiter)
	if st, err := splitScript(at, plainMode); err != nil || len(st) != 1 || st[0].Text != "SELECT 1" {
		t.Errorf("a delimiter of %d characters: %+v, %v", maxDelimiter, st, err)
	}
}

// TestExecutedCommentsReadAsTheServer: the reading of executed comments, token
// by token without their markers, for the texts whose answers the lab's MariaDB
// 11.8 gave (TestExecutedCommentsPairAsTheServerPairsThem sends both readings to
// the server). The server keeps one mark, not a count of nested openers.
func TestExecutedCommentsReadAsTheServer(t *testing.T) {
	for text, want := range map[string]string{
		"SELECT 2 /*! /*! */ */* + 5 */ 3":                    "SELECT 2 * 3",
		"SELECT 2 /*!/*!*/*/* + 5 */ 3":                       "SELECT 2 * 3",
		"SELECT 2 /*! + 1 /*! + 5 */ * 3":                     "SELECT 2 + 1 + 5 * 3",
		"SELECT 2 /*! + 1 /* c */ + 1 */":                     "SELECT 2 + 1 + 1",
		"SELECT 2 /* /*! */ + 1":                              "SELECT 2 + 1",
		"SELECT 2 /*! + 1 /* /*! */ * 3 */ + 1":               "SELECT 2 + 1 * 3 + 1",
		"SELECT 1 /*!*/ + /*!*/ 1 /*! */":                     "SELECT 1 + 1",
		"UPDATE t SET a = 9 /*! /*! */ */* WHERE id = 1 */ 1": "UPDATE t SET a = 9 * 1",
	} {
		var parts []string
		for _, tok := range whole(text, plainMode) {
			if tok.kind != tokMarker {
				parts = append(parts, text[tok.start:tok.end])
			}
		}
		if got := strings.Join(parts, " "); got != want {
			t.Errorf("%q reads as %q, want %q", text, got, want)
		}
	}
}
