// Package postgres is the driver for PostgreSQL.
//
// The engine's own documentation is the authority for what is written here:
// https://www.postgresql.org/docs/current/ (the chapters are named beside the
// code that follows them).
package postgres

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"
	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/CelikBros/celikdbmanager/internal/budget"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// ID is the driver's identifier.
const ID = "postgresql"

// KindMaterializedView is a view whose rows are stored.
const KindMaterializedView engine.Kind = ID + ":materialized_view"

// Driver is the PostgreSQL driver.
type Driver struct{}

// New returns the driver.
func New() engine.Driver { return Driver{} }

func (Driver) Info() engine.Info { return engine.Info{ID: ID, Name: "PostgreSQL"} }

func (Driver) Declaration() engine.Declaration {
	yes := engine.Answer{Support: engine.Supported}
	return engine.Declaration{
		engine.TreeBrowse:   yes,
		engine.DataRead:     yes,
		engine.SQLRun:       yes,
		engine.SQLCancel:    yes,
		engine.ActivityList: yes,
		engine.DataCountEstimate: {Support: engine.Differs,
			Note: "The estimate exists only after the table has been analysed; until then the rows are counted."},
		engine.SQLServerTimeLimit:   yes,
		engine.ConnectSocket:        yes,
		engine.ConnectTLS:           yes,
		engine.StructureRead:        yes,
		engine.StructureIndexes:     yes,
		engine.StructureForeignKeys: yes,
		engine.StructureReferencing: {Support: engine.Differs,
			Note: "A foreign key that points at a partitioned table is shown on that table, not again on each of its partitions."},
		engine.StructureChecks: yes,
		engine.DataChange:      yes,
		engine.StructureChange: {Support: engine.Differs,
			Note: "A plan runs in one transaction; an index is built without CONCURRENTLY, so writes to the table wait while it is built."},
		engine.StructureColumnPlace: {Support: engine.NotSupported,
			Note: "A new column always comes last; the engine has no way to choose a column's place."},
		engine.StructureIndexCondition: yes,
		engine.StructureIndexPrefix: {Support: engine.NotSupported,
			Note: "The engine indexes whole values, or an expression of them."},
		engine.StructureIndexRename: yes,
		engine.DefinitionChange: {Support: engine.Differs,
			Note: "A materialized view, and a trigger before version 14, are replaced by a drop and a make; a replace of a view or a trigger always asks for a confirmation, as the text sets every option anew. Each change runs in one transaction."},
		engine.TransferExport: {Support: engine.Differs,
			Note: "pg_dump of the server's major version or newer, and 16 at least, must be on this computer; owners and rights are left out of the file."},
		engine.TransferImport: {Support: engine.Differs,
			Note: "psql 17.6 or newer must be on this computer; the file runs in one transaction; a superuser, or a user who may make roles, run programs or reach the server's files, is refused."},
	}
}

func (Driver) OwnFeatures() []engine.OwnFeature { return nil }

// OwnKinds: a materialized view is the engine's own ("CREATE MATERIALIZED
// VIEW").
func (Driver) OwnKinds() []engine.OwnKind {
	return []engine.OwnKind{{Kind: KindMaterializedView, Title: "postgresql.kind.materialized_view",
		Group: "postgresql.kind.materialized_views"}}
}

// The driver's own columns of its sections and its own facts.
const (
	colValid      = ID + ":valid"
	colClustered  = ID + ":clustered"
	colMatch      = ID + ":match"
	colDeferrable = ID + ":deferrable"
	colDeferred   = ID + ":deferred"
	colValidated  = ID + ":validated"
	colNoInherit  = ID + ":no_inherit"
	wordExclusion = ID + ":exclusion"
)

func column(key string, kind engine.CellKind) engine.SectionColumn {
	return engine.SectionColumn{Key: key, Kind: kind}
}

func own(key string, kind engine.CellKind) engine.SectionColumn {
	return engine.SectionColumn{Key: key, Kind: kind, Title: engine.Text(strings.Replace(key, ":", ".column.", 1))}
}

// Sections: the shared sections, each with what this engine adds to it.
// Indexes belong to tables and materialized views; the other sections to
// tables only ("CREATE INDEX", "CREATE MATERIALIZED VIEW": a materialized view
// may have indexes and no constraint).
func (Driver) Sections() []engine.SectionInfo {
	table := []engine.Kind{engine.KindTable}
	kind := column("kind", engine.CellWord)
	kind.Words = []engine.Word{{Word: wordExclusion, Title: "postgresql.word.exclusion"}}
	return []engine.SectionInfo{
		{ID: engine.StructureIndexes, Kinds: []engine.Kind{engine.KindTable, KindMaterializedView}, Columns: []engine.SectionColumn{
			column("name", engine.CellText), kind, column("columns", engine.CellNames), column("included", engine.CellNames),
			column("method", engine.CellText), column("predicate", engine.CellCode), own(colValid, engine.CellFlag),
			own(colClustered, engine.CellFlag), column("definition", engine.CellCode)}},
		{ID: engine.StructureForeignKeys, Kinds: table, Columns: []engine.SectionColumn{
			column("name", engine.CellText), column("columns", engine.CellNames), column("target", engine.CellRef),
			column("target_columns", engine.CellNames), column("on_update", engine.CellWord), column("on_delete", engine.CellWord),
			own(colMatch, engine.CellText), own(colDeferrable, engine.CellFlag), own(colDeferred, engine.CellFlag),
			own(colValidated, engine.CellFlag), column("definition", engine.CellCode)}},
		{ID: engine.StructureReferencing, Kinds: table, Columns: []engine.SectionColumn{
			column("name", engine.CellText), column("source", engine.CellRef), column("columns", engine.CellNames),
			column("target_columns", engine.CellNames), column("on_update", engine.CellWord), column("on_delete", engine.CellWord)}},
		{ID: engine.StructureChecks, Kinds: table, Columns: []engine.SectionColumn{
			column("name", engine.CellText), column("expression", engine.CellCode), column("columns", engine.CellNames),
			own(colValidated, engine.CellFlag), own(colNoInherit, engine.CellFlag)}},
	}
}

func (Driver) Hierarchy() []engine.Level {
	return []engine.Level{
		{Kind: engine.KindDatabase, Title: "postgresql.level.database"},
		{Kind: engine.KindSchema, Title: "postgresql.level.schema"},
	}
}

// Keys of the connection form.
const (
	fieldVia      = "via"
	fieldHost     = "host"
	fieldPort     = "port"
	fieldSocket   = "socket_dir"
	fieldDatabase = "database"
	fieldUser     = "user"
	fieldPassword = "password"
	fieldTLS      = "tls"

	viaNetwork = "network"
	viaSocket  = "socket"

	tlsVerify  = "verify"
	tlsEncrypt = "encrypt"
	tlsOff     = "off"
)

func (Driver) ConnectionForm() []engine.Field {
	network := &engine.When{Key: fieldVia, Values: []string{viaNetwork}}
	return []engine.Field{
		{Key: fieldVia, Kind: engine.FieldChoice, Label: "postgresql.form.via", Required: true, Default: viaNetwork,
			Choices: []engine.Choice{
				{Value: viaNetwork, Label: "postgresql.form.via.network"},
				{Value: viaSocket, Label: "postgresql.form.via.socket"},
			}},
		{Key: fieldHost, Kind: engine.FieldText, Label: "postgresql.form.host", Required: true, ShownWhen: network},
		{Key: fieldSocket, Kind: engine.FieldPath, Label: "postgresql.form.socket_dir", Help: "postgresql.form.socket_dir.help",
			Required: true, Default: "/var/run/postgresql", ShownWhen: &engine.When{Key: fieldVia, Values: []string{viaSocket}}},
		{Key: fieldPort, Kind: engine.FieldNumber, Label: "postgresql.form.port", Required: true, Default: "5432"},
		{Key: fieldTLS, Kind: engine.FieldChoice, Label: "postgresql.form.tls", Help: "postgresql.form.tls.help",
			Required: true, Default: tlsVerify, ShownWhen: network,
			Choices: []engine.Choice{
				{Value: tlsVerify, Label: "postgresql.form.tls.verify"},
				{Value: tlsEncrypt, Label: "postgresql.form.tls.encrypt"},
				{Value: tlsOff, Label: "postgresql.form.tls.off"},
			}},
		{Key: fieldUser, Kind: engine.FieldText, Label: "postgresql.form.user", Required: true},
		{Key: fieldPassword, Kind: engine.FieldSecret, Label: "postgresql.form.password", Required: true},
		{Key: fieldDatabase, Kind: engine.FieldText, Label: "postgresql.form.database", Help: "postgresql.form.database.help",
			Required: true, Default: "postgres", Database: true},
	}
}

// settings is a checked Target.
type settings struct {
	host     string // a host name, or a socket directory
	port     uint16
	database string
	user     string
	password engine.Secret
	tls      *tls.Config
	// The options of a sign-in (apply): the budget of connections, nil for
	// none; whether a privileged user is refused; the bound of one message,
	// 0 for maxMessage.
	budget  *budget.Budget
	refuse  bool
	maxBody int
	// listed is the databases the sign-in may reach, nil for every one
	// (engine.OpenOptions.Databases; see listed.go of the contract).
	listed *engine.Listed
}

// protected reports whether nobody between the tool and the server can read
// what the connection carries, nor stand in for the server: a local socket
// (a host that starts with a slash), or TLS that verifies the server's
// certificate against the system's authorities and the host name (the form's
// choice "verify"). The choice "encrypt" protects against a reader but not
// against a stand-in, and "off" against neither.
func (st settings) protected() bool {
	return strings.HasPrefix(st.host, "/") || (st.tls != nil && !st.tls.InsecureSkipVerify)
}

func invalid(format string, args ...any) error {
	return &engine.Error{Code: engine.CodeUnreachable, Message: fmt.Sprintf(format, args...), Position: -1}
}

func readTarget(target engine.Target, secrets engine.Secrets) (settings, error) {
	value := func(key, fallback string) string {
		if v := strings.TrimSpace(target.Values[key]); v != "" {
			return v
		}
		return fallback
	}
	var st settings
	port, err := strconv.ParseUint(value(fieldPort, "5432"), 10, 16)
	if err != nil || port == 0 {
		return st, invalid("the port %q is not a port number", target.Values[fieldPort])
	}
	st.port = uint16(port)
	st.database = value(fieldDatabase, "postgres")
	st.user = value(fieldUser, "")
	if st.user == "" {
		return st, invalid("no user name was given")
	}
	st.password = secrets[fieldPassword]

	switch value(fieldVia, viaNetwork) {
	case viaSocket:
		// A host that starts with a slash is a socket directory:
		// "Connection Strings", libpq documentation, parameter "host".
		st.host = value(fieldSocket, "/var/run/postgresql")
		if !strings.HasPrefix(st.host, "/") {
			return st, invalid("the socket directory %q is not an absolute path", st.host)
		}
	case viaNetwork:
		st.host = value(fieldHost, "")
		if st.host == "" || strings.HasPrefix(st.host, "/") {
			return st, invalid("no host name was given")
		}
		switch value(fieldTLS, tlsVerify) {
		case tlsVerify:
			st.tls = &tls.Config{ServerName: st.host, MinVersion: tls.VersionTLS12}
		case tlsEncrypt:
			// Encrypts without checking who answers. The person chose it
			// for a server whose certificate no authority has signed.
			st.tls = &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}
		case tlsOff:
		default:
			return st, invalid("the TLS choice %q is not known", target.Values[fieldTLS])
		}
	default:
		return st, invalid("the connection kind %q is not known", target.Values[fieldVia])
	}
	return st, nil
}

// placeholder is parsed only to obtain a configuration object from the library;
// every field that matters is then set by fill. Nothing is taken from the
// environment of the process or from a password file: the library reads those
// while parsing, and fill overwrites what it read.
const placeholder = "host=placeholder port=1 dbname=placeholder user=placeholder sslmode=disable"

// fill makes cfg connect to one database with the session's settings.
func (st settings) fill(cfg *pgconn.Config, database, application string) {
	cfg.Host = st.host
	cfg.Port = st.port
	cfg.Database = database
	cfg.User = st.user
	cfg.Password = st.password.Reveal()
	cfg.TLSConfig = st.tls
	// No fallback: a connection that was asked to be protected never
	// quietly becomes an unprotected one.
	cfg.Fallbacks = nil
	cfg.ConnectTimeout = 10 * time.Second
	// Nothing is taken from the process's environment: the map is replaced
	// whole.
	//
	// Every connection the driver opens (a session's pool, which reads the
	// grid, lists the tree and stops statements; a console; the test of a
	// connection, which is a sign-in) asks for UTF-8 at start-up. A setting
	// sent at start-up outranks a default of the database and of the role
	// (ALTER DATABASE ... SET, ALTER ROLE ... SET, which their owners may
	// set) and of the configuration file, and is the value RESET returns to
	// ("Setting Parameters", "RESET"; src/backend/utils/misc/guc.c,
	// PGC_S_CLIENT above PGC_S_DATABASE_USER). The fourth review's M3: the
	// pool asked for nothing, and under a database's client_encoding LATIN1
	// the grid showed 'Ã©' as "é" and 'é' as an empty text, both marked cut.
	// The server's own report of the encoding is checked once the
	// connection stands (checkEncoding).
	//
	// The settings that decide how the server writes a value as text are
	// sent the same way, so that a database's or a role's defaults cannot
	// make the grid or the console show a value otherwise than it is (the
	// fifth review's M4: under ALTER DATABASE ... SET extra_float_digits =
	// -15, 123456.789 was shown as 1e+05). From "Client Connection Defaults"
	// of the documentation of PostgreSQL 17:
	//   - extra_float_digits = 1: any value above zero writes float4 and
	//     float8 in the shortest form that reads back to the exact value ("the
	//     output is the shortest-precise format"); 1 is the server's own
	//     default. Zero and below round.
	//   - bytea_output = hex: the "escape" form writes bytes as octal escapes
	//     and printable bytes as themselves, which reads otherwise.
	//   - DateStyle = ISO: dates and times written as 2026-12-04 09:00:00.
	//     Only the output format is named; the order of day and month that
	//     the server reads ambiguous input with (DMY, MDY, YMD) then comes from
	//     the server's configuration file, not from a database's or a role's
	//     default (a value sent at start-up replaces those whole).
	//   - IntervalStyle = postgres: intervals written as 1 year 2 mons 3 days
	//     04:05:06, the server's own default, which every PostgreSQL reads
	//     back; sql_standard and iso_8601 are less plain to a reader, and
	//     postgres_verbose writes "@ 1 year" forms.
	// Deliberately not pinned, because they are the person's own choice or
	// change what a statement means rather than how a value is written:
	// TimeZone (a timestamp with time zone is shown in the session's zone,
	// which is what the person set or the database chose), lc_monetary and
	// lc_numeric (money is written in the locale the database was made for),
	// and standard_conforming_strings (read on every connection and followed
	// by the lexer, sql.go). search_path is fixed on the connections of a
	// session's pool only (ownSearchPath), not on a console's. A console
	// starts from the same values as the pool; after the person's own SET of
	// extra_float_digits, bytea_output, DateStyle or IntervalStyle the console
	// shows what the server then writes.
	cfg.RuntimeParams = map[string]string{
		"application_name": application, "client_encoding": "UTF8", "extra_float_digits": "1",
		"bytea_output": "hex", "DateStyle": "ISO", "IntervalStyle": "postgres",
	}
	cfg.ValidateConnect = func(_ context.Context, conn *pgconn.PgConn) error {
		return checkEncoding(conn.ParameterStatus("client_encoding"))
	}
	cfg.AfterConnect = nil
	// A sign-in must rest on the person's password (CodeNoPasswordCheck).
	// The server says how it signs a connection in by the messages it sends
	// before AuthenticationOk ("Message Flow", "Start-up";
	// "Message Formats"): AuthenticationCleartextPassword (pg_hba.conf's
	// password, and pam, ldap and radius, which check the same cleartext
	// password elsewhere), AuthenticationMD5Password (md5) or
	// AuthenticationSASL with SCRAM-SHA-256 (scram-sha-256, and md5 for a
	// role whose password is stored as a SCRAM secret) ask for the password
	// and check it ("Password Authentication"). trust, peer, ident and cert
	// send AuthenticationOk at once, without asking for anything ("Client
	// Authentication", "The pg_hba.conf File"); gss and sspi ask for a
	// ticket, not the password. require_auth names the exchanges the client
	// accepts: with password, md5 and scram-sha-256 the library refuses an
	// AuthenticationOk before it has answered one of them, and a request for
	// any other exchange, closes the connection and returns "require_auth
	// check failed" (pgconn's connect loop and require_auth.go, pgx v5.13.0,
	// which follows libpq's require_auth, "Parameter Key Words"). That
	// happens before ReadyForQuery, so neither ValidateConnect nor anything
	// of the driver's runs on such a connection. Every connection the driver
	// makes is filled here, the pools of every database (Activity and Stop
	// use the home database's) and the consoles, so the rule holds per
	// connection, as pg_hba.conf differs per database and address.
	// noPasswordCheck turns the error into the contract's code. Run on the
	// lab's 17 for trust (socket and TCP), peer, scram-sha-256, md5 and
	// password (TestASignInWithoutAPasswordIsRefused); ident, cert, gss,
	// sspi, pam, ldap and radius are not run.
	//
	// The cleartext exchange (password, and pam, ldap and radius) sends the
	// password itself ("Password Authentication": "the password is sent in
	// clear-text ... over an unprotected connection it can be sniffed"; a
	// server standing in for the real one gets it by asking). It is
	// accepted only where the connection is protected (protected): a local
	// socket, or TLS with the server's certificate verified. Elsewhere, on a
	// network connection without TLS or with TLS whose certificate is not
	// verified, only md5 and scram-sha-256 are accepted, and a request for
	// the password in clear text is refused before it is sent (the eighth
	// review's L3, run with a stand-in server;
	// TestACleartextPasswordGoesOnlyOverAProtectedConnection).
	cfg.RequireAuth = "md5,scram-sha-256"
	if st.protected() {
		cfg.RequireAuth = "password,md5,scram-sha-256"
	}
	cfg.OAuthTokenProvider = nil
	cfg.KerberosSrvName = ""
	cfg.KerberosSpn = ""
	// When a request ends, ask the server to stop the statement and keep the
	// connection: closing it would throw away the person's open transaction.
	// Only if the server does not answer within the delay is the connection
	// given up.
	cfg.BuildContextWatcherHandler = func(conn *pgconn.PgConn) ctxwatch.Handler {
		return &pgconn.CancelRequestContextWatcherHandler{Conn: conn, DeadlineDelay: 5 * time.Second}
	}
	// Every message from the server is bounded (maxMessage, or the
	// sign-in's lower bound: bodyLimit).
	cfg.BuildFrontend = func(r io.Reader, w io.Writer) *pgproto3.Frontend {
		f := pgproto3.NewFrontend(r, w)
		f.SetMaxBodyLen(st.bodyLimit())
		return f
	}
}

// clientCheckInterval is the value of client_connection_check_interval each
// connection of a session sends at start-up on a server that has the setting
// (checksClient).
//
// "Connection Settings" (PostgreSQL 14 to 18): "Sets the time interval
// between optional checks that the client is still connected, while running
// queries. The check is performed by polling the socket, and allows
// long-running queries to be aborted sooner if the kernel reports that the
// connection is closed. ... The default value is 0, which disables connection
// checks. Without connection checks, the server will detect the loss of the
// connection only at the next interaction with the socket, when it waits for,
// receives or sends data." The setting may be set by any user, so a setting
// sent at start-up is taken ("Setting Parameters"); the person may change it
// in a console, as any setting of their session.
//
// Why it is needed: a cancel and statement_timeout both arrive as
// query_canceled, which a function can catch (PL/pgSQL "Trapping Errors").
// The tool asks the server to stop a statement when the person's limit or
// request ends, and gives the connection up when the server has not answered
// within five seconds (BuildContextWatcherHandler, below): the backend then
// runs on, with its locks and its transaction, until it next touches the
// socket. The library closes the socket itself only after it has drained what
// the server still sends, for at most 15 seconds (pgconn's asyncClose); a
// backend that sends nothing holds the socket that long. With the check the
// backend ends within one interval of the socket's close, without it never
// (TestABackendEndsWhenTheToolLetsGo, on the lab's 16, 17 and 18).
//
// Why one second: the tool's limits are counted in seconds, and the five
// seconds the tool waits are already the wait that matters; one more second
// at most adds little to it. What the check costs is one poll of the socket
// per second while a statement runs, and nothing while the connection is
// idle. A shorter interval buys nothing the tool can show; a longer one
// holds the locks of a backend nobody waits for longer. What it cannot see:
// a peer gone without closing the connection (a network that fails between
// the two) is seen only when the kernel says so, through TCP keepalives,
// which this driver does not change.
const clientCheckInterval = "1s"

// checksClient reports whether a server of the version it reports
// (server_version) has client_connection_check_interval: 14 and later ("Release
// 14": "Add server parameter client_connection_check_interval"). A version that
// cannot be read is not sent the setting, which an older server refuses at
// start-up as a parameter it does not know.
func checksClient(version string) bool {
	first, _, _ := strings.Cut(version, ".")
	major, err := strconv.Atoi(first)
	return err == nil && major >= 14
}

// watchClient adds client_connection_check_interval to the start-up settings
// of a connection of s, once a connection has shown that the server has it
// (watchClientLate).
func (s *session) watchClient(cfg *pgconn.Config) {
	if s.checksClient.Load() {
		cfg.RuntimeParams["client_connection_check_interval"] = clientCheckInterval
	}
}

// watchClientLate sets client_connection_check_interval on a connection of
// the session's pool made before the session knew whether the server has it:
// the first, which signs in. The server reports its version at start-up
// (server_version, "Message Flow", "Start-up": ParameterStatus); when it has
// the setting, the connection sets it with SET (watchClientText) and every
// later connection of the session sends it at start-up (watchClient). The
// pool's connections are the driver's own, on which no text of the person runs.
func (s *session) watchClientLate(ctx context.Context, pc *pgconn.PgConn) error {
	if !checksClient(pc.ParameterStatus("server_version")) {
		return nil
	}
	s.checksClient.Store(true)
	_, err := pc.Exec(ctx, watchClientText).ReadAll()
	return err
}

// checkEncoding refuses a connection on which the server reports a
// client_encoding other than UTF8 after start-up ("Message Flow", "Start-up":
// the server reports client_encoding with ParameterStatus before it is ready).
// Every text this driver reads and every class it gives rests on UTF-8.
func checkEncoding(reported string) error {
	if reported == "UTF8" {
		return nil
	}
	return &engine.Error{Code: engine.CodeEngine, Position: -1, Message: bound(fmt.Sprintf(
		"the server sends text in the encoding %q although UTF8 was asked for at sign-in; this tool reads only UTF8, and the connection was closed",
		reported))}
}

// ownSearchPath is the search path of every connection of a session's pool,
// the connections that ask the driver's own questions (List, Describe, Read,
// Count, Activity, Stop, Open): pg_catalog, and the session's temporary schema
// named last. Sent at start-up, it outranks a default that the owner of a
// database or of a role may set with ALTER DATABASE ... SET, ALTER ROLE ...
// SET and ALTER ROLE ... IN DATABASE ... SET ("Setting Parameters";
// PGC_S_CLIENT above PGC_S_DATABASE_USER in src/backend/utils/misc/guc.c),
// so no schema of anybody's can come before pg_catalog and put a function,
// operator or type of its own in place of the server's: the sixth review's A
// had a database owner's set_config and obj_description run as the superuser
// who listed the database. Named last, pg_temp is searched after pg_catalog
// for relations and types, and never for functions and operators ("Schemas",
// "The Schema Search Path"); the pool makes no temporary object. The person's
// own tables are reached only by names written with their schema, quoted
// (qualified, read.go), so nothing of the person's is reached by the search
// path. What the pin costs: a Read's or Count's filter compares with the
// operators of pg_catalog, so a column of a type an extension made (citext,
// hstore and the like, whose operators live in the extension's schema) is
// compared by the built-in operator its type is cast to without asking, or
// the server refuses the filter. TestADefaultSearchPathRunsNothingOfItsOwn
// proves it on a private cluster.
const ownSearchPath = "pg_catalog, pg_temp"

func (st settings) connConfig(database, application string) (*pgx.ConnConfig, error) {
	cfg, err := pgx.ParseConfig(placeholder)
	if err != nil {
		return nil, invalid("the connection settings could not be prepared")
	}
	st.fill(&cfg.Config, database, application)
	return cfg, nil
}

// Open signs in to the server.
func (d Driver) Open(ctx context.Context, target engine.Target, secrets engine.Secrets) (engine.Session, error) {
	return d.open(ctx, target, secrets, engine.OpenOptions{})
}

// open signs in to the server under the options (OpenWith).
func (d Driver) open(ctx context.Context, target engine.Target, secrets engine.Secrets, o engine.OpenOptions) (engine.Session, error) {
	st, err := readTarget(target, secrets)
	if err != nil {
		return nil, err
	}
	st.apply(o)
	// A sign-in bound to a list of databases is made only to one of them:
	// each connection belongs to the one database it names ("Connection
	// Strings", libpq documentation, parameter dbname), so the bound is
	// held by never opening one to another (pool, Console).
	if err := st.listed.Check(st.database); err != nil {
		return nil, err
	}
	if st.password.Reveal() == "" {
		// No connection is made: a sign-in without a password rests on no
		// password whatever the server's rule (engine.Driver.Open).
		return nil, errNoPassword
	}
	s := newSession(st)
	ctx, done := s.bind(ctx)
	defer done()
	pool, err := s.conns(ctx, st.database)
	if err != nil {
		_ = s.Close()
		return nil, err
	}
	if st.refuse {
		// The first question asked as the user (the pool's round trip,
		// an empty statement, asks nothing).
		if err := s.privileged(ctx, pool); err != nil {
			_ = s.Close()
			return nil, err
		}
	}
	var user, version string
	err = pool.QueryRow(ctx, "SELECT current_user::pg_catalog.text, pg_catalog.current_setting('server_version')").Scan(&user, &version)
	if err != nil {
		_ = s.Close()
		return nil, s.wrap(ctx, err)
	}
	s.server = engine.Server{Product: "PostgreSQL", Version: version, User: user}
	answers := make(map[engine.Feature]engine.Answer)
	for id, a := range d.Declaration() {
		answers[id] = a
	}
	// A client program of an export or an import would sign in beside the
	// budget of connections (engine.Transfers).
	if st.budget != nil {
		engine.WithoutTransfers(answers)
	}
	s.features = engine.NewSet(answers)
	return s, nil
}
