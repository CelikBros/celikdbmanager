// An object's structure on the screens, checked in an installed browser
// against the real program and the lab's real PostgreSQL and MariaDB: the
// tree's groups come from the engine's kinds with their counts (a group the
// engine has and that holds nothing is there, quiet); an object's document
// has a tab for each section its outline names, each a dense grid whose
// columns are the driver's; a reference opens the object it names; a part
// picked in the tree shows its tab; the columns say their keys, identity,
// generation, collation and character set; the properties say what is known
// and why a value is missing; an object another session holds says so, with
// Try again, and reads after. Run with `npm run e2e`.

import assert from 'node:assert/strict';
import { after, afterEach, before, test } from 'node:test';

import type { Locator, Page, Request, Route } from 'playwright-core';

import {
  connAct,
  css,
  cspViolations,
  current,
  dropFixture,
  expandPath,
  inBackground,
  labUntil,
  labValue,
  leftovers,
  makeFixture,
  mariadbIn,
  makeSecondUser,
  MARIADB_PORT,
  openBrowser,
  PG_PORT,
  pgAs,
  prefs,
  renewPage,
  shot,
  shownId,
  startProgram,
  textMatches,
  typeSetupCodeIfAsked,
  visible,
  type Fixture,
  type Guarded,
  type Program,
} from './harness.ts';

const ADMIN_PASSWORD = `structure-${Math.random().toString(36).slice(2)}-admin-password`;

let program: Program;
let fixture: Fixture | null = null;
let g: Guarded;
let page: Page;

interface Engine {
  label: string;
  conn: string;
  /** Where the tables are. */
  home: (f: Fixture) => string[];
  /** A table's place and name as a reference cell says it. */
  said: (name: string) => string;
  /** The routine's name as the tree lists it. */
  fn: string;
}

const PG: Engine = { label: 'PostgreSQL', conn: 'PG lab', home: (f) => [f.name, 'public'], said: (n) => `public.${n}`, fn: 'add_one(integer)' };
const MDB: Engine = { label: 'MariaDB', conn: 'Lab MariaDB', home: (f) => [f.name], said: (n) => n, fn: 'add_one' };

before(async () => {
  program = await startProgram('structure');
  fixture = makeFixture();
  pgAs(
    fixture,
    `CREATE TABLE public.customers (id integer PRIMARY KEY, email text UNIQUE, name text COLLATE "C");
CREATE TABLE public.orders (
  id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  customer_id integer NOT NULL REFERENCES public.customers (id) ON DELETE CASCADE,
  qty integer,
  price numeric,
  total numeric GENERATED ALWAYS AS (qty * price) STORED,
  CONSTRAINT qty_positive CHECK (qty > 0)
);
CREATE INDEX orders_customer_idx ON public.orders (customer_id) INCLUDE (qty) WHERE qty > 1;
CREATE SEQUENCE public.counter;
CREATE FUNCTION public.add_one(i integer) RETURNS integer LANGUAGE sql AS 'SELECT i + 1';
CREATE PROCEDURE public.noop() LANGUAGE sql AS 'SELECT 1';
CREATE MATERIALIZED VIEW public.order_totals AS SELECT customer_id, count(*) AS n FROM public.orders GROUP BY customer_id;
CREATE TABLE public.locked_one (id integer PRIMARY KEY, v integer, CONSTRAINT v_positive CHECK (v > 0));
CREATE INDEX locked_one_v ON public.locked_one (v);
INSERT INTO public.customers VALUES (1, 'a@example.invalid', 'A');
INSERT INTO public.orders (customer_id, qty, price) VALUES (1, 2, 3.5);
ANALYZE public.orders;`,
  );
  mariadbIn(
    fixture,
    `CREATE TABLE customers (id INT PRIMARY KEY, email VARCHAR(100) UNIQUE, name VARCHAR(50) CHARACTER SET latin1 COLLATE latin1_swedish_ci) ENGINE=InnoDB;
CREATE TABLE orders (
  id INT AUTO_INCREMENT PRIMARY KEY,
  customer_id INT NOT NULL,
  qty INT,
  price DECIMAL(10,2),
  total DECIMAL(12,2) AS (qty * price) STORED,
  KEY orders_customer_idx (customer_id),
  CONSTRAINT fk_customer FOREIGN KEY (customer_id) REFERENCES customers (id) ON DELETE CASCADE,
  CONSTRAINT qty_positive CHECK (qty > 0)
) ENGINE=InnoDB;
CREATE SEQUENCE counter;
CREATE FUNCTION add_one(i INT) RETURNS INT DETERMINISTIC RETURN i + 1;
CREATE PROCEDURE noop() SELECT 1;
CREATE TABLE slow (id INT PRIMARY KEY) ENGINE=InnoDB;
INSERT INTO customers VALUES (1, 'a@example.invalid', 'A');
INSERT INTO orders (customer_id, qty, price) VALUES (1, 2, 3.5);`,
  );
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

// A failed test leaves a picture of where it stopped and a new window of the
// same sign-in for the next one (harness.ts, renewPage), in English, the
// device's look and the dense layout: the browser keeps those choices for
// every window, and a test that failed while it showed Turkish, the dark look
// or the roomy layout would leave them.
// Every test after the setup opens its connection itself (openConnection).
afterEach(async (t) => {
  if (t.passed) return;
  await shot(page, `failed-${t.name.slice(0, 48).replace(/[^A-Za-z0-9]+/g, '-')}`).catch(() => undefined);
  page = await renewPage(g);
  const now = await page.evaluate(() => ({ lang: document.documentElement.getAttribute('lang'), density: document.documentElement.getAttribute('data-density'), look: localStorage.getItem('cdm.look') }));
  if (now.lang !== 'en' || now.density !== 'dense' || now.look !== null) await prefs(page, { lang: 'en', density: 'dense', look: 'device' });
});

const byId = (id: string) => shownId(page, id);
const inDoc = (selector: string) => current(page).locator(selector);

async function clean(label: string, expected: RegExp[] = []) {
  const csp = await cspViolations(page);
  const left = g.problems.filter((p) => !expected.some((re) => re.test(p)));
  g.problems.length = 0;
  assert.deepEqual([...left, ...csp.map((c) => `CSP violation: ${c}`)], [], `after ${label}`);
}

async function addConnection(driver: 'postgresql' | 'mariadb', name: string) {
  assert.ok(fixture);
  await byId('tree-add').click();
  await visible(byId('conn-form'));
  await byId(`driver-${driver}`).check();
  await page.locator('#conn-name').fill(name);
  await page.locator('#f-host').fill('127.0.0.1');
  await page.locator('#f-port').fill(driver === 'postgresql' ? PG_PORT : MARIADB_PORT);
  await page.locator('#f-tls').selectOption('encrypt');
  await page.locator('#f-user').fill(fixture.name);
  if (driver === 'postgresql') await page.locator('#f-database').fill(fixture.name);
  await page.locator('#f-password').fill(fixture.password);
  await byId('conn-save').click();
  await visible(byId('conn-note'));
}

/** Opens a connection and expands the tree to its tables. */
async function openConnection(e: Engine) {
  assert.ok(fixture);
  if ((await byId('ws-close').count()) > 0) await closeConnection();
  await connAct(page, e.conn, 'open');
  await visible(byId('server'), 40_000);
  await expandPath(page, e.home(fixture));
}

async function closeConnection() {
  await byId('ws-close').click();
  await page.locator('[data-testid="server"]').waitFor({ state: 'detached' });
}

const group = (kind: string) => page.locator(`[data-testid="tree-group"][data-kind=${css(kind)}]`).first();
const relation = (name: string) => page.locator(`[data-testid="tree-relation"][data-name=${css(name)}]`).first();
const sectionTab = (id: string) => inDoc(`[data-testid="tab-section"][data-section=${css(id)}]`);

/** Opens an object from the tree as a document (a double click) and waits for its tabs. */
async function openDoc(item: Locator, name: string) {
  await item.waitFor({ state: 'visible' });
  await item.dblclick();
  await visible(page.locator(`[data-testid="doc-tab"].on[data-name=${css(name)}]`));
  await visible(inDoc('[data-testid="object-doc"]'));
}

/** Shows a section's tab and waits until its rows are read. */
async function showSection(id: string): Promise<Locator> {
  await sectionTab(id).click();
  const view = inDoc(`[data-testid="section"][data-section=${css(id)}]`);
  await visible(view);
  return view;
}

/** The texts of a section's cells in one column, by its key. */
async function columnTexts(view: Locator, key: string): Promise<string[]> {
  return view.locator(`[data-testid="sec-grid"] tbody td[data-col=${css(key)}]`).allInnerTexts();
}

/** The headers of a section's grid: their keys and their titles. */
async function headers(view: Locator): Promise<Array<[string, string]>> {
  const ths = view.locator('[data-testid="sec-grid"] thead th[data-col]');
  const out: Array<[string, string]> = [];
  for (let i = 0; i < (await ths.count()); i++) out.push([(await ths.nth(i).getAttribute('data-col')) ?? '', (await ths.nth(i).innerText()).trim()]);
  return out;
}

/** A title the screens show is words, never a key: no prefix, no dots, no underscores. */
function words(title: string, what: string) {
  assert.ok(title.length > 0, `${what}: a title`);
  assert.doesNotMatch(title, /[:_]|\b(postgresql|mariadb)\b|\.\w/, `${what}: "${title}" is a key, not words`);
}

test('setup, and a connection to each engine', async () => {
  await page.goto('/');
  await visible(byId('setup'));
  await typeSetupCodeIfAsked(page, program);
  await page.locator('#pw').fill(ADMIN_PASSWORD);
  await page.locator('#pw2').fill(ADMIN_PASSWORD);
  await page.locator('form button[type="submit"]').click();
  await visible(byId('start'));
  await addConnection('postgresql', PG.conn);
  await addConnection('mariadb', MDB.conn);
  await clean('setup');
});

test('PostgreSQL: the tree groups a schema by the kinds it has, with their counts, the driver’s own kind by its title; an empty group is there and quiet', async () => {
  assert.ok(fixture);
  await openConnection(PG);
  await textMatches(group('table').getByTestId('tree-group-count'), /^5$/);
  await textMatches(group('view').getByTestId('tree-group-count'), /^1$/);
  await textMatches(group('sequence').getByTestId('tree-group-count'), /^[1-9]\d*$/);
  await textMatches(group('function').getByTestId('tree-group-count'), /^1$/);
  await textMatches(group('procedure').getByTestId('tree-group-count'), /^1$/);
  const own = group('postgresql:materialized_view');
  await textMatches(own.getByTestId('tree-group-count'), /^1$/);
  words(await own.locator('.lb').innerText(), 'the driver’s own group');
  assert.equal(await group('sequence').locator('.lb').innerText(), 'Sequences');
  assert.equal(await group('function').locator('.lb').innerText(), 'Functions');
  await visible(page.locator(`[data-testid="tree-object"][data-name=${css(PG.fn)}]`));

  // A schema that holds one table: every other group is there with 0, quiet, and opens to nothing.
  await expandPath(page, [fixture.name, 'Özel Şema']);
  const empty = page.locator('[data-testid="tree-group"][data-kind="view"]').nth(1);
  await textMatches(empty.getByTestId('tree-group-count'), /^0$/);
  assert.match((await empty.locator('.lb').getAttribute('class')) ?? '', /\bdim\b/);
  assert.equal(await empty.getAttribute('aria-expanded'), null, 'an empty group does not open');
  await page.mouse.move(1, 1);
  await shot(page, 'structure-tree-pg');
  await prefs(page, { lang: 'tr' });
  await textMatches(group('sequence').locator('.lb'), /^Diziler$/);
  words(await own.locator('.lb').innerText(), 'the driver’s own group in Turkish');
  await shot(page, 'structure-tree-pg-tr');
  await prefs(page, { lang: 'en', density: 'roomy' });
  await shot(page, 'structure-tree-pg-roomy');
  await prefs(page, { density: 'dense' });
  await closeConnection();
  await clean('PostgreSQL groups');
});

test('MariaDB: the tree groups a database by the kinds it has, with their counts', async () => {
  assert.ok(fixture);
  await openConnection(MDB);
  await textMatches(group('table').getByTestId('tree-group-count'), /^6$/);
  await textMatches(group('view').getByTestId('tree-group-count'), /^1$/);
  await textMatches(group('sequence').getByTestId('tree-group-count'), /^1$/);
  await textMatches(group('function').getByTestId('tree-group-count'), /^1$/);
  await textMatches(group('procedure').getByTestId('tree-group-count'), /^1$/);
  assert.equal(await page.locator('[data-testid="tree-group"][data-kind="postgresql:materialized_view"]').count(), 0, 'no group for a kind the engine lacks');
  await page.mouse.move(1, 1);
  await shot(page, 'structure-tree-mariadb');
  await closeConnection();
  await clean('MariaDB groups');
});

for (const e of [PG, MDB]) {
  test(`${e.label}: a table's document has a tab per section its outline names, each a dense grid of the driver's columns; a reference opens its object`, async () => {
    assert.ok(fixture);
    await openConnection(e);
    await openDoc(relation('orders'), 'orders');

    // The tabs: Columns, the sections in the outline's order, Data, Properties.
    await visible(sectionTab('structure.indexes'));
    const tabs = await inDoc('[role="tablist"] [role="tab"]').evaluateAll((els) => els.map((el) => el.getAttribute('data-testid') === 'tab-section' ? el.getAttribute('data-section') : el.getAttribute('data-testid')));
    assert.equal(tabs[0], 'tab-columns');
    assert.deepEqual(tabs.slice(-2), ['tab-data', 'tab-properties']);
    for (const id of ['structure.indexes', 'structure.foreign_keys', 'structure.checks']) assert.ok(tabs.includes(id), `a tab for ${id}: ${tabs.join(', ')}`);
    if (tabs.includes('structure.referencing')) {
      // No table points at orders: none, said in words, never an empty grid.
      const none = await showSection('structure.referencing');
      await visible(none.getByTestId('sec-empty'));
      assert.match((await sectionTab('structure.referencing').innerText()).trim(), /0$|[a-z]$/);
    }

    // Indexes: the driver's columns, titled in words; the tab's count is the rows'.
    const idx = await showSection('structure.indexes');
    const heads = await headers(idx);
    assert.deepEqual(heads.slice(0, 3).map(([k]) => k), ['name', 'kind', 'columns']);
    for (const [k, title] of heads) words(title, `the indexes' column ${k}`);
    if (e === PG) assert.ok(heads.some(([k]) => k === 'included') && heads.some(([k]) => k === 'predicate'), 'the shared columns PostgreSQL fills');
    else assert.ok(heads.some(([k]) => k === 'mariadb:prefix'), 'MariaDB’s own column');
    const names = await columnTexts(idx, 'name');
    assert.ok(names.includes('orders_customer_idx'), names.join(', '));
    await textMatches(sectionTab('structure.indexes').locator('.c'), new RegExp(`^${names.length}$`));
    const kinds = await columnTexts(idx, 'kind');
    assert.ok(kinds.includes('primary key'), `the shared word in words: ${kinds.join(', ')}`);
    // The picked row whole below.
    await idx.getByTestId('sec-row').filter({ hasText: 'orders_customer_idx' }).click();
    await textMatches(idx.getByTestId('sec-detail'), /orders_customer_idx/);
    await page.mouse.move(1, 1);
    await shot(page, `structure-indexes-${e === PG ? 'pg' : 'mariadb'}`);
    if (e === PG) {
      await prefs(page, { lang: 'tr' });
      await textMatches(sectionTab('structure.indexes'), /Dizinler/);
      await textMatches(idx.locator('thead'), /Sütunlar/);
      await shot(page, 'structure-indexes-pg-tr');
      await prefs(page, { density: 'roomy' });
      await shot(page, 'structure-indexes-pg-tr-roomy');
      await prefs(page, { lang: 'en' });
      await shot(page, 'structure-indexes-pg-roomy');
      await prefs(page, { density: 'dense' });
    }

    // Checks: the expression as the engine says it.
    const checks = await showSection('structure.checks');
    assert.deepEqual(await columnTexts(checks, 'name'), ['qty_positive']);
    assert.match((await columnTexts(checks, 'expression'))[0] ?? '', /qty/);

    // Foreign keys: the target is a reference, and it opens the table it names.
    const fks = await showSection('structure.foreign_keys');
    assert.equal(await fks.getByTestId('sec-row').count(), 1);
    assert.match((await columnTexts(fks, 'on_delete'))[0] ?? '', /^cascade$/);
    await shot(page, `structure-foreign-keys-${e === PG ? 'pg' : 'mariadb'}`);
    const ref = fks.getByTestId('sec-ref').first();
    assert.equal((await ref.innerText()).trim(), e.said('customers'));
    await ref.click();
    await visible(page.locator(`[data-testid="doc-tab"].on[data-name="customers"]`));

    // The referencing keys of customers: orders' key, its source a reference back.
    const back = await showSection('structure.referencing');
    const source = back.getByTestId('sec-ref').first();
    assert.equal((await source.innerText()).trim(), e.said('orders'));
    if (e === MDB) assert.equal(await sectionTab('structure.referencing').locator('.c').count(), 0, 'MariaDB does not count them cheaply: no number, never a 0');
    else await textMatches(sectionTab('structure.referencing').locator('.c'), /^1$/);
    await shot(page, `structure-referencing-${e === PG ? 'pg' : 'mariadb'}`);
    await source.click();
    await visible(page.locator(`[data-testid="doc-tab"].on[data-name="orders"]`));
    await visible(inDoc('[data-testid="section"][data-section="structure.foreign_keys"]'));
    await closeConnection();
    await clean(`${e.label} sections`);
  });

  test(`${e.label}: the columns say their keys, identity, generation, collation and character set; the properties say what is known`, async () => {
    assert.ok(fixture);
    await openConnection(e);
    await openDoc(relation('orders'), 'orders');
    await inDoc('[data-testid="tab-columns"]').click();
    const grid = inDoc('table.grid.cols');
    await visible(grid);
    const row = (name: string) => grid.locator('tbody tr').filter({ has: page.locator(`td .name`, { hasText: new RegExp(`^${name}$`) }) });
    await visible(row('id').locator('[data-key="primary"]'));
    await visible(row('customer_id').locator('[data-key="foreign"]'));
    assert.match((await row('customer_id').locator('[data-key="foreign"]').getAttribute('title')) ?? '', /customers/);
    // The generated column: its expression and that it is stored, in the detail.
    await row('total').click();
    const detail = inDoc('[data-testid="column-detail"]');
    await textMatches(detail.getByTestId('column-expression'), /qty/);
    await textMatches(detail.getByTestId('column-expression'), /stored/);
    if (e === PG) {
      await row('id').click();
      await textMatches(detail.getByTestId('column-identity'), /always/i);
    }
    await page.mouse.move(1, 1);
    await shot(page, `structure-columns-${e === PG ? 'pg' : 'mariadb'}`);

    // The collation and character set of customers.name.
    await openDoc(relation('customers'), 'customers');
    await inDoc('[data-testid="tab-columns"]').click();
    const cgrid = inDoc('table.grid.cols');
    await cgrid.locator('tbody tr').filter({ has: page.locator('td .name', { hasText: /^name$/ }) }).click();
    const cdetail = inDoc('[data-testid="column-detail"]');
    if (e === PG) await textMatches(cdetail.getByTestId('column-collation'), /^C$/);
    else {
      await textMatches(cdetail.getByTestId('column-collation'), /latin1_swedish_ci/);
      await textMatches(cdetail.getByTestId('column-charset'), /latin1/);
    }

    // Properties: every fact the program answers, a missing value with why.
    await inDoc('[data-testid="tab-properties"]').click();
    const props = inDoc('[data-testid="props"]');
    await visible(props);
    await visible(props.locator('[data-fact="total_bytes"], [data-testid="fact-note"]'));
    const terms = await props.locator('dt').allInnerTexts();
    for (const t of terms) words(t, 'a property');
    assert.ok(terms.includes('Total size'), terms.join(', '));
    await page.mouse.move(1, 1);
    await shot(page, `structure-properties-${e === PG ? 'pg' : 'mariadb'}`);
    if (e === PG) {
      await prefs(page, { lang: 'tr' });
      await textMatches(inDoc('[data-testid="tab-properties"]'), /Özellikler/);
      await shot(page, 'structure-properties-pg-tr');
      await prefs(page, { lang: 'en' });
    }
    await closeConnection();
    await clean(`${e.label} columns and properties`);
  });

  test(`${e.label}: a part picked in the tree shows its tab; a function opens as a document of its properties`, async () => {
    assert.ok(fixture);
    await openConnection(e);
    // The foreign keys under orders in the tree.
    const orders = relation('orders');
    if ((await orders.getAttribute('aria-expanded')) !== 'true') await orders.getByTestId('tree-twisty').click();
    const part = page.locator('[data-testid="tree-part"][data-part="structure.foreign_keys"]').first();
    await visible(part);
    words(await part.locator('.lb').innerText(), 'the part');
    await part.dblclick();
    await visible(page.locator(`[data-testid="doc-tab"].on[data-name="orders"]`));
    await visible(inDoc('[data-testid="tab-section"][data-section="structure.foreign_keys"][aria-selected="true"]'));
    await visible(inDoc('[data-testid="section"][data-section="structure.foreign_keys"]'));

    // A function: no columns, no data; its properties.
    await openDoc(page.locator(`[data-testid="tree-object"][data-name=${css(e.fn)}]`), e.fn);
    assert.equal(await inDoc('[data-testid="tab-columns"]').count(), 0);
    assert.equal(await inDoc('[data-testid="tab-data"]').count(), 0);
    await visible(inDoc('[data-testid="tab-properties"][aria-selected="true"]'));
    await visible(inDoc('[data-testid="props"]'));
    await textMatches(inDoc('.obj-title .kind'), /^function$/);
    await page.mouse.move(1, 1);
    await shot(page, `structure-function-${e === PG ? 'pg' : 'mariadb'}`);
    await closeConnection();
    await clean(`${e.label} parts and a function`);
  });
}

test('a section read in pages (the answer reshaped: the lab table has two indexes, a page holds 500): Show more asks after the last row’s key; cut texts and lists are marked', async () => {
  assert.ok(fixture);
  const afters: string[] = [];
  let firstKey = '';
  await page.route('**/section', async (route) => {
    const body = route.request().postDataJSON() as { section: string; after: string };
    if (body.section !== 'structure.indexes') return route.fallback();
    const res = await route.fetch();
    const answer = (await res.json()) as { rows: Array<{ key: string; cells: Record<string, Record<string, unknown>> }>; more: boolean };
    if (body.after !== '') {
      afters.push(body.after);
      return route.fulfill({ response: res, json: answer });
    }
    const one = answer.rows.slice(0, 1);
    firstKey = one[0]?.key ?? '';
    const cells = one[0]?.cells ?? {};
    // The first row's columns list said cut, and its name a cut text.
    if (cells.columns) cells.columns = { ...cells.columns, names_cut: true };
    if (cells.name) cells.name = { ...cells.name, cut: true };
    return route.fulfill({ response: res, json: { rows: one, more: true } });
  });
  await openConnection(PG);
  await openDoc(relation('orders'), 'orders');
  const idx = await showSection('structure.indexes');
  await textMatches(idx.getByTestId('sec-count'), /1 shown, more follow/);
  await visible(idx.locator('td[data-col="name"] .cell-cut'));
  await textMatches(idx.locator('td[data-col="columns"] .cell-cut'), /more not shown/);
  await page.mouse.move(1, 1);
  await shot(page, 'structure-section-pages');
  await idx.getByTestId('sec-more').click();
  await textMatches(idx.getByTestId('sec-count'), /^2 shown$/);
  assert.deepEqual(afters, [firstKey], 'the next page is asked after the first page’s last key');
  assert.equal(await idx.getByTestId('sec-more').count(), 0);
  await page.unroute('**/section');
  await closeConnection();
  await clean('section pages');
});

test('PostgreSQL: an object another session holds says so where it could not be read (its structure and its rows), in the database’s words, with Try again, and reads after', async () => {
  assert.ok(fixture);
  await openConnection(PG);
  // The last tab chosen is Columns: the locked table opens on it, and its
  // rows (read when Data is shown, and waiting behind the lock) are not asked.
  await openDoc(relation('orders'), 'orders');
  await inDoc('[data-testid="tab-columns"]').click();
  await visible(relation('locked_one'));
  const held = inBackground('postgresql', fixture, 'BEGIN;\nLOCK TABLE public.locked_one IN ACCESS EXCLUSIVE MODE;\nSELECT pg_sleep(40);\nROLLBACK;');
  try {
    await labUntil('postgresql', fixture, "SELECT count(*) FROM pg_locks l JOIN pg_class c ON c.oid = l.relation WHERE c.relname = 'locked_one' AND l.mode = 'AccessExclusiveLock' AND l.granted;", /^1$/);
    await openDoc(relation('locked_one'), 'locked_one');
    // The properties: the sizes not known now, and why.
    await inDoc('[data-testid="tab-properties"]').click();
    const note = inDoc('[data-testid="fact-note"][data-note="locked"]').first();
    await visible(note, 30_000);
    await textMatches(note, /another session is changing this object/);
    await page.mouse.move(1, 1);
    await shot(page, 'structure-locked-properties-pg');
    // The indexes: refused, said with Try again; never an empty tab.
    await sectionTab('structure.indexes').click();
    const failed = inDoc('[data-testid="sec-failed"]');
    await visible(failed, 30_000);
    await textMatches(failed, /Another session holds a lock on this object right now/);
    // The engine's own message, led in as the database's words.
    await textMatches(failed, /In the database's own words: \S/);
    await visible(inDoc('[data-testid="sec-retry"]'));
    assert.equal(await inDoc('[data-testid="sec-empty"]').count(), 0);
    await shot(page, 'structure-locked-pg');
    await prefs(page, { lang: 'tr' });
    await shot(page, 'structure-locked-pg-tr');
    await prefs(page, { lang: 'en' });
    // The rows: refused past the lock limit, said as the structure is, with Try again.
    await inDoc('[data-testid="tab-data"]').click();
    const rows = inDoc('[data-testid="grid-failed"]');
    await visible(rows, 30_000);
    await textMatches(rows, /Another session holds a lock on this object right now/);
    await textMatches(rows, /In the database's own words: \S/);
    await visible(rows.getByRole('button', { name: 'Try again' }));
    assert.equal(await inDoc('[data-testid="grid"] tbody tr').count(), 0, 'no rows are shown');
    // Said once: the estimate the page asked by itself, refused behind the same lock, says nothing.
    await visible(inDoc('[data-testid="count-exact-button"]'), 30_000);
    assert.equal(await inDoc('[data-testid="count-failed"]').count(), 0);
    assert.equal(await inDoc('[data-testid="grid-view"] [data-guidance]').count(), 1, 'one problem, said once');
    await page.mouse.move(1, 1);
    await shot(page, 'grid-locked-pg');
  } finally {
    await held.ended;
  }
  await inDoc('[data-testid="grid-failed"]').getByRole('button', { name: 'Try again' }).click();
  await visible(inDoc('[data-testid="grid-empty"]'), 30_000);
  await sectionTab('structure.indexes').click();
  await inDoc('[data-testid="sec-retry"]').click();
  const idx = inDoc('[data-testid="section"][data-section="structure.indexes"]');
  await visible(idx, 30_000);
  await visible(idx.getByTestId('sec-grid'));
  assert.deepEqual((await columnTexts(idx, 'name')).sort(), ['locked_one_pkey', 'locked_one_v']);
  await closeConnection();
  await clean('PostgreSQL locked', [/status of 409/]);
});

test('MariaDB: an object another session holds says so in its tabs and its properties, with Try again, and reads after', async () => {
  assert.ok(fixture);
  await openConnection(MDB);
  await visible(relation('slow'));
  // CREATE TABLE ... SELECT holds the new table's exclusive metadata lock until it ends.
  // The test ends it, not a clock: a hold of a fixed length ran out before the document
  // was opened when the lab answered slowly, and the document then met no lock at all.
  const making = `FROM information_schema.PROCESSLIST WHERE DB = '${fixture.name}' AND INFO LIKE 'CREATE TABLE slow%';`;
  const held = inBackground('mariadb', fixture, 'DROP TABLE slow;\nCREATE TABLE slow ENGINE=InnoDB SELECT 1 AS id, SLEEP(120) AS x;');
  try {
    await labUntil('mariadb', fixture, `SELECT COUNT(*) ${making}`, /^1$/);
    await openDoc(relation('slow'), 'slow');
    const outline = inDoc('[data-testid="outline-failed"]');
    await visible(outline, 30_000);
    await textMatches(outline, /Another session holds a lock on this object right now/);
    await inDoc('[data-testid="tab-properties"]').click();
    const props = inDoc('[data-testid="props-failed"]');
    await visible(props, 30_000);
    await textMatches(props, /Another session holds a lock on this object right now/);
    await page.mouse.move(1, 1);
    await shot(page, 'structure-locked-mariadb');
    assert.equal(labValue('mariadb', fixture, `SELECT COUNT(*) ${making}`), '1', 'the lock was held during every check above');
  } finally {
    // Stopped, the statement takes the table it was making with it: the table is made again for the reads after.
    try {
      const id = labValue('mariadb', fixture, `SELECT ID ${making}`);
      if (/^[0-9]+$/.test(id)) labValue('mariadb', fixture, `KILL QUERY ${id};`);
    } catch {
      // It ended by itself.
    }
    await held.ended;
    mariadbIn(fixture, 'CREATE OR REPLACE TABLE slow (id INT PRIMARY KEY) ENGINE=InnoDB;');
  }
  await inDoc('[data-testid="props-retry"]').click();
  await visible(inDoc('[data-testid="props"]'), 30_000);
  await inDoc('[data-testid="outline-retry"]').click();
  await inDoc('[data-testid="outline-failed"]').waitFor({ state: 'detached', timeout: 30_000 });
  await closeConnection();
  await clean('MariaDB locked', [/status of 409/]);
});

// --- the caution of a table or view ---------------------------------------------

/** The reads and counts of rows a page sends from now on, with their bodies. */
function rowRequests(p: Page) {
  const seen: Array<{ path: string; body: Record<string, unknown> }> = [];
  const on = (r: Request) => {
    const path = new URL(r.url()).pathname;
    if (r.method() !== 'POST' || !/\/(read|count)$/.test(path)) return;
    seen.push({ path, body: (r.postDataJSON() ?? {}) as Record<string, unknown> });
  };
  p.on('request', on);
  return { seen, stop: () => p.off('request', on) };
}

/** The caution of a describe answer the page received. */
async function describedCaution(answer: Promise<{ json: () => Promise<unknown> }>): Promise<{ token: string; owners: string[] } | null> {
  const body = (await (await answer).json()) as { caution?: { token: string; owners: string[] } | null };
  return body.caution ?? null;
}

const describeAnswer = () => page.waitForResponse((r) => r.url().endsWith('/describe') && r.request().method() === 'POST');

/**
 * Holds the descriptions the page asks for by itself (open_only, the
 * document's 30-second refresh) until released: the caution can then change
 * on the screen only through a refused read or count, never through a
 * description read again. release lets them go on; the test's end takes
 * the route away (page.unroute of every describe route).
 */
async function holdQuietDescribe(p: Page): Promise<{ release: () => void }> {
  let release: () => void = () => undefined;
  const gate = new Promise<void>((r) => (release = r));
  const handler = async (route: Route) => {
    if ((route.request().postDataJSON() as { open_only?: boolean } | null)?.open_only !== true) return route.fallback();
    await gate;
    await route.fallback().catch(() => undefined);
  };
  await p.route('**/describe', handler);
  return { release };
}

/** Closes the document shown now from its tab. */
async function closeShownDoc() {
  await page.locator('[data-testid="doc-tab"].on [data-testid="doc-close"]').click();
}

let secondUser = '';

test('MariaDB, for real: a view another account wrote, run with the reader’s rights, asks before its rows are read; accepted, its rows and exact count carry the token; changed, it asks again; closed and opened, it asks again', async () => {
  assert.ok(fixture);
  if (secondUser === '') secondUser = makeSecondUser(fixture);
  // Run as the lab's administrator: the definer is the second account, the reader the fixture's.
  mariadbIn(fixture, `CREATE OR REPLACE DEFINER = '${secondUser}'@'%' SQL SECURITY INVOKER VIEW guarded AS SELECT id, name FROM items;`);
  try {
    await openConnection(MDB);
    const sent = rowRequests(page);
    const first = describeAnswer();
    await openDoc(relation('guarded'), 'guarded');
    const caution = await describedCaution(first);
    assert.ok(caution && caution.token !== '', 'the program gives a caution');
    await inDoc('[data-testid="tab-data"]').click();
    const box = inDoc('[data-testid="caution"]');
    await visible(box);
    await textMatches(box.getByTestId('caution-reason'), /This view runs with the rights of the account that reads it, and another account wrote it/);
    assert.deepEqual(await box.getByTestId('caution-owner').allInnerTexts(), [`${secondUser}@%`]);
    assert.equal(await box.getByTestId('caution-owners-cut').count(), 0, 'every account is named: nothing said cut');
    await textMatches(box.getByTestId('caution-accept'), /^Read the rows all the same$/);
    assert.equal(await box.locator('[data-guidance="blocked"]').count(), 1, 'a warning, not an error');
    assert.equal(await inDoc('[data-testid="grid"]').count(), 0, 'no grid while asked');
    assert.deepEqual(sent.seen.filter((r) => r.path.endsWith('/read')), [], 'no row was asked for');
    // The estimate does not wait for the acceptance: it is asked without a
    // token. A view has no estimate in MariaDB, so the program counts it, and
    // refuses that count until the caution is accepted (engine/mariadb, Count).
    assert.ok(sent.seen.length >= 1, 'the estimate was asked before the acceptance');
    for (const r of sent.seen) {
      assert.equal(r.body.estimate, true, 'only the estimate was asked');
      assert.equal('acknowledged' in r.body, false, 'the estimate asked before the acceptance carries no token');
    }
    assert.equal(await inDoc('[data-testid="count-exact-button"]').count(), 0, 'no exact count is offered before the acceptance');
    await page.mouse.move(1, 1);
    await shot(page, 'caution-mariadb');
    await prefs(page, { lang: 'tr' });
    await textMatches(box.getByTestId('caution-reason'), /Bu görünüm onu okuyan hesabın yetkileriyle çalışır/);
    await textMatches(box.getByTestId('caution-accept'), /^Satırları yine de oku$/);
    await shot(page, 'caution-mariadb-tr');
    await prefs(page, { look: 'dark' });
    await shot(page, 'caution-mariadb-tr-dark');
    await prefs(page, { lang: 'en', density: 'roomy' });
    await shot(page, 'caution-mariadb-roomy-dark');
    await prefs(page, { look: 'device' });
    await shot(page, 'caution-mariadb-roomy');
    await prefs(page, { density: 'dense' });

    // Accepted: the rows and the count (a view's is always counted), each
    // carrying the token; then the exact count of a condition, asked with the
    // button, carrying it too.
    const accepted = sent.seen.length;
    await box.getByTestId('caution-accept').click();
    await visible(inDoc('[data-testid="grid"] tbody tr'), 30_000);
    await textMatches(inDoc('[data-testid="page-range"]'), /Rows 1–/);
    await textMatches(inDoc('[data-testid="count-exact"]'), /^250 rows \(counted\)$/);
    await inDoc('[data-testid="filter-toggle"]').click();
    await inDoc('[data-testid="filter-column"]').selectOption('id');
    await inDoc('[data-testid="filter-op"]').selectOption('eq');
    await inDoc('[data-testid="filter-value"]').fill('3');
    await inDoc('[data-testid="filter-apply"]').click();
    await inDoc('[data-testid="count-exact-button"]').click();
    await textMatches(inDoc('[data-testid="count-exact"]'), /^1 matching rows \(counted\)$/);
    const after = sent.seen.slice(accepted);
    const reads = after.filter((r) => r.path.endsWith('/read'));
    const counts = after.filter((r) => r.path.endsWith('/count'));
    assert.ok(reads.length >= 2, `the rows were read, and read again under the condition: ${reads.length}`);
    assert.ok(counts.some((r) => r.body.estimate === true) && counts.some((r) => r.body.estimate === false && r.body.filter !== undefined), 'the count asked with the estimate and the exact count of the condition');
    for (const r of after) assert.equal(r.body.acknowledged, caution.token, `${r.path} carries the token accepted`);
    await shot(page, 'caution-mariadb-accepted');
    await inDoc('[data-testid="filter-remove"]').click();
    await textMatches(inDoc('[data-testid="count-exact"]'), /^250 rows \(counted\)$/);
    // The rows of no condition read again, so that no read is under way below.
    await textMatches(inDoc('[data-testid="page-range"]'), /^Rows 1–100 · more rows follow$/);

    // Changed (another definer): the next read is refused, the rows go, and
    // the caution is asked again as changed, by the refusal itself (the
    // document's own descriptions are held meanwhile).
    const quiet = await holdQuietDescribe(page);
    mariadbIn(fixture, `ALTER DEFINER = 'root'@'localhost' SQL SECURITY INVOKER VIEW guarded AS SELECT id, name FROM items;`);
    const refusal = page.waitForResponse((r) => r.url().endsWith('/read') && r.request().method() === 'POST');
    await inDoc('[data-testid="grid-refresh"]').click();
    assert.equal((await refusal).status(), 409, 'the read under the old token is refused');
    const changed = inDoc('[data-testid="caution"][data-changed="true"]');
    await visible(changed, 10_000);
    await textMatches(changed, /has changed since you accepted it, so the rows were taken away/);
    assert.deepEqual(await changed.getByTestId('caution-owner').allInnerTexts(), ['root@localhost']);
    assert.equal(await inDoc('[data-testid="grid"]').count(), 0, 'the rows are taken away');
    assert.equal(await inDoc('[data-testid="count-exact"]').count(), 0, 'the exact count is taken away');
    assert.equal(await inDoc('[data-testid="obj-estimate"]').count(), 0, 'so is the heading’s figure, counted under the earlier acceptance');
    await page.mouse.move(1, 1);
    await shot(page, 'caution-mariadb-changed');
    const before = sent.seen.length;
    await changed.getByTestId('caution-accept').click();
    await visible(inDoc('[data-testid="grid"] tbody tr'), 30_000);
    const again = sent.seen.slice(before).filter((r) => r.path.endsWith('/read'));
    assert.ok(again.length >= 1 && again.every((r) => typeof r.body.acknowledged === 'string' && r.body.acknowledged !== caution.token), 'the new token is sent');
    quiet.release();

    // Closed and opened again: nothing of the choice is kept.
    await closeShownDoc();
    const from = sent.seen.length;
    await openDoc(relation('guarded'), 'guarded');
    await inDoc('[data-testid="tab-data"]').click();
    await visible(inDoc('[data-testid="caution"]'));
    assert.equal(await inDoc('[data-testid="caution"][data-changed="true"]').count(), 0, 'asked as new, not as changed');
    await page.waitForTimeout(1_000);
    assert.deepEqual(sent.seen.slice(from).filter((r) => r.path.endsWith('/read')), [], 'no row was asked for');
    const kept = await page.evaluate(() => JSON.stringify({ ...localStorage }) + JSON.stringify({ ...sessionStorage }) + location.href);
    for (const token of [caution.token, String(again[0]!.body.acknowledged)]) assert.ok(!kept.includes(token), 'no token in storage or the address');
    sent.stop();
    await closeShownDoc();
    await closeConnection();
    await clean('MariaDB caution', [/status of 409/]);
  } finally {
    await page.unroute('**/describe').catch(() => undefined);
    mariadbIn(fixture, 'DROP VIEW IF EXISTS guarded;');
  }
});

test('PostgreSQL (answers reshaped: the lab signs in as no superuser): the caution names its accounts and says when there are more; a refusal of an accepted token asks again as changed', async () => {
  assert.ok(fixture);
  const caution = (token: string) => ({ owners: ['writer_one', 'writer_two'], owners_cut: true, reason: 'postgresql.caution.owners', token });
  let present = 'token-one';
  await page.route('**/describe', async (route: Route) => {
    const res = await route.fetch();
    const body = (await res.json()) as Record<string, unknown>;
    await route.fulfill({ response: res, json: { ...body, caution: caution(present) } });
  });
  // The program asks for the present token; what it is sent on is the read without it (the lab has no caution).
  const held = async (route: Route) => {
    const body = (route.request().postDataJSON() ?? {}) as Record<string, unknown>;
    if (body.estimate !== true && body.acknowledged !== present) {
      return route.fulfill({ status: 409, contentType: 'application/json', body: JSON.stringify({ error: { code: 'caution', message: 'not acknowledged', state: '', position: -1, caution: caution(present) } }) });
    }
    const { acknowledged: _token, ...rest } = body;
    return route.continue({ postData: JSON.stringify(rest) });
  };
  await page.route('**/read', held);
  await page.route('**/count', held);
  try {
    await openConnection(PG);
    // items is analysed in the fixture: the engine has an estimate of it, so
    // the exact count is the person's own question.
    const sent = rowRequests(page);
    await openDoc(relation('items'), 'items');
    await inDoc('[data-testid="tab-data"]').click();
    const box = inDoc('[data-testid="caution"]');
    await visible(box);
    await textMatches(box.getByTestId('caution-reason'), /You are signed in as a superuser/);
    assert.deepEqual(await box.getByTestId('caution-owner').allInnerTexts(), ['writer_one', 'writer_two']);
    await textMatches(box.getByTestId('caution-owners-cut'), /and more accounts than are listed here/);
    // The estimate is read while the caution is asked; it reads no row and carries no token.
    for (let i = 0; i < 100 && sent.seen.length === 0; i++) await page.waitForTimeout(200);
    assert.ok(sent.seen.length >= 1 && sent.seen.every((r) => r.path.endsWith('/count') && r.body.estimate === true && !('acknowledged' in r.body)), JSON.stringify(sent.seen));
    await page.mouse.move(1, 1);
    await shot(page, 'caution-pg-reshaped');
    await box.getByTestId('caution-accept').click();
    await visible(inDoc('[data-testid="grid"] tbody tr'), 30_000);
    await textMatches(inDoc('[data-testid="count-estimate"]'), /About 250 rows/);
    await inDoc('[data-testid="count-exact-button"]').click();
    await textMatches(inDoc('[data-testid="count-exact"]'), /^250 rows \(counted\)$/);
    const exact = sent.seen.filter((r) => r.path.endsWith('/count') && r.body.estimate === false);
    assert.equal(exact.length, 1);
    assert.equal(exact[0]!.body.acknowledged, 'token-one', 'the exact count carries the token accepted');
    sent.stop();
    // The caution changes: the next read is refused with the new one, and
    // that refusal itself asks again (the document's own descriptions are
    // held meanwhile).
    const quiet = await holdQuietDescribe(page);
    present = 'token-two';
    await inDoc('[data-testid="grid-refresh"]').click();
    await visible(inDoc('[data-testid="caution"][data-changed="true"]'), 10_000);
    assert.equal(await inDoc('[data-testid="grid"]').count(), 0);
    await inDoc('[data-testid="caution-accept"]').click();
    await visible(inDoc('[data-testid="grid"] tbody tr'), 30_000);
    // Changed again: the exact count the person asks for is refused, and
    // that refusal asks again too, taking the rows away.
    await visible(inDoc('[data-testid="count-estimate"]'));
    present = 'token-three';
    await inDoc('[data-testid="count-exact-button"]').click();
    await visible(inDoc('[data-testid="caution"][data-changed="true"]'), 10_000);
    assert.equal(await inDoc('[data-testid="grid"]').count(), 0);
    await inDoc('[data-testid="caution-accept"]').click();
    await visible(inDoc('[data-testid="grid"] tbody tr'), 30_000);
    quiet.release();
    await closeShownDoc();
    await closeConnection();
    await clean('PostgreSQL caution, reshaped', [/status of 409/]);
  } finally {
    await page.unroute('**/describe');
    await page.unroute('**/read', held);
    await page.unroute('**/count', held);
  }
});

test('the page’s own refreshes never sign in: the tree’s and the document’s reads say open_only; a connection closed behind the page’s back is said closed and left closed', async () => {
  assert.ok(fixture);
  await openConnection(PG);
  await openDoc(relation('orders'), 'orders');
  // A section shown with one page is read again with the rest.
  await showSection('structure.indexes');
  const sent: Array<{ path: string; body: Record<string, unknown> }> = [];
  const on = (r: Request) => {
    const path = new URL(r.url()).pathname;
    if (r.method() === 'POST' && path.startsWith('/api/')) sent.push({ path, body: (r.postDataJSON() ?? {}) as Record<string, unknown> });
  };
  const READS = /\/(list|kinds|outline|facts|section|describe)$/;
  page.on('request', on);
  await page.mouse.move(1, 1);
  // Open, and left alone past one period of both refreshes: every read the
  // page sends by itself says open_only, the tree's and the document's.
  await page.waitForTimeout(31_000);
  const open = sent.splice(0).filter((r) => READS.test(r.path));
  const asked = new Set(open.map((r) => r.path.slice(r.path.lastIndexOf('/') + 1)));
  for (const p of ['list', 'describe', 'outline', 'facts', 'section']) assert.ok(asked.has(p), `the page read ${p} again by itself: ${[...asked].join(', ')}`);
  for (const r of open) assert.equal(r.body.open_only, true, `${r.path} says open_only`);

  // The person's window list is held: the page can learn of the close only
  // from its own reads, which are answered not_open.
  const list = /\/api\/v1\/connections(\?[^/]*)?$/;
  let release: () => void = () => undefined;
  const gate = new Promise<void>((r) => (release = r));
  const hold = async (route: Route) => {
    if (route.request().method() !== 'GET') return route.continue();
    await gate;
    await route.continue().catch(() => undefined);
  };
  // Closed as another window would close it: the program's own route, with this page's key.
  const id = await page.evaluate(async () => {
    const key = sessionStorage.getItem('cdm.key') ?? '';
    const all = (await (await fetch('/api/v1/connections', { headers: { 'X-CDM-Key': key } })).json()) as Array<{ id: string; name: string }>;
    return all.find((c) => c.name === 'PG lab')!.id;
  });
  await page.route(list, hold);
  try {
    const status = await page.evaluate(async (id) => {
      const key = sessionStorage.getItem('cdm.key') ?? '';
      const res = await fetch(`/api/v1/connections/${encodeURIComponent(id)}/close`, { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-CDM-Request': '1', 'X-CDM-Key': key }, body: '{}' });
      return res.status;
    }, id);
    assert.equal(status, 204);
    await visible(byId('ws-closed'), 45_000);
    // Past one more period of both refreshes: still nothing opens.
    await page.waitForTimeout(32_000);
  } finally {
    release();
    await page.unroute(list, hold);
  }
  page.off('request', on);
  const reads = sent.filter((r) => READS.test(r.path));
  assert.ok(reads.length >= 1, 'the page learnt of the close from a read of its own');
  for (const r of reads) assert.equal(r.body.open_only, true, `${r.path} says open_only`);
  assert.deepEqual(sent.filter((r) => /\/(open|read|count)$/.test(r.path)).map((r) => r.path), [], 'nothing opened, no row read');
  const still = await page.evaluate(async (id) => {
    const key = sessionStorage.getItem('cdm.key') ?? '';
    const res = await fetch(`/api/v1/connections/${encodeURIComponent(id)}/activity`, { headers: { 'X-CDM-Key': key } });
    return { status: res.status, code: ((await res.json()) as { error?: { code?: string } }).error?.code ?? '' };
  }, id);
  assert.deepEqual(still, { status: 409, code: 'not_open' }, 'the connection is still closed');
  await page.mouse.move(1, 1);
  await shot(page, 'refresh-left-closed');
  await page.getByTestId('ws-dismiss').first().click();
  await clean('closed behind the page', [/status of 409/]);
});
