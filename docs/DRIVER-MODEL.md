# The driver model: one core, one driver per engine, stated features

Written 3 December 2026. This is the first job of the project: the contract between the
core and the engine drivers, written down so that it can be agreed before any driver exists.

**State.** The contract is written as Go in `internal/engine`, and its own rules are tested
there: the reading stage (connect, browse, read a table, run SQL, stop it, list activity,
read an object's structure); changes of rows, of a table's structure and of the objects
defined by a text, each planned, shown as SQL and run by its plan; export and import of an
SQL file by the engine's own client programs; and what a sign-in of the
panel way asks of a session (a budget of connections, the refusal of a privileged database
user, a list of databases). The conformance suite (`internal/engine/conformance`) covers
each. The PostgreSQL driver (`internal/engine/postgres`) passes it on real PostgreSQL 16, 17
and 18, and the MariaDB / MySQL driver (`internal/engine/mariadb`) on real MariaDB 10.11 and
11.8, over the network with TLS and through the socket (the socket run under an access rule
the lab adds: see "Decisions taken from CelikPanel's experience"), on two lab machines:
Debian 13 with PostgreSQL 17 and MariaDB 11.8, Ubuntu 24.04 with PostgreSQL 16 and 18 and
MariaDB 10.11 (see "The conformance suite"). The MariaDB / MySQL driver has never been run
against MySQL: every branch written for MySQL is untested. The feature-by-engine table
generated from the two drivers is `docs/FEATURES.md`. The core runs both ways (see "The two
ways of running"): on its own, with the stand-alone sign-in and encrypted store
(`internal/core/standalone`); inside CelikPanel, with the registry of the panel's sign-ins
(`internal/core/panel`) and its control API (`internal/core/control`). The person's open
work (`internal/core/work`) and the JSON API (`internal/core/httpapi`) serve both, started by
`cmd/celikdbmanager`; its tests through HTTP pass on the real engines. The web screens are
written (`web`) and built into the program: a tree on the left, a tabbed editor per open
object on the right, a dense grid and the console, one page for both ways. The tools that
build, sign and verify a release are in `release` (`release/RELEASE.md`); the first release
is `v0.1.0-beta.1` (`docs/RELEASE-NOTES-v0.1.0-beta.1.md`), the second `v0.1.0-beta.2`
(`docs/RELEASE-NOTES-v0.1.0-beta.2.md`), the third `v0.1.0-beta.3`
(`docs/RELEASE-NOTES-v0.1.0-beta.3.md`), the fourth `v0.1.0-beta.4`
(`docs/RELEASE-NOTES-v0.1.0-beta.4.md`). The statement check, the drivers, the core and the
screens have each been reviewed independently more than once; what the reviews found, what
was closed and what is still open is written in the sections on known limits below. Every
section below marked *planned* describes a part that is designed and not written. An engine
fact in the table of differences counts as proven only for an engine whose driver passes the
suite; for the others it is stated from general knowledge of the engine and waits for its
driver.

**What may still change.** Until two drivers pass the reading stage on real engines, the
contract is a proposal and will be corrected by what they find. After that, a change to
`internal/engine` is a decision that is written down with its reason.

## The question this answers

Engines share a great deal and differ in a great deal: what a database is, how names are
quoted, whether a structure change can be undone, who may do what, how a backup is taken.
Two easy answers are both wrong. Pretending the engines are the same gives screens that lie.
Offering only what all of them share gives a tool nobody wants.

The answer here: every feature belongs to exactly one of three classes, and a screen offers
what the connected engine's driver says it can do.

| Class | Who owns it | How an engine takes part |
|---|---|---|
| The same for every engine | The core | The driver supplies the small pieces the core needs (list, read, run, stop). Every driver must make it work. |
| The same idea, done differently | The core owns the screen, the driver owns its parts | The driver answers supported, not supported or differs, and describes its own types, options and rules through the contract. |
| Only this engine has it | The driver | The driver declares the feature and brings its page. Other engines show nothing: no greyed-out placeholder. |

A new engine is a new driver that passes the conformance suite. It adds nothing of its own
to the core (see "What a new engine may and may not change").

## The rule that keeps it true

The core never names an engine. It imports no driver package, never compares a driver's
identifier, and never writes SQL. It hands the driver a request in the contract's own terms
(read this relation with these conditions, in this order, from this row) and the driver
writes the statement with the engine's quoting, parameters and paging.

Enforced by tests: `internal/engine` imports the standard library only (written). The core
packages import no driver package and contain no driver identifier or engine name (written:
`internal/core/architecture_test.go`). The only place that knows which drivers exist is the
program's start-up (`internal/app`, through `internal/drivers`), where they are registered.

## What a new engine may and may not change

Decided by the owner on 15 December 2026, in place of the sentence "the core does not
change". The main engines, in their order of importance, are PostgreSQL, MariaDB and SQLite.
An engine added later must fit in without tangling what exists.

**The rule.** A new engine adds nothing of its own to the core. Where it shows that the core
assumed something, that assumption becomes a general question asked of every engine.

**Why it is needed.** The shared parts were written by looking at the first two engines.
Whatever those two both have entered the core without a question: a comment on a table and
on a column, database users, a password at the sign-in, a network address. The study for the
third engine (December 2026) found two such places in the core and about seven in the
conformance suite. Each new kind of engine will show more. "The core does not change" cannot
be kept from the first day. "The core knows no engine" can, and a test holds it (above).

**How an assumption becomes a question.**

1. It is stated without an engine's name: "a table and a column can carry a comment", never
   "this engine has none".
2. It enters the list of shared features as one that may vary (`internal/engine/feature.go`),
   together with the section of the conformance suite that proves it. Every registered
   driver answers, the earlier ones too: a driver that leaves it out is refused when the
   program starts, as for every shared feature.
3. Both answers are proven on real engines. Where the answer is "supported": that the thing
   works. Where it is "not supported": that a request for it is refused in plain words and
   changes nothing.
4. The core acts on the session's answer: the shared screen leaves the part out, and a
   request that uses it is refused before a driver writes a statement.
5. The change to `internal/engine` is written in this document with its reason.

Such a change names no engine and compares no driver's identifier; the architecture test
holds that as before.

**Nothing on a shared screen without a tie.** Every part of a shared screen (a box, a
column, a button, a tab) is tied to exactly one of three: a feature every engine must have;
a shared feature the session answered; a field the driver described (`Field`, `TableForm`).
A part tied to none of them is an assumption and is handled as above. *Planned:* a test that
holds this for the contract's request types, each optional part naming the feature it needs.

**Which way a difference goes.** Tried in this order:

- The engine's own choice for a shared thing (a storage engine, a collation, a table kept
  without a row number): a field the driver describes. No change to the core.
- An idea that means the same to the person in most engines and is missing or different in
  some (a comment, the rename of an index, a column's place): a shared feature that may vary.
  It is the answer only where a field cannot carry the difference: the shared screen itself
  has a part for it, or the core must act on it.
- Work only one engine has: the driver's own feature and its own page.

**"Not supported" is an answer like any other.** The screens leave the thing out, with no
greyed-out placeholder; a request for it is refused in plain words; the generated table says
so. "Differs" carries its one sentence to the place where the difference is met.

**The suite follows the same rule.** A section of the suite is left out for an engine only
by that engine's answer to a shared feature, never because a harness left a hook empty, and
the "not supported" answer has a check of its own. Making the suite neutral in this way is
not weakening it. *Planned* for the places the third engine's study listed: a sign-in without
a password, no network address, no database users, no connection limit kept by the engine,
no comments.

**Kinds of database beyond tables.** The features every engine must have today (read a
table, run SQL) are true of the three main engines and of any engine that holds tables and
speaks SQL. They are not true of every database: a document store, a key-value store, a graph
or a search engine has neither. What all of them share is smaller: the connection form the
driver describes; the sign-in as the person's own user; the tree by the driver's levels and
kinds; a command in the engine's own language, run under a time limit and a row limit, and
stopped; a change shown before it runs; the confirmation of a destructive one. Above that,
the shape of the data (a table of rows and columns, a collection of documents, a space of
keys, a graph) would be a thing a driver declares, each shape with its shared screen, its
features and its part of the suite. Only the table shape exists. Nothing of the others is
designed or written, and the first version holds the three main engines only. This paragraph
is here so that no rule and no new code writes "every engine has tables and SQL" deeper into
the core than it is today.

**What to expect.** The first engine of a new kind adds a few questions. Later engines of
the same kind add fewer, toward none.

## The contract as written

`internal/engine`, one file per concern:

- `driver.go`: `Driver` (one engine family: who it is, what it declares, its container
  levels, its connection form, `Open`), `Session` (one sign-in to one server as one database
  user), `Registry`.
- `feature.go`: the shared features, a driver's `Declaration`, a session's `Set`.
- `object.go`: `Path`, `Ref`, `Object`, `Relation`, `Column`, `TypeClass`, `Value`.
- `query.go`: `ReadRequest`, `Rows`, `Count`, `Console`, `Statement`, `Effect`, `Outcome`,
  `Activity`, `Limits`, `Place`.
- `form.go`: `Field` (an input the driver asks the core to draw), `Secret`.
- `errors.go`: `Error` with a stable `Code`.
- `texts.go`: a driver's own product texts, in every language.
- `table.go`: the feature-by-engine table, rendered from the drivers' answers.

### Features and answers

A shared feature has an identifier, a class and a title. Every driver must answer for every
shared feature: supported, not supported, or differs with one sentence saying how. A driver
that leaves one out, answers "not supported" for something every engine must have, or says
"differs" without saying how is refused when the program starts. That is why the generated
table has no blank cell.

There are two levels of answer:

- The driver's **declaration**: what the engine family can do at its best across the
  versions the driver supports. The table in the documents is generated from it.
- The session's **set**: the declaration narrowed to the server actually connected to (its
  product, its version, its settings). The screens read the set. A set may lose features
  against the declaration and never gain one; the conformance suite checks that.

What only one engine has is declared by the driver itself, under its own prefix
(`<driver>:<feature>`), so it never touches the core's list.

The list of shared features grows one stage at a time. A feature enters the list together
with the section of the conformance suite that proves it, so no driver can answer for
something nobody can check. Today the list holds, as every engine must: browse the tree, read
a table, run SQL under limits, stop a statement, list activity, show an object's parts and
facts; and, as may vary: row count estimate, engine-side time limit, socket connection, TLS
connection, a table's indexes, its foreign keys, the foreign keys that point at it and its
checks; changes of rows; changes of a table's structure, with a column's place, an index of
the rows that meet a condition, an index of the beginning of a value and the rename of an
index as features of their own; changes of the objects defined by a text
(`internal/engine/feature.go`, `tables.go`, `definitions.go`).

### The differences the contract carries from the first day

| Difference | PostgreSQL | MariaDB / MySQL | SQLite | Carried by |
|---|---|---|---|---|
| What a database is | A server holds databases, a database holds schemas; a connection is bound to one database | A server holds databases; database and schema are the same thing | The connection is one file | `Driver.Hierarchy()`: two levels, one level, none. `Path` has one name per level. A session reaches another database by itself; the core only passes paths |
| Quoting and case of names | Double quotes; unquoted names fold to lower case | Backticks; case rules depend on the server's settings and file system | Double quotes; names compare without case | Names travel exactly as stored. Only the driver quotes |
| Parameters and paging | Numbered parameters | Positional parameters | Positional parameters | The core sends structured requests; values always travel as parameters |
| Types and how a cell is shown and edited | Arrays, JSON, enums as types, ranges, time with zone | Enum and set per column, unsigned numbers, JSON | Loose typing: a column's declared type is a hint | `Column.Type` keeps the engine's own spelling; `Column.Class` picks the cell. A type the driver does not classify is shown as text and not edited by guesswork |
| NULL against empty | Same question on every engine | | | `Value.Null` is its own flag everywhere; numbers travel as text so no digit is lost |
| Row identity for editing | Primary or unique key | Primary or unique key | Primary key or the row id | `Relation.Key`. Without a key the grid does not edit rows |
| Stopping a statement | A cancel request to the server | A kill sent over a second connection | An interrupt inside the process | Every method honours its context; `Session.Stop` for other statements. The suite proves it with a statement that sleeps |
| Time limit by the engine | A per-statement setting | A setting that differs between the two products | None; the driver interrupts | Feature `sql.server_time_limit`, answered per session. The tool's own limit always applies as well |
| Listing activity | The user's own statements; others' text is hidden without the right | The user's own threads without the right to see all | No server: only this tool's own statements | Feature `activity.list`, answered "differs" where it is narrower |
| Row count without counting | The planner's estimate | The storage engine's estimate | None | Feature `data.count_estimate`; otherwise rows are counted under the time limit |
| Splitting a script and telling what a statement does | Dollar-quoted bodies, settings change how strings read | A mode changes what a quote means | Its own rules for strings and comments | `Console.Split` belongs to the connection, not the driver, because the answer depends on the connection's settings. A statement the driver cannot class is `EffectUnknown` and is asked about like a destructive one |
| A transaction the person opens | Same question on every engine | | | `Console` holds one connection of its own and reports `InTransaction`; the core ends an idle console that holds one |
| Undoing a structure change | Inside a transaction, with named exceptions | Each statement commits by itself | Inside a transaction | The plan of a change says whether it is all-or-nothing (`AllOrNothing`), and in its notes what a failure leaves, before it runs |
| Versions and forks | Several supported versions | Two products that have diverged | The library built into the tool | `Server.Product` and `Server.Version` are reported; the session's set follows them |
| Character sets and collations | Per database and per column collation | Per server, database, table and column | A few built-in collations | *Planned*: options the driver describes as fields |
| Users and rights | Roles, ownership, schemas | Users at hosts, grants | None | *Planned*: see "Users and rights" |

### Forms the driver describes

A driver asks the core to draw inputs through `Field`: a key, a kind (text, number, secret,
choice, toggle, path), a label, an optional help sentence, and an optional condition for when
it shows. The core knows how to draw each kind and nothing about what a field means. The
connection screen is the first use. The same mechanism carries the engine's own choices for
a table, a column and an index in the form of a structure change (`TableForm`), and is meant
to carry everything else a driver brings to a shared screen, export choices among them.

Labels are keys into the product's texts. Every key has an English and a Turkish entry; a
driver ships the entries for its own keys, and a driver with a label that has no text in
either language is refused when the program starts.

### Secrets

A password travels as a `Secret`: a value that prints as `[secret]` under every formatting
verb, refuses to be encoded as JSON or text, and gives its value only through `Reveal`. The
test `TestASecretIsNeverPrinted` formats, logs and encodes a secret in every position,
including an unexported struct field, and was shown to fail when the protection is removed.
A `Target` (where to connect) holds no secret and may be stored; `Secrets` never are, by the
contract.

### Errors

A driver returns `*engine.Error` with a stable code (sign-in refused, unreachable, permission
denied, statement rejected, time limit, stopped, connection lost, and so on), the engine's
own message and its own error code. The screens choose their guidance by the code: what
happened, who acts, what to do next. "Connection lost" is its own code because the result of
the interrupted work is unknown, which is different from failed.

Beside its code an error may carry stable words that qualify it (`Details` in
`engine.Error`): lower-case letters and `_`, never the engine's text, so that a screen can
choose its guidance by them. The API passes on only words of that form (`stableWords`,
`internal/core/httpapi/answers.go`). The words today:

- with `connection_busy`, what holds the sign-in's connections: `console`,
  `console_transaction`, `request` (`internal/engine/budget.go`);
- with `privileged_user`, each way the database user's rights reach beyond its own
  databases, in the driver's words: PostgreSQL `superuser`, `create_role`,
  `create_database`, `bypass_row_security`, `replication`, `server_files_or_programs`,
  `predefined_role`, `superuser_functions`, `server_settings`; MariaDB / MySQL
  `global_right`, `system_database_right`, `role`, `proxy`;
- with `database_not_listed`, from the MariaDB / MySQL driver only, the one way the rights
  reach outside the sign-in's databases: `global`, `role`, `proxy`, `other`, `unread`,
  `schema`, `table`, `column`, `routine`, `shown_database` (see "What the panel way does");
- with `statement_rejected`, `read_wrote`: a statement the console ran as a read, which the
  server refused because it would write (`internal/engine/wrote.go`; see the known limits of
  the reading stage).

On the wire (`internal/core/httpapi/wire.go`) `connection_busy` is answered 409 and
`privileged_user` 422, each with its words in `details`; the error of a statement inside a
console run's answer carries its words too (`read_wrote`, `shown_database`); an engine error
the API has no rule of its own for is answered 422 with its words. `database_not_listed`
answering a request outside a console run is 403 and carries no words.

`not_stopped` (`engine.CodeNotStopped`) answers work whose request ended (stopped, or out of
time) while a statement ran that could not be stopped: the engine stops a statement only from
another connection, and none of the sign-in's budget was free. The statement ran on to its
end, and what it did stands. Where the driver could undo it (a transaction it rolled back) it
answers `stopped` instead, saying so; a statement that ended in an error of its own (its time
limit) answers that error. Only the MariaDB / MySQL driver answers it today: PostgreSQL's
cancel request is no session and is counted against no budget. The HTTP API has no rule of its
own for it and answers it as any other engine error, 422 with the code.

Where an engine points into a statement, the error's position is a byte offset into the
statement's text as UTF-8, on every engine. PostgreSQL counts characters; its driver
converts.

### Where a statement would run

`Console.Place` asks the server, at that moment, where a statement run on the console would
run and as whom: the place in the terms of the tree (MariaDB / MySQL: the default database,
or none; PostgreSQL: the database and the current schema), the order in which an
unqualified name is looked up where the engine has one (PostgreSQL's effective search
path, with the schemas the server adds by itself), and the user whose rights are checked
now (MariaDB: the account, and the role when one is set). It changes nothing the person
can see in the session; each driver says in its code what the question costs.

It answers "not now" (`not_now`) rather than touch the connection or the person's
transaction: while a statement of the console runs or its outcome is open; on PostgreSQL
also in a failed transaction, in a `REPEATABLE READ` or `SERIALIZABLE` transaction (the
question would fix the transaction's view of the data before the person's own first
statement), and while the search path names `pg_temp` before the session has a temporary
schema (asking would make one). Known and left: inside a PostgreSQL transaction the
question runs in that transaction, so if it is cut off in the moment the server runs it,
the transaction is marked failed, as after any failed statement. Not run: MySQL.

## Planned parts of the contract

Each is written with its stage, in the same package, with its features added to the shared
list and its section added to the conformance suite. Of these, changes through plan, show,
run are written for rows (`internal/engine/change.go`), for a table's structure
(`tables.go`) and for the objects defined by a text (`definitions.go`), and so are export
and import of an SQL file (`transfer.go`); backup and restore, and the rest of this section,
are planned.

### Changes: plan, show, run

Every change the tool makes (a row edit, a structure change, a grant) goes through two steps.

1. **Plan.** The core describes the change in the contract's terms. The driver answers with a
   plan: the exact statements, their parameters, whether the plan is all-or-nothing or each
   statement stands alone, and the effect class of each statement.
2. **Run.** The person sees the plan. The core runs the stored plan by its identity. The
   browser never sends SQL back for a planned change, so the SQL shown is the SQL that runs.

Values are shown beside the statement as its parameters, never pasted into it. A plan with a
destructive statement, or one the driver could not class, opens the tool's own confirmation
window. Where the engine cannot undo a multi-statement structure change, the plan says so
before it runs, in words.

The person's own SQL in the console is the one path that is not planned by a driver. There
the driver splits and classes the statements, and the same confirmation rule applies.

### Structure

Reading an object's structure is written (see the known limits of the reading stage:
"An object's structure is read in parts"). Changing a table's structure is written too
(`internal/engine/tables.go`), and so is changing the objects defined by a text: views,
functions, procedures, triggers and the like (`definitions.go`).

The driver supplies its catalogue of column types (name, class, parameters) and its options
as fields. The core owns the screen for tables, columns, indexes, keys, views and routines.
Operations an engine lacks (for example changing a column's place) are features answered
"not supported" and do not appear. An operation that changes or drops a part of a table
carries the part as the page read it; where the table no longer holds it so, the plan is
refused with `structure_changed`, at plan time and again at run time.

A column's default, as a driver describes it, is a value (`value`) where the driver reads it
with certainty as a constant of the column's own type, so that the text the driver would
write for that value gives the same default back, and an expression (`expression`)
otherwise. No default and a default of NULL are the same thing on both engines: a
description gives both as none, a request may give either, and they compare the same, so a
table made, described and planned again unchanged plans nothing (a case of the conformance
suite). PostgreSQL reads the server's own text of the default (`readDefault` in its
`tables.go`): a string constant cast to the column's own type, a bare number on a numeric
column and `true` or `false` on a boolean one are values; NULL cast to the column's own type
is no default, except on a domain, where it overrides the domain's default and stays an
expression. MariaDB reads `COLUMN_DEFAULT`, which quotes literals: a plain number, and a quoted
literal whose every escape stands for one character, are values.

MariaDB changes a column with one `CHANGE COLUMN`, which restates the column's whole
definition, so a plan is classed by what changes (`tables.go` of the driver). A new type,
signedness or collation that does not widen the column is destructive and says that values
may change or be lost; widening is a larger integer, text or blob type, a longer `varchar`,
`varbinary` or `char`, more fractional digits of a time, values added at the end of an enum
or a set, or a decimal with no fewer digits on either side of the point. A widening type, a
new name, default or comment, `NOT NULL` (run under `STRICT_ALL_TABLES`, so a NULL in the
column makes the server refuse the change and no value changes), and a move to another place
alone are classed as the same definition added would be. Turning `AUTO_INCREMENT` on gives
every row whose value is 0 or NULL a new number, and `FLOAT` made `DOUBLE` keeps the stored
number but shows other digits; both stay destructive. A column whose description holds what
the form does not edit is refused with words that send the change to the console: a check
written with the column (`withColumnCheck`), which the restated definition would drop without
a word, and the attributes the server names beside the type (`ON UPDATE`, `INVISIBLE`,
`ZEROFILL` and the like). `COMPRESSED` is part of the type as the server writes it, so the
type is read whole and restated, and a change of the column's name, default or comment keeps
it (run on the lab's 10.11 and 11.8). Known and left: a change of the type of a `COMPRESSED`
column writes the new type as the form gives it, which holds no `COMPRESSED`; not run.

### Export, import, backup, restore

Written: an export of a database, or of chosen tables of it, to an SQL file, and an import of
an SQL file into a database of the same engine, each done by the engine's own client program
(`internal/engine/transfer.go`, `internal/core/transfer`, `internal/core/httpapi/transfer.go`
and each driver's `transfer.go`). Nothing here has a dump format of its own. An import is
never called a restore; backup and restore as such are planned (the end of this section).

- **The contract** (`internal/engine/transfer.go`). Two shared features of the class "the
  same idea, done differently", `transfer.export` and `transfer.import`, added to the shared
  list after the reading stage's. A session that offers either implements `Transfers`:
  `Export`, `Inspect`, `Import` and `StopImport`. The common choices are the core's: the
  whole database or chosen tables, structure, data or both (`ExportRequest`), and whether the
  core compresses the export's file. The engine's own come from the driver as fields
  (`TransferForms`, an export form and an import form): only choices and toggles, so that no
  value a person types reaches a command line, with labels the driver ships; `Register`
  refuses a driver whose forms break that. Under a sign-in's options every method asks first
  (`CheckTransferOptions`): a database or a table outside the list is `database_not_listed`
  before anything is sent or described; under a budget of connections neither feature is
  offered (`WithoutTransfers`) and every method answers `not_supported`: the client program
  signs in on its own, a connection the budget cannot count or bound.
- **The command** (`Command`). The driver describes it, the core's runner runs it: the
  program by its plain name as the engine ships it, its arguments, its whole environment
  (nothing of the tool's own is passed on), the files the arguments and the environment
  name, what goes in and what comes out, an end that commits (`InputEnd`, at most 256 bytes,
  written only after the whole file as it was inspected), and how the program's version is
  learnt (`VersionCheck`: the arguments, a pattern, the least version, the least of each
  older release series that has what the work needs, and a driver text that says how to get
  a fitting program). A password is never an argument or a variable's value: it goes in a
  file (`CommandFile`) that exists for the run only, readable by the tool's own account only.
  The core checks every command before it runs (`CheckCommand`): a plain program name; files
  named in lower-case letters and digits, each described once; every file an argument or a
  variable names described; each variable given once; no NUL byte; an end that commits within
  its bound and only after a file as input; a complete version check whose series are older
  than its least.
- **The inspection and the plan.** An import's file is read by the driver before anything of
  it runs (`Inspect`, `Inspection`): statements counted by kind, rows, destructive
  statements, code (functions, procedures, triggers, rules, events, blocks), unknown
  statements, the line from which nothing is claimed (`UnsureFrom`), the refusals with their
  line, rule and excerpt (at most 100), and the lines the core feeds as empty lines
  (`Blank`, at most 16: lines the driver's own guard of the client replaces). The refusal
  rules are `client_command`, `shell_or_files`, `users`, `rights`, `switch`, `outside`,
  `transaction`, `encoding`, `definer` and `unknown`; a file with a refusal does not run. The
  driver does not filter a file: it refuses it, or counts what it does not class. The plan
  (`ImportPlan`) names the command, the user the file runs as, a driver text on what a
  failure or a stop keeps, a driver text on code, and whether the whole file is one
  transaction (`Atomic`, shown only for a plain file).
- **What an import claims, and nothing more** (the seven claims of `Transfers`): (1) the
  client reaches no shell and no file of the tool's machine, by the client's own guard alone,
  not by the inspection; (2) a file is plain only when every statement is one of the shapes
  the engine's own dump program writes, held by a closed grammar the driver names, never by
  the absence of a listed danger; (3) code and unknown statements are counted, the run is
  confirmed as a change the tool cannot class, and nothing is claimed after the first of them
  but the count; (4) one text the client sends is one statement; (5) code the file defines is
  not judged, and a user whose rights the driver's check counts as reaching beyond the
  database is refused (`privileged_user`); (6) a stop or the time limit ends the import's
  statement on the server, or the job says that it could not be confirmed (`not_stopped`);
  (7) the end that commits follows only the whole file as it was inspected; a command without
  one has no such guard: what was fed has run, and the job then never says done.
- **The runner** (`internal/core/transfer/runner.go` and its files by system). The program
  is looked up in `/usr/local/bin`, `/usr/bin` and `/bin`, in that order, whatever the tool's
  own `PATH` holds, and given that search path, the C locale and a home directory that does
  not exist, beside the command's own variables (on Windows: the program's own directory as
  its path, and a home under the program's lock file). On Linux each file of a command is a
  file in memory, mode 0600, sealed against any change, handed as `/dev/fd/N` and closed in
  the tool once the program has started (`handed_linux.go`); on other systems it is a private
  file in the data directory under a name of the runner's own making, removed when the
  program ends, and one a killed tool left behind is removed at the program's next start
  (`internal/app/datadir.go`). On Linux the client runs in a process group of its own that a
  stop kills whole, and dies with the tool (`proc_linux.go`). The version question runs the
  program with the check's arguments under the command's environment, without its files and
  without the variables that name them; it reads the standard output first and the standard
  error when that holds nothing (a system's wrapper writes on the standard error first, seen
  on the second lab machine), within 10 seconds. A program not found is `client_missing`, an
  older one `client_old`, each with the driver's fix. A program that is found but whose start
  the system refuses is `client_blocked`, with the program and no fix, from the version
  question and from the run alike: on Linux the start fails with `EACCES` or `EPERM` while
  the tool may enter the working directory (`start_linux.go`; `execve(2)`, "ERRORS";
  `systemd.exec(5)`, `NoExecPaths=`), as under a service whose sandbox executes nothing but
  the tool, on a mount without the right to execute, or for a file the account may not run.
  Installing the program again changes nothing there, so no fix is given. A program that
  started and failed stays `client_failed`; on other systems a start that fails is answered
  as before. The input is fed through a pipe of the
  runner's own (`feed.go`): once the program has ended, the runner asks the system how many
  bytes it left in the pipe (Linux: `FIONREAD`, seen in this package's tests in the lab;
  Windows: `PeekNamedPipe`, seen in this package's tests on Windows 11). That proves that the
  program took every byte from its pipe, not that it ran them; a program that ended with
  status 0 and left bytes, or on a system that cannot tell, is never done. A job's log keeps
  the first 20 and the last 80 lines a program wrote, each at most 512 bytes, and counts the
  lines between.
- **The jobs** (`internal/core/transfer/manager.go`). A sign-in's jobs are reached only
  through its own manager, each by 32 random hex digits. States: `awaiting_file`,
  `inspecting`, `ready`, `refused`, `running`, `done`, `failed`, `cancelled`. The program's
  limits, which a request cannot raise: a file of at most 1 GiB, and a compressed import file
  (told by its first bytes) expanding to at most 8 GiB; an export and an import's run at most
  an hour each, an inspection 15 minutes; a job kept an hour after it ended or while it waits;
  8 jobs kept and 2 working at once in a sign-in; the files of every sign-in together at most
  4 GiB of disk (`disk.go`). A file is counted and hashed as it passes. An import runs only
  from `ready` with its confirmation, compared in constant time and spent by the run; the plan
  is described again at the run, which checks the user's rights again, and a plan that
  changed runs nothing (`plan_changed`, with the new plan to confirm). The file is checked to
  be the one inspected while it is fed, and the end that commits goes only after the whole
  of it. An import is "done" only when the client ended with status 0, the runner saw its
  whole input taken, the file was fed to its end and was the file inspected, and, where the
  command has one, the end that commits was fed. A stop or the time limit while the client
  runs asks the driver's `StopImport` first and kills the program after it; when the sign-in
  or the connection has ended, the stop goes through the import's own session
  (`stopThrough`), within 10 seconds. A stop the driver could not confirm makes the job
  `failed` with the code `not_stopped`, never `cancelled`. Files go to and from the disk in
  pieces, never whole in the program's memory. Only an export that ended well keeps its file;
  an import's file is removed once it ran, and the file of any job that did not end well with
  it. A job and its file are removed by Delete, when its time passes, and when the sign-in
  ends; a download that is open keeps its file until it is closed.
- **The routes** (`internal/core/httpapi/transfer.go`): `GET /transfers/forms`;
  `POST /connections/{id}/exports` (202) and `POST /connections/{id}/imports` (201);
  `GET /transfers`; `GET /transfers/{jid}`; `PUT /transfers/{jid}/file` (202, the import's
  file); `GET /transfers/{jid}/file` (the export's file, written from the disk in pieces, with
  its length and its SHA-256 digest); `POST /transfers/{jid}/run` (202);
  `POST /transfers/{jid}/cancel`; `DELETE /transfers/{jid}` (204). Their errors: 422
  `not_supported` (the program offers no transfers, or the connection does not; nothing of
  the request read); 404 `not_found`; 409 `wrong_state`, `too_many_jobs`,
  `too_many_working`, `wrong_confirmation`, `plan_changed`; 413 `too_large` with the limit,
  and 507 `too_large` when the disk the files live on is full; 400 `invalid_request`; 408
  `request_timeout` for a file that did not arrive in time; 422 `client_missing` or
  `client_old` with the program, the version found, the least and the fix; 422
  `client_blocked` with the program alone. An import's
  refusal (the file, the database, `privileged_user`) is the job's error, with the state
  `refused` or `failed`. A program given no runner answers `not_supported` on every transfer
  route before anything of a request is read.
- **PostgreSQL** (`internal/engine/postgres/transfer.go`). The export is `pg_dump`'s plain
  format in UTF-8, without owners, rights or subscriptions, with `--strict-names` for chosen
  tables and `--lock-wait-timeout`; the driver's one choice is to drop each object first
  (`--clean --if-exists`). The password goes in a password file of one line naming exactly
  this host, port, database and user (`/dev/fd/N`, which the lab's `psql` and `pg_dump` read
  as their password file); the environment names the connection and holds the programs to
  the driver's own rule: `PGREQUIREAUTH` (the password in clear only over a protected
  connection), no GSSAPI encryption, TLS as the person chose it (`require`, or `verify-full`
  with the system's authorities), no client certificate. The import is `psql` without a start
  file, stopping at the first error (`ON_ERROR_STOP`); it first enters restricted mode
  (`\restrict`) with the core's nonce, opens the transaction itself (`--command=BEGIN`) and is
  given `COMMIT` on a line of its own only after the whole file: an input that ends early
  commits nothing (seen on the lab's 17.12 by killing the tool mid-file and by ending the
  input early). The session's settings come from outside the file (`PGOPTIONS`):
  `standard_conforming_strings`, the statement and idle time limits, from 17 the transaction
  time limit, and from 14 the check that ends a statement whose client is gone; the file's own
  setting of any of them is refused. `pg_dump`'s `\restrict` and `\unrestrict` lines, and its
  lines that lift the time limits, are fed blank. The plan is atomic. `StopImport` ends the
  client's session, found by an application name made from the import's key among the
  sessions of the same user, with `pg_terminate_backend`, waiting up to 5 seconds from 14 on;
  no session found, or one not ended in time, is `not_stopped`. The inspection asks the server
  nothing and follows `psql`'s own reading of a file (`inspect.go`); the closed grammar of
  `pg_dump`'s shapes is `inspectclass.go`. The import's check of rights (`rights.go`) counts
  the ways the sign-in's refusal of a privileged user counts and six of its own: an admin
  option on a role, a function kept from `PUBLIC` that the role may run, other servers,
  rights on settings, a role a stored setting makes current, rights in other databases.
  Client versions: `pg_dump` at least the server's major version and never older than 16;
  an export of a server whose version cannot be read is refused. `psql` at least 17.6, or the
  server's major version where newer, and for a server of 16 or older 16.10 of the 16 series
  as well: `\restrict` came in 17.6, 16.10, 15.14, 14.19 and 13.22 (read in the release
  notes), and of the older series only 16 knows `require_auth` and `sslrootcert=system`, with
  which the driver's rule is held (both came with 16).
- **MariaDB** (`internal/engine/mariadb/transfer.go`, `clientpin.go`). A MySQL server is
  offered neither feature ("MariaDB only"). The password goes in an option file named by
  `--defaults-file`, the only option file read. The connection is the session's own: over
  the socket and over TCP without TLS `--skip-ssl`; TLS not verified `--ssl
  --skip-ssl-verify-server-cert`; TLS verified `--ssl --ssl-verify-server-cert --ssl-fp`, the
  fingerprint of the certificate the session's own verification accepted. On every TCP
  connection `--plugin-dir` names the option file, so that only `mysql_native_password` signs
  in over TCP. The export is `mariadb-dump --single-transaction --hex-blob` in utf8mb4,
  without tablespaces and without the date; the driver's choices: drop each table first
  (off), routines (on), events (off; refused for a database whose name `mariadb-dump` escapes,
  seen in the lab with 11.8.9). The dump has no option against a server's request for a local
  file and rests on its client library, which sent no byte of the file (seen in the lab with
  `mariadb-dump` 11.8.9, `TestTheDumpSendsNoLocalFile`). The import is `mariadb --batch
  --sandbox --binary-mode --local-infile=0 --skip-reconnect`, utf8mb4, the database, and a
  statement at the connection's start that sets `max_statement_time` and takes a named lock
  made from the import's key; the dump's own sandbox line is fed blank. There is no end that
  commits and the plan is not atomic: the note says that what ran before a failure or a stop
  stays. An import is refused where the server would read the file otherwise than the
  inspection (`ANSI_QUOTES` or `NO_BACKSLASH_ESCAPES` in `sql_mode`, a non-empty
  `init_connect`), and for a user that holds a way the sign-in's refusal of a privileged user
  counts or a right beyond the one database. `StopImport` ends, with `KILL CONNECTION`, the
  connection that holds the import's lock, among the user's own, waiting up to 5 seconds;
  none found, or one not ended in time, is `not_stopped`. The inspection asks the server its
  version (for executed comments), the account the session is signed in as, and the
  databases it lists. Client versions: 11.4.2 or newer; of the older series 10.5.25, 10.6.18,
  10.11.8, 11.0.6, 11.1.5 and 11.2.4, the first with `--sandbox` (read in the release
  announcement), are taken over the local socket only: their library answers a server's
  switch to `mysql_old_password` (read in the library's source at each release tag; seen in
  the lab: 10.11.14 answers it, 11.8.9 does not), and their programs have no `--ssl-fp`.
  10.4 and older, 10.7 to 10.10 and 11.3 are refused.
- **What the tests prove.** The conformance suite holds every driver that declares a
  transfer feature to the options of a sign-in: none under a budget, only the listed
  databases under a list ("exports and imports: none under a budget, and only the listed
  databases under a list", `transferUnderOptions`). The core's tests run the jobs with a
  stand-in runner and the local runner (`internal/core/transfer`): among them
  `TestAPlanThatChangedRunsNothing`, `TestAFileChangedAfterItsInspectionIsNotFed`,
  `TestTheInputsEndFollowsOnlyTheWholeFile`,
  `TestAStopAnsweredNotStoppedStandsHoweverTheProgramEndsAfterIt`,
  `TestAProgramThatLeavesItsInputUnreadIsNotDone`,
  `TestTheProgramIsHandedItsFilesAndNoEnvironmentOfTheTools`,
  `TestAFileInMemoryIsSealedPrivateAndClosedOnExec`, `TestAStopKillsTheClientsWholeGroup`
  and `TestTheDiskIsBoundedAcrossSignIns`; the routes' tests are in
  `internal/core/httpapi/transfer_test.go`. Each driver's unit tests hold its inspection
  (MariaDB's against `testdata/dump-11.8.9.sql`, what the lab's `mariadb-dump` 11.8.9 wrote;
  PostgreSQL's against a sample in the form `pg_dump` 17.12 writes) and its version checks.
  The lab tests run the real client programs: a differential test per engine that the client
  sends what the inspection read (`TestPsqlSendsWhatTheInspectionRead`,
  `TestTheClientSendsWhatTheInspectionRead`), and in `internal/drivers`, run inside the lab
  machine by `lab/conformance.sh`, a round trip into a fresh database, a 64 MiB file read in
  bounded memory and stopped, a missing, an older and a blocked client, a privileged user
  refused, hostile files refused with their line, a stopped import that leaves nothing
  running on the server, a PostgreSQL import that commits nothing when its input ends early
  or the tool dies, and each guard of the clients proven, and again with the guard taken out
  (`transfer_guard_lab_test.go`). A refused start is proven in the lab by
  `TestAProgramTheSystemDoesNotLetStartIsBlocked`, `TestMissingAndFailedProgramsAreNotBlocked`,
  `TestAStartedProgramIsNeverBlocked` and `TestTheStartsErrorsThatAreARefusal`, and under the
  release's own service unit by the release's lab check, which requires `client_blocked` for
  an export and for an import on each engine, with no client run, no job left working and
  nothing left in the data folder or in memory (`release/lab/servicecheck/transfers.go`).
- **Reviews.** The stage was reviewed independently four times (December 2026), each
  reviewer given the code and never the author's conclusion, each review followed by its fix
  round. The fourth found no critical, high or medium defect and six low ones. Four were
  closed: two comments that said more than the runner knows, the log line of a stop through
  the import's own session, and a closed session that could still be asked for the server's
  certificate (`TestAClosedSessionMakesNoConnectionForTheFingerprint`). Two are known
  limits: a MariaDB server that presents another certificate, and PostgreSQL older than 14
  (see "What the stand-alone core does"). The fourth reviewer's own run in the lab did not
  take place: its conclusions rest on reading the source, on the unit tests and on probes of
  its own. What was changed after it has not been reviewed again.

Planned, not written:

- Backup and restore as such. Restore is into the same engine, into a new database first.
- Running the client programs through CelikPanel's agent: the panel way offers no export and
  no import (see "What the panel way does").
- For a small database, a plain SQL export through the connection, which needs no client
  program.

### The screens of export and import

These rules are held by the page's code and by its unit or browser tests (`web/src`,
`web/e2e`).

- Export and Import are entries of the menu of a database's row in the tree, each only where
  the connection's features offer it (`lib/transfer.ts`, `transferActs`; "Export and Import
  are offered on a database alone, each only with its feature"). Each opens a tab of its own
  (`screens/Transfer.tsx`).
- An import runs only from a ready job with its plan, with the confirmation the job carries,
  after the tool's own confirmation window, which names the database, the file and the plan;
  a file with code shows the caution before the run and in that window ("a run only from
  ready with its plan, its confirmation and no refusal"; the browser tests "an import into the
  emptied database" and "a file with code").
- A refused file shows every reason with its line, says that nothing ran, and offers no run
  (the browser test "a refused file").
- A job that failed with `not_stopped` is said as its own end, never as cancelled or done ("a
  stop whose end could not be confirmed is said as its own end, never as cancelled or done").
- A start of an export, a run, a stop or a removal that got no answer is not sent again by
  the page: a start or a run "may have run", the others may have been done, and the tab reads
  the job and says what it says; a run is offered again only after a reading taken since
  (`lib/routes.ts`; "an export started or an import run without an answer may have run";
  the browser test "no run without a ready plan").
- The sign-in's jobs are found again in one list (`screens/Jobs.tsx`), and a job's tab is
  rebuilt from the job's JSON alone, after its tab was closed or the page loaded again (the
  browser test "an export").
- An export's file is fetched whole by the page, with its key in a header, and then handed to
  the browser's own saving (`lib/save.ts`; "a file is fetched whole with the page key and the
  name the answer offers"). Known and left: the save starts only once the whole file has
  arrived in the page.
- Watching a job extends no sign-in: the list and the tabs read jobs on their own clock, and
  only the stand-alone presence report extends one (`lib/jobStore.ts`; "only the client
  fetches, no worker, and presence only in the stand-alone way").
- The confirmation window holds the reading it was opened with. When the job is read again
  meanwhile and its plan or its confirmation differs, or it may no longer run, the window
  says so, its confirm is not offered and nothing is sent; what a run sends is the
  confirmation of the plan that was shown ("the confirmation window holds the reading it was
  opened with; a run sends that confirmation, and none once the reading differs").
- A file still arriving is said as arriving, not as being read, and is stopped only where it
  is sent from. The program takes the state `inspecting` when a file starts to arrive and
  names the job's file once all of it is in, so the page reads an inspecting import without
  a file as arriving and offers no job Stop for it ("an import whose file is arriving is said
  as that, and its job Stop is not offered"). Known and left: the program has no state of
  its own for it; a Stop sent in that moment is answered `wrong_state`, and the page says
  that the file may still be arriving.
- A job's file is named from the job's own reading; the name of the file chosen in the tab
  is shown only while it is the file this tab sent and the program took ("a job's file is
  named from the job's own reading; the chosen file's name only while it is the file this
  tab sent and the program took"). Known and left: the program keeps no name for an import's
  file, so a tab rebuilt from the list names it by the job.
- A sending of a file that the tab itself stopped is said as stopped in time, or as gone on,
  only from a reading of the job asked for after the stop (`lib/jobStore.ts`, `ask`;
  `lib/transfer.ts`, `afterStoppedSending`). Until one comes the tab says that the stop is
  being confirmed, and after five seconds by the clock, also while the page gets no answer,
  that what the program made of it is not known yet; it then reads the job again every three
  seconds while the tab is shown. A reading that failed, or one taken before the stop, never
  decides ("after this tab stopped its sending: a verdict only from a reading asked since the
  stop"). A tab closed while it sends stops the sending and reads nothing more. Known and left:
  when another window sends a file to the same job in that moment, the verdict may be said from
  that file.
- The answer of a sent file is followed by one more reading of the job: the job's JSON carries
  nothing that puts two readings in order (its times are whole seconds), so the page never
  orders readings by what they say.
- The confirmation window also says when the job is no longer there (removed, or its time
  passed), and then sends nothing (`confirmSays`; "the confirmation window says why it confirms
  nothing").
- A file is saved only under a name of letters, digits, "-" and ".", at most 128, that begins
  with a letter or a digit; the answer's offered name and the job's own name go through that
  one rule (`safeFileName`), and the page's own name says `.sql.gz` when the bytes are
  compressed ("the offered name is taken only as the program makes it"; "the page's own name
  for an export's file is true to its bytes"). Known and left: the rule does not know the names
  a system keeps for its devices; the browser's own saving decides those.
- A file arriving that another window sends is said as that, in the tab and in the list of
  jobs: it can be stopped only where it is sent from.
- `client_blocked` is said in the page's own words, in both languages, as a refusal of the
  start and as a job's failure: the client program is on the tool's computer and the system did
  not let the tool start it; the text names the case of the service the release ships, and
  otherwise the file's permissions or the settings of its disk; the program is named, and no
  advice to install it is given ("every state, failure, refusal of a route and content has its
  text in both languages"; the browser test "a client program the system does not let the tool
  start").
- Reviews. The screens were reviewed independently (13 December 2026), each reviewer given the
  code and never the author's conclusion. The first review found no critical or high defect,
  one medium (the tab of a file being sent said that the program read it, and offered a stop
  the program refuses) and nine low ones, with six behaviours that no test held; its fix round
  closed them. The second review, of that round, found no critical or high defect, one medium
  (after a stopped sending the tab could say "went on" from a reading that had failed or was
  still arriving) and low ones (a silent confirmation window when the job was gone; a plain
  name for a compressed file and names such as "."; readings that went on after a closed tab;
  no words for a file arriving from another window; an older reading that could replace a newer
  one; tests that proved less than they said); the second fix round closed them as the points
  above say. A third review, of that second fix round, of the closes below ("A page whose
  requests get no answer at all") and of `client_blocked` in the program and in the release's
  check, found no critical or high defect, one medium (a connection's close that was answered
  with an error let the connection go and let its consoles go without closing them, so an open
  transaction kept its locks until its idle end) and low ones (an SQL tab's close that was
  refused let the tab go; "still open" said from an answer that decided nothing; the wait after
  a stopped sending held by a reading that waited; the program's `client_blocked` message said
  the service's case as the fact; a run sent on a console whose close was under way); the third
  fix round closed them as written here and there. A fourth review, of that round, found no
  critical, high or medium defect and four low ones, known and left: a reading sent for an
  earlier unanswered close may answer for a second close asked meanwhile, and then says "still
  open" for it; a note of a refused close stays beside the note that the session was closed
  elsewhere; after a stopped sending, while the program takes the job's readings and answers
  none, one more reading is sent every three seconds; and "nothing was closed" is said for any
  failure answered to a close, also one a proxy answers after the program closed the console.
  It also named behaviours that only the browser tests or no test hold: which closes let
  consoles go without a close of their own, and that Run is not offered while a tab's close is
  under way. The change of 14 December 2026 that reads whether a hold of the panel's door
  followed a request already passed on ("A hold does not say that the request was not passed
  on", below) was reviewed four times in the same way, each round's fixes by a reader who had
  not seen the round before. The first review found one high defect (a second close after a
  close of unknown outcome said "nothing was closed" and stopped asking), one medium-high
  (after a held row change the same insert could be planned again when the rows could not be
  read) and medium ones (the workspace's notice said "try again" beside "not known"; an
  earlier door's "try again" sentence stood beside it). The second found one high defect (a
  connection's open documents were taken off the screen during a close and, when it did not
  close, mounted again and signed in again by themselves; the tree did the same and was
  closed in the round before) and two medium ones on two closes in a row. The third found one
  medium defect in the round's own code (a connection found gone while a second close was
  under way could be opened again, and that close's late answer then dropped the new open
  and forgot its consoles) and low ones. The fourth found no defect of its round and three
  older points that the rounds had not closed, which the next round closed: an SQL tab's
  regular reading that was already on its way when a close was sent could find the console
  gone and leave that close "not known" with nothing asking again; a connection's regular
  check could start again after the page left it, when a close's answer came late; and after
  a hold that does not say whether it passed a read on, the page's fallback words said
  "cannot pass this on", which may not be true of a door of an earlier build. A fifth
  review, of that round, found no defect of its three rules that a person would meet and
  named older points, which the round after it closed: a console whose making was answered
  after its SQL tab was closed (Run pressed on a tab without a console, the tab closed
  before the answer) was not closed by the page and stayed until its time without use was
  over, holding its connection meanwhile; after the page left a connection, a request of a
  screen answered "not open" could still make the page read that connection once, and reads
  that waited for the connection were still sent; a Stop that found the console gone showed
  the program's bare answer; and a regular reading that found the console gone just after
  Run was pressed left that run's own answer shown as a bare error beside the note that the
  console was closed. A sixth review, of that round, found no high or medium defect and
  three low ones, which a last round closed: a regular reading sent before a run and
  answered after that run's answer could overwrite the state of the transaction that the
  run's answer gave; the reading of a close that is not known, sent while a run was under
  way, set that state too; and the first read that waited for a statement could still be
  sent once after the page left, when the statement's tab was closed first. A seventh
  review, of that last round, found no defect in its code and points of wording in comments
  and in one test, which were corrected without a change to what the screens are built to.
  With these rounds the fourth screens review's first and last low
  ones are closed: a reading asked before a later close no longer says "still open" for it,
  and a hold after a close that was passed on is no longer said as "nothing was closed".

### Users and rights

One "who may do what" screen whose parts come from the driver: what kinds of principals
exist, which rights exist at which level, what the current grants are. Changes go through
plan, show, run. The first version stops at what a hosting customer needs for their own
database.

### Pages of an engine's own

For what only one engine has, the driver describes a page from a small set of parts the core
can draw: a list of rows, a set of facts, actions (each one a planned change), a form of
fields. Extensions, sequences, storage engines, events, an integrity check all fit these
parts. The driver supplies the data and the actions; the core supplies the look. A page that
needs a part the core cannot draw is a decision to add that part for everyone, not a custom
screen.

## The conformance suite

One suite that every driver must pass (`internal/engine/conformance`), written against the
contract and run against real engines. A driver's own test gives it a harness: how to sign in
to the test engine, and the fixture written in that engine's own SQL. It checks, among other
things: names with quotes, spaces, upper case and non-Latin letters
survive a round trip; NULL and empty stay different; large numbers keep every digit; a long
value is cut and marked; a sleeping statement stops within its limit; a session's set never
offers more than the declaration; an error for a wrong password carries the sign-in code and
no part of the password.

The suite tells a read the server refused for writing by its mark alone, the detail word
`read_wrote` with the code `statement_rejected`, whatever the engine's own error code. Its
`Exec`, with which a harness builds its fixture, runs a statement refused with that mark once
more, as the person who confirms it would; any other error fails the test. A harness may give
a read that writes (`ReadThatWrites`): the suite then holds the driver to refusing it with
exactly that word, writing nothing, leaving no transaction open, classing the same text
unknown afterwards, and running it as written once it is sent again; a misspelt statement must
not carry the mark.

Each driver also has its own tests for what only it has. Nothing that decides behaviour is
tested against a mocked database.

The real engines come from official distribution packages in test machines of this project's
own. `lab/setup-debian.sh` prepares a Debian 13 machine with PostgreSQL 17 and MariaDB 11.8
from Debian's own packages; `lab/setup-ubuntu.sh` prepares an Ubuntu 24.04 machine with
PostgreSQL 16 and MariaDB 10.11 from Ubuntu's own packages and PostgreSQL 18 from
PostgreSQL's own package repository. `lab/conformance.sh` builds the drivers' tests and the
program's own test through HTTP for Linux and runs them inside a machine; `lab/panelway.sh`
does the same for the tests of the panel way. The suite has passed on PostgreSQL 16, 17 and
18 and on MariaDB 10.11 and 11.8. Which versions are "supported" is not fixed yet; an engine
version counts as supported only once the suite has passed on it. Running the suite on every
change (a CI job with real engines) is *planned*.

### Known limits of the reading stage

- A console result longer than the row limit: a statement that only reads, outside a
  transaction, is stopped on the server at the limit. Any other statement is read to its end
  and the extra rows are dropped, because stopping it would undo what it did; the time limit
  bounds that. Asking the engine for only the first rows of any statement is *planned*.
- MariaDB / MySQL console: after each statement the driver asks the server for the row count,
  the warnings and whether a transaction is open, on the same connection. `ROW_COUNT()` and
  `FOUND_ROWS()` typed by the person afterwards therefore describe the driver's question. The
  driver also sets the session's `max_statement_time` before a statement, replacing a value
  the person set.
- MariaDB / MySQL console: whole numbers and floating-point numbers of a result are written
  back as text by the driver, so a zero-filled column loses its leading zeros there and a
  float may be spelled differently from the engine's own text. Reading a table through the
  grid is not affected.
- What a statement does is told from its words, not by parsing it. Doubt is always classed
  as unknown and asked about. The first independent review of this code (4 December 2026)
  found inputs that lost rows or columns on the real engines without a confirmation; the fix
  round closed them and added three rules to the contract: the engine runs at most one
  statement per text (PostgreSQL through the extended query protocol, MariaDB / MySQL with
  multi-statements off); `Run` reads every statement again under the connection's settings
  of that moment and refuses one whose reading has changed; under a client encoding or
  character set the text is not written in, every statement is unknown. The second
  independent review found two more such inputs (a table made from a query that deletes; a
  nested executed comment on MariaDB that hid a condition). Since its fix round a class that
  does not ask is given only to a statement form that is written down in the driver
  (`classify.go`, with its two tables of forms in `classify_test.go`); every other form is
  unknown and asks. So the check now asks more often than needed: on MariaDB / MySQL a query
  that opens with a parenthesis; a column named like a data-changing word (`delete`, `call`,
  and on MariaDB / MySQL `load`) used without quotes; `EXPLAIN` of a statement that changes
  data. The third independent review (4 December 2026) found one critical and two high
  defects on the lab's engines (under `latin1` a statement classed as a structure change
  emptied a table; `crosstab` ran a query that removed a large object; a `SET STATEMENT`
  wrapper made a `GRANT` create an account without a password). Its fix round is in and is
  described in the items below. The fourth independent review found one critical defect:
  MariaDB reads a decimal or floating-point number written directly before a word as a
  number and a word, and the check did not, so `ALTER TABLE t AUTO_INCREMENT=1e1ENGINE=…`
  changed a table's engine as a structure change (with an engine that keeps no rows the
  rows are gone) and `SELECT …, 1.5INTO OUTFILE …` wrote a file as a read. Its fix round is
  in and is described in the next item and the items on encodings, `Stop` and the server's
  own tables below. The fifth independent review found one more critical defect of the same
  kind: MariaDB reads `\N` outside a string as NULL and the letters after it as a new word,
  and the check did not, so `SELECT \NINTO OUTFILE …` wrote a file as a read. It also found
  that rights given with a wildcard database name, on the catalogue or inside `CREATE
  SCHEMA`, a sequence made with a data directory, a function that loads a library, and
  changes of the server's own tables by renaming or through a view did not ask; and that a
  database's default for how numbers are written changed what the PostgreSQL grid showed.
  Its fix round is in and is described in the items on bytes, rights, the server's own
  objects, definitions and encodings below.
- Every byte outside strings, quoted names and comments is either on a written list of what
  the driver reads exactly as the server does, or makes the statement unknown (`punctuation`
  and the list above it in each driver's `sql.go`, taken from the server's own lexer). Not
  on the lists, so asked about wherever they stand: the backslash, `{` and `}`, control
  bytes, a `$` that is not part of a name or a dollar quote, and on MariaDB / MySQL also
  `?`, `[` and `]`. A test asks the real server how it reads every byte, and every pair of
  punctuation bytes, before a word and between two words (some 5,000 probes an engine) and
  holds the driver to it. Known and left: PostgreSQL reads `?` and `#` as operators, as the
  driver does.
- Every top-level statement kind of the two grammars (PostgreSQL 17: 213 kinds; MariaDB
  11.8: 133) is written down with an example in `kinds_test.go` of its driver, and a test
  fails when a kind is in neither of the driver's two tables of forms. More than a third of
  the kinds are unknown on purpose.
- The sixth independent review (4 December 2026) found no statement that the check reads
  otherwise than the server. It found one high defect elsewhere: the PostgreSQL driver's
  own questions (listing, describing, reading, opening a console) named the catalogue's
  functions and tables without their schema, so whoever set a database's or a role's
  default search path could put a function of their own in front, and it ran with the
  rights of whoever opened that database in the tool. Its fix round is in: the connections
  that ask the driver's own questions start with the search path fixed to `pg_catalog`,
  and every text the driver sends on a console's connection, where the search path is the
  person's, names each function, type and operator with `pg_catalog` (`owntexts.go`). A
  test shadows every name the driver's texts use with a trap (some 1,100 functions,
  operators, tables and types) under each way of setting a default search path, makes one
  pass through everything a session and a console do, and nothing of the traps runs. What
  the grid asks of a column, and what is known and left there, is said further below.
- What the person sets in a console does not change the answers to the driver's own
  questions on that connection (whether a transaction is open, the row count, the
  warnings, the place). MariaDB / MySQL: each question carries its own `LIMIT`, asks its
  values unconverted, and on MariaDB runs without the person's statement time limit; the
  sixth review found `SET sql_select_limit = 0` making an open transaction invisible. A
  test sets some forty settings on MariaDB and twenty on PostgreSQL and asks again.
- The seventh independent review (4 December 2026) found one critical defect and several
  in the statement check; its fix round is in, and a review of that round is owed.
  Critical: the PostgreSQL grid read every value that is not binary through a cast to text,
  and a cast is the type owner's to define. A database user who is not a superuser and owns
  a type (a composite, an enum, a range, an array of one) could make the cast run a function
  of their own; whoever then read a table with such a column in the grid ran that function
  with their own rights, with no filter set. It was run: the function made its owner a
  superuser when the reader was one.
- What the PostgreSQL grid asks of a person's column now (`read.go`). A value's text is
  what the server itself writes for it, the type's output function (through `format`'s
  `%s`), never a cast; it is the text a console's result shows, so `char(n)` keeps its
  blanks, `inet` has no added mask and a boolean is `t` or `f`. Whether a value is NULL is
  asked without looking inside it (a composite whose every field is NULL is not NULL).
  A comparison (equal, not equal, less, greater) is written only where the server itself
  decides it: a column of one of the server's own types, a domain over one of them compared
  as its base type without the domain's length or precision (so the same filter answers the
  same rows on the domain as on a plain column of the base type), an enum through the enum
  functions. A column of any other type that a
  database user or an extension made is compared only by its text (contains, starts with)
  and by whether it is empty; the other comparisons are refused with a message that says
  so, where the sixth review's limit said "compared as its text or refused". Each column
  of a description says which filters it takes and whether it can be sorted, and the answer
  comes from the same functions that write the SQL, so the two cannot drift apart; a filter
  or a sort outside them is refused before any SQL is sent. A test makes a hostile schema as a user who is not a superuser (casts of every
  context in both directions, operators and functions named like the driver's, domains
  with checks, a range, arrays of each) and reads it as a superuser and as a plain user
  through every filter, sort and count: the driver's SQL calls nothing of the owner's
  through a type, a cast or an operator (what the server's planning runs is the next
  point). MariaDB has no counterpart: it has no user types, casts or operators, and
  a stored function named like a built-in is called only when qualified; a test shows it.
- **What still runs as the reader when a PostgreSQL table is read, in this tool as in any
  client.** The rule above is about the driver's own expressions. It does not make reading
  another user's table safe, and nothing a client sends can: to read a table the server
  plans a query on it, and planning evaluates the constant parts of what the table's owner
  attached to it, calling the owner's functions with the reader's rights. The eighth
  independent review (4 December 2026) ran it: an index on an expression that calls the
  owner's function made the owner a superuser when a superuser opened the table with no
  filter. The same holds for the condition of a partial index, the expressions of extended
  statistics and of a partition key, the `CHECK` constraints of a parent's children when
  the read has a filter, and a foreign table's column of a domain with a check; and, as
  written before, for a view's functions and rules, a base type's output function, and
  the functions of a row level security policy when the reader is not a superuser. So a
  superuser who opens a table of a user they do not trust hands that user the server, with
  this tool as with any other. Not built yet: saying so on the screen before a superuser
  first reads a relation whose owner is not one.
- The eighth independent review of the drivers also found what the eighth fix round closed,
  as the next two points say. Known and left from it: a database's owner, who need not be a
  superuser, can make a system schema the default search path of that database, and a
  console opened there is in it without any statement the check could see; taking a very
  short password out of an error text shows where it stood; a MariaDB server that accepts a
  connection and never speaks holds the sign-in until the caller's time limit. Closed since:
  `citext` counts as text only when it is the extension's type, not a type a user named so.
- What asks since the eighth fix round. PostgreSQL: a statement that names a system schema
  in any part of any name, however quoted and wherever the name stands, so also with the
  database in front (`postgres.pg_catalog.pg_auth_members` was written to without a
  question, and a built-in function was renamed) and after `IF NOT EXISTS`; a name followed
  by a parenthesis counts as a call of a function only where a call can stand. `CREATE OR
  REPLACE VIEW` and `CREATE OR REPLACE TRIGGER` ask always: the first drops the view's
  options, among them whose rights it reads with (a role refused the table read it through
  the view after the replace), the second switches a disabled trigger on. Replacing a
  function, a procedure or an aggregate keeps its owner and rights and resets the rest to
  what the statement says, which asks already where it widens; they stay a change of
  structure. MariaDB: `CREATE OR REPLACE` of a view, a procedure, a function, a package or
  a trigger asks always, because it makes the account that runs it the definer and resets
  `SQL SECURITY` (run: an account refused the table read it through each after the
  replace); of an event, a user, a role or a server it asked already, and of a table, a
  sequence, an index or a database it is destructive. The price: a call of a built-in
  function written directly after `ON` in a join asks too.
- Also closed by the eighth fix round. The grid's sort names each column with its table on
  both engines: a column named like one of the grid's own output columns (`case`, `NULL`)
  was sorted by something else, or the read was refused. PostgreSQL's cleartext password
  exchange is accepted only through a local socket or over TLS with the certificate
  verified; elsewhere the request is refused before the password is sent, with a message
  that says what to change. MariaDB / MySQL: the clear-text method is refused everywhere,
  and the two methods that hand the password itself to the server do so only on a protected
  connection (see "A sign-in rests on the person's password" below). The password field of both connection
  forms is required, since a sign-in without one is refused before any connection.
- What asks since the seventh fix round. PostgreSQL: an `ALTER` or `COMMENT` of a function,
  procedure, routine, aggregate, type, domain, collation, conversion, operator or text
  search object, unless its name is qualified with a schema that is not the server's own,
  because an unqualified name finds the server's own first (`ALTER FUNCTION lower(text)
  RENAME` ran unasked); a search path that names a system schema, in every spelling and
  through `set_config` (`pg_temp` is not one, and a routine's own `SET search_path` does not
  ask for that alone); `ALTER TABLE ... INHERIT`, `NO INHERIT`, `ATTACH PARTITION` and
  `DETACH PARTITION`, which change who sees rows (it was run: rows read past row level
  security through the parent); `ALTER TYPE ... RENAME VALUE`; a routine's own `SET` of a
  privileged setting. MariaDB: an `ALTER` that sets `SQL SECURITY`, and setting
  `system_versioning_insert_history`. No list of the server's built-in names is kept,
  since it would be bound to one version; the price is that an unqualified `ALTER` or
  `COMMENT` of a person's own function or type asks too, and so does a search path that
  names `pg_catalog` at its end. Known and left: a console whose current schema is a system
  schema by the role's or the database's default, or after the person confirmed moving
  there, is not asked about again for what follows. Decided and kept: `SET SESSION
  AUTHORIZATION` is a session statement as `SET ROLE` is (a confirmation names the user
  statements run as); MariaDB's `SET timestamp` is one too, since any account may set it.
  All 33 of the seventh review's mutations of the sixth round's rules were caught by a
  test.
- Statements that change who may see or change rows, or whose rights a definition runs
  with, ask, as every `GRANT` does. PostgreSQL: `CREATE` and `ALTER POLICY`; row level
  security, triggers and rules switched on or off; every `OWNER TO`; `CREATE SCHEMA …
  AUTHORIZATION`; `SECURITY DEFINER`; a view's `security_barrier` and `security_invoker`.
  MariaDB: an explicit `DEFINER =` in any `CREATE` or `ALTER`. The check asks more than
  needed here: any `ALTER TABLE` that holds the word `ENABLE`, `DISABLE` or `FORCE` asks.
- A session setting that only a privileged user may change, or that switches off a check
  the server otherwise makes, asks (PostgreSQL: 50 names; MariaDB: 23, with
  `foreign_key_checks`, `unique_checks` and `check_constraint_checks`). A test asks the
  lab's servers which settings are privileged and fails when one is missing from the
  list. `SET` of a name written `U&"…"` asks.
- A console whose connection is lost, by any path, says so: it holds no transaction, and
  every later call answers "connection lost". Asking for the place of a console whose
  server does not answer costs the console its connection after about ten seconds, and
  with it an open transaction, as a statement's time limit does.
- PostgreSQL in a database of encoding `SQL_ASCII`: an error's position counts bytes, as
  the server does there, and `Console.Place` shows a name that is not UTF-8 with a mark
  instead of failing. While the console's `client_encoding` is not UTF8 an error carries
  no position. `Console.Place` also answers "not now" inside a transaction while the
  person's own `statement_timeout` is shorter than the question's bound (the server could
  cut the question and fail the transaction), and when the search path holds more than
  100 names.
- Known and left: a built-in function that reads a file of the server (`pg_read_file`,
  `pg_ls_dir`, `LOAD_FILE` and their relatives) is classed as a read; the server lets only
  a user with that right call it. After the person's own `SET` of `extra_float_digits`,
  `bytea_output`, `DateStyle` or `IntervalStyle` in a console, the console shows what the
  server then writes. On PostgreSQL, asking for the place inside a transaction that has run
  no query yet is that transaction's first query, so a `SET TRANSACTION` typed after it is
  refused by the server; a `BEGIN` in the same script as the statements avoids it.
- Where two tokens touch with nothing between them (a number, a string, a quoted name or a
  variable directly followed by a letter, a digit or a quote; a word directly followed by a
  quote, except the prefixes each engine documents), the server's lexer and the driver's
  could cut the text differently, so such a statement is unknown and asks, on both engines
  (`touch` in each driver's `sql.go`, which lists the pairs). A test asks the real server how
  it reads some 450 touching pairs and holds the driver to it. So `a='x'AND b=1`,
  `date'2024-01-01'` and a name that starts with a digit now ask.
- A statement that writes, changes structure or destroys and names an object of the server's
  own anywhere in its text, a query inside it included, asks (MariaDB / MySQL: `mysql`,
  `performance_schema`, `sys`, `information_schema`, named or as the current database;
  PostgreSQL: `pg_catalog`, `information_schema`, `pg_toast` and unqualified names that
  start with `pg_`, except calls of functions). So renaming a catalogue table, or making a
  view or a table from one, asks; reading one does not. Known and left: an update through a
  view made earlier names only the view.
- Every `GRANT` and every `REVOKE` asks, on both engines: rights are changed rarely and each
  change matters.
- Definitions that reach outside the database or run code now ask. PostgreSQL: `CREATE
  FUNCTION` and `CREATE PROCEDURE` unless the language is named and is `sql` or `plpgsql`
  (or the body is written in SQL itself), `CREATE SCHEMA` with any element after the name,
  a base `TYPE`, `ALTER TYPE … SET (…)`, `CREATE CAST … WITH FUNCTION`, `CREATE DATABASE`
  with any option, operator classes and families, text search parsers and templates.
  MariaDB: `CREATE` and `ALTER SEQUENCE` with the table options that reach outside the data
  directory or name another engine.
- `COMMIT` and `ROLLBACK` with `RELEASE` ask, and so does `SET` of a few variables that
  change what later statements do (MariaDB: the default storage engines, `sql_log_bin`,
  `completion_type`; PostgreSQL: `session_replication_role`, `zero_damaged_pages`,
  `allow_system_table_mods`, `ignore_checksum_failure`, `ignore_system_indexes`, also
  through `set_config`).
- Encodings: every PostgreSQL connection asks for `client_encoding` UTF8 at sign-in and is
  refused if the server answers another, so a database's or a role's default cannot change
  what the grid shows. The settings that decide how PostgreSQL writes a value as text are
  sent the same way (`extra_float_digits` 1, `bytea_output` hex, `DateStyle` ISO,
  `IntervalStyle` postgres); the time zone, the money locale and the search path are left
  as the person or the database set them. Every MariaDB / MySQL connection is asked, before
  it is used, whether it reads and sends text in `utf8mb4`, and is closed with a plain error
  when the server's `init_connect` or its handshake option made it otherwise. In a console,
  while the session's `client_encoding` (PostgreSQL) or
  `character_set_results` (MariaDB / MySQL; anything but `utf8mb4`) is not UTF-8, values are
  shown as bytes with a message saying why. Bytes that are not UTF-8 are shown as binary and
  never as a shortened text. Known and left: rows sent after such a change made inside the
  same statement are shown as text, with a message after them; column names and error texts
  are not marked; the order of day and month in which PostgreSQL reads an ambiguous date
  typed by the person comes from the server's configuration file.
- MariaDB / MySQL: the statement check reads a text only under the client character sets
  `utf8mb4`, `utf8mb3` and `utf8`. Under any other one, `latin1` and `ascii` included, every
  statement is unknown and asks (`withCharset` in `internal/engine/mariadb/sql.go`).
- MariaDB: `SET STATEMENT … FOR` keeps the class of the statement after `FOR` only when it
  sets variables of a short list, which bound time and memory or tune the plan
  (`statementVariables` in `classify.go`); any other variable, `sql_mode` among them, asks.
- PostgreSQL: `EXPLAIN` without `ANALYZE` is recognised only as `EXPLAIN [VERBOSE]` or with
  an option list of plain, documented options (`VERBOSE`, `COSTS`, `SETTINGS`,
  `GENERIC_PLAN`, `BUFFERS`, `SUMMARY`, `MEMORY`, `FORMAT`) and plain values; any other
  option list asks. A cursor over a query that only reads does not ask: `DECLARE … CURSOR
  FOR` such a query, `FETCH`, `MOVE` and `CLOSE`.
- A function the person wrote is not looked into: a SELECT that calls one which changes data
  is classed as a read. The same holds for a function of an extension or plugin the driver
  does not list. Built-in functions known to act (ending sessions, large objects, sequences,
  files, locks, settings, running a query given as text) make a statement something other
  than a read; the lists were checked against the lab's engines and are not complete beyond
  them. A rule or trigger the person defined runs later, with the statement that fires it.
  What keeps such a read from writing is the read-only run of the next point. Known and left:
  a function called by a statement classed as a change (an `INSERT`, an `UPDATE` with a
  condition) is not looked into either, and runs with that statement, which asks only where
  its own class asks.
- A statement classed as a read, and a statement classed as a change of the session that can
  evaluate an expression, runs, when the person has no transaction open, inside a read-only
  transaction of the console's own, ended by `COMMIT` when the statement ended well (so that
  what such a transaction lets through stands as it would without it) and by `ROLLBACK`
  otherwise (`readOnlyRun` in each driver's `console.go`). A write the server refuses there
  changes nothing and is answered `statement_rejected` with the detail word `read_wrote`
  (`internal/engine/wrote.go`). From then on the session's consoles class that text as
  unknown (kept by its SHA-256, at most 1,024 texts a session, the oldest forgotten first;
  a forgotten text is refused once more before it asks), so run again it is asked about in
  the tool's own confirmation window and, once confirmed, runs as written, outside such a
  transaction. Inside a transaction the person opened nothing of this applies. Not wrapped,
  because they evaluate no expression and run no query: on PostgreSQL `SET` in each of its
  forms and `RESET` (their values are constants, names or lists of them), `LISTEN`,
  `UNLISTEN`, `DEALLOCATE`, `DISCARD`, `CLOSE`, `DECLARE` of a cursor without `HOLD` (the
  server refuses it outside a transaction) and `FETCH` and `MOVE` (outside a transaction they
  reach only a held cursor, whose rows were made in the read-only transaction that declared
  it); on MariaDB / MySQL `USE`, `DEALLOCATE PREPARE`, `DROP PREPARE`, `UNLOCK TABLES`, and a
  `SET` that holds no parenthesis and not the word `NEXTVAL`, whose values are then literals,
  variables, operators and built-in functions written without parentheses. `SET STATEMENT …
  FOR` takes the class of the statement after `FOR`; a `SET` of `autocommit` or of a
  transaction's characteristics that holds a parenthesis asks, since it cannot run inside a
  transaction. On MariaDB with `autocommit` off the same holds, and such a read opens no
  transaction of the person's. What a read-only transaction lets through, run on the lab's
  16.15, 17.12 and 18.7 and on MariaDB 10.11.14 and 11.8.9 from inside a function the
  statement calls: a write to a temporary table, an advisory lock (`GET_LOCK` on MariaDB),
  PostgreSQL's `NOTIFY` and `COPY … TO` a file of the server, MariaDB's `SET` of a user
  variable inside a function, a write over another connection (`dblink`), and a read of a
  foreign table whose remote view writes (`postgres_fdw`, MariaDB's FEDERATEDX); what a
  function does outside the database is let through as well (not run). On MariaDB a statement
  that commits implicitly (`CHECK TABLE`) ends the transaction before it runs, and runs as
  without it. Not run: MySQL.
- Every function that runs SQL text given in an argument asks, whether or not it runs that
  text read-only, because a function the text calls can still act. On PostgreSQL these are
  `crosstab` and its numbered forms, `connectby`, every `dblink` function, `xpath_table`,
  `query_to_xml` and its relatives, `cursor_to_xml`, `ts_stat`, `ts_rewrite`, and those of
  pg_cron and pg_background (the acting list in `internal/engine/postgres/sql.go`).
- MariaDB / MySQL: inside a transaction the person opened, a statement classed as a read
  runs as written, so what a function it calls writes to a table that cannot roll back
  (Aria, MyISAM, MEMORY) stays, also when the statement is stopped. Outside one, the
  read-only run above refuses such a write, also to an Aria or a MyISAM table (run on the
  lab's 10.11 and 11.8).
- `PREPARE` and `EXECUTE`: the confirmation shows `EXECUTE s`, not the statement that `s`
  was prepared from.
- PostgreSQL console: `COPY` to or from the client (`STDIN`, `STDOUT`) and statements with
  `$1`-style parameters are refused; the console sends no copy data and no parameter values.
- MariaDB / MySQL console: one extra question to the server before every statement (its
  `sql_mode` and character set), beside the one after it.
- An Activity ID names one run of one statement, and `Stop` reaches only that statement
  (MariaDB: `KILL QUERY ID`; PostgreSQL: a cancel bound to the server process's start and
  the statement's start). Stopping a statement that has ended, or an ID whose connection
  part is another connection's, answers not found; MariaDB looks the pair up before it
  kills. MariaDB's statement numbers start again when the server restarts. On
  PostgreSQL a statement that ends and is followed by the next one of the same connection
  within the microseconds between the check and the cancel can still be cancelled in its
  place. MySQL has no number for a statement: there the ID is the connection's number and
  the second the statement started, and `Stop` ends the connection's statement only when one
  that started within a second of that is running. Two statements of one connection that
  start within the same second cannot be told apart, and a statement that starts between the
  check and the kill can still be ended. Not run: the lab has no MySQL.
- PostgreSQL takes a statement's start again at each of the protocol's Parse, Bind and
  Execute, and plans it at Bind, so an ID made while a statement was planned no longer named
  it once it ran, and `Stop` answered not found for a statement still running. A statement
  of the session's own console now keeps the ID the list first gave it for as long as the
  console runs it, and
  `Stop` holds that console while it cancels, so the cancel reaches the statement asked about
  or an idle connection, which ignores it, never the console's next statement
  (`activity.go`). A statement of another connection keeps the exact rule: listed while it
  was parsed or planned, it is not found by `Stop` once it runs, and the list shows it again
  with its new start.
- Under a sign-in bound to a list of databases (the panel way), the activity list shows, and
  `Stop` stops, only statements in a listed database: on PostgreSQL by the statement's
  database; on MariaDB / MySQL by the connection's default database, a statement with none
  included (`listedOrNone`). A statement outside the list is not shown, and `Stop` answers
  not found for it.
- MariaDB / MySQL stop a statement only with `KILL QUERY` sent on another connection, which
  signs in and counts against the user's limit of connections as any other. Under a budget of
  connections (the panel way) the kill takes a connection only when one is free at once. When
  none is (a budget of one, used by the statement), a statement whose request ended or whose
  console was stopped is not stopped early: its connection is kept, with any transaction on
  it, the kill is sent again each second, and the statement ends at its time limit
  (`max_statement_time`, which the driver sets for every statement on MariaDB) or when a
  connection frees for the kill. It then answers its own error (its time limit), or
  `not_stopped` when it ended well, as what it did stands; a change whose transaction the
  driver then rolls back answers `stopped`, with words that say its statement could not be
  stopped, its transaction was rolled back and nothing was changed (`budget.go`,
  `session.go`, `change.go` of the driver; run on the lab's 11.8). Closing a console or the
  session still ends its connection five seconds after the kill could not be sent.
- Bounds: a row or a message from the server is at most 64 MiB (MariaDB / MySQL: `maxRow` in
  `rowbound.go`; PostgreSQL: the protocol library's limit on a message body, `maxMessage` in
  `bounds.go`). A larger one closes the connection; the error says the row was too large,
  the session opens a new connection for its next piece of work, and a console cannot go
  on. A single text of a listing, a description, the activity list or an error is cut at
  16 KiB and marked (`bounds.go` in each driver); names are not cut, the engine bounds
  them.
- What a listing, a description and the activity list hand out is bounded in the contract
  (`internal/engine/bounds.go`), and the bound is applied on the server: the driver asks for
  one entry more than the bound and for texts a little over theirs, and reads nothing else.
  A listing is one page of at most 5,000 names in the order of the names' bytes; it says
  whether more follow, and the next page is asked for with the last name. An object's
  comment in a listing is cut to 256 bytes; a column's type, default and comment to 1 KiB
  each; a column's choices to 1,000; the activity list to 1,000 statements, the longest
  running first, each text cut to 2 KiB. Every cut has a flag of its own. A relation is
  found by its name whatever page it is on. The engines bound the columns themselves
  (PostgreSQL 1,600, MariaDB 4,096 and InnoDB 1,017). Run on the lab with 5,001 objects in
  one container, on both engines. The labels of all enum columns of one PostgreSQL relation
  are bounded together at 20,000, with the same flag on the columns that lost some; before,
  a table of 1,600 enum columns with 1,000 labels each made a description of about 100 MB
  before the core refused it. PostgreSQL itself keeps only `track_activity_query_size` bytes of a running
  statement (1,024 by default), so the 2 KiB cut does not show there.
- What a column can be filtered and sorted by. PostgreSQL: a comparison is offered where
  the server's catalogue has the operator for the column's type (or for its array element,
  range, or the one type it converts to by itself); text search and the empty checks
  always; a composite and a `citext` column are not sorted. Of 369 built-in types tried as
  columns, every comparison the driver offers was taken by the server; many the server
  would take are not offered, which is the safe side. MariaDB takes every comparison and
  sort on every column (a value that does not fit gives a warning, not an error), except
  text search on a `VECTOR` column, which the server refuses.
- A session's methods may be called from several goroutines at once, and `Close` may be
  called while others run: they end with the connection-lost code, and so does every call
  after it. PostgreSQL makes the pool of a database outside the session's lock, one pool
  for each database however many callers ask at once; before, a slow first connection to
  one database held up every other call. Shown with a stand-in that stalls a sign-in. Not
  run: the race detector (the lab builds without cgo).
- PostgreSQL's console makes a round trip to the server before each statement. Inside a
  transaction it was an empty query, which is a statement: it armed the person's own
  `statement_timeout`, and with a limit of a millisecond the timer could fire after it and
  fail the person's next statement before it ran (seen once on the lab as a test that
  failed by chance). It is now a lone protocol `Sync`, which starts no statement. Outside a
  transaction the round trip sets the engine's time limit, which is a statement too: under
  a session-level limit of a millisecond it failed once in 3,000 runs on the lab, by its own
  timer. It now has a `Sync` before and after it and is tried once more when the server
  cancels it; 12,000 runs then passed.
- When a cancel lands while the console's `Sync` is being taken, the server answers with
  one error and one ReadyForQuery, not two. The console waited for the second for ever (a
  test binary hung for two hours on it). After any error answer it now sends a marker (a
  `Close` of a statement name of its own) with a `Sync` and reads up to the answer that
  follows the marker, under a time limit of 10 seconds; if that fails the connection is
  given up. `lab/conformance.sh` gives each test binary a time limit, so a wait of this
  kind ends with the stacks.
- An object's structure is read in parts (`internal/engine/structure.go`): the groups of a
  container with their counts (`Kinds`), the sections one object has with their counts
  (`Outline`; no count where counting is not cheap, as MariaDB's referencing keys), what
  is known of the object as a whole (`Facts`: owner, row estimate, sizes, comment, and the
  engine's own facts under the driver's prefix with the driver's texts), and one page of
  one section (`Section`). A section is a feature the driver declares with its columns;
  the shared sections (indexes, foreign keys, the foreign keys of other tables that point
  at this one, checks) have column keys, words and kinds fixed in the contract, checked
  when the driver registers; a driver adds columns under its prefix. What an engine lacks
  is absent from the outline and refused when asked (MySQL: checks). A page holds at most
  500 rows and 8 MiB, a cell's text 2 KiB, a list of names 32 names, each cut flagged; the
  next page is asked for with the last row's key, which the driver writes and the core
  never reads. The core counts every row against the answer's budget and ends the page
  earlier with the same flag.
- The tree builds a container's groups from the `Kinds` answer for that place, also where
  the listing holds no object: both drivers answer every kind they have at a place, 0
  included, for a place that holds nothing yet. So a database or schema with nothing in it
  shows its groups with 0 as a filled one does, and what can be made there is offered on
  its group: a new table by a button on the tables' group that is seen at all times, not
  only inside the row's menu (`web/src/lib/explorer.ts`, `listChildren`;
  `web/src/lib/design.ts`, `rowButtonAct`). While that answer is asked for the place says
  that it loads; without one (the connection does not offer the structure reads, the
  answer failed, or it names no kind) it says that nothing is here. The page invents no
  group. Up to `v0.1.0-beta.3` an empty place said only "Nothing here.", and its first
  table could be made in the SQL console only.
- A kind the `Kinds` answer counts and the loaded pages of the listing hold nothing of is
  listed on its own, group by group (functions and procedures, whose names an engine keeps
  apart from the tables'; a kind on a later page of a long listing). Such a listing of a
  single group exists only while it is needed. The counts and the listing are two answers
  and may disagree for a moment after a change (a table dropped, its listing answered
  before the new counts), which starts one for a group that is not listed apart. It is
  dropped once both answers are loaded and agree that the group holds nothing, or once
  the whole listing is loaded and holds the kind (`staleGroupLists`); a request for it
  still on its way is then not taken. A group that held objects and holds none any more
  is so shown as every group with nothing in it, and no refresh asks for its list again.
  While the listing still has a further page, a group's own listing stays: it holds every
  object of the kind, the loaded pages may hold only some.
- A described column also says its identity, its generation expression (cut and flagged),
  whether it is stored, its collation and character set, and the keys it takes part in (at
  most eight, flagged). Sequences, functions and procedures are shared kinds; PostgreSQL
  lists a function by its name with its argument types, which is unique in its schema. A
  partition is not in its schema's list of tables or in the group's count; it opens by its
  name, and a test says so.
- Every structure read, and `Describe`, has a lock limit and a statement limit on the
  server (PostgreSQL: a read-only transaction with `lock_timeout` 2 s and
  `statement_timeout` 15 s; MariaDB: `SET STATEMENT lock_wait_timeout = 1,
  max_statement_time = 15 FOR`; MySQL: an execution-time hint, never run). Waiting behind
  another session's lock answers the code `locked`, 409 on the wire, where `Describe`
  before waited until its request ended. Run on the lab: under ACCESS EXCLUSIVE on
  PostgreSQL, `pg_get_expr` and `pg_get_indexdef` wait and answer `locked` after two
  seconds, `pg_get_constraintdef` does not wait, and the facts give the sizes as unknown
  with the note `locked`. MariaDB's `information_schema` does not fail under another
  session's exclusive metadata lock: it answers without the table, or with empty values,
  and a warning 1205; the driver reads the warnings after each structure read and answers
  `locked`. Its `COLUMNS` and `STATISTICS` tables wait twice the limit, so the limit there
  is one second. Counting the groups does not read the warning: a locked table is still
  counted. When the other session's lock ends within the count's second wait, the server
  fails the count with the error 1205 of its first wait although the lock is free by then
  (run on the lab's 10.11.14 and 11.8.9, the end chosen by the test); the count is then
  asked once more, so that a tree does not lose its counts for a lock that has just ended.
  A read and a count of rows have the lock limit too: PostgreSQL's wait two
  seconds behind another session's ACCESS EXCLUSIVE lock, MariaDB's listings, reads and
  counts one second, and each answers `locked`; before, they waited until their own time
  limit. MariaDB's estimate of a table's rows (`TABLES.TABLE_ROWS`, `estimate` in its
  `read.go`) is read as a structure read is, so it too waits at most the lock limit and
  answers `locked`, not the server's own `lock_wait_timeout` (a day unless the server is set
  otherwise).
- PostgreSQL's structure reads use `pg_catalog` only, under the pool's pinned search path,
  find an object by joining on its names (never by a cast to `regclass`), and never call
  `pg_get_partition_constraintdef`, which ran an owner's function when the design was
  tried. The suite reads a hostile set of objects (defaults, checks, index expressions and
  the like that call a recording function) through every structure call and finds nothing
  recorded, then shows that the recorder does fire when called. The same set is read by a
  superuser on a private server the test starts, with nothing recorded; there every
  relation that has a caution (next point) is also read and counted without its token, and
  each is refused.
- A caution for a privileged reader. A relation's description carries a caution when
  reading its rows may run another account's code with the reader's rights: the owners to
  name (at most 32, flagged when cut), a reason that is a text the driver ships, and a
  token. A read or a count of that relation is refused with the code `caution` (409 on the
  wire, the caution inside the error) until the request carries the present token in
  `acknowledged`. The driver computes the caution again inside the read and compares; the
  token changes when what the read reaches changes, so an old acknowledgement does not
  pass. The tool stores no acknowledgement: every request carries it, and the core names
  no engine. A count that only reads the engine's estimate runs nothing and is not held.
  The conformance suite checks each case a driver's harness gives: no token, another
  token, the right one, and after a change the old one refused.
- PostgreSQL gives the caution only to a superuser (asked on every read): an account that
  is not one runs nothing it could not run itself. What a read reaches is computed from
  the catalogues in one query: through each view's rule the relations it reads, every
  child and partition, to a depth of 8 and at most 10,000 relations; of each its indexes,
  constraints, extended statistics, rules, defaults and generated columns, and policies;
  the types these name and the types inside them (a domain's base, an array's element, a
  composite's attributes, a range's subtype), each domain's constraints; the functions
  and operators all of these call, each aggregate's support functions and each range
  type's functions; and the result and argument types of the functions the relation
  names (a superuser's function that returns another account's domain ran that account's
  CHECK). The query runs without JIT, which cost about 125 ms for a millisecond of work. Named are the owners who are not superusers of a relation, of a
  function, and of a domain or composite type. A SECURITY DEFINER function's owner is
  named too: what counts is who can change what the read runs, and on the lab its owner
  made it INVOKER, without waiting, between the check and the read, after which the read
  ran it with the superuser's rights. Each way was first shown to run the account's code
  with a superuser's rights and no caution (a cast to a domain, also inside a composite or
  an array; an aggregate over the account's transition or final function; a range type's
  `subtype_diff`, which the planner calls), then closed; the tests record a run with a
  session-level advisory lock, which a rollback does not release and a read-only
  transaction may take. Past its bounds or its time limit the reach fails closed: the
  caution applies with a reason that says so.
- For a superuser the relation is locked ACCESS SHARE (a table, a partitioned table, a
  view; the server refuses that lock on a materialized view and a foreign table) before
  the caution is computed again. That holds off what needs ACCESS EXCLUSIVE until the
  read ends (a change of owner, a new policy, a view replaced). It does not hold off a new
  index, a new child, or a change to a function, a domain, a composite type or an
  aggregate; each of those needs an owner who is already named or a superuser. Known and
  left: a function called from inside another function's body is not followed (PL/pgSQL
  records no dependency), so a superuser's own function that calls another account's
  gives no caution; the signatures of functions found only through a domain's
  constraints are not followed. Only 17.12 was run.
- PostgreSQL's reads and counts of rows run in a READ ONLY transaction that is rolled
  back: a grid read changes nothing, and a view whose function writes is refused in the
  server's own words (the console still runs it). READ ONLY is not what protects a
  superuser: on the lab a superuser's code inside one took an advisory lock that outlasted
  it and wrote a file with `COPY ... TO`. The caution is.
- MariaDB gives the caution for a view with SQL SECURITY INVOKER whose definer is not the
  account that reads: its functions run with the reader's rights. Known and left: the
  person's own DEFINER view over another account's INVOKER view gets none; nothing holds
  the view between the check and the read.
- MariaDB's reads and counts of rows run their statement inside `START TRANSACTION READ
  ONLY`, ended by a rollback: a view whose stored function writes is refused in the
  server's own words (error 1792), also for a MyISAM or an Aria table; before, a grid read
  of such a view wrote and committed a row for each time the function ran. A connection
  whose rollback fails is closed instead of going back to the pool. As on PostgreSQL this
  is not what protects the reader (`GET_LOCK` still works inside it). MySQL was never run.
- A page of PostgreSQL's routines is bounded by the bytes of its names as well (4 MiB): a
  routine's listed name can reach 26,163 bytes with 100 arguments of the longest type
  names.
- The reading routes (list, kinds, outline, facts, section, describe, read, count) take
  `"open_only": true` and then answer `not_open` instead of signing in when the
  connection is not open, so that a screen that refreshes by itself never signs in; an
  unknown connection is still `not_found`.
- The refusal of an edit that does not send a stored secret again says whether the field
  can be cleared (a required one cannot), and a stored secret that is too long names its
  field.
- MariaDB's refusal to send the password in clear text now carries the tool's own message
  and the TLS code, where it carried the library's advice to change a setting the person
  cannot reach.
- PostgreSQL from version 18 reports the search path to the client, at the start of a
  session and at each change, converted to the client's encoding, UTF-8 on every console. On
  the lab's 18.7 a search path the server could not send so made it report an error without
  end: the backend could only be killed, and the cluster went through a crash recovery. So on
  a server that names version 18 or later, or a version that cannot be read (`place.go`): a
  console is not opened in a schema whose name is not valid UTF-8 (`errPlaceNotUTF8`); and
  before a console's connection is made, every default stored for its session (for the user
  in the database, for the user, for the database) is read as bytes on a connection of the
  sign-in's own database, whose search path is pinned, converted to UTF-8 as the server would
  convert it where the database's encoding is neither UTF8 nor SQL_ASCII, and checked
  (`defaultsQuery`). One the server could not hand over (its conversion error, or bytes that
  are not UTF-8), or more than 1,000 of them, refuses the console with words that say which
  setting to reset (`errDefaultNotUTF8`). Before 18 nothing is read. Known and left: the
  person's own statements in a console that set such a search path are not limited; a default
  stored between the read and the connection is applied unseen (only the database's owner,
  the user or a superuser can store one). A name or a value with no UTF-8 form in a database
  of another encoding (WIN1252's 0x81, stored unchecked) makes the place, or a read of the
  cell that holds it, fail with the server's own error (22P05) instead of answering.
- Every connection of the PostgreSQL driver sends `client_connection_check_interval` of one
  second at start-up, on a server of version 14 or later, which has the setting; the first
  connection, made before the version is known, sets it with `SET` (`watchClient`,
  `clientCheckInterval` in `driver.go`). A stop and `statement_timeout` arrive as an error a
  function can catch, and when the server has not answered a stop within five seconds the
  tool gives the connection up; without the check the backend then runs on, with its locks
  and its transaction, until it next touches the socket. With it the backend ends within a
  second of the socket's close (run on the lab's 16, 17 and 18). One second, because the
  tool's limits are counted in seconds; it costs one poll of the socket a second while a
  statement runs. The person may change it in a console, as any setting of their session.
  What it cannot see: a peer gone without closing the connection, seen only through TCP
  keepalives, which the driver does not change.
- PostgreSQL: the run of a structure change reads the table again under its lock, and a plan
  made under a caution that no longer holds (the code of another account it named is gone, or
  the user is no longer a superuser) answers `structure_changed` and is planned again, not
  run. Under a budget of connections, the wait for a connection of a database's pool is
  bounded by the budget's wait and a new connection's 15 seconds and then answers
  `connection_busy`; a wait that its own request ended (stopped, or out of time) answers as
  that end. The MariaDB / MySQL driver bounds its wait for a pooled connection the same way.
- Never run: MySQL itself; MariaDB's Mroonga plugin (its functions ask by their prefix) and
  its CONNECT engine (tables with its options ask).

## The two ways of running

The contract is the same in both. What differs is where the secrets come from and who runs
client programs:

- **On its own:** the person signs in to the tool; stored connection passwords are encrypted
  with a key the person holds, decrypted into a `Secret` in memory for the sign-in. For an
  export or an import the program runs the engine's client programs of its own computer.
  Installed as the service the release ships, it cannot: that unit lets nothing but the
  program itself be executed (`release/systemd/celikdbmanager.service`, `NoExecPaths=/`), so
  an export is refused and an import fails there with `client_blocked`, and the screen says
  so; export and import work when a person starts the program directly. Opening the unit
  for the engines' client programs is *planned*: it is a change of the sandbox, which needs
  its own review and proof in the lab.
- **Inside CelikPanel (the panel way):** the panel registers each person's sign-in with the
  program, the connection's password included, which the program holds in memory for the
  sign-in's life and stores nowhere; the panel's door stands in front of the person's page.
  The runner there is *planned* as the panel's agent; until it is written, the panel way
  offers no export and no import.

A driver is not told which way it runs in. The panel way opens every session with options
(`engine.OpenOptions`: a budget of connections, the refusal of a privileged database user, a
bound of one row, a list of databases), which every driver must honour, and the stand-alone
way with none.

### What the stand-alone core does, and its known limits

Written after the first and second independent reviews of the core (4 December 2026) and
their fix rounds. The second review found that the data directory's protection and the size
limits were not closed (a directory reached through a junction stayed open; column names and
messages were not counted); the second fix round rebuilt both, as described below. A third
independent review of that round found no critical or high defect and three medium ones
(another account could answer at the `localhost` name; a cookie set from another port could
keep the person out; connections were not bounded); its fix round is described below. A
fourth independent review found one high defect (the request log was unbounded: a flood of
requests wrote about 190 MB a second) and two medium ones (a cap on sign-in cookies let a
page on another port keep the person out; on Windows the data directory was checked and used
by its path); the fourth fix round is described below. A fifth independent review found no
critical or high defect; what it found limits availability (cookies left by a page on
another port got every request refused; four idle connections kept anybody from signing in;
a client that never read its answers held a connection for ever; with the request log on, an
output that blocked stopped the program; a close that hangs could keep the next sign-in
waiting). The third review of the screens found that the confirmation window could name
another database than the one the SQL ran in. The fifth fix round is described below, and a
review of that round is owed.

- First run: the program makes a one-time setup code, writes it to `setup-code.txt` in the
  data directory and prints it only where the system itself says that the output is a
  console or a terminal (`internal/app/terminal*.go`); the file is removed when the password
  is set. Known and left: a terminal whose output something else records (a container's
  log, a session recorder) still receives the code.
- When the code is asked (the owner's decision of 5 December 2026: only when the program
  can be reached from another computer). Listening on a loopback address is not a boundary,
  so the rule does not rest on it. A setup without the code is taken only from a request
  that is plainly local (`internal/core/httpapi/setup.go`): the program listens on loopback
  only; the request came in on a loopback address at the program's port from a loopback
  peer; its Host names `localhost`, `127.0.0.1` or `[::1]` with the port written out; it
  carries no header that a proxy or a tunnel adds; and the peer's end of the connection
  belongs to the account the program runs as (`internal/app/account*.go`: on Windows the
  connection table's process and its token's user, on Linux the socket's user in
  `/proc/net/tcp` and `tcp6`; on other systems the program cannot tell, and the code is
  always asked). The account is what carries the rule: a reverse proxy in its plainest
  configuration writes the program's own address into Host and adds no header, so nothing
  a request carries tells it from the person's browser; it runs under an account of its
  own and is asked for the code. Whoever runs as the program's account can read the code's
  file already, so the rule gives that account nothing new, and another account of the
  same machine can no longer set the password first. Under an administrator's or the
  system's own account (root; on Windows the system and service accounts and an elevated
  token) the code is always asked, because a server's forwarders and tunnels run there. A
  code that is sent is always checked, also on a local request. The state answer says for
  this request whether a code is needed (`setup_code_required`); a caller that is not
  plainly local is always told it is. A page of another site cannot use the path: its
  requests are refused earlier by the origin, host and content-type checks. Run on Windows
  and, in the lab machine, on Linux as root and as an ordinary user. Known and left: a
  forwarder that runs under the program's own ordinary account and adds no header (a plain
  port forward of that account's remote shell) looks plainly local; any program the person
  runs under their own account can set the password first, as it could read the code
  before. If someone else did set the password first, the first screen asks to sign in
  instead of asking for a password; the way back is to stop the program, remove the store
  file from the data directory (at first run nothing is lost with it) and start again.
- Request log: off unless the program is started with `-log-requests`, which is for finding
  a problem. It writes to standard error the method, path, status and duration of each
  request and nothing else of it; a path is cut at 200 bytes and a method at 16, at most 20
  lines are written in a second, and one line counts the rest. A request never waits for the
  log: lines go through a bounded queue to one writer, and a line that does not fit is
  counted too. The server's own messages are written nowhere.
- The program holds its port on both loopback addresses, 127.0.0.1 and ::1 (on 127.0.0.1
  alone only where the machine has no IPv6 loopback), and refuses to start when either is
  taken; the name `localhost` is accepted only when both are held, and the address it
  prints is always the literal one. With `-listen` and one literal address it holds exactly
  that one. At most 128 connections are open at a time; while another account holds them
  all, the person's browser cannot connect. Every write of an answer has ten seconds, in
  pieces of 64 KiB, so a client that does not read its answers loses its connection. Under
  such a flood with full request heads the program's memory was measured at about 300 MB.
- The seventh independent review of the core (4 December 2026) found no way to run a
  statement without its confirmation, with another one's, or at another place than the
  answer named. It found two missing limits: nothing bounded the number of saved
  connections or the length of a connection's values, so a signed-in client could grow the
  store and the list answer without end (40 MB was made in five seconds); and answers were
  bounded one by one but not together, so a hundred signed-in clients reading wide pages
  slowly held 3.4 GB. A changing request without an `Origin` header was accepted when it
  carried no `Sec-Fetch-Site` either. The seventh fix round closed them, as the next three
  points say; a review of that round is owed.
- The store of saved connections is bounded: at most 200 saved connections, 1024 bytes for
  a name or a value, 4096 bytes for a password, 64 KiB for one record and 16 MiB for the
  file. A value that is too long is refused with the name of its field, a full store is
  said as such, and a store file over the bound is not read.
- At most eight answers whose size the data decide are prepared at a time, for the whole
  program: the saved connections, a list, a description, a page of rows, the activity list
  and a console's run. A ninth is told to try again in a second. Stop is never refused. An
  answer must be written within two minutes in all, beside the ten seconds for each piece.
  So answers hold at most 8 × 16 MiB = 128 MiB while they are written, and at most
  8 × 72 MiB = 576 MiB at the instant they are encoded (counted from the code, not
  measured). Known and left: a console's run counts for as long as it runs, so eight long
  runs at once make lists and pages of rows answer "try again" until one of them ends.
- Every changing request must carry an `Origin` header, and it must be the program's own
  address; a request without one is refused. A browser sends it with every such request.
- The eighth independent review of the core (4 December 2026) found no critical or high
  defect: no statement run without its confirmation or at another place than shown, no
  secret out, nobody let in. The eighth fix round closed what it found, as the next points
  say. The one it left open is closed by the contract's bounds (see the drivers' limits
  above): a list, a description and the activity list were cut to the answer's bound only
  after the driver had handed over everything (eight listings of 4,096 objects with long
  comments held 797 MiB). A listing is now at most about 14 MB and the activity list about
  13 MB before the core counts them. Measured for the
  bounded answers: while eight answers of 16 MiB are being written, 127.5 MiB is live, and
  the program's memory as the system sees it stood between 265 and 724 MiB; made at the
  same instant, 612 to 836 MiB.
- A confirmation is spent by the run it is sent with. Once a console takes a run that
  carries one, that confirmation confirms nothing more, whatever became of the run: stopped
  while its place was asked, the place no longer the one shown, the script refused, the
  engine failing. The person is asked again. A request refused before the console takes it
  (the program busy with eight answers, the console busy with another run, a malformed
  request) leaves the confirmation usable. Before, a confirmation given for a run that was
  then stopped while its place was asked confirmed the same script once more.
- One saved connection holds at most 64 values and secrets, and what a store counts against
  its 16 MiB includes the memory its connections take, so the connections of a store that
  opens hold at most about 12 MiB. A store file written by hand with a million values in
  one connection is not opened and is left as it is. An edit that would keep a stored
  password longer than today's bound says so and asks for it to be typed again.
- One saved connection can be asked for by itself, and that answer is not counted among the
  eight, so a page can check a connection while the program is busy. An answer that says a
  value is too long carries the bound as a number, and a full store says which bound was
  met, the number of connections or their size together.
- Cookies are shared by every port of a host name. A page on another port, while it is open
  in the person's browser, can overwrite the sign-in cookie or crowd it out of the browser's
  store, which signs the person out, as often as that page likes, and lets nobody in; it
  receives the cookie's value, which is of no use without the page key that the browser
  keeps for the program's own origin. Every sign-in cookie a request carries is tried, with
  no cap of the program's own, and each costs one decoding and one hash. The request head
  may be 1 MiB, above the most cookie bytes a browser sends to one host (180 cookies of 4096
  bytes in Chromium and Firefox; Safari publishes no figure), so cookies left by another
  port cannot get every request refused.
- The data directory is closed to other accounts: mode 0700 on Unix; on Windows an access
  list of its own for the account the program runs as and SYSTEM, checked at every start. Its
  path is resolved once to the real directory (junctions and links followed) and only that
  path is used. A drive or file-system root is refused, and so is an existing directory that
  belongs to another account or holds anything but the program's own files; such a directory
  is left untouched. On Windows the default directory is the local application data folder,
  not the roaming one. One program at a time holds a data directory. On Unix a directory
  with an ancestor that another account can change is refused, and the directory is checked
  and its mode set through one open handle at start; after that the program reaches it by
  path again (the lock file, the store, its own files), which is safe because the rule for
  the directories above leaves no part of that path to another account. On Windows the
  directory is
  opened once, without delete sharing; through that handle it is checked (the directory
  itself, not a reparse point, its final path equal to the resolved path, its owner) and
  closed to other accounts, and the handle is held until the program stops, so neither the
  directory nor a directory above it can be renamed or removed meanwhile. Missing
  directories above a new data directory are made one at a time, each closed from its first
  moment, after the deepest existing one has been checked (on Unix with the rule for the
  directories above applied before anything is made); a refused start removes what it made.
  Not handled: a file handle another account opened before the directory was closed stays
  open. On Windows the directories above the data directory are protected only while the
  program runs: while it is stopped, an account that may change a directory above it can
  move the data directory away and put it back later (an older store returns, or setup
  opens again); it cannot read it, and a directory it makes in its place is refused. Known and left: on Windows, a directory that the running account itself, or an
  administrator, puts in the data directory's place before the handle is opened is the one
  used.
- A stored secret is sealed together with its record (connection, field, driver and every
  value), so a record changed outside the program does not open, and an edit that changes
  the driver or a value needs the secret again. The store's format is 2: the list of
  connections is sealed as a whole as well (which connections there are, in which order, and
  every field of each, its name and version included), so a connection renamed, given another
  version, value or secret, removed, added, put back or moved outside the program keeps the
  whole store from opening (`store_changed`, said only to the right password), and the file
  is left as it is (`internal/core/standalone/store.go`). A store of format 1, written only by
  versions from before the first release, is refused when it is opened and not taken over.
  Known and left: a store file put back whole from an older copy opens; a password change
  makes a new data key, so a copy from before it opens only with the password of its time.
- The administrator password can be changed through the API (`POST /api/v1/password`, the
  present password and the new one; a wrong present one is answered 403, so that the
  sign-in goes on): a new data key, every secret sealed again under it, and the store written
  in one atomic replace, so that after a crash the file opens with the old password or the
  new one. No screen offers it.
- Limits: 8 consoles on a connection and 24 in a sign-in; 16 open connections and 2
  connection tests under way in a sign-in; 500 statements in a script; 16 MiB for the answer
  of one run and of one page of a table, counted with column names, messages and statement
  texts; listings and the list of running statements are cut at the same size and say so.
  Without a sign-in a request body is at most 4 KiB, a password at most 1024 bytes, and at
  most 4 setup or sign-in requests are at work at once; a request takes its place among
  them only once its body is in, so a connection that sends nothing holds no place.
- What a confirmation is for: the answer that asks for a confirmation names the connection
  as its work was opened (not as the store reads now), each statement's number and the
  total, and where the statements would run now and as whom, as the server said when it
  was asked (`Console.Place`): the place, the order in which names are looked up, the user.
  Where the console was opened is given beside it and never as the place. When the server
  cannot be asked, the answer says that the place is not known and why, in one of two
  words (`not_now`, `error`). An edit or removal of a connection closes its open work and
  its consoles, a console is reached only by its own random name, and a confirmation is
  signed for one console, one run, one script and the place it showed. Before a confirmed
  script runs the place is read again, and anything but the same answer is asked about
  again and nothing runs. The sixth review of the core found the window naming the place a
  console was opened in, after `USE` or `SET search_path` had moved it. Known and left: a
  statement earlier in the same script can still move the session before the ones that
  ask; the answer lists those statements, in a group of their own. What other sessions do
  on the server between the reading and the run (a database dropped, a role taken away)
  no reading can see.
- Ending a sign-in (sign-out, the idle end, a new sign-in) stops its values and wipes its
  key at once; its open work is closed in the background, so a close that hangs keeps no
  later sign-in and no idle sweep waiting (a sign-out itself waits for the close, at most 15
  seconds). A table read, a listing, a connection test or any other call to an engine under
  way when its sign-in ends or its connection is closed is stopped, and its answer is an
  error, not rows. A console script cut the same way still answers with what had run and
  says it was stopped, so that the person sees what ran.
- A saved connection carries a version: an edit made from an older version is refused, so two
  windows cannot overwrite each other's change unseen.
- Sign-in attempts, and the present password of a password change alike: after five wrong
  passwords in a row an attempt is taken at most once a gap, which grows with the wrong
  passwords in a row (3, 6, 12, 24 and 48 seconds, and a minute from the tenth on); an
  attempt inside the gap is refused at once, without the key derivation, and told how long to
  wait. A right password clears the count. So at most one guess a minute is checked, 1,440 a
  day, each a key derivation of 64 MiB, and another account's wrong password costs the person
  at most a minute after it. The limit is shared by everybody who reaches the port: an
  account that sends a wrong password at least once a minute, timed to the end of each gap,
  takes every turn for as long as it does so. The answer of a sign-in says how many wrong
  passwords were checked since the last right one and when the last was. The password has at
  least 12 characters and at least 5 different ones; there is no list of common passwords.
- Whoever can write to the data directory can put back an older copy of the store (a deleted
  connection returns) or remove the key from it (setup opens again, with a new setup code).
  The directory's protection is what stands against that.
- Go cannot wipe a string: the administrator password and opened connection passwords stay
  in memory until the garbage collector frees them. The program's own copy of the data key
  is wiped at sign-out and at the idle end; the copies the cipher library makes while it
  seals and opens are not.
- The core calls one engine session from several requests at once, and the drivers allow it;
  the contract does not say so yet. The race detector has never been run (it needs a C
  compiler, which the development machine lacks).
- macOS and the BSDs: the program is built for them and has never been run there.
- Exports and imports: the program runs the client programs of its own computer
  (`transfer.LocalRunner`, given in `internal/app/app.go`), and the jobs' files live in the
  data directory, whose transfer files left by a stopped program are removed at its next
  start (`internal/app/datadir.go`, `removeTransferFiles`). See "Export, import, backup,
  restore". Known and left, as the code's comments name them:
  - The runner tells that a program took every byte of its input from its pipe, not that it
    ran them; that a client that ends with status 0 ran what it took, and hands its input to
    no child that outlives it, is what the answer rests on (`internal/core/transfer/runner.go`,
    `Runner.Run`).
  - MariaDB under TLS verified: the client is held to the one certificate the session's own
    verification accepted, so a server that presents another one when the client connects (a
    renewed one, another server behind the same name) cannot be exported or imported, and the
    failure is said only in the client's words in the job's log; nothing falls back to another
    check (`internal/engine/mariadb/clientpin.go`).
  - PostgreSQL older than 14: `pg_terminate_backend` has no wait there, so a stop is
    confirmed once the server took the signal, not once the session ended
    (`internal/engine/postgres/transfer.go`, `StopImport`).
  - MariaDB runs a file statement by statement, with no transaction around it: what ran
    before a failure or a stop stays; a file changed or cut while it is fed is not held back,
    and an input that ends early runs its last statement cut short; the job then never says
    done (`internal/engine/mariadb/transfer.go`, `Import`).
  - MariaDB accounts by sign-in method: over TCP the client programs sign in only with
    `mysql_native_password`; `ed25519`, `parsec`, `caching_sha2_password`, `sha256_password`
    and the methods of PAM and GSSAPI work over the socket only, and over TCP the export or
    import fails with the client's words in the job's log, until each method is proven with
    the client programs (`internal/engine/mariadb/transfer.go`).
  - Other systems: on Windows the files of a command are private files in the data directory,
    not files in memory, and the unread input is told by `PeekNamedPipe` (seen in the
    package's tests on Windows 11); on every system but Linux a stop or the time limit kills
    the program itself, not a group of its own (`proc_other.go`); on a system other than Linux
    and Windows the runner cannot tell whether the input was taken whole, so an import there
    is never done (`feed_other.go`).
- A release is built from one tagged commit, exported and checked byte for byte, then signed
  and verified with the tools in `release` (`build.sh`, `export.sh`, `cmd/release-tool`,
  `cmd/release-verify`); the service units of both ways are in `release/systemd`.
  `release/RELEASE.md` is the authority for the procedure, the files of a release and the
  units. The first release is `v0.1.0-beta.1`; the second is `v0.1.0-beta.2`
  (`docs/RELEASE-NOTES-v0.1.0-beta.2.md`); the third is `v0.1.0-beta.3`
  (`docs/RELEASE-NOTES-v0.1.0-beta.3.md`); the fourth is `v0.1.0-beta.4`
  (`docs/RELEASE-NOTES-v0.1.0-beta.4.md`).

### What the panel way does, and its known limits

The program started with `-panel` has none of the stand-alone way's routes: no program
password, no setup, no saved connections. The panel registers each person's sign-in over a
control socket (`internal/core/control`), and the panel's door, in front of the program,
passes the requests of the person's page to the program's HTTP socket, each with the
sign-in's binding in a header of its own (`internal/core/httpapi/panelway.go`). Both are Unix
sockets, and the program lets in only the panel's account, by the account the system tells
for each connection.

- Every session of a sign-in is opened with the options of `internal/engine/budget.go`: a
  budget of connections to the database server (1 unless the registration asks 2, the most);
  work that finds them all in use waits at most 10 seconds and is then answered
  `connection_busy` (409, its words saying what holds them; a console's open transaction is
  never ended to make room); the refusal of a privileged database user (`privileged_user`,
  422); a bound of 16 MiB on one row; and the databases the registration lists, the only ones
  the session may reach (`internal/engine/listed.go`). A registration signs in to its
  database, within 10 seconds, before it is answered.
- PostgreSQL counts as privileged (`budget.go` of the driver), for the role itself or through
  any role it is a member of, whatever the membership's options: superuser, `CREATEROLE`,
  `CREATEDB`, `BYPASSRLS`, `REPLICATION`; membership in a role the server predefines
  (`pg_read_server_files`, `pg_write_server_files`, `pg_execute_server_program`, and every
  other but `pg_database_owner`); from version 15, a right on a setting in
  `pg_parameter_acl` (`ALTER SYSTEM` on any, `SET` on one only a superuser may set
  otherwise); and `EXECUTE`, granted since the cluster was made, on a function of
  `pg_catalog` that only a superuser may call as the server was made (those that reach the
  server's files, signal other backends, control backups and recovery and the like; the list
  is the server's own, read from `pg_init_privs`). The roles and the rights on settings are
  shared by the cluster and asked once, in the sign-in's database. The rights on functions
  are each database's own, so they are asked in every database the session connects to, when
  that database's pool is first made and before anything else runs there
  (`privilegedThere`); a console takes its database's pool before it connects. Known and
  left: no function outside `pg_catalog` is counted, so `EXECUTE` granted on an extension's
  function that only a superuser may call as installed (as `dblink_connect_u`) passes, and so
  does code a privileged account defined with `SECURITY DEFINER` inside a listed database that
  the user may call; a grant made in a database after its pool was made is seen by the next
  sign-in.
- MariaDB / MySQL counts as privileged (`grants.go`): a global right other than `USAGE`, or
  any right held `WITH GRANT OPTION` globally; a right on one of the server's own databases
  (`mysql`, `performance_schema`, `sys`; a database pattern that matches one counts), or one
  of them listed to the account by any right; the grants of other accounts shown to it; a
  line of `SHOW GRANTS` it cannot read; a role; a proxy grant. The grants are read on every
  new connection, from the tables of privileges of `INFORMATION_SCHEMA` and from `SHOW
  GRANTS`, which alone shows the grants to `PUBLIC`, a proxy grant and a grant on a routine;
  an account with more than 1,000 rows of them is refused.
- The list of databases on PostgreSQL: a connection belongs to one database, so the driver
  holds the list whole by never opening a connection outside it, and the sign-in's own
  database must be listed. What reaches another database through the server (`dblink`,
  `postgres_fdw`, where an administrator installed them) only the server's grants bound.
- The list of databases on MariaDB / MySQL: a connection reaches the whole server, and a
  console's statement is never parsed for the databases it names, so the list holds in two
  ways. The driver holds what it writes itself: it lists only listed databases, and refuses a
  place, a plan or a console in another before anything is sent. And every new connection
  reads the account's grants and is refused with `database_not_listed`, with one word of the
  way, when a right reaches outside the list: `global`, `role`, `proxy`, `other` (the grants
  of other accounts are shown to it), `unread`, or `schema`, `table`, `column`, `routine` for
  a grant at that level that does not name one listed database byte for byte (a database
  pattern with a wildcard that is not escaped never does). Behind the grants, every database
  the server lists to the account (`information_schema.SCHEMATA`, `information_schema`
  aside) must be listed, else `shown_database`: a right given to the anonymous account, the
  empty user name, at a matching host reaches every named account there, and no table of
  rights and no line of `SHOW GRANTS` shows it to them, while the server lists the database
  to each. Under a list a
  console asks the server again which databases it lists to the account after every
  statement that is not classed a read, and after a read the server refused for writing
  (`listedStill` in `console.go`), because a right on a pattern, or on a database that does
  not exist yet, lets a console make a database outside the list. One outside the list ends
  the console, its connection closed with any transaction it held, with
  `database_not_listed` and `shown_database`, and every later connection of the sign-in is
  refused by the check behind the grants. Known and left: the statement that made the
  database has run, and a compound statement or a procedure (both asked about before they
  run) may make one and write into it before the check; the grants are read when a
  connection is made, so a grant added while a console is open lets that console's reads
  reach what it grants until its next statement that is not a read, or until it closes.
- The control API (JSON over HTTP on the control socket; `POST` only, one strict object of at
  most 2 MiB, nothing logged) registers, ends and touches sign-ins. A registration whose
  sign-in the driver refuses for a right outside the listed databases is answered
  `422 database_not_listed`, with the way's word in `rights`; `privileged_user` is answered 422
  with each way in `rights` as well; no answer carries the database server's text. A right
  found outside the list later, by a new connection of a live sign-in, answers the page's
  request `403 database_not_listed`. Every end (of one binding, of a panel session, of all)
  remembers the hash of each binding it names or ends for 300 seconds, at most 4,096 at once:
  when full, the entries past their time go first, none within its time is dropped, and an
  end that finds no room says it is not remembered. An end of a binding no sign-in holds, a
  second end among them, answers that it ended none, and is remembered all the same, its time
  started again. A registration with a remembered binding is refused (`409 ended`) when it
  arrives, and again at the moment it would become live.
- The units shipped in `release/systemd` (`celikdbmanager-panel.service` and its two socket
  units) start ONE instance of the program, under an account of its own with no writable
  folder, reaching only this machine's own addresses, with limits sized for one customer
  (256 MiB of memory, no swap, 64 tasks); every sign-in registered with it shares its process,
  its account, its limits and its memory. A service with several customers runs one instance
  per customer, from copies of the three units. The program's own bounds in this way
  (`internal/app/panelway_limits.go`): two answers whose size the data decide at a time (the
  panel may lower it to one), a third waiting at most 30 seconds before it is refused; 32
  connections to the HTTP socket, each with a head of at most 64 KiB; at most four threads
  running Go code; and the collector's soft limit at three quarters of the unit's memory.
- The page in the panel way (`web/src/boot.ts`, `lib/windowKey.ts`, `lib/way.ts`): the door
  opens a window by sending the browser to the page's address with a one-time start code in
  the fragment. Before any other module runs, the page takes the code and removes the
  fragment from the address and from the tab's history entry; a code that arrives later in a
  live page is removed and never traded. The page trades the code at the door (`POST
  /.celikpanel/start`, the code in a header) for the window's key; after any answer but a
  passing one (below) the page drops the code. The page holds the code and the key in memory
  only, never in storage, an address, a log or an error. The key is sent only as a header,
  only to the page's own origin and only under `/api/v1/` and `/.celikpanel/`. When the page
  goes away it ends the window at the door by a beacon that carries the key. A page the browser restores from
  its back/forward cache does not go on: if it still holds the key (the browser refused the
  beacon) it ends the window first, then drops the key and goes to the door's page. Known and
  left: what the browser recorded of the address before any script ran (its own history) is
  not removed; the code is spent by then.
- One rule for answers (`lib/door.ts`): only an answer the door marked as its own is the
  door's. Of those, a 429, or a 503 that carries `Retry-After`, is passing (a hold): the page
  says so in place and keeps the window (what it says is the next point); every other marked
  error status means the window is over, and the page leaves for the door's page. An
  unmarked answer is the program's, whatever its code, and never ends the window by itself
  (`app/App.tsx`). The program's own 401 is said in place, with its fix, by what asked, and
  the door's state is read once (a marked refusal there is followed). An answer that the
  program no longer holds the window's sign-in or its connection takes the workspace and its
  data off the screen and says the problem with its fix and the way back; then the door's
  state is read once in the same way.
- A hold does not say that the request was not passed on (`lib/door.ts`, `doorSent`;
  `lib/api.ts`, `unknownOutcome` and `asideWords`). The door answers a hold also when its
  connection to the program broke after it wrote the request, and when the program answered
  and the door refused the answer. Every hold of the door therefore carries the header
  `X-CelikPanel-Door-Sent`: exactly `0`, the request was certainly not written to the
  program; exactly `1`, it was written or may have been. No other answer carries it, and a
  door of an earlier build sends none. The page reads one of three things: no (exactly `0`),
  yes (exactly `1`), unsaid (no header, or any other value). After no, the hold is said as a
  hold always was: in place, with the door's own sentence where it gives one, and the same
  thing may be asked again. After yes or unsaid, a request that changes something (a run of a
  change, of a table's change or of a console, a close, a file sent, a stop, a removal: what
  `lib/routes.ts` says a request without an answer may have done) has an outcome that is not
  known, exactly as one that was sent and got no answer: it is never said as failed, as done
  or with "try again", and its window never offers the same plan again. A held read or plan
  changes nothing and stays an ordinary hold, whatever the header says. The page's own words
  say that the outcome is not known; the door's sentence stands beside them only after yes,
  and is not shown at all after unsaid, since a door that does not say whether it passed the
  request on wrote its sentence without knowing either. Under a request whose outcome is no
  question (a read, a plan, a change that was not sent) the door's sentence stands in place
  after no and after unsaid; after yes the page's own words stand alone, and say that the
  panel could not bring the answer back: the door's sentence then speaks of a request that
  may have been done, and "cannot pass this on" is not true of one it passed on. After
  unsaid, where the door gives no sentence in the page's language, the page's own title is
  the general one (the panel cannot pass requests on right now), since a door of an earlier
  build may have passed the request on; only after no do the page's words say that the
  panel cannot pass this one on. After a run of a row change whose
  outcome is not known (held so, or sent without an answer, in both ways), the grid makes no
  plan until a read of the rows has succeeded: it keeps saying that it is not known whether
  the change ran, offers reading again, and says why a plan asked meanwhile is not made
  (`screens/GridEditing.tsx`). The table designer does the same for a table that exists
  (`screens/Designer.tsx`): the program's check of the parts as read stops a second change of
  what exists, but not an addition the engine names itself. A new table is not held so; the
  program refuses to make a table that exists. Known and left: nothing else is held back
  after such a hold (the page never sends a request again by itself, and after the hold the
  person decides, as after a request without an answer); a rename, a drop or an emptying
  asked from the tree is not held back after a run of unknown outcome; the making of a
  console that is held so is said as any failure is, and that console may stay on the
  program until its connection closes or the sign-in ends; an open that is held so is said as
  one that may or may not have been done and still offers "Try again", as after an open
  without an answer (opening again is the way to find out); the question about a
  connection's close asks for its kinds, so a driver that could not list them would never be
  said open (every driver lists them); a failed open whose answer lands during a close shows
  its buttons while the close is under way; after a close whose outcome is not
  known the tree and the documents stay usable, and a read the person asks for then signs in
  again; that a covered document cannot be used during a close rests on its being hidden and
  is held by no test; and the workspace's effect that asks about a held close when the
  notice goes is held by no test of its own, the regular reading stands behind it.
- The door's clock is the only clock in the panel way (`lib/doorClock.ts`): the time left
  comes from the door's answers, never from the program's state, and the program's presence
  route is never called. The page reports activity to the door only after the person's
  input, at most once a minute (at once while the warning shows), one at a time and never
  more than five in a minute. Two minutes before the door's end the page asks the door's state
  again and shows the warning. At zero, with no request of the screens under way, it asks
  once more and, with no time given back, ends the window itself; 30 seconds past its own
  zero it ends the window whatever is still under way. The window's life is counted too, and
  input never keeps a window open past it.
- The page's own bounds (`lib/api.ts`): a request body is measured in UTF-8 bytes and not
  sent over 1 MiB; at most six requests of the screens are under way at once, the others
  waiting their turn in order; the page's own reads (the first request, the door's clock, the
  end before the way back) are stopped after 15 seconds and count as no answer; no redirect
  is followed; nothing goes to session storage.
- Where a console opens (`lib/consolePlace.ts`): the drivers answer marks the form field whose
  value names the database a connection signs in to (`"database": true`, from
  `engine.Field.Database`; absent on every other field). A form without such a field, or with
  the field and neither a value nor a default, signs in to no database. A console opened with
  no place, on a connection that signs in to none, in a sign-in held to a list of databases,
  opens in the list's first database (the panel puts the opened one first); otherwise it opens
  with no place, and its "Opened in" line names the connection's database or says that there
  is none. The confirmation window claims a move only where the page can see one: a console
  opened with no place on a connection that signs in to a database is named as such, never as
  moved. The page never asks which engine it is.
- The language at the start (`app/App.tsx`): the sign-in's language is known from the
  program's state answer; the door's start answer carries none. Until then the page speaks
  the browser's language (or a choice stored on that origin). From the task that reads the
  answer, the page's language attribute and the screen change together.
- A connection busy with the page's own statement (`lib/statementWait.ts`): a read refused
  with `connection_busy` naming a console, while a statement of this page's console runs on
  that connection, is not shown where it was asked. It waits on the page, later reads of that
  connection wait without being sent, and the workspace says once that the connection is busy
  with the statement in that console, with the way to it. When no statement of the page runs
  any more, the waiting reads go, the first alone; refused again, they all show that refusal
  as what it is. Only reads wait; nothing is sent by a timer. When the page leaves, what
  still waits is given up. Known and left: with one
  connection, an open console holds it until it is closed, so what waited is answered only
  once the console is closed within the program's wait; otherwise each place says that an
  open console holds the connection, which is true.
- The notice that the panel cannot pass requests on (`lib/door.ts`, `heldAfter`, `heldForm`):
  the workspace's notice goes with the first answer the door passes on for a request sent
  after the hold; each place's own notice goes with that place's next success. Until a hold
  leaves an outcome not known, the notice shows the door's sentence (after a hold that said
  yes the page's own words: the panel cannot pass requests on right now; the same words
  after a hold that did not say, where the door gives no sentence in the page's language;
  only after no "cannot pass this on") and "Try again". A hold of a request that may change
  something, which said anything but no, leaves its outcome not known while a place of the
  page says so, and the notice stays in a second form until it goes, also when later holds
  are of reads or say no: the page's own words (the panel cannot pass requests on right now;
  nothing is sent again by itself), the button "Ask the panel again", which reads the door's
  state and sends nothing of the screens, and the door's sentence beside them only when the
  latest hold was of such a request and said yes. The door's sentence is shown, here as
  everywhere, only when the door gives it in the page's language. A held read or plan never
  turns the notice. The start's own hold and a hold of a read of the door's state pass
  nothing on to the program and count as no.
- A page whose requests get no answer at all (`lib/reach.ts`, both ways): when a request is
  refused or dropped at the network level, the page cannot tell whether the program ended,
  the network broke or the door closed its port, and says only that. It shows one notice
  for the page, not an error in every place. Reads the screens show by themselves wait on
  the page and are sent once, each the same read once, when an answer comes again; nothing
  else is sent meanwhile and nothing is held to be sent later: a change, a plan, a console's
  run, an open or a close asked then fails in place as not sent, with "nothing was done".
  A close of an SQL tab or of a connection that the person asks for is sent first, and the tab
  or the connection goes only when the close is known done or the thing is known gone: the
  close answered with success; a console answered 404; a connection answered 409 `not_open` or
  404; or 401, which ends the page (`lib/consoleSession.ts` and `lib/openConn.ts`, `askClose`).
  Not sent, it stays as it was and the page says that nothing was closed. Sent without an
  answer, or held by the panel's door after it passed the close on or without saying that it
  did not (the point "A hold does not say that the request was not passed on" above), it
  stays, the page says that the close may or may not have reached the program, and the
  program is asked when answers come again, when the panel passes requests on again and at
  the regular reading (a console's state
  every 20 seconds; for a connection, every 10 seconds while the page is shown, a read that
  answers only on an open connection and never signs in): gone, the tab or the connection goes
  without a second close; read with success, the page says that the program has it open; any
  other answer decides nothing and it is asked again. A request of an SQL tab that was already
  on its way when the close was sent (its regular reading, a run, a Stop) and finds the
  console gone
  while that close is not known and none is under way settles it the same way: the tab goes,
  and nothing says that it was closed elsewhere (`lib/consoleSession.ts`, `closeGone`); a
  console found gone in any other way keeps nothing of a close that was not known. Any other
  answer of the close itself (the
  panel's door holding it with the word that it did not pass it on, too many requests, a
  failure of the program) closed nothing: nothing goes, and the page says that the close was
  refused, with the answer. A close asked again while an earlier close's outcome is not known
  is sent; answered, it settles both; not sent or refused, it settles nothing, and the page
  keeps saying that the earlier close is not known and keeps asking the program, at the
  regular reading in every phase of the connection until it is settled; never after the page
  left the connection (sign-out, the sign-in ended): from then on the connection asks nothing
  of its own (no regular check, no check before a request, no reading after an answer that
  it is not open, no question about a close), its state changes no more whatever answer
  comes late, the reads that waited for a statement of the page are given up, also one
  let go a moment before the page left, and a check that was on its way does not let the
  request go that waited for it (`lib/statementWait.ts`, `dispose`; `lib/openConn.ts`,
  `check`). While a close the
  person asked for is under way nothing is asked, and an answer to a question that comes
  then decides nothing, gone as little as open: that close's own answer decides, or the next
  question after it (a connection found gone meanwhile could be opened again, and the close's
  late answer would then be taken for the new open). One answer is taken meanwhile: a run of
  the SQL tab that was on its way and is answered that the console is gone. The console is
  gone then, nothing can be run on the tab while its close is under way, and the tab goes
  when that close's answer comes, whatever it says. A regular reading is not sent while a
  run is under way, and its answer decides nothing when a run began since it was sent,
  ended or not: the run's own answer does, and the next reading; so a reading answered late
  cannot overwrite what a run said of the open transaction. The reading of a close that is
  not known is sent during a run too: gone, the tab goes; read, the page says that the
  program has the console open, and takes the state of the transaction from it only when no
  run was under way when it was sent. A Stop that finds the
  console gone shows nothing of its own; the run's answer says what happened. A console
  whose making is answered after its tab went, after the page left, or after its run was
  given up with its connection, is closed at once, best-effort and once (not sent or held,
  it stays until its time without use is over), and never becomes the tab's console; a tab
  that ended sets nothing by an answer that comes late (`lib/consoleSession.ts`, `ensure`,
  `end`). A question asked before a later close
  was sent that finds the thing open decides nothing either, since that close may have closed
  it; one that finds it gone, answered when no close is under way, settles it. For a
  connection the page says "the program says the connection is open" and no more. The
  question about a connection's close answered `connection_busy` counts as open: the program
  decides "not open" before it asks the driver for a database connection, so only an open
  connection can be busy (`lib/openConn.ts`, `busyWhileOpen`, with the program's lines).
  The program signs in to the database on the first request that needs it, so a request
  sent for a connection the page shows closed would open it again on the program, with
  nothing on the page holding it and nothing to close it. The rule that prevents it
  (`lib/guard.ts`, its head; `lib/openConn.ts`, `closeSettled` and `sendable`): a request of
  an open connection's screens that could sign in (every request checked first, but a read
  that says `open_only`) is sent only if, at the moment it would be sent, the connection is
  open on this page and nothing has closed or opened it since the request entered. Known
  not open by then, it is given up without a word in place, and its place goes with the
  connection. While a close the person asked for is under way, or its outcome is not known,
  it is not sent and says so in place (the page's own `close_unknown`); a close of unknown
  outcome from before the request is first asked about, once, by a question that never
  waits. A read that waited for a statement of the page is held to the same rule when it is
  let go. The check of the stored connection before such a request is shared only among
  requests of one round of opens and closes. While any close of a connection is under way
  (the person's, or the page's own best-effort close) Open is not offered anywhere (the
  list of saved connections, the start page, the tree, the places that offer to open again;
  `offersOpen`) and the page sends none: the close's answer would otherwise say "closed" over
  an open the program holds. That a close is under way is one fact for both kinds of close,
  and while it is, nothing but that close's own answer writes the connection's state: what
  a check found meanwhile (edited or deleted elsewhere) is kept, said when the close did
  not close, and dropped when it did. The list of saved connections and the panel's start page say a
  connection's state in the tree's words (`stateWords`): closing while a close is under way,
  not known after an open of unknown outcome. A console made for a tab whose close waited
  for that making is closed with the tab; a console whose making is not known is remembered
  as one the connection may hold, and forgotten only when the connection's close is known
  done. Known and left: the run of an import job is sent with the page's plain client and
  signs in whatever the page shows; a request, or the making of a console, that was already
  on the wire when the close was sent and is served after it opens the connection again on
  the program, unseen by the page, until the sign-in ends or the time without use is over; a
  tab closed while its console's making is not known goes without a word in place; a
  console's run is counted among the requests that could sign in, though the program
  answers it on its console alone; an open that begins while a waiting request's question
  is on its way gives that request up; an open still under way when the person's close is
  sent answers into that close (no screen offers a close while a connection opens); an
  answer `not_open` that comes during the person's close is not kept, so after a close
  that did not close the page shows the connection open until the next regular check or
  request finds it closed; after an open with an edited record whose first reading failed,
  the offer to try again goes by the driver of the record shown, while the open sends the
  edited one; a connection the page already left would still send an open if one were
  asked (none is). The fourth and the fifth independent read of the page's rule (18 and 19
  December 2026) found the last four; the fifth found nothing more serious. The cure for
  all of these is in the program, not the
  page: only the open route signs in, and every other request answers `not_open` on a
  connection that is not open. That is a change of the program's interface for a later
  round. While a connection's close is under
  way its open documents stay as they were, covered by the close's progress, and a close that
  did not close shows them again without reading them (`lib/openConn.ts`, the closing phase
  keeps the phase it came from; `app/Shell.tsx`); the tree keeps what it listed and lists
  nothing again by itself (`screens/Explorer.tsx`). Read as new, they would sign in again and
  open again on the program a connection whose close had gone through; what the page reads by
  itself reads only what is open. Only a close known done takes the documents away.
  A connection's consoles
  are let go without a close of their own only when the connection's close is known done. While
  a console's close is under way no run is sent on it. The closes the page makes by itself when
  the sign-in ends or the window leaves stay best-effort and are never said. A read a window
  waits on with its buttons disabled (the stop window of the running statements, the
  description before a table is dropped or emptied) is sent at once: it waits neither for the
  page's next answer nor behind the page's own running statement (`lib/statementWait.ts`), and
  behind a console that holds the connection it is answered `connection_busy`, as the program
  answers it.
  A request that was sent and got no answer is never said as failed or as done: a run "may
  or may not have run", and its window never offers to run the same plan again. The page
  asks by itself whether anything answers, one question at a time, after 2,
  4, 8, 16 and 32 seconds and then once a minute, with a request that extends no sign-in:
  the program's state in the stand-alone way, the door's state (the "never use" route) in
  the panel way, never the door's activity call; a marked refusal of that answer is
  followed. The notice goes with the first answer to a request sent after the miss. The
  sign-in still ends by its own clocks, and the stand-alone cover after two missed state
  readings stays as it was. Known and left: the status line keeps its last sentence while
  reads wait; a list that refreshes by itself adds a waiting caller for each refresh during
  a long outage (one request is sent for all of them); reads that wait have no upper bound
  of their own and go when an answer comes, when their place closes or when the sign-in
  ends; the notice of a held connection names only the first console that holds it.
- No export and no import: the panel way runs its transfers with no options whatever it is
  given (`transferOptions` in `internal/core/httpapi/transfer.go`), so no connection offers
  them, every transfer route answers `not_supported` before anything of a request is read,
  and no client program is started; a client program would sign in beside the budget. Proven
  by `TestThePanelWayOffersNoTransferWhateverItIsGiven` (`transfer_panel_test.go`).
- The lab's stand-in door (`lab/door`) lets the browser tests run the screens against the
  real program; it is never part of the product's build. Its head comment says what it does
  not prove: it speaks plain HTTP/1.1 on loopback, where a browser keeps at most six
  connections to one host, so the door's own bound of a window's requests in flight is never
  reached; and it has none of the panel's checks at the start of a window, its limits per
  address, its proxy's deadline or its list of host names. Every hold it writes carries
  `X-CelikPanel-Door-Sent` as the panel's door does (`0` for its own holds, `1` once it got a
  connection to the program for the request, and for an answer of the program it refused),
  and a hook of its own holds the next request of a path after passing it on, without passing
  it on, or as a door of an earlier build that sends no such header.

## Libraries

Chosen when the drivers are written, stated here so the choice is visible: for PostgreSQL the
`pgx` library and for SQLite the pure-Go `modernc.org/sqlite`, both already used and proven in
CelikPanel; for MariaDB / MySQL the `go-sql-driver/mysql` library. All three build without a
C compiler, so the tool stays one program that is built the same way for every system. The
web screens are written in React and TypeScript, built into the program, the same stack as
CelikPanel, so that its proven screen parts can be taken over with a source note.

## Decisions taken from CelikPanel's experience (4 December 2026)

CelikPanel's release notes alpha.141 and alpha.153 to alpha.156, its draft for alpha.158 and
the designs of its present database tools were read on 4 December 2026 (a helper extracted
them with citations; samples of the citations were checked against the files). What this
project takes from them. Each item is *decided, not built* unless it says otherwise.

- **A sign-in rests on the person's password, never on a name.** On a stock Debian or Ubuntu
  server PostgreSQL's access file gives local socket connections the `peer` rule: the system
  account named X signs in as the database user X and the typed password is not looked at.
  MariaDB's `unix_socket` plugin does the same for the accounts that carry it. A driver
  therefore refuses a sign-in that the server lets through without checking a password, and
  says why. The tool never runs as `root`, `postgres` or `mysql`, and the name of the system
  account it runs under must not be the name of a database user. *The refusal is built (the
  contract's code `no_password_check`, stated on `Driver.Open`; the conformance suite holds
  every driver to it); the rule on the system account's name comes with packaging.* It
  holds for every connection a driver makes, the first and every later one (another
  database's pool, a console, the connections behind the activity list and Stop), because
  the server's rule can differ by database and can change while a session is open. A
  sign-in without a password is refused before any connection is made. There is no option
  to turn it off.
  - PostgreSQL: the client library is told to accept only the exchanges that ask for the
    password (`password`, `md5`, `scram-sha-256`); when the server says "signed in" without
    one, or asks for something else, the connection is ended before anything runs on it.
    `pam`, `ldap` and `radius` ask for the password in the same way as `password` and are
    let through. Proven on PostgreSQL 17 on private servers: `trust` on the socket and on
    127.0.0.1, `peer`, `scram-sha-256`, `md5`, `password`, a second database under another
    rule, a rule changed while a session was open; the server's log shows no statement on a
    refused connection. Not run on a server: `ident`, `cert`, `gss`, `sspi`, `pam`, `ldap`,
    `radius`.
  - MariaDB: the packets of a sign-in do not tell (the `unix_socket` plugin needs nothing
    from the client), so each new connection first asks the server how it was signed in,
    with one read-only `SELECT @@external_user, CURRENT_USER(), @@sql_mode,
    @@character_set_results`, and is closed when a plugin took the user from outside the
    server, when the account is the anonymous one, or when the server runs without its
    accounts (`skip-grant-tables`) (`passwordChecked` in `nopassword.go`). A connection
    through the Unix socket is then always asked how its account is identified (`SHOW
    CREATE USER CURRENT_USER`, `identifiedByPasswords`), whatever version the server names:
    `@@external_user` tells after `unix_socket` only from MariaDB 11.6, and the version is a
    setting the server's administrator may change. The connection passes only when the
    answer names one or more methods and each is a password's (`mysql_native_password`,
    `ed25519`, `parsec`, `caching_sha2_password`, `sha256_password`), so an account
    identified by `unix_socket OR` a password is refused on the socket on every version, also
    where the password signed it in. The answer is read as the server writes it under the
    connection's `sql_mode` (names in backticks, and in double quotes under `ANSI_QUOTES`;
    backslash escapes in strings unless `NO_BACKSLASH_ESCAPES`); a mode whose writing is not
    known, a backslash in a string under `NO_BACKSLASH_ESCAPES`, results in any character set
    but `utf8mb4`, an answer that cannot be read, or a refusal closes the connection. A
    connection over TCP is asked nothing more: `unix_socket` signs in only over the socket.
    Proven on private servers of MariaDB 11.8 and 10.11: `unix_socket`, both orders of
    `unix_socket OR` a password, an account without a password, the anonymous account,
    `skip-grant-tables`, an account changed while a session was open. Known and left: the
    first question, and the server's own `init_connect`, run before the refusal. MySQL itself
    has never been run; its `auth_socket` on the socket is refused by the second question,
    whatever `external_user` says.
  - MariaDB / MySQL, the password handed over: the password itself goes to the server only on
    a protected connection, the Unix socket or TLS with the certificate verified, as on
    PostgreSQL (`signin.go`). The driver puts its own forms of the two methods that would
    hand it over in the library's place: `sha256_password` (in clear over TLS, otherwise
    under an RSA key the server names) and the full sign-in of `caching_sha2_password` (in
    clear on a secure connection). On any other connection the sign-in is refused before the
    password leaves (`tls_failed`): the key, or the TLS, may be a stand-in's. Through the
    socket `sha256_password` sends it under the key the local server sends. What proves the
    password without handing it over is untouched: `mysql_native_password`, `ed25519`,
    `parsec`, and the scramble and fast path of `caching_sha2_password`; the clear-text
    method is refused everywhere. Not run: the lab has no MySQL, whose cost here (an account
    of `caching_sha2_password` signs in over unverified TLS only while the server holds its
    verifier in its cache) `signin.go` states.
- **What the lab's socket run proves, and what it does not.** `lab/setup-debian.sh` and
  `lab/setup-ubuntu.sh` add a line to PostgreSQL's access file that asks the two test users
  for their password on the socket. The suite's run "through the socket" is proof under that line only. On a stock
  server the same connection is refused or, for a matching account name, let in without the
  password, which the item above closes.
- **Being signed in to the tool is extended only by what the person does.** CelikPanel
  counted every changing request of a tool's page as use, the page sent such requests by
  itself, and an open window kept a sign-in alive past its idle setting (closed in its
  alpha.155). Here no request extends the idle time by being made. The tool's own page
  reports the person's own pointer, key and touch events, at most once a minute, and only
  that report extends it. A forgotten report signs a person out early; it can never keep a
  window alive. *Built (the presence route of `internal/core/httpapi`, and the page's
  reporter, `web/src/lib/presence.ts`). In the panel way the door's clock takes its place:
  see "What the panel way does".*
- **A cookie is not enough by itself.** Cookies are shared by every port of one host name, so
  another program on the same host name receives the tool's cookie. Beside the cookie, every
  request carries a second value that only the tool's own page holds (kept in the page's own
  storage, which is separated by port). Every cookie under the tool's name that a request
  carries is tried, and the request is signed in only when one of them and the second value
  name the same sign-in. *Built (`standalone.Credentials`, the `X-CDM-Key` header).*
- **Listening on a loopback address is not a boundary.** Every account on the machine reaches
  it. Every request needs the tool's own sign-in (or, inside CelikPanel, a live registration
  that the request's binding names), and nothing is served before it except the sign-in
  itself.
- **Restore and import** (for stage 4). The file is somebody else's text even when the tool
  wrote it. Proven in CelikPanel: it runs with the database owner's rights, never an
  administrator's; for MariaDB through the engine's own client in its sandbox mode, without
  option files, refusing a client that has no sandbox mode; for PostgreSQL without the
  engine's command-line client at all, statement by statement over the protocol in one
  transaction, refusing its meta-commands and the statements that steer the transaction;
  a role that is the engine's superuser is refused, read from what the server reports at
  sign-in. Its tests for this are the acceptance cases when the stage is built. *Built for
  the stand-alone way, as "Export, import, backup, restore" says, and for PostgreSQL
  otherwise than here: through `psql` in its restricted mode, in one transaction the tool
  opens and commits, after the driver's own inspection of the file. For MariaDB the one
  option file the client reads is the tool's own. Nothing of CelikPanel's tests was taken
  into this repository; the stage's tests are its own.*
- **The ticket for the CelikPanel mode.** *Built*, as "What the panel way does" says: the
  panel registers the sign-in, the password with it, over the control socket in a request
  body; the browser's window starts with a one-time start code in the address's fragment,
  which the page removes before anything else runs and trades once at the door for the
  window's key; the key travels only in a request header (and in the body of the end beacon).

## Order of work

1. This contract, agreed. *(this document)*
2. The core with the PostgreSQL and MariaDB / MySQL drivers, reading only: tree, grid, SQL.
3. Editing and structure.
4. Export, import, restore. *(export and import of an SQL file written, in the stand-alone
   way; backup and restore planned)*
5. Rights.
6. SQLite.
7. Packaging and update.

The CelikPanel side is separate work in CelikPanel's repository.

## Open points

- Engine versions. The owner decided on 3 December 2026 that one version of each engine is
  enough for now, on Debian or Ubuntu with the system's own packages; other versions and
  other Linux systems come later. On 6 December 2026 he approved a second lab machine
  (Ubuntu 24.04) for the versions CelikPanel's first beta meets as well: PostgreSQL 16 and 18,
  MariaDB 10.11. The suite has passed on PostgreSQL 16, 17 and 18 and MariaDB 10.11 and 11.8.
  Until other versions are proven, the product's pages name only the versions the suite has
  passed on.
- MySQL. Neither lab machine carries it, so the driver's MySQL branches are untested.
  Proving them needs a lab machine that carries MySQL.
- MySQL's own client programs have never been run, and a MySQL server is offered neither
  export nor import ("export and import are offered for MariaDB only").
- The client programs of export and import. The suite and the lab tests of the stage passed
  on 13 December 2026 with `psql` and `pg_dump` 17.12 on the first lab machine, with 16.16 and
  with 18.7 against the second machine's PostgreSQL 16, with 18.7 against its PostgreSQL 18,
  and with MariaDB's programs of 11.8.9 and 10.11.14. What a comment in the code names as
  seen in the lab was seen with 17.12, 11.8.9 or 10.11.14 unless it says otherwise. No other
  version of a client program, no client program on Windows and no way of running one inside
  CelikPanel has been run.
- Whether MariaDB and MySQL stay one driver or become two. They start as one that reports
  which product it found; if the conformance suite shows the differences are large, they
  split, which the model allows without a change to the core.
