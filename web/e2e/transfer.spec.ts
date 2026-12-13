// Exports and imports on the screens, checked in an installed browser against
// the real program and the lab's real PostgreSQL and MariaDB. An export and an
// import run the engines' own client programs, which the lab machine has: the
// program is built for the lab and started there in its stand-alone way
// (e2e/standalone.sh), and the browser reaches it through the lab's
// forwarding of its loopback address.
//
// What is checked, on both engines: the entries on a database in the tree; an
// export of a table with its rows, downloaded by the browser (no window of
// ours) and its content read; the job found again in the jobs list after a
// reload, its tab rebuilt from the job alone, and removed; an import into an
// emptied database, asked in the tool's own window that names the database,
// the file and the plan, sent with the plan's confirmation, done, the rows
// there and the tree read again by itself; a refused file, every reason with
// its line, nothing ran and nothing offered to run; a file with code, the
// caution shown before the run and in the window; a sleeping import stopped
// (asked first where the engine keeps what ran), cancelled, and nothing left
// running on the server; no run without a ready plan (a job without its plan
// offers none, a confirmation that is not the plan's runs nothing and says
// so, and a run that got no answer offers nothing until the job is read
// again); a user whose rights reach beyond the database refused with those
// rights named; on one engine, what the page does around a job (a file checked
// before it is sent, the sending said as itself and stopped, the file named as
// the job holds it, the confirmation window held to the reading it was opened
// with, an export's file fetched with a stop of its own and saved under a name
// by the page's rule, the jobs list reading only while shown, a stop not
// confirmed said as its own end) and the program's limits on jobs that work at
// once and on jobs kept, each with its fix. Screenshots of each screen in each state, in English and
// Turkish, in the dense and the roomy layout. Run with `npm run e2e` after
// `npm run build`.

import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { readFileSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:net';
import { join } from 'node:path';
import { after, afterEach, before, describe, test } from 'node:test';

import type { Locator, Page, Request, Response, Route } from 'playwright-core';

import { en } from '../src/i18n/en.ts';
import { tr } from '../src/i18n/tr.ts';

import {
  buildPanelBins,
  connAct,
  css,
  cspViolations,
  current,
  dropFixture,
  expandPath,
  labUntil,
  labValue,
  leftovers,
  makeFixture,
  mariadbIn,
  MARIADB_PORT,
  openBrowser,
  PG_PORT,
  pgAs,
  prefs,
  removePanelBins,
  renewPage,
  repo,
  setFixtureReach,
  shot,
  shownId,
  textMatches,
  visible,
  work,
  type Fixture,
  type Guarded,
} from './harness.ts';

/** A text of the page's own, as a pattern matched anywhere. */
const ownText = (text: string) => new RegExp(text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'));

// The lab machine, always named in full: a call without its name would start another machine.
const LAB = 'CelikDBManager-Lab';
const ADMIN_PASSWORD = `transfer-${Math.random().toString(36).slice(2)}-admin-password`;

interface Engine {
  id: 'postgresql' | 'mariadb';
  label: string;
  conn: string;
  /** Where the tree lists the fixture's tables. */
  home: (f: Fixture) => string[];
}

const PG: Engine = { id: 'postgresql', label: 'PostgreSQL', conn: 'PG transfer', home: (f) => [f.name, 'public'] };
const MDB: Engine = { id: 'mariadb', label: 'MariaDB', conn: 'MariaDB transfer', home: (f) => [f.name] };

let lab: StandAlone | null = null;
let fixture: Fixture | null = null;
let g: Guarded;
let page: Page;
let reached: Engine | null = null;

const f = (): Fixture => {
  assert.ok(fixture);
  return fixture;
};

// --- the program in the lab ------------------------------------------------------

interface StandAlone {
  base: string;
  setupCode: string;
  stop: () => Promise<void>;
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

/** A Windows path as the lab machine sees it. */
function labPath(p: string): string {
  const r = spawnSync('wsl.exe', ['-d', LAB, '-u', 'root', '--exec', 'wslpath', '-a', p.replace(/\\/g, '/')], { encoding: 'utf8', timeout: 60_000 });
  if (r.status !== 0) throw new Error(`wslpath: ${r.stderr || r.stdout}`);
  return r.stdout.trim();
}

/** Starts the program built for the lab, in its stand-alone way, inside the lab (e2e/standalone.sh). */
async function startStandAlone(): Promise<StandAlone> {
  const dir = buildPanelBins();
  const port = await freePort();
  const script = join(repo, 'web', 'e2e', 'standalone.sh');
  let out = '';
  const child = spawn('wsl.exe', ['-d', LAB, '-u', 'root', '--exec', 'bash', labPath(script), labPath(join(dir, 'celikdbmanager')), String(port)], {
    stdio: ['pipe', 'pipe', 'pipe'],
  });
  child.stdout?.on('data', (b: Buffer) => (out += b.toString('utf8')));
  child.stderr?.on('data', (b: Buffer) => (out += b.toString('utf8')));
  const exited = new Promise<number | null>((resolve) => child.once('exit', (code) => resolve(code)));
  // The setup code is never written to the run's log.
  const said = () => out.replace(/SETUP CODE \S+/g, 'SETUP CODE [not logged]');
  const deadline = Date.now() + 90_000;
  let ready: RegExpExecArray | null = null;
  while (!(ready = /STANDALONE READY (http:\/\/127\.0\.0\.1:\d+)\/\r?\nSETUP CODE ([A-Za-z0-9_-]{6,})\r?\n/.exec(out))) {
    if (child.exitCode !== null) throw new Error(`standalone.sh ended at start: ${said()}`);
    if (Date.now() > deadline) {
      child.stdin?.end();
      throw new Error(`the program did not start in the lab: ${said()}`);
    }
    await new Promise((r) => setTimeout(r, 100));
  }
  const base = ready[1]!;
  const setupCode = ready[2]!;
  // The program listens inside the lab; its address is reached from this side once the lab forwards it.
  const until = Date.now() + 30_000;
  for (;;) {
    try {
      const res = await fetch(`${base}/`, { redirect: 'manual' });
      if (res.ok) break;
    } catch {
      // not yet forwarded
    }
    if (Date.now() > until) {
      child.stdin?.end();
      throw new Error(`the program's address was not answered from this side: ${said()}`);
    }
    await new Promise((r) => setTimeout(r, 250));
  }
  let stopped = false;
  return {
    base,
    setupCode,
    stop: async () => {
      if (stopped) return;
      stopped = true;
      child.stdin?.end();
      // The timer is released once the stop has ended, so that a run ends
      // when its tests end instead of waiting the timer out.
      let timer: ReturnType<typeof setTimeout> | undefined;
      const code = await Promise.race([exited, new Promise<'late'>((r) => (timer = setTimeout(() => r('late'), 120_000)))]).finally(() => clearTimeout(timer));
      writeFileSync(join(work, 'transfer-standalone.log'), said());
      if (code === 'late') {
        child.kill();
        throw new Error(`standalone.sh did not stop: ${said()}`);
      }
      if (code !== 0 || !out.includes('standalone.sh: gone:') || out.includes('STILL THERE')) throw new Error(`standalone.sh's stop: ${code} ${said()}`);
    },
  };
}

// --- the lab's side of the checks ------------------------------------------------------

/** One value from the lab: in the fixture's PostgreSQL database as its user, or in MariaDB as the lab's administrator. */
function value(e: Engine, pgSql: string, mariaSql: string): string {
  return labValue(e.id, f(), e === PG ? pgSql : mariaSql);
}

/** Whether a table of that name is in the fixture's database (PostgreSQL: its public schema). */
function hasTable(e: Engine, name: string): boolean {
  return (
    value(
      e,
      `SELECT count(*) FROM pg_catalog.pg_tables WHERE schemaname = 'public' AND tablename = '${name}';`,
      `SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = '${f().name}' AND TABLE_NAME = '${name}';`,
    ) !== '0'
  );
}

/** The fixture's database emptied of what the fixture and these tests made. */
function empty(e: Engine): void {
  if (e === PG) {
    pgAs(
      f(),
      `DROP VIEW IF EXISTS public.items_view;
DROP TABLE IF EXISTS public.items, public."Mixed Case  Table", public.marker, public.t, public.t1, public.t2, public.plain_table CASCADE;
DROP SCHEMA IF EXISTS "Özel Şema" CASCADE;
DROP FUNCTION IF EXISTS public.cdm_double(integer);`,
    );
  } else {
    mariadbIn(
      f(),
      `DROP VIEW IF EXISTS items_view;
DROP TABLE IF EXISTS items, \`Müşteri "Kayıt" Tablosu\`, \`Mixed Case  Table\`, marker, t, plain_table;
DROP FUNCTION IF EXISTS cdm_double;`,
    );
  }
}

/** The import's statement that sleeps, as the engine lists it while it runs. */
function sleeping(e: Engine): string {
  return value(
    e,
    `SELECT count(*) FROM pg_catalog.pg_stat_activity WHERE usename = '${f().name}' AND state = 'active' AND query LIKE '%pg_sleep(600)%' AND pid <> pg_backend_pid();`,
    `SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE USER = '${f().name}' AND INFO LIKE '%SLEEP(600)%';`,
  );
}

// --- the page --------------------------------------------------------------------------

const byId = (id: string): Locator => shownId(page, id);
const inDoc = (id: string): Locator => current(page).locator(`[data-testid=${css(id)}]`);
const view = (): Locator => inDoc('transfer-view');

/** The test's own pages (the first, and each one renewPage gives after a failure). */
const ours = new WeakSet<Page>();
/** Requests of the test's own pages to anything but the program's address (blob: and data: aside). */
const offOrigin: string[] = [];

/** The last answer the program gave the page for each job, as it came. */
type JobAnswer = { plan?: { args?: unknown; env?: unknown } | null };
const answers = new Map<string, JobAnswer>();

/**
 * The plan's arguments and environment as shown in a place (the tab, the
 * confirmation window): each one a piece of its own, the same pieces in the
 * same order as the program's answer, an argument with blanks inside still
 * one piece, and their text not run together.
 */
async function piecesApart(scope: Locator, id: string, label: string) {
  // The answer is kept as it is read (the context's response listener): given a moment.
  for (let i = 0; i < 50 && !answers.get(id)?.plan; i++) await page.waitForTimeout(100);
  const plan = answers.get(id)?.plan;
  assert.ok(plan && Array.isArray(plan.args) && Array.isArray(plan.env), `${label}: the program's answer holds the plan`);
  const args = plan.args as string[];
  const env = plan.env as string[];
  assert.ok(args.length > 1, `${label}: the plan has several arguments (${args.length})`);
  const facts = scope.getByTestId('xfer-plan-facts');
  assert.deepEqual(await facts.getByTestId('xfer-arg').allInnerTexts(), args, `${label}: each argument a piece of its own`);
  assert.deepEqual(await facts.getByTestId('xfer-env-entry').allInnerTexts(), env, `${label}: each environment entry a piece of its own`);
  const shown = await facts.getByTestId('xfer-args').innerText();
  for (let i = 1; i < args.length; i++) {
    assert.ok(!shown.includes(args[i - 1]! + args[i]!), `${label}: two arguments run together: ${args[i - 1]}${args[i]}`);
  }
  // The text itself, as it is copied: the pieces joined by one blank each,
  // nothing more and nothing less (the drawn boxes alone would hide a
  // missing blank).
  assert.equal(await facts.getByTestId('xfer-args').textContent(), args.join(' '), `${label}: the arguments' text`);
  if (env.length > 0) assert.equal(await facts.getByTestId('xfer-env').textContent(), env.join(' '), `${label}: the environment's text`);
  else assert.equal(await facts.getByTestId('xfer-env').count(), 0, `${label}: no environment shown`);
  // Drawn apart too: each piece is one framed box, never broken over two
  // lines (so an argument with blanks inside reads as one), and no two
  // pieces on one line touch.
  const boxes = await facts.getByTestId('xfer-arg').evaluateAll((els) =>
    els.map((el) => {
      const b = el.getBoundingClientRect();
      const s = getComputedStyle(el);
      return { l: b.left, r: b.right, t: b.top, rects: el.getClientRects().length, display: s.display, border: parseFloat(s.borderLeftWidth) };
    }),
  );
  boxes.forEach((b, i) => {
    assert.ok(b.display !== 'inline' && b.rects === 1 && b.border >= 1, `${label}: argument ${i + 1} is not drawn as a piece of its own (${b.display}, ${b.rects} boxes, border ${b.border})`);
  });
  for (let i = 1; i < boxes.length; i++) {
    const a = boxes[i - 1]!;
    const b = boxes[i]!;
    if (Math.abs(a.t - b.t) < 1) assert.ok(b.l - a.r >= 2, `${label}: arguments ${i} and ${i + 1} are drawn touching`);
  }
}

/**
 * When a file is saved, the browser opens its own page of downloads in the
 * context by itself (edge://downloads-hub/ and its parts): the harness's guard
 * counts those as requests to another host. They are the browser's, not the
 * program's page's: they are let pass here only while no page of the test
 * asked anything but the program's address (offOrigin, checked as well).
 */
const BROWSERS_OWN = /^request to another host: GET (edge|chrome):\/\//;

async function clean(label: string, expected: RegExp[] = []) {
  const csp = await cspViolations(page);
  const left = g.problems.filter((p) => !BROWSERS_OWN.test(p) && !expected.some((re) => re.test(p)));
  g.problems.length = 0;
  const off = offOrigin.splice(0).map((u) => `a request of the page to another address: ${u}`);
  assert.deepEqual([...left, ...off, ...csp.map((c) => `CSP violation: ${c}`)], [], `after ${label}`);
}

/** Removes the job of the tab shown: the tab says so. */
async function removeJob() {
  await inDoc('xfer-remove').click();
  await visible(inDoc('xfer-removed'));
}

/** Every job of the sign-in stopped where it works and removed, through the jobs list. */
async function clearJobs() {
  await byId('open-jobs').click();
  await visible(byId('jobs-view'));
  await byId('jobs-refresh').click();
  const rows = byId('jobs-view').locator('[data-testid="jobs-row"]');
  const end = Date.now() + 120_000;
  while ((await rows.count()) > 0) {
    if (Date.now() > end) throw new Error('the jobs were not all removed');
    const row = rows.first();
    if ((await row.getByTestId('jobs-stop').count()) > 0) {
      await row.getByTestId('jobs-stop').click();
      await page.waitForTimeout(300);
      if ((await byId('xfer-stop-confirm').count()) > 0) await byId('xfer-stop-confirm').getByTestId('confirm-yes').click();
      await row.getByTestId('jobs-remove').waitFor({ state: 'visible', timeout: 60_000 });
    }
    const id = await row.getAttribute('data-id');
    await row.getByTestId('jobs-remove').click();
    await byId('jobs-view').locator(`[data-testid="jobs-row"][data-id=${css(id ?? '')}]`).waitFor({ state: 'detached', timeout: 20_000 });
  }
}

async function addConnection(e: Engine) {
  await byId('tree-add').click();
  await visible(byId('conn-form'));
  await byId(`driver-${e.id}`).check();
  await page.locator('#conn-name').fill(e.conn);
  await page.locator('#f-host').fill('127.0.0.1');
  await page.locator('#f-port').fill(e === PG ? PG_PORT : MARIADB_PORT);
  await page.locator('#f-tls').selectOption('encrypt');
  await page.locator('#f-user').fill(f().name);
  if (e === PG) await page.locator('#f-database').fill(f().name);
  await page.locator('#f-password').fill(f().password);
  await byId('conn-save').click();
  await visible(byId('conn-note'));
}

/** Opens the engine's connection afresh (its tree lists what is there now) and expands it to its tables. */
async function openConn(e: Engine) {
  if ((await byId('ws-close').count()) > 0) {
    await byId('ws-close').click();
    await page.locator('[data-testid="server"]').waitFor({ state: 'detached' });
  }
  await connAct(page, e.conn, 'open');
  await visible(byId('server'), 40_000);
  await expandPath(page, e.home(f()));
}

const dbRow = (): Locator => page.locator(`[data-testid="tree-container"][data-name=${css(f().name)}]`).first();
const relation = (name: string): Locator => page.locator(`[data-testid="tree-relation"][data-name=${css(name)}]`);

/** The database's menu in the tree: both entries there, and one taken. */
async function fromTree(what: 'export' | 'import') {
  const row = dbRow();
  await visible(row);
  await row.locator('.lb').first().click();
  await row.getByTestId('tree-act-menu').first().click();
  await visible(byId('tree-menu'));
  await textMatches(byId('tree-act-export'), /^Export…$/);
  await textMatches(byId('tree-act-import'), /^Import…$/);
  await byId(`tree-act-${what}`).click();
  await visible(view());
  assert.equal(await view().getAttribute('data-what'), what);
  assert.equal(await view().getAttribute('data-state'), 'start');
}

/**
 * Waits until the tab says one of the states, watching it all the while: Run
 * is offered in no state but ready. Returns the states seen, in order.
 */
async function until(want: RegExp, timeout = 90_000): Promise<string[]> {
  const seen: string[] = [];
  const end = Date.now() + timeout;
  for (;;) {
    // The state and the offer are read in one look at the page: read apart,
    // the tab may move from inspecting to ready between the two.
    const [state, runs] = (await view()
      .evaluate((el) => [el.getAttribute('data-state') ?? '', el.querySelectorAll('[data-testid="xfer-run"]').length] as const, undefined, { timeout: 5_000 })
      .catch(() => null)) ?? ['', 0];
    if (seen.at(-1) !== state) seen.push(state);
    if (state !== 'ready') assert.equal(runs, 0, `Run is offered in the state ${state}`);
    if (want.test(state)) return seen;
    if (Date.now() > end) throw new Error(`the tab said ${seen.join(' → ')}, never ${want}`);
    await page.waitForTimeout(100);
  }
}

/** The job's id from the program's answer to a start. */
function jobOf(res: Promise<Response>): Promise<string> {
  return res.then(async (r) => {
    const id = ((await r.json()) as { id?: unknown }).id;
    assert.ok(typeof id === 'string' && /^[0-9a-f]{32}$/.test(id), `a job's id: ${String(id)}`);
    return id;
  });
}

const started = (kind: 'exports' | 'imports') =>
  page.waitForResponse((r) => r.request().method() === 'POST' && new RegExp(`^/api/v1/connections/[^/]+/${kind}$`).test(new URL(r.url()).pathname), { timeout: 30_000 });

/** A file of the test's own, written to the run's work folder. */
function fileOf(name: string, text: string): string {
  const path = join(work, name);
  writeFileSync(path, text);
  return path;
}

/** Chooses a file in the import's form and sends it; returns the job's id. */
async function sendFile(path: string): Promise<string> {
  await inDoc('xfer-file').setInputFiles(path);
  await visible(inDoc('xfer-file-chosen'));
  const made = jobOf(started('imports'));
  await inDoc('xfer-send').click();
  return made;
}

/** A job's reading (GET /transfers/{id}), any job's, and the list's (GET /transfers). */
const ANY_JOB = /\/api\/v1\/transfers\/[0-9a-f]{32}$/;
const JOB_LIST = /\/api\/v1\/transfers$/;
const ANY_FILE = /\/api\/v1\/transfers\/[0-9a-f]{32}\/file$/;
type Json = Record<string, unknown>;

/**
 * The program's readings of jobs, answered reshaped: one job's reading, or
 * the list's, each job (or only the one named) through change. A reading
 * still under way when its route is taken away is let through by the
 * unroute itself; its own answer here then fails, and that is no error of
 * the page's.
 */
function reshapeJobs(change: (job: Json) => Json, only?: string) {
  return async (route: Route) => {
    try {
      if (route.request().method() !== 'GET') return await route.continue();
      const res = await route.fetch();
      const body = (await res.json()) as Json;
      const one = (j: Json) => (only === undefined || j.id === only ? change(j) : j);
      const json = Array.isArray(body.jobs) ? { ...body, jobs: (body.jobs as Json[]).map(one) } : one(body);
      await route.fulfill({ response: res, json });
    } catch {
      // already let through by the unroute
    }
  };
}

/** The forms answered with a smaller bound on an import's file (the page reads them once, at its load). */
function reshapeForms(maxFileBytes: number) {
  return async (route: Route) => {
    try {
      const res = await route.fetch();
      const forms = (await res.json()) as Json;
      await route.fulfill({ response: res, json: { ...forms, limits: { ...(forms.limits as Json), max_file_bytes: maxFileBytes } } });
    } catch {
      // already let through by the unroute
    }
  };
}

/** What the program answers for an import while its file arrives (internal/core/transfer, Upload): inspecting, no file yet. */
const arrivingJob = (job: Json): Json => ({ ...job, state: 'inspecting', file: null, inspection: null, plan: null, confirmation: '' });

/** A gate a held request waits at. */
function gate(): { held: Promise<void>; open: () => void } {
  let open = () => {};
  const held = new Promise<void>((r) => (open = r));
  return { held, open };
}

/** The document tab shown now, and showing one again. */
async function shownDoc(): Promise<string> {
  const id = await page.locator('[data-testid="doc-tab"] .doc-pick[aria-selected="true"]').getAttribute('data-doc');
  assert.ok(id, 'a tab is shown');
  return id;
}
async function showDoc(id: string) {
  await page.locator(`[data-testid="doc-tab"] .doc-pick[data-doc=${css(id)}]`).click();
  await page.locator(`[data-testid="doc"][id=${css(`pane-${id}`)}]:not([hidden])`).waitFor({ state: 'attached' });
}

const jobRow = (id: string): Locator => byId('jobs-view').locator(`[data-testid="jobs-row"][data-id=${css(id)}]`);

/** The readings of the jobs list (GET /transfers) the page sends during ms. */
async function listReads(ms: number): Promise<number> {
  let n = 0;
  const count = (r: Request) => {
    if (r.method() === 'GET' && new URL(r.url()).pathname === '/api/v1/transfers') n += 1;
  };
  page.on('request', count);
  await page.waitForTimeout(ms);
  page.off('request', count);
  return n;
}

/** English sentences of the transfer screens left in a page that speaks Turkish. */
function englishLeft(text: string): string[] {
  return Object.entries(en)
    .filter(([k, v]) => (k.startsWith('xfer.') || k.startsWith('jobs.') || k.startsWith('doc.export') || k.startsWith('doc.import')) && v.length >= 8 && v.includes(' ') && !v.includes('{'))
    .map(([, v]) => v)
    .filter((v) => text.includes(v));
}

/**
 * Screenshots of what the page shows now, in English and Turkish, dense and
 * roomy. In each, the shown screen of the transfers holds no line wider than
 * itself, and the Turkish page none of the English sentences.
 */
async function shots(name: string) {
  for (const density of ['dense', 'roomy'] as const) {
    for (const lang of ['en', 'tr'] as const) {
      await prefs(page, { lang, density });
      await page.locator(`html[lang=${css(lang)}]`).waitFor({ state: 'attached' });
      const shown = page.locator('[data-testid="transfer-view"]:not([hidden] *), [data-testid="jobs-view"]:not([hidden] *)').first();
      if ((await shown.count()) > 0) {
        const over = await shown.evaluate((el) => el.scrollWidth - el.clientWidth);
        assert.ok(over <= 1, `${name} ${lang} ${density}: the screen is wider than its place by ${over} px`);
      }
      if (lang === 'tr') assert.deepEqual(englishLeft(await page.locator('body').innerText()), [], `${name} ${density}: English left in Turkish`);
      await shot(page, `xfer-${name}-${lang}-${density}`);
    }
  }
  await prefs(page, { lang: 'en', density: 'dense' });
}

// --- the run ----------------------------------------------------------------------------

before(async () => {
  lab = await startStandAlone();
  fixture = makeFixture();
  g = await openBrowser(lab);
  page = g.page;
  ours.add(page);
  const base = lab.base;
  g.context.on('request', (r) => {
    let p: Page | null = null;
    try {
      p = r.frame().page();
    } catch {
      p = null;
    }
    const u = r.url();
    if (p !== null && ours.has(p) && !u.startsWith(`${base}/`) && !/^(blob|data):/.test(u)) offOrigin.push(u);
  });
  g.context.on('response', (r) => {
    const m = /^\/api\/v1\/transfers\/([0-9a-f]{32})$/.exec(new URL(r.url()).pathname);
    if (m === null || r.request().method() !== 'GET' || r.status() !== 200) return;
    r.json().then(
      (job: unknown) => answers.set(m[1]!, job as JobAnswer),
      () => {},
    );
  });
  await page.goto('/');
  await visible(byId('setup'));
  // The browser reaches the program from another account of the lab (its forwarding): the code is asked.
  await visible(page.locator('#setup-code'));
  await page.locator('#setup-code').fill(lab.setupCode);
  await page.locator('#pw').fill(ADMIN_PASSWORD);
  await page.locator('#pw2').fill(ADMIN_PASSWORD);
  await page.locator('form button[type="submit"]').click();
  await visible(byId('start'), 40_000);
  await addConnection(PG);
  await addConnection(MDB);
  await clean('setup');
});

after(async () => {
  try {
    if (reached) setFixtureReach(reached.id, f(), false);
    if (g) await g.close();
  } finally {
    try {
      if (lab) await lab.stop();
    } finally {
      removePanelBins();
      const problems = dropFixture(fixture);
      const left = leftovers();
      assert.deepEqual(problems, [], 'dropping the fixture');
      assert.equal(left, '', 'something the run made is left in the lab');
    }
  }
});

// A failed test leaves a picture of where it stopped and a new window of the
// same sign-in for the next one, in English and the dense layout.
afterEach(async (t) => {
  await page.unrouteAll({ behavior: 'ignoreErrors' }).catch(() => undefined);
  if (reached) {
    setFixtureReach(reached.id, f(), false);
    reached = null;
  }
  if (t.passed) return;
  await shot(page, `failed-transfer-${t.name.slice(0, 48).replace(/[^A-Za-z0-9]+/g, '-')}`).catch(() => undefined);
  page = await renewPage(g);
  ours.add(page);
  const now = await page.evaluate(() => ({ lang: document.documentElement.getAttribute('lang'), density: document.documentElement.getAttribute('data-density') }));
  if (now.lang !== 'en' || now.density !== 'dense') await prefs(page, { lang: 'en', density: 'dense' }).catch(() => undefined);
  // What the failed test left working or kept would hold the program's limits for the next one.
  await clearJobs().catch(() => undefined);
  offOrigin.length = 0;
});

for (const e of [PG, MDB]) {
  describe(`exports and imports on ${e.label}`, () => {
    /** The file the export saved, for the import into the emptied database. */
    let exported: string | null = null;

    test('an export: the entries on the database, the form, done, the file saved by the browser with the table and its rows; found again in the jobs list after a reload, its tab rebuilt from the job, and removed', async () => {
      // The fixture's MariaDB view was made by the lab's administrator, so a
      // dump names that account as its definer, and an import as the
      // fixture's user is refused at that line (rightly: it would run as
      // another account). The round trip goes without it.
      if (e === MDB) mariadbIn(f(), 'DROP VIEW items_view;');
      await openConn(e);
      await fromTree('export');
      await textMatches(inDoc('xfer-heading'), new RegExp(`^Export of ${f().name}$`));
      await textMatches(inDoc('xfer-time-limit'), /^The program stops an export after .+\.$/);
      await shots(`${e.id}-export-form`);
      const made = jobOf(started('exports'));
      await inDoc('xfer-start').click();
      const id = await made;
      await until(/^done$/);
      await textMatches(inDoc('xfer-done-file'), /^export-[0-9a-f]{12}\.sql · /);
      await visible(inDoc('xfer-expires'));
      await shots(`${e.id}-export-done`);

      // The browser saves the file itself: the page fetched it and hands it over, no window of ours.
      const [download] = await Promise.all([page.waitForEvent('download', { timeout: 30_000 }), inDoc('xfer-download').click()]);
      assert.match(download.suggestedFilename(), /^export-[0-9a-f]{12}\.sql$/);
      exported = join(work, `${e.id}-${download.suggestedFilename()}`);
      await download.saveAs(exported);
      const text = readFileSync(exported, 'utf8');
      assert.match(text, e === PG ? /CREATE TABLE public\.items/ : /CREATE TABLE `items`/, 'the table');
      for (const row of ['item 001', 'item 250']) assert.ok(text.includes(row), `the row ${row}`);
      assert.ok(text.includes('Ayşe Yılmaz'), 'the text beyond ASCII as it is');
      await visible(inDoc('xfer-saved'));
      assert.equal(await page.locator('dialog[open]').count(), 0, 'no window of ours');

      // A reload: the sign-in stays, and the job is found again in the list.
      await page.reload();
      await visible(byId('start'), 40_000);
      await byId('open-jobs').click();
      await visible(byId('jobs-view'));
      await textMatches(byId('jobs-lead'), /^Jobs and their files are removed when the sign-in ends, and .+ after they end\.$/);
      const row = byId('jobs-view').locator(`[data-testid="jobs-row"][data-id=${css(id)}]`);
      await visible(row);
      assert.equal(await row.getAttribute('data-kind'), 'export');
      assert.equal(await row.getAttribute('data-state'), 'done');
      await visible(row.getByTestId('jobs-download'));
      assert.equal(await row.getByTestId('jobs-stop').count(), 0, 'nothing to stop');
      await shots(`${e.id}-jobs`);
      // Its tab, rebuilt from the job alone.
      await row.getByTestId('jobs-open').click();
      await visible(view());
      await until(/^done$/);
      const [again] = await Promise.all([page.waitForEvent('download', { timeout: 30_000 }), inDoc('xfer-download').click()]);
      const second = join(work, `${e.id}-again-${again.suggestedFilename()}`);
      await again.saveAs(second);
      assert.deepEqual(readFileSync(second), readFileSync(exported), 'the same file');
      // Removed: the tab says so and the list no longer holds it.
      await inDoc('xfer-remove').click();
      await visible(inDoc('xfer-removed'));
      await byId('open-jobs').click();
      await byId('jobs-refresh').click();
      await byId('jobs-view').locator(`[data-testid="jobs-row"][data-id=${css(id)}]`).waitFor({ state: 'detached', timeout: 20_000 });
      await clean('export');
    });

    test('an import into the emptied database: inspected, the plan, asked in the tool’s window naming the database, the file and the plan, sent with the plan’s confirmation; done, the rows there and the tree read again by itself', async () => {
      assert.ok(exported, 'the export saved its file');
      empty(e);
      assert.equal(hasTable(e, 'items'), false);
      await openConn(e);
      await page.waitForTimeout(500);
      assert.equal(await relation('items').count(), 0, 'the tree lists no table items');
      await fromTree('import');
      await textMatches(inDoc('xfer-heading'), new RegExp(`^Import into ${f().name}$`));
      await shots(`${e.id}-import-form`);
      const id = await sendFile(exported);
      const read = await until(/^(ready|refused|failed)$/);
      assert.equal(read.at(-1), 'ready', `the states: ${read.join(' → ')}; ${await view().innerText()}`);
      await visible(inDoc('xfer-inspection'));
      await visible(inDoc('xfer-plan'));
      assert.match(await inDoc('xfer-plan-facts').innerText(), new RegExp(f().name));
      await piecesApart(view(), id, 'the tab');
      await visible(inDoc('xfer-note'));
      await shots(`${e.id}-import-ready`);

      await inDoc('xfer-run').click();
      const ask = await visible(byId('xfer-run-confirm'));
      const what = await ask.getByTestId('xfer-confirm-what').innerText();
      assert.ok(what.includes(f().name), 'the window names the database');
      assert.match(what, /export-[0-9a-f]{12}\.sql/, 'the window names the file');
      await visible(ask.getByTestId('xfer-plan-facts'));
      await piecesApart(ask, id, 'the confirmation window');
      await visible(ask.getByTestId('xfer-confirm-note'));
      await shots(`${e.id}-import-confirm`);
      // The tree reads its lists again by its own clock every 30 seconds (the
      // browser's clock). To tell that clock from the import's end, the
      // reading of the job that first says done is held back at the door
      // until the tree's clock has just read; let through then, the tree
      // must read the database again within 3 s, while its own clock's next
      // read is about 30 s away.
      const listRead = /^\/api\/v1\/connections\/[^/]+\/list$/;
      const isListRead = (r: Request) => r.method() === 'POST' && listRead.test(new URL(r.url()).pathname);
      const doneHeld = gate();
      const letDone = gate();
      await page.route(new RegExp(`/api/v1/transfers/${id}$`), async (route) => {
        try {
          if (route.request().method() !== 'GET') return await route.continue();
          const res = await route.fetch();
          const json = (await res.json()) as Json;
          if (json.state === 'done') {
            doneHeld.open();
            await letDone.held;
          }
          await route.fulfill({ response: res, json });
        } catch {
          // already let through by the unroute
        }
      });
      const sent = page.waitForRequest((r) => r.method() === 'POST' && /^\/api\/v1\/transfers\/[0-9a-f]{32}\/run$/.test(new URL(r.url()).pathname));
      await ask.getByTestId('confirm-yes').click();
      const body = (await sent).postDataJSON() as Record<string, unknown>;
      assert.deepEqual(Object.keys(body), ['confirmation'], 'the run sends the confirmation and nothing else');
      assert.ok(typeof body.confirmation === 'string' && body.confirmation !== '');
      await doneHeld.held;
      assert.equal(await view().getAttribute('data-state'), 'running', 'the page has not yet seen the end');
      await page.waitForRequest(isListRead, { timeout: 40_000 });
      // The tree's own clock has just read (all its lists at once: a second
      // for the rest of them to go); nothing else reads the tree here (the
      // end is held back). The end is let through now.
      await page.waitForTimeout(1_000);
      const reread = page.waitForRequest(isListRead, { timeout: 3_000 });
      letDone.open();
      await reread;
      const readAt = Date.now();
      await page.unroute(new RegExp(`/api/v1/transfers/${id}$`));
      await until(/^done$/, 60_000);
      await visible(inDoc('xfer-done'));
      assert.equal(value(e, 'SELECT count(*) FROM public.items;', `SELECT COUNT(*) FROM \`${f().name}\`.items;`), '250');
      assert.equal(
        value(e, `SELECT count(*) FROM "Özel Şema"."Müşteri ""Kayıt"" Tablosu" WHERE "Ad Soyad" = 'Ayşe Yılmaz';`, `SELECT COUNT(*) FROM \`${f().name}\`.\`Müşteri "Kayıt" Tablosu\` WHERE \`Ad Soyad\` = 'Ayşe Yılmaz';`),
        '1',
      );
      // The tree read the database again by itself: the table is listed without opening the connection again, from that read.
      await visible(relation('items'), Math.max(1_000, readAt + 20_000 - Date.now()));
      await textMatches(inDoc('xfer-done'), /^The import is done\.$/);
      await shots(`${e.id}-import-done`);
      await removeJob();
      await clean('import');
    });

    test('a refused file: every reason with its line, nothing ran and nothing is offered to run; the database unchanged', async () => {
      const text = e === PG ? 'CREATE TABLE public.marker (a int);\n\\! echo cdmtest\n' : 'CREATE TABLE marker (a int);\nINSERT INTO marker VALUES (1);\n\\! echo cdmtest\n';
      const line = e === PG ? '2' : '3';
      await openConn(e);
      await fromTree('import');
      await sendFile(fileOf(`${e.id}-refused.sql`, text));
      const seen = await until(/^(refused|ready|failed)$/);
      assert.equal(seen.at(-1), 'refused', `the states: ${seen.join(' → ')}`);
      await textMatches(inDoc('xfer-refused'), /The file was refused\. Nothing ran, and this file cannot be run\./);
      const reasons = inDoc('xfer-refusal');
      assert.ok((await reasons.count()) >= 1, 'at least one reason');
      assert.equal(await reasons.first().getAttribute('data-line'), line);
      assert.match(await reasons.first().innerText(), new RegExp(`^Line ${line}: .+`));
      assert.equal(await inDoc('xfer-run').count(), 0);
      assert.equal(await inDoc('xfer-plan').count(), 0, 'no plan of a refused file');
      assert.equal(hasTable(e, 'marker'), false, 'nothing ran');
      await shots(`${e.id}-import-refused`);
      await removeJob();
      await clean('refused');
    });

    test('a file with code: the caution shown before the run and in the tool’s window; cancelled, nothing ran', async () => {
      const text =
        e === PG
          ? 'CREATE FUNCTION public.cdm_double(x integer) RETURNS integer LANGUAGE sql IMMUTABLE AS $$ SELECT x * 2 $$;\n'
          : 'CREATE FUNCTION cdm_double(x INT) RETURNS INT DETERMINISTIC RETURN x * 2;\n';
      await openConn(e);
      await fromTree('import');
      const id = await sendFile(fileOf(`${e.id}-code.sql`, text));
      await until(/^ready$/);
      await textMatches(inDoc('xfer-code-caution'), /^The file defines code/);
      await piecesApart(view(), id, 'the tab');
      await shots(`${e.id}-import-code`);
      await inDoc('xfer-run').click();
      const ask = await visible(byId('xfer-run-confirm'));
      await textMatches(ask.getByTestId('xfer-confirm-code'), /^The file defines code/);
      await piecesApart(ask, id, 'the confirmation window');
      await shots(`${e.id}-import-code-confirm`);
      await ask.getByTestId('confirm-no').click();
      await ask.waitFor({ state: 'detached' });
      await inDoc('xfer-cancel').click();
      await until(/^cancelled$/);
      const defined = value(
        e,
        "SELECT count(*) FROM pg_catalog.pg_proc WHERE proname = 'cdm_double';",
        `SELECT COUNT(*) FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = '${f().name}' AND ROUTINE_NAME = 'cdm_double';`,
      );
      assert.equal(defined, '0', 'nothing ran');
      await removeJob();
      await clean('code');
    });

    test('a sleeping import stopped: asked first where the engine keeps what ran, cancelled, and nothing left running on the server', { timeout: 240_000 }, async () => {
      const text = e === PG ? 'CREATE TABLE public.t (a int);\nINSERT INTO public.t SELECT 1 FROM pg_catalog.pg_sleep(600);\n' : 'CREATE TABLE t (a int);\nINSERT INTO t SELECT SLEEP(600);\n';
      await openConn(e);
      await fromTree('import');
      const id = await sendFile(fileOf(`${e.id}-sleep.sql`, text));
      await until(/^ready$/);
      // Whether what ran is kept is the driver's word (the plan's atomic): a
      // file that is not plain is never run as one transaction.
      const atomic = (await inDoc('xfer-atomic').getAttribute('data-atomic')) === 'true';
      if (e === MDB) assert.equal(atomic, false, 'MariaDB runs a file statement by statement');
      await inDoc('xfer-run').click();
      await byId('xfer-run-confirm').getByTestId('confirm-yes').click();
      await until(/^running$/);
      await labUntil(e.id, f(), e === PG ? `SELECT count(*) FROM pg_catalog.pg_stat_activity WHERE usename = '${f().name}' AND state = 'active' AND query LIKE '%pg_sleep(600)%';` : `SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE USER = '${f().name}' AND INFO LIKE '%SLEEP(600)%';`, /^[1-9]/, 30_000);
      await visible(inDoc('xfer-time-limit'));
      await visible(inDoc('xfer-stop'));
      await shots(`${e.id}-import-running`);
      // The jobs list while it works: Stop offered there too.
      await byId('open-jobs').click();
      const row = byId('jobs-view').locator(`[data-testid="jobs-row"][data-id=${css(id)}]`);
      await visible(row);
      assert.equal(await row.getAttribute('data-state'), 'running');
      await visible(row.getByTestId('jobs-stop'));
      await shots(`${e.id}-jobs-running`);
      await row.getByTestId('jobs-open').click();
      await visible(view());

      await inDoc('xfer-stop').click();
      if (atomic) {
        assert.equal(await byId('xfer-stop-confirm').count(), 0, 'nothing is kept: no question');
      } else {
        const ask = await visible(byId('xfer-stop-confirm'));
        await visible(ask.getByTestId('xfer-stop-note'));
        await shots(`${e.id}-import-stop-confirm`);
        await ask.getByTestId('confirm-yes').click();
      }
      const seen = await until(/^(cancelled|not_stopped|failed|done)$/, 60_000);
      assert.equal(seen.at(-1), 'cancelled', `the states: ${seen.join(' → ')}`);
      await visible(inDoc('xfer-cancelled'));
      assert.equal(await inDoc('xfer-kept').count(), atomic ? 0 : 1, 'what a stop leaves, where the engine keeps it');
      assert.equal(sleeping(e), '0', 'nothing runs on the server');
      // All or nothing: nothing is kept. Not so on PostgreSQL only says what
      // may be kept (the file still goes in one transaction, which code could
      // end earlier); MariaDB runs it statement by statement, and keeps what ran.
      if (atomic) assert.equal(hasTable(e, 't'), false, 'one transaction: nothing of it is kept');
      if (e === MDB) assert.equal(hasTable(e, 't'), true, 'statement by statement: what ran before the stop is kept, as the note said');
      await shots(`${e.id}-import-cancelled`);
      await removeJob();
      await clean('stop');
    });

    test('no run without a ready plan: a job without its plan offers none; a confirmation that is not the plan’s runs nothing and says so; a run that got no answer offers nothing until the job is read again; the plan read again runs', async () => {
      const text = e === PG ? 'CREATE TABLE public.plain_table (a int);\n' : 'CREATE TABLE plain_table (a int);\n';
      await openConn(e);
      await fromTree('import');
      const id = await sendFile(fileOf(`${e.id}-plain.sql`, text));
      await until(/^ready$/);
      await visible(inDoc('xfer-run'));
      const jobUrl = new RegExp(`/api/v1/transfers/${id}$`);
      // The readings of the job answered reshaped. A reading still under way
      // when its route is taken away is let through by the unroute itself;
      // its own answer here then fails, and that is no error of the page's.
      const reshaped = (change: (job: Record<string, unknown>) => Record<string, unknown>) => async (route: Route) => {
        try {
          if (route.request().method() !== 'GET') return await route.continue();
          const res = await route.fetch();
          const job = (await res.json()) as Record<string, unknown>;
          await route.fulfill({ response: res, json: change(job) });
        } catch {
          // already let through by the unroute
        }
      };
      // The job read without its plan: nothing to run.
      await page.route(jobUrl, reshaped((job) => ({ ...job, plan: null })));
      await inDoc('xfer-reread').click();
      await inDoc('xfer-plan').waitFor({ state: 'detached', timeout: 20_000 });
      assert.equal(await inDoc('xfer-run').count(), 0, 'no Run without a plan');
      await page.unroute(jobUrl);
      const flipped = (job: Record<string, unknown>) => {
        const c = String(job.confirmation);
        return { ...job, confirmation: c.slice(0, -1) + (c.endsWith('a') ? 'b' : 'a') };
      };
      const nothingRan = async () => ((await view().innerText()).match(/Nothing ran/g) ?? []).length;
      // The job read with a confirmation that is not the plan's: the program
      // runs nothing (wrong_confirmation), and the page says so in that
      // code's own words, once.
      await page.route(jobUrl, reshaped(flipped));
      await inDoc('xfer-reread').click();
      await visible(inDoc('xfer-run'));
      await inDoc('xfer-run').click();
      await byId('xfer-run-confirm').getByTestId('confirm-yes').click();
      await visible(inDoc('xfer-problem'));
      await page.unroute(jobUrl);
      assert.equal(await inDoc('xfer-problem-code').getAttribute('data-code'), 'wrong_confirmation');
      await textMatches(inDoc('xfer-problem'), /Nothing ran: the confirmation is not the job’s present one\./);
      assert.equal(await inDoc('xfer-nothing-ran').count(), 0, 'not the note of a plan that changed');
      assert.equal(await nothingRan(), 1, 'that nothing ran is said once');
      assert.equal(hasTable(e, 'plain_table'), false, 'nothing ran');
      assert.equal(await view().getAttribute('data-state'), 'ready');
      await shots(`${e.id}-import-nothing-ran`);
      // Read again, the plan's own confirmation is offered again.
      await inDoc('xfer-problem').getByTestId('xfer-inspect-again').click();
      await visible(inDoc('xfer-run'));

      // The plan changed when the run came (plan_changed): the note of its
      // own, once, and nothing ran.
      await page.route(
        new RegExp(`/api/v1/transfers/${id}/run$`),
        (route) => route.fulfill({ status: 409, json: { error: { code: 'plan_changed', message: 'the plan changed' } } }).catch(() => {}),
        { times: 1 },
      );
      await inDoc('xfer-run').click();
      await byId('xfer-run-confirm').getByTestId('confirm-yes').click();
      await visible(inDoc('xfer-nothing-ran'));
      assert.equal(await inDoc('xfer-problem').count(), 0, 'said by the note alone');
      assert.equal(await nothingRan(), 1, 'that nothing ran is said once');
      await inDoc('xfer-nothing-ran').getByTestId('xfer-inspect-again').click();
      await visible(inDoc('xfer-run'));

      // The confirmation window holds the reading it was opened with: a
      // reading that arrives while it is open with another confirmation, one
      // that may no longer run, or one that says the job is no longer there
      // (404), is said there, and nothing is sent: the confirm is disabled,
      // and pressed anyway (a forced click, a click event of its own) it
      // sends no run.
      const tab = await shownDoc();
      const runs: string[] = [];
      const countRuns = (r: Request) => {
        if (r.method() === 'POST' && new URL(r.url()).pathname.endsWith(`/transfers/${id}/run`)) runs.push(r.url());
      };
      page.on('request', countRuns);
      for (const [change, said] of [
        [flipped, 'xfer-confirm-changed'],
        [(job: Record<string, unknown>) => ({ ...job, state: 'running' }), 'xfer-confirm-cannot'],
        [null, 'xfer-confirm-gone'],
      ] as const) {
        let let_go = () => {};
        const holding = new Promise<void>((r) => (let_go = r));
        await page.route(jobUrl, async (route) => {
          try {
            if (route.request().method() !== 'GET') return await route.continue();
            await holding;
            if (change === null) return await route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'no such job' } } });
            const res = await route.fetch();
            await route.fulfill({ response: res, json: change((await res.json()) as Record<string, unknown>) });
          } catch {
            // already let through by the unroute
          }
        });
        const reading = page.waitForResponse((r) => jobUrl.test(new URL(r.url()).pathname) && r.request().method() === 'GET');
        await inDoc('xfer-reread').click();
        await inDoc('xfer-run').click();
        const ask = await visible(byId('xfer-run-confirm'));
        assert.equal(await ask.getByTestId('confirm-yes').isEnabled(), true, 'opened on a ready plan');
        let_go();
        await reading;
        await visible(ask.getByTestId(said));
        assert.equal(await ask.getByTestId('confirm-yes').isDisabled(), true, `${said}: the window's confirm is disabled`);
        await ask.getByTestId('confirm-yes').click({ force: true });
        await ask.getByTestId('confirm-yes').dispatchEvent('click');
        await page.waitForTimeout(500);
        assert.deepEqual(runs, [], `${said}: pressed anyway, no run was sent`);
        await visible(ask.getByTestId(said));
        if (said === 'xfer-confirm-changed') await shots(`${e.id}-import-confirm-changed`);
        if (said === 'xfer-confirm-gone') {
          // The tab behind it says the job is gone; the window says why it confirms nothing.
          assert.equal(await view().getAttribute('data-state'), 'gone');
          await shots(`${e.id}-import-confirm-gone`);
        }
        await ask.getByTestId('confirm-no').click();
        await ask.waitFor({ state: 'detached' });
        await page.unroute(jobUrl);
        if (said === 'xfer-confirm-gone') {
          // The job is there after all (the 404 was the test's): the list reads it, and its tab with it.
          await byId('open-jobs').click();
          await byId('jobs-refresh').click();
          await visible(jobRow(id));
          await showDoc(tab);
        }
        await inDoc('xfer-reread').click();
        await visible(inDoc('xfer-run'));
      }
      page.off('request', countRuns);
      // A run that gets no answer (its connection cut): it may or may not
      // have run, so nothing is offered until the job is read again, and then
      // what the job says. The reading is held here to see the tab between.
      let release = () => {};
      const held = new Promise<void>((r) => (release = r));
      await page.route(jobUrl, async (route) => {
        if (route.request().method() === 'GET') await held;
        // A reading held here may be let through by the unroute below
        // before this goes on; it is then already on its way.
        await route.continue().catch(() => {});
      });
      await page.route(new RegExp(`/api/v1/transfers/${id}/run$`), (route) => route.abort('connectionreset'), { times: 1 });
      await inDoc('xfer-run').click();
      await byId('xfer-run-confirm').getByTestId('confirm-yes').click();
      await visible(inDoc('xfer-unanswered'));
      await visible(inDoc('xfer-rereading'));
      await page.waitForTimeout(1_500);
      assert.equal(await inDoc('xfer-run').count(), 0, 'no Run while the job is not read again');
      assert.equal(await inDoc('xfer-stop').count(), 0, 'no Stop either');
      await shots(`${e.id}-import-unanswered`);
      release();
      await page.unroute(jobUrl);
      await inDoc('xfer-rereading').waitFor({ state: 'detached', timeout: 60_000 });
      // The job says it is still ready: the run never reached the program.
      assert.equal(await view().getAttribute('data-state'), 'ready');
      assert.equal(hasTable(e, 'plain_table'), false, 'nothing ran');
      await visible(inDoc('xfer-run'));
      await inDoc('xfer-run').click();
      await byId('xfer-run-confirm').getByTestId('confirm-yes').click();
      await until(/^done$/);
      assert.equal(hasTable(e, 'plain_table'), true);
      await removeJob();
      await clean('no run without a plan', [/status of 409/, /status of 404/, /net::ERR_CONNECTION_RESET/]);
    });

    test('a database user whose rights reach beyond the database: the import is refused with those rights named; nothing ran', async () => {
      const text = e === PG ? 'CREATE TABLE public.marker (a int);\n' : 'CREATE TABLE marker (a int);\n';
      await openConn(e);
      setFixtureReach(e.id, f(), true);
      reached = e;
      await fromTree('import');
      await sendFile(fileOf(`${e.id}-privileged.sql`, text));
      const seen = await until(/^(refused|ready|failed)$/);
      assert.equal(seen.at(-1), 'refused', `the states: ${seen.join(' → ')}`);
      await visible(inDoc('xfer-rights'));
      await visible(current(page).getByText('Import with a database user whose rights are on this database only.'));
      assert.equal(await inDoc('xfer-run').count(), 0);
      assert.equal(hasTable(e, 'marker'), false, 'nothing ran');
      await shots(`${e.id}-import-privileged`);
      setFixtureReach(e.id, f(), false);
      reached = null;
      await removeJob();
      await clean('privileged');
    });

    // What the page itself does around a job is the same for every engine: checked on one.
    if (e === PG) {
      test('a file is checked before it is sent: an empty one and one past the bound refused on the screen; the program’s refusal of an empty file in words of its own; the file named only as the job holds it', async () => {
        await openConn(e);
        await fromTree('import');
        // An empty file: not sent.
        await inDoc('xfer-file').setInputFiles(fileOf(`${e.id}-empty.sql`, ''));
        await visible(inDoc('xfer-file-empty'));
        assert.equal(await inDoc('xfer-send').isDisabled(), true, 'an empty file is not sent');
        await shots(`${e.id}-import-file-empty`);

        // The program refuses an empty body (400 invalid_request): said in the page's own words.
        await page.route(ANY_FILE, (route) => route.fulfill({ status: 400, json: { error: { code: 'invalid_request', message: 'the file is empty' } } }).catch(() => {}), { times: 1 });
        const id = await sendFile(fileOf(`${e.id}-first-choice.sql`, 'CREATE TABLE public.marker (a int);\n'));
        await visible(inDoc('xfer-problem'));
        assert.equal(await inDoc('xfer-problem-code').getAttribute('data-code'), 'upload_empty');
        await textMatches(inDoc('xfer-problem'), /^The program took no file: what arrived was empty\. Nothing ran\./);
        assert.ok(!(await inDoc('xfer-problem').innerText()).includes('the file is empty'), 'not the program’s English words');
        await until(/^awaiting_file$/);
        // The waiting section and the file kept agree: nothing chosen, nothing to send.
        assert.equal(await inDoc('xfer-file').evaluate((el) => (el as HTMLInputElement).files?.length ?? 0), 0, 'the input shows nothing chosen');
        assert.equal(await inDoc('xfer-file-chosen').count(), 0);
        assert.equal(await inDoc('xfer-send').isDisabled(), true, 'Send waits for a choice');
        await shots(`${e.id}-import-upload-empty`);

        // Another file chosen and sent: the job holds it, and it is named as chosen.
        await inDoc('xfer-file').setInputFiles(fileOf(`${e.id}-second-choice.sql`, 'CREATE TABLE public.marker (a int);\n'));
        await inDoc('xfer-send').click();
        await until(/^ready$/);
        await textMatches(inDoc('xfer-fact-file'), /postgresql-second-choice\.sql · /);
        // The confirmation window opened on the reading of the file this tab sent names the chosen file.
        await inDoc('xfer-run').click();
        let ask = await visible(byId('xfer-run-confirm'));
        await textMatches(ask.getByTestId('xfer-confirm-what'), /^The file postgresql-second-choice\.sql \(/);
        await ask.getByTestId('confirm-no').click();
        await ask.waitFor({ state: 'detached' });
        // The job's reading names a file of another size (taken from another window): named as the job names it.
        const jobUrl = new RegExp(`/api/v1/transfers/${id}$`);
        await page.route(jobUrl, reshapeJobs((j) => ({ ...j, file: { ...(j.file as Json), size: Number((j.file as Json).size) + 1 } })));
        await inDoc('xfer-reread').click();
        await textMatches(inDoc('xfer-fact-file'), /^File\s*import-[0-9a-f]{12} · /);
        // The window names the file of the reading it shows, never the chosen file again.
        await inDoc('xfer-run').click();
        ask = await visible(byId('xfer-run-confirm'));
        await textMatches(ask.getByTestId('xfer-confirm-what'), new RegExp(`^The file import-${id.slice(0, 12)} \\(`));
        assert.ok(!(await ask.getByTestId('xfer-confirm-what').innerText()).includes('second-choice'), 'not the chosen file’s name');
        await ask.getByTestId('confirm-no').click();
        await ask.waitFor({ state: 'detached' });
        await page.unroute(jobUrl);
        // A tab rebuilt from the list after a reload names what the job's JSON gives.
        await page.reload();
        await visible(byId('start'), 40_000);
        await byId('open-jobs').click();
        await visible(jobRow(id));
        await jobRow(id).getByTestId('jobs-open').click();
        await until(/^ready$/);
        await textMatches(inDoc('xfer-fact-file'), /^File\s*import-[0-9a-f]{12} · /);
        await removeJob();

        // A file past the program's bound: refused on the screen before anything is sent.
        await page.route(/\/api\/v1\/transfers\/forms$/, reshapeForms(16));
        await page.reload();
        await visible(byId('start'), 40_000);
        await openConn(e);
        await fromTree('import');
        await inDoc('xfer-file').setInputFiles(fileOf(`${e.id}-over.sql`, 'CREATE TABLE public.marker (a int);\n'));
        await textMatches(inDoc('xfer-too-large'), /^This file is 36 B: larger than 16 B, the most the program takes\. It was not sent\./);
        assert.equal(await inDoc('xfer-send').isDisabled(), true, 'a file past the bound is not sent');
        await shots(`${e.id}-import-too-large`);
        await page.unroute(/\/api\/v1\/transfers\/forms$/);
        await page.reload();
        await visible(byId('start'), 40_000);
        assert.equal(hasTable(e, 'marker'), false, 'nothing ran');
        await clean('file checks', [/status of 400/]);
      });

      test('a file being sent: the tab says the sending and offers its own stop only, the list says it arriving; stopped in time, said so with nothing chosen; stopped after the whole file went, what the job says', async () => {
        await openConn(e);
        await fromTree('import');
        const tab = await shownDoc();
        // The sending held at the program's door; meanwhile the program says
        // what it says while a file arrives (inspecting, no file yet).
        const sending = gate();
        await page.route(ANY_FILE, async (route) => {
          await sending.held;
          await route.abort().catch(() => {});
        });
        await page.route(ANY_JOB, reshapeJobs(arrivingJob));
        const id = await sendFile(fileOf(`${e.id}-sending.sql`, 'CREATE TABLE public.marker (a int);\n'));
        await visible(inDoc('xfer-upload-stop'));
        const read = page.waitForResponse((r) => ANY_JOB.test(new URL(r.url()).pathname) && r.request().method() === 'GET');
        await inDoc('xfer-reread').click();
        await read;
        await page.waitForTimeout(500);
        assert.equal(await inDoc('xfer-state').getAttribute('data-state'), 'arriving');
        assert.equal(await view().getAttribute('data-state'), 'arriving');
        for (const none of ['xfer-inspecting', 'xfer-time-limit', 'xfer-stop', 'xfer-cancel', 'xfer-remove', 'xfer-arriving', 'xfer-arriving-elsewhere']) {
          assert.equal(await inDoc(none).count(), 0, `${none} while this tab sends the file`);
        }
        await visible(inDoc('xfer-upload-stop'));
        await shots(`${e.id}-import-sending`);

        // The list cannot tell a file arriving from another window: said as arriving, no Stop, and where it is stopped.
        await page.route(JOB_LIST, reshapeJobs(arrivingJob, id));
        await byId('open-jobs').click();
        await byId('jobs-refresh').click();
        await visible(jobRow(id));
        await page.waitForFunction((rid) => document.querySelector(`[data-testid="jobs-row"][data-id="${rid}"]`)?.getAttribute('data-state') === 'arriving', id, { timeout: 20_000 });
        assert.equal(await jobRow(id).getByTestId('jobs-stop').count(), 0, 'no Stop of a file arriving');
        assert.equal(await jobRow(id).getByTestId('jobs-arriving').innerText(), en['jobs.arriving']);
        await shots(`${e.id}-jobs-arriving`);
        // A job said as being read whose Stop meets the file still arriving (wrong_state): said as that.
        await page.unroute(JOB_LIST);
        await page.route(JOB_LIST, reshapeJobs((j) => ({ ...j, state: 'inspecting', file: { name: `import-${id.slice(0, 12)}`, size: 36, sha256: '', compressed: false } }), id));
        await page.route(new RegExp(`/api/v1/transfers/${id}/cancel$`), (route) => route.fulfill({ status: 409, json: { error: { code: 'wrong_state', message: 'the job cannot be stopped in its state' } } }).catch(() => {}), { times: 1 });
        await byId('jobs-refresh').click();
        await visible(jobRow(id).getByTestId('jobs-stop'));
        await jobRow(id).getByTestId('jobs-stop').click();
        await visible(byId('xfer-stop-arriving'));
        assert.equal(await byId('jobs-view').getByTestId('xfer-problem').count(), 0, 'not the general sentence');
        await shots(`${e.id}-jobs-stop-arriving`);
        await page.unroute(JOB_LIST);

        // Stopped while the program goes on saying the file arrives (the
        // readings still answered so): the stop is said as being confirmed,
        // and once the wait is over as not known yet, never as gone on nor as
        // stopped in time. The tab reads the job again by itself, and the
        // first reading that settles it is said.
        await showDoc(tab);
        await inDoc('xfer-upload-stop').click();
        sending.open();
        await visible(inDoc('xfer-upload-confirming'));
        await textMatches(inDoc('xfer-upload-confirming'), /^Sending was stopped here\. Confirming with the program what came of it…$/);
        await visible(inDoc('xfer-upload-unknown'), 15_000);
        for (const none of ['xfer-upload-went-on', 'xfer-upload-stopped', 'xfer-upload-confirming', 'xfer-arriving-elsewhere']) {
          assert.equal(await inDoc(none).count(), 0, `${none} while what came of the stop is not known`);
        }
        await shots(`${e.id}-import-stop-unknown`);
        await page.unroute(ANY_JOB);
        await visible(inDoc('xfer-upload-stopped'), 20_000);
        assert.equal(await inDoc('xfer-upload-unknown').count(), 0, 'settled by the reading');
        await until(/^awaiting_file$/);
        assert.equal(await inDoc('xfer-upload-went-on').count(), 0);
        assert.equal(await inDoc('xfer-file').evaluate((el) => (el as HTMLInputElement).files?.length ?? 0), 0, 'the input shows nothing chosen');
        assert.equal(await inDoc('xfer-send').isDisabled(), true, 'Send waits for a choice');
        await page.unroute(ANY_FILE);

        // A file arriving that this tab does not send: where it is stopped, and that the page reads it again by itself.
        await page.route(ANY_JOB, reshapeJobs(arrivingJob));
        await inDoc('xfer-reread').click();
        await visible(inDoc('xfer-arriving-elsewhere'));
        assert.equal(await inDoc('xfer-arriving-elsewhere').innerText(), en['xfer.arriving.elsewhere']);
        assert.equal(await inDoc('xfer-upload-stopped').count(), 1, 'what the stop came to stays said');
        await shots(`${e.id}-import-arriving-elsewhere`);
        await page.unroute(ANY_JOB);
        await inDoc('xfer-reread').click();
        await until(/^awaiting_file$/);

        // Stopped while every reading of the job fails: the reading held from
        // before the stop is never taken as the answer.
        const failing = gate();
        await page.route(ANY_FILE, async (route) => {
          await failing.held;
          await route.abort().catch(() => {});
        });
        const third = fileOf(`${e.id}-sending.sql`, 'CREATE TABLE public.marker (a int);\n');
        await inDoc('xfer-file').setInputFiles(third);
        await inDoc('xfer-send').click();
        await visible(inDoc('xfer-upload-stop'));
        await page.route(ANY_JOB, (route) =>
          (route.request().method() === 'GET' ? route.fulfill({ status: 500, json: { error: { code: 'internal_error', message: 'the reading failed' } } }) : route.continue()).catch(() => {}),
        );
        await inDoc('xfer-upload-stop').click();
        failing.open();
        await visible(inDoc('xfer-upload-confirming'));
        await visible(inDoc('xfer-upload-unknown'), 15_000);
        assert.equal(await inDoc('xfer-upload-stopped').count(), 0, 'not said as stopped in time from the reading before the stop');
        assert.equal(await inDoc('xfer-upload-went-on').count(), 0, 'not said as gone on');
        await page.unroute(ANY_JOB);
        await inDoc('xfer-upload-unknown').getByTestId('xfer-upload-reread').click();
        await visible(inDoc('xfer-upload-stopped'), 20_000);
        await until(/^awaiting_file$/);
        await page.unroute(ANY_FILE);

        // Stopped while the readings of the job get no answer at all (each
        // waits): the wait for what came of the stop ends by the clock, not
        // by a reading's return, so "not known yet" is said in time.
        const silent = gate();
        await page.route(ANY_FILE, async (route) => {
          await silent.held;
          await route.abort().catch(() => {});
        });
        const fourth = fileOf(`${e.id}-sending.sql`, 'CREATE TABLE public.marker (a int);\n');
        await inDoc('xfer-file').setInputFiles(fourth);
        await inDoc('xfer-send').click();
        await visible(inDoc('xfer-upload-stop'));
        const answers = gate();
        await page.route(ANY_JOB, async (route) => {
          if (route.request().method() !== 'GET') return route.fallback();
          await answers.held;
          await route.continue().catch(() => {});
        });
        await inDoc('xfer-upload-stop').click();
        silent.open();
        await visible(inDoc('xfer-upload-confirming'));
        // The wait is STOPPED_SENDING_MS (5 s); every reading still waits.
        await visible(inDoc('xfer-upload-unknown'), 9_000);
        assert.equal(await inDoc('xfer-upload-stopped').count(), 0, 'not said as stopped in time');
        assert.equal(await inDoc('xfer-upload-went-on').count(), 0, 'not said as gone on');
        answers.open();
        await page.unroute(ANY_JOB);
        await visible(inDoc('xfer-upload-stopped'), 20_000);
        await until(/^awaiting_file$/);
        await page.unroute(ANY_FILE);

        // Stopped when the whole file had already gone: the job went on, and that is said.
        // The browser does not hand over a chosen file's bytes to the route:
        // they are sent from the file itself, as the browser would send them.
        const whole = gate();
        const after = gate();
        const second = fileOf(`${e.id}-sending.sql`, 'CREATE TABLE public.marker (a int);\n');
        let took = 0;
        await page.route(ANY_FILE, async (route) => {
          try {
            const res = await route.fetch({ postData: readFileSync(second) });
            took = res.status();
            whole.open();
            await after.held;
            await route.fulfill({ response: res });
          } catch {
            // the page stopped it
          }
        });
        await inDoc('xfer-file').setInputFiles(second);
        await inDoc('xfer-send').click();
        await whole.held;
        assert.equal(took, 202, 'the program took the whole file');
        await inDoc('xfer-upload-stop').click();
        await visible(inDoc('xfer-upload-went-on'), 20_000);
        assert.equal(await inDoc('xfer-upload-stopped').count(), 0, 'not said as stopped');
        after.open();
        await page.unroute(ANY_FILE);
        await until(/^ready$/);
        await shots(`${e.id}-import-went-on`);
        await removeJob();
        assert.equal(hasTable(e, 'marker'), false, 'nothing ran');
        await clean('sending', [/status of 409/, /status of 500/, /net::ERR_FAILED/, /net::ERR_ABORTED/]);
      });

      test('this tab’s own sending: said as arriving whatever a reading says; the sending’s answer, older than a reading that came meanwhile, is followed by one reading at once', async () => {
        await openConn(e);
        await fromTree('import');
        // The whole file reaches the program; its answer to the page is held back.
        const path = fileOf(`${e.id}-own-sending.sql`, 'CREATE TABLE public.marker (a int);\n');
        const reached = gate();
        const release = gate();
        const answer: { put: Json | null } = { put: null };
        await page.route(ANY_FILE, async (route) => {
          try {
            const res = await route.fetch({ postData: readFileSync(path) });
            answer.put = (await res.json()) as Json;
            reached.open();
            await release.held;
            await route.fulfill({ response: res, json: answer.put });
          } catch {
            // already let through by the unroute
          }
        });
        const id = await sendFile(path);
        await reached.held;
        assert.equal(answer.put?.state, 'inspecting', 'the sending’s answer says inspecting');
        // The program's own readings meanwhile go on to ready; this tab still sends, and says so.
        const jobUrl = new RegExp(`/api/v1/transfers/${id}$`);
        let state = '';
        const end = Date.now() + 60_000;
        while (state !== 'ready') {
          if (Date.now() > end) throw new Error(`the job never read ready (last: ${state})`);
          const read = page.waitForResponse((r) => jobUrl.test(new URL(r.url()).pathname) && r.request().method() === 'GET');
          await inDoc('xfer-reread').click();
          state = String(((await (await read).json()) as Json).state);
          assert.equal(await inDoc('xfer-state').getAttribute('data-state'), 'arriving', `the chip while this tab sends (a reading said ${state})`);
          assert.equal(await view().getAttribute('data-state'), 'arriving');
          await visible(inDoc('xfer-upload-stop'));
          assert.equal(await inDoc('xfer-run').count(), 0, 'nothing to run while this tab sends');
          if (state !== 'ready') await page.waitForTimeout(300);
        }
        // The sending's answer comes now (inspecting, older than the reading
        // held): one reading follows it at once, well before the window's own
        // clock would read the job (at least 1.5 s after a reading).
        const answered = page.waitForResponse((r) => ANY_FILE.test(new URL(r.url()).pathname) && r.request().method() === 'PUT');
        release.open();
        await answered;
        await page.waitForFunction(() => document.querySelector('[data-testid="doc"]:not([hidden]) [data-testid="transfer-view"]')?.getAttribute('data-state') === 'ready', undefined, { timeout: 1_200 });
        await page.unroute(ANY_FILE);
        await visible(inDoc('xfer-run'));
        await removeJob();
        assert.equal(hasTable(e, 'marker'), false, 'nothing ran');
        await clean('own sending');
      });

      test('a tab closed while it sends a file: the sending stops with it, and the job is not read for the tab that is gone', async () => {
        await openConn(e);
        await fromTree('import');
        const held = gate();
        await page.route(ANY_FILE, async (route) => {
          await held.held;
          await route.abort().catch(() => {});
        });
        const id = await sendFile(fileOf(`${e.id}-closed.sql`, 'CREATE TABLE public.marker (a int);\n'));
        await visible(inDoc('xfer-upload-stop'));
        const jobUrl = new RegExp(`/api/v1/transfers/${id}$`);
        let readings = 0;
        const count = (r: Request) => {
          if (r.method() === 'GET' && jobUrl.test(new URL(r.url()).pathname)) readings += 1;
        };
        const tab = await shownDoc();
        page.on('request', count);
        await page.locator(`[data-testid="doc-tab"]:has(.doc-pick[data-doc=${css(tab)}]) [data-testid="doc-close"]`).click();
        await page.locator(`[data-testid="doc"][id=${css(`pane-${tab}`)}]`).waitFor({ state: 'detached' });
        // A stopped sending of an open tab is read every 300 ms for up to 5 s: none here.
        await page.waitForTimeout(2_500);
        page.off('request', count);
        held.open();
        assert.equal(readings, 0, 'no reading of the job for a tab that is gone');
        await page.unroute(ANY_FILE);
        // The job waits for its file on the program: the sending never reached it.
        await byId('open-jobs').click();
        await byId('jobs-refresh').click();
        await visible(jobRow(id));
        await page.waitForFunction((rid) => document.querySelector(`[data-testid="jobs-row"][data-id="${rid}"]`)?.getAttribute('data-state') === 'awaiting_file', id, { timeout: 20_000 });
        await jobRow(id).getByTestId('jobs-remove').click();
        await jobRow(id).waitFor({ state: 'detached', timeout: 20_000 });
        await clean('closed while sending', [/net::ERR_FAILED/, /net::ERR_ABORTED/]);
      });

      test('a real sending stopped part-way: the program’s own next answer says the job waits for its file again, and the tab says it was stopped in time', { timeout: 180_000 }, async () => {
        await openConn(e);
        await fromTree('import');
        // A file that takes a while to send at a slowed upload (the browser's
        // own throttling of this page's network): stopped while it goes.
        const size = 4 * 1024 * 1024;
        const path = join(work, `${e.id}-large.sql`);
        writeFileSync(path, `-- ${'x'.repeat(size - 4)}\n`);
        const cdp = await page.context().newCDPSession(page);
        await cdp.send('Network.enable');
        await cdp.send('Network.emulateNetworkConditions', { offline: false, latency: 0, downloadThroughput: -1, uploadThroughput: 256 * 1024 });
        try {
          const id = await sendFile(path);
          await visible(inDoc('xfer-upload-stop'));
          // Part of it has gone, not all.
          await page.waitForFunction(
            () => {
              const p = document.querySelector('[data-testid="doc"]:not([hidden]) progress.xfer-progress') as HTMLProgressElement | null;
              return p !== null && p.value >= 512 * 1024 && p.value < p.max;
            },
            undefined,
            { timeout: 60_000 },
          );
          // The program has it arriving: its own reading says so (inspecting, no file yet).
          const jobUrl = new RegExp(`/api/v1/transfers/${id}$`);
          const during = page.waitForResponse((r) => jobUrl.test(new URL(r.url()).pathname) && r.request().method() === 'GET');
          await inDoc('xfer-reread').click();
          const mid = (await (await during).json()) as Json;
          assert.deepEqual([mid.state, mid.file], ['inspecting', null], 'the program says the file is arriving');
          await inDoc('xfer-upload-stop').click();
          await cdp.send('Network.emulateNetworkConditions', { offline: false, latency: 0, downloadThroughput: -1, uploadThroughput: -1 });
          await visible(inDoc('xfer-upload-stopped'), 60_000);
          assert.equal(await inDoc('xfer-upload-went-on').count(), 0);
          // The program's own next answer, as it gives it.
          const next = page.waitForResponse((r) => jobUrl.test(new URL(r.url()).pathname) && r.request().method() === 'GET');
          await inDoc('xfer-reread').click();
          const after = (await (await next).json()) as Json;
          assert.deepEqual([after.state, after.file], ['awaiting_file', null], 'the program waits for the file again');
          await until(/^awaiting_file$/);
          await removeJob();
        } finally {
          await cdp.send('Network.emulateNetworkConditions', { offline: false, latency: 0, downloadThroughput: -1, uploadThroughput: -1 }).catch(() => undefined);
          await cdp.detach().catch(() => undefined);
        }
        await clean('real sending stopped', [/net::ERR_FAILED/, /net::ERR_ABORTED/]);
      });

      test('a finished export’s file: fetched with a stop of its own in the tab and in the list, where only the row at work is held and a running import stays stoppable; saved under a name by the page’s rule; its tables named with their schema; the lists read only while shown; a stop not confirmed said as its own end', { timeout: 240_000 }, async () => {
        // The table the export names, there whatever the tests before left.
        pgAs(f(), 'CREATE TABLE IF NOT EXISTS public.items (id integer);');
        await openConn(e);
        // An export of one table, chosen in the form: named with its schema there and in the job's facts.
        await fromTree('export');
        const exportTab = await shownDoc();
        await inDoc('xfer-tables-chosen').check();
        const items = current(page).locator('[data-testid="xfer-table"][data-name="items"]');
        await visible(items);
        assert.equal(await items.getByTestId('xfer-table-name').textContent(), 'public › items');
        await items.locator('input').check();
        const made = jobOf(started('exports'));
        await inDoc('xfer-start').click();
        const exportId = await made;
        await until(/^done$/);
        assert.equal(await inDoc('xfer-fact-tables').textContent(), 'public › items');
        await shots(`${e.id}-export-tables`);

        // The fetch of its file, stopped by its own stop.
        const fileUrl = new RegExp(`/api/v1/transfers/${exportId}/file$`);
        const fetching = gate();
        await page.route(fileUrl, async (route) => {
          await fetching.held;
          await route.continue().catch(() => {});
        });
        await inDoc('xfer-download').click();
        await visible(inDoc('xfer-fetch-stop'));
        await shots(`${e.id}-export-fetching`);
        await inDoc('xfer-fetch-stop').click();
        await visible(inDoc('xfer-fetch-stopped'));
        assert.equal(await inDoc('xfer-downloading').count(), 0);
        fetching.open();
        await page.unroute(fileUrl);

        // The answer offers no name: the job's own, by the same rule; a name the rule refuses: the page's own.
        const noName = async (route: Route) => {
          try {
            const res = await route.fetch();
            const headers = { ...res.headers() };
            delete headers['content-disposition'];
            await route.fulfill({ response: res, headers });
          } catch {
            // already let through by the unroute
          }
        };
        await page.route(fileUrl, noName);
        const [plain] = await Promise.all([page.waitForEvent('download', { timeout: 30_000 }), inDoc('xfer-download').click()]);
        assert.match(plain.suggestedFilename(), /^export-[0-9a-f]{12}\.sql$/, 'the job’s own name');
        const jobUrl = new RegExp(`/api/v1/transfers/${exportId}$`);
        await page.route(jobUrl, reshapeJobs((j) => ({ ...j, file: { ...(j.file as Json), name: '../../evil name.sql' } })));
        await inDoc('xfer-reread').click();
        await textMatches(inDoc('xfer-done-file'), /evil name/);
        const [odd] = await Promise.all([page.waitForEvent('download', { timeout: 30_000 }), inDoc('xfer-download').click()]);
        assert.equal(odd.suggestedFilename(), 'export.sql', 'a name the rule refuses is not taken');
        await page.unroute(jobUrl);
        await page.unroute(fileUrl);
        await inDoc('xfer-reread').click();

        // A running import beside it.
        await fromTree('import');
        const importTab = await shownDoc();
        const importId = await sendFile(fileOf(`${e.id}-beside.sql`, 'CREATE TABLE public.t (a int);\nINSERT INTO public.t SELECT 1 FROM pg_catalog.pg_sleep(600);\n'));
        await until(/^ready$/);
        await inDoc('xfer-run').click();
        await byId('xfer-run-confirm').getByTestId('confirm-yes').click();
        await until(/^running$/);

        // The list reads while it is shown and the page is visible, and only
        // then. Shown, a job working: its reading on being shown, then two of
        // its own clock's, each waited for as it comes; each within 12 s,
        // which the clock without a job working (20 s) could not meet. The
        // clock is the browser's own, whatever the lab's clock does.
        const listRead = () => page.waitForRequest((r) => r.method() === 'GET' && new URL(r.url()).pathname === '/api/v1/transfers', { timeout: 12_000 });
        const onShow = listRead();
        await byId('open-jobs').click();
        await onShow;
        await visible(jobRow(importId));
        await listRead();
        await listRead();
        await showDoc(importTab);
        assert.equal(await listReads(7_500), 0, 'not read while another tab is shown');
        const shownAgain = page.waitForResponse((r) => JOB_LIST.test(new URL(r.url()).pathname) && r.request().method() === 'GET');
        await byId('open-jobs').click();
        await shownAgain;
        await visible(jobRow(importId));
        await page.evaluate(() => Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'hidden' }));
        try {
          assert.equal(await listReads(7_500), 0, 'not read while the page is hidden');
        } finally {
          await page.evaluate(() => delete (document as unknown as { visibilityState?: unknown }).visibilityState);
        }

        // The list: the export's file fetched, and only its row held; the running import stays stoppable.
        const listFetch = gate();
        await page.route(fileUrl, async (route) => {
          await listFetch.held;
          await route.continue().catch(() => {});
        });
        await jobRow(exportId).getByTestId('jobs-download').click();
        await visible(jobRow(exportId).getByTestId('jobs-fetch-stop'));
        assert.equal(await jobRow(exportId).getByTestId('jobs-remove').isDisabled(), true, 'the row at work is held');
        assert.equal(await jobRow(importId).getByTestId('jobs-stop').isEnabled(), true, 'another row is not');
        await shots(`${e.id}-jobs-fetching`);
        await jobRow(importId).getByTestId('jobs-stop').click();
        if ((await byId('xfer-stop-confirm').count()) > 0) await byId('xfer-stop-confirm').getByTestId('confirm-yes').click();
        await page.waitForFunction((rid) => document.querySelector(`[data-testid="jobs-row"][data-id="${rid}"]`)?.getAttribute('data-state') === 'cancelled', importId, { timeout: 30_000 });
        await visible(jobRow(exportId).getByTestId('jobs-fetch-stop'));
        await jobRow(exportId).getByTestId('jobs-fetch-stop').click();
        await visible(byId('jobs-fetch-stopped'));
        listFetch.open();
        await page.unroute(fileUrl);
        assert.equal(sleeping(e), '0', 'nothing runs on the server');

        // A stop whose end could not be confirmed: its own end, in the list and in the tab, never cancelled or done.
        const notStopped = (j: Json): Json => ({ ...j, state: 'failed', error: { code: 'not_stopped', message: '', state: '', fix: '', program: '', found: '', least: '', details: [] } });
        await page.route(JOB_LIST, reshapeJobs(notStopped, importId));
        await page.route(new RegExp(`/api/v1/transfers/${importId}$`), reshapeJobs(notStopped));
        await byId('jobs-refresh').click();
        await page.waitForFunction((rid) => document.querySelector(`[data-testid="jobs-row"][data-id="${rid}"]`)?.getAttribute('data-state') === 'not_stopped', importId, { timeout: 20_000 });
        assert.equal(await jobRow(importId).getByTestId('xfer-state').getAttribute('data-state'), 'not_stopped');
        await shots(`${e.id}-jobs-not-stopped`);
        await showDoc(importTab);
        await inDoc('xfer-reread').click();
        await until(/^not_stopped$/);
        await visible(inDoc('xfer-not-stopped'));
        assert.equal(await inDoc('xfer-cancelled').count(), 0, 'not said as cancelled');
        assert.equal(await inDoc('xfer-done').count(), 0, 'not said as done');
        await page.unroute(JOB_LIST);
        await page.unroute(new RegExp(`/api/v1/transfers/${importId}$`));
        await inDoc('xfer-reread').click();
        await until(/^cancelled$/);
        await removeJob();
        await showDoc(exportTab);
        await removeJob();
        await clean('fetch', [/net::ERR_ABORTED/, /net::ERR_FAILED/]);
      });
    }

    // The limits are the program's own, the same for every engine: checked on one.
    if (e === PG) {
      test('the program’s limits said with their fix: a file sent while two imports run (too_many_working), and a job past the most kept (too_many_jobs) with the way to the list', { timeout: 280_000 }, async () => {
        await openConn(e);
        for (const n of [1, 2]) {
          await fromTree('import');
          await sendFile(fileOf(`${e.id}-sleep-${n}.sql`, `CREATE TABLE public.t${n} (a int);\nINSERT INTO public.t${n} SELECT 1 FROM pg_catalog.pg_sleep(600);\n`));
          await until(/^ready$/);
          await inDoc('xfer-run').click();
          await byId('xfer-run-confirm').getByTestId('confirm-yes').click();
          await until(/^running$/);
        }
        const plain = fileOf(`${e.id}-limit.sql`, 'CREATE TABLE public.limit_table (a int);\n');
        // A third file while two work: the job is made, its file refused, and it waits for it again.
        await fromTree('import');
        await sendFile(plain);
        const problem = await visible(inDoc('xfer-problem'));
        assert.equal(await inDoc('xfer-problem-code').getAttribute('data-code'), 'too_many_working');
        await textMatches(problem, /At most 2 jobs may work at once, and that many are working\..*Wait for one of them to end, or stop one, then start again\./s);
        await visible(inDoc('xfer-open-jobs'));
        await until(/^awaiting_file$/);
        await shots(`${e.id}-limit-working`);
        // Up to the most jobs kept: each start makes a job that waits for its file.
        const max = 8;
        for (let n = 3; n < max; n++) {
          await fromTree('import');
          await sendFile(plain);
          await visible(inDoc('xfer-problem'));
        }
        await fromTree('import');
        await inDoc('xfer-file').setInputFiles(plain);
        await inDoc('xfer-send').click();
        await visible(inDoc('xfer-problem'));
        assert.equal(await inDoc('xfer-problem-code').getAttribute('data-code'), 'too_many_jobs');
        await textMatches(inDoc('xfer-problem'), /The program keeps at most 8 jobs, and that many are kept already\..*Remove a job you no longer need in the list of exports and imports, then start again\./s);
        assert.equal(await view().getAttribute('data-state'), 'start', 'no job was made');
        await shots(`${e.id}-limit-jobs`);
        await inDoc('xfer-open-jobs').click();
        await visible(byId('jobs-view'));
        assert.equal(await byId('jobs-view').locator('[data-testid="jobs-row"]').count(), max);
        await clearJobs();
        assert.equal(sleeping(e), '0', 'nothing runs on the server');
        assert.equal(hasTable(e, 'limit_table'), false, 'no file was run');
        await clean('limits', [/status of 409/]);
      });

      test('a client program the system does not let the tool start (client_blocked): the start of an export is refused and said in the page’s own words, with the program’s name and no advice to install it', async () => {
        // The program answers client_blocked when the client program is
        // there but the system does not let the tool start it (above all
        // under the release's own service unit). These suites run the program
        // directly, where the clients do start, so the real program never
        // gives it here: the start's answer is reshaped, with the program's
        // own message, exactly as the route carries it (422, the program's
        // name in the error, no fix, no found, no least).
        await openConn(e);
        await fromTree('export');
        const START = '**/api/v1/connections/*/exports';
        const BLOCKED_MESSAGE =
          'the program pg_dump is on this computer, but the system did not let this tool start it; a service whose sandbox lets nothing but the tool itself be started refuses it so, and the release\'s own service unit is one: under it export and import do not work, and they work when a person starts the tool directly';
        let starts = 0;
        await page.route(START, (r) => {
          if (r.request().method() !== 'POST') return r.fallback();
          starts++;
          return r.fulfill({ status: 422, contentType: 'application/json', body: JSON.stringify({ error: { code: 'client_blocked', message: BLOCKED_MESSAGE, program: 'pg_dump' } }) });
        });
        await inDoc('xfer-start').click();
        const problem = await visible(inDoc('xfer-problem'));
        assert.equal(starts, 1);
        assert.equal(await inDoc('xfer-problem-code').getAttribute('data-code'), 'client_blocked');
        await textMatches(problem, ownText(en['xfer.err.client_blocked.title']));
        await textMatches(problem, ownText(en['xfer.err.client_blocked.next']));
        await textMatches(inDoc('xfer-client'), /^The program pg_dump is on the computer the tool runs on, but the system did not let the tool start it\.$/);
        assert.doesNotMatch((await problem.textContent()) ?? '', /install it|install the|was not found/i, 'no advice to install it');
        assert.equal(await inDoc('xfer-client-fix').count(), 0);
        assert.equal(await view().getAttribute('data-state'), 'start', 'no job was made');
        await shots(`${e.id}-export-client-blocked`);
        await prefs(page, { lang: 'tr' });
        await page.locator('html[lang="tr"]').waitFor({ state: 'attached' });
        await textMatches(inDoc('xfer-problem'), ownText(tr['xfer.err.client_blocked.title']));
        await textMatches(inDoc('xfer-problem'), ownText(tr['xfer.err.client_blocked.next']));
        await textMatches(inDoc('xfer-client'), /^pg_dump programı aracın çalıştığı bilgisayarda var, ama sistem aracın onu başlatmasına izin vermedi\.$/);
        await prefs(page, { lang: 'en' });
        await page.unroute(START);
        await clean('client_blocked', [/status of 422/]);
      });
    }
  });
}
