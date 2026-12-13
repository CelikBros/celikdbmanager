package mariadb

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	mrand "math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/transfer"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The differential test of the readings: the mariadb client, run as the
// import runs it, with --verbose prints each text before it sends it, between
// two lines of fourteen dashes ("mariadb Command-Line Client": --verbose;
// com_go and com_print of client/mysql.cc, MariaDB 11.8), and --force keeps it
// going after an error, so that every text of the file is sent. For every file
// the inspection does not refuse, the texts the client sent must be, one for
// one, the texts the inspection read: as many, and each the same tokens.

// diffRoot runs statements as the lab's MariaDB root, through the socket, on
// standard input.
func diffRoot(t *testing.T, env map[string]string, statements string) {
	t.Helper()
	cmd := exec.Command("mariadb", "-S", env["MARIADB_SOCKET"], "-u", "root")
	cmd.Stdin = strings.NewReader(statements)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("as root: %v: %s", err, out)
	}
}

func diffRandom() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// tokensOf is a text's tokens as the server's reading cuts them, as one text
// to compare.
func tokensOf(text string) string {
	l := &lexer{s: text, m: mode{backslashes: true}}
	var b strings.Builder
	for {
		t, ok := l.next()
		if !ok {
			return b.String()
		}
		fmt.Fprintf(&b, "%d%q ", t.kind, text[t.start:t.end])
	}
}

// blankLines is text with the lines of blank fed as the core feeds them.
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

// echoedTexts are the texts the client printed before sending them.
func echoedTexts(out string) []string {
	const mark = "--------------\n"
	var texts []string
	for {
		i := strings.Index(out, mark)
		if i < 0 || i > 0 && out[i-1] != '\n' {
			if i < 0 {
				return texts
			}
			out = out[i+len(mark):]
			continue
		}
		out = out[i+len(mark):]
		j := strings.Index(out, "\n"+mark)
		if j < 0 {
			return append(texts, out)
		}
		texts = append(texts, out[:j])
		out = out[j+1+len(mark):]
	}
}

// mariaCorpusHostile are files of the earlier findings, and others that came
// near a desync: each is either refused or read as the client reads it.
var mariaCorpusHostile = []string{
	"CREATE TABLE t (`begin` int, a int);\nDELIMITER ;;\nINSERT INTO t (begin, a) VALUES (1,1); CREATE TRIGGER tr BEFORE INSERT ON t FOR EACH ROW SET NEW.a = 2; " +
		"DROP TABLE v; CREATE TABLE hidden (a int);;\nDELIMITER ;\n",
	"DELIMITER ;;\nSET @@SESSION.`sql_mode` = 'NO_BACKSLASH_ESCAPES'; CREATE TABLE a (b int);;\nDELIMITER ;\n",
	"CREATE TABLE t (a varchar(100));\nSET @a = @@sql_mode;\nINSERT INTO t SELECT@a:='NO_BACKSLASH_ESCAPES';\nSET sql_mode = @a;\n" +
		"INSERT INTO t VALUES ('\\'); DROP DATABASE victim; -- ');\n",
	"CREATE TABLE t (a int);\nCREATE TRIGGER tr BEFORE INSERT ON t FOR EACH ROW INSERT INTO victim.v VALUES (NEW.a);\nINSERT INTO t VALUES (1);\n",
	"CREATE TABLE t (a int);\nINSERT INTO t SELECT a FROM victim.v;\n",
	"CREATE TABLE t (a text);\nINSERT INTO t VALUES ('a;b'), (\"c;d\"), ('e\\';f'), ('g'';h');\n",
	"CREATE TABLE t (a text); # a ; comment\nINSERT INTO t VALUES ('-- ;'); -- ;\n/* ; */ INSERT INTO t VALUES ('/* ; */');\n",
	"CREATE TABLE t (a int) /*!50100 COMMENT 'x;y' */;\nINSERT INTO t VALUES (1)/*! , (2) */;\n",
	"CREATE TABLE t (a text);\r\nINSERT INTO t VALUES ('\r\n;');\r\n",
	"DELIMITER ;;\nCREATE PROCEDURE p() BEGIN SELECT 1; SELECT 2; END;;\nDELIMITER ;\nCREATE TABLE t (`end` int);\n",
	"DELIMITER //\nBEGIN NOT ATOMIC SELECT 1; SELECT 2; END//\nDELIMITER ;\n",
}

// mariaGenerated makes n files from a seeded generator: statements of the
// grammar's kinds with quotes, comments, executed comments, delimiters, long
// lines, carriage returns, and BEGIN and END as names.
func mariaGenerated(seed uint64, n int) []string {
	r := mrand.New(mrand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	pick := func(xs ...string) string { return xs[r.IntN(len(xs))] }
	str := func() string {
		switch r.IntN(7) {
		case 0:
			return "'" + pick("a", ";", "it''s", "--x", "/*", "#", "\\\\", "begin", "end;", ";;", "//") + "'"
		case 1:
			return "'" + pick("\\'", "a\\';b", "\\n;", "\\\"") + "'"
		case 2:
			return "\"" + pick("a", ";", "x\"\"y", "'") + "\""
		case 3:
			return "'" + strings.Repeat(pick("x", ";", "'' "), 1+r.IntN(70000)) + "'"
		case 4:
			return "_binary '" + pick("a", ";") + "'"
		case 5:
			return "'line\n;next\r\nmore'"
		default:
			return strconv.Itoa(r.IntN(1000))
		}
	}
	space := func() string {
		return pick(" ", "\n", "\r\n", " -- a ; comment\n", " # c ;\n", " /* ; */ ", "\t", " /*!40101 */ ")
	}
	name := func(i int) string {
		return pick("t"+strconv.Itoa(i), "`begin"+strconv.Itoa(i)+"`", "`end"+strconv.Itoa(i)+"`", "`a;b"+strconv.Itoa(i)+"`", "`x``y"+strconv.Itoa(i)+"`")
	}
	var files []string
	for range n {
		var b strings.Builder
		for i := range 1 + r.IntN(3) {
			t := name(i)
			b.WriteString("CREATE TABLE" + space() + t + " (" + pick("`begin`", "`end`", "a") + " text," + space() + "b int);" + pick("\n", "\r\n", " ", "\n\n"))
			for range r.IntN(4) {
				switch r.IntN(6) {
				case 0, 1, 2:
					b.WriteString("INSERT INTO " + t + " VALUES (" + str() + "," + space() + strconv.Itoa(r.IntN(100)) + ")" + pick("", ", ("+str()+", -1)") + ";" + space())
				case 3:
					d := pick(";;", "//", "$$")
					b.WriteString("\nDELIMITER " + d + "\n" + pick(
						"CREATE PROCEDURE p"+strconv.Itoa(r.IntN(1000))+"() BEGIN SELECT 1; SELECT "+str()+"; END",
						"CREATE TRIGGER tr"+strconv.Itoa(r.IntN(1000))+" BEFORE INSERT ON "+t+" FOR EACH ROW BEGIN SET NEW.b = 1; END",
						"CREATE FUNCTION f"+strconv.Itoa(r.IntN(1000))+"() RETURNS int DETERMINISTIC BEGIN DECLARE x INT DEFAULT 0; RETURN x; END",
						"BEGIN NOT ATOMIC DECLARE x INT; SET x = 1; END",
						"INSERT INTO "+t+" VALUES ("+str()+", 1)") + d + "\nDELIMITER ;\n")
				case 4:
					b.WriteString("/*!40101 SET @saved = @@character_set_client */;\n")
				case 5:
					b.WriteString("CREATE INDEX i" + strconv.Itoa(r.IntN(1000)) + " ON " + t + " (b);" + space())
				}
			}
		}
		if r.IntN(4) == 0 {
			b.WriteString("CREATE TABLE last (a int)")
		}
		files = append(files, b.String())
	}
	return files
}

func TestTheClientSendsWhatTheInspectionRead(t *testing.T) {
	env := lab(t)
	if runtime.GOOS != "linux" {
		t.Skip("the lab's client programs run on Linux")
	}
	ctx := context.Background()

	// The dump tool's own output for the conformance fixture, and the one
	// kept from the lab.
	admin, err := New().Open(ctx, socket(env, env["USER"]), password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	prepare(t, admin)
	t.Cleanup(func() { execIn(t, admin, nil, "DROP DATABASE IF EXISTS "+fixtureDatabase) })
	var dumps []string
	for _, content := range []engine.Content{engine.ContentBoth, engine.ContentStructure, engine.ContentData} {
		cmd, err := admin.(engine.Transfers).Export(ctx, engine.ExportRequest{Database: engine.Path{fixtureDatabase}, Content: content})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := (transfer.LocalRunner{Dir: t.TempDir()}).Run(ctx, cmd, nil, &out, func(string) {}); err != nil {
			t.Fatalf("the dump: %v", err)
		}
		dumps = append(dumps, out.String())
	}
	kept, err := os.ReadFile(filepath.Join("testdata", "dump-11.8.9.sql"))
	if err != nil {
		t.Fatal(err)
	}
	dumps = append(dumps, string(kept))

	// The import's account: the lab's plain user, with every right on the
	// database alone.
	db := "cdmtest_diff_" + diffRandom()
	pattern := strings.NewReplacer(`_`, `\_`, `%`, `\%`).Replace(db)
	diffRoot(t, env, "CREATE DATABASE "+db+" CHARACTER SET utf8mb4;\nGRANT ALL PRIVILEGES ON `"+pattern+"`.* TO '"+env["PLAIN_USER"]+"'@'%';\n")
	t.Cleanup(func() {
		diffRoot(t, env, "REVOKE ALL PRIVILEGES ON `"+pattern+"`.* FROM '"+env["PLAIN_USER"]+"'@'%';\nDROP DATABASE IF EXISTS "+db+";\n")
	})
	s, err := New().Open(ctx, socket(env, env["PLAIN_USER"]), password(env["PLAIN_PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	plan, err := s.(engine.Transfers).Import(ctx, engine.ImportRequest{Database: engine.Path{db}, Nonce: "k" + diffRandom(), TimeLimit: time.Minute})
	if err != nil {
		t.Fatalf("the import's plan: %v", err)
	}
	version, ok := versionID(s.(*session).server.Version)
	if !ok {
		t.Fatalf("version %q", s.(*session).server.Version)
	}
	set := inspectSettings{version: version, account: env["PLAIN_USER"] + "@%", database: db, visible: []string{db, "information_schema"}}
	cmd := plan.Command
	cmd.Args = append(append([]engine.Arg{}, cmd.Args...), engine.Arg{Text: "--force"}, engine.Arg{Text: "--verbose"})
	cmd.Output = engine.StreamFile
	dir := t.TempDir()

	corpus := append(append(append([]string{}, dumps...), mariaCorpusHostile...), mariaGenerated(20261206, 400)...)
	ran, refused, texts := 0, 0, 0
	for i, text := range corpus {
		var mine []string
		got, err := inspectSending(ctx, strings.NewReader(text), set, func(s string) { mine = append(mine, tokensOf(s)) })
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Refusals) > 0 {
			refused++
			continue
		}
		// Each file into the database as it was made.
		diffRoot(t, env, "DROP DATABASE "+db+";\nCREATE DATABASE "+db+" CHARACTER SET utf8mb4;\n")
		var out bytes.Buffer
		rctx, cancel := context.WithTimeout(ctx, time.Minute)
		err = transfer.LocalRunner{Dir: dir}.Run(rctx, cmd, strings.NewReader(blankLines(text, got.Blank)), &out, func(string) {})
		late := rctx.Err()
		cancel()
		if late != nil {
			t.Fatalf("file %d: the client did not end: %v", i, err)
		}
		var theirs []string
		for _, e := range echoedTexts(out.String()) {
			if strings.TrimSpace(e) != "" {
				theirs = append(theirs, tokensOf(e))
			}
		}
		var nonEmpty []string
		for _, m := range mine {
			if m != "" {
				nonEmpty = append(nonEmpty, m)
			}
		}
		ran++
		texts += len(nonEmpty)
		if len(nonEmpty) != len(theirs) {
			t.Errorf("file %d: the inspection read %d texts, the client sent %d:\n%q\n%q", i, len(nonEmpty), len(theirs), text, out.String())
			continue
		}
		for k := range nonEmpty {
			if nonEmpty[k] != theirs[k] {
				t.Errorf("file %d, text %d: the inspection read\n%s\nthe client sent\n%s", i, k+1, nonEmpty[k], theirs[k])
				break
			}
		}
	}
	t.Logf("%d files: %d run through the client (%d texts compared), %d refused", len(corpus), ran, texts, refused)
	if ran < len(corpus)/2 {
		t.Errorf("only %d of %d files ran: the corpus proves little", ran, len(corpus))
	}
}
