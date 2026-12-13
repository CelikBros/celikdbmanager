package mariadb

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// This file describes the commands of export and import (engine.Transfers):
// mariadb-dump writes an SQL file, the mariadb client runs one. Both are
// MariaDB's own programs; a MySQL server is not offered either (Open).
//
// The password reaches the program in an option file only, named by
// --defaults-file ("Configuring MariaDB with Option Files": "--defaults-file=#
// Only read default options from the given file #", which must be the first
// option), never in an argument, which every account of the machine can read
// in the process list, nor in MYSQL_PWD ("mariadb Command-Line Client": the
// environment of a process is readable as well). Since the file is the only
// option file read, no option file of the system or of the tool's own account
// (a [client] group that turns TLS off, names another user or allows local
// files) changes the command. The runner hands it to the program readable by
// the tool's own account only, for the run only (engine.CommandFile: on Linux
// a sealed file in memory named /dev/fd/N, which the lab's mariadb and
// mariadb-dump read as their option file; the client ignores an option file
// others may write, "Configuring MariaDB with Option Files").
//
// The connection is the session's own: the user, the host and port over TCP
// or the socket, and the protection the person chose, as the client's options
// name them ("mariadb Command-Line Client", "Securing Connections for Client
// and Server"): verify is --ssl with --ssl-verify-server-cert and --ssl-fp,
// the fingerprint of the certificate the session verified (clientpin.go),
// encrypt is --ssl with --skip-ssl-verify-server-cert, off is --skip-ssl.

// The client programs and the least version the work needs: the import's
// guard, --sandbox ("mariadb Command-Line Client", --sandbox: "Disallow
// commands that access the file system"), came to each release series then
// kept in its own minor version of May 2024 ("MariaDB Dump File Compatibility
// Change", 17 May 2024: "The change is happening / has happened in MariaDB
// 10.5.25, 10.6.18, 10.11.8, 11.0.6, 11.1.5, 11.2.4 and 11.4.2", with the
// client's --sandbox and the line mariadb-dump writes first that switches it
// on). leastClient is the least of the newest of them, and every later series
// has it from its first version; olderSeries are the others. A series the
// guard never came to (10.4 and older, 10.7 to 10.10, which had ended, and
// 11.3) is refused. The least is the same for the dump, which writes that
// line ("mariadb-dump", first line of the file).
const (
	programDump = "mariadb-dump"
	programLoad = "mariadb"
)

var (
	leastClient = []int{11, 4, 2}
	olderSeries = [][]int{{10, 5, 25}, {10, 6, 18}, {10, 11, 8}, {11, 0, 6}, {11, 1, 5}, {11, 2, 4}}
)

// The engine's own choices of an export.
const (
	// optionDropFirst writes, before each table and view, a statement that
	// drops it ("mariadb-dump", --add-drop-table, on by default there; off
	// here unless chosen, as for the other engine).
	optionDropFirst = "drop_first"
	// optionRoutines adds the stored procedures and functions
	// ("mariadb-dump", --routines).
	optionRoutines = "routines"
	// optionEvents adds the scheduled events ("mariadb-dump", --events).
	optionEvents = "events"
)

// ExportForm implements engine.TransferForms.
func (Driver) ExportForm() []engine.Field {
	return []engine.Field{
		{Key: optionDropFirst, Kind: engine.FieldToggle, Label: "mariadb.transfer.drop_first",
			Help: "mariadb.transfer.drop_first.help", Default: "false"},
		{Key: optionRoutines, Kind: engine.FieldToggle, Label: "mariadb.transfer.routines",
			Help: "mariadb.transfer.routines.help", Default: "true"},
		{Key: optionEvents, Kind: engine.FieldToggle, Label: "mariadb.transfer.events",
			Help: "mariadb.transfer.events.help", Default: "false"},
	}
}

// ImportForm implements engine.TransferForms: an import has no choices of its
// own.
func (Driver) ImportForm() []engine.Field { return nil }

// maxPasswordFile bounds the password an option file carries: the client reads
// the file line by line into a buffer of 4096 bytes (mysys, my_default.c), and
// an escaped password takes at most twice its length.
const maxPasswordFile = 1024

// errOptionFile refuses a password the option file cannot carry.
var errOptionFile = &engine.Error{Code: engine.CodeNotSupported, Position: -1,
	Message: "the password holds a line break or is longer than the client programs' option file carries"}

// optionQuote writes a value of an option file in double quotes: a backslash and
// a double quote inside are escaped with a backslash ("Configuring MariaDB with
// Option Files": the escape sequences \\ and \" in a value; inside quotes a "#"
// starts no comment and spaces at either end are kept).
func optionQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// clientArgs describes how a client program reaches the server as the
// session's user: the option file first, then the connection, then how it may
// sign in (signInArgs). Under TLS verified over TCP the client is held to the
// certificate the session's own verification accepted (serverFingerprint,
// settings.clientArgs).
func (s *session) clientArgs(ctx context.Context) ([]engine.Arg, engine.CommandFile, error) {
	fingerprint := ""
	if s.settings.pinned() {
		fp, err := s.serverFingerprint(ctx)
		if err != nil {
			return nil, engine.CommandFile{}, err
		}
		fingerprint = fp
	}
	return s.settings.clientArgs(fingerprint)
}

// clientArgs is the command's connection for settings st; fingerprint is the
// one serverFingerprint read under TLS verified over TCP, "" otherwise.
func (st settings) clientArgs(fingerprint string) ([]engine.Arg, engine.CommandFile, error) {
	password := st.password.Reveal()
	if strings.ContainsAny(password, "\r\n\x00") || len(password) > maxPasswordFile {
		return nil, engine.CommandFile{}, errOptionFile
	}
	if st.pinned() != (fingerprint != "") || fingerprint != "" && !validFingerprint(fingerprint) {
		// Never a verified connection without the fingerprint, nor one that
		// is not verified with one.
		return nil, engine.CommandFile{}, errNoFingerprint
	}
	file := engine.CommandFile{Name: "options", Content: engine.NewSecret("[client]\npassword=" + optionQuote(password) + "\n")}
	args := []engine.Arg{
		{Text: "--defaults-file=", File: "options"},
		{Text: "--user=" + st.user},
	}
	switch st.network {
	case "unix":
		// The session asks for no TLS over the local socket, and neither
		// does the client: from 11.4 the client asks for TLS by default
		// ("Zero-Configuration SSL": "SSL is enabled and verified by
		// default"), and over a socket of a server that offers none it would
		// end the connection ("TLS/SSL error: SSL is required, but the
		// server does not support it", seen in the lab with the programs of
		// 11.8.9: TestTheClientProgramHandsThePasswordOverOnlyWhereTheSessionDoes).
		args = append(args, engine.Arg{Text: "--protocol=SOCKET"}, engine.Arg{Text: "--socket=" + st.address}, engine.Arg{Text: "--skip-ssl"})
	default:
		host, port, err := net.SplitHostPort(st.address)
		if err != nil {
			return nil, engine.CommandFile{}, invalid("the address %q cannot be read", st.address)
		}
		args = append(args, engine.Arg{Text: "--protocol=TCP"}, engine.Arg{Text: "--host=" + host}, engine.Arg{Text: "--port=" + port})
		switch {
		case st.tls == nil:
			args = append(args, engine.Arg{Text: "--skip-ssl"})
		case st.tls.InsecureSkipVerify:
			args = append(args, engine.Arg{Text: "--ssl"}, engine.Arg{Text: "--skip-ssl-verify-server-cert"})
		default:
			// The client is given the fingerprint of the one certificate
			// the session verified for this host (pinArgs).
			args = append(args, pinArgs(fingerprint)...)
		}
	}
	return append(args, signInArgs(st)...), file, nil
}

// signInArgs hold the client to the session's rule of signing in (signin.go):
// the password itself goes to the server only on a protected connection. The
// client library, left to itself, does otherwise: on TCP without TLS, over TLS
// that was not verified, and over TLS that the person chose verified, mariadb
// and mariadb-dump both hand the password over to a server that switches the
// sign-in to mysql_clear_password or dialog (in clear) or to sha256_password
// or caching_sha2_password (under a key the server names); seen in the lab
// with the programs of 11.8.9 and a stand-in server whose certificate no
// authority signed (TestTheClientProgramHandsThePasswordOverOnlyWhereTheSessionDoes,
// run with and without the option below). Under TLS verified the client is
// held to the one certificate the session's own verification accepted for the
// host, by its fingerprint (pinArgs), and refuses any other in the TLS
// handshake, before its first byte of the sign-in (seen in the lab with the
// programs of 11.8.9 and stand-ins of every kind of certificate the session
// refuses: TestTheClientSignsInOnlyToTheCertificateTheSessionVerified). A
// switch to mysql_old_password, which the session's library refuses
// (AllowOldPasswords is false), the programs of 11.4.2 and newer do not
// answer either way (clientCheck).
//
// And on every TCP connection the client is given --plugin-dir ("mariadb
// Command-Line Client": "Directory for client-side plugins"): every method but
// mysql_native_password is a plugin the client loads from that directory
// (dialog.so, mysql_clear_password.so, sha256_password.so,
// caching_sha2_password.so, client_ed25519.so and parsec.so in the lab's
// libmariadb3), and the directory named is the option file the client is
// handed, a file, under which no plugin can be found or made. What is left is
// the answer of mysql_native_password: a scramble of the password with the
// server's challenge, which a server that chose the challenge can try
// passwords against offline. The session itself sends the same scramble on
// the same connections (signin.go: mysql_native_password over TCP without TLS
// and over TLS not verified), so that the client gives a server no more than
// the session gives it; under TLS verified the session sends it only to a
// server whose certificate its verification accepted, and the client only to
// the one whose certificate that was (pinArgs). The directory stays closed under TLS
// verified as well: the session's own rule allows the methods that take the
// password there, but the tool keeps to one rule for every TCP connection of
// the client programs until each method is proven with them. What an account
// can then export and import, by its sign-in method: mysql_native_password,
// over the socket and over TCP whatever the TLS choice; ed25519, parsec,
// caching_sha2_password, sha256_password and the methods of PAM (dialog,
// mysql_clear_password) and GSSAPI, over the socket only: over TCP the client
// cannot load the method, and the export or import fails with the client's
// words in the job's log, while the session itself signs in as signin.go
// allows. On the socket the client loads its methods as it would.
func signInArgs(st settings) []engine.Arg {
	var args []engine.Arg
	if st.network != "unix" {
		args = append(args, engine.Arg{Text: "--plugin-dir=", File: "options"})
	}
	return args
}

// versionCheck is the check of a client program's version: its first line
// names the server release it came with ("mariadb-dump from 11.8.9-MariaDB,
// client 10.20 for debian-linux-gnu (x86_64)" as the lab's 11.8.9 writes it;
// older releases write "Ver 10.19 Distrib 10.11.6-MariaDB"). The line starts
// with the name the program was started by, which is its whole path when it
// was started by one, as the runner does ("/usr/bin/mariadb-dump from ...",
// seen in the lab): the runner looks the program up in the system's own
// directories and starts it by that path, which begins with a slash and
// holds no blank, so only such a path, or the bare name, is taken before
// the name; any other text there refuses the line. older takes the older
// release series (olderSeries) as well; without them only leastClient and
// newer are taken, and the fix says why.
func versionCheck(program string, older bool) engine.VersionCheck {
	check := engine.VersionCheck{
		Args:    []string{"--version"},
		Pattern: `^(?:/[^ /]+(?:/[^ /]+)*/)?` + regexp.QuoteMeta(program) + ` +(?:from|Ver [0-9.]+ Distrib) ([0-9]+)\.([0-9]+)\.([0-9]+)-MariaDB`,
		Least:   leastClient,
		Fix:     "mariadb.transfer.fix_client_network",
	}
	if older {
		check.Series, check.Fix = olderSeries, "mariadb.transfer.fix_client"
	}
	return check
}

// clientCheck is the check of a client program of this session. A client of
// a series older than leastClient answers the server's switch of the sign-in
// to mysql_old_password with a hash of the password made from the server's
// challenge, from which the password can be sought offline: its library
// takes that method unless it is left out of a list of allowed methods
// (Connector/C, MARIADB_OPT_RESTRICTED_AUTH, "restricted-auth"), which the
// programs offer no option for and set only from an option file their
// library is told to read, which the programs do not tell it; the library's
// secure_auth refuses only a server that offers the old sign-in from the
// start, not one that switches to it. Connector/C 3.4.0 refuses the method
// unless it is listed ("disable mysql_old_password by default", CONC-680):
// its plugins/auth/CMakeLists.txt registers the method DISABLED, and
// run_plugin_auth refuses a disabled method where no list is set. The
// server's source at each release tag carries the library as its libmariadb
// submodule: 3.4.0 in 11.4.2 and 11.5.1, 3.4.1 in 11.6.1, 3.4.3 in 11.7.1,
// 3.4.10 in 11.8.9, each with the method disabled; 3.3.10 in 10.6.18,
// 10.11.8, 11.0.6, 11.1.5 and 11.2.4, 3.3.17 in 10.11.14, 3.1.23 in 10.5.25,
// without. Seen in the lab: the programs of 10.11.14 answer the switch over
// TCP without TLS and with TLS unverified, those of 11.8.9 do not
// (TestTheClientProgramHandsThePasswordOverOnlyWhereTheSessionDoes).
//
// So the older series are taken only over the local socket, where the
// server is the machine's own before the sign-in. Under TLS verified over
// TCP they are not taken either: the client must be held to the certificate
// the session verified (pinArgs), and the programs of those series have no
// option to name a fingerprint (--ssl-fp, which the server's
// include/sslopt-longopts.h has in 11.4.2 and not in 10.5.25, 10.6.18,
// 10.11.14 or 11.2.4); given authorities instead, their library checks the
// host only as its own rules say, which accept certificates the session
// refuses (a name only in the subject's common name; pinArgs). Over TCP only
// leastClient and newer are taken, and the fix says why (fix_client_network
// without verified TLS, fix_client_verified with it).
func (s *session) clientCheck(program string) engine.VersionCheck {
	return s.settings.clientCheck(program)
}

func (st settings) clientCheck(program string) engine.VersionCheck {
	check := versionCheck(program, st.network == "unix")
	if st.pinned() {
		check.Fix = "mariadb.transfer.fix_client_verified"
	}
	return check
}

// transferOptions is what each transfer method asks first under the options
// of the session's sign-in (engine.CheckTransferOptions): a database outside
// its list, and any transfer under a budget of connections, are refused
// before anything is sent or described.
func (s *session) transferOptions(database engine.Path, tables []engine.Ref) error {
	return engine.CheckTransferOptions(s.settings.listed, s.settings.budget != nil, database, tables)
}

// offered refuses the transfer of a MySQL server (Open does not offer it).
func (s *session) offered() error {
	if !s.mariadb {
		return &engine.Error{Code: engine.CodeNotSupported, Position: -1, Message: "export and import are offered for MariaDB only"}
	}
	return nil
}

// errEventsName refuses the events of a database mariadb-dump cannot write
// them for (eventsDumpable).
var errEventsName = &engine.Error{Code: engine.CodeNotSupported, Position: -1,
	Message: "mariadb-dump cannot write the events of a database whose name holds a quote or a backslash; export without the events"}

// eventsDumpable reports whether mariadb-dump writes the events of a database
// of this name. It selects the database by its name escaped as a string before
// it writes the events, so that a name the escape changes (a quote, a double
// quote, a backslash, a NUL, a line break, a carriage return or Ctrl-Z:
// "mysql_real_escape_string_quote") is not found ("Unknown database
// 'cdmtest_p5 \'q'"), seen in the lab with mariadb-dump 11.8.9; its routines
// and triggers are written.
func eventsDumpable(name string) bool {
	return !strings.ContainsAny(name, "'\"\\\x00\n\r\x1a")
}

// Export implements engine.Transfers. The command is mariadb-dump's
// ("mariadb-dump"): one consistent read of InnoDB tables
// (--single-transaction), binary values written in hexadecimal so that the
// file stays UTF-8 text (--hex-blob), in utf8mb4, without tablespaces (which
// need a right beyond the database) and without the date (so that two exports
// of the same data are the same file). The database and the tables come last,
// after "--", so that no name is read as an option. A server's request for a
// local file of the tool's machine ("LOCAL INFILE Request") is not refused
// by the command: mariadb-dump has no option for it (its --help names none,
// unlike the import's client, given --local-infile=0), so the export rests on
// its client library alone, which answered such a request with no byte of the
// file (TestTheDumpSendsNoLocalFile, a stand-in server that asks for one,
// reached by the export's own command; seen in the lab with mariadb-dump
// 11.8.9, which offers the server the capability all the same).
func (s *session) Export(ctx context.Context, req engine.ExportRequest) (engine.Command, error) {
	if err := s.transferOptions(req.Database, req.Tables); err != nil {
		return engine.Command{}, err
	}
	ctx, done := s.bind(ctx)
	defer done()
	if err := s.offered(); err != nil {
		return engine.Command{}, err
	}
	if len(req.Database) != 1 {
		return engine.Command{}, &engine.Error{Code: engine.CodeNotFound, Message: "an export names one database", Position: -1}
	}
	database := req.Database[0]
	if req.Options[optionEvents] == "true" && req.Content != engine.ContentData && !eventsDumpable(database) {
		return engine.Command{}, errEventsName
	}
	if err := s.checkTables(ctx, database, req.Tables); err != nil {
		return engine.Command{}, err
	}
	args, file, err := s.clientArgs(ctx)
	if err != nil {
		return engine.Command{}, err
	}
	args = append(args,
		engine.Arg{Text: "--single-transaction"},
		engine.Arg{Text: "--hex-blob"},
		engine.Arg{Text: "--default-character-set=utf8mb4"},
		engine.Arg{Text: "--no-tablespaces"},
		engine.Arg{Text: "--skip-dump-date"},
	)
	if req.Options[optionDropFirst] != "true" {
		args = append(args, engine.Arg{Text: "--skip-add-drop-table"})
	}
	if req.Options[optionRoutines] == "true" {
		args = append(args, engine.Arg{Text: "--routines"})
	}
	if req.Options[optionEvents] == "true" {
		args = append(args, engine.Arg{Text: "--events"})
	}
	// What the file holds comes last: a later option overrides an earlier
	// one, so that the rows alone hold no definitions.
	switch req.Content {
	case engine.ContentStructure:
		args = append(args, engine.Arg{Text: "--no-data"})
	case engine.ContentData:
		args = append(args, engine.Arg{Text: "--no-create-info"}, engine.Arg{Text: "--skip-triggers"},
			engine.Arg{Text: "--skip-routines"}, engine.Arg{Text: "--skip-events"})
	}
	args = append(args, engine.Arg{Text: "--"}, engine.Arg{Text: database})
	for _, t := range req.Tables {
		args = append(args, engine.Arg{Text: t.Name})
	}
	return engine.Command{
		Program: programDump,
		Args:    args,
		Files:   []engine.CommandFile{file},
		Output:  engine.StreamFile,
		Version: s.clientCheck(programDump),
	}, nil
}

// checkTables refuses a database the session cannot see and a table it does
// not have, with CodeNotFound, before any program runs.
func (s *session) checkTables(ctx context.Context, database string, tables []engine.Ref) error {
	return s.withConn(ctx, func(p *pinned) error {
		found, err := s.schemaExists(ctx, p, database)
		if err != nil {
			return err
		}
		if !found {
			return notFound("the database %s does not exist", database)
		}
		for _, t := range tables {
			if len(t.Path) != 1 || t.Path[0] != database {
				return &engine.Error{Code: engine.CodeNotFound, Message: "a table of the export is not in the database exported", Position: -1}
			}
			var one int
			ok, err := p.one(ctx, "SELECT 1 FROM information_schema.TABLES WHERE "+sameName("TABLE_SCHEMA")+" AND "+
				sameName("TABLE_NAME")+" AND TABLE_TYPE IN ('BASE TABLE', 'SYSTEM VERSIONED')",
				[]any{database, database, t.Name, t.Name}, &one)
			if err != nil {
				return err
			}
			if !ok {
				return notFound("the table %s does not exist", t.Name)
			}
		}
		return nil
	})
}

// Inspect implements engine.Transfers (see inspect.go). It asks the server two
// things the reading depends on: the server's version, which decides the
// executed comments it runs, and the account the session is signed in as,
// which a definition's DEFINER must name.
func (s *session) Inspect(ctx context.Context, req engine.ImportRequest, file io.Reader) (engine.Inspection, error) {
	if err := s.transferOptions(req.Database, nil); err != nil {
		return engine.Inspection{}, err
	}
	ctx, done := s.bind(ctx)
	defer done()
	if err := s.offered(); err != nil {
		return engine.Inspection{}, err
	}
	if len(req.Database) != 1 {
		return engine.Inspection{}, &engine.Error{Code: engine.CodeNotFound, Message: "an import names one database", Position: -1}
	}
	var account string
	var visible []string
	err := s.withConn(ctx, func(p *pinned) error {
		if _, err := p.one(ctx, "SELECT CURRENT_USER()", nil, &account); err != nil {
			return err
		}
		var err error
		visible, err = visibleDatabases(ctx, p)
		return err
	})
	if err != nil {
		return engine.Inspection{}, err
	}
	version, ok := versionID(s.server.Version)
	if !ok {
		return engine.Inspection{}, &engine.Error{Code: engine.CodeNotSupported, Position: -1,
			Message: "the server's version cannot be read, so the file's executed comments cannot be told"}
	}
	return inspect(ctx, file, inspectSettings{version: version, account: account, database: req.Database[0], visible: visible})
}

// maxVisible bounds the databases read for the inspection; a user that sees
// more than the import's own is refused by Import anyway.
const maxVisible = 4096

// visibleDatabases are the databases the server lists to the session's user:
// those it holds some right on, at any level, or that a right given to
// PUBLIC on a whole database names (information_schema.SCHEMATA, "SHOW
// DATABASES": "you see only those databases for which you have some kind of
// privilege"; seen in the lab for a table's, a column's and a routine's
// right). A user without the global SHOW DATABASES right, which Import
// refuses, sees no other.
func visibleDatabases(ctx context.Context, p *pinned) ([]string, error) {
	var out []string
	err := p.each(ctx, "SELECT SCHEMA_NAME FROM information_schema.SCHEMATA LIMIT "+strconv.Itoa(maxVisible), nil, func(rows *sql.Rows) error {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		out = append(out, name)
		return nil
	})
	return out, err
}

// versionID turns a server version ("11.8.3-MariaDB-0+deb13u1") into the
// number executed comments are compared with: major*10000 + minor*100 +
// patch ("Comment Syntax": /*M!###### ... */ runs "if the server version is
// equal to or greater than" the number).
func versionID(v string) (int, bool) {
	parts := strings.SplitN(v, ".", 3)
	if len(parts) < 3 {
		return 0, false
	}
	end := 0
	for end < len(parts[2]) && parts[2][end] >= '0' && parts[2][end] <= '9' {
		end++
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	patch, err3 := strconv.Atoi(parts[2][:end])
	if err1 != nil || err2 != nil || err3 != nil || end == 0 || minor > 99 || patch > 99 {
		return 0, false
	}
	return major*10000 + minor*100 + patch, true
}

// The check of the import's user is closed: the file's own code (a trigger
// that fires while the rows load, an event, a routine) runs with the user's
// rights, so the import runs only where those rights are the database's own.
// Import refuses a user that holds any of the ways the check counts
// (importReach), read by the one reader of an account's grants, the sign-in's
// (grantsOf, grants.go).

// rightBeyond is the word of engine.Error.Details for the way only the import
// counts: a right beyond the one database the file runs in.
const rightBeyond = "beyond_database"

// importReach answers the ways of the import's check that an account whose
// grants are g holds, for an import into database: first the ways a sign-in
// that refuses a privileged user names (grants.privileged: a global right
// other than USAGE or any global right to grant, a right on the server's own
// databases, a role it may take, whose rights this check does not read, and
// PROXY), then rightBeyond when a right reaches beyond the database: whatever
// a sign-in bound to that database alone refuses (grants.outsideTheList: a
// global right, a role, a proxy grant, the grants of other accounts shown to
// it, a line of SHOW GRANTS that could not be read, a grant at any level that
// does not name the database byte for byte, a database-level pattern with a
// wildcard that is not escaped, a right given to PUBLIC beyond the database,
// which every account holds, another database the server lists to the
// account), or a right held WITH GRANT OPTION at any level (grants.option),
// with which the file could hand the database's rights to other accounts.
func importReach(g grants, database string) []string {
	var held []string
	var signIn *engine.Error
	if errors.As(g.privileged(), &signIn) {
		held = append(held, signIn.Details...)
	}
	if g.option || g.outsideTheList(engine.NewListed([]string{database})) != nil {
		held = append(held, rightBeyond)
	}
	return held
}

// grantsOn reads the account's grants on a pinned connection, with the
// sign-in's reader (grantsOf).
func grantsOn(ctx context.Context, p *pinned) (grants, error) {
	var g grants
	err := p.conn.Raw(func(dc any) error {
		q, ok := dc.(driver.QueryerContext)
		if !ok {
			return errGrantsUnread
		}
		var err error
		g, err = grantsOf(ctx, q)
		return err
	})
	if err != nil {
		return grants{}, p.wrap(ctx, err)
	}
	return g, nil
}

// importQuery reads what else the import depends on. The modes: under
// ANSI_QUOTES or NO_BACKSLASH_ESCAPES the server would read the file's strings
// otherwise than the inspection, globally (each new connection's start) or in
// the session. init_connect, statements the server runs at the start of each
// connection of a user without the SUPER right ("init_connect"): the client's
// connection would run them before the file, unseen by the inspection (a SET
// NAMES there changes how the server reads the file). Run on the lab's 11.8.
const importQuery = `SELECT CURRENT_USER(), @@GLOBAL.sql_mode, @@SESSION.sql_mode, @@GLOBAL.init_connect`

// importTag is the name of the lock the import's client takes at its start
// (importInit): one of its own for each import, made from the import's key (a
// hash of it), by which StopImport finds the client's connection
// ("GET_LOCK": a lock is held by its connection, and IS_USED_LOCK names the
// connection that holds it). The file may not take or give back a named lock
// (inspect.go, refusedWords).
func importTag(nonce string) string {
	sum := sha256.Sum256([]byte("celikdbmanager import " + nonce))
	return "celikdbmanager-import-" + hex.EncodeToString(sum[:8])
}

// maxStatementTime is the largest max_statement_time the server takes, in
// seconds ("Server System Variables": max_statement_time, range 0 to
// 31536000).
const maxStatementTime = 31536000

// importInit is the statement the client runs right after it connects,
// before the file (--init-command, "mariadb Command-Line Client"): the time
// limit of each statement of the run, given from outside the file
// (max_statement_time, "Aborting Statements that Exceed a Certain Time to
// Execute"), which the file may not name (inspect.go), and the lock by which
// StopImport finds the connection.
func importInit(limit time.Duration, tag string) string {
	secs := min(limit.Seconds(), maxStatementTime)
	return "SET SESSION max_statement_time=" + strconv.FormatFloat(secs, 'f', 3, 64) +
		", @celikdbmanager_import=GET_LOCK('" + tag + "', 0)"
}

// Import implements engine.Transfers. The file runs through the mariadb
// client ("mariadb Command-Line Client"): --batch, which stops at the first
// error; --sandbox, under which the client refuses its commands that reach a
// file or a program (system, \!, source, tee, pager with an argument), but
// for two the documentation names as excepted, pager without an argument
// (\P) and edit (\e); --binary-mode, under which the client takes no command
// of its own but DELIMITER and \C, those two included (and passes the file's
// bytes as they are); --local-infile=0, so that the server cannot ask for a
// file of this computer; utf8mb4; the database; the statement importInit at
// the connection's start; and --skip-reconnect, so that a connection the
// server or StopImport ended is not made again without that statement. The
// engine has no transaction around a file: what ran before a failure stays
// (Atomic false, and the note says so). The command has no end that commits
// (engine.Command.InputEnd), so nothing is held back until the whole file was
// fed as it was inspected (engine.Transfers, 7): what holds is that the file
// is the inspected one when the run starts (the core compares its hash) and
// that the client is stopped with the tool; what does not hold is that a file
// changed or cut while it is fed runs no part of the change, nor that an
// input that ends early leaves its last, unfinished statement unrun: the
// client runs what it holds at the end of its input.
func (s *session) Import(ctx context.Context, req engine.ImportRequest) (engine.ImportPlan, error) {
	if err := s.transferOptions(req.Database, nil); err != nil {
		return engine.ImportPlan{}, err
	}
	ctx, done := s.bind(ctx)
	defer done()
	if err := s.offered(); err != nil {
		return engine.ImportPlan{}, err
	}
	if len(req.Database) != 1 {
		return engine.ImportPlan{}, &engine.Error{Code: engine.CodeNotFound, Message: "an import names one database", Position: -1}
	}
	if !engine.ValidNonce(req.Nonce) {
		return engine.ImportPlan{}, &engine.Error{Code: engine.CodeNotSupported, Message: "the import has no key of its own", Position: -1}
	}
	if req.TimeLimit <= 0 {
		return engine.ImportPlan{}, &engine.Error{Code: engine.CodeNotSupported, Message: "the import has no time limit", Position: -1}
	}
	database := req.Database[0]
	var held []string
	var account, global, local, initConnect string
	err := s.withConn(ctx, func(p *pinned) error {
		found, err := s.schemaExists(ctx, p, database)
		if err != nil {
			return err
		}
		if !found {
			return notFound("the database %s does not exist", database)
		}
		var g, l, ic sql.NullString
		if _, err := p.one(ctx, importQuery, nil, &account, &g, &l, &ic); err != nil {
			return err
		}
		global, local, initConnect = g.String, l.String, ic.String
		granted, err := grantsOn(ctx, p)
		held = importReach(granted, database)
		return err
	})
	if err != nil {
		return engine.ImportPlan{}, err
	}
	if len(held) > 0 {
		return engine.ImportPlan{}, &engine.Error{Code: engine.CodePrivileged, Position: -1, Details: held, Message: bound("the user " +
			strconv.Quote(account) + " holds rights beyond the database (a global right, a right on another database, a role, " +
			"a right given to every user, or the right to grant); a file run as this user could reach beyond the database. " +
			"Sign in as a user with the database's own rights to import")}
	}
	for _, mode := range []string{global, local} {
		if m := modeOf(mode); m.ansiQuotes || !m.backslashes || m.opaque {
			return engine.ImportPlan{}, &engine.Error{Code: engine.CodeNotSupported, Position: -1, Message: bound("the server's sql_mode (" +
				mode + ") makes it read strings or names otherwise than the inspection read the file; an import is not run under it")}
		}
	}
	if strings.TrimSpace(initConnect) != "" {
		return engine.ImportPlan{}, &engine.Error{Code: engine.CodeNotSupported, Position: -1, Message: "the server runs " +
			"statements of its own (init_connect) at the start of the client's connection, which the inspection does not see; " +
			"an import is not run there"}
	}
	args, file, err := s.clientArgs(ctx)
	if err != nil {
		return engine.ImportPlan{}, err
	}
	args = append(args,
		engine.Arg{Text: "--batch"},
		engine.Arg{Text: "--sandbox"},
		engine.Arg{Text: "--binary-mode"},
		engine.Arg{Text: "--local-infile=0"},
		engine.Arg{Text: "--default-character-set=utf8mb4"},
		engine.Arg{Text: "--database=" + database},
		engine.Arg{Text: "--init-command=" + importInit(req.TimeLimit, importTag(req.Nonce))},
		engine.Arg{Text: "--skip-reconnect"},
	)
	user := account
	if i := strings.LastIndexByte(user, '@'); i >= 0 {
		user = user[:i]
	}
	return engine.ImportPlan{
		Command: engine.Command{
			Program: programLoad,
			Args:    args,
			Files:   []engine.CommandFile{file},
			Input:   engine.StreamFile,
			Output:  engine.StreamLog,
			Version: s.clientCheck(programLoad),
		},
		User:   user,
		Atomic: false,
		Note:   "mariadb.transfer.note",
		Code:   "mariadb.transfer.code",
	}, nil
}

// stopWait is how long StopImport waits for the client's connection to end
// (a variable only so that a test can meet a connection that outlasts it).
var stopWait = 5 * time.Second

// errImportRunsOn answers a stop whose client connection did not end within
// stopWait: the statement it runs was not stopped and runs on, so the answer is
// engine.CodeNotStopped, as for a statement of the tool that could not be
// stopped (errNotStopped), never one that says it was stopped. The statement's
// own time limit (importInit) stands behind it.
var errImportRunsOn = &engine.Error{Code: engine.CodeNotStopped, Position: -1,
	Message: "the connection of the import's client did not end in time: what it runs was not stopped and runs on until its time limit ends it"}

// errNoConnection answers a stop that found no connection of the import's
// client. The core asks the stop while the client still runs
// (engine.Transfers.StopImport), so its connection is on the server; code
// the file runs can give the lock back (RELEASE_LOCK, reached through text the
// inspection cannot read), and such a connection cannot be told from the
// user's others. What it runs was not confirmed stopped, and the answer says
// so (engine.CodeNotStopped).
var errNoConnection = &engine.Error{Code: engine.CodeNotStopped, Position: -1,
	Message: "no connection of the import's client was found on the server, so it could not be confirmed that what it runs was stopped; its time limit ends it"}

// StopImport implements engine.Transfers: it ends the connection of the
// import's client, found by the lock it took at its start (importTag,
// IS_USED_LOCK), among the connections of the session's own user, never
// another's, with KILL CONNECTION, which ends the statement it runs and the
// connection ("KILL": a user may end its own connections). The user's name is
// CURRENT_USER() up to its last @, as a name may hold one and a host may not.
// An account without PROCESS sees only its own connections in PROCESSLIST
// ("SHOW PROCESSLIST"); one with it (a sign-in that does not refuse a
// privileged user) sees every connection, and the user's own name keeps the
// stop off another's. It waits for the connection to be gone from the list,
// at most stopWait, and answers errImportRunsOn when it is not; it follows
// the connection by its number, which the file cannot change, not by the lock.
// A stop that finds no connection holding the lock answers errNoConnection.
func (s *session) StopImport(ctx context.Context, req engine.ImportRequest) error {
	if err := s.transferOptions(req.Database, nil); err != nil {
		return err
	}
	ctx, done := s.bind(ctx)
	defer done()
	if len(req.Database) != 1 || !engine.ValidNonce(req.Nonce) {
		return &engine.Error{Code: engine.CodeNotFound, Message: "the import is not known", Position: -1}
	}
	tag := importTag(req.Nonce)
	return s.withConn(ctx, func(p *pinned) error {
		var id sql.NullInt64
		if _, err := p.one(ctx, `SELECT p.ID FROM information_schema.PROCESSLIST p
			WHERE p.ID = IS_USED_LOCK(?) AND p.USER = LEFT(CURRENT_USER(), CHAR_LENGTH(CURRENT_USER()) - CHAR_LENGTH(SUBSTRING_INDEX(CURRENT_USER(), '@', -1)) - 1) AND p.ID <> CONNECTION_ID()`,
			[]any{tag}, &id); err != nil {
			return err
		}
		if !id.Valid {
			return errNoConnection
		}
		if err := p.exec(ctx, "KILL CONNECTION "+strconv.FormatInt(id.Int64, 10)); err != nil {
			return err
		}
		deadline := time.Now().Add(stopWait)
		for {
			var there int64
			if _, err := p.one(ctx, "SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE ID = ?", []any{id.Int64}, &there); err != nil {
				return err
			}
			if there == 0 {
				return nil
			}
			if time.Now().After(deadline) {
				return errImportRunsOn
			}
			select {
			case <-ctx.Done():
				return p.wrap(ctx, ctx.Err())
			case <-time.After(100 * time.Millisecond):
			}
		}
	})
}
