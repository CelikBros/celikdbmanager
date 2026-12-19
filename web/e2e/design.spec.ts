// Changing a table's structure on the screens, checked in an installed
// browser against the real program and the lab's real PostgreSQL and MariaDB:
// a table made with a column of each class of type and each kind of default;
// a column added, changed, renamed and dropped; keys, a foreign key, a check
// and an index (with a condition where the engine offers one); a rename, an
// emptying and a drop from the tree; a container with nothing in it (a new
// schema, a new database) offering its first table on its tables' group, by a
// + seen at all times, and back to 0 when that table is dropped. Every change is shown as the program
// planned it (the statements shown are the plan's own), runs by the plan's
// identifier, and the table read back is what was asked. A table changed
// elsewhere is refused and Read again recovers, a lock held elsewhere is said
// in time, a refused expression changes nothing, Cancel in the confirmation
// changes nothing, and no browser dialog opens. Each test makes its own
// tables; the fixture's databases go with the run. Run with `npm run e2e`.

import assert from 'node:assert/strict';
import { after, afterEach, before, test } from 'node:test';

import type { Locator, Page, Request, Response } from 'playwright-core';

import {
  connAct,
  css,
  cspViolations,
  current,
  dropEmptyDatabase,
  dropFixture,
  emptyDatabase,
  expandPath,
  inBackground,
  labUntil,
  labValue,
  leftovers,
  makeEmptyDatabase,
  makeFixture,
  mariadbIn,
  MARIADB_PORT,
  openBrowser,
  openRelationDoc,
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

const ADMIN_PASSWORD = `design-${Math.random().toString(36).slice(2)}-admin-password`;
/** A PostgreSQL schema with nothing in it, made in the fixture's database and dropped by the test that makes it. */
const EMPTY_SCHEMA = 'dz_empty';

let program: Program;
let fixture: Fixture | null = null;
let g: Guarded;
let page: Page;

interface Engine {
  label: 'PostgreSQL' | 'MariaDB';
  id: 'postgresql' | 'mariadb';
  conn: string;
  home: (f: Fixture) => string[];
  /** A table's name as a statement in the lab names it. */
  q: (f: Fixture, name: string) => string;
}

const PG: Engine = { label: 'PostgreSQL', id: 'postgresql', conn: 'PG design', home: (f) => [f.name, 'public'], q: (_f, n) => `public.${n}` };
const MDB: Engine = { label: 'MariaDB', id: 'mariadb', conn: 'MariaDB design', home: (f) => [f.name], q: (f, n) => `\`${f.name}\`.${n}` };

/** Runs SQL in the test's database on one engine, as the fixture's user (PostgreSQL) or in its database (MariaDB). */
function labDo(e: Engine, sql: string): void {
  assert.ok(fixture);
  if (e === PG) pgAs(fixture, sql);
  else mariadbIn(fixture, sql);
}

/** One value a line from the lab. */
function lab(e: Engine, sql: string): string {
  assert.ok(fixture);
  return labValue(e.id, fixture, sql);
}

/** The columns of a table as the engine describes them: name, type, NOT NULL, default; one a line. */
function columnsOf(e: Engine, table: string): string[] {
  assert.ok(fixture);
  if (e === PG) {
    return lab(
      e,
      `SELECT attname || ' | ' || format_type(atttypid, atttypmod) || ' | ' || attnotnull || ' | ' || coalesce(pg_get_expr(adbin, adrelid), '-')
       FROM pg_attribute LEFT JOIN pg_attrdef ON adrelid = attrelid AND adnum = attnum
       WHERE attrelid = 'public.${table}'::regclass AND attnum > 0 AND NOT attisdropped ORDER BY attnum`,
    ).split('\n');
  }
  return lab(
    e,
    `SELECT CONCAT_WS(' | ', column_name, column_type, IF(is_nullable = 'NO', 'true', 'false'), IFNULL(column_default, '-'))
     FROM information_schema.columns WHERE table_schema = '${fixture.name}' AND table_name = '${table}' ORDER BY ordinal_position`,
  ).split('\n');
}

/** The table's constraints: name and kind, sorted. */
function constraintsOf(e: Engine, table: string): string[] {
  assert.ok(fixture);
  const out =
    e === PG
      ? lab(e, `SELECT conname || ' ' || contype::text FROM pg_constraint WHERE conrelid = 'public.${table}'::regclass`)
      : lab(e, `SELECT CONCAT(constraint_name, ' ', constraint_type) FROM information_schema.table_constraints WHERE table_schema = '${fixture.name}' AND table_name = '${table}'`);
  return out.split('\n').sort();
}

function tableExists(e: Engine, table: string): boolean {
  assert.ok(fixture);
  if (e === PG) return lab(e, `SELECT count(*) FROM pg_class WHERE relname = '${table}' AND relnamespace = 'public'::regnamespace`) === '1';
  return lab(e, `SELECT count(*) FROM information_schema.tables WHERE table_schema = '${fixture.name}' AND table_name = '${table}'`) === '1';
}

before(async () => {
  program = await startProgram('design');
  fixture = makeFixture();
  g = await openBrowser(program, { width: 1500, height: 900 });
  page = g.page;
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
  await shot(page, `failed-design-${t.name.slice(0, 48).replace(/[^A-Za-z0-9]+/g, '-')}`).catch(() => undefined);
  page = await renewPage(g);
  const now = await page.evaluate(() => ({ lang: document.documentElement.getAttribute('lang'), density: document.documentElement.getAttribute('data-density'), look: localStorage.getItem('cdm.look') }));
  if (now.lang !== 'en' || now.density !== 'dense' || now.look !== null) await prefs(page, { lang: 'en', density: 'dense', look: 'device' });
});

function byId(id: string): Locator {
  return shownId(page, id);
}
const inDoc = (selector: string) => current(page).locator(selector);
const designer = () => inDoc('[data-testid="designer"]');
const win = () => byId('table-plan');
const gridOf = (part: string) => inDoc(`[data-testid="design-grid"][data-part=${css(part)}]`);
const rowNamed = (part: string, name: string) =>
  gridOf(part).locator('[data-testid="design-row"]').filter({ has: page.locator('[data-col="name"]', { hasText: new RegExp(`^${name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}$`) }) });
const cellOf = (row: Locator, col: string) => row.locator(`[data-testid="design-cell"][data-col=${css(col)}]`);
const field = (f: string) => inDoc(`[data-testid="design-detail"] [data-field=${css(f)}]`);
const relation = (name: string) => page.locator(`[data-testid="tree-relation"][data-name=${css(name)}]`).first();
const tableGroup = () => page.locator('[data-testid="tree-group"][data-kind="table"]').first();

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

/** Opens the engine's connection afresh, so that its tree lists the tables made since, and its home container. */
async function openConn(e: Engine) {
  assert.ok(fixture);
  if ((await byId('ws-close').count()) > 0) {
    await byId('ws-close').click();
    await page.locator('[data-testid="server"]').waitFor({ state: 'detached' });
  }
  await connAct(page, e.conn, 'open');
  await visible(byId('server'), 40_000);
  await expandPath(page, e.home(fixture));
}

async function closeConn() {
  await byId('ws-close').click();
  await page.locator('[data-testid="server"]').waitFor({ state: 'detached' });
}

/** An action of the tree's menu on a row. */
async function treeAct(row: Locator, act: 'new' | 'design' | 'rename' | 'truncate' | 'drop', by: 'button' | 'other mouse button' = 'button') {
  await visible(row);
  if (by === 'button') {
    await row.locator('.lb').first().click();
    await row.getByTestId('tree-act-menu').click();
  } else {
    // The other mouse button on the row opens the same menu, and no menu of the browser.
    await row.locator('.lb').first().click({ button: 'right' });
  }
  await visible(byId('tree-menu'));
  await byId(`tree-act-${act}`).click();
}

async function openDesigner(e: Engine, table: string) {
  await openConn(e);
  await treeAct(relation(table), 'design');
  await visible(designer());
  await designer().locator(`[data-testid="design-grid"]`).first().waitFor({ state: 'visible' });
  assert.equal(await designer().getAttribute('data-table'), table);
}

/** Edits a cell of a grid in place: a double click, the text, Enter. */
async function cellText(row: Locator, col: string, text: string) {
  await cellOf(row, col).dblclick();
  const input = inDoc('[data-testid="design-input"]');
  await visible(input);
  await input.fill(text);
  await input.press('Enter');
  await input.waitFor({ state: 'detached' });
}

interface Col {
  name: string;
  type: string;
  length?: number;
  precision?: number;
  scale?: number;
  values?: string[];
  array?: boolean;
  notNull?: boolean;
  def?: { kind: 'null' } | { kind: 'value' | 'expression'; text: string };
}

/** Adds a column with the toolbar, names it in the grid and sets the rest in the detail. */
async function addColumn(c: Col) {
  await inDoc('[data-testid="design-add"][data-what="column"]').click();
  const row = gridOf('columns').locator('[data-testid="design-row"]').last();
  assert.equal(await row.getAttribute('data-state'), 'added');
  await cellText(row, 'name', c.name);
  await field('type').selectOption({ label: c.type });
  if (c.length !== undefined) await field('length').fill(String(c.length));
  if (c.precision !== undefined) await field('precision').fill(String(c.precision));
  if (c.scale !== undefined) await field('scale').fill(String(c.scale));
  if (c.values) await field('values').fill(c.values.join('\n'));
  if (c.array) await field('array').check();
  if (c.notNull) await field('nullable').uncheck();
  if (c.def) {
    await field('default').selectOption(c.def.kind);
    if (c.def.kind !== 'null') await field('default_text').fill(c.def.text);
  }
}

interface PlanWire {
  plan: string;
  statements: Array<{ text: string; effect: string }>;
  all_or_nothing: boolean;
  notes: string[];
  confirms: boolean;
}

const planAnswer = () => page.waitForResponse((r: Response) => r.url().endsWith('/tables/plan') && r.request().method() === 'POST');

/** The window shows the plan the program answered, exactly. */
async function windowShows(p: PlanWire) {
  await visible(win().locator('[data-testid="plan-statement"]'));
  assert.equal(await win().locator('.plan-window').getAttribute('data-plan'), p.plan, 'the window holds the plan the program answered');
  const texts = await win().locator('[data-testid="plan-statement-text"]').allTextContents();
  assert.deepEqual(texts, p.statements.map((s) => s.text), 'each statement shown is the plan’s own text');
  const effects = await win().locator('[data-testid="plan-statement"]').evaluateAll((els) => els.map((el) => el.getAttribute('data-effect')));
  assert.deepEqual(effects, p.statements.map((s) => s.effect));
  assert.equal(await win().getByTestId('plan-atomic').getAttribute('data-all-or-nothing'), String(p.all_or_nothing));
  assert.equal(await win().locator('.plan-window').getAttribute('data-confirms'), String(p.confirms));
  const notes = await win().locator('[data-testid="plan-note"]').evaluateAll((els) => els.map((el) => [el.getAttribute('data-key'), el.textContent ?? '']));
  assert.deepEqual(notes.map(([k]) => k), [...new Set(p.notes)]);
  for (const [k, said] of notes) assert.ok(said !== k, `the note ${k} is said in words`);
  assert.equal(await win().getByTestId('confirm-no').evaluate((el) => el === document.activeElement), true, 'the window starts on Cancel');
}

/** Asks for the plan by act and checks the window against the program's answer. */
async function planned(act: () => Promise<unknown>): Promise<PlanWire> {
  const answer = planAnswer();
  await act();
  const res = await answer;
  assert.equal(res.status(), 200, `the plan was answered: ${await res.text()}`);
  const p = (await res.json()) as PlanWire;
  await windowShows(p);
  return p;
}

const review = () => planned(() => inDoc('[data-testid="design-review"]').click());

/** Runs the plan shown; the run sends the plan's identifier and nothing else. */
async function runPlan(button: RegExp, p: PlanWire) {
  const yes = win().getByTestId('confirm-yes');
  // A plan that destroys data is run by the destructive button, whatever the change.
  assert.match((await yes.textContent()) ?? '', p.confirms ? /^Run and destroy$|^Empty the table$|^Drop the table$/ : button, JSON.stringify(p.statements));
  assert.equal(await yes.evaluate((el) => el.classList.contains('btn-danger')), p.confirms, 'a plan that destroys data has the destructive button');
  const sent = page.waitForRequest((r) => r.url().endsWith('/tables/run'));
  await yes.click();
  assert.deepEqual(JSON.parse((await sent).postData() ?? ''), { plan: p.plan }, 'the run sends the plan’s identifier only');
  await win().waitFor({ state: 'detached', timeout: 30_000 });
}

for (const e of [PG, MDB]) {
  test(`${e.label}: a new table with a column of each class and each kind of default is made as asked`, async () => {
    assert.ok(fixture);
    await openConn(e);
    await treeAct(tableGroup(), 'new');
    await visible(designer());
    assert.equal(await designer().getAttribute('data-fresh'), 'true');
    assert.equal(await byId('design-status').getAttribute('data-staged'), '0');
    // A review with nothing in it says what is missing and sends nothing.
    await inDoc('[data-testid="design-review"]').click();
    const missing = await inDoc('[data-testid="design-problem"]').evaluateAll((els) => els.map((el) => el.getAttribute('data-problem')));
    assert.deepEqual(missing.sort(), ['name_empty', 'no_columns']);
    assert.equal(await win().count(), 0);

    await inDoc('[data-testid="design-name"]').fill('dz_made');
    const cols: Col[] =
      e === PG
        ? [
            { name: 'id', type: 'integer', notNull: true },
            { name: 'qty', type: 'numeric', precision: 8, scale: 2, def: { kind: 'value', text: '1.50' } },
            { name: 'ratio', type: 'double precision' },
            { name: 'label', type: 'character varying', length: 20, notNull: true, def: { kind: 'value', text: "it's" } },
            { name: 'flag', type: 'boolean', def: { kind: 'expression', text: 'true' } },
            { name: 'born', type: 'date', def: { kind: 'null' } },
            { name: 'made', type: 'timestamp with time zone', def: { kind: 'expression', text: 'now()' } },
            { name: 'raw', type: 'bytea' },
            { name: 'doc', type: 'jsonb' },
            { name: 'uid', type: 'uuid' },
            { name: 'tags', type: 'integer', array: true },
          ]
        : [
            { name: 'id', type: 'int', notNull: true },
            { name: 'qty', type: 'decimal', precision: 8, scale: 2, def: { kind: 'value', text: '1.50' } },
            { name: 'ratio', type: 'double' },
            { name: 'label', type: 'varchar', length: 20, notNull: true, def: { kind: 'value', text: "it's" } },
            { name: 'flag', type: 'tinyint', def: { kind: 'expression', text: '1 + 0' } },
            { name: 'born', type: 'date', def: { kind: 'null' } },
            { name: 'made', type: 'datetime', def: { kind: 'expression', text: 'current_timestamp()' } },
            { name: 'raw', type: 'blob' },
            { name: 'mood', type: 'enum', values: ['happy', 'sad'], def: { kind: 'value', text: 'happy' } },
            { name: 'uid', type: 'uuid' },
          ];
    for (const c of cols) await addColumn(c);
    // A parameter outside the type's bounds is said at its field before anything is sent.
    const label = rowNamed('columns', 'label');
    await label.locator('[data-col="name"]').click();
    await field('length').fill('0');
    if (e === PG) {
      await inDoc('[data-testid="design-review"]').click();
      await visible(inDoc('[data-testid="design-problem"][data-problem="param_bounds"]'));
      assert.equal(await win().count(), 0, 'nothing planned');
    }
    await field('length').fill('20');
    // The primary key, in the Keys tab.
    await inDoc('[data-testid="design-tab"][data-tab="keys"]').click();
    await inDoc('[data-testid="design-add"][data-what="primary"]').click();
    await field('columns').selectOption({ label: 'id' });
    assert.equal(await inDoc('[data-testid="design-add"][data-what="primary"]').count(), 0, 'one primary key');
    // An index on the label.
    await inDoc('[data-testid="design-tab"][data-tab="indexes"]').click();
    await inDoc('[data-testid="design-add"][data-what="index"]').click();
    await field('name').fill('dz_made_label_ix');
    await field('parts').selectOption({ label: 'label' });
    await shot(page, `design-new-${e.id}`);

    const p = await review();
    assert.equal(p.confirms, false);
    assert.equal(p.statements.length >= 1, true);
    await runPlan(/^Make the table$/, p);
    // The new table's designer becomes the designer of the table it made, read again.
    await inDoc('[data-testid="designer"][data-table="dz_made"]').waitFor({ state: 'visible' });
    assert.equal(await designer().getAttribute('data-fresh'), 'false');
    await visible(inDoc('[data-testid="design-result"]'));
    await textMatches(byId('design-status'), /^No edit staged\./);
    await inDoc('[data-testid="design-tab"][data-tab="columns"]').click();
    assert.equal(await gridOf('columns').locator('[data-testid="design-row"]').count(), cols.length);
    assert.equal(await gridOf('columns').locator('[data-testid="design-row"][data-state="read"]').count(), cols.length, 'every row as read');
    assert.equal(await cellOf(rowNamed('columns', 'label'), 'type').textContent(), e === PG ? 'character varying(20)' : 'varchar(20)');
    assert.equal(await cellOf(rowNamed('columns', 'qty'), 'type').textContent(), e === PG ? 'numeric(8, 2)' : 'decimal(8, 2)');
    // The doc tab follows the table's name.
    await visible(page.locator('[data-testid="doc-tab"][data-kind="design"][data-name="dz_made"]'));
    // The tree lists the table made.
    await visible(relation('dz_made'));

    // What the engine holds is what was asked.
    const got = columnsOf(e, 'dz_made');
    const at = (name: string) => got.find((l) => l.startsWith(`${name} | `)) ?? `missing ${name}`;
    assert.equal(got.length, cols.length, got.join('\n'));
    if (e === PG) {
      assert.equal(at('id'), 'id | integer | true | -');
      assert.match(at('qty'), /^qty \| numeric\(8,2\) \| false \| .*1\.50/);
      assert.equal(at('ratio'), 'ratio | double precision | false | -');
      assert.equal(at('label'), "label | character varying(20) | true | 'it''s'::character varying");
      assert.equal(at('flag'), 'flag | boolean | false | true');
      // PostgreSQL keeps no default for DEFAULT NULL: a column without one reads NULL.
      assert.equal(at('born'), 'born | date | false | -');
      assert.equal(at('made'), 'made | timestamp with time zone | false | now()');
      assert.equal(at('raw'), 'raw | bytea | false | -');
      assert.equal(at('doc'), 'doc | jsonb | false | -');
      assert.equal(at('uid'), 'uid | uuid | false | -');
      assert.equal(at('tags'), 'tags | integer[] | false | -');
    } else {
      assert.match(at('id'), /^id \| int\(11\) \| true \| -$/);
      assert.equal(at('qty'), 'qty | decimal(8,2) | false | 1.50');
      assert.equal(at('ratio'), 'ratio | double | false | NULL');
      assert.equal(at('label'), "label | varchar(20) | true | 'it''s'");
      assert.match(at('flag'), /^flag \| tinyint\(4\) \| false \| \(?1 \+ 0\)?$/);
      assert.equal(at('born'), 'born | date | false | NULL');
      assert.equal(at('made'), 'made | datetime | false | current_timestamp()');
      assert.equal(at('raw'), 'raw | blob | false | NULL');
      assert.equal(at('mood'), "mood | enum('happy','sad') | false | 'happy'");
      assert.equal(at('uid'), 'uid | uuid | false | NULL');
    }
    assert.ok(constraintsOf(e, 'dz_made').some((l) => (e === PG ? /^dz_made_pkey p$/ : /^PRIMARY PRIMARY KEY$/).test(l)), 'the primary key');
    await closeConn();
    await clean(`${e.label} new table`);
  });

  test(`${e.label}: a container with nothing in it shows its tables’ group with 0 and a + seen at all times; the + opens one designer there, the table made appears under the group, and dropped, the group is 0 again and its tables are not asked on their own`, async () => {
    assert.ok(fixture);
    const f = fixture;
    // PostgreSQL: a new schema of the fixture's own database; MariaDB: a database of its own.
    const place = e === PG ? [f.name, EMPTY_SCHEMA] : [emptyDatabase(f)];
    if (e === PG) labDo(e, `CREATE SCHEMA ${EMPTY_SCHEMA};`);
    else makeEmptyDatabase(f);
    try {
      if ((await byId('ws-close').count()) > 0) await closeConn();
      await connAct(page, e.conn, 'open');
      await visible(byId('server'), 40_000);
      await expandPath(page, place);
      const group = tableGroup();
      await visible(group);
      assert.equal(await page.locator('[data-testid="tree-group"][data-kind="table"]').count(), 1, 'one container is open');
      await textMatches(group.getByTestId('tree-group-count'), /^0$/);
      assert.equal(await byId('tree-empty').count(), 0, 'no "Nothing here." beside the groups');
      const container = page.locator(`[data-testid="tree-container"][data-name=${css(place.at(-1)!)}]`).first();
      const level = Number(await container.getAttribute('aria-level'));
      assert.equal(await group.getAttribute('aria-level'), String(level + 1), 'the group is the empty container’s');
      const counts = await page.locator(`[data-testid="tree-group"][aria-level="${level + 1}"]`).evaluateAll((els) => els.map((el) => `${el.getAttribute('data-kind')} ${el.querySelector('[data-testid="tree-group-count"]')?.textContent}`));
      assert.ok(counts.length >= 2 && counts.every((c) => / 0$/.test(c)), `every group of the empty container counts 0: ${counts.join(', ')}`);

      // The + is on the tables' group only, named as the menu's item is, and seen without a hover or a pick.
      const plus = group.getByTestId('tree-new');
      assert.equal(await byId('tree-new').count(), 1, 'no + on any other row');
      assert.equal(await plus.getAttribute('title'), 'New table');
      assert.equal(await plus.getAttribute('aria-label'), 'New table');
      assert.equal(await plus.getAttribute('tabindex'), '-1', 'out of the Tab order, as the row’s other buttons are');
      await page.mouse.move(1, 1);
      assert.equal(await group.getAttribute('aria-selected'), 'false');
      const opacity = (l: Locator) => l.evaluate((el) => getComputedStyle(el).opacity);
      assert.equal(await opacity(plus), '1', 'the + is seen at all times');
      assert.equal(await opacity(group.getByTestId('tree-act-menu')), '0', 'the menu’s button still waits for a hover');
      // Dense: the row is no taller for its +.
      const views = page.locator('[data-testid="tree-group"][data-kind="view"]').first();
      assert.equal((await group.boundingBox())!.height, (await views.boundingBox())!.height, 'the tables’ group is as tall as a group without a +');
      await shot(page, `design-empty-${e.id}`);

      // The + does what the menu's New table does: a new table's designer in that place;
      // a double click opens one, not two.
      const designTabs = page.locator('[data-testid="doc-tab"][data-kind="design"]');
      const tabsBefore = await designTabs.count();
      await plus.dblclick();
      await visible(designer());
      await page.waitForTimeout(600);
      assert.equal((await designTabs.count()) - tabsBefore, 1, 'a double click on the + opens exactly one new table');
      assert.equal(await designer().getAttribute('data-fresh'), 'true');
      assert.deepEqual(await designer().locator('.crumb-part').allTextContents(), place, 'the designer makes the table in the empty container');
      await inDoc('[data-testid="design-name"]').fill('dz_first');
      await addColumn({ name: 'id', type: e === PG ? 'integer' : 'int', notNull: true });
      const p = await review();
      await runPlan(/^Make the table$/, p);
      await inDoc('[data-testid="designer"][data-table="dz_first"]').waitFor({ state: 'visible' });
      // The tree lists it under the group, which counts it.
      await visible(relation('dz_first'));
      await textMatches(group.getByTestId('tree-group-count'), /^1$/);
      assert.equal(
        lab(e, e === PG ? `SELECT count(*) FROM pg_class WHERE relname = 'dz_first' AND relnamespace = '${EMPTY_SCHEMA}'::regnamespace` : `SELECT count(*) FROM information_schema.tables WHERE table_schema = '${emptyDatabase(f)}' AND table_name = 'dz_first'`),
        '1',
        'the engine holds the table in that place',
      );

      // Dropped from the tree, with the refresh's listing answered before its counts
      // (the counts are held until then): the tables are listed on their own for a
      // moment, and that listing goes once the counts agree.
      const placeJson = JSON.stringify(place);
      const LIST = /\/api\/v1\/connections\/[^/]+\/list$/;
      const KINDS = /\/api\/v1\/connections\/[^/]+\/kinds$/;
      const bodyOf = (r: Request) => {
        try {
          return JSON.parse(r.postData() ?? 'null') as { path?: string[]; kinds?: string[] } | null;
        } catch {
          return null;
        }
      };
      const atPlace = (r: Request) => JSON.stringify(bodyOf(r)?.path) === placeJson;
      let listsAnswered = 0;
      const ownAsked: string[] = [];
      const onResponse = (res: Response) => {
        const r = res.request();
        if (r.method() === 'POST' && LIST.test(new URL(r.url()).pathname) && atPlace(r) && !bodyOf(r)?.kinds) listsAnswered++;
      };
      const onRequest = (r: Request) => {
        if (r.method() === 'POST' && LIST.test(new URL(r.url()).pathname) && atPlace(r) && bodyOf(r)?.kinds?.includes('table')) ownAsked.push(r.postData() ?? '');
      };
      let armedAt: number | null = null;
      let held = 0;
      page.on('response', onResponse);
      page.on('request', onRequest);
      await page.route(KINDS, async (route) => {
        if (armedAt !== null && atPlace(route.request())) {
          const from = armedAt;
          held++;
          const until = Date.now() + 15_000;
          while (listsAnswered <= from && Date.now() < until) await new Promise((r) => setTimeout(r, 50));
        }
        await route.continue().catch(() => undefined);
      });
      try {
        await treeAct(relation('dz_first'), 'drop');
        const dropPlan = await planned(async () => undefined);
        assert.equal(dropPlan.confirms, true);
        armedAt = listsAnswered;
        await runPlan(/^Drop the table$/, dropPlan);
        if ((await byId('design-dropped-note').count()) > 0) await byId('design-dropped-close').click();
        await relation('dz_first').waitFor({ state: 'detached', timeout: 30_000 });
        await textMatches(group.getByTestId('tree-group-count'), /^0$/);
        const until = Date.now() + 15_000;
        while ((await group.getAttribute('aria-expanded')) !== null && Date.now() < until) await page.waitForTimeout(100);
        assert.equal(await group.getAttribute('aria-expanded'), null, 'Tables 0 is not expandable, as a group with nothing in it');
        assert.equal(await group.getByTestId('tree-new').count(), 1, 'the + is still there');
        assert.ok(held >= 1, 'the counts were held until the listing was answered');
        assert.ok(ownAsked.length >= 1, 'the bad order was met: the tables were asked on their own meanwhile');
        armedAt = null;

        // One quiet refresh of the tree asks the place again, and the tables on their own no more.
        ownAsked.length = 0;
        const kindsAgain = page.waitForResponse((res) => KINDS.test(new URL(res.url()).pathname) && atPlace(res.request()));
        const listAgain = page.waitForResponse((res) => LIST.test(new URL(res.url()).pathname) && atPlace(res.request()) && !bodyOf(res.request())?.kinds);
        await byId('tree-refresh').click();
        await Promise.all([kindsAgain, listAgain]);
        await page.waitForTimeout(1_500);
        assert.deepEqual(ownAsked, [], 'no listing of the tables on their own is asked for that place');
        assert.equal(await group.getAttribute('aria-expanded'), null);
      } finally {
        await page.unroute(KINDS);
        page.off('response', onResponse);
        page.off('request', onRequest);
      }
      await closeConn();
    } finally {
      if (e === PG) labDo(e, `DROP SCHEMA IF EXISTS ${EMPTY_SCHEMA} CASCADE;`);
      else dropEmptyDatabase(f);
    }
    assert.equal(lab(e, e === PG ? `SELECT count(*) FROM pg_namespace WHERE nspname = '${EMPTY_SCHEMA}'` : `SELECT count(*) FROM information_schema.schemata WHERE schema_name = '${emptyDatabase(f)}'`), '0', 'the empty container is gone');
    await clean(`${e.label} empty container`);
  });

  test(`${e.label}: a column added, changed, renamed and dropped, by the keyboard too; Cancel in the confirmation changes nothing`, async () => {
    labDo(
      e,
      e === PG
        ? `CREATE TABLE public.dz_alter (id integer PRIMARY KEY, name varchar(20) NOT NULL, note text, old integer); INSERT INTO public.dz_alter VALUES (1, 'one', 'n1', 7), (2, 'two', NULL, 8);`
        : `CREATE TABLE dz_alter (id INT PRIMARY KEY, name VARCHAR(20) NOT NULL, note TEXT NULL, old INT NULL) ENGINE=InnoDB; INSERT INTO dz_alter VALUES (1, 'one', 'n1', 7), (2, 'two', NULL, 8);`,
    );
    await openConn(e);
    // The table's object document is open beside the designer: it reads again after the run.
    await openRelationDoc(page, 'dz_alter');
    await treeAct(relation('dz_alter'), 'design');
    await visible(designer());
    await gridOf('columns').waitFor({ state: 'visible' });

    // Change the name's length (the detail), then take it back with Ctrl+Z and make it again.
    const name = rowNamed('columns', 'name');
    await cellOf(name, 'name').click();
    await field('length').fill('40');
    assert.equal(await name.getAttribute('data-state'), 'changed');
    await cellOf(name, 'name').click();
    await page.keyboard.press('Control+z');
    assert.equal(await name.getAttribute('data-state'), 'read', 'Ctrl+Z takes the row back');
    await field('length').fill('40');
    // Rename the note with F2 in its cell.
    await cellOf(rowNamed('columns', 'note'), 'name').click();
    await page.keyboard.press('F2');
    const input = inDoc('[data-testid="design-input"]');
    await visible(input);
    await input.fill('remark');
    await input.press('Enter');
    assert.equal(await rowNamed('columns', 'remark').getAttribute('data-state'), 'changed');
    // Drop the old column with Delete.
    await cellOf(rowNamed('columns', 'old'), 'name').click();
    await page.keyboard.press('Delete');
    assert.equal(await rowNamed('columns', 'old').getAttribute('data-state'), 'dropped');
    // Add a column with Insert.
    await cellOf(rowNamed('columns', 'id'), 'name').click();
    await page.keyboard.press('Insert');
    const added = gridOf('columns').locator('[data-testid="design-row"]').last();
    assert.equal(await added.getAttribute('data-state'), 'added');
    await cellText(added, 'name', 'qty');
    await field('type').selectOption({ label: e === PG ? 'integer' : 'int' });
    await field('nullable').uncheck();
    await field('default').selectOption('value');
    await field('default_text').fill('0');
    assert.equal(await byId('design-status').getAttribute('data-staged'), '4');

    // The plan drops a column: the window names it and is the confirmation; Cancel changes nothing.
    let p = await review();
    assert.equal(p.confirms, true);
    const destroyed = await win().locator('[data-testid="plan-destroyed"]').evaluateAll((els) => els.map((el) => [el.getAttribute('data-what'), el.textContent]));
    assert.ok(destroyed.some(([w, text]) => w === 'column' && /\bold\b/.test(text ?? '')), JSON.stringify(destroyed));
    await shot(page, `design-alter-confirm-${e.id}`);
    await win().getByTestId('confirm-no').click();
    await win().waitFor({ state: 'detached' });
    assert.ok(columnsOf(e, 'dz_alter').some((l) => l.startsWith('old | ')), 'nothing changed');
    assert.equal(await byId('design-status').getAttribute('data-staged'), '4', 'the edits are kept');

    p = await review();
    await runPlan(/^Run and destroy$/, p);
    await visible(inDoc('[data-testid="design-result"]'));
    const got = columnsOf(e, 'dz_alter');
    assert.deepEqual(
      got.map((l) => l.split(' | ')[0]),
      ['id', 'name', 'remark', 'qty'],
    );
    assert.match(got[1]!, e === PG ? /^name \| character varying\(40\) \| true/ : /^name \| varchar\(40\) \| true/);
    assert.match(got[3]!, e === PG ? /^qty \| integer \| true \| 0$/ : /^qty \| int\(11\) \| true \| 0$/);
    assert.equal(lab(e, `SELECT count(*) FROM ${e.q(fixture!, 'dz_alter')} WHERE qty = 0`), '2', 'the rows kept, with the default');
    // The designer read the table again; the object document did too.
    await visible(rowNamed('columns', 'remark'));
    assert.equal(await gridOf('columns').locator('[data-testid="design-row"]').count(), 4);
    await page.locator('[data-testid="doc-tab"][data-kind="object"][data-name="dz_alter"]').getByRole('tab').click();
    await inDoc('[data-testid="tab-columns"]').click();
    await textMatches(inDoc('[data-testid="columns"]'), /remark/);
    await closeConn();
    await clean(`${e.label} alter`);
  });

  test(`${e.label}: a unique key, a foreign key, a check and an index are added as asked`, async () => {
    labDo(
      e,
      e === PG
        ? `CREATE TABLE public.dz_parent (id integer PRIMARY KEY); CREATE TABLE public.dz_child (id integer PRIMARY KEY, parent_id integer, code varchar(10), amount integer);`
        : `CREATE TABLE dz_parent (id INT PRIMARY KEY) ENGINE=InnoDB; CREATE TABLE dz_child (id INT PRIMARY KEY, parent_id INT NULL, code VARCHAR(10) NULL, amount INT NULL) ENGINE=InnoDB;`,
    );
    await openDesigner(e, 'dz_child');
    await inDoc('[data-testid="design-tab"][data-tab="keys"]').click();
    await inDoc('[data-testid="design-add"][data-what="unique"]').click();
    await field('name').fill('dz_child_code_uq');
    await field('columns').selectOption({ label: 'code' });

    await inDoc('[data-testid="design-tab"][data-tab="foreign"]').click();
    await inDoc('[data-testid="design-add"][data-what="foreign"]').click();
    await field('name').fill('dz_child_parent_fk');
    await field('columns').selectOption({ label: 'parent_id' });
    await field('target').fill('dz_parent');
    await visible(inDoc('[data-testid="design-detail"] select[data-field="target_column:0"]'));
    await field('target_column:0').selectOption('id');
    await field('on_delete').selectOption('cascade');

    await inDoc('[data-testid="design-tab"][data-tab="checks"]').click();
    await inDoc('[data-testid="design-add"][data-what="check"]').click();
    await field('name').fill('dz_child_amount_ck');
    await field('expression').fill('amount >= 0');

    await inDoc('[data-testid="design-tab"][data-tab="indexes"]').click();
    await inDoc('[data-testid="design-add"][data-what="index"]').click();
    await field('name').fill('dz_child_amount_ix');
    await field('parts').selectOption({ label: 'amount' });
    // Only what the engine offers exists: a condition on PostgreSQL, prefix lengths on MariaDB.
    assert.equal(await field('condition').count(), e === PG ? 1 : 0);
    assert.equal(await field('prefix:amount').count(), e === MDB ? 1 : 0);
    if (e === PG) await field('condition').fill('amount > 0');
    assert.equal(await byId('design-status').getAttribute('data-staged'), '4');
    await shot(page, `design-keys-${e.id}`);

    const p = await review();
    assert.equal(p.confirms, false);
    await runPlan(/^Run the change$/, p);
    await visible(inDoc('[data-testid="design-result"]'));
    const cons = constraintsOf(e, 'dz_child');
    if (e === PG) {
      assert.deepEqual(cons, ['dz_child_amount_ck c', 'dz_child_code_uq u', 'dz_child_parent_fk f', 'dz_child_pkey p']);
      assert.match(lab(e, `SELECT indexdef FROM pg_indexes WHERE indexname = 'dz_child_amount_ix'`), /WHERE \(amount > 0\)/);
      assert.equal(lab(e, `SELECT confdeltype FROM pg_constraint WHERE conname = 'dz_child_parent_fk'`), 'c');
    } else {
      assert.deepEqual(cons, ['PRIMARY PRIMARY KEY', 'dz_child_amount_ck CHECK', 'dz_child_code_uq UNIQUE', 'dz_child_parent_fk FOREIGN KEY']);
      assert.equal(lab(e, `SELECT count(*) FROM information_schema.statistics WHERE table_schema = '${fixture!.name}' AND index_name = 'dz_child_amount_ix'`), '1');
      assert.equal(lab(e, `SELECT delete_rule FROM information_schema.referential_constraints WHERE constraint_schema = '${fixture!.name}' AND constraint_name = 'dz_child_parent_fk'`), 'CASCADE');
    }
    // The designer read them back as read parts.
    await inDoc('[data-testid="design-tab"][data-tab="foreign"]').click();
    await visible(rowNamed('foreign', 'dz_child_parent_fk'));
    assert.equal(await rowNamed('foreign', 'dz_child_parent_fk').getAttribute('data-state'), 'read');
    await closeConn();
    await clean(`${e.label} keys`);
  });

  test(`${e.label}: rename, empty and drop from the tree, each shown and confirmed in the tool’s own window`, async () => {
    labDo(
      e,
      e === PG
        ? `CREATE TABLE public.dz_rtd (id integer PRIMARY KEY, v text); INSERT INTO public.dz_rtd VALUES (1, 'a'), (2, 'b'), (3, 'c');`
        : `CREATE TABLE dz_rtd (id INT PRIMARY KEY, v TEXT) ENGINE=InnoDB; INSERT INTO dz_rtd VALUES (1, 'a'), (2, 'b'), (3, 'c');`,
    );
    await openConn(e);
    // The document opens on the tab last used (an earlier test left it on the columns).
    await relation('dz_rtd').dblclick();
    await visible(page.locator('[data-testid="doc-tab"][data-kind="object"][data-name="dz_rtd"]'));

    // Rename: the new name asked in the tool's own window, then the plan.
    await treeAct(relation('dz_rtd'), 'rename');
    await visible(byId('rename-window'));
    await byId('rename-name').fill('dz_rtd2');
    let p = await planned(() => byId('rename-window').getByTestId('confirm-yes').click());
    assert.equal(p.confirms, false);
    await runPlan(/^Rename the table$/, p);
    await visible(relation('dz_rtd2'));
    await visible(page.locator('[data-testid="doc-tab"][data-kind="object"][data-name="dz_rtd2"]'));
    assert.equal(await page.locator('[data-testid="doc-tab"][data-name="dz_rtd"]').count(), 0, 'the document follows the new name');
    assert.ok(tableExists(e, 'dz_rtd2') && !tableExists(e, 'dz_rtd'));

    // Empty: confirmed in the plan's window; Cancel changes nothing.
    await treeAct(relation('dz_rtd2'), 'truncate', 'other mouse button');
    p = await planned(async () => undefined);
    assert.equal(p.confirms, true);
    assert.deepEqual(await win().locator('[data-testid="plan-destroyed"]').evaluateAll((els) => els.map((el) => el.getAttribute('data-what'))), ['rows']);
    await shot(page, `design-truncate-${e.id}`);
    await win().getByTestId('confirm-no').click();
    await win().waitFor({ state: 'detached' });
    assert.equal(lab(e, `SELECT count(*) FROM ${e.q(fixture!, 'dz_rtd2')}`), '3', 'Cancel changes nothing');
    await treeAct(relation('dz_rtd2'), 'truncate');
    p = await planned(async () => undefined);
    await runPlan(/^Empty the table$/, p);
    assert.equal(lab(e, `SELECT count(*) FROM ${e.q(fixture!, 'dz_rtd2')}`), '0');
    // The open document read its rows again.
    await page.locator('[data-testid="doc-tab"][data-kind="object"][data-name="dz_rtd2"]').getByRole('tab').click();
    await inDoc('[data-testid="tab-data"]').click();
    await visible(inDoc('[data-testid="grid-empty"]'));

    // Drop: the window names the table; the document closes with a line that says so.
    await treeAct(relation('dz_rtd2'), 'drop');
    p = await planned(async () => undefined);
    assert.equal(p.confirms, true);
    assert.deepEqual(await win().locator('[data-testid="plan-destroyed"]').evaluateAll((els) => els.map((el) => el.getAttribute('data-what'))), ['table']);
    await runPlan(/^Drop the table$/, p);
    await visible(byId('design-dropped-note'));
    assert.match((await byId('design-dropped-note').textContent()) ?? '', /dz_rtd2/);
    assert.equal(await page.locator('[data-testid="doc-tab"][data-name="dz_rtd2"]').count(), 0);
    assert.equal(tableExists(e, 'dz_rtd2'), false);
    await relation('dz_rtd2').waitFor({ state: 'detached' });
    await byId('design-dropped-close').click();
    await closeConn();
    await clean(`${e.label} rename truncate drop`);
  });

  test(`${e.label}: a table changed elsewhere is refused, the edits are listed, and Read again recovers`, async () => {
    labDo(
      e,
      e === PG ? `CREATE TABLE public.dz_stale (id integer PRIMARY KEY, note varchar(20));` : `CREATE TABLE dz_stale (id INT PRIMARY KEY, note VARCHAR(20) NULL) ENGINE=InnoDB;`,
    );
    await openDesigner(e, 'dz_stale');
    await cellText(rowNamed('columns', 'note'), 'comment', 'first comment');
    labDo(e, e === PG ? `ALTER TABLE public.dz_stale ALTER COLUMN note TYPE varchar(30);` : `ALTER TABLE dz_stale MODIFY note VARCHAR(30) NULL;`);
    // The program refuses it at the plan or at the run; either way nothing changed.
    const answer = planAnswer();
    await inDoc('[data-testid="design-review"]').click();
    const res = await answer;
    if (res.status() === 200) await runPlan(/^Run the change$/, (await res.json()) as PlanWire).catch(() => undefined);
    await visible(win().locator('[data-testid="plan-problem"][data-code="structure_changed"]'));
    assert.match((await win().getByTestId('confirm-yes').textContent()) ?? '', /^Read the table again$/);
    await shot(page, `design-stale-${e.id}`);
    await win().getByTestId('confirm-yes').click();
    await win().waitFor({ state: 'detached' });
    await visible(inDoc('[data-testid="design-lost"]'));
    const lost = await inDoc('[data-testid="design-lost-edit"]').evaluateAll((els) => els.map((el) => [el.getAttribute('data-part'), el.getAttribute('data-state'), el.textContent]));
    assert.equal(lost.length, 1);
    assert.equal(lost[0]![0], 'columns');
    assert.match(lost[0]![2] ?? '', /note/);
    await textMatches(cellOf(rowNamed('columns', 'note'), 'type'), e === PG ? /^character varying\(30\)$/ : /^varchar\(30\)$/);
    assert.equal(await byId('design-status').getAttribute('data-staged'), '0', 'nothing applied silently');
    assert.equal(lab(e, e === PG ? `SELECT coalesce(col_description('public.dz_stale'::regclass, 2), '-')` : `SELECT IF(column_comment = '', '-', column_comment) FROM information_schema.columns WHERE table_schema = '${fixture!.name}' AND table_name = 'dz_stale' AND column_name = 'note'`), '-');
    // Made again on the table as it is now, it runs.
    await cellText(rowNamed('columns', 'note'), 'comment', 'first comment');
    const p = await review();
    await runPlan(/^Run the change$/, p);
    assert.equal(lab(e, e === PG ? `SELECT col_description('public.dz_stale'::regclass, 2)` : `SELECT column_comment FROM information_schema.columns WHERE table_schema = '${fixture!.name}' AND table_name = 'dz_stale' AND column_name = 'note'`), 'first comment');
    await closeConn();
    await clean(`${e.label} stale`);
  });

  test(`${e.label}: a lock held elsewhere is said in time; Try again plans again and runs once it is free`, async () => {
    assert.ok(fixture);
    labDo(e, e === PG ? `CREATE TABLE public.dz_lock (id integer PRIMARY KEY);` : `CREATE TABLE dz_lock (id INT PRIMARY KEY) ENGINE=InnoDB;`);
    await openDesigner(e, 'dz_lock');
    await addColumn({ name: 'extra', type: e === PG ? 'integer' : 'int' });
    const first = await review();
    const hold = inBackground(
      e.id,
      fixture,
      e === PG ? `BEGIN; LOCK TABLE public.dz_lock IN ACCESS SHARE MODE; SELECT pg_sleep(12); COMMIT;` : `START TRANSACTION; SELECT * FROM dz_lock; DO SLEEP(12); COMMIT;`,
    );
    if (e === PG) await labUntil(e.id, fixture, `SELECT count(*) FROM pg_locks l JOIN pg_class c ON c.oid = l.relation WHERE c.relname = 'dz_lock' AND l.mode = 'AccessShareLock' AND l.granted AND l.pid <> pg_backend_pid()`, /^[1-9]/);
    else await labUntil(e.id, fixture, `SELECT count(*) FROM information_schema.processlist WHERE info LIKE 'DO SLEEP%'`, /^1$/);
    const started = Date.now();
    await win().getByTestId('confirm-yes').click();
    await visible(win().locator('[data-testid="plan-problem"][data-code="locked"]'), 15_000);
    const took = Date.now() - started;
    assert.ok(took < 10_000, `said in ${took} ms`);
    assert.match((await win().getByTestId('confirm-yes').textContent()) ?? '', /^Try again$/);
    assert.ok(!columnsOf(e, 'dz_lock').some((l) => l.startsWith('extra | ')), 'nothing changed');
    await shot(page, `design-locked-${e.id}`);
    await hold.ended;
    const again = await planned(() => win().getByTestId('confirm-yes').click());
    assert.notEqual(again.plan, first.plan, 'a new plan');
    await runPlan(/^Run the change$/, again);
    assert.ok(columnsOf(e, 'dz_lock').some((l) => l.startsWith('extra | ')));
    await closeConn();
    await clean(`${e.label} locked`);
  });

  test(`${e.label}: an expression the program refuses changes nothing and is marked at its field`, async () => {
    labDo(e, e === PG ? `CREATE TABLE public.dz_expr (id integer PRIMARY KEY);` : `CREATE TABLE dz_expr (id INT PRIMARY KEY) ENGINE=InnoDB;`);
    await openDesigner(e, 'dz_expr');
    await addColumn({ name: 'bad', type: e === PG ? 'integer' : 'int', def: { kind: 'expression', text: '1; select 2' } });
    const answer = planAnswer();
    await inDoc('[data-testid="design-review"]').click();
    const res = await answer;
    assert.equal(res.status(), 400);
    await visible(win().locator('[data-testid="plan-problem"][data-code="invalid_request"]'));
    assert.match((await win().locator('[data-testid="plan-problem"]').textContent()) ?? '', /holds the end of a statement/);
    assert.equal(await win().locator('[data-testid="plan-statement"]').count(), 0, 'no plan shown');
    assert.match((await win().getByTestId('confirm-yes').textContent()) ?? '', /^Back to the edits$/);
    await win().getByTestId('confirm-yes').click();
    await win().waitFor({ state: 'detached' });
    await visible(inDoc('[data-testid="design-refused"]'));
    assert.match((await inDoc('[data-testid="design-refused"]').textContent()) ?? '', /bad.*holds the end of a statement/);
    assert.equal(await cellOf(rowNamed('columns', 'bad'), 'default').getAttribute('aria-invalid'), 'true', 'marked at its field');
    assert.equal(await rowNamed('columns', 'bad').getAttribute('data-state'), 'added', 'the edit is kept');
    assert.deepEqual(columnsOf(e, 'dz_expr').map((l) => l.split(' | ')[0]), ['id'], 'nothing changed');
    await closeConn();
    await clean(`${e.label} refused expression`);
  });
}
