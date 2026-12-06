package postgres

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/CelikBros/celikdbmanager/internal/budget"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// OpenWith signs in to the server as Open does, under the options of a
// sign-in (engine.OpenOptions).
//
// The budget of connections (OpenOptions.Connections) is kept below the
// library, where a connection is dialled (count): every connection of every
// database's pool and every console's takes a slot of the budget before it is
// dialled and gives it back when its socket closes, and each pool may hold no
// more connections than the budget. A connection the budget needs while all
// are taken is first found among the pools' idle connections, which are closed
// (evict). Work takes a place of the budget in pool, and a console holds one
// for as long as it is open. A request to cancel a statement is sent on a
// connection of its own, which is no session: the server answers it before any
// sign-in and closes it ("Canceling Requests in Progress", "Message Flow"), and
// it is counted against no limit of the role or the database
// ("CONNECTION LIMIT" counts sessions: "CREATE ROLE", "CREATE DATABASE"). So
// the stop of a console's statement, and the end of a read whose request ended,
// never wait for the budget. Stop, which cancels a statement it names by
// pg_cancel_backend, runs on a connection of the pool and waits as any work
// does.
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
	if o.MaxRow > 0 && o.MaxRow < maxMessage {
		st.maxBody = o.MaxRow
	}
}

// bodyLimit is the bound of one message from the server (maxMessage, or the
// sign-in's lower one).
func (st settings) bodyLimit() int {
	if st.maxBody > 0 {
		return st.maxBody
	}
	return maxMessage
}

// rowTooLarge is the error of a message over the bound.
func (st settings) rowTooLarge() error {
	if st.maxBody == 0 {
		return errRowTooLarge
	}
	return &engine.Error{Code: engine.CodeConnectionLost, Position: -1, Message: fmt.Sprintf(
		"the server sent a row or message larger than %d MiB, the most this sign-in takes in one; the connection was closed and cannot be used again, and what the statement did is not known",
		st.maxBody>>20)}
}

// count makes the one connection cfg is for hold a slot of the budget from
// before it is dialled until its socket closes, and tie, when it is a place,
// with it. The library dials again on the same configuration to cancel a
// statement of the connection (pgconn's CancelRequest, pgx v5.13.0, takes the
// configuration's DialFunc); that dial, made while the connection stands, is
// not counted. A dial made while no connection of this configuration stands
// (the first, or the next address of a host name after one that could not be
// reached) is a session's, and is counted.
func (st settings) count(cfg *pgconn.Config, tie *budget.Place) {
	b := st.budget
	if b == nil {
		return
	}
	base := cfg.DialFunc
	var (
		mu   sync.Mutex
		live *budget.Conn
	)
	cfg.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
		mu.Lock()
		standing := live != nil && !live.Closed()
		mu.Unlock()
		if standing {
			return base(ctx, network, address)
		}
		nc, err := b.Dial(ctx, func(ctx context.Context) (net.Conn, error) { return base(ctx, network, address) })
		if err != nil {
			return nil, err
		}
		c := nc.(*budget.Conn)
		c.Tie(tie)
		mu.Lock()
		live = c
		mu.Unlock()
		return c, nil
	}
}

// evict closes the idle connections of every pool, so that their slots of the
// budget are free for work that needs one.
func (s *session) evict() {
	s.mu.Lock()
	pools := make([]*pgxpool.Pool, 0, len(s.pools))
	for _, e := range s.pools {
		select {
		case <-e.ready:
			if e.pool != nil {
				pools = append(pools, e.pool)
			}
		default:
		}
	}
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, p := range pools {
		for _, c := range p.AcquireAllIdle(ctx) {
			_ = c.Hijack().Close(ctx)
		}
	}
}

// Words of engine.Error.Details with engine.CodePrivileged, one for each way a
// PostgreSQL role's rights reach beyond its own databases.
const (
	rightSuperuser   = "superuser"
	rightCreateRole  = "create_role"
	rightCreateDB    = "create_database"
	rightBypassRLS   = "bypass_row_security"
	rightReplication = "replication"
	rightServerFiles = "server_files_or_programs"
	rightPredefined  = "predefined_role"
)

// privilegedQuery asks which rights the signed-in role holds itself or through
// a role it is a member of. pg_has_role with MEMBER is true for the role
// itself and for every role it belongs to directly or through others, whatever
// the membership's INHERIT and SET options ("Access Privilege Inquiry
// Functions"): a member that may only SET ROLE to a role still reaches what
// that role may do. pg_roles is readable by every role ("pg_roles", system
// views). What counts ("Role Attributes", "Predefined Roles"; PostgreSQL 17):
//
//   - SUPERUSER bypasses every check of rights;
//   - CREATEROLE makes, changes and drops roles, and grants membership in
//     them;
//   - CREATEDB makes databases;
//   - BYPASSRLS ignores every row security policy;
//   - REPLICATION opens replication connections, which stream the whole
//     cluster;
//   - pg_read_server_files, pg_write_server_files and
//     pg_execute_server_program read and write any file the server may, and
//     run programs as the server's account ("Predefined Roles": they "allow
//     access to the server's file system and to run programs on it");
//   - every other predefined role grants a reach over the whole cluster: all
//     data (pg_read_all_data, pg_write_all_data), every setting and
//     statistic and the text of everybody's statements (pg_read_all_settings,
//     pg_read_all_stats, pg_stat_scan_tables, pg_monitor), signals to other
//     roles' sessions (pg_signal_backend), maintenance and locks on every
//     relation (pg_maintain), checkpoints, reserved connections,
//     subscriptions. Predefined roles are those the server made at
//     initialisation, below FirstNormalObjectId (16384), whose names begin
//     with pg_ (names that begin so are reserved: "Database Roles").
//     pg_database_owner is not counted: every database's owner is its member
//     there, and it grants nothing beyond that database.
const privilegedQuery = `
SELECT coalesce(bool_or(r.rolsuper), false), coalesce(bool_or(r.rolcreaterole), false),
       coalesce(bool_or(r.rolcreatedb), false), coalesce(bool_or(r.rolbypassrls), false),
       coalesce(bool_or(r.rolreplication), false),
       coalesce(bool_or(r.rolname IN ('pg_read_server_files', 'pg_write_server_files', 'pg_execute_server_program')), false),
       coalesce(bool_or(r.oid < 16384 AND pg_catalog.starts_with(r.rolname, 'pg_')
                AND r.rolname NOT IN ('pg_database_owner', 'pg_read_server_files', 'pg_write_server_files', 'pg_execute_server_program')), false)
FROM pg_catalog.pg_roles r
WHERE pg_catalog.pg_has_role(session_user, r.oid, 'MEMBER')`

// privileged refuses a sign-in whose role's rights reach beyond its own
// databases (privilegedQuery), with each way named.
func (s *session) privileged(ctx context.Context, pool *pgxpool.Pool) error {
	var flags [7]bool
	err := pool.QueryRow(ctx, privilegedQuery).Scan(&flags[0], &flags[1], &flags[2], &flags[3], &flags[4], &flags[5], &flags[6])
	if err != nil {
		return s.wrap(ctx, err)
	}
	if flags[0] {
		// A superuser is a member of every role (pg_has_role answers true
		// for each, "System Information Functions"), so every other word
		// would follow from it: it is named alone.
		return refusal([]string{rightSuperuser}, flags[:1])
	}
	return refusal([]string{rightSuperuser, rightCreateRole, rightCreateDB, rightBypassRLS, rightReplication, rightServerFiles, rightPredefined}, flags[:])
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
		"(it is a superuser, may make roles or databases, ignores row security, may replicate, or is a member of a role the server predefines " +
		"for reading files, running programs or reaching every database); this sign-in is only for a user without such rights"}
}

// connectionLimit is the error of a connection the server refused because a
// limit on connections is reached: SQLSTATE 53300 too_many_connections, class
// 53 Insufficient Resources ("PostgreSQL Error Codes"). The server sends it for
// its own max_connections ("sorry, too many clients already"), for a role's
// CONNECTION LIMIT ("too many connections for role") and for a database's
// ("too many connections for database"); "CREATE ROLE", "CREATE DATABASE",
// "Connections and Authentication".
func connectionLimit(serverText string) *engine.Error {
	return &engine.Error{Code: engine.CodeConnectionLimit, State: stateTooManyConnections, Position: -1, Message: bound(
		"the database server refused a new connection because a limit on connections is reached (the database user's, the database's or the server's own); " +
			"nothing is wrong with the password, and nothing was done. The server said: " + serverText)}
}

const stateTooManyConnections = "53300"
