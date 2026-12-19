# Project instructions

CelikDBManager is one program written in Go, with its web screens built in, that manages
databases of several engines. It runs on its own (a person starts it and adds connections)
and, later, inside CelikPanel (the panel starts it for a signed-in person). One code base
serves both.

Source of these rules: the project start brief of 3 December 2026 and the owner's messages.
The owner's word always comes first.

## Owner decisions

- 2026-12-03: the project and its repository are named `celikdbmanager`
  (`github.com/CelikBros/celikdbmanager`); the product is written "CelikDBManager".
- 2026-12-03: the repository was created public, with the GNU GPL version 3 as its licence.
- 2026-12-06: the licence is changed to the owner's own terms (`LICENSE`). The source
  stays public. The owner's last word that day: the tool may never be changed; its code
  may not be used elsewhere; it may not be sold; it may be used free of charge and given
  on free of charge (unmodified, with its licence, also beside a paid service).
  These terms are not an open-source licence, so the product's pages say "the source is
  public" and state the terms, and never call the tool open source. What was published
  under the GPL before that day stays under it for those who took it.
- 2026-12-03: the technologies are approved: the program in Go; the web screens in React
  and TypeScript, built into the program; no PHP.
- 2026-12-03: the tool must be usable inside CelikPanel. Every design choice is checked
  against that: it must work behind the panel on an address of its own, sign in by a ticket
  the panel hands over, and store no password there.
- First engines: MariaDB / MySQL and PostgreSQL, then SQLite as the third.
- 2026-12-15: the main engines, in their order of importance: PostgreSQL, MariaDB,
  SQLite. Engines added later must fit in without tangling what exists. A new engine
  adds nothing of its own to the core. Where it shows that the core assumed something,
  that assumption becomes a general question asked of every engine. This replaces the
  earlier wording "a new engine ... with no change to the core".
- 2026-12-03: proving a driver on one version of its engine is enough for now, on Debian or
  Ubuntu with the system's own packages. Other versions and other Linux systems come later.
- 2026-12-06: a second lab machine (Ubuntu 24.04) is approved, to prove the drivers on
  the other versions CelikPanel's first beta meets as well: PostgreSQL 16 and 18,
  MariaDB 10.11.
- 2026-12-06: the tool is part of CelikPanel's first beta. This replaces the earlier rule
  "nothing of this tool enters CelikPanel before CelikPanel's first beta". The panel's
  side is separate work in CelikPanel's own repository.
- 2026-12-03: there is always a free version, and the tool is free now. A paid edition
  beside it may come later; nothing of it is decided or built, so nothing of it is written
  on the product's pages.
- 2026-12-04: the owner rejected the first screens' design. 2026-12-05: the screens are
  dense and professional, built like the desktop database managers people work in all day:
  one tree on the left down to a table's parts, one tabbed editor per open object on the
  right, a dense data grid. The dense layout is the default; a roomier layout of the same
  structure can be chosen in the settings. This replaces the earlier rule "simple screens:
  no extra filters, tabs or views".
- 2026-12-05: in stand-alone mode the program's own password stays. It guards the saved
  connections and is the key their stored passwords are encrypted with.
- 2026-12-05: the one-time setup code of the first run is asked only when the program can
  be reached from another computer. Reached only from its own computer, the first screen
  asks for the password to be chosen and for no code.
- 2026-12-05: the tool is to be ready in time for CelikPanel's first beta, as fast as
  possible. What the panel needs of the tool first comes before everything else.
- 2026-12-19: a person makes and changes nothing by typing SQL. Everything of everyday
  database work has its place on the screens; the SQL console stands beside them and is
  never the only way to do a thing. Closing the screens' gaps against this rule comes
  before the SQLite driver.

## How to work with the owner

- Replies to the owner: plain Turkish, one or two decisions at a time, no internal code
  names. Everything else (code, comments, commits, documents) is in English.
- Product texts exist in English and Turkish, always both.
- 2026-12-04, a firm order: the main session is the manager. It plans, hands the sub-work
  to helpers, checks what comes back and approves or rejects it. Research may be handed
  to a helper as well; the final evaluation is always the main session's own. Which
  helper does which work is written in the workstation's own notes, not here.
- 2026-12-05: no tool, person or organisation is named anywhere in the repository: not
  in a file, a file name or a commit message. Commits carry the GitHub account only.
- When the owner is away, keep working. Wait only for a question that truly needs him.
- Leave nothing behind: no stray files, branches or test machines.
- 2026-12-19: the project's state, the technical decisions and their reasons, the finished
  and the waiting work and the points to watch are kept in `PROJECT_STATUS.md`, brought up
  to date after every important change.
- Before building a common system (update, licence, website, operation guidance, skins and
  the like), read the owner's shared catalogue of proven systems and start from what is
  there. Other projects' folders are read-only. No secret, key, real server address or
  personal data crosses from one project to another.

## Architecture rules

Read `docs/DRIVER-MODEL.md` before changing anything under `internal/engine`.

- One core, one driver per engine. The core never names an engine: it does not import a
  driver package and does not compare an engine's identifier. What a screen shows comes
  from what the connected engine's driver says it can do.
- The tool does not pretend engines are the same and does not shrink to what all of them
  share. A feature is one of three: the same for every engine (the core owns it); the same
  idea done differently (the driver answers through the contract); only this engine has it
  (the driver adds its own page). No greyed-out placeholder for what an engine lacks.
- A new engine is a new driver that passes the conformance suite. It adds nothing of its
  own to the core. Where it shows that the core or the suite assumed something (that
  every engine has comments, users, a password, a network address), the assumption
  becomes a general question that every driver answers, the earlier ones too, with both
  answers proven on real engines. The core still names no engine.
- The core assumes nothing; it asks. Every part of a shared screen (a box, a column, a
  button, a tab) is tied to one of three: what every engine must have, a named question
  the driver answered, or a field the driver itself described. A part tied to none of
  them does not stay on a shared screen.
- Which way a difference is carried: an idea that means the same in most engines is a
  shared question; an engine's own choice is a field its driver describes, with no
  change to the core; work only one engine has is that driver's own page.
- "This engine does not have it" is an answer like any other: the screens leave the thing
  out, a request for it is refused in plain words, and the feature table says so.
- The conformance suite runs against real engines in the supported versions. No mocked
  database for anything that decides behaviour.
- The feature-by-engine table is generated from the drivers' own answers. Never edit it by
  hand.
- Each engine's own documentation is the authority. Where it was read, cite it in the code's
  comments.
- Backup and restore are done by each engine's own tool. No dump format of our own. Restore
  is into the same engine; moving data between engines is a different feature and is never
  called restore.

## Security rules, from the first commit

- The tool signs in to a database as the person's own database user and asks for nothing
  higher.
- Every change is shown as SQL before it runs, and the SQL shown is the SQL that runs.
- Destructive statements (drop, truncate, delete or update without a condition) ask in the
  tool's own confirmation window, never the browser's. A check that cannot tell what a
  statement does treats it as destructive.
- Every query has a time limit and a row limit. An idle sign-in ends; an open window alone
  must not keep it alive.
- No password or key in a log, a URL or an error.
- The tool's pages load nothing from other sites.
- Stored connection passwords (stand-alone mode only) are encrypted at rest with a key the
  person holds. Inside CelikPanel the tool stores no password at all.
- Every security-relevant part gets an independent review before a release, and its fix
  round gets a second one. The reviewer is given the code, never the author's conclusion.

## Product rules

- No competitor's product name appears in anything that is ours: names, identifiers,
  classes, comments, site texts.
- Say plainly what the product does. Never write what is undecided or promised for later.
- Dense, professional screens: a tree on the left (server, database, schema where the
  engine has one, groups by kind with their counts, a table's parts), a tabbed editor per
  open object on the right, several objects open at a time, toolbars and status lines, a
  dense grid. Small type and thin rows by default; a roomier layout of the same structure
  is a setting. A tab or a tree group exists only where the connected engine has that thing.
- A problem and its fix are shown together. Lists refresh by themselves. Settings are saved
  with an explicit Save. Every operation shows its progress and its result. No browser
  dialogs.
- Take the structure of proven tools where it serves the person. The look, the icons and
  the wording are our own; no other product's assets or texts are used. Find what is
  missing or clumsy in older tools and make it safer and faster.
- Security and stability before freedom. Official distribution packages only.
- The first version does not include: diagrams, replication, scheduled jobs, moving data
  between engines, engines beyond the first three.

## Türkçe özet

CelikDBManager, birden çok veritabanı motorunu yöneten, Go ile yazılmış tek bir programdır.
Sahibe yanıtlar sade Türkçe ve her seferinde bir iki kararla verilir; geri kalan her şey
İngilizcedir. Çekirdek hiçbir motorun adını bilmez; her motorun kendi sürücüsü vardır ve
ekranlar sürücünün "yapabilirim" dediğine göre kurulur. Ana motorlar önem sırasıyla
PostgreSQL, MariaDB ve SQLite'tır. Yeni motor ortak kısma kendine özel hiçbir şey eklemez;
ortak kısmın bir varsayımını ortaya çıkarırsa, o varsayım bütün motorlara sorulan genel bir
soruya çevrilir. Ekranlar yoğun ve profesyoneldir:
solda ağaç, sağda sekmeli nesne düzenleyici; görünüş ve metinler bize aittir. Denemeler
gerçek motorlarda yapılır.
Her değişiklik çalışmadan önce SQL olarak gösterilir; silen işlemler programın kendi onay
penceresinde sorulur; parola hiçbir kayda, adrese ya da hata metnine yazılmaz. Rakip ürün adı
bizim hiçbir metnimizde geçmez. Ürün sayfalarında yalnız yapılan iş yazılır.
