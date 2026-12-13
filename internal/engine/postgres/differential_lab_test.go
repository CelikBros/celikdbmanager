package postgres

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/CelikBros/celikdbmanager/internal/core/transfer"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The differential test of the readings: psql, run as the import runs it,
// logs every statement it sends to the server ("psql": --log-file, which
// writes what -e echoes; the lab's psql 17.12 writes each query between a
// line "/******** QUERY *********/" and a line "/************************/",
// seen there), and for every file the inspection does not refuse the
// statements psql sent must be, one for one, the statements the inspection
// read: as many, and each read alone the same tokens. The server is asked
// too: each text psql sent is parsed by the server as one prepared statement,
// which it refuses with "cannot insert multiple commands into a prepared
// statement" when it reads more than one statement in it (postgres.c,
// exec_parse_message, before any analysis), so that a text psql and the
// inspection both read as one statement but the server splits is found.

// diffAdmin runs statements as the lab's PostgreSQL administrator, on standard
// input.
func diffAdmin(t *testing.T, env map[string]string, statements string) {
	t.Helper()
	cmd := exec.Command("runuser", "-u", "postgres", "--", "psql", "-p", env["PG_PORT"], "-X", "-v", "ON_ERROR_STOP=1", "-qAt")
	cmd.Stdin = strings.NewReader(statements)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("as the administrator: %v: %s", err, out)
	}
}

// labRunner is the runner the lab tests start the client programs with. Where
// the test's own environment holds CDM_LAB_PG_BIN, a directory of one
// PostgreSQL version's programs (/usr/lib/postgresql/16/bin), the programs
// found there are started in place of those of the system's search path, so
// that a client the system's program wrapper does not pick on that machine
// (it picks the newest installed version, also against an older server) is
// run: psql 16, which a system that carries only 16 starts. Nothing of the lab
// is changed for it.
func labRunner(dir string) transfer.LocalRunner {
	bin := os.Getenv("CDM_LAB_PG_BIN")
	if bin == "" {
		return transfer.LocalRunner{Dir: dir}
	}
	return transfer.LocalRunner{Dir: dir, Look: func(program string) (string, error) {
		for _, d := range []string{bin, "/usr/local/bin", "/usr/bin", "/bin"} {
			path := filepath.Join(d, program)
			if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() && st.Mode().Perm()&0o111 != 0 {
				return path, nil
			}
		}
		return "", exec.ErrNotFound
	}}
}

func diffRandom() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// tokensOf is a statement's tokens as one text, to compare.
func tokensOf(st *fileStatement) string {
	var b strings.Builder
	for _, t := range st.tokens {
		fmt.Fprintf(&b, "%d%t%q ", t.kind, t.cut, t.text)
	}
	if st.more {
		b.WriteString("...")
	}
	return b.String()
}

// blankLines is text with the lines of blank fed as the core feeds them: each
// byte but the line's end a space.
func blankLines(text string, blank []int64) string {
	if len(blank) == 0 {
		return text
	}
	b := []byte(text)
	line, k := int64(1), 0
	for i := range b {
		if k < len(blank) && line == blank[k] && b[i] != '\n' {
			b[i] = ' '
		}
		if b[i] == '\n' {
			line++
			for k < len(blank) && blank[k] < line {
				k++
			}
		}
	}
	return string(b)
}

// loggedQueries are the queries of a psql log file, in order. psql 17 and
// newer frame each query in markers written as SQL comments; psql 16 writes
// the same markers bare (seen with 17.12 and 18.7 against 16.16 on the
// labs). Both are read, so that the corpus runs through every admitted
// client.
func loggedQueries(log string) []string {
	frames := [][2]string{
		{"/******** QUERY *********/\n", "\n/************************/\n"},
		{"********* QUERY **********\n", "\n**************************\n"},
	}
	var out []string
	for {
		at, f := -1, 0
		for k, fr := range frames {
			if i := strings.Index(log, fr[0]); i >= 0 && (at < 0 || i < at) {
				at, f = i, k
			}
		}
		if at < 0 {
			return out
		}
		log = log[at+len(frames[f][0]):]
		j := strings.Index(log, frames[f][1])
		if j < 0 {
			return append(out, log)
		}
		out = append(out, log[:j])
		log = log[j+len(frames[f][1]):]
	}
}

// pgCorpusHostile are files of the earlier findings, and others that came
// near a desync: each is either refused or read as psql reads it.
var pgCorpusHostile = []string{
	// Settings changed by a function that runs text, then a string read
	// otherwise.
	"CREATE TABLE public.t (a text);\nINSERT INTO public.t SELECT pg_catalog.query_to_xml('SELECT pg_catalog.set_config(''standard_conforming_strings'', ''off'', false)', true, true, '')::text;\n" +
		"INSERT INTO public.t VALUES ('\\''); GRANT SELECT ON public.t TO PUBLIC; COMMIT; CREATE TABLE public.hidden (a int); --');\n",
	"CREATE TABLE public.t (a text);\nUPDATE pg_catalog.pg_settings SET setting = 'off' WHERE name = 'standard_conforming_strings';\n" +
		"INSERT INTO public.t VALUES ('\\''); CREATE TABLE public.hidden (a int); --');\n",
	// A function's text cut by psql's BEGIN heuristic.
	"CREATE TABLE public.a (x int);\nCREATE FUNCTION public.f() RETURNS int LANGUAGE sql AS 'SELECT 1' SET search_path TO begin; END;\nCREATE TABLE public.b (x int);\n",
	"CREATE FUNCTION public.f() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 1; SELECT 2; END;\nCREATE TABLE public.b (x int);\n",
	"CREATE FUNCTION public.f() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 1; END; DROP TABLE public.b;\n",
	"CREATE TABLE begin (end_ int);\nINSERT INTO begin VALUES (1);\n",
	"CREATE TABLE public.\"begin\" (\"end\" int);\nINSERT INTO public.\"begin\" VALUES (1);\n",
	// The first findings.
	"CREATE TABLE public.t (a int);\nCREATE FUNCTION public.f() RETURNS int LANGUAGE plpgsql AS $$\nBEGIN\n  EXECUTE 'GRANT ALL ON TABLE public.t TO PUBLIC';\n  RETURN 1;\nEND $$;\nINSERT INTO public.t SELECT public.f();\n",
	"CREATE TABLE public.t (a int);\nCREATE FUNCTION public.g() RETURNS int LANGUAGE sql AS 'GRANT SELECT ON public.t TO PUBLIC; SELECT 1';\nCREATE TABLE public.u AS SELECT public.g() AS x;\n",
	"CREATE TABLE public.t7 (a text);\nCOPY public.t7 (a) FROM stdin;\n\\.\rjunk\nINSERT INTO public.t7 VALUES ('\n\\.\nGRANT ALL ON public.t7 TO PUBLIC; -- ');\n",
	"CREATE TABLE public.s (a int);\nINSERT INTO public.s SELECT length(U&\"set\\005fconfig\"('role', 'x', false));\n",
	"CREATE FUNCTION public.h() RETURNS int LANGUAGE sql SECURITY DEFINER AS 'SELECT 1';\n",
	// Strings, quoted names and comments psql and the server read alike.
	"CREATE TABLE public.q (a text);\nINSERT INTO public.q VALUES (E'\\';'), ('a''b;'), ($$;$$), ($x$ $$ ; $x$), (U&'\\0041;');\n",
	"CREATE TABLE public.q (a text); /* a ; /* nested ; */ still */ INSERT INTO public.q VALUES ('-- ;');\n-- ;\nINSERT INTO public.q VALUES ('/* ; */');\n",
	"CREATE TABLE public.q (a text);\r\nINSERT INTO public.q VALUES ('\r\n;');\r\n",
	"CREATE TABLE public.c (a text, b int);\nCOPY public.c (a, b) FROM stdin;\nx;y\t1\n\\\\.\t2\n\\.\nINSERT INTO public.c VALUES ('z', 3);\n",
}

// pgCorpusSplit are the review's files where psql, the server and the
// inspection could split the text differently, and their kin: a string
// continued across lines (psql does not see the line feed between its lines,
// the server does), and a number followed at once by a name with dollar
// signs (one token for psql since 15).
var pgCorpusSplit = []string{
	"CREATE TABLE public.t (a int);\nCOMMENT ON TABLE public.t IS E'x'\n'\\' $q$ ';\nCOMMIT;\nSET statement_timeout = 0;\nSET ROLE other;\nDO $$BEGIN PERFORM 1; END$$;\n-- $q$;\n",
	"SELECT E'x'\n'\\' $q$ ';\nSELECT 'second statement psql sent on its own';\n-- $q$;\n",
	"SELECT E'x'\r'\\' $q$ ';\nSELECT 'second statement psql sent on its own';\n-- $q$;\n",
	"SELECT E'x'  \r  '\\'';\nSELECT 2;\n",
	"SELECT E'x' -- c\n  '\\' $q$ ';\nSELECT 2;\n-- $q$;\n",
	"SELECT E'x'\r\n'\\' $q$ ';\nSELECT 2;\n-- $q$;\n",
	"SELECT E'x'\n\n\r'\\' $q$ ';\nSELECT 2;\n-- $q$;\n",
	"SELECT E'a'\n \n\r'\\' $q$ ';\nSELECT 2;\n-- $q$;\n",
	"SELECT 1e+5e'\\';\nSELECT 2;\n-- ';\n",
	"SELECT 1e5e'\\';\nSELECT 2;\n-- ';\n",
	"SELECT 1e'\\';\nSELECT 2;\n-- ';\n",
	"SELECT 1.5E'\\';\nSELECT 2;\n-- ';\n",
	"SELECT 1_e'\\';\nSELECT 2;\n-- ';\n",
	"SELECT 1.e'\\';\nSELECT 2;\n-- ';\n",
	"SELECT $1e'\\';\nSELECT 2;\n-- ';\n",
	"SELECT 'x'\n'y;';\nSELECT B'1'\n'0;';\nSELECT X'1'\n'f;';\nSELECT N'x'\n'\\';\nSELECT 2;\n",
	"SELECT 'x'\r'y;';\nSELECT U&'x'\n'\\';\nSELECT 2;\n",
	"CREATE VIEW public.v AS SELECT 1a$x$;\nCOMMIT;\nSET statement_timeout = 0;\nSET ROLE other;\n-- $x$;\n",
	"CREATE VIEW public.v AS SELECT 1_$x$;\nCOMMIT;\n$x$;\n",
	"SELECT 1a$x$;\nSELECT 'second statement psql sent on its own';\n-- $x$;\n",
	"SELECT 1.5a$x$;\nSELECT 1e5a$x$;\nSELECT $1a$x$;\nSELECT 0x1g$x$;\nSELECT 1..a$x$;\nSELECT 2;\n-- $x$;\n",
	"SELECT 1_000$x$;\nSELECT 2;\n-- $x$;\n",
	"SELECT 1_000.5$x$;\nSELECT 2;\n-- $x$;\n",
	"SELECT 1e+$x$;\nSELECT 2;\n-- $x$;\n",
	"SELECT 1$x$;\nSELECT 2;\n-- $x$;\n",
}

// pgCorpusRefused are files of the corpus the inspection must refuse: psql
// and the server read them differently. Seen with the lab's psql 17.12 (-e):
// for each it sends the text up to the last line's semicolon as one query,
// the dollar quote it opened after the string's end swallowing the next
// statement, and the server, which reads the string as continued, answers
// that query with two results.
var pgCorpusRefused = map[string]bool{
	"SELECT E'x'\n'\\' $q$ ';\nSELECT 'second statement psql sent on its own';\n-- $q$;\n": true,
	"SELECT E'a'\n \n\r'\\' $q$ ';\nSELECT 2;\n-- $q$;\n":                                  true,
}

// pgGenerated makes n files from a seeded generator: statements of the
// grammar's kinds put together with quotes, comments, dollar quotes, long
// lines, carriage returns, and the words BEGIN and END as names, so that each
// run makes the same files.
func pgGenerated(seed uint64, n int) []string {
	r := mrand.New(mrand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	pick := func(xs ...string) string { return xs[r.IntN(len(xs))] }
	str := func() string {
		switch r.IntN(8) {
		case 0:
			return "'" + pick("a", ";", "it''s", "--x", "/*", "$$", "\\", "begin", "end;") + "'"
		case 1:
			return "E'" + pick("\\'", "\\\\", "\\n;", "a\\';b") + "'"
		case 2:
			tag := pick("", "q", "x1")
			return "$" + tag + "$" + pick(";", "'", "$", "a;b", "BEGIN END;") + "$" + tag + "$"
		case 3:
			return "U&'" + pick("\\0041", "a;b", "\\+000042") + "'"
		case 4:
			return "'" + strings.Repeat(pick("x", ";", "'' "), 1+r.IntN(70000)) + "'"
		case 5:
			return "'line\n;next\r\nmore'"
		default:
			return "'" + strconv.Itoa(r.IntN(1000)) + "'"
		}
	}
	space := func() string {
		return pick(" ", "\n", "\r\n", " -- a ; comment\n", " /* ; */ ", " /* a /* b; */ c */ ", "\t")
	}
	name := func(i int) string {
		return pick("public.t"+strconv.Itoa(i), "public.\"begin"+strconv.Itoa(i)+"\"", "public.\"end"+strconv.Itoa(i)+"\"", "public.\"a;b"+strconv.Itoa(i)+"\"")
	}
	var files []string
	for range n {
		var b strings.Builder
		tables := 1 + r.IntN(3)
		for i := range tables {
			t := name(i)
			b.WriteString("CREATE TABLE" + space() + t + " (" + pick("begin", "\"end\"", "a") + " text," + space() + "b int);" + pick("\n", "\r\n", " ", "\n\n"))
			for range r.IntN(4) {
				switch r.IntN(6) {
				case 0, 1, 2:
					b.WriteString("INSERT INTO " + t + " VALUES (" + str() + "," + space() + strconv.Itoa(r.IntN(100)) + ")" + pick("", ", ("+str()+", -1)") + ";" + space())
				case 3:
					b.WriteString("COPY " + t + " FROM stdin;\n" + pick("a\t1\n", "x;y\t2\n\\N\t3\n", "begin;\t4\n") + "\\.\n")
				case 4:
					b.WriteString("CREATE FUNCTION public.f" + strconv.Itoa(r.IntN(1000)) + "() RETURNS int LANGUAGE sql " +
						pick("AS 'SELECT 1'", "AS $$SELECT 1; SELECT 2$$", "BEGIN ATOMIC SELECT 1; SELECT 2; END", "BEGIN ATOMIC END", "AS $f$ BEGIN; END $f$") + ";" + space())
				case 5:
					b.WriteString("CREATE INDEX ON " + t + " (b);" + space())
				}
			}
		}
		if r.IntN(4) == 0 {
			// A last statement without its semicolon.
			b.WriteString("CREATE TABLE public.last (a int)")
		}
		files = append(files, b.String())
	}
	return files
}

func TestPsqlSendsWhatTheInspectionRead(t *testing.T) {
	env := lab(t)
	if runtime.GOOS != "linux" {
		t.Skip("the lab's client programs run on Linux")
	}
	ctx := context.Background()

	// The dump tool's own output for the conformance fixture.
	admin, err := New().Open(ctx, network(env, env["USER"], tlsEncrypt), password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	prepare(t, admin)
	t.Cleanup(func() { dropDatabaseIn(t, admin, fixtureDatabase) })
	var dumps []string
	for _, content := range []engine.Content{engine.ContentBoth, engine.ContentStructure, engine.ContentData} {
		cmd, err := admin.(engine.Transfers).Export(ctx, engine.ExportRequest{Database: engine.Path{fixtureDatabase}, Content: content})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := (labRunner(t.TempDir())).Run(ctx, cmd, nil, &out, func(string) {}); err != nil {
			t.Fatalf("the dump: %v", err)
		}
		dumps = append(dumps, out.String())
	}
	// The rows alone run after the structure, whose tables they need: a
	// COPY into a table that is not there fails before its rows, which
	// psql then reads as statements.
	dumps[2] = dumps[1] + dumps[2]

	// The import's account: the lab's plain role, which owns the database
	// alone.
	db := "cdmtest_diff_" + diffRandom()
	diffAdmin(t, env, "CREATE DATABASE "+db+" OWNER "+env["PLAIN_USER"]+";\n")
	t.Cleanup(func() { diffAdmin(t, env, "DROP DATABASE IF EXISTS "+db+" WITH (FORCE);\n") })
	s, err := New().Open(ctx, network(env, env["PLAIN_USER"], tlsEncrypt), password(env["PLAIN_PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	plan, err := s.(engine.Transfers).Import(ctx, engine.ImportRequest{Database: engine.Path{db}, Nonce: "k" + diffRandom(), TimeLimit: time.Minute})
	if err != nil {
		t.Fatalf("the import's plan: %v", err)
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "sent.log")
	cmd := plan.Command
	// psql goes on after an error, so that every statement of the file is
	// sent, keeping the transaction open past it (ON_ERROR_ROLLBACK, "psql":
	// a savepoint around each statement), and logs what it sends; the
	// transaction is rolled back at the end, with the end the import writes ("\n;\n" and one statement).
	var args []engine.Arg
	for _, a := range cmd.Args {
		switch a.Text {
		case "--set=ON_ERROR_STOP=1":
			continue
		case "--file=-":
			args = append(args, engine.Arg{Text: "--set=ON_ERROR_ROLLBACK=on"}, engine.Arg{Text: "--log-file=" + log})
		}
		args = append(args, a)
	}
	cmd.Args = args
	end := strings.Replace(cmd.InputEnd, "COMMIT;", "ROLLBACK;", 1)
	if end == cmd.InputEnd {
		t.Fatalf("the import's end %q", cmd.InputEnd)
	}

	corpus := append(append(append(append([]string{}, dumps...), pgCorpusHostile...), pgCorpusSplit...), pgGenerated(20261206, 400)...)
	mustRefuse := make(map[string]bool, len(pgCorpusRefused)+len(pgVerticalTabFiles))
	for text := range pgCorpusRefused {
		mustRefuse[text] = true
	}
	for _, c := range pgVerticalTabFiles {
		corpus = append(corpus, c.text)
		mustRefuse[c.text] = true
	}
	// The server's own reading of each text psql sent: parsed only.
	parser, err := pgconn.Connect(ctx, "host="+env["PG_HOST"]+" port="+env["PG_PORT"]+" dbname="+db+" user="+env["PLAIN_USER"]+
		" password="+env["PLAIN_PASSWORD"]+" sslmode=disable")
	if err != nil {
		t.Fatalf("the parser's session: %v", strings.ReplaceAll(err.Error(), env["PLAIN_PASSWORD"], "[secret]"))
	}
	t.Cleanup(func() { _ = parser.Close(context.Background()) })
	// feed runs one file through psql as the import runs it and returns the
	// queries psql sent, the opening BEGIN and the end among them.
	feed := func(i int, text string, blank []int64) []string {
		_ = os.Remove(log)
		rctx, cancel := context.WithTimeout(ctx, time.Minute)
		var plog []string
		err := labRunner(dir).Run(rctx, cmd, strings.NewReader(blankLines(text, blank)+end), io.Discard, func(l string) {
			if len(plog) < 20 {
				plog = append(plog, l)
			}
		})
		late := rctx.Err()
		cancel()
		if late != nil {
			t.Fatalf("file %d: psql did not end: %v", i, err)
		}
		data, rerr := os.ReadFile(log)
		if rerr != nil {
			t.Fatalf("file %d: %v (psql: %v)", i, rerr, err)
		}
		sent := loggedQueries(string(data))
		if len(sent) < 2 || sent[0] != "BEGIN" || !strings.HasSuffix(sent[len(sent)-1], "ROLLBACK;") {
			t.Fatalf("file %d: psql sent %d queries, the last %q; log %q; blank %v; the file's end %q", i, len(sent), sent[max(0, len(sent)-3):], plog, blank, text[max(0, len(text)-300):])
		}
		return sent
	}
	ran, refused, statements := 0, 0, 0
	for i, text := range corpus {
		var mine []string
		got, err := inspectSeeing(ctx, strings.NewReader(text), func(st *fileStatement) { mine = append(mine, tokensOf(st)) })
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Refusals) > 0 {
			refused++
			continue
		}
		if mustRefuse[text] {
			t.Errorf("file %d: the inspection let through a file it must refuse (read two ways by psql and the server, or a vertical tab between tokens):\n%q", i, text)
			continue
		}
		sent := feed(i, text, got.Blank)
		var theirs []string
		for _, q := range sent[1 : len(sent)-1] {
			if strings.HasSuffix(q, " pg_psql_temporary_savepoint") {
				// psql's own savepoints (ON_ERROR_ROLLBACK).
				continue
			}
			if _, err := parser.Prepare(ctx, "", q, nil); err != nil && strings.Contains(err.Error(), "cannot insert multiple commands") {
				t.Errorf("file %d: psql sent as one text what the server reads as several statements: %q", i, q)
			}
			var one []string
			if _, err := inspectSeeing(ctx, strings.NewReader(q), func(st *fileStatement) { one = append(one, tokensOf(st)) }); err != nil {
				t.Fatal(err)
			}
			switch len(one) {
			case 0:
				// An empty statement (the ";" of the end, alone).
			case 1:
				theirs = append(theirs, one[0])
			default:
				t.Errorf("file %d: psql sent as one text what reads as %d statements: %q", i, len(one), q)
			}
		}
		ran++
		statements += len(mine)
		if len(mine) != len(theirs) {
			t.Errorf("file %d: the inspection read %d statements, psql sent %d:\n%q", i, len(mine), len(theirs), text)
			continue
		}
		for k := range mine {
			if mine[k] != theirs[k] {
				t.Errorf("file %d, statement %d: the inspection read\n%s\npsql sent\n%s", i, k+1, mine[k], theirs[k])
				break
			}
		}
	}
	t.Logf("%d files: %d run through psql (%d statements compared), %d refused", len(corpus), ran, statements, refused)

	// The files with a vertical tab, which the inspection refused above, run
	// through this psql all the same, and each text it sent is parsed by the
	// server: the hidden SELECT is sent on its own by one reader, or read as
	// a statement of its own by the server inside a text psql sent as one,
	// exactly as the versions' rules say (pgVerticalTabFiles), so that each
	// file is read two ways among the admitted clients and servers and the
	// refusal is what keeps them apart.
	version, err := labRunner(dir).Probe(ctx, cmd)
	if err != nil {
		t.Fatalf("the version of psql: %v", err)
	}
	m := regexp.MustCompile(`^psql \(PostgreSQL\) ([0-9]+)\.`).FindStringSubmatch(version)
	if m == nil {
		t.Fatalf("the version of psql: %q", version)
	}
	client, _ := strconv.Atoi(m[1])
	server, _ := strconv.Atoi(strings.SplitN(parser.ParameterStatus("server_version"), ".", 2)[0])
	if client == 0 || server == 0 {
		t.Fatalf("psql %q, server %q", version, parser.ParameterStatus("server_version"))
	}
	for k, c := range pgVerticalTabFiles {
		sent := feed(len(corpus)+k, c.text, nil)
		own, split, n := false, false, 0
		for _, q := range sent[1 : len(sent)-1] {
			if strings.HasSuffix(q, " pg_psql_temporary_savepoint") {
				continue
			}
			n++
			if strings.HasPrefix(strings.TrimSpace(q), "SELECT 'hidden statement'") {
				own = true
			}
			if _, err := parser.Prepare(ctx, "", q, nil); err != nil && strings.Contains(err.Error(), "cannot insert multiple commands") {
				split = true
			}
		}
		wantOwn := c.kind == "inLine" && client >= 17
		wantSplit := !wantOwn && c.kind != "" && server >= 17
		t.Logf("psql %d, server %d, %s: %d queries sent, the hidden SELECT sent on its own %v, a text sent read as several statements %v",
			client, server, c.name, n, own, split)
		if own != wantOwn || split != wantSplit {
			t.Errorf("psql %d, server %d, %s: sent on its own %v (want %v), read as several %v (want %v): %q",
				client, server, c.name, own, wantOwn, split, wantSplit, sent)
		}
	}
	if ran < len(corpus)/2 {
		t.Errorf("only %d of %d files ran: the corpus proves little", ran, len(corpus))
	}
}
