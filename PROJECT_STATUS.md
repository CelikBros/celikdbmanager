# Project status

Kept up to date after every important change (owner's order of 19 December 2026). It says
where the project stands, what was decided and why, what is done, what waits, and what
must be watched. The rules themselves are in `AGENTS.md`; the design and its known limits
in `docs/DRIVER-MODEL.md`; the release procedure in `release/RELEASE.md`; each release's
notes in `docs/`. Where this file and one of those disagree, that file is right and this
one is to be corrected.

Last updated: 19 December 2026, while the fourth release was being made.

## Türkçe özet

- **Ürün:** CelikDBManager, Go ile yazılmış, web ekranları içine gömülü tek bir program.
  Bugün PostgreSQL ve MariaDB veritabanlarını yönetir; tek başına ve CelikPanel içinde
  çalışır. Yayımlanmış son sürüm `v0.1.0-beta.3` (14 Aralık 2026).
- **Şu an yapılan iş:** dördüncü sürüm `v0.1.0-beta.4` hazırlanıyor (sahip 19 Aralık 2026'da
  onayladı). Yalnız ekranları değiştirir: sayfanın "kapalı" gösterdiği bir bağlantının
  programda görünmeden yeniden açılmasına yol açan üç durum kapatıldı.
- **Sürmekte olan ikinci iş:** SQLite için sürücünün altındaki katman. Dört bağımsız
  güvenlik incelemesinden geçti, beşinci düzeltme turunda. Depoda henüz yok; program
  SQLite bağlantısı sunmuyor.
- **Sırada:** SQLite katmanını bitirip depoya almak, sonra SQLite sürücüsünü aşama aşama
  yazmak; programda "yalnız Aç isteği veritabanına giriş yapar" değişikliği; panelin SQLite
  sorusuna yanıtı.
- **Dikkat:** yayımlanmış sürüm asla değiştirilmez; depoda araç, kişi ya da kuruluş adı
  geçmez; denemeler gerçek motorlarda ve kilit alınarak yapılır; imza anahtarı depoya,
  kayda ya da sunucuya girmez; yayın, ana dala birleştirme ve geçmişi yeniden yazma sahibin
  sözüyle olur.

## Where the project stands

- **Released:** `v0.1.0-beta.3` (14 December 2026), tag on `main`. Engines: PostgreSQL and
  MariaDB. Both ways of running work: stand-alone, and behind CelikPanel's door.
  CelikPanel carries `beta.3` in its own releases and ran it behind its real door on
  Debian 13 and Ubuntu 24.04 (its note of 15 December 2026).
- **Being released:** `v0.1.0-beta.4`, approved by the owner on 19 December 2026. Screens
  only; no Go file differs from `beta.3`. Its notes say what was checked.
- **In work, not in the repository yet:** the SQLite layer under the driver.
- **Branches:** work happens on `core/first-program`; `main` holds releases (each release
  is a merge commit carrying the tag, followed by its evidence file).

## What is done

- The contract between the core and the drivers, and the rule that the core names no
  engine (`docs/DRIVER-MODEL.md`).
- Drivers for PostgreSQL and MariaDB, proven by the conformance suite on real engines:
  PostgreSQL 16, 17 and 18, MariaDB 10.11 and 11.8.
- The core: sign-in, saved connections encrypted at rest, sessions, budgets, the SQL
  console, the JSON interface; the statement check that asks before destructive SQL.
- The screens: tree, tabbed object editor, dense grid with row editing, table designer,
  structure tabs, SQL console, export and import of an SQL file (stand-alone way).
- The panel way: start by a ticket, no stored password, the door's holds read by the page.
- Release tools: reproducible build, signed manifest, a carrier's verification, the
  service units of both ways, the lab's install check.
- Three releases (`v0.1.0-beta.1` to `beta.3`), each with notes and independent reviews.
- For `beta.4`: the page sends nothing that could sign in for a connection it shows
  closed; outcomes that are not known (an open, a close, the making of a console's
  session) are said as not known. Five independent reads.

## Decisions and why

Owner's decisions are in `AGENTS.md` with their dates. The technical decisions taken in
the work, with their reasons:

- **One core, one driver per engine; the core asks and never assumes.** A manager for
  several engines stays maintainable only if a new engine cannot tangle what exists.
  Since 15 December 2026: where a new engine shows an assumption of the core, the
  assumption becomes a question every driver answers, proven on real engines.
- **Real engines in every test that decides behaviour.** A mocked database agrees with the
  author, not with the engine. The suite runs on two lab machines.
- **Every change is shown as SQL before it runs; what cannot be told apart is treated as
  destructive.** The person, not the tool, owns the decision to change data.
- **A request without an answer is never said as done or as failed.** It "may or may not
  have run"; the page reads what came of it and never sends the same change again by
  itself. This drove most of the page work of `beta.2` to `beta.4`.
- **The page's rule of `beta.4`:** a request that could sign in is sent only if the
  connection is open on the page at the moment of sending and nothing closed or opened it
  since the request entered. Reason: the program signs in on the first request that needs
  it, so a late request re-opened a closed connection unseen.
- **The cure that belongs in the program (decided, not built):** only the open route
  signs in; every other request answers `not_open` on a closed connection. It removes the
  whole class of defect and lets most of the page's guard go. It changes the program's
  interface, so it is a round of its own.
- **Releases are reproducible, signed by the owner's key, and never changed.** A carrier
  can check what it installs; a mistake is fixed by a new version.
- **Every security-relevant part is read independently, and each fix round again.** The
  reader gets the code, never the author's conclusion. Findings are confirmed by running
  the reader's own failing test before a fix is ordered.
- **Work is judged in a clean copy,** with the manager's own tests and changes made on
  purpose to break one rule each; a helper's report is a claim to be checked.

### SQLite (decided for the layer under the driver)

- **A pure-Go build of the engine, used through its low-level interface.** No C compiler
  in the build, so the tool stays one program built the same way everywhere; the general
  database interface of Go does not give the authorizer, the limits and the settings the
  driver needs.
- **One file per handle, hardened before anything of the file is read;** attaching another
  file, loading extensions and unknown pragmas are refused. A hosting customer must reach
  nothing but that one file.
- **Rules on the path** (unix: who owns and may write the folders, the file and its side
  files; Windows: only the file's own real name on a local drive, nothing that stands for
  another name on the way). Reason: the engine opens its journal and log by name beside
  the file, and one file under two names loses committed rows.
- **One step of the engine cannot be stopped inside the process.** So the driver will run
  each SQLite connection's engine in a worker process and end it when a call outlives its
  limit (planned, at the driver stage). Until then no SQLite driver is registered.
- **Stand-alone first;** CelikPanel was asked on 16 December 2026 whether and when it wants
  SQLite (no answer yet, no hurry).

## In work now

1. **Release `v0.1.0-beta.4`** (`release/RELEASE.md`, steps 1 to 10): the checks on the
   release's head, the notes, the merge into `main` and the tag, two builds that must be
   byte-identical, the lab check of the archive, the evidence file, the signature, the
   carrier's verification, publishing.
2. **SQLite layer, fifth fix round** (after the fourth security review, which found one
   serious point on Windows: names were compared by a rule that is not the file
   system's). Then the manager's own judging, a narrow independent review of the round,
   the design document's section, and the commit.

## Waiting

- The SQLite driver, stage by stage: reading, row changes, structure changes (with the
  shared question "does this engine have comments"), the engine's own pages, transfers by
  the system's own client program, the feature table, the worker process.
- The program round "only the open signs in".
- CelikPanel's answer on SQLite; a note to CelikPanel when `beta.4` is published.
- Left by the notes of each release under "Defects found, left for the next release" and
  in `docs/DRIVER-MODEL.md` under "Known and left".
- Not started: rights screen, backup and restore, packaging and update, MySQL (never run
  against a real server), other systems and architectures.

## To watch

- A published version is never changed and a tag never moved. A release, a merge into
  `main`, a rewrite of history and a forced push need the owner's word each time.
- Nothing in the repository names a tool, a person or an organisation; commits carry the
  account only. No competitor's product name anywhere.
- The private signing key stays outside the repository and is never printed, logged or
  copied to a server. The lab's passwords stay inside the lab machines.
- Lab runs take the lab's lock first, name the lab machine in every command, and leave
  the machine as found. The two lab machines share one host: timing tests need a quiet
  machine, and a timing test that fails once is rerun alone before anything is concluded.
- Other projects' folders are read-only. The shared notes file is the channel to
  CelikPanel; only own notes are written there, and never a secret or a real address.
- Product pages say only what is built, and never call the tool open source.
- The SQLite layer exists only outside the repository until it is committed: its saved
  state is in an untracked folder of the workstation that the workstation's own notes name.
- Work that was cut off (a closed editor, a usage limit) is picked up from this file, the
  workstation's own notes, and the saved folder; nothing is assumed finished that was not
  run again.
