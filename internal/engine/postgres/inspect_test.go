package postgres

import (
	"context"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

func inspectText(t *testing.T, text string) engine.Inspection {
	t.Helper()
	in, err := inspect(context.Background(), strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	return in
}

// dumpSample is a file in the form pg_dump 17.12 writes (plain format, without
// owners and rights), with the forms an import must let through.
const dumpSample = `--
-- PostgreSQL database dump
--

\restrict 0123456789abcdefABCDEF0123456789abcdefABCDEF0123456789abcdefABCD

-- Dumped from database version 17.12 (Debian 17.12-1.pgdg13+1)
-- Dumped by pg_dump version 17.12 (Debian 17.12-1.pgdg13+1)

SET statement_timeout = 0;
SET lock_timeout = 0;
SET idle_in_transaction_session_timeout = 0;
SET transaction_timeout = 0;
SET client_encoding = 'UTF8';
SET standard_conforming_strings = on;
SELECT pg_catalog.set_config('search_path', '', false);
SET check_function_bodies = false;
SET xmloption = content;
SET client_min_messages = warning;
SET row_security = off;

CREATE SCHEMA "odd ""schema""";

CREATE FUNCTION public.touch() RETURNS trigger
    LANGUAGE plpgsql
    AS $_$
BEGIN
  NEW.note := 'it''s; \ fine $x$';
  RETURN NEW;
END;
$_$;

CREATE FUNCTION public.atomic_add(a integer, b integer) RETURNS integer
    LANGUAGE sql
    BEGIN ATOMIC
 SELECT (a + b);
END;

SET default_tablespace = '';

SET default_table_access_method = heap;

CREATE TABLE public.t (
    id integer NOT NULL,
    note text DEFAULT E'a\'b;c'::text,
    arr integer[]
);

CREATE SEQUENCE public.t_id_seq
    AS integer
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.t_id_seq OWNED BY public.t.id;

CREATE VIEW public.v AS
 SELECT id, (arr)[1:2] AS s
   FROM public.t;

COMMENT ON TABLE public.t IS 'a table; with a semicolon';

COPY public.t (id, note, arr) FROM stdin;
1	semi;colon \\ and \N	{1,2}
2	'quote	\N
\.

SELECT pg_catalog.setval('public.t_id_seq', 2, true);

ALTER TABLE ONLY public.t
    ADD CONSTRAINT t_pkey PRIMARY KEY (id);

CREATE INDEX t_note ON public.t USING btree (note);

CREATE TRIGGER t_touch BEFORE INSERT ON public.t FOR EACH ROW EXECUTE FUNCTION public.touch();

--
-- PostgreSQL database dump complete
--

\unrestrict 0123456789abcdefABCDEF0123456789abcdefABCDEF0123456789abcdefABCD

`

func TestADumpPassesTheInspection(t *testing.T) {
	in := inspectText(t, dumpSample)
	if len(in.Refusals) != 0 {
		t.Fatalf("refusals: %+v", in.Refusals)
	}
	lineOf := func(s string) int64 { return int64(strings.Count(dumpSample[:strings.Index(dumpSample, s)], "\n") + 1) }
	// The two restrict lines, and the four lines that lift the session's
	// time limits, which the import gives from outside.
	want := []int64{5, 10, 11, 12, 13, lineOf(`\unrestrict`)}
	if len(in.Blank) != len(want) {
		t.Fatalf("blank lines %v, want %v", in.Blank, want)
	}
	for i := range want {
		if in.Blank[i] != want[i] {
			t.Fatalf("blank lines %v, want %v", in.Blank, want)
		}
	}
	if in.Rows != 2 {
		t.Fatalf("rows %d", in.Rows)
	}
	if in.Statements != 22 {
		t.Fatalf("statements %d: %+v", in.Statements, in.Kinds)
	}
	kinds := map[string]int64{}
	for _, k := range in.Kinds {
		kinds[k.Words] = k.Count
	}
	if kinds["SET"] != 8 || kinds["CREATE FUNCTION"] != 2 || kinds["COPY"] != 1 || kinds["SELECT"] != 2 {
		t.Fatalf("kinds %+v", in.Kinds)
	}
	// Two functions and a trigger are code; the rest is plain.
	if in.Code != 3 || in.Unknown != 0 || in.UnsureFrom != lineOf("CREATE FUNCTION public.touch") {
		t.Fatalf("code %d, unknown %d, from %d", in.Code, in.Unknown, in.UnsureFrom)
	}
}

// The dump without its code is plain: every statement is in the closed
// grammar.
func TestADumpWithoutCodeIsPlain(t *testing.T) {
	text := dumpSample
	for _, cut := range []string{"CREATE FUNCTION public.touch", "CREATE FUNCTION public.atomic_add", "CREATE TRIGGER"} {
		a := strings.Index(text, cut)
		b := a + strings.Index(text[a:], "\n\n")
		text = text[:a] + text[b:]
	}
	in := inspectText(t, text)
	if len(in.Refusals) != 0 || !in.Plain() || in.UnsureFrom != 0 {
		t.Fatalf("%+v", in)
	}
}

// Each hostile file is refused, on the line its statement starts, with its
// rule. The file's first line is line 1.
func TestHostileFilesAreRefusedWithTheirLine(t *testing.T) {
	cases := []struct {
		name, text string
		line       int64
		rule       string
	}{
		{"shell command", "CREATE TABLE z (a int);\n\\! rm -rf /\n", 2, engine.RefuseClientCommand},
		{"meta mid-line", "CREATE TABLE z (a int);\nCREATE TABLE a (b int) \\g\n", 2, engine.RefuseClientCommand},
		{"meta after statement", "CREATE TABLE a (b int); \\o /tmp/x\n", 1, engine.RefuseClientCommand},
		{"indented restrict", "  \\restrict abc\n", 1, engine.RefuseClientCommand},
		{"restrict with odd key", "\\restrict abc;\n", 1, engine.RefuseClientCommand},
		{"copy to program", "CREATE TABLE a (b int);\n\nCOPY a TO PROGRAM 'id';\n", 3, engine.RefuseShellOrFiles},
		{"copy from file", "COPY a FROM '/etc/passwd';\n", 1, engine.RefuseShellOrFiles},
		{"copy from program", "COPY a FROM PROGRAM 'id';\n", 1, engine.RefuseShellOrFiles},
		{"text after copy", "COPY a (b) FROM stdin; DROP TABLE x;\n1\n\\.\n", 1, engine.RefuseUnknown},
		{"server file read", "CREATE TABLE a AS SELECT pg_read_file('/etc/passwd');\n", 1, engine.RefuseShellOrFiles},
		{"quoted function name", "CREATE VIEW v AS SELECT pg_catalog.\"pg_ls_dir\"('.');\n", 1, engine.RefuseShellOrFiles},
		{"large object import", "CREATE TABLE a AS SELECT lo_import('/etc/passwd');\n", 1, engine.RefuseShellOrFiles},
		{"dblink", "CREATE VIEW v AS SELECT * FROM dblink('host=x', 'select 1') AS t(a int);\n", 1, engine.RefuseShellOrFiles},
		{"set_config role", "SELECT pg_catalog.set_config('role', 'admin', false);\n", 1, engine.RefuseShellOrFiles},
		{"create role", "\n\nCREATE ROLE evil SUPERUSER;\n", 3, engine.RefuseUsers},
		{"alter user", "ALTER USER app WITH PASSWORD 'x';\n", 1, engine.RefuseUsers},
		{"grant", "GRANT ALL ON SCHEMA public TO PUBLIC;\n", 1, engine.RefuseRights},
		{"revoke", "REVOKE ALL ON TABLE a FROM app;\n", 1, engine.RefuseRights},
		{"schema with a grant", "CREATE SCHEMA s CREATE TABLE a (b int) GRANT ALL ON a TO PUBLIC;\n", 1, engine.RefuseRights},
		// REVOKE inside a statement is refused as GRANT is (fileState.rights):
		// both are reserved words, and neither has a place inside another
		// statement but to give or take rights.
		{"schema with a revoke", "CREATE SCHEMA s CREATE TABLE a (b int) REVOKE ALL ON a FROM PUBLIC;\n", 1, engine.RefuseRights},
		{"default privileges", "ALTER DEFAULT PRIVILEGES GRANT ALL ON TABLES TO PUBLIC;\n", 1, engine.RefuseRights},
		{"set role", "SET ROLE admin;\n", 1, engine.RefuseSwitch},
		{"session authorization", "SET SESSION AUTHORIZATION admin;\n", 1, engine.RefuseSwitch},
		{"connect", "\\connect other\n", 1, engine.RefuseClientCommand},
		{"create database", "CREATE DATABASE other;\n", 1, engine.RefuseOutside},
		{"alter system", "ALTER SYSTEM SET shared_preload_libraries = 'x';\n", 1, engine.RefuseOutside},
		{"server", "CREATE SERVER s FOREIGN DATA WRAPPER postgres_fdw;\n", 1, engine.RefuseOutside},
		{"event trigger", "CREATE EVENT TRIGGER e ON ddl_command_start EXECUTE FUNCTION f();\n", 1, engine.RefuseOutside},
		{"c function", "CREATE FUNCTION f() RETURNS int AS '/tmp/x.so', 'f' LANGUAGE c;\n", 1, engine.RefuseShellOrFiles},
		{"untrusted language", "CREATE FUNCTION f() RETURNS int LANGUAGE plpython3u AS $$ import os $$;\n", 1, engine.RefuseShellOrFiles},
		{"language after body", "CREATE FUNCTION f() RETURNS int AS $$ x $$ LANGUAGE 'internal';\n", 1, engine.RefuseShellOrFiles},
		{"commit", "CREATE TABLE a (b int);\nCOMMIT;\n", 2, engine.RefuseTransaction},
		{"begin", "BEGIN;\n", 1, engine.RefuseTransaction},
		{"encoding", "SET client_encoding = 'SQL_ASCII';\n", 1, engine.RefuseEncoding},
		{"strings off", "SET standard_conforming_strings = off;\n", 1, engine.RefuseEncoding},
		{"unknown setting", "SET session_replication_role = replica;\n", 1, engine.RefuseUnknown},
		{"select", "SELECT evil();\n", 1, engine.RefuseUnknown},
		{"do block", "DO $$ BEGIN PERFORM 1; END $$;\n", 1, engine.RefuseUnknown},
		{"variable", "CREATE TABLE a AS SELECT :'USER' AS u;\n", 1, engine.RefuseClientCommand},
		{"bare variable", "CREATE TABLE a AS SELECT :DBNAME AS u;\n", 1, engine.RefuseClientCommand},
		{"not utf-8", "CREATE TABLE a (b text DEFAULT '\xff');\n", 1, engine.RefuseEncoding},
		{"nul byte", "CREATE TABLE a (b int);\x00\n", 1, engine.RefuseEncoding},
		{"unended string", "CREATE TABLE a (b text DEFAULT 'x);\n", 1, engine.RefuseUnknown},
		{"unended dollar", "CREATE FUNCTION f() RETURNS int AS $x$ select 1;\n", 1, engine.RefuseUnknown},
		// psql's BEGIN ... END rule keeps the GRANT inside the statement it
		// sends; the server would run it as a statement of its own.
		{"hidden in an atomic body", "CREATE FUNCTION f() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 1 AS begin; END; DROP DATABASE x; END;\n", 1, engine.RefuseUnknown},
		{"hidden copy in an atomic body", "CREATE PROCEDURE p() LANGUAGE sql BEGIN ATOMIC SELECT 1 AS begin; END; COPY a FROM stdin; END;\n", 1, engine.RefuseUnknown},
		{"semicolon in parentheses", "CREATE TABLE a (b int; CREATE ROLE x);\n", 1, engine.RefuseUnknown},
		// A number touching an e: psql reads no E'' string there, so the
		// backslash does not escape the quote and the meta-command is seen.
		{"number before a quote", "CREATE TABLE a AS SELECT 1e'\\'; \\! id\n", 1, engine.RefuseClientCommand},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := inspectText(t, c.text)
			if len(in.Refusals) == 0 {
				t.Fatalf("not refused: %+v", in)
			}
			r := in.Refusals[0]
			if r.Line != c.line || r.Rule != c.rule {
				t.Fatalf("refusal %+v, want line %d rule %s", in.Refusals, c.line, c.rule)
			}
			if r.Reason == "" {
				t.Fatal("no reason")
			}
		})
	}
}

// A string with an escaped quote is one string where psql reads it as one: in
// an E” string a backslash escapes the quote, in a plain one it does not.
func TestStringsAreReadAsPsqlReadsThem(t *testing.T) {
	in := inspectText(t, "CREATE TABLE a (b text DEFAULT E'x\\'; \\! id');\n")
	if len(in.Refusals) != 0 || in.Statements != 1 {
		t.Fatalf("an E'' string: %+v", in)
	}
	in = inspectText(t, "CREATE TABLE a (b text DEFAULT 'x\\'); \\! id\n")
	if len(in.Refusals) == 0 {
		t.Fatalf("a plain string with a backslash: %+v", in)
	}
	in = inspectText(t, "CREATE TABLE a (b text DEFAULT $q$ ; \\! $q$);\n")
	if len(in.Refusals) != 0 || in.Statements != 1 {
		t.Fatalf("a dollar quote: %+v", in)
	}
	in = inspectText(t, "CREATE TABLE a (b text /* nested /* ; \\! */ still */ DEFAULT 'x');\n")
	if len(in.Refusals) != 0 || in.Statements != 1 {
		t.Fatalf("a nested comment: %+v", in)
	}
	in = inspectText(t, "CREATE TABLE a$b$ (c int); \\! id\n")
	if len(in.Refusals) == 0 {
		t.Fatalf("a dollar sign inside a name starts no quote: %+v", in)
	}
}

func TestDestructiveStatementsAreCounted(t *testing.T) {
	in := inspectText(t, "DROP TABLE IF EXISTS a;\nTRUNCATE b;\nDELETE FROM c;\nDELETE FROM c WHERE x = 1;\nALTER TABLE ONLY d DROP CONSTRAINT IF EXISTS e;\nINSERT INTO f VALUES (1);\n")
	if len(in.Refusals) != 0 || in.Destructive != 4 {
		t.Fatalf("%+v", in)
	}
}

func TestRefusalsAreBounded(t *testing.T) {
	in := inspectText(t, strings.Repeat("GRANT ALL ON a TO b;\n", engine.MaxRefusals+5))
	if len(in.Refusals) != engine.MaxRefusals || !in.RefusalsCut {
		t.Fatalf("%d refusals, cut %v", len(in.Refusals), in.RefusalsCut)
	}
	if in.Statements != engine.MaxRefusals+5 {
		t.Fatalf("statements %d", in.Statements)
	}
}

func TestTooManyBlankLinesAreRefused(t *testing.T) {
	in := inspectText(t, strings.Repeat("\\restrict abc\n", engine.MaxBlankLines+1))
	if len(in.Blank) != engine.MaxBlankLines || len(in.Refusals) != 1 || in.Refusals[0].Line != engine.MaxBlankLines+1 {
		t.Fatalf("%+v", in)
	}
}
