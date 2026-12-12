package mariadb

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// TestTheAccountStatementAsTheServerWritesIt proves on a private server how
// the server writes SHOW CREATE USER under each sql_mode that changes quoting
// (ANSI_QUOTES, NO_BACKSLASH_ESCAPES), for accounts whose names hold a
// backslash and every quote, and that accountTokens reads each as the
// account it is, or refuses it. Then, with each mode as the server's global
// one (which a new connection starts with), a sign-in over the socket as the
// account of a password alone passes, and as the account of a password OR
// unix_socket is refused, with the right password.
func TestTheAccountStatementAsTheServerWritesIt(t *testing.T) {
	sv := privateServerNamed(t, "cdmtest_acct_")
	ctx := context.Background()
	pwA, pwB := throwawayPassword(), throwawayPassword()
	// The names, as written in a string under the server's default mode:
	// a backslash, a single quote, a double quote and a backtick.
	const nameA, nameB, nameC = `cdm\\a\'"` + "`", `cdm\\b\'"` + "`", `cdm\\c\'"` + "`"
	sv.root(t,
		"CREATE USER '"+nameA+"'@'localhost' IDENTIFIED VIA mysql_native_password USING PASSWORD('"+pwA+"') OR unix_socket",
		"CREATE USER '"+nameB+"'@'localhost' IDENTIFIED BY '"+pwB+"'",
		"CREATE USER '"+nameC+"'@'local\\\\host' IDENTIFIED VIA unix_socket REQUIRE SUBJECT 'x\\\\y\\'z\"w' AND ISSUER 'p''q'")
	plain := func(name string) string { return strings.NewReplacer(`\\`, `\`, `\'`, `'`).Replace(name) }
	userA, userB, userC := plain(nameA), plain(nameB), plain(nameC)

	cfg := mysql.NewConfig()
	cfg.Net, cfg.Addr, cfg.User, cfg.Passwd = "unix", sv.socket, sv.admin, sv.pw
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(connector)
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	account := func(user, host string) string {
		return "`" + strings.ReplaceAll(user, "`", "``") + "`@`" + host + "`"
	}

	modes := []string{"STRICT_TRANS_TABLES", "ANSI_QUOTES", "NO_BACKSLASH_ESCAPES", "ANSI_QUOTES,NO_BACKSLASH_ESCAPES"}
	for _, m := range modes {
		if _, err := conn.ExecContext(ctx, "SET SESSION sql_mode = '"+m+"'"); err != nil {
			t.Fatal(err)
		}
		for _, cs := range []struct {
			user, host string
			methods    []string
			// refusable: a refusal is a right answer too (the reader is
			// not sure of a backslash in a string under
			// NO_BACKSLASH_ESCAPES).
			refusable bool
		}{
			{userA, "localhost", []string{"mysql_native_password", "unix_socket"}, false},
			{userB, "localhost", []string{"mysql_native_password"}, false},
			{userC, `local\host`, []string{"unix_socket"}, strings.Contains(m, "NO_BACKSLASH_ESCAPES")},
		} {
			var statement string
			if err := conn.QueryRowContext(ctx, "SHOW CREATE USER "+account(cs.user, cs.host)).Scan(&statement); err != nil {
				t.Fatal(err)
			}
			t.Logf("under %s: %s", m, hashes.ReplaceAllString(statement, "'<hash>'"))
			methods, ok := identifiedMethods(statement, modeOf(m))
			if !ok && cs.refusable {
				t.Logf("  not read, refused")
				continue
			}
			if !ok || !slices.Equal(methods, cs.methods) {
				t.Errorf("under %s: read %q %v, want %q", m, methods, ok, cs.methods)
			}
		}
	}

	d := New()
	socketAs := func(user string) engine.Target {
		return engine.Target{Driver: ID, Values: map[string]string{fieldVia: viaSocket, fieldSocket: sv.socket, fieldUser: user}}
	}
	original := sv.root(t, "SELECT @@GLOBAL.sql_mode")
	defer sv.root(t, "SET GLOBAL sql_mode = '"+original+"'")
	for _, m := range modes {
		sv.root(t, "SET GLOBAL sql_mode = '"+m+"'")
		s, err := d.Open(ctx, socketAs(userB), password(pwB))
		if err != nil {
			t.Errorf("under %s, a password alone on the socket: %v", m, err)
		} else {
			_ = s.Close()
		}
		s, err = d.Open(ctx, socketAs(userA), password(pwA))
		if s != nil {
			_ = s.Close()
			t.Errorf("under %s, a password OR unix_socket on the socket, the right password: a session came back", m)
		}
		if engine.CodeOf(err) != engine.CodeNoPasswordCheck {
			t.Errorf("under %s, a password OR unix_socket on the socket: %v, want code %q", m, err, engine.CodeNoPasswordCheck)
		}
	}
}
