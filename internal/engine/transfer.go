package engine

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// This file is the contract of the transfer stage: an SQL file out of a
// database (export) and an SQL file into one (import), each done by the
// engine's own client program. The driver turns a request into a description
// of a command (Command), which the core's runner runs: the program on its own
// starts the client programs of its own computer. Nothing here has a dump
// format of its own.

// The shared features of the transfer stage.
const (
	// TransferExport: a database, or chosen tables of it, can be written to an
	// SQL file by the engine's own client program (Transfers.Export).
	TransferExport Feature = "transfer.export"
	// TransferImport: an SQL file can be inspected and then run into a
	// database of the same engine by the engine's own client program
	// (Transfers.Inspect, Transfers.Import).
	TransferImport Feature = "transfer.import"
)

// The transfer features are added to the shared list here, after the reading
// stage's, so that the table shows them last.
func init() {
	sharedFeatures = append(sharedFeatures,
		FeatureInfo{TransferExport, Varying, "Export to an SQL file with the engine's own client program"},
		FeatureInfo{TransferImport, Varying, "Import an SQL file, after an inspection, with the engine's own client program"},
	)
}

// Transfers is what a session offers for export and import. A session whose
// Features offer TransferExport or TransferImport implements it; the core
// refuses either with CodeNotSupported where the feature is not offered.
//
// What an import claims, and nothing more:
//
//  1. Whatever the inspection misses, the client program reaches no shell and
//     no file of the tool's machine. This rests on the client's own guard
//     alone, which the command describes (a restricted mode, a sandbox, no
//     local files), not on the inspection.
//  2. A file is called plain only when every statement the client sends, and
//     every part of one that the server could run on its own, is one of the
//     shapes the engine's own dump program writes for data and structure,
//     held exactly (a closed grammar the driver names). Plain is never
//     concluded from the absence of a listed danger. A plain file defines no
//     code (Inspection.Code is 0), holds nothing the driver does not class
//     (Inspection.Unknown is 0), and only a plain file gets the atomic claim
//     (ImportPlan.Atomic). Plain does not promise that nothing but the file
//     runs: its statements still set off the code the database already holds
//     (a domain's check that calls a function, a trigger another account put
//     on an existing table, a default), with the rights that code runs with.
//  3. Anything outside that grammar is counted, as code or as unknown, and
//     the run is confirmed as a change the tool cannot class. Such a
//     statement could change how the rest of the file is read (a setting, a
//     function that runs text as SQL), so nothing is claimed of the
//     statements after the first one of them (Inspection.UnsureFrom) but
//     their count as the driver read them; the plan's words say so
//     (ImportPlan.Code). What the driver sees that changes how the file is
//     read, ends or splits the transaction, lifts the time limit, or reaches
//     beyond the database is refused wherever it sees it.
//  4. One text the client sends is one statement: a text the driver does not
//     read as exactly one statement of an allowed shape is refused.
//  5. Code the file defines (functions, procedures, triggers, rules, events,
//     blocks) is not judged: it runs with the rights of the account that
//     runs it, now while the file loads or later, and for code that runs
//     with the rights of whoever touches it (a trigger, a view, a default),
//     with that account's. Import refuses a user whose rights the driver's
//     check counts as reaching beyond the database; each driver says what
//     it counts, and claims no more than that.
//  6. A stop or the time limit ends the import's statement on the server, not
//     only the client (StopImport), or the job says that it could not be
//     confirmed (CodeNotStopped); the time limit is given to the client's
//     session from outside the file (ImportRequest.TimeLimit), and a
//     statement the driver sees setting a time-out is refused.
//  7. The end that commits (Command.InputEnd) follows only the whole file as
//     it was inspected. A command without one (an engine with no
//     transaction around the file) has no such guard: the file's bytes are
//     checked against the inspected file before the run and counted as they
//     are fed, but what was fed has run, and when the input ends early (the
//     file could not be read whole, or the tool ended before the program
//     did) the program runs what it read, the statement it was reading
//     included, cut short as it is; the job then never says done.
//
// Under the options of a sign-in (OpenOptions), whoever calls them:
//
//   - With Databases set, each of the four methods refuses a request whose
//     database, or a table of it, is outside the list with
//     CodeDatabaseNotListed before anything is sent to the server or
//     described; this is asked first.
//   - With Connections set, the session offers neither TransferExport nor
//     TransferImport, and each of the four methods refuses with
//     CodeNotSupported before anything is sent or described: the client
//     program signs in to the server on its own, a connection the budget
//     cannot count or bound.
type Transfers interface {
	// Export describes the command that writes the export to its standard
	// output (Output StreamFile). It refuses a request that names a
	// container or a table the engine does not have with CodeNotFound, and
	// options its form does not take with CodeNotSupported.
	Export(ctx context.Context, req ExportRequest) (Command, error)

	// Inspect reads an import file before anything of it runs, and answers
	// what it would do (Inspection). It runs nothing on the server; it may ask
	// the server what the inspection depends on (the account the session is
	// signed in as, a setting that changes how the client reads the file). A
	// file the driver cannot read to its end, or whose reading is in doubt,
	// gets a Refusal: a check that cannot tell what a statement does refuses.
	// It returns an error only when the file could not be read or ctx ended.
	Inspect(ctx context.Context, req ImportRequest, file io.Reader) (Inspection, error)

	// Import checks that the session's user may run a file into the
	// database (CodePrivileged otherwise: a user whose rights, or the rights
	// of a role it may take, the driver's check counts as reaching beyond
	// the database) and describes the command that runs it, its standard
	// input being the file as the core feeds it (see Inspection.Blank and
	// Command.InputEnd). Given the same request and the same server, it
	// answers the same plan, so that the core can tell a plan from the one
	// the person confirmed.
	Import(ctx context.Context, req ImportRequest) (ImportPlan, error)

	// StopImport ends, on the server, whatever the client program of the import
	// of req runs there, through a connection of the session's own, and
	// returns once it has ended. It ends nothing of another user's. The core
	// calls it when a stop or the time limit came while the client program
	// still ran, and ends the program only after it returned: the client's
	// session is then on the server, so one the driver does not find is one
	// it cannot tell apart from a session the file made unrecognisable. It
	// answers CodeNotStopped, never nil, when it found no session of the
	// client, and when the session it found did not end in time; the core's
	// job then says the stop was not confirmed.
	StopImport(ctx context.Context, req ImportRequest) error
}

// CheckTransferOptions is what each method of Transfers asks first under the
// options of a sign-in (see Transfers): the list of databases (listed, nil for
// none) for the request's database and each of its tables, then whether the
// session holds a budget of connections (budgeted).
func CheckTransferOptions(listed *Listed, budgeted bool, database Path, tables []Ref) error {
	if err := listed.CheckPath(database); err != nil {
		return err
	}
	for _, t := range tables {
		if err := listed.CheckRef(t); err != nil {
			return err
		}
	}
	if budgeted {
		return errTransferBudget
	}
	return nil
}

// errTransferBudget refuses a transfer of a session under a budget of
// connections.
var errTransferBudget = &Error{Code: CodeNotSupported, Position: -1, Message: "export and import are not offered to a sign-in " +
	"held to a budget of connections: the engine's client program would sign in beside it; nothing was sent to the database server"}

// WithoutTransfers narrows the answers of a session held to a budget of
// connections (see Transfers): export and import are not offered.
func WithoutTransfers(answers map[Feature]Answer) {
	for _, f := range []Feature{TransferExport, TransferImport} {
		answers[f] = Answer{Support: NotSupported, Note: "Not offered to a sign-in held to a budget of connections."}
	}
}

// TransferForms is what a driver that offers the transfer features asks the
// core to draw beside the common choices: the engine's own choices, as fields
// (only FieldChoice and FieldToggle: no value a person types reaches a command
// line). The core checks a request's options against them.
type TransferForms interface {
	ExportForm() []Field
	ImportForm() []Field
}

// Content says what an export holds.
type Content int

const (
	// ContentBoth: the structure and the rows.
	ContentBoth Content = iota + 1
	// ContentStructure: the structure only.
	ContentStructure
	// ContentData: the rows only.
	ContentData
)

// ExportRequest asks for an export. The common choices are the core's; the
// engine's own come in Options.
type ExportRequest struct {
	// Database is the container to export: a Path of the first level of the
	// driver's Hierarchy.
	Database Path
	// Tables, when not empty, limits the export to these tables: each names
	// a table of Database (its Path starts with Database and reaches the
	// deepest level).
	Tables  []Ref
	Content Content
	// Options holds the values of the driver's ExportForm, by key; a field
	// left out takes its Default.
	Options map[string]string
}

// ImportRequest asks for an import into a database of the session's engine.
type ImportRequest struct {
	// Database is the container to run the file in: a Path of the first
	// level of the driver's Hierarchy.
	Database Path
	// Options holds the values of the driver's ImportForm, by key.
	Options map[string]string
	// Nonce is a random value of the core's own making, the same for the
	// plan shown and the plan run, made after the file was in: the driver
	// may use it to guard the client against the file (a key the file
	// cannot know). It is at most 64 letters and digits.
	Nonce string
	// TimeLimit is the core's time limit of the run, which the driver gives
	// the client's session on the server from outside the file (a limit on
	// each statement the file cannot lift), so that a statement that
	// outlives the client is ended there too. Above zero.
	TimeLimit time.Duration
}

// ImportPlan is what an import will run, as the person confirms it.
type ImportPlan struct {
	Command Command
	// User is the database user the file runs as, as the server names it:
	// the account the session signed in as.
	User string
	// Atomic reports that the engine runs the whole file as one transaction
	// that commits only after the whole file was fed: a failure, a stop, or
	// the tool's own end leaves the database as it was. The core shows it
	// only for a plain file (Transfers, 2).
	Atomic bool
	// Note is a driver text that says in words what happens when the file
	// fails or is stopped halfway: always given, and for a plan that is not
	// atomic it says what is kept.
	Note Text
	// Code is a driver text that says in words that the file holds code or
	// statements the tool does not class: code runs with the rights of the
	// account that runs it (the user's, now; whoever touches it, later),
	// and nothing is claimed of the statements after the first of them but
	// their count. Always given; the core shows it, and asks for the run as
	// for a change it cannot class, when the inspection counted code or
	// unknown statements (Inspection.Code, Inspection.Unknown).
	Code Text
}

// Command describes one run of a client program. It holds no secret in any
// text: a password goes in a File, which the runner hands to the program
// readable by the tool's own account only and for the run only (see
// CommandFile): on Linux as a file in memory named by a path /dev/fd/N, never
// written to a file system; elsewhere as a file in the program's data
// directory, removed when the program has ended.
type Command struct {
	// Program is the program's name as the engine ships it, without a
	// directory: letters, digits, "-", "_" and ".". The runner finds it.
	Program string
	// Args are the program's arguments, in order.
	Args []Arg
	// Env is the program's whole environment beside what the runner itself
	// needs to start a program on its system: nothing of the tool's own
	// environment is passed on.
	Env []EnvVar
	// Files are the files the arguments and the environment name.
	Files []CommandFile
	// Input is what the program reads on its standard input.
	Input Stream
	// InputEnd is a text the core writes to the program's standard input
	// after the file (Input StreamFile), and only once the whole file was
	// fed and was the file inspected: the end that commits. An input that
	// ends early, because the file could not be read whole or the tool
	// ended, never carries it. At most MaxInputEnd bytes, plain text. A
	// command without it gets no such check at its input's end (see
	// Transfers, 7).
	InputEnd string
	// Output is what the program writes on its standard output.
	Output Stream
	// Version says how the runner learns the program's version, and the
	// least version the work needs.
	Version VersionCheck
}

// Arg is one argument: Text, followed by the path of the file named File when
// File is not "" (for example "--defaults-file=" and the file's path).
type Arg struct {
	Text string
	File string
}

// EnvVar is one variable of the program's environment: Value, followed by the
// path of the file named File when File is not "".
type EnvVar struct {
	Name  string
	Value string
	File  string
}

// CommandFile is a plain file the runner makes before the program starts,
// readable by the tool's own account only (mode 0600 where the system has
// modes), that exists for the run only. Where Args or Env
// name it, the runner writes its path, which the driver does not choose and
// must not expect to have a form of its own:
//
//   - On Linux it is a file in memory (memfd_create), sealed so that it can no
//     longer change, that the program inherits as a descriptor N (3 and up,
//     in the order of Files) and is named by the path /dev/fd/N. Nothing of
//     it is written to a file system; the tool closes its own copy once the
//     program has started, so the file is gone when the program ends.
//   - On every other system it is a file in the program's data directory
//     (closed to every other account), under a name of the runner's own
//     making, removed once the program has ended, however it ended; a file
//     left behind by a tool that was killed is removed when the program next
//     starts.
//
// The program opens the path to read it, as it would open a file on disk.
type CommandFile struct {
	// Name is how Args and Env refer to it: lower-case letters and digits.
	Name string
	// Content is what the file holds; it is a secret (a password file).
	Content Secret
}

// Stream says what goes through a standard stream.
type Stream int

const (
	// StreamNone: nothing.
	StreamNone Stream = iota
	// StreamFile: the transfer's file: the export written (Output), or the
	// import file read (Input).
	StreamFile
	// StreamLog: messages, which go to the job's bounded log.
	StreamLog
)

// VersionCheck says how a runner learns a client program's version: it runs
// the program with Args (each a plain text) and matches the first line the
// program writes against Pattern, whose groups are the version's numbers, from
// the most significant. The program may run the work when its version is at
// least Least, compared number by number, or when it is of one of the older
// release series of Series at least that series' own least version. A program
// that is not found, or whose first line does not match, cannot run the work.
type VersionCheck struct {
	Args    []string
	Pattern string
	Least   []int
	// Series are the least versions of release series older than Least's
	// that have what the work needs as well, each given in one of the
	// series' own minor versions: a version whose numbers but the last are
	// an entry's, and whose last is at least the entry's, may run the work.
	// Each entry has at least two numbers and is older than Least.
	Series [][]int
	// Fix is a driver text that says how to get a fitting program.
	Fix Text
}

// Inspection is what a driver read in an import file before anything of it
// runs. Its counts are of statements as the engine's client would send them.
type Inspection struct {
	// Statements is how many statements the file holds.
	Statements int64
	// Kinds counts the statements by their kind, written as the statement's
	// leading words in upper case ("CREATE TABLE", "INSERT", "COPY"), most
	// frequent first, at most MaxInspectionKinds of them; KindsCut reports
	// that there were more kinds, whose statements are counted in Statements
	// only.
	Kinds    []StatementKind
	KindsCut bool
	// Rows is how many rows of data the file carries in a form the driver
	// counts (a block of rows after a statement that reads them), or 0.
	Rows int64
	// Destructive is how many statements remove data or objects (a drop, a
	// truncate, a delete or update without a condition).
	Destructive int64
	// Code is how many statements define code that can run while the file
	// loads or later (a function, a procedure, a trigger, a rule, an event,
	// a block). Such code is not judged (see Transfers).
	Code int64
	// Unknown is how many statements the driver let through without
	// classing them: outside the closed grammar of plain data and structure
	// (see Transfers), such as a query in an INSERT, a function call in a
	// default, or an UPDATE. The run is confirmed as a change the tool
	// cannot class.
	Unknown int64
	// UnsureFrom is 0 for a plain file (Code and Unknown both 0); otherwise
	// the line, counted from 1, on which the first statement that is code
	// or unknown starts. From there on nothing is claimed of the file but
	// the count of its statements as the driver read them: such a statement
	// could change how the rest is read.
	UnsureFrom int64
	// Refusals are what keeps the file from running, in the order of the
	// file, at most MaxRefusals; RefusalsCut reports that there were more. A
	// file with a refusal is not run.
	Refusals    []Refusal
	RefusalsCut bool
	// Blank lists lines, counted from 1, that the core feeds to the program
	// as empty lines (each line's bytes before its end left out, its end
	// kept, so that the program's line numbers stay the file's): lines that
	// the driver's own guard of the client replaces. At most MaxBlankLines,
	// in increasing order.
	Blank []int64
}

// StatementKind is one count of Inspection.Kinds.
type StatementKind struct {
	Words string
	Count int64
}

// Refusal is one reason a file is not run.
type Refusal struct {
	// Line is the line, counted from 1, on which the refused statement or
	// command starts.
	Line int64
	// Rule is one of the Refuse codes below.
	Rule string
	// Reason is a driver text that says what the file does there.
	Reason Text
	// Excerpt is the start of the refused statement, at most RefusalExcerpt
	// bytes, cut at the start of a character, valid UTF-8, with every byte
	// below a space shown as a space.
	Excerpt string
}

// The rules a refusal names. A driver uses these where they fit; the Reason
// says more.
const (
	// RefuseClientCommand: a command of the client program itself, not a
	// statement for the server.
	RefuseClientCommand = "client_command"
	// RefuseShellOrFiles: something that reaches the shell or the files of
	// the server or of the tool's machine.
	RefuseShellOrFiles = "shell_or_files"
	// RefuseUsers: something that creates, changes or removes users or roles.
	RefuseUsers = "users"
	// RefuseRights: something that gives or takes rights.
	RefuseRights = "rights"
	// RefuseSwitch: something that moves to another database or makes the
	// file run as another user.
	RefuseSwitch = "switch"
	// RefuseOutside: something that acts on the server outside the database
	// (other databases, the server's settings, other servers).
	RefuseOutside = "outside"
	// RefuseTransaction: something that ends or splits the transaction the
	// whole file runs in.
	RefuseTransaction = "transaction"
	// RefuseEncoding: something that changes how the client or the server
	// reads the rest of the file, or text that is not UTF-8.
	RefuseEncoding = "encoding"
	// RefuseDefiner: a definition that would run as another account.
	RefuseDefiner = "definer"
	// RefuseUnknown: a statement or a form the driver cannot tell the effect
	// of.
	RefuseUnknown = "unknown"
)

// The bounds of an inspection.
const (
	MaxInspectionKinds = 64
	MaxRefusals        = 100
	RefusalExcerpt     = 120
	MaxBlankLines      = 16
	// MaxInputEnd bounds Command.InputEnd.
	MaxInputEnd = 256
)

// Plain reports whether an inspection found the file plain (see Transfers):
// no code and no statement the driver did not class.
func (in Inspection) Plain() bool { return in.Code == 0 && in.Unknown == 0 }

// An import refused because the signed-in database user, or a role it may
// take, holds a right that the driver's check counts as reaching beyond the
// database (each driver says what it counts), which the file's own code (a
// function, a trigger, a block it runs while it loads) could use, answers
// CodePrivileged (budget.go), with Details naming each way. Nothing ran. The
// remedy is to sign in as the database's own user. The ways a sign-in that
// refuses a privileged user counts (OpenOptions.RefusePrivileged) are the first
// of the import's, asked by the same code of the driver, so that the two lists
// cannot drift; the import counts more.

var (
	programName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	fileName    = regexp.MustCompile(`^[a-z0-9]{1,32}$`)
	envName     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	// nonce is the shape of ImportRequest.Nonce.
	nonce = regexp.MustCompile(`^[A-Za-z0-9]{1,64}$`)
)

// ValidNonce reports whether s has the shape of ImportRequest.Nonce.
func ValidNonce(s string) bool { return nonce.MatchString(s) }

// CheckCommand refuses a command that breaks the rules of Command: a program
// name with a directory or odd bytes, a reference to a file it does not
// describe, a file named twice, a text with a NUL byte. The core checks every
// command a driver describes before it is run.
func CheckCommand(c Command) error {
	if !programName.MatchString(c.Program) {
		return fmt.Errorf("the program name %q is not a plain name", c.Program)
	}
	files := make(map[string]bool)
	for _, f := range c.Files {
		if !fileName.MatchString(f.Name) {
			return fmt.Errorf("the file name %q is not lower-case letters and digits", f.Name)
		}
		if files[f.Name] {
			return fmt.Errorf("the file %q is described twice", f.Name)
		}
		files[f.Name] = true
	}
	for _, a := range c.Args {
		if strings.ContainsRune(a.Text, 0) {
			return fmt.Errorf("an argument holds a NUL byte")
		}
		if a.File != "" && !files[a.File] {
			return fmt.Errorf("an argument names the file %q, which is not described", a.File)
		}
	}
	seen := make(map[string]bool)
	for _, e := range c.Env {
		if !envName.MatchString(e.Name) {
			return fmt.Errorf("the variable name %q is not plain", e.Name)
		}
		if seen[e.Name] {
			return fmt.Errorf("the variable %q is given twice", e.Name)
		}
		seen[e.Name] = true
		if strings.ContainsRune(e.Value, 0) {
			return fmt.Errorf("the variable %q holds a NUL byte", e.Name)
		}
		if e.File != "" && !files[e.File] {
			return fmt.Errorf("the variable %q names the file %q, which is not described", e.Name, e.File)
		}
	}
	if len(c.InputEnd) > MaxInputEnd || strings.ContainsRune(c.InputEnd, 0) || !utf8.ValidString(c.InputEnd) {
		return fmt.Errorf("the end of the program's input is longer than %d bytes or not plain text", MaxInputEnd)
	}
	if c.InputEnd != "" && c.Input != StreamFile {
		return fmt.Errorf("the program's input has an end but no file")
	}
	for _, a := range c.Version.Args {
		if strings.ContainsRune(a, 0) {
			return fmt.Errorf("a version argument holds a NUL byte")
		}
	}
	if _, err := regexp.Compile(c.Version.Pattern); err != nil || c.Version.Pattern == "" || len(c.Version.Least) == 0 {
		return fmt.Errorf("the program's version check is incomplete")
	}
	for _, s := range c.Version.Series {
		if len(s) < 2 || !olderVersion(s, c.Version.Least) {
			return fmt.Errorf("a release series of the program's version check is not an older one")
		}
	}
	return nil
}

// olderVersion says that a is older than b, number by number, a missing
// number counting as 0.
func olderVersion(a, b []int) bool {
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return x < y
		}
	}
	return false
}

// checkTransfer refuses a driver whose transfer forms break the rules of
// TransferForms. A driver without them has no choices of its own.
func checkTransfer(d Driver) error {
	id := d.Info().ID
	forms, ok := d.(TransferForms)
	if !ok {
		return nil
	}
	texts := make(map[Text]bool)
	for _, entries := range d.Texts() {
		for k := range entries {
			texts[k] = true
		}
	}
	for _, form := range [][]Field{forms.ExportForm(), forms.ImportForm()} {
		if err := checkForm(id, form); err != nil {
			return err
		}
		for _, f := range form {
			if f.Kind != FieldChoice && f.Kind != FieldToggle {
				return fmt.Errorf("driver %q has the transfer field %q of a kind other than a choice or a toggle", id, f.Key)
			}
			used := []Text{f.Label}
			if f.Help != "" {
				used = append(used, f.Help)
			}
			for _, c := range f.Choices {
				used = append(used, c.Label)
			}
			for _, key := range used {
				if !texts[key] {
					return fmt.Errorf("driver %q uses the text %q, which it does not ship", id, key)
				}
			}
		}
	}
	return nil
}
