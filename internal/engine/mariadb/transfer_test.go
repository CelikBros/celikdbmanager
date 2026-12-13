package mariadb

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

func argTexts(args []engine.Arg) string {
	var out []string
	for _, a := range args {
		s := a.Text
		if a.File != "" {
			s += "<" + a.File + ">"
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

func TestTheClientReachesTheServerAsTheSession(t *testing.T) {
	const password = `p"a\ss #'w x `
	fp := strings.Repeat("0a", 32)
	cases := []struct {
		st   settings
		want string
	}{
		{settings{network: "tcp", address: "127.0.0.1:53306", user: "u", tls: &tls.Config{}},
			"--defaults-file=<options> --user=u --protocol=TCP --host=127.0.0.1 --port=53306 --ssl --ssl-verify-server-cert --ssl-fp=" + fp + " --plugin-dir=<options>"},
		{settings{network: "tcp", address: "[::1]:3306", user: "u", tls: &tls.Config{InsecureSkipVerify: true}},
			"--defaults-file=<options> --user=u --protocol=TCP --host=::1 --port=3306 --ssl --skip-ssl-verify-server-cert --plugin-dir=<options>"},
		{settings{network: "tcp", address: "db.example:3306", user: "u"},
			"--defaults-file=<options> --user=u --protocol=TCP --host=db.example --port=3306 --skip-ssl --plugin-dir=<options>"},
		{settings{network: "unix", address: "/run/mysqld/mysqld.sock", user: "u"},
			"--defaults-file=<options> --user=u --protocol=SOCKET --socket=/run/mysqld/mysqld.sock --skip-ssl"},
	}
	for _, c := range cases {
		c.st.password = engine.NewSecret(password)
		pin := ""
		if c.st.pinned() {
			pin = fp
		}
		args, file, err := c.st.clientArgs(pin)
		if err != nil {
			t.Fatal(err)
		}
		if got := argTexts(args); got != c.want {
			t.Errorf("args\n%s\nwant\n%s", got, c.want)
		}
		if strings.Contains(argTexts(args), "p\"a") || file.Name != "options" {
			t.Errorf("the password is in an argument, or the file is misnamed")
		}
		if got, want := file.Content.Reveal(), "[client]\npassword=\"p\\\"a\\\\ss #'w x \"\n"; got != want {
			t.Errorf("option file %q, want %q", got, want)
		}
	}
	for _, bad := range []string{"a\nb", "a\rb", "a\x00b", strings.Repeat("x", maxPasswordFile+1)} {
		st := settings{network: "tcp", address: "h:1", user: "u", password: engine.NewSecret(bad)}
		if _, _, err := st.clientArgs(""); !errors.Is(err, errOptionFile) {
			t.Errorf("%q: %v", bad[:1], err)
		}
		if err := errOptionFile.Error(); strings.Contains(err, bad) {
			t.Errorf("the error holds the password")
		}
	}
}

func TestTheVersionLineIsRead(t *testing.T) {
	for program, lines := range map[string]map[string]string{
		programDump: {
			"mariadb-dump from 11.8.3-MariaDB, client 10.19 for debian-linux-gnu (x86_64)":          "11.8.3",
			"/usr/bin/mariadb-dump from 11.8.9-MariaDB, client 10.20 for debian-linux-gnu (x86_64)": "11.8.9",
			"/usr/bin/mariadb-dumpx from 11.8.9-MariaDB":                                            "",
			"/usr/local/bin/mariadb-dump from 11.8.9-MariaDB":                                       "11.8.9",
			// What the runner starts is a program by its whole path, or
			// by its name: no other text before the name is taken.
			"warning: see /mariadb-dump from 11.8.9-MariaDB":                                 "",
			"usr/bin/mariadb-dump from 11.8.9-MariaDB":                                       "",
			"/a b/mariadb-dump from 11.8.9-MariaDB":                                          "",
			"x: /usr/bin/mariadb-dump from 11.8.9-MariaDB":                                   "",
			"/usr/bin/mariadb-dump: from 11.8.9-MariaDB":                                     "",
			"mariadb-dump.from 11.8.9-MariaDB":                                               "",
			"mariadb-dump  Ver 10.19 Distrib 10.11.6-MariaDB, for debian-linux-gnu (x86_64)": "10.11.6",
			"mysqldump  Ver 8.0.36 for Linux on x86_64 (MySQL Community Server - GPL)":       "",
		},
		programLoad: {
			"mariadb from 11.8.3-MariaDB, client 15.2 for debian-linux-gnu (x86_64) using  EditLine wrapper":   "11.8.3",
			"mariadb  Ver 15.1 Distrib 10.11.6-MariaDB, for debian-linux-gnu (x86_64) using  EditLine wrapper": "10.11.6",
			"mariadb-dump from 11.8.3-MariaDB": "",
			"/usr/bin/mariadb from 11.8.9-MariaDB, client 15.2 for debian-linux-gnu (x86_64) using  EditLine wrapper": "11.8.9",
			"/usr/bin/mariadb-dump from 11.8.9-MariaDB":                                                               "",
		},
	} {
		check := versionCheck(program, true)
		re := regexp.MustCompile(check.Pattern)
		for line, want := range lines {
			got := ""
			if m := re.FindStringSubmatch(line); m != nil {
				got = strings.Join(m[1:], ".")
			}
			if got != want {
				t.Errorf("%s: %q read as %q, want %q", program, line, got, want)
			}
		}
		if fmt.Sprint(check.Least) != "[11 4 2]" || check.Fix == "" {
			t.Errorf("least %v, fix %q", check.Least, check.Fix)
		}
	}
}

func TestTheFormsShipTheirTexts(t *testing.T) {
	var d Driver
	texts := d.Texts()
	for _, f := range d.ExportForm() {
		for _, lang := range []string{"en", "tr"} {
			if texts[lang][f.Label] == "" || texts[lang][f.Help] == "" {
				t.Errorf("%s: %s has no text", lang, f.Key)
			}
		}
	}
	for _, key := range []engine.Text{"mariadb.transfer.fix_client", "mariadb.transfer.fix_client_network", "mariadb.transfer.fix_client_verified", "mariadb.transfer.note"} {
		if texts["en"][key] == "" || texts["tr"][key] == "" {
			t.Errorf("%s has no text", key)
		}
	}
	if len(transferTexts["en"]) != len(transferTexts["tr"]) {
		t.Errorf("the languages hold different texts")
	}
}

// mariadb-dump finds no database to write the events of when the name holds
// what a string escape changes.
func TestEventsAreWrittenOnlyForNamesTheDumpFinds(t *testing.T) {
	for name, want := range map[string]bool{
		"shop": true, "a `b` c": true, "ç ğ x": true, "a;b": true,
		"a'b": false, `a"b`: false, `a\b`: false, "a\x00b": false, "a\nb": false, "a\rb": false, "a\x1ab": false,
	} {
		if got := eventsDumpable(name); got != want {
			t.Errorf("%q: %v, want %v", name, got, want)
		}
	}
	if errEventsName.Code != engine.CodeNotSupported {
		t.Errorf("code %s", errEventsName.Code)
	}
}

// A stop whose client connection did not end says that what it runs runs on
// (not_stopped), never that it was stopped or that a time limit stopped it.
func TestAStopThatDidNotEndTheClientSaysSo(t *testing.T) {
	if engine.CodeOf(errImportRunsOn) != engine.CodeNotStopped || errImportRunsOn.Message == "" {
		t.Errorf("the answer of a stop that did not end the client: %v", errImportRunsOn)
	}
}

// Under TLS verified the client is held to the certificate the session
// verified, by a SHA-256 fingerprint in lower-case hex, and never described
// without one; no other way is given a fingerprint.
func TestTheClientIsHeldToTheCertificateTheSessionVerified(t *testing.T) {
	st := settings{network: "tcp", address: "127.0.0.1:3306", user: "u", tls: &tls.Config{}, password: engine.NewSecret("p")}
	good := fingerprintOf([]byte("a certificate"))
	args, _, err := st.clientArgs(good)
	if err != nil || !strings.Contains(argTexts(args), " --ssl --ssl-verify-server-cert --ssl-fp="+good+" ") ||
		strings.Contains(argTexts(args), "--ssl-ca") || strings.Contains(argTexts(args), "--skip-ssl-verify-server-cert") {
		t.Fatalf("%v: %s", err, argTexts(args))
	}
	for _, bad := range []string{"", strings.ToUpper(good), good[:40], good + "00", good[:63] + "g", strings.Repeat("0a:", 31) + "0a"} {
		if _, _, err := st.clientArgs(bad); !errors.Is(err, errNoFingerprint) {
			t.Errorf("verified with the fingerprint %q: %v", bad, err)
		}
	}
	// TLS not verified, no TLS, and the socket are never given one.
	for _, other := range []settings{
		{network: "tcp", address: "127.0.0.1:3306", user: "u", tls: &tls.Config{InsecureSkipVerify: true}},
		{network: "tcp", address: "127.0.0.1:3306", user: "u"},
		{network: "unix", address: "/run/mysqld/mysqld.sock", user: "u", tls: &tls.Config{}},
	} {
		other.password = engine.NewSecret("p")
		if other.pinned() {
			t.Errorf("%+v is pinned", other)
		}
		if _, _, err := other.clientArgs(good); !errors.Is(err, errNoFingerprint) {
			t.Errorf("a fingerprint where TLS is not verified: %v", err)
		}
		args, _, err := other.clientArgs("")
		if err != nil || strings.Contains(argTexts(args), "--ssl-fp") || strings.Contains(argTexts(args), "--ssl-ca") {
			t.Errorf("%v: %s", err, argTexts(args))
		}
	}
	// The session never reads a fingerprint where it does not pin one.
	if _, err := (&session{settings: settings{network: "unix", address: "/s", user: "u"}}).serverFingerprint(context.Background()); !errors.Is(err, errNoFingerprint) {
		t.Errorf("a fingerprint read over the socket: %v", err)
	}
}
