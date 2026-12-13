package postgres

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// A stored setting of role or session_authorization ("ALTER ROLE": "ALTER
// ROLE ... SET configuration_parameter") is taken when a session starts. For a
// role that is not a superuser the server takes it only where SET ROLE or SET
// SESSION AUTHORIZATION would be allowed ("SET ROLE": "the current session
// user must have the SET option for the specified role_name"; "SET SESSION
// AUTHORIZATION": "may only be used if the authenticated user is a
// superuser"); otherwise it warns and the session starts as the role that
// signed in. Where it is taken, the role that signed in (session_user) is a
// member of the role it starts as, so the sign-in's ways (rightsQuery, read
// for every role session_user is a member of) already count what that role
// holds. So a stored setting opens no way past a refusal of a privileged
// sign-in, and the sign-in does not need to refuse the setting itself (the
// import counts it, as "stored_role"). This test proves each case on the
// lab: what the session starts as, read outside the driver, and what the
// sign-in answers.
func TestAStoredRoleOrSessionAuthorizationOpensNoWayPastTheSignIn(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	const (
		user = "cdmtest_stored_user"
		mid  = "cdmtest_stored_mid"
		lo   = "cdmtest_stored_lo"
	)
	drop := func() {
		asPostgres(t, env, "postgres", "DROP ROLE IF EXISTS "+user, "DROP ROLE IF EXISTS "+mid, "DROP ROLE IF EXISTS "+lo)
	}
	drop()
	t.Cleanup(drop)
	pw := newPassword(t)
	asPostgres(t, env, "postgres", "CREATE ROLE "+mid+" NOLOGIN CREATEDB", "CREATE ROLE "+lo+" NOLOGIN", "CREATE ROLE "+user+" LOGIN PASSWORD '"+pw+"'")

	// startsAs is what a session of user starts as: current_user and
	// session_user, read by the library alone.
	startsAs := func() string {
		c, err := pgconn.Connect(ctx, "host="+env["PG_HOST"]+" port="+env["PG_PORT"]+" dbname=postgres user="+user+" password="+pw+" sslmode=disable")
		if err != nil {
			t.Fatalf("a session of the role: %v", strings.ReplaceAll(err.Error(), pw, "[secret]"))
		}
		defer c.Close(ctx)
		res := c.ExecParams(ctx, "SELECT current_user::text || ' ' || session_user::text", nil, nil, nil, nil).Read()
		if res.Err != nil || len(res.Rows) != 1 {
			t.Fatalf("what the session is: %v", res.Err)
		}
		return string(res.Rows[0][0])
	}
	o := engine.OpenOptions{Connections: 1, Wait: engine.ConnectionWait, RefusePrivileged: true, Databases: []string{"postgres"}}
	signIn := func() error {
		s, err := engine.OpenWith(ctx, New(), network(env, user, tlsEncrypt), password(pw), o)
		if err == nil {
			_ = s.Close()
		}
		return err
	}

	for _, c := range []struct {
		name, set, reset string
		starts           string
		details          []string
	}{
		{"a stored role it is not a member of", "ALTER ROLE " + user + " SET role = '" + mid + "'", "ALTER ROLE " + user + " RESET role",
			user + " " + user, nil},
		{"a stored role it is a member of", "GRANT " + mid + " TO " + user + ";ALTER ROLE " + user + " SET role = '" + mid + "'",
			"ALTER ROLE " + user + " RESET role;REVOKE " + mid + " FROM " + user, mid + " " + user, []string{rightCreateDB}},
		{"a stored role it is a member of without SET or INHERIT",
			"GRANT " + mid + " TO " + user + " WITH SET FALSE, INHERIT FALSE;ALTER ROLE " + user + " SET role = '" + mid + "'",
			"ALTER ROLE " + user + " RESET role;REVOKE " + mid + " FROM " + user, user + " " + user, []string{rightCreateDB}},
		{"a stored role of the role in the database", "GRANT " + mid + " TO " + user + ";ALTER ROLE " + user + " IN DATABASE postgres SET role = '" + mid + "'",
			"ALTER ROLE " + user + " IN DATABASE postgres RESET role;REVOKE " + mid + " FROM " + user, mid + " " + user, []string{rightCreateDB}},
		// The role that signed in is judged, whatever it starts as: a role
		// that may make databases and starts as a plain one is refused.
		{"a role that may make databases whose stored role is a plain one",
			"ALTER ROLE " + user + " CREATEDB;GRANT " + lo + " TO " + user + ";ALTER ROLE " + user + " SET role = '" + lo + "'",
			"ALTER ROLE " + user + " RESET role;REVOKE " + lo + " FROM " + user + ";ALTER ROLE " + user + " NOCREATEDB", lo + " " + user,
			[]string{rightCreateDB}},
		{"a stored session_authorization of another role", "ALTER ROLE " + user + " SET session_authorization = '" + mid + "'",
			"ALTER ROLE " + user + " RESET session_authorization", user + " " + user, nil},
		{"a stored session_authorization of a superuser", "ALTER ROLE " + user + " SET session_authorization = 'postgres'",
			"ALTER ROLE " + user + " RESET session_authorization", user + " " + user, nil},
	} {
		asPostgres(t, env, "postgres", strings.Split(c.set, ";")...)
		starts := startsAs()
		err := signIn()
		asPostgres(t, env, "postgres", strings.Split(c.reset, ";")...)
		if starts != c.starts {
			t.Errorf("%s: the session starts as %q, want %q", c.name, starts, c.starts)
		}
		if len(c.details) == 0 {
			if err != nil {
				t.Errorf("%s: the sign-in is refused: %v", c.name, err)
			}
		} else {
			var got []string
			var ee *engine.Error
			if errors.As(err, &ee) && ee.Code == engine.CodePrivileged {
				got = ee.Details
			}
			if !slices.Equal(got, c.details) {
				t.Errorf("%s: the sign-in answers %v, want a refusal naming %v", c.name, err, c.details)
			}
		}
		if err := signIn(); err != nil {
			t.Errorf("%s taken back: the sign-in is refused: %v", c.name, err)
		}
	}
	if left := asPostgres(t, env, "postgres", "SELECT count(*) FROM pg_catalog.pg_db_role_setting s JOIN pg_catalog.pg_roles r ON r.oid = s.setrole WHERE r.rolname = '"+user+"'"); left != "0" {
		t.Errorf("settings left: %s", left)
	}
}
