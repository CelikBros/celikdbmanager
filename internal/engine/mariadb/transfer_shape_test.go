package mariadb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// These tests pin the commands the driver describes for export and import.
// What is built without a server (the connection's arguments and the option
// file) is a unit test here and in transfer_test.go; Export and Import ask the
// server first (the database and the tables exist, the user's rights, the
// modes), so the whole shape of each choice is pinned against the lab's engine
// (TestTransferShapeOfEachChoice).

func shapeDiff(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s\n got  %q\n want %q", what, got, want)
	}
}

// The option file carries a password of up to maxPasswordFile bytes, each
// escaped character included, in one line the client reads whole (a line of
// at most 4096 bytes, mysys); a user name and a socket path with spaces and
// quotes stay one argument each, which no shell reads.
func TestTheOptionFileCarriesTheLongestPassword(t *testing.T) {
	for _, pw := range []string{strings.Repeat(`\`, maxPasswordFile), strings.Repeat(`"`, maxPasswordFile), strings.Repeat("x", maxPasswordFile)} {
		s := &session{settings: settings{network: "unix", address: "/run/my sql/'s\".sock", user: `a b'"c`, password: engine.NewSecret(pw)}}
		args, file, err := s.settings.clientArgs("")
		if err != nil {
			t.Fatalf("a password of %d bytes is refused: %v", len(pw), err)
		}
		content := file.Content.Reveal()
		line := strings.Split(content, "\n")[1]
		if len(line) >= 4096 || !strings.HasPrefix(content, "[client]\npassword=\"") || strings.Count(content, "\n") != 2 {
			t.Errorf("the option file's password line is %d bytes", len(line))
		}
		got := argTexts(args)
		if want := `--defaults-file=<options> --user=a b'"c --protocol=SOCKET --socket=/run/my sql/'s".sock --skip-ssl`; got != want {
			t.Errorf("args %s, want %s", got, want)
		}
		if len(args) != 5 {
			t.Errorf("%d arguments", len(args))
		}
	}
	s := &session{settings: settings{network: "tcp", address: "h:1", user: "u", password: engine.NewSecret(strings.Repeat("x", maxPasswordFile+1))}}
	if _, _, err := s.settings.clientArgs(""); !errors.Is(err, errOptionFile) {
		t.Errorf("a password over the bound: %v", err)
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
// an export for each content, with and without dropping first, routines and
// events, with and without chosen tables, over the socket and over TLS, and
// the command of an import: the program, every argument in order, no variable
// of its own, the option file, the streams and the version check.
func TestTransferShapeOfEachChoice(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	open := func(target engine.Target) *session {
		t.Helper()
		s, err := New().Open(ctx, target, password(env["PASSWORD"]))
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s.(*session)
	}
	sock := open(socket(env, env["USER"]))
	db := "cdmtest_shape_" + shapeRandom()
	shapeExec(t, sock, nil, "CREATE DATABASE "+quote(db))
	t.Cleanup(func() { shapeExec(t, sock, nil, "DROP DATABASE IF EXISTS "+quote(db)) })
	shapeExec(t, sock, engine.Path{db}, "CREATE TABLE a (x int)", "CREATE TABLE `b -q` (x int)")
	tls := open(network(env, env["USER"], tlsEncrypt))

	option := `[client]` + "\npassword=\"" + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(env["PASSWORD"]) + "\"\n"
	checkFile := func(what string, files []engine.CommandFile) {
		t.Helper()
		if len(files) != 1 || files[0].Name != "options" {
			t.Errorf("%s: files %d", what, len(files))
			return
		}
		if files[0].Content.Reveal() != option {
			// The content holds the lab's password: it is not printed.
			t.Errorf("%s: the option file differs from its [client] password line", what)
		}
	}
	connections := map[string][]string{
		"socket": {"--defaults-file=<options>", "--user=" + env["USER"], "--protocol=SOCKET", "--socket=" + env["MARIADB_SOCKET"], "--skip-ssl"},
		"tls": {"--defaults-file=<options>", "--user=" + env["USER"], "--protocol=TCP", "--host=" + env["MARIADB_HOST"],
			"--port=" + env["MARIADB_PORT"], "--ssl", "--skip-ssl-verify-server-cert", "--plugin-dir=<options>"},
	}
	sessions := map[string]*session{"socket": sock, "tls": tls}
	fixed := []string{"--single-transaction", "--hex-blob", "--default-character-set=utf8mb4", "--no-tablespaces", "--skip-dump-date"}
	contents := []struct {
		name    string
		content engine.Content
		args    []string
	}{
		{"both", engine.ContentBoth, nil},
		{"structure", engine.ContentStructure, []string{"--no-data"}},
		{"data", engine.ContentData, []string{"--no-create-info", "--skip-triggers", "--skip-routines", "--skip-events"}},
	}
	tables := []engine.Ref{{Path: engine.Path{db}, Kind: engine.KindTable, Name: "a"}, {Path: engine.Path{db}, Kind: engine.KindTable, Name: "b -q"}}
	count := 0
	for via, s := range sessions {
		for _, c := range contents {
			for _, drop := range []bool{false, true} {
				for _, routines := range []bool{false, true} {
					for _, events := range []bool{false, true} {
						for _, chosen := range [][]engine.Ref{nil, tables} {
							name := fmt.Sprintf("%s %s drop=%v routines=%v events=%v tables=%d", via, c.name, drop, routines, events, len(chosen))
							want := append(append([]string{}, connections[via]...), fixed...)
							if !drop {
								want = append(want, "--skip-add-drop-table")
							}
							if routines {
								want = append(want, "--routines")
							}
							if events {
								want = append(want, "--events")
							}
							want = append(append(want, c.args...), "--", db)
							if len(chosen) > 0 {
								want = append(want, "a", "b -q")
							}
							cmd, err := s.Export(ctx, engine.ExportRequest{Database: engine.Path{db}, Tables: chosen, Content: c.content,
								Options: map[string]string{optionDropFirst: strconv.FormatBool(drop), optionRoutines: strconv.FormatBool(routines),
									optionEvents: strconv.FormatBool(events)}})
							if err != nil {
								t.Fatalf("%s: %v", name, err)
							}
							shapeDiff(t, name, shapeArgs(cmd.Args), want)
							if cmd.Program != "mariadb-dump" || len(cmd.Env) != 0 || cmd.Input != engine.StreamNone || cmd.Output != engine.StreamFile ||
								fmt.Sprint(cmd.Version.Least) != "[11 4 2]" {
								t.Errorf("%s: program %s, env %d, streams %d %d, least %v", name, cmd.Program, len(cmd.Env), cmd.Input, cmd.Output, cmd.Version.Least)
							}
							checkFile(name, cmd.Files)
							if err := engine.CheckCommand(cmd); err != nil {
								t.Errorf("%s: %v", name, err)
							}
							count++
						}
					}
				}
			}
		}
	}
	if count != 96 {
		t.Errorf("%d shapes", count)
	}

	// The lab's account holds its rights on a pattern of databases, which an
	// import does not run as; the plain account, given every right on this
	// database alone, does.
	if _, err := sock.Import(ctx, engine.ImportRequest{Database: engine.Path{db}, Nonce: "Key123", TimeLimit: time.Minute}); engine.CodeOf(err) != engine.CodePrivileged {
		t.Errorf("an import as an account with rights on a pattern of databases: %v", err)
	}
	plainUser := "'" + env["PLAIN_USER"] + "'@'%'"
	asRoot(t, env, "GRANT ALL ON "+quote(likeEscaped(db))+".* TO "+plainUser)
	t.Cleanup(func() { asRoot(t, env, "REVOKE ALL ON "+quote(likeEscaped(db))+".* FROM "+plainUser) })
	plain, err := New().Open(ctx, socket(env, env["PLAIN_USER"]), password(env["PLAIN_PASSWORD"]))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = plain.Close() })
	plan, err := plain.(*session).Import(ctx, engine.ImportRequest{Database: engine.Path{db}, Nonce: "Key123", TimeLimit: time.Minute})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	cmd := plan.Command
	want := []string{"--defaults-file=<options>", "--user=" + env["PLAIN_USER"], "--protocol=SOCKET", "--socket=" + env["MARIADB_SOCKET"],
		"--skip-ssl", "--batch", "--sandbox", "--binary-mode", "--local-infile=0", "--default-character-set=utf8mb4", "--database=" + db,
		"--init-command=SET SESSION max_statement_time=60.000, @celikdbmanager_import=GET_LOCK('" + importTag("Key123") + "', 0)", "--skip-reconnect"}
	shapeDiff(t, "import", shapeArgs(cmd.Args), want)
	if len(cmd.Files) != 1 || cmd.Files[0].Name != "options" ||
		cmd.Files[0].Content.Reveal() != `[client]`+"\npassword=\""+strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(env["PLAIN_PASSWORD"])+"\"\n" {
		// The content holds the lab's password: it is not printed.
		t.Errorf("import: the option file differs from its [client] password line")
	}
	if cmd.Program != "mariadb" || len(cmd.Env) != 0 || cmd.Input != engine.StreamFile || cmd.Output != engine.StreamLog ||
		fmt.Sprint(cmd.Version.Least) != "[11 4 2]" || plan.Atomic || plan.User != env["PLAIN_USER"] ||
		plan.Note != "mariadb.transfer.note" || plan.Code != "mariadb.transfer.code" {
		t.Errorf("import plan %s env %d streams %d %d least %v atomic %v user %q note %q code %q", cmd.Program, len(cmd.Env), cmd.Input,
			cmd.Output, cmd.Version.Least, plan.Atomic, plan.User, plan.Note, plan.Code)
	}
	if err := engine.CheckCommand(cmd); err != nil {
		t.Error(err)
	}
}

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
