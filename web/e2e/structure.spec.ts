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

import type { Locator, Page } from 'playwright-core';

import {
  connAct,
  css,
  cspViolations,
  current,
  dropFixture,
  expandPath,
  inBackground,
  labUntil,
  leftovers,
  makeFixture,
  mariadbIn,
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
// same sign-in for the next one (harness.ts, renewPage), in English and the
// dense layout: the browser keeps those choices for every window, and a test
// that failed while it showed Turkish or the roomy layout would leave them.
// Every test after the setup opens its connection itself (openConnection).
afterEach(async (t) => {
  if (t.passed) return;
  await shot(page, `failed-${t.name.slice(0, 48).replace(/[^A-Za-z0-9]+/g, '-')}`).catch(() => undefined);
  page = await renewPage(g);
  const now = await page.evaluate(() => ({ lang: document.documentElement.getAttribute('lang'), density: document.documentElement.getAttribute('data-density') }));
  if (now.lang !== 'en' || now.density !== 'dense') await prefs(page, { lang: 'en', density: 'dense' });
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

test('PostgreSQL: an object another session holds says so where it could not be read, with Try again, and reads after', async () => {
  assert.ok(fixture);
  await openConnection(PG);
  // The last tab chosen is Columns: the locked table opens on it, and its
  // rows (read when Data is shown, and waiting behind the lock) are not asked.
  await openDoc(relation('orders'), 'orders');
  await inDoc('[data-testid="tab-columns"]').click();
  await visible(relation('locked_one'));
  const held = inBackground('postgresql', fixture, 'BEGIN;\nLOCK TABLE public.locked_one IN ACCESS EXCLUSIVE MODE;\nSELECT pg_sleep(25);\nROLLBACK;');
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
    await textMatches(failed, /Another session is changing this object right now/);
    await visible(inDoc('[data-testid="sec-retry"]'));
    assert.equal(await inDoc('[data-testid="sec-empty"]').count(), 0);
    await shot(page, 'structure-locked-pg');
    await prefs(page, { lang: 'tr' });
    await shot(page, 'structure-locked-pg-tr');
    await prefs(page, { lang: 'en' });
  } finally {
    await held.ended;
  }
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
  const held = inBackground('mariadb', fixture, 'DROP TABLE slow;\nCREATE TABLE slow ENGINE=InnoDB SELECT 1 AS id, SLEEP(20) AS x;');
  try {
    await labUntil('mariadb', fixture, `SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE DB = '${fixture.name}' AND INFO LIKE 'CREATE TABLE slow%';`, /^1$/);
    await openDoc(relation('slow'), 'slow');
    const outline = inDoc('[data-testid="outline-failed"]');
    await visible(outline, 30_000);
    await textMatches(outline, /Another session is changing this object right now/);
    await inDoc('[data-testid="tab-properties"]').click();
    const props = inDoc('[data-testid="props-failed"]');
    await visible(props, 30_000);
    await textMatches(props, /Another session is changing this object right now/);
    await page.mouse.move(1, 1);
    await shot(page, 'structure-locked-mariadb');
  } finally {
    await held.ended;
  }
  await inDoc('[data-testid="props-retry"]').click();
  await visible(inDoc('[data-testid="props"]'), 30_000);
  await inDoc('[data-testid="outline-retry"]').click();
  await inDoc('[data-testid="outline-failed"]').waitFor({ state: 'detached', timeout: 30_000 });
  await closeConnection();
  await clean('MariaDB locked', [/status of 409/]);
});
