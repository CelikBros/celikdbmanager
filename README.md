# CelikDBManager

A database management tool: one program, written in Go, with its web screens built in.
It manages PostgreSQL and MariaDB databases today, each through a driver of its own, and
shows for each engine what that engine has.

**State: second beta, `v0.1.0-beta.2`.** It is a beta: use it on data you have a copy of.
What was checked, what was not, and the defects known and left are written in the
release's notes, published with the release (`docs/RELEASE-NOTES-v0.1.0-beta.2.md`).

## What it does

- A tree of the server's objects on the left, down to a table's parts; a tabbed editor for
  each open object on the right; a dense data grid.
- Read a table by page, with sorting and filters; insert, change and delete rows.
- Make, change and drop tables, columns, constraints, indexes, views, functions,
  procedures and triggers.
- An SQL console under a time limit and a row limit; the running statements, and a stop.
- Every change is shown as SQL before it runs, and the SQL shown is the SQL that runs. A
  statement that destroys data asks first, in the tool's own window.
- Export a database, or chosen tables of it, to an SQL file, and import an SQL file into a
  database of the same engine, each by the engine's own client program on the program's
  computer. An import's file is inspected first; what it holds and what would run are
  shown, and it runs only after the tool's own confirmation window. Two limits. Installed
  as the service the release ships, the tool may start no other program: an export or an
  import is refused there, and the screen says so; start the program directly to use
  them. Inside CelikPanel the tool offers neither.

What each engine's driver answers for each feature is in
[docs/FEATURES.md](docs/FEATURES.md), generated from the drivers themselves. The drivers
are proven on PostgreSQL 16, 17 and 18 and on MariaDB 10.11 and 11.8, on Debian 13 and
Ubuntu 24.04, from the systems' own packages (PostgreSQL 18 from PostgreSQL's own package
repository). The tool has never been run against MySQL.

## Two ways of running

- **On its own.** A person starts the program and opens it in a browser on the same
  computer (`localhost:8480`), chooses the program's password and adds connections. The
  connections' passwords are stored encrypted with a key made from that password. The
  tool signs in to a database as the person's own database user and asks for nothing
  higher.
- **Inside CelikPanel.** The panel starts the program and signs people in; the program
  stores no password there.

## Getting it

A release is an archive for Linux on amd64, its checksum, a manifest, and the owner's
signature over the manifest. Check the signature and the archive before installing, with
the public key in `release/signing-key.pem`; how, and how to install the program as a
service, is written in [release/RELEASE.md](release/RELEASE.md). The program never updates
itself.

The design is written in [docs/DRIVER-MODEL.md](docs/DRIVER-MODEL.md).

Türkçe: [README.tr.md](README.tr.md)

## Licence

The source is public; it is not an open-source licence. The tool may be used free of
charge by anyone, a business included, and unmodified copies may be given on free of
charge. It may not be changed, its code may not be used elsewhere, and it may not be sold.
See [LICENSE](LICENSE) for the terms.
