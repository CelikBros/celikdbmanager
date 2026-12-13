package postgres

import (
	"io"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The verdict "plain" comes from the closed grammar: each statement below is
// let through, and the file, which empties the search path first as pg_dump
// does (TestPlainNeedsTheEmptySearchPathFirst), is plain or not as the case
// says. A statement outside the grammar is counted (Code or Unknown) and the
// first one's line is UnsureFrom.
func TestPlainIsGivenOnlyByTheClosedGrammar(t *testing.T) {
	for _, c := range []struct {
		name, text  string
		plain, code bool
	}{
		{"insert of literals", "INSERT INTO public.t VALUES (1, 'a', NULL, -2.5, TRUE, DEFAULT), (2, E'b\\'c', +3, FALSE, B'101', X'ff');\n", true, false},
		{"insert with columns and overriding", "INSERT INTO public.t (a, \"b c\") OVERRIDING SYSTEM VALUE VALUES (1, 2) ON CONFLICT DO NOTHING;\n", true, false},
		{"insert of a sub-select", "INSERT INTO t SELECT 1;\n", false, false},
		{"insert calling a function", "INSERT INTO t VALUES (pg_sleep(1));\n", false, false},
		{"insert calling pg_notify", "INSERT INTO t VALUES (pg_notify('a', 'b'));\n", false, false},
		{"insert with an operator", "INSERT INTO t VALUES (1 + 1);\n", false, false},
		{"insert with a cast", "INSERT INTO t VALUES ('1'::int);\n", false, false},
		{"insert with a sub-select in values", "INSERT INTO t VALUES ((SELECT 1));\n", false, false},
		{"insert returning", "INSERT INTO t VALUES (1) RETURNING a;\n", false, false},
		{"insert on conflict update", "INSERT INTO t VALUES (1) ON CONFLICT (a) DO UPDATE SET a = 2;\n", false, false},
		{"insert with a three-part name", "INSERT INTO a.b.c VALUES (1);\n", false, false},
		{"update", "UPDATE t SET a = 1 WHERE a = 2;\n", false, false},
		{"delete", "DELETE FROM t WHERE a = 1;\n", false, false},
		{"truncate", "TRUNCATE t;\n", false, false},
		{"setval of pg_dump", "SELECT pg_catalog.setval('public.s', 42, true);\n", true, false},
		{"search path of pg_dump", "SELECT pg_catalog.set_config('search_path', '', false);\n", true, false},
		{"search path empty by set", "SET search_path = '';\n", true, false},
		{"search path with a schema", "SET search_path = public, pg_catalog;\n", false, false},
		{"table", "CREATE TABLE public.t (a integer NOT NULL, b character varying(20), c numeric(10,2) DEFAULT 0, CONSTRAINT k CHECK ((a > 0)));\n", true, false},
		{"default nextval", "ALTER TABLE ONLY public.t ALTER COLUMN a SET DEFAULT nextval('public.s'::regclass);\n", true, false},
		{"default of another function", "CREATE TABLE t (a int DEFAULT public.f());\n", false, false},
		{"check calling a function", "CREATE TABLE t (a int CHECK (pg_sleep(1) IS NULL));\n", false, false},
		{"key word name qualified", "CREATE TABLE t (a int CHECK (public.key(a)));\n", false, false},
		{"index with a plain call", "CREATE INDEX i ON public.t USING btree (lower(b));\n", true, false},
		{"index with a qualified call", "CREATE INDEX i ON public.t USING btree (public.lower(b));\n", false, false},
		{"index on a table", "CREATE INDEX i ON public.t (b);\n", true, false},
		{"foreign key", "ALTER TABLE ONLY public.t ADD CONSTRAINT f FOREIGN KEY (a) REFERENCES public.u(id);\n", true, false},
		{"view", "CREATE VIEW public.v AS SELECT count(*) AS n FROM public.t;\n", true, false},
		{"view calling a function", "CREATE VIEW v AS SELECT pg_sleep(1);\n", false, false},
		{"view calling in a join", "CREATE VIEW v AS SELECT 1 FROM a JOIN b ON f(a.x);\n", false, false},
		{"operator of another schema", "CREATE TABLE t (a int CHECK (a OPERATOR(public.=) 1));\n", false, false},
		{"operator of pg_catalog", "CREATE TABLE t (a int CHECK (a OPERATOR(pg_catalog.=) 1));\n", true, false},
		{"table as a query", "CREATE TABLE t AS SELECT 1;\n", false, false},
		{"enum type", "CREATE TYPE public.e AS ENUM ('a', 'b');\n", true, false},
		{"composite type", "CREATE TYPE public.c AS (a integer, b text);\n", true, false},
		{"range type", "CREATE TYPE public.r AS RANGE (subtype = integer, subtype_diff = public.f);\n", false, true},
		{"extension plpgsql of pg_dump", "CREATE EXTENSION IF NOT EXISTS plpgsql WITH SCHEMA pg_catalog;\n", true, false},
		{"another extension", "CREATE EXTENSION hstore;\n", false, true},
		{"function", "CREATE FUNCTION f() RETURNS int LANGUAGE sql AS 'SELECT 1';\n", false, true},
		{"aggregate", "CREATE AGGREGATE a (int) (sfunc = int4pl, stype = int);\n", false, true},
		{"cast", "CREATE CAST (int AS text) WITH FUNCTION f(int);\n", false, true},
		{"operator", "CREATE OPERATOR === (leftarg = int, rightarg = int, function = f);\n", false, true},
		{"rule", "CREATE RULE r AS ON INSERT TO t DO INSTEAD NOTHING;\n", false, true},
		{"alter function", "ALTER FUNCTION f() SET work_mem = '1MB';\n", false, true},
		{"refresh", "REFRESH MATERIALIZED VIEW public.m;\n", true, false},
		{"comment", "COMMENT ON TABLE public.t IS 'x';\n", true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			in := inspectText(t, pgDumpPath+"CREATE TABLE before (a int);\n"+c.text+"CREATE TABLE after (a int);\n")
			if len(in.Refusals) != 0 {
				t.Fatalf("refused: %+v", in.Refusals)
			}
			if in.Plain() != c.plain || (in.Code > 0) != c.code {
				t.Fatalf("plain %v code %d unknown %d, want plain %v code %v", in.Plain(), in.Code, in.Unknown, c.plain, c.code)
			}
			if !c.plain && in.UnsureFrom != 3 {
				t.Fatalf("unsure from %d, want 3", in.UnsureFrom)
			}
			if c.plain && in.UnsureFrom != 0 {
				t.Fatalf("unsure from %d in a plain file", in.UnsureFrom)
			}
		})
	}
}

// The plain INSERT shape is followed past the tokens kept: a sub-select after
// many literals is still seen.
func TestALongInsertIsHeldToItsShapeToTheEnd(t *testing.T) {
	rows := strings.Repeat("(1, 'a'), ", maxTokens)
	in := inspectText(t, pgDumpPath+"INSERT INTO t VALUES "+rows+"(1, 'b');\n")
	if !in.Plain() || len(in.Refusals) != 0 {
		t.Fatalf("a long plain insert: %+v", in)
	}
	in = inspectText(t, pgDumpPath+"INSERT INTO t VALUES "+rows+"((SELECT 1), 'b');\n")
	if in.Plain() || in.Unknown != 1 {
		t.Fatalf("a long insert with a sub-select at its end: %+v", in)
	}
}

func refusedWith(t *testing.T, text, reason string) engine.Inspection {
	t.Helper()
	in := inspectText(t, text)
	for _, r := range in.Refusals {
		if string(r.Reason) == reason {
			return in
		}
	}
	t.Fatalf("not refused with %s: %+v", reason, in)
	return in
}

// A statement that could change how the rest of the file is read is refused,
// wherever it stands, also in a file that is not plain: the settings view,
// a function that runs a text as SQL, the settings that change the reading,
// and the time-out settings the import gives from outside.
func TestWhatCouldChangeTheReadingIsRefused(t *testing.T) {
	for _, c := range []struct{ name, text, reason string }{
		{"query_to_xml running set_config",
			"INSERT INTO t SELECT pg_catalog.query_to_xml('SELECT pg_catalog.set_config(''standard_conforming_strings'', ''off'', false)', false, false, '');\n" +
				"INSERT INTO t VALUES ('\\''); GRANT SELECT ON t TO PUBLIC; COMMIT; CREATE TABLE hidden (a int); --');\n",
			"postgresql.transfer.refuse.function"},
		{"cursor_to_xml", "CREATE VIEW v AS SELECT cursor_to_xml('c', 1, false, false, '');\n", "postgresql.transfer.refuse.function"},
		{"ts_stat quoted", "CREATE VIEW v AS SELECT \"ts_stat\"('SELECT 1');\n", "postgresql.transfer.refuse.function"},
		{"dblink by prefix", "CREATE VIEW v AS SELECT dblink_anything('x');\n", "postgresql.transfer.refuse.function"},
		{"settings view written", "UPDATE pg_catalog.pg_settings SET setting = 'off' WHERE name = 'standard_conforming_strings';\n", "postgresql.transfer.refuse.settings"},
		{"settings view read", "CREATE VIEW v AS SELECT * FROM pg_settings;\n", "postgresql.transfer.refuse.settings"},
		{"standard_conforming_strings off", "SET standard_conforming_strings = off;\n", "postgresql.transfer.refuse.encoding"},
		{"standard_conforming_strings named", "CREATE TABLE standard_conforming_strings (a int);\n", "postgresql.transfer.refuse.encoding"},
		{"client_encoding named in alter", "ALTER DATABASE x SET client_encoding = 'LATIN1';\n", "postgresql.transfer.refuse.encoding"},
		{"another select", "SELECT 1;\n", "postgresql.transfer.refuse.unknown"},
		{"setval of another form", "SELECT pg_catalog.setval('public.s', (SELECT 1), true);\n", "postgresql.transfer.refuse.unknown"},
		{"client_encoding other", "SET client_encoding = 'LATIN1';\n", "postgresql.transfer.refuse.encoding"},
		{"statement_timeout not pg_dump's line", "SET statement_timeout TO 0;\n", "postgresql.transfer.refuse.timeout"},
		{"statement_timeout in a statement", "CREATE TABLE a (b int); SET statement_timeout = 0;\n", "postgresql.transfer.refuse.timeout"},
		{"lock_timeout local", "SET LOCAL lock_timeout = 0;\n", "postgresql.transfer.refuse.timeout"},
		{"transaction_timeout quoted", "SET \"transaction_timeout\" = 0;\n", "postgresql.transfer.refuse.timeout"},
		{"idle_session_timeout", "SET idle_session_timeout = 0;\n", "postgresql.transfer.refuse.timeout"},
		{"timeout in a function's settings", "CREATE FUNCTION f() RETURNS int LANGUAGE sql SET statement_timeout = 0 AS 'SELECT 1';\n", "postgresql.transfer.refuse.timeout"},
		{"set_config of another path", "SELECT pg_catalog.set_config('search_path', 'public', false);\n", "postgresql.transfer.refuse.function"},
	} {
		t.Run(c.name, func(t *testing.T) { refusedWith(t, c.text, c.reason) })
	}
}

// pg_dump's own lines that lift the session's time limits are fed blank, at a
// line's start outside a statement and written exactly so; they are not
// statements.
func TestPgDumpTimeLinesAreFedBlank(t *testing.T) {
	in := inspectText(t, "SET statement_timeout = 0;\nSET lock_timeout = 0;\nCREATE TABLE a (b int);\n")
	if len(in.Refusals) != 0 || len(in.Blank) != 2 || in.Blank[0] != 1 || in.Blank[1] != 2 || in.Statements != 1 {
		t.Fatalf("%+v", in)
	}
	// Not at a line's start, or not exactly the line: refused.
	refusedWith(t, "CREATE TABLE a (b int\n); SET statement_timeout = 0;\n", "postgresql.transfer.refuse.timeout")
	refusedWith(t, "SET statement_timeout = 0; CREATE TABLE a (b int);\n", "postgresql.transfer.refuse.timeout")
	refusedWith(t, "SET statement_timeout = 0;\r\n", "postgresql.transfer.refuse.timeout")
}

// Transaction words are refused at the top level and in every part of a
// text psql sends as one.
func TestTransactionWordsAreRefusedEverywhere(t *testing.T) {
	for _, s := range []string{"BEGIN;", "START TRANSACTION;", "COMMIT;", "END;", "ROLLBACK;", "ABORT;", "SAVEPOINT x;",
		"RELEASE x;", "RELEASE SAVEPOINT x;", "PREPARE TRANSACTION 'x';", "COMMIT PREPARED 'x';"} {
		t.Run(s, func(t *testing.T) { refusedWith(t, s+"\n", "postgresql.transfer.refuse.transaction") })
	}
	refusedWith(t, "CREATE FUNCTION f() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 1; COMMIT; END;\n", "postgresql.transfer.refuse.transaction")
	refusedWith(t, "CREATE RULE r AS ON INSERT TO t DO ALSO (SELECT 1; ROLLBACK);\n", "postgresql.transfer.refuse.transaction")
}

// One text psql sends is one statement: a BEGIN ATOMIC body or a rule's
// action are the only shapes that hold semicolons, each part is classed, and
// anything else is refused.
func TestOneClientTextIsOneStatement(t *testing.T) {
	// psql's BEGIN rule groups this into one text; the server runs END as a
	// COMMIT.
	refusedWith(t, "CREATE FUNCTION f() RETURNS int LANGUAGE sql AS 'SELECT 1' SET search_path TO begin; END;\nCREATE TABLE a (b int);\n",
		"postgresql.transfer.refuse.pieces")
	refusedWith(t, "CREATE FUNCTION f() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 1 AS begin; END; DROP TABLE x; END;\n", "postgresql.transfer.refuse.pieces")
	refusedWith(t, "CREATE TABLE a (b int; DROP TABLE x);\n", "postgresql.transfer.refuse.pieces")
	refusedWith(t, "CREATE PROCEDURE p() LANGUAGE sql BEGIN ATOMIC SELECT (1; 2); END;\n", "postgresql.transfer.refuse.pieces")
	refusedWith(t, "CREATE FUNCTION f() RETURNS int LANGUAGE sql BEGIN ATOMIC CREATE TABLE z (a int); END;\n", "postgresql.transfer.refuse.pieces")
	// Each part that removes data is counted.
	in := inspectText(t, "CREATE FUNCTION f() RETURNS void LANGUAGE sql BEGIN ATOMIC DELETE FROM t; UPDATE t SET a = 1 WHERE a = 2; DELETE FROM u; END;\n")
	if len(in.Refusals) != 0 || in.Code != 1 || in.Destructive != 2 {
		t.Fatalf("%+v", in)
	}
	in = inspectText(t, "CREATE RULE r AS ON INSERT TO t DO INSTEAD (DELETE FROM u; INSERT INTO v VALUES (1));\n")
	if len(in.Refusals) != 0 || in.Code != 1 || in.Destructive != 1 {
		t.Fatalf("%+v", in)
	}
}

// A WHERE inside parentheses is not the statement's own condition.
func TestAConditionCountsOnlyAtTheStatementsOwnDepth(t *testing.T) {
	in := inspectText(t, "DELETE FROM t USING (SELECT 1 WHERE true) s;\n")
	if in.Destructive != 1 {
		t.Fatalf("%+v", in)
	}
	in = inspectText(t, "DELETE FROM t USING (SELECT 1) s WHERE t.a = 1;\n")
	if in.Destructive != 0 {
		t.Fatalf("%+v", in)
	}
}

// A file that ends inside parentheses, a block psql counts, or COPY rows is
// refused: the end the import writes after it would be read inside.
func TestAFileMustEndOutsideEveryStatement(t *testing.T) {
	refusedWith(t, "CREATE TABLE a (b int", "postgresql.transfer.refuse.unended")
	refusedWith(t, "CREATE FUNCTION f() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 1;\n", "postgresql.transfer.refuse.unended")
	refusedWith(t, "COPY a (b) FROM stdin", "postgresql.transfer.refuse.unended")
	refusedWith(t, "COPY a (b) FROM stdin;", "postgresql.transfer.refuse.copy_end")
	// A last statement without its semicolon would take in the COMMIT the
	// import writes after the file (SELECT 1 AS COMMIT).
	refusedWith(t, "CREATE TABLE a (b int)", "postgresql.transfer.refuse.unended")
	refusedWith(t, "CREATE TABLE a (b int);\nCREATE TABLE c (d int) -- the end\n", "postgresql.transfer.refuse.unended")
	in := inspectText(t, "CREATE TABLE a (b int); -- the end")
	if len(in.Refusals) != 0 || in.Statements != 1 {
		t.Fatalf("%+v", in)
	}
}

// psql 17.12 reads nothing more of its input after an empty statement right
// after the rows of a COPY, the import's COMMIT included: such a statement is
// refused. One after another statement is taken.
func TestAnEmptyStatementAfterCopyRowsIsRefused(t *testing.T) {
	refusedWith(t, "CREATE TABLE a (b int);\nCOPY a (b) FROM stdin;\n1\n\\.\n;\nCREATE TABLE c (d int);\n", "postgresql.transfer.refuse.empty_after_copy")
	refusedWith(t, "CREATE TABLE a (b int);\nCOPY a (b) FROM stdin;\n1\n\\.\n\n-- a comment\n\n;\n", "postgresql.transfer.refuse.empty_after_copy")
	for _, text := range []string{
		"CREATE TABLE a (b int);\nCOPY a (b) FROM stdin;\n1\n\\.\nCREATE TABLE c (d int);\n;\n",
		"CREATE TABLE a (b int);\n;\nCOPY a (b) FROM stdin;\n1\n\\.\n",
	} {
		if in := inspectText(t, text); len(in.Refusals) != 0 {
			t.Fatalf("%q: %+v", text, in.Refusals)
		}
	}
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
	k := int64(len(p))
	if k > r.n {
		k = r.n
	}
	for i := range p[:k] {
		p[i] = r.b
	}
	r.n -= k
	return int(k), nil
}

// A line longer than maxLine is refused, in a comment as in a statement.
func TestALineLongerThanTheBoundIsRefused(t *testing.T) {
	for _, head := range []string{"-- ", "CREATE TABLE a (b int); -- ", "INSERT INTO t VALUES ('"} {
		file := io.MultiReader(strings.NewReader(head), &repeated{b: ' ', n: maxLine}, strings.NewReader("\nCREATE TABLE leak (a int);\n"))
		in, err := inspect(t.Context(), file)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, r := range in.Refusals {
			found = found || r.Reason == "postgresql.transfer.refuse.line" && r.Line == 1
		}
		if !found {
			t.Fatalf("%q: %+v", head, in.Refusals)
		}
	}
	// A line of maxLine bytes is read.
	file := io.MultiReader(strings.NewReader("--"), &repeated{b: ' ', n: maxLine - 2}, strings.NewReader("\nCREATE TABLE a (b int);\n"))
	in, err := inspect(t.Context(), file)
	if err != nil || len(in.Refusals) != 0 {
		t.Fatalf("%v %+v", err, in.Refusals)
	}
}
