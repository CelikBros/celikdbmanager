package mariadb

import "testing"

// grammarKinds is every kind of top-level statement of MariaDB 11.8, each with
// at least one example: the alternatives of the grammar's verb_clause (sql/
// sql_yacc.yy of the 11.8 branch, 59 of them), the statements beside it in
// directly_executable_statement (BEGIN, and the compound statements), and the
// kinds of object of the create, alter, drop, create_routine and drop_routine
// rules. Four alternatives of verb_clause cannot be written in a text the
// console sends: keep_gcc_happy and parse_vcol_expr and partition_entry stand
// on tokens the lexer makes only for the server's own reading of a stored
// column or partition expression, and raise_stmt_oracle exists under
// sql_mode=ORACLE only, under which every statement is unknown (modeOf). The
// fifth review of 4 December 2026 asked for it: every kind is in one of the
// two tables (classify_test.go), so a kind that nobody looked at cannot run
// without the window by accident. TestEveryKindOfTheGrammarIsInATable fails
// when an example is in neither table; the tables hold each example's class.
// CREATE TABLESPACE and CREATE or ALTER LOGFILE GROUP are no longer in the
// grammar of 11.8; their texts are refused by the server and ask here.
var grammarKinds = []struct{ rule, example string }{
	// The sixth review's C: the definer clause of the kinds that take one.
	{"create: VIEW with DEFINER", "CREATE DEFINER = u@h.example VIEW v AS SELECT 1"},
	{"create_routine: PROCEDURE with DEFINER", "CREATE DEFINER = `u`@`localhost` PROCEDURE p() SELECT 1"},
	{"create: TRIGGER with DEFINER", "CREATE DEFINER = root@localhost TRIGGER g BEFORE INSERT ON t FOR EACH ROW SET NEW.a = 1"},
	{"alter: VIEW with DEFINER", "ALTER DEFINER = CURRENT_USER VIEW v AS SELECT 2"},
	{"alter: TABLE", "ALTER TABLE t ADD COLUMN c int"},
	{"alter: ONLINE TABLE", "ALTER ONLINE TABLE t ADD c int"},
	{"alter: DATABASE", "ALTER DATABASE d CHARACTER SET utf8mb4"},
	{"alter: DATABASE COMMENT", "ALTER DATABASE d COMMENT = 'x'"},
	{"alter: DATABASE UPGRADE DATA DIRECTORY NAME", "ALTER DATABASE d UPGRADE DATA DIRECTORY NAME"},
	{"alter: PROCEDURE", "ALTER PROCEDURE p COMMENT 'x'"},
	{"alter: FUNCTION", "ALTER FUNCTION f SQL SECURITY INVOKER"},
	{"alter: VIEW", "ALTER VIEW v AS SELECT 2"},
	{"alter: EVENT", "ALTER EVENT e ON SCHEDULE AT CURRENT_TIMESTAMP ON COMPLETION PRESERVE ENABLE DO DELETE FROM t"},
	{"alter: SERVER", "ALTER SERVER s OPTIONS (HOST 'h')"},
	{"alter: USER", "ALTER USER u IDENTIFIED BY 'x'"},
	{"alter: SEQUENCE", "ALTER SEQUENCE s RESTART WITH 5"},
	{"analyze", "ANALYZE TABLE t"},
	{"analyze_stmt_command", "ANALYZE SELECT 1"},
	{"backup: STAGE", "BACKUP STAGE START"},
	{"backup: LOCK", "BACKUP LOCK t"},
	{"backup: UNLOCK", "BACKUP UNLOCK"},
	{"binlog_base64_event", "BINLOG 'x'"},
	{"call", "CALL p()"},
	{"change", "CHANGE MASTER TO MASTER_HOST = 'h'"},
	{"check: TABLE", "CHECK TABLE t"},
	{"check: VIEW", "CHECK VIEW v"},
	{"checksum", "CHECKSUM TABLE t"},
	{"commit", "COMMIT"},
	{"create: TABLE", "CREATE TABLE t (a int)"},
	{"create: TEMPORARY TABLE", "CREATE TEMPORARY TABLE IF NOT EXISTS t (a int) ENGINE = InnoDB"},
	{"create: SEQUENCE", "CREATE SEQUENCE s START WITH 1"},
	{"create: INDEX", "CREATE INDEX k ON t (a)"},
	{"create: UNIQUE INDEX", "CREATE UNIQUE INDEX k ON t (a)"},
	{"create: FULLTEXT INDEX", "CREATE FULLTEXT INDEX k ON t (b)"},
	{"create: SPATIAL INDEX", "CREATE SPATIAL INDEX k ON t (g)"},
	{"create: VECTOR INDEX", "CREATE VECTOR INDEX k ON t (v)"},
	{"create: DATABASE", "CREATE DATABASE d"},
	{"create: VIEW", "CREATE VIEW v AS SELECT * FROM t"},
	{"create: TRIGGER", "CREATE TRIGGER g BEFORE INSERT ON t FOR EACH ROW SET NEW.a = 1"},
	{"create: EVENT", "CREATE EVENT e ON SCHEDULE AT CURRENT_TIMESTAMP DO DELETE FROM t"},
	{"create: USER", "CREATE USER u"},
	{"create: ROLE", "CREATE ROLE r"},
	{"create: SERVER", "CREATE SERVER s FOREIGN DATA WRAPPER mysql OPTIONS (HOST 'h')"},
	{"create_routine: PROCEDURE", "CREATE PROCEDURE p() BEGIN DELETE FROM t; END"},
	{"create_routine: FUNCTION", "CREATE FUNCTION f(a int) RETURNS int DETERMINISTIC RETURN a"},
	{"create_routine: AGGREGATE FUNCTION", "CREATE AGGREGATE FUNCTION f(a int) RETURNS int BEGIN RETURN 1; END"},
	{"create_routine: FUNCTION SONAME", "CREATE FUNCTION f RETURNS STRING SONAME 'x.so'"},
	{"create_routine: PACKAGE", "CREATE PACKAGE k AS FUNCTION f() RETURNS int; END"},
	{"create_routine: PACKAGE BODY", "CREATE PACKAGE BODY k AS FUNCTION f() RETURNS int AS BEGIN RETURN 1; END; END"},
	{"(not in 11.8) TABLESPACE", "CREATE TABLESPACE s ADD DATAFILE 'x'"},
	{"(not in 11.8) LOGFILE GROUP", "CREATE LOGFILE GROUP g ADD UNDOFILE 'x'"},
	{"deallocate", "DEALLOCATE PREPARE s"},
	{"deallocate: DROP PREPARE", "DROP PREPARE s"},
	{"delete", "DELETE FROM t WHERE id = 1"},
	{"describe", "DESCRIBE t"},
	{"describe: EXPLAIN", "EXPLAIN SELECT 1"},
	{"do", "DO SLEEP(1)"},
	{"drop: TABLE", "DROP TABLE t"},
	{"drop: TEMPORARY TABLE", "DROP TEMPORARY TABLE t"},
	{"drop: INDEX", "DROP INDEX k ON t"},
	{"drop: DATABASE", "DROP DATABASE d"},
	{"drop: USER", "DROP USER u"},
	{"drop: ROLE", "DROP ROLE r"},
	{"drop: VIEW", "DROP VIEW v"},
	{"drop: EVENT", "DROP EVENT e"},
	{"drop: TRIGGER", "DROP TRIGGER g"},
	{"drop: SERVER", "DROP SERVER s"},
	{"drop: SEQUENCE", "DROP SEQUENCE s"},
	{"drop_routine: PROCEDURE", "DROP PROCEDURE p"},
	{"drop_routine: FUNCTION", "DROP FUNCTION f"},
	{"drop_routine: PACKAGE", "DROP PACKAGE k"},
	{"execute", "EXECUTE s"},
	{"execute: IMMEDIATE", "EXECUTE IMMEDIATE 'DROP TABLE t'"},
	{"explain_for_connection", "EXPLAIN FOR CONNECTION 5"},
	{"flush", "FLUSH TABLES"},
	{"get_diagnostics", "GET DIAGNOSTICS @n = NUMBER"},
	{"grant", "GRANT SELECT ON d.t TO u@localhost"},
	{"grant: a role", "GRANT r TO u"},
	{"handler", "HANDLER t OPEN"},
	{"help", "HELP 'SELECT'"},
	{"insert", "INSERT INTO t VALUES (1)"},
	{"install: PLUGIN", "INSTALL PLUGIN p SONAME 'x'"},
	{"install: SONAME", "INSTALL SONAME 'ha_connect'"},
	{"keycache", "CACHE INDEX t IN c"},
	{"kill", "KILL 5"},
	{"load: DATA", "LOAD DATA INFILE 'x' INTO TABLE t"},
	{"load: XML", "LOAD XML INFILE 'x' INTO TABLE t"},
	{"lock", "LOCK TABLES t WRITE"},
	{"optimize", "OPTIMIZE LOCAL TABLE t"},
	{"preload", "LOAD INDEX INTO CACHE t"},
	{"prepare", "PREPARE s FROM 'DROP TABLE t'"},
	{"purge", "PURGE BINARY LOGS TO 'x'"},
	{"release", "RELEASE SAVEPOINT a"},
	{"rename: TABLE", "RENAME TABLE t TO u"},
	{"rename: USER", "RENAME USER a TO b"},
	{"repair", "REPAIR TABLE t"},
	{"replace", "REPLACE INTO t VALUES (1)"},
	{"reset", "RESET MASTER"},
	{"resignal_stmt", "RESIGNAL"},
	{"revoke", "REVOKE SELECT ON d.t FROM u@localhost"},
	{"revoke: a role", "REVOKE r FROM u"},
	{"rollback", "ROLLBACK"},
	{"savepoint", "SAVEPOINT a"},
	{"select", "SELECT * FROM t"},
	{"select: VALUES", "VALUES (1), (2)"},
	{"select: WITH", "WITH x AS (SELECT 1) SELECT * FROM x"},
	{"select_into", "SELECT a INTO @x FROM t"},
	{"select_into: OUTFILE", "SELECT * FROM t INTO OUTFILE '/tmp/x'"},
	{"set", "SET autocommit = 0"},
	{"set: STATEMENT", "SET STATEMENT max_statement_time = 1 FOR SELECT 1"},
	{"set: PASSWORD", "SET PASSWORD = PASSWORD('x')"},
	{"set: ROLE", "SET ROLE r"},
	{"set: DEFAULT ROLE", "SET DEFAULT ROLE r"},
	{"set: GLOBAL", "SET GLOBAL max_connections = 1"},
	{"set: NAMES", "SET NAMES utf8mb4"},
	{"set: TRANSACTION", "SET TRANSACTION ISOLATION LEVEL READ COMMITTED"},
	{"signal_stmt", "SIGNAL SQLSTATE '45000'"},
	{"show", "SHOW TABLES"},
	{"shutdown", "SHUTDOWN"},
	{"slave: START", "START SLAVE"},
	{"slave: STOP", "STOP REPLICA"},
	{"start", "START TRANSACTION"},
	{"truncate", "TRUNCATE TABLE t"},
	{"uninstall", "UNINSTALL PLUGIN p"},
	{"unlock", "UNLOCK TABLES"},
	{"update", "UPDATE t SET a = 1 WHERE id = 1"},
	{"use", "USE d"},
	{"xa", "XA START 'x'"},
	{"xa: COMMIT", "XA COMMIT 'x'"},
	{"begin_stmt_mariadb", "BEGIN"},
	{"compound_statement: BEGIN NOT ATOMIC", "BEGIN NOT ATOMIC DELETE FROM t; END"},
	{"compound_statement: IF", "IF 1 THEN DELETE FROM t; END IF"},
	{"compound_statement: CASE", "CASE WHEN 1 THEN DELETE FROM t; END CASE"},
	{"compound_statement: LOOP", "l: LOOP LEAVE l; END LOOP"},
	{"compound_statement: WHILE", "WHILE 0 DO DELETE FROM t; END WHILE"},
	{"compound_statement: REPEAT", "REPEAT DELETE FROM t; UNTIL 1 END REPEAT"},
	{"compound_statement: FOR", "FOR i IN 1..2 DO DELETE FROM t; END FOR"},
}

// TestEveryKindOfTheGrammarIsInATable: the fifth review's completeness audit.
func TestEveryKindOfTheGrammarIsInATable(t *testing.T) {
	in := map[string]bool{}
	for _, f := range append(append([]form{}, recognised...), asking...) {
		for _, e := range f.examples {
			in[e] = true
		}
	}
	for _, k := range grammarKinds {
		if !in[k.example] {
			t.Errorf("%s: %q is in neither table", k.rule, k.example)
		}
	}
}
