// Package mariadb is the driver for MariaDB and MySQL.
//
// One driver serves both products and reports which one it found in
// Server.Product. The engine's own documentation is the authority for what is
// written here: https://mariadb.com/docs/server/ for MariaDB and
// https://dev.mysql.com/doc/refman/8.4/en/ for MySQL (the pages are named beside
// the code that follows them).
//
// Only MariaDB has been run against this driver (the lab's MariaDB 11.8 from
// Debian's own package). Every branch written for MySQL follows MySQL's
// documentation and is untested.
package mariadb

import (
	"context"
	"crypto/tls"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/CelikBros/celikdbmanager/internal/budget"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// ID is the driver's identifier.
const ID = "mariadb"

// The products the driver tells apart, as Server.Product names them.
const (
	productMariaDB = "MariaDB"
	productMySQL   = "MySQL"
)

// Driver is the MariaDB / MySQL driver.
type Driver struct{}

// New returns the driver.
func New() engine.Driver { return Driver{} }

func (Driver) Info() engine.Info { return engine.Info{ID: ID, Name: "MariaDB / MySQL"} }

func (Driver) Declaration() engine.Declaration {
	yes := engine.Answer{Support: engine.Supported}
	return engine.Declaration{
		engine.TreeBrowse: yes,
		engine.DataRead:   yes,
		engine.SQLRun:     yes,
		engine.SQLCancel:  yes,
		engine.ActivityList: {Support: engine.Differs,
			Note: "Without the PROCESS right a user sees only the statements of their own connections."},
		engine.DataCountEstimate: {Support: engine.Differs,
			Note: "The figure is the storage engine's own: exact for some engines, an estimate that may be far off for InnoDB; a view is always counted."},
		engine.SQLServerTimeLimit: {Support: engine.Differs,
			Note: "MariaDB ends any statement that runs past its limit; MySQL ends only SELECT statements."},
		engine.ConnectSocket:        yes,
		engine.ConnectTLS:           yes,
		engine.StructureRead:        yes,
		engine.StructureIndexes:     yes,
		engine.StructureForeignKeys: yes,
		engine.StructureReferencing: {Support: engine.Differs,
			Note: "Only the foreign keys of tables in the same database are shown."},
		engine.StructureChecks: {Support: engine.Differs,
			Note: "Shown on MariaDB only, not on MySQL."},
		engine.DataChange: {Support: engine.Differs,
			Note: "On MariaDB only, not on MySQL; a table whose storage engine cannot roll back is changed one row at a time, and what a failed change did there stays."},
		engine.StructureChange: {Support: engine.Differs,
			Note: "On MariaDB only, not on MySQL; a plan is one statement, which the engine makes whole or not at all, and which commits at once."},
		engine.StructureColumnPlace: {Support: engine.Differs, Note: "On MariaDB only, not on MySQL."},
		engine.StructureIndexCondition: {Support: engine.NotSupported,
			Note: "The engine indexes every row of a table."},
		engine.StructureIndexPrefix: {Support: engine.Differs, Note: "On MariaDB only, not on MySQL."},
		engine.StructureIndexRename: {Support: engine.Differs, Note: "On MariaDB only, not on MySQL."},
		engine.DefinitionChange: {Support: engine.Differs,
			Note: "On MariaDB only, not on MySQL; each change is one statement that commits at once, a stored routine and a trigger cannot be renamed, and the server does not refuse a drop that others depend on."},
		engine.TransferExport: {Support: engine.Differs,
			Note: "MariaDB only, not MySQL; mariadb-dump must be on this computer."},
		engine.TransferImport: {Support: engine.Differs,
			Note: "MariaDB only, not MySQL; mariadb must be on this computer; the file does not run in one transaction, so a failure keeps what ran before it; a user with rights beyond databases is refused."},
	}
}

func (Driver) OwnFeatures() []engine.OwnFeature { return nil }

// OwnKinds: an event is the engine's own ("CREATE EVENT"). A sequence is the
// shared kind.
func (Driver) OwnKinds() []engine.OwnKind {
	return []engine.OwnKind{{Kind: KindEvent, Title: kindEventTitle, Group: kindEventGroup}}
}

// The driver's own columns of its sections.
const (
	colIgnored = ID + ":ignored"
	colPrefix  = ID + ":prefix"
	colLevel   = ID + ":level"
	colMatch   = ID + ":match"
)

func column(key string, kind engine.CellKind) engine.SectionColumn {
	return engine.SectionColumn{Key: key, Kind: kind}
}

func own(key string, kind engine.CellKind) engine.SectionColumn {
	return engine.SectionColumn{Key: key, Kind: kind, Title: engine.Text(strings.Replace(key, ":", ".column.", 1))}
}

// Sections: the shared sections of a table, each with what this engine adds.
func (Driver) Sections() []engine.SectionInfo {
	table := []engine.Kind{engine.KindTable}
	return []engine.SectionInfo{
		{ID: engine.StructureIndexes, Kinds: table, Columns: []engine.SectionColumn{
			column("name", engine.CellText), column("kind", engine.CellWord), column("columns", engine.CellNames),
			own(colPrefix, engine.CellNames), column("method", engine.CellText), own(colIgnored, engine.CellFlag),
			column("comment", engine.CellText)}},
		{ID: engine.StructureForeignKeys, Kinds: table, Columns: []engine.SectionColumn{
			column("name", engine.CellText), column("columns", engine.CellNames), column("target", engine.CellRef),
			column("target_columns", engine.CellNames), column("on_update", engine.CellWord), column("on_delete", engine.CellWord),
			own(colMatch, engine.CellText)}},
		{ID: engine.StructureReferencing, Kinds: table, Columns: []engine.SectionColumn{
			column("name", engine.CellText), column("source", engine.CellRef), column("columns", engine.CellNames),
			column("target_columns", engine.CellNames), column("on_update", engine.CellWord), column("on_delete", engine.CellWord)}},
		{ID: engine.StructureChecks, Kinds: table, Columns: []engine.SectionColumn{
			column("name", engine.CellText), column("expression", engine.CellCode), column("columns", engine.CellNames),
			own(colLevel, engine.CellText)}},
	}
}

// Hierarchy has one level: in this engine a database and a schema are the same
// thing ("CREATE DATABASE": "CREATE SCHEMA is a synonym").
func (Driver) Hierarchy() []engine.Level {
	return []engine.Level{{Kind: engine.KindDatabase, Title: "mariadb.level.database"}}
}

// Keys of the connection form.
const (
	fieldVia      = "via"
	fieldHost     = "host"
	fieldPort     = "port"
	fieldSocket   = "socket"
	fieldUser     = "user"
	fieldPassword = "password"
	fieldTLS      = "tls"

	viaNetwork = "network"
	viaSocket  = "socket"

	tlsVerify  = "verify"
	tlsEncrypt = "encrypt"
	tlsOff     = "off"

	defaultPort   = "3306"
	defaultSocket = "/run/mysqld/mysqld.sock"
)

// ConnectionForm asks for no "first database": a connection to this engine
// need not name one, and every statement the driver writes names its database.
func (Driver) ConnectionForm() []engine.Field {
	network := &engine.When{Key: fieldVia, Values: []string{viaNetwork}}
	return []engine.Field{
		{Key: fieldVia, Kind: engine.FieldChoice, Label: "mariadb.form.via", Required: true, Default: viaNetwork,
			Choices: []engine.Choice{
				{Value: viaNetwork, Label: "mariadb.form.via.network"},
				{Value: viaSocket, Label: "mariadb.form.via.socket"},
			}},
		{Key: fieldHost, Kind: engine.FieldText, Label: "mariadb.form.host", Required: true, ShownWhen: network},
		{Key: fieldPort, Kind: engine.FieldNumber, Label: "mariadb.form.port", Required: true, Default: defaultPort, ShownWhen: network},
		{Key: fieldSocket, Kind: engine.FieldPath, Label: "mariadb.form.socket", Help: "mariadb.form.socket.help",
			Required: true, Default: defaultSocket, ShownWhen: &engine.When{Key: fieldVia, Values: []string{viaSocket}}},
		{Key: fieldTLS, Kind: engine.FieldChoice, Label: "mariadb.form.tls", Help: "mariadb.form.tls.help",
			Required: true, Default: tlsVerify, ShownWhen: network,
			Choices: []engine.Choice{
				{Value: tlsVerify, Label: "mariadb.form.tls.verify"},
				{Value: tlsEncrypt, Label: "mariadb.form.tls.encrypt"},
				{Value: tlsOff, Label: "mariadb.form.tls.off"},
			}},
		{Key: fieldUser, Kind: engine.FieldText, Label: "mariadb.form.user", Required: true},
		{Key: fieldPassword, Kind: engine.FieldSecret, Label: "mariadb.form.password", Required: true},
	}
}

// settings is a checked Target.
type settings struct {
	network  string // "tcp" or "unix"
	address  string // host:port, or the socket's path
	user     string
	password engine.Secret
	tls      *tls.Config
	// The options of a sign-in (apply): the budget of connections, nil for
	// none; whether a privileged user is refused; the bound of one row, 0
	// for maxRow.
	budget *budget.Budget
	refuse bool
	maxRow int
	// listed is the databases the sign-in may reach, nil for every one
	// (engine.OpenOptions.Databases; see listed.go).
	listed *engine.Listed
}

// protected reports whether the connection is one the password itself may
// cross (signin.go): the Unix socket, or TLS with the server's certificate
// verified.
func (st settings) protected() bool {
	return st.network == "unix" || st.tls != nil && !st.tls.InsecureSkipVerify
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
	st.user = value(fieldUser, "")
	if st.user == "" {
		return st, invalid("no user name was given")
	}
	st.password = secrets[fieldPassword]

	switch value(fieldVia, viaNetwork) {
	case viaSocket:
		st.network = "unix"
		st.address = value(fieldSocket, defaultSocket)
		if !strings.HasPrefix(st.address, "/") {
			return st, invalid("the socket %q is not an absolute path", st.address)
		}
	case viaNetwork:
		host := value(fieldHost, "")
		if host == "" || strings.ContainsAny(host, "/ ") {
			return st, invalid("no host name was given")
		}
		port, err := strconv.ParseUint(value(fieldPort, defaultPort), 10, 16)
		if err != nil || port == 0 {
			return st, invalid("the port %q is not a port number", target.Values[fieldPort])
		}
		st.network = "tcp"
		st.address = net.JoinHostPort(host, strconv.FormatUint(port, 10))
		switch value(fieldTLS, tlsVerify) {
		case tlsVerify:
			st.tls = &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
		case tlsEncrypt:
			// Encrypts without checking who answers. The person chose it
			// for a server whose certificate no authority has signed. A
			// sign-in that would hand the password itself to the server
			// (sha256_password, the full sign-in of caching_sha2_password)
			// is refused on it, as without TLS (signin.go).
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

// config builds the library's configuration in code, field by field. Nothing is
// taken from the environment of the process, from an option file (the library
// reads none) or from a connection string a person typed: no DSN is ever
// parsed. Every field that has a default in the library is set here on
// purpose.
func (st settings) config() *mysql.Config {
	cfg := mysql.NewConfig()
	cfg.User = st.user
	cfg.Passwd = st.password.Reveal()
	cfg.Net = st.network
	cfg.Addr = st.address
	// No default database: every statement the driver writes names its
	// database, and a console chooses its own with USE.
	cfg.DBName = ""
	// No session settings are sent on connecting: the server's own apply.
	cfg.Params = nil
	// The character set is the one the library announces in its first
	// packet, utf8mb4 (collation utf8mb4_general_ci, number 45): the whole
	// of Unicode in UTF-8, so names and text travel exactly. No SET NAMES is
	// sent afterwards.
	cfg.Collation = ""
	// Date and time values are not turned into Go times: they travel as the
	// engine's own text. Loc is then never used; it is set to UTC anyway.
	cfg.ParseTime = false
	cfg.Loc = time.UTC
	// The protection the person chose, and no fallback: a connection asked to
	// be protected never quietly becomes an unprotected one.
	cfg.TLS = st.tls
	cfg.TLSConfig = ""
	cfg.AllowFallbackToPlaintext = false
	// mysql_native_password is a challenge and a response: the password does
	// not cross the network. MariaDB accounts made with a password use it
	// (the lab's do), so it must be allowed. The cleartext plugin (the password itself on the
	// wire) and the pre-4.1 scheme (broken) are refused. The two methods
	// that hand the password itself to the server, in clear or under a key
	// the server names (sha256_password, the full sign-in of
	// caching_sha2_password), do so only on a protected connection
	// (signin.go).
	cfg.AllowNativePasswords = true
	cfg.AllowCleartextPasswords = false
	cfg.AllowOldPasswords = false
	// No server key is named, so none of the program's registered keys is
	// used.
	cfg.ServerPubKey = ""
	// Values travel as parameters of a statement the server prepares; the
	// library never pastes them into the text.
	cfg.InterpolateParams = false
	// One statement per request: a text with two statements is refused by
	// the server, which is what makes the split and its classes binding.
	cfg.MultiStatements = false
	// LOAD DATA LOCAL INFILE would let the server ask for a file of this
	// machine. No file is allowed, and the driver registers none.
	cfg.AllowAllFiles = false
	// The count of changed rows is the engine's own meaning, not the count of
	// matched rows.
	cfg.ClientFoundRows = false
	cfg.ColumnsWithAlias = false
	cfg.RejectReadOnly = false
	// A pooled connection that died while idle is noticed before it is used.
	cfg.CheckConnLiveness = true
	// The largest packet this side sends: the library's default, 64 MiB.
	// Leaving it 0 would ask the server on every connection.
	cfg.MaxAllowedPacket = 64 << 20
	// Connecting gives up after ten seconds. Reading and writing have no
	// time limit of their own: a statement's limit is its context's, and the
	// driver stops it on the server (see guard).
	cfg.Timeout = 10 * time.Second
	cfg.ReadTimeout = 0
	cfg.WriteTimeout = 0
	// The library's own messages are not written anywhere.
	cfg.Logger = &mysql.NopLogger{}
	// The dial is the driver's own, so that a dialer another part of the
	// program registered with the library is never used. It reads every
	// connection under the bound of one row (maxRow).
	cfg.DialFunc = dial(&net.Dialer{KeepAlive: 30 * time.Second}, st.budget, st.rowLimit())
	// Shown to the server's administrators beside the connection.
	cfg.ConnectionAttributes = "program_name:celikdbmanager"
	return cfg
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
	if st.password.Reveal() == "" {
		// No connection is made: an account without a password signs in
		// with the empty one, and the server would not tell
		// (passwordChecked; engine.Driver.Open).
		return nil, errNoPassword
	}
	s, err := newSession(st)
	if err != nil {
		return nil, err
	}
	ctx, done := s.bind(ctx)
	defer done()
	var version, user string
	// A privileged user, and under a list an account whose rights reach
	// outside it, are refused on every connection, this first one
	// included, before the pool hands it out (checked, grantsChecked).
	err = s.withConn(ctx, func(p *pinned) error {
		// VERSION() names MariaDB in its text; MySQL's does not
		// ("VERSION", both manuals). USER() is the name the sign-in was
		// made with and the host it came from.
		_, err := p.one(ctx, "SELECT VERSION(), USER()", nil, &version, &user)
		return err
	})
	if err != nil {
		_ = s.Close()
		return nil, err
	}
	if i := strings.LastIndexByte(user, '@'); i >= 0 {
		user = user[:i]
	}
	product := productMySQL
	if strings.Contains(strings.ToLower(version), "mariadb") {
		product = productMariaDB
	}
	s.server = engine.Server{Product: product, Version: version, User: user}
	s.mariadb = product == productMariaDB

	answers := make(map[engine.Feature]engine.Answer)
	for id, a := range d.Declaration() {
		answers[id] = a
	}
	if s.mariadb {
		// max_statement_time ends any statement ("Aborting Statements that
		// Exceed a Certain Time to Execute", MariaDB).
		answers[engine.SQLServerTimeLimit] = engine.Answer{Support: engine.Supported}
	} else {
		// max_execution_time ends read-only SELECT statements only
		// ("Server System Variables", MySQL).
		answers[engine.SQLServerTimeLimit] = engine.Answer{Support: engine.Differs,
			Note: "MySQL ends only SELECT statements that run past their limit."}
		// MySQL's CHECK_CONSTRAINTS has no TABLE_NAME ("The
		// INFORMATION_SCHEMA CHECK_CONSTRAINTS Table", MySQL); its table is
		// in TABLE_CONSTRAINTS. The driver reads MariaDB's column, and no
		// MySQL server was run, so the section is not offered there.
		answers[engine.StructureChecks] = engine.Answer{Support: engine.NotSupported,
			Note: "This driver reads check constraints on MariaDB only."}
		// A change uses SET STATEMENT and INSERT ... RETURNING, which are
		// MariaDB's (change.go), and no MySQL server was run.
		answers[engine.DataChange] = engine.Answer{Support: engine.NotSupported,
			Note: "This driver changes rows on MariaDB only."}
		// A change of structure uses SET STATEMENT, which is MariaDB's
		// (tables.go), and no MySQL server was run.
		for _, f := range []engine.Feature{engine.StructureChange, engine.StructureColumnPlace,
			engine.StructureIndexPrefix, engine.StructureIndexRename, engine.DefinitionChange} {
			answers[f] = engine.Answer{Support: engine.NotSupported, Note: "This driver changes structure on MariaDB only."}
		}
		// Export and import are described for MariaDB's own client
		// programs, and were run against MariaDB only (transfer.go).
		answers[engine.TransferExport] = engine.Answer{Support: engine.NotSupported, Note: "MariaDB only."}
		answers[engine.TransferImport] = engine.Answer{Support: engine.NotSupported, Note: "MariaDB only."}
	}
	// A client program of an export or an import would sign in beside the
	// budget of connections (engine.Transfers).
	if st.budget != nil {
		engine.WithoutTransfers(answers)
	}
	s.features = engine.NewSet(answers)
	return s, nil
}

// newPool opens the library's pool for one purpose of a session. Every
// connection of every pool (the session's, from which the grid, the tree and
// the consoles take theirs, and the control pool) is checked before it is
// used (checked).
func newPool(st settings, maxOpen, maxIdle int) (*sql.DB, error) {
	connector, err := mysql.NewConnector(st.config())
	if err != nil {
		return nil, invalid("the connection settings could not be prepared")
	}
	db := sql.OpenDB(checked{Connector: connector, network: st.network, protected: st.protected(), refuse: st.refuse, listed: st.listed})
	db.SetMaxOpenConns(maxOpen)
	db.SetMaxIdleConns(maxIdle)
	db.SetConnMaxIdleTime(2 * time.Minute)
	return db, nil
}

// checked is a connector whose every new connection is checked to read and
// send text in utf8mb4 before the pool hands it out, and closed otherwise.
//
// The library announces utf8mb4 in its first packet, and the server takes it
// for character_set_client, character_set_connection and
// character_set_results ("Setting Character Sets and Collations"). Two things
// on the server's side change that after the sign-in: init_connect, a
// statement the server runs at the start of every connection of a user without
// the right to skip it ("init_connect"), which may SET any of the three; and
// the option skip-character-set-client-handshake, under which the server
// ignores what the client announced and uses its own defaults
// ("mariadbd Options"). The fifth review's M5: either made a connection read
// the person's text in another character set than the one this driver's
// lexer follows (withCharset), or send results in it. Checked on the lab's
// MariaDB 11.8 on a private server (TestEveryConnectionReadsUTF8MB4,
// review5_test.go).
//
// Before that, each connection must rest on the person's password
// (passwordChecked); one that does not is closed before anything else runs
// on it. After it, under engine.OpenOptions.RefusePrivileged or
// engine.OpenOptions.Databases, the account's grants are read and the
// connection refused when they reach beyond its own databases or the list
// (grantsChecked): on every connection, so that a grant made after the
// sign-in is seen at the next connection.
type checked struct {
	driver.Connector
	// network is "tcp" or "unix", the way every connection is made.
	network string
	// protected: the password itself may be handed to the server
	// (signin.go, settings.protected).
	protected bool
	// refuse and listed are the sign-in's (settings).
	refuse bool
	listed *engine.Listed
}

func (c checked) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(context.WithValue(ctx, protectedKey{}, c.protected))
	if err != nil {
		return nil, err
	}
	if err := passwordChecked(ctx, conn, c.network); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := charsets(ctx, conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := grantsChecked(ctx, conn, c.refuse, c.listed); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// charsets refuses a connection whose character_set_client,
// character_set_connection or character_set_results is not utf8mb4 (a NULL
// character_set_results, which sends every value unconverted, included).
func charsets(ctx context.Context, conn driver.Conn) error {
	q, ok := conn.(driver.QueryerContext)
	if !ok {
		return &engine.Error{Code: engine.CodeEngine, Position: -1, Message: "the connection's character sets could not be checked"}
	}
	rows, err := q.QueryContext(ctx, "SELECT @@character_set_client, @@character_set_connection, @@character_set_results", nil)
	if err != nil {
		return err
	}
	defer rows.Close()
	values := make([]driver.Value, 3)
	if err := rows.Next(values); err != nil {
		if errors.Is(err, io.EOF) {
			err = &engine.Error{Code: engine.CodeEngine, Position: -1, Message: "the connection's character sets could not be read"}
		}
		return err
	}
	names := make([]string, 3)
	good := true
	for i, v := range values {
		switch v := v.(type) {
		case []byte:
			names[i] = string(v)
		case string:
			names[i] = v
		default:
			names[i] = "NULL"
		}
		good = good && names[i] == "utf8mb4"
	}
	if good {
		return nil
	}
	return &engine.Error{Code: engine.CodeEngine, Position: -1, Message: bound(fmt.Sprintf(
		"after sign-in the server reads text in %s and %s and sends results in %s (character_set_client, "+
			"character_set_connection, character_set_results), although utf8mb4 was asked for; the server's "+
			"init_connect or its option skip-character-set-client-handshake changes them. This tool reads only "+
			"utf8mb4, and the connection was closed", names[0], names[1], names[2]))}
}
