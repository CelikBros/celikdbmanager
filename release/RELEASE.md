# Making, checking and verifying a release

A release is one version of the program, built reproducibly from one tagged commit, for
each supported system and architecture: an archive, its checksum, a manifest that
describes the archive, and the owner's signature over the manifest. A carrier (a hosting
panel, or anybody who installs the program) pins a version, checks the signature and the
archive against the owner's public key, and installs only what passed.

The signed manifest follows the owner's catalogue, entry C (fixed lines, a raw detached
Ed25519 signature, immutable names per version), without its sequence number, its floor
and its self-update: the program never updates itself, a carrier installs it. The order of
work and the release notes follow the owner's catalogue, entry E.

Nothing here is published by a service: every step runs on the owner's or a builder's own
computer, and publishing is copying the finished files to where carriers fetch them.

## Version numbers

Versions follow Semantic Versioning 2.0.0 and are written with a leading `v` in tags, file
names and the manifest: `vMAJOR.MINOR.PATCH`, with an optional pre-release (`v0.2.0-rc.1`)
and never build metadata (`+...` is refused). Numbers carry no leading zero.

- Now the versions are `v0.x.y`. While the major number is 0, anything may change from one
  minor version to the next (`v0.1.x` to `v0.2.0`): settings, the store's format, the API.
  A patch version (`v0.1.0` to `v0.1.1`) only fixes; it changes no format and no behaviour
  that works.
- A version is never built twice with different content and never reused. A mistake in a
  published release is fixed by a new version.
- The program reports its version without the `v` (`0.1.0`), on its first output line and
  in its state answer. A build that is not a release reports `0.0.0-dev`.

## The files of a release

For version `V`, system `OS` and architecture `ARCH` (for example `v0.1.0`, `linux`,
`amd64`):

| File | What it is |
|---|---|
| `celikdbmanager-V-OS-ARCH.tar.gz` | the archive |
| `celikdbmanager-V-OS-ARCH.tar.gz.sha256` | its checksum, one line in the form `sha256sum -c` reads |
| `celikdbmanager-V-OS-ARCH.manifest` | the manifest (below) |
| `celikdbmanager-V-OS-ARCH.manifest.sig` | the owner's signature over the manifest, 64 bytes |

and, once for all releases, the owner's public key, `release/signing-key.pem` in the
repository. The names are immutable: once a file is published under its name, it is never
replaced; the build and the signing step refuse to overwrite one.

The archive holds one folder, `celikdbmanager-V-OS-ARCH/`, with:

- `celikdbmanager`, the program (mode 0755);
- `LICENSE`, the terms the tool is used under;
- `THIRD-PARTY-NOTICES`, the licences of the code of others in the program and its
  screens (below);
- `RELEASE`, four lines `version=`, `commit=`, `os=`, `arch=`: what the archive is,
  readable by an installer without starting the program;
- `screens/`, the screens: exactly the files the program embeds, with the same paths
  and the same bytes, `screens/index.html` their first page, for a door that serves the
  screens itself (the program keeps its own copy and serves it in stand-alone mode);
- `systemd/celikdbmanager.service`, the service unit for stand-alone mode, and
  `systemd/celikdbmanager-panel.service`, `systemd/celikdbmanager-panel-http.socket` and
  `systemd/celikdbmanager-panel-control.socket`, the units for panel mode (below); Linux
  only. The archive check refuses a Linux archive without any of the four, or with one
  whose mode is not 0644 or whose lines end in a carriage return.

The archive check (`release-tool manifest` and `sign`, and `release-verify`) takes only
what the release names: the top folder, the program, `LICENSE`, `THIRD-PARTY-NOTICES`,
`RELEASE`, `screens/` and what it holds, and on Linux `systemd/` with the four units. It
refuses any other file or folder, whatever its mode; an entry of another mode than the
release gives it (the folders and the program 0755, every other file 0644, with no
set-user-ID or other bit); an entry before the folder it is in; a name with a part that
ends in a dot or a space or holds `:` or `\` (on Windows each is another spelling of
another name, or a stream of a file); and two names that differ only in case. It refuses an
archive without `THIRD-PARTY-NOTICES` or with an empty one, and one without
`screens/index.html`, with a file under `screens/` whose mode is not 0644, a folder there
whose mode is not 0755, a file before the folder it is in, or anything there that is not
a folder or a regular file (a link, a device). A name under `screens/` is taken from a
list, not refused by one: each of its parts holds only ASCII letters, digits, `.`, `-`
and `_`, begins with a letter or a digit (so the placeholder the repository keeps in the
screens' build folder, `.gitkeep`, is not part of the screens), is at most 64 characters
long and is not a name Windows keeps for a device (`CON`, `PRN`, `AUX`, `NUL`, `COM0` to
`COM9`, `LPT0` to `LPT9`, in any case, alone or with an extension); the name under
`screens/` is at most 128 characters. So a short name of the 8.3 form (`INDEX~1.HTM`,
another spelling of a longer name on a volume with short names), a device name, the
characters `* ? < > | "`, control characters and line ends, and one name in a composed
and a decomposed form are all refused. The screens' build writes names such as
`assets/index-B9TfwtoZ.js`. `release-tool` also reads, from the program itself and without starting it,
the files it embeds (the toolchain's own layout of an embedded file system, read
through the program's symbol table), and refuses an archive whose `screens/` is not
exactly those files and folders, byte for byte; and it refuses notices that do not name
every module the program's build information lists, at the version linked.
`release-verify` makes the checks of the archive's entries, not those that read the
program: they need the release's toolchain.

Its bytes depend on the commit and the toolchains only: entries in byte order of their
names, folders and the program 0755 and every other file 0644, owner and group 0 with no
names, every time the commit's time, no extended headers, and a gzip header with no name
and no time (`release/cmd/release-tool pack`). The screens' build is part of that: the
same lockfile and toolchains give the same files.

## The third-party notices

`THIRD-PARTY-NOTICES` is made by the build (`release-tool notices`), never by hand, and
is not in the repository. For every Go module whose code is linked into the program, and
for every package bundled into the screens, it gives the name, the version, the licence
and the full text of the licence file as that version ships it; for one under MPL-2.0,
also where the source of exactly that version is (for a module: its path, version and
checksum, which `go mod download PATH@VERSION` fetches; for a package: the archive and
integrity the lockfile records).

- **The modules** are read from the built program itself, from the build information
  the toolchain puts in it (the modules that contributed packages to the build), not
  from `go.mod`; and the standard library of the toolchain that built it. Each licence
  is read in the module cache, in the folder of exactly that version; the standard
  library's in the toolchain's own folder, whose version must be the one that built the
  program.
- **The packages** are those the bundler put into the screens: the screens' build writes
  the bundler's own account of the modules in its output (`web/build/bundleAccount.ts`),
  and a module in a package's folder belongs to that package; a module the bundler made
  itself (its runtime helper) belongs to the package it is named after. A package only
  the build runs (the bundler, a plugin, the type checker) puts nothing into the output
  and is not listed. Each licence is read in the installed package.
- **Nothing is guessed.** A module or package with no licence file, with licence files
  that differ, with a licence not recognised from its text, or whose declared licence is
  not the one its file says, fails the build and is named. The licences recognised are
  MIT, BSD-2-Clause, BSD-3-Clause, ISC (by their terms, with the holders' names in their
  places, and nothing beside them but a title, copyright lines or a short pointer),
  Apache-2.0 and MPL-2.0 (by the exact text, as they ship); anything else fails.
- **The same input gives the same bytes:** each list in byte order of the names, LF line
  ends, no time, no path of the building computer.

## The manifest

Exactly eight ASCII lines, each ended by one LF, in this order, with no space, carriage
return, empty or extra line:

    format=celikdbmanager-release-manifest-1
    version=v0.1.0
    commit=40 lower-case hex digits
    os=linux
    arch=amd64
    archive=celikdbmanager-v0.1.0-linux-amd64.tar.gz
    archive_sha256=64 lower-case hex digits
    archive_size=a decimal number from 1 to 2147483648, no leading zero

`archive` must be exactly `celikdbmanager-` + version + `-` + os + `-` + arch + `.tar.gz`;
`os` and `arch` are plain lower-case words (Go's names). The signature is the raw 64-byte
Ed25519 signature over the manifest's exact bytes. The public key is published as one PEM
block `PUBLIC KEY` (PKIX), in its canonical form and nothing else.

## How a carrier verifies a release

Before fetching anything, the carrier pins: the owner's public key (fetched once from the
repository and compared with the SHA-256 the owner publishes), the version it means to
install, and its system and architecture. Then it fetches the archive, the manifest and
the signature of exactly that version and runs:

    release-verify -public-key signing-key.pem \
        -manifest celikdbmanager-v0.1.0-linux-amd64.manifest \
        -signature celikdbmanager-v0.1.0-linux-amd64.manifest.sig \
        -archive celikdbmanager-v0.1.0-linux-amd64.tar.gz \
        -version v0.1.0 -os linux -arch amd64 [-commit 40-HEX]

`release-verify` is built from `release/cmd/release-verify` with the Go standard library
only (`go build ./release/cmd/release-verify`). It prints one line: `yes: ...` with the
release's identity and exit status 0, or `no: ...` with the reason and status 1 (2 for a
usage error). A carrier may port it; the rules, in their order, are:

1. The public key file is one PEM block `PUBLIC KEY` holding an Ed25519 key, in exactly
   the canonical encoding, with nothing before or after it.
2. The signature file is exactly 64 bytes; the manifest at most 4096 bytes.
3. The signature verifies (Ed25519) over the manifest's exact bytes with that key.
4. The manifest is canonical: the eight lines above, in order, each value in its
   canonical form (any other text is refused even when it is validly signed).
5. Its version, system and architecture are the pinned ones (and its commit, when pinned).
   The version, system and architecture are required: the manifest carries no sequence
   number, so the pinned version is what keeps an older, validly signed release from
   being taken for the one asked for.
6. The archive's file name is the manifest's `archive`.
7. The archive is exactly `archive_size` bytes and its SHA-256 is `archive_sha256`.
8. The archive holds a release and nothing else: the entries the archive check takes
   (above: the top folder, the program, `LICENSE`, `THIRD-PARTY-NOTICES`, `RELEASE`
   saying this release, `screens/`, and on Linux `systemd/` with the units), each a
   folder or a regular file of exactly its mode, with names that are plain and appear
   once, also when case is ignored, and names under `screens/` from the list above.

Only after `yes` does the carrier unpack the archive, and it unpacks the very bytes it
verified: it puts the four files in a new folder only the carrier's account can write,
runs `release-verify` on them there, and unpacks the archive from that folder, into a
new folder of its own. It never verifies one copy and unpacks another, nor verifies in a
folder another account can write: the archive could be replaced between the check and
the unpacking. It reads the version from `RELEASE`, never by starting the program.

## The toolchains

- Go: the version of the `go` line of `go.mod`, exactly. The build runs with
  `GOTOOLCHAIN=local`, so it never downloads another toolchain; it refuses any other.
  A builder installs that version from the Go project's official release archive.
- Node and npm: the versions in `release/toolchain`, exactly (npm is the one that comes
  with that Node version). A builder installs that Node version from the Node.js project's
  official release archive for the system, after checking the archive against the
  `SHASUMS256.txt` published with that release (and that file's signature against the
  release signers' keys the project publishes). Where the system's own packages carry
  exactly this version, they may be used instead.
- git (2.32 or later: it reads `GIT_CONFIG_GLOBAL`), a POSIX shell, `tar`, `mktemp`,
  `grep`, `sed`, `tr`, `head`, `find`, `sort`. On Windows, the shell that comes with git is
  enough (run from it, its own `find` and `sort` come before the system's).

The build reads no settings of the builder's Go (`GOENV=off`, no workspace, no cgo,
`GOAMD64=v1`, no program in the place of the build cache: `GOCACHEPROG` is cleared), and
none of the builder's Node and npm (`NODE_OPTIONS` is cleared, and npm's per-user and
global settings files are empty files of the build's own). Before it reads or runs
anything of the tree, it refuses a file marked skip-worktree or assume-unchanged (`git
ls-files -v` shows it with a letter other than `H`), since `git status` does not show
such a file's changes. It exports the commit with `release/export.sh`: git reads neither
the system's nor the account's settings for it (nor settings given through the
environment), no replace objects, and none of the variables that point git at another
repository or other objects; the line ends are LF. The export refuses a git older than
2.32, and a repository with grafts, alternates or a shallow history, with filter drivers
in its own settings (the commit's own `.gitattributes` naming a filter then finds no
driver, and no filter runs), or with attributes of its own (`.git/info/attributes`). The
export is then checked against the commit: every file of the commit's tree is there with
exactly its blob's bytes (`git hash-object --no-filters` against `git ls-tree`), and
nothing else is, so nothing outside the commit (an export rule, a setting) changes what is
built. A commit that holds a link, a submodule or a path git quotes (anything but
printable ASCII) is refused as well. Before building, `go mod verify` checks the module
cache's folders and zips the build reads against the hashes the cache recorded when it
downloaded them; it does not read `go.sum`. The build then refuses a module whose
recorded hash is not the one the commit's `go.sum` names ("checksum mismatch",
`GOFLAGS=-mod=readonly`). Both together tie the folders the build reads to `go.sum`.

These checks guard against this computer's settings and against accidents. They cannot
guard against somebody who can write the repository's `.git` or run programs as the
account that builds (that account can read the signing key anyway). The defence against
that is the build from a fresh clone, the second build on another computer (step 5), and
the carrier's check.

The screens are built with `npm ci --ignore-scripts` from the lockfile;
their build writes the bundler's account of what it bundled, for the notices, and the
placeholder file of the screens' build folder is removed before the program is built.

## The owner's signing key

Made once, on the owner's own computer, never on a server:

    go run ./release/cmd/release-tool keygen -private PATH-OUTSIDE-THE-REPOSITORY/release-signing.pem \
        -public release/signing-key.pem

The private file is made readable by the owner's account only (mode 0600 on Linux and
macOS; on Windows an access list of its own for the account and SYSTEM). It never enters
the repository, a log, an argument or a server, and is backed up offline. The command
prints the public file's SHA-256. The public key is committed as
`release/signing-key.pem`; its SHA-256 is written in every release's notes and on the
product's page, so that a carrier can check the file it fetched.

The signing step refuses a key file that another account can read (on Unix: a mode that
grants the group or others anything, another owner, a link, a second name; on Windows: an
owner other than the account, or an access list naming anybody but the account and
SYSTEM), a key that does not belong to the published public key, an archive that
differs from its manifest, and an archive or a manifest that is not byte for byte what a
build of the manifest's commit gives (step 8).

The build runs the code of others as the account that runs it: `npm ci` and the screens'
build run npm, the bundler, its plugins and the packages they load, and `go build` runs
the toolchain. The signing step builds the commit again (step 8) as the signer's account,
which can read the private key file; so can the first build (step 4) when it runs on the
owner's computer under that account. Code that runs in either build could read the key.
What bounds this today: every package installed is the one the commit's lockfile names,
checked against the integrity value the lockfile records for it, and no package's install
script runs (`npm ci --ignore-scripts`); but the code of the packages the build loads
does run. A signer who wants the key out of the build's reach keeps it where the account
that builds cannot read it: under another account of the computer, on another computer, or
on a hardware token that signs without giving the key out. None of these is built here:
`release-tool sign` reads a key file the running account can read.

A new key is announced in the notes of a release signed with the old one; carriers pin
the new key by hand.

## Making a release, step by step

A release is small: one to three jobs. Unfinished work moves to the next release and is
written down.

1. **The jobs are in.** The release's work is merged; `go test ./...`, `npm test` (in
   `web`), `npm run e2e` and the lab's conformance suite (`lab/conformance.sh`) pass on
   the release's head.
2. **Review.** Every security-relevant change has had an independent review (the reviewer
   is given the code, never the author's conclusion), its fix round, and a second review of
   the fix round.
3. **Tag.** The release notes (step 7) are in the commit. The commit is tagged `vX.Y.Z`.
   The tag is not moved afterwards.
4. **Build.** In a fresh clone of that commit:

       release/build.sh vX.Y.Z ../out

   It refuses a tree that is not exactly the commit (a changed or an untracked file, a
   file marked skip-worktree or assume-unchanged), a tag that does not name the commit,
   any other toolchain, and existing output files. It exports the commit into a new
   temporary folder, checks the export against the commit and the module cache against
   the hashes it recorded (above), builds the screens and the program
   there, writes the notices, packs each target, checks each archive (`release-tool
   manifest`: the program's build information says this system and architecture, no
   cgo, trimmed paths, no version-control stamp, the toolchain of the check; the version
   stamped in the program is this version; `RELEASE`, `LICENSE` and the notices are
   present, and the notices name every module linked; `screens/` is what the program
   embeds) and writes the checksum and the
   manifest. A run that is refused or fails removes the files it had written in the
   output folder, and the folder when the run made it, so the same folder serves the next
   run; files that were there before the run are left as they are.
5. **Build again.** A second build in another fresh clone, in another folder (on another
   computer when there is one), must give byte-identical archives: compare the `.sha256`
   lines. A difference stops the release until its cause is found. (The signing step
   builds the commit once more itself and signs nothing that differs, step 8; this
   build finds a difference before the lab check, and on another computer.)
6. **Lab check.** On the lab machine, with the archive of step 4 (never a build of the same
   source made otherwise), `release/lab/service-check.sh` verifies the release as a carrier
   would, installs the program and the archive's unit as the unit's header says, starts
   it, shows what its sandbox holds, drives the program (first setup with the code, a
   connection to each engine over the network and over its socket, sign-out, sign-in, an
   export and an import on each engine, which must be answered `client_blocked` with no
   client run and nothing left, the idle end), shows that a unit with the same sandbox
   cannot start a shell, and removes everything it made (with the import account and its
   database it makes on each engine). Its folder holds the four files of the target, the public key as
   `release.pub.pem`, and `release-verify` and `servicecheck` built for the lab:

       GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o DIR/release-verify ./release/cmd/release-verify
       GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o DIR/servicecheck ./release/lab/servicecheck
       wsl -d CelikDBManager-Lab -u root -- sh /mnt/c/.../release/lab/service-check.sh /mnt/c/.../DIR vX.Y.Z idle

   (with the lab's lock taken first, as for every lab run). HARD items first: the install
   and the unit, then what the release changed. Record the systems and the engines'
   versions it printed. A finding blocks the
   release only for security or data loss; everything else is listed and moved.
7. **Release notes** (`docs/RELEASE-NOTES-vX.Y.Z.md`). They are written before the tag
   and are in the tagged commit, so that the tag's tree says what the release is (from
   `v0.1.0-beta.3` on; the notes of the two releases before it were added after their
   tags). With these sections, always all:
   - *Changes*: what the release does, in plain words.
   - *Checked and passed*: what was checked on the release's tree before the tag, on
     which systems and engine versions.
   - *Not checked*: always present; what was not checked (other systems, other engine
     versions, the panel mode, ...).
   - *Defects found, left for the next release*.
   - *Evidence*: the commit whose tree the checks ran on, the toolchain versions, the
     public key's SHA-256, the test and lab commands run.

   A tree cannot name the commit that holds it, nor the archive built from that commit
   (the archive carries the commit in its `RELEASE` file). So what is known only after
   the tag is written after the lab check into `docs/RELEASE-EVIDENCE-vX.Y.Z.md`: the
   tagged commit, the archives' SHA-256 from both builds, and what the lab check of
   step 6 showed with that archive, on which systems and engine versions. That file is
   committed after the tag and published with the release, beside the notes, which name
   it.
8. **Sign**, on the owner's computer, in a fresh clone checked out at the tagged commit
   (no changed and no untracked file), with the release's toolchains (as for step 4: Go,
   Node and npm of their versions, git and a POSIX shell; on Windows, run it from the
   shell that comes with git):

       go run ./release/cmd/release-tool sign -key PATH/release-signing.pem \
           -public-key release/signing-key.pem \
           ../out/celikdbmanager-vX.Y.Z-linux-amd64.manifest \
           ../out/celikdbmanager-vX.Y.Z-linux-amd64.tar.gz

   It inspects the archive again. Then it builds the release again: it runs
   `release/build.sh` for the manifest's version in that clone, which must be checked
   out at the manifest's commit, and whose `release/build.sh`, `release/export.sh`,
   `release/toolchain` and `go.mod` (the files that run or steer the build before the
   export) must be byte for byte the commit's blobs, read with replace objects off (the
   script exports the commit afresh, checks it and
   builds from the export), with the script's temporary folder (under each name the tools
   read it by: `TMPDIR`, `TMP`, `TEMP`, `GOTMPDIR`), a new and empty Go build cache
   (`GOCACHE`, with `GOCACHEPROG` cleared) and its output inside a new folder only the owner's account may enter
   (mode 0700; on Windows an access list naming the account and SYSTEM only), and refuses unless the archive and the manifest it was
   handed are byte for byte the ones that build wrote. It removes that folder
   afterwards. Only then does it read the private key, sign the manifest's exact bytes,
   verify the signature with the public key as a carrier would, and write the `.sig`.
   The build takes at least as long as step 4: with a new build cache, every package is
   compiled again.

   What this proves. The checks of the build and the export guard against this
   computer's settings and against accidents; they cannot guard against somebody who can
   write the repository's `.git` or run programs as the account that builds (that account
   can read the signing key anyway). The defence against that is the build from a fresh
   clone, the second build on another computer (step 5), and the carrier's check. Fresh
   in this build: the export (made again from the repository's
   objects and checked file by file against the commit's tree), the screens' installed
   packages (`npm ci` makes `node_modules` anew), the Go build cache, the temporary files
   and the output, all inside the private folder. Shared with the first build, when both
   run on one computer and account: the toolchains (Go, Node and npm, git, the shell and
   its tools); the Go module cache, as `go mod verify` checks its folders against the
   hashes it recorded and the build checks those hashes against the commit's `go.sum`,
   in each build; the npm package cache, as `npm ci` checks each package against
   the integrity value the commit's lockfile records; the repository's objects, which
   the commit's hash names; and the account's environment beyond the settings named
   above (npm, for one, reads settings from `npm_config_*` variables). So byte-identical files prove that the signed archive is what
   the commit, with the modules and packages its `go.sum` and lockfile name, builds with
   these toolchains, out of reach of other accounts: an archive made from any other source
   (a file the commit does not hold, a file an export rule changed, a changed dependency, an old build cache) is refused, however well it
   describes itself. It does not prove the toolchains sound: a toolchain that changes
   what it builds does so in both builds alike (they are installed as "The toolchains"
   says, and step 5's build on another computer, with toolchains installed there, is the
   check against one). Nor does it prove the owner's account sound (the build runs as
   it; see "The owner's signing key"), nor that the commit's content was reviewed (steps 1
   and 2).
9. **Verify as a carrier** with `release-verify` (above), on the files as they will be
   published.
10. **Publish** the four files of each target and the notes, under their immutable names.
    Nothing already published is replaced.

## The service unit (stand-alone mode)

`release/systemd/celikdbmanager.service` runs the program as a service on a server, in
stand-alone mode. It is a template: the lines marked `adapt` may change (the port, the
addresses of database servers on other machines, the limits). Installed as its header
says: the program at `/usr/local/lib/celikdbmanager/celikdbmanager` (root, 0755), the unit
at `/etc/systemd/system/`, then `systemctl daemon-reload` and
`systemctl enable --now celikdbmanager`.

- **Account and data.** `DynamicUser=yes`: an unprivileged account made by systemd for
  this service alone. One writable folder, `/var/lib/private/celikdbmanager` (reached as
  `/var/lib/celikdbmanager`), mode 0700, which is the program's data folder. The rest of
  the system is read-only (`ProtectSystem=strict`), home folders are hidden, `/tmp` is
  private.
- **No privilege.** No new privileges, no capabilities, no set-user-ID, no namespaces, no
  realtime, a system-call filter (`@system-service` without the privileged and resource
  groups), native system calls only.
- **No writable-and-executable memory** (`MemoryDenyWriteExecute=yes`), and **nothing is
  executed but the program itself** (`NoExecPaths=/` with `ExecPaths=` naming only the
  program), so no shell and no other program can start.
- **No export and no import.** Under this unit the program cannot start the engines'
  client programs (`pg_dump`, `psql`, `mariadb-dump`, `mariadb`), which export and import
  run. An export is refused at its start with 422 `client_blocked`, naming the client
  program; an import's job fails with the same code once its file is inspected. Nothing
  of the client runs and nothing is left behind. The code says the program is installed
  and the system did not let the tool start it, so installing it again changes nothing.
  Export and import work when a person starts the program directly. The release's lab
  check requires this answer on each engine.
- **Network.** IPv4, IPv6 and local sockets only; loopback addresses only, in and out
  (`IPAddressDeny=any`, `IPAddressAllow=localhost`). The program itself listens on the
  loopback addresses only. To reach a database server on another machine, add its address
  to `IPAddressAllow=`.
- **Limits.** Memory high 1 GiB, maximum 1.5 GiB, no swap (opened passwords never reach the
  disk), 256 tasks, 4096 open files, no core files.

The first setup needs the one-time code: the program writes no code to the journal (its
output is not a terminal), and it is in `/var/lib/private/celikdbmanager/setup-code.txt`,
readable by root, until the administrator password is set. The person reaches the program
through the server's loopback address, for example through a tunnel of their remote shell:

    ssh -L 8480:localhost:8480 SERVER

and then `http://localhost:8480/` in their browser.

Directives left out, and why (reasoned, not each run): `PrivateNetwork=yes` (the person
and the database servers could not be reached); `RestrictAddressFamilies=` without
`AF_UNIX` (a database's local socket could not be reached); a system-call filter that
removes `@network-io` (the program is a network server); `IPAddressAllow=` limited further
than `localhost` by default (a database on this machine over the network would fail).

This unit is for stand-alone mode only; the panel mode has units of its own (below).

## The service units (panel mode)

In panel mode the hosting panel signs people in and registers each sign-in with the
program over a control socket; the panel's door forwards each person's requests to an
HTTP socket. Three templates in `release/systemd/` run it so:

- `celikdbmanager-panel-http.socket` and `celikdbmanager-panel-control.socket`: systemd
  makes the two sockets, `/run/celikdbmanager-panel/http.sock` and `control.sock`, owned
  by root and the panel's group, mode 0660, and removes them when the units stop. One
  unit for each, because a unit's `FileDescriptorName=` names all its sockets and the
  program takes its sockets by the names `http` and `control`.
- `celikdbmanager-panel.service`: the program with `-panel -panel-user`, started by
  systemd at the first connection to either socket, handed both sockets
  (`LISTEN_FDS`, `LISTEN_FDNAMES`). It stops with either socket unit; every sign-in ends
  when it stops, and nothing is stored.

**What the installer fills in.** `@PANEL_USER@` in the service (the panel's account, a
name or a user id: the only account the program lets in, on either socket) and
`@PANEL_GROUP@` in both socket units (a group of the panel's account: the only group that
may open the sockets' files). Unfilled, the program refuses to start and systemd makes no
socket. Then: the program at `/usr/local/lib/celikdbmanager/celikdbmanager` (root, 0755),
the three files at `/etc/systemd/system/`, `systemctl daemon-reload`, and
`systemctl enable --now celikdbmanager-panel-http.socket celikdbmanager-panel-control.socket`.
The panel's door connects to the HTTP socket as the panel's account and sends the
binding header; the panel registers and ends sign-ins on the control socket (the
routes are in `internal/core/control`).

**The sandbox** is the stand-alone unit's, with these differences: no data folder; the
network of the machine itself and nothing else (`RestrictAddressFamilies=AF_UNIX AF_INET
AF_INET6`, `IPAddressDeny=any`, `IPAddressAllow=localhost`, no `PrivateNetwork=`, which
would hide the machine's loopback), so the databases of the machine are reached over
loopback TCP with a password, and their local sockets stay reachable too; and never
`PrivateUsers=`, with which the program would see every other account's connection
under one id and refuses to start. The lines the program cannot live without:
`-panel -panel-user`, the two socket units with their names, no capability and no root
(it refuses both), no private user namespace, and sockets that are Unix stream sockets.
To reach a database on another machine, allow its address beside `localhost`.

**One instance.** The three units start ONE instance of the program: one process, under
one account, with one set of limits and one memory. Every sign-in registered with that
instance shares its process, its account, its limits and its memory; nothing inside the
process stands between two sign-ins as the kernel stands between two processes. The
limits are sized for one customer. A hosting service that serves several customers runs
one instance per customer: for each, a copy of the three units with names and paths of
its own (the unit names, `ListenStream=`, `Requires=`, `After=`, `Sockets=`, `Service=`,
the `-panel-user` of `ExecStart=`, and the customer's panel account and group). Then the
kernel stands between customers: separate processes, separate accounts (`DynamicUser=`)
and separate limits.

**Limits,** sized for one customer, for the one instance: `MemoryMax=256M`,
`MemorySwapMax=0`, `TasksMax=64`, the template's defaults. The program reads `MemoryMax=` from its control
group and keeps its collector's soft limit at three quarters of it; in panel mode it
writes at most 2 answers whose size the data decide at once (another waits up to 30
seconds for a place; `-large-answers 1` makes it one, and the control socket's about
says which), reads rows of at most 16 MiB, and runs Go code on at most 4
threads. What it needs at least, and what it came to under these limits, is under
"Memory and tasks in panel mode" below.

**Check on the lab machine** (with the lab's lock taken):

    GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o DIR/celikdbmanager ./cmd/celikdbmanager
    GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o DIR/panelcheck ./release/lab/panelcheck
    cp release/systemd/celikdbmanager-panel* DIR/
    wsl -d CelikDBManager-Lab -u root -- sh /mnt/c/.../release/lab/panel-service-check.sh /mnt/c/.../DIR

`release/lab/panel-service-check.sh` installs the program and the units under names of
its own (`cdmtest_panel`) with two test accounts, starts the socket units, lets the first
connection start the service, shows what its sandbox holds, tries both sockets from the
panel's account, from another member of the panel's group and from root (only the
first is answered), shows that the program listens on the two sockets it was handed
and on nothing else, registers sign-ins and uses them against both engines over
loopback TCP with a password (and tries the registrations the program refuses: a
privileged user, a wrong password), drives the largest answers from several sign-ins at
once and prints the service's peak memory, its memory events and its peak of tasks,
stops the service (the engines' sessions close; the sockets still listen and the next
connection starts it again, with no sign-in), stops the socket units (the files go),
prints what `systemd-analyze security` says, and removes everything it made.
`CDM_LOAD_SIGNINS` and `CDM_LOAD_ROUNDS` in its environment make the load heavier
(5 sign-ins and 3 rounds by default).

**Memory and tasks in panel mode.** What bounds the memory: at most 2 answers whose size
the data decide are made or written at once, each at most 16 MiB written and at most
72 MiB at the instant its encoding ends (`internal/core/httpapi`, `server.go`); a row read
from a database server is at most 16 MiB; at most 32 connections to the HTTP socket, each
with a head of at most 64 KiB and a body of at most 1 MiB; small answers besides. By that
arithmetic the program holds at most about 2 × 72 + 2 × 16 + 32 + 2 MiB, about 210 MiB,
and the program itself. Measured on the lab machine on 6 December 2026, under the
template's limits (`MemoryMax=256M`, `MemorySwapMax=0`, `TasksMax=64`), each sign-in
running, in consoles of its own and all at once, rounds of a script whose answer is cut
at 16 MiB (rows of two values of 4,096 characters written six bytes each) and of a row
of one value of 15 MB:

| sign-ins, rounds | answers | answered in | peak memory | tasks at the peak | memory events |
|---|---|---|---|---|---|
| 5, 3 | 30, every one whole | 1.5 s | 182.4 MiB | 10 | no `oom_kill`, no `max` |
| 10, 4 | 80, every one whole | 3.3 s | 191.5 MiB | 10 | no `oom_kill`, no `max` |

Measured again on 14 December 2026 for `v0.1.0-beta.3`, on the same lab machine and under
the same limits, with the program built from that release's tree (its own code is the
code of `v0.1.0-beta.2`; only the screens built into it changed):

| sign-ins, rounds | answers | answered in | peak memory | tasks at the peak | memory events |
|---|---|---|---|---|---|
| 5, 3 | 30, every one whole | 1.4 s | 172.1 MiB | 10 | no `oom_kill`, no `max` |
| 10, 4 | 80, every one whole | 3.2 s | 158.6 MiB | 10 | no `oom_kill`, no `max` |

The program needs at least `MemoryMax=224M` by the arithmetic above; 256 MiB leaves room.
It runs Go code on at most 4 threads and measured 10 tasks; give it at least
`TasksMax=32`, since a thread blocked in a system call does not count against the 4.
`MemorySwapMax=0` and `LimitCORE=0` are not limits of size but keep opened passwords off
the disk.

**Under the hosting panel's own settings.** `panel-service-check.sh DIR VARIANT` lays
the panel's settings over the templates as drop-ins (the templates stay as they are) and
runs the same check under them. Measured on the lab machine (systemd 257) on 6 December
2026:

- `pids` (`PrivatePIDs=yes`, `ProtectControlGroups=strict`): the program is process 1
  of a process namespace of its own and takes both sockets the service manager hands
  over, although the service manager names it in `LISTEN_PID` by its number outside
  (the program takes what is handed to it when it is process 1 of its namespace:
  no process it starts can be). The collector's limit is read from the unit's memory
  limit (192 MiB), and sign-ins to both engines work. A stop under `PrivatePIDs=yes`
  kills the program at once (`Result=signal`), while a SIGTERM sent to its main
  process alone ends it cleanly; after the kill the engines' sessions are gone, closed
  with the program's connections. The cause was looked for on the lab's systemd 257
  with a unit of one process that ends a third of a second after SIGTERM: without
  `PrivatePIDs=yes` the service manager waits for it; with it the service manager
  sends SIGTERM and SIGKILL at once, unless the unit holds a second process (then it
  waits). With `SendSIGKILL=no` beside `PrivatePIDs=yes` the process ended by itself,
  cleanly, after the unit was already reported stopped. So it is the service
  manager's handling of a one-process unit in a process namespace of its own, not
  the program. A carrier that sets `PrivatePIDs=yes` on this systemd either accepts
  the kill (nothing is stored; the idle sessions were gone in the check, and a
  statement under way may run on at the server until it ends there) or leaves the
  setting out.
- `owned` (the sockets owned by the panel's account, mode 0600, in a folder of mode
  0711): the panel's account is answered; another account, a member of the panel's
  group too, is refused by the system before the program sees it; root is cut off by
  the program's peer check.
- `unixonly` (`RestrictAddressFamilies=AF_UNIX`, `PrivateNetwork=yes`): a sign-in to
  MariaDB over its Unix socket works; a registration naming either engine's TCP port
  on 127.0.0.1 is answered `unreachable`.
- `memory` (`GOMAXPROCS=1`, `GOMEMLIMIT` at 0.8 of `MemoryMax=256M`, `-large-answers
  2`): eight sign-ins asking the largest answers at once: 16 answers, every one whole, in 0.8 s
  (127 MiB in all); peak memory 163.8 MiB, and at the most memory sampled (161 MiB)
  6 tasks; a peak of 6 tasks; no `oom_kill`, no `max`; the service the same process
  throughout, never restarted. Measured again on 14 December 2026 for `v0.1.0-beta.3`
  (the program built from that release's tree): 16 answers, every one whole, in 0.8 s
  (127 MiB in all); peak memory 134.6 MiB, and at the most memory sampled (127 MiB)
  6 tasks; a peak of 7 tasks; no `oom_kill`, no `max`; the same process throughout.

A sign-in to a database on an address the unit does not allow (`IPAddressDeny=`) gets
no answer at all, so the registration ends at whichever bound passes first, both ten
seconds: the driver's on connecting (`502 unreachable`) or the registration's own
(`504 time_limit`); on the lab it was the latter. Nothing reaches the address either way.
