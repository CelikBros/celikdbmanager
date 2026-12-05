// The whole walk through the real program and the real engines of the lab
// machine, in an installed browser. Run with `npm run e2e` after `npm run build`.

import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';

import type { Page } from 'playwright-core';

import {
  css,
  cspViolations,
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

const byId = (id: string) => page.getByTestId(id);

async function signIn(password: string) {
  await page.locator('#pw').fill(password);
  await page.locator('form button[type="submit"]').click();
}

async function addConnection(e: Engine, f: Fixture, password: string, shotName?: string) {
  await byId('add-connection').click();
  await visible(byId('conn-form'));
  await byId(`driver-${e.driver}`).check();
  await page.locator('#conn-name').fill(e.conn);
  await page.locator('#f-host').fill('127.0.0.1');
  await page.locator('#f-port').fill(e.port);
  await page.locator(`[data-choice=${css('tls=encrypt')}]`).check();
  await page.locator('#f-user').fill(f.name);
  for (const [id, v] of e.extra(f)) await page.locator(`#${id}`).fill(v);
  await page.locator('#f-password').fill(password);
  if (shotName) await shot(page, shotName);
}

async function openTreePath(path: string[]) {
  for (const name of path) {
    const node = await visible(page.locator(`[data-testid="tree-container"][data-name=${css(name)}]`));
    if ((await node.getAttribute('aria-expanded')) !== 'true') await node.click();
    assert.equal(await node.locator('.name').textContent(), name, 'a container name shows exactly');
  }
}

async function openRelation(name: string) {
  const rel = await visible(page.locator(`[data-testid="tree-relation"][data-name=${css(name)}]`));
  assert.equal(await rel.locator('.name').textContent(), name, 'a table name shows exactly');
  await rel.click();
  await visible(byId('grid'));
  await page.locator('[data-testid="grid-loading"]').waitFor({ state: 'detached' }).catch(() => undefined);
}

async function runSql(script: string) {
  await byId('sql-area').fill(script);
  await byId('sql-run').click();
}

async function waitRunEnd() {
  await page.locator('[data-testid="sql-running"]').waitFor({ state: 'detached', timeout: 60_000 });
}

async function dialogCancel(testId: string) {
  await page.getByTestId(testId).locator('.dialog-actions button').first().click();
  await page.getByTestId(testId).waitFor({ state: 'detached' });
}

async function openConnection(name: string) {
  await page.getByTestId('conn-row').filter({ hasText: name }).getByTestId('conn-open').click();
  await visible(byId('server'), 40_000);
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
  await visible(byId('connections'));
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
  await visible(byId('connections'));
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
  assert.equal(await byId('conn-row').count(), 2);
  await shot(page, '08-connections');
  // No password is ever on the page.
  assert.ok(!(await page.content()).includes(fixture.password));
  await clean('connections');
});

test('editing: a stored password is never shown, and changing where it goes asks for it again before Save', async () => {
  await page.getByTestId('conn-row').filter({ hasText: ENGINES[0]!.conn }).getByTestId('conn-edit').click();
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
  await page.locator('.actions-main button').nth(1).click();
  await visible(byId('confirm'));
  await page.getByTestId('confirm-yes').click();
  await visible(byId('connections'));
  // A new name alone keeps the stored password: the edit is saved (it names
  // the version it was made from), then the name is set back.
  for (const [from, to] of [[ENGINES[0]!.conn, `${ENGINES[0]!.conn} (renamed)`], [`${ENGINES[0]!.conn} (renamed)`, ENGINES[0]!.conn]] as const) {
    await page.getByTestId('conn-row').filter({ hasText: from }).getByTestId('conn-edit').click();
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
    const headers = await page.locator('[data-testid="grid"] thead th .name').allTextContents();
    assert.deepEqual(headers, ODD.columns);
    const gridText = (await byId('grid').textContent()) ?? '';
    for (const v of ['Ayşe Yılmaz', 'İstanbul', "O'Brien", 'こんにちは', 'Καλημέρα', 'Iğdır']) assert.ok(gridText.includes(v), v);

    // The plain table: sort, NULL against empty, cut and binary values, paging, count, filter.
    await openRelation('items');
    await page.locator('[data-testid="sort"][data-column="id"]').click();
    await textMatches(byId('page-range'), /Rows 1–100/);
    for (const kind of ['null', 'empty', 'cut', 'binary']) {
      assert.ok((await page.locator(`[data-testid="grid"] [data-cell="${kind}"]`).count()) > 0, `a ${kind} cell`);
    }
    const first = page.locator('[data-testid="grid"] tbody tr').first().locator('td').first();
    assert.equal((await first.textContent())?.trim(), '1');
    await visible(page.locator('[data-testid="count-estimate"], [data-testid="count-exact-button"]'));
    // The cut mark shows beside the shortened value, not clipped away.
    const cut = page.locator('[data-testid="grid"] [data-cell="cut"]').first();
    const mark = await cut.locator('.cell-cut').boundingBox();
    const box = await cut.locator('xpath=ancestor::td[1]').boundingBox();
    assert.ok(mark && box && mark.x + mark.width <= box.x + box.width + 0.5 && mark.width > 0, 'the cut mark is visible');
    // Numbers stand at the right of their cell.
    const idCell = page.locator('[data-testid="grid"] tbody tr').first().locator('td').first();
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
    await page.locator('[data-testid="sort"][data-column="id"]').click();
    await textMatches(page.locator('[data-testid="grid"] tbody tr').first().locator('td').first(), /^\s*250\s*$/);
    await byId('filter-column').selectOption('note');
    await byId('filter-op').selectOption('is_null');
    await byId('filter-apply').click();
    await visible(byId('filter-on'));
    await byId('count-exact-button').click();
    await textMatches(byId('count-exact'), /^50 matching rows/);
    assert.equal(await page.locator('[data-testid="grid"] tbody tr').count(), 50);
    await byId('filter-clear').click();
    await page.locator('[data-testid="filter-on"]').waitFor({ state: 'detached' });

    // SQL: a read, a write, a transaction.
    await byId('view-sql').click();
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
    await page.locator('[data-testid="tx-open"]').waitFor({ state: 'detached' });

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
    await byId('view-activity').click();
    const row = await visible(page.getByTestId('activity-row').filter({ hasText: e.sleep }), 20_000);
    await visible(row.locator('.own'));
    await shot(page, `${n + 5}-${e.shotPrefix}-activity`);
    await row.getByTestId('activity-stop').click();
    await visible(byId('activity-confirm'));
    await page.getByTestId('activity-confirm').getByTestId('confirm-yes').click();
    await visible(byId('activity-stopped'));
    await byId('view-sql').click();
    await waitRunEnd();
    await textMatches(byId('statement-failed'), /stopped/);

    await byId('ws-close').click();
    await visible(byId('connections'));
    await clean(e.label);
  });
}

async function mainScreens(prefix: string, opts: { sql: boolean }) {
  await visible(byId('connections'));
  await shot(page, `${prefix}-a-connections`);
  await openConnection(ENGINES[0]!.conn);
  await openTreePath(ENGINES[0]!.home(fixture!));
  await openRelation('items');
  await page.locator('[data-testid="sort"][data-column="id"]').click();
  await page.locator('[data-testid="grid"] tbody tr').first().waitFor();
  await shot(page, `${prefix}-b-grid`);
  if (opts.sql) {
    await byId('view-sql').click();
    await runSql('SELECT id, name, note, data FROM items WHERE id <= 6 ORDER BY id');
    await waitRunEnd();
    await shot(page, `${prefix}-c-sql`);
    await runSql('DROP TABLE IF EXISTS nothing_here');
    await visible(byId('sql-confirm'));
    await shot(page, `${prefix}-d-confirm`);
    await dialogCancel('sql-confirm');
  }
  await byId('ws-close').click();
  await visible(byId('connections'));
}

test('language: every screen in Turkish, the drivers’ own texts too, kept after a reload', async () => {
  await byId('lang').selectOption('tr');
  await textMatches(page.locator('h1'), /Bağlantılar/);
  await page.reload();
  await textMatches(page.locator('h1'), /Bağlantılar/);
  assert.equal(await page.locator('html').getAttribute('lang'), 'tr');
  await mainScreens('30-tr', { sql: true });
  // The driver's form labels come from the program in Turkish.
  await byId('add-connection').click();
  await byId(`driver-postgresql`).check();
  await textMatches(page.locator('label[for="f-host"]'), /Sunucu/);
  await shot(page, '30-tr-e-form');
  await page.locator('.actions-main button').nth(1).click();
  await visible(byId('connections'));
  await byId('sign-out').click();
  await visible(byId('ended-self'));
  await shot(page, '30-tr-f-signin');
  await signIn(ADMIN_PASSWORD);
  await visible(byId('connections'));
  await byId('lang').selectOption('en');
  await textMatches(page.locator('h1'), /Connections/);
  await clean('language');
});

test('look: the dark look by the switch, kept after a reload, and following the device by default', async () => {
  await byId('look').selectOption('dark');
  assert.equal(await page.locator('html').getAttribute('data-look'), 'dark');
  await page.reload();
  await visible(byId('connections'));
  assert.equal(await page.locator('html').getAttribute('data-look'), 'dark', 'set before the first paint from the stored choice');
  await mainScreens('40-dark', { sql: true });
  await byId('look').selectOption('device');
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
  await byId('view-sql').click();
  await runSql('DROP TABLE IF EXISTS nothing_here');
  await visible(byId('sql-confirm'));
  const focused = await page.evaluate(() => document.activeElement?.closest('.dialog-actions') !== null && document.activeElement?.getAttribute('data-testid') !== 'confirm-yes');
  assert.ok(focused, 'focus starts on the safe choice');
  await page.keyboard.press('Escape');
  await page.getByTestId('sql-confirm').waitFor({ state: 'detached' });
  await visible(byId('sql-cancelled'));
  await byId('ws-close').click();
  await visible(byId('connections'));
  await clean('keyboard');
});

test('presence is reported only after the person’s own input, at most once a minute', async () => {
  const p = g.presence;
  for (let i = 1; i < p.length; i++) assert.ok(p[i]! - p[i - 1]! >= 59_000, `two reports ${p[i]! - p[i - 1]!} ms apart`);
  const minutes = (Date.now() - started) / 60_000;
  assert.ok(p.length <= Math.ceil(minutes) + 1, `${p.length} reports in ${minutes.toFixed(1)} minutes`);
  if (minutes > 2) assert.ok(p.length >= 1, 'the person’s input was reported');
  // A delete of a connection asks in the tool's own window too.
  await page.getByTestId('conn-row').filter({ hasText: ENGINES[1]!.conn }).getByTestId('conn-delete').click();
  await visible(byId('confirm'));
  await page.getByTestId('confirm').getByTestId('confirm-yes').click();
  await visible(byId('conn-note'));
  assert.equal(await byId('conn-row').count(), 1);
  await clean('end');
});
