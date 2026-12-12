# CelikDBManager v0.1.0-beta.1

Released 12 December 2026. The first release, and a beta: use it on data you have a copy of.

## Changes

This is the first release, so everything is new. In plain words, the program:

- manages PostgreSQL and MariaDB databases, each through a driver of its own; what each
  driver answers for each feature is in `docs/FEATURES.md`;
- shows a tree of the server's objects down to a table's parts, a tabbed editor for each
  open object and a dense data grid;
- reads a table by page with sorting and filters, and inserts, changes and deletes rows;
- makes, changes and drops tables, columns, constraints, indexes, views, functions,
  procedures and triggers;
- runs SQL in a console under a time limit and a row limit, lists the running statements
  and stops one;
- shows every change as SQL before it runs, and asks in its own window before a statement
  that destroys data;
- runs on its own (a person starts it, chooses the program's password and adds
  connections, whose passwords are stored encrypted), and inside CelikPanel (the panel
  starts it and signs people in through its door; the program stores no password there);
- is released as a signed archive for Linux on amd64, with service units for both ways of
  running (`release/RELEASE.md`). The program never updates itself.

## Checked and passed

Archive: `celikdbmanager-v0.1.0-beta.1-linux-amd64.tar.gz`, SHA-256 `cee1904505455a83162851de7d9180b3a6a90c560c34169fa32aea74de8acc72`.

Systems and engines, all from the systems' own packages unless said otherwise:

- lab machine 1: Debian 13, PostgreSQL 17.12, MariaDB 11.8.9;
- lab machine 2: Ubuntu 24.04, PostgreSQL 16.15, MariaDB 10.11.14, and PostgreSQL 18.7
  from PostgreSQL's own package repository.

What passed:

- The drivers' conformance suite and the tests of the panel way, whole, on real engines:
  with PostgreSQL 17 and MariaDB 11.8, and with PostgreSQL 16 and MariaDB 10.11, 900 and 244
  tests passed and none failed; with PostgreSQL 18 the panel way's 244 passed and the
  conformance suite's 899 passed and one failed, a test that had not followed the code. The
  test was corrected and then passed alone on 16, 17 and 18. These whole runs were made on
  the release's program code as it stood before that correction (one test, two comments).
- Thirty-six changes made on purpose to break one rule each (ten in the drivers, twenty-six
  in the screens' side of the door) were each caught by a test.
- The screens, on lab machine 1 with the real program: the unit tests (338), the browser
  tests of the stand-alone way (126), the browser tests of the panel way on both engines
  behind the lab's stand-in door (62), the idle end, and the stand-in door's own check (18).
  These ran on the release's source before its last commit, which changes documents only.
- The release itself: two builds in two fresh clones gave byte-identical archives; the
  signing step built the commit a third time and compared before it signed; the published
  files pass `release-verify` with the public key of the repository.
- The archive on lab machine 1, with the archive of the first build:
  `release/lab/service-check.sh` verified it as a carrier would (for this check under a
  throwaway key; the owner's signature was made afterwards), installed the program and the
  stand-alone unit as the unit's header says, started it, showed what its sandbox holds,
  drove the program (first setup, a connection to each engine over the network and over
  its socket, sign-out, sign-in, the idle end), showed that a unit with the same sandbox
  cannot start a shell, and removed everything it made; and
  `release/lab/panel-service-check.sh`, with the archive's own program and its three units
  of the panel way, started them, tried both sockets from three accounts, registered
  sign-ins to both engines and used them through the HTTP socket, and removed everything it
  made.
- Independent reviews: the stand-alone core and the release tools, the drivers and the
  panel way, and the screens' side of the door were each reviewed by a reviewer who was
  given the code and not the author's conclusions; each fix round was reviewed a second
  time.

## Not checked

- MySQL: the tool has never been run against it. Every branch written for MySQL is
  untested.
- Other Linux systems than Debian 13 and Ubuntu 24.04, other versions of the engines than
  those named above, and engines from other packages than those named above.
- Other architectures than amd64, and the program as a service on other systems than Linux.
- The program behind the real door of CelikPanel: the screens' side of the door was
  checked against a stand-in door of the lab, built to follow the panel's door as it stood
  on 11 December 2026. The panel's own delivery checks the two together.
- The restore of a panel-way page from the browser's back/forward cache was checked by
  unit tests only, not in a browser.
- Other browsers than the one Chromium-based browser the browser tests drive.
- Many people at once, large databases, and long runs under load.
- The licence's terms were written by the owner and have not been read by a lawyer.
- The fixes that followed the second reviews were judged with tests and with changes made
  on purpose, not reviewed independently a third time.
- One browser test of the stand-alone way (a request cut because its connection was
  closed, tried in every place) failed in one of three whole runs and passed in the two
  others, the last among them. The likely cause is a race inside the test; it was not
  proven.
- The whole conformance suite was not run again on PostgreSQL 18 after the one test was
  corrected; that test was.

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
- Stand-alone: the password can be changed through the API; there is no screen for it yet.
- The release's verifying program checks the signature, the manifest and the archive's
  bytes; it does not unpack the archive.
- The release's build runs the build tools' code as the account that builds, which on the
  owner's computer can read the signing key (`release/RELEASE.md`, "The owner's signing
  key").

Behaviour

- A script in the console can run longer than the time the panel's door waits for one
  answer; the door then ends the window while the script runs on to its own limit.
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

## Evidence

- Commit: `4bf64d176e2648e0b9099526fa8fef17fc5de351` (tag `v0.1.0-beta.1`).
- Toolchains: Go 1.27.1, Node v24.18.0, npm 11.16.0.
- Archive SHA-256, first build: `cee1904505455a83162851de7d9180b3a6a90c560c34169fa32aea74de8acc72`; second build: `cee1904505455a83162851de7d9180b3a6a90c560c34169fa32aea74de8acc72`.
- Public key (`release/signing-key.pem`) SHA-256: `a1a75e590cfeeafcd497fb6f007f7087860e2062ae0076ab73af2151bf16324b`.
- Commands run:
  - `gofmt -l .`, `go vet ./...`, `GOOS=linux go vet ./...`, `go test -count=1 ./...`
  - in `web`: `npm test`, `npm run build`, `npm run e2e`, `npm run e2e:panel`,
    `npm run e2e:idle`
  - `lab/conformance.sh -test.v` and `lab/panelway.sh -test.v` on lab machine 1, and on lab
    machine 2 with each of its two PostgreSQL versions
  - `lab/door/check.sh -test.v`
  - `release/build.sh v0.1.0-beta.1 ../out`, twice, in two fresh clones
  - `release/lab/service-check.sh DIR v0.1.0-beta.1 idle` and
    `release/lab/panel-service-check.sh DIR` inside lab machine 1
  - `go run ./release/cmd/release-tool sign ...` and `release-verify`, as
    `release/RELEASE.md` says
