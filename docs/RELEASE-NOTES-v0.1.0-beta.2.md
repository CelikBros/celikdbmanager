# CelikDBManager v0.1.0-beta.2

Released 14 December 2026. The second release, and a beta: use it on data you have a copy of.

## Changes

Against `v0.1.0-beta.1`, in plain words:

Export and import, when the program runs on its own

- A database, or chosen tables of it, is exported to an SQL file by the engine's own dump
  program (`pg_dump`, `mariadb-dump`): the whole database or chosen tables, structure, data
  or both, compressed or not, and the engine's own choices its driver gives. PostgreSQL's
  file leaves out owners and rights. The export's tab follows the job and saves its file.
- An SQL file, plain or compressed, is imported into a database of the same engine by the
  engine's own client program (`psql`, `mariadb`). The file is inspected first, and the tab
  shows what was read in it (statements by kind, rows, what removes data, code it defines,
  what the tool cannot class, every refusal with its line) and the plan: the program, each
  of its arguments and settings, the database, the user, and what a failure or a stop
  keeps. A refused file offers no run. A run is asked in the tool's own window, with the
  plan in it; a file with code shows its caution before the run and in that window.
  PostgreSQL runs the file in one transaction; MariaDB runs it statement by statement, so
  what ran before a failure or a stop stays.
- The client programs sign in as the person's own database user. The password is handed to
  them in a file only the program is given, never as an argument or in a log. On MariaDB
  under verified TLS they are held to the very certificate the session verified.
- The client programs must be installed on the program's own computer: `pg_dump` of the
  server's major version or newer, and 16 at least; `psql` 17.6 or newer; MariaDB's programs
  11.4.2 or newer, or, over the local socket only, those of the older series from 10.5.25,
  10.6.18, 10.11.8, 11.0.6, 11.1.5 and 11.2.4 on. A program that is missing or too old is
  said, with the way to get a fitting one.
- Installed as the service this release ships, the tool cannot export or import: that
  service lets nothing but the tool itself be started, so the client programs do not start.
  An export is then refused and an import fails with a code of their own (`client_blocked`),
  and the screen says that the program is there, that the system did not let the tool start
  it, and that export and import work when the program is started directly; it does not
  advise installing anything.
- An import is refused to a database user whose rights reach beyond what it needs: on
  PostgreSQL a superuser, or a user who may make roles, run programs or reach the server's
  files; on MariaDB a user with rights beyond its databases. On PostgreSQL a file that
  `psql` and the server could read differently is refused.
- A running import can be stopped. A stop the program could not confirm is said as its own
  end, never as cancelled or done. An import is said as done only when the program ended
  well, took the whole file, and the file it was fed was the file inspected.
- One list, "Exports and imports", finds the sign-in's jobs again. Watching a job extends
  no sign-in. A start, a run, a stop or a removal that got no answer is not sent again: the
  page says that it may have run and reads the job.
- The program's limits: a file of at most 1 GiB (a compressed import file at most 8 GiB
  expanded); an export, and an import's run, at most an hour each; 8 jobs kept and 2 at
  work at once in a sign-in; the files of every sign-in together at most 4 GiB, in the
  program's data folder; a job kept an hour after it ended.
- Inside CelikPanel the tool offers neither, and a MySQL server is offered neither.
  `docs/FEATURES.md` lists both features as each driver answers them.

When the page's requests get no answer at all (both ways of running)

- When the program has stopped, the network broke or the door closed its port, the page
  shows one notice: it gets no answer, it cannot tell why, what it shows may be out of date,
  and nothing done now reaches the database. Before, it said nothing or failed place by
  place, a change's run without an answer offered to prepare the same change again, and
  saving another language then replaced the workspace with an error.
- Reads the screens show by themselves wait and are sent once when an answer comes again;
  anything else asked meanwhile fails in place as not sent, and nothing was done. A request
  that was sent and got no answer is said as what it is: it may or may not have run, and
  its window never offers the same plan again.
- The page asks by itself whether anything answers, one question at a time, after 2, 4, 8,
  16 and 32 seconds and then once a minute, with a request that extends no sign-in. The
  sign-in still ends by its own clocks.
- An SQL tab or a connection the person closes goes only when its close is known done. Not
  sent, it stays and the page says that nothing was closed; sent without an answer, it
  stays, the page says that the close may or may not have arrived, and asks the program
  again when answers come; a close answered with a refusal keeps it too, with the answer
  shown. Before, the tab went at once, and a session whose close never arrived kept its open
  transaction until its idle end.

Corrected after the panel's first run of the page behind its real door

- A console opened from the toolbar on a connection that signs in to no database, in a
  sign-in held to a list of databases, opens in the list's first database; elsewhere it
  opens with no place, and its "Opened in" line says that there is no database. The
  confirmation window no longer says that a statement moved a session nothing had moved.
- The page's language attribute and the screen change together once the sign-in's language
  is known: no frame shows the browser's language after that.
- A read refused because a console of this page holds the connection with a running
  statement is no longer shown at every place that asked: it waits, and the workspace says
  once which console the statement runs in, with the way to it. Only reads wait; nothing is
  sent by a timer.
- The notice that the panel cannot pass requests on goes with the first answer the door
  passes on for a request sent after the hold, not only with Try again.

MariaDB

- The tree's groups with their counts no longer answer "locked" for about a second as
  another session's statement on a table of the database ends: the driver asks the count
  once more after such an answer, and a second error is shown as it is.

For a carrier

- The control API and the service units are unchanged but for comments: against
  `v0.1.0-beta.1`, `internal/core/control` differs in one comment and `release/systemd` in
  the comment of the stand-alone unit that says what its sandbox does to export and import;
  no directive of a unit changed.
  Three comments now say that the control routes, the sockets' names and the binding header
  are what CelikPanel's side was built against with the first beta, and that a change to
  any of them is a change the panel must make too.
- The panel way starts no client program. While its page gets no answer, it asks the door's
  state by itself, after the pauses above; it never calls the door's activity route for it.
- The stand-alone way runs the engines' client programs of its own computer, looked up in
  `/usr/local/bin`, `/usr/bin` and `/bin`, and keeps the jobs' files in its data folder;
  files a stopped program left there are removed at its next start. The stand-alone service
  unit lets nothing but the program itself run, so under it an export is refused and an
  import fails with `client_blocked` (`release/RELEASE.md`, "No export and no import"); the
  release's lab check now requires that answer on each engine, with no client run and
  nothing left behind.

## Checked and passed

Archive: `celikdbmanager-v0.1.0-beta.2-linux-amd64.tar.gz`, SHA-256 `136c5d3dbbda83bc7150b5c996fe3fda1af1e6756001818b9ee790c751110539`.

Systems and engines, all from the systems' own packages unless said otherwise:

- lab machine 1: Debian 13, PostgreSQL 17.12, MariaDB 11.8.9;
- lab machine 2: Ubuntu 24.04, PostgreSQL 16.16, MariaDB 10.11.14, and PostgreSQL 18.7
  from PostgreSQL's own package repository.

The engines' client programs of export and import: `pg_dump` and `psql` 17.12 on lab
machine 1; 16.16 and 18.7 against lab machine 2's PostgreSQL 16, and 18.7 against its
PostgreSQL 18; MariaDB's programs 11.8.9 and 10.11.14.

What passed:

- The whole real-engine suite and the tests of the panel way, on the tree of the release,
  with nothing else running on the lab: 1542 passed and none failed on lab machine 1, on
  lab machine 2 with its PostgreSQL 16 (once with the client programs of 18, once with
  those of 16) and with its PostgreSQL 18; the panel way, 379 passed and none failed. A
  run of the same suite on the tree before the last round had a failure that did not come
  back and whose cause was not found (below, under "Tests").
- Export and import on the real engines and with the real client programs: a round trip
  into a fresh database, a 64 MiB file read in bounded memory and stopped, a missing, an
  older and a blocked client, a privileged user refused, hostile files refused with their
  line, a stopped import that leaves nothing running on the server, a PostgreSQL import that
  commits nothing when its input ends early or the tool dies, and each guard of the clients
  proven, and again with the guard taken out.
- The MariaDB count of the tree's groups: without the second ask, the new test (the lock
  released while sixteen readers of the groups wait) fails on MariaDB 11.8.9 and 10.11.14;
  with it, both lock tests passed ten times in a row on lab machine 1 and five times on lab
  machine 2, and the panel way's timing test ten times in a row.
- Tests that raced a short sleep on the server were corrected, each from the cause found
  (the wall clock of lab machine 1 steps forward about a second now and then, and ends a
  server-side sleep early): the browser test of the stand-alone way that failed in one of
  three whole runs of the first release (a request cut because its connection was closed;
  its cause was forced in a copy of the test) and the one that shares its place, two other
  browser tests that waited on a short sleep, the MariaDB test of the activity list's
  bound, the test of reads under an exclusive lock, and the panel way's timing test. After
  the browser tests' correction the whole stand-alone browser run passed six times, three
  of them on the final code, and once more in a clean copy, 126 of 126 each time; the
  activity test passed ten times in a row on lab machine 1.
- Changes made on purpose to break one rule each were caught by a test in each round of
  this release's work, but for some that only remove a second guard of the same check and
  so change nothing a test can see: in export and import's last fix round, all caught on
  the real engines but one such; in the corrections behind the panel's door, nineteen at
  unit level beside the author's own, each caught; in the notice of no answer, fifty, each
  caught or without any effect; in the screens of export and import, twenty-one beside the
  author's own, each caught but one (the blank between two arguments of a plan, which a
  test of the fix round now holds); in their fix round, eighteen, sixteen caught and two
  without any effect, and the faults the round closed, put back, each caught; in the two
  rounds after it (the closes, the wait after a stopped sending, `client_blocked`),
  fifty-five at the page's unit level beside the author's own, of which fifty-one were
  caught, three showed gaps that the last round closed with a test each (a close forgotten
  instead of sent, a mark not cleared when a console opens again, a round not counted) and
  one only removes a second guard; and in `client_blocked`, the author's twelve and
  nine more, each caught.
- The screens, with the real program: the unit tests
  (447 of 447),
  the browser tests of the stand-alone way
  (152 of 152), the browser tests of the panel way
  on both engines behind the lab's stand-in door
  (76 of 76), the idle end
  (passed), and the stand-in door's own check (19 of 19), on
  lab machine 1. The screens of export and import were looked at in both
  languages and both layouts.
- The release itself: two builds in two fresh clones gave byte-identical archives; the
  signing step built the commit a third time and compared before it signed; the published
  files pass `release-verify` with the public key of the repository.
- The archive on lab machine 1, with the archive of the first build:
  `release/lab/service-check.sh` verified it as a carrier would (for this check under a
  throwaway key; the owner's signature was made afterwards), installed the program and the
  stand-alone unit as the unit's header says, started it, showed what its sandbox holds,
  drove the program (first setup, a connection to each engine over the network and over
  its socket, sign-out, sign-in, an export and an import on each engine, each answered
  `client_blocked` with no client program run, no job left working and nothing left behind,
  and the idle end), showed that a unit with the same sandbox cannot start a shell, and
  removed everything it made; and `release/lab/panel-service-check.sh`, with the archive's
  own program and its three units of the panel way, started them, tried both sockets from
  three accounts, registered sign-ins to both engines and used them through the HTTP
  socket, and removed everything it made.
- Independent reviews, each reviewer given the code and not the author's conclusions: export
  and import were reviewed four times, each review followed by its fix round; the fourth
  found no critical, high or medium defect and six low ones, of which four were closed and
  two are known limits (below). The screens of export and import were reviewed once: no
  critical or high defect, one medium (the tab of a file being sent said that the program
  read it, and offered a stop the program refuses) and nine low ones, with six behaviours
  that no test held; all are closed in the fix round, each with a test. The second review,
  of that fix round, found no critical or high defect, one medium (after a stopped sending
  the tab could say that the file went on from a reading that had failed or was still
  arriving) and low ones; its fix round closed them. A review added for the parts of the
  page that no reviewer had read since the first release (the corrections behind the panel's
  door, the MariaDB count, the notice of no answer) found no critical or high defect, one
  medium (a close of an SQL tab or a connection that was never sent was shown as done) and
  low ones; the same fix round closed the medium one. A third review, of that round and of
  `client_blocked` in the program and in the release's check, found no critical or high
  defect, one medium (a connection's close answered with an error let its consoles go
  without closing them) and low ones; its fix round closed them. A fourth review, of that
  last round, found no critical, high or medium defect and four low ones, which are left
  (below).

## Not checked

- MySQL: the tool has never been run against it. Every branch written for MySQL is
  untested, and MySQL's own client programs have never been run.
- Other Linux systems than Debian 13 and Ubuntu 24.04, other versions of the engines and of
  their client programs than those named above, and engines from other packages than those
  named above. The client libraries of MariaDB 11.4 to 11.7 were read in source only.
- Other architectures than amd64, and the program as a service on other systems than Linux.
  The client programs of export and import on any system but Linux (on Windows only the unit
  tests of the input's feed ran).
- The program behind the real door of CelikPanel after this release's corrections: the
  panel's own first run of the page behind its real door showed the four things corrected
  here, and the corrections were checked against a stand-in door of the lab, built to
  follow the panel's door as it stood on 11 December 2026. The panel's own delivery checks
  the two together.
- The restore of a panel-way page from the browser's back/forward cache was checked by
  unit tests only, not in a browser.
- In a browser, two connections with two consoles (unit tests only).
- In a browser, a run that got no answer from the table designer and from the tree's table
  actions, and the stop window of the running statements (unit tests only); the browser
  tests of the notice of no answer in the stand-alone way ran on PostgreSQL only.
- In a browser, with the program's real answers: a missing or too old client program, one
  the system did not let start (the program's real answer under the service unit was
  checked by the release's lab check, without a browser), a
  stop that could not be confirmed (drawn in a browser only from a reshaped answer), a file
  that did not arrive in time, a full disk, and the time a job is removed (unit tests).
- The browser tests with the engines of lab machine 2.
- MariaDB: a view under another session's exclusive lock (the server may count it as a
  table while it is locked).
- Other browsers than the one Chromium-based browser the browser tests drive.
- Many people at once, large databases, and long runs under load.
- The licence's terms were written by the owner and have not been read by a lawyer.
- The fixes that followed the second reviews of `v0.1.0-beta.1` were judged with tests and
  with changes made on purpose, not reviewed independently a third time.
- Export and import: the fourth review's own run in the lab did not take place (its
  conclusions rest on reading the source, on the unit tests and on probes of its own), and
  what was changed after it has not been reviewed again.
- The fourth review of the screens read the code and ran nothing. What it left as low
  findings was not changed, so nothing was changed after it.

## Defects found, left for the next release

Security and rights

- Code that a privileged account defined to run with its own rights (a DEFINER routine or
  view, a SECURITY DEFINER function) inside a database the person may use runs with that
  account's rights. The tool does not look into it.
- A statement the tool classes a read runs in a read-only transaction, so a function it
  calls cannot write. A function called by a statement classed a change is not looked
  into.
- PostgreSQL: the refusal of a privileged user counts the rights on functions of
  `pg_catalog`; functions that extensions add elsewhere are not counted.
- MariaDB: inside the person's own open transaction in the console, what a function writes
  to a table that cannot roll back (MyISAM, Aria) stays.
- MariaDB, the panel way: a right on another database granted while a console is open lets
  that console's reads reach it until its next statement that is not a read; then the
  console ends.
- Stand-alone: somebody who can reach the sign-in and sends one wrong password a minute
  keeps the person out for as long as that goes on.
- Stand-alone: a store file put back whole from an earlier copy opens; nothing outside the
  file says which copy is the latest.
- Stand-alone: the password can be changed through the API; there is no screen for it.
- The release's verifying program checks the signature, the manifest and the archive's
  bytes; it does not unpack the archive.
- The release's build runs the build tools' code as the account that builds, which on the
  owner's computer can read the signing key (`release/RELEASE.md`, "The owner's signing
  key").

Export and import

- The runner tells that a client program took every byte of its input, not that it ran
  them; that the program ran what it took rests on its own exit status.
- MariaDB under verified TLS: a server that presents another certificate when the client
  program connects (a renewed one, another server behind the same name) cannot be exported
  or imported, and the failure is said only in the client's words in the job's log.
- PostgreSQL older than 14: a stop is confirmed once the server took the signal, not once
  the session ended.
- MariaDB runs a file statement by statement, with no transaction around it: what ran
  before a failure or a stop stays; a file changed or cut while it is fed is not held back,
  and an input that ends early runs its last statement cut short; the job then never says
  done.
- MariaDB: over TCP the client programs sign in only with `mysql_native_password`; the
  other sign-in methods work over the socket only, and over TCP the export or import fails
  with the client's words in the job's log.
- Other systems than Linux: on Windows the files of a command are private files in the data
  folder, not files in memory; a stop or the time limit kills the client program itself,
  not a group of its own; on a system other than Linux and Windows an import is never said
  as done.
- The stand-alone service unit lets nothing but the program itself be executed, so the tool
  installed as that service exports and imports nothing; it says so (`client_blocked`).
  Opening the unit for the engines' client programs changes its sandbox and is left for a
  release that reviews and proves that change.
- After a sending of a file that the tab stopped, the tab may take its verdict from a file
  another window sent to the same job in that moment; and while the program takes the job's
  readings and answers none, the tab sends one more reading every three seconds.
- The program has no state of its own for a file that is arriving: a stop sent in that
  moment is refused, and the page says that the file may still be arriving.
- The program does not keep an import's file name: a tab rebuilt from the list names the
  file by its job.
- An export's file is fetched whole into the page's memory before the browser saves it.
- A database has no tab of its own, so Export and Import are entries of the tree only.

Behaviour

- A script in the console can run longer than the time the panel's door waits for one
  answer; the door then ends the window while the script runs on to its own limit.
- The panel way, with one connection: an open console holds it until it is closed, so a
  read that waits for it is answered only once the console is closed within the program's
  wait; otherwise each place says that an open console holds the connection. On MariaDB,
  closing a console whose statement runs did not free the connection within that wait.
- While the page gets no answer, the status line keeps its last sentence, and a list that
  refreshes by itself adds a waiting caller for each refresh during a long outage (one
  request is sent for all of them). Reads that wait have no upper bound of their own.
- Closes: a reading sent for an earlier close that got no answer may answer for a second
  close asked meanwhile, and then says "still open" for it; the note of a refused close
  stays beside the note that the session was closed elsewhere; "nothing was closed" is said
  for any failure answered to a close, also one a proxy answers after the program had closed
  the console. A close the program keeps refusing keeps its tab until the sign-in ends.
- The description a window reads before a table is dropped or emptied, and the list of the
  stop window, are sent at once; behind a console of the same page that holds the connection
  they are answered that the connection is busy, where they waited before.
- MariaDB: the second ask of the tree's counts can double the wait for a lock, about four
  seconds at worst.
- PostgreSQL: in a database whose encoding is not UTF8, a name or a value that has no
  UTF-8 form fails with the server's own error.
- MariaDB: a column that carries a check of its own (a JSON column is one) is not changed
  through the form; it is changed in the console. A type change of a COMPRESSED column
  writes the new type without that attribute, as the SQL shown says.
- MariaDB: a statement that could not be stopped because every connection of the sign-in
  was in use runs on; its answer says so (`not_stopped`).
- MariaDB: a change of a column that carries a check of its own is refused by the form
  even where only its comment changes, and a column check whose clause names another
  column also refuses changes of that other column.
- Stand-alone, on Windows: a replace of the store's file that reports a failure after the
  file was moved would leave the program's memory and the disk out of step. Not seen.

Tests

- The PostgreSQL lock test of the structure's browser tests holds its lock 40 seconds
  against 10 to 15 seconds of checks: the tightest margin left.
- Seen once, cause not found: in a whole run on the tree before the last round, on lab
  machine 2's PostgreSQL 16, a result closed before its end stopped after 21.7 seconds,
  where the test allows 5. The server's log shows the cancel taking effect that late. The
  driver sends one cancel request and does not look at whether it arrived. Not seen again:
  the same group of tests passed 300 times in a row on lab machine 1, and it passed in
  every whole run on the release's tree.
- Both lab machines share one virtual machine: load on one slows the other. In that same
  earlier run, two tests of lab machine 2 failed by time while a repeat loop ran on lab
  machine 1; run alone, they passed. The whole suite is run with nothing else going.

## Evidence

- Commit: `1c602deee05352c4206768b96faf17121dab4a95` (tag `v0.1.0-beta.2`).
- Toolchains: Go 1.27.1, Node v24.18.0, npm 11.16.0.
- Archive SHA-256, first build: `136c5d3dbbda83bc7150b5c996fe3fda1af1e6756001818b9ee790c751110539`; second build: `136c5d3dbbda83bc7150b5c996fe3fda1af1e6756001818b9ee790c751110539`.
- Public key (`release/signing-key.pem`) SHA-256: `a1a75e590cfeeafcd497fb6f007f7087860e2062ae0076ab73af2151bf16324b`.
- Commands run:
  - `gofmt -l .`, `go vet ./...`, `GOOS=linux go vet ./...`, `go test -count=1 ./...`
  - in `web`: `npm test`, `npm run build`, `npm run e2e`, `npm run e2e:panel`,
    `npm run e2e:idle`
  - `lab/conformance.sh -test.v` and `lab/panelway.sh -test.v` on lab machine 1;
    `lab/conformance.sh -test.v` on lab machine 2 with its PostgreSQL 16 (once with the
    client programs of 18, once with those of 16) and with its PostgreSQL 18
  - `lab/door/check.sh -test.v`
  - `release/build.sh v0.1.0-beta.2 ../out`, twice, in two fresh clones
  - `release/lab/service-check.sh DIR v0.1.0-beta.2 idle` and
    `release/lab/panel-service-check.sh DIR` inside lab machine 1
  - `go run ./release/cmd/release-tool sign ...` and `release-verify`, as
    `release/RELEASE.md` says
