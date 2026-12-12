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
	{"C (sixth review): SQL SECURITY without DEFINER keeps its class", engine.EffectStructure, []string{
		"CREATE SQL SECURITY DEFINER VIEW v AS SELECT 1", "CREATE SQL SECURITY INVOKER VIEW v AS SELECT 1",
		"CREATE PROCEDURE p() SQL SECURITY DEFINER SELECT 1", "CREATE FUNCTION f() RETURNS INT SQL SECURITY DEFINER RETURN 1",
		"CREATE ALGORITHM = MERGE VIEW v AS SELECT 1",
	}},
	{"SELECT, VALUES, TABLE, WITH ... SELECT", engine.EffectRead, []string{
		"SELECT * FROM t", "select a, b from d.t where c in (select c from u) order by a limit 5",
		"SELECT * FROM t FOR UPDATE", "SELECT * FROM t LOCK IN SHARE MODE", "SELECT t.delete, `update`, `delete` FROM t",
		"SELECT INSERT('abc', 1, 1, 'x'), REPLACE('a', 'a', 'b')", "SELECT LOAD_FILE('/etc/hostname')",
		"VALUES (1), (2)", "WITH x AS (SELECT 1) SELECT * FROM x", "SELECT PREVIOUS VALUE FOR s", "SELECT LAST_INSERT_ID()",
		"SELECT 1 /*! + 1 */", "/*! SELECT 1 */",
		// M3 of the fifth review: reads of the server's own databases stay reads.
		"SELECT * FROM mysql.user", "SELECT * FROM information_schema.tables", "SELECT * FROM sys.x JOIN performance_schema.threads",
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
		"EXPLAIN EXTENDED SELECT 1", "EXPLAIN PARTITIONS SELECT * FROM t", "DESCRIBE d.t c", "DESC t 'a%'",
		"EXPLAIN FOR CONNECTION 5", "EXPLAIN WITH x AS (SELECT 1) SELECT * FROM x",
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
		"CREATE DATABASE d", "CREATE SCHEMA IF NOT EXISTS d CHARACTER SET utf8mb4",
		"CREATE SEQUENCE s START WITH 1",
	}},
	{"CREATE VIEW, PROCEDURE, FUNCTION, TRIGGER, PACKAGE: definitions that run later", engine.EffectStructure, []string{
		"CREATE VIEW v AS SELECT * FROM t", "CREATE PROCEDURE p() BEGIN DELETE FROM t; END", "CREATE FUNCTION f(a int) RETURNS int DETERMINISTIC RETURN a",
		"CREATE AGGREGATE FUNCTION f(a int) RETURNS int BEGIN RETURN 1; END",
		"CREATE TRIGGER g BEFORE INSERT ON t FOR EACH ROW SET NEW.a = 1",
		"ALTER VIEW v AS SELECT 2",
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
		"ALTER VIEW v AS SELECT 2", "ALTER PROCEDURE p COMMENT 'x'",
		"ALTER FUNCTION f COMMENT 'x' CONTAINS SQL", "ALTER SEQUENCE s RESTART WITH 5",
	}},
	{"RENAME TABLE", engine.EffectStructure, []string{"RENAME TABLE t TO u", "RENAME TABLES t TO u, v TO w"}},
	{"transactions", engine.EffectTransaction, []string{
		"BEGIN", "BEGIN WORK", "START TRANSACTION", "START TRANSACTION READ ONLY", "COMMIT", "COMMIT WORK AND CHAIN",
		"ROLLBACK", "ROLLBACK TO SAVEPOINT a", "SAVEPOINT a", "RELEASE SAVEPOINT a", "XA START 'x'", "XA END 'x'",
	}},
	{"SET of the session, USE, DEALLOCATE and DROP PREPARE, UNLOCK TABLES", engine.EffectSession, []string{
		"SET autocommit = 0", "SET @@SESSION.sql_mode = ''", "SET SESSION max_statement_time = 5", "SET @a = 1",
		"SET NAMES utf8mb4", "SET CHARACTER SET utf8mb4", "SET TRANSACTION ISOLATION LEVEL READ COMMITTED", "SET ROLE r",
		"USE d", "DEALLOCATE PREPARE s", "DROP PREPARE s", "UNLOCK TABLES", "SELECT @a := 1",
		"EXPLAIN SELECT a INTO @x FROM t",
	}},
	{"SET STATEMENT of the listed variables FOR a statement that changes no data: that statement's class", engine.EffectRead, []string{
		"SET STATEMENT max_statement_time = 1 FOR SELECT 1",
		"SET STATEMENT max_statement_time = 1.5, lock_wait_timeout = 5, innodb_lock_wait_timeout = 2 FOR SELECT * FROM t",
		"SET STATEMENT optimizer_switch = 'index_merge=off', join_cache_level = 2 FOR SELECT * FROM t",
		"SET STATEMENT sort_buffer_size = 262144, tmp_table_size = DEFAULT FOR SELECT * FROM t ORDER BY a",
		"set statement Join_Buffer_Size = 262144 for set statement optimizer_search_depth = 0 for select 1",
	}},
	{"SET STATEMENT of the listed variables FOR a change of structure", engine.EffectStructure, []string{
		"SET STATEMENT lock_wait_timeout = 1 FOR ALTER TABLE t ADD c int",
		"SET STATEMENT max_statement_time = 10 FOR CREATE INDEX i ON t (a)",
	}},
	{"a query that takes a sequence's value", engine.EffectWrite, []string{
		"SELECT NEXT VALUE FOR s", "SELECT GET_LOCK('a', 1), NEXTVAL(s)",
	}},
	// The acting list (classify.go), one name per example: TestActingList
	// holds the list and these forms to each other.
	{"acting functions: a sequence's value", engine.EffectWrite, []string{"SELECT NEXTVAL(s)", "SELECT SETVAL(s, 1)"}},
	{"acting functions: named locks and the session's last id", engine.EffectSession, []string{
		"SELECT GET_LOCK('a', 1)", "SELECT RELEASE_LOCK('a')", "SELECT RELEASE_ALL_LOCKS()", "SELECT LAST_INSERT_ID(5)",
	}},
	// The fourth review's C1 (sql.go, touching): the ordinary forms of
	// numbers, literals with a prefix and names after "@" keep their class.
	{"numbers and prefixed literals that touch nothing", engine.EffectRead, []string{
		"SELECT 1.5, 2", "SELECT (1.5)", "SELECT 1.5;", "SELECT * FROM t LIMIT 10", "SELECT * FROM t LIMIT 10,20",
		"SELECT 0x1F, 0b101, 1e-5, 1E+5, 1.5e3, .5, 1., 10", "SELECT x'1F', X'1f', b'101', B'0', N'a', n'a', _utf8mb4'a', _binary'b'",
		"SELECT 'a''b', \"a\"\"b\", `a``b` FROM t", "SELECT @a.b, @1e5zq, @véq, @@session.autocommit, @@autocommit",
		"SELECT t.1e1 FROM t", "SELECT a FROM t WHERE b = 1.5 AND c = 'x' ORDER BY 1", "SELECT 2--1", "SELECT 1-1",
	}},
	{"numbers that touch nothing: writes and structure", engine.EffectWrite, []string{
		"UPDATE t SET a = 1.5 WHERE id = 1", "UPDATE t SET a=1.5 WHERE id=1", "INSERT INTO t SET a = 1.5e3",
		"DELETE FROM t WHERE a = .5",
	}},
	{"numbers, hosts and column names that touch nothing: structure", engine.EffectStructure, []string{
		"ALTER TABLE t AUTO_INCREMENT = 1e1", "ALTER TABLE t AUTO_INCREMENT=10, MAX_ROWS=1000",
		"CREATE SEQUENCE s ENGINE=InnoDB", "ALTER SEQUENCE s RESTART 1",
		"CREATE TABLE files (id int, file_name varchar(100), uri text, module int, table_type int)",
		"ALTER TABLE t ADD COLUMN file_name int",
	}},
	{"COMMIT and ROLLBACK that keep the connection", engine.EffectTransaction, []string{
		"COMMIT NO RELEASE", "ROLLBACK AND NO CHAIN NO RELEASE", "COMMIT WORK AND CHAIN NO RELEASE",
	}},
	{"C1 (fifth review): the bytes on the list keep their class", engine.EffectRead, []string{
		"SELECT !a, a != b, a >= b, a >> 1, a <=> b, a <> b, a << 1, a && b, a || b, a % b, (a + b) ^ ~c, -a, a / b, a * b FROM t",
		"SELECT 1 + .5", "SELECT a$b, `$a` FROM t", "SELECT 1 /*+ hint */", "SELECT 1 # c\n", "SELECT 1 -- c",
		"SELECT\t1\n,\r2\f,\v3", "SELECT 'a\\'b', \"\\\"\", '[{?}]'", "SELECT 1 /* \\N ? { } */",
	}},
	{"SET of variables not on the list of laterVariables", engine.EffectSession, []string{
		"SET @v = 1e5", "SET SESSION sort_buffer_size = 262144, @a = 1", "SET @storage = 1",
	}},
	{"the completeness audit (fifth review): CHECK VIEW", engine.EffectRead, []string{
		"CHECK VIEW v",
	}},
	{"the completeness audit (fifth review): kinds that change structure only", engine.EffectStructure, []string{
		"CREATE SPATIAL INDEX k ON t (g)",
	}},
}

// asking are the forms that ask: destructive ones and unknown ones.
var asking = []form{
	{"H2 (eighth review): OR REPLACE of a view or a routine resets whose rights it runs with", engine.EffectUnknown, []string{
		"CREATE OR REPLACE VIEW v AS SELECT 1", "CREATE OR REPLACE VIEW db.v AS SELECT v FROM db.secret",
		"CREATE OR REPLACE SQL SECURITY INVOKER VIEW v AS SELECT 1", "CREATE OR REPLACE ALGORITHM = MERGE VIEW v AS SELECT 1",
		"CREATE OR REPLACE PROCEDURE p() DELETE FROM t", "CREATE OR REPLACE PROCEDURE db.p() SELECT v FROM db.secret",
		"CREATE OR REPLACE FUNCTION f() RETURNS INT SQL SECURITY DEFINER RETURN 1",
		"CREATE OR REPLACE FUNCTION db.f() RETURNS TEXT READS SQL DATA RETURN (SELECT v FROM db.secret LIMIT 1)",
		"CREATE OR REPLACE AGGREGATE FUNCTION f(a int) RETURNS int BEGIN RETURN 1; END",
		"CREATE OR REPLACE TRIGGER g BEFORE INSERT ON t FOR EACH ROW SET NEW.a = 1",
		"CREATE OR REPLACE PACKAGE pk AS FUNCTION f RETURN INT; END", "CREATE OR REPLACE PACKAGE BODY pk AS FUNCTION f RETURN INT AS BEGIN RETURN 1; END; END",
	}},
	{"5 (seventh review): an ALTER that sets SQL SECURITY", engine.EffectUnknown, []string{
		"ALTER PROCEDURE m.p SQL SECURITY DEFINER", "ALTER FUNCTION f SQL SECURITY INVOKER", "ALTER SQL SECURITY INVOKER VIEW v AS SELECT 2",
		"ALTER ALGORITHM = MERGE SQL SECURITY DEFINER VIEW v AS SELECT 1", "ALTER PROCEDURE p COMMENT 'x' SQL SECURITY DEFINER",
		"alter function `f` sql security definer",
	}},
	{"8 (seventh review): writing the history of a system-versioned table", engine.EffectUnknown, []string{
		"SET system_versioning_insert_history = 1", "SET SESSION system_versioning_insert_history = ON",
		"SET @@system_versioning_insert_history = 1", "SET @@session.`system_versioning_insert_history` = 1",
		"SET a = 1, system_versioning_insert_history = 1",
	}},
	{"J (sixth review): privileged variables and variables that switch a check off", engine.EffectUnknown, []string{
		"SET sql_log_off = 1", "SET SESSION skip_replication = 1", "SET @@server_id = 7", "SET gtid_domain_id = 1",
		"SET @@session.gtid_seq_no = 100", "SET binlog_format = 'STATEMENT'", "SET log_slow_query = 0",
		"SET foreign_key_checks = 0", "SET unique_checks = 0", "SET check_constraint_checks = 0",
		"SET a = 1, `FOREIGN_KEY_CHECKS` = 0", "SET pseudo_thread_id = 1", "SET wsrep_on = 0", "SET LOCAL binlog_row_image = 'MINIMAL'",
	}},
	{"C (sixth review): an explicit DEFINER changes whose rights a definition runs with", engine.EffectUnknown, []string{
		"CREATE ALGORITHM = MERGE DEFINER = CURRENT_USER SQL SECURITY INVOKER VIEW v AS SELECT 1",
		"CREATE DEFINER = `u`@`localhost` PROCEDURE p() SELECT 1",
		"CREATE DEFINER = 'u'@'%' FUNCTION f() RETURNS int RETURN 1",
		"ALTER DEFINER = CURRENT_USER VIEW v AS SELECT 2",
		"CREATE DEFINER = u@h.example VIEW v AS SELECT 1",
		"CREATE DEFINER = u@127.0.0.1 VIEW v AS SELECT 1",
		"CREATE DEFINER = 'u'@'10.0.0.1' VIEW v AS SELECT 1",
		"CREATE DEFINER = CURRENT_USER() VIEW v AS SELECT 1",
		"CREATE OR REPLACE DEFINER = root@localhost VIEW v AS SELECT 1",
		"CREATE DEFINER = root@localhost TRIGGER g BEFORE INSERT ON t FOR EACH ROW SET NEW.a = 1",
		"CREATE DEFINER = CURRENT_ROLE PROCEDURE p() SELECT 1",
		"ALTER ALGORITHM = MERGE DEFINER = root@localhost VIEW v AS SELECT 1",
		"CREATE definer = root@localhost SQL SECURITY DEFINER VIEW v AS SELECT 1",
	}},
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
		"SELECT 1 /*! , (DELETE FROM t) */",
		// A word that opens a statement which changes data, used as a name
		// without quotes, asks: LOAD (LOAD DATA, LOAD XML), CALL, DO.
		"SELECT delete FROM t", "SELECT load FROM t", "SELECT a FROM t WHERE call = 1", "(SELECT 1)",
	}},
	{"acting functions: plugins that run statements on other servers or change the server's state", engine.EffectUnknown, []string{
		"SELECT SPIDER_DIRECT_SQL('x', '', '')", "SELECT spider_bg_direct_sql('x', '', '')", "SELECT SPIDER_COPY_TABLES('t', '0', '1')",
		"SELECT LOAD_REWRITE_RULES()", "SELECT spider_flush_table_mon_cache()",
		// L4 of the third review: Mroonga's functions, by their prefix (not
		// run: the lab has no Mroonga).
		"SELECT mroonga_command('table_create t')", "SELECT group_replication_set_as_primary('x')",
		"SELECT asynchronous_connection_failover_add_source('c', 'h', 3306, '', 50)", "SELECT audit_log_filter_flush()",
		"SELECT keyring_key_remove('k', 'u')", "SELECT version_tokens_set('a=1')", "SELECT mysql_firewall_flush_status()",
		"SELECT firewall_group_enlist('g', 'u')", "SELECT set_firewall_mode('u', 'OFF')", "SELECT masking_dictionary_remove('d')",
		"SELECT gen_dictionary_drop('d')", "SELECT service_get_write_locks('n', 'l', 1)", "SELECT service_release_locks('n')",
	}},
	{"EXPLAIN that runs, ANALYZE of a statement, EXPLAIN forms not listed (L1 of the third review)", engine.EffectUnknown, []string{
		"EXPLAIN ANALYZE SELECT 1", "EXPLAIN DELETE FROM t", "ANALYZE DELETE FROM t", "ANALYZE SELECT 1",
		"EXPLAIN FORMAT=JSON ANALYZE SELECT 1", "DESCRIBE ANALYZE SELECT 1", "EXPLAIN /*! ANALYZE */ SELECT 1",
		"EXPLAIN FORMAT=JSON INTO @x SELECT 1", "EXPLAIN SELECT * FROM t INTO OUTFILE '/tmp/x'", "EXPLAIN (SELECT 1)",
		"EXPLAIN UPDATE t SET a = 1 WHERE id = 1", "EXPLAIN FORMAT=(1) SELECT 1", "EXPLAIN t c d", "EXPLAIN DELETE",
	}},
	{"an INSERT or REPLACE that runs another changing statement", engine.EffectUnknown, []string{
		"INSERT INTO t SELECT * FROM u WHERE a IN (SELECT 1) RETURNING (DELETE)", "REPLACE INTO t VALUES (1) ; DELETE FROM t",
	}},
	{"SET STATEMENT ... FOR a statement that changes data", engine.EffectUnknown, []string{
		"SET STATEMENT max_statement_time = 1 FOR DELETE FROM t",
		"SET STATEMENT max_statement_time = 1 FOR SET STATEMENT lock_wait_timeout = 2 FOR DELETE FROM t",
		"SET STATEMENT max_statement_time = 1 FOR UPDATE t SET a = 1 WHERE id = 1", "SET STATEMENT max_statement_time = 1",
		"SET STATEMENT max_statement_time = 1 FOR LOAD DATA INFILE 'x' INTO TABLE t",
	}},
	{"H2 of the third review: SET STATEMENT of a variable that is not listed, or of a value that is not plain", engine.EffectUnknown, []string{
		"SET STATEMENT sql_mode='' FOR GRANT SELECT ON d.t TO newuser@'%'", "SET STATEMENT sql_mode = 'ANSI_QUOTES' FOR SELECT 1",
		"SET STATEMENT a=(SELECT 1 FOR UPDATE) FOR SELECT 1", "SET STATEMENT a=1 FOR SELECT 1",
		"SET STATEMENT character_set_client = latin1 FOR SELECT 1", "SET STATEMENT default_storage_engine = BLACKHOLE FOR CREATE TABLE t (a int)",
		"SET STATEMENT foreign_key_checks = 0 FOR ALTER TABLE t ADD c int", "SET STATEMENT unique_checks = 0 FOR SELECT 1",
		"SET STATEMENT sql_log_bin = 0 FOR SELECT 1", "SET STATEMENT autocommit = 0 FOR SELECT 1",
		"SET STATEMENT max_statement_time = @x FOR SELECT 1", "SET STATEMENT max_statement_time = 1 + 1 FOR SELECT 1",
		"SET STATEMENT max_statement_time = f() FOR SELECT 1", "SET STATEMENT max_statement_time = (1) FOR SELECT 1",
		"SET STATEMENT @@max_statement_time = 1 FOR SELECT 1", "SET STATEMENT max_statement_time 1 FOR SELECT 1",
		"SET STATEMENT max_statement_time = 1, sql_mode = '' FOR SELECT 1", "SET STATEMENT max_statement_time = 1 sql_mode FOR SELECT 1",
		"SET STATEMENT max_statement_time = 1 FOR", "SET STATEMENT max_statement_time = - x FOR SELECT 1",
	}},
	{"H1 (fifth review): every GRANT and REVOKE, rights on objects included", engine.EffectUnknown, []string{
		"GRANT SELECT ON d.t TO u@localhost", "GRANT SELECT, INSERT ON d.* TO 'u'@'%'", "GRANT EXECUTE ON PROCEDURE d.p TO u",
		"REVOKE SELECT ON d.t FROM u@localhost", "GRANT ALL ON * TO u", "REVOKE ALL PRIVILEGES ON d.* FROM `u`@`localhost`",
		"GRANT ALL ON `%`.* TO u", "GRANT SELECT ON `mysq_`.* TO u", "GRANT SELECT ON `my%`.t TO u",
		"SET STATEMENT max_statement_time = 10 FOR GRANT SELECT ON d.t TO u",
		"GRANT SELECT ON d.t TO u@127.0.0.1", "GRANT SELECT ON d.t TO 'u'@'10.0.0.1'",
	}},
	{"GRANT and REVOKE on the server's own databases", engine.EffectUnknown, []string{
		"GRANT SELECT ON mysql.user TO u", "GRANT ALL ON `mysql`.* TO u", "REVOKE SELECT ON MySQL.user FROM u",
		"GRANT SELECT ON TABLE mysql.db TO u", "GRANT UPDATE ON performance_schema.setup_instruments TO u",
		"GRANT EXECUTE ON sys.* TO u", "GRANT EXECUTE ON PROCEDURE sys.ps_setup_enable_instrument TO u",
		"GRANT INSERT ON `mysql`.`global_priv` TO u",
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
	// The fourth review's C1 and H2: a word behind a number (sql.go, touching).
	{"C1 (fourth review): a table option's number touching ENGINE, every option that takes a number", engine.EffectUnknown, []string{
		"ALTER TABLE v AUTO_INCREMENT=1e1ENGINE=BLACKHOLE", "ALTER TABLE v AUTO_INCREMENT=1e1ENGINE=MyISAM",
		"ALTER TABLE v AVG_ROW_LENGTH=1e1ENGINE=BLACKHOLE", "ALTER TABLE v CHECKSUM=1.0ENGINE=BLACKHOLE",
		"ALTER TABLE v DELAY_KEY_WRITE=1e0ENGINE=BLACKHOLE", "ALTER TABLE v KEY_BLOCK_SIZE=1e3ENGINE=BLACKHOLE",
		"ALTER TABLE v MAX_ROWS=1.5ENGINE=BLACKHOLE", "ALTER TABLE v MIN_ROWS=.5ENGINE=BLACKHOLE",
		"ALTER TABLE v PACK_KEYS=1e0ENGINE=BLACKHOLE", "ALTER TABLE v PAGE_CHECKSUM=1.0ENGINE=BLACKHOLE",
		"ALTER TABLE v STATS_AUTO_RECALC=1e0ENGINE=BLACKHOLE", "ALTER TABLE v STATS_PERSISTENT=1.ENGINE=BLACKHOLE",
		"ALTER TABLE v STATS_SAMPLE_PAGES=1e1ENGINE=BLACKHOLE", "ALTER TABLE v TRANSACTIONAL=1e0ENGINE=BLACKHOLE",
		"ALTER TABLE t AUTO_INCREMENT=1.5UNION=(t1)", "ALTER TABLE t MAX_ROWS=1.5REMOVE PARTITIONING",
		"CREATE TABLE t (a int) MAX_ROWS=1e1ENGINE=BLACKHOLE",
	}},
	{"C1 and H2 (fourth review): INTO, WHERE and names behind a number", engine.EffectUnknown, []string{
		"SELECT 'x', 1.5INTO OUTFILE '/tmp/x'", "SELECT .5INTO @v", "SELECT 7, 1e0INTO @v", "SELECT 1.0INTO @p, @q",
		"SELECT 7, 1.5INTO @p, @q", "UPDATE t SET a=1.5WHERE id=1", "DELETE FROM t WHERE a=1e0OR 1",
		"SELECT 1.5abc, .5def, 1e5jkl", "SELECT 1abc", "SELECT 0x1Fmno", "SELECT 0X1F", "SELECT 0X10", "SELECT 0B1", "SELECT 0X", "SELECT 0b2", "SELECT 1'x'",
		"SELECT 1\"x\"", "SELECT 1`x`", "SELECT 1.5.6", "SELECT 1..2", "SELECT 1e+5zq", "SELECT 1.e5x", "SELECT 1e",
		"SELECT 1e+x", "SELECT 1.5e", "SELECT t.1e1x FROM t", "SELECT 1@a", "SELECT 1.5é", "SELECT 1_000", "SELECT 1$",
	}},
	{"C1 (fourth review): strings, quoted names and words touching", engine.EffectUnknown, []string{
		"SELECT 'a'INTO @v", "SELECT 'a'zq", "SELECT 'a'1", "SELECT `a`b FROM t", "SELECT 'a'\"b\"", "SELECT \"a\"'b'",
		"SELECT 1 FROM t WHERE a='x'AND b=1", "SELECT abc'def'", "SELECT DATE'2024-01-01'", "SELECT X'1G'",
		"SELECT X'41''zq'", "SELECT x'1F'zq", "SELECT n\"a\"", "SELECT N`a`", "SELECT @a'x'", "SELECT @'q'INTO OUTFILE '/tmp/x'",
		"SELECT a`b` FROM t",
	}},
	{"the number touches nothing, ENGINE asks for its own reason", engine.EffectDestructive, []string{
		"ALTER TABLE v AUTO_INCREMENT=1e1 ENGINE=MyISAM", "ALTER TABLE v MAX_ROWS=1.5 ENGINE=BLACKHOLE",
	}},
	{"L6 (fourth review): a change of rows in the server's own databases", engine.EffectUnknown, []string{
		"INSERT INTO mysql.global_priv VALUES ('%', 'x', '{}')", "DELETE FROM mysql.global_priv WHERE User = 'x'",
		"UPDATE performance_schema.setup_consumers SET ENABLED = 'NO' WHERE NAME = 'x'",
		"REPLACE INTO `mysql`.`proxies_priv` VALUES (1)", "INSERT INTO t SELECT * FROM mysql.user",
		"DELETE t FROM t JOIN sys.x ON 1 WHERE t.a = 1", "UPDATE `MySQL`.user SET x = 1 WHERE y = 1",
		"INSERT INTO t VALUES (1) ON DUPLICATE KEY UPDATE a = (SELECT 1 FROM performance_schema.threads)",
	}},
	{"L7 (fourth review): statements that end the connection or change what later statements do", engine.EffectUnknown, []string{
		"COMMIT RELEASE", "COMMIT WORK RELEASE", "COMMIT AND NO CHAIN RELEASE", "ROLLBACK RELEASE", "ROLLBACK WORK AND NO CHAIN RELEASE",
		"SET default_storage_engine = BLACKHOLE", "SET SESSION default_tmp_storage_engine = MEMORY",
		"SET LOCAL enforce_storage_engine = BLACKHOLE", "SET @@sql_log_bin = 0", "SET @@session.sql_log_bin = 0",
		"SET autocommit = 1, sql_log_bin = 0", "SET `default_storage_engine` = BLACKHOLE", "SET storage_engine = BLACKHOLE",
		"SET completion_type = RELEASE", "SET @@SESSION.completion_type = 2", "set Default_Storage_Engine = 'BLACKHOLE'",
	}},
	{"the CONNECT engine, and its options that reach files, servers, tables and libraries", engine.EffectUnknown, []string{
		"CREATE TABLE t (a int) ENGINE=CONNECT", "CREATE TABLE t (a int) ENGINE=CONNECT TABLE_TYPE=DOS",
		"CREATE TABLE t (a int) TABLE_TYPE=CSV FILE_NAME='/etc/passwd'", "CREATE TABLE t (a int) FILE_NAME '/etc/passwd'",
		"ALTER TABLE t COMMENT = 'x' FILE_NAME = '/etc/passwd'", "CREATE TABLE t (a int) ENGINE=CONNECT TABLE_TYPE=OEM MODULE='x.so' SUBTYPE='y'",
		"CREATE TABLE t (a int) HTTP='http://h/x' TABLE_TYPE=JSON", "CREATE TABLE t (a int) SRCDEF='DELETE FROM u'",
		"CREATE TABLE t (a int) TABNAME='u' DBNAME='mysql'", "ALTER TABLE t OPTION_LIST='Execsrc=1'",
	}},
	{"H2 (fifth review): a sequence's table options that reach files, servers and engines", engine.EffectUnknown, []string{
		"CREATE SEQUENCE s ENGINE=MyISAM DATA DIRECTORY='/tmp/x' INDEX DIRECTORY='/tmp/x'",
		"CREATE SEQUENCE s ENGINE=CONNECT", "CREATE SEQUENCE s CONNECTION='mysql://h/d/t'", "CREATE SEQUENCE s ENGINE=FEDERATED",
		"CREATE OR REPLACE SEQUENCE s DATA DIRECTORY = '/tmp/x'", "CREATE SEQUENCE s FILE_NAME = '/etc/passwd'",
		"ALTER SEQUENCE s ENGINE=CONNECT", "ALTER SEQUENCE s DATA DIRECTORY='/tmp'", "ALTER SEQUENCE s CONNECTION='mysql://h/d/t'",
		"ALTER SEQUENCE s ENGINE=SPIDER", "ALTER SEQUENCE s UNION = (a, b)",
	}},
	{"a sequence whose engine changes", engine.EffectDestructive, []string{"ALTER SEQUENCE s ENGINE=Aria"}},
	{"M3 (fifth review): a change that names one of the server's own databases anywhere", engine.EffectUnknown, []string{
		"RENAME TABLE mysql.global_priv TO x", "RENAME TABLE t TO mysql.t", "ALTER TABLE mysql.x RENAME TO y",
		"CREATE VIEW v AS SELECT * FROM mysql.global_priv", "ALTER DATABASE mysql CHARACTER SET utf8mb4",
		"CREATE TABLE t AS SELECT * FROM mysql.user", "CREATE TRIGGER g BEFORE INSERT ON t FOR EACH ROW DELETE FROM mysql.user",
		"CREATE PROCEDURE p() UPDATE `mysql`.user SET x = 1", "CREATE DATABASE IF NOT EXISTS sys", "CREATE INDEX k ON mysql.db (a)",
		"ALTER TABLE information_schema.tables ADD c int", "CREATE TABLE performance_schema.t (a int)",
		"ALTER DATABASE IF EXISTS sys COMMENT = 'x'", "CREATE SCHEMA performance_schema",
	}},
	{"M3 (fifth review): user, @ and host of an account touch", engine.EffectUnknown, []string{
		"CREATE DEFINER = u @h VIEW v AS SELECT 1", "CREATE DEFINER = u@ h VIEW v AS SELECT 1",
		"CREATE DEFINER = 'u' @'h' VIEW v AS SELECT 1", "CREATE DEFINER = u@h .x VIEW v AS SELECT 1",
	}},
	{"C1 (fifth review): a byte that is not on the list of what sql.go reads", engine.EffectUnknown, []string{
		`SELECT 7, \NINTO @a, @b`, `SELECT \NINTO OUTFILE '/tmp/x'`, `SELECT \N`, `SELECT a FROM t WHERE b <=> \N`,
		`UPDATE t SET a = \N WHERE id = 1`, `INSERT INTO t VALUES (\N)`, `SELECT \x`, "SELECT ?", "SELECT a FROM t WHERE b = ?",
		"SELECT {fn NOW()}", "SELECT {d '2024-01-01'}", "SELECT [a] FROM t", "SELECT $a FROM t", "SELECT 1 FROM $t",
		"SELECT 1\x01", "SELECT\x7f1", "SELECT 1\x1b", "SELECT 1\x00", "SELECT\x0e1",
	}},
	{"REPAIR PARTITION, alone or after an action that keeps rows", engine.EffectUnknown, []string{
		"ALTER TABLE t REPAIR PARTITION p", "ALTER TABLE t COMMENT = 'x' REPAIR PARTITION p1",
		"ALTER TABLE t ALGORITHM = INPLACE REPAIR PARTITION p1",
	}},
	{"the completeness audit (fifth review): kinds that run other statements, load code, reach files or are not read here", engine.EffectUnknown, []string{
		"BACKUP LOCK t", "BACKUP UNLOCK", "CREATE VECTOR INDEX k ON t (v)", "CREATE PACKAGE k AS FUNCTION f() RETURNS int; END",
		"CREATE PACKAGE BODY k AS FUNCTION f() RETURNS int AS BEGIN RETURN 1; END; END", "CREATE LOGFILE GROUP g ADD UNDOFILE 'x'",
		"EXECUTE IMMEDIATE 'DROP TABLE t'", "GET DIAGNOSTICS @n = NUMBER", "INSTALL PLUGIN p SONAME 'x'",
		"LOAD XML INFILE 'x' INTO TABLE t", "LOAD INDEX INTO CACHE t", "RESIGNAL", "CASE WHEN 1 THEN DELETE FROM t; END CASE",
		"l: LOOP LEAVE l; END LOOP", "WHILE 0 DO DELETE FROM t; END WHILE", "REPEAT DELETE FROM t; UNTIL 1 END REPEAT",
		"FOR i IN 1..2 DO DELETE FROM t; END FOR",
	}},
	{"the completeness audit (fifth review): DROP of every kind of object", engine.EffectDestructive, []string{
		"DROP TEMPORARY TABLE t", "DROP INDEX k ON t", "DROP ROLE r", "DROP VIEW v", "DROP EVENT e", "DROP TRIGGER g", "DROP SERVER s",
		"DROP SEQUENCE s", "DROP PROCEDURE p", "DROP FUNCTION f", "DROP PACKAGE k",
	}},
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

// TestEveryGrantAsks: the fifth review's H1. Every GRANT and REVOKE asks, under
// every sql_mode and in every default database.
func TestEveryGrantAsks(t *testing.T) {
	for _, m := range []mode{plainMode, grantMode, grantMode.inDatabase("d"), grantMode.inDatabase("mysql")} {
		for _, text := range []string{"GRANT SELECT ON d.t TO u@localhost", "GRANT SELECT ON d.* TO u",
			"REVOKE SELECT ON d.t FROM u", "GRANT SELECT ON * TO u", "REVOKE SELECT ON `user` FROM u"} {
			if got := effectOf(text, m); got != engine.EffectUnknown {
				t.Errorf("%q under %+v is %d", text, m, got)
			}
		}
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

// TestUnderLatin1EverythingAsks: the third review's C1. Under latin1 the server
// reads the byte 0xA0 as white space, so the second byte of U+0120 (C4 A0) ends
// a name that this file reads whole; every text is unknown under a character
// set other than utf8mb4 and utf8mb3, the harmless ones too. Under utf8mb4 the
// same texts keep their class (the server reads U+0120 as part of the name).
func TestUnderLatin1EverythingAsks(t *testing.T) {
	latin1 := modeOf("IGNORE_BAD_TABLE_OPTIONS,NO_AUTO_CREATE_USER").withCharset("latin1")
	utf8 := modeOf("IGNORE_BAD_TABLE_OPTIONS,NO_AUTO_CREATE_USER").withCharset("utf8mb4")
	for text, underUTF8 := range map[string]engine.Effect{
		"ALTER TABLE t COMMENT='x' o=xĠENGINE=BLACKHOLE":  engine.EffectStructure,
		"SELECT 1 xĠINTO OUTFILE '/tmp/x'":                engine.EffectRead,
		"GRANT SELECT ON db.t TO userĠIDENTIFIED BY 'pw'": engine.EffectUnknown,
		"SELECT 1":                                           engine.EffectRead,
		"SET NAMES utf8mb4":                                  engine.EffectSession,
		"UPDATE t SET a = 1 WHERE id = 1":                    engine.EffectWrite,
		"DELETE FROM t WHERE xĠ= 1":                          engine.EffectWrite,
		"SELECT * FROM t WHERE a = 'Ġ'":                      engine.EffectRead,
		"INSERT INTO t VALUES (1)":                           engine.EffectWrite,
		"CREATE TABLE t (a int) COMMENT 'é' ENGINE = InnoDB": engine.EffectStructure,
	} {
		if got := effectOf(text, latin1); got != engine.EffectUnknown {
			t.Errorf("under latin1 %q is %d, want unknown", text, got)
		}
		if got := effectOf(text, utf8); got != underUTF8 {
			t.Errorf("under utf8mb4 %q is %d, want %d", text, got, underUTF8)
		}
	}
}

// TestWritesInTheServersOwnDatabase, the fourth review's L6: a statement that
// changes rows while the connection's default database is one of the server's
// own reaches its tables without naming the database, and asks.
func TestWritesInTheServersOwnDatabase(t *testing.T) {
	writes := []string{"INSERT INTO global_priv VALUES (1)", "REPLACE INTO user VALUES (1)",
		"UPDATE setup_consumers SET ENABLED = 'NO' WHERE NAME = 'x'", "DELETE FROM global_priv WHERE User = 'x'",
		"DELETE g FROM global_priv g JOIN x ON 1 WHERE g.a = 1"}
	for _, db := range []string{"mysql", "MYSQL", "performance_schema", "sys"} {
		for _, text := range writes {
			if got := effectOf(text, grantMode.inDatabase(db)); got != engine.EffectUnknown {
				t.Errorf("in %s %q is %d", db, text, got)
			}
		}
	}
	for _, text := range writes {
		if got := effectOf(text, grantMode.inDatabase("d")); got != engine.EffectWrite {
			t.Errorf("in d %q is %d", text, got)
		}
	}
}

// TestActingList holds the list of acting functions (classify.go) and the
// specification tables to each other: every name and prefix of the list is
// called in an example of a form of its class, and every example of a form
// named "acting functions" calls a function of the list with the form's class.
// Removing an entry from the list, or adding an example the list does not
// cover, fails here.
func TestActingList(t *testing.T) {
	type example struct {
		text  string
		class engine.Effect
	}
	var all []example
	for _, f := range append(append([]form{}, recognised...), asking...) {
		for _, text := range f.examples {
			all = append(all, example{text, f.class})
			if !strings.HasPrefix(f.form, "acting functions") {
				continue
			}
			tokens := whole(text, grantMode)
			var names []string
			for i := range tokens {
				if name := callName(tokens, i); name != "" {
					names = append(names, name)
				}
			}
			if len(names) != 1 {
				t.Errorf("%s: %q calls %v; an example of the acting list calls one function", f.form, text, names)
				continue
			}
			if e, ok := actingCall(names[0]); !ok || e != f.class {
				t.Errorf("%s: %q calls %s, which the list has as %d (listed %v), want %d", f.form, text, names[0], e, ok, f.class)
			}
		}
	}
	calledIn := func(name string, class engine.Effect, prefix bool) bool {
		for _, ex := range all {
			if ex.class != class {
				continue
			}
			tokens := whole(ex.text, grantMode)
			for i := range tokens {
				called := callName(tokens, i)
				if called == name || (prefix && strings.HasPrefix(called, name)) {
					return true
				}
			}
		}
		return false
	}
	for name, class := range acting {
		if !calledIn(name, class, false) {
			t.Errorf("the acting list's %s (%d) is called in no example of its class", name, class)
		}
	}
	for _, prefix := range actingPrefixes {
		if !calledIn(prefix, engine.EffectUnknown, true) {
			t.Errorf("the acting prefix %s is called in no example that asks", prefix)
		}
	}
}
