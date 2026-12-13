package postgres

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// This file is the check of what a role's rights reach beyond its database,
// for an import (Import). It is a list of what it counts, not a proof that
// nothing else reaches further: PostgreSQL has no single answer to "what may
// this role reach", so the check counts each way named below and claims no
// more. The import counts the ways a refusal of a privileged sign-in counts,
// asked with that refusal's own check (privileged, budget.go; signInWaysOf),
// so that such a refusal and the import's check are one list that cannot
// drift, and the ways of its own (importWays), asked here (rightsQuery).

// way is one way a role's rights reach beyond its database: the word a
// refusal names it by and its words for a person.
type way struct {
	word, text string
}

// signInWays are the import's words for a person for each way the sign-in's
// check names (privileged, budget.go), in its order.
var signInWays = []way{
	{rightSuperuser, "it is a superuser"},
	{rightCreateRole, "it may make roles (CREATEROLE)"},
	{rightCreateDB, "it may make databases (CREATEDB)"},
	{rightBypassRLS, "it ignores row security (BYPASSRLS)"},
	{rightReplication, "it may replicate (REPLICATION)"},
	{rightServerFiles, "it is a member of a role the server predefines for its files or programs"},
	{rightPredefined, "it is a member of another role the server predefines"},
	{rightFunctions, "it may call a function of the server's own catalogue that only a superuser may call as the server was made"},
	{rightSettings, "it may change the server's settings (ALTER SYSTEM, or SET of one only a superuser may set)"},
}

// importWays are the ways only the import counts, in the order of the columns
// of rightsQuery.
var importWays = []way{
	{"admin_option", "it may grant a role to others (ADMIN OPTION)"},
	{"server_functions", "it may run a function whose initial rights keep it from every role (EXECUTE was granted on it)"},
	{"other_servers", "it may reach other servers (a foreign-data wrapper, a foreign server, a user mapping, or dblink)"},
	{"parameter_rights", "it holds a right on a setting (GRANT SET or ALTER SYSTEM ON PARAMETER)"},
	{"stored_role", "a role or session_authorization setting is stored for it or for the database, which a session could switch to"},
	{"other_database", "it owns another database, or may make objects in one"},
}

// signInWaysOf asks the sign-in's own check (privileged, budget.go) on the
// pool of the import's database and answers the ways it names: the roles'
// attributes and memberships and the rights on settings, which the cluster's
// databases share, and the rights on the functions of pg_catalog in that
// database. Any other error of the check is the import's error.
func (s *session) signInWaysOf(ctx context.Context, pool held) ([]string, error) {
	err := s.privileged(ctx, pool)
	var refused *engine.Error
	if errors.As(err, &refused) && refused.Code == engine.CodePrivileged {
		return refused.Details, nil
	}
	return nil, err
}

// rightsQuery asks, for every role the session's user may take, which of
// importWays it holds. The roles are those session_user is a member of, itself
// included, directly or through other roles, whatever the membership's
// INHERIT and SET options (pg_has_role with MEMBER, "System Information
// Functions"): a member that may only SET ROLE to a role still reaches what
// that role may do, and the session's user (session_user) may switch back to
// itself whatever role a stored setting made current ("SET ROLE": "RESET ROLE
// ... session user"). current_user adds no role: a session of a role that is
// not a superuser starts as another role only where session_user may SET ROLE
// to it, so is a member of it ("SET ROLE"; "SET SESSION AUTHORIZATION" is a
// superuser's alone, and a superuser is counted by the sign-in's ways), proved
// on the lab by TestAStoredRoleOrSessionAuthorizationOpensNoWayPastTheSignIn;
// and the client program an import runs signs in with a session of its own, as
// that role. What it counts, by column ("Role Attributes", "Predefined Roles",
// "Privileges", PostgreSQL 17):
//
//  1. ADMIN OPTION on any role (pg_auth_members.admin_option): the role may
//     grant that role to others and take it back ("GRANT": "WITH ADMIN");
//  2. EXECUTE, through any role or PUBLIC, on a function whose initial rights
//     do not give EXECUTE to PUBLIC: pg_init_privs holds the rights initdb
//     and each extension's script gave their objects ("pg_init_privs"), so
//     that pg_read_file, lo_import, lo_export, pg_ls_dir and every function
//     the server or an extension keeps from PUBLIC are counted once anyone
//     grants EXECUTE on one, in any schema. A function PUBLIC may run from
//     the start has no row there (pg_terminate_backend on the lab's 17.12,
//     which checks the caller's rights itself), and a grant on it adds
//     nothing;
//  3. USAGE on any foreign-data wrapper or foreign server, a user mapping
//     for the role or for PUBLIC ("CREATE USER MAPPING"), or EXECUTE on a
//     function whose name begins with dblink (appendix F "dblink": it opens
//     connections to other databases and servers);
//  4. any right granted on a setting (pg_parameter_acl, "GRANT": SET and
//     ALTER SYSTEM ON PARAMETER, PostgreSQL 15 and later), to the role or to
//     PUBLIC;
//  5. a stored setting of role or session_authorization for the role, for
//     every role, for the current database, or for the role in it
//     (pg_db_role_setting, "ALTER ROLE": "ALTER ROLE ... SET"), which makes a
//     session start as another role;
//  6. ownership of another database, or CREATE on one ("Privileges":
//     CREATE on a database allows new schemas in it).
//
// The second and the fourth take in what the sign-in's superuser_functions
// and server_settings count, and more (a function in any schema, any right on
// any setting).
//
// pg_roles, pg_auth_members, pg_init_privs, pg_proc, pg_foreign_data_wrapper,
// pg_foreign_server, pg_user_mappings, pg_parameter_acl, pg_db_role_setting
// and pg_database are readable by every role (seen on the lab's 17.12 as a
// role with LOGIN alone). Before PostgreSQL 15 there is no pg_parameter_acl
// and its column is false; where the server's version cannot be read (0) it is
// asked, and a server without it answers an error, which refuses the import.
func rightsQuery(major int) string {
	parameters := `EXISTS (SELECT FROM pg_catalog.pg_parameter_acl a CROSS JOIN LATERAL pg_catalog.aclexplode(a.paracl) e
			WHERE e.grantee = 0 OR e.grantee IN (SELECT oid FROM m))`
	if major > 0 && major < 15 {
		parameters = `false`
	}
	return `
	WITH m AS (
		SELECT r.oid
		FROM pg_catalog.pg_roles r
		WHERE pg_catalog.pg_has_role(session_user, r.oid, 'MEMBER'))
	SELECT
		EXISTS (SELECT FROM pg_catalog.pg_auth_members a WHERE a.admin_option AND a.member IN (SELECT oid FROM m)),
		EXISTS (SELECT FROM pg_catalog.pg_init_privs i CROSS JOIN m
			WHERE i.classoid = 'pg_catalog.pg_proc'::pg_catalog.regclass AND i.objsubid = 0
			AND NOT EXISTS (SELECT FROM pg_catalog.aclexplode(i.initprivs) e WHERE e.grantee = 0 AND e.privilege_type = 'EXECUTE')
			AND pg_catalog.has_function_privilege(m.oid, i.objoid, 'EXECUTE')),
		EXISTS (SELECT FROM pg_catalog.pg_foreign_data_wrapper w CROSS JOIN m
				WHERE pg_catalog.has_foreign_data_wrapper_privilege(m.oid, w.oid, 'USAGE'))
			OR EXISTS (SELECT FROM pg_catalog.pg_foreign_server s CROSS JOIN m WHERE pg_catalog.has_server_privilege(m.oid, s.oid, 'USAGE'))
			OR EXISTS (SELECT FROM pg_catalog.pg_user_mappings u WHERE u.umuser = 0 OR u.umuser IN (SELECT oid FROM m))
			OR EXISTS (SELECT FROM pg_catalog.pg_proc p CROSS JOIN m
				WHERE p.proname LIKE 'dblink%' AND pg_catalog.has_function_privilege(m.oid, p.oid, 'EXECUTE')),
		` + parameters + `,
		EXISTS (SELECT FROM pg_catalog.pg_db_role_setting s CROSS JOIN LATERAL pg_catalog.unnest(s.setconfig) c
			WHERE (s.setrole = 0 OR s.setrole IN (SELECT oid FROM m))
			AND (s.setdatabase = 0 OR s.setdatabase = (SELECT d.oid FROM pg_catalog.pg_database d WHERE d.datname = pg_catalog.current_database()))
			AND (pg_catalog.lower(c) LIKE 'role=%' OR pg_catalog.lower(c) LIKE 'session\_authorization=%')),
		EXISTS (SELECT FROM pg_catalog.pg_database d CROSS JOIN m
			WHERE d.datname <> pg_catalog.current_database()
			AND (d.datdba = m.oid OR pg_catalog.has_database_privilege(m.oid, d.oid, 'CREATE'))),
		session_user::pg_catalog.text`
}

// reachBeyond asks which ways the session's user holds on the database of
// pool, and its name (session_user): first the sign-in's (signInWaysOf), then
// the import's own (rightsQuery). It answers the words of the ways held.
func (s *session) reachBeyond(ctx context.Context, pool held) ([]string, string, error) {
	held, err := s.signInWaysOf(ctx, pool)
	if err != nil {
		return nil, "", err
	}
	flags := make([]bool, len(importWays))
	var user string
	dest := make([]any, 0, len(importWays)+1)
	for i := range flags {
		dest = append(dest, &flags[i])
	}
	dest = append(dest, &user)
	if err := pool.QueryRow(ctx, rightsQuery(s.serverMajor())).Scan(dest...); err != nil {
		return nil, "", s.wrap(ctx, err)
	}
	for i, w := range importWays {
		if flags[i] {
			held = append(held, w.word)
		}
	}
	return held, user, nil
}

// reachRefusal is the refusal of an import as user, who holds the ways held,
// or nil when it holds none. A superuser is named alone: every other way
// follows from it. A way without words of its own is named by its word.
func reachRefusal(user string, held []string) error {
	if len(held) == 0 {
		return nil
	}
	if held[0] == rightSuperuser {
		held = held[:1]
	}
	var texts []string
	for _, w := range held {
		text := w
		for _, x := range signInWays {
			if x.word == w {
				text = x.text
			}
		}
		for _, x := range importWays {
			if x.word == w {
				text = x.text
			}
		}
		texts = append(texts, text)
	}
	return &engine.Error{Code: engine.CodePrivileged, Position: -1, Details: held, Message: bound("the user " + strconv.Quote(user) +
		", or a role it may take, holds rights the import counts as reaching beyond the database: " + strings.Join(texts, "; ") +
		". A file run as this user could use them. Sign in as a user with the database's own rights to import")}
}
