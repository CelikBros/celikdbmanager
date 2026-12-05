# The driver model: one core, one driver per engine, stated features

Written 3 December 2026. This is the first job of the project: the contract between the
core and the engine drivers, written down so that it can be agreed before any driver exists.

**State.** The part of the contract that reading needs (connect, browse, read a table, run
SQL, stop it, list activity) is written as Go in `internal/engine` and its own rules are
tested there. The conformance suite for that stage is written
(`internal/engine/conformance`), and the PostgreSQL driver (`internal/engine/postgres`)
passes it on a real PostgreSQL 17.12 from Debian 13's own package, over the network with TLS
and through the socket (the socket run under an access rule the lab adds: see "Decisions
taken from CelikPanel's experience"). The MariaDB / MySQL driver (`internal/engine/mariadb`) passes it the
same two ways on a real MariaDB 11.8.9 from the same system. It has never been run against
MySQL: every branch written for MySQL is untested. The feature-by-engine table generated from
the two drivers is `docs/FEATURES.md`. The core for running on its own is written: the
stand-alone sign-in and encrypted store (`internal/core/standalone`), the person's open work
(`internal/core/work`) and the JSON API (`internal/core/httpapi`), started by
`cmd/celikdbmanager`. Its test through HTTP passes on the same two real engines. The first
web screens are written (`web`) and built into the program. The statement check, the core
and the screens have each been reviewed independently more than once; what the reviews
found, what was closed and what is still open is written in the sections on known limits
below. Nothing is released, and there is nothing for the CelikPanel ticket. Every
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

A new engine is a new driver that passes the conformance suite. The core does not change.

## The rule that keeps it true

The core never names an engine. It imports no driver package, never compares a driver's
identifier, and never writes SQL. It hands the driver a request in the contract's own terms
(read this relation with these conditions, in this order, from this row) and the driver
writes the statement with the engine's quoting, parameters and paging.

Enforced by tests: `internal/engine` imports the standard library only (written). The core
packages import no driver package and contain no driver identifier or engine name (written:
`internal/core/architecture_test.go`). The only place that knows which drivers exist is the
program's start-up (`internal/app`, through `internal/drivers`), where they are registered.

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
something nobody can check. Today the list holds the reading stage: browse the tree, read a
table, run SQL under limits, stop a statement, list activity (every engine must), and row
count estimate, engine-side time limit, socket connection, TLS connection (may vary).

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
| Undoing a structure change | Inside a transaction, with named exceptions | Each statement commits by itself | Inside a transaction | *Planned*: the plan of a change says whether it is all-or-nothing, before it runs |
| Versions and forks | Several supported versions | Two products that have diverged | The library built into the tool | `Server.Product` and `Server.Version` are reported; the session's set follows them |
| Character sets and collations | Per database and per column collation | Per server, database, table and column | A few built-in collations | *Planned*: options the driver describes as fields |
| Users and rights | Roles, ownership, schemas | Users at hosts, grants | None | *Planned*: see "Users and rights" |

### Forms the driver describes

A driver asks the core to draw inputs through `Field`: a key, a kind (text, number, secret,
choice, toggle, path), a label, an optional help sentence, and an optional condition for when
it shows. The core knows how to draw each kind and nothing about what a field means. The
connection screen is the first use. The same mechanism later carries everything a driver
brings to a shared screen: column options, table options, export choices.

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
list and its section added to the conformance suite.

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
"An object's structure is read in parts"). Changing it is planned:

The driver supplies its catalogue of column types (name, class, parameters) and its options
as fields. The core owns the screen for tables, columns, indexes, keys, views and routines.
Operations an engine lacks (for example changing a column's place) are features answered
"not supported" and do not appear.

### Export, import, backup, restore

- The engine's own tool does the work. The driver turns a request into a description of a
  command: program, arguments, the environment it needs, what goes in and what comes out. A
  password is never an argument.
- Who runs that command sits behind one small interface, the runner. On its own, the tool
  runs the client programs found on its machine and says clearly when one is missing or older
  than the server. Inside CelikPanel, the panel's agent runs them.
- Around it, one job model owned by the core: start, progress, cancel, result, log, the file
  with its size and checksum. Streamed, never held in memory.
- Common choices (whole database or chosen tables; structure, data or both; compressed)
  belong to the core. Engine-only choices come from the driver as fields.
- Restore is into the same engine, into a new database first. Before a restore the driver
  inspects the dump and refuses or filters statements that create users, change rights
  outside the database or reach the shell. The rules are per engine and their tests use real
  dumps. CelikPanel met this in its release alpha.141; its notes are read before this stage.
- For a small database, a plain SQL export through the connection is the fallback that needs
  no client program.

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

Each driver also has its own tests for what only it has. Nothing that decides behaviour is
tested against a mocked database.

The real engines come from official distribution packages in a test machine of this project's
own: `lab/setup-debian.sh` prepares it, `lab/conformance.sh` builds the drivers' tests and
the program's own test through HTTP for Linux and runs them inside it. Today that machine is one Debian 13 with one version of each
engine. Which versions are "supported" is not fixed yet; an engine version counts as supported
only once the suite has passed on it. Running the suite on every change (a CI job with real
engines) is *planned*.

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
  that says what to change. MariaDB's library never sends the password in clear text; its
  refusal still carries the library's own wording. The password field of both connection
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
- Every function that runs SQL text given in an argument asks, whether or not it runs that
  text read-only, because a function the text calls can still act. On PostgreSQL these are
  `crosstab` and its numbered forms, `connectby`, every `dblink` function, `xpath_table`,
  `query_to_xml` and its relatives, `cursor_to_xml`, `ts_stat`, `ts_rewrite`, and those of
  pg_cron and pg_background (the acting list in `internal/engine/postgres/sql.go`).
- MariaDB / MySQL: a statement classed as a read that is stopped (at the row limit, at the
  time limit or by the person) keeps what a function it called had already written to a
  table that cannot roll back (Aria, MyISAM, MEMORY).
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
  counted. A read and a count of rows have the lock limit too: PostgreSQL's wait two
  seconds behind another session's ACCESS EXCLUSIVE lock, MariaDB's listings, reads and
  counts one second, and each answers `locked`; before, they waited until their own time
  limit.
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
- Never run: MySQL itself; MariaDB's Mroonga plugin (its functions ask by their prefix) and
  its CONNECT engine (tables with its options ask).

## The two ways of running

The contract is the same in both. What differs is where the secrets come from and who runs
client programs:

- **On its own:** the person signs in to the tool; stored connection passwords are encrypted
  with a key the person holds, decrypted into a `Secret` in memory for the sign-in.
- **Inside CelikPanel (later, separate work):** the panel hands the tool a short-lived
  ticket; the tool stores nothing, and the runner is the panel's agent.

A driver cannot tell the two apart and must not need to.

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
  the driver or a value needs the secret again.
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
- Sign-in attempts: after five wrong passwords in a row an attempt is taken at most once
  every 3 seconds. The limit is shared by everybody who reaches the port, so another account
  of the same machine that keeps sending wrong passwords keeps the person out for as long as
  it does so (measured by the second review: during a flood the person got in on none of 59
  tries). Guessing stays slow (about 1,200 guesses an hour; the key derivation costs 64 MiB
  and a noticeable time per guess) and the password has at least 12 characters.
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

## Libraries

Chosen when the drivers are written, stated here so the choice is visible: for PostgreSQL the
`pgx` library and for SQLite the pure-Go `modernc.org/sqlite`, both already used and proven in
CelikPanel; for MariaDB / MySQL the `go-sql-driver/mysql` library. All three build without a
C compiler, so the tool stays one program that is built the same way for every system. The
web screens are planned in React and TypeScript, built into the program, the same stack as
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
    with one read-only `SELECT @@external_user, CURRENT_USER()`, and is closed when a plugin
    took the user from outside the server, when the account is the anonymous one, or when
    the server runs without its accounts (`skip-grant-tables`). Proven on MariaDB 11.8 on a
    private server: `unix_socket`, both orders of `unix_socket OR` a password (let in by the
    password: accepted; let in by the socket: refused), an account without a password, the
    anonymous account, `skip-grant-tables`, an account changed while a session was open; the
    server's general log shows that one question and nothing else on a refused connection.
    Known and left: that one question, and the server's own `init_connect`, run before the
    refusal. MySQL itself has never been run; whether its `auth_socket` sets
    `external_user` is not known, and if it does not, such a sign-in would not be caught.
- **What the lab's socket run proves, and what it does not.** `lab/setup-debian.sh` adds a
  line to PostgreSQL's access file that asks the two test users for their password on the
  socket. The suite's run "through the socket" is proof under that line only. On a stock
  server the same connection is refused or, for a matching account name, let in without the
  password, which the item above closes.
- **Being signed in to the tool is extended only by what the person does.** CelikPanel
  counted every changing request of a tool's page as use, the page sent such requests by
  itself, and an open window kept a sign-in alive past its idle setting (closed in its
  alpha.155). Here no request extends the idle time by being made. The tool's own page
  reports the person's own pointer, key and touch events, at most once a minute, and only
  that report extends it. A forgotten report signs a person out early; it can never keep a
  window alive. *Built on the server (the presence route of `internal/core/httpapi`); the
  page's side comes with the screens.*
- **A cookie is not enough by itself.** Cookies are shared by every port of one host name, so
  another program on the same host name receives the tool's cookie. Beside the cookie, every
  request carries a second value that only the tool's own page holds (kept in the page's own
  storage, which is separated by port). Every cookie under the tool's name that a request
  carries is tried, and the request is signed in only when one of them and the second value
  name the same sign-in. *Built (`standalone.Credentials`, the `X-CDM-Key` header).*
- **Listening on a loopback address is not a boundary.** Every account on the machine reaches
  it. Every request needs the tool's own sign-in (or, inside CelikPanel, what the ticket
  gave), and nothing is served before it except the sign-in itself.
- **Restore and import** (for stage 4). The file is somebody else's text even when the tool
  wrote it. Proven in CelikPanel: it runs with the database owner's rights, never an
  administrator's; for MariaDB through the engine's own client in its sandbox mode, without
  option files, refusing a client that has no sandbox mode; for PostgreSQL without the
  engine's command-line client at all, statement by statement over the protocol in one
  transaction, refusing its meta-commands and the statements that steer the transaction;
  a role that is the engine's superuser is refused, read from what the server reports at
  sign-in. Its tests for this are the acceptance cases when the stage is built.
- **The ticket for the CelikPanel mode** is not designed. Known from now: CelikPanel's present
  pass is 32 random bytes, kept hashed, single use, 60 seconds, bound to the panel session,
  and travels in an address; this project's rule is that no key travels in an address, so the
  ticket is handed over in a request body unless the owner decides otherwise.

## Order of work

1. This contract, agreed. *(this document)*
2. The core with the PostgreSQL and MariaDB / MySQL drivers, reading only: tree, grid, SQL.
3. Editing and structure.
4. Export, import, restore.
5. Rights.
6. SQLite.
7. Packaging and update.

The CelikPanel side is separate work in CelikPanel's repository, after its first beta.

## Open points

- Engine versions. The owner decided on 3 December 2026 that one version of each engine is
  enough for now, on Debian or Ubuntu with the system's own packages; other versions and
  other Linux systems come later. Until then the product's pages name only the versions the
  suite has passed on.
- MySQL. Debian does not ship it, so the lab has none and the driver's MySQL branches are
  untested. Proving them needs a lab machine that carries MySQL.
- Whether MariaDB and MySQL stay one driver or become two. They start as one that reports
  which product it found; if the conformance suite shows the differences are large, they
  split, which the model allows without a change to the core.
