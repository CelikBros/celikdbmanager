// The browser run's harness: it builds and starts the REAL program, makes
// throwaway users and databases in the lab machine's real engines, and drives
// an installed browser. Nothing is mocked.
//
// Guards, taken from the owner's catalogue, entry J (no request to another
// site): the run fails on any request to a host other than the program's own.
// Added here: any Content-Security-Policy violation, any error in the browser
// console except the program's own 4xx answers to API requests (the browser
// logs those by itself), any uncaught page error, any browser dialog, and in
// the stand-alone way any request to the panel's own path (/.celikpanel/) or
// with a window's key. In the panel way: a window's key on any request but a
// fetch of the page's own /api/v1/ and /.celikpanel/, a key or a start code in
// an address, any call to the program's presence route, and any request of
// the door's own address that is not one of the page's embedded files, a
// request under /api/v1/ or one of the door's routes the page uses (panelPath).
// The stand-in panel's page, an origin of its own, is the one other host the
// panel way may load (the page the window is entered from and goes back to).
//
// The panel way (e2e/panel.spec.ts): startPanel builds the program and the
// stand-in door (lab/door) for the lab machine and starts them there with
// lab/door/start.sh, as the panel would; the door serves the built screens,
// and the browser enters a window by posting the door's form from the
// stand-in panel's page.
//
// Where things go:
//   CDM_WEB_WORK   scratch folder for the built program, data folders and logs
//   CDM_WEB_SHOTS  folder for the screenshots
//   CDM_WEB_BROWSER  msedge (default) or chrome
// The lab's own passwords are never read: the run makes its own users with a
// password generated here, which goes to the engines through standard input
// only and is never written to a file.

import { spawn, spawnSync, type ChildProcess } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { cpSync, createWriteStream, existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

import { chromium, type Browser, type BrowserContext, type Locator, type Page } from 'playwright-core';

export const repo = join(dirname(fileURLToPath(import.meta.url)), '..', '..');
export const work = process.env.CDM_WEB_WORK ?? join(tmpdir(), 'cdm-web-work');
export const shots = process.env.CDM_WEB_SHOTS ?? join(work, 'shots');
const LAB = 'CelikDBManager-Lab';
export const PG_PORT = '55432';
export const MARIADB_PORT = '53306';

mkdirSync(work, { recursive: true });
mkdirSync(shots, { recursive: true });

// --- the program ------------------------------------------------------------

let built: string | null = null;
/** The programs this run started that have not ended. */
const running = new Set<ChildProcess>();

export function buildProgram(): string {
  if (built) return built;
  // One program file per run: two runs at once (the walk and the idle wait)
  // must not overwrite a program that is running.
  const exe = join(work, `celikdbmanager-${process.pid}${process.platform === 'win32' ? '.exe' : ''}`);
  const r = spawnSync('go', ['build', '-o', exe, './cmd/celikdbmanager'], { cwd: repo, encoding: 'utf8' });
  if (r.status !== 0) throw new Error(`go build failed: ${r.stderr}`);
  built = exe;
  // The run's own copy goes when the run ends, also when it failed: a program
  // of this run still running is ended first (a file that runs cannot be
  // removed on Windows). Nothing else in the work folder is touched.
  process.once('exit', () => {
    for (const c of running) if (c.exitCode === null && c.signalCode === null) c.kill();
    removeOwn(exe);
  });
  return exe;
}

/**
 * Removes the run's own program file (that one file, never a folder),
 * trying again a bounded number of times while a program just ended still
 * holds it. An exit handler runs no timers: the wait between tries blocks.
 * Still held after the last try, it is left.
 */
function removeOwn(exe: string, tries = 20, waitMs = 100): void {
  const pause = new Int32Array(new SharedArrayBuffer(4));
  for (let i = 0; i < tries; i++) {
    try {
      rmSync(exe, { force: true });
      return;
    } catch {
      Atomics.wait(pause, 0, 0, waitMs);
    }
  }
}

async function freePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const s = createServer();
    s.listen(0, '127.0.0.1', () => {
      const addr = s.address();
      const port = typeof addr === 'object' && addr ? addr.port : 0;
      s.close(() => resolve(port));
    });
    s.on('error', reject);
  });
}

export interface Program {
  base: string;
  port: number;
  /** Everything the program wrote to its output so far. */
  output: () => string;
  /** The one-time setup code: from setup-code.txt in the data directory, or the line the program printed. */
  setupCode: () => string | null;
  /** Where the program keeps the setup code. */
  setupCodeFile: () => string;
  /**
   * The program stops (its port closes with it) and its data stay: requests
   * to its address are refused at the network level until resume().
   */
  halt: () => Promise<void>;
  /** The program starts again on the same address with the same data, as a person starts it again. */
  resume: () => Promise<void>;
  stop: () => Promise<void>;
}

export async function startProgram(name: string): Promise<Program> {
  const exe = buildProgram();
  const port = await freePort();
  const data = join(work, `data-${name}-${Date.now()}`);
  mkdirSync(data, { recursive: true });
  const log = createWriteStream(join(work, `program-${name}.log`));
  let out = '';
  const take = (b: Buffer) => {
    out += b.toString('utf8');
    log.write(b);
  };
  let child: ChildProcess;
  const launch = async () => {
    const from = out.length;
    // The address may be held a moment after the program before ended: the
    // start is tried again for a while.
    const deadline = Date.now() + 30_000;
    for (;;) {
      child = spawn(exe, ['-listen', `127.0.0.1:${port}`, '-data', data], { stdio: ['ignore', 'pipe', 'pipe'] });
      const started = child;
      running.add(started);
      started.once('exit', () => running.delete(started));
      child.stdout?.on('data', take);
      child.stderr?.on('data', take);
      while (!/is running at/.test(out.slice(from))) {
        if (child.exitCode !== null) break;
        if (Date.now() > deadline) throw new Error(`the program did not start: ${out}`);
        await new Promise((r) => setTimeout(r, 100));
      }
      if (/is running at/.test(out.slice(from))) return;
      if (Date.now() > deadline) throw new Error(`the program ended at start: ${out}`);
      await new Promise((r) => setTimeout(r, 500));
    }
  };
  /** Ends the program and waits for its exit. */
  const end = async () => {
    const c = child;
    if (c.exitCode !== null || c.signalCode !== null) return;
    const ended = new Promise<void>((resolve) => c.once('exit', () => resolve()));
    c.kill();
    const timedOut = await Promise.race([ended.then(() => false), new Promise<boolean>((r) => setTimeout(() => r(true), 30_000))]);
    if (timedOut) {
      c.kill('SIGKILL');
      await ended;
    }
  };
  await launch();
  return {
    base: `http://127.0.0.1:${port}`,
    port,
    output: () => out,
    setupCode: () => {
      // The program keeps the code in setup-code.txt in its data directory
      // until setup succeeds; it prints the code itself only to a terminal.
      const file = join(data, 'setup-code.txt');
      if (existsSync(file)) {
        const code = readFileSync(file, 'utf8').trim();
        if (/^[A-Za-z0-9_-]{6,}$/.test(code)) return code;
      }
      const printed = /^Setup code:\s*([A-Za-z0-9_-]{6,})\s*$/m.exec(out);
      return printed ? printed[1]! : null;
    },
    setupCodeFile: () => join(data, 'setup-code.txt'),
    halt: end,
    resume: async () => {
      // A program that still runs is left as it is.
      if (child.exitCode === null && child.signalCode === null) return;
      await launch();
    },
    stop: async () => {
      // On Windows the running program holds its data directory: it can be
      // removed only after the program has exited, so the removal waits for
      // the exit (and says so if the program does not end).
      await end();
      log.end();
      if (existsSync(data)) rmSync(data, { recursive: true, force: true, maxRetries: 10, retryDelay: 200 });
    },
  };
}

// --- the lab's engines ------------------------------------------------------

function lab(args: string[], input: string): string {
  const r = spawnSync('wsl', ['-d', LAB, '-u', 'root', '--exec', ...args], { input, encoding: 'utf8', timeout: 120_000 });
  if (r.status !== 0) throw new Error(`lab command failed (${args[0]}): ${r.stderr || r.stdout}`);
  return r.stdout;
}

const psql = (sql: string) => lab(['/usr/sbin/runuser', '-u', 'postgres', '--', 'psql', '-X', '-p', PG_PORT, '-v', 'ON_ERROR_STOP=1', '-q'], sql);
const mariadb = (sql: string) => lab(['/usr/bin/mariadb', '--default-character-set=utf8mb4'], sql);

export interface Fixture {
  /** The user name and the database name, the same on both engines. */
  name: string;
  password: string;
}

/** Names with spaces, quotes, upper case and other alphabets, as the engines store them. */
export const ODD = {
  schema: 'Özel Şema',
  table: 'Müşteri "Kayıt" Tablosu',
  mixed: 'Mixed Case  Table',
  columns: ['Kimlik', 'Ad Soyad', 'Şehir', "it's", '日本語', 'Ελληνικά'],
};

/**
 * A database's name as a MariaDB database-level grant names that one database
 * alone: "_" and "%" are wildcards at that level, and a backslash makes them
 * plain characters (MariaDB's "GRANT", "Database Privileges"). This is how the
 * panel grants a customer's account; a sign-in bound to a list refuses a grant
 * that is a pattern.
 */
export function grantName(name: string): string {
  return name.replace(/[_%]/g, (c) => `\\${c}`);
}

export function makeFixture(): Fixture {
  const name = `cdmtest_web_${randomBytes(4).toString('hex')}`;
  const password = randomBytes(18).toString('hex');
  psql(`SET client_encoding = 'UTF8';
CREATE ROLE ${name} LOGIN PASSWORD '${password}';
CREATE DATABASE ${name} OWNER ${name} ENCODING 'UTF8' TEMPLATE template0;
\\c ${name}
SET client_encoding = 'UTF8';
SET ROLE ${name};
CREATE TABLE public.items (id integer PRIMARY KEY, name text NOT NULL, note text, big text, data bytea);
INSERT INTO public.items
  SELECT g, 'item ' || lpad(g::text, 3, '0'),
    CASE WHEN g % 5 = 0 THEN NULL WHEN g % 5 = 1 THEN '' ELSE 'note ' || g END,
    CASE WHEN g = 1 THEN repeat('long value ', 600) END,
    CASE WHEN g <= 3 THEN decode(repeat('00ff', 600), 'hex') END
  FROM generate_series(1, 250) AS g;
CREATE VIEW public.items_view AS SELECT id, name FROM public.items WHERE id <= 20;
CREATE SCHEMA "Özel Şema";
CREATE TABLE "Özel Şema"."Müşteri ""Kayıt"" Tablosu" ("Kimlik" integer PRIMARY KEY, "Ad Soyad" text, "Şehir" text, "it's" text, "日本語" text, "Ελληνικά" text);
INSERT INTO "Özel Şema"."Müşteri ""Kayıt"" Tablosu" VALUES (1, 'Ayşe Yılmaz', 'İstanbul', 'O''Brien', 'こんにちは', 'Καλημέρα'), (2, 'Çağrı Öztürk', 'Iğdır', NULL, '', 'Γειά');
CREATE TABLE public."Mixed Case  Table" ("Two  Spaces" text);
INSERT INTO public."Mixed Case  Table" VALUES ('  leading and trailing  ');
ANALYZE public.items;
`);
  mariadb(`CREATE DATABASE \`${name}\` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
CREATE USER '${name}'@'%' IDENTIFIED BY '${password}';
GRANT ALL PRIVILEGES ON \`${grantName(name)}\`.* TO '${name}'@'%';
USE \`${name}\`;
CREATE TABLE items (id INT PRIMARY KEY, name VARCHAR(100) NOT NULL, note VARCHAR(100) NULL, big TEXT NULL, data BLOB NULL);
INSERT INTO items (id, name, note, big, data)
  SELECT seq, CONCAT('item ', LPAD(seq, 3, '0')),
    CASE WHEN seq % 5 = 0 THEN NULL WHEN seq % 5 = 1 THEN '' ELSE CONCAT('note ', seq) END,
    CASE WHEN seq = 1 THEN REPEAT('long value ', 600) END,
    CASE WHEN seq <= 3 THEN UNHEX(REPEAT('00FF', 600)) END
  FROM seq_1_to_250;
CREATE VIEW items_view AS SELECT id, name FROM items WHERE id <= 20;
CREATE TABLE \`Müşteri "Kayıt" Tablosu\` (\`Kimlik\` INT PRIMARY KEY, \`Ad Soyad\` VARCHAR(100), \`Şehir\` VARCHAR(100), \`it's\` VARCHAR(100), \`日本語\` VARCHAR(100), \`Ελληνικά\` VARCHAR(100));
INSERT INTO \`Müşteri "Kayıt" Tablosu\` VALUES (1, 'Ayşe Yılmaz', 'İstanbul', 'O''Brien', 'こんにちは', 'Καλημέρα'), (2, 'Çağrı Öztürk', 'Iğdır', NULL, '', 'Γειά');
CREATE TABLE \`Mixed Case  Table\` (\`Two  Spaces\` VARCHAR(50));
INSERT INTO \`Mixed Case  Table\` VALUES ('  leading and trailing  ');
ANALYZE TABLE items;
`);
  return { name, password };
}

/**
 * Names and values that hold characters which draw nothing or reorder their
 * neighbours, for the review's checks (e2e/review.spec.ts). PostgreSQL only;
 * made in the fixture's own database as its own user, dropped with it.
 */
export const HIDDEN = {
  /** The reviewer's script: it reads as "... WHERE id = 1" and deletes every row. */
  script: 'DELETE FROM public.users /*‮ 1 = di EREHW ⁦*/⁩',
  table: 'us​ers',
  column: 'i​d',
  reversed: 'reports ‮weiv',
  /** 63 bytes, PostgreSQL's longest name. */
  long: 'a_table_whose_name_is_long_enough_to_be_cut_in_the_list_of_name',
  lines: 'first line\nsecond line\nthird line\n‮right to left\nlast line',
};

export function makeHiddenTables(f: Fixture): void {
  const q = (s: string) => `'${s.replace(/'/g, "''")}'`;
  const id = (s: string) => `"${s.replace(/"/g, '""')}"`;
  psql(`SET client_encoding = 'UTF8';
\\c ${f.name}
SET client_encoding = 'UTF8';
SET ROLE ${f.name};
CREATE TABLE public.users (id integer PRIMARY KEY, name text);
INSERT INTO public.users VALUES (1, 'first'), (2, 'second');
CREATE TABLE public.${id(HIDDEN.table)} (${id(HIDDEN.column)} integer PRIMARY KEY, note text);
INSERT INTO public.${id(HIDDEN.table)} VALUES (1, 'one line'), (2, ${q(HIDDEN.lines)}), (3, 'one more line');
CREATE TABLE public.${id(HIDDEN.reversed)} (id integer);
CREATE TABLE public.${id(HIDDEN.long)} (id integer);
`);
}

/** Runs SQL in the fixture's PostgreSQL database as the fixture's own user (another session than the program's). */
export function pgAs(f: Fixture, sql: string): void {
  psql(`SET client_encoding = 'UTF8';\n\\c ${f.name}\nSET client_encoding = 'UTF8';\nSET ROLE ${f.name};\n${sql}\n`);
}

/**
 * A second user on both engines, with the fixture's password, allowed into the
 * fixture's databases: "{fixture}_b". Dropped with the fixture.
 */
export function makeSecondUser(f: Fixture): string {
  if (!/^cdmtest_web_[0-9a-f]{8}$/.test(f.name)) throw new Error('not a fixture');
  const b = `${f.name}_b`;
  psql(`CREATE ROLE ${b} LOGIN PASSWORD '${f.password}';\nGRANT CONNECT ON DATABASE ${f.name} TO ${b};\n`);
  mariadb(`CREATE USER '${b}'@'%' IDENTIFIED BY '${f.password}';\nGRANT SELECT ON \`${grantName(f.name)}\`.* TO '${b}'@'%';\n`);
  return b;
}

/** Runs SQL in the fixture's MariaDB database (dropped with it). */
export function mariadbIn(f: Fixture, sql: string): void {
  if (!/^cdmtest_web_[0-9a-f]{8}$/.test(f.name)) throw new Error('not a fixture database');
  mariadb(`USE \`${f.name}\`;\n${sql}\n`);
}

/** The name of the fixture's second MariaDB database, the one with nothing in it (makeEmptyDatabase). */
export const emptyDatabase = (f: Fixture): string => `${f.name}_e`;

/**
 * A MariaDB database with nothing in it, the fixture's user granted it as it
 * is granted its own: made by the lab's administrator, as the fixture's own
 * database is (the fixture's user may make no database of another name).
 * Dropped by dropEmptyDatabase, and with the fixture.
 */
export function makeEmptyDatabase(f: Fixture): string {
  if (!/^cdmtest_web_[0-9a-f]{8}$/.test(f.name)) throw new Error('not a fixture');
  const db = emptyDatabase(f);
  mariadb(`CREATE DATABASE \`${db}\` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;\nGRANT ALL PRIVILEGES ON \`${grantName(db)}\`.* TO '${f.name}'@'%';\n`);
  return db;
}

/**
 * Drops what makeEmptyDatabase made: the database, then the grant (a grant
 * outlives its database; the user's go with the user at the fixture's end).
 * Safe to call twice: a grant already taken back is no error here.
 */
export function dropEmptyDatabase(f: Fixture): void {
  if (!/^cdmtest_web_[0-9a-f]{8}$/.test(f.name)) throw new Error('not a fixture');
  const db = emptyDatabase(f);
  mariadb(`DROP DATABASE IF EXISTS \`${db}\`;\n`);
  try {
    mariadb(`REVOKE ALL PRIVILEGES ON \`${grantName(db)}\`.* FROM '${f.name}'@'%';\n`);
  } catch (e) {
    // MariaDB's error 1141: there is no such grant.
    if (!/\b1141\b/.test(String(e))) throw e;
  }
}

/** What a query answers in the lab, one value a line: in the fixture's PostgreSQL database as its own user, or in MariaDB as the lab's administrator. */
export function labValue(engine: 'postgresql' | 'mariadb', f: Fixture, sql: string): string {
  if (!/^cdmtest_web_[0-9a-f]{8}$/.test(f.name)) throw new Error('not a fixture');
  if (engine === 'postgresql') {
    return lab(['/usr/sbin/runuser', '-u', 'postgres', '--', 'psql', '-X', '-p', PG_PORT, '-v', 'ON_ERROR_STOP=1', '-q', '-At', '-d', f.name], `SET ROLE ${f.name};\n${sql}\n`).trim();
  }
  return lab(['/usr/bin/mariadb', '--default-character-set=utf8mb4', '--batch', '--skip-column-names'], `${sql}\n`).trim();
}

/**
 * Runs SQL in the lab in the background, in a session of its own (the
 * fixture's PostgreSQL database as its own user, or its MariaDB database): a
 * lock held while the page reads. It ends when its statements end; ended
 * says so.
 */
export function inBackground(engine: 'postgresql' | 'mariadb', f: Fixture, sql: string): { ended: Promise<string> } {
  if (!/^cdmtest_web_[0-9a-f]{8}$/.test(f.name)) throw new Error('not a fixture');
  const args =
    engine === 'postgresql'
      ? ['/usr/sbin/runuser', '-u', 'postgres', '--', 'psql', '-X', '-p', PG_PORT, '-v', 'ON_ERROR_STOP=1', '-q', '-d', f.name]
      : ['/usr/bin/mariadb', '--default-character-set=utf8mb4', f.name];
  const input = engine === 'postgresql' ? `SET ROLE ${f.name};\n${sql}\n` : `${sql}\n`;
  const child = spawn('wsl', ['-d', LAB, '-u', 'root', '--exec', ...args], { stdio: ['pipe', 'pipe', 'pipe'] });
  let out = '';
  child.stdout?.on('data', (b: Buffer) => (out += b.toString('utf8')));
  child.stderr?.on('data', (b: Buffer) => (out += b.toString('utf8')));
  child.stdin?.end(input);
  const ended = new Promise<string>((resolve) => child.once('exit', (code) => resolve(`exit ${code}: ${out}`)));
  return { ended };
}

/** Waits until a lab query's answer matches. */
export async function labUntil(engine: 'postgresql' | 'mariadb', f: Fixture, sql: string, want: RegExp, timeout = 20_000): Promise<void> {
  const deadline = Date.now() + timeout;
  let last = '';
  while (Date.now() < deadline) {
    last = labValue(engine, f, sql);
    if (want.test(last)) return;
    await new Promise((r) => setTimeout(r, 200));
  }
  throw new Error(`the lab answered ${JSON.stringify(last)}, never ${want}`);
}

/** Drops what makeFixture made, and only that; safe to call twice. */
export function dropFixture(f: Fixture | null): string[] {
  const problems: string[] = [];
  if (!f || !/^cdmtest_web_[0-9a-f]{8}$/.test(f.name)) return problems;
  try {
    psql(`DROP DATABASE IF EXISTS ${f.name} WITH (FORCE);\nDROP ROLE IF EXISTS ${f.name}_b;\nDROP ROLE IF EXISTS ${f.name};\n`);
  } catch (e) {
    problems.push(String(e));
  }
  try {
    mariadb(`DROP DATABASE IF EXISTS \`${f.name}\`;\nDROP DATABASE IF EXISTS \`${emptyDatabase(f)}\`;\nDROP USER IF EXISTS '${f.name}_b'@'%';\nDROP USER IF EXISTS '${f.name}'@'%';\n`);
  } catch (e) {
    problems.push(String(e));
  }
  return problems;
}

/** What the lab still holds under the run's prefix (for the final check). */
export function leftovers(): string {
  const pg = lab(['/usr/sbin/runuser', '-u', 'postgres', '--', 'psql', '-X', '-p', PG_PORT, '-qAt'],
    "SELECT 'pg db ' || datname FROM pg_database WHERE datname LIKE 'cdmtest\\_web\\_%' UNION ALL SELECT 'pg role ' || rolname FROM pg_roles WHERE rolname LIKE 'cdmtest\\_web\\_%';\n");
  const my = lab(['/usr/bin/mariadb', '-N'], "SELECT CONCAT('mariadb db ', schema_name) FROM information_schema.schemata WHERE schema_name LIKE 'cdmtest\\_web\\_%' UNION ALL SELECT CONCAT('mariadb user ', user) FROM mysql.user WHERE user LIKE 'cdmtest\\_web\\_%';\n");
  return `${pg}${my}`.trim();
}

// --- the panel way: the program and the stand-in door in the lab ------------

/** A Windows path as the lab machine sees it. */
function labPath(p: string): string {
  return lab(['wslpath', '-a', p.replace(/\\/g, '/')], '').trim();
}

let panelBins: string | null = null;

/**
 * The program and the door, built for the lab machine, start.sh beside them,
 * and the screens' files as the build wrote them (internal/webui/dist: run
 * `npm run build` first) in the folder web, which the door serves: in a folder
 * of the run's work folder.
 */
export function buildPanelBins(): string {
  if (panelBins) return panelBins;
  const dist = join(repo, 'internal', 'webui', 'dist');
  if (!existsSync(join(dist, 'index.html'))) throw new Error('the screens are not built: run npm run build first');
  const dir = join(work, `panel-bin-${process.pid}`);
  mkdirSync(dir, { recursive: true });
  const env = { ...process.env, GOOS: 'linux', GOARCH: 'amd64', CGO_ENABLED: '0' };
  for (const [out, pkg] of [['celikdbmanager', './cmd/celikdbmanager'], ['door', './lab/door']] as const) {
    const r = spawnSync('go', ['build', '-o', join(dir, out), pkg], { cwd: repo, encoding: 'utf8', env });
    if (r.status !== 0) throw new Error(`go build ${pkg} for the lab failed: ${r.stderr}`);
  }
  cpSync(dist, join(dir, 'web'), { recursive: true, filter: (src) => !src.endsWith('.gitkeep') });
  writeFileSync(join(dir, 'start.sh'), readFileSync(join(repo, 'lab', 'door', 'start.sh')));
  panelBins = dir;
  return dir;
}

export interface PanelOptions {
  driver: 'postgresql' | 'mariadb';
  fixture: Fixture;
  /** The sign-in's language as the panel registers it (default en). */
  language?: string;
  /** More databases the panel names beside the fixture's, which is always first (default none). */
  databases?: string[];
  /** The panel user's name the door's state object carries (the door's default when not given). */
  panelUser?: string;
}

/** For the next window only (the door's hook /prepare). */
export interface Prepare {
  database?: string;
  /** The registered idle limit in seconds; the window's own is 120 seconds less. */
  idle?: number;
  language?: string;
  /** How many connections to the database the sign-in may hold (the program's default when not given). */
  connections?: number;
}

/** One window as the door's hook /windows lists it. */
export interface DoorWindow {
  n: number;
  database: string;
  /** The door's code once the window is over, '' while it is open. */
  ended: string;
  /** What ended it: door, page (its end route), hook, start (its code not taken in time), unnamed, stop; '' while open. */
  by: string;
  /** The program's answer to the window's end: 1 when it ended a live sign-in, 0 when none; -1 before. */
  program_end: number;
  /** Its start code was traded for its key. */
  started: boolean;
  state: number;
  activity: number;
  api: number;
  /** Touches of the program the program answered (200), after the window's activity. */
  touches: number;
  /** The program's last answer to a touch: 1 when a live sign-in held the binding, 0 when none; -1 before any. */
  touched: number;
  /** With touched 1: the seconds left of the program's idle limit, restarted by the touch, and of its life; else -1. */
  touch_idle: number;
  touch_life: number;
}

export interface DoorCounts {
  start: number;
  start_refused: number;
  state: number;
  activity: number;
  activity_limited: number;
  end_route: number;
  end_route_ended: number;
  presence_refused: number;
  api: number;
  in_flight_limited: number;
  too_large: number;
  /** Every 404 the door answered: an address the page asked that the door does not serve. */
  not_found: number;
  refused: number;
  touch_failed: number;
}

export interface PanelRun {
  /** The door's address, as the browser opens it, without the last slash. */
  base: string;
  /** The stand-in panel's page's origin, without the last slash. */
  panel: string;
  output: () => string;
  /**
   * Opens a window in this page as the panel does: the page goes to the
   * stand-in panel's page of databases and posts the form to the door's
   * /.celikpanel/enter; the door answers 303 to /#s=<start code>. Returns once
   * the screens' document loaded.
   */
  enter: (page: Page) => Promise<void>;
  /** The address the door's enter answered with (its Location: "/#s=<code>"), as the browser saw it, for the page last entered. */
  lastStart: () => string | null;
  windows: () => Promise<DoorWindow[]>;
  /** The newest window. */
  last: () => Promise<DoorWindow>;
  counts: () => Promise<DoorCounts>;
  /** The door ends window n with a code (default DBM_ENDED_REFUSED); the program's sign-in ends with it. */
  end: (n: number, code?: string) => Promise<void>;
  /** The door ends every window still open. */
  endOpen: () => Promise<void>;
  /** The program ends window n's sign-in on its own; the door keeps the window. */
  endProgram: (n: number) => Promise<void>;
  /**
   * Every window's request is answered as the door answers this code: a
   * passing code with its own status (429 or 503 and Retry-After) and nothing
   * ended; any other with status (default 403), and the window ends. null
   * stops it.
   */
  hold: (code: string | null, status?: number) => Promise<void>;
  /**
   * The next request of any window to path (a part * stands for any one), with
   * method when given, is answered with a hold (the hook /hold-next,
   * lab/door/main.go): sent '1', it is passed on to the program first, the
   * program's answer is dropped and the hold says 1 (X-CelikPanel-Door-Sent);
   * 'none', the same with no such header at all; '0', it is not passed on and
   * the hold says 0. code: a passing code (default DBM_NOT_ANSWERING). words
   * 'en': the hold's sentence in English only, so a page in Turkish has none
   * of its own. Each is taken once; null drops every one that waits.
   */
  holdNext: (h: { path: string; method?: 'GET' | 'POST' | 'PUT' | 'DELETE'; sent: '1' | '0' | 'none'; code?: string; words?: 'en' } | null) => Promise<void>;
  prepare: (p: Prepare) => Promise<void>;
  /**
   * The door's own port closes, every connection to it with it (the hook
   * /port?open=0, lab/door/main.go): the browser's requests to the door are
   * refused at the network level, as when the panel's door stops answering.
   * The windows, the door's clocks and the program stay. Returns once a
   * request from this side gets no answer.
   */
  closePort: () => Promise<void>;
  /** The door listens on the same address again; returns once a request from this side is answered. */
  openPort: () => Promise<void>;
  /** Stops the door (which ends every window) and the program; start.sh removes what it made. */
  stop: () => Promise<void>;
}

/**
 * Starts the program in its panel way and the door in front of it inside the
 * lab, for one connection to the fixture's database on one engine. The
 * fixture's password goes to start.sh in its environment (WSLENV), never on a
 * command line; the door reads it and unsets it. The door's test hooks listen
 * on an address of their own and answer only a request with their header,
 * which this side sends.
 */
export async function startPanel(name: string, o: PanelOptions): Promise<PanelRun> {
  const dir = buildPanelBins();
  const port = await freePort();
  let hooksPort = await freePort();
  while (hooksPort === port) hooksPort = await freePort();
  let panelPort = await freePort();
  while (panelPort === port || panelPort === hooksPort) panelPort = await freePort();
  const values =
    o.driver === 'postgresql'
      ? { via: 'network', host: '127.0.0.1', port: PG_PORT, tls: 'encrypt', user: o.fixture.name, database: o.fixture.name }
      : { via: 'network', host: '127.0.0.1', port: MARIADB_PORT, tls: 'encrypt', user: o.fixture.name };
  const vars: Record<string, string> = {
    CDM_DOOR_DRIVER: o.driver,
    CDM_DOOR_VALUES: JSON.stringify(values),
    CDM_DOOR_SECRET: o.fixture.password,
    CDM_DOOR_DATABASE: o.fixture.name,
    CDM_DOOR_LISTEN: `127.0.0.1:${port}`,
    CDM_DOOR_HOOKS: `127.0.0.1:${hooksPort}`,
    CDM_DOOR_PANEL: `127.0.0.1:${panelPort}`,
    CDM_DOOR_LANGUAGE: o.language ?? 'en',
    CDM_DOOR_NAME: `${o.driver} ${o.fixture.name}`,
  };
  if (o.panelUser !== undefined) vars.CDM_DOOR_PANEL_USER = o.panelUser;
  vars.CDM_DOOR_DATABASES = [o.fixture.name, ...(o.databases ?? [])].join(',');
  const env = { ...process.env, ...vars, WSLENV: [process.env.WSLENV, ...Object.keys(vars).map((k) => `${k}/u`)].filter(Boolean).join(':') };
  const log = createWriteStream(join(work, `panel-${name}.log`));
  let out = '';
  const child = spawn('wsl', ['-d', LAB, '-u', 'root', '--exec', 'bash', labPath(join(dir, 'start.sh')), labPath(dir)], { env, stdio: ['pipe', 'pipe', 'pipe'] });
  const take = (b: Buffer) => {
    const s = b.toString('utf8');
    out += s;
    log.write(s.split(o.fixture.password).join('[the password]'));
  };
  child.stdout?.on('data', take);
  child.stderr?.on('data', take);
  const exited = new Promise<number | null>((resolve) => child.once('exit', (code) => resolve(code)));
  const deadline = Date.now() + 90_000;
  let ready: RegExpExecArray | null = null;
  while (!(ready = /DOOR READY (http:\/\/127\.0\.0\.1:\d+)\/ HOOKS (http:\/\/127\.0\.0\.1:\d+)\/ PANEL (http:\/\/127\.0\.0\.1:\d+)\//.exec(out))) {
    if (child.exitCode !== null) throw new Error(`start.sh ended at start: ${out}`);
    if (Date.now() > deadline) {
      child.stdin?.end();
      throw new Error(`the door did not start: ${out}`);
    }
    await new Promise((r) => setTimeout(r, 100));
  }
  const base = ready[1]!;
  const hooks = ready[2]!;
  const panel = ready[3]!;
  // The door listens inside the lab; its addresses are reached from this side
  // only once the lab forwards them. Nothing returns before a request from
  // here is answered on both.
  const reached = async (what: string, ok: () => Promise<boolean>, ms = 30_000) => {
    const until = Date.now() + ms;
    let last = '';
    while (Date.now() < until) {
      try {
        if (await ok()) return;
        last = 'answered, but not yet as expected';
      } catch (e) {
        last = String((e as { cause?: unknown }).cause ?? e);
      }
      await new Promise((r) => setTimeout(r, 250));
    }
    child.stdin?.end();
    throw new Error(`${what} within ${ms / 1000} s (last: ${last}); start.sh said: ${out}`);
  };
  await reached('the door’s address was not answered from this side', async () => {
    const res = await fetch(`${base}/`, { redirect: 'manual' });
    return res.ok && (await res.text()).includes('<');
  });
  // The hooks answer only a request with their own header (lab/door/main.go).
  const hookHeaders = { 'X-CDM-Door-Hook': '1' };
  await reached('the door’s hooks were not answered from this side', async () => (await fetch(`${hooks}/counts`, { headers: hookHeaders })).ok);
  await reached('the stand-in panel’s page was not answered from this side', async () => (await fetch(`${panel}/databases`)).ok);
  const hook = async (method: string, path: string): Promise<Response> => {
    const res = await fetch(hooks + path, { method, headers: hookHeaders });
    if (!res.ok) throw new Error(`door hook ${path}: ${res.status} ${await res.text()}`);
    return res;
  };
  const windows = async () => (await hook('GET', '/windows')).json() as Promise<DoorWindow[]>;
  let stopped = false;
  let lastStart: string | null = null;
  return {
    base,
    panel,
    output: () => out,
    enter: async (page) => {
      lastStart = null;
      await page.goto(`${panel}/databases`);
      const entered = page.waitForResponse((r) => r.url() === `${base}/.celikpanel/enter` && r.request().method() === 'POST', { timeout: 60_000 });
      const loaded = page.waitForURL((u) => u.origin === base, { timeout: 60_000, waitUntil: 'load' });
      await page.evaluate((action) => {
        const form = document.createElement('form');
        form.method = 'POST';
        form.action = action;
        document.body.appendChild(form);
        form.submit();
      }, `${base}/.celikpanel/enter`);
      const res = await entered;
      if (res.status() !== 303) throw new Error(`the door's enter answered ${res.status()}`);
      lastStart = res.headers().location ?? null;
      await loaded;
      if (new URL(page.url()).pathname !== '/') throw new Error(`the enter led to ${new URL(page.url()).pathname}`);
    },
    lastStart: () => lastStart,
    windows,
    last: async () => {
      const list = await windows();
      const w = list.at(-1);
      if (!w) throw new Error('the door opened no window');
      return w;
    },
    counts: async () => (await hook('GET', '/counts')).json() as Promise<DoorCounts>,
    end: async (n, code = 'DBM_ENDED_REFUSED') => {
      await hook('POST', `/end?n=${n}&code=${encodeURIComponent(code)}`);
    },
    endOpen: async () => {
      for (const w of await windows()) {
        if (w.ended !== '') continue;
        // A window may end on its own meanwhile (the page's end beacon): the hook's 404 says so.
        const res = await fetch(`${hooks}/end?n=${w.n}&code=DBM_ENDED_REFUSED`, { method: 'POST', headers: hookHeaders });
        if (!res.ok && res.status !== 404) throw new Error(`door hook /end: ${res.status} ${await res.text()}`);
      }
    },
    endProgram: async (n) => {
      await hook('POST', `/end-program?n=${n}`);
    },
    hold: async (code, status) => {
      const q = new URLSearchParams();
      if (code !== null) q.set('code', code);
      if (status !== undefined) q.set('status', String(status));
      await hook('POST', `/hold?${q}`);
    },
    holdNext: async (h) => {
      const q = new URLSearchParams();
      if (h !== null) {
        q.set('path', h.path);
        q.set('sent', h.sent);
        if (h.method !== undefined) q.set('method', h.method);
        if (h.code !== undefined) q.set('code', h.code);
        if (h.words !== undefined) q.set('words', h.words);
      }
      await hook('POST', `/hold-next?${q}`);
    },
    prepare: async (p) => {
      const q = new URLSearchParams();
      if (p.database !== undefined) q.set('database', p.database);
      if (p.idle !== undefined) q.set('idle', String(p.idle));
      if (p.language !== undefined) q.set('language', p.language);
      if (p.connections !== undefined) q.set('connections', String(p.connections));
      await hook('POST', `/prepare?${q}`);
    },
    closePort: async () => {
      await hook('POST', '/port?open=0');
      await reached('the door’s port still answered from this side', async () => {
        try {
          await fetch(`${base}/`, { redirect: 'manual', signal: AbortSignal.timeout(3_000) });
          return false;
        } catch {
          return true;
        }
      });
    },
    openPort: async () => {
      await hook('POST', '/port?open=1');
      await reached('the door’s port was not answered again from this side', async () => (await fetch(`${base}/`, { redirect: 'manual' })).ok);
    },
    stop: async () => {
      if (stopped) return;
      stopped = true;
      child.stdin?.end();
      // The timer is released once the stop has ended, so that a run ends
      // when its tests end instead of waiting the timer out.
      let timer: ReturnType<typeof setTimeout> | undefined;
      const code = await Promise.race([exited, new Promise<'late'>((r) => (timer = setTimeout(() => r('late'), 120_000)))]).finally(() => clearTimeout(timer));
      log.end();
      if (code === 'late') {
        child.kill();
        throw new Error(`start.sh did not stop: ${out}`);
      }
      if (code !== 0 || !out.includes('DOOR STOPPED') || !out.includes('start.sh: gone:') || out.includes('STILL THERE')) {
        throw new Error(`start.sh's stop: ${code} ${out}`);
      }
      if (out.includes(o.fixture.password)) throw new Error('start.sh or the door wrote the password');
    },
  };
}

/** Removes the run's lab programs (call once, at the end). */
export function removePanelBins(): void {
  if (panelBins && existsSync(panelBins)) rmSync(panelBins, { recursive: true, force: true });
  panelBins = null;
}

/** The engine sessions the fixture's user has now, as the engine lists them. */
export function fixtureSessions(engine: 'postgresql' | 'mariadb', f: Fixture): number {
  if (!/^cdmtest_web_[0-9a-f]{8}$/.test(f.name)) throw new Error('not a fixture');
  const sql =
    engine === 'postgresql'
      ? `SELECT count(*) FROM pg_stat_activity WHERE usename = '${f.name}';`
      : `SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE USER = '${f.name}';`;
  const answer =
    engine === 'postgresql'
      ? lab(['/usr/sbin/runuser', '-u', 'postgres', '--', 'psql', '-X', '-p', PG_PORT, '-qAt'], `${sql}\n`)
      : lab(['/usr/bin/mariadb', '-N'], `${sql}\n`);
  return Number(answer.trim());
}

/** Ends every engine session of the fixture's user, as the lab's administrator: the program must connect again. */
export function cutFixtureSessions(engine: 'postgresql' | 'mariadb', f: Fixture): void {
  if (!/^cdmtest_web_[0-9a-f]{8}$/.test(f.name)) throw new Error('not a fixture');
  if (engine === 'postgresql') {
    lab(['/usr/sbin/runuser', '-u', 'postgres', '--', 'psql', '-X', '-p', PG_PORT, '-qAt'], `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = '${f.name}';\n`);
    return;
  }
  const kills = lab(['/usr/bin/mariadb', '-N'], `SELECT CONCAT('KILL ', ID, ';') FROM information_schema.PROCESSLIST WHERE USER = '${f.name}';\n`).trim();
  if (!/^(KILL \d+;\s*)*$/.test(kills)) throw new Error('an unexpected list of sessions');
  if (kills === '') return;
  try {
    lab(['/usr/bin/mariadb', '-N', '--force'], `${kills}\n`);
  } catch (e) {
    // A session that ended between the list and its KILL is not an error here.
    if (!/Unknown thread id/.test(String(e))) throw e;
  }
}

/**
 * Gives the fixture's user on one engine another password, as the lab's
 * administrator; the value goes through standard input only. With the
 * fixture's own password it is set back.
 */
export function setFixturePassword(engine: 'postgresql' | 'mariadb', f: Fixture, password: string): void {
  if (!/^cdmtest_web_[0-9a-f]{8}$/.test(f.name) || !/^[0-9a-f]{16,64}$/.test(password)) throw new Error('not a fixture or not a generated password');
  if (engine === 'postgresql') psql(`ALTER ROLE ${f.name} PASSWORD '${password}';\n`);
  else mariadb(`ALTER USER '${f.name}'@'%' IDENTIFIED BY '${password}';\n`);
}

/**
 * Gives the fixture's user a right that reaches beyond its own databases, as
 * the lab's administrator (PostgreSQL: CREATEDB; MariaDB: the global PROCESS
 * right), or takes it back. A sign-in opened afterwards in the panel way is
 * refused.
 */
export function setFixtureReach(engine: 'postgresql' | 'mariadb', f: Fixture, on: boolean): void {
  if (!/^cdmtest_web_[0-9a-f]{8}$/.test(f.name)) throw new Error('not a fixture');
  if (engine === 'postgresql') psql(`ALTER ROLE ${f.name} ${on ? 'CREATEDB' : 'NOCREATEDB'};\n`);
  else mariadb(on ? `GRANT PROCESS ON *.* TO '${f.name}'@'%';\n` : `REVOKE PROCESS ON *.* FROM '${f.name}'@'%';\n`);
}

/**
 * Sets the fixture's user's own limit on connections to the server, as the
 * lab's administrator (PostgreSQL: the role's CONNECTION LIMIT; MariaDB: the
 * account's MAX_USER_CONNECTIONS); null takes the limit away.
 */
export function setFixtureConnectionLimit(engine: 'postgresql' | 'mariadb', f: Fixture, limit: number | null): void {
  if (!/^cdmtest_web_[0-9a-f]{8}$/.test(f.name) || (limit !== null && !(Number.isSafeInteger(limit) && limit > 0))) throw new Error('not a fixture or not a limit');
  if (engine === 'postgresql') psql(`ALTER ROLE ${f.name} CONNECTION LIMIT ${limit ?? -1};\n`);
  else mariadb(`ALTER USER '${f.name}'@'%' WITH MAX_USER_CONNECTIONS ${limit ?? 0};\n`);
}

// --- the browser and its guards -------------------------------------------

export interface Guarded {
  browser: Browser;
  context: BrowserContext;
  page: Page;
  /** Problems seen so far: requests elsewhere, console errors, dialogs, CSP violations, keys where none may go. */
  problems: string[];
  /** Times (ms) at which the page reported presence. */
  presence: number[];
  /** Every request of the program's own host, in order (the panel way reads it). */
  requests: SeenRequest[];
  close: () => Promise<void>;
}

/** One request as the browser sent it: the window's key it carried, or null. */
export interface SeenRequest {
  at: number;
  method: string;
  path: string;
  /** The browser's kind of request: document, script, fetch and so on. */
  type: string;
  key: string | null;
  /** The start code it carried (X-CDM-Start), or null. */
  start: string | null;
  /** The bytes of its body. */
  size: number;
  page: Page | null;
}

/** The paths a window's key may go to (DESIGN: the page's own /api/v1/ and /.celikpanel/). */
export const keyedPath = (path: string): boolean => path.startsWith('/api/v1/') || path.startsWith('/.celikpanel/');

/** The door's routes the page's own code asks (fetch, and the end beacon). */
const DOOR_FETCHED = ['/.celikpanel/start', '/.celikpanel/end', '/.celikpanel/state', '/.celikpanel/activity'];
/** The door's addresses a page of the panel way is navigated to: its enter (the panel page's form), its way back, its ended page, and the screens. */
const DOOR_DOCUMENTS = ['/', '/.celikpanel/enter', '/.celikpanel/back', '/.celikpanel/ended'];

/**
 * What the panel way may ask of the door's own address (ORDER D6): the
 * embedded files of the build (internal/webui/dist), requests under /api/v1/,
 * the door's routes the page uses, and the door's pages as documents; never
 * another path under /api/ or /.celikpanel/, never a source map. A problem's
 * sentence, or null.
 */
export function panelPathProblem(type: string, method: string, path: string): string | null {
  const what = `${type} ${method} ${path}`;
  if (path.endsWith('.map')) return `the panel way asked a source map: ${what}`;
  if (type === 'document') return DOOR_DOCUMENTS.includes(path) ? null : `the panel way navigated to an address that is not the door’s or the screens’: ${what}`;
  if (type === 'fetch' || type === 'xhr' || type === 'ping' || type === 'beacon') {
    if (path.startsWith('/api/v1/') || DOOR_FETCHED.includes(path)) return null;
    return `the panel way asked an address the door does not serve to the page: ${what}`;
  }
  if (path.startsWith('/api/') || path.startsWith('/.celikpanel/')) return `the panel way loaded a door or API address as a file: ${what}`;
  const dist = join(repo, 'internal', 'webui', 'dist');
  const file = join(dist, ...path.split('/').filter((p) => p !== ''));
  if (path === '/' || path.includes('..') || file === join(dist, 'index.html') || !existsSync(file)) return `the panel way loaded a file the build did not embed: ${what}`;
  return null;
}

export async function openBrowser(
  program: { base: string; panel?: string },
  options: { locale?: string; colorScheme?: 'light' | 'dark'; width?: number; height?: number; panel?: boolean } = {},
): Promise<Guarded> {
  const channel = process.env.CDM_WEB_BROWSER ?? 'msedge';
  const locale = options.locale ?? 'en-GB';
  // Without --lang the browser's own formats (a date's toLocaleTimeString()
  // with no locale) follow the machine's language, not the context's locale:
  // a check that the screens use the chosen language's formats, not the
  // browser's, would pass by accident on a machine set to a 24-hour language.
  const browser = await chromium.launch({ channel, headless: true, args: [`--lang=${locale}`] });
  const context = await browser.newContext({
    viewport: { width: options.width ?? 1366, height: options.height ?? 768 },
    locale,
    colorScheme: options.colorScheme ?? 'light',
    baseURL: program.base,
  });
  const problems: string[] = [];
  const presence: number[] = [];
  const requests: SeenRequest[] = [];
  const own = new URL(program.base).host;
  // The stand-in panel's page: in the panel way, a document of it alone.
  const panelHost = options.panel && program.panel ? new URL(program.panel).host : null;

  context.on('request', (r) => {
    const u = new URL(r.url());
    if (u.protocol === 'data:' || u.protocol === 'blob:') return;
    if (panelHost !== null && u.host === panelHost) {
      if (r.resourceType() !== 'document' || u.pathname !== '/databases') problems.push(`a request to the panel’s page that is not its page: ${r.resourceType()} ${r.method()} ${u.pathname}`);
      return;
    }
    if (u.host !== own) problems.push(`request to another host: ${r.method()} ${r.url()}`);
    else if (options.panel) {
      const p = panelPathProblem(r.resourceType(), r.method(), u.pathname);
      if (p !== null) problems.push(p);
    }
    if (u.pathname === '/api/v1/presence') {
      presence.push(Date.now());
      if (options.panel) problems.push('the panel way called the program’s presence route');
    }
    const headers = r.headers();
    const key = headers['x-cdm-window'] ?? null;
    let page: Page | null = null;
    try {
      page = r.frame().page();
    } catch {
      page = null;
    }
    const start = headers['x-cdm-start'] ?? null;
    requests.push({ at: Date.now(), method: r.method(), path: u.pathname, type: r.resourceType(), key, start, size: r.postDataBuffer()?.length ?? 0, page });
    if (!options.panel) {
      if (u.pathname.startsWith('/.celikpanel/')) problems.push(`the stand-alone page called the panel's path: ${r.method()} ${u.pathname}`);
      if (key !== null) problems.push(`the stand-alone page sent a window's key: ${r.method()} ${u.pathname}`);
      if (start !== null) problems.push(`the stand-alone page sent a start code: ${r.method()} ${u.pathname}`);
    } else {
      if (key !== null) {
        if (u.host !== own || !keyedPath(u.pathname) || (r.resourceType() !== 'fetch' && r.resourceType() !== 'xhr')) {
          problems.push(`a window's key on a request it may not go with: ${r.resourceType()} ${r.method()} ${u.pathname}`);
        }
        if (r.url().includes(key)) problems.push('a window’s key appears in an address');
      }
      if (start !== null) {
        if (u.host !== own || u.pathname !== '/.celikpanel/start' || r.method() !== 'POST' || r.resourceType() !== 'fetch') {
          problems.push(`a start code on a request it may not go with: ${r.resourceType()} ${r.method()} ${u.pathname}`);
        }
        if (r.url().includes(start)) problems.push('a start code appears in a request’s address');
      }
    }
    const pageKey = headers['x-cdm-key'];
    if (pageKey && r.url().includes(pageKey)) problems.push('the page key appears in an address');
  });
  // Seen by the page itself: a violation of the program's Content-Security-Policy.
  await context.addInitScript(() => {
    document.addEventListener('securitypolicyviolation', (e) => {
      const w = window as unknown as { __csp?: string[] };
      (w.__csp ??= []).push(`${e.violatedDirective} ${e.blockedURI}`);
    });
  });
  const page = await context.newPage();
  watchPage(page, problems);
  return {
    browser,
    context,
    page,
    problems,
    presence,
    requests,
    close: async () => {
      await context.close().catch(() => undefined);
      await browser.close().catch(() => undefined);
    },
  };
}

/** Another window (tab) of the same browser, with the same guards. */
export async function openWindow(g: Guarded): Promise<Page> {
  const page = await g.context.newPage();
  watchPage(page, g.problems);
  return page;
}

/** What a page shows that a spec must hear of: console errors, page errors, browser dialogs. */
function watchPage(page: Page, problems: string[]): void {
  page.on('console', (m) => {
    if (m.type() !== 'error' && m.type() !== 'warning') return;
    const text = m.text();
    const url = m.location().url ?? '';
    // The browser logs every 4xx answer of fetch by itself; the program
    // answers 4xx on purpose (a wrong password, a confirmation, an engine's
    // refusal), and the door answers 4xx when a window is over. Only those,
    // and only for the API and the door's own paths, are expected.
    if (m.type() === 'error' && /status of 4\d\d/.test(text) && (url.includes('/api/v1/') || url.includes('/.celikpanel/'))) return;
    problems.push(`console ${m.type()}: ${text} ${url}`);
  });
  page.on('pageerror', (e) => problems.push(`page error: ${e.message}`));
  page.on('dialog', (d) => {
    problems.push(`browser dialog: ${d.type()} ${d.message()}`);
    void d.dismiss();
  });
}

/**
 * After a failed test: a new window of the same sign-in, at the start, so the
 * next test begins from a known place instead of from whatever the failure
 * left. The failed test's window is closed first: what its body still awaits
 * fails at once rather than acting on the next test's window. What the failed
 * test saw is not carried into the next one's checks. Use it in an afterEach
 * hook that is given the test context: if (!t.passed) page = await renewPage(g).
 */
export async function renewPage(g: Guarded): Promise<Page> {
  const old = g.page;
  const key = await old.evaluate((k) => sessionStorage.getItem(k), 'cdm.key').catch(() => null);
  await old.close().catch(() => undefined);
  const page = await g.context.newPage();
  // The sign-in is handed over once: a later sign-out in this window is not undone by a reload.
  if (key)
    await page.addInitScript((k) => {
      if (sessionStorage.getItem('cdm.renewed')) return;
      sessionStorage.setItem('cdm.renewed', '1');
      sessionStorage.setItem('cdm.key', k);
    }, key);
  watchPage(page, g.problems);
  g.page = page;
  await page.goto('/').catch(() => undefined);
  await page
    .locator('[data-testid="start"], [data-testid="signin"], [data-testid="setup"]')
    .first()
    .waitFor({ state: 'visible', timeout: 20_000 })
    .catch(() => undefined);
  g.problems.length = 0;
  return page;
}

/**
 * The first screen's setup code, typed only when the screen asks for it. The
 * program asks for it only when a request is not plainly local
 * (internal/core/httpapi/setup.go); the harness's browser reaches it on
 * loopback from the same account, so it is normally not asked.
 */
export async function typeSetupCodeIfAsked(page: Page, program: Program): Promise<void> {
  if ((await page.locator('#setup-code').count()) === 0) return;
  const code = program.setupCode();
  if (!code) throw new Error('the setup code is asked and the program wrote none');
  await page.locator('#setup-code').fill(code);
}

/** The violations the page saw itself; call before the page goes away. */
export async function cspViolations(page: Page): Promise<string[]> {
  return page.evaluate(() => (window as unknown as { __csp?: string[] }).__csp ?? []).catch(() => []);
}

// --- small helpers ------------------------------------------------------------

export async function shot(page: Page, name: string): Promise<void> {
  await page.waitForTimeout(150);
  await page.screenshot({ path: join(shots, `${name}.png`) });
}

/**
 * Chooses the language, the colours or the density in the settings window
 * (from the top bar) and saves them; what is not given stays as it is.
 */
export async function prefs(page: Page, choice: { lang?: 'en' | 'tr'; look?: 'device' | 'light' | 'dark'; density?: 'dense' | 'roomy' }): Promise<void> {
  // While one of the program's windows is open the top bar cannot be reached:
  // the settings are saved as another window of the same browser saves them,
  // and the browser tells this page so (lib/look.ts, followOtherWindows).
  if ((await page.locator('dialog[open]').count()) > 0) {
    await page.evaluate((c) => {
      const keys: Record<string, string> = { lang: 'cdm.lang', look: 'cdm.look', density: 'cdm.density' };
      for (const [k, v] of Object.entries(c)) {
        const key = keys[k]!;
        const value = (k === 'look' && v === 'device') || (k === 'density' && v === 'dense') ? null : (v as string);
        if (value === null) window.localStorage.removeItem(key);
        else window.localStorage.setItem(key, value);
        window.dispatchEvent(new StorageEvent('storage', { key, newValue: value, storageArea: window.localStorage }));
      }
    }, choice);
    if (choice.lang) await page.locator(`html[lang=${css(choice.lang)}]`).waitFor({ state: 'attached' });
    return;
  }
  await page.getByTestId('settings').click();
  const dialog = page.getByTestId('settings-dialog');
  await dialog.waitFor({ state: 'visible' });
  if (choice.lang) await dialog.getByTestId('lang').selectOption(choice.lang);
  if (choice.look) await dialog.getByTestId('look').selectOption(choice.look);
  if (choice.density) await dialog.getByTestId('density').selectOption(choice.density);
  await dialog.getByTestId('settings-save').click();
  await dialog.waitFor({ state: 'detached' });
}

/**
 * Screenshots of what the page shows now in English and Turkish, each in the
 * light and the dark look (name-en-light, name-en-dark, name-tr-dark,
 * name-tr-light); turkish waits for the Turkish text. The page goes back to
 * English and to the device's look.
 */
export async function fourWays(page: Page, name: string, turkish: () => Promise<unknown>): Promise<void> {
  await prefs(page, { look: 'light' });
  await shot(page, `${name}-en-light`);
  await prefs(page, { look: 'dark' });
  await shot(page, `${name}-en-dark`);
  await prefs(page, { lang: 'tr' });
  await turkish();
  await shot(page, `${name}-tr-dark`);
  await prefs(page, { look: 'light' });
  await shot(page, `${name}-tr-light`);
  await prefs(page, { lang: 'en', look: 'device' });
}

/** A CSS string for an attribute selector, any characters included. */
export const css = (value: string) => JSON.stringify(value);

const exact = (s: string) => new RegExp(`^${s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}$`);

/**
 * An element by its test id, outside every hidden part: a document that is
 * not shown stays in the page (it keeps its state), so its parts must not be
 * found.
 */
export const shownId = (page: Page, id: string): Locator => page.locator(`[data-testid=${css(id)}]:not([hidden] *)`);

/** The document shown now. */
export const current = (page: Page): Locator => page.locator('[data-testid="doc"]:not([hidden])');

/** Opens the Connections document from the top bar (or shows it again). */
export async function openConnectionsDoc(page: Page): Promise<void> {
  await page.getByTestId('open-connections').click();
  await shownId(page, 'connections').waitFor({ state: 'visible' });
}

/** The row of a saved connection in the Connections document, by its exact name. */
export const connRow = (page: Page, name: string): Locator =>
  page.getByTestId('conn-row').filter({ has: page.locator('.conn-name', { hasText: exact(name) }) });

/** Picks a saved connection's row and presses Open, Edit or Delete on the toolbar. */
export async function connAct(page: Page, name: string, act: 'open' | 'edit' | 'delete'): Promise<void> {
  if ((await shownId(page, 'connections').count()) === 0) await openConnectionsDoc(page);
  await connRow(page, name).click();
  await shownId(page, `conn-${act}`).click();
}

/**
 * Expands the tree's containers along a path (databases, schemas), each by
 * its twisty, and picks the last one: it is the place a new console opens in.
 * The tree remembers what was expanded, so a container already open is
 * picked by a click on its name.
 */
export async function expandPath(page: Page, path: string[]): Promise<void> {
  for (const [i, name] of path.entries()) {
    const node = page.locator(`[data-testid="tree-container"][data-name=${css(name)}]`).first();
    await node.waitFor({ state: 'visible' });
    if ((await node.getAttribute('aria-expanded')) !== 'true') await node.getByTestId('tree-twisty').click();
    else if (i === path.length - 1) await node.locator('.lb').first().click();
  }
}

/** Opens a table or a view from the tree as a document (a double click), and waits for its rows. */
export async function openRelationDoc(page: Page, name: string): Promise<Locator> {
  const rel = page.locator(`[data-testid="tree-relation"][data-name=${css(name)}]`).first();
  await rel.waitFor({ state: 'visible' });
  await rel.dblclick();
  await current(page).locator('[data-testid="grid"]').waitFor({ state: 'visible' });
  await current(page).locator('[data-testid="grid-loading"]').waitFor({ state: 'detached' }).catch(() => undefined);
  return rel;
}

/** Shows the SQL console already open on the current connection, or opens one. */
export async function toConsole(page: Page): Promise<void> {
  const tab = page.locator('[data-testid="doc-tab"][data-kind="sql"]');
  if ((await tab.count()) > 0) await tab.first().getByRole('tab').click();
  else await page.getByTestId('new-sql').click();
  await current(page).locator('[data-testid="sql-area"]').waitFor({ state: 'visible' });
}

/** Shows the Activity document of the current connection. */
export async function toActivity(page: Page): Promise<void> {
  await page.getByTestId('open-activity').click();
  await current(page).locator('[data-testid="activity-view"]').waitFor({ state: 'visible' });
}

export async function visible(l: Locator, timeout = 20_000): Promise<Locator> {
  await l.first().waitFor({ state: 'visible', timeout });
  return l.first();
}

/** Waits until the locator's text matches. */
export async function textMatches(l: Locator, re: RegExp, timeout = 20_000): Promise<string> {
  const deadline = Date.now() + timeout;
  let last = '';
  while (Date.now() < deadline) {
    last = (await l.first().textContent({ timeout: 2_000 }).catch(() => null)) ?? '';
    if (re.test(last)) return last;
    await new Promise((r) => setTimeout(r, 150));
  }
  throw new Error(`text ${JSON.stringify(last)} never matched ${re}`);
}
