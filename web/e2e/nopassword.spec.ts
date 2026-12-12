// The password of a connection, checked in an installed browser against the
// real program and the lab's real PostgreSQL and MariaDB.
//
// Both drivers mark their password field required, and the program refuses a
// required secret that is missing or sent as "" (400 invalid_request, field
// "password", `the field "password" is required`) for a new connection, a test
// and an edit (internal/core/work/form.go, CheckConnection). So
// the form asks for the password at its field before it sends anything, and
// never offers to remove a saved one.
//
// A connection an older version saved without a password can no longer be
// made, so its answers are reshaped on their way to the page: its edit asks
// for the password from the start, a rename alone included, and its sign-in,
// which the drivers refuse with no_password_check before connecting, says only
// that a password is needed. The server letting a password through unchecked
// needs a server rule the run does not make, so that answer is reshaped too.
// Run with `npm run e2e`.

import assert from 'node:assert/strict';
import { after, afterEach, before, test } from 'node:test';

import type { Page, Route } from 'playwright-core';

import {
  cspViolations,
  dropFixture,
  fourWays,
  leftovers,
  makeFixture,
  MARIADB_PORT,
  openBrowser,
  openConnectionsDoc,
  PG_PORT,
  prefs,
  shot,
  shownId,
  startProgram,
  textMatches,
  visible,
  type Fixture,
  type Guarded,
  type Program,
  renewPage,
  typeSetupCodeIfAsked,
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

// A failed test leaves a new window of the same sign-in at the start, so the
// next test's setup begins from a known place (harness.ts, renewPage).
afterEach(async (t) => {
  if (!t.passed) page = await renewPage(g);
});

/** A part of the page by its test id, outside the documents that are not shown. */
const byId = (id: string) => shownId(page, id);

async function clean(label: string) {
  const csp = await cspViolations(page);
  const left = g.problems.filter((p) => !/status of 4\d\d/.test(p));
  g.problems.length = 0;
  assert.deepEqual([...left, ...csp.map((c) => `CSP violation: ${c}`)], [], `after ${label}`);
}

async function bothLanguages(name: string, turkish: () => Promise<unknown>) {
  await shot(page, `${name}-en`);
  await prefs(page, { lang: 'tr' });
  await turkish();
  await shot(page, `${name}-tr`);
  await prefs(page, { lang: 'en' });
}

const row = (name: string) => page.getByTestId('conn-row').filter({ has: page.locator('.conn-name', { hasText: new RegExp(`^${name}$`) }) });

/** Shows the Connections document, opening it if it is not open. */
async function connections() {
  if ((await byId('connections').count()) === 0) await openConnectionsDoc(page);
}

/** Picks a saved connection's row in the Connections document and presses a toolbar button. */
async function onRow(name: string, act: 'open' | 'edit') {
  await connections();
  await row(name).click();
  await byId(`conn-${act}`).click();
}

/** Sends a request from inside the page, as the page itself does: same origin, its cookie and its key. */
async function api(method: string, path: string, body?: unknown): Promise<{ status: number; json: unknown }> {
  return page.evaluate(
    async ({ method, path, body }) => {
      const key = sessionStorage.getItem('cdm.key') ?? '';
      const headers: Record<string, string> = { 'X-CDM-Request': '1', 'X-CDM-Key': key };
      if (method !== 'GET') headers['Content-Type'] = 'application/json';
      const init: RequestInit = { method, headers, credentials: 'same-origin' };
      if (body !== undefined) init.body = JSON.stringify(body);
      const res = await fetch(path, init);
      const text = await res.text();
      let json: unknown = null;
      try {
        json = JSON.parse(text);
      } catch {
        json = text;
      }
      return { status: res.status, json };
    },
    { method, path, body },
  );
}

async function fill(engine: 'postgresql' | 'mariadb', name: string, password: string) {
  assert.ok(fixture);
  await byId('tree-add').click();
  await visible(byId('conn-form'));
  await byId(`driver-${engine}`).check();
  await page.locator('#conn-name').fill(name);
  await page.locator('#f-host').fill('127.0.0.1');
  await page.locator('#f-port').fill(engine === 'postgresql' ? PG_PORT : MARIADB_PORT);
  await page.locator('#f-tls').selectOption('encrypt');
  await page.locator('#f-user').fill(fixture.name);
  if (engine === 'postgresql') await page.locator('#f-database').fill(fixture.name);
  if (password !== '') await page.locator('#f-password').fill(password);
}

// --- where each test starts ---------------------------------------------------
// Each test after the setup brings the page to what it needs by itself. When
// the test before it passed and left that, these do nothing; when it failed,
// the page is a new window of the same sign-in (harness.ts, renewPage), and
// these make what is needed.

/** Signs in again when the page asks for it: a failed test may have ended the sign-in. */
async function ensureSignedIn() {
  await visible(page.locator('[data-testid="open-connections"], [data-testid="signin"]'));
  if ((await byId('signin').count()) === 0) return;
  await page.locator('#pw').fill(ADMIN_PASSWORD);
  await page.locator('form button[type="submit"]').click();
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

/**
 * Saves the connection an engine's test makes ("Lab postgresql", "Lab
 * mariadb"), with its password, when a failed test left none under its name.
 */
async function ensureSaved(engine: 'postgresql' | 'mariadb') {
  assert.ok(fixture);
  const name = `Lab ${engine}`;
  const list = (await api('GET', '/api/v1/connections')).json as Array<{ name: string }>;
  if (list.some((c) => c.name === name)) return;
  await fill(engine, name, fixture.password);
  await byId('conn-save').click();
  await visible(byId('conn-note'));
}

/** The program's answer to a required secret that is missing or "". */
function assertRequired(answer: { status: number; json: unknown }, what: string) {
  const e = (answer.json as { error?: { code?: string; field?: string; message?: string; limit?: number } }).error;
  assert.equal(answer.status, 400, `${what}: ${JSON.stringify(answer.json)}`);
  assert.deepEqual([e?.code, e?.field, e?.message, e?.limit], ['invalid_request', 'password', 'the field "password" is required', undefined], what);
}

test('setup', async () => {
  await page.goto('/');
  await visible(byId('setup'));
  await typeSetupCodeIfAsked(page, program);
  await page.locator('#pw').fill(ADMIN_PASSWORD);
  await page.locator('#pw2').fill(ADMIN_PASSWORD);
  await page.locator('form button[type="submit"]').click();
  await visible(byId('start'));
  await clean('setup');
});

for (const engine of ['postgresql', 'mariadb'] as const) {
  test(`${engine}, for real: the password is required; the form asks for it before sending anything, the program refuses it missing or empty, and with it the connection opens`, async () => {
    assert.ok(fixture);
    const name = `Lab ${engine}`;
    await arrive();
    await page.goto('/');
    await visible(byId('start'));
    // The driver says the field is required: it is not marked optional.
    await fill(engine, name, '');
    assert.doesNotMatch(await byId('field-password').innerText(), /optional/, 'the password is not optional');
    const sent: string[] = [];
    const onRequest = (r: { method(): string; url(): string }) => {
      if (r.method() !== 'GET' && new URL(r.url()).pathname.startsWith('/api/v1/connections')) sent.push(`${r.method()} ${new URL(r.url()).pathname}`);
    };
    page.on('request', onRequest);
    await byId('conn-test').click();
    await textMatches(page.locator('#f-password-problem'), /^This field is needed\.$/);
    assert.equal(await page.locator('#f-password').getAttribute('aria-invalid'), 'true');
    await byId('conn-save').click();
    await textMatches(page.locator('#f-password-problem'), /^This field is needed\.$/);
    await page.waitForTimeout(500);
    assert.deepEqual(sent, [], 'neither the test nor the save was sent without the password');
    page.off('request', onRequest);

    // Typed, it tests, saves and opens.
    await page.locator('#f-password').fill(fixture.password);
    await byId('conn-test').click();
    await visible(byId('conn-test-ok'), 40_000);
    await byId('conn-save').click();
    await visible(byId('conn-note'));
    await onRow(name, 'open');
    await visible(byId('server'), 40_000);
    await page.getByTestId('ws-close').first().click();
    await page.getByTestId('server').waitFor({ state: 'detached' });

    // An edit keeps the saved password or takes another, and never removes it:
    // the program refuses "" as a missing password, and keeps the stored one.
    await onRow(name, 'edit');
    await visible(byId('secret-password-set'));
    assert.equal(await byId('secret-password-set').getByRole('button').count(), 1, 'Replace only: no way to remove a required password');
    const saved = ((await api('GET', '/api/v1/connections')).json as Array<{ id: string; name: string; version: number; values: Record<string, string> }>).find((c) => c.name === name)!;
    // What the program itself answers to the same connection without its
    // password, or with "": a test, a save and an edit, each refused.
    const drivers = (await api('GET', '/api/v1/drivers')).json as Array<{ id: string; form: Array<{ key: string; required: boolean }> }>;
    assert.equal(drivers.find((d) => d.id === engine)?.form.find((f) => f.key === 'password')?.required, true, 'the driver marks its password required');
    const values = saved.values;
    assertRequired(await api('POST', '/api/v1/connections/test', { driver: engine, values, secrets: {} }), 'a test without a password');
    assertRequired(await api('POST', '/api/v1/connections/test', { driver: engine, values, secrets: { password: '' } }), 'a test with ""');
    assertRequired(await api('POST', '/api/v1/connections', { name: 'none', driver: engine, values, secrets: {} }), 'a save without a password');
    assertRequired(await api('POST', '/api/v1/connections', { name: 'empty', driver: engine, values, secrets: { password: '' } }), 'a save with ""');
    assertRequired(await api('PUT', `/api/v1/connections/${saved.id}`, { name, driver: engine, values: saved.values, secrets: { password: '' }, version: saved.version }), 'an edit with ""');
    const one = await api('GET', `/api/v1/connections/${saved.id}`);
    assert.deepEqual((one.json as { secrets_set: string[] }).secrets_set, ['password'], 'the stored password stayed');
    await byId('conn-cancel').click();
    await byId('conn-form').waitFor({ state: 'detached' });
    await clean(`password required, ${engine}`);
  });
}

/**
 * Reshapes the saved connection named name as an older version saved it,
 * without a password: the list and the read of one say no secret is set.
 */
async function withoutPassword(name: string): Promise<() => Promise<void>> {
  const strip = (c: { name: string; secrets_set: string[] }) => (c.name === name ? { ...c, secrets_set: [] } : c);
  const list = async (route: Route) => {
    if (route.request().method() !== 'GET') return route.fallback();
    const res = await route.fetch();
    const body = (await res.json()) as Array<{ name: string; secrets_set: string[] }>;
    return route.fulfill({ response: res, json: body.map(strip) });
  };
  const one = async (route: Route) => {
    if (route.request().method() !== 'GET') return route.fallback();
    const res = await route.fetch();
    if (res.status() !== 200) return route.fulfill({ response: res });
    return route.fulfill({ response: res, json: strip((await res.json()) as { name: string; secrets_set: string[] }) });
  };
  await page.route('**/api/v1/connections', list);
  await page.route('**/api/v1/connections/*', one);
  return async () => {
    await page.unroute('**/api/v1/connections', list);
    await page.unroute('**/api/v1/connections/*', one);
  };
}

test('a connection an older version saved without a password (reshaped: it can no longer be made): its sign-in says a password is needed, and its edit asks for one from the start, a rename alone included', async () => {
  assert.ok(fixture);
  const name = 'Lab postgresql';
  await arrive();
  await ensureSaved('postgresql');
  await page.goto('/');
  await connections();
  await visible(row(name));
  const restore = await withoutPassword(name);
  // The drivers refuse a sign-in without a password before connecting, in these words.
  const open = (route: Route) =>
    route.fulfill({
      status: 422,
      contentType: 'application/json',
      body: JSON.stringify({ error: { code: 'no_password_check', position: -1, message: "no password was given. This tool signs in only with a password the server checks: the server's rule for this user, database and address (pg_hba.conf) must name scram-sha-256, md5 or password, and the role must have a password" } }),
    });
  await page.route('**/open', open);
  await page.reload();
  await onRow(name, 'open');
  await textMatches(byId('ws-open-failed'), /^A password is needed: this tool signs in to a database only with a password the database checks\./, 40_000);
  assert.match(await byId('ws-open-failed').innerText(), /Give the connection the database user’s password, then try again\./);
  const edit = await visible(byId('ws-edit'));
  assert.match((await edit.getAttribute('class')) ?? '', /btn-primary/, 'Edit is the way on');
  assert.equal(await byId('ws-try-again').count(), 0, 'trying again without a password cannot help');
  await bothLanguages('no-password-open', () => textMatches(byId('ws-open-failed'), /^Parola gerekli/));
  await page.unroute('**/open', open);

  // The edit says at the field that no password is saved, and why it is needed.
  await edit.click();
  await visible(byId('conn-form'));
  await textMatches(byId('secret-password-missing'), /^No password is saved for this connection\. Type the database user’s password: without it the connection cannot be saved, not even under a new name\.$/);
  assert.equal(await byId('secret-password-set').count(), 0);
  await visible(page.locator('#f-password[type="password"]'));
  await fourWays(page, 'no-password-edit', () => textMatches(byId('secret-password-missing'), /^Bu bağlantı için kayıtlı bir parola yok\./));
  // A rename alone is refused at the field, before anything is sent.
  const puts: string[] = [];
  const onPut = (r: { method(): string; url(): string }) => {
    if (r.method() === 'PUT') puts.push(r.url());
  };
  page.on('request', onPut);
  await page.locator('#conn-name').fill(`${name} (renamed)`);
  await byId('conn-save').click();
  await textMatches(page.locator('#f-password-problem'), /^This field is needed\.$/);
  await visible(byId('secret-password-missing'));
  await page.waitForTimeout(500);
  assert.deepEqual(puts, [], 'the rename was not sent without the password');
  await fourWays(page, 'no-password-rename', () => textMatches(page.locator('#f-password-problem'), /^Bu alan gerekli\.$/));
  page.off('request', onPut);
  // With the password typed, the edit goes to the program itself.
  await page.locator('#f-password').fill(fixture.password);
  const put = page.waitForResponse((r) => r.request().method() === 'PUT');
  await byId('conn-save').click();
  assert.equal((await put).status(), 200);
  await visible(byId('conn-note'));
  await restore();
  // The name back.
  await onRow(`${name} \\(renamed\\)`, 'edit');
  await visible(byId('secret-password-set'));
  await page.locator('#conn-name').fill(name);
  await byId('conn-save').click();
  await visible(byId('conn-note'));
  await clean('saved without a password');
});

test('the server let the sign-in through without checking the password (reshaped: the lab’s servers are not changed): the administrator’s, and no Edit', async () => {
  const name = 'Lab postgresql';
  await arrive();
  await ensureSaved('postgresql');
  await page.goto('/');
  await connections();
  await visible(byId('conn-row'));
  await page.route('**/open', (route) =>
    route.fulfill({
      status: 422,
      contentType: 'application/json',
      body: JSON.stringify({ error: { code: 'no_password_check', message: 'the server let the sign-in through without checking the password', position: -1 } }),
    }),
  );
  await onRow(name, 'open');
  await textMatches(byId('ws-open-failed'), /^The database let the sign-in through without checking the password\./, 40_000);
  const text = await byId('ws-open-failed').innerText();
  assert.match(text, /This tool signs in only where the database checks the password\. Ask the database’s administrator/);
  assert.match(text, /Whoever manages the users of this database server/, 'the administrator acts');
  assert.equal(await byId('ws-edit').count(), 0, 'an edit does not help');
  assert.match(text, /In the program’s own words|program's own words/, 'the words are the driver’s, not the database’s');
  await bothLanguages('no-password-check', () => textMatches(byId('ws-open-failed'), /^Veritabanı girişi parolayı denetlemeden kabul etti\./));
  await page.unroute('**/open');
  await page.goto('/');
  await visible(byId('start'));
  await clean('no password check');
});
