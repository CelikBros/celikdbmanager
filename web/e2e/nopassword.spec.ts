// A sign-in that does not rest on a password the server checks is refused by
// the drivers with no_password_check, checked in an installed browser against
// the real program and the lab's real PostgreSQL and MariaDB. A connection
// saved or tested without a password gets the code from the drivers
// themselves, with no change to the servers: the screens then say only that a
// password is needed. The server letting a password through unchecked needs a
// server rule the run does not make, so that answer is reshaped. Run with
// `npm run e2e`.

import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';

import type { Page } from 'playwright-core';

import {
  css,
  cspViolations,
  dropFixture,
  leftovers,
  makeFixture,
  MARIADB_PORT,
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

const ADMIN_PASSWORD = `nopw-${Math.random().toString(36).slice(2)}-admin-password`;

let program: Program;
let fixture: Fixture | null = null;
let g: Guarded;
let page: Page;

before(async () => {
  program = await startProgram('nopassword');
  fixture = makeFixture();
  g = await openBrowser(program, { locale: 'en-GB' });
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

const byId = (id: string) => page.getByTestId(id);

async function clean(label: string) {
  const csp = await cspViolations(page);
  const left = g.problems.filter((p) => !/status of 4\d\d/.test(p));
  g.problems.length = 0;
  assert.deepEqual([...left, ...csp.map((c) => `CSP violation: ${c}`)], [], `after ${label}`);
}

async function bothLanguages(name: string, turkish: () => Promise<unknown>) {
  await shot(page, `${name}-en`);
  await byId('lang').selectOption('tr');
  await turkish();
  await shot(page, `${name}-tr`);
  await byId('lang').selectOption('en');
}

const row = (name: string) => page.getByTestId('conn-row').filter({ has: page.locator('.conn-name', { hasText: new RegExp(`^${name}$`) }) });

async function fill(engine: 'postgresql' | 'mariadb', name: string, password: string) {
  assert.ok(fixture);
  await byId('add-connection').click();
  await visible(byId('conn-form'));
  await byId(`driver-${engine}`).check();
  await page.locator('#conn-name').fill(name);
  await page.locator('#f-host').fill('127.0.0.1');
  await page.locator('#f-port').fill(engine === 'postgresql' ? PG_PORT : MARIADB_PORT);
  await page.locator(`[data-choice=${css('tls=encrypt')}]`).check();
  await page.locator('#f-user').fill(fixture.name);
  if (engine === 'postgresql') await page.locator('#f-database').fill(fixture.name);
  if (password !== '') await page.locator('#f-password').fill(password);
}

test('setup', async () => {
  await page.goto('/');
  await visible(byId('setup'));
  const code = program.setupCode();
  assert.ok(code);
  await byId('setup-code').fill(code);
  await page.locator('#pw').fill(ADMIN_PASSWORD);
  await page.locator('#pw2').fill(ADMIN_PASSWORD);
  await page.locator('form button[type="submit"]').click();
  await visible(byId('connections'));
  await clean('setup');
});

for (const engine of ['postgresql', 'mariadb'] as const) {
  test(`${engine}, for real: tested and opened without a password, the screens say that a password is needed, and Edit gives one`, async () => {
    assert.ok(fixture);
    const name = `No password ${engine}`;
    await page.goto('/');
    await visible(byId('connections'));
    await fill(engine, name, '');
    await byId('conn-test').click();
    await textMatches(byId('conn-test-failed'), /^A password is needed: this tool signs in to a database only with a password the database checks\./);
    assert.match(await byId('conn-test-failed').innerText(), /Give the connection the database user’s password, then try again\./);
    assert.match((await byId('conn-test-failed').textContent()) ?? '', /no_password_check/, 'the code stays in the details');
    await byId('conn-test-failed').locator('.guide-details').scrollIntoViewIfNeeded();
    await bothLanguages(`no-password-test-${engine}`, () => textMatches(byId('conn-test-failed'), /^Parola gerekli/));

    await byId('conn-save').click();
    await visible(byId('conn-note'));
    await row(name).getByTestId('conn-open').click();
    await textMatches(byId('ws-open-failed'), /^A password is needed/, 40_000);
    const edit = await visible(byId('ws-edit'));
    assert.match((await edit.getAttribute('class')) ?? '', /btn-primary/, 'Edit is the way on');
    assert.equal(await byId('ws-try-again').count(), 0, 'trying again without a password cannot help');
    await bothLanguages(`no-password-open-${engine}`, () => textMatches(byId('ws-open-failed'), /^Parola gerekli/));

    // Edit, give the password: it opens.
    await edit.click();
    await visible(byId('conn-form'));
    await page.locator('#f-password').fill(fixture.password);
    await byId('conn-save').click();
    await visible(byId('conn-note'));
    await row(name).getByTestId('conn-open').click();
    await visible(byId('server'), 40_000);
    await byId('ws-close').click();
    await visible(byId('connections'));
    await clean(`no password, ${engine}`);
  });
}

test('the server let the sign-in through without checking the password (reshaped: the lab’s servers are not changed): the administrator’s, and no Edit', async () => {
  const name = 'No password postgresql';
  await page.goto('/');
  await visible(byId('conn-row'));
  await page.route('**/open', (route) =>
    route.fulfill({
      status: 422,
      contentType: 'application/json',
      body: JSON.stringify({ error: { code: 'no_password_check', message: 'the server let the sign-in through without checking the password', position: -1 } }),
    }),
  );
  await row(name).getByTestId('conn-open').click();
  await textMatches(byId('ws-open-failed'), /^The database let the sign-in through without checking the password\./, 40_000);
  const text = await byId('ws-open-failed').innerText();
  assert.match(text, /This tool signs in only where the database checks the password\. Ask the database’s administrator/);
  assert.match(text, /Whoever manages the users of this database server/, 'the administrator acts');
  assert.equal(await byId('ws-edit').count(), 0, 'an edit does not help');
  assert.match(text, /In the program’s own words|program's own words/, 'the words are the driver’s, not the database’s');
  await bothLanguages('no-password-check', () => textMatches(byId('ws-open-failed'), /^Veritabanı girişi parolayı denetlemeden kabul etti\./));
  await page.unroute('**/open');
  await page.goto('/');
  await visible(byId('conn-row'));
  await clean('no password check');
});
