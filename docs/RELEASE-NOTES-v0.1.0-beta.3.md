# CelikDBManager v0.1.0-beta.3

Released 14 December 2026. The third release, and a beta: use it on data you have a copy of.

This release changes only the screens built into the program. The program's own code (the
core, the drivers, the service units, the release tools) is the code of `v0.1.0-beta.2`.

## Changes

Against `v0.1.0-beta.2`, in plain words:

Behind CelikPanel's door: a hold that followed a request already passed on

- The panel's door can hold a request (answer it itself, with "try again in a moment")
  after it has already written that request to the tool: the tool may then have done what
  was asked. Until now the page took every hold as "nothing was done": it said "try again"
  under a change that may have run, offered to prepare the same change again, and said
  "nothing was closed" for a close that may have gone through.
- The door now says with each hold whether it had passed the request on (the header
  `X-CelikPanel-Door-Sent`: `0`, certainly not; `1`, it was or may have been), and the page
  reads it. A hold with `1`, and a hold of a door that sends no such header, of a request
  that may change something (a run of a row change, of a table's change or of a console, a
  close, a file sent, a stop, a removal) is said as what it is: it is not known whether it
  ran. Nothing is sent again by itself, the same change is not offered again, and the page
  reads what came of it where it can. A hold with `0` stays an ordinary hold, and a held
  read or plan changes nothing whatever the header says.
- The door's own sentence is shown in place of the page's words after `0`; after `1` it
  stands beside the page's words under a request whose outcome is not known, and is not
  shown under a read (it speaks of a request that may have been done). After a hold without
  the header the page's own words say that the panel cannot pass requests on right now,
  never that it could not pass this one on.
- The workspace's notice that the panel cannot pass requests on keeps a second form while
  an outcome is not known: the page's own words, no "Try again", and a button that asks the
  panel again and sends nothing of the screens.
- After a run of a row change whose outcome is not known, the grid makes no plan until the
  rows were read again; the table designer does the same for a table that exists.

Closing an SQL tab or a connection (both ways of running)

- A close whose outcome is not known (no answer, or held as above) keeps the tab or the
  connection, says so, and asks the program until it is settled: gone, it goes without a
  second close; open, the page says that the program has it open. A second close asked
  meanwhile is sent; refused or not sent, it settles nothing and the page keeps saying that
  the first is not known. While a close is under way nothing else decides.
- While a connection's close is under way its open documents and its tree stay as they
  were, covered by the close's progress, and a close that did not close shows them again
  without reading them. Before, they were read again, which signed in again and opened on
  the program a connection whose close had gone through.
- A request of an SQL tab that was already on its way when its close was sent (the regular
  reading, a run, a Stop) and finds the console gone settles a close that was not known.

SQL tabs (both ways of running)

- A console whose making is answered after its tab was closed, after the page left, or
  after its run was given up with its connection, is closed at once. Before, it stayed on
  the program until its ten minutes without use were over, and behind the panel it held the
  sign-in's one database connection meanwhile, so that reads of that connection waited or
  were refused as busy.
- A regular reading of a console's state that was sent before a run and answered after it
  no longer overwrites what the run's answer said of the open transaction. Before, in that
  rare order, the screen could show no open transaction, and closing the tab would then not
  ask before the transaction was rolled back.
- A Stop that finds the console gone shows no bare answer of the program; the run's own
  answer says what happened.
- After the page left (sign-out, the sign-in ended), a connection of the workspace asks
  nothing more, and reads that waited for a statement of the page are given up, not sent.

For a carrier

- The archive's program differs from `v0.1.0-beta.2` only in the screens it embeds and in
  the version it reports. The units, the flags, the socket names, the control routes and
  the headers are unchanged. The page reads one new header of the door,
  `X-CelikPanel-Door-Sent`, on a hold only; a door that does not send it is treated as one
  that may have passed the request on.
- The stand-in door of the lab (`lab/door`) follows the panel's rule for that header, and
  its hook can hold the next request with `1`, with `0`, without the header, and with its
  sentence in English only.

## Checked and passed

On the release's tree before these notes were added. The tagged tree differs from it by
these notes, by the paragraphs of `release/RELEASE.md` on the notes and on the memory
figures, and by the lines of the README and of the design document that name the release:

Systems and engines, all from the systems' own packages unless said otherwise:

- lab machine 1: Debian 13, PostgreSQL 17.12, MariaDB 11.8.9;
- lab machine 2: Ubuntu 24.04, PostgreSQL 16.16, MariaDB 10.11.14, and PostgreSQL 18.7
  from PostgreSQL's own package repository.

What passed:

- The whole real-engine suite and the tests of the panel way, with nothing else running
  on the lab: 1542 passed and none failed on lab machine 1, on lab machine 2 with its
  PostgreSQL 16 (once with the client programs of 18, once with those of 16) and with its
  PostgreSQL 18; the panel way, 379 passed and none failed. The program's own code is
  unchanged since `v0.1.0-beta.2`, so this repeats that release's result on its tree.
- The screens, with the real program, on lab machine 1 and with nothing else running: the
  unit tests (483 of 483), the browser tests of the stand-alone way (153 of 153), the
  browser tests of the panel way on both engines behind the lab's stand-in door (94 of
  94, among them requests held with `1`, with `0` and without the header), the idle end
  (passed), and the stand-in door's own check (22 of 22).
- Changes made on purpose to break one rule each, at the page's unit level, beside the
  author's own in every round: ninety, of which eighty-eight failed a test and two change
  nothing a built page can do (a text key left out of the list a test walks, which the
  build's type check holds; a guard for an error that cannot carry the hold's code). One
  showed a missing test in the last round, which was added.
- Independent reviews, each reviewer given the code and not the author's conclusions,
  each followed by its fix round, seven in all. The first found one high defect (a second
  close after a close of unknown outcome said "nothing was closed" and stopped asking),
  one medium-high (after a held row change the same insert could be planned again) and
  medium ones. The second found one high defect (a connection's open documents were taken
  off the screen during a close and, when it did not close, read again, which signed in
  again) and two medium ones on two closes in a row. The third found one medium defect (a
  connection found gone while a second close was under way could be opened again, and
  that close's late answer then dropped the new open). The fourth and the fifth found no
  defect of their rounds and older ones: a tab's close that could stay "not known" with
  nothing asking again, and a console made after its tab went that was never closed. The
  sixth found no high or medium defect and three low ones (among them the reading that
  could overwrite a run's word on the open transaction). The seventh, of the last round,
  found no defect in its code and points of wording in comments and in one test; they
  were corrected, and the screens built before and after that correction are byte for
  byte the same.
- The memory of the panel way's service, measured again for this release with the
  program built from its tree (`release/RELEASE.md`, "Memory and tasks in panel mode"):
  under `MemoryMax=256M`, 5 sign-ins and 3 rounds of the largest answers at once peaked
  at 172.1 MiB, 10 sign-ins and 4 rounds at 158.6 MiB, and the `memory` variant
  (`GOMAXPROCS=1`, two large answers at once, eight sign-ins) at 134.6 MiB; every answer
  whole, 10 tasks at most, no `oom_kill`, no `max`, the service never restarted.

What the release's own archive showed on the lab (the install, the units, the idle end)
is in `docs/RELEASE-EVIDENCE-v0.1.0-beta.3.md`, written after the tag.

## Not checked

- Everything listed under "Not checked" in the notes of `v0.1.0-beta.2` is still not
  checked, with one change: the page behind the real door of CelikPanel is still not
  checked by us, and now that covers the door's new header too. What the page does with a
  hold was checked against the stand-in door of the lab, built to follow the panel's rule
  as the panel wrote it on 14 December 2026. The panel's own delivery checks the two
  together.
- A console made after its tab went, the reads given up when the page leaves, and a
  reading answered after a later run's answer: unit tests only, not in a browser.
- The workspace's documents kept through a connection's close rest on the browser's own
  `hidden`; the browser tests show that nothing is read again, not what a screen reader
  says of the covered documents.
- In a browser, the notice's title after a read held without the header was checked in
  Turkish only; its other titles are held by unit tests of the rule that picks them.
- The last round's fixes (the reading answered after a run, the reads given up when the
  page leaves) were read independently once. The comments and the one test corrected
  after that reading were not read again by a reviewer; the built screens did not change.
- The export and the import were not run again by hand for this release: their code is
  unchanged, and their tests on the real engines are part of the suite above.

## Defects found, left for the next release

Everything listed under this heading in the notes of `v0.1.0-beta.2` stands, except what
this release closed: of its "Closes" entry, a reading sent for an earlier close no longer
says "still open" for a second close asked meanwhile, and a hold answered after the
program had closed a console or a connection is no longer said as "nothing was closed".

Added by this release's reviews:

- An open of a connection that the door held with `1` still offers "Try again".
- A console whose making was held with `1` or got no answer may have been made and is not
  known to the page: it stays on the program until its connection closes, the sign-in ends
  or its ten minutes without use are over. The close of a console that was made late
  (above) is sent once: not sent, or held, that console stays as long.
- After a close whose outcome is not known, the connection's tree and documents can still
  be used; a read the person asks for then signs in again if the close had gone through.
- A rename, a drop or an emptying asked from the tree while an earlier run's outcome is
  not known is not held back as the grid and the designer hold theirs.
- A Run pressed while the old console's close is on its way (a run in another place) lets
  the tab go at once when it is closed, before that close is answered.

Tests

- Seen once on 14 December 2026, cause not found: the idle test of the browser tests
  (`npm run e2e:idle`) showed no idle warning within 16 minutes while other work loaded
  the same computer; it passed in the rerun and in every later run with nothing else
  going.
- A test of the program's start (`internal/app`) counted the request log's lines before
  the log's own writer had written the last one, and failed now and then (twice in this
  release's work); it waits for the line now. The program was not changed.

## Evidence

- The checks above ran on the tree of commit
  `1460bcbf13b8d2507e2924b5a65083a8c040459a`. The tagged commit and the archives'
  SHA-256 cannot be written into the tree they name. They are in
  `docs/RELEASE-EVIDENCE-v0.1.0-beta.3.md`, added after the tag and published with the
  release, with the lab check of the release's own archive (`release/RELEASE.md`, steps 4
  to 7).
- Toolchains: Go 1.27.1, Node v24.18.0, npm 11.16.0.
- Public key (`release/signing-key.pem`) SHA-256: `a1a75e590cfeeafcd497fb6f007f7087860e2062ae0076ab73af2151bf16324b`.
- Commands run:
  - `gofmt -l .`, `go vet ./...`, `GOOS=linux go vet ./...`, `go test -count=1 ./...`
  - in `web`: `npm test`, `npm run build`, `npm run e2e`, `npm run e2e:panel`,
    `npm run e2e:idle`
  - `lab/conformance.sh -test.v` and `lab/panelway.sh -test.v` on lab machine 1;
    `lab/conformance.sh -test.v` on lab machine 2 with its PostgreSQL 16 (once with the
    client programs of 18, once with those of 16) and with its PostgreSQL 18
  - `lab/door/check.sh -test.v`
  - `release/lab/panel-service-check.sh DIR`, with the default load, with 10 sign-ins and
    4 rounds, and as `memory`, inside lab machine 1, with the program built from that tree
    (the memory figures of `release/RELEASE.md`)
