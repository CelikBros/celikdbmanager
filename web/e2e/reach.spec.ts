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

import { en } from '../src/i18n/en.ts';
import { tr } from '../src/i18n/tr.ts';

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

/** A text of the page's own, as a pattern matched anywhere. */
const said = (text: string) => new RegExp(text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'));

/** The program's answer to a console's state, read as the page reads it. */
async function consoleStatus(path: string): Promise<number> {
  return page.evaluate(async (p) => {
    const res = await fetch(p, { headers: { 'X-CDM-Key': sessionStorage.getItem('cdm.key') ?? '' }, credentials: 'same-origin' });
    return res.status;
  }, path);
}

test('closing an SQL tab or a connection while the page gets no answer: nothing closes, the page says it was not sent; asked again once answered, closed once', { timeout: 300_000 }, async () => {
  // Answered again, the page is back from the first test's last cut.
  await page.locator('[data-testid="not-answering"]').waitFor({ state: 'detached', timeout: 40_000 });
  const docs = page.locator('[data-testid="doc-tab"]');

  // A new SQL tab with a transaction open in it, on its own console.
  const made = page.waitForResponse((r) => r.request().method() === 'POST' && /\/consoles$/.test(new URL(r.url()).pathname));
  await page.getByTestId('new-sql').click();
  await inDoc('[data-testid="sql-area"]').fill('BEGIN');
  await inDoc('[data-testid="sql-run"]').click();
  const consoleId = ((await (await made).json()) as { console: string }).console;
  const path = new URL((await made).url()).pathname + '/' + consoleId;
  await visible(inDoc('[data-testid="tx-open"]'), 30_000);
  const tabs = await docs.count();
  const deletes = () => g.requests.filter((r) => r.method === 'DELETE' && r.path === path).length;
  await clean('a transaction open');

  // Cut: the close the person asks for is not sent; the tab stays as it was.
  await cut();
  await byId('tree-refresh').first().click();
  await noticeShown();
  await page.locator('[data-testid="doc-tab"].on [data-testid="doc-close"]').click();
  const ask = await visible(page.getByTestId('doc-close-confirm'));
  await ask.getByTestId('confirm-yes').click();
  const notSent = await visible(inDoc('[data-testid="sql-close-not-sent"]'));
  assert.equal(await notSent.getAttribute('data-guidance'), 'failed');
  await textMatches(notSent, said(en['sql.close.not_sent.title']));
  assert.equal(await docs.count(), tabs, 'the tab stays');
  assert.equal(await page.locator('[data-testid="doc-tab"].on').getAttribute('data-kind'), 'sql', 'shown, with what happened');
  await visible(inDoc('[data-testid="tx-open"]'));
  assert.equal(deletes(), 0, 'nothing was sent');
  await shot(page, 'reach-close-sql-not-sent');
  await page.getByTestId('settings').click();
  await page.getByTestId('settings-dialog').getByTestId('lang').selectOption('tr');
  await page.getByTestId('settings-dialog').getByTestId('settings-save').click();
  await textMatches(inDoc('[data-testid="sql-close-not-sent"]'), said(tr['sql.close.not_sent.title']));
  await shot(page, 'reach-close-sql-not-sent-tr');
  await page.getByTestId('settings').click();
  await page.getByTestId('settings-dialog').getByTestId('lang').selectOption('en');
  await page.getByTestId('settings-dialog').getByTestId('settings-save').click();

  // The connection's close is not sent either: it stays open, with its tabs.
  // A transaction is open in its SQL tab, so the close is asked about first.
  await page.getByTestId('ws-close').first().click();
  await (await visible(byId('confirm'))).getByTestId('confirm-yes').click();
  const connNote = await visible(byId('conn-close-not-sent'));
  await textMatches(connNote, said(en['ws.close.not_sent.title']));
  await textMatches(connNote, said(CONN));
  assert.equal(await docs.count(), tabs);
  await visible(byId('server'));
  assert.equal(g.requests.filter((r) => r.method === 'POST' && r.path.endsWith('/close')).length, 0, 'the connection\'s close was not sent');
  await shot(page, 'reach-close-conn-not-sent');
  await page.getByTestId('settings').click();
  await page.getByTestId('settings-dialog').getByTestId('lang').selectOption('tr');
  await page.getByTestId('settings-dialog').getByTestId('settings-save').click();
  await textMatches(byId('conn-close-not-sent'), said(tr['ws.close.not_sent.title']));
  await shot(page, 'reach-close-conn-not-sent-tr');
  await page.getByTestId('settings').click();
  await page.getByTestId('settings-dialog').getByTestId('lang').selectOption('en');
  await page.getByTestId('settings-dialog').getByTestId('settings-save').click();
  await byId('conn-close-dismiss').click();
  await mended();

  // Answered again: asked again, the close goes through once, and the console is gone on the program.
  assert.equal(await consoleStatus(path), 200, 'the console was still open');
  await page.locator('[data-testid="doc-tab"].on [data-testid="doc-close"]').click();
  await (await visible(page.getByTestId('doc-close-confirm'))).getByTestId('confirm-yes').click();
  await page.waitForFunction((n) => document.querySelectorAll('[data-testid="doc-tab"]').length === n, tabs - 1, { timeout: 20_000 });
  assert.equal(deletes(), 1, 'closed once');
  assert.equal(await consoleStatus(path), 404, 'gone on the program');
  await clean('a close not sent, then sent', [...REFUSED, /status of 404/]);

  // A close sent that gets no answer, though it reached the program: the tab
  // stays and says it may or may not have; once answered, the page reads the
  // console, finds it gone, and the tab goes by itself, without a second close.
  const made2 = page.waitForResponse((r) => r.request().method() === 'POST' && /\/consoles$/.test(new URL(r.url()).pathname));
  await page.getByTestId('new-sql').click();
  await inDoc('[data-testid="sql-area"]').fill('BEGIN');
  await inDoc('[data-testid="sql-run"]').click();
  const path2 = new URL((await made2).url()).pathname + '/' + ((await (await made2).json()) as { console: string }).console;
  await visible(inDoc('[data-testid="tx-open"]'), 30_000);
  const tabs2 = await docs.count();
  // The close reaches the program, and its answer is cut on the way back.
  const CLOSE = `**${path2}`;
  await page.route(CLOSE, async (r) => {
    if (r.request().method() !== 'DELETE') return r.fallback();
    await r.fetch();
    return r.abort('connectionrefused');
  });
  await page.locator('[data-testid="doc-tab"].on [data-testid="doc-close"]').click();
  await (await visible(page.getByTestId('doc-close-confirm'))).getByTestId('confirm-yes').click();
  const unknown = await visible(inDoc('[data-testid="sql-close-no-answer"]'));
  // Kept unanswered while the screens are shown in both languages.
  await cut();
  await page.unroute(CLOSE);
  assert.equal(await unknown.getAttribute('data-guidance'), 'unknown');
  await textMatches(unknown, said(en['sql.close.no_answer.title']));
  assert.equal(await docs.count(), tabs2, 'the tab stays until it is known');
  await shot(page, 'reach-close-sql-no-answer');
  await page.getByTestId('settings').click();
  await page.getByTestId('settings-dialog').getByTestId('lang').selectOption('tr');
  await page.getByTestId('settings-dialog').getByTestId('settings-save').click();
  await textMatches(inDoc('[data-testid="sql-close-no-answer"]'), said(tr['sql.close.no_answer.title']));
  await shot(page, 'reach-close-sql-no-answer-tr');
  await page.getByTestId('settings').click();
  await page.getByTestId('settings-dialog').getByTestId('lang').selectOption('en');
  await page.getByTestId('settings-dialog').getByTestId('settings-save').click();
  await mended();
  await page.waitForFunction((n) => document.querySelectorAll('[data-testid="doc-tab"]').length === n, tabs2 - 1, { timeout: 40_000 });
  assert.equal(g.requests.filter((r) => r.method === 'DELETE' && r.path === path2).length, 1, 'no second close');
  assert.equal(await consoleStatus(path2), 404);
  await clean('a close without an answer', [...REFUSED, /status of 404/]);

  // A close refused by its answer (here a failure of the program, 500):
  // nothing goes, the console keeps its id, and the page says the close was
  // refused, with the answer's own words; asked again, it closes.
  const made3 = page.waitForResponse((r) => r.request().method() === 'POST' && /\/consoles$/.test(new URL(r.url()).pathname));
  await page.getByTestId('new-sql').click();
  await inDoc('[data-testid="sql-area"]').fill('BEGIN');
  await inDoc('[data-testid="sql-run"]').click();
  const path3 = new URL((await made3).url()).pathname + '/' + ((await (await made3).json()) as { console: string }).console;
  await visible(inDoc('[data-testid="tx-open"]'), 30_000);
  const tabs3 = await docs.count();
  const REFUSAL = { error: { code: 'internal_error', message: 'the close failed here' } };
  const CLOSE3 = `**${path3}`;
  await page.route(CLOSE3, (r) => (r.request().method() === 'DELETE' ? r.fulfill({ status: 500, json: REFUSAL }) : r.fallback()));
  await page.locator('[data-testid="doc-tab"].on [data-testid="doc-close"]').click();
  await (await visible(page.getByTestId('doc-close-confirm'))).getByTestId('confirm-yes').click();
  const refused = await visible(inDoc('[data-testid="sql-close-refused"]'));
  assert.equal(await refused.getAttribute('data-guidance'), 'failed');
  await textMatches(refused, said(en['sql.close.refused.title']));
  await textMatches(inDoc('[data-testid="sql-close-answer"]'), /the close failed here/);
  assert.equal(await docs.count(), tabs3, 'the tab stays');
  await visible(inDoc('[data-testid="tx-open"]'));
  assert.equal(await consoleStatus(path3), 200, 'the console is still open');
  await shot(page, 'reach-close-sql-refused');
  await page.getByTestId('settings').click();
  await page.getByTestId('settings-dialog').getByTestId('lang').selectOption('tr');
  await page.getByTestId('settings-dialog').getByTestId('settings-save').click();
  await textMatches(inDoc('[data-testid="sql-close-refused"]'), said(tr['sql.close.refused.title']));
  await shot(page, 'reach-close-sql-refused-tr');
  await page.getByTestId('settings').click();
  await page.getByTestId('settings-dialog').getByTestId('lang').selectOption('en');
  await page.getByTestId('settings-dialog').getByTestId('settings-save').click();

  // The connection's close refused the same way: it stays open, with its
  // tabs, and no console of it is forgotten or closed on its own.
  const CONN_CLOSE = '**/api/v1/connections/*/close';
  await page.route(CONN_CLOSE, (r) => (r.request().method() === 'POST' ? r.fulfill({ status: 500, json: REFUSAL }) : r.fallback()));
  const deletesBefore = g.requests.filter((r) => r.method === 'DELETE').length;
  await page.getByTestId('ws-close').first().click();
  await (await visible(byId('confirm'))).getByTestId('confirm-yes').click();
  const connRefused = await visible(byId('conn-close-refused'));
  await textMatches(connRefused, said(en['ws.close.refused.title']));
  await textMatches(byId('conn-close-answer'), /the close failed here/);
  assert.equal(await docs.count(), tabs3, 'its tabs stay');
  await visible(byId('server'));
  assert.equal(g.requests.filter((r) => r.method === 'DELETE').length, deletesBefore, 'no console of it closed on its own');
  assert.equal(await consoleStatus(path3), 200, 'its console is still open');
  await shot(page, 'reach-close-conn-refused');
  await page.getByTestId('settings').click();
  await page.getByTestId('settings-dialog').getByTestId('lang').selectOption('tr');
  await page.getByTestId('settings-dialog').getByTestId('settings-save').click();
  await textMatches(byId('conn-close-refused'), said(tr['ws.close.refused.title']));
  await shot(page, 'reach-close-conn-refused-tr');
  await page.getByTestId('settings').click();
  await page.getByTestId('settings-dialog').getByTestId('lang').selectOption('en');
  await page.getByTestId('settings-dialog').getByTestId('settings-save').click();
  await byId('conn-close-dismiss').click();
  await page.unroute(CONN_CLOSE);
  await page.unroute(CLOSE3);

  // Asked again, the tab's close goes through.
  assert.equal(await page.locator('[data-testid="doc-tab"].on').getAttribute('data-kind'), 'sql', 'the SQL tab is still the one shown');
  await page.locator('[data-testid="doc-tab"].on [data-testid="doc-close"]').click();
  await (await visible(page.getByTestId('doc-close-confirm'))).getByTestId('confirm-yes').click();
  await page.waitForFunction((n) => document.querySelectorAll('[data-testid="doc-tab"]').length === n, tabs3 - 1, { timeout: 20_000 });
  assert.equal(await consoleStatus(path3), 404, 'closed on the program');
  await clean('a close refused, then sent', [/status of 500/, /status of 404/]);
});

test('a connection close that reached the program without an answer keeps its open table document as the person left it, and nothing of it is read again: no read that signs in is sent, and once answered the connection goes without a second close', { timeout: 300_000 }, async () => {
  await page.reload();
  await visible(byId('start'));
  await connAct(page, CONN, 'open');
  await visible(byId('server'), 40_000);
  await expandPath(page, [fixture!.name, 'public']);
  await openRelationDoc(page, 'items');
  await visible(inDoc('[data-testid="grid"]'), 30_000);
  // Something the person did in it: sorted by id, the highest first.
  const sortId = inDoc('[data-testid="sort"][data-column="id"]');
  await sortId.click();
  await visible(inDoc('[data-testid="sort-on"]'), 30_000);
  await sortId.click();
  await textMatches(inDoc('[data-testid="sort-on"]'), /descending/);
  await clean('a sorted table');
  const READ = /^\/api\/v1\/connections\/[^/]+\/(describe|outline|facts|section|read|count|list|kinds)$/;
  const readings: Array<{ path: string; openOnly: boolean }> = [];
  const listen = (r: import('playwright-core').Request) => {
    const path = new URL(r.url()).pathname;
    if (r.method() !== 'POST' || !READ.test(path)) return;
    let openOnly = false;
    try {
      openOnly = (JSON.parse(r.postData() ?? 'null') as { open_only?: unknown } | null)?.open_only === true;
    } catch {
      // Not JSON: not open_only.
    }
    readings.push({ path, openOnly });
  };
  const closes = () => g.requests.filter((r) => r.method === 'POST' && /\/connections\/[^/]+\/close$/.test(r.path)).length;
  const CONN_CLOSE = '**/api/v1/connections/*/close';
  page.on('request', listen);
  try {
    // A close refused by its answer: the document is back as the person left it, and nothing of it is read.
    const first = ((await inDoc('[data-testid="grid"] [data-pos="0,0"]').textContent()) ?? '').trim();
    await page.route(CONN_CLOSE, (r) => (r.request().method() === 'POST' ? r.fulfill({ status: 500, json: { error: { code: 'internal_error', message: 'the close failed here' } } }) : r.fallback()));
    await page.getByTestId('ws-close').first().click();
    await visible(byId('conn-close-refused'), 30_000);
    await textMatches(inDoc('[data-testid="sort-on"]'), /descending/);
    assert.equal(((await inDoc('[data-testid="grid"] [data-pos="0,0"]').textContent()) ?? '').trim(), first, 'the same rows');
    await wait(1_500);
    assert.deepEqual(readings.filter((r) => !r.openOnly), [], 'nothing of it was read again');
    assert.equal(readings.filter((r) => r.path.endsWith('/read')).length, 0, 'its rows were not read');
    await byId('conn-close-dismiss').click();
    await page.unroute(CONN_CLOSE);
    readings.length = 0;

    // The close reaches the program, and its answer is cut on the way back.
    const before = closes();
    await page.route(CONN_CLOSE, async (r) => {
      if (r.request().method() !== 'POST') return r.fallback();
      await r.fetch();
      return r.abort('connectionrefused');
    });
    await page.getByTestId('ws-close').first().click();
    await visible(byId('conn-close-no-answer'), 30_000);
    await page.unroute(CONN_CLOSE);
    // Once answered, the page asks whether the connection is still open
    // (open_only), finds it closed, and it goes with its tabs.
    await page.locator('[data-testid="server"]').waitFor({ state: 'detached', timeout: 60_000 });
    assert.equal(closes(), before + 1, 'no second close');
    assert.equal(await page.locator('[data-testid="doc-tab"][data-kind="object"]').count(), 0, 'its table document went with it');
    assert.deepEqual(readings.filter((r) => !r.openOnly), [], 'no read that may sign in was sent after the close');
    assert.ok(readings.some((r) => r.path.endsWith('/kinds')), 'the question was asked (open_only)');
  } finally {
    page.off('request', listen);
    await page.unroute(CONN_CLOSE).catch(() => undefined);
  }
  await clean('a connection close refused, then without an answer', [...REFUSED, /status of 500/]);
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
