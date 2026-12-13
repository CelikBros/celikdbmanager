// The independent review's findings, checked in an installed browser against
// the real program and the lab's real PostgreSQL: characters that draw
// nothing or reorder their neighbours are shown as marks everywhere; the
// confirmation window sends the script it shows; Stop in the activity list
// follows the list; answers that arrive late are dropped; an edit made from
// an older version is refused and offered again; the page ends a sign-in by
// its own clock when the program no longer answers. Run with `npm run e2e`.

import assert from 'node:assert/strict';
import { after, afterEach, before, test } from 'node:test';

import type { Locator, Page } from 'playwright-core';

import {
  css,
  cspViolations,
  current,
  dropFixture,
  HIDDEN,
  inBackground,
  labUntil,
  labValue,
  leftovers,
  makeFixture,
  makeHiddenTables,
  openBrowser,
  openConnectionsDoc,
  openRelationDoc,
  expandPath,
  pgAs,
  PG_PORT,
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

const ADMIN_PASSWORD = `review-${Math.random().toString(36).slice(2)}-admin-password`;
/** The connection's name holds a right-to-left override too. */
const CONN = 'Lab ‮PG gnitset';
const CONN_RENAMED = 'Lab renamed elsewhere';

let program: Program;
let fixture: Fixture | null = null;
let g: Guarded;
let page: Page;

before(async () => {
  program = await startProgram('review');
  fixture = makeFixture();
  makeHiddenTables(fixture);
  g = await openBrowser(program);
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

// A failed test leaves a new window of the same sign-in at the start, so the
// next test's setup begins from a known place (harness.ts, renewPage).
afterEach(async (t) => {
  if (!t.passed) page = await renewPage(g);
});

/** A part of the page by its test id, outside the documents that are not shown. */
const byId = (id: string) => shownId(page, id);

/** Problems the browser reported, apart from those a step caused on purpose. */
async function clean(label: string, expected: RegExp[] = []) {
  const csp = await cspViolations(page);
  const left = g.problems.filter((p) => !expected.some((re) => re.test(p)));
  g.problems.length = 0;
  assert.deepEqual([...left, ...csp.map((c) => `CSP violation: ${c}`)], [], `after ${label}`);
}

// Written here, not imported from the screens' code: the check must not share
// a mistake with what it checks.
const CONTROL = /[\p{Cc}\p{Cf}\p{Cs}\p{Zl}\p{Zp}\p{Default_Ignorable_Code_Point}]/u;

/**
 * Every place on the page where a character that draws nothing or reorders
 * its neighbours is still applied rather than shown as a mark: text nodes
 * (option texts included) and the attributes the browser shows or reads
 * aloud. Text the person types (textarea, input) is theirs and not checked.
 */
async function unmarked(): Promise<string[]> {
  return page.evaluate((src) => {
    const re = new RegExp(src, 'u');
    const plain = (s: string) => s.replace(/\r\n|[\t\n]/g, '');
    const bad: string[] = [];
    const w = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
    for (let n = w.nextNode(); n; n = w.nextNode()) {
      const p = n.parentElement;
      if (p?.closest('textarea, input, script, style')) continue;
      if (re.test(plain(n.nodeValue ?? ''))) bad.push(`text in <${p?.tagName.toLowerCase()} class="${p?.className}">: ${JSON.stringify(n.nodeValue)}`);
    }
    for (const el of document.body.querySelectorAll('*')) {
      for (const a of ['title', 'aria-label', 'alt', 'placeholder', 'aria-description']) {
        const v = el.getAttribute(a);
        if (v && re.test(plain(v))) bad.push(`${a} of <${el.tagName.toLowerCase()}>: ${JSON.stringify(v)}`);
      }
    }
    if (re.test(document.title)) bad.push(`document title: ${JSON.stringify(document.title)}`);
    return bad;
  }, CONTROL.source);
}

async function noUnmarked(where: string) {
  assert.deepEqual(await unmarked(), [], `an unmarked control character on the page: ${where}`);
}

/**
 * Whether the characters of an element are drawn in reading order: each one
 * stands right of the one before it on its line, and no line goes up. A
 * right-to-left override applied anywhere in a Latin text breaks this.
 */
async function drawnInOrder(l: Locator): Promise<string | null> {
  return l.evaluate((el) => {
    const pts: Array<{ ch: string; x: number; y: number; h: number }> = [];
    const w = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
    for (let n = w.nextNode(); n; n = w.nextNode()) {
      const t = n.nodeValue ?? '';
      for (let i = 0; i < t.length; i++) {
        const r = document.createRange();
        r.setStart(n, i);
        r.setEnd(n, i + 1);
        const b = r.getClientRects()[0];
        if (!b || b.width === 0) continue;
        pts.push({ ch: t[i]!, x: b.left, y: b.top, h: b.height });
      }
    }
    if (pts.length < 20) return `only ${pts.length} characters drawn`;
    for (let i = 1; i < pts.length; i++) {
      const a = pts[i - 1]!;
      const b = pts[i]!;
      const sameLine = Math.abs(a.y - b.y) < Math.max(a.h, b.h) / 2;
      if (sameLine && b.x < a.x - 0.5) return `${JSON.stringify(b.ch)} (character ${i}) is drawn left of ${JSON.stringify(a.ch)}`;
      if (!sameLine && b.y < a.y) return `character ${i} is drawn on a line above the one before`;
    }
    return null;
  });
}

async function signIn(password: string) {
  await page.locator('#pw').fill(password);
  await page.locator('form button[type="submit"]').click();
}

const openTreePath = (path: string[]) => expandPath(page, path);
const openRelation = (name: string) => openRelationDoc(page, name);

/** Opens the saved connection from the Connections document: its row, then Open. */
async function openConnection() {
  if ((await byId('connections').count()) === 0) await openConnectionsDoc(page);
  await byId('conn-row').first().click();
  await byId('conn-open').click();
  await visible(byId('server'), 40_000);
}

/** Closes the open connection from its row in the tree; its documents close with it. */
async function closeConnection() {
  await page.getByTestId('ws-close').first().click();
  await page.getByTestId('server').waitFor({ state: 'detached' });
}

/** Opens the condition form above the grid, unless it is open already. */
async function filterForm() {
  if ((await byId('filter').count()) === 0) await byId('filter-toggle').click();
  await visible(byId('filter-column'));
}

async function waitRunEnd() {
  await page.locator('[data-testid="sql-running"]').waitFor({ state: 'detached', timeout: 60_000 });
}

const activeTestId = () => page.evaluate(() => document.activeElement?.getAttribute('data-testid') ?? document.activeElement?.tagName ?? null);
const gridRows = () => current(page).locator('[data-testid="grid"] tbody tr');

// --- where each test starts ---------------------------------------------------
// Each test after the setup brings the page to what it needs by itself. When
// the test before it passed and left that, these do nothing; when it failed,
// the page is a new window of the same sign-in with nothing open (harness.ts,
// renewPage), and these open what is needed.

/** Signs in again when the page asks for it: a failed test may have ended the sign-in. */
async function ensureSignedIn() {
  await visible(page.locator('[data-testid="open-connections"], [data-testid="signin"]'));
  if ((await byId('signin').count()) === 0) return;
  await signIn(ADMIN_PASSWORD);
  await visible(byId('start'));
}

/**
 * Puts back English, the light look and the dense layout when a failed test
 * left another choice: the browser keeps the choices for every window, so a
 * new window does not undo them.
 */
async function ensureDefaults() {
  const now = await page.evaluate(() => {
    const h = document.documentElement;
    return { lang: h.getAttribute('lang'), look: h.getAttribute('data-look'), density: h.getAttribute('data-density') };
  });
  const want: { lang?: 'en'; look?: 'device'; density?: 'dense' } = {};
  if (now.lang !== 'en') want.lang = 'en';
  if (now.look !== 'light') want.look = 'device';
  if (now.density !== 'dense') want.density = 'dense';
  if (Object.keys(want).length > 0) await prefs(page, want);
}

/** What every test after the setup starts from: signed in, in English, the light look and the dense layout. */
async function arrive() {
  await ensureSignedIn();
  await ensureDefaults();
}

/** Opens the saved connection unless this page shows it open already (its row in the tree has Close). */
async function ensureOpen() {
  if ((await page.getByTestId('ws-close').count()) > 0) return;
  await openConnection();
}

/**
 * Expands the tree's containers along a path where they are not expanded yet.
 * Unlike openTreePath it clicks nothing that is open already, so a page left
 * as needed is not touched; a twisty it clicks picks its container.
 */
async function ensurePath(path: string[]) {
  for (const name of path) {
    const node = page.locator(`[data-testid="tree-container"][data-name=${css(name)}]`).first();
    await node.waitFor({ state: 'visible' });
    if ((await node.getAttribute('aria-expanded')) !== 'true') await node.getByTestId('tree-twisty').click();
  }
}

/** Shows the SQL tab unless it is the document shown now. */
async function ensureConsole() {
  if ((await current(page).locator('[data-testid="sql-area"]').count()) === 0) await toConsole(page);
}

test('setup, and a connection whose name holds a right-to-left override', async () => {
  assert.ok(fixture);
  await page.goto('/');
  await visible(byId('setup'));
  await typeSetupCodeIfAsked(page, program);
  await page.locator('#pw').fill(ADMIN_PASSWORD);
  await page.locator('#pw2').fill(ADMIN_PASSWORD);
  assert.equal(await page.locator('#pw').getAttribute('autocomplete'), 'new-password', 'setup asks for a new password');
  await page.locator('form button[type="submit"]').click();
  await visible(byId('start'));

  await byId('tree-add').click();
  await visible(byId('conn-form'));
  await byId('driver-postgresql').check();
  await page.locator('#conn-name').fill(CONN);
  await page.locator('#f-host').fill('127.0.0.1');
  await page.locator('#f-port').fill(PG_PORT);
  await page.locator('#f-tls').selectOption('encrypt');
  await page.locator('#f-user').fill(fixture.name);
  await page.locator('#f-database').fill(fixture.name);
  await page.locator('#f-password').fill(fixture.password);
  assert.equal(await page.locator('#f-password').getAttribute('autocomplete'), 'new-password', 'a database password is never filled from the browser’s store');
  await byId('conn-save').click();
  await visible(byId('conn-note'));
  const inTree = page.getByTestId('tree-conn').first();
  assert.equal(await inTree.locator('[data-mark="U+202E"]').count() >= 1, true, 'the name in the tree shows its override as a mark');
  await openConnectionsDoc(page);
  const row = byId('conn-row').first();
  assert.equal(await row.locator('[data-mark="U+202E"]').count() >= 1, true, 'the name shows its override as a mark');
  await noUnmarked('the connection list');
  await clean('setup');
});

test('the tree and the grid: hidden characters in names and values are marks; a long name is whole in the title and the heading', async () => {
  assert.ok(fixture);
  // The saved connection is the setup's.
  await arrive();
  await openConnection();
  await noUnmarked('the workspace title');
  await openTreePath([fixture.name, 'public']);
  const reversed = await visible(page.locator(`[data-testid="tree-relation"][data-name=${css(HIDDEN.reversed)}]`));
  assert.equal(await reversed.locator('.name [data-mark="U+202E"]').count(), 1);
  assert.equal(await reversed.locator('.name').textContent(), 'reports U+202Eweiv');
  assert.equal(await reversed.locator('.lb').getAttribute('title'), 'reports ⟦U+202E⟧weiv', 'the title names the mark in plain text');
  const hiddenTable = page.locator(`[data-testid="tree-relation"][data-name=${css(HIDDEN.table)}]`);
  assert.equal(await hiddenTable.locator('.name').textContent(), 'usU+200Bers', 'a zero-width space between two letters is shown');

  // A long name: whole in the tree (it wraps, never cut), in its title and in the heading.
  const long = await visible(page.locator(`[data-testid="tree-relation"][data-name=${css(HIDDEN.long)}]`));
  assert.equal(await long.locator('.lb').getAttribute('title'), HIDDEN.long);
  assert.equal(await long.locator('.name').textContent(), HIDDEN.long);
  const inList = await long.locator('.name').evaluate((el) => el.scrollWidth <= el.clientWidth + 1);
  assert.ok(inList, 'the long name is whole in the tree: it wraps, it is not cut');
  await long.dblclick();
  await visible(byId('grid-title'));
  assert.equal(await byId('grid-title').locator('.name').textContent(), HIDDEN.long);
  const whole = await byId('grid-title').locator('.name').evaluate((el) => el.scrollWidth <= el.clientWidth + 1);
  assert.ok(whole, 'the heading shows the long name whole');

  // The table with a zero-width space in its name and its column.
  await openRelation(HIDDEN.table);
  await textMatches(byId('page-range'), /Rows 1–3/);
  assert.equal(await byId('grid-title').locator('[data-mark="U+200B"]').count(), 1);
  const header = current(page).locator('[data-testid="grid"] thead th .name').first();
  assert.equal(await header.textContent(), 'iU+200Bd');
  await filterForm();
  const options = await byId('filter-column').locator('option').allTextContents();
  assert.deepEqual(options, ['i⟦U+200B⟧d', 'note'], 'the filter’s column list names the mark in plain text');

  // A value with line breaks stays on one line, its breaks shown as marks.
  const heights = await gridRows().evaluateAll((rows) => rows.map((r) => Math.round(r.getBoundingClientRect().height)));
  assert.equal(new Set(heights).size, 1, `every row is one line high: ${heights.join(', ')}`);
  const multi = current(page).locator('[data-testid="grid"] [data-pos="1,1"]');
  assert.equal(await multi.locator('[data-mark="break"]').count(), 4);
  assert.equal(await multi.locator('[data-mark="U+202E"]').count(), 1);
  await noUnmarked('the tree and the grid');
  await shot(page, '03-tree-and-grid-marked');

  // The keyboard: one Tab stop for the grid, arrows inside, Enter for the whole value.
  await current(page).locator('[data-testid="grid"] [data-pos="0,0"]').focus();
  await page.keyboard.press('ArrowRight');
  await page.keyboard.press('ArrowDown');
  assert.equal(await page.evaluate(() => document.activeElement?.getAttribute('data-pos')), '1,1');
  await page.keyboard.press('Enter');
  await visible(byId('cell-detail'));
  const value = (await byId('cell-detail-value').textContent()) ?? '';
  assert.equal(value, HIDDEN.lines.replace('‮', 'U+202E'), 'the whole value, its line breaks kept and its override a mark');
  await noUnmarked('the cell detail');
  await shot(page, '04-cell-with-line-breaks');
  await page.keyboard.press('Escape');
  await byId('cell-detail').waitFor({ state: 'detached' });

  // The pager is the first thing after the document's tabs: two Tab presses
  // from the Data tab (Previous, then Next).
  await byId('tab-data').focus();
  let presses = 0;
  while (presses < 6 && (await activeTestId()) !== 'page-next') {
    await page.keyboard.press('Tab');
    presses++;
  }
  assert.equal(await activeTestId(), 'page-next');
  assert.ok(presses <= 2, `the pager is ${presses} presses after the Data tab`);
  await clean('tree and grid');
});

test('the grid drops an answer that comes after a later question, and a failed read shows no rows', async () => {
  assert.ok(fixture);
  await arrive();
  await ensureOpen();
  await ensurePath([fixture.name, 'public']);
  await openRelation('items');
  await textMatches(byId('page-range'), /Rows 1–100/);

  // While the read for a new filter is on its way, the rows of the earlier
  // question are not shown under the new filter's label.
  await page.route('**/read', async (route) => {
    await new Promise((r) => setTimeout(r, 2_000));
    await route.continue().catch(() => undefined);
  });
  await filterForm();
  await byId('filter-column').selectOption('id');
  await byId('filter-op').selectOption('eq');
  await byId('filter-value').fill('8');
  await byId('filter-apply').click();
  await visible(byId('filter-on'));
  await visible(byId('grid-loading'));
  assert.equal(await gridRows().count(), 0, 'no rows of the earlier question while the new one is read');
  await page.locator('[data-testid="grid-loading"]').waitFor({ state: 'detached' });
  assert.equal(await gridRows().count(), 1);
  await page.unroute('**/read');
  await byId('filter-clear').click();
  await textMatches(byId('page-range'), /Rows 1–100/);

  // The unsorted, unfiltered read is held back 3 s; the filtered one is not.
  await page.route('**/read', async (route) => {
    const body = route.request().postDataJSON() as { filter?: unknown };
    if (!body.filter) await new Promise((r) => setTimeout(r, 3_000));
    await route.continue().catch(() => undefined);
  });
  const slow = page.waitForResponse((r) => r.url().endsWith('/read') && !(r.request().postDataJSON() as { filter?: unknown }).filter);
  await current(page).locator('[data-testid="sort"][data-column="id"]').click();
  await byId('filter-column').selectOption('id');
  await byId('filter-op').selectOption('eq');
  await byId('filter-value').fill('7');
  await byId('filter-apply').click();
  await visible(byId('filter-on'));
  await slow;
  await page.waitForTimeout(500);
  assert.equal(await gridRows().count(), 1, 'only the filtered row is shown');
  assert.equal((await gridRows().first().locator('td.cell').first().textContent())?.trim(), '7');
  await textMatches(byId('page-range'), /Rows 1–1\b/);
  await page.unroute('**/read');

  // The count: the estimate for all rows, held back, comes after a filter was applied.
  await page.route('**/count', async (route) => {
    const body = route.request().postDataJSON() as { estimate?: boolean };
    if (body.estimate) await new Promise((r) => setTimeout(r, 3_000));
    await route.continue().catch(() => undefined);
  });
  const estimate = page.waitForResponse((r) => r.url().endsWith('/count') && (r.request().postDataJSON() as { estimate?: boolean }).estimate === true);
  await byId('filter-clear').click();
  await byId('filter-apply').click();
  await visible(byId('filter-on'));
  await estimate;
  await page.waitForTimeout(500);
  assert.equal(await byId('count-estimate').count(), 0, 'the estimate for all rows is not shown under the filter');
  await page.unroute('**/count');

  // A read that fails: its failure, and no rows under the new filter. (The
  // grid holds several conditions; the earlier one is taken away first.)
  await byId('filter-clear').click();
  await byId('filter-value').fill('not a number');
  await byId('filter-apply').click();
  await visible(byId('grid-failed'));
  await textMatches(byId('filter-on'), /not a number/);
  assert.equal(await gridRows().count(), 0, 'no earlier rows under the failed filter');
  await shot(page, '10-grid-failed-no-rows');
  await byId('filter-clear').click();
  await textMatches(byId('page-range'), /Rows 1–100/);
  await clean('grid races', [/status of 4\d\d/]);
});

test('the confirmation window: the reviewer’s script is shown in reading order with its marks, and Confirm sends that script', async () => {
  assert.ok(fixture);
  await arrive();
  await ensureOpen();
  await ensurePath([fixture.name, 'public']);
  await toConsole(page);
  await byId('sql-area').fill(HIDDEN.script);
  await visible(byId('sql-marked-notice'));
  await noUnmarked('the console with the script typed');
  await shot(page, '02-notice-under-the-text-area');

  await byId('sql-run').click();
  await visible(byId('sql-confirm'));
  await visible(byId('confirm-marked-notice'));
  const script = byId('confirm-script');
  assert.equal(await script.textContent(), 'DELETE FROM public.users /*U+202E 1 = di EREHW U+2066*/U+2069');
  assert.deepEqual(await script.locator('[data-mark]').evaluateAll((m) => m.map((x) => x.getAttribute('data-mark'))), ['U+202E', 'U+2066', 'U+2069']);
  assert.equal(await drawnInOrder(script), null, 'the script is drawn in reading order');
  assert.equal(await drawnInOrder(byId('confirm-statements')), null, 'the statements are drawn in reading order');
  await noUnmarked('the confirmation window');
  assert.notEqual(await activeTestId(), 'confirm-yes', 'the window starts on Cancel');
  await shot(page, '01-confirm-reviewer-script');

  // The text area changes while the window is open (by code: the window
  // keeps the person's own input away). Confirm still sends what was shown.
  await page.evaluate(() => {
    const ta = document.querySelector<HTMLTextAreaElement>('[data-testid="doc"]:not([hidden]) [data-testid="sql-area"]')!;
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(ta, 'SELECT 1');
    ta.dispatchEvent(new Event('input', { bubbles: true }));
  });
  assert.equal(await byId('sql-area').inputValue(), 'SELECT 1');
  const sent = page.waitForRequest((r) => r.url().endsWith('/run') && r.method() === 'POST' && (r.postDataJSON() as { confirmation?: string }).confirmation !== undefined);
  await page.getByTestId('sql-confirm').getByTestId('confirm-yes').click();
  const body = (await sent).postDataJSON() as { script: string; confirmation: string };
  assert.equal(body.script, HIDDEN.script, 'Confirm sends the script the window showed');
  await waitRunEnd();
  await textMatches(byId('result-done'), /Rows changed: 2/);
  assert.equal(await activeTestId(), 'sql-area', 'the focus is back in the text area');
  await noUnmarked('the results');

  // Cancel: the focus comes back too.
  await byId('sql-area').fill(HIDDEN.script);
  await byId('sql-run').click();
  await visible(byId('sql-confirm'));
  await page.keyboard.press('Escape');
  await byId('sql-confirm').waitFor({ state: 'detached' });
  assert.equal(await activeTestId(), 'sql-area');
  await clean('confirmation');
});

test('activity: the Stop window closes when its statement ends, and the next statement of the same session is not stopped', async () => {
  assert.ok(fixture);
  await arrive();
  await ensureOpen();
  await ensurePath([fixture.name, 'public']);
  await ensureConsole();
  // The first statement ends when the test lets it, never before its Stop
  // window is open and read: it waits for a lock that a session of the test's
  // own holds (a sleep of six seconds left too little to spare when the lab
  // answered slowly, and the lab's clock steps forward, which ends a sleep
  // early). ACCESS EXCLUSIVE conflicts with the ACCESS SHARE a SELECT takes,
  // and a lock taken by LOCK TABLE is held until the transaction ends
  // (PostgreSQL's "Explicit Locking", "Table-Level Locks").
  pgAs(fixture, 'CREATE TABLE public.stop_gate (id integer);');
  const gate = "FROM pg_locks WHERE relation = 'public.stop_gate'::regclass AND mode = 'AccessExclusiveLock' AND granted";
  const held = inBackground('postgresql', fixture, 'BEGIN;\nLOCK TABLE public.stop_gate IN ACCESS EXCLUSIVE MODE;\nSELECT pg_sleep(60);\nROLLBACK;');
  // The holder's sleep cancelled, its client stops at the error (ON_ERROR_STOP)
  // and its transaction ends, which gives the lock back. The holder signs in
  // as the lab's administrator, so the cancel is asked as that user.
  const openGate = () => labValue('postgresql', fixture!, `RESET ROLE;\nSELECT count(pg_cancel_backend(pid)) ${gate};`);
  try {
    await labUntil('postgresql', fixture, `SELECT count(*) ${gate};`, /^1$/);
    await byId('sql-area').fill('SELECT count(*) FROM public.stop_gate;\nSELECT pg_sleep(30)');
    await byId('sql-run').click();
    await visible(byId('sql-running'));
    await toActivity(page);
    const first = await visible(page.getByTestId('activity-row').filter({ hasText: 'FROM public.stop_gate' }), 10_000);
    const stopSent: string[] = [];
    page.on('request', (r) => {
      if (r.url().includes('/activity/stop')) stopSent.push(r.postData() ?? '');
    });
    await first.getByTestId('activity-stop').click();
    await visible(byId('activity-confirm'));
    await textMatches(byId('activity-confirm-statement'), /SELECT count\(\*\) FROM public\.stop_gate/);
    // Nobody presses anything: the statement ends, the next one starts.
    assert.equal(openGate(), '1', 'the lock the first statement waits for is given back');
    await visible(byId('activity-ended'), 20_000);
    await byId('activity-confirm').waitFor({ state: 'detached' });
    await shot(page, '05-stop-window-closed-statement-ended');
    assert.deepEqual(stopSent, [], 'nothing was sent to stop');
  } finally {
    // Also when a check above failed: the lock is given back and its session ended.
    openGate();
    assert.match(await held.ended, /canceling statement due to user request/, 'the holder ended at the test’s cancel, not by itself');
  }
  await visible(page.getByTestId('activity-row').filter({ hasText: 'pg_sleep(30)' }), 10_000);
  await toConsole(page);
  assert.equal(await byId('sql-running').count(), 1, 'the second statement still runs');
  await byId('sql-stop').click();
  await waitRunEnd();
  await textMatches(byId('statement-failed'), /stopped/);
  pgAs(fixture, 'DROP TABLE public.stop_gate;');
  await closeConnection();
  await clean('activity', [/status of 4\d\d/]);
});

test('the connection test: an answer that comes after a field changed is not shown', async () => {
  assert.ok(fixture);
  await arrive();
  await byId('tree-add').click();
  await visible(byId('conn-form'));
  await byId('driver-postgresql').check();
  await page.locator('#conn-name').fill('Test race');
  await page.locator('#f-host').fill('127.0.0.1');
  await page.locator('#f-port').fill(PG_PORT);
  await page.locator('#f-tls').selectOption('encrypt');
  await page.locator('#f-user').fill(fixture.name);
  await page.locator('#f-database').fill(fixture.name);
  await page.locator('#f-password').fill(fixture.password);
  await page.route('**/api/v1/connections/test', async (route) => {
    await new Promise((r) => setTimeout(r, 3_000));
    await route.continue().catch(() => undefined);
  });
  const answered = page.waitForResponse((r) => r.url().endsWith('/connections/test'));
  await byId('conn-test').click();
  await visible(byId('conn-testing'));
  await page.locator('#conn-name').fill('Test race, renamed');
  assert.equal((await answered).status(), 200, 'the program did answer the test');
  await page.waitForTimeout(500);
  assert.equal(await byId('conn-test-ok').count(), 0, 'a success for the earlier fields is not shown');
  assert.equal(await byId('conn-testing').count(), 0);
  // Unchanged fields: the same slow test shows its answer.
  await byId('conn-test').click();
  await visible(byId('conn-test-ok'), 20_000);
  await page.unroute('**/api/v1/connections/test');
  await byId('conn-cancel').click();
  await visible(byId('confirm'));
  await page.getByTestId('confirm').getByTestId('confirm-yes').click();
  await byId('conn-form').waitFor({ state: 'detached' });
  await clean('connection test');
});

test('an edit made from an older version is refused, said plainly, and offered again from the stored connection', async () => {
  // The saved connection is the setup's; its name does not matter here.
  await arrive();
  await openConnectionsDoc(page);
  await byId('conn-row').first().click();
  await byId('conn-edit').click();
  await visible(byId('conn-form'));
  // Meanwhile another window renames the connection.
  const status = await page.evaluate(async (newName) => {
    const key = sessionStorage.getItem('cdm.key') ?? '';
    const list = (await (await fetch('/api/v1/connections', { headers: { 'X-CDM-Key': key } })).json()) as Array<{ id: string; name: string; driver: string; values: Record<string, string>; version: number }>;
    const c = list[0]!;
    const res = await fetch(`/api/v1/connections/${encodeURIComponent(c.id)}`, {
      method: 'PUT',
      headers: { 'X-CDM-Key': key, 'Content-Type': 'application/json', 'X-CDM-Request': '1' },
      body: JSON.stringify({ name: newName, driver: c.driver, values: c.values, secrets: {}, version: c.version }),
    });
    return res.status;
  }, CONN_RENAMED);
  assert.equal(status, 200, 'the other window’s edit was saved');
  await page.locator('#conn-name').fill(`${CONN} (edited here)`);
  await byId('conn-save').click();
  await visible(byId('conn-save-failed'));
  await textMatches(byId('conn-save-failed'), /changed in another window/);
  await visible(byId('conn-reload'));
  await shot(page, '11-edited-elsewhere');
  await byId('conn-reload').click();
  await textMatches(page.locator('#conn-form-title'), new RegExp(CONN_RENAMED));
  assert.equal(await page.locator('#conn-name').inputValue(), CONN_RENAMED, 'the form starts again from the stored connection');
  await page.locator('#conn-name').fill(CONN);
  await byId('conn-save').click();
  await visible(byId('conn-note'));
  await clean('edited elsewhere', [/status of 409/]);
});

test('sign-out that gets no answer says so, and the page still forgets its sign-in', async () => {
  await arrive();
  await page.route('**/api/v1/sign-out', (route) => route.abort());
  await byId('sign-out').click();
  await visible(byId('ended-self-unconfirmed'));
  assert.equal(await page.evaluate(() => sessionStorage.getItem('cdm.key')), null);
  await page.unroute('**/api/v1/sign-out');
  assert.equal(await page.locator('#pw').getAttribute('autocomplete'), 'current-password');
  await signIn(ADMIN_PASSWORD);
  await visible(byId('start'));
  await clean('sign-out failure', [/ERR_FAILED/]);
});

test('the confirmation window in Turkish and in the dark look', async () => {
  assert.ok(fixture);
  // The start page is shown: after a sign-in, and in a new window, no document is open.
  await arrive();
  await prefs(page, { lang: 'tr' });
  await textMatches(byId('start-manage'), /Bağlantıları yönet/);
  await openConnection();
  await toConsole(page);
  await byId('sql-area').fill(HIDDEN.script);
  await visible(byId('sql-marked-notice'));
  await byId('sql-run').click();
  await visible(byId('sql-confirm'));
  await textMatches(byId('sql-confirm').locator('h2, .dialog-title').first(), /Veri silen ya da programın denetleyemediği SQL çalıştırılsın mı\?/);
  assert.equal(await drawnInOrder(byId('confirm-script')), null);
  await noUnmarked('the Turkish confirmation window');
  await shot(page, '07-confirm-turkish');
  await page.keyboard.press('Escape');
  await byId('sql-confirm').waitFor({ state: 'detached' });
  await closeConnection();
  await prefs(page, { lang: 'en' });
  await textMatches(byId('connections').locator('h1'), /Connections/);

  await prefs(page, { look: 'dark' });
  await openConnection();
  await toConsole(page);
  await byId('sql-area').fill(HIDDEN.script);
  await byId('sql-run').click();
  await visible(byId('sql-confirm'));
  await shot(page, '08-confirm-dark');
  await page.keyboard.press('Escape');
  await byId('sql-confirm').waitFor({ state: 'detached' });
  await closeConnection();
  await prefs(page, { look: 'light' });
  await clean('Turkish and dark');
});

test('the program stops answering: past the limit the page ends the sign-in by its own clock and says what to do', async () => {
  await arrive();
  await page.clock.install();
  await page.reload();
  await visible(byId('start'));
  await clean('reload');
  await program.stop();
  await page.clock.fastForward('25:00');
  await visible(byId('ended-no-answer'), 20_000);
  await textMatches(byId('ended-no-answer'), /stopped answering/);
  assert.equal(await page.evaluate(() => sessionStorage.getItem('cdm.key')), null, 'the page forgot its key');
  assert.equal(await page.evaluate(() => sessionStorage.getItem('cdm.presence')), null);
  await shot(page, '06-signin-after-program-stopped-answering');
  // With the program gone, each request the page made failed to connect.
  await clean('no answer', [/ERR_CONNECTION_REFUSED|Failed to load resource/]);
});
