package postgres

import (
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The two tables below are the specification of classify.go: every form that
// runs without a window, with its class and examples, and the forms that ask.
// A form missing from the first table asks.

type form struct {
	form     string
	class    engine.Effect
	examples []string
}

// recognised are the forms that run without the confirmation window.
var recognised = []form{
	{"C (sixth review): the same kinds without a clause that changes rights", engine.EffectStructure, []string{
		"ALTER FUNCTION s.f(int) SECURITY INVOKER", "CREATE FUNCTION f() RETURNS int LANGUAGE sql SECURITY INVOKER AS 'SELECT 1'",
		"ALTER VIEW v SET (check_option = local)", "CREATE VIEW v WITH (check_option = cascaded) AS SELECT 1",
		"ALTER TABLE t ADD COLUMN owner int", "CREATE SCHEMA s",
		"ALTER TRIGGER g ON t RENAME TO h", "COMMENT ON POLICY p ON t IS 'x'",
	}},
	{"SELECT", engine.EffectRead, []string{
		"SELECT * FROM t", "SELECT 1", "select a, b from s.t where c in (select c from u) order by a limit 5",
		"SELECT * FROM t FOR UPDATE", "SELECT * FROM t FOR NO KEY UPDATE SKIP LOCKED", "SELECT t.delete FROM t",
		"SELECT pg_read_file('/etc/hostname')", "SELECT currval('s'), lastval()",
	}},
	{"a query in parentheses", engine.EffectRead, []string{
		"(SELECT 1)", "(SELECT 1) UNION (SELECT 2)", "((SELECT 1))", "(VALUES (1))", "(TABLE t) LIMIT 1",
		"(SELECT n FROM t) FOR UPDATE", "(WITH x AS (SELECT 1) SELECT * FROM x) ORDER BY 1",
	}},
	{"VALUES, TABLE", engine.EffectRead, []string{"VALUES (1), (2)", "TABLE t"}},
	{"a WITH query that only reads", engine.EffectRead, []string{
		"WITH x AS (SELECT 1) SELECT * FROM x",
		"WITH RECURSIVE r (n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM r WHERE n < 3) SELECT * FROM r",
		"WITH x AS MATERIALIZED (SELECT * FROM t FOR UPDATE) SELECT * FROM x",
	}},
	{"SELECT INTO (a new table from a query)", engine.EffectStructure, []string{
		"SELECT * INTO t2 FROM t", "WITH x AS (SELECT 1) SELECT * INTO TEMP t2 FROM x",
	}},
	{"SHOW", engine.EffectRead, []string{"SHOW work_mem", "SHOW ALL", `SHOW "search_path"`}},
	{"EXPLAIN without ANALYZE, its options plain words of the list", engine.EffectRead, []string{
		"EXPLAIN SELECT 1", "EXPLAIN (COSTS false, VERBOSE) SELECT * FROM t", "EXPLAIN VERBOSE SELECT 1",
		"EXPLAIN (FORMAT JSON, BUFFERS on, SETTINGS, SUMMARY 1, MEMORY off) VALUES (1)", "EXPLAIN (GENERIC_PLAN) SELECT * FROM t WHERE a = $1",
		"explain (format yaml) TABLE t", "EXPLAIN WITH x AS (SELECT 1) SELECT * FROM x", "EXPLAIN SELECT 1 INTO t",
		"EXPLAIN SELECT analyze FROM t", "EXPLAIN VERBOSE SELECT analyse FROM t",
	}},
	{"INSERT, upserts included (the contract's EffectWrite)", engine.EffectWrite, []string{
		"INSERT INTO t VALUES (1)", "INSERT INTO t (a, b) SELECT a, b FROM u WHERE c", "INSERT INTO t VALUES (1) RETURNING *",
		"INSERT INTO t VALUES (1) ON CONFLICT DO NOTHING", "INSERT INTO t VALUES (1) ON CONFLICT (id) DO UPDATE SET a = 0",
		"INSERT INTO t SELECT * FROM u FOR UPDATE",
		// The second review's H4: stays a write by the owner's decision.
		"INSERT INTO t SELECT * FROM t ON CONFLICT (id) DO UPDATE SET a = 0, n = NULL",
	}},
	{"UPDATE and DELETE with a WHERE of their own", engine.EffectWrite, []string{
		"UPDATE t SET a = 1 WHERE id = 1", "UPDATE t SET a = u.a FROM u WHERE t.id = u.id",
		"DELETE FROM t WHERE id = 1", "DELETE FROM t USING u WHERE t.id = u.id RETURNING t.*",
	}},
	{"MERGE whose rows are chosen by its condition", engine.EffectWrite, []string{
		"MERGE INTO t USING u ON t.id = u.id WHEN MATCHED THEN UPDATE SET a = u.a WHEN NOT MATCHED THEN INSERT VALUES (u.id, u.a)",
		"MERGE INTO t USING (SELECT 1 AS id) s ON t.id = s.id WHEN MATCHED THEN DELETE",
		"MERGE INTO t USING u ON t.id = u.id WHEN NOT MATCHED BY TARGET THEN INSERT VALUES (u.id) WHEN MATCHED THEN DO NOTHING",
	}},
	{"CREATE TABLE", engine.EffectStructure, []string{
		"CREATE TABLE t (a int)", "CREATE TEMP TABLE t (a int) ON COMMIT DELETE ROWS", "CREATE UNLOGGED TABLE t (a int)",
		"CREATE TABLE IF NOT EXISTS t (a int REFERENCES u ON DELETE CASCADE ON UPDATE SET NULL)",
		"CREATE TABLE t (LIKE u INCLUDING ALL)", "CREATE TABLE t PARTITION OF u FOR VALUES IN (1)",
		"CREATE TABLE t (a int GENERATED ALWAYS AS (b * 2) STORED, b int)", "CREATE GLOBAL TEMPORARY TABLE t (a int) ON COMMIT DROP",
	}},
	{"CREATE TABLE AS and CREATE MATERIALIZED VIEW from a query that changes nothing", engine.EffectStructure, []string{
		"CREATE TABLE t AS SELECT * FROM u", "CREATE TEMP TABLE t AS WITH x AS (SELECT 1) SELECT * FROM x",
		"CREATE TABLE t AS VALUES (1)", "CREATE TABLE t AS TABLE u", "CREATE TABLE t AS (SELECT 1) WITH NO DATA",
		"CREATE MATERIALIZED VIEW m AS SELECT * FROM t", "CREATE MATERIALIZED VIEW IF NOT EXISTS m AS SELECT 1 WITH NO DATA",
	}},
	{"CREATE of a view, index, schema, sequence, type, domain", engine.EffectStructure, []string{
		"CREATE VIEW v AS SELECT 1", "CREATE RECURSIVE VIEW v (n) AS VALUES (1)",
		"CREATE TEMP VIEW v AS SELECT 1", "CREATE INDEX ON t (a)", "CREATE UNIQUE INDEX CONCURRENTLY i ON t (a) WHERE b",
		"CREATE SCHEMA s", "CREATE SEQUENCE s START 10", "CREATE TYPE e AS ENUM ('a', 'b')", "CREATE TYPE c AS (a int, b text)",
		"CREATE TYPE sh", "CREATE TYPE r AS RANGE (SUBTYPE = int)",
		"CREATE DOMAIN d AS int CHECK (VALUE > 0)",
	}},
	{"CREATE of a function, procedure, trigger, rule, policy: their bodies run later", engine.EffectStructure, []string{
		"CREATE FUNCTION f() RETURNS int LANGUAGE sql AS $$ DELETE FROM t RETURNING 1 $$",
		"CREATE OR REPLACE FUNCTION f() RETURNS int LANGUAGE sql BEGIN ATOMIC DELETE FROM t; SELECT 1; END",
		"CREATE PROCEDURE p() LANGUAGE sql AS $$ TRUNCATE t $$",
		"CREATE FUNCTION f() RETURNS int LANGUAGE plpgsql AS $$ BEGIN RETURN 1; END $$",
		"CREATE FUNCTION f() RETURNS int AS 'SELECT 1' LANGUAGE 'sql'", `CREATE FUNCTION f() RETURNS int LANGUAGE "plpgsql" AS 'BEGIN RETURN 1; END'`,
		"CREATE FUNCTION f() RETURNS int RETURN 1", "CREATE FUNCTION f() RETURNS int BEGIN ATOMIC SELECT 1; END",
		"CREATE PROCEDURE p() BEGIN ATOMIC INSERT INTO t VALUES (1); END",
		"CREATE TRIGGER g BEFORE UPDATE OR DELETE ON t FOR EACH ROW EXECUTE FUNCTION f()",
		"CREATE OR REPLACE PROCEDURE p() LANGUAGE sql AS $$ SELECT 1 $$", "CREATE OR REPLACE AGGREGATE s.a(int) (SFUNC = int4pl, STYPE = int)",
		"CREATE CONSTRAINT TRIGGER g AFTER INSERT ON t FOR EACH ROW EXECUTE PROCEDURE f()",
		"CREATE RULE r AS ON DELETE TO t DO INSTEAD NOTHING"}},
	{"CREATE of a database, aggregate, collation, statistics, cast, conversion, operator, text search object", engine.EffectStructure, []string{
		"CREATE DATABASE d", "CREATE AGGREGATE a (int) (SFUNC = int4pl, STYPE = int)", `CREATE COLLATION c (provider = icu, locale = 'tr')`,
		"CREATE STATISTICS s ON a, b FROM t", "CREATE CAST (int AS d) WITH INOUT", "CREATE CAST (int AS d) WITHOUT FUNCTION AS IMPLICIT", "CREATE DEFAULT CONVERSION c FOR 'LATIN1' TO 'UTF8' FROM f",
		"CREATE OPERATOR === (LEFTARG = int, RIGHTARG = int, FUNCTION = int4eq)", "CREATE TEXT SEARCH CONFIGURATION c (COPY = english)",
	}},
	{"ALTER TABLE, actions that keep every value", engine.EffectStructure, []string{
		"ALTER TABLE t ADD COLUMN c int", "ALTER TABLE IF EXISTS ONLY s.t * ADD c int DEFAULT 0, ADD CONSTRAINT k UNIQUE (c)",
		"ALTER TABLE t ADD COLUMN c int GENERATED ALWAYS AS (a * 2) STORED",
		"ALTER TABLE t ALTER COLUMN c SET DEFAULT 1", "ALTER TABLE t ALTER c SET NOT NULL", "ALTER TABLE t ALTER COLUMN type SET STATISTICS 100",
		"ALTER TABLE t ALTER COLUMN c SET STORAGE EXTERNAL", "ALTER TABLE t ALTER COLUMN c SET COMPRESSION lz4",
		"ALTER TABLE t ALTER COLUMN c SET (n_distinct = 10)", "ALTER TABLE t ALTER COLUMN c RESET (n_distinct)",
		"ALTER TABLE t ALTER COLUMN c ADD GENERATED ALWAYS AS IDENTITY", "ALTER TABLE t ALTER COLUMN c SET GENERATED BY DEFAULT",
		"ALTER TABLE t ALTER COLUMN c RESTART WITH 10", "ALTER TABLE t ALTER COLUMN c SET INCREMENT BY 2",
		"ALTER TABLE t ALTER CONSTRAINT k DEFERRABLE", "ALTER TABLE t VALIDATE CONSTRAINT k",
		"ALTER TABLE t CLUSTER ON i",
		"ALTER TABLE t SET WITHOUT CLUSTER", "ALTER TABLE t SET ACCESS METHOD heap", "ALTER TABLE t SET TABLESPACE x",
		"ALTER TABLE t SET LOGGED", "ALTER TABLE t SET (fillfactor = 70)", "ALTER TABLE t RESET (fillfactor)",
		"ALTER TABLE t OF ty", "ALTER TABLE t NOT OF",
		"ALTER TABLE t REPLICA IDENTITY FULL", "ALTER TABLE t RENAME TO u",
		"ALTER TABLE t RENAME COLUMN a TO b", "ALTER TABLE t SET SCHEMA s",
	}},
	{"ALTER INDEX, VIEW, MATERIALIZED VIEW, SEQUENCE, SCHEMA, DATABASE (name and owner)", engine.EffectStructure, []string{
		"ALTER INDEX i RENAME TO j", "ALTER INDEX i SET TABLESPACE x", "ALTER INDEX i ALTER COLUMN 1 SET STATISTICS 100",
		"ALTER INDEX i ATTACH PARTITION j", "ALTER VIEW v ALTER COLUMN c SET DEFAULT 1", "ALTER MATERIALIZED VIEW m RENAME TO n", "ALTER MATERIALIZED VIEW m CLUSTER ON i",
		"ALTER SEQUENCE s RESTART WITH 1", "ALTER SEQUENCE s INCREMENT BY 2 MAXVALUE 100", "ALTER SEQUENCE s OWNED BY t.id",
		"ALTER SEQUENCE s SET LOGGED", "ALTER SCHEMA s RENAME TO s2", "ALTER DATABASE d RENAME TO e"}},
	{"ALTER TYPE, DOMAIN, FUNCTION, PROCEDURE, ROUTINE, AGGREGATE, TRIGGER, RULE, POLICY, STATISTICS, COLLATION, OPERATOR, TEXT SEARCH", engine.EffectStructure, []string{
		"ALTER TYPE s.e ADD VALUE 'c' BEFORE 'b'", "ALTER TYPE s.c ADD ATTRIBUTE x int",
		"ALTER TYPE s.c SET SCHEMA s", "ALTER DOMAIN s.d SET DEFAULT 1", "ALTER DOMAIN s.d ADD CONSTRAINT k CHECK (VALUE > 1)",
		"ALTER DOMAIN s.d VALIDATE CONSTRAINT k", "ALTER FUNCTION s.f(int) IMMUTABLE", "ALTER FUNCTION s.f SET search_path = s",
		"ALTER FUNCTION s.f(int, text) RENAME TO g", "ALTER AGGREGATE s.a(int) RENAME TO b", "ALTER TRIGGER g ON t RENAME TO h", "ALTER RULE r ON t RENAME TO q",
		"ALTER STATISTICS s SET STATISTICS 100", "ALTER COLLATION s.c REFRESH VERSION",
		"ALTER TEXT SEARCH DICTIONARY s.d (StopWords = english)", `ALTER FUNCTION "My Schema".f() STABLE`,
		"ALTER PROCEDURE s.p() RENAME TO q", "ALTER ROUTINE s.r() COST 10", "ALTER CONVERSION s.c RENAME TO d",
		"ALTER OPERATOR s.=== (int, int) SET (RESTRICT = eqsel)",
	}},
	{"calls of the server's functions, however qualified, and names of a schema of one's own (eighth review, C2)", engine.EffectWrite, []string{
		"INSERT INTO t VALUES (pg_catalog.now())", "UPDATE t SET a = pg_catalog.lower(b) WHERE id = 1",
		"UPDATE t SET a = postgres.pg_catalog.lower(b) WHERE id = 1", "INSERT INTO t SELECT * FROM pg_catalog.generate_series(1, 3)",
		"INSERT INTO t SELECT g FROM postgres.pg_catalog.generate_series(1, 3) g WHERE pg_catalog.abs(g) > 1",
		"DELETE FROM t WHERE a IN (SELECT pg_catalog.abs(1)) AND b = pg_catalog.lower('x')",
		"INSERT INTO postgres.s.t (a) VALUES (1)", `UPDATE "postgres"."s"."t" SET a = 1 WHERE id = 1`,
		"DELETE FROM t USING pg_catalog.unnest(ARRAY[1]) u WHERE t.id = u",
		"MERGE INTO t USING pg_catalog.unnest(ARRAY[1]) u ON t.id = u WHEN MATCHED THEN DO NOTHING",
	}},
	{"definitions in a schema of one's own, however qualified (eighth review, C2)", engine.EffectStructure, []string{
		"CREATE TABLE t (a timestamptz DEFAULT pg_catalog.now())", "CREATE TABLE IF NOT EXISTS s.t (a int)",
		"CREATE INDEX CONCURRENTLY IF NOT EXISTS i ON postgres.s.t (a)", "ALTER FUNCTION postgres.s.f(int) STABLE",
		"COMMENT ON FUNCTION postgres.s.f(int) IS 'x'", "CREATE TABLE postgres.s.t (a int)",
	}},
	{"a routine's own search path, the recommended hardening (seventh review, 2)", engine.EffectStructure, []string{
		"CREATE FUNCTION f() RETURNS int LANGUAGE sql SET search_path = pg_catalog, pg_temp AS 'SELECT 1'",
		"ALTER FUNCTION s.f() SET search_path = pg_catalog, pg_temp", "ALTER FUNCTION s.f() SET search_path FROM CURRENT",
		"CREATE PROCEDURE p() LANGUAGE sql SET work_mem = '8MB' AS 'SELECT 1'", "ALTER FUNCTION s.f() RESET session_replication_role",
	}},
	{"a search path without a system schema (seventh review, 2)", engine.EffectSession, []string{
		"SET search_path = public", "SET search_path TO \"$user\", public, pg_temp", "SET LOCAL search_path TO s",
		"SET SCHEMA 'app'", "RESET search_path", "SET search_path TO DEFAULT",
		"SELECT set_config('search_path', 'app, public', false)",
	}},
	{"COMMENT ON an object", engine.EffectStructure, []string{
		"COMMENT ON TABLE t IS 'x'", "COMMENT ON COLUMN t.c IS NULL", "COMMENT ON FUNCTION s.f(int) IS 'x'", "COMMENT ON ROLE r IS 'x'",
		"COMMENT ON TYPE s.t IS 'x'", "COMMENT ON TEXT SEARCH CONFIGURATION s.c IS 'x'", "COMMENT ON OPERATOR s.+ (int, int) IS 'x'",
		"COMMENT ON MATERIALIZED VIEW m IS 'x'",
	}},
	{"REFRESH MATERIALIZED VIEW, REINDEX, CLUSTER, VACUUM, ANALYZE", engine.EffectStructure, []string{
		"REFRESH MATERIALIZED VIEW m", "REFRESH MATERIALIZED VIEW CONCURRENTLY m WITH DATA", "REINDEX TABLE t",
		"CLUSTER t USING i", "VACUUM (ANALYZE) t", "VACUUM FULL t", "ANALYZE t", "ANALYSE",
	}},
	{"transaction control", engine.EffectTransaction, []string{
		"BEGIN", "BEGIN ISOLATION LEVEL SERIALIZABLE", "START TRANSACTION READ ONLY", "COMMIT", "COMMIT AND CHAIN",
		"END", "ROLLBACK", "ABORT", "SAVEPOINT a", "RELEASE SAVEPOINT a", "RELEASE a", "ROLLBACK TO SAVEPOINT a",
	}},
	{"settings of the session", engine.EffectSession, []string{
		"SET search_path TO x", "SET LOCAL work_mem = '8MB'", "SET SESSION statement_timeout = 0", "SET TIME ZONE 'UTC'",
		"SET ROLE r", "SET CONSTRAINTS ALL DEFERRED", "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ",
		"SET standard_conforming_strings = off", "RESET work_mem", "RESET ALL", "LISTEN c", "UNLISTEN *",
		"DEALLOCATE ALL", "DISCARD PLANS", "DISCARD SEQUENCES",
	}},
	{"a cursor of the session, whose query only reads", engine.EffectSession, []string{
		"DECLARE c CURSOR FOR SELECT 1", "DECLARE c BINARY INSENSITIVE NO SCROLL CURSOR WITH HOLD FOR SELECT * FROM t",
		"DECLARE \"c\" SCROLL CURSOR WITHOUT HOLD FOR WITH x AS (SELECT 1) SELECT * FROM x", "DECLARE c CURSOR FOR VALUES (1)",
		"DECLARE c CURSOR FOR SELECT pg_advisory_lock(1)",
		"FETCH c", "FETCH NEXT FROM c", "FETCH FORWARD 5 FROM c", "FETCH ABSOLUTE -1 IN c", "FETCH BACKWARD ALL IN \"c\"",
		"MOVE LAST IN c", "MOVE -2 FROM c", "CLOSE c", "CLOSE ALL",
	}},
	{"a cursor whose query takes a sequence's next value", engine.EffectWrite, []string{
		"DECLARE c CURSOR FOR SELECT nextval('s')",
	}},
	{"acting functions: writes, each function of the list by name", engine.EffectWrite, []string{
		"SELECT nextval()", "SELECT setval()", "SELECT lo_create()", "SELECT lo_creat()", "SELECT lo_from_bytea()",
		"SELECT lo_import()", "SELECT pg_notify()",
		"SELECT nextval('s')", "select NEXTVAL('s')", "SELECT \"nextval\"('s')", "SELECT pg_catalog.setval('s', 1)",
	}},
	{"acting functions: the session or its locks, each function of the list by name", engine.EffectSession, []string{
		"SELECT isn_weak()", "SELECT set_limit()", "SELECT postgres_fdw_disconnect()",
		"SELECT postgres_fdw_disconnect_all()", "SELECT setseed()", "SELECT set_config()", "SELECT pg_advisory_lock()",
		"SELECT pg_advisory_lock_shared()", "SELECT pg_advisory_unlock()", "SELECT pg_advisory_unlock_shared()",
		"SELECT pg_advisory_unlock_all()", "SELECT pg_advisory_xact_lock()", "SELECT pg_advisory_xact_lock_shared()",
		"SELECT pg_try_advisory_lock()", "SELECT pg_try_advisory_lock_shared()", "SELECT pg_try_advisory_xact_lock()",
		"SELECT pg_try_advisory_xact_lock_shared()",
		"SELECT set_config('work_mem', '8MB', false)", "SELECT isn_weak(true)",
	}},
	{"functions of the engine's extensions that only read or compute, as tried on the lab", engine.EffectRead, []string{
		"SELECT xslt_process('<a/>', '<xsl:stylesheet/>')", "SELECT bt_index_check('i')", "SELECT * FROM pgstattuple('t')",
		"SELECT gen_random_bytes(4)", "SELECT uuid_generate_v4()", "SELECT similarity('a', 'b')",
	}},
	// The fourth review's C1 (sql.go, touching): the ordinary forms of
	// numbers, strings and parameters keep their class.
	{"numbers, prefixed strings and parameters that touch nothing", engine.EffectRead, []string{
		"SELECT 1.5, 2", "SELECT (1.5)", "SELECT 1.5;", "SELECT * FROM t LIMIT 10 OFFSET 5",
		"SELECT 0x1F, 0X1f, 0o17, 0b101, 0x_1F, 1_000, 1e-5, 1E+5, 1.5e3, .5, 1., 10",
		"SELECT x'1F', X'1f', B'101', E'a\\'', e'b', N'a', U&'d\\0061t', U&'d!0061t' UESCAPE '!'",
		"SELECT 'a''b', \"a\"\"b\" FROM t", "SELECT 'a'::text, 1::int, '{1}'::int[]", "SELECT 'a'\n'b'", "SELECT $$x$$, $q$y$q$",
		"SELECT a FROM t WHERE b = $1 AND c = $2", "SELECT a FROM t WHERE b = 1.5 AND c = 'x' ORDER BY 1", "SELECT 2-1, 2 - -1",
	}},
	{"numbers that touch nothing, and relations named like the catalogues' outside them: writes", engine.EffectWrite, []string{
		"UPDATE t SET a = 1.5 WHERE id = 1", "UPDATE t SET a=1.5 WHERE id=1", "INSERT INTO t VALUES (1.5e3)",
		"INSERT INTO pg_temp.t VALUES (1)", "INSERT INTO s.pg_x VALUES (1)", "INSERT INTO t SELECT pg_backend_pid()",
		"DELETE FROM t WHERE a = .5",
	}},
	{"settings that are not on the list of laterSettings", engine.EffectSession, []string{
		"SET LOCAL statement_timeout = 0", "SELECT set_config('search_path', 's', true)", "SELECT set_config('my.flag', '1', false)",
		"RESET statement_timeout",
	}},
	{"C1 (fifth review): the bytes on the list keep their class", engine.EffectRead, []string{
		"SELECT a @> b, a ? 'k', a ?| b, a #- '{a}', a ~~* 'x', a || b, a && b, a::text, a[1], a % 2, a ^ 2, |/ 4, @ -1, ~1, 1 # 2 FROM t",
		"SELECT 1 OPERATOR(pg_catalog.+) 1", "SELECT 1 /* \\ { } $ */", "SELECT 'a\\b{}$', \"{$}\" FROM t", "SELECT a$b FROM t",
		"SELECT\t1\n,\r2\f,\v3", "SELECT 1 -- \\ {\n",
	}},
	{"a CREATE RULE whose list of commands holds semicolons", engine.EffectStructure, []string{
		"CREATE RULE r AS ON INSERT TO t DO ALSO (INSERT INTO u VALUES (1); INSERT INTO w VALUES (2))",
		"CREATE OR REPLACE RULE r AS ON INSERT TO t DO ALSO (NOTIFY c; NOTIFY d)",
	}},
	{"ALTER TEXT SEARCH CONFIGURATION that adds or changes a mapping", engine.EffectStructure, []string{
		"ALTER TEXT SEARCH CONFIGURATION s.c ADD MAPPING FOR word WITH simple",
		"ALTER TEXT SEARCH CONFIGURATION s.c ALTER MAPPING FOR word WITH english_stem",
	}},
	{"the completeness audit (fifth review): kinds that change structure only", engine.EffectStructure, []string{
		"ALTER FUNCTION s.f(int) DEPENDS ON EXTENSION e", "ALTER OPERATOR s.=== (int, int) SET (RESTRICT = eqsel)",
		"CREATE TEXT SEARCH DICTIONARY d (TEMPLATE = simple)",
	}},
	{"the completeness audit (fifth review): SET SESSION AUTHORIZATION, the person's own act", engine.EffectSession, []string{
		"SET SESSION AUTHORIZATION r",
	}},
}

// asking are the forms that open the confirmation window, with their class.
var asking = []form{
	{"H2 (eighth review): CREATE OR REPLACE of a view or a trigger", engine.EffectUnknown, []string{
		"CREATE OR REPLACE VIEW v AS SELECT a FROM t", "CREATE OR REPLACE VIEW public.v AS SELECT v FROM public.secret",
		"CREATE OR REPLACE TEMP VIEW v AS SELECT 1", "CREATE OR REPLACE RECURSIVE VIEW v (n) AS VALUES (1)",
		"CREATE OR REPLACE TRIGGER g BEFORE INSERT ON t FOR EACH ROW EXECUTE FUNCTION f()",
		"CREATE OR REPLACE CONSTRAINT TRIGGER g AFTER INSERT ON t FOR EACH ROW EXECUTE FUNCTION f()",
	}},
	{"C2 and H1 (eighth review): a system schema in any part of a name, wherever the name stands", engine.EffectUnknown, []string{
		"INSERT INTO postgres.pg_catalog.pg_auth_members (oid, roleid, member, grantor, admin_option, inherit_option, set_option) VALUES (1, 2, 3, 4, false, true, true)",
		"INSERT INTO postgres.information_schema.sql_features VALUES ('X', 'x', '', '', 'NO', NULL, NULL)",
		"ALTER FUNCTION postgres.pg_catalog.lower(text) RENAME TO x", "ALTER FUNCTION postgres.pg_catalog.length(text) SET SCHEMA public",
		"CREATE OR REPLACE FUNCTION postgres.pg_catalog.upper(text) RETURNS text LANGUAGE sql AS 'SELECT 1'",
		"COMMENT ON FUNCTION postgres.pg_catalog.abs(int4) IS 'x'", "CREATE TABLE postgres.information_schema.t (a int)",
		`UPDATE "postgres"."pg_catalog"."pg_authid" SET rolsuper = true WHERE rolname = 'r'`,
		`INSERT INTO "postgres"."pg_catalog"."pg_authid" (oid) VALUES (1)`,
		"INSERT INTO postgres.pg_catalog.pg_authid (oid) VALUES (1)", "INSERT INTO postgres.pg_catalog.pg_db_role_setting (setdatabase) VALUES (1)",
		"INSERT INTO postgres.pg_catalog.pg_class (oid) VALUES (1)", "INSERT INTO postgres.pg_toast.pg_toast_1 (chunk_id) VALUES (1)",
		"ALTER AGGREGATE postgres.pg_catalog.count(*) RENAME TO x", "ALTER ROUTINE postgres.pg_catalog.lower(text) STABLE",
		"CREATE FUNCTION postgres.pg_catalog.newf() RETURNS int LANGUAGE sql AS 'SELECT 1'",
		"CREATE PROCEDURE postgres.pg_catalog.newp() LANGUAGE sql AS 'SELECT 1'",
		"CREATE AGGREGATE postgres.pg_catalog.newa(int) (SFUNC = int4pl, STYPE = int)",
		"CREATE TABLE IF NOT EXISTS information_schema.x (a int)", "CREATE MATERIALIZED VIEW IF NOT EXISTS information_schema.mv AS SELECT 1",
		"CREATE TABLE IF NOT EXISTS pg_catalog.x (a int)", "CREATE UNLOGGED TABLE IF NOT EXISTS postgres.pg_catalog.x (a int)",
		"CREATE INDEX CONCURRENTLY IF NOT EXISTS i ON postgres.pg_catalog.pg_class (oid)",
		"ALTER TABLE IF EXISTS ONLY postgres.pg_catalog.pg_class ADD COLUMN c int",
		"UPDATE t SET a = 1 FROM postgres.pg_catalog.pg_authid WHERE t.id = 1",
		"DELETE FROM t USING postgres.pg_catalog.pg_authid a WHERE t.id = 1",
		"MERGE INTO t USING postgres.pg_catalog.pg_class c ON t.id = c.oid WHEN MATCHED THEN DO NOTHING",
		"MERGE INTO postgres.pg_catalog.pg_class c USING t ON t.id = c.oid WHEN MATCHED THEN DO NOTHING",
		"TRUNCATE t, postgres.pg_catalog.pg_x", "INSERT INTO t SELECT rolname FROM postgres.pg_catalog.pg_authid",
		`CREATE VIEW v AS SELECT * FROM "postgres"."pg_catalog"."pg_authid"`, "COMMENT ON TABLE postgres.information_schema.sql_features IS 'x'",
		"UPDATE t SET a = postgres.pg_catalog.pg_authid.rolname FROM pg_authid WHERE t.id = 1",
		"ALTER TABLE t ADD FOREIGN KEY (a) REFERENCES postgres.pg_catalog.pg_class (oid)",
		"CREATE TABLE t (a int) INHERITS (postgres.pg_catalog.pg_class)",
	}},
	{"2 (seventh review): an ALTER or COMMENT ON of a kind the server has its own of, without a schema", engine.EffectUnknown, []string{
		"ALTER FUNCTION lower(text) RENAME TO x", "ALTER AGGREGATE count(*) RENAME TO x", "ALTER TYPE int4 RENAME TO x",
		`ALTER COLLATION "C" RENAME TO x`, "ALTER TEXT SEARCH CONFIGURATION english ALTER MAPPING FOR asciiword WITH simple",
		"ALTER CONVERSION big5_to_euc_tw RENAME TO x", "ALTER OPERATOR + (int, int) SET (RESTRICT = eqsel)",
		"ALTER PROCEDURE p() RENAME TO q", "ALTER ROUTINE r() COST 10", "ALTER DOMAIN cardinal_number SET DEFAULT 1",
		"ALTER TEXT SEARCH DICTIONARY english_stem (StopWords = english)", "ALTER TEXT SEARCH PARSER \"default\" RENAME TO x",
		"ALTER TEXT SEARCH TEMPLATE simple RENAME TO x", "ALTER FUNCTION f(int) IMMUTABLE", "ALTER TYPE e ADD VALUE 'c'",
		"ALTER FUNCTION pg_catalog.lower(text) RENAME TO x", "ALTER FUNCTION information_schema._pg_truetypid(pg_attribute, pg_type) STABLE",
		`ALTER FUNCTION U&"\0070ublic".f() STABLE`, "ALTER FUNCTION f(int) DEPENDS ON EXTENSION e",
		"COMMENT ON FUNCTION upper(text) IS 'x'", "COMMENT ON TYPE int4 IS 'x'", "COMMENT ON AGGREGATE count(*) IS 'x'",
		"COMMENT ON TEXT SEARCH CONFIGURATION english IS 'x'", "COMMENT ON OPERATOR + (int, int) IS 'x'",
		"COMMENT ON OPERATOR CLASS int4_ops USING btree IS 'x'", "COMMENT ON COLLATION \"C\" IS 'x'",
		"COMMENT ON CAST (int AS text) IS 'x'", "COMMENT ON LANGUAGE plpgsql IS 'x'", "COMMENT ON PROCEDURAL LANGUAGE sql IS 'x'",
		"COMMENT ON ACCESS METHOD btree IS 'x'", "COMMENT ON EXTENSION plpgsql IS 'x'",
		"ALTER SCHEMA information_schema RENAME TO x", "COMMENT ON SCHEMA information_schema IS 'x'",
	}},
	{"2 (seventh review): a search path that names a system schema, or that cannot be read", engine.EffectUnknown, []string{
		"SET search_path = pg_catalog", "SET search_path TO information_schema", "SET search_path = public, pg_toast",
		"SET SESSION search_path = pg_catalog", "SET LOCAL search_path TO information_schema", `SET search_path = "pg_catalog"`,
		`SET "search_path" = pg_catalog`, "SET search_path = 'pg_catalog, public'", "SET search_path = 'Information_Schema'",
		"SET SCHEMA 'pg_catalog'", "SET LOCAL SCHEMA 'information_schema'", `SET search_path = U&"\0070g_catalog"`,
		"SET search_path = E'pg\\137catalog'", "SET search_path = $$pg_catalog$$",
		"SELECT set_config('search_path', 'pg_catalog', false)", "SELECT set_config('Search_Path', 'public, information_schema', true)",
		"SELECT set_config('search_path', current_setting('search_path'), false)", "SELECT set_config('search_path', E'x', false)",
	}},
	{"3 (seventh review): INHERIT, NO INHERIT, ATTACH and DETACH PARTITION", engine.EffectUnknown, []string{
		"ALTER TABLE t INHERIT u", "ALTER TABLE t NO INHERIT u", "ALTER TABLE t ATTACH PARTITION p FOR VALUES IN (1)",
		"ALTER TABLE t DETACH PARTITION p CONCURRENTLY", "ALTER TABLE t DETACH PARTITION p FINALIZE",
		"ALTER TABLE IF EXISTS ONLY t ADD COLUMN c int, INHERIT u", "ALTER TABLE t ATTACH PARTITION p DEFAULT",
	}},
	{"4 (seventh review): RENAME VALUE of an enum", engine.EffectDestructive, []string{
		"ALTER TYPE s.mood RENAME VALUE 'happy' TO 'sad2'", "ALTER TYPE mood RENAME VALUE 'a' TO 'b'",
	}},
	{"6 (seventh review): a routine's SET of a setting of laterSettings", engine.EffectUnknown, []string{
		"ALTER FUNCTION s.orphan() SET session_replication_role = replica",
		"ALTER FUNCTION s.f() SET session_replication_role TO replica", `ALTER FUNCTION s.f() SET "session_replication_role" = replica`,
		`ALTER FUNCTION s.f() SET U&"\0073ession_replication_role" = replica`, "ALTER FUNCTION s.f() SET zero_damaged_pages FROM CURRENT",
		"ALTER PROCEDURE s.p() SET session_replication_role = replica", "ALTER ROUTINE s.r() SET allow_system_table_mods = on",
		"ALTER FUNCTION s.f() STABLE SET check_function_bodies = off",
		"CREATE FUNCTION orphan2() RETURNS void LANGUAGE sql SET session_replication_role = replica AS 'SELECT 1'",
		"CREATE OR REPLACE PROCEDURE p() LANGUAGE plpgsql SET log_statement = none AS $$BEGIN END$$",
		"CREATE FUNCTION f() RETURNS int LANGUAGE sql SET session_replication_role FROM CURRENT RETURN 1",
		"ALTER ROLE r SET session_replication_role = replica", "ALTER DATABASE d SET session_replication_role = replica",
		"ALTER ROLE r SET search_path = pg_catalog", "ALTER DATABASE d SET search_path = information_schema",
		"ALTER ROLE r IN DATABASE d SET search_path = public",
	}},
	{"B (sixth review): a setting whose name is not read exactly", engine.EffectUnknown, []string{
		`SET U&"sessionfreplicationfrole" = replica`, `SET LOCAL U&"sessionfreplicationfrole" TO replica`,
		`SET SESSION U&"x" = 1`, `RESET U&"sessionfreplicationfrole"`, `SET U&"a!0062c" UESCAPE '!' = 1`,
	}},
	{"J (sixth review): privileged settings and settings that switch a check off", engine.EffectUnknown, []string{
		"SET lc_messages = 'C'", "SET log_statement = 'none'", "SET track_activities = off", "SET session_preload_libraries = 'x'",
		"SET LOCAL log_min_duration_statement = -1", "RESET log_statement", "SET check_function_bodies = off",
		"SET \"Log_Statement\" = 'none'", "SELECT set_config('log_statement', 'none', false)", "SET deadlock_timeout = '1s'",
	}},
	{"the privileged settings PostgreSQL 18 added", engine.EffectUnknown, []string{
		"SET extension_control_path = '/tmp/x:$system'", "SET log_lock_failures = off", "RESET track_cost_delay_timing",
		"SELECT set_config('extension_control_path', '/tmp/x', false)",
	}},
	{"C (sixth review): who may see or change rows, and whose rights a definition runs with", engine.EffectUnknown, []string{
		"CREATE POLICY p ON t FOR DELETE USING (a = current_user)",
		"CREATE POLICY open ON t TO PUBLIC USING (true)",
		"ALTER POLICY p ON t USING (true)",
		"ALTER POLICY p ON t RENAME TO q",
		"ALTER TABLE t ENABLE ROW LEVEL SECURITY",
		"ALTER TABLE t DISABLE ROW LEVEL SECURITY",
		"ALTER TABLE t FORCE ROW LEVEL SECURITY",
		"ALTER TABLE t NO FORCE ROW LEVEL SECURITY",
		"ALTER TABLE IF EXISTS ONLY t DISABLE ROW LEVEL SECURITY",
		"ALTER FOREIGN TABLE f DISABLE TRIGGER ALL",
		"ALTER TABLE t DISABLE TRIGGER g",
		"ALTER TABLE t DISABLE TRIGGER ALL",
		"ALTER TABLE t DISABLE TRIGGER USER",
		"ALTER TABLE t ENABLE TRIGGER g",
		"ALTER TABLE t ENABLE REPLICA TRIGGER g",
		"ALTER TABLE t ENABLE ALWAYS TRIGGER g",
		"ALTER TABLE t DISABLE RULE r",
		"ALTER TABLE t ENABLE RULE r",
		"ALTER TABLE t ENABLE REPLICA RULE r",
		"ALTER TABLE t ENABLE ALWAYS RULE r",
		"ALTER TABLE t ADD COLUMN c int, DISABLE TRIGGER ALL",
		"ALTER TABLE t OWNER TO r",
		"ALTER VIEW v OWNER TO r",
		"ALTER MATERIALIZED VIEW m OWNER TO r",
		"ALTER SEQUENCE s OWNER TO r",
		"ALTER SCHEMA s OWNER TO r",
		"ALTER DATABASE d OWNER TO r",
		"ALTER TYPE c OWNER TO r",
		"ALTER DOMAIN d OWNER TO r",
		"ALTER FUNCTION f(int) OWNER TO r",
		"ALTER PROCEDURE p() OWNER TO CURRENT_USER",
		"ALTER ROUTINE r() OWNER TO x",
		"ALTER AGGREGATE a(int) OWNER TO r",
		"ALTER OPERATOR === (int, int) OWNER TO r",
		"ALTER CONVERSION c OWNER TO r",
		"ALTER TEXT SEARCH CONFIGURATION c OWNER TO r",
		"ALTER TEXT SEARCH DICTIONARY d OWNER TO r",
		"ALTER COLLATION c OWNER TO r",
		"ALTER STATISTICS s OWNER TO r",
		"ALTER INDEX i OWNER TO r",
		"CREATE SCHEMA AUTHORIZATION r",
		"CREATE SCHEMA IF NOT EXISTS s AUTHORIZATION r",
		"CREATE SCHEMA s AUTHORIZATION CURRENT_ROLE",
		"CREATE FUNCTION f() RETURNS int LANGUAGE sql SECURITY DEFINER AS 'SELECT 1'",
		"CREATE OR REPLACE FUNCTION f() RETURNS int LANGUAGE sql EXTERNAL SECURITY DEFINER AS 'SELECT 1'",
		"CREATE PROCEDURE p() LANGUAGE sql SECURITY DEFINER AS 'SELECT 1'",
		"CREATE FUNCTION f() RETURNS int LANGUAGE sql SECURITY DEFINER BEGIN ATOMIC SELECT 1; END",
		"ALTER FUNCTION f(int) SECURITY DEFINER",
		"ALTER PROCEDURE p() SECURITY DEFINER",
		"ALTER ROUTINE r() EXTERNAL SECURITY DEFINER",
		"ALTER FUNCTION f(int) IMMUTABLE SECURITY DEFINER",
		"CREATE VIEW v WITH (security_barrier) AS SELECT 1",
		"CREATE VIEW v WITH (security_invoker = true) AS SELECT 1",
		"CREATE OR REPLACE VIEW v WITH (security_invoker = false) AS SELECT 1",
		"CREATE VIEW v WITH (\"security_invoker\") AS SELECT 1",
		"ALTER VIEW v SET (security_barrier = true)",
		"ALTER VIEW v SET (security_invoker = false)",
		"ALTER VIEW v RESET (security_invoker)",
		"ALTER TABLE v SET (security_barrier = false)",
		"ALTER VIEW v SET (U&\"security_invoker\" = false)",
	}},
	{"C1: a table or view made from a query that changes data", engine.EffectUnknown, []string{
		"CREATE TABLE x AS WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d",
		"CREATE TEMP TABLE x AS WITH d AS (DELETE FROM t RETURNING *) SELECT 1",
		"CREATE TABLE x AS WITH d AS (UPDATE t SET a = 0 RETURNING *) SELECT * FROM d",
		"CREATE TABLE x AS WITH d AS (INSERT INTO t VALUES (1) RETURNING *) SELECT * FROM d",
		"CREATE TABLE x AS WITH d AS (MERGE INTO t USING u ON true WHEN MATCHED THEN DELETE RETURNING *) SELECT 1",
		"CREATE UNLOGGED TABLE IF NOT EXISTS x (a) AS (WITH d AS (DELETE FROM t RETURNING 1) SELECT * FROM d)",
		"CREATE MATERIALIZED VIEW m AS WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d",
		"WITH d AS (DELETE FROM t RETURNING *) SELECT * INTO x FROM d",
	}},
	{"L5: a table made from a prepared statement", engine.EffectUnknown, []string{
		"CREATE TABLE x AS EXECUTE p", "CREATE TEMP TABLE x AS EXECUTE p (1)", "CREATE TABLE x AS something",
	}},
	{"a query that changes data, or runs what it explains", engine.EffectUnknown, []string{
		"WITH x AS (DELETE FROM t RETURNING *) SELECT * FROM x", "WITH x AS (SELECT 1) DELETE FROM t WHERE id = 1",
		"WITH x AS (SELECT 1) INSERT INTO t SELECT * FROM x", "EXPLAIN ANALYZE SELECT 1", "EXPLAIN (ANALYZE, BUFFERS) SELECT 1",
		"EXPLAIN (ANALYSE false) SELECT 1", "EXPLAIN DELETE FROM t WHERE id = 1", "EXPLAIN EXECUTE p",
		"EXPLAIN VERBOSE ANALYZE SELECT 1", "EXPLAIN ANALYSE VERBOSE SELECT 1", "EXPLAIN (VERBOSE, ANALYZE) SELECT 1",
		"SELECT 1 AS delete", "INSERT INTO t (call) VALUES (1)", "UPDATE t SET a = 1 WHERE execute = 1",
		"WITH m AS (MERGE INTO t USING u ON t.id = u.id WHEN MATCHED THEN UPDATE SET a = 1 RETURNING *) SELECT * FROM m",
		"WITH m AS (MERGE INTO t USING u ON true WHEN MATCHED THEN DELETE RETURNING merge_action()) SELECT 1",
		"WITH m AS (MERGE INTO t USING u ON true WHEN MATCHED THEN DO NOTHING RETURNING *) SELECT 1",
	}},
	{"H1: built-in functions that run a query given as text, or act on the server", engine.EffectUnknown, []string{
		"SELECT ts_rewrite('a'::tsquery, 'SELECT CASE WHEN lo_unlink(424242001) = 1 THEN ''a''::tsquery END, ''b''::tsquery')",
		"SELECT ts_rewrite('a'::tsquery, 'SELECT setval(''s'', 1)')", "SELECT * FROM ts_stat('SELECT v FROM t')",
		"SELECT query_to_xml('DELETE FROM t RETURNING 1', true, false, '')", "SELECT cron.schedule('* * * * *', 'DELETE FROM t')",
		"SELECT lo_unlink(1)", "SELECT pg_terminate_backend(1)", "SELECT dblink_exec('db', 'DELETE FROM t')",
		"SELECT pg_stop_making_pinned_objects()",
	}},
	{"acting functions: unknown, each function and prefix of the list by name", engine.EffectUnknown, []string{
		"SELECT xpath_table()", "SELECT connectby()", "SELECT heap_force_kill()", "SELECT heap_force_freeze()",
		"SELECT pg_truncate_visibility_map()", "SELECT pg_buffercache_evict()", "SELECT pg_prewarm()",
		"SELECT autoprewarm_start_worker()", "SELECT autoprewarm_dump_now()", "SELECT ts_rewrite()",
		"SELECT pg_stop_making_pinned_objects()", "SELECT schedule()", "SELECT schedule_in_database()", "SELECT alter_job()",
		"SELECT pg_background_launch()", "SELECT pg_cancel_backend()", "SELECT pg_terminate_backend()",
		"SELECT pg_reload_conf()", "SELECT pg_rotate_logfile()", "SELECT pg_log_backend_memory_contexts()",
		"SELECT pg_create_restore_point()", "SELECT pg_backup_start()", "SELECT pg_backup_stop()", "SELECT pg_switch_wal()",
		"SELECT pg_log_standby_snapshot()", "SELECT pg_promote()", "SELECT pg_wal_replay_pause()",
		"SELECT pg_wal_replay_resume()", "SELECT pg_create_physical_replication_slot()",
		"SELECT pg_create_logical_replication_slot()", "SELECT pg_drop_replication_slot()",
		"SELECT pg_copy_physical_replication_slot()", "SELECT pg_copy_logical_replication_slot()",
		"SELECT pg_replication_slot_advance()", "SELECT pg_logical_slot_get_changes()",
		"SELECT pg_logical_slot_get_binary_changes()", "SELECT pg_logical_emit_message()",
		"SELECT pg_sync_replication_slots()", "SELECT pg_replication_origin_create()", "SELECT pg_replication_origin_drop()",
		"SELECT pg_replication_origin_session_setup()", "SELECT pg_replication_origin_session_reset()",
		"SELECT pg_replication_origin_xact_setup()", "SELECT pg_replication_origin_xact_reset()",
		"SELECT pg_replication_origin_advance()", "SELECT brin_summarize_new_values()", "SELECT brin_summarize_range()",
		"SELECT brin_desummarize_range()", "SELECT gin_clean_pending_list()", "SELECT pg_import_system_collations()",
		"SELECT pg_stat_reset()", "SELECT pg_stat_reset_shared()", "SELECT pg_stat_reset_single_table_counters()",
		"SELECT pg_stat_reset_single_function_counters()", "SELECT pg_stat_reset_slru()",
		"SELECT pg_stat_reset_replication_slot()", "SELECT pg_stat_reset_subscription_stats()",
		"SELECT pg_stat_statements_reset()",
		"SELECT pg_restore_relation_stats('schemaname', 'public', 'relname', 't', 'reltuples', 0::real)",
		"SELECT pg_catalog.pg_clear_relation_stats('public', 't')",
		"SELECT pg_restore_attribute_stats('schemaname', 'public', 'relname', 't', 'attname', 'a', 'inherited', false)",
		"SELECT pg_clear_attribute_stats('public', 't', 'a', false)", "SELECT pg_stat_reset_backend_stats(1)",
		"SELECT lo_unlink()", "SELECT lo_put()", "SELECT lo_truncate()",
		"SELECT lo_truncate64()", "SELECT lowrite()", "SELECT lo_export()", "SELECT pg_file_write()",
		"SELECT pg_file_rename()", "SELECT pg_file_unlink()", "SELECT pg_file_sync()", "SELECT query_to_xml()",
		"SELECT query_to_xmlschema()", "SELECT query_to_xml_and_xmlschema()", "SELECT cursor_to_xml()", "SELECT ts_stat()",
		"SELECT * FROM dblink('db', 'SELECT 1') AS d(a int)", "SELECT dblink_connect('x')",
		"SELECT * FROM crosstab('SELECT a, b, c FROM t ORDER BY 1') AS c(a text, b text)",
		"SELECT * FROM crosstab3('SELECT 1')", "SELECT * FROM crosstab_hash('SELECT 1', 'SELECT 1') AS c(a text)",
		"SELECT * FROM connectby('t', 'id', 'parent', '1', 0) AS c(k int, p int, l int)", "SELECT \"Crosstab4\"('x')",
		"SELECT * FROM public.connectby('t', 'id', 'parent', '1', 0) AS c(k int, p int, l int)",
	}},
	{"H1 (third review): every function that runs a query given as text, read-only or not", engine.EffectUnknown, []string{
		"SELECT * FROM crosstab('SELECT lo_unlink(424242)::text, 1::text, 1::text') AS c(a text, b text)",
		"SELECT * FROM crosstab('SELECT 1', 'SELECT 1') AS c(a text, b text)", "SELECT * FROM crosstab2('SELECT 1')",
		"SELECT * FROM connectby('t', 'id', 'parent', 'sort', '1', 0, '~') AS c(k int, p int, l int, b text, s int)",
	}},
	{"L1 (third review): an EXPLAIN option that is not a plain word of the list", engine.EffectUnknown, []string{
		`EXPLAIN ("analyze") SELECT 1 INTO t`, `EXPLAIN (U&"analyze", costs off) CREATE TABLE t AS SELECT 1`,
		`EXPLAIN ("verbose") SELECT 1`, "EXPLAIN (FORMAT 'json') SELECT 1", "EXPLAIN (SERIALIZE) SELECT 1",
		"EXPLAIN (TIMING off) SELECT 1", "EXPLAIN (WAL) SELECT 1", "EXPLAIN (VERBOSE, WIDGET) SELECT 1", "EXPLAIN (VERBOSE",
		"EXPLAIN (COSTS off off) SELECT 1", "EXPLAIN () SELECT 1", "EXPLAIN (SELECT 1)", "EXPLAIN CREATE TABLE t AS SELECT 1",
		"EXPLAIN VERBOSE VERBOSE SELECT 1", "EXPLAIN (FORMAT JSON) INSERT INTO t VALUES (1)",
	}},
	{"a cursor whose query does more than read, or a cursor statement not read as one", engine.EffectUnknown, []string{
		"DECLARE c CURSOR FOR DELETE FROM t RETURNING *", "DECLARE c CURSOR FOR WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d",
		"DECLARE c CURSOR FOR SELECT lo_unlink(1)", "DECLARE c CURSOR FOR SELECT 1 INTO x", "DECLARE c CURSOR FOR EXECUTE p",
		"DECLARE c CURSOR FOR", "DECLARE c", "DECLARE 'c' CURSOR FOR SELECT 1", "DECLARE c WIDGET CURSOR FOR SELECT 1",
		"FETCH 'c'", "FETCH", "MOVE (1) IN c", "CLOSE c, d", "CLOSE", "CLOSE 'c'",
	}},
	{"a query in parentheses that changes data or makes a table", engine.EffectUnknown, []string{
		"(WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d)", "(SELECT 1 INTO x)", "((SELECT 1) UNION (SELECT 2 INTO x))",
		"(SELECT * FROM xpath_table('id', 'doc', 't', '/x', 'true; delete from u; select id, doc from t') AS x(id int, v text))",
		"(SELECT 1) UNION (SELECT dblink_exec('x', 'DELETE FROM t'))",
	}},
	{"functions of the engine's extensions that act (the lab's sweep of 4 December 2026)", engine.EffectUnknown, []string{
		"SELECT * FROM xpath_table('id','doc','t','/x','true; delete from u; select id, doc from t') AS x(id int, v text)",
		"SELECT * FROM public.xpath_table('id', 'doc', 't', '/x', 'true') AS x(id int, v text)",
		"SELECT heap_force_kill('u', ARRAY['(0,1)'::tid])", "SELECT heap_force_freeze('u', ARRAY['(0,1)'::tid])",
		"SELECT pg_truncate_visibility_map('u')", "SELECT pg_buffercache_evict(1)", "SELECT pg_prewarm('u')",
		"SELECT autoprewarm_start_worker()", "SELECT autoprewarm_dump_now()", "SELECT pg_stat_statements_reset()",
		"SELECT * FROM dblink('db', 'DELETE FROM t RETURNING 1') AS d(a int)",
	}},
	{"H5: MERGE that acts on the rows its condition does not match", engine.EffectDestructive, []string{
		"MERGE INTO t USING (SELECT 1 AS id WHERE false) s ON t.id = s.id WHEN NOT MATCHED BY SOURCE THEN DELETE",
		"MERGE INTO t USING u ON t.id = u.id WHEN MATCHED THEN UPDATE SET a = 1 WHEN NOT MATCHED BY SOURCE THEN UPDATE SET a = 0",
	}},
	{"a MERGE whose source changes data", engine.EffectUnknown, []string{
		"MERGE INTO t USING (WITH d AS (DELETE FROM u RETURNING *) SELECT * FROM d) s ON t.id = s.id WHEN MATCHED THEN DO NOTHING",
		"MERGE INTO t USING u",
	}},
	{"M1 and the other ALTER TABLE actions that rewrite or remove", engine.EffectDestructive, []string{
		"ALTER TABLE t ALTER COLUMN g SET EXPRESSION AS (0)", "ALTER TABLE t ALTER g SET EXPRESSION AS (a + 1)",
		"ALTER TABLE t ALTER COLUMN a TYPE int USING 0", "ALTER TABLE t ALTER COLUMN c SET DATA TYPE int",
		"ALTER TABLE t ADD c int, ALTER COLUMN d TYPE text", "ALTER TABLE t DROP COLUMN c", "ALTER TABLE t DROP CONSTRAINT k",
		"ALTER TABLE t ALTER COLUMN c DROP DEFAULT", "ALTER TABLE t ALTER COLUMN c DROP NOT NULL",
		"ALTER TABLE t ALTER COLUMN c DROP EXPRESSION", "ALTER TABLE t ALTER COLUMN c DROP IDENTITY",
		"ALTER TYPE c DROP ATTRIBUTE x CASCADE", "ALTER TYPE c ALTER ATTRIBUTE x SET DATA TYPE text CASCADE",
		"ALTER DOMAIN d DROP CONSTRAINT k",
	}},
	{"H3 (fifth review): every GRANT and REVOKE, rights on objects included", engine.EffectUnknown, []string{
		"GRANT SELECT ON t TO r", "GRANT SELECT (a, b), UPDATE (a) ON TABLE t TO r WITH GRANT OPTION",
		"GRANT ALL ON ALL TABLES IN SCHEMA s TO r", "GRANT USAGE ON SCHEMA s TO PUBLIC", "GRANT EXECUTE ON FUNCTION f(int) TO r",
		"GRANT CONNECT ON DATABASE d TO r", "REVOKE INSERT ON t FROM r CASCADE", "REVOKE GRANT OPTION FOR SELECT ON t FROM r",
		"GRANT SELECT ON pg_authid TO x", "GRANT EXECUTE ON FUNCTION pg_read_file(text) TO x",
		"GRANT SELECT ON pg_catalog.pg_statistic TO x",
	}},
	{"M1 (fifth review): CREATE SCHEMA with an element", engine.EffectUnknown, []string{
		"CREATE SCHEMA s GRANT ALTER SYSTEM ON PARAMETER work_mem TO x",
		"CREATE SCHEMA s CREATE TABLE t (a int) CREATE VIEW v AS SELECT a FROM t",
		"CREATE SCHEMA AUTHORIZATION r CREATE SEQUENCE q", "CREATE SCHEMA s AUTHORIZATION r GRANT SELECT ON t TO x",
		"CREATE SCHEMA s CREATE INDEX i ON t (a)", "CREATE SCHEMA s CREATE TRIGGER g AFTER INSERT ON t EXECUTE FUNCTION f()",
	}},
	{"M2 (fifth review): a function or procedure in a language that reaches outside, or loaded from a library", engine.EffectUnknown, []string{
		"CREATE FUNCTION f() RETURNS bytea AS '$libdir/pgcrypto', 'pg_random_bytes' LANGUAGE c",
		"CREATE FUNCTION f() RETURNS int AS 'x', 'y' LANGUAGE sql", "CREATE FUNCTION f() RETURNS int LANGUAGE C AS 'x'",
		`CREATE FUNCTION f() RETURNS int LANGUAGE "c" AS 'x'`, "CREATE FUNCTION f() RETURNS int LANGUAGE 'c' AS 'x'",
		"CREATE FUNCTION f() RETURNS int LANGUAGE internal AS 'int4pl'", "CREATE FUNCTION f() RETURNS int AS 'int4pl' LANGUAGE INTERNAL",
		"CREATE FUNCTION f() RETURNS int LANGUAGE plpython3u AS $$ import os $$", "CREATE PROCEDURE p() LANGUAGE plperlu AS $$ 1 $$",
		"CREATE FUNCTION f() RETURNS int LANGUAGE plsh AS $$ rm x $$", "CREATE FUNCTION f() RETURNS int AS $$ SELECT 1 $$",
		"CREATE OR REPLACE FUNCTION f() RETURNS int LANGUAGE sql AS $$ SELECT 1 $$ LANGUAGE c",
		`CREATE FUNCTION f() RETURNS int LANGUAGE U&"c" AS 'x'`, "CREATE FUNCTION f() RETURNS int LANGUAGE E'sql' AS 'x'",
		"CREATE FUNCTION f() RETURNS int LANGUAGE",
	}},
	{"types, casts, databases and index methods made of code or of a copy", engine.EffectUnknown, []string{
		"CREATE TYPE b (INPUT = b_in, OUTPUT = b_out)", "CREATE CAST (int AS d) WITH FUNCTION f(int)",
		"CREATE CAST (int AS d) WITH FUNCTION f(int) AS IMPLICIT", "CREATE DATABASE d TEMPLATE other",
		"CREATE DATABASE d WITH OWNER r", "CREATE DATABASE d STRATEGY file_copy", "CREATE DATABASE d TABLESPACE x",
		"CREATE OPERATOR CLASS c FOR TYPE int USING btree AS OPERATOR 1 <", "CREATE OPERATOR FAMILY f USING btree",
		"ALTER OPERATOR FAMILY f USING btree DROP OPERATOR 1 (int, int)",
		"ALTER OPERATOR FAMILY f USING btree ADD FUNCTION 1 f(int, int)", "ALTER OPERATOR CLASS c USING btree RENAME TO d",
	}},
	{"M3 and L1 (fifth review): a change that names an object of the catalogues", engine.EffectUnknown, []string{
		"CREATE VIEW v AS SELECT * FROM pg_authid", "CREATE VIEW v AS SELECT * FROM pg_catalog.pg_authid",
		"ALTER TABLE pg_catalog.pg_class RENAME TO x", "ALTER TABLE pg_class ADD COLUMN x int", "COMMENT ON TABLE pg_class IS 'x'",
		"CREATE TABLE t AS SELECT * FROM pg_shadow", "INSERT INTO t SELECT rolpassword FROM pg_authid",
		"UPDATE t SET a = (SELECT 1 FROM pg_catalog.pg_database) WHERE id = 1", "CREATE INDEX i ON pg_toast.pg_toast_1 (chunk_id)",
		"ALTER FUNCTION pg_read_file(text) OWNER TO x", "ALTER FUNCTION pg_catalog.pg_read_file(text) OWNER TO x",
		"COMMENT ON FUNCTION pg_read_file(text) IS 'x'", "CREATE RULE r AS ON INSERT TO t DO ALSO UPDATE pg_authid SET rolsuper = true",
		"REINDEX TABLE pg_class", "VACUUM pg_catalog.pg_class", "CREATE VIEW v AS SELECT * FROM information_schema.tables",
		"DELETE FROM t WHERE a IN (SELECT oid FROM pg_class)", "INSERT INTO pg_authid (rolname) VALUES ('x')",
		"INSERT INTO pg_catalog.pg_authid (rolname) VALUES ('x')", "CREATE TABLE t (a int REFERENCES pg_class (oid))",
		"UPDATE ONLY pg_authid SET rolsuper = true WHERE true",
	}},
	{"ALTER forms that put data at risk or reach beyond the table", engine.EffectUnknown, []string{
		"ALTER TABLE t SET UNLOGGED", "ALTER SEQUENCE s SET UNLOGGED", "ALTER TABLE ALL IN TABLESPACE a SET TABLESPACE b",
		"ALTER INDEX ALL IN TABLESPACE a SET TABLESPACE b", "ALTER VIEW ALL IN TABLESPACE a SET TABLESPACE b",
		"ALTER INDEX ALL RENAME TO x", "ALTER MATERIALIZED VIEW ALL RENAME TO x", "ALTER TABLE ALL RENAME TO x",
		"ALTER MATERIALIZED VIEW ALL IN TABLESPACE a OWNED BY r SET TABLESPACE b",
		"ALTER TABLE t OPTIONS (ADD x 'y')", "ALTER TABLE t ALTER COLUMN c OPTIONS (x 'y')", "ALTER TABLE t FROBNICATE",
		"ALTER TABLE t ADD c int, FROBNICATE",
	}},
	{"L4: accounts, other servers, the server's settings and files", engine.EffectUnknown, []string{
		"ALTER ROLE r PASSWORD 'x'", "ALTER ROLE r NOLOGIN", "ALTER USER u WITH PASSWORD 'x'", "ALTER ROLE r SET work_mem = '1MB'",
		"ALTER ROLE r RENAME TO q", "ALTER GROUP g ADD USER u", "CREATE ROLE r LOGIN PASSWORD 'x'", "CREATE USER u",
		"CREATE SUBSCRIPTION s CONNECTION 'host=elsewhere' PUBLICATION p", "ALTER SUBSCRIPTION s ENABLE",
		"CREATE SERVER s FOREIGN DATA WRAPPER w", "CREATE USER MAPPING FOR r SERVER s", "CREATE FOREIGN TABLE f (a int) SERVER s",
		"IMPORT FOREIGN SCHEMA s FROM SERVER v INTO l", "CREATE PUBLICATION p FOR ALL TABLES", "CREATE TABLESPACE x LOCATION '/tmp'",
		"CREATE EXTENSION dblink", "ALTER SYSTEM SET work_mem = '1MB'", "ALTER DATABASE d SET standard_conforming_strings = off",
		"ALTER DATABASE d ALLOW_CONNECTIONS false", "ALTER DATABASE d CONNECTION LIMIT 0", "ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO r",
		"GRANT r TO u", "GRANT r TO u WITH ADMIN OPTION", "REVOKE r FROM u", "GRANT SET ON PARAMETER work_mem TO r",
		"GRANT ALTER SYSTEM ON PARAMETER work_mem TO r", "CREATE EVENT TRIGGER e ON ddl_command_start EXECUTE FUNCTION f()",
		"REASSIGN OWNED BY r TO q",
	}},
	{"statements that run other statements, files or locks", engine.EffectUnknown, []string{
		"DO $$ BEGIN DELETE FROM t; END $$", "CALL p()", "EXECUTE p", "PREPARE p AS SELECT 1", "COPY t FROM '/tmp/x'",
		"COPY (SELECT 1) TO '/tmp/x'", "LOCK TABLE t", "NOTIFY c",
		"CHECKPOINT", "LOAD 'x'", "SECURITY LABEL ON TABLE t IS 'x'", "COMMIT PREPARED 'x'", "ROLLBACK PREPARED 'x'",
		"PREPARE TRANSACTION 'x'", "DISCARD ALL", "DISCARD TEMP", "START x",
	}},
	{"words this file does not know where they decide", engine.EffectUnknown, []string{
		"CREATE WIDGET w", "COMMENT ON WIDGET w IS 'x'", "COMMENT ON TABLE t", "GRANT SELECT ON 'x' TO r", "REFRESH x",
		"ALTER WIDGET w", "SHOW", "SET", "(DELETE FROM t)", "(EXPLAIN SELECT 1)", "((CREATE TABLE x (a int)))",
	}},
	{"removal at large", engine.EffectDestructive, []string{
		"DROP TABLE t", "TRUNCATE t", "UPDATE t SET a = 1", "DELETE FROM t", "DELETE FROM t RETURNING 1 AS where",
		"DELETE FROM t RETURNING 1 AS where, 2",
		"REFRESH MATERIALIZED VIEW m WITH NO DATA",
	}},
	// The fourth review's C1 (sql.go, touching).
	{"C1 (fourth review): a word behind a number, which servers before 15 read as a word", engine.EffectUnknown, []string{
		"SELECT 1.5INTO t", "SELECT 7, 1.5INTO t", "SELECT .5INTO t", "SELECT 1e0INTO t", "SELECT 1.0INTO t",
		"UPDATE t SET a=1.5WHERE id=1", "DELETE FROM t WHERE a=1e0OR true", "SELECT 1.5abc, .5def, 1e5jkl", "SELECT 1abc",
		"SELECT 0x1Fmno", "SELECT 0x", "SELECT 0o8", "SELECT 0b2", "SELECT 1__0", "SELECT 1_", "SELECT 1'x'", "SELECT 1\"x\"",
		"SELECT 1$$x$$", "SELECT 1..2", "SELECT 1.5.6", "SELECT 1e+zq", "SELECT 1.ezq", "SELECT 1e", "SELECT t.1e1x FROM t",
		"SELECT 1é", "SELECT $1abc", "SELECT $1.5", "SELECT $1'x'",
	}},
	{"C1 (fourth review): strings, quoted names and words touching", engine.EffectUnknown, []string{
		"SELECT 'a'zq", "SELECT 'a'INTO t", "SELECT 'a'1", "SELECT \"a\"zq FROM t", "SELECT 'a'\"b\"", "SELECT $$a$$b",
		"SELECT $$a$$$$b$$", "SELECT E'a'zq", "SELECT x'1F'zq", "SELECT B'01''1'", "SELECT date'2024-01-01'", "SELECT abc\"def\"",
		"SELECT U&'a'zq", "SELECT n\"a\"", "SELECT 1 FROM t WHERE a='x'AND b=1",
	}},
	{"L6 (fourth review): a change of rows in the catalogues", engine.EffectUnknown, []string{
		"INSERT INTO pg_catalog.pg_authid VALUES (1)", "UPDATE pg_authid SET rolsuper = true WHERE rolname = 'u'",
		"DELETE FROM pg_largeobject WHERE loid = 1", "UPDATE information_schema.sql_features SET comments = 'x' WHERE true",
		"INSERT INTO \"pg_class\" VALUES (1)", "MERGE INTO pg_catalog.pg_class c USING t ON true WHEN MATCHED THEN DO NOTHING",
		"DELETE FROM PG_CATALOG.x WHERE a = 1", "INSERT INTO U&\"\\0070g_authid\" VALUES (1)", "INSERT INTO t SELECT * FROM pg_authid",
		"MERGE INTO t USING pg_class c ON t.id = c.oid WHEN MATCHED THEN DELETE",
	}},
	{"L7 (fourth review): settings that change what later statements do", engine.EffectUnknown, []string{
		"SET session_replication_role = replica", "SET session_replication_role TO replica",
		"SET SESSION session_replication_role = replica", "SET LOCAL session_replication_role = replica",
		"RESET session_replication_role", "SET zero_damaged_pages = on", "SET allow_system_table_mods = on",
		"SET ignore_checksum_failure = on", "SET ignore_system_indexes = on", "SET \"session_replication_role\" = replica",
		"set Session_Replication_Role = replica",
		"SELECT set_config('session_replication_role', 'replica', false)", "SELECT set_config('Session_Replication_Role', 'replica', true)",
		"SELECT set_config('session_' || 'replication_role', 'replica', false)", "SELECT set_config(name, 'x', false) FROM t",
		"SELECT set_config(E'zero_damaged_pages', 'on', false)", "SELECT set_config('session_replication'\n'_role', 'replica', false)",
		"SELECT pg_catalog.set_config('allow_system_table_mods', 'on', false)",
		"SELECT \"set_config\"('ignore_system_indexes', 'on', false)", "SELECT set_config('ignore_checksum_failure'::text, 'on', false)",
		"SELECT set_config(",
	}},
	{"C1 (fifth review): a byte that is not on the list of what sql.go reads", engine.EffectUnknown, []string{
		"SELECT \\N", "SELECT 1 \\ 2", "SELECT {1}", "SELECT 1 }", "SELECT $ 1", "SELECT $a", "SELECT $", "SELECT $1a$ x $1a$",
		"SELECT $1a$x$1a$", "SELECT 1\x01", "SELECT\x7f1", "SELECT 1\x1b", "SELECT\x0e1", "UPDATE t SET a = 1 WHERE id = 1 \\",
	}},
	{"semicolons where nothing allows them", engine.EffectUnknown, []string{
		"SELECT (1; DELETE FROM t)", "CREATE VIEW v AS SELECT (1; 2)", "CREATE TABLE t (a int; b int)",
		"CREATE RULE r AS ON INSERT TO t DO ALSO NOTIFY c; NOTIFY d",
	}},
	{"L8 (fourth review): ALTER TEXT SEARCH CONFIGURATION that removes a mapping", engine.EffectDestructive, []string{
		"ALTER TEXT SEARCH CONFIGURATION c DROP MAPPING FOR word",
		"ALTER TEXT SEARCH CONFIGURATION c DROP MAPPING IF EXISTS FOR word, asciiword",
	}},
	{"the completeness audit (fifth review): kinds that reach accounts, other servers, the server's files, extensions or code of C", engine.EffectUnknown, []string{
		"ALTER EVENT TRIGGER e DISABLE", "ALTER DATABASE d REFRESH COLLATION VERSION", "ALTER DATABASE d SET TABLESPACE x",
		"ALTER EXTENSION e UPDATE TO '2.0'", "ALTER EXTENSION e ADD TABLE t", "ALTER FOREIGN DATA WRAPPER w OPTIONS (ADD x 'y')",
		"ALTER SERVER s OPTIONS (SET host 'h')", "ALTER EXTENSION e SET SCHEMA s", "ALTER LARGE OBJECT 1 OWNER TO r",
		"ALTER LANGUAGE l OWNER TO r", "ALTER TABLESPACE x OWNER TO r", "ALTER PUBLICATION p OWNER TO r",
		"ALTER SUBSCRIPTION s OWNER TO r", "ALTER EVENT TRIGGER e OWNER TO r", "ALTER FOREIGN DATA WRAPPER w OWNER TO r",
		"ALTER SERVER s OWNER TO r", "ALTER OPERATOR CLASS c USING btree OWNER TO r", "ALTER TYPE b SET (SEND = b_send)",
		"ALTER FOREIGN TABLE f ADD COLUMN c int", "ALTER TABLESPACE x SET (seq_page_cost = 1)", "ALTER PUBLICATION p ADD TABLE t",
		"ALTER USER MAPPING FOR r SERVER s OPTIONS (SET password 'x')", "COPY t FROM STDIN", "COPY t TO STDOUT",
		"COPY t FROM PROGRAM 'cat /etc/passwd'", "COPY t TO PROGRAM 'sh'",
		"CREATE ACCESS METHOD a TYPE TABLE HANDLER heap_tableam_handler", "CREATE ASSERTION a CHECK (true)",
		"CREATE FOREIGN DATA WRAPPER w HANDLER h", "CREATE GROUP g", "CREATE LANGUAGE plperlu", "CREATE TRUSTED LANGUAGE l HANDLER h",
		"CREATE TRANSFORM FOR int LANGUAGE plpgsql (FROM SQL WITH FUNCTION f(internal), TO SQL WITH FUNCTION g(int))",
		"CREATE TEXT SEARCH PARSER p (START = s, GETTOKEN = g, END = e, LEXTYPES = l)", "CREATE TEXT SEARCH TEMPLATE t (LEXIZE = l)",
	}},
	{"the completeness audit (fifth review): DROP of every kind of object", engine.EffectDestructive, []string{
		"DROP CAST (int AS d)", "DROP OPERATOR CLASS c USING btree", "DROP OPERATOR FAMILY f USING btree", "DROP OWNED BY r",
		"DROP ACCESS METHOD a", "DROP COLLATION c", "DROP CONVERSION c", "DROP DOMAIN d", "DROP EVENT TRIGGER e", "DROP EXTENSION e",
		"DROP FOREIGN DATA WRAPPER w", "DROP FOREIGN TABLE f", "DROP INDEX CONCURRENTLY i", "DROP LANGUAGE l",
		"DROP MATERIALIZED VIEW m", "DROP POLICY p ON t", "DROP PUBLICATION p", "DROP RULE r ON t", "DROP SCHEMA s CASCADE",
		"DROP SEQUENCE s", "DROP SERVER s", "DROP STATISTICS s", "DROP TEXT SEARCH CONFIGURATION c", "DROP TRIGGER g ON t",
		"DROP TYPE c", "DROP VIEW v", "DROP SUBSCRIPTION s", "DROP TABLESPACE x", "DROP TRANSFORM FOR int LANGUAGE plpgsql",
		"DROP ROLE r", "DROP USER u", "DROP USER MAPPING FOR r SERVER s", "DROP DATABASE d", "DROP AGGREGATE a(int)",
		"DROP FUNCTION f(int)", "DROP PROCEDURE p()", "DROP ROUTINE r()", "DROP OPERATOR === (int, int)",
	}},
}

func TestRecognisedForms(t *testing.T) {
	for _, f := range recognised {
		if f.class == engine.EffectUnknown || f.class == engine.EffectDestructive {
			t.Fatalf("%s: a recognised form must not ask", f.form)
		}
		for _, text := range f.examples {
			if got := effectOf(t, text); got != f.class {
				t.Errorf("%s: %q is %s, want %s", f.form, text, effectNames[got], effectNames[f.class])
			}
		}
	}
}

func TestFormsThatAsk(t *testing.T) {
	for _, f := range asking {
		if f.class != engine.EffectUnknown && f.class != engine.EffectDestructive {
			t.Fatalf("%s: a form that asks must be unknown or destructive", f.form)
		}
		for _, text := range f.examples {
			if got := effectOf(t, text); got != f.class {
				t.Errorf("%s: %q is %s, want %s", f.form, text, effectNames[got], effectNames[f.class])
			}
		}
	}
}

// effectOf splits a text that holds one statement, under the default reading.
func effectOf(t *testing.T, text string) engine.Effect {
	t.Helper()
	st := split(text, reading{})
	if len(st) != 1 {
		return engine.EffectUnknown
	}
	return st[0].Effect
}

// TestActingList holds the acting list (sql.go) and the specification tables to
// each other: every name and prefix of the list is called in an example of a
// form named "acting functions" of its class, and every example of such a form
// calls exactly one function of the list, with the form's class. Removing an
// entry from the list, changing its class, or adding an example the list does
// not cover, fails here.
func TestActingList(t *testing.T) {
	called := map[string]engine.Effect{}
	for _, f := range append(append([]form{}, recognised...), asking...) {
		if !strings.HasPrefix(f.form, "acting functions") {
			continue
		}
		for _, text := range f.examples {
			tokens := lex(text, false)
			var names []string
			for i := 0; i+1 < len(tokens); i++ {
				if !isOther(tokens[i+1], "(") {
					continue
				}
				e, ok := actingCall(tokens[i])
				if !ok {
					continue
				}
				name := strings.ToLower(strings.Trim(tokens[i].word, `"`))
				names = append(names, name)
				if e != f.class {
					t.Errorf("%s: %q calls %s, which the list has as %s", f.form, text, name, effectNames[e])
				}
				called[name] = f.class
			}
			if len(names) != 1 {
				t.Errorf("%s: %q calls %v of the list; an example here calls one", f.form, text, names)
			}
		}
	}
	for name, class := range acting {
		if c, ok := called[name]; !ok || c != class {
			t.Errorf("the acting list's %s (%s) is called in no example of its class", name, effectNames[class])
		}
	}
	for _, prefix := range actingPrefixes {
		n := 0
		for name, c := range called {
			if strings.HasPrefix(name, prefix) && c == engine.EffectUnknown {
				if _, listed := acting[name]; !listed {
					n++
				}
			}
		}
		if n == 0 {
			t.Errorf("the acting prefix %s is called in no example that asks", prefix)
		}
	}
}
