package postgres

import (
	"context"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

// statementsOf are the statements the inspection reads in text, each as its
// tokens, and the inspection.
func statementsOf(t *testing.T, text string) []string {
	t.Helper()
	var got []string
	if _, err := inspectSeeing(context.Background(), strings.NewReader(text), func(st *fileStatement) {
		got = append(got, tokensOf(st))
	}); err != nil {
		t.Fatal(err)
	}
	return got
}

// The reviewer's files of the string continued across lines: psql never sees
// the line feed between two lines (it hands its lexer one line at a time and
// adds the line feed to the query only), so an E” string closed at a line's
// end is not continued on the next line for psql, while the server, which
// reads the line feed, continues it ("String Constants": two string constants
// separated by whitespace with at least one newline are one) in the E” mode,
// where \' is a quote. The two read the rest of the text differently, so the
// file is refused. Where psql does continue a string (a carriage return in
// the line), the reading continues it in the same mode.
func TestAStringContinuedAcrossLinesIsReadAsPsqlReadsItOrRefused(t *testing.T) {
	const continued = "postgresql.transfer.refuse.continued"
	for _, c := range []struct {
		name, text string
		refused    bool
		statements int
	}{
		{"the reviewer's E string", "COMMENT ON TABLE public.t IS E'x'\n'\\' $q$ ';\nCOMMIT;\nSET statement_timeout = 0;\nSET ROLE other;\nDO $$BEGIN PERFORM 1; END$$;\n-- $q$;\n", true, 0},
		{"the reviewer's probe", "SELECT E'x'\n'\\' $q$ ';\nSELECT 'second statement psql sent on its own';\n-- $q$;\n", true, 0},
		{"blanks and a comment before the line feed", "SELECT E'x' -- c\n  '\\' $q$ ';\nSELECT 2;\n-- $q$;\n", true, 0},
		{"a comment line between", "SELECT E'x'\n-- c\n'\\' $q$ ';\nSELECT 2;\n-- $q$;\n", true, 0},
		{"a carriage return and a line feed", "SELECT E'x'\r\n'\\' $q$ ';\nSELECT 2;\n-- $q$;\n", true, 0},
		{"blank lines between", "SELECT E'x'\n\n\n'\\' $q$ ';\nSELECT 2;\n-- $q$;\n", true, 0},
		// psql sees a carriage return inside its line: both continue, in
		// the E'' mode.
		{"a carriage return inside the line", "SELECT E'x'\r'\\' $q$ ';\nSELECT 2;\n-- $q$;\n", false, 2},
		{"a carriage return and blanks inside the line", "SELECT E'x'  \r  '\\'';\nSELECT 2;\n", false, 2},
		// Not continued for either: no line break, or a block comment.
		{"no line break", "SELECT E'x' '\\' $q$ ';\nSELECT 2;\n-- $q$;\n", false, 1},
		{"a block comment between", "SELECT E'x' /* c */\n'\\' $q$ ';\nSELECT 2;\n-- $q$;\n", false, 1},
		// A string without escapes reads the same continued or not: its
		// quotes pair alike.
		{"a standard string", "SELECT 'x'\n'y;';\nSELECT 2;\n", false, 2},
		{"a bit string", "SELECT B'1'\n'0;';\nSELECT 2;\n", false, 2},
		{"a hexadecimal string", "SELECT X'1'\n'f;';\nSELECT 2;\n", false, 2},
		{"a national string", "SELECT N'x'\n'\\';\nSELECT 2;\n", false, 2},
		{"an E string not followed by a quote", "SELECT E'x'\n, '\\';\nSELECT 2;\n", false, 2},
		// A line of one blank is not an empty line: psql's look-ahead ends
		// on it (the blank ends the string), while the server reads the
		// blank, the line feeds and the carriage return as the whitespace
		// that continues the string.
		{"a line of one blank between", "SELECT E'a'\n \n\r'\\' $q$ ';\nSELECT 2;\n-- $q$;\n", true, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			in := inspectText(t, c.text)
			gotRefused := false
			for _, r := range in.Refusals {
				if string(r.Reason) == continued {
					gotRefused = true
				}
			}
			if gotRefused != c.refused {
				t.Fatalf("refused for the continuation %v, want %v: %+v", gotRefused, c.refused, in.Refusals)
			}
			if !c.refused {
				if got := statementsOf(t, c.text); len(got) != c.statements {
					t.Fatalf("%d statements, want %d: %q", len(got), c.statements, got)
				}
			}
		})
	}
}

// Where what follows a closing quote cannot be told within the look-ahead
// (continueWindow), for psql or for the server, an E” string is refused: the
// two might read it differently. At the window's edge: whitespace that ends
// with the file before the window is full is known to continue nothing;
// whitespace that fills the window is not known, whatever follows it.
func TestAContinuationBeyondTheLookAheadIsRefused(t *testing.T) {
	const continued = "postgresql.transfer.refuse.continued"
	tail := "'\\' $q$ ';\nSELECT 2;\n-- $q$;\n"
	for _, c := range []struct {
		name, text string
		refused    bool
	}{
		// psql's line is longer than the look-ahead: psql cannot be told.
		{"blanks on the quote's line beyond the window", "SELECT E'a'" + strings.Repeat(" ", continueWindow+10) + "\n" + tail, true},
		{"a comment on the quote's line beyond the window", "SELECT E'a' --" + strings.Repeat("x", continueWindow) + "\n" + tail, true},
		// psql's view ends on a line of one blank (sure: not continued);
		// the server's whitespace runs on beyond the window.
		{"the server's line feeds beyond the window", "SELECT E'a'\n \n" + strings.Repeat("\n", continueWindow) + tail, true},
		{"the server's comment beyond the window", "SELECT E'a'\n \n--" + strings.Repeat("x", continueWindow) + "\n" + tail, true},
		// The cut at the window's edge, with nothing after the whitespace.
		{"line feeds that end the file inside the window", "SELECT E'a'" + strings.Repeat("\n", continueWindow-1), false},
		{"line feeds that fill the window", "SELECT E'a'" + strings.Repeat("\n", continueWindow), true},
		{"line feeds one past the window", "SELECT E'a'" + strings.Repeat("\n", continueWindow+1), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, read := range []struct {
				name string
				r    func(string) io.Reader
			}{
				{"whole", func(s string) io.Reader { return strings.NewReader(s) }},
				{"one byte at a time", func(s string) io.Reader { return iotest.OneByteReader(strings.NewReader(s)) }},
				{"in halves", func(s string) io.Reader { return iotest.HalfReader(strings.NewReader(s)) }},
			} {
				in, err := inspect(context.Background(), read.r(c.text))
				if err != nil {
					t.Fatal(err)
				}
				got := false
				for _, r := range in.Refusals {
					if string(r.Reason) == continued {
						got = true
					}
				}
				if got != c.refused {
					t.Errorf("%s: refused for the continuation %v, want %v: %+v", read.name, got, c.refused, in.Refusals)
				}
			}
		})
	}
}

// A number followed at once by a name is one token for psql, the name with
// its dollar signs ("integer_junk", "numeric_junk", "real_junk" of psqlscan.l
// since PostgreSQL 15; an identifier's later characters include $), so that
// no dollar quote starts in it. A parameter followed by a name likewise
// ("param_junk").
func TestANumberFollowedByANameIsOneTokenAsForPsql(t *testing.T) {
	for _, c := range []struct {
		name, text string
		statements int
	}{
		{"the reviewer's junk", "CREATE VIEW public.v AS SELECT 1a$x$;\nCOMMIT;\nSET statement_timeout = 0;\nSET ROLE other;\n-- $x$;\n", 3}, // the time line is fed blank
		{"the reviewer's second junk", "CREATE VIEW public.v AS SELECT 1_$x$;\nCOMMIT;\n$x$;\n", 3},
		{"the reviewer's probe", "SELECT 1a$x$;\nSELECT 'second statement psql sent on its own';\n-- $x$;\n", 2},
		{"a numeric", "SELECT 1.5a$x$;\nSELECT 2;\n-- $x$;\n", 2},
		{"a real", "SELECT 1e5a$x$;\nSELECT 2;\n-- $x$;\n", 2},
		{"a parameter", "SELECT $1a$x$;\nSELECT 2;\n-- $x$;\n", 2},
		{"an underscore then a name", "SELECT 1_000$x$;\nSELECT 2;\n-- $x$;\n", 2},
		{"underscores between digits and a fraction", "SELECT 1_000.5$x$;\nSELECT 2;\n-- $x$;\n", 1},
		{"a hexadecimal number then a name", "SELECT 0x1g$x$;\nSELECT 2;\n-- $x$;\n", 2},
		{"two points", "SELECT 1..a$x$;\nSELECT 2;\n-- $x$;\n", 2},
		{"a number then a dollar quote", "SELECT 1$x$;\nSELECT 2;\n-- $x$;\n", 1},
		{"a real that fails", "SELECT 1e+$x$;\nSELECT 2;\n-- $x$;\n", 1},
		// A quote after the name tells whether the name was taken with the
		// number: a letter E left alone would start an E'' string, in
		// which \' is a quote.
		{"a real with a sign then E and a quote", "SELECT 1e+5e'\\';\nSELECT 2;\n-- ';\n", 2},
		{"a real then E and a quote", "SELECT 1e5e'\\';\nSELECT 2;\n-- ';\n", 2},
		{"an integer then E and a quote", "SELECT 1e'\\';\nSELECT 2;\n-- ';\n", 2},
		{"a numeric then E and a quote", "SELECT 1.5E'\\';\nSELECT 2;\n-- ';\n", 2},
		{"an underscore then E and a quote", "SELECT 1_e'\\';\nSELECT 2;\n-- ';\n", 2},
		{"a point then E and a quote", "SELECT 1.e'\\';\nSELECT 2;\n-- ';\n", 2},
		{"a parameter then E and a quote", "SELECT $1e'\\';\nSELECT 2;\n-- ';\n", 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := statementsOf(t, c.text); len(got) != c.statements {
				t.Fatalf("%d statements, want %d: %q", len(got), c.statements, got)
			}
		})
	}
}

// pgDumpPath is the line with which pg_dump empties the search path, before
// every statement of its file that could resolve a name.
const pgDumpPath = "SELECT pg_catalog.set_config('search_path', '', false);\n"

// A file is plain only when the empty search path stands before its first
// statement that could resolve a name: only pg_dump's own SET lines may come
// before it. Without it, a bare name (a function, an operator, a type) could
// reach an object another role put on the session's path. The reviewer's
// four files are not plain; the same files after pg_dump's line are.
func TestPlainNeedsTheEmptySearchPathFirst(t *testing.T) {
	files := map[string]string{
		"bare_function_no_search_path": "CREATE TABLE public.t (a character varying(20) CHECK (length(a) < 10));\nINSERT INTO public.t VALUES ('x');\n",
		"bare_operator":                "CREATE TABLE public.t (a integer CHECK (a ### 1));\nINSERT INTO public.t VALUES (1);\n",
		"index_fn":                     "CREATE TABLE public.t (a text);\nINSERT INTO public.t VALUES ('x');\nCREATE INDEX i ON public.t (upper(a));\n",
		"cast_domain":                  "INSERT INTO public.t VALUES ('x');\nALTER TABLE public.t ALTER COLUMN a TYPE public.d USING a::public.d;\n",
	}
	for name, text := range files {
		t.Run(name, func(t *testing.T) {
			in := inspectText(t, text)
			if len(in.Refusals) != 0 || in.Plain() || in.UnsureFrom != 1 {
				t.Fatalf("without the empty search path: plain %v, unsure from %d, refusals %+v", in.Plain(), in.UnsureFrom, in.Refusals)
			}
			for _, first := range []string{pgDumpPath, "SET client_encoding = 'UTF8';\n" + pgDumpPath, "SET search_path = '';\n"} {
				in = inspectText(t, first+text)
				if len(in.Refusals) != 0 || !in.Plain() {
					t.Fatalf("after %q: plain %v, unsure from %d, refusals %+v", first, in.Plain(), in.UnsureFrom, in.Refusals)
				}
			}
			// The empty path after the first statement comes too late, and
			// a path set again makes what follows not plain.
			in = inspectText(t, text+pgDumpPath)
			if in.Plain() || in.UnsureFrom != 1 {
				t.Fatalf("the empty path last: plain %v, unsure from %d", in.Plain(), in.UnsureFrom)
			}
			in = inspectText(t, pgDumpPath+"SET search_path = public;\n"+text)
			if in.Plain() || in.UnsureFrom != 2 {
				t.Fatalf("a path set again: plain %v, unsure from %d", in.Plain(), in.UnsureFrom)
			}
		})
	}
}

// pgVerticalTabFiles are files with a vertical tab in the whitespace that
// continues a string. psql and the server of 17 and newer read it as
// whitespace (non_newline_space [ \t\f\v], space [ \t\n\r\f\v]); 16 and older
// read it as a character of the statement (horiz_space [ \t\f], space
// [ \t\n\r\f]). Each file but those of strings without escapes, which pair
// their quotes alike either way, holds a SELECT that one reading sends or
// runs as a statement of its own and the other keeps inside a string, by
// kind:
//
//   - inLine: the E string's line break is a carriage return, which psql
//     sees inside its line: psql 17 and newer continue the string and send
//     the hidden SELECT on its own; psql 16 sends it inside a string, and a
//     server of 17 or newer, continuing the string, reads that text as two
//     statements.
//   - lineFeed: psql never sees a line feed (it hands its lexer one line at a
//     time without it) and sends the hidden SELECT inside a string; a server
//     of 17 or newer reads that text as two statements.
var pgVerticalTabFiles = []struct {
	name, text string
	kind       string // "inLine", "lineFeed", or "" for a string without escapes
}{
	{"E string, before the line break", "SELECT E'x'\v\r'\\' '; SELECT 'hidden statement'; -- ';\n", "inLine"},
	{"E string, after the line break", "SELECT E'x'\r\v'\\' '; SELECT 'hidden statement'; -- ';\n", "inLine"},
	{"E string, on both sides", "SELECT E'x'\v\r\v'\\' '; SELECT 'hidden statement'; -- ';\n", "inLine"},
	{"E string, before a line feed", "SELECT E'x'\v\n'\\' '; SELECT 'hidden statement'; -- ';\n", "lineFeed"},
	{"standard string, before the line break", "SELECT 'x'\v\r'\\' '; SELECT 'hidden statement'; -- ';\n", ""},
	{"standard string, after the line break", "SELECT 'x'\r\v'\\' '; SELECT 'hidden statement'; -- ';\n", ""},
	{"hexadecimal string, on both sides", "SELECT X'1'\v\r\v'f' '; SELECT 'hidden statement'; -- ';\n", ""},
	// Statements the closed grammar takes, so that only the vertical tab
	// stands between the file and a run.
	{"between two inserts", "INSERT INTO public.vt VALUES (1);\n\v\nINSERT INTO public.vt VALUES (2);\n", ""},
	{"inside an insert", "INSERT INTO public.vt\vVALUES (1);\n", ""},
}

// A vertical tab outside quoted content and comments is refused wherever it
// stands: the admitted clients and servers read it two ways (the file's
// head). Inside a string or a comment it is content, alike for all.
func TestAVerticalTabBetweenTokensIsRefused(t *testing.T) {
	const reason = "postgresql.transfer.refuse.vertical_tab"
	for _, c := range pgVerticalTabFiles {
		t.Run(c.name, func(t *testing.T) {
			refusedWith(t, c.text, reason)
		})
	}
	for name, text := range map[string]string{
		"between words":             "SELECT\v1;\n",
		"before a statement":        "\vSELECT 1;\n",
		"after the last statement":  "SELECT 1;\v\n",
		"in a continued E string":   "SELECT E'x'\r\v\v'y';\n",
		"between two lines, alone":  "SELECT 1;\n\v\nSELECT 2;\n",
		"before a block comment":    "SELECT 1 \v/* c */;\n",
		"after a dollar quote":      "SELECT $q$a$q$\v;\n",
		"after a quoted identifier": "SELECT \"a\"\v;\n",
	} {
		t.Run(name, func(t *testing.T) {
			refusedWith(t, text, reason)
		})
	}
	// After a COPY on its line, the rest of the line is refused as such.
	if in := inspectText(t, "COPY public.t (a) FROM stdin;\v\n1\n\\.\n"); len(in.Refusals) == 0 {
		t.Errorf("a vertical tab after a COPY on its line: %+v", in)
	}
	for name, text := range map[string]string{
		"in a standard string":  "SELECT 'a\vb';\n",
		"in an E string":        "SELECT E'a\vb';\n",
		"in a dollar quote":     "SELECT $q$a\vb$q$;\n",
		"in a line comment":     "SELECT 1; -- a\vb\n",
		"in a block comment":    "SELECT 1 /* a\vb */;\n",
		"in a quoted name":      "SELECT 1 AS \"a\vb\";\n",
		"in the rows of a COPY": "COPY public.t (a) FROM stdin;\na\vb\n\\.\n",
	} {
		t.Run(name, func(t *testing.T) {
			in := inspectText(t, text)
			for _, r := range in.Refusals {
				if string(r.Reason) == reason {
					t.Fatalf("refused for a vertical tab that is content: %+v", r)
				}
			}
		})
	}
}
