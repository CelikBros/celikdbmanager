// The stand-alone page when the program cannot be reached at the network
// level (lib/reach.ts): one notice for the page, reads wait and are read once
// an answer comes, nothing else is sent, a change that was sent and got no
// answer is said as one that may or may not have run, and the notice goes by
// itself. Checked in an installed browser against the real program and the
// lab's PostgreSQL: once with the way to the program cut (every request of
// the page refused at the network level while the program runs), once with
// the program stopped and started again. Run with `npm run e2e`.

import assert from 'node:assert/strict';
import { after, afterEach, before, test } from 'node:test';

import type { Page } from 'playwright-core';

import {
  connAct,
  cspViolations,
  current,
  dropFixture,
  expandPath,
  leftovers,
  makeFixture,
  openBrowser,
  openRelationDoc,
  PG_PORT,
  shot,
  shownId,
  startProgram,
  textMatches,
  toActivity,
  toConsole,
  typeSetupCodeIfAsked,
  visible,
  type Fixture,
  type Guarded,
  type Program,
} from './harness.ts';

const ADMIN_PASSWORD = `reach-${Math.random().toString(36).slice(2)}-admin-password`;
const CONN = 'Reach PG';

let program: Program;
let fixture: Fixture | null = null;
let g: Guarded;
let page: Page;

before(async () => {
  program = await startProgram('reach');
  fixture = makeFixture();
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

afterEach(async (t) => {
  if (t.passed) return;
  await shot(page, `failed-reach-${t.name.slice(0, 40).replace(/[^A-Za-z0-9]+/g, '-')}`).catch(() => undefined);
  await page.unrouteAll({ behavior: 'ignoreErrors' }).catch(() => undefined);
  await program.resume().catch(() => undefined);
  g.problems.length = 0;
});

const byId = (id: string) => shownId(page, id);
const inDoc = (s: string) => current(page).locator(s);
const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));

/** What the browser says of a request refused at the network level, and nothing else. */
const REFUSED = [/ERR_CONNECTION_REFUSED|ERR_FAILED|Failed to load resource/];

async function clean(label: string, expected: RegExp[] = []) {
  const csp = await cspViolations(page);
  const left = g.problems.filter((p) => !expected.some((re) => re.test(p)));
  g.problems.length = 0;
  assert.deepEqual([...left, ...csp.map((c) => `CSP violation: ${c}`)], [], `after ${label}`);
}

const ALL = '**/api/v1/**';
/** The way to the program is cut: every request of the page is refused at the network level; the program runs on. */
const cut = () => page.route(ALL, (r) => r.abort('connectionrefused'));
const mend = () => page.unroute(ALL);
/** Mended: the notice goes by itself (the watch's next reading, or the page's own question). */
async function mended() {
  await mend();
  await page.locator('[data-testid="reach"]').waitFor({ state: 'detached', timeout: 40_000 });
}
const toTable = () => page.locator('[data-testid="doc-tab"][data-kind="object"]').first().getByRole('tab').click();

/** Failures said in the tree, anywhere. */
const treeFailures = () => page.locator('.side [data-guidance="failed"]').count();

/** The one notice: shown, in its tone, with what it means and what to do. */
async function noticeShown(timeout = 15_000) {
  const n = await visible(byId('reach'), timeout);
  assert.equal(await n.getAttribute('data-guidance'), 'waiting');
  await textMatches(n, /This page gets no answer\./);
  await textMatches(n, /may be out of date, and nothing you do now reaches the database/);
  await textMatches(n, /check that CelikDBManager is still running/);
  assert.equal(await page.locator('[data-testid="reach"]').count(), 1, 'one notice for the page');
  return n;
}

async function signedInWithTable() {
  const f = fixture!;
  await page.goto('/');
  await visible(byId('setup'));
  await typeSetupCodeIfAsked(page, program);
  await page.locator('#pw').fill(ADMIN_PASSWORD);
  await page.locator('#pw2').fill(ADMIN_PASSWORD);
  await page.locator('form button[type="submit"]').click();
  await visible(byId('start'));
  await byId('tree-add').click();
  await byId('driver-postgresql').check();
  await page.locator('#conn-name').fill(CONN);
  await page.locator('#f-host').fill('127.0.0.1');
  await page.locator('#f-port').fill(PG_PORT);
  await page.locator('#f-tls').selectOption('encrypt');
  await page.locator('#f-user').fill(f.name);
  await page.locator('#f-database').fill(f.name);
  await page.locator('#f-password').fill(f.password);
  await byId('conn-save').click();
  await visible(byId('conn-note'));
  await connAct(page, CONN, 'open');
  await visible(byId('server'), 40_000);
  await expandPath(page, [f.name, 'public']);
  await openRelationDoc(page, 'items');
}

test('the way to the program cut: one notice, reads wait, nothing else is sent, a run sent without an answer may or may not have run, and all comes back by itself', { timeout: 300_000 }, async () => {
  await signedInWithTable();
  // A console that exists, and the activity list read once, while the program answers.
  await toConsole(page);
  await inDoc('[data-testid="sql-area"]').fill('SELECT 1');
  await inDoc('[data-testid="sql-run"]').click();
  await visible(inDoc('[data-testid="sql-result"], [data-testid="result-grid"], [data-testid="sql-done"]').first(), 30_000).catch(() => undefined);
  await toActivity(page);
  await visible(inDoc('[data-testid="activity-list"], [data-testid="activity-empty"], table').first(), 20_000).catch(() => undefined);
  await page.locator('[data-testid="doc-tab"][data-kind="object"]').first().getByRole('tab').click();
  await clean('ready');

  // A change with its plan shown, then Run, and no answer comes to the run
  // alone (the check before it is answered): sent, no answer.
  const RUN = '**/api/v1/connections/*/changes/run';
  await page.route(RUN, (r) => r.abort('connectionrefused'));
  const cell = inDoc('[data-testid="grid"] [data-pos="1,1"]');
  await cell.dblclick();
  const input = inDoc('[data-testid="cell-editor-input"]');
  await visible(input);
  await input.fill('changed while cut');
  await input.press('Enter');
  const win = await visible(page.getByTestId('plan-window'));
  await win.locator('[data-testid="plan-statement"]').first().waitFor();
  await win.getByTestId('confirm-yes').click();
  const problem = await visible(win.getByTestId('plan-problem'));
  assert.equal(await problem.getAttribute('data-code'), 'unanswered');
  assert.equal(await problem.locator('[data-guidance]').first().getAttribute('data-guidance'), 'unknown');
  await textMatches(problem, /No answer came after the change was sent: it may or may not have run\./);
  const problemText = (await problem.textContent()) ?? '';
  assert.doesNotMatch(problemText, /failed|could not|was changed|is saved/i, 'never said as failed, never as done');
  await textMatches(win.getByTestId('confirm-yes'), /^Read the rows again$/);
  assert.doesNotMatch((await win.getByTestId('confirm-yes').textContent()) ?? '', /Prepare again/, 'nothing offers to run it again');
  await shot(page, 'reach-change-unanswered');
  // Read the rows again: the window closes, and the rows are read (once the
  // page gets an answer again, which the watch's next reading gives). The
  // input is kept in the row's editor: it is given up here.
  await win.getByTestId('confirm-yes').click();
  await win.waitFor({ state: 'detached' });
  await page.unroute(RUN);
  await visible(inDoc('[data-testid="grid"] [data-pos="1,1"]'), 30_000);
  await page.locator('[data-testid="reach"]').waitFor({ state: 'detached', timeout: 30_000 });
  await page.keyboard.press('Escape');

  // A console's run, sent, and no answer comes: it may or may not have run.
  const CONSOLE_RUN = '**/api/v1/connections/*/consoles/*/run';
  await toConsole(page);
  await page.route(CONSOLE_RUN, (r) => r.abort('connectionrefused'));
  await inDoc('[data-testid="sql-area"]').fill('SELECT 4');
  await inDoc('[data-testid="sql-run"]').click();
  const unknown = await visible(inDoc('[data-testid="sql-failed"]'));
  assert.equal(await unknown.getAttribute('data-guidance'), 'unknown');
  await textMatches(unknown, /No answer came after this was sent: it may or may not have run\./);
  await noticeShown();
  await page.unroute(CONSOLE_RUN);
  await page.locator('[data-testid="reach"]').waitFor({ state: 'detached', timeout: 30_000 });
  await toTable();
  await clean('a change and a run without an answer', REFUSED);

  // The way to the program cut, a few seconds at a time (two state readings
  // without an answer, 10 to 20 seconds, cover the page; that comes last).
  // The tree and the table: a refresh, an expand and the next page wait; no
  // failure anywhere; mended, what waited is read.
  await cut();
  await inDoc('[data-testid="grid-refresh"]').click();
  await noticeShown();
  await shot(page, 'reach-notice');
  await byId('tree-refresh').first().click();
  const odd = page.locator('[data-testid="tree-container"][data-name="Özel Şema"]').first();
  await odd.getByTestId('tree-twisty').click();
  await inDoc('[data-testid="page-next"]').click({ timeout: 2_000 }).catch(() => undefined);
  await wait(1_000);
  assert.equal(await treeFailures(), 0, 'no failure in the tree');
  assert.equal(await page.locator('[data-testid="grid-failed"]').count(), 0, 'no failure in the table');
  await shot(page, 'reach-reads-wait');
  await mended();
  await visible(page.locator('[data-testid="tree-container"][data-name="Özel Şema"][aria-expanded="true"]'));
  await page.locator('.side [data-testid="tree-loading"]').first().waitFor({ state: 'detached', timeout: 30_000 });
  await visible(inDoc('[data-testid="grid"] [data-pos="1,1"]'), 30_000);
  assert.equal(await treeFailures(), 0);
  assert.equal(await page.locator('[data-testid="grid-failed"]').count(), 0);

  // The SQL console: a run and a new console are not sent, and say so.
  await toConsole(page);
  await cut();
  await byId('tree-refresh').first().click();
  await noticeShown();
  await inDoc('[data-testid="sql-area"]').fill('SELECT 2');
  await inDoc('[data-testid="sql-run"]').click();
  const notSent = await visible(inDoc('[data-testid="sql-failed"]'));
  assert.equal(await notSent.getAttribute('data-guidance'), 'blocked');
  await textMatches(notSent, /Not sent: this page gets no answer right now\. Nothing was done\./);
  await page.getByTestId('new-sql').click();
  await inDoc('[data-testid="sql-area"]').fill('SELECT 3');
  await inDoc('[data-testid="sql-run"]').click();
  await textMatches(inDoc('[data-testid="sql-failed"]'), /Not sent: .* Nothing was done\./);
  await mended();

  // The running statements wait, with no failure; the settings' Save of
  // another language keeps the workspace.
  await toActivity(page);
  await cut();
  await byId('tree-refresh').first().click();
  await noticeShown();
  await inDoc('[data-testid="activity-refresh"]').click();
  await wait(1_000);
  assert.equal(await page.locator('[data-testid="activity-failed"]').count(), 0, 'no failure in the activity list');
  const tabs = await page.locator('[data-testid="doc-tab"]').count();
  await page.getByTestId('settings').click();
  await page.getByTestId('settings-dialog').getByTestId('lang').selectOption('tr');
  await page.getByTestId('settings-dialog').getByTestId('settings-save').click();
  await wait(1_000);
  assert.equal(await page.locator('[data-testid="doc-tab"]').count(), tabs, 'the documents stay');
  assert.equal(await page.locator('[data-testid="error"]').count(), 0, 'the workspace is not replaced by an error');
  await textMatches(await visible(byId('reach')), /Bu sayfa yanıt alamıyor\./);
  await shot(page, 'reach-notice-turkish');
  await mended();
  assert.equal(await page.locator('html').getAttribute('lang'), 'tr');
  assert.equal(await page.locator('[data-testid="error"]').count(), 0);
  assert.equal(await page.locator('[data-testid="activity-failed"]').count(), 0);
  await page.getByTestId('settings').click();
  await page.getByTestId('settings-dialog').getByTestId('lang').selectOption('en');
  await page.getByTestId('settings-dialog').getByTestId('settings-save').click();
  await toTable();
  await clean('the way cut and mended', REFUSED);

  // Left alone with the way cut: the page asks by itself, with growing
  // pauses, never faster, and nothing it sends extends the sign-in.
  await cut();
  await inDoc('[data-testid="grid-refresh"]').click();
  await noticeShown();
  const from = Date.now();
  await wait(25_000);
  const alone = g.requests.filter((r) => r.at >= from);
  assert.equal(alone.filter((r) => r.path === '/api/v1/presence').length, 0, 'nothing extends the sign-in while the page is left alone');
  const states = alone.filter((r) => r.method === 'GET' && r.path === '/api/v1/state').length;
  // The watch reads the state every 10 s (3 in 25 s); the page's own
  // questions come after 2, 4, 8 and 16 s (4 at the most in 25 s).
  assert.ok(states <= 7, `the state was read ${states} times in 25 s`);
  // The lists that refresh by themselves wait unsent, and so does the open
  // connection's own check: nothing else is sent.
  assert.deepEqual(
    alone.filter((r) => !(r.method === 'GET' && r.path === '/api/v1/state')).map((r) => `${r.method} ${r.path}`),
    [],
    'only the state is asked',
  );
  // Two state readings without an answer cover the page; the notice is under the cover.
  await visible(byId('not-answering'), 30_000);
  assert.equal(await page.locator('[data-testid="reach"]').count(), 0, 'the cover says it; the notice does not repeat it');
  await mend();
  await page.locator('[data-testid="not-answering"]').waitFor({ state: 'detached', timeout: 40_000 });
  await page.locator('[data-testid="reach"]').waitFor({ state: 'detached', timeout: 40_000 });
  await visible(inDoc('[data-testid="grid"] [data-pos="1,1"]'), 30_000);
  // The change was never sent (its request was cut): the row is as it was.
  assert.doesNotMatch((await inDoc('[data-testid="grid"]').textContent()) ?? '', /changed while cut/);
  await shot(page, 'reach-back');
  await clean('left alone, then mended', REFUSED);
});

test('the program stopped: the notice says so at once; Try again asks; started again, the notice goes by itself', { timeout: 300_000 }, async () => {
  await page.reload();
  await visible(byId('start'));
  await connAct(page, CONN, 'open');
  await visible(byId('server'), 40_000);
  await expandPath(page, [fixture!.name, 'public']);
  await openRelationDoc(page, 'items');
  await clean('reload');

  await program.halt();
  await inDoc('[data-testid="grid-refresh"]').click();
  await noticeShown();
  assert.equal(await page.locator('[data-testid="grid-failed"]').count(), 0, 'the read waits');
  // Try again: asked at once; the line says when, and that nothing answered.
  await byId('reach-retry').click();
  await textMatches(byId('reach-line'), /Asked again at \d{1,2}:\d{2}:\d{2}: still no answer\./);
  await shot(page, 'reach-program-stopped');

  await program.resume();
  // The program started again knows no sign-in of before: once it answers,
  // the notice goes, and the page says that the sign-in ended (the watch).
  await page.locator('[data-testid="reach"]').waitFor({ state: 'detached', timeout: 60_000 });
  await visible(page.locator('#pw'), 30_000);
  await page.locator('#pw').fill(ADMIN_PASSWORD);
  await page.locator('form button[type="submit"]').click();
  await visible(byId('start'));
  assert.equal(await page.locator('[data-testid="reach"]').count(), 0);
  await clean('program stopped and started again', [...REFUSED, /status of 401/]);
});
