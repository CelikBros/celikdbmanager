// The third independent review's findings, checked in an installed browser
// against the real program and the lab's real PostgreSQL and MariaDB: a
// connection changed or closed from another window is never opened again by
// itself, and what the page names is what it works on; right-to-left letters
// next to digits draw differently; a copy gives the real text; long names
// wrap instead of being cut; labels read aloud differently from values;
// live regions that do not tick; windows that are described, that give way to
// the cover, and that leave the focus somewhere; the time in the chosen
// language; Edit beside a failed open. Run with `npm run e2e`.

import assert from 'node:assert/strict';
import { after, afterEach, before, test } from 'node:test';

import type { Locator, Page, Request, Route } from 'playwright-core';

import {
  connAct,
  css,
  cspViolations,
  current,
  expandPath,
  dropFixture,
  labUntil,
  labValue,
  leftovers,
  makeFixture,
  mariadbIn,
  makeSecondUser,
  MARIADB_PORT,
  openBrowser,
  openConnectionsDoc,
  openRelationDoc,
  PG_PORT,
  pgAs,
  prefs,
  shot,
  shownId,
  startProgram,
  textMatches,
  toActivity,
  toConsole,
  visible,
  type Fixture,
  type Guarded,
  type Program,
  renewPage,
  typeSetupCodeIfAsked,
} from './harness.ts';

const ADMIN_PASSWORD = `third-${Math.random().toString(36).slice(2)}-admin-password`;

// Hebrew from א (alef), Arabic from س (seen), Arabic-Indic digits from ١ (one).
const HE_A = 'אבג1';
const HE_B = '1אבג';
const AR_A = 'سلام١٢';
const AR_B = '١٢سلام';
const MIX_A = 'abc אבג';
const MIX_B = 'אבג abc';

/** Two names of 63 characters (PostgreSQL's longest) that differ only in the last. */
const LONG_1 = `long_name_${'x'.repeat(52)}1`;
const LONG_2 = `long_name_${'x'.repeat(52)}2`;
const LONG_SCHEMA = `long_schema_${'y'.repeat(51)}`;
const CONN_1 = `conn_${'z'.repeat(57)}A`;
const CONN_2 = `conn_${'z'.repeat(57)}B`;

let program: Program;
let userB = '';
let fixture: Fixture | null = null;
let g: Guarded;
let page: Page;

before(async () => {
  assert.equal(LONG_1.length, 63);
  assert.equal(LONG_SCHEMA.length, 63);
  assert.equal(CONN_1.length, 63);
  program = await startProgram('third');
  fixture = makeFixture();
  const id = (s: string) => `"${s.replace(/"/g, '""')}"`;
  pgAs(
    fixture,
    `CREATE TABLE public.scratch (id integer);
CREATE TABLE public.${id(HE_A)} (v text);
CREATE TABLE public.${id(HE_B)} (v text);
CREATE TABLE public.${id(AR_A)} (v text);
CREATE TABLE public.${id(AR_B)} (v text);
CREATE TABLE public.rtl_values (id integer, v text);
INSERT INTO public.rtl_values VALUES (1, '${HE_A}'), (2, '${HE_B}'), (3, '${AR_A}'), (4, '${AR_B}'), (5, '${MIX_A}'), (6, '${MIX_B}');
CREATE TABLE public.copy_me (id integer, v text, b bytea);
INSERT INTO public.copy_me VALUES (1, '  two leading', NULL), (2, 'safe‮txt', decode('01020304', 'hex')), (3, '', NULL), (4, E'a\\r\\nb', NULL);
CREATE TABLE public.labels (n integer, v text, b bytea);
INSERT INTO public.labels VALUES (1, NULL, NULL), (2, 'NULL', NULL), (3, '', NULL), (4, 'empty', NULL), (5, 'binary, 4 B', decode('01020304', 'hex'));
CREATE SCHEMA ${id(LONG_SCHEMA)};
CREATE TABLE ${id(LONG_SCHEMA)}.${id(LONG_1)} (id integer);
CREATE TABLE ${id(LONG_SCHEMA)}.${id(LONG_2)} (id integer);`,
  );
  userB = makeSecondUser(fixture);
  mariadbIn(fixture, `CREATE TABLE \`${LONG_1}\` (id INT); CREATE TABLE \`${LONG_2}\` (id INT);`);
  // The browser's own language is US English: the screens must use the chosen language's formats, not the browser's.
  g = await openBrowser(program, { locale: 'en-US' });
  page = g.page;
});

after(async () => {
  try {
    if (g) await g.close();
  } finally {
    if (program) await program.stop();
    const problems = dropFixture(fixture);
    const left = leftovers();
    assert.deepEqual(problems, [], 'dropping the fixture');
    assert.equal(left, '', 'something the run made is left in the lab');
  }
});

// A failed test leaves a new window of the same sign-in at the start, signed
// in, in English and the light look, with no second window, so the next
// test's setup begins from a known place (harness.ts, renewPage). Every test
// after the setup also brings the page to what it needs by itself (openConn,
// pgConsole, otherWindow): none relies on what an earlier test left.
afterEach(async (t) => {
  if (t.passed) return;
  page = await renewPage(g);
  if (other && !other.isClosed()) await other.close().catch(() => undefined);
  await arrive();
});

/** Signed in (a failed test may have signed out), in English and the light look (the browser keeps them for every window). */
async function arrive() {
  await visible(page.locator('[data-testid="start"], [data-testid="signin"]'));
  if ((await page.getByTestId('signin').count()) > 0) {
    await page.locator('#pw').fill(ADMIN_PASSWORD);
    await page.locator('form button[type="submit"]').click();
    await visible(page.getByTestId('start'));
  }
  const now = await page.evaluate(() => ({ lang: document.documentElement.getAttribute('lang'), look: document.documentElement.getAttribute('data-look') }));
  if (now.lang !== 'en' || now.look !== 'light') await prefs(page, { lang: 'en', look: 'light' });
}

/** A part of the page by its test id, outside the documents that are not shown. */
const byId = (id: string) => shownId(page, id);

async function clean(label: string, expected: RegExp[] = []) {
  const csp = await cspViolations(page);
  const left = g.problems.filter((p) => !expected.some((re) => re.test(p)));
  g.problems.length = 0;
  assert.deepEqual([...left, ...csp.map((c) => `CSP violation: ${c}`)], [], `after ${label}`);
}

const row = (p: Page, name: string) => p.getByTestId('conn-row').filter({ has: p.locator(`.conn-name`, { hasText: new RegExp(`^${name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}$`) }) });

/** Shows a page's Connections document, opening it if it is not open. */
async function connectionsOf(p: Page) {
  if ((await shownId(p, 'connections').count()) === 0) await openConnectionsDoc(p);
}

/** Picks a saved connection's row in a page's Connections document and presses a toolbar button. */
async function onRow(p: Page, name: string, act: 'open' | 'edit' | 'delete') {
  await connectionsOf(p);
  await row(p, name).click();
  await shownId(p, `conn-${act}`).click();
}

async function addPg(p: Page, name: string, database: string, password?: string) {
  assert.ok(fixture);
  await p.getByTestId('tree-add').click();
  await visible(p.getByTestId('conn-form'));
  await p.getByTestId('driver-postgresql').check();
  await p.locator('#conn-name').fill(name);
  await p.locator('#f-host').fill('127.0.0.1');
  await p.locator('#f-port').fill(PG_PORT);
  await p.locator('#f-tls').selectOption('encrypt');
  await p.locator('#f-user').fill(fixture.name);
  await p.locator('#f-database').fill(database);
  await p.locator('#f-password').fill(password ?? fixture.password);
  await p.getByTestId('conn-save').click();
  await visible(p.getByTestId('conn-note'));
}

/** Opens a saved connection from its row, unless it is open (or opening) in this page already. */
async function openConn(p: Page, name: string) {
  await connectionsOf(p);
  await row(p, name).click();
  const open = shownId(p, 'conn-open');
  if (await open.isEnabled()) await open.click();
  await visible(p.getByTestId('server'), 40_000);
}

/** Closes every connection open in a page, confirming where a console asks. */
async function closeAll(p: Page) {
  for (let n = await p.getByTestId('ws-close').count(); n > 0; n = await p.getByTestId('ws-close').count()) {
    await p.getByTestId('ws-close').first().click();
    const asked = await shownId(p, 'confirm').waitFor({ state: 'visible', timeout: 1_000 }).then(() => true, () => false);
    if (asked) await shownId(p, 'confirm').getByTestId('confirm-yes').click();
    await p.waitForFunction((was) => document.querySelectorAll('[data-testid="ws-close"]').length < was, n);
  }
}

/** A console on PG lab in the fixture's database: the one shown, or one opened. */
async function pgConsole() {
  assert.ok(fixture);
  if ((await current(page).locator('[data-testid="sql-area"]').count()) > 0) return;
  await openConn(page, 'PG lab');
  await openTreePath(page, [fixture.name, 'public']);
  await toConsole(page);
}

/** Closes the open connection from its row in the tree; its documents close with it. */
async function closeConn(p: Page) {
  await p.getByTestId('ws-close').first().click();
  await p.getByTestId('server').waitFor({ state: 'detached' });
}

/** Expands the tree along a path; the last container is the place picked. */
const openTreePath = (p: Page, path: string[]) => expandPath(p, path);

const relationItem = (name: string) => page.locator(`[data-testid="tree-relation"][data-name=${css(name)}]`);

const openRelation = (name: string) => openRelationDoc(page, name);

/** The name in the tab of the document shown now. */
const shownTab = () => page.locator('[data-testid="doc-tab"].on .doc-name');

/** Puts a page's open connection away from its row in the tree after it was cut, and waits until it is gone. */
async function dismissCut(p: Page) {
  await p.getByTestId('ws-dismiss').first().click();
  await p.getByTestId('ws-closed').waitFor({ state: 'detached' });
  await p.getByTestId('ws-gone').waitFor({ state: 'detached' });
}

async function waitRunEnd(p: Page = page) {
  await p.locator('[data-testid="sql-running"]').waitFor({ state: 'detached', timeout: 60_000 });
}

async function runSql(script: string, p: Page = page) {
  await shownId(p, 'sql-area').fill(script);
  await shownId(p, 'sql-run').click();
}

/** A drawing of an element, with nothing under the pointer and no focus ring. */
async function picture(l: Locator): Promise<Buffer> {
  await page.mouse.move(1, 1);
  await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
  return l.screenshot({ animations: 'disabled', caret: 'hide' });
}

/** Two texts that draw differently: same box size (the same characters), different pixels. */
async function drawsDifferently(a: Locator, b: Locator, what: string) {
  const [ba, bb] = [await a.boundingBox(), await b.boundingBox()];
  assert.ok(ba && bb, `${what}: both are drawn`);
  assert.ok(Math.abs(ba.width - bb.width) < 1.5, `${what}: the same characters take the same room (${ba.width} and ${bb.width})`);
  assert.notEqual(Buffer.compare(await picture(a), await picture(b)), 0, `${what}: drawn the same`);
}

/** The second window: the one open, or a new one. */
async function otherWindow(): Promise<Page> {
  if (other && !other.isClosed()) return other;
  return secondWindow();
}

/** A page that shares this page's sign-in: another window of the same browser. */
async function secondWindow(): Promise<Page> {
  const key = await page.evaluate(() => sessionStorage.getItem('cdm.key'));
  const other = await g.context.newPage();
  await other.addInitScript((k) => {
    if (k) sessionStorage.setItem('cdm.key', k);
  }, key);
  other.on('pageerror', (e) => g.problems.push(`second window, page error: ${e.message}`));
  other.on('dialog', (d) => {
    g.problems.push(`second window, browser dialog: ${d.type()}`);
    void d.dismiss();
  });
  await other.goto('/');
  await visible(other.getByTestId('start'));
  return other;
}

/** The requests a page sends from now on. */
function watchRequests(p: Page) {
  const seen: Array<{ method: string; path: string; body: unknown }> = [];
  const on = (r: Request) => {
    const path = new URL(r.url()).pathname;
    if (!path.startsWith('/api/')) return;
    let body: unknown = null;
    try {
      body = r.postDataJSON();
    } catch {
      body = null;
    }
    seen.push({ method: r.method(), path, body });
  };
  p.on('request', on);
  return { seen, stop: () => p.off('request', on) };
}

/** Types the password again: a stored one is kept behind a Replace button until asked. */
async function typePassword(p: Page) {
  assert.ok(fixture);
  if ((await p.locator('#f-password[type="password"]').count()) === 0) await p.locator('#f-password').click();
  await p.locator('#f-password[type="password"]').fill(fixture.password);
}

async function editConnection(p: Page, from: string, to: { name: string; database: string }) {
  assert.ok(fixture);
  await onRow(p, from, 'edit');
  await visible(p.getByTestId('conn-form'));
  await p.locator('#conn-name').fill(to.name);
  await p.locator('#f-database').fill(to.database);
  await typePassword(p);
  await p.getByTestId('conn-save').click();
  await visible(p.getByTestId('conn-note'));
}

test('setup, and the connections the checks use', async () => {
  await page.goto('/');
  await visible(byId('setup'));
  await typeSetupCodeIfAsked(page, program);
  await page.locator('#pw').fill(ADMIN_PASSWORD);
  await page.locator('#pw2').fill(ADMIN_PASSWORD);
  await page.locator('form button[type="submit"]').click();
  await visible(byId('start'));
  assert.ok(fixture);
  await addPg(page, 'PG lab', fixture.name);
  await addPg(page, 'Edited', fixture.name);
  await addPg(page, CONN_1, fixture.name);
  await addPg(page, CONN_2, fixture.name);
  await addPg(page, 'Wrong password', fixture.name, 'not-the-password');
  await byId('tree-add').click();
  await visible(byId('conn-form'));
  await byId('driver-mariadb').check();
  await page.locator('#conn-name').fill('Lab MariaDB');
  await page.locator('#f-host').fill('127.0.0.1');
  await page.locator('#f-port').fill(MARIADB_PORT);
  await page.locator('#f-tls').selectOption('encrypt');
  await page.locator('#f-user').fill(fixture.name);
  await page.locator('#f-password').fill(fixture.password);
  await byId('conn-save').click();
  await visible(byId('conn-note'));
  await byId('tree-add').click();
  await visible(byId('conn-form'));
  await byId('driver-mariadb').check();
  await page.locator('#conn-name').fill('Edited MariaDB');
  await page.locator('#f-host').fill('127.0.0.1');
  await page.locator('#f-port').fill(MARIADB_PORT);
  await page.locator('#f-tls').selectOption('encrypt');
  await page.locator('#f-user').fill(fixture.name);
  await page.locator('#f-password').fill(fixture.password);
  await byId('conn-save').click();
  await visible(byId('conn-note'));
  await clean('setup', [/status of 4\d\d/]);
});

let other: Page;

/** One change made in another window: the field, its label in the identity, and the new value. */
interface Change {
  field: string;
  label: string;
  value: () => string;
}

/** The value a window or a heading names for a field of the connection. */
const named = (text: string, label: string) => new RegExp(`${label}: (\\S+)`).exec(text)?.[1] ?? null;

async function changeIn(p: Page, from: string, change: Change) {
  assert.ok(fixture);
  await p.goto('/');
  await visible(p.getByTestId('start'));
  await onRow(p, from, 'edit');
  await visible(p.getByTestId('conn-form'));
  await p.locator(change.field).fill(change.value());
  await typePassword(p);
  await p.getByTestId('conn-save').click();
  await visible(p.getByTestId('conn-note'));
}

for (const engine of ['PostgreSQL', 'MariaDB'] as const) {
  test(`finding 1, ${engine}: tab B changes ${engine === 'PostgreSQL' ? 'the database, then the server, then the user' : 'the server, then the user (the database is the place picked)'}; tab A never shows the old target in a confirmation window, and the console answers what the window named`, async () => {
    assert.ok(fixture);
    const pg = engine === 'PostgreSQL';
    const name = pg ? 'Edited' : 'Edited MariaDB';
    const changes: Change[] = [
      ...(pg ? [{ field: '#f-database', label: 'First database', value: () => 'postgres' }] : []),
      { field: '#f-host', label: 'Host', value: () => 'localhost' },
      { field: '#f-user', label: 'User name', value: () => userB },
    ];
    const destructive = pg ? 'DROP TABLE public.cdm_never_made' : 'DROP TABLE cdm_never_made';
    await openConn(page, name);
    if (!pg) await openTreePath(page, [fixture.name]);
    await toConsole(page);
    other = await otherWindow();

    for (const change of changes) {
      // A window open on the connection as it is.
      await runSql(destructive);
      await visible(byId('sql-confirm'));
      const before = await byId('confirm-where').innerText();
      assert.notEqual(named(before, change.label), change.value(), 'the window names the connection as it was');

      const sent = watchRequests(page);
      await changeIn(other, name, change);
      const from = sent.seen.length;
      // The person confirms the window; the page checks first and sends nothing.
      await byId('sql-confirm').getByTestId('confirm-yes').click({ timeout: 2_000 }).catch(() => undefined);
      await visible(byId('ws-changed'), 15_000);
      await textMatches(byId('ws-changed-now'), new RegExp(`It now points at: ${name} · ${engine} .*${change.label}: ${change.value()}`));
      assert.equal(await byId('sql-confirm').count(), 0, 'no window is left naming the old target');
      assert.equal(await byId('sql-area').count(), 0, 'the console is not shown: its document says what changed');
      await visible(byId('doc-changed'));
      assert.equal(await page.getByTestId('tree-container').count(), 0, 'nothing of the old tree is left to work with');
      await page.waitForTimeout(1_500);
      const bad = sent.seen.slice(from).filter((r) => r.method === 'POST' && /\/run$|\/open$|\/consoles$|\/list$|\/describe$|\/read$|\/count$/.test(r.path));
      assert.deepEqual(bad, [], `${change.label}: nothing was run, nothing was opened by itself`);
      sent.stop();
      await shot(page, `changed-elsewhere-${engine}-${change.label.replace(/ /g, '-').toLowerCase()}`);

      // Opened as it is now: the heading and every window name what is open.
      await byId('ws-open-now').click();
      await visible(byId('server'), 40_000);
      await textMatches(byId('ws-identity'), new RegExp(`${change.label}: ${change.value()}( ·|$)`));
      await toConsole(page);
      await runSql(destructive);
      await visible(byId('sql-confirm'));
      const where = await byId('confirm-where').innerText();
      assert.equal(named(where, change.label), change.value(), 'the window names the target as it is now');
      assert.equal(await byId('confirm-differs').count(), 0, 'what the window names is what the page shows');
      await textMatches(byId('confirm-index'), /^Statement 1 of 1$/);
      await page.keyboard.press('Escape');
      await byId('sql-confirm').waitFor({ state: 'detached' });
      // The same console answers where it is and as whom: what the window named.
      await runSql(pg ? 'SELECT current_database(), current_user, current_schema()' : 'SELECT DATABASE(), CURRENT_USER()');
      await waitRunEnd();
      const cells = await byId('sql-results').locator('tbody tr').first().locator('td.cell').allTextContents();
      if (pg) assert.equal(cells[0], named(where, 'First database'), 'the window named the database the connection signs in to');
      assert.equal(cells[1]!.split('@')[0], named(where, 'User name'), 'the window named the user the connection signs in as');
      assert.equal(/^Runs in: (.+)$/m.exec(where)?.[1], pg ? `${cells[0]} › ${cells[2]}` : cells[0], 'the window’s Runs in is where the console runs');
      assert.equal(/^As user: (\S+)$/m.exec(where)?.[1], cells[1], 'the window’s user is the one the console runs as');
    }
    await shot(page, `opened-as-it-is-now-${engine}`);

    // A target the program says differs from what the page shows is said plainly before Confirm.
    await page.route('**/run', async (route) => {
      const res = await route.fetch();
      if (res.status() !== 409) return route.fulfill({ response: res });
      const body = (await res.json()) as { target?: { connection?: { values: Record<string, string> } } };
      if (body.target?.connection) body.target.connection.values.host = '192.0.2.10';
      await route.fulfill({ response: res, json: body });
    });
    await runSql(destructive);
    await visible(byId('sql-confirm'));
    await textMatches(byId('confirm-differs'), /not what this page shows/);
    assert.equal(named(await byId('confirm-where').innerText(), 'Host'), '192.0.2.10', 'the window names what the program said');
    await shot(page, `confirm-target-differs-${engine}`);
    await page.keyboard.press('Escape');
    await byId('sql-confirm').waitFor({ state: 'detached' });
    await page.unroute('**/run');
    await closeConn(page);
    await clean(`changed elsewhere, ${engine}`, [/status of 4\d\d/]);
  });
}

/**
 * Holds a page's own reads of the connection list until released: what the
 * list shows stays as it is for a step, whatever the timing of its 30-second
 * refresh. A read the page made meanwhile is answered on release.
 */
async function holdList(p: Page) {
  let release: () => void = () => undefined;
  const gate = new Promise<void>((r) => (release = r));
  const list = /\/api\/v1\/connections(\?[^/]*)?$/;
  const handler = async (route: Route) => {
    if (route.request().method() !== 'GET') return route.continue();
    await gate;
    await route.continue().catch(() => undefined);
  };
  await p.route(list, handler);
  return async () => {
    release();
    await p.unroute(list, handler);
  };
}

test('finding 1: Open on a list row that is no longer current opens nothing and says what the connection now points at; Open on the row as it is now opens it', async () => {
  assert.ok(fixture);
  other = await otherWindow();
  await closeAll(page);
  await openConn(page, 'PG lab');
  await closeConn(page);
  // The focus does not stay on the body when Close takes the button away: it stays on the connection's row.
  assert.equal(await page.evaluate(() => document.activeElement?.getAttribute('role')), 'treeitem');
  // A connection of this test's own, so that no earlier test's edits matter.
  await addPg(page, 'Stale row', fixture.name);
  await connectionsOf(page);
  await visible(row(page, 'Stale row'));
  // The list must not refresh by itself between the edit and the click: the
  // row shown must be the stale one when Open is pressed.
  const release = await holdList(page);
  // The other window reads the list again, so that it holds the new connection.
  await other.goto('/');
  await visible(other.getByTestId('start'));
  await editConnection(other, 'Stale row', { name: 'Stale row (back)', database: 'postgres' });
  await visible(row(page, 'Stale row'));
  assert.equal(await row(page, 'Stale row (back)').count(), 0, 'the row shown is the stale one');
  const sent = watchRequests(page);
  await onRow(page, 'Stale row', 'open');
  await visible(byId('ws-changed'));
  await textMatches(byId('ws-changed-now'), /It now points at: Stale row \(back\) · PostgreSQL .*First database: postgres/);
  assert.deepEqual(sent.seen.filter((r) => r.method === 'POST'), [], 'the page read the connection first and opened nothing');
  sent.stop();
  await shot(page, 'stale-row-not-opened');
  // Once the list names the connection as it is now, Open on that row opens
  // what the row says (and not the record the page held before).
  await release();
  await visible(row(page, 'Stale row (back)'), 40_000);
  const opens = watchRequests(page);
  await onRow(page, 'Stale row (back)', 'open');
  await visible(byId('server'), 40_000);
  await textMatches(byId('ws-identity'), /First database: postgres$/);
  opens.stop();
  assert.equal(opens.seen.filter((r) => r.method === 'POST' && r.path.endsWith('/open')).length, 1, 'opened once, from the row');
  assert.equal(await byId('ws-changed').count(), 0, 'not said changed again');
  await closeConn(page);
  await clean('stale row', [/status of 4\d\d/]);
});

/**
 * How often a shown activity list reads itself again (REFRESH_MS in
 * src/screens/Activity.tsx, written here, not imported). A close from another
 * window is learnt at the next read, which answers not_open.
 */
const ACTIVITY_REFRESH_MS = 3_000;

test('finding 1: a connection closed from another window says so and opens again only when asked', async () => {
  other = await otherWindow();
  await openConn(page, 'PG lab');
  await toActivity(page);
  await visible(byId('activity-view'));
  await other.goto('/');
  await openConn(other, 'PG lab');
  const sent = watchRequests(page);
  await closeConn(other);
  // Several refresh periods: one read may already be on its way when the
  // close lands, and the lab may be slow. A passing case returns at once.
  await visible(byId('ws-closed'), 5 * ACTIVITY_REFRESH_MS);
  await textMatches(byId('ws-closed'), /This connection was closed\..*changed or closed from another window/);
  await page.waitForTimeout(4_000);
  assert.deepEqual(sent.seen.filter((r) => r.method === 'POST'), [], 'nothing was opened by itself');
  await shot(page, 'closed-elsewhere-open-again');
  await byId('ws-open-again').click();
  await visible(byId('server'), 40_000);
  sent.stop();
  assert.ok(sent.seen.some((r) => r.method === 'POST' && r.path.endsWith('/open')), 'Open again opened it');
  await other.close();
  await closeConn(page);
  await clean('closed elsewhere', [/status of 4\d\d/]);
});

test('Enter and a double-click on the row of a connection open here open nothing again: Open is not offered, and its SQL tab keeps its unsaved script', async () => {
  await closeAll(page);
  await openConn(page, 'PG lab');
  await toConsole(page);
  const script = 'SELECT 1 -- typed, not run';
  await shownId(page, 'sql-area').fill(script);
  const sent = watchRequests(page);
  await connectionsOf(page);
  const pg = row(page, 'PG lab');
  await pg.dblclick();
  await pg.focus();
  await pg.press('Enter');
  await page.waitForTimeout(1_500);
  sent.stop();
  assert.deepEqual(sent.seen.filter((r) => r.method === 'POST' && r.path.endsWith('/open')), [], 'neither opened it again');
  assert.equal(await shownId(page, 'conn-open').isEnabled(), false, 'Open is not offered for it');
  assert.ok((await page.getByTestId('server').count()) > 0, 'the connection stays open');
  await toConsole(page);
  assert.equal(await shownId(page, 'sql-area').inputValue(), script, 'the SQL tab keeps what was typed');
  await closeAll(page);
  await clean('an open connection asked to open again', [/status of 4\d\d/]);
});

test('finding 2: right-to-left letters next to digits draw differently in the tree, a tab, the grid and the confirmation window', async () => {
  assert.ok(fixture);
  await openConn(page, 'PG lab');
  await openTreePath(page, [fixture.name, 'public']);
  for (const n of [HE_A, HE_B, AR_A, AR_B]) await visible(relationItem(n));
  await drawsDifferently(relationItem(HE_A).locator('.name'), relationItem(HE_B).locator('.name'), 'Hebrew in the tree');
  await drawsDifferently(relationItem(AR_A).locator('.name'), relationItem(AR_B).locator('.name'), 'Arabic in the tree');
  await shot(page, 'rtl-tree');

  const tab = async (name: string) => {
    await openRelation(name);
    return picture(shownTab());
  };
  for (const [a, b] of [[HE_A, HE_B], [AR_A, AR_B]] as const) {
    assert.notEqual(Buffer.compare(await tab(a), await tab(b)), 0, `${a} and ${b} in the tab`);
  }

  await openRelation('rtl_values');
  const cells = current(page).locator('[data-testid="grid"] tbody tr td.cell:nth-child(3) [data-cell]');
  assert.equal(await cells.count(), 6);
  for (const [i, j] of [[0, 1], [2, 3], [4, 5]] as const) await drawsDifferently(cells.nth(i), cells.nth(j), `grid values ${i + 1} and ${j + 1}`);
  await shot(page, 'rtl-grid');

  await toConsole(page);
  const confirmPicture = async (script: string) => {
    await runSql(script);
    await visible(byId('sql-confirm'));
    const pre = byId('confirm-statement').locator('pre');
    const out = { pic: await picture(pre), box: await pre.boundingBox() };
    await page.keyboard.press('Escape');
    await byId('sql-confirm').waitFor({ state: 'detached' });
    return out;
  };
  const a = await confirmPicture(`DROP TABLE "${HE_A}";`);
  await runSql(`DROP TABLE "${HE_A}";`);
  await visible(byId('sql-confirm'));
  await shot(page, 'rtl-confirm-window');
  await page.keyboard.press('Escape');
  await byId('sql-confirm').waitFor({ state: 'detached' });
  const b = await confirmPicture(`DROP TABLE "${HE_B}";`);
  assert.ok(a.box && b.box && Math.abs(a.box.width - b.box.width) < 1.5);
  assert.notEqual(Buffer.compare(a.pic, b.pic), 0, 'the two statements draw differently in the window');
  await clean('right to left');
});

test('finding 3: the position after non-ASCII text is the column the program’s byte offset points at, counted in characters a person sees', async () => {
  await pgConsole();
  const answer = page.waitForResponse((r) => r.url().endsWith('/run') && r.request().method() === 'POST');
  const script = "SELECT 'ğüşıöç', '中文', '\u{1F600}' FORM x";
  await runSql(script);
  const body = (await (await answer).json()) as { results: Array<{ error: { position: number } | null; statement: { text: string } }> };
  await waitRunEnd();
  const r = body.results[0]!;
  assert.ok(r.error && r.error.position >= 0, 'the engine points at a place');
  // Counted here without the screens' code: graphemes before the byte offset.
  const bytes = new TextEncoder().encode(r.statement.text).slice(0, r.error.position);
  const before = new TextDecoder().decode(bytes);
  const column = [...new Intl.Segmenter(undefined, { granularity: 'grapheme' }).segment(before)].length + 1;
  await textMatches(byId('statement-failed'), new RegExp(`line 1, character ${column} of this statement`));
  await shot(page, 'position-after-non-ascii');
  await clean('position', [/status of 4\d\d/]);
});

test('finding 3, the driver’s part: PostgreSQL’s position after non-ASCII text points at the right character', async () => {
  await pgConsole();
  const script = "SELECT 'ğüşıöç', '中文', '\u{1F600}' FORM x";
  await runSql(script);
  await waitRunEnd();
  const column = [...new Intl.Segmenter(undefined, { granularity: 'grapheme' }).segment(script.slice(0, script.lastIndexOf('x')))].length + 1;
  await textMatches(byId('statement-failed'), new RegExp(`line 1, character ${column} of this statement`), 3_000);
});

test('finding 4: a copy gives the real text: names, values, the whole-value window and the script box; labels copy as nothing', async () => {
  await g.context.grantPermissions(['clipboard-read', 'clipboard-write'], { origin: program.base });
  const copyOf = async (target: Locator | ((p: Page) => Promise<void>)) => {
    await page.evaluate(() => navigator.clipboard.writeText('(before)'));
    await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
    if (typeof target === 'function') await target(page);
    else {
      await target.evaluate((el) => {
        const r = document.createRange();
        r.selectNodeContents(el);
        const s = document.getSelection()!;
        s.removeAllRanges();
        s.addRange(r);
      });
    }
    await page.keyboard.press('Control+C');
    await page.waitForTimeout(150);
    return page.evaluate(() => navigator.clipboard.readText());
  };

  // A name in the tree, drawn in runs.
  assert.ok(fixture);
  await openConn(page, 'PG lab');
  await openTreePath(page, [fixture.name, 'public']);
  assert.equal(await copyOf(relationItem(HE_B).locator('.name')), HE_B, 'a right-to-left name copies in stored order');
  await openRelation('copy_me');
  const cell = (r: number, c: number) => current(page).locator('[data-testid="grid"] tbody tr').nth(r).locator('td.cell').nth(c);
  assert.equal(await copyOf(cell(0, 1)), '  two leading', 'spaces shown as ␣ copy as spaces');
  assert.equal(await copyOf(cell(1, 1)), 'safe‮txt', 'a mark copies as its character');
  assert.equal(await copyOf(cell(3, 1)), 'a\r\nb', 'a line break shown as a mark copies as CR LF');
  assert.equal(await copyOf(cell(0, 2)), '', 'NULL copies as nothing');
  assert.equal(await copyOf(cell(2, 1)), '', 'the empty text copies as nothing');
  assert.equal(await copyOf(cell(1, 2)), '', 'binary data copies as nothing');
  assert.equal(await copyOf(current(page).locator('[data-testid="grid"] tbody tr').nth(0)), '1\t  two leading\t', 'a row: cells apart by tabs, without its number');
  // Part of a value: from inside "safe" to inside "txt", over the mark.
  const part = await copyOf(async () => {
    await cell(1, 1).evaluate((td) => {
      const texts: Text[] = [];
      const w = document.createTreeWalker(td, NodeFilter.SHOW_TEXT);
      for (let n = w.nextNode(); n; n = w.nextNode()) texts.push(n as Text);
      const first = texts.find((t) => t.nodeValue === 'safe')!;
      const last = texts.find((t) => t.nodeValue === 'txt')!;
      const r = document.createRange();
      r.setStart(first, 2);
      r.setEnd(last, 2);
      document.getSelection()!.removeAllRanges();
      document.getSelection()!.addRange(r);
    });
  });
  assert.equal(part, 'fe‮tx', 'a part of a value maps back through its marks');
  // The whole-value window.
  await cell(3, 1).click();
  await visible(byId('cell-detail'));
  assert.equal(await copyOf(byId('cell-detail-value')), 'a\r\nb', 'the whole value copies exactly');
  await byId('cell-detail-close').click();
  // The script box of the confirmation window.
  await toConsole(page);
  const script = 'DELETE FROM public.scratch -- a b  c ⁦x⁩';
  await runSql(script);
  await visible(byId('sql-confirm'));
  assert.equal(await copyOf(byId('confirm-script')), script, 'the script box copies the script exactly');
  await page.keyboard.press('Escape');
  await byId('sql-confirm').waitFor({ state: 'detached' });
  // The screens' own words copy as the browser copies them.
  assert.equal(await copyOf(byId('sql-view').locator('.sql-results .panel-head .title')), 'Results');
  await page.evaluate(() => document.getSelection()?.removeAllRanges());
  await clean('copy');
});

/** Every element holds its whole name, inside the window, nothing of it cut or hidden. */
async function wholeNames(l: Locator, expected: string[], where: string) {
  const out = await l.evaluateAll((els) =>
    els.map((el) => {
      el.scrollIntoView({ block: 'nearest', inline: 'nearest' });
      const r = el.getBoundingClientRect();
      const cut: string[] = [];
      if (el.scrollWidth > el.clientWidth + 1) cut.push(`scrolls ${el.scrollWidth} > ${el.clientWidth}`);
      if (r.left < -1 || r.right > window.innerWidth + 1) cut.push(`outside the window ${r.left}–${r.right} of ${window.innerWidth}`);
      for (let a = el.parentElement; a; a = a.parentElement) {
        const cs = getComputedStyle(a);
        if (cs.overflowX === 'visible' && cs.overflowY === 'visible') continue;
        const ar = a.getBoundingClientRect();
        if (r.left < ar.left - 1 || r.right > ar.right + 1) cut.push(`cut by <${a.tagName.toLowerCase()} class="${a.className}">`);
      }
      if (getComputedStyle(el).textOverflow === 'ellipsis') cut.push('ellipsis');
      return { text: el.textContent ?? '', cut };
    }),
  );
  assert.deepEqual(out.map((o) => o.text).sort(), [...expected].sort(), `${where}: the whole names`);
  for (const o of out) assert.deepEqual(o.cut, [], `${where}: ${o.text}`);
}

for (const width of [1366, 420]) {
  test(`finding 5 at ${width} px: names of 63 characters that differ only in the last are shown whole, in the list, windows, headings, the tree and "Runs in", on both engines`, async () => {
    assert.ok(fixture);
    await page.setViewportSize({ width, height: 800 });
    if (await page.getByTestId('ws-close').count()) await closeConn(page);
    await connectionsOf(page);
    await wholeNames(byId('connections').locator('.conn-name').filter({ hasText: /^conn_/ }), [CONN_1, CONN_2], 'the list');
    await onRow(page, CONN_1, 'delete');
    await visible(byId('confirm'));
    await wholeNames(byId('confirm').locator('.dialog-title .shown'), [CONN_1], 'the delete window');
    await shot(page, `long-names-delete-window-${width}`);
    await page.keyboard.press('Escape');
    await byId('confirm').waitFor({ state: 'detached' });

    await openConn(page, CONN_1);
    await wholeNames(page.locator('[data-testid="tree-conn"] .lb .name').filter({ hasText: /^conn_/ }), [CONN_1, CONN_2], 'the tree’s connections');
    await openTreePath(page, [fixture.name, LONG_SCHEMA]);
    await visible(relationItem(LONG_1));
    await visible(relationItem(LONG_2));
    await wholeNames(page.locator(`[data-testid="tree-container"][data-name=${css(LONG_SCHEMA)}] .name`), [LONG_SCHEMA], 'the tree');
    await wholeNames(page.locator('[data-testid="tree-relation"] .name').filter({ hasText: /^long_name_/ }), [LONG_1, LONG_2], 'the tree');
    await shot(page, `long-names-tree-${width}`);
    await openRelation(LONG_1);
    await wholeNames(shownTab(), [LONG_1], 'the tab');
    await wholeNames(byId('grid-title').locator('.name'), [LONG_1], 'the view heading');
    await toConsole(page);
    await runSql(`DROP TABLE "${LONG_2}"`);
    await visible(byId('sql-confirm'));
    await wholeNames(byId('confirm-where').locator('p').first().locator('.name'), [CONN_1], 'the confirmation window’s connection');
    await wholeNames(byId('confirm-runs-in').locator('.name'), [fixture.name, LONG_SCHEMA], 'the confirmation window’s Runs in');
    await shot(page, `long-names-confirm-window-${width}`);
    await page.keyboard.press('Escape');
    await byId('sql-confirm').waitFor({ state: 'detached' });
    await runSql('BEGIN');
    await waitRunEnd();
    await page.getByTestId('ws-close').first().click();
    await visible(byId('confirm'));
    await wholeNames(byId('ws-close-which').locator('.name'), [CONN_1], 'the close window');
    await shot(page, `long-names-close-window-${width}`);
    await page.keyboard.press('Escape');
    await byId('confirm').waitFor({ state: 'detached' });
    await runSql('ROLLBACK');
    await waitRunEnd();
    await closeConn(page);

    await openConn(page, 'Lab MariaDB');
    await openTreePath(page, [fixture.name]);
    await visible(relationItem(LONG_1));
    await visible(relationItem(LONG_2));
    await wholeNames(page.locator('[data-testid="tree-relation"] .name').filter({ hasText: /^long_name_/ }), [LONG_1, LONG_2], 'the MariaDB tree');
    await shot(page, `long-names-mariadb-tree-${width}`);
    await closeConn(page);
    await page.setViewportSize({ width: 1366, height: 768 });
    await clean(`long names at ${width}`, [/status of 4\d\d/]);
  });
}

test('finding 6: NULL, the empty text and binary data are read aloud with names no value has, in both languages', async () => {
  assert.ok(fixture);
  await openConn(page, 'PG lab');
  await openTreePath(page, [fixture.name, 'public']);
  await openRelation('labels');
  const cell = (r: number, c: number) => current(page).locator('[data-testid="grid"] tbody tr').nth(r).locator('td.cell').nth(c);
  const heard = async () => ({
    null: await cell(0, 1).ariaSnapshot(),
    nullText: await cell(1, 1).ariaSnapshot(),
    empty: await cell(2, 1).ariaSnapshot(),
    emptyText: await cell(3, 1).ariaSnapshot(),
    binary: await cell(4, 2).ariaSnapshot(),
    binaryText: await cell(4, 1).ariaSnapshot(),
  });
  const en = await heard();
  assert.match(en.null, /img "NULL, no value"/);
  assert.match(en.empty, /img "Empty text"/);
  assert.match(en.binary, /img "Binary data, 4 B"/);
  assert.doesNotMatch(en.nullText, /img/);
  assert.doesNotMatch(en.emptyText, /img/);
  assert.doesNotMatch(en.binaryText, /img/);
  assert.notEqual(en.null, en.nullText);
  assert.notEqual(en.empty, en.emptyText);
  assert.notEqual(en.binary, en.binaryText);
  await prefs(page, { lang: 'tr' });
  const tr = await heard();
  assert.match(tr.null, /img "NULL, değer yok"/);
  assert.match(tr.empty, /img "Boş metin"/);
  assert.match(tr.binary, /img "İkili veri, 4 B"/);
  await prefs(page, { lang: 'en' });
  await clean('labels read aloud');
});

test('finding 7: while SQL runs, the live sentence stays still and the clock is outside it', async () => {
  await pgConsole();
  // Long enough to still run at the last look below, however slowly the lab
  // answers (a sleep of four seconds left less than two to spare, and the
  // lab's clock steps forward, which ends a sleep early); Stop ends it.
  await runSql('SELECT pg_sleep(25)');
  const live = byId('sql-running').locator('[role="status"]');
  await visible(live);
  const said = await live.textContent();
  const clock = await byId('sql-clock').textContent();
  assert.doesNotMatch(said ?? '', /\d/, 'no clock in the live sentence');
  assert.equal(await byId('sql-clock').evaluate((el) => el.closest('[role="status"], [role="alert"], [aria-live]') === null), true, 'the clock is in no live region');
  await page.waitForTimeout(2_200);
  assert.equal(await live.textContent(), said);
  assert.notEqual(await byId('sql-clock').textContent(), clock, 'the clock moved');
  await byId('sql-stop').click();
  await waitRunEnd();
  await textMatches(byId('statement-failed'), /stopped/);
  await clean('running');
});

/** What a window's aria-describedby reads out holds each of these. */
async function described(dialog: Locator, must: RegExp[]) {
  const ids = ((await dialog.getAttribute('aria-describedby')) ?? '').split(' ').filter(Boolean);
  assert.ok(ids.length >= 1, 'described');
  const text = (await Promise.all(ids.map((id) => dialog.locator(`[id=${css(id)}]`).textContent()))).join(' ');
  for (const re of must) assert.match(text, re);
}

test('finding 8: each window is described by where it acts and its lead sentence', async () => {
  await pgConsole();
  await runSql('DROP TABLE public.scratch');
  await visible(byId('sql-confirm'));
  await described(byId('sql-confirm'), [/Connection: [A-Z]{2,5}PG lab/, /Runs in:/, /As user:/, /These statements remove data/]);
  await page.keyboard.press('Escape');
  await byId('sql-confirm').waitFor({ state: 'detached' });
  await runSql('BEGIN');
  await waitRunEnd();
  await page.getByTestId('ws-close').first().click();
  await visible(byId('confirm'));
  await described(byId('confirm'), [/PG lab · PostgreSQL/, /A transaction is open in the SQL tab/]);
  await page.keyboard.press('Escape');
  await byId('confirm').waitFor({ state: 'detached' });
  await runSql('ROLLBACK');
  await waitRunEnd();
  await closeConn(page);
  await onRow(page, 'Wrong password', 'delete');
  await visible(byId('confirm'));
  await described(byId('confirm'), [/PostgreSQL/, /Only the saved connection and its saved password are removed/]);
  await page.keyboard.press('Escape');
  await byId('confirm').waitFor({ state: 'detached' });
  await clean('described windows');
});

test('finding 12: an open that fails for a reason an edit can fix offers Edit beside Try again', async () => {
  await onRow(page, 'Wrong password', 'open');
  await visible(byId('ws-open-failed'), 40_000);
  await visible(byId('ws-try-again'));
  await visible(byId('ws-edit'));
  await shot(page, 'open-failed-edit-beside');
  await byId('ws-edit').click();
  await visible(byId('conn-form'));
  assert.equal(await page.locator('#conn-name').inputValue(), 'Wrong password');
  await byId('conn-form').getByRole('button', { name: 'Cancel', exact: true }).click();
  await byId('conn-form').waitFor({ state: 'detached' });
  await page.getByTestId('ws-dismiss').first().click();
  await clean('edit beside', [/status of 4\d\d/]);
});

test('finding 10: after Stop and Delete the focus goes to the list heading or the next row, never the body', async () => {
  assert.ok(fixture);
  await openConn(page, 'PG lab');
  await toConsole(page);
  await runSql('SELECT pg_sleep(20)');
  await visible(byId('sql-running'));
  await toActivity(page);
  const r = await visible(page.getByTestId('activity-row').filter({ hasText: 'pg_sleep(20)' }), 10_000);
  await r.getByTestId('activity-stop').click();
  await visible(byId('activity-confirm'));
  await byId('activity-confirm').getByTestId('confirm-yes').click();
  await byId('activity-confirm').waitFor({ state: 'detached', timeout: 15_000 });
  await page.waitForTimeout(300);
  assert.equal(await page.evaluate(() => document.activeElement?.getAttribute('data-testid')), 'activity-heading');
  await toConsole(page);
  await waitRunEnd();
  await closeConn(page);

  await connectionsOf(page);
  const names = await byId('connections').locator('.conn-name').allTextContents();
  const at = names.indexOf(CONN_2);
  await onRow(page, CONN_2, 'delete');
  await visible(byId('confirm'));
  await byId('confirm').getByTestId('confirm-yes').click();
  await byId('confirm').waitFor({ state: 'detached' });
  await page.waitForTimeout(300);
  const focus = await page.evaluate(() => {
    const el = document.activeElement;
    return { testid: el?.getAttribute('data-testid') ?? el?.tagName ?? null, row: el?.closest('[data-testid="conn-row"]')?.querySelector('.conn-name')?.textContent ?? null };
  });
  const left = await byId('connections').locator('.conn-name').allTextContents();
  assert.equal(focus.testid, 'conn-row', `the focus is on a row of the list, not ${focus.testid}`);
  assert.equal(focus.row, left[Math.min(at, left.length - 1)], 'the row that took the deleted one’s place');
  await clean('focus after');
});

test('finding 11: the time of a stale list is in the chosen language’s format, not the browser’s', async () => {
  assert.ok(fixture);
  const browsers = await page.evaluate(() => new Date(2026, 0, 1, 14, 5, 3).toLocaleTimeString());
  assert.match(browsers, /PM/, `the browser’s own format is the US one, so the check below can tell them apart: ${browsers}`);
  await openConn(page, 'PG lab');
  await toActivity(page);
  await visible(current(page).locator('[data-testid="activity-empty"], [data-testid="activity"]'));
  await page.route('**/activity', (route) =>
    route.request().method() === 'GET'
      ? route.fulfill({ status: 503, contentType: 'application/json', body: JSON.stringify({ error: { code: 'internal_error', message: '' } }) })
      : route.continue(),
  );
  const stale = await textMatches(byId('activity-failed'), /The list shown is from/, 10_000);
  assert.match(stale, /from \d{2}:\d{2}:\d{2}\./, 'British English: a 24-hour time');
  assert.doesNotMatch(stale, /AM|PM/, 'not the browser’s US format');
  await prefs(page, { lang: 'tr' });
  const tr = await textMatches(byId('activity-failed'), /Gösterilen liste saat/, 10_000);
  assert.match(tr, /saat \d{2}:\d{2}:\d{2} itibarıyla/);
  await prefs(page, { lang: 'en' });
  await page.unroute('**/activity');
  await shot(page, 'stale-list-time');
  await clean('stale time', [/status of 50\d/, /Failed to load resource/]);
});

test('finding 9: an open window gives way to the cover; Language, Colours and Sign out work under it', async () => {
  await pgConsole();
  await runSql('DROP TABLE public.scratch');
  await visible(byId('sql-confirm'));
  await page.route('**/api/v1/state', (route) => route.abort());
  await visible(byId('not-answering'), 30_000);
  assert.equal(await page.locator('dialog[open]').count(), 0, 'no window is left open behind the cover');
  await prefs(page, { lang: 'tr' });
  await textMatches(byId('not-answering'), /Program yanıt vermiyor/);
  await prefs(page, { lang: 'en' });
  await prefs(page, { look: 'dark' });
  assert.equal(await page.evaluate(() => document.documentElement.getAttribute('data-look')), 'dark');
  await prefs(page, { look: 'light' });
  await shot(page, 'cover-without-window');
  await byId('sign-out').click();
  await visible(page.locator('#pw'), 10_000);
  await page.unroute('**/api/v1/state');
  await page.locator('#pw').fill(ADMIN_PASSWORD);
  await page.locator('form button[type="submit"]').click();
  await visible(byId('start'));
  await clean('cover with a window', [/ERR_FAILED|Failed to load resource/, /status of 4\d\d/]);
});

for (const engine of ['PostgreSQL', 'MariaDB'] as const) {
  test(`the confirmation window, ${engine}: statements that change the session come first in a group of their own, never labelled as removing data`, async () => {
    assert.ok(fixture);
    const pg = engine === 'PostgreSQL';
    await openConn(page, pg ? 'PG lab' : 'Lab MariaDB');
    if (!pg) await openTreePath(page, [fixture.name]);
    await toConsole(page);
    // A session statement before the asking one, one after it, and a read.
    const script = pg
      ? 'SET search_path TO public;\nDROP TABLE public.cdm_never_made;\nSET search_path TO public;\nSELECT 1'
      : `USE \`${fixture.name}\`;\nDROP TABLE cdm_never_made;\nUSE \`${fixture.name}\`;\nSELECT 1`;
    await runSql(script);
    await visible(byId('sql-confirm'));
    const before = byId('confirm-before-statement');
    assert.equal(await before.count(), 1, 'the session statement before the asking one is listed, the one after it is not');
    assert.equal(await before.getAttribute('data-effect'), 'session');
    await textMatches(before.locator('[data-testid="confirm-index"]'), /^Statement 1 of 4$/);
    await textMatches(before.locator('.effect'), /^session setting$/);
    assert.doesNotMatch(await before.innerText(), /removes data/, 'a session statement is never labelled as removing data');
    await textMatches(byId('confirm-before-lead'), /change the session\. They may change where, or as which user, the statements below run/);
    const asked = byId('confirm-statement');
    assert.equal(await asked.count(), 1);
    await textMatches(asked.locator('[data-testid="confirm-index"]'), /^Statement 2 of 4$/);
    await textMatches(asked.locator('.effect'), /^removes data$/);
    // The group stands before the statements that ask.
    const order = await byId('sql-confirm').evaluate((d) => {
      const b = d.querySelector('[data-testid="confirm-before"]');
      const a = d.querySelector('[data-testid="confirm-statements"]');
      return b && a ? b.compareDocumentPosition(a) & Node.DOCUMENT_POSITION_FOLLOWING : 0;
    });
    assert.ok(order, 'the session group comes first');
    // Asked before the script runs: where the session is now, not where its SET or USE would move it.
    await textMatches(byId('confirm-runs-in'), /^Runs in: /);
    await shot(page, `confirm-session-group-${engine}`);
    await prefs(page, { lang: 'tr' });
    await textMatches(byId('confirm-before-lead'), /Bu komutlar önce çalışır ve oturumu değiştirir/);
    await textMatches(before.locator('.effect'), /^oturum ayarı$/);
    await textMatches(byId('confirm-runs-in'), /^Çalışacağı yer: /);
    await prefs(page, { lang: 'en' });
    await page.keyboard.press('Escape');
    await byId('sql-confirm').waitFor({ state: 'detached' });
    await closeConn(page);
    await clean(`session group, ${engine}`, [/status of 409/]);
  });
}

/** Each place that may be cut by the end of the connection or the sign-in, and how the page reaches it. */
interface Cut {
  place: string;
  /** The route the answer is put on. */
  route: string;
  method: 'GET' | 'POST';
  /** Before the route: what brings the page to just before the request. */
  ready: () => Promise<void>;
  /** What sends the request. */
  act: () => Promise<void>;
}

// The statement the Stop window is opened on. It must still run when yes is
// pressed: the page reads the list once more and sends the stop only for a
// statement still in it (src/lib/activity.ts, stopStatement), so a statement
// that ended first is never stopped and the cut is never answered. A sleep of
// four seconds lost that race when the lab answered slowly (its clock also
// steps forward, which ends a sleep early). This one outlives every wait
// before yes. Once the cut is checked, the page lets go of the console the
// cut left behind (Dismiss closes it; after the end of the sign-in, or after
// a failed test, the window that ran it is gone), and the program ends its
// statement: each test checks after its places that none still runs
// (noSleeperLeft). The console's own time limit (60 s, CONSOLE_SECONDS in
// src/lib/limits.ts) would end it in any case.
const SLEEPER = 'SELECT pg_sleep(30)';

/** The sleeper as the engine lists it, run by the fixture's user. */
const sleeperWhere = (f: Fixture) => `usename = '${f.name}' AND state = 'active' AND query = '${SLEEPER}' AND pid <> pg_backend_pid()`;

/** How many sleepers the engine runs now, as the lab answers. */
function sleepersNow(): string {
  assert.ok(fixture);
  return labValue('postgresql', fixture, `SELECT count(*) FROM pg_stat_activity WHERE ${sleeperWhere(fixture)};`);
}

/** Waits until the engine runs no sleeper any more. */
async function noSleeperLeft() {
  assert.ok(fixture);
  await labUntil('postgresql', fixture, `SELECT count(*) FROM pg_stat_activity WHERE ${sleeperWhere(fixture)};`, /^0$/, 10_000);
}

const cuts = (): Cut[] => {
  assert.ok(fixture);
  const name = fixture.name;
  const toWorkspace = async () => {
    await openConn(page, 'PG lab');
  };
  const toTable = async () => {
    await openConn(page, 'PG lab');
    await openTreePath(page, [name, 'public']);
    await visible(relationItem('items'));
  };
  return [
    { place: 'open', route: '**/open', method: 'POST', ready: () => closeAll(page), act: () => onRow(page, 'PG lab', 'open') },
    { place: 'list', route: '**/list', method: 'POST', ready: toWorkspace, act: async () => (await visible(page.locator(`[data-testid="tree-container"][data-name=${css(name)}]`))).getByTestId('tree-twisty').click() },
    { place: 'describe', route: '**/describe', method: 'POST', ready: toTable, act: () => relationItem('items').dblclick() },
    { place: 'read', route: '**/read', method: 'POST', ready: toTable, act: () => relationItem('items').dblclick() },
    { place: 'count', route: '**/count', method: 'POST', ready: toTable, act: () => relationItem('items').dblclick() },
    { place: 'activity', route: '**/activity', method: 'GET', ready: toWorkspace, act: () => page.getByTestId('open-activity').click() },
    {
      place: 'activity/stop',
      route: '**/activity/stop',
      method: 'POST',
      ready: async () => {
        await openConn(page, 'PG lab');
        await toConsole(page);
        await runSql(SLEEPER);
        await visible(byId('sql-running'));
        await toActivity(page);
        const r = await visible(page.getByTestId('activity-row').filter({ hasText: SLEEPER }), 10_000);
        assert.equal(sleepersNow(), '1', 'the engine runs the statement');
        await r.getByTestId('activity-stop').click();
        await visible(byId('activity-confirm'));
      },
      act: () => byId('activity-confirm').getByTestId('confirm-yes').click(),
    },
    {
      place: 'a new console',
      route: '**/consoles',
      method: 'POST',
      ready: async () => {
        await openConn(page, 'PG lab');
        await toConsole(page);
      },
      act: () => runSql('SELECT 1'),
    },
  ];
};

const NOT_OPEN = { status: 409, contentType: 'application/json', body: JSON.stringify({ error: { code: 'not_open', message: '' } }) };
const SIGN_IN_ENDED = { status: 401, contentType: 'application/json', body: JSON.stringify({ error: { code: 'sign_in_required', message: '' } }) };

test('a call cut because its connection was closed or edited (not_open) says the connection was closed, opens nothing by itself, and shows no raw error, in every place', async () => {
  for (const cut of cuts()) {
    await cut.ready();
    const sent = watchRequests(page);
    let answered = 0;
    await page.route(cut.route, (route) => {
      if (route.request().method() !== cut.method) return route.continue();
      answered++;
      return route.fulfill(NOT_OPEN);
    });
    await cut.act();
    await visible(byId('ws-closed'), 15_000);
    await page.waitForTimeout(500);
    assert.ok(answered >= 1, `${cut.place}: the page sent the request and it was answered with the cut`);
    assert.equal(await page.getByText('The connection is not open.').count(), 0, `${cut.place}: no raw error`);
    assert.equal(await byId('ws-open-failed').count(), 0, `${cut.place}: not shown as a failed open`);
    const opens = sent.seen.filter((r) => r.method === 'POST' && /\/open$/.test(r.path));
    assert.ok(opens.length <= (cut.place === 'open' ? 1 : 0), `${cut.place}: nothing opened by itself`);
    sent.stop();
    await page.unroute(cut.route);
    if (cut.place === 'open') await shot(page, 'open-cut-not-open');
    await dismissCut(page);
    await clean(`not_open, ${cut.place}`, [/status of 409/]);
  }
  await noSleeperLeft();
  // An open whose connection was deleted meanwhile (404) says it was deleted, not a raw error.
  let asked = false;
  await page.route('**/open', (route) => {
    asked = true;
    return route.fulfill({ status: 404, contentType: 'application/json', body: JSON.stringify({ error: { code: 'not_found', message: '' } }) });
  });
  // The page reads the one connection again (GET /connections/{id}), which
  // answers a deleted one with 404 not_found, as the program does.
  await page.route('**/api/v1/connections/*', async (route) => {
    if (route.request().method() !== 'GET' || !asked) return route.continue();
    return route.fulfill({ status: 404, contentType: 'application/json', body: JSON.stringify({ error: { code: 'not_found', message: 'there is no such connection', position: -1 } }) });
  });
  await onRow(page, 'PG lab', 'open');
  await visible(byId('ws-gone'), 15_000);
  assert.equal(await byId('ws-open-failed').count(), 0, 'a deleted connection is said as deleted');
  await page.unroute('**/open');
  await page.unroute('**/api/v1/connections/*');
  await dismissCut(page);
  await clean('open of a deleted connection', [/status of 404/]);
});

test('a call cut because the sign-in ended (401) ends the page at once, in every place and in a connection test', async () => {
  const again = async (where: string) => {
    await visible(page.locator('#pw'), 15_000);
    await page.locator('#pw').fill(ADMIN_PASSWORD);
    await page.locator('form button[type="submit"]').click();
    await visible(byId('start'));
    await clean(`401, ${where}`, [/status of 401/]);
  };
  for (const cut of cuts()) {
    await cut.ready();
    let answered = 0;
    await page.route(cut.route, (route) => {
      if (route.request().method() !== cut.method) return route.continue();
      answered++;
      return route.fulfill(SIGN_IN_ENDED);
    });
    await cut.act();
    await again(cut.place);
    assert.ok(answered >= 1, `${cut.place}: the page sent the request and it was answered with the end of the sign-in`);
    await page.unroute(cut.route);
  }
  await noSleeperLeft();
  // A connection test under way at sign-out.
  assert.ok(fixture);
  await byId('tree-add').click();
  await visible(byId('conn-form'));
  await byId('driver-postgresql').check();
  await page.locator('#f-host').fill('127.0.0.1');
  await page.locator('#f-port').fill(PG_PORT);
  await page.locator('#f-user').fill(fixture.name);
  await page.locator('#f-database').fill(fixture.name);
  // The password is required: without it the form sends no test at all.
  await page.locator('#f-password').fill(fixture.password);
  await page.route('**/api/v1/connections/test', (route) => route.fulfill(SIGN_IN_ENDED));
  await byId('conn-test').click();
  await again('a connection test');
  await page.unroute('**/api/v1/connections/test');
});

/** The first row of the last result, as the grid shows its cells. */
async function firstRow(): Promise<string[]> {
  return byId('sql-results').locator('tbody tr').first().locator('td.cell').allTextContents();
}

/** The console's id and the page key, to send a run to the same console while its window is open. */
function consoleOf(p: Page) {
  let path = '';
  const seen = (r: Request) => {
    if (r.method() === 'POST' && /\/consoles\/[^/]+\/run$/.test(new URL(r.url()).pathname)) path = new URL(r.url()).pathname;
  };
  p.on('request', seen);
  return {
    /** Runs a script in the same console, as another statement of the person would. */
    run: async (script: string) => {
      assert.ok(path, 'the console is known');
      const status = await p.evaluate(
        async ({ at, sql }) => {
          const key = sessionStorage.getItem('cdm.key') ?? '';
          const res = await fetch(at, { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-CDM-Request': '1', 'X-CDM-Key': key }, body: JSON.stringify({ script: sql }) });
          return res.status;
        },
        { at: path, sql: script },
      );
      assert.equal(status, 200, `ran ${script}`);
    },
    stop: () => p.off('request', seen),
  };
}

async function cancelWindow() {
  await page.keyboard.press('Escape');
  await byId('sql-confirm').waitFor({ state: 'detached' });
}

test('the window’s place, PostgreSQL, from the program itself: after SET search_path it names where the statement runs, as whom and the search order, says the session moved, and the console answers the same', async () => {
  assert.ok(fixture);
  const name = fixture.name;
  const other = 'Özel Şema';
  await openConn(page, 'PG lab');
  await openTreePath(page, [name, 'public']);
  await toConsole(page);
  await textMatches(byId('sql-scope'), new RegExp(`^Opened in: ${name} › public$`));
  const same = consoleOf(page);
  await runSql(`SET search_path TO "${other}", public`);
  await waitRunEnd();
  await runSql('DROP TABLE cdm_never_made');
  await visible(byId('sql-confirm'));
  const where = await byId('confirm-where').innerText();
  await textMatches(byId('confirm-runs-in'), new RegExp(`^Runs in: ${name} › ${other}$`));
  await textMatches(byId('confirm-moved'), new RegExp(`a statement run in it earlier moved it\\. It was opened in: ${name} › public$`));
  assert.equal(await byId('confirm-opened-in').count(), 0, 'the opened place is said only as where it was opened');
  await described(byId('sql-confirm'), [/Runs in:/, /As user:/, /moved it/]);
  await shot(page, 'confirm-place-moved');
  await prefs(page, { lang: 'tr' });
  await textMatches(byId('confirm-runs-in'), new RegExp(`^Çalışacağı yer: ${name} › ${other}$`));
  await textMatches(byId('confirm-as'), new RegExp(`^Kullanıcı: ${name}$`));
  await textMatches(byId('confirm-moved'), /oturumda daha önce çalışan bir komut onu taşıdı/);
  await textMatches(byId('sql-scope'), new RegExp(`^Açıldığı yer: ${name} › public$`));
  await prefs(page, { lang: 'en' });
  await cancelWindow();
  // The same console: where it is, as whom, and its search order, as the window named them.
  await runSql("SELECT current_database(), current_schema(), current_user, array_to_string(current_schemas(true), ', ')");
  await waitRunEnd();
  const [db, schema, user, search] = await firstRow();
  assert.equal(/^Runs in: (.+)$/m.exec(where)?.[1], `${db} › ${schema}`);
  assert.equal(/^As user: (.+)$/m.exec(where)?.[1], user);
  assert.equal(/^Names without a schema are looked up in this order: (.+)$/m.exec(where)?.[1], search, 'the search order as the server gives it, pg_catalog where it stands');

  // Asked again: the session moves between the question and the confirmation (a run in the same console).
  await runSql('DROP TABLE cdm_never_made');
  await visible(byId('sql-confirm'));
  await textMatches(byId('confirm-runs-in'), new RegExp(`^Runs in: ${name} › ${other}$`));
  await same.run('SET search_path TO public');
  const sent = watchRequests(page);
  await byId('sql-confirm').getByTestId('confirm-yes').click();
  await textMatches(byId('confirm-again'), /^Where these statements would run changed after you were asked, so nothing ran\./, 15_000);
  await textMatches(byId('confirm-runs-in'), new RegExp(`^Runs in: ${name} › public$`));
  await described(byId('sql-confirm'), [/changed after you were asked/]);
  await page.waitForTimeout(1_000);
  assert.equal(sent.seen.filter((r) => r.method === 'POST' && /\/run$/.test(r.path)).length, 1, 'one confirmed call, and no other by itself');
  sent.stop();
  same.stop();
  await shot(page, 'confirm-asked-again');
  await cancelWindow();

  // Not known now, for real: a transaction that failed cannot be asked where it is.
  await runSql('BEGIN');
  await waitRunEnd();
  await runSql('SELECT 1/0');
  await waitRunEnd();
  await runSql('DROP TABLE cdm_never_made');
  await visible(byId('sql-confirm'));
  await textMatches(byId('confirm-place-unknown'), /^Where these statements would run is not known now\. The database cannot be asked in the session's present state/);
  await textMatches(byId('confirm-opened-in'), new RegExp(`^The SQL tab's session was opened in: ${name} › public$`));
  assert.equal(await byId('confirm-runs-in').count(), 0, 'the opened place is never shown as where the statements run');
  await shot(page, 'confirm-place-not-known');
  await cancelWindow();
  await runSql('ROLLBACK');
  await waitRunEnd();
  await closeConn(page);
  await clean('the window’s place, PostgreSQL', [/status of 409/]);
});

test('the window’s place, MariaDB, from the program itself: after USE it names the database and the user the console answers; with no default database it says so in words', async () => {
  assert.ok(fixture);
  const name = fixture.name;
  await openConn(page, 'Lab MariaDB');
  await openTreePath(page, [name]);
  await toConsole(page);
  await runSql('USE information_schema');
  await waitRunEnd();
  await runSql('DROP TABLE cdm_never_made');
  await visible(byId('sql-confirm'));
  const where = await byId('confirm-where').innerText();
  await textMatches(byId('confirm-runs-in'), /^Runs in: information_schema$/);
  await textMatches(byId('confirm-moved'), new RegExp(`It was opened in: ${name}$`));
  assert.equal(await byId('confirm-search').count(), 0, 'no search order where the engine has none');
  await shot(page, 'confirm-place-mariadb-use');
  await cancelWindow();
  await runSql('SELECT DATABASE(), CURRENT_USER()');
  await waitRunEnd();
  const [db, user] = await firstRow();
  assert.equal(/^Runs in: (.+)$/m.exec(where)?.[1], db);
  assert.equal(/^As user: (.+)$/m.exec(where)?.[1], user);
  await closeConn(page);

  // Opened at the top: no default database, said in words; the console agrees.
  await openConn(page, 'Lab MariaDB');
  await toConsole(page);
  await runSql('DROP TABLE cdm_never_made');
  await visible(byId('sql-confirm'));
  await textMatches(byId('confirm-runs-in'), /^Runs in: no default database$/);
  await cancelWindow();
  await runSql('SELECT DATABASE()');
  await waitRunEnd();
  assert.equal(await byId('sql-results').locator('tbody tr').first().locator('[data-cell="null"]').count(), 1, 'DATABASE() is NULL');
  await closeConn(page);
  await clean('the window’s place, MariaDB', [/status of 409/]);
});

test('the window’s place when the server did not answer the question (an answer the lab cannot be made to give, so it is reshaped): not known, why, and the opened place only as that', async () => {
  assert.ok(fixture);
  const name = fixture.name;
  await openConn(page, 'PG lab');
  await openTreePath(page, [name, 'public']);
  await toConsole(page);
  await page.route('**/run', async (route) => {
    const res = await route.fetch();
    if (res.status() !== 409) return route.fulfill({ response: res });
    const body = (await res.json()) as { target?: Record<string, unknown> };
    if (body.target) {
      delete body.target.place;
      body.target.place_unknown = 'error';
    }
    await route.fulfill({ response: res, json: body });
  });
  await runSql('DROP TABLE cdm_never_made');
  await visible(byId('sql-confirm'));
  await textMatches(byId('confirm-place-unknown'), /^Where these statements would run is not known now\. The database did not answer when the program asked it\.$/);
  await textMatches(byId('confirm-opened-in'), new RegExp(`^The SQL tab's session was opened in: ${name} › public$`));
  assert.equal(await byId('confirm-runs-in').count(), 0);
  await shot(page, 'confirm-place-unknown-error');
  await cancelWindow();
  await page.unroute('**/run');
  await closeConn(page);
  await clean('the window’s place, not answered', [/status of 409/]);
});
