package postgres

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// These tests pin the commands the driver describes for export and import.
// The parts built without a server (the connection's environment and its
// password file, the table pattern, the version checks) are unit tests; Export
// and Import themselves ask the server first (the tables exist, the user's
// rights), so the whole shape of each choice is pinned against the lab's
// engine (TestTransferShapeOfEachChoice).

// shapeArgs writes arguments as texts, a file an argument names as "<name>".
func shapeArgs(args []engine.Arg) []string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		s := a.Text
		if a.File != "" {
			s += "<" + a.File + ">"
		}
		out = append(out, s)
	}
	return out
}

// shapeEnv writes variables as NAME=value, a file a variable names as
// "<name>".
func shapeEnv(env []engine.EnvVar) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		s := e.Name + "=" + e.Value
		if e.File != "" {
			s += "<" + e.File + ">"
		}
		out = append(out, s)
	}
	return out
}

func shapeDiff(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s\n got  %q\n want %q", what, got, want)
	}
}

// The environment of each protection, pinned whole: verify checks the
// certificate against the system's authorities and the host name; encrypt
// only encrypts, and names no root certificate, so that libpq does not turn
// "require" into verify-ca ("SSL Mode Descriptions": "if a root CA file
// exists, the behavior of sslmode=require will be the same as that of
// verify-ca"); off and a socket carry no TLS. A client certificate is never
// offered.
func TestTheClientConnectionOfEachProtection(t *testing.T) {
	const password = "pw"
	head := func(host, auth string) []string {
		return []string{"PGHOST=" + host, "PGPORT=5432", "PGUSER=u", "PGDATABASE=d", "PGPASSFILE=<pgpass>",
			"PGCONNECT_TIMEOUT=10", "PGAPPNAME=celikdbmanager-transfer", "PGCLIENTENCODING=UTF8", "PGREQUIREAUTH=" + auth, "PGGSSENCMODE=disable"}
	}
	const clear, noClear = "password,md5,scram-sha-256", "md5,scram-sha-256"
	cases := []struct {
		name string
		st   settings
		want []string
	}{
		{"verify", settings{host: "db.example", tls: &tls.Config{ServerName: "db.example", MinVersion: tls.VersionTLS12}},
			append(head("db.example", clear), "PGSSLMODE=verify-full", "PGSSLROOTCERT=system", "PGSSLMINPROTOCOLVERSION=TLSv1.2",
				"PGSSLCERTMODE=disable")},
		{"encrypt", settings{host: "db.example", tls: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}},
			append(head("db.example", noClear), "PGSSLMODE=require", "PGSSLMINPROTOCOLVERSION=TLSv1.2", "PGSSLCERTMODE=disable")},
		{"off", settings{host: "db.example"},
			append(head("db.example", noClear), "PGSSLMODE=disable", "PGSSLCERTMODE=disable")},
		{"socket", settings{host: "/run/postgresql"},
			append(head("/run/postgresql", clear), "PGSSLMODE=disable", "PGSSLCERTMODE=disable")},
		// A socket directory with a TLS configuration still carries no TLS.
		{"socket with tls", settings{host: "/run/postgresql", tls: &tls.Config{InsecureSkipVerify: true}},
			append(head("/run/postgresql", clear), "PGSSLMODE=disable", "PGSSLCERTMODE=disable")},
	}
	for _, c := range cases {
		c.st.port, c.st.user, c.st.password = 5432, "u", engine.NewSecret(password)
		s := &session{settings: c.st}
		env, file, err := s.connection("d")
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		shapeDiff(t, c.name, shapeEnv(env), c.want)
		if file.Name != "pgpass" {
			t.Errorf("%s: the password file is named %q", c.name, file.Name)
		}
		for _, e := range env {
			if strings.Contains(e.Value, password) {
				t.Errorf("%s: the password stands in %s", c.name, e.Name)
			}
			if e.Value == "verify-ca" {
				t.Errorf("%s: verify-ca", c.name)
			}
			if c.name == "encrypt" && e.Name == "PGSSLROOTCERT" {
				t.Errorf("encrypt names a root certificate")
			}
		}
	}
}

// The clear-text password exchange is allowed only over a protected
// connection (a socket, or TLS that verifies the server): elsewhere a stand-in
// for the server could ask for the password in clear ("Parameter Key Words",
// require_auth). The challenge exchanges are allowed everywhere; "none" never.
func TestTheClearTextPasswordOnlyOverAProtectedConnection(t *testing.T) {
	for _, c := range []struct {
		st    settings
		clear bool
	}{
		{settings{host: "db.example", tls: &tls.Config{ServerName: "db.example"}}, true},
		{settings{host: "db.example", tls: &tls.Config{InsecureSkipVerify: true}}, false},
		{settings{host: "db.example"}, false},
		{settings{host: "/run/postgresql"}, true},
	} {
		c.st.port, c.st.user = 5432, "u"
		s := &session{settings: c.st}
		env, _, err := s.connection("d")
		if err != nil {
			t.Fatal(err)
		}
		var auth string
		for _, e := range env {
			if e.Name == "PGREQUIREAUTH" {
				auth = e.Value
			}
		}
		methods := strings.Split(auth, ",")
		has := func(m string) bool {
			for _, x := range methods {
				if x == m {
					return true
				}
			}
			return false
		}
		if has("password") != c.clear || !has("scram-sha-256") || !has("md5") || has("none") || strings.HasPrefix(auth, "!") {
			t.Errorf("%s (tls %v): require_auth %q", c.st.host, c.st.tls != nil, auth)
		}
	}
}

// passFileMatch reads one line of a password file as libpq does ("The Password
// File": "Each of the first four fields can be a literal value, or *, which
// matches anything ... If an entry needs to contain : or \, escape this
// character with \"): it returns the password when the line's first four
// fields match the host, port, database and user. A field that is exactly *
// matches anything.
func passFileMatch(line string, values ...string) (string, bool) {
	rest := strings.TrimSuffix(line, "\n")
	for _, v := range values {
		if strings.HasPrefix(rest, "*:") {
			rest = rest[2:]
			continue
		}
		var field strings.Builder
		i := 0
		for ; i < len(rest); i++ {
			if rest[i] == '\\' && i+1 < len(rest) {
				i++
				field.WriteByte(rest[i])
				continue
			}
			if rest[i] == ':' {
				break
			}
			field.WriteByte(rest[i])
		}
		if i >= len(rest) || field.String() != v {
			return "", false
		}
		rest = rest[i+1:]
	}
	var pw strings.Builder
	for i := 0; i < len(rest); i++ {
		if rest[i] == '\\' && i+1 < len(rest) {
			i++
		}
		pw.WriteByte(rest[i])
	}
	return pw.String(), true
}

// passFileAnswer is the password the first line of a password file that
// matches the values gives, as libpq looks it up line by line.
func passFileAnswer(file string, values ...string) (string, bool) {
	for _, line := range strings.SplitAfter(file, "\n") {
		if line == "" {
			continue
		}
		if pw, ok := passFileMatch(line, values...); ok {
			return pw, true
		}
	}
	return "", false
}

// The password file names exactly this host, port, database and user, each
// field escaped (an asterisk too, which alone would match anything), so that
// a program sent to another database, user or server finds no password for
// it. Over a socket it holds a second line for "localhost", the name libpq
// looks a socket in its default directory up by.
func TestThePasswordFileNamesExactlyThisConnection(t *testing.T) {
	const password, user, database = `p\a:s s#`, `u\s:r`, `d\b:x y`
	const tail = `:5433:d\\b\:x y:u\\s\:r:p\\a\:s s#` + "\n"
	for _, c := range []struct {
		host, user, database, want string
	}{
		{"db.example", user, database, "db.example" + tail},
		{"::1", user, database, `\:\:1` + tail},
		{"/run/postgresql", user, database, "/run/postgresql" + tail + "localhost" + tail},
		{"db.example", "*", "*", `db.example:5433:\*:\*:p\\a\:s s#` + "\n"},
	} {
		s := &session{settings: settings{host: c.host, port: 5433, user: c.user, password: engine.NewSecret(password)}}
		_, file, err := s.connection(c.database)
		if err != nil {
			t.Fatal(err)
		}
		text := file.Content.Reveal()
		if text != c.want {
			t.Errorf("%s: the file is %q, want %q", c.host, text, c.want)
		}
		hosts := []string{c.host}
		if strings.HasPrefix(c.host, "/") {
			hosts = append(hosts, "localhost")
		}
		for _, h := range hosts {
			if got, ok := passFileAnswer(text, h, "5433", c.database, c.user); !ok || got != password {
				t.Errorf("%s: the file does not answer its own connection by %s: %v", c.host, h, ok)
			}
		}
		for _, other := range [][4]string{
			{"other", "5433", c.database, c.user},
			{c.host, "5432", c.database, c.user},
			{c.host, "5433", "postgres", c.user},
			{c.host, "5433", c.database, "postgres"},
			{c.host, "5433", `d\b`, c.user},
		} {
			if _, ok := passFileAnswer(text, other[:]...); ok {
				t.Errorf("%s: the file answers %q too", c.host, other)
			}
		}
	}
}

// A line break in the password, the user, the database or the host would
// end the password file's line: the connection is refused, and the refusal
// does not hold the value.
func TestALineBreakInThePasswordFileIsRefused(t *testing.T) {
	for _, bad := range []string{"a\nb", "a\rb", "\n", "a\r\n"} {
		for _, field := range []string{"password", "user", "database", "host"} {
			st := settings{host: "db.example", port: 5432, user: "u", password: engine.NewSecret("pw")}
			database := "d"
			switch field {
			case "password":
				st.password = engine.NewSecret("secret" + bad)
			case "user":
				st.user = "u" + bad
			case "database":
				database = "d" + bad
			case "host":
				st.host = "h" + bad
			}
			s := &session{settings: st}
			env, file, err := s.connection(database)
			if !errors.Is(err, errNewline) {
				t.Errorf("%s %q: %v", field, bad, err)
			}
			if env != nil || file.Content.Reveal() != "" {
				t.Errorf("%s %q: something was described", field, bad)
			}
			if strings.Contains(errNewline.Error(), "secret") {
				t.Errorf("the refusal holds the password")
			}
		}
	}
}

// A table of an export is named by a pattern that matches exactly it: the
// schema and the name each in double quotes, a double quote written twice, so
// that no character of the name is read as a pattern ("psql", "Patterns").
func TestTheTablePatternMatchesOneTable(t *testing.T) {
	for _, c := range [][3]string{
		{"public", "t", `"public"."t"`},
		{`s"x`, `t.*?`, `"s""x"."t.*?"`},
		{"Şema", `a""b`, `"Şema"."a""""b"`},
	} {
		if got := tablePattern(c[0], c[1]); got != c[2] {
			t.Errorf("%q.%q: %s, want %s", c[0], c[1], got, c[2])
		}
	}
}

// The version checks: pg_dump at least the server's major version, psql at
// least 17.6, the first that knows \restrict.
func TestTheVersionChecksArePinned(t *testing.T) {
	if fmt.Sprint(leastLoad) != "[17 6]" {
		t.Errorf("least psql %v", leastLoad)
	}
	check := versionCheck(programDump, []int{17})
	if check.Fix != "postgresql.transfer.fix_client" || fmt.Sprint(check.Args) != "[--version]" {
		t.Errorf("check %+v", check)
	}
	for line, want := range map[string]string{
		"pg_dump (PostgreSQL) 17.12 (Debian 17.12-1)": "17.12",
		"pg_dump (PostgreSQL) 18beta1":                "18",
		"psql (PostgreSQL) 17.12":                     "",
		"xpg_dump (PostgreSQL) 17.12":                 "",
	} {
		got := ""
		if m := regexp.MustCompile(check.Pattern).FindStringSubmatch(line); m != nil {
			got = strings.TrimSuffix(strings.Join(m[1:], "."), ".")
		}
		if got != want {
			t.Errorf("%q read as %q, want %q", line, got, want)
		}
	}
}

// --- The whole shape of each choice, against the lab's engine ---

func shapeRandom() string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func shapeExec(t *testing.T, s engine.Session, scope engine.Path, statements ...string) {
	t.Helper()
	c, err := s.Console(context.Background(), scope)
	if err != nil {
		t.Fatalf("console in %q: %v", scope, err)
	}
	defer c.Close()
	conformance.Exec(t, c, statements...)
}

// TestTransferShapeOfEachChoice pins, against the lab's engine, the command of
// an export for each content, with and without dropping first, with and
// without chosen tables, and the command of an import: the program, every
// argument in order, every variable, the file, the streams and the version
// check.
func TestTransferShapeOfEachChoice(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	open := func(user, pw string) *session {
		t.Helper()
		s, err := New().Open(ctx, network(env, user, tlsEncrypt), password(pw))
		if err != nil {
			t.Fatalf("open as %s: %v", user, err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s.(*session)
	}
	owner := open(env["USER"], env["PASSWORD"])
	db := "cdmtest_shape_" + shapeRandom()
	shapeExec(t, owner, nil, "CREATE DATABASE "+quote(db))
	t.Cleanup(func() { shapeExec(t, owner, nil, "DROP DATABASE IF EXISTS "+quote(db)+" WITH (FORCE)") })
	shapeExec(t, owner, engine.Path{db, "public"}, "CREATE TABLE a (x int)", `CREATE TABLE "b ""q" (x int)`)

	esc := strings.NewReplacer(`\`, `\\`, `:`, `\:`).Replace
	connEnv := func(user, database string) []string {
		return []string{"PGHOST=" + env["PG_HOST"], "PGPORT=" + env["PG_PORT"], "PGUSER=" + user, "PGDATABASE=" + database,
			"PGPASSFILE=<pgpass>", "PGCONNECT_TIMEOUT=10", "PGAPPNAME=celikdbmanager-transfer", "PGCLIENTENCODING=UTF8",
			"PGREQUIREAUTH=md5,scram-sha-256", "PGGSSENCMODE=disable", "PGSSLMODE=require", "PGSSLMINPROTOCOLVERSION=TLSv1.2", "PGSSLCERTMODE=disable"}
	}
	passLine := func(user, pw, database string) string {
		return esc(env["PG_HOST"]) + ":" + env["PG_PORT"] + ":" + esc(database) + ":" + esc(user) + ":" + esc(pw) + "\n"
	}
	checkFile := func(what string, files []engine.CommandFile, want string) {
		t.Helper()
		if len(files) != 1 || files[0].Name != "pgpass" {
			t.Errorf("%s: files %d", what, len(files))
			return
		}
		if files[0].Content.Reveal() != want {
			// The content holds the lab's password: it is not printed.
			t.Errorf("%s: the password file's line differs from host:port:database:user:password", what)
		}
	}

	// What depends on the server's version is taken from it: the least
	// pg_dump is the server's major version (never older than 16), and the
	// import's psql and its time limits are those of loadCheck and
	// importOptions; on the first lab machine (17) and the second (16)
	// alike.
	major := owner.serverMajor()
	if major <= 0 {
		t.Fatalf("the server's version is not read: %q", owner.server.Version)
	}
	wantDump := []int{max(major, 16)}
	wantLoad := []int{17, 6}
	if major > 17 {
		wantLoad = []int{major}
	}
	wantOptions := "-c standard_conforming_strings=on -c statement_timeout=60000 -c idle_in_transaction_session_timeout=60000" +
		" -c client_connection_check_interval=10000"
	if major >= 17 {
		wantOptions += " -c transaction_timeout=60000"
	}

	tables := []engine.Ref{{Path: engine.Path{db, "public"}, Kind: engine.KindTable, Name: "a"},
		{Path: engine.Path{db, "public"}, Kind: engine.KindTable, Name: `b "q`}}
	base := []string{"--no-password", "--format=plain", "--encoding=UTF8", "--no-owner", "--no-privileges",
		"--no-subscriptions", "--lock-wait-timeout=2000"}
	contents := []struct {
		name    string
		content engine.Content
		args    []string
	}{
		{"both", engine.ContentBoth, nil},
		{"structure", engine.ContentStructure, []string{"--schema-only"}},
		{"data", engine.ContentData, []string{"--data-only"}},
	}
	for _, c := range contents {
		for _, drop := range []bool{false, true} {
			for _, chosen := range [][]engine.Ref{nil, tables} {
				name := fmt.Sprintf("%s drop=%v tables=%d", c.name, drop, len(chosen))
				want := append(append([]string{}, base...), c.args...)
				if drop {
					want = append(want, "--clean", "--if-exists")
				}
				if len(chosen) > 0 {
					want = append(want, "--strict-names", `--table="public"."a"`, `--table="public"."b ""q"`)
				}
				cmd, err := owner.Export(ctx, engine.ExportRequest{Database: engine.Path{db}, Tables: chosen, Content: c.content,
					Options: map[string]string{optionDropFirst: strconv.FormatBool(drop)}})
				if err != nil {
					t.Errorf("%s: %v", name, err)
					continue
				}
				if cmd.Program != "pg_dump" || cmd.Input != engine.StreamNone || cmd.Output != engine.StreamFile {
					t.Errorf("%s: program %s, streams %d %d", name, cmd.Program, cmd.Input, cmd.Output)
				}
				shapeDiff(t, name+": args", shapeArgs(cmd.Args), want)
				shapeDiff(t, name+": env", shapeEnv(cmd.Env), connEnv(env["USER"], db))
				checkFile(name, cmd.Files, passLine(env["USER"], env["PASSWORD"], db))
				if fmt.Sprint(cmd.Version.Least) != fmt.Sprint(wantDump) || fmt.Sprint(cmd.Version.Args) != "[--version]" {
					t.Errorf("%s: version check %+v", name, cmd.Version)
				}
				if err := engine.CheckCommand(cmd); err != nil {
					t.Errorf("%s: %v", name, err)
				}
			}
		}
	}

	// The import, as a user with no attribute beyond its database (the lab's
	// plain user, into the database every role may reach).
	plain := open(env["PLAIN_USER"], env["PLAIN_PASSWORD"])
	plan, err := plain.Import(ctx, engine.ImportRequest{Database: engine.Path{"postgres"}, Nonce: "Key123", TimeLimit: time.Minute})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	cmd := plan.Command
	shapeDiff(t, "import args", shapeArgs(cmd.Args), []string{"--no-psqlrc", "--no-password", "--quiet", "--set=ON_ERROR_STOP=1",
		`--command=\restrict Key123`, "--command=BEGIN", "--file=-"})
	importEnv := connEnv(env["PLAIN_USER"], "postgres")
	for i, e := range importEnv {
		if e == "PGAPPNAME=celikdbmanager-transfer" {
			importEnv[i] = "PGAPPNAME=" + importApp("Key123")
		}
	}
	shapeDiff(t, "import env", shapeEnv(cmd.Env), append(importEnv, "PGOPTIONS="+wantOptions))
	if cmd.InputEnd != "\nCOMMIT;\n" {
		t.Errorf("import end %q", cmd.InputEnd)
	}
	checkFile("import", cmd.Files, passLine(env["PLAIN_USER"], env["PLAIN_PASSWORD"], "postgres"))
	if cmd.Program != "psql" || cmd.Input != engine.StreamFile || cmd.Output != engine.StreamLog ||
		fmt.Sprint(cmd.Version.Least) != fmt.Sprint(wantLoad) || !plan.Atomic || plan.User != env["PLAIN_USER"] ||
		plan.Note != "postgresql.transfer.note" || plan.Code != "postgresql.transfer.code" {
		t.Errorf("import plan %s %d %d %v atomic %v user %q note %q code %q", cmd.Program, cmd.Input, cmd.Output,
			cmd.Version.Least, plan.Atomic, plan.User, plan.Note, plan.Code)
	}
	wantSeries := "[]"
	if major <= 16 {
		wantSeries = "[[16 10]]"
	}
	if fmt.Sprint(cmd.Version.Series) != wantSeries {
		t.Errorf("the import's older series %v, want %s", cmd.Version.Series, wantSeries)
	}
	if err := engine.CheckCommand(cmd); err != nil {
		t.Error(err)
	}
	// A key of the wrong shape is refused before anything is described.
	for _, bad := range []string{"", "a b", `x\unrestrict`, strings.Repeat("k", 65)} {
		if _, err := plain.Import(ctx, engine.ImportRequest{Database: engine.Path{"postgres"}, Nonce: bad, TimeLimit: time.Minute}); err == nil {
			t.Errorf("the key %q was taken", bad)
		}
	}
}
