// The browser run's harness: it builds and starts the REAL program, makes
// throwaway users and databases in the lab machine's real engines, and drives
// an installed browser (Edge, or Chrome) with playwright-core. Nothing is
// mocked.
//
// Guards, after the owner's catalogue entry J (bioexamine
// frontend/e2e/disari-istek-yok.spec.ts at commit 13dee051, read here at
// 8a025f26 on 2026-12-04): the run fails on any request to a host other than
// the program's own. Added here: any Content-Security-Policy violation, any
// error in the browser console except the program's own 4xx answers to API
// requests (the browser logs those by itself), any uncaught page error, and any
// browser dialog.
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
import { createWriteStream, existsSync, mkdirSync, readFileSync, rmSync } from 'node:fs';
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

export function buildProgram(): string {
  if (built) return built;
  // One program file per run: two runs at once (the walk and the idle wait)
  // must not overwrite a program that is running.
  const exe = join(work, `celikdbmanager-${process.pid}${process.platform === 'win32' ? '.exe' : ''}`);
  const r = spawnSync('go', ['build', '-o', exe, './cmd/celikdbmanager'], { cwd: repo, encoding: 'utf8' });
  if (r.status !== 0) throw new Error(`go build failed: ${r.stderr}`);
  built = exe;
  return exe;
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
  stop: () => Promise<void>;
}

export async function startProgram(name: string): Promise<Program> {
  const exe = buildProgram();
  const port = await freePort();
  const data = join(work, `data-${name}-${Date.now()}`);
  mkdirSync(data, { recursive: true });
  const log = createWriteStream(join(work, `program-${name}.log`));
  let out = '';
  const child: ChildProcess = spawn(exe, ['-listen', `127.0.0.1:${port}`, '-data', data], { stdio: ['ignore', 'pipe', 'pipe'] });
  const take = (b: Buffer) => {
    out += b.toString('utf8');
    log.write(b);
  };
  child.stdout?.on('data', take);
  child.stderr?.on('data', take);
  const deadline = Date.now() + 30_000;
  while (!/is running at/.test(out)) {
    if (child.exitCode !== null) throw new Error(`the program ended at start: ${out}`);
    if (Date.now() > deadline) throw new Error(`the program did not start: ${out}`);
    await new Promise((r) => setTimeout(r, 100));
  }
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
    stop: async () => {
      // On Windows the running program holds its data directory: it can be
      // removed only after the program has exited, so the removal waits for
      // the exit (and says so if the program does not end).
      if (child.exitCode === null && child.signalCode === null) {
        const ended = new Promise<void>((resolve) => child.once('exit', () => resolve()));
        child.kill();
        const timedOut = await Promise.race([ended.then(() => false), new Promise<boolean>((r) => setTimeout(() => r(true), 30_000))]);
        if (timedOut) {
          child.kill('SIGKILL');
          await ended;
        }
      }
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
GRANT ALL PRIVILEGES ON \`${name}\`.* TO '${name}'@'%';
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
  mariadb(`CREATE USER '${b}'@'%' IDENTIFIED BY '${f.password}';\nGRANT SELECT ON \`${f.name}\`.* TO '${b}'@'%';\n`);
  return b;
}

/** Runs SQL in the fixture's MariaDB database (dropped with it). */
export function mariadbIn(f: Fixture, sql: string): void {
  if (!/^cdmtest_web_[0-9a-f]{8}$/.test(f.name)) throw new Error('not a fixture database');
  mariadb(`USE \`${f.name}\`;\n${sql}\n`);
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
    mariadb(`DROP DATABASE IF EXISTS \`${f.name}\`;\nDROP USER IF EXISTS '${f.name}_b'@'%';\nDROP USER IF EXISTS '${f.name}'@'%';\n`);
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

// --- the browser and its guards -------------------------------------------

export interface Guarded {
  browser: Browser;
  context: BrowserContext;
  page: Page;
  /** Problems seen so far: requests elsewhere, console errors, dialogs, CSP violations. */
  problems: string[];
  /** Times (ms) at which the page reported presence. */
  presence: number[];
  /** Times (ms) of the person's own input, as the spec made it. */
  close: () => Promise<void>;
}

export async function openBrowser(program: Program, options: { locale?: string; colorScheme?: 'light' | 'dark'; width?: number; height?: number } = {}): Promise<Guarded> {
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
  const own = new URL(program.base).host;

  context.on('request', (r) => {
    const u = new URL(r.url());
    if (u.protocol === 'data:' || u.protocol === 'blob:') return;
    if (u.host !== own) problems.push(`request to another host: ${r.method()} ${r.url()}`);
    if (u.pathname === '/api/v1/presence') presence.push(Date.now());
    for (const [k, v] of Object.entries(r.headers())) {
      if (k.toLowerCase() === 'x-cdm-key' && r.url().includes(v)) problems.push('the page key appears in an address');
    }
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
    close: async () => {
      await context.close().catch(() => undefined);
      await browser.close().catch(() => undefined);
    },
  };
}

/** What a page shows that a spec must hear of: console errors, page errors, browser dialogs. */
function watchPage(page: Page, problems: string[]): void {
  page.on('console', (m) => {
    if (m.type() !== 'error' && m.type() !== 'warning') return;
    const text = m.text();
    const url = m.location().url ?? '';
    // The browser logs every 4xx answer of fetch by itself; the program
    // answers 4xx on purpose (a wrong password, a confirmation, an engine's
    // refusal). Only those, and only for the API, are expected.
    if (m.type() === 'error' && /status of 4\d\d/.test(text) && url.includes('/api/v1/')) return;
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
