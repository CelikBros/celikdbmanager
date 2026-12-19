# CelikDBManager v0.1.0-beta.4

Released 19 December 2026. The fourth release, and a beta: use it on data you have a copy of.

This release changes only the screens built into the program. The program's own code (the
core, the drivers, the service units, the release tools) is the code of `v0.1.0-beta.2`,
as it was in `v0.1.0-beta.3`: no Go file differs from that release.

## Changes

Against `v0.1.0-beta.3`, in plain words:

A database with nothing in it offers the way to its first table

- In `v0.1.0-beta.3` a database or schema that held nothing yet showed only "Nothing
  here." in the tree. The tables' row was not there, so neither was its "New table": the
  table designer could not be reached, and the first table could be made in the SQL
  console only. An empty place now shows its groups with 0, as a filled one does (the
  program always answered them; the page did not draw them).
- The tables' row carries a "+" that is seen at all times, not only inside the row's
  menu, and opens the designer for a new table in that place. It exists only where the
  connection changes tables.
- A group that held objects and holds none any more (the last table dropped) is shown as
  every group with nothing in it, and the page no longer keeps asking for a list of its
  own for it.

A connection the page shows closed is no longer opened again unseen

- The program signs in to a database on the first request that needs it. In
  `v0.1.0-beta.3` the page could, in three narrow ways, send such a request for a
  connection it already showed closed: a read that had waited behind the page's own
  running statement and was let go after the connection was closed; a request whose check
  of the saved connection was still on its way when the close was answered; and an Open
  pressed while a close was still under way, after which the close's answer said "closed"
  over the new open. The program then held a database connection the page did not show,
  until the sign-in ended or its time without use was over. Nothing was reached that the
  signed-in person could not reach anyway.
- The page now holds one rule in one place: a request of an open connection's screens
  that could sign in is sent only if, at the moment it would be sent, the connection is
  open on the page and nothing has closed or opened it since the request was asked. A
  request for a connection known closed by then is given up without a word; its place has
  gone with the connection.
- While it is not known whether a close went through (it is under way, or it got no
  answer), such a request is not sent and says so where it was asked: "Not sent: it is not
  known whether this connection was closed. Nothing was done." The page finds out by
  itself, from the close's answer or by asking the program, and a close of unknown
  outcome is asked about once before a new request is refused. The program answering that
  question "busy" counts as "open": only an open connection can be busy.
- While any close of a connection is under way, Open is offered nowhere (the list of
  saved connections, the start page, the tree, "Open again", "Try again", "Open with the
  new settings") and none is sent. Nothing but that close's own answer changes what the
  page says of the connection; if another window edited or deleted the connection
  meanwhile, the page says so once the close turned out not to have closed it.

Outcomes that are not known are said as that

- An open that got no answer, or that the panel's door held after it may have passed it
  on, is no longer said as a failure with "Try again": the page says that it is not known
  whether the connection was opened, and that Open again finds out and opens nothing a
  second time.
- The making of an SQL tab's session that got no answer, or was held so, says that it is
  not known whether the program opened a session, that nothing of the SQL ran, and to
  press Run again. If the program did open one, the page cannot see it; where a later read
  is refused because the connection is busy, the page now says that such a session may
  hold it and how to end it (close the connection and open it again).
- A session made for an SQL tab that was closed while the making was still on its way is
  closed with the tab, where the page knows of it.

Smaller

- The list of saved connections and the panel's start page say a connection's state in
  the tree's words: "Closing…" while a close is under way, and "not known whether it was
  opened" after such an open, where both said "closed" before.
- The tree shows no failure for a request the page itself gave up, and reads the entry
  as new at the next expand.
- An answer that comes late to an older window of the tree's actions no longer takes away
  the window shown now.
- On a connection changed elsewhere, "Open with the new settings" is offered by the
  driver of the edited record, not of the old one.

## Checked and passed

On the tree of commit `5fede943ef4c74f8ef05f47ac524ffea61a7e675`, before these notes
were added. The tagged tree differs from it by these notes and by the lines of the README
and of the design document that name the release.

Systems and engines, from the system's own packages: lab machine 1, Debian 13,
PostgreSQL 17.12, MariaDB 11.8.9.

What passed:

- The program's own tests on the development computer (`go test ./...`, every package),
  with the formatting check and both vets clean.
- The whole real-engine suite and the tests of the panel way on lab machine 1, with
  nothing else running on the lab: 1542 passed and none failed; the panel way, 379 passed
  and none failed; the stand-in door's own check, 22 of 22. They ran on the tree of
  commit `e6ff3f6be235eac36d86fcfabbb88f18494fbae2`; the one commit after it changes the
  screens' files and documents only. The program's own code is unchanged since
  `v0.1.0-beta.2`, so this repeats that release's result on its tree.
- The screens, with the real program, on lab machine 1 and with nothing else running: the
  unit tests (556 of 556), the browser tests of the stand-alone way (156 of 156), the
  browser tests of the panel way behind the lab's stand-in door (101 of 101), and the idle
  end (passed).
- Changes made on purpose to break one rule each, beside the authors' own in every round.
  For the rule of closed connections, at the page's unit level: seventy-six, of which
  sixty-seven failed a test and nine change nothing a built page can do (each read and
  judged so: a second defence behind a rule another line already holds, or a guard for an
  answer the program does not give). Four showed missing tests in the last round, which
  were added. For the empty database: twenty-four of the judge's own at the unit level
  and one in a browser, beside the author's, and every one failed a test.
- Independent reads, each reader given the code and not the author's conclusions, each
  followed by its fix round. Five were of the rule of closed connections. The first two
  found the defects this release closes, in the released page: a read that had waited
  for a statement was let go after the close and signed in again (high), and a request
  whose check was on its way when the close was answered was sent (medium). The third
  found one medium defect of the fix (Open was offered while a close was under way, and
  that close's answer then said "closed" over an answered open) and small points. The
  fourth found one medium defect of that fix (a check that found the connection edited
  elsewhere wrote over the closing state, so Open was offered again during the close).
  The fifth found no high and no medium defect and three small points, which were not
  changed and are listed below; nothing of that rule's code was changed after it, only
  tests were added.
- Two more reads were of the empty database's change. The sixth found no high defect and
  one medium: after the last table of a place was dropped, or its first made, the tables'
  row could keep a list of its own for the rest of the session, depending on which of two
  answers came first ("Tables 0" with an arrow that opened to nothing, and one more
  request at every refresh). The cause was in the released page; the change made it
  seen. It was closed in a fix round, with two smaller points: a double click on the "+"
  opened two designers, and a sentence the change had added to two screens said more than
  is true and was taken out again. The seventh read the whole change after that round
  and found no high and no medium defect; its small points were not changed and are
  listed below.

What the release's own archive showed on the lab (the install, the units, the idle end)
is in `docs/RELEASE-EVIDENCE-v0.1.0-beta.4.md`, written after the tag.

## Not checked

- Everything listed under "Not checked" in the notes of `v0.1.0-beta.3` and of
  `v0.1.0-beta.2` is still not checked.
- Lab machine 2 (Ubuntu 24.04; PostgreSQL 16 and 18, MariaDB 10.11) was not run for this
  release. No Go file and no test of the engines differs from `v0.1.0-beta.3`, whose
  notes say what passed there; the screens were never run in a browser against that
  machine's engines.
- The page behind the real door of CelikPanel with this release's changes. They were
  checked behind the stand-in door of the lab. Nothing in them is new to a door: the same
  routes and the same reading of its header. The panel's own delivery checks the two
  together.
- In a browser: a close with another window's edit arriving during it, two closes in a
  row with a finding between them, the check shared within one round, and the start
  page's words while a connection closes. These rules are held by unit tests only.
- The memory of the panel way's service was not measured again in its variants: the
  program's code is unchanged. The default load ran with the release's own archive (the
  evidence file).
- The tests added after the fifth read were not read independently; they change no code
  of the page.
- Of the empty database's change: the roomier layout and a narrow tree were not looked at
  in a browser (the row with the "+" was measured in the dense layout at the usual
  width); a MariaDB database with nothing in it was not opened in the panel way (it was
  in the stand-alone way; the panel way ran a PostgreSQL schema); a PostgreSQL database
  without any schema was not opened in a browser. The first table made with its counts
  answered before its listing, and an answer that comes after its list was dropped, are
  held by unit tests only; the browser test forces the other order. A double tap on the
  "+" on a touch screen was not tried.

## Defects found, left for the next release

Everything listed under this heading in the notes of `v0.1.0-beta.3` stands, except what
this release closed: an open that the door held after it may have passed it on no longer
offers "Try again" as after a failure (it is said as not known, and Open again finds out);
after a close whose outcome is not known, a read the person asks for no longer signs in
again (it is not sent, and says so); a session made for an SQL tab without the page
knowing is now named where it may hold the connection.

The screens still leave everyday work to the SQL console, which the owner's rule of
19 December 2026 does not accept: a view, a function, a procedure or a trigger can be
neither read as its definition nor made, changed or dropped on a screen (the program
already answers all of it; no screen asks); a table's actions (design, rename, empty,
drop) are found only in a menu that shows on hover; and more, listed in
`PROJECT_STATUS.md`. Closing these is the next work.

Left by the empty database's change:

- The "+" is not a stop of the Tab key: by the keyboard, a new table is reached through
  the row's menu, as before.
- When the row "Nothing here." is replaced by the groups, the keyboard's place in the tree
  can move to the top.
- A screen reader hears "New table" as part of the tables' row's name.
- On the tables' row the count stands left of the other rows' counts, by the width of
  the "+".
- A group whose own list was let go and is needed again (a kind on a later page of a
  long listing, after a refresh) says "Loading…" for a moment where its rows were.
- The browser test that forces the order of the two answers can fail, never pass
  wrongly, when the tree's own half-minute refresh falls into the forced order.

Left by this release's reads of the rule of closed connections (`docs/DRIVER-MODEL.md`,
the panel way's known limits, says each in full):

- A request, or the making of an SQL tab's session, that was already on its way to the
  program when a close was sent, and is served after it, opens the connection again on
  the program, unseen by the page, until the sign-in ends or the time without use is
  over. The page cannot prevent this; the cure is in the program (only an open signs in,
  every other request answers "not open" on a closed connection) and is planned as a
  change of its own.
- The run of an import job is sent outside this rule and signs in whatever the page
  shows.
- An SQL tab closed while it is not known whether its session was made goes without a
  word in its place.
- An open still under way when the person's close is sent answers into that close. No
  screen offers a close while a connection opens.
- An answer "not open" that comes during the person's close is not kept: after a close
  that did not close, the page shows the connection open until its next regular check or
  request finds it closed.
- After an open with an edited record whose first reading failed, the offer to try again
  goes by the driver of the record shown, while the open sends the edited one.
- A connection the page already left would still send an open if one were asked. None is.

## Evidence

- The checks above ran on the tree of commit
  `5fede943ef4c74f8ef05f47ac524ffea61a7e675` (the real-engine suites on the tree of
  `e6ff3f6be235eac36d86fcfabbb88f18494fbae2`, whose Go files are the same). The tagged
  commit and the archives' SHA-256 cannot be written into the tree they name. They are in
  `docs/RELEASE-EVIDENCE-v0.1.0-beta.4.md`, added after the tag and published with the
  release, with the lab check of the release's own archive (`release/RELEASE.md`, steps 4
  to 7).
- Toolchains: Go 1.27.1, Node v24.18.0, npm 11.16.0.
- Public key (`release/signing-key.pem`) SHA-256: `a1a75e590cfeeafcd497fb6f007f7087860e2062ae0076ab73af2151bf16324b`.
- Commands run:
  - `gofmt -l .`, `go vet ./...`, `GOOS=linux go vet ./...`, `go test -count=1 ./...`
  - in `web`: `npm test`, `npm run build`, `npm run e2e`, `npm run e2e:panel`,
    `npm run e2e:idle`
  - `lab/conformance.sh -test.v`, `lab/panelway.sh -test.v` and `lab/door/check.sh -test.v`
    on lab machine 1
