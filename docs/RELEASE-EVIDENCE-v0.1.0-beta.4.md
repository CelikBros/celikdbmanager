# CelikDBManager v0.1.0-beta.4: evidence written after the tag

The notes of this release (`docs/RELEASE-NOTES-v0.1.0-beta.4.md`) are in the tagged
commit. This file holds what could be known only after the tag: the tagged commit, the
archives of the two builds, and what the release's own archive showed on the lab
(`release/RELEASE.md`, steps 4 to 7). It was committed after the tag.

## The tag and the archive

- Tag `v0.1.0-beta.4`, commit `555f3f0b8d0590fd701d74e45c3c62c2d3ddc81c` (the merge of the
  release's work into `main`). Its tree is the tree of commit `a674109`, the work with
  the notes; the checks the notes name ran on the tree of
  `5fede943ef4c74f8ef05f47ac524ffea61a7e675`, which differs from it only by the notes and
  by the lines of the README and of the design document that name the release.
- Archive: `celikdbmanager-v0.1.0-beta.4-linux-amd64.tar.gz`, 6,473,196 bytes.
- Archive SHA-256, first build:
  `4de5fbdb9ebc610c688063d9b1f5dcbd2a6e2d6d4b2d0584efe726d188577e80`; second build, in
  another fresh clone and another folder of the same computer:
  `4de5fbdb9ebc610c688063d9b1f5dcbd2a6e2d6d4b2d0584efe726d188577e80`. The two archives
  and the two manifests are byte for byte the same.
- The signing step built the commit a third time, compared, and only then signed the
  manifest with the owner's key; the published files pass `release-verify` with the
  public key of the repository (`release/signing-key.pem`, SHA-256
  `a1a75e590cfeeafcd497fb6f007f7087860e2062ae0076ab73af2151bf16324b`).
- Toolchains: Go 1.27.1, Node v24.18.0, npm 11.16.0.

## The lab check of the release's own archive

On lab machine 1 (Debian 13, PostgreSQL 17.12, MariaDB 11.8.9, all from the system's own
packages), on 19 December 2026, with the archive of the first build:

- `release/lab/service-check.sh DIR v0.1.0-beta.4 idle` verified the archive as a carrier
  would (for this check under a throwaway key, removed afterwards; the owner's signature
  was made after the check), installed the program and the stand-alone unit as the unit's
  header says, started it, showed what its sandbox holds, and drove the program: the
  first setup, a connection to each engine over the network and over its socket,
  sign-out, sign-in, an export and an import on each engine, each answered
  `client_blocked` with no client program run, no job left working and nothing left
  behind, and the idle end (signed out after 15 minutes and 1 second untouched). It
  showed that a unit with the same sandbox cannot start a shell, and removed everything
  it made.
- `release/lab/panel-service-check.sh DIR`, with the archive's own program and its three
  units of the panel way, started them, tried both sockets from three accounts,
  registered sign-ins to both engines and used them through the HTTP socket, and drove the
  largest answers from 5 sign-ins at once, 3 rounds: 30 answers, every one whole, in
  2.1 s; peak memory 180.9 MiB under `MemoryMax=256M`, 10 tasks, no `oom_kill`, no `max`,
  the service the same process throughout. It removed everything it made.
- The peak differs from run to run with the same program code: 191.6 MiB with the
  archive of `v0.1.0-beta.3`. All are under the limit with no memory event.
- Nothing was left on the lab machine: no account, no unit, no file under `/tmp`, no
  database or role beyond the lab's standing test database.

## Not checked with the release's own archive

- The screens of the archive in a browser: the browser tests ran with the program built
  from the release's tree (the notes), not with the archive's own program. The archive's
  `screens/` are checked by the build to be exactly the files its program embeds.
- Lab machine 2 (Ubuntu 24.04) and its engines: not run for this release (the notes).
- The archive behind CelikPanel's real door: the panel's own delivery checks the two
  together.

## Commands run

- `release/build.sh v0.1.0-beta.4 ../out`, twice, in two fresh clones of the tagged
  commit
- `release/lab/service-check.sh DIR v0.1.0-beta.4 idle` and
  `release/lab/panel-service-check.sh DIR` inside lab machine 1
- `go run ./release/cmd/release-tool sign ...` and `release-verify`, as
  `release/RELEASE.md` says
