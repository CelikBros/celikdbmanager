package mariadb

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/budget"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// OpenWith signs in to the server as Open does, under the options of a
// sign-in (engine.OpenOptions).
//
// The budget of connections (OpenOptions.Connections) is kept below the
// library, where a connection is dialled (dial): every connection of the
// session's pool, the consoles' (taken out of it) and the control pool's takes
// a slot of the budget before it is dialled and gives it back when its socket
// closes. The session's pool holds no more connections than the budget, and a
// connection the budget needs while all are taken is first found among its
// idle ones, which are closed (newSession). Work takes a place of the budget
// in pin, and a console holds one for as long as it is open.
//
// This engine stops a statement only with KILL QUERY sent on another
// connection ("KILL"), and that connection signs in and counts against the
// user's MAX_USER_CONNECTIONS as any other ("Account Resource Limits",
// MariaDB). Under a budget the kill takes a slot only when one is free at once
// (kill); when none is (a budget of one connection, used by the statement), a
// statement whose request ended or whose console was stopped is not stopped
// early: its connection is kept, with any transaction on it, the kill is sent
// again each second, and the statement ends at its time limit
// (max_statement_time, which the driver sets for every statement on MariaDB)
// or when a connection of the budget frees for the kill (watch). Such a
// statement is not said to be stopped: it answers its own error (its time
// limit), or engine.CodeNotStopped when it ended well, as what it did stands;
// a change whose transaction the driver then rolls back answers
// engine.CodeStopped, saying so (guard.answer, change.Run). Ending the
// connection instead would not end the statement on the server (it goes on
// until it next writes to the connection or reaches its limit, its
// connection still counted against the user's limit) and would lose the
// transaction. Closing a console or the session still ends its connection
// five seconds after the kill could not be sent. Stop, which kills a statement
// it names, is a piece of work and waits for the budget as any other.
func (d Driver) OpenWith(ctx context.Context, target engine.Target, secrets engine.Secrets, o engine.OpenOptions) (engine.Session, error) {
	if err := o.Check(); err != nil {
		return nil, err
	}
	return d.open(ctx, target, secrets, o)
}

// apply takes the options into the settings.
func (st *settings) apply(o engine.OpenOptions) {
	st.budget = budget.New(o)
	st.refuse = o.RefusePrivileged
	st.listed = engine.NewListed(o.Databases)
	if o.MaxRow > 0 && o.MaxRow < maxRow {
		st.maxRow = o.MaxRow
	}
}

// rowLimit is the bound of one row (maxRow, or the sign-in's lower one).
func (st settings) rowLimit() int64 {
	if st.maxRow > 0 {
		return int64(st.maxRow)
	}
	return maxRow
}

// Words of engine.Error.Details with engine.CodePrivileged, one for each way an
// account's rights reach beyond its own databases.
const (
	rightGlobal = "global_right"
	rightSystem = "system_database_right"
	rightRole   = "role"
	rightProxy  = "proxy"
)

// privilegedQuery asks which rights the signed-in account holds beyond its own
// databases. The INFORMATION_SCHEMA tables of privileges show an account its
// own grants ("Information Schema USER_PRIVILEGES Table",
// "SCHEMA_PRIVILEGES", "TABLE_PRIVILEGES", "COLUMN_PRIVILEGES",
// "APPLICABLE_ROLES", MariaDB), and an account that may read the mysql
// database everybody's (seen on the lab's 11.8). So the rows asked are the
// account's own, whose GRANTEE is CURRENT_USER() written 'user'@'host', and
// those of PUBLIC, which hold for every account; a row of any other grantee
// means the account reads the accounts' table, a right on the server's own
// database (and an account whose own GRANTEE were written otherwise is
// refused so rather than let through). What counts ("GRANT", MariaDB:
// "Global Privileges", "Database Privileges", "Roles", "Proxy Privileges"):
//
//   - a global right other than USAGE (USAGE is "no privileges"), or any
//     right held WITH GRANT OPTION globally: every global right reaches
//     every database or the server itself (FILE reads the server's files,
//     PROCESS shows everybody's statements, SUPER and the administration
//     rights reach every session, CREATE USER makes accounts);
//   - a right on the server's own databases, mysql (the accounts and their
//     rights), performance_schema and sys, at the level of a database, a
//     table or a column; a database-level grant is a pattern ("_" and "%"
//     match as in LIKE), so a pattern such as % that matches one of them
//     counts;
//   - a role granted to the account, whatever the role holds: a role's
//     rights change without the account's grants changing, and the account
//     may SET ROLE to it at any time;
//   - a PROXY grant, with which the account acts as another account (asked
//     with SHOW GRANTS, privilegedGrants, as no INFORMATION_SCHEMA table
//     shows it).
const privilegedQuery = `WITH me AS (
  SELECT CONCAT('''', LEFT(CURRENT_USER(), CHAR_LENGTH(CURRENT_USER()) - CHAR_LENGTH(SUBSTRING_INDEX(CURRENT_USER(), '@', -1)) - 1),
                '''@''', SUBSTRING_INDEX(CURRENT_USER(), '@', -1), '''') AS grantee
)
SELECT
  EXISTS (SELECT 1 FROM information_schema.USER_PRIVILEGES p, me
          WHERE p.GRANTEE IN (me.grantee, 'PUBLIC', '''PUBLIC''') AND (p.PRIVILEGE_TYPE <> 'USAGE' OR p.IS_GRANTABLE = 'YES')),
  EXISTS (SELECT 1 FROM information_schema.SCHEMA_PRIVILEGES p, me WHERE p.GRANTEE IN (me.grantee, 'PUBLIC', '''PUBLIC''')
          AND ('mysql' LIKE p.TABLE_SCHEMA OR 'performance_schema' LIKE p.TABLE_SCHEMA OR 'sys' LIKE p.TABLE_SCHEMA))
    OR EXISTS (SELECT 1 FROM information_schema.TABLE_PRIVILEGES p, me WHERE p.GRANTEE IN (me.grantee, 'PUBLIC', '''PUBLIC''')
          AND p.TABLE_SCHEMA IN ('mysql', 'performance_schema', 'sys'))
    OR EXISTS (SELECT 1 FROM information_schema.COLUMN_PRIVILEGES p, me WHERE p.GRANTEE IN (me.grantee, 'PUBLIC', '''PUBLIC''')
          AND p.TABLE_SCHEMA IN ('mysql', 'performance_schema', 'sys'))
    OR EXISTS (SELECT 1 FROM information_schema.USER_PRIVILEGES p, me WHERE p.GRANTEE NOT IN (me.grantee, 'PUBLIC', '''PUBLIC''')),
  EXISTS (SELECT 1 FROM information_schema.APPLICABLE_ROLES)`

// privileged refuses a sign-in whose account's rights reach beyond its own
// databases (privilegedQuery), with each way named.
func (s *session) privileged(ctx context.Context, p *pinned) error {
	var global, system, role bool
	if _, err := p.one(ctx, privilegedQuery, nil, &global, &system, &role); err != nil {
		return err
	}
	proxy, routine := false, false
	err := p.each(ctx, "SHOW GRANTS", nil, func(rows *sql.Rows) error {
		var line string
		if err := rows.Scan(&line); err != nil {
			return err
		}
		pr, ro := privilegedGrant(line)
		proxy, routine = proxy || pr, routine || ro
		return nil
	})
	if err != nil {
		return err
	}
	return refusal([]string{rightGlobal, rightSystem, rightRole, rightProxy}, []bool{global, system || routine, role, proxy})
}

// privilegedGrant reads one line of SHOW GRANTS ("SHOW GRANTS", MariaDB: each
// line is a GRANT statement that would make the grant): whether it is a proxy
// grant, and whether it grants a right on a routine of the server's own
// databases, which no INFORMATION_SCHEMA table of privileges shows.
func privilegedGrant(line string) (proxy, systemRoutine bool) {
	if strings.HasPrefix(line, "GRANT PROXY ON ") {
		return true, false
	}
	for _, kind := range []string{" ON FUNCTION ", " ON PROCEDURE ", " ON PACKAGE ", " ON PACKAGE BODY "} {
		i := strings.Index(line, kind)
		if i < 0 {
			continue
		}
		rest := line[i+len(kind):]
		for _, db := range []string{"`mysql`.", "`performance_schema`.", "`sys`."} {
			if strings.HasPrefix(rest, db) {
				return false, true
			}
		}
	}
	return false, false
}

// refusal is the error that names every right whose flag is set, or nil.
func refusal(words []string, flags []bool) error {
	var held []string
	for i, w := range words {
		if flags[i] {
			held = append(held, w)
		}
	}
	if len(held) == 0 {
		return nil
	}
	return &engine.Error{Code: engine.CodePrivileged, Position: -1, Details: held, Message: "the database user's rights reach beyond its own databases " +
		"(a global right, a right on the server's own databases, a role or a proxy grant); this sign-in is only for a user without such rights"}
}

// Error numbers of a refused connection whose limit is reached ("MariaDB Error
// Code Reference"): ER_CON_COUNT_ERROR, the server's max_connections ("Too many
// connections"); ER_TOO_MANY_USER_CONNECTIONS, the global
// max_user_connections ("User %s already has more than 'max_user_connections'
// active connections"); ER_USER_LIMIT_REACHED, a resource limit of the account
// ("User '%s' has exceeded the '%s' resource (current value: %ld)"), of which
// max_user_connections (the account's MAX_USER_CONNECTIONS) and
// max_connections_per_hour limit connections ("Account Resource Limits").
const (
	errTooManyUserConnections = 1203
	errUserLimitReached       = 1226
)

// connectionLimited reports whether the engine's error number and message say
// that a connection was refused because a limit on connections is reached.
// ER_USER_LIMIT_REACHED also answers the account's limits on queries and
// updates per hour, which are no limit on connections; its message names the
// resource.
func connectionLimited(number uint16, message string) bool {
	switch number {
	case errTooManyConnection, errTooManyUserConnections:
		return true
	case errUserLimitReached:
		return strings.Contains(message, "'max_user_connections'") || strings.Contains(message, "'max_connections_per_hour'")
	}
	return false
}

// connectionLimit is the error of a connection refused at a limit
// (connectionLimited).
func connectionLimit(state, serverText string) *engine.Error {
	return &engine.Error{Code: engine.CodeConnectionLimit, State: state, Position: -1, Message: bound(
		"the database server refused a new connection because a limit on connections is reached (the database user's or the server's own); " +
			"nothing is wrong with the password, and nothing was done. The server said: " + serverText)}
}

// pinBeyond is what the acquisition of a pinned connection may take past the
// budget's wait: a new connection's dial (driver.go, cfg.Timeout, 10 seconds)
// and its sign-in.
const pinBeyond = 15 * time.Second

// acquire takes a connection of the session's pool for one piece of work.
// Under a budget the pool holds no more connections than the budget
// (newSession), and the library waits for one of them to be given back with
// no bound but ctx's ("DB.Conn", database/sql). Work that holds a place never
// finds them all taken for long, as every connection in use is held by a
// place; should one be held otherwise, the wait ends at the budget's wait and
// a dial's time, and is answered as busy rather than kept for ever. Only the
// acquisition is bounded: the connection it gives is not tied to that bound.
func (s *session) acquire(ctx context.Context) (*sql.Conn, error) {
	b := s.settings.budget
	if b == nil {
		return s.db.Conn(ctx)
	}
	actx, cancel := context.WithTimeout(ctx, b.Wait()+pinBeyond)
	defer cancel()
	conn, err := s.db.Conn(actx)
	if err != nil && ctx.Err() == nil && errors.Is(actx.Err(), context.DeadlineExceeded) {
		return nil, b.Busy()
	}
	return conn, err
}
