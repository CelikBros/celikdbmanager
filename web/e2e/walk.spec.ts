// The whole walk through the real program and the real engines of the lab
// machine, in an installed browser. Run with `npm run e2e` after `npm run build`.

import assert from 'node:assert/strict';
import { after, afterEach, before, test } from 'node:test';

import type { Page } from 'playwright-core';

import {
  connAct,
  connRow,
  css,
  cspViolations,
  current,
  expandPath,
  openConnectionsDoc,
  openRelationDoc,
  prefs,
  shownId,
  toActivity,
  toConsole,
  dropFixture,
  fourWays,
  leftovers,
  makeFixture,
  MARIADB_PORT,
  ODD,
  openBrowser,
  PG_PORT,
  shot,
  startProgram,
  textMatches,
  visible,
  type Fixture,
  type Guarded,
  type Program,
  renewPage,
} from './harness.ts';

const ADMIN_PASSWORD = `walk-${Math.random().toString(36).slice(2)}-admin-password`;

let program: Program;
let fixture: Fixture | null = null;
let g: Guarded;
let page: Page;
const started = Date.now();

interface Engine {
  label: string;
  driver: string;
  conn: string;
  port: string;
  /** Where the plain test table lives, from the server down. */
  home: (f: Fixture) => string[];
  /** Where the table with odd names lives. */
  odd: (f: Fixture) => string[];
  sleep: string;
  extra: (f: Fixture) => Array<[string, string]>;
  shotPrefix: string;
}

const ENGINES: Engine[] = [
  {
    label: 'PostgreSQL',
    driver: 'postgresql',
    conn: 'Lab PostgreSQL · Çalışma',
    port: PG_PORT,
    home: (f) => [f.name, 'public'],
    odd: (f) => [f.name, ODD.schema],
    sleep: 'SELECT pg_sleep(30)',
    extra: (f) => [['f-database', f.name]],
    shotPrefix: 'pg',
  },
  {
    label: 'MariaDB',
    driver: 'mariadb',
    conn: 'Lab MariaDB · Çalışma',
    port: MARIADB_PORT,
    home: (f) => [f.name],
    odd: (f) => [f.name],
    sleep: 'SELECT SLEEP(30)',
    extra: () => [],
    shotPrefix: 'mariadb',
  },
];

before(async () => {
  program = await startProgram('walk');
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

async function clean(label: string) {
  const csp = await cspViolations(page);
  assert.deepEqual([...g.problems, ...csp.map((c) => `CSP violation: ${c}`)], [], `after ${label}`);
}

// A failed test leaves a new window of the same sign-in at the start, so the
// next test's setup begins from a known place (harness.ts, renewPage).
afterEach(async (t) => {
  if (!t.passed) page = await renewPage(g);
});

const byId = (id: string) => shownId(page, id);
/** Inside the document shown now. */
const inDoc = (selector: string) => current(page).locator(selector);

async function signIn(password: string) {
  await page.locator('#pw').fill(password);
  await page.locator('form button[type="submit"]').click();
}

async function addConnection(e: Engine, f: Fixture, password: string, shotName?: string) {
  await byId('tree-add').click();
  await visible(byId('conn-form'));
  await byId(`driver-${e.driver}`).check();
  await page.locator('#conn-name').fill(e.conn);
  await page.locator('#f-host').fill('127.0.0.1');
  await page.locator('#f-port').fill(e.port);
  await page.locator('#f-tls').selectOption('encrypt');
  await page.locator('#f-user').fill(f.name);
  for (const [id, v] of e.extra(f)) await page.locator(`#${id}`).fill(v);
  await page.locator('#f-password').fill(password);
  if (shotName) await shot(page, shotName);
}

async function openTreePath(path: string[]) {
  await expandPath(page, path);
  for (const name of path) {
    const node = page.locator(`[data-testid="tree-container"][data-name=${css(name)}]`).first();
    assert.equal(await node.locator('.lb .name').textContent(), name, 'a container name shows exactly');
  }
}

async function openRelation(name: string) {
  const rel = await openRelationDoc(page, name);
  assert.equal(await rel.locator('.lb .name').textContent(), name, 'a table name shows exactly');
}

async function runSql(script: string) {
  await inDoc('[data-testid="sql-area"]').fill(script);
  await inDoc('[data-testid="sql-run"]').click();
}

async function waitRunEnd() {
  await page.locator('[data-testid="sql-running"]').waitFor({ state: 'detached', timeout: 60_000 });
}

async function dialogCancel(testId: string) {
  await page.getByTestId(testId).locator('.dialog-actions button').first().click();
  await page.getByTestId(testId).waitFor({ state: 'detached' });
}

async function openConnection(name: string) {
  await connAct(page, name, 'open');
  await visible(byId('server'), 40_000);
}

/** Closes the open connection from its row in the tree; its documents close with it. */
async function closeConnection() {
  await byId('ws-close').click();
  await page.locator('[data-testid="server"]').waitFor({ state: 'detached' });
}

test('first run: setup asks for the code the program printed, and the password rule', async () => {
  await page.goto('/');
  await visible(byId('setup'));
  await shot(page, '01-setup');
  const code = program.setupCode();
  assert.ok(code, 'the program printed a setup code');
  await byId('setup-code').fill('not-the-code-0000');
  await page.locator('#pw').fill('short');
  await page.locator('#pw2').fill('short');
  await page.locator('form button[type="submit"]').click();
  await visible(page.locator('.field-problem'));
  await page.locator('#pw').fill(ADMIN_PASSWORD);
  await page.locator('#pw2').fill(ADMIN_PASSWORD);
  await page.locator('form button[type="submit"]').click();
  await visible(byId('setup-code-problem'));
  await shot(page, '02-setup-wrong-code');
  await byId('setup-code').fill(code);
  await page.locator('form button[type="submit"]').click();
  await visible(byId('start'));
  await visible(byId('conn-empty'));
  await clean('setup');
});

test('sign out, a wrong password said plainly, sign in', async () => {
  await byId('sign-out').click();
  await visible(byId('ended-self'));
  await signIn('this is not the password');
  await visible(byId('wrong-password'));
  await shot(page, '03-signin-wrong-password');
  // Five wrong in a row, then the next try within the wait is refused: the
  // page says to wait, counts down, and lets the person try again after it.
  const answer = async (password: string) => {
    const res = page.waitForResponse((r) => r.url().endsWith('/api/v1/sign-in'));
    await signIn(password);
    return (await res).status();
  };
  for (let i = 2; i <= 5; i++) assert.equal(await answer(`wrong password number ${i}`), 401);
  assert.equal(await answer('wrong password number 6'), 429);
  await visible(byId('locked'));
  await textMatches(byId('locked'), /wait|seconds|0:0/i);
  assert.ok(await page.locator('form button[type="submit"]').isDisabled(), 'the button waits with its reason');
  await visible(page.locator('form .reason'));
  await shot(page, '03b-signin-locked');
  await page.locator('form button[type="submit"]:enabled').waitFor({ timeout: 10_000 });
  await signIn(ADMIN_PASSWORD);
  await visible(byId('start'));
  await clean('sign-in');
});

test('connections for both engines: the form from the driver’s fields, a failed test, a good test, save', async () => {
  assert.ok(fixture);
  for (const [i, e] of ENGINES.entries()) {
    await addConnection(e, fixture, 'wrong-password-for-the-test', `0${4 + i}-form-${e.shotPrefix}`);
    await byId('conn-test').click();
    await visible(byId('conn-test-failed'), 40_000);
    await textMatches(byId('conn-test-failed'), /sign_in_refused/);
    if (i === 0) await shot(page, '06-test-failed');
    await page.locator('#f-password').fill(fixture.password);
    await byId('conn-test').click();
    await visible(byId('conn-test-ok'), 40_000);
    if (i === 0) await shot(page, '07-test-ok');
    await byId('conn-save').click();
    await visible(byId('conn-note'));
  }
  await openConnectionsDoc(page);
  assert.equal(await byId('conn-row').count(), 2);
  await shot(page, '08-connections');
  // No password is ever on the page.
  assert.ok(!(await page.content()).includes(fixture.password));
  await clean('connections');
});

test('editing: a stored password is never shown, and changing where it goes asks for it again before Save', async () => {
  await connAct(page, ENGINES[0]!.conn, 'edit');
  await visible(byId('secret-password-set'));
  assert.equal(await page.locator('#f-password[type="password"]').count(), 0, 'no password box while the stored one is kept');
  assert.ok(await byId('conn-test').isDisabled(), 'a test needs the password typed again');
  await page.locator('#f-port').fill('55433');
  await visible(byId('secret-password-retype'));
  await shot(page, '09-form-edit-password-not-kept');
  // The password is required: the notice and the field ask only for it typed again, never for it removed.
  await textMatches(byId('secret-password-retype'), /^You changed where this connection goes, so the saved password will not be kept\. Type it again\.$/);
  assert.equal(await byId('secret-password-set').getByRole('button').count(), 1, 'Replace only: a required password is never removed');
  await fourWays(page, 'password-not-kept', () => textMatches(byId('secret-password-retype'), /^Bu bağlantının gittiği yeri değiştirdiniz; bu yüzden kayıtlı parola korunmayacak\. Parolayı yeniden yazın\.$/));
  await byId('conn-save').click();
  await textMatches(page.locator('#f-password-problem'), /^Type the password again: the saved one is not kept when other settings change\.$/);
  await fourWays(page, 'password-retype', () => textMatches(page.locator('#f-password-problem'), /^Parolayı yeniden yazın: başka ayarlar değişince kayıtlı parola korunmaz\.$/));
  await byId('conn-cancel').click();
  await visible(byId('confirm'));
  await page.getByTestId('confirm-yes').click();
  await page.getByTestId('conn-form').waitFor({ state: 'detached' });
  // A new name alone keeps the stored password: the edit is saved (it names
  // the version it was made from), then the name is set back.
  for (const [from, to] of [[ENGINES[0]!.conn, `${ENGINES[0]!.conn} (renamed)`], [`${ENGINES[0]!.conn} (renamed)`, ENGINES[0]!.conn]] as const) {
    await connAct(page, from, 'edit');
    await visible(byId('secret-password-set'));
    await page.locator('#conn-name').fill(to);
    const put = page.waitForRequest((r) => r.method() === 'PUT' && r.url().includes('/api/v1/connections/'));
    await byId('conn-save').click();
    assert.equal(typeof ((await put).postDataJSON() as { version?: unknown }).version, 'number', 'the edit names its version');
    await visible(byId('conn-note'));
    await textMatches(byId('conn-note'), new RegExp(to.replace(/[()]/g, '\\$&')));
  }
  await clean('editing');
});

for (const e of ENGINES) {
  test(`${e.label}: tree, grid, SQL, confirmation, stop, activity`, async () => {
    assert.ok(fixture);
    const f = fixture;
    // Screenshot numbers: 10–15 for the first engine, 20–25 for the second.
    const n = e === ENGINES[0] ? 10 : 20;
    await openConnection(e.conn);

    // The tree, level by level, with names exactly as stored.
    await openTreePath(e.odd(f));
    const odd = await visible(page.locator(`[data-testid="tree-relation"][data-name=${css(ODD.table)}]`));
    assert.equal(await odd.locator('.name').textContent(), ODD.table);
    await openTreePath(e.home(f));
    const mixed = await visible(page.locator(`[data-testid="tree-relation"][data-name=${css(ODD.mixed)}]`));
    assert.equal(await mixed.locator('.name').textContent(), ODD.mixed.replace('  ', '␣␣'), 'two spaces stay two, shown as marks');
    assert.equal(await mixed.locator('.name [data-mark="U+0020"]').count(), 2);
    await visible(page.locator(`[data-testid="tree-relation"][data-name="items_view"]`));
    await shot(page, `${n}-${e.shotPrefix}-tree`);

    // The table with odd names: headers and values exactly.
    await openRelation(ODD.table);
    const headers = await inDoc('[data-testid="grid"] thead th .name').allTextContents();
    assert.deepEqual(headers, ODD.columns);
    const gridText = (await byId('grid').textContent()) ?? '';
    for (const v of ['Ayşe Yılmaz', 'İstanbul', "O'Brien", 'こんにちは', 'Καλημέρα', 'Iğdır']) assert.ok(gridText.includes(v), v);

    // The plain table: sort, NULL against empty, cut and binary values, paging, count, filter.
    await openRelation('items');
    await inDoc('[data-testid="sort"][data-column="id"]').click();
    await textMatches(byId('page-range'), /Rows 1–100/);
    for (const kind of ['null', 'empty', 'cut', 'binary']) {
      assert.ok((await inDoc(`[data-testid="grid"] [data-cell="${kind}"]`).count()) > 0, `a ${kind} cell`);
    }
    // The first cell after the row number is the id.
    const first = inDoc('[data-testid="grid"] tbody tr').first().locator('td.cell').first();
    assert.equal((await first.textContent())?.trim(), '1');
    await visible(inDoc('[data-testid="count-estimate"], [data-testid="count-exact-button"]'));
    // The cut mark shows beside the shortened value, not clipped away.
    const cut = inDoc('[data-testid="grid"] [data-cell="cut"]').first();
    const mark = await cut.locator('.cell-cut').boundingBox();
    const box = await cut.locator('xpath=ancestor::td[1]').boundingBox();
    assert.ok(mark && box && mark.x + mark.width <= box.x + box.width + 0.5 && mark.width > 0, 'the cut mark is visible');
    // Numbers stand at the right of their cell.
    const idCell = inDoc('[data-testid="grid"] tbody tr').first().locator('td.cell').first();
    const idText = await idCell.locator('.cell-content').boundingBox();
    const idBox = await idCell.boundingBox();
    assert.ok(idText && idBox && idBox.x + idBox.width - (idText.x + idText.width) < 16, 'a number is aligned right');
    await shot(page, `${n + 1}-${e.shotPrefix}-grid`);
    await cut.click();
    await visible(byId('cell-detail'));
    await shot(page, `${n + 1}b-${e.shotPrefix}-cell-detail`);
    await byId('count-exact-button').click();
    await textMatches(byId('count-exact'), /^250 rows/);
    await byId('page-next').click();
    await textMatches(byId('page-range'), /Rows 101–/);
    await byId('page-prev').click();
    await textMatches(byId('page-range'), /Rows 1–100/);
    await inDoc('[data-testid="sort"][data-column="id"]').click();
    await textMatches(inDoc('[data-testid="grid"] tbody tr').first().locator('td.cell').first(), /^\s*250\s*$/);
    await byId('filter-toggle').click();
    await byId('filter-column').selectOption('note');
    await byId('filter-op').selectOption('is_null');
    await byId('filter-apply').click();
    await visible(byId('filter-on'));
    await byId('count-exact-button').click();
    await textMatches(byId('count-exact'), /^50 matching rows/);
    assert.equal(await inDoc('[data-testid="grid"] tbody tr').count(), 50);
    await byId('filter-clear').click();
    await inDoc('[data-testid="filter-on"]').waitFor({ state: 'detached' });

    // SQL: a read, a write, a transaction.
    await toConsole(page);
    await runSql('SELECT id, name, note FROM items WHERE id <= 5 ORDER BY id');
    await waitRunEnd();
    await textMatches(byId('result-rows'), /Rows returned: 5/);
    await runSql("UPDATE items SET note = 'changed' WHERE id = 2");
    await waitRunEnd();
    await textMatches(byId('result-done'), /Rows changed: 1/);
    await runSql("BEGIN;\nUPDATE items SET note = 'in a transaction' WHERE id = 3;\nSELECT id, note FROM items WHERE id <= 3 ORDER BY id");
    await waitRunEnd();
    await visible(byId('tx-open'));
    await visible(byId('tx-badge'));
    await shot(page, `${n + 2}-${e.shotPrefix}-sql-results`);
    await runSql('ROLLBACK');
    await waitRunEnd();
    await inDoc('[data-testid="tx-open"]').waitFor({ state: 'detached' });

    // A destructive statement asks in the tool's own window: cancel, then confirm.
    await runSql('CREATE TABLE scratch_t (x int);\nINSERT INTO scratch_t VALUES (1), (2)');
    await waitRunEnd();
    await visible(page.locator('[data-testid="tree-relation"][data-name="scratch_t"]'));
    await runSql('DROP TABLE scratch_t');
    await visible(byId('sql-confirm'));
    await textMatches(byId('confirm-statements'), /DROP TABLE scratch_t/);
    await textMatches(byId('confirm-script'), /^DROP TABLE scratch_t$/);
    await shot(page, `${n + 3}-${e.shotPrefix}-confirm`);
    await dialogCancel('sql-confirm');
    await visible(byId('sql-cancelled'));
    assert.equal(await page.locator('[data-testid="tree-relation"][data-name="scratch_t"]').count(), 1, 'nothing ran');
    await runSql('DROP TABLE scratch_t');
    await visible(byId('sql-confirm'));
    await page.getByTestId('sql-confirm').getByTestId('confirm-yes').click();
    await waitRunEnd();
    await visible(byId('sql-all-done'));
    await page.locator('[data-testid="tree-relation"][data-name="scratch_t"]').waitFor({ state: 'detached' });

    // A long statement, stopped with Stop.
    await runSql(e.sleep);
    await visible(byId('sql-running'));
    await page.waitForTimeout(1500);
    await shot(page, `${n + 4}-${e.shotPrefix}-running`);
    const stopAt = Date.now();
    await byId('sql-stop').click();
    await waitRunEnd();
    await textMatches(byId('statement-failed'), /stopped/);
    assert.ok(Date.now() - stopAt < 15_000, 'Stop ended the statement quickly');

    // The activity list shows a sleeping statement; Stop there asks first.
    await runSql(e.sleep);
    await visible(byId('sql-running'));
    await toActivity(page);
    const row = await visible(inDoc('[data-testid="activity-row"]').filter({ hasText: e.sleep }), 20_000);
    await visible(row.locator('.own'));
    await shot(page, `${n + 5}-${e.shotPrefix}-activity`);
    await row.getByTestId('activity-stop').click();
    await visible(byId('activity-confirm'));
    await page.getByTestId('activity-confirm').getByTestId('confirm-yes').click();
    await visible(byId('activity-stopped'));
    await toConsole(page);
    await waitRunEnd();
    await textMatches(byId('statement-failed'), /stopped/);

    await closeConnection();
    await visible(byId('connections'));
    await clean(e.label);
  });
}

async function mainScreens(prefix: string, opts: { sql: boolean }) {
  if ((await byId('connections').count()) === 0) await openConnectionsDoc(page);
  await visible(byId('connections'));
  await shot(page, `${prefix}-a-connections`);
  await openConnection(ENGINES[0]!.conn);
  await openTreePath(ENGINES[0]!.home(fixture!));
  await openRelation('items');
  await inDoc('[data-testid="sort"][data-column="id"]').click();
  await inDoc('[data-testid="grid"] tbody tr').first().waitFor();
  await shot(page, `${prefix}-b-grid`);
  if (opts.sql) {
    await toConsole(page);
    await runSql('SELECT id, name, note, data FROM items WHERE id <= 6 ORDER BY id');
    await waitRunEnd();
    await shot(page, `${prefix}-c-sql`);
    await runSql('DROP TABLE IF EXISTS nothing_here');
    await visible(byId('sql-confirm'));
    await shot(page, `${prefix}-d-confirm`);
    await dialogCancel('sql-confirm');
  }
  await closeConnection();
  await visible(byId('connections'));
}

test('language: every screen in Turkish, the drivers’ own texts too, kept after a reload', async () => {
  await prefs(page, { lang: 'tr' });
  await textMatches(byId('connections').locator('h1'), /Bağlantılar/);
  await page.reload();
  await textMatches(byId('start-manage'), /Bağlantıları yönet/);
  assert.equal(await page.locator('html').getAttribute('lang'), 'tr');
  await mainScreens('30-tr', { sql: true });
  // The driver's form labels come from the program in Turkish.
  await byId('tree-add').click();
  await byId(`driver-postgresql`).check();
  await textMatches(page.locator('label[for="f-host"]'), /Sunucu/);
  await shot(page, '30-tr-e-form');
  await byId('conn-cancel').click();
  await page.getByTestId('conn-form').waitFor({ state: 'detached' });
  await byId('sign-out').click();
  await visible(byId('ended-self'));
  await shot(page, '30-tr-f-signin');
  await signIn(ADMIN_PASSWORD);
  await visible(byId('start'));
  await prefs(page, { lang: 'en' });
  await textMatches(byId('start-manage'), /Manage the connections/);
  await clean('language');
});

test('look: the dark look by the switch, kept after a reload, and following the device by default', async () => {
  await prefs(page, { look: 'dark' });
  assert.equal(await page.locator('html').getAttribute('data-look'), 'dark');
  await page.reload();
  await visible(byId('start'));
  assert.equal(await page.locator('html').getAttribute('data-look'), 'dark', 'set before the first paint from the stored choice');
  await mainScreens('40-dark', { sql: true });
  await prefs(page, { look: 'device' });
  assert.equal(await page.locator('html').getAttribute('data-look'), 'light');
  await page.emulateMedia({ colorScheme: 'dark' });
  await page.waitForFunction(() => document.documentElement.getAttribute('data-look') === 'dark', undefined, { timeout: 5_000 }).catch(() => undefined);
  assert.equal(await page.locator('html').getAttribute('data-look'), 'dark', 'follows the device');
  await page.emulateMedia({ colorScheme: 'light' });
  await clean('look');
});

test('phone width', async () => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mainScreens('50-phone', { sql: false });
  await page.setViewportSize({ width: 1366, height: 768 });
  await clean('phone');
});

test('keyboard: the confirmation window starts on Cancel and Escape cancels', async () => {
  await openConnection(ENGINES[1]!.conn);
  await toConsole(page);
  await runSql('DROP TABLE IF EXISTS nothing_here');
  await visible(byId('sql-confirm'));
  const focused = await page.evaluate(() => document.activeElement?.closest('.dialog-actions') !== null && document.activeElement?.getAttribute('data-testid') !== 'confirm-yes');
  assert.ok(focused, 'focus starts on the safe choice');
  // Tab and Shift+Tab stay inside the window, however often pressed.
  const inside = () => page.evaluate(() => document.activeElement?.closest('[data-testid="sql-confirm"]') !== null);
  await page.keyboard.press('Tab');
  assert.equal(await page.evaluate(() => document.activeElement?.getAttribute('data-testid')), 'confirm-yes', 'Tab goes from Cancel to the confirm button');
  for (let i = 0; i < 6; i++) {
    await page.keyboard.press('Tab');
    assert.ok(await inside(), `Tab ${i + 2} keeps the focus in the window`);
  }
  for (let i = 0; i < 6; i++) {
    await page.keyboard.press('Shift+Tab');
    assert.ok(await inside(), `Shift+Tab ${i + 1} keeps the focus in the window`);
  }
  await page.keyboard.press('Escape');
  await page.getByTestId('sql-confirm').waitFor({ state: 'detached' });
  await visible(byId('sql-cancelled'));
  await closeConnection();
  await visible(byId('connections'));
  await clean('keyboard');
});

/** The tab of an open document, by its kind and its name. */
const docTab = (kind: string, name: string) => page.locator(`[data-testid="doc-tab"][data-kind=${css(kind)}][data-name=${css(name)}]`);

test('documents: several open at once, each keeping its state; the strip and the tree by keyboard', async () => {
  assert.ok(fixture);
  const pg = ENGINES[0]!;
  await openConnection(pg.conn);
  await openTreePath(pg.home(fixture));
  await openRelation('items');
  await inDoc('[data-testid="sort"][data-column="id"]').click();
  await visible(byId('sort-on'));
  await byId('page-next').click();
  await textMatches(byId('page-range'), /Rows 101–200/);
  await openRelation('items_view');
  await toConsole(page);
  await inDoc('[data-testid="sql-area"]').fill('SELECT 42');
  assert.equal(await docTab('object', 'items').count(), 1);
  assert.equal(await docTab('object', 'items_view').count(), 1);
  assert.equal(await page.locator('[data-testid="doc-tab"][data-kind="sql"]').count(), 1);
  await shot(page, '60-several-documents');

  // Back to the table: its page and its order are as they were left.
  await docTab('object', 'items').getByRole('tab').click();
  await textMatches(byId('page-range'), /Rows 101–200/);
  await visible(byId('sort-on'));
  // And the console keeps its text.
  await page.locator('[data-testid="doc-tab"][data-kind="sql"]').getByRole('tab').click();
  assert.equal(await inDoc('[data-testid="sql-area"]').inputValue(), 'SELECT 42');

  // A result is said where the operation was done, never over a table or an
  // SQL tab: a connection added from the tree's + is said under the tree's
  // toolbar, and the note goes when another document is shown.
  const notesInMain = () => page.locator('#main [data-testid="conn-note"]').count();
  await addConnection({ ...pg, conn: 'Note check' }, fixture, 'not-used-here');
  await byId('conn-save').click();
  await visible(page.locator('aside [data-testid="conn-note"][data-where="side"]'));
  assert.equal(await notesInMain(), 0, 'no note over the SQL tab');
  await docTab('object', 'items').getByRole('tab').click();
  await page.getByTestId('conn-note').waitFor({ state: 'detached' });
  // Deleted from the Connections document: said there, and gone with it.
  await connAct(page, 'Note check', 'delete');
  await byId('confirm').getByTestId('confirm-yes').click();
  await byId('confirm').waitFor({ state: 'detached' });
  await textMatches(page.locator('#main [data-testid="connections"] [data-testid="conn-note"]'), /is deleted/);
  await docTab('object', 'items').getByRole('tab').click();
  await page.getByTestId('conn-note').waitFor({ state: 'detached' });
  assert.equal(await notesInMain(), 0, 'no note over the table');

  // The strip by keyboard: arrows move between the tabs and show them; Delete closes the one with the focus.
  await page.locator('[data-testid="doc-tab"][data-kind="sql"]').getByRole('tab').focus();
  await page.keyboard.press('ArrowLeft');
  assert.equal(await docTab('object', 'items_view').getByRole('tab').getAttribute('aria-selected'), 'true', 'ArrowLeft shows the document before');
  assert.equal(await page.evaluate(() => document.activeElement?.closest('[data-testid="doc-tab"]')?.getAttribute('data-name')), 'items_view');
  await page.keyboard.press('Delete');
  await docTab('object', 'items_view').waitFor({ state: 'detached' });
  assert.equal(await page.evaluate(() => document.activeElement?.getAttribute('role')), 'tab', 'the focus stays in the strip');

  // The tree by keyboard: the arrows close, open and move; a typed letter goes to a name; Enter opens.
  const pub = page.locator('[data-testid="tree-container"][data-name="public"]').first();
  await pub.click();
  await page.keyboard.press('ArrowLeft');
  assert.equal(await pub.getAttribute('aria-expanded'), 'false', 'ArrowLeft closes');
  await page.keyboard.press('ArrowRight');
  assert.equal(await pub.getAttribute('aria-expanded'), 'true', 'ArrowRight opens');
  await page.keyboard.press('ArrowDown');
  assert.notEqual(await page.evaluate(() => document.activeElement?.getAttribute('data-name')), 'public', 'ArrowDown moves on');
  await page.keyboard.type('items_v');
  assert.equal(await page.evaluate(() => document.activeElement?.getAttribute('data-name')), 'items_view', 'typing goes to the name');
  await page.keyboard.press('Enter');
  await visible(docTab('object', 'items_view'));
  await visible(inDoc('[data-testid="grid"]'));
  await closeConnection();
  assert.equal(await page.locator('[data-testid="doc-tab"][data-kind="object"], [data-testid="doc-tab"][data-kind="sql"]').count(), 0, 'its documents closed with it');
  await clean('documents');
});

test('density: the roomy layout from the settings, set before the first paint after a reload', async () => {
  const rowHeight = () => page.getByTestId('tree-conn').first().evaluate((el) => el.getBoundingClientRect().height);
  const dense = await rowHeight();
  await prefs(page, { density: 'roomy' });
  assert.equal(await page.locator('html').getAttribute('data-density'), 'roomy');
  const roomy = await rowHeight();
  assert.ok(roomy > dense, `a tree row is taller in the roomy layout: ${dense} then ${roomy}`);
  await shot(page, '61-roomy');
  await page.reload();
  await visible(byId('start'));
  assert.equal(await page.locator('html').getAttribute('data-density'), 'roomy', 'kept, and set before the first paint');
  await prefs(page, { density: 'dense' });
  assert.equal(await page.locator('html').getAttribute('data-density'), 'dense');
  await clean('density');
});

test('a listing cut into pages (the answer reshaped: the lab holds far fewer than 5,000 names): "more" in the tree, the count with a plus, the search says what it covers, and a table opens by its name', async () => {
  assert.ok(fixture);
  const db = fixture.name;
  const pg = ENGINES[0]!;
  const afters: string[] = [];
  await page.route('**/list', async (route) => {
    const body = route.request().postDataJSON() as { path: string[]; after?: string };
    if (JSON.stringify(body.path) !== JSON.stringify([db, 'public'])) return route.fallback();
    const res = await route.fetch();
    const answer = (await res.json()) as { objects: unknown[]; more?: boolean };
    if (body.after === undefined) return route.fulfill({ response: res, json: { ...answer, more: true } });
    afters.push(body.after);
    return route.fulfill({ response: res, json: { objects: [{ name: 'zz_past_the_first_page', kind: 'table', container: false, comment: '' }], more: false } });
  });
  await openConnection(pg.conn);
  await openTreePath(pg.home(fixture));
  const more = await visible(byId('tree-more'));
  const tables = page.locator('[data-testid="tree-group"][data-kind="table"] .ct').first();
  await textMatches(tables, /^\d+\+$/);
  await shot(page, '62-listing-cut');

  // The search covers what is loaded, and says so.
  await byId('tree-search').fill('item');
  await visible(byId('tree-search-partial'));
  await byId('tree-search').fill('');
  await byId('tree-search-partial').waitFor({ state: 'detached' });

  // A table past the loaded pages opens by its exact name.
  await more.getByTestId('tree-by-name').fill('items');
  await more.getByTestId('tree-by-name-open').click();
  await visible(docTab('object', 'items'));
  await visible(inDoc('[data-testid="grid"]'));
  await textMatches(byId('page-range'), /Rows 1–100/);

  // The next page: asked after the last name loaded, and added below.
  await more.getByTestId('tree-more-load').click();
  await visible(page.locator('[data-testid="tree-relation"][data-name="zz_past_the_first_page"]'));
  await byId('tree-more').waitFor({ state: 'detached' });
  await textMatches(tables, /^\d+$/);
  assert.equal(afters.length, 1, 'one request for the next page');
  await page.unroute('**/list');
  await closeConnection();
  await clean('listing cut');
});

test('presence is reported only after the person’s own input, at most once a minute', async () => {
  const p = g.presence;
  for (let i = 1; i < p.length; i++) assert.ok(p[i]! - p[i - 1]! >= 59_000, `two reports ${p[i]! - p[i - 1]!} ms apart`);
  const minutes = (Date.now() - started) / 60_000;
  assert.ok(p.length <= Math.ceil(minutes) + 1, `${p.length} reports in ${minutes.toFixed(1)} minutes`);
  if (minutes > 2) assert.ok(p.length >= 1, 'the person’s input was reported');
  // A delete of a connection asks in the tool's own window too.
  await connAct(page, ENGINES[1]!.conn, 'delete');
  await visible(byId('confirm'));
  await page.getByTestId('confirm').getByTestId('confirm-yes').click();
  await visible(byId('conn-note'));
  assert.equal(await byId('conn-row').count(), 1);
  await clean('end');
});
