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
		engine.SQLServerTimeLimit: yes,
		engine.ConnectSocket:      yes,
		engine.ConnectTLS:         yes,
	}
}

func (Driver) OwnFeatures() []engine.OwnFeature { return nil }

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
		{Key: fieldPassword, Kind: engine.FieldSecret, Label: "postgresql.form.password"},
		{Key: fieldDatabase, Kind: engine.FieldText, Label: "postgresql.form.database", Help: "postgresql.form.database.help",
			Required: true, Default: "postgres"},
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
	cfg.RuntimeParams = map[string]string{"application_name": application, "client_encoding": "UTF8"}
	cfg.ValidateConnect = func(_ context.Context, conn *pgconn.PgConn) error {
		return checkEncoding(conn.ParameterStatus("client_encoding"))
	}
	cfg.AfterConnect = nil
	cfg.KerberosSrvName = ""
	cfg.KerberosSpn = ""
	// When a request ends, ask the server to stop the statement and keep the
	// connection: closing it would throw away the person's open transaction.
	// Only if the server does not answer within the delay is the connection
	// given up.
	cfg.BuildContextWatcherHandler = func(conn *pgconn.PgConn) ctxwatch.Handler {
		return &pgconn.CancelRequestContextWatcherHandler{Conn: conn, DeadlineDelay: 5 * time.Second}
	}
	// Every message from the server is bounded (maxMessage).
	cfg.BuildFrontend = func(r io.Reader, w io.Writer) *pgproto3.Frontend {
		f := pgproto3.NewFrontend(r, w)
		f.SetMaxBodyLen(maxMessage)
		return f
	}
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
	st, err := readTarget(target, secrets)
	if err != nil {
		return nil, err
	}
	s := newSession(st)
	pool, err := s.pool(ctx, st.database)
	if err != nil {
		_ = s.Close()
		return nil, err
	}
	var user, version string
	err = pool.QueryRow(ctx, "SELECT current_user::text, current_setting('server_version')").Scan(&user, &version)
	if err != nil {
		_ = s.Close()
		return nil, s.wrap(ctx, err)
	}
	s.server = engine.Server{Product: "PostgreSQL", Version: version, User: user}
	answers := make(map[engine.Feature]engine.Answer)
	for id, a := range d.Declaration() {
		answers[id] = a
	}
	s.features = engine.NewSet(answers)
	return s, nil
}
