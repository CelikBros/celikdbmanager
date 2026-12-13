package mariadb

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The settings of the inspection in these tests: the lab's server, its test
// account and a database of its own.
var testInspect = inspectSettings{version: 110809, account: "cdm_test@%", database: "cdmtest_in", visible: []string{"cdmtest_in", "information_schema", "victim"}}

func inspectText(t *testing.T, text string) engine.Inspection {
	t.Helper()
	got, err := inspect(context.Background(), strings.NewReader(text), testInspect)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	return got
}

// dumpSample is a file as mariadb-dump 11.8 writes it with --routines --events
// and a table of each kind the tests make (its head and foot, a table and its
// rows, a view, a trigger, a procedure, a function, an event, a sequence),
// the definitions' account being the session's own.
const dumpSample = `/*M!999999\- enable the sandbox mode */
-- MariaDB dump 10.19-11.8.3-MariaDB, for debian-linux-gnu (x86_64)
--
-- Host: 127.0.0.1    Database: cdmtest_in
-- ------------------------------------------------------
-- Server version	11.8.3-MariaDB-0+deb13u1

/*!40101 SET @OLD_CHARACTER_SET_CLIENT=@@CHARACTER_SET_CLIENT */;
/*!40101 SET @OLD_CHARACTER_SET_RESULTS=@@CHARACTER_SET_RESULTS */;
/*!40101 SET @OLD_COLLATION_CONNECTION=@@COLLATION_CONNECTION */;
/*!40101 SET NAMES utf8mb4 */;
/*!40103 SET @OLD_TIME_ZONE=@@TIME_ZONE */;
/*!40103 SET TIME_ZONE='+00:00' */;
/*!40014 SET @OLD_UNIQUE_CHECKS=@@UNIQUE_CHECKS, UNIQUE_CHECKS=0 */;
/*!40014 SET @OLD_FOREIGN_KEY_CHECKS=@@FOREIGN_KEY_CHECKS, FOREIGN_KEY_CHECKS=0 */;
/*!40101 SET @OLD_SQL_MODE=@@SQL_MODE, SQL_MODE='NO_AUTO_VALUE_ON_ZERO' */;
/*M!100616 SET @OLD_NOTE_VERBOSITY=@@NOTE_VERBOSITY, NOTE_VERBOSITY=0 */;

--
-- Table structure for table ` + "`t`" + `
--

DROP TABLE IF EXISTS ` + "`t`" + `;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!40101 SET character_set_client = utf8mb4 */;
CREATE TABLE ` + "`t`" + ` (
  ` + "`id`" + ` int(11) NOT NULL AUTO_INCREMENT,
  ` + "`name`" + ` varchar(50) DEFAULT NULL,
  ` + "`data`" + ` blob DEFAULT NULL,
  PRIMARY KEY (` + "`id`" + `)
) ENGINE=InnoDB AUTO_INCREMENT=3 DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_uca1400_ai_ci;
/*!40101 SET character_set_client = @saved_cs_client */;

--
-- Dumping data for table ` + "`t`" + `
--

LOCK TABLES ` + "`t`" + ` WRITE;
/*!40000 ALTER TABLE ` + "`t`" + ` DISABLE KEYS */;
INSERT INTO ` + "`t`" + ` VALUES
(1,'it''s; a \'test\' -- not a comment',0x00FF),
(2,'line\nbreak /* no comment */ # none',NULL);
/*!40000 ALTER TABLE ` + "`t`" + ` ENABLE KEYS */;
UNLOCK TABLES;
/*!50003 SET @saved_cs_client      = @@character_set_client */ ;
/*!50003 SET @saved_cs_results     = @@character_set_results */ ;
/*!50003 SET @saved_col_connection = @@collation_connection */ ;
/*!50003 SET character_set_client  = utf8mb4 */ ;
/*!50003 SET character_set_results = utf8mb4 */ ;
/*!50003 SET collation_connection  = utf8mb4_uca1400_ai_ci */ ;
/*!50003 SET @saved_sql_mode       = @@sql_mode */ ;
/*!50003 SET sql_mode              = 'STRICT_TRANS_TABLES,ERROR_FOR_DIVISION_BY_ZERO,NO_AUTO_CREATE_USER,NO_ENGINE_SUBSTITUTION' */ ;
DELIMITER ;;
/*!50003 CREATE*/ /*!50017 DEFINER=` + "`cdm_test`@`%`" + `*/ /*!50003 TRIGGER ` + "`t_bi`" + ` BEFORE INSERT ON ` + "`t`" + ` FOR EACH ROW BEGIN
  IF NEW.name IS NULL THEN
    SET NEW.name = 'x;y';
  END IF;
END */;;
DELIMITER ;
/*!50003 SET sql_mode              = @saved_sql_mode */ ;
/*!50003 SET character_set_client  = @saved_cs_client */ ;
/*!50003 SET character_set_results = @saved_cs_results */ ;
/*!50003 SET collation_connection  = @saved_col_connection */ ;

--
-- Sequence structure for ` + "`s`" + `
--

DROP SEQUENCE IF EXISTS ` + "`s`" + `;
CREATE SEQUENCE ` + "`s`" + ` start with 1 minvalue 1 maxvalue 9223372036854775806 increment by 1 cache 1000 nocycle ENGINE=InnoDB;
SELECT SETVAL(` + "`s`" + `, 1001, 0);

--
-- Temporary table structure for view ` + "`v`" + `
--

DROP TABLE IF EXISTS ` + "`v`" + `;
/*!50001 DROP VIEW IF EXISTS ` + "`v`" + `*/;
SET @saved_cs_client     = @@character_set_client;
SET character_set_client = utf8mb4;
/*!50001 CREATE VIEW ` + "`v`" + ` AS SELECT
 1 AS ` + "`id`" + `,
  1 AS ` + "`name`" + ` */;
SET character_set_client = @saved_cs_client;

--
-- Dumping events for database 'cdmtest_in'
--
/*!50106 SET @save_time_zone= @@TIME_ZONE */ ;
/*!50106 DROP EVENT IF EXISTS ` + "`e`" + ` */;
DELIMITER ;;
/*!50003 SET @saved_cs_client      = @@character_set_client */ ;;
/*!50003 SET @saved_cs_results     = @@character_set_results */ ;;
/*!50003 SET @saved_col_connection = @@collation_connection */ ;;
/*!50003 SET character_set_client  = utf8mb4 */ ;;
/*!50003 SET character_set_results = utf8mb4 */ ;;
/*!50003 SET collation_connection  = utf8mb4_uca1400_ai_ci */ ;;
/*!50003 SET @saved_sql_mode       = @@sql_mode */ ;;
/*!50003 SET sql_mode              = 'STRICT_TRANS_TABLES,ERROR_FOR_DIVISION_BY_ZERO,NO_AUTO_CREATE_USER,NO_ENGINE_SUBSTITUTION' */ ;;
/*!50003 SET @saved_time_zone      = @@time_zone */ ;;
/*!50003 SET time_zone             = 'SYSTEM' */ ;;
/*!50106 CREATE*/ /*!50117 DEFINER=` + "`cdm_test`@`%`" + `*/ /*!50106 EVENT ` + "`e`" + ` ON SCHEDULE EVERY 1 DAY STARTS '2026-12-05 10:00:00' ON COMPLETION NOT PRESERVE DISABLE DO DELETE FROM t WHERE id > 100 */ ;;
/*!50003 SET time_zone             = @saved_time_zone */ ;;
/*!50003 SET sql_mode              = @saved_sql_mode */ ;;
/*!50003 SET character_set_client  = @saved_cs_client */ ;;
/*!50003 SET character_set_results = @saved_cs_results */ ;;
/*!50003 SET collation_connection  = @saved_col_connection */ ;;
DELIMITER ;
/*!50106 SET TIME_ZONE= @save_time_zone */ ;

--
-- Dumping routines for database 'cdmtest_in'
--
/*!50003 SET @saved_cs_client      = @@character_set_client */ ;
/*!50003 SET @saved_cs_results     = @@character_set_results */ ;
/*!50003 SET @saved_col_connection = @@collation_connection */ ;
/*!50003 SET character_set_client  = utf8mb4 */ ;
/*!50003 SET character_set_results = utf8mb4 */ ;
/*!50003 SET collation_connection  = utf8mb4_uca1400_ai_ci */ ;
/*!50003 SET @saved_sql_mode       = @@sql_mode */ ;
/*!50003 SET sql_mode              = 'STRICT_TRANS_TABLES,ERROR_FOR_DIVISION_BY_ZERO,NO_AUTO_CREATE_USER,NO_ENGINE_SUBSTITUTION' */ ;
/*!50003 ALTER DATABASE ` + "`cdmtest_in`" + ` CHARACTER SET latin1 COLLATE latin1_swedish_ci */ ;
DELIMITER ;;
CREATE DEFINER=` + "`cdm_test`@`%`" + ` FUNCTION ` + "`f`" + `(x INT) RETURNS int(11)
    DETERMINISTIC
RETURN x * 2 ;;
DELIMITER ;
/*!50003 ALTER DATABASE ` + "`cdmtest_in`" + ` CHARACTER SET utf8mb4 COLLATE utf8mb4_uca1400_ai_ci */ ;
/*!50003 SET sql_mode              = @saved_sql_mode */ ;
/*!50003 SET character_set_client  = @saved_cs_client */ ;
/*!50003 SET character_set_results = @saved_cs_results */ ;
/*!50003 SET collation_connection  = @saved_col_connection */ ;
/*!50003 SET @saved_sql_mode       = @@sql_mode */ ;
/*!50003 SET sql_mode              = '' */ ;
DELIMITER ;;
CREATE DEFINER=CURRENT_USER PROCEDURE ` + "`p`" + `(IN n INT)
BEGIN
  DECLARE i INT DEFAULT 0;
  WHILE i < n DO
    INSERT INTO t (name) VALUES (CONCAT('r', i));
    SET i = i + 1;
  END WHILE;
END ;;
DELIMITER ;
/*!50003 SET sql_mode              = @saved_sql_mode */ ;

--
-- Final view structure for view ` + "`v`" + `
--

/*!50001 DROP VIEW IF EXISTS ` + "`v`" + `*/;
/*!50001 SET @saved_cs_client          = @@character_set_client */;
/*!50001 SET @saved_cs_results         = @@character_set_results */;
/*!50001 SET @saved_col_connection     = @@collation_connection */;
/*!50001 SET character_set_client      = utf8mb4 */;
/*!50001 SET character_set_results     = utf8mb4 */;
/*!50001 SET collation_connection      = utf8mb4_uca1400_ai_ci */;
/*!50001 CREATE ALGORITHM=UNDEFINED */
/*!50013 DEFINER=` + "`cdm_test`@`%`" + ` SQL SECURITY DEFINER */
/*!50001 VIEW ` + "`v`" + ` AS select ` + "`t`.`id` AS `id`,`t`.`name` AS `name`" + ` from ` + "`t`" + ` */;
/*!50001 SET character_set_client      = @saved_cs_client */;
/*!50001 SET character_set_results     = @saved_cs_results */;
/*!50001 SET collation_connection      = @saved_col_connection */;
/*!40103 SET TIME_ZONE=@OLD_TIME_ZONE */;

/*!40101 SET SQL_MODE=@OLD_SQL_MODE */;
/*!40014 SET FOREIGN_KEY_CHECKS=@OLD_FOREIGN_KEY_CHECKS */;
/*!40014 SET UNIQUE_CHECKS=@OLD_UNIQUE_CHECKS */;
/*!40101 SET CHARACTER_SET_CLIENT=@OLD_CHARACTER_SET_CLIENT */;
/*!40101 SET CHARACTER_SET_RESULTS=@OLD_CHARACTER_SET_RESULTS */;
/*!40101 SET COLLATION_CONNECTION=@OLD_COLLATION_CONNECTION */;
/*M!100616 SET NOTE_VERBOSITY=@OLD_NOTE_VERBOSITY */;

-- Dump completed
`

func TestAFileAsTheDumpWritesItPasses(t *testing.T) {
	got := inspectText(t, dumpSample)
	if len(got.Refusals) != 0 {
		t.Fatalf("refusals: %+v", got.Refusals)
	}
	if fmt.Sprint(got.Blank) != "[1]" {
		t.Errorf("blank: %v, want the sandbox line", got.Blank)
	}
	if got.Rows != 2 {
		t.Errorf("rows: %d, want 2", got.Rows)
	}
	// DROP TABLE t, DROP SEQUENCE, DROP TABLE v, DROP VIEW twice, DROP EVENT.
	if got.Destructive != 6 {
		t.Errorf("destructive: %d, want 6", got.Destructive)
	}
	kinds := map[string]int64{}
	for _, k := range got.Kinds {
		kinds[k.Words] = k.Count
	}
	for _, want := range []string{"CREATE TABLE", "CREATE TRIGGER", "CREATE FUNCTION", "CREATE PROCEDURE", "CREATE EVENT",
		"CREATE VIEW", "CREATE SEQUENCE", "INSERT", "LOCK TABLES", "UNLOCK TABLES", "ALTER TABLE", "ALTER DATABASE",
		"SELECT SETVAL", "DROP EVENT", "SET"} {
		if kinds[want] == 0 {
			t.Errorf("kind %q not counted: %v", want, got.Kinds)
		}
	}
	if kinds["CREATE VIEW"] != 2 || kinds["INSERT"] != 1 {
		t.Errorf("kinds: %v", got.Kinds)
	}
	// The trigger, the function, the procedure and the event.
	if got.Code != 4 {
		t.Errorf("code: %d, want 4", got.Code)
	}
}

// testdata/dump-11.8.9.sql is what the lab's mariadb-dump 11.8.9 wrote, as it
// wrote it, with --routines --events --skip-dump-date for a database holding
// a sequence, two tables with rows, a trigger, a view, an event, a function
// and a procedure.
func TestTheLabsDumpPasses(t *testing.T) {
	file, err := os.ReadFile(filepath.Join("testdata", "dump-11.8.9.sql"))
	if err != nil {
		t.Fatal(err)
	}
	got := inspectText(t, string(file))
	if len(got.Refusals) != 0 {
		t.Fatalf("refusals: %+v", got.Refusals)
	}
	if fmt.Sprint(got.Blank) != "[1]" {
		t.Errorf("blank: %v, want the sandbox line", got.Blank)
	}
	if got.Rows != 4 {
		t.Errorf("rows: %d, want 4", got.Rows)
	}
	// DROP SEQUENCE, DROP TABLE p, t and v, DROP VIEW twice, DROP EVENT,
	// DROP FUNCTION, DROP PROCEDURE.
	if got.Destructive != 9 {
		t.Errorf("destructive: %d, want 9", got.Destructive)
	}
	if got.Code != 4 {
		t.Errorf("code: %d, want the trigger, the event, the function and the procedure", got.Code)
	}
	kinds := map[string]int64{}
	for _, k := range got.Kinds {
		kinds[k.Words] = k.Count
	}
	for want, n := range map[string]int64{"DO SETVAL": 1, "COMMIT": 2, "CREATE TRIGGER": 1, "CREATE EVENT": 1,
		"CREATE FUNCTION": 1, "CREATE PROCEDURE": 1, "DROP FUNCTION": 1, "DROP PROCEDURE": 1, "INSERT": 2} {
		if kinds[want] != n {
			t.Errorf("kind %q counted %d, want %d: %v", want, kinds[want], n, got.Kinds)
		}
	}
}

// refusedFile is one file the inspection must refuse, with the line and the rule.
type refusedFile struct {
	name string
	text string
	line int64
	rule string
	// reason is the reason's key after "mariadb.transfer.refuse.".
	reason string
}

func TestEveryRuleRefusesWithItsLine(t *testing.T) {
	const ok = "SET NAMES utf8mb4;\n"
	cases := []refusedFile{
		// What the client would run itself.
		{"backslash command", ok + "SELECT 1 \\! id;\n", 2, engine.RefuseClientCommand, "command"},
		{"another first line", "/*M!999999\\! id */\n" + ok, 1, engine.RefuseClientCommand, "command"},
		{"the sandbox line elsewhere", ok + sandboxLine + "\n", 2, engine.RefuseClientCommand, "command"},
		{"backslash outside a string, inside an executed comment", ok + "/*!40101 \\C latin1 */;\n", 2, engine.RefuseClientCommand, "command"},
		{"delimiter mid-line", ok + "INSERT INTO t VALUES (1); delimiter //\n", 2, engine.RefuseClientCommand, "delimiter"},
		{"delimiter inside a statement", ok + "INSERT INTO t\ndelimiter //\nVALUES (1);\n", 2, engine.RefuseClientCommand, "delimiter"},
		{"delimiter inside a word", ok + "INSERT INTO xdelimiter VALUES (1);\n", 2, engine.RefuseClientCommand, "delimiter"},
		{"delimiter of another kind", ok + "DELIMITER @@\nSELECT 1@@\n", 2, engine.RefuseClientCommand, "delimiter"},
		{"delimiter with more", ok + "DELIMITER ;; x\n", 2, engine.RefuseClientCommand, "delimiter"},
		{"client command at a statement's start", ok + "source /etc/passwd;\n", 2, engine.RefuseClientCommand, "command"},
		// Lines the client and the server could read otherwise.
		{"dashes at a line's start inside a statement", ok + "INSERT INTO t VALUES (5\n--1\n);\n", 2, engine.RefuseUnknown, "comment_line"},
		{"comment line inside a comment", ok + "INSERT INTO t /* a\n-- */ VALUES (1);\n", 2, engine.RefuseUnknown, "comment_line"},
		{"hash line inside a comment", ok + "INSERT INTO t /* a\n# */ VALUES (1);\n", 2, engine.RefuseUnknown, "comment_line"},
		{"dashes without a space at a statement's start", ok + "  --x\nSELECT 1;\n", 2, engine.RefuseUnknown, "comment_line"},
		{"control byte", ok + "INSERT INTO t VALUES (1)\x01;\n", 2, engine.RefuseUnknown, "control"},
		{"backslash at a line's end in a string", ok + "INSERT INTO t VALUES ('a\\\nb');\n", 2, engine.RefuseUnknown, "reading"},
		{"string left open", ok + "INSERT INTO t VALUES ('a);\n", 2, engine.RefuseUnknown, "unended"},
		{"comment left open", ok + "INSERT INTO t VALUES (1) /* a\n", 2, engine.RefuseUnknown, "unended"},
		// Executed comments.
		{"skipped version", ok + "/*!50700 DROP TABLE t */;\n", 2, engine.RefuseUnknown, "executed"},
		{"version above the server's", ok + "/*M!999999 DROP TABLE t */;\n", 2, engine.RefuseUnknown, "executed"},
		{"four digits", ok + "/*!4010 SET NAMES utf8mb4 */;\n", 2, engine.RefuseUnknown, "executed"},
		{"seven digits", ok + "/*!1000001 SET NAMES utf8mb4 */;\n", 2, engine.RefuseUnknown, "executed"},
		{"one inside another", ok + "/*!40101 SET /*!40101 NAMES */ utf8mb4 */;\n", 2, engine.RefuseUnknown, "executed"},
		{"comment inside", ok + "/*!40101 SET /* x */ NAMES utf8mb4 */;\n", 2, engine.RefuseUnknown, "executed"},
		{"line comment inside", ok + "/*!40101 SET # x */\nNAMES utf8mb4 */;\n", 2, engine.RefuseUnknown, "executed"},
		{"comment line inside", ok + "/*!40101 SET\n-- x */\nNAMES utf8mb4 */;\n", 2, engine.RefuseUnknown, "executed"},
		{"delimiter inside", ok + "/*!40101 SET NAMES utf8mb4; DROP TABLE t */;\n", 2, engine.RefuseUnknown, "executed"},
		{"statement end inside, under another delimiter", ok + "DELIMITER ;;\n/*!40101 SET NAMES utf8mb4; DROP TABLE t */;;\n", 3, engine.RefuseUnknown, "pieces"},
		{"end of a comment in a string inside", ok + "/*!40101 INSERT INTO t VALUES ('*/') */;\n", 2, engine.RefuseUnknown, "executed"},
		{"hint", ok + "INSERT /*+ x */ INTO t VALUES (1);\n", 2, engine.RefuseUnknown, "executed"},
		// The server's reading.
		{"touching", ok + "ALTER TABLE t AUTO_INCREMENT=1e1ENGINE=BLACKHOLE;\n", 2, engine.RefuseUnknown, "reading"},
		{"unread byte", ok + "INSERT INTO t VALUES (?);\n", 2, engine.RefuseUnknown, "reading"},
		// Words refused anywhere.
		{"grant", ok + "GRANT ALL ON *.* TO x;\n", 2, engine.RefuseRights, "rights"},
		{"revoke in a body", ok + "DELIMITER ;;\nCREATE PROCEDURE p() BEGIN REVOKE ALL ON t FROM x; END;;\n", 3, engine.RefuseRights, "rights"},
		{"load data", ok + "LOAD DATA INFILE '/etc/passwd' INTO TABLE t;\n", 2, engine.RefuseShellOrFiles, "files"},
		{"load_file", ok + "INSERT INTO t VALUES (LOAD_FILE('/etc/passwd'));\n", 2, engine.RefuseShellOrFiles, "files"},
		{"outfile in a view", ok + "CREATE VIEW v AS SELECT 1 INTO OUTFILE '/tmp/x';\n", 2, engine.RefuseShellOrFiles, "files"},
		{"data directory", ok + "CREATE TABLE t (a int) DATA DIRECTORY='/tmp';\n", 2, engine.RefuseShellOrFiles, "files"},
		{"global", ok + "SET GLOBAL max_connections = 1;\n", 2, engine.RefuseOutside, "outside"},
		{"global variable", ok + "SET @@global.max_connections = 1;\n", 2, engine.RefuseOutside, "outside"},
		{"plugin", ok + "INSTALL SONAME 'ha_connect';\n", 2, engine.RefuseOutside, "outside"},
		{"udf", ok + "CREATE FUNCTION f RETURNS STRING SONAME 'x.so';\n", 2, engine.RefuseOutside, "outside"},
		{"kill", ok + "KILL 1;\n", 2, engine.RefuseOutside, "outside"},
		{"tablespace", ok + "ALTER TABLE t DISCARD TABLESPACE;\n", 2, engine.RefuseOutside, "outside"},
		{"system database", ok + "INSERT INTO mysql.user VALUES (1);\n", 2, engine.RefuseOutside, "outside"},
		{"system database quoted, in a body", ok + "DELIMITER ;;\nCREATE TRIGGER tr BEFORE INSERT ON t FOR EACH ROW DELETE FROM `mysql`.`db`;;\n", 3, engine.RefuseOutside, "outside"},
		{"create database", ok + "CREATE DATABASE x;\n", 2, engine.RefuseOutside, "outside"},
		{"drop schema", ok + "DROP SCHEMA IF EXISTS x;\n", 2, engine.RefuseOutside, "outside"},
		{"alter another database", ok + "ALTER DATABASE other CHARACTER SET latin1;\n", 2, engine.RefuseOutside, "outside"},
		{"alter database otherwise", ok + "ALTER DATABASE cdmtest_in UPGRADE DATA DIRECTORY NAME;\n", 2, engine.RefuseShellOrFiles, "files"},
		{"alter database read only", ok + "ALTER DATABASE cdmtest_in READ ONLY = 1;\n", 2, engine.RefuseOutside, "outside"},
		{"alter database in a body", ok + "DELIMITER ;;\nCREATE PROCEDURE p() ALTER DATABASE cdmtest_in CHARACTER SET latin1;;\n", 3, engine.RefuseOutside, "outside"},
		{"server", ok + "CREATE SERVER s FOREIGN DATA WRAPPER mysql OPTIONS (HOST 'x');\n", 2, engine.RefuseOutside, "outside"},
		{"server in a body", ok + "DELIMITER ;;\nCREATE EVENT e ON SCHEDULE EVERY 1 DAY DO DROP SERVER s;;\n", 3, engine.RefuseOutside, "outside"},
		{"alter database, one option taken and one not", ok + "ALTER DATABASE cdmtest_in CHARACTER SET utf8mb4 READ ONLY 1;\n", 2, engine.RefuseOutside, "outside"},
		{"other database's table", ok + "CREATE TABLE other.t (a int);\n", 2, engine.RefuseOutside, "outside"},
		// Another database the server lists to the user, wherever it is
		// named, and the database of a name of three parts or of a
		// qualified function.
		{"other database in a trigger's body", ok + "DELIMITER ;;\nCREATE TRIGGER tr AFTER INSERT ON t FOR EACH ROW INSERT INTO victim.v VALUES (NEW.a);;\n", 3, engine.RefuseOutside, "outside"},
		{"exchange of a partition with another database's table", ok + "ALTER TABLE t EXCHANGE PARTITION p0 WITH TABLE victim.v;\n", 2, engine.RefuseOutside, "outside"},
		{"conversion of another database's table to a partition", ok + "ALTER TABLE t CONVERT TABLE victim.v TO PARTITION p1 VALUES LESS THAN MAXVALUE;\n", 2, engine.RefuseOutside, "outside"},
		{"conversion of a partition to another database's table", ok + "ALTER TABLE t CONVERT PARTITION p1 TO TABLE `victim`.`moved`;\n", 2, engine.RefuseOutside, "outside"},
		{"select from another database", ok + "INSERT INTO t SELECT a FROM victim . v;\n", 2, engine.RefuseOutside, "outside"},
		{"other database in a subquery", ok + "UPDATE t SET a = (SELECT MAX(a) FROM Victim.v) WHERE a = 1;\n", 2, engine.RefuseOutside, "outside"},
		{"information schema", ok + "INSERT INTO t SELECT COUNT(*) FROM information_schema.tables;\n", 2, engine.RefuseOutside, "outside"},
		{"sys schema", ok + "INSERT INTO t SELECT * FROM sys.version;\n", 2, engine.RefuseOutside, "outside"},
		{"name of three parts", ok + "INSERT INTO t SELECT unlisted.v.a FROM t;\n", 2, engine.RefuseOutside, "outside"},
		{"function of another database", ok + "INSERT INTO t VALUES (unlisted.f(1));\n", 2, engine.RefuseOutside, "outside"},
		{"function of another database in a view", ok + "CREATE VIEW v AS SELECT `unlisted`.`f`(`t`.`a`) AS `x` FROM `t`;\n", 2, engine.RefuseOutside, "outside"},
		{"other database's insert", ok + "INSERT INTO `other`.`t` VALUES (1);\n", 2, engine.RefuseOutside, "outside"},
		{"rename into another database", ok + "RENAME TABLE t TO other.t;\n", 2, engine.RefuseOutside, "outside"},
		{"alter rename into another database", ok + "ALTER TABLE t RENAME TO other.t;\n", 2, engine.RefuseOutside, "outside"},
		{"engine elsewhere", ok + "CREATE TABLE t (a int) ENGINE=CONNECT;\n", 2, engine.RefuseOutside, "outside"},
		{"connection", ok + "CREATE TABLE t (a int) ENGINE=InnoDB CONNECTION='mysql://x';\n", 2, engine.RefuseOutside, "outside"},
		{"create user", ok + "CREATE USER x;\n", 2, engine.RefuseUsers, "users"},
		{"create or replace role", ok + "CREATE OR REPLACE ROLE r;\n", 2, engine.RefuseUsers, "users"},
		{"create or replace user in a body", ok + "DELIMITER ;;\nCREATE PROCEDURE p() CREATE OR REPLACE USER x;;\n", 3, engine.RefuseUsers, "users"},
		{"drop user in a body", ok + "DELIMITER ;;\nCREATE EVENT e ON SCHEDULE EVERY 1 DAY DO DROP USER x;;\n", 3, engine.RefuseUsers, "users"},
		{"set password", ok + "SET PASSWORD = PASSWORD('x');\n", 2, engine.RefuseUsers, "users"},
		{"identified", ok + "ALTER TABLE t COMMENT 'x' IDENTIFIED;\n", 2, engine.RefuseUsers, "users"},
		{"use", ok + "USE other;\n", 2, engine.RefuseSwitch, "switch"},
		{"use quoted", ok + "USE `other`;\n", 2, engine.RefuseSwitch, "switch"},
		{"use in a body", ok + "DELIMITER ;;\nCREATE PROCEDURE p() USE other;;\n", 3, engine.RefuseSwitch, "switch"},
		{"set role", ok + "SET ROLE admin;\n", 2, engine.RefuseSwitch, "switch"},
		{"set default role", ok + "SET DEFAULT ROLE admin;\n", 2, engine.RefuseSwitch, "switch"},
		{"prepare", ok + "PREPARE s FROM 'DROP TABLE t';\n", 2, engine.RefuseUnknown, "dynamic"},
		{"execute alone", ok + "EXECUTE s;\n", 2, engine.RefuseUnknown, "dynamic"},
		{"deallocate alone", ok + "DEALLOCATE PREPARE s;\n", 2, engine.RefuseUnknown, "dynamic"},
		{"execute immediate in a body", ok + "DELIMITER ;;\nCREATE PROCEDURE p() EXECUTE IMMEDIATE 'GRANT ALL ON *.* TO x';;\n", 3, engine.RefuseUnknown, "dynamic"},
		// Encoding.
		{"names", ok + "SET NAMES latin1;\n", 2, engine.RefuseEncoding, "encoding"},
		{"character set", ok + "SET CHARACTER SET gbk;\n", 2, engine.RefuseEncoding, "encoding"},
		{"client character set", ok + "/*!40101 SET character_set_client = latin1 */;\n", 2, engine.RefuseEncoding, "encoding"},
		{"client character set by variable", ok + "SET @@session.character_set_client = big5;\n", 2, engine.RefuseEncoding, "encoding"},
		{"mode", ok + "SET sql_mode = 'NO_BACKSLASH_ESCAPES';\n", 2, engine.RefuseEncoding, "encoding"},
		{"ansi mode", ok + "SET SESSION sql_mode = 'ANSI';\n", 2, engine.RefuseEncoding, "encoding"},
		{"unknown mode", ok + "SET sql_mode = 'ORACLE';\n", 2, engine.RefuseEncoding, "encoding"},
		{"mode computed", ok + "SET sql_mode = CONCAT(@@sql_mode, ',ANSI_QUOTES');\n", 2, engine.RefuseEncoding, "encoding"},
		// A setting restored from a variable the inspection cannot be sure
		// of: what follows must read alike under any value, and be plain
		// settings only.
		{"restore of a tainted variable", ok + "SET @m = @@sql_mode;\nSET @m = 'ANSI_QUOTES';\nSET sql_mode = @m;\nSET time_zone = \"+00:00\";\n", 5, engine.RefuseEncoding, "restore"},
		{"restore of another setting", ok + "SET @m = @@time_zone;\nSET sql_mode = @m;\nINSERT INTO t VALUES ('a\\'b');\n", 4, engine.RefuseEncoding, "restore"},
		{"restore after an assignment in a statement", ok + "SET @c = @@character_set_client;\nINSERT INTO t VALUES (@c := 'latin1');\nSET character_set_client = @c;\nSET time_zone = 'ç';\n", 5, engine.RefuseEncoding, "restore"},
		{"restore never saved", ok + "SET character_set_client = @nothing;\nINSERT INTO t VALUES (1);\n", 3, engine.RefuseEncoding, "restore"},
		{"restore after an assignment touching a word", ok + "SET @a = @@sql_mode;\nINSERT INTO t SELECT@a:='NO_BACKSLASH_ESCAPES';\nSET sql_mode = @a;\n" +
			"INSERT INTO t VALUES ('\\'); DROP DATABASE x; -- ');\n", 5, engine.RefuseEncoding, "restore"},
		{"restore after a statement that may fire a trigger", ok + "SET @m = @@sql_mode;\nINSERT INTO t VALUES (1);\nSET sql_mode = @m;\nINSERT INTO t VALUES ('x');\n", 5, engine.RefuseEncoding, "restore"},
		{"restore after a function called in an assignment", ok + "SET @m = @@sql_mode;\nSET @x = f();\nSET sql_mode = @m;\nINSERT INTO t VALUES (2);\n", 5, engine.RefuseEncoding, "restore"},
		{"restore after a body that names the variable", ok + "SET @m = @@sql_mode;\nDELIMITER ;;\nCREATE PROCEDURE p() SET @m = 'ANSI_QUOTES';;\nDELIMITER ;\nSET sql_mode = @m;\nCREATE TABLE u (a int);\n", 7, engine.RefuseEncoding, "restore"},
		{"restore followed by a setting that runs code", ok + "SET @m = @@sql_mode;\nINSERT INTO t VALUES (1);\nSET sql_mode = @m;\nSET @x = f();\n", 5, engine.RefuseEncoding, "restore"},
		{"restore followed by text in the same piece", ok + "DELIMITER ;;\nSET @m = @@sql_mode; INSERT INTO t VALUES (1); SET sql_mode = @m; SET time_zone = '\\'';;\n", 3, engine.RefuseUnknown, "pieces"},
		{"encoding in a body", ok + "DELIMITER ;;\nCREATE TRIGGER tr BEFORE INSERT ON t FOR EACH ROW SET NAMES latin1;;\n", 3, engine.RefuseEncoding, "encoding"},
		{"mode in a body", ok + "DELIMITER ;;\nCREATE PROCEDURE p() SET @@sql_mode = 'ANSI_QUOTES';;\n", 3, engine.RefuseEncoding, "encoding"},
		{"text not utf-8", ok + "INSERT INTO t VALUES ('\xff');\n", 2, engine.RefuseEncoding, "text"},
		{"nul", ok + "INSERT INTO t VALUES ('\x00');\n", 2, engine.RefuseEncoding, "text"},
		// Definers.
		{"another definer", ok + "CREATE DEFINER=`root`@`localhost` PROCEDURE p() SELECT 1;\n", 2, engine.RefuseDefiner, "definer"},
		{"another host", ok + "CREATE DEFINER=cdm_test@localhost VIEW v AS SELECT 1;\n", 2, engine.RefuseDefiner, "definer"},
		{"another definer, as dumped", ok + "/*!50003 CREATE*/ /*!50017 DEFINER=`root`@`%`*/ /*!50003 TRIGGER tr BEFORE INSERT ON t FOR EACH ROW SET NEW.a = 1 */;\n", 2, engine.RefuseDefiner, "definer"},
		{"alter view definer", ok + "ALTER DEFINER=root VIEW v AS SELECT 1;\n", 2, engine.RefuseDefiner, "definer"},
		// Settings and statements not known.
		{"setting not known", ok + "SET sql_log_bin = 0;\n", 2, engine.RefuseUnknown, "setting"},
		{"plain setting computed", ok + "SET time_zone = (SELECT tz FROM t);\n", 2, engine.RefuseUnknown, "setting"},
		{"set statement", ok + "SET STATEMENT max_statement_time=1 FOR SELECT 1;\n", 2, engine.RefuseUnknown, "setting"},
		{"set statement in a body", ok + "DELIMITER ;;\nCREATE PROCEDURE p() SET STATEMENT max_statement_time=1 FOR SELECT 1;;\n", 3, engine.RefuseUnknown, "setting"},
		{"call", ok + "CALL p();\n", 2, engine.RefuseUnknown, "unknown"},
		{"select", ok + "SELECT 1;\n", 2, engine.RefuseUnknown, "unknown"},
		{"select setval and more", ok + "SELECT SETVAL(s, 1), 2;\n", 2, engine.RefuseUnknown, "unknown"},
		{"select setval as a name", ok + "SELECT setval FROM t;\n", 2, engine.RefuseUnknown, "unknown"},
		{"select setval as a column among others", ok + "SELECT setval, s, 1 FROM t;\n", 2, engine.RefuseUnknown, "unknown"},
		{"do setval and more", ok + "DO SETVAL(s, 1), SLEEP(1);\n", 2, engine.RefuseUnknown, "unknown"},
		{"do setval of another database's sequence", ok + "DO SETVAL(other.s, 1);\n", 2, engine.RefuseOutside, "outside"},
		{"do", ok + "DO SLEEP(1);\n", 2, engine.RefuseUnknown, "unknown"},
		{"binlog", ok + "BINLOG 'abc';\n", 2, engine.RefuseUnknown, "unknown"},
		{"flush", ok + "FLUSH PRIVILEGES;\n", 2, engine.RefuseUnknown, "unknown"},
		{"compound statement", ok + "BEGIN NOT ATOMIC SELECT 1; END;\n", 2, engine.RefuseUnknown, "unknown"},
		{"multi-table delete", ok + "DELETE FROM t USING t JOIN u;\n", 2, engine.RefuseUnknown, "unknown"},
		{"multi-table update", ok + "UPDATE t, u SET t.a = 1;\n", 2, engine.RefuseUnknown, "unknown"},
		{"truncate and more", ok + "TRUNCATE TABLE t x;\n", 2, engine.RefuseUnknown, "unknown"},
		{"create something else", ok + "CREATE PACKAGE pk AS END;\n", 2, engine.RefuseUnknown, "unknown"},
		{"several statements in one text", ok + "DELIMITER ;;\nINSERT INTO t VALUES (1); CALL p();;\n", 3, engine.RefuseUnknown, "pieces"},
		{"statement after a body in one text", ok + "DELIMITER ;;\nCREATE PROCEDURE p() BEGIN SELECT 1; END; SET NAMES latin1;;\n", 3, engine.RefuseUnknown, "pieces"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := inspectText(t, c.text)
			if len(got.Refusals) == 0 {
				t.Fatalf("not refused")
			}
			r := got.Refusals[0]
			if r.Line != c.line || r.Rule != c.rule || r.Reason != engine.Text("mariadb.transfer.refuse."+c.reason) {
				t.Errorf("refused at line %d by %q (%s), want line %d by %q (%s)", r.Line, r.Rule, r.Reason, c.line, c.rule, c.reason)
			}
			if r.Reason == "" {
				t.Errorf("no reason")
			}
			for _, lang := range []string{"en", "tr"} {
				if transferTexts[lang][r.Reason] == "" {
					t.Errorf("reason %q has no %s text", r.Reason, lang)
				}
			}
		})
	}
}

// TestWhatTheDumpWritesIsTaken holds forms the allow-list takes, each alone.
func TestWhatTheDumpWritesIsTaken(t *testing.T) {
	for _, text := range []string{
		"SET autocommit=0;\nINSERT INTO t VALUES (1);\ncommit;\n",
		"CREATE TABLE IF NOT EXISTS cdmtest_in.t (a int) ENGINE=MyISAM;\n",
		"CREATE TEMPORARY TABLE t (a int);\n",
		"CREATE UNIQUE INDEX i ON t (a);\nDROP INDEX i ON t;\n",
		"INSERT IGNORE INTO t (a) VALUES (1) ON DUPLICATE KEY UPDATE a = VALUES(a);\n",
		"REPLACE INTO t VALUES (1);\n",
		"UPDATE t SET a = 1 WHERE a = 2;\nDELETE FROM t WHERE a = 1;\nTRUNCATE TABLE t;\n",
		"RENAME TABLE t TO u, cdmtest_in.u TO t;\n",
		"LOCK TABLES t WRITE, u AS x READ LOCAL;\nUNLOCK TABLES;\n",
		"DROP TABLE IF EXISTS t, u;\nDROP VIEW IF EXISTS v;\nDROP PROCEDURE IF EXISTS p;\nDROP FUNCTION f;\nDROP TRIGGER tr;\n",
		"ALTER TABLE t ADD COLUMN b int, DROP COLUMN c, RENAME COLUMN d TO e;\n",
		"CREATE VIEW v AS SELECT * FROM t USE INDEX (i);\n",
		"-- comment\n# comment\n--x\n/* comment */\nSET NAMES utf8mb4;\n",
		"INSERT INTO t VALUES (1) -- comment\n, (2) # comment\n;\n",
		"INSERT INTO t VALUES ('a\\\\'), (\"b\\\"\"), ('c''d');\n",
		"SET @x = 1;\nINSERT INTO t VALUES (@x);\n",
		"/*! SET NAMES utf8mb4 */;\n/*M! SET NAMES utf8mb4 */;\n/*!100100 SET NAMES utf8mb4 */;\n",
		"DELIMITER //\nCREATE PROCEDURE p() BEGIN SELECT 1; END //\nDELIMITER ;\n",
		"DELIMITER $$\nCREATE FUNCTION f() RETURNS INT RETURN 1$$\nDELIMITER ;\n",
		// A restore whose variable nothing could have changed, and the
		// strings that follow it.
		"SET @m = @@sql_mode;\nSET sql_mode = 'NO_AUTO_VALUE_ON_ZERO';\nCREATE TABLE u (a text);\nDELIMITER ;;\nCREATE TRIGGER tr BEFORE INSERT ON u FOR EACH ROW SET NEW.a = 'x';;\nDELIMITER ;\nSET sql_mode = @m;\nINSERT INTO t VALUES ('a\\'b');\n",
		// A restore in doubt, followed by plain settings only, as at the
		// end of the dump.
		"SET @m = @@sql_mode;\nINSERT INTO t VALUES (1);\nSET sql_mode = @m;\nSET time_zone = @tz;\n-- Dump completed\n",
		// Names of two parts: a table and its column.
		"CREATE VIEW v AS SELECT `t`.`a` AS `a`, x.b FROM `t` JOIN u AS x ON t.a = x.a;\n",
		"DELIMITER ;;\nCREATE TRIGGER tr BEFORE INSERT ON t FOR EACH ROW SET NEW.a = UPPER(NEW.b);;\n",
		"INSERT INTO cdmtest_in.t SELECT cdmtest_in.t.a FROM cdmtest_in.t WHERE cdmtest_in.f(1);\n",
	} {
		got := inspectText(t, text)
		if len(got.Refusals) != 0 {
			t.Errorf("%q refused: %+v", text, got.Refusals)
		}
	}
}

func TestTheCountsFollowTheFile(t *testing.T) {
	got := inspectText(t, "INSERT INTO t VALUES (1),(2),(3);\nINSERT INTO t (a, b) VALUES ((1), 2);\n"+
		"DELETE FROM t;\nUPDATE t SET a = 1;\nDELETE FROM t WHERE (a = 1);\nCREATE OR REPLACE TABLE u (a int);\nALTER TABLE u DROP COLUMN a;\n")
	if len(got.Refusals) != 0 {
		t.Fatalf("refusals: %+v", got.Refusals)
	}
	if got.Rows != 4 || got.Destructive != 4 || got.Statements != 7 {
		t.Errorf("rows %d, destructive %d, statements %d; want 4, 4, 7", got.Rows, got.Destructive, got.Statements)
	}
}

func TestTheInspectionIsBounded(t *testing.T) {
	// Refusals.
	var b strings.Builder
	for range engine.MaxRefusals + 5 {
		b.WriteString("CALL p();\n")
	}
	got := inspectText(t, b.String())
	if len(got.Refusals) != engine.MaxRefusals || !got.RefusalsCut {
		t.Errorf("refusals %d, cut %v", len(got.Refusals), got.RefusalsCut)
	}
	// An excerpt.
	got = inspectText(t, "CALL p('"+strings.Repeat("é", 200)+"');\n")
	if e := got.Refusals[0].Excerpt; len(e) > engine.RefusalExcerpt || !strings.HasPrefix(e, "CALL p('é") {
		t.Errorf("excerpt %q", e)
	}
	// A text longer than the client sends whole, on a line longer than the
	// bound of a line.
	got = inspectText(t, "INSERT INTO t VALUES ('"+strings.Repeat("x", maxPiece)+"');\nSET NAMES utf8mb4;\n")
	if len(got.Refusals) != 2 || got.Refusals[0].Reason != "mariadb.transfer.refuse.line" ||
		got.Refusals[1].Reason != "mariadb.transfer.refuse.long" || got.Statements != 2 {
		t.Errorf("long text: %+v, %d statements", got.Refusals, got.Statements)
	}
	// A long INSERT is classed by its start; any other long statement is
	// refused.
	b.Reset()
	b.WriteString("INSERT INTO t VALUES (0)")
	for i := range maxFileTokens {
		fmt.Fprintf(&b, ",(%d)", i)
	}
	b.WriteString(";\n")
	got = inspectText(t, b.String())
	if len(got.Refusals) != 0 || got.Rows != maxFileTokens+1 {
		t.Errorf("long insert: %+v, %d rows", got.Refusals, got.Rows)
	}
	got = inspectText(t, strings.Replace(b.String(), fmt.Sprintf(",(%d)", maxFileTokens-5), ",(CASE WHEN 1 THEN 5 END)", 1))
	if len(got.Refusals) != 1 || got.Refusals[0].Reason != "mariadb.transfer.refuse.long" {
		t.Errorf("block word beyond the bound: %+v", got.Refusals)
	}
	b.Reset()
	b.WriteString("CREATE TABLE t (a0 int")
	for i := range maxFileTokens / 3 {
		fmt.Fprintf(&b, ", a%d int", i+1)
	}
	b.WriteString(") ENGINE=CONNECT;\n")
	got = inspectText(t, b.String())
	if len(got.Refusals) != 1 || got.Refusals[0].Reason != "mariadb.transfer.refuse.long" {
		t.Errorf("long table: %+v", got.Refusals)
	}
	// Kinds.
	if len(kindWords) > engine.MaxInspectionKinds {
		t.Errorf("more kinds than an inspection holds")
	}
}

func TestAnEndedReadingStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := inspect(ctx, strings.NewReader(strings.Repeat("INSERT INTO t VALUES (1);\n", 10000)), testInspect)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err %v", err)
	}
}

func TestExecutedCommentsRunByTheServersRule(t *testing.T) {
	in := &inspector{set: testInspect}
	for opener, want := range map[string]bool{
		"/*!": true, "/*M!": true, "/*!40101": true, "/*!50699": true, "/*!50700": false, "/*!99999": false,
		"/*!100000": true, "/*!110809": true, "/*!110810": false, "/*M!50700": true, "/*M!110809": true,
		"/*M!110810": false, "/*!4010": false, "/*!1100000": false,
	} {
		if got := in.runs(opener); got != want {
			t.Errorf("%s runs %v, want %v", opener, got, want)
		}
	}
}

func TestVersionIDs(t *testing.T) {
	for v, want := range map[string]int{"11.8.3-MariaDB-0+deb13u1": 110803, "10.11.6-MariaDB": 101106, "11.4.10": 110410} {
		if got, ok := versionID(v); !ok || got != want {
			t.Errorf("%s: %d %v", v, got, ok)
		}
	}
	for _, v := range []string{"", "11", "11.8", "11.8.x", "11.100.1"} {
		if _, ok := versionID(v); ok {
			t.Errorf("%q read", v)
		}
	}
}

// Code the file defines is counted: routines, triggers and events; tables
// and views are not code.
func TestCodeIsCounted(t *testing.T) {
	got := inspectText(t, "CREATE TABLE t (a int);\nCREATE VIEW v AS SELECT a FROM t;\n"+
		"CREATE TRIGGER tr BEFORE INSERT ON t FOR EACH ROW SET NEW.a = 1;\n"+
		"CREATE EVENT e ON SCHEDULE EVERY 1 DAY DISABLE DO DELETE FROM t;\nCREATE FUNCTION f() RETURNS int RETURN 1;\n")
	if len(got.Refusals) != 0 || got.Code != 3 {
		t.Fatalf("%+v", got)
	}
}
