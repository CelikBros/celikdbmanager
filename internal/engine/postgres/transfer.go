package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// This file describes the commands of export and import (engine.Transfers):
// pg_dump writes a plain SQL file, psql runs one. Neither is given anything of
// the person's own environment: the runner starts them with an environment of
// the driver's making (engine.Command.Env), so that no PGSERVICE, PGSSLMODE,
// PGPASSWORD or service file of the tool's own account is read, and with a
// home directory that does not exist, so that no ~/.pgpass, ~/.psqlrc or
// ~/.postgresql/root.crt is read either.
//
// The password reaches the program in a password file only ("The Password
// File", libpq), one line naming exactly this host, port, database and user,
// never in an argument (which every account of the machine can read in the
// process list) or in PGPASSWORD (which the libpq documentation advises
// against: "other users might be able to see the environment of a running
// process"; "Environment Variables"). The runner hands the file to the
// program readable by the tool's own account only, as libpq demands of it on
// Unix systems (a plain file with no access for others), for the run only
// (engine.CommandFile: on Linux a sealed file in memory named /dev/fd/N,
// which the lab's psql and pg_dump read as their password file).
// -w (--no-password) keeps a program from asking at a terminal when the file
// does not answer.

// The client programs and the versions the work needs.
const (
	programDump = "pg_dump"
	programLoad = "psql"
)

// leastLoad is the least psql of 17 that knows \restrict, which the import
// uses to keep the file from running backslash commands ("psql",
// "Meta-Commands", \restrict: "Enter "restricted" mode with the provided key.
// In this mode, the only allowed meta-command is \unrestrict"): it came to
// every release series then kept in the minor versions of 14 August 2025,
// 17.6, 16.10, 15.14, 14.19 and 13.22 (CVE-2025-8714, "pg_dump lets superuser
// of origin server execute arbitrary code in psql client", fixed in those;
// the release notes of each, "Add psql commands \restrict and \unrestrict").
// An older psql would run the file's own \! as a shell command. Of the older
// series only 16 also signs in under the driver's rule (leastSignIn), so
// olderLoad is 16.10 alone: 15.14 and the others have the guard and are
// refused for the sign-in.
var (
	leastLoad = []int{17, 6}
	olderLoad = [][]int{{16, 10}}
)

// leastSignIn is the least client whose libpq signs in under the driver's own
// rule (connection): require_auth, given as PGREQUIREAUTH, and
// sslrootcert=system came with 16 ("Parameter Key Words", PostgreSQL 16; the
// release notes of 16 name both). An older libpq does not read a variable it
// does not know, so an older program would hand the password in clear over a
// connection that is not protected, and take a sign-in that rests on no
// password (trust, peer), both of which the session refuses.
const leastSignIn = 16

// leastDump is the least pg_dump for a server of major version major: the
// server's own major version (pg_dump: "pg_dump cannot dump from PostgreSQL
// servers newer than its own major version"), and never one older than
// leastSignIn.
func leastDump(major int) []int { return []int{max(major, leastSignIn)} }

// The engine's own choices of an export and an import.
const (
	// optionDropFirst writes, before each object, a statement that drops it
	// when it exists (pg_dump --clean --if-exists), for an import into a
	// database that holds the objects already.
	optionDropFirst = "drop_first"
)

// ExportForm implements engine.TransferForms.
func (Driver) ExportForm() []engine.Field {
	return []engine.Field{
		{Key: optionDropFirst, Kind: engine.FieldToggle, Label: "postgresql.transfer.drop_first",
			Help: "postgresql.transfer.drop_first.help", Default: "false"},
	}
}

// ImportForm implements engine.TransferForms: an import has no choices of its
// own.
func (Driver) ImportForm() []engine.Field { return nil }

// serverMajor is the first number of the server's version, 0 when it cannot be
// read.
func (s *session) serverMajor() int { return majorOf(s.server.Version) }

// majorOf is the first number of a server version ("17.12 (Debian
// 17.12-1)"), 0 when it cannot be read.
func majorOf(v string) int {
	end := 0
	for end < len(v) && v[end] >= '0' && v[end] <= '9' {
		end++
	}
	n, _ := strconv.Atoi(v[:end])
	return n
}

// transferOptions is what each transfer method asks first under the options
// of the session's sign-in (engine.CheckTransferOptions): a database outside
// its list, and any transfer under a budget of connections, are refused
// before anything is sent or described.
func (s *session) transferOptions(database engine.Path, tables []engine.Ref) error {
	return engine.CheckTransferOptions(s.settings.listed, s.settings.budget != nil, database, tables)
}

// passField escapes a field of a password file: a backslash and a colon are
// written with a backslash before them ("The Password File"), and so is an
// asterisk, which alone in a field would match any value (libpq compares a
// field "*" as a wildcard and a field "\*" as the character).
func passField(s string) string {
	return strings.NewReplacer(`\`, `\\`, `:`, `\:`, `*`, `\*`).Replace(s)
}

// errNewline refuses a password or a name a password file cannot carry: the
// file is read line by line.
var errNewline = &engine.Error{Code: engine.CodeNotSupported, Position: -1,
	Message: "the password, the user name or the database name holds a line break, which the client programs' password file cannot carry"}

// connection describes how the client programs reach the database: the
// password file and the environment. Every variable is named in "Environment
// Variables" (libpq).
func (s *session) connection(database string) ([]engine.EnvVar, engine.CommandFile, error) {
	st := s.settings
	password := st.password.Reveal()
	for _, v := range []string{password, st.user, database, st.host} {
		if strings.ContainsAny(v, "\r\n") {
			return nil, engine.CommandFile{}, errNewline
		}
	}
	// One line for exactly this host, port, database and user, each field
	// escaped so that none is a wildcard: a program sent elsewhere (by a
	// database name libpq reads as a connection string, for example) finds
	// no password for it.
	rest := ":" + strconv.Itoa(int(st.port)) + ":" + passField(database) + ":" + passField(st.user) + ":" + passField(password) + "\n"
	line := passField(st.host) + rest
	if strings.HasPrefix(st.host, "/") {
		// libpq looks a socket in its compiled default directory up as
		// "localhost" ("The Password File": "localhost matches both TCP
		// (host name localhost) and Unix domain socket (pghost empty or
		// the default socket directory) connections"), and one in any
		// other directory by its path; which directory is the default is
		// the client's to know, so both lines are written. Seen in the
		// lab: /var/run/postgresql is looked up as localhost.
		line += "localhost" + rest
	}
	file := engine.CommandFile{Name: "pgpass", Content: engine.NewSecret(line)}
	env := []engine.EnvVar{
		{Name: "PGHOST", Value: st.host},
		{Name: "PGPORT", Value: strconv.Itoa(int(st.port))},
		{Name: "PGUSER", Value: st.user},
		{Name: "PGDATABASE", Value: database},
		{Name: "PGPASSFILE", File: "pgpass"},
		{Name: "PGCONNECT_TIMEOUT", Value: "10"},
		{Name: "PGAPPNAME", Value: "celikdbmanager-transfer"},
		{Name: "PGCLIENTENCODING", Value: "UTF8"},
		// The exchanges the program accepts, as the driver's own
		// connections do (fill): the password in clear text only over a
		// protected connection ("Parameter Key Words", require_auth).
		{Name: "PGREQUIREAUTH", Value: requireAuth(st)},
		// No encryption of GSSAPI, which libpq tries before TLS where it
		// finds a credentials cache ("Parameter Key Words", gssencmode:
		// prefer, the default, "first try a GSSAPI-encrypted connection")
		// and which the driver's own connections never use: the connection
		// is protected as the session's is, by TLS as the person chose it,
		// or not at all.
		{Name: "PGGSSENCMODE", Value: "disable"},
	}
	switch {
	case strings.HasPrefix(st.host, "/"):
		// A local socket carries no TLS.
		env = append(env, engine.EnvVar{Name: "PGSSLMODE", Value: "disable"})
	case st.tls == nil:
		env = append(env, engine.EnvVar{Name: "PGSSLMODE", Value: "disable"})
	case st.tls.InsecureSkipVerify:
		// Encrypted, nothing verified: "require". With no root
		// certificate file (none in a home that does not exist, and none
		// named) libpq does not turn it into verify-ca ("SSL Mode
		// Descriptions").
		env = append(env, engine.EnvVar{Name: "PGSSLMODE", Value: "require"},
			engine.EnvVar{Name: "PGSSLMINPROTOCOLVERSION", Value: "TLSv1.2"})
	default:
		// The certificate is checked against the system's authorities and
		// the host name, as the driver's own connections check it:
		// sslrootcert=system ("Parameter Key Words": "the special value
		// system may be specified instead, in which case the trusted CA
		// roots from the SSL implementation will be loaded"), with
		// verify-full.
		env = append(env, engine.EnvVar{Name: "PGSSLMODE", Value: "verify-full"},
			engine.EnvVar{Name: "PGSSLROOTCERT", Value: "system"},
			engine.EnvVar{Name: "PGSSLMINPROTOCOLVERSION", Value: "TLSv1.2"})
	}
	// No client certificate is offered: the person's key is not the tool's
	// to hand on.
	env = append(env, engine.EnvVar{Name: "PGSSLCERTMODE", Value: "disable"})
	return env, file, nil
}

// requireAuth is the driver's rule for the exchanges a connection accepts
// (fill), as a value of require_auth.
func requireAuth(st settings) string {
	if st.protected() {
		return "password,md5,scram-sha-256"
	}
	return "md5,scram-sha-256"
}

// loadCheck is the check of the import's psql for a server of major version
// major (0 when it is not known): leastLoad, or the server's own major version
// when that is newer, and, for a server of 16 or older, olderLoad as well. A
// psql older than the server's own major version is not taken.
func loadCheck(major int) engine.VersionCheck {
	least := leastLoad
	if major > least[0] {
		least = []int{major}
	}
	check := versionCheck(programLoad, least)
	if major > 0 && major <= olderLoad[len(olderLoad)-1][0] {
		check.Series = olderLoad
	}
	return check
}

// versionCheck is the check of a client program's version ("pg_dump
// (PostgreSQL) 17.12 (Debian 17.12-1)" as the lab's 17 writes it).
func versionCheck(program string, least []int) engine.VersionCheck {
	return engine.VersionCheck{
		Args:    []string{"--version"},
		Pattern: `^` + program + ` \(PostgreSQL\) ([0-9]+)(?:\.([0-9]+))?`,
		Least:   least,
		Fix:     "postgresql.transfer.fix_client",
	}
}

// tablePattern is a pattern of pg_dump's --table that matches exactly one
// table: schema and name each in double quotes, a double quote inside written
// twice ("psql", "Patterns": "All regular expression special characters work
// as specified ... Double quotes ... lose their special meaning"; pg_dump's
// --table takes the same patterns).
func tablePattern(schema, name string) string {
	q := func(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
	return q(schema) + "." + q(name)
}

// Export implements engine.Transfers. The command is pg_dump's plain format
// ("pg_dump"): without owners and rights, which an import of this tool refuses
// to set (no ALTER ... OWNER TO, GRANT or REVOKE), without subscriptions, which
// reach other servers, and in UTF-8. --strict-names makes a table that is gone
// by the time the program runs an error instead of an export without it. A
// lock the program waits for longer than engine.StructureLockWait ends it
// (--lock-wait-timeout).
func (s *session) Export(ctx context.Context, req engine.ExportRequest) (engine.Command, error) {
	if err := s.transferOptions(req.Database, req.Tables); err != nil {
		return engine.Command{}, err
	}
	ctx, done := s.bind(ctx)
	defer done()
	if len(req.Database) != 1 {
		return engine.Command{}, &engine.Error{Code: engine.CodeNotFound, Message: "an export names one database", Position: -1}
	}
	// The least program is the server's major version, and never older than
	// leastSignIn (leastDump). When the server's version cannot be read, the
	// least cannot be told, and the export is refused before anything is asked
	// of the server.
	major := s.serverMajor()
	if major <= 0 {
		return engine.Command{}, errVersionUnknown
	}
	database := req.Database[0]
	if err := s.checkTables(ctx, database, req.Tables); err != nil {
		return engine.Command{}, err
	}
	env, file, err := s.connection(database)
	if err != nil {
		return engine.Command{}, err
	}
	args := []engine.Arg{
		{Text: "--no-password"},
		{Text: "--format=plain"},
		{Text: "--encoding=UTF8"},
		{Text: "--no-owner"},
		{Text: "--no-privileges"},
		{Text: "--no-subscriptions"},
		{Text: "--lock-wait-timeout=" + strconv.Itoa(int(engine.StructureLockWait.Milliseconds()))},
	}
	switch req.Content {
	case engine.ContentStructure:
		args = append(args, engine.Arg{Text: "--schema-only"})
	case engine.ContentData:
		args = append(args, engine.Arg{Text: "--data-only"})
	}
	if req.Options[optionDropFirst] == "true" {
		args = append(args, engine.Arg{Text: "--clean"}, engine.Arg{Text: "--if-exists"})
	}
	if len(req.Tables) > 0 {
		args = append(args, engine.Arg{Text: "--strict-names"})
		for _, t := range req.Tables {
			args = append(args, engine.Arg{Text: "--table=" + tablePattern(t.Path[1], t.Name)})
		}
	}
	return engine.Command{
		Program: programDump,
		Args:    args,
		Env:     env,
		Files:   []engine.CommandFile{file},
		Output:  engine.StreamFile,
		Version: versionCheck(programDump, leastDump(major)),
	}, nil
}

// errVersionUnknown refuses an export whose least pg_dump cannot be told: the
// server's version, as the session read it at sign-in, does not start with its
// major version.
var errVersionUnknown = &engine.Error{Code: engine.CodeNotSupported, Position: -1,
	Message: "the server's version cannot be read, so the least pg_dump that can export it cannot be told; nothing was exported"}

// checkTables refuses a database the session cannot reach and a table it does
// not have, with CodeNotFound, before any program runs.
func (s *session) checkTables(ctx context.Context, database string, tables []engine.Ref) error {
	pool, err := s.pool(ctx, database)
	if err != nil {
		return err
	}
	if len(tables) == 0 {
		return nil
	}
	schemas := make([]string, len(tables))
	names := make([]string, len(tables))
	for i, t := range tables {
		if len(t.Path) != 2 || t.Path[0] != database {
			return &engine.Error{Code: engine.CodeNotFound, Message: "a table of the export is not in the database exported", Position: -1}
		}
		schemas[i], names[i] = t.Path[1], t.Name
	}
	// Tables and partitioned tables ("pg_class", relkind 'r' and 'p'). The
	// two lists are read side by side with ROWS FROM: unnest of several
	// arrays is a form of the FROM clause that the server takes only
	// unqualified ("Table Functions"), so each array has its own unnest.
	rows, err := pool.Query(ctx, `
		SELECT w.n
		FROM ROWS FROM (pg_catalog.unnest($1::pg_catalog.text[]), pg_catalog.unnest($2::pg_catalog.text[])) WITH ORDINALITY AS w(s, t, n)
		WHERE NOT EXISTS (
			SELECT FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace ns ON ns.oid = c.relnamespace
			WHERE ns.nspname = w.s AND c.relname = w.t AND c.relkind IN ('r', 'p'))
		ORDER BY w.n LIMIT 1`, schemas, names)
	if err != nil {
		return s.wrap(ctx, err)
	}
	defer rows.Close()
	if rows.Next() {
		var n int64
		if err := rows.Scan(&n); err != nil {
			return s.wrap(ctx, err)
		}
		return notFound("the table %s does not exist", tables[n-1].Name)
	}
	if err := rows.Err(); err != nil {
		return s.wrap(ctx, err)
	}
	return nil
}

// Inspect implements engine.Transfers (see inspect.go). It asks the server
// nothing: the import makes the server read the file with
// standard_conforming_strings on (PGOPTIONS), which is what the inspection
// reads it with.
func (s *session) Inspect(ctx context.Context, req engine.ImportRequest, file io.Reader) (engine.Inspection, error) {
	if err := s.transferOptions(req.Database, nil); err != nil {
		return engine.Inspection{}, err
	}
	ctx, done := s.bind(ctx)
	defer done()
	return inspect(ctx, file)
}

// importApp is the application name of an import's client: one of its own
// for each import, made from the import's key (a hash of it, so that the key
// itself, which guards the client's restricted mode, is not shown in the
// server's list of sessions), by which StopImport finds the client's session
// ("Parameter Key Words", application_name; "pg_stat_activity").
func importApp(nonce string) string {
	sum := sha256.Sum256([]byte("celikdbmanager import " + nonce))
	return "celikdbmanager-import-" + hex.EncodeToString(sum[:8])
}

// checkWait is how often the server looks whether the import's client is
// still connected while a statement runs, and ends the statement when it is
// not ("Connections and Authentication", client_connection_check_interval,
// PostgreSQL 14 and later): a client the tool's end killed leaves no
// statement running for long.
const checkWait = 10 * time.Second

// importOptions are the settings the import's session is given at its start
// (PGOPTIONS, "Environment Variables"; "Run-time Configuration": -c name=value
// in the connection's options), over any stored default of the role or the
// database (seen on the lab's 17.12 with a role's own default,
// TestGuardPostgresReadsTheFilesStringsWithStandardConformingStrings): strings
// read with standard_conforming_strings on, as the inspection reads them;
// and the time limit of the run, given from outside the file: each statement
// (statement_timeout), a transaction left idle (idle_in_transaction_session_
// timeout) and, from 17 on, the whole transaction (transaction_timeout), so
// that the file's own statements end there even when the tool cannot end
// them; the file's own SET of any of them is refused (inspectclass.go).
func importOptions(limit time.Duration, major int) string {
	ms := strconv.FormatInt(min(limit.Milliseconds(), math.MaxInt32), 10)
	opts := "-c standard_conforming_strings=on -c statement_timeout=" + ms + " -c idle_in_transaction_session_timeout=" + ms
	if major == 0 || major >= 14 {
		opts += " -c client_connection_check_interval=" + strconv.FormatInt(checkWait.Milliseconds(), 10)
	}
	if major == 0 || major >= 17 {
		opts += " -c transaction_timeout=" + ms
	}
	return opts
}

// importEnd is what the tool gives psql after the whole file (engine.Command.
// InputEnd): the COMMIT of the transaction the import opened, on a line of its
// own. The inspection refuses a file whose last statement has no semicolon,
// which the COMMIT would join. It is not preceded by a semicolon alone: after
// the rows of a COPY, psql 17.12 of the lab sends an empty statement and then
// reads nothing more, so that a file that ended with COPY rows (pg_dump's rows
// alone) committed nothing and psql ended with status 0 (seen there; the
// inspection refuses such an empty statement in a file). An input that ends
// before it (the tool ended, the file was not read whole) commits nothing:
// psql ends at the end of its input, and the server rolls back the open
// transaction when the connection closes (seen on the lab's 17.12 by killing
// the tool mid-file and by ending the input early: the drivers' lab tests).
// A last line that is a "--" comment without a line break is ended by the
// line break the end begins with, so that the COMMIT runs
// (TestTheImportsCommitStandsOnALineOfItsOwn). A file that ends inside a
// string, a block comment or COPY rows would swallow it and commit nothing;
// the inspection refuses such a file.
const importEnd = "\nCOMMIT;\n"

// Import implements engine.Transfers. The file runs through psql in one
// transaction that the tool opens (--command=BEGIN, before the file) and
// commits only after the whole file was fed (importEnd), not by psql's
// --single-transaction, which commits whatever it read when its input ends
// early, as when the tool dies. The first error ends the run (ON_ERROR_STOP)
// and the transaction with it ("psql": "psql returns ... 3 if an error
// occurred in a script and the variable ON_ERROR_STOP was set"). The first
// thing psql does is enter restricted mode with a key the file cannot know
// (the core's nonce): from then on no backslash command of the file runs, not
// \! (a shell command), \copy, \i, \o, \c or \set ("psql", \restrict). The
// file's own \restrict and \unrestrict lines, which pg_dump writes since 17.6,
// are fed blank (Inspection.Blank), as are pg_dump's own lines that lift the
// time limits. The session's settings are those of importOptions. The user's
// rights are checked first (reachBeyond), and the plan names the account the
// session signed in as (session_user).
func (s *session) Import(ctx context.Context, req engine.ImportRequest) (engine.ImportPlan, error) {
	if err := s.transferOptions(req.Database, nil); err != nil {
		return engine.ImportPlan{}, err
	}
	ctx, done := s.bind(ctx)
	defer done()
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
	pool, err := s.conns(ctx, database)
	if err != nil {
		return engine.ImportPlan{}, err
	}
	held, user, err := s.reachBeyond(ctx, pool)
	if err != nil {
		return engine.ImportPlan{}, err
	}
	if err := reachRefusal(user, held); err != nil {
		return engine.ImportPlan{}, err
	}
	env, file, err := s.connection(database)
	if err != nil {
		return engine.ImportPlan{}, err
	}
	for i := range env {
		if env[i].Name == "PGAPPNAME" {
			env[i].Value = importApp(req.Nonce)
		}
	}
	env = append(env, engine.EnvVar{Name: "PGOPTIONS", Value: importOptions(req.TimeLimit, s.serverMajor())})
	return engine.ImportPlan{
		Command: engine.Command{
			Program: programLoad,
			Args: []engine.Arg{
				{Text: "--no-psqlrc"},
				{Text: "--no-password"},
				{Text: "--quiet"},
				{Text: "--set=ON_ERROR_STOP=1"},
				{Text: `--command=\restrict ` + req.Nonce},
				{Text: "--command=BEGIN"},
				{Text: "--file=-"},
			},
			Env:      env,
			Files:    []engine.CommandFile{file},
			Input:    engine.StreamFile,
			InputEnd: importEnd,
			Output:   engine.StreamLog,
			Version:  loadCheck(s.serverMajor()),
		},
		User:   user,
		Atomic: true,
		Note:   "postgresql.transfer.note",
		Code:   "postgresql.transfer.code",
	}, nil
}

// stopWait is how long StopImport waits for the client's session to end (a
// variable only so that a test can meet a session that outlasts it).
var stopWait = 5 * time.Second

// errImportRunsOn answers a stop whose client session did not end within
// stopWait: the statement it runs was not stopped and runs on, so the answer is
// engine.CodeNotStopped, as for a statement of the tool that could not be
// stopped, never one that says it was stopped. The import's own time limit on
// the server (importOptions) stands behind it.
var errImportRunsOn = &engine.Error{Code: engine.CodeNotStopped, Position: -1,
	Message: "the session of the import's client did not end in time: what it runs was not stopped and runs on until the server ends it at the import's time limit"}

// errNoSession answers a stop that found no session of the import's client.
// The core asks the stop while the client still runs
// (engine.Transfers.StopImport), so its session is on the server; the file
// can give its session another application name (SET application_name), and
// such a session cannot be told from the user's others. What it runs was not
// confirmed stopped, and the answer says so (engine.CodeNotStopped).
var errNoSession = &engine.Error{Code: engine.CodeNotStopped, Position: -1,
	Message: "no session of the import's client was found on the server, so it could not be confirmed that what it runs was stopped; the server ends it at the import's time limit"}

// StopImport implements engine.Transfers: it ends the session of the import's
// client, found by its application name (importApp) among the sessions of the
// session's own user, never another's, with pg_terminate_backend, which ends
// the statement and the session and rolls back the open transaction; a role
// may end the sessions of the roles it is a member of, itself included
// ("Server Signaling Functions"). From PostgreSQL 14 it waits for the session
// to end, at most stopWait, and answers errImportRunsOn when it did not. A
// stop that finds no such session answers errNoSession: the client still
// ran when the stop was asked, so its session was renamed by the file, or
// cannot otherwise be told apart.
func (s *session) StopImport(ctx context.Context, req engine.ImportRequest) error {
	if err := s.transferOptions(req.Database, nil); err != nil {
		return err
	}
	ctx, done := s.bind(ctx)
	defer done()
	if len(req.Database) != 1 || !engine.ValidNonce(req.Nonce) {
		return &engine.Error{Code: engine.CodeNotFound, Message: "the import is not known", Position: -1}
	}
	pool, err := s.pool(ctx, req.Database[0])
	if err != nil {
		return err
	}
	terminate := "pg_catalog.pg_terminate_backend(a.pid, " + strconv.FormatInt(stopWait.Milliseconds(), 10) + ")"
	if m := s.serverMajor(); m > 0 && m < 14 {
		terminate = "pg_catalog.pg_terminate_backend(a.pid)"
	}
	var found, left int64
	err = pool.QueryRow(ctx, `SELECT pg_catalog.count(*), pg_catalog.count(*) FILTER (WHERE NOT `+terminate+`)
		FROM pg_catalog.pg_stat_activity a
		WHERE a.application_name = $1 AND a.usename = session_user AND a.pid <> pg_catalog.pg_backend_pid()`, importApp(req.Nonce)).Scan(&found, &left)
	if err != nil {
		return s.wrap(ctx, err)
	}
	switch {
	case found == 0:
		return errNoSession
	case left > 0:
		return errImportRunsOn
	}
	return nil
}
