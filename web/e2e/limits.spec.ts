// The program's bounds, as the screens say them, checked in an installed
// browser against the real program and the lab's real PostgreSQL: eight large
// answers at once (429 too_many_answers), a full store of saved connections
// (409 store_full, with its bound and number), a value too long to be stored
// (400 invalid_request with the field and the bound), the administrator
// password too long (422 password_too_long with the bound), and a run stopped
// before anything ran (422 stopped), which spends a confirmation. Each test
// says whether the answer is the program's own or reshaped on its way to the
// page.
// Run with `npm run e2e`.

import assert from 'node:assert/strict';
import { after, afterEach, before, test } from 'node:test';

import { chromium, type Browser, type Page, type Request, type Response, type Route } from 'playwright-core';

import {
  cspViolations,
  expandPath,
  dropFixture,
  fourWays,
  leftovers,
  makeFixture,
  openBrowser,
  openConnectionsDoc,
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

const ADMIN_PASSWORD = `limits-${Math.random().toString(36).slice(2)}-admin-password`;

let program: Program;
let fixture: Fixture | null = null;
let g: Guarded;
let page: Page;
const helpers: Browser[] = [];

before(async () => {
  program = await startProgram('limits');
  fixture = makeFixture();
  pgAs(fixture, 'CREATE TABLE public.scratch (id integer);');
  g = await openBrowser(program, { locale: 'en-GB' });
  page = g.page;
});

after(async () => {
  try {
    for (const b of helpers) await b.close().catch(() => undefined);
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

/** A part of a page by its test id, outside the documents that are not shown. */
const byId = (id: string, p: Page = page) => shownId(p, id);

async function clean(label: string, expected: RegExp[] = [/status of 4\d\d/]) {
  const csp = await cspViolations(page);
  const left = g.problems.filter((p) => !expected.some((re) => re.test(p)));
  g.problems.length = 0;
  assert.deepEqual([...left, ...csp.map((c) => `CSP violation: ${c}`)], [], `after ${label}`);
}

/** A screenshot in English and one in Turkish of what the page shows now; the language goes back to English. */
async function bothLanguages(p: Page, name: string, turkish: () => Promise<unknown>) {
  await shot(p, `${name}-en`);
  await prefs(p, { lang: 'tr' });
  await turkish();
  await shot(p, `${name}-tr`);
  await prefs(p, { lang: 'en' });
}

const row = (p: Page, name: string) => p.getByTestId('conn-row').filter({ has: p.locator('.conn-name', { hasText: new RegExp(`^${name}$`) }) });

/** Shows a page's Connections document, opening it if it is not open. */
async function connectionsOf(p: Page) {
  if ((await shownId(p, 'connections').count()) === 0) await openConnectionsDoc(p);
}

/** Picks a saved connection's row in a page's Connections document and presses a toolbar button. */
async function onRow(p: Page, name: string, act: 'open' | 'edit') {
  await connectionsOf(p);
  await row(p, name).click();
  await shownId(p, `conn-${act}`).click();
}

/** Fills the PostgreSQL form, as a person types it. */
async function fillPg(p: Page, name: string, password: string) {
  assert.ok(fixture);
  await p.getByTestId('tree-add').click();
  await visible(p.getByTestId('conn-form'));
  await p.getByTestId('driver-postgresql').check();
  await p.locator('#conn-name').fill(name);
  await p.locator('#f-host').fill('127.0.0.1');
  await p.locator('#f-port').fill(PG_PORT);
  await p.locator('#f-tls').selectOption('encrypt');
  await p.locator('#f-user').fill(fixture.name);
  await p.locator('#f-database').fill(fixture.name);
  await p.locator('#f-password').fill(password);
}

/** The body the form sent when it saved a connection, as the program took it. */
let template: { driver: string; values: Record<string, string> } | null = null;

async function addPg(p: Page, name: string) {
  assert.ok(fixture);
  await fillPg(p, name, fixture.password);
  const sent = p.waitForRequest((r) => r.method() === 'POST' && new URL(r.url()).pathname === '/api/v1/connections');
  await p.getByTestId('conn-save').click();
  const body = (await sent).postDataJSON() as { driver: string; values: Record<string, string> };
  template = { driver: body.driver, values: body.values };
  await visible(p.getByTestId('conn-note'));
}

async function openConn(p: Page, name: string) {
  await onRow(p, name, 'open');
  await visible(p.getByTestId('server'), 40_000);
}

/** Expands the tree along a path; the last container is the place picked. */
const openTreePath = (p: Page, path: string[]) => expandPath(p, path);

/** Another window of the same browser, signed in as this one. */
async function window2(): Promise<Page> {
  const key = await page.evaluate(() => sessionStorage.getItem('cdm.key'));
  const other = await g.context.newPage();
  await other.addInitScript((k) => {
    if (k) sessionStorage.setItem('cdm.key', k);
  }, key);
  other.on('pageerror', (e) => g.problems.push(`other window, page error: ${e.message}`));
  other.on('dialog', (d) => {
    g.problems.push(`other window, browser dialog: ${d.type()}`);
    void d.dismiss();
  });
  await other.goto('/');
  await visible(other.getByTestId('start'));
  return other;
}

/** Sends a request from inside a page, as the page itself does: same origin, its cookie and its key. */
async function api(p: Page, method: string, path: string, body?: unknown): Promise<{ status: number; json: unknown }> {
  return p.evaluate(
    async ({ method, path, body }) => {
      const key = sessionStorage.getItem('cdm.key') ?? (window as unknown as { __key?: string }).__key ?? '';
      // As the page's own client: a changing request carries the JSON type, with a body or none.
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

// --- where each test starts ---------------------------------------------------
// Each test after the setup brings the page to what it needs by itself. When
// the test before it passed and left that, these do nothing; when it failed,
// the page is a new window of the same sign-in with nothing open (harness.ts,
// renewPage), and these put away what the failed test left running.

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

/** The consoles the busy test's scripts run on, until that test has stopped them. */
let running: { connId: string; consoles: string[] } | null = null;

/**
 * Puts away what a failed busy test left: its other windows, its helper
 * browsers, and the scripts that hold the program's large answers, which are
 * stopped (stopping is never refused); then waits until the program answers
 * again. Nothing is left when that test passed.
 */
async function ensureQuiet() {
  for (const p of g.context.pages()) if (p !== page) await p.close().catch(() => undefined);
  if (helpers.length === 0 && running === null) return;
  // The helper browsers first: their pages send a refused script again until it runs.
  for (const b of helpers.splice(0)) await b.close().catch(() => undefined);
  const left = running;
  running = null;
  for (const cid of left?.consoles ?? []) await api(page, 'POST', `/api/v1/connections/${left!.connId}/consoles/${cid}/stop`);
  const deadline = Date.now() + 60_000;
  while ((await api(page, 'GET', '/api/v1/connections')).status === 429) {
    assert.ok(Date.now() < deadline, 'the program answers again after the scripts were stopped');
    await new Promise((r) => setTimeout(r, 300));
  }
}

/** Deletes what a failed store_full test left of its bulk connections, so that the store is not full. */
async function ensureNoBulk() {
  const list = (await api(page, 'GET', '/api/v1/connections')).json as Array<{ id: string; name: string }>;
  for (const c of list.filter((x) => /^bulk \d{3}$/.test(x.name))) {
    const r = await api(page, 'DELETE', `/api/v1/connections/${c.id}`);
    assert.ok(r.status === 200 || r.status === 204, `deleted a bulk connection left behind: ${r.status}`);
  }
}

test('setup, and the connections the checks use', async () => {
  await page.goto('/');
  await visible(byId('setup'));
  await typeSetupCodeIfAsked(page, program);
  await page.locator('#pw').fill(ADMIN_PASSWORD);
  await page.locator('#pw2').fill(ADMIN_PASSWORD);
  // The administrator password refused as too long (reshaped: the page itself
  // refuses one past 1024 bytes before sending it): said at the field with the
  // number the answer carries, here one the page does not know.
  await page.route('**/api/v1/setup', (route) =>
    route.fulfill({ status: 422, contentType: 'application/json', body: JSON.stringify({ error: { code: 'password_too_long', message: 'the password must be at most 1000 bytes long', position: -1, field: 'password', limit: 1000 } }) }),
  );
  await page.locator('form button[type="submit"]').click();
  await textMatches(byId('pw-long'), /^The password may be at most 1000 bytes long: that is 1000 letters of the English alphabet/);
  assert.equal(await page.locator('#pw').getAttribute('aria-invalid'), 'true');
  assert.equal(await page.getByTestId('error').count(), 0, 'said at the field, not below the form');
  await page.unroute('**/api/v1/setup');
  await page.locator('form button[type="submit"]').click();
  await visible(byId('start'));
  await addPg(page, 'PG lab');
  await addPg(page, 'PG busy');
  await clean('setup');
});

// --- eight large answers at once, for real -----------------------------------

/**
 * Eight scripts that sleep, each on a console of its own, sent from two other
 * browsers signed in as the same person: a browser makes at most six requests
 * to one host at once, and the person's own windows must stay free. Each
 * script is sent again while the program refuses it, until all eight run.
 */
async function sleepers(connId: string, database: string, script: string): Promise<{ pages: Page[]; consoles: string[][] }> {
  const state = await g.context.storageState();
  const key = await page.evaluate(() => sessionStorage.getItem('cdm.key') ?? '');
  const pages: Page[] = [];
  const consoles: string[][] = [];
  // Kept as they are made: a test that fails on the way still has them stopped (ensureQuiet).
  const kept: { connId: string; consoles: string[] } = { connId, consoles: [] };
  running = kept;
  for (let i = 0; i < 2; i++) {
    const b = await chromium.launch({ channel: process.env.CDM_WEB_BROWSER ?? 'msedge', headless: true });
    helpers.push(b);
    const ctx = await b.newContext({ storageState: state, baseURL: program.base });
    const p = await ctx.newPage();
    // Any page of the program's own origin: the requests are the page's own.
    await p.goto('/api/v1/none');
    await p.evaluate((k) => ((window as unknown as { __key: string }).__key = k), key);
    const opened = await api(p, 'POST', `/api/v1/connections/${connId}/open`);
    assert.equal(opened.status, 200, `the helper opens the connection: ${JSON.stringify(opened.json)}`);
    const mine: string[] = [];
    for (let j = 0; j < 4; j++) {
      const made = await api(p, 'POST', `/api/v1/connections/${connId}/consoles`, { path: [database] });
      assert.equal(made.status, 201, `a console: ${JSON.stringify(made.json)}`);
      mine.push((made.json as { console: string }).console);
      kept.consoles.push((made.json as { console: string }).console);
    }
    await p.evaluate(
      ({ connId, mine, script }) => {
        const w = window as unknown as { __key: string; __done: Record<string, number> };
        w.__done = {};
        const go = async (cid: string) => {
          for (let n = 0; n < 600; n++) {
            const res = await fetch(`/api/v1/connections/${connId}/consoles/${cid}/run`, {
              method: 'POST',
              headers: { 'Content-Type': 'application/json', 'X-CDM-Request': '1', 'X-CDM-Key': w.__key },
              body: JSON.stringify({ script }),
            });
            if (res.status !== 429) {
              w.__done[cid] = res.status;
              return;
            }
            await new Promise((r) => setTimeout(r, 200));
          }
        };
        for (const cid of mine) void go(cid);
      },
      { connId, mine, script },
    );
    pages.push(p);
    consoles.push(mine);
  }
  // Full when the program refuses one more large answer three times in a row.
  let refused = 0;
  const deadline = Date.now() + 30_000;
  while (refused < 3) {
    assert.ok(Date.now() < deadline, 'the eight scripts never filled the program’s eight large answers');
    const probe = await api(pages[0]!, 'GET', '/api/v1/connections');
    refused = probe.status === 429 ? refused + 1 : 0;
    await new Promise((r) => setTimeout(r, 300));
  }
  return { pages, consoles };
}

test('too_many_answers, for real: what the person asked is answered with the refusal at that place; the lists keep what they show and say it after three', async () => {
  assert.ok(fixture);
  const db = fixture.name;
  // The connections are the setup's.
  await arrive();
  await ensureQuiet();
  const list = (await api(page, 'GET', '/api/v1/connections')).json as Array<{ id: string; name: string }>;
  const busyId = list.find((c) => c.name === 'PG busy')!.id;

  // The person's windows, each showing what refreshes by itself, before the program is busy.
  await openConn(page, 'PG lab');
  await openTreePath(page, [db, 'public']);
  await visible(page.locator(`[data-testid="tree-relation"][data-name="scratch"]`));
  let token = '';
  let runPath = '';
  /** The answers to the page's own runs that carried a confirmation (not this spec's own). */
  const confirmedRuns: number[] = [];
  const onResponse = async (r: Response) => {
    if (!/\/consoles\/[^/]+\/run$/.test(new URL(r.url()).pathname)) return;
    // The page's own client asks for JSON; this spec's own requests (api) do not.
    const own = r.request().headers()['accept'] === 'application/json';
    if (own && (r.request().postDataJSON() as { confirmation?: string } | null)?.confirmation) confirmedRuns.push(r.status());
    if (r.status() !== 409) return;
    const body = (await r.json().catch(() => null)) as { confirmation?: string } | null;
    if (body?.confirmation) token = body.confirmation;
  };
  const onRequest = (r: Request) => {
    const path = new URL(r.url()).pathname;
    if (r.method() === 'POST' && /\/consoles\/[^/]+\/run$/.test(path)) runPath = path;
  };
  page.on('response', onResponse);
  page.on('request', onRequest);
  await toConsole(page);
  await byId('sql-area').fill('DELETE FROM public.scratch');
  await byId('sql-run').click();
  await visible(byId('sql-confirm'));
  assert.ok(token && runPath, 'the window’s token and its console are known');

  const activityWindow = await window2();
  await openConn(activityWindow, 'PG lab');
  await toActivity(activityWindow);
  await visible(byId('activity-view', activityWindow));
  await visible(activityWindow.locator('[data-testid="activity"], [data-testid="activity-empty"]'));
  const listWindow = await window2();
  await connectionsOf(listWindow);
  await visible(byId('conn-row', listWindow));

  const started = Date.now();
  const step = (what: string) => console.log(`# ${Math.round((Date.now() - started) / 1000)} s: ${what}`);
  const busy = await sleepers(busyId, db, 'SELECT pg_sleep(50); SELECT pg_sleep(50); SELECT pg_sleep(50)');

  step('the program is busy');
  // Confirm, refused: nothing ran, the script stays, and the page sends nothing again.
  await byId('sql-confirm').getByTestId('confirm-yes').click();
  await textMatches(byId('sql-refused'), /^Nothing ran: what you confirmed was refused, because the program is already making eight large answers\./);
  assert.equal(await byId('sql-failed').count(), 0, 'not shown as a failure of the database');
  assert.equal(await byId('sql-area').inputValue(), 'DELETE FROM public.scratch', 'the script stays in the text area');
  assert.match(await byId('sql-refused').innerText(), /the program asks you again before anything that removes data/);
  await bothLanguages(page, 'busy-confirm-refused', () => textMatches(byId('sql-refused'), /^Hiçbir şey çalışmadı: onayladığınız SQL reddedildi/));

  // The page's check before the run reads the one connection, which is not
  // among the eight large answers, so the confirmed run itself was sent, once,
  // and the program refused it.
  assert.deepEqual(confirmedRuns, [429], 'the confirmed run reached the program once and was refused there');
  // What the program does with the token of a confirmed run it refuses: sent
  // again here while the program is still busy, as the page never does.
  const refusedRun = await api(page, 'POST', runPath, { script: 'DELETE FROM public.scratch', confirmation: token });
  assert.equal(refusedRun.status, 429, `the confirmed run itself is refused too: ${JSON.stringify(refusedRun.json)}`);
  assert.equal((refusedRun.json as { error: { code: string } }).error.code, 'too_many_answers');

  // Run, refused.
  await byId('sql-area').fill('SELECT 1');
  await byId('sql-run').click();
  await textMatches(byId('sql-refused'), /^Nothing ran: the program is already making eight large answers\./);
  assert.equal(await byId('sql-area').inputValue(), 'SELECT 1');
  assert.match(await byId('sql-refused').innerText(), /stop SQL that runs in an SQL tab, then press Run again/);
  await bothLanguages(page, 'busy-run-refused', () => textMatches(byId('sql-refused'), /^Hiçbir şey çalışmadı: program zaten sekiz büyük yanıt hazırlıyor\./));
  await page.waitForTimeout(1500);
  assert.equal(await byId('sql-refused').count(), 1, 'a refused Run is never sent again by itself');

  // A table opened: the refusal at the table, with Try again.
  await page.locator(`[data-testid="tree-relation"][data-name="scratch"]`).dblclick();
  await textMatches(byId('describe-failed'), /^The program is already making eight large answers\./);
  assert.match(await byId('describe-failed').innerText(), /Wait for one of them to end, or stop SQL that runs in an SQL tab, then try again\./);
  await visible(byId('describe-failed').getByRole('button', { name: 'Try again' }));
  await byId('grid-loading').waitFor({ state: 'detached' });
  assert.equal(await byId('grid-failed').count(), 0, 'the page refused alike is not said twice');
  assert.equal(await byId('count-failed').count(), 0, 'the estimate the page asked by itself says nothing');
  // A count is not among the large answers, and the check before it reads the
  // one connection, which is not either: it may be answered while the program
  // is busy, or its button stays.
  await visible(page.locator('[data-testid="doc"]:not([hidden])').locator('[data-testid="count-exact-button"], [data-testid="count-exact"], [data-testid="count-estimate"]'));
  await bothLanguages(page, 'busy-table-refused', () => textMatches(byId('describe-failed'), /^Program zaten sekiz büyük yanıt hazırlıyor\./));

  // The connections screen opened: the refusal, with Try again.
  const fresh = await g.context.newPage();
  const key = await page.evaluate(() => sessionStorage.getItem('cdm.key'));
  await fresh.addInitScript((k) => {
    if (k) sessionStorage.setItem('cdm.key', k);
  }, key);
  await fresh.goto('/');
  await visible(byId('start', fresh));
  await openConnectionsDoc(fresh);
  await textMatches(byId('connections', fresh).getByTestId('error'), /^The program is already making eight large answers\./);
  await visible(byId('connections', fresh).getByRole('button', { name: 'Try again' }));
  await bothLanguages(fresh, 'busy-connections-refused', () => textMatches(byId('connections', fresh).getByTestId('error'), /^Program zaten sekiz büyük yanıt hazırlıyor\./));
  await fresh.close();

  step('the person’s requests were refused');
  // The lists' own refreshes: what is shown stays, with no error; after three
  // refusals in a row the list says that the program is busy.
  await textMatches(byId('activity-busy', activityWindow), /^The list shown is from \d\d:\d\d:\d\d: the program is busy with large answers, so it could not be read again\. It is asked again at every refresh\.$/, 30_000);
  assert.equal(await byId('activity-failed', activityWindow).count(), 0, 'no error replaces the list');
  await visible(activityWindow.locator('[data-testid="activity"], [data-testid="activity-empty"]'));
  await bothLanguages(activityWindow, 'busy-activity-list', () => textMatches(byId('activity-busy', activityWindow), /^Gösterilen liste saat \d\d:\d\d:\d\d itibarıyla: program büyük yanıtlarla meşgul/));

  step('the activity list says it is busy');
  await textMatches(byId('conn-busy', listWindow), /^The list shown is from \d\d:\d\d:\d\d: the program is busy with large answers/, 120_000);
  assert.equal(await byId('connections', listWindow).getByTestId('error').count(), 0, 'no error replaces the list');
  assert.ok((await byId('conn-row', listWindow).count()) >= 2, 'the list stays');
  await bothLanguages(listWindow, 'busy-connections-list', () => textMatches(byId('conn-busy', listWindow), /^Gösterilen liste saat/));

  step('the connection list says it is busy');
  await textMatches(byId('tree-busy'), /^The lists shown could not be read again: the program is busy with large answers\./, 120_000);
  await visible(page.locator(`[data-testid="tree-relation"][data-name="scratch"]`));
  assert.equal(await byId('tree-failed').count(), 0, 'no error replaces the tree');
  assert.equal(await byId('tree-busy').count(), 1, 'said once for the whole tree');
  await bothLanguages(page, 'busy-tree', () => textMatches(byId('tree-busy'), /^Gösterilen listeler yeniden okunamadı/));
  assert.ok(Date.now() - started < 150_000, 'all of it was seen while the scripts slept');

  step('the tree says it is busy');
  // The scripts stop (stopping is never refused), and the program answers again.
  for (let i = 0; i < busy.pages.length; i++) {
    for (const cid of busy.consoles[i]!) {
      const stopped = await api(busy.pages[i]!, 'POST', `/api/v1/connections/${busyId}/consoles/${cid}/stop`);
      assert.ok(stopped.status === 200 || stopped.status === 204, `stopping is never refused: ${stopped.status}`);
    }
  }
  for (const p of busy.pages) {
    const deadline = Date.now() + 30_000;
    while (Object.keys(await p.evaluate(() => (window as unknown as { __done: Record<string, number> }).__done)).length < 4) {
      assert.ok(Date.now() < deadline, 'the scripts ended after Stop');
      await new Promise((r) => setTimeout(r, 250));
    }
  }
  for (const b of helpers.splice(0)) await b.close();
  running = null;

  // The token of the refused confirmed run, sent again now: what the program does with it.
  const again = await api(page, 'POST', runPath, { script: 'DELETE FROM public.scratch', confirmation: token });
  console.log(`# observed: the confirmed run refused with 429 and sent again with the same token answers ${again.status}`);
  assert.equal(again.status, 200, `the refusal left the token valid: ${JSON.stringify(again.json)}`);

  // The page itself never sends the token again: its next Run is asked about anew.
  await toConsole(page);
  await byId('sql-area').fill('DELETE FROM public.scratch');
  await byId('sql-run').click();
  await visible(byId('sql-confirm'));
  assert.deepEqual(confirmedRuns, [429], 'the page sent no token again');
  await page.keyboard.press('Escape');
  await byId('sql-confirm').waitFor({ state: 'detached' });

  // The activity list reads again, and says no more that it is busy.
  await byId('activity-busy', activityWindow).waitFor({ state: 'detached', timeout: 15_000 });
  page.off('response', onResponse);
  page.off('request', onRequest);
  await activityWindow.close();
  await listWindow.close();
  await clean('too_many_answers', [/status of 4\d\d/, /status of 429/]);
});

// --- a run stopped before anything ran (reshaped) ----------------------------

const STOPPED = { status: 422, contentType: 'application/json', body: JSON.stringify({ error: { code: 'stopped', message: 'the script was stopped before it ran', position: -1 } }) };

test('stopped before anything ran (the answer reshaped: the moment cannot be reached on purpose): said plainly, neither a failure nor a run with results; a confirmed run so stopped spends what was confirmed', async () => {
  // The program answers this only when a run is stopped while it asks the
  // server where the statements would run, a question of milliseconds.
  await arrive();
  await ensureQuiet();
  await page.goto('/');
  await openConn(page, 'PG lab');
  await page.route('**/run', (route) => route.fulfill(STOPPED));
  await toConsole(page);
  await byId('sql-area').fill('DELETE FROM public.scratch');
  await byId('sql-run').click();
  await textMatches(byId('sql-stopped-before'), /^Stopped before anything ran: none of your SQL ran\./);
  assert.equal(await byId('sql-failed').count(), 0, 'not a failure');
  assert.equal(await byId('sql-results').count(), 0, 'no results');
  assert.equal(await byId('sql-stopped-before').getAttribute('data-guidance'), 'neutral');
  assert.equal(await byId('sql-confirm-spent').count(), 0, 'nothing was confirmed, so nothing is said of a confirmation');
  await bothLanguages(page, 'stopped-before', () => textMatches(byId('sql-stopped-before'), /^Hiçbir şey çalışmadan durduruldu/));
  await page.unroute('**/run');

  // A confirmed run: the program asks for real; only the answer to the run
  // that carries the confirmation is reshaped. The program spends the token
  // once its console takes that run, whatever becomes of it
  // (internal/core/work/console.go, begin), and the page never sends it again.
  const tokens: string[] = [];
  const onRun = (r: Request) => {
    if (r.method() !== 'POST' || !r.url().endsWith('/run')) return;
    const c = (r.postDataJSON() as { confirmation?: string } | null)?.confirmation;
    if (c) tokens.push(c);
  };
  page.on('request', onRun);
  await byId('sql-run').click();
  await visible(byId('sql-confirm'));
  await page.route('**/run', (route) => ((route.request().postDataJSON() as { confirmation?: string } | null)?.confirmation ? route.fulfill(STOPPED) : route.fallback()));
  await byId('sql-confirm').getByTestId('confirm-yes').click();
  await textMatches(byId('sql-stopped-before'), /^Stopped before anything ran: none of your SQL ran\./);
  await textMatches(byId('sql-confirm-spent'), /^What you confirmed is not used again\. When you press Run again, the program asks you again before anything that removes data\.$/);
  assert.equal(tokens.length, 1);
  await fourWays(page, 'confirm-spent', () => textMatches(byId('sql-confirm-spent'), /^Onayladığınız SQL yeniden kullanılmaz\. Yeniden Çalıştır’a bastığınızda program, veri silen bir şeyden önce size yeniden sorar\.$/));
  await page.unroute('**/run');
  // Run again: sent without the token; the program itself asks again.
  const next = page.waitForRequest((r) => r.method() === 'POST' && r.url().endsWith('/run'));
  await byId('sql-run').click();
  assert.equal(((await next).postDataJSON() as { confirmation?: string }).confirmation, undefined, 'the next Run carries no token');
  await visible(byId('sql-confirm'));
  assert.equal(await byId('sql-confirm-spent').count(), 0, 'the note goes with the new run');
  assert.equal(tokens.length, 1, 'the spent token was sent once, never again');
  await page.keyboard.press('Escape');
  await byId('sql-confirm').waitFor({ state: 'detached' });
  page.off('request', onRun);
  await page.getByTestId('ws-close').first().click();
  await page.getByTestId('server').waitFor({ state: 'detached' });
  await clean('stopped');
});

// --- a full store, for real --------------------------------------------------

test('store_full, for real: the 201st connection is refused beside Save, with the bound and the number the answer names and what to do; what was typed stays', async () => {
  // The template is the setup's.
  assert.ok(fixture && template);
  await arrive();
  await ensureQuiet();
  await page.goto('/');
  await connectionsOf(page);
  await visible(byId('conn-row'));
  const have = ((await api(page, 'GET', '/api/v1/connections')).json as unknown[]).length;
  const made: string[] = [];
  // Each with its password: the program refuses a connection without one.
  const secrets = { password: fixture.password };
  for (let i = have; i < 200; i++) {
    const r = await api(page, 'POST', '/api/v1/connections', { name: `bulk ${String(i).padStart(3, '0')}`, driver: template.driver, values: template.values, secrets });
    assert.ok(r.status === 200 || r.status === 201, `saved ${i}: ${r.status} ${JSON.stringify(r.json)}`);
    made.push((r.json as { id: string }).id);
  }
  const refused = await api(page, 'POST', '/api/v1/connections', { name: 'one too many', driver: template.driver, values: template.values, secrets });
  assert.equal(refused.status, 409);
  const e = (refused.json as { error: { code: string; bound?: string; limit?: number } }).error;
  assert.deepEqual([e.code, e.bound, e.limit], ['store_full', 'count', 200], 'the answer names its bound and number');

  await page.reload();
  await connectionsOf(page);
  await visible(byId('conn-row'));
  await fillPg(page, 'The 201st', fixture.password);
  await byId('conn-save').click();
  await textMatches(byId('conn-store-full'), /^This connection cannot be saved: 200 connections are saved already, the most the program keeps\./);
  assert.match(await byId('conn-store-full').innerText(), /Delete a saved connection you no longer use from the list of connections, then save this one again\. What you typed stays in this form until you leave it\./);
  assert.equal(await page.locator('#conn-name').inputValue(), 'The 201st', 'what was typed stays');
  assert.equal(await page.locator('#f-host').inputValue(), '127.0.0.1');
  assert.equal(await byId('conn-save-failed').count(), 0, 'said once, beside Save');
  await byId('conn-store-full').locator('.guide-action, .guide-rows').last().scrollIntoViewIfNeeded();
  await fourWays(page, 'store-full-count', () => textMatches(byId('conn-store-full'), /^Bu bağlantı kaydedilemiyor: zaten 200 bağlantı kayıtlı/));

  // The size, as the program words it (reshaped: the store's 16 MiB cannot be
  // filled from a form): the number said is the answer's, not the page's.
  const full = (error: object) => (route: Route) =>
    route.request().method() === 'POST' ? route.fulfill({ status: 409, contentType: 'application/json', body: JSON.stringify({ error: { message: 'x', position: -1, ...error } }) }) : route.fallback();
  await page.route('**/api/v1/connections', full({ code: 'store_full', bound: 'size', limit: 12 << 20 }));
  await byId('conn-save').click();
  await textMatches(byId('conn-store-full'), /^This connection cannot be saved: with it, the saved connections together would take more than 12 MiB, the most the program keeps\./);
  await fourWays(page, 'store-full-size', () => textMatches(byId('conn-store-full'), /toplam 12 MiB’ı aşar/));
  await page.unroute('**/api/v1/connections');
  // An answer that names no bound (an older program's): both bounds, as the page knows them.
  await page.route('**/api/v1/connections', full({ code: 'store_full' }));
  await byId('conn-save').click();
  await textMatches(byId('conn-store-full'), /^This connection cannot be saved: the program keeps at most 200 connections, and at most 16 MiB of them together/);
  await page.unroute('**/api/v1/connections');

  for (const id of made) {
    const r = await api(page, 'DELETE', `/api/v1/connections/${id}`);
    assert.ok(r.status === 200 || r.status === 204, `deleted: ${r.status}`);
  }
  assert.equal(((await api(page, 'GET', '/api/v1/connections')).json as unknown[]).length, have);
  await page.goto('/');
  await connectionsOf(page);
  await visible(byId('conn-row'));
  await clean('store_full');
});

// --- a value too long ----------------------------------------------------------

const refuse = (status: number, error: object) => (route: Route) =>
  route.request().method() === 'POST' ? route.fulfill({ status, contentType: 'application/json', body: JSON.stringify({ error: { position: -1, ...error } }) }) : route.fallback();

test('a value too long, for real: said at the field the answer names, with the bound the answer carries', async () => {
  assert.ok(fixture);
  await arrive();
  await ensureQuiet();
  await ensureNoBulk();
  await page.goto('/');
  await connectionsOf(page);
  await visible(byId('conn-row'));
  await fillPg(page, 'Too long', fixture.password);
  await page.locator('#f-host').fill('h'.repeat(1025));
  const sent = page.waitForResponse((r) => r.request().method() === 'POST' && new URL(r.url()).pathname === '/api/v1/connections');
  await byId('conn-save').click();
  const answer = (await (await sent).json()) as { error: { code: string; field?: string; limit?: number } };
  assert.deepEqual([answer.error.code, answer.error.field, answer.error.limit], ['invalid_request', 'host', 1024], 'the program’s own answer');
  await textMatches(page.locator('#f-host-problem'), /^This value is too long to be saved: it may be at most 1,024 bytes, and a letter outside A–Z, such as ş or é, takes 2 bytes or more\. Shorten it\.$/);
  assert.equal(await page.locator('#f-host').getAttribute('aria-invalid'), 'true');
  assert.equal(await page.locator('#f-host').inputValue(), 'h'.repeat(1025), 'what was typed stays');
  assert.equal(await byId('conn-save-failed').count(), 0);
  await fourWays(page, 'too-long-host', () => textMatches(page.locator('#f-host-problem'), /en fazla 1\.024 bayt olabilir/));

  // The password, past its own bound of 4096 bytes.
  await page.locator('#f-host').fill('127.0.0.1');
  await page.locator('#f-password').fill('p'.repeat(4097));
  await byId('conn-save').click();
  await textMatches(page.locator('#f-password-problem'), /^This value is too long to be saved: it may be at most 4,096 bytes/);
  assert.equal(await page.locator('#f-host-problem').count(), 0, 'the host is no longer said to be too long');
  await page.locator('#f-password').fill(fixture.password);

  // The connection too long as a whole (reshaped: the form cannot reach 64 KiB), with its bound.
  await page.route('**/api/v1/connections', refuse(400, { code: 'invalid_request', message: 'the connection, as it would be stored, is longer than 64 KiB; shorten its values', limit: 65536 }));
  await byId('conn-save').click();
  await textMatches(byId('conn-record-too-long'), /^This connection cannot be saved: its values together are too long, more than 65,536 bytes\.Next step/);
  assert.equal(await page.locator('.field-problem').count(), 0, 'no field is blamed');
  await byId('conn-record-too-long').locator('.guide-action, .guide-rows').last().scrollIntoViewIfNeeded();
  await fourWays(page, 'record-too-long', () => textMatches(byId('conn-record-too-long'), /^Bu bağlantı kaydedilemiyor: değerleri birlikte çok uzun, 65\.536 bayttan fazla\./));
  await page.unroute('**/api/v1/connections');

  // An invalid_request without a limit is not about a length (reshaped, in the
  // program's words for more values than a connection holds): explained below
  // the form in the program's words; nothing is called too long.
  await page.route('**/api/v1/connections', refuse(400, { code: 'invalid_request', message: 'the connection holds more than 64 values and secrets' }));
  await byId('conn-save').click();
  await textMatches(byId('conn-save-failed'), /^The program did not accept what this page sent\./);
  assert.match(await byId('conn-save-failed').innerText(), /the connection holds more than 64 values and secrets/);
  assert.equal(await byId('conn-record-too-long').count(), 0, 'not called too long');
  assert.equal(await page.locator('.field-problem').count(), 0, 'no field is blamed');
  await page.unroute('**/api/v1/connections');
  await page.goto('/');
  await connectionsOf(page);
  await visible(byId('conn-row'));
  assert.equal(await row(page, 'Too long').count(), 0, 'nothing was saved');
  await clean('too long');
});

test('a saved password longer than this version saves (the answer reshaped: an older version’s store cannot be made here): the field asks for it again with the bound, and Save with it typed goes through for real', async () => {
  assert.ok(fixture);
  // 'PG lab' is the setup's; only this test renames it, and it sets the name back.
  await arrive();
  await ensureQuiet();
  await page.goto('/');
  await onRow(page, 'PG lab', 'edit');
  await visible(byId('secret-password-set'));
  // The password is required: the form offers to replace it, never to remove it.
  assert.equal(await byId('secret-password-set').getByRole('button').count(), 1, 'Replace only');
  const keep = (route: Route) => {
    const r = route.request();
    if (r.method() !== 'PUT' || (r.postDataJSON() as { secrets?: Record<string, string> }).secrets?.password !== undefined) return route.fallback();
    return route.fulfill({
      status: 400,
      contentType: 'application/json',
      body: JSON.stringify({ error: { code: 'invalid_request', position: -1, field: 'password', limit: 4096, message: 'the field "password" holds a stored secret longer than 4096 bytes, which this version no longer saves; type it again, at most 4096 bytes' } }),
    });
  };
  await page.route('**/api/v1/connections/*', keep);
  await page.locator('#conn-name').fill('PG lab (renamed)');
  await byId('conn-save').click();
  await textMatches(page.locator('#f-password-problem'), /^The saved password is longer than 4,096 bytes, which this version of the program no longer saves\. Type the password again, at most 4,096 bytes, then save\.$/);
  assert.equal(await byId('secret-password-set').count(), 0, 'no longer said to be kept');
  await visible(page.locator('#f-password[type="password"]'));
  // The field's one button is the show-what-I-type switch; none offers to keep.
  assert.equal(await byId('field-password').getByRole('button', { name: /Keep the saved one/ }).count(), 0, 'the refused stored password is no longer offered to keep');
  assert.deepEqual(await byId('field-password').getByRole('button').evaluateAll((b) => b.map((x) => x.getAttribute('data-testid'))), ['secret-show']);
  assert.equal(await byId('conn-save-failed').count(), 0, 'said at the field, once');
  await fourWays(page, 'stored-too-long', () => textMatches(page.locator('#f-password-problem'), /^Kayıtlı parola 4\.096 bayttan uzun/));
  // Typed again, the edit goes to the program itself.
  await page.locator('#f-password').fill(fixture.password);
  const put = page.waitForResponse((r) => r.request().method() === 'PUT');
  await byId('conn-save').click();
  assert.equal((await put).status(), 200);
  await visible(byId('conn-note'));
  await page.unroute('**/api/v1/connections/*');
  // The name back, for nothing else depends on it.
  await onRow(page, 'PG lab \\(renamed\\)', 'edit');
  await visible(byId('secret-password-set'));
  await page.locator('#conn-name').fill('PG lab');
  await byId('conn-save').click();
  await visible(byId('conn-note'));
  await clean('stored secret too long');
});
