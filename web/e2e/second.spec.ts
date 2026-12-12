// The second independent review's findings, checked in an installed browser
// against the real program and the lab's real PostgreSQL and MariaDB: the
// setup code's file; buttons that keep their label in every state; look-alike
// names and spaces shown as marks; drawing that stays in its box; the tree
// that refreshes by itself; the confirmation window that names its connection,
// places each statement and sends exactly what it shows; a SQL window closed
// behind the confirmation; the Stop window; a script too large to send; the
// cover when the program does not answer; any 401 ending the page. Run with
// `npm run e2e`.

import assert from 'node:assert/strict';
import { after, afterEach, before, test } from 'node:test';

import type { Locator, Page } from 'playwright-core';

import {
  css,
  cspViolations,
  current,
  expandPath,
  dropFixture,
  leftovers,
  makeFixture,
  MARIADB_PORT,
  openBrowser,
  openConnectionsDoc,
  openRelationDoc,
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
} from './harness.ts';

const ADMIN_PASSWORD = `second-${Math.random().toString(36).slice(2)}-admin-password`;
const SAME = 'Same name';
const ZALGO = 'z' + '\u0301\u0308'.repeat(12);
/** Names that a screen drawing them plainly would show the same, or nearly. */
const LOOKALIKE = ['report', ' report', 'report ', 'r\u0435port', 're  port', 'report\u00A0'];

let program: Program;
let fixture: Fixture | null = null;
let g: Guarded;
let page: Page;

before(async () => {
  program = await startProgram('second');
  fixture = makeFixture();
  const id = (s: string) => `"${s.replace(/"/g, '""')}"`;
  pgAs(
    fixture,
    `${LOOKALIKE.map((n) => `CREATE TABLE public.${id(n)} (v text);`).join('\n')}
CREATE TABLE public.${id(ZALGO)} (v text);
INSERT INTO public."report" VALUES ('  two leading'), ('two trailing  '), ('a  b'), ('a b'), ('   '), (''), ('empty'), (NULL), ('NULL'), ('a\u00A0b');
COMMENT ON TABLE public."report" IS 'see \u202E here';
CREATE TABLE public.scratch (id integer);
CREATE TABLE public.gone_soon (id integer);
CREATE TABLE public.users (id integer PRIMARY KEY, name text);
CREATE TABLE public.bin_or_text (b bytea, t text);
INSERT INTO public.bin_or_text VALUES (decode('01020304', 'hex'), 'binary, 4 B');`,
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

// A failed test leaves a new window of the same sign-in at the start, so the
// next test's setup begins from a known place (harness.ts, renewPage).
afterEach(async (t) => {
  if (!t.passed) {
    page = await renewPage(g);
    // The console ids are learnt from the requests of the window in use.
    watchConsoles(page);
  }
});

/** A part of the page by its test id, outside the documents that are not shown. */
const byId = (id: string) => shownId(page, id);

async function clean(label: string, expected: RegExp[] = []) {
  const csp = await cspViolations(page);
  const left = g.problems.filter((p) => !expected.some((re) => re.test(p)));
  g.problems.length = 0;
  assert.deepEqual([...left, ...csp.map((c) => `CSP violation: ${c}`)], [], `after ${label}`);
}

// Written here, not imported from the screens' code: the check must not share
// a mistake with what it checks.
const APPLIED = /[\p{Cc}\p{Cf}\p{Cs}\p{Zl}\p{Zp}\p{Default_Ignorable_Code_Point}\u00A0\u1680\u2000-\u200A\u202F\u205F\u3000\u2800]/u;

async function noUnmarked(where: string) {
  const bad = await page.evaluate((src) => {
    const re = new RegExp(src, 'u');
    const plain = (s: string) => s.replace(/\r\n|[\t\n]/g, '');
    const out: string[] = [];
    const w = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
    for (let n = w.nextNode(); n; n = w.nextNode()) {
      const p = n.parentElement;
      if (p?.closest('textarea, input, script, style')) continue;
      if (re.test(plain(n.nodeValue ?? ''))) out.push(`text in <${p?.tagName.toLowerCase()}>: ${JSON.stringify(n.nodeValue)}`);
    }
    for (const el of document.body.querySelectorAll('*')) {
      for (const a of ['title', 'aria-label', 'alt', 'placeholder']) {
        const v = el.getAttribute(a);
        if (v && re.test(plain(v))) out.push(`${a} of <${el.tagName.toLowerCase()}>: ${JSON.stringify(v)}`);
      }
    }
    return out;
  }, APPLIED.source);
  assert.deepEqual(bad, [], `a character applied rather than shown as a mark: ${where}`);
}

/**
 * The text an element shows with every mark turned back into the character it
 * stands for: what a person reading the window is told will be sent.
 */
async function unmarkedText(l: Locator): Promise<string> {
  return l.evaluate((root) => {
    let out = '';
    const walk = (node: Node) => {
      if (node.nodeType === Node.TEXT_NODE) {
        out += node.nodeValue ?? '';
        return;
      }
      if (!(node instanceof HTMLElement)) return;
      const mark = node.getAttribute('data-mark');
      if (mark === 'break') {
        out += node.getAttribute('data-crlf') === 'true' ? '\r\n' : '\n';
        return;
      }
      if (mark) {
        out += String.fromCodePoint(parseInt(mark.slice(2), 16));
        return;
      }
      for (const c of node.childNodes) walk(c);
    };
    walk(root);
    return out;
  });
}

/** The colours a person sees: the text colour and the background behind it, transparency resolved. */
async function colours(l: Locator): Promise<{ fg: string; bg: string; ratio: number }> {
  return l.evaluate((el) => {
    const parse = (c: string): [number, number, number, number] => {
      const m = /rgba?\(([\d.]+),\s*([\d.]+),\s*([\d.]+)(?:,\s*([\d.]+))?\)/.exec(c);
      return m ? [Number(m[1]), Number(m[2]), Number(m[3]), m[4] === undefined ? 1 : Number(m[4])] : [255, 255, 255, 1];
    };
    const over = (top: [number, number, number, number], under: [number, number, number]): [number, number, number] => [
      top[0] * top[3] + under[0] * (1 - top[3]),
      top[1] * top[3] + under[1] * (1 - top[3]),
      top[2] * top[3] + under[2] * (1 - top[3]),
    ];
    const behind = (e: Element | null): [number, number, number] => {
      if (!e) return [255, 255, 255];
      const c = parse(getComputedStyle(e).backgroundColor);
      if (c[3] >= 1) return [c[0], c[1], c[2]];
      return over(c, behind(e.parentElement));
    };
    const bg = behind(el);
    const fg = over(parse(getComputedStyle(el).color), bg);
    const lum = (rgb: [number, number, number]) => {
      const ch = rgb.map((x) => {
        const v = x / 255;
        return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
      });
      return 0.2126 * ch[0]! + 0.7152 * ch[1]! + 0.0722 * ch[2]!;
    };
    const [a, b] = [lum(fg), lum(bg)].sort((x, y) => y - x);
    return { fg: `rgb(${fg.map(Math.round).join(', ')})`, bg: `rgb(${bg.map(Math.round).join(', ')})`, ratio: (a! + 0.05) / (b! + 0.05) };
  });
}

/** Every state of a button: at rest, under the pointer, with keyboard focus, pressed. Each keeps its label readable. */
async function buttonStates(l: Locator, label: string): Promise<string[]> {
  const bad: string[] = [];
  const check = async (state: string) => {
    await page.waitForTimeout(250); // past any transition
    const c = await colours(l);
    if (c.ratio < 4.5) bad.push(`${label} ${state}: ${c.fg} on ${c.bg} is ${c.ratio.toFixed(2)}:1`);
  };
  await page.mouse.move(1, 1);
  await l.evaluate((el) => (el as HTMLElement).blur());
  await check('at rest');
  await l.hover();
  await check('under the pointer');
  await page.mouse.move(1, 1);
  await page.keyboard.press('Shift');
  await l.focus();
  await check('with keyboard focus');
  await l.hover();
  await page.mouse.down();
  await check('pressed');
  await page.mouse.move(1, 1);
  await page.mouse.up();
  await l.evaluate((el) => (el as HTMLElement).blur());
  return bad;
}

const openTreePath = (path: string[]) => expandPath(page, path);

const relationItem = (name: string) => page.locator(`[data-testid="tree-relation"][data-name=${css(name)}]`);

const openRelation = (name: string) => openRelationDoc(page, name);

/** Closes a tree container and opens it again, by its twisty: it is listed again at once. */
async function reopen(node: Locator) {
  await node.getByTestId('tree-twisty').click();
  await node.getByTestId('tree-twisty').click();
}

/** Closes the open connection from its row in the tree; its documents close with it. */
async function closeConnection() {
  await page.getByTestId('ws-close').first().click();
  await page.getByTestId('server').waitFor({ state: 'detached' });
}

async function waitRunEnd() {
  await page.locator('[data-testid="sql-running"]').waitFor({ state: 'detached', timeout: 60_000 });
}

async function addPg(name: string, database: string, user?: string) {
  assert.ok(fixture);
  await byId('tree-add').click();
  await visible(byId('conn-form'));
  await byId('driver-postgresql').check();
  await page.locator('#conn-name').fill(name);
  await page.locator('#f-host').fill('127.0.0.1');
  await page.locator('#f-port').fill(PG_PORT);
  await page.locator('#f-tls').selectOption('encrypt');
  await page.locator('#f-user').fill(user ?? fixture.name);
  await page.locator('#f-database').fill(database);
  await page.locator('#f-password').fill(fixture.password);
}

const focused = () => page.evaluate(() => ({ tag: document.activeElement?.tagName ?? null, text: document.activeElement?.textContent ?? '' }));

/** The connection's own console id, from the run requests the page made. */
const consoleIds: string[] = [];

/** Learns the console ids from a window's run requests. */
function watchConsoles(p: Page) {
  p.on('request', (r) => {
    const m = /\/consoles\/([^/]+)\/run$/.exec(new URL(r.url()).pathname);
    if (m) consoleIds.push(decodeURIComponent(m[1]!));
  });
}

// --- where each test starts ---------------------------------------------------
// Each test after the setup brings the page to what it needs by itself. When
// the test before it passed and left that, these do nothing; when it failed,
// the page is a new window of the same sign-in with nothing open (harness.ts,
// renewPage), and these open, or make, what is needed.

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

/** Shows the Connections document, opening it if it is not open, and waits for its list. */
async function ensureConnectionsDoc() {
  if ((await byId('connections').count()) === 0) await openConnectionsDoc(page);
  await visible(byId('connections').locator('[data-testid="conn-row"], [data-testid="conn-empty"]'));
}

/** The row of the saved connection to the fixture's own database, in the Connections document. */
const mineRow = () => byId('conn-row').filter({ hasText: `First database: ${fixture!.name}` }).first();

/**
 * Shows the Connections document with the saved connection to the fixture's
 * own database in it: the buttons test makes it; when that test failed before
 * it saved, it is made here.
 */
async function ensureMine() {
  await ensureConnectionsDoc();
  if ((await mineRow().count()) > 0) return;
  await addPg(SAME, fixture!.name);
  await byId('conn-save').click();
  await visible(byId('conn-note'));
}

/** Opens the saved connection to the fixture's own database unless this page shows it open already. */
async function ensureOpen() {
  if ((await page.locator(`[data-testid="tree-conn"][data-name=${css(SAME)}] [data-testid="ws-close"]`).count()) > 0) return;
  await ensureMine();
  await mineRow().click();
  await byId('conn-open').click();
  await visible(byId('server'), 40_000);
}

/**
 * Expands the tree's containers along a path where they are not expanded yet.
 * Unlike openTreePath it clicks nothing that is open already, so a page left
 * as needed is not touched; a twisty it clicks picks its container, the place
 * a new console opens in.
 */
async function ensurePath(path: string[]) {
  for (const name of path) {
    const node = page.locator(`[data-testid="tree-container"][data-name=${css(name)}]`).first();
    await node.waitFor({ state: 'visible' });
    if ((await node.getAttribute('aria-expanded')) !== 'true') await node.getByTestId('tree-twisty').click();
  }
}

/** The connection to the fixture's database open, its public schema expanded and picked when it was not. */
async function ensurePublic() {
  await ensureOpen();
  await ensurePath([fixture!.name, 'public']);
}

/** Shows the SQL tab unless it is the document shown now. */
async function ensureConsole() {
  if ((await current(page).locator('[data-testid="sql-area"]').count()) === 0) await toConsole(page);
}

test('first run when the program asks for the setup code: the setup screen says where the code is, in both languages; after setup the focus is on the heading', async () => {
  watchConsoles(page);
  // Every request carries a header a proxy adds: the program does not take
  // this page for plainly local and asks it for the code (setup.go), for real.
  await page.setExtraHTTPHeaders({ Via: '1.1 harness' });
  await page.goto('/');
  await visible(byId('setup'));
  await visible(byId('setup-code'));
  assert.equal(await byId('setup-no-code').count(), 0, 'the sentence for a setup without the code is not shown');
  assert.equal(await page.evaluate(() => document.activeElement?.id), 'setup-code', 'the focus is on the code field');
  assert.ok(/Setup code: /.test(program.output()) === false, 'the program printed no code: its output is not a terminal');
  await textMatches(page.locator('#setup-code-help'), /setup-code\.txt in CelikDBManager's data directory/);
  await textMatches(page.locator('#setup-code-help'), /started in a terminal window, it writes the code itself too/);
  await shot(page, 'first-run-setup-code-en');
  await prefs(page, { lang: 'tr' });
  await textMatches(page.locator('#setup-code-help'), /veri dizinindeki setup-code\.txt dosyasındadır/);
  await shot(page, 'first-run-setup-code-tr');
  await prefs(page, { lang: 'en' });
  // No code: the problem names the file too.
  await page.locator('#pw').fill(ADMIN_PASSWORD);
  await page.locator('#pw2').fill(ADMIN_PASSWORD);
  await page.locator('form button[type="submit"]').click();
  await textMatches(byId('setup-code-problem'), /setup-code\.txt in the program's data directory/);

  const code = program.setupCode();
  assert.ok(code, 'the setup code is in setup-code.txt');
  await byId('setup-code').fill(code);
  await page.locator('form button[type="submit"]').click();
  await visible(byId('start'));
  await page.setExtraHTTPHeaders({});
  await page.waitForTimeout(300);
  const f = await focused();
  assert.equal(f.tag, 'H1', `the focus is on the heading, not ${f.tag}`);
  assert.equal(f.text, 'CelikDBManager', 'the start page’s heading');
  await clean('setup', [/status of 4\d\d/]);
});

test('buttons keep a readable label at rest, under the pointer, with focus and pressed, in both looks', async () => {
  await arrive();
  await addPg(SAME, fixture!.name);
  await byId('conn-save').click();
  await visible(byId('conn-note'));
  const bad: string[] = [];
  await openConnectionsDoc(page);
  for (const look of ['light', 'dark'] as const) {
    await prefs(page, { look });
    await byId('conn-row').first().click();
    bad.push(...(await buttonStates(byId('add-connection'), `${look} primary`)));
    bad.push(...(await buttonStates(byId('conn-edit'), `${look} plain`)));
    bad.push(...(await buttonStates(byId('sign-out'), `${look} top bar`)));
    await byId('conn-row').first().click();
    await byId('conn-delete').click();
    await visible(byId('confirm'));
    bad.push(...(await buttonStates(byId('confirm').getByTestId('confirm-yes'), `${look} danger`)));
    bad.push(...(await buttonStates(byId('confirm').getByTestId('confirm-no'), `${look} plain in a window`)));
    await page.keyboard.press('Escape');
    await byId('confirm').waitFor({ state: 'detached' });
  }
  await prefs(page, { look: 'light' });
  assert.deepEqual(bad, [], 'every button state keeps its label at 4.5:1 or more');
  await clean('buttons');
});

test('two connections with the same name are told apart in the list and in the delete window; a field says when its value has a space at an end or a marked character', async () => {
  assert.ok(fixture);
  // The Connections document, holding the one saved connection the buttons test makes.
  await arrive();
  await ensureMine();
  await addPg(SAME, 'postgres');
  await page.locator('#f-user').fill(` ${fixture.name}`);
  await visible(page.locator('[data-testid="field-user"] [data-testid="field-note-space"]'));
  await page.locator('#f-user').fill(`${fixture.name}\u200B`);
  const marked = await visible(page.locator('[data-testid="field-user"] [data-testid="field-note-marked"]'));
  assert.equal(await marked.locator('[data-mark="U+200B"]').count(), 1, 'the value is shown with its mark');
  const describedBy = (await page.locator('#f-user').getAttribute('aria-describedby')) ?? '';
  const noteId = await page.locator('[data-testid="field-user"] [data-testid="field-note"]').getAttribute('id');
  assert.ok(noteId && describedBy.split(' ').includes(noteId), 'the note is read with the field');
  await page.locator('#f-user').fill(fixture.name);
  assert.equal(await page.locator('[data-testid="field-user"] [data-testid="field-note"]').count(), 0, 'a plain value has no note');
  await byId('conn-save').click();
  await visible(byId('conn-note'));

  const rows = byId('conn-row');
  assert.equal(await rows.count(), 2);
  const texts = await rows.locator('.conn-meta').allTextContents();
  assert.notEqual(texts[0], texts[1], 'the two rows differ');
  for (const t of texts) {
    assert.match(t, /PostgreSQL/);
    assert.match(t, /127\.0\.0\.1/);
    assert.match(t, new RegExp(fixture.name));
  }
  assert.equal(await rows.first().locator('[data-field="user"] .muted').count(), 1, 'the user is labelled');
  assert.equal(await rows.first().locator('[data-field="database"] .muted').count(), 1, 'the database is labelled');

  // The delete window names which one; nothing is deleted before Confirm,
  // and Escape does not cancel while the deletion runs.
  const deletes: string[] = [];
  page.on('request', (r) => {
    if (r.method() === 'DELETE' && /\/api\/v1\/connections\/[^/]+$/.test(new URL(r.url()).pathname)) deletes.push(r.url());
  });
  await rows.nth(1).click();
  await byId('conn-delete').click();
  await visible(byId('confirm'));
  const which = await byId('conn-delete-which').textContent();
  assert.equal(which, texts[1], 'the window shows the same identity as the row');
  await shot(page, 'delete-window-same-name');
  await page.waitForTimeout(500);
  assert.deepEqual(deletes, [], 'nothing is deleted before Confirm');
  await page.route('**/api/v1/connections/*', async (route) => {
    if (route.request().method() === 'DELETE') await new Promise((r) => setTimeout(r, 2_000));
    await route.continue().catch(() => undefined);
  });
  await byId('confirm').getByTestId('confirm-yes').click();
  await page.keyboard.press('Escape');
  await page.waitForTimeout(300);
  assert.equal(await byId('confirm').count(), 1, 'Escape does not cancel while the deletion runs');
  await byId('confirm').waitFor({ state: 'detached', timeout: 10_000 });
  await page.unroute('**/api/v1/connections/*');
  assert.equal(deletes.length, 1);
  assert.equal(await rows.count(), 1);
  await textMatches(byId('conn-note'), /is deleted/);

  // Again, kept: the same name twice for the confirmation window below.
  await addPg(SAME, 'postgres');
  await byId('conn-save').click();
  await visible(byId('conn-note'));
  await clean('same names');
});

test('look-alike names in the tree: every one drawn differently, the spaces and the foreign letter shown; a comment’s override in the title is a mark', async () => {
  assert.ok(fixture);
  await arrive();
  await ensureMine();
  const mine = byId('conn-row').filter({ hasText: `First database: ${fixture.name}` }).first();
  await mine.click();
  await byId('conn-open').click();
  await visible(byId('server'), 40_000);
  await textMatches(mine.locator('td').last(), /^open$/);
  await openTreePath([fixture.name, 'public']);
  for (const n of LOOKALIKE) await visible(relationItem(n));
  const drawn = await Promise.all(LOOKALIKE.map((n) => relationItem(n).locator('.name').textContent()));
  assert.equal(new Set(drawn).size, LOOKALIKE.length, `each name is drawn differently: ${JSON.stringify(drawn)}`);
  assert.equal(await relationItem(' report').locator('[data-mark="U+0020"]').count(), 1, 'a leading space is a mark');
  assert.equal(await relationItem('report ').locator('[data-mark="U+0020"]').count(), 1, 'a trailing space is a mark');
  assert.equal(await relationItem('re  port').locator('[data-mark="U+0020"]').count(), 2, 'two spaces in a row are marks');
  assert.equal(await relationItem('r\u0435port').locator('[data-mark="U+0435"]').count(), 1, 'the Cyrillic letter is a mark');
  assert.equal(await relationItem('report\u00A0').locator('[data-mark="U+00A0"]').count(), 1, 'a no-break space is a mark');
  assert.equal(await relationItem('report').locator('[data-mark]').count(), 0, 'the plain name has no mark');
  assert.match((await relationItem('report').locator('.lb').getAttribute('title')) ?? '', /⟦U\+202E⟧/, 'the comment’s override is named in the title');
  await noUnmarked('the tree');
  await shot(page, 'tree-lookalike-names');
  await clean('look-alike names');
});

test('drawing stays in its box: stacked marks do not draw over the heading, tabs or tree', async () => {
  await arrive();
  await ensurePublic();
  await openRelation(ZALGO);
  const boxes = await page.locator('.shown').evaluateAll((els) =>
    els.map((el) => {
      const cs = getComputedStyle(el);
      return { x: cs.overflowX, y: cs.overflowY, lh: cs.lineHeight, text: el.textContent?.slice(0, 20) ?? '' };
    }),
  );
  assert.ok(boxes.length > 20, `${boxes.length} drawn texts`);
  // clip, or hidden where a list cuts a long name with an ellipsis: either
  // keeps the drawing inside the box.
  const clips = (v: string) => v === 'clip' || v === 'hidden';
  const loose = boxes.filter((b) => !clips(b.x) || !clips(b.y) || b.lh === 'normal');
  assert.deepEqual(loose, [], 'every drawn name and value clips its own drawing at a fixed line height');
  // The heading stays above the document's tabs: nothing of the name is drawn over them.
  const title = byId('grid-title').locator('.name');
  const tabs = await current(page).locator('[role="tablist"]').boundingBox();
  const head = await title.boundingBox();
  assert.ok(tabs && head && head.y + head.height <= tabs.y + 0.5, 'the name’s box ends above the tabs');
  assert.equal(await title.locator('[data-mark="U+0301"]').count() + (await title.locator('[data-mark="U+0308"]').count()), 22, 'marks past the second are shown');
  await shot(page, 'stacked-marks-clipped');
  await clean('stacked marks');
});

test('values: spaces at the ends and in runs are shown; the empty text, the text "empty", NULL and the text "NULL" all differ', async () => {
  await arrive();
  await ensurePublic();
  await openRelation('report');
  const cells = current(page).locator('[data-testid="grid"] tbody td.cell');
  await textMatches(byId('page-range'), /Rows 1–10\b/);
  const kinds = await cells.evaluateAll((tds) => tds.map((td) => td.querySelector('[data-cell]')?.getAttribute('data-cell')));
  assert.deepEqual(kinds, ['text', 'text', 'text', 'text', 'text', 'empty', 'text', 'null', 'text', 'text']);
  // What a person sees, compared as drawn: each value's drawing, pixel for pixel.
  await page.mouse.move(1, 1);
  const pictures = await Promise.all(Array.from({ length: 10 }, (_, i) => cells.nth(i).locator('[data-cell]').screenshot({ animations: 'disabled' })));
  for (let i = 0; i < pictures.length; i++) {
    for (let j = i + 1; j < pictures.length; j++) assert.notEqual(Buffer.compare(pictures[i]!, pictures[j]!), 0, `values ${i + 1} and ${j + 1} draw the same`);
  }
  assert.equal(await cells.nth(0).locator('[data-mark="U+0020"]').count(), 2, 'two leading spaces');
  assert.equal(await cells.nth(1).locator('[data-mark="U+0020"]').count(), 2, 'two trailing spaces');
  assert.equal(await cells.nth(2).locator('[data-mark="U+0020"]').count(), 2, 'a run of two spaces');
  assert.equal(await cells.nth(3).locator('[data-mark]').count(), 0, 'one space between words is plain');
  assert.equal(await cells.nth(4).locator('[data-mark="U+0020"]').count(), 3, 'a value of spaces');
  assert.equal(await cells.nth(9).locator('[data-mark="U+00A0"]').count(), 1, 'a no-break space');
  // The screen's own labels are quiet and slanted, never drawn like a value:
  // NULL plain, the empty text underlined with dashes, binary data with dots.
  const label = (n: number) => cells.nth(n).locator('[data-cell]').evaluate((el) => {
    const cs = getComputedStyle(el);
    return { underline: cs.borderBottomStyle, italic: cs.fontStyle };
  });
  assert.deepEqual(await label(7), { underline: 'none', italic: 'italic' }, 'NULL is a slanted label');
  assert.deepEqual(await label(5), { underline: 'dashed', italic: 'italic' }, 'the empty text is a slanted label underlined with dashes');
  assert.deepEqual(await label(8), { underline: 'none', italic: 'normal' }, 'the stored text "NULL" is a value');
  assert.deepEqual(await label(6), { underline: 'none', italic: 'normal' }, 'the stored text "empty" is a value');
  // How a label is drawn, apart from its underline.
  const box = (cell: ReturnType<typeof page.locator>) => cell.evaluate((el) => {
    const cs = getComputedStyle(el);
    return { colour: cs.color, style: cs.fontStyle, weight: cs.fontWeight, family: cs.fontFamily, size: cs.fontSize };
  });
  const nullBox = await box(cells.nth(7).locator('[data-cell]'));
  await noUnmarked('the values');
  await shot(page, 'values-spaces-shown');

  // Binary data and a text that reads like its label draw differently.
  await openRelation('bin_or_text');
  const row = current(page).locator('[data-testid="grid"] tbody tr').first();
  const bin = row.locator('td.cell').nth(0).locator('[data-cell]');
  const text = row.locator('td.cell').nth(1).locator('[data-cell]');
  assert.equal(await bin.getAttribute('data-cell'), 'binary');
  assert.equal(await text.getAttribute('data-cell'), 'text');
  assert.equal(await text.textContent(), await bin.textContent(), 'the same words');
  await page.mouse.move(1, 1);
  assert.notEqual(Buffer.compare(await bin.screenshot(), await text.screenshot()), 0, 'binary data and the text "binary, 4 B" draw differently');
  assert.equal(await bin.evaluate((el) => getComputedStyle(el).borderBottomStyle), 'dotted', 'binary data is a label underlined with dots');
  assert.deepEqual(await box(bin), nullBox, 'binary data is drawn as the other labels are, only its underline added');
  assert.notEqual((await box(text)).style, nullBox.style, 'the text that reads like the label is drawn as a value');
  await shot(page, 'values-binary-and-its-words');
  await clean('values');
});

test('the tree lists again by itself: at once when a container is opened again, every 30 seconds otherwise, and says when the picked table is gone', async () => {
  assert.ok(fixture);
  await arrive();
  await ensurePublic();
  pgAs(fixture, 'CREATE TABLE public.made_elsewhere (id int);');
  const pub = page.locator('[data-testid="tree-container"][data-name="public"]');
  await reopen(pub);
  await visible(relationItem('made_elsewhere'), 5_000);
  await openRelation('gone_soon');
  const lists: number[] = [];
  page.on('request', (r) => {
    if (r.url().endsWith('/list')) lists.push(Date.now());
  });
  pgAs(fixture, 'DROP TABLE public.gone_soon; CREATE TABLE public.made_later (id int);');
  const t0 = Date.now();
  await visible(relationItem('made_later'), 35_000);
  const waited = Date.now() - t0;
  assert.ok(waited <= 32_000, `listed again after ${waited} ms`);
  await textMatches(byId('tree-gone'), /The table you picked is no longer in the list: gone_soon/);
  assert.equal(await pub.getAttribute('aria-expanded'), 'true', 'what was open stays open');
  assert.equal(await page.locator(`[data-testid="tree-container"][data-name=${css(fixture.name)}]`).getAttribute('aria-expanded'), 'true');
  assert.ok(lists.length >= 1);
  await shot(page, 'tree-picked-table-gone');
  await clean('tree refresh', [/status of 4\d\d/]);
});

test('a view’s tab says View; a description that fails is shown as an error in the database’s words', async () => {
  await arrive();
  await ensurePublic();
  pgAs(fixture!, 'CREATE VIEW public.report_view AS SELECT v FROM public."report";');
  const pub = page.locator('[data-testid="tree-container"][data-name="public"]');
  await reopen(pub);
  await openRelation('report_view');
  await textMatches(byId('grid-title'), /^report_view\s*view$/);
  assert.equal(await page.locator('[data-testid="doc-tab"][data-name="report_view"]').count(), 1, 'the view has a document of its own');
  await page.route('**/describe', (route) =>
    route.fulfill({
      status: 422,
      contentType: 'application/json',
      body: JSON.stringify({ error: { code: 'permission_denied', message: 'permission denied for table report', state: '42501', position: -1 } }),
    }),
  );
  await openRelation('users');
  await visible(byId('describe-failed'));
  await textMatches(byId('describe-failed'), /In the database's own words: permission denied for table report/);
  await page.unroute('**/describe');
  await clean('view and describe', [/status of 422/]);
});

test('results: a statement that returns rows says how many it returned; numbers line up with their headers', async () => {
  await arrive();
  await ensurePublic();
  await toConsole(page);
  await byId('sql-area').fill("INSERT INTO public.users VALUES (1, 'a'), (2, 'b'), (3, 'c') RETURNING id, name");
  await byId('sql-run').click();
  await waitRunEnd();
  await textMatches(byId('result-rows'), /Rows returned: 3/);
  assert.doesNotMatch((await byId('sql-results').textContent()) ?? '', /Rows changed/);
  await byId('sql-area').fill("SELECT 1::int AS i, 12345.678::numeric AS n, 2.5::float8 AS f, NULL::int AS z, 9223372036854775807::bigint AS b UNION ALL SELECT 22, 1, 3, 4, 5");
  await byId('sql-run').click();
  await waitRunEnd();
  const misaligned = await byId('sql-results').evaluate((root) => {
    const out: string[] = [];
    const heads = [...root.querySelectorAll('thead th')];
    heads.forEach((th, i) => {
      if (th.classList.contains('rn')) return; // the row numbers
      const label = th.querySelector('.name') ?? th;
      const right = label.getBoundingClientRect().right;
      for (const tr of root.querySelectorAll('tbody tr')) {
        const cell = tr.children[i]?.querySelector('[data-cell]');
        if (!cell) continue;
        const r = cell.getBoundingClientRect().right;
        if (Math.abs(r - right) > 2) out.push(`column ${i}: value ends at ${r}, header at ${right}`);
      }
    });
    return out;
  });
  assert.deepEqual(misaligned, []);
  await clean('results');
});

test('the confirmation window names the connection and places each statement; Confirm sends byte for byte what it shows', async () => {
  assert.ok(fixture);
  const many = Array.from({ length: 449 }, (_, i) => `SELECT ${i + 1}`).join(';\n') + ';\nDELETE FROM public.scratch';
  // A console opened in the fixture's public schema (the results test opens it).
  await arrive();
  await ensurePublic();
  await ensureConsole();
  await byId('sql-area').fill(many);
  await byId('sql-run').click();
  await visible(byId('sql-confirm'));
  const where = (await byId('confirm-where').textContent()) ?? '';
  assert.match(where, new RegExp(`Connection: [A-Z]{2,5}${SAME}`), 'the connection, after its engine tag');
  assert.match(where, /PostgreSQL/);
  assert.match(where, /127\.0\.0\.1/);
  assert.match(where, new RegExp(PG_PORT));
  assert.match(where, new RegExp(`User name: ${fixture.name}`));
  assert.match(where, new RegExp(`First database: ${fixture.name}`));
  // The place and the user, as the program asked the server at that moment.
  assert.match(where, new RegExp(`Runs in: ${fixture.name} › public`));
  assert.match(where, new RegExp(`As user: ${fixture.name}`));
  await textMatches(byId('confirm-at'), /^Line 450 of 450$/);
  await textMatches(byId('confirm-index'), /^Statement 450 of 450$/);
  const yes = byId('sql-confirm').getByTestId('confirm-yes');
  await yes.hover();
  await page.waitForTimeout(250);
  const c = await colours(yes);
  assert.ok(c.ratio >= 4.5, `Run it under the pointer: ${c.ratio.toFixed(2)}:1`);
  await shot(page, 'confirm-450-hovered-light');
  await page.keyboard.press('Escape');
  await byId('sql-confirm').waitFor({ state: 'detached' });
  await prefs(page, { look: 'dark' });
  await byId('sql-run').click();
  await visible(byId('sql-confirm'));
  await byId('sql-confirm').getByTestId('confirm-yes').hover();
  await page.waitForTimeout(250);
  const d = await colours(byId('sql-confirm').getByTestId('confirm-yes'));
  assert.ok(d.ratio >= 4.5, `Run it under the pointer, dark: ${d.ratio.toFixed(2)}:1`);
  await shot(page, 'confirm-450-hovered-dark');
  await page.keyboard.press('Escape');
  await byId('sql-confirm').waitFor({ state: 'detached' });
  await prefs(page, { look: 'light' });

  // Two statements concerned: both are listed, each with its own line.
  await byId('sql-area').fill('SELECT 1;\nDELETE FROM public.scratch;\nSELECT 2;\nTRUNCATE public.scratch');
  await byId('sql-run').click();
  await visible(byId('sql-confirm'));
  assert.deepEqual(await byId('confirm-at').allTextContents(), ['Line 2 of 4', 'Line 4 of 4']);
  assert.deepEqual(await byId('confirm-index').allTextContents(), ['Statement 2 of 4', 'Statement 4 of 4']);
  await page.keyboard.press('Escape');
  await byId('sql-confirm').waitFor({ state: 'detached' });

  const scripts: Array<[string, string]> = [
    ['plain', 'DELETE FROM public.scratch'],
    ['bidi', 'DELETE FROM public.scratch /*\u202E 1 = di EREHW \u2066*/\u2069'],
    ['line breaks', 'SELECT 1;\r\n  DELETE FROM public.scratch\r\n'],
    ['no-break space and runs', 'DELETE FROM public.scratch -- a\u00A0b  c   \t d '],
    // At most 500 statements may run at once (internal/core/work, MaxStatements).
    ['long', `${'SELECT 1;\n'.repeat(400)}DELETE FROM public.scratch -- ${'x'.repeat(200_000)}`],
  ];
  for (const [label, script] of scripts) {
    await byId('sql-area').fill(script);
    const typed = await byId('sql-area').inputValue();
    await byId('sql-run').click();
    await visible(byId('sql-confirm'));
    // The text area changes behind the window (by code; the window keeps the
    // person's own input away): the window and Confirm keep to the script asked about.
    await page.evaluate(() => {
      const ta = document.querySelector<HTMLTextAreaElement>('[data-testid="doc"]:not([hidden]) [data-testid="sql-area"]')!;
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(ta, 'SELECT 1');
      ta.dispatchEvent(new Event('input', { bubbles: true }));
    });
    const shown = await unmarkedText(byId('confirm-script'));
    const sent = page.waitForRequest((r) => r.url().endsWith('/run') && (r.postDataJSON() as { confirmation?: string }).confirmation !== undefined);
    await byId('sql-confirm').getByTestId('confirm-yes').click();
    const body = (await sent).postDataJSON() as { script: string };
    assert.equal(shown, body.script, `${label}: the window shows, mark for mark, exactly the script Confirm sends`);
    assert.equal(body.script, typed, `${label}: the script sent is the one in the text area`);
    await waitRunEnd();
  }
  await noUnmarked('after the scripts');
  await clean('confirmation window');
});

test('the SQL window closes behind the confirmation: Confirm says nothing ran and sends nothing again; a status reading closes the window too', async () => {
  const closeConsole = async () =>
    page.evaluate(async (cid) => {
      const key = sessionStorage.getItem('cdm.key') ?? '';
      const list = (await (await fetch('/api/v1/connections', { headers: { 'X-CDM-Key': key } })).json()) as Array<{ id: string }>;
      for (const c of list) {
        const r = await fetch(`/api/v1/connections/${encodeURIComponent(c.id)}/consoles/${encodeURIComponent(cid)}`, {
          method: 'DELETE',
          headers: { 'X-CDM-Key': key, 'Content-Type': 'application/json', 'X-CDM-Request': '1' },
        });
        if (r.status === 204) return r.status;
      }
      return 0;
    }, consoleIds.at(-1)!);

  await arrive();
  await ensurePublic();
  await ensureConsole();
  await byId('sql-area').fill('DELETE FROM public.scratch');
  await byId('sql-run').click();
  await visible(byId('sql-confirm'));
  assert.equal(await closeConsole(), 204, 'the SQL window was closed on the program’s side');
  const before = consoleIds.length;
  await byId('sql-confirm').getByTestId('confirm-yes').click();
  await visible(byId('sql-closed'));
  await textMatches(byId('sql-closed'), /The SQL tab's database session was closed; nothing ran/);
  assert.equal(await byId('sql-confirm').count(), 0, 'the window is closed');
  await page.waitForTimeout(1_000);
  assert.equal(consoleIds.length - before, 1, 'the confirmed script was tried once, in the old window, and not sent again');
  await shot(page, 'sql-window-closed-nothing-ran');

  // Nobody presses anything: the next status reading finds it closed.
  await byId('sql-run').click();
  await visible(byId('sql-confirm'));
  assert.equal(await closeConsole(), 204);
  await byId('sql-confirm').waitFor({ state: 'detached', timeout: 25_000 });
  await visible(byId('sql-closed'));
  await clean('closed behind the window', [/status of 404/]);
});

test('a script over 1 MiB is not sent; the screen says to split it', async () => {
  const runs: string[] = [];
  const seen = (r: { url: () => string }) => {
    if (r.url().endsWith('/run')) runs.push(r.url());
  };
  await arrive();
  await ensurePublic();
  await ensureConsole();
  page.on('request', seen);
  await byId('sql-area').fill(`SELECT 1 -- ${'x'.repeat(1_100_000)}`);
  await byId('sql-run').click();
  await visible(byId('sql-too-large'));
  await textMatches(byId('sql-too-large'), /too large to send at once: 1\.0 MB.*Split it into smaller parts/);
  await page.waitForTimeout(500);
  assert.deepEqual(runs, [], 'nothing was sent');
  page.off('request', seen);
  await byId('sql-area').fill('');
  await clean('too large');
});

test('the Stop window names who runs it, in which database, since when', async () => {
  assert.ok(fixture);
  await arrive();
  await ensurePublic();
  await ensureConsole();
  await byId('sql-area').fill('SELECT pg_sleep(20)');
  await byId('sql-run').click();
  await visible(byId('sql-running'));
  await toActivity(page);
  const row = await visible(page.getByTestId('activity-row').filter({ hasText: 'pg_sleep(20)' }), 10_000);
  await row.getByTestId('activity-stop').click();
  await visible(byId('activity-confirm'));
  await textMatches(byId('activity-confirm-who'), new RegExp(`Run by ${fixture.name}\\. Database: ${fixture.name}\\. Started at \\d{1,2}:\\d{2}:\\d{2}\\.`));
  await shot(page, 'stop-window-who-where-when');
  await page.keyboard.press('Escape');
  await byId('activity-confirm').waitFor({ state: 'detached' });
  await toConsole(page);
  await byId('sql-stop').click();
  await waitRunEnd();
  await clean('stop window', [/status of 4\d\d/]);
});

test('the program not answering covers the page; it comes back as it was when the program answers again', async () => {
  await arrive();
  await ensurePublic();
  await openRelation('report');
  await page.route('**/api/v1/state', (route) => route.abort());
  await visible(byId('not-answering'), 30_000);
  assert.equal(await page.locator('#main').isVisible(), false, 'what the page showed is hidden');
  assert.equal(await byId('grid').isVisible(), false, 'no data is readable behind the cover');
  await textMatches(byId('not-answering'), /The program is not answering/);
  await shot(page, 'program-not-answering-cover');
  await page.unroute('**/api/v1/state');
  await byId('not-answering').waitFor({ state: 'detached', timeout: 15_000 });
  await visible(byId('grid'));
  await clean('cover', [/ERR_FAILED|Failed to load resource/]);
});

test('any 401 ends the page at once; after signing in again the focus is on the heading', async () => {
  await arrive();
  await ensurePublic();
  await page.route('**/api/v1/connections/*/list', (route) =>
    route.fulfill({ status: 401, contentType: 'application/json', body: JSON.stringify({ error: { code: 'something_else', message: '', state: '', position: -1 } }) }),
  );
  const pub = page.locator('[data-testid="tree-container"][data-name="public"]');
  await reopen(pub);
  await visible(page.locator('#pw'), 10_000);
  assert.equal(await page.evaluate(() => sessionStorage.getItem('cdm.key')), null, 'the page forgot its key');
  await page.unroute('**/api/v1/connections/*/list');
  await page.locator('#pw').fill(ADMIN_PASSWORD);
  await page.locator('form button[type="submit"]').click();
  await visible(byId('start'));
  await page.waitForTimeout(300);
  const f = await focused();
  assert.equal(f.tag, 'H1');
  await clean('401', [/status of 4\d\d/]);
});

test('MariaDB: numbers in a result line up with their headers', async () => {
  assert.ok(fixture);
  await arrive();
  await byId('tree-add').click();
  await visible(byId('conn-form'));
  await byId('driver-mariadb').check();
  await page.locator('#conn-name').fill('Lab MariaDB');
  await page.locator('#f-host').fill('127.0.0.1');
  await page.locator('#f-port').fill(MARIADB_PORT);
  await page.locator('#f-tls').selectOption('encrypt');
  await page.locator('#f-user').fill(fixture.name);
  await page.locator('#f-password').fill(fixture.password);
  await byId('conn-save').click();
  await visible(byId('conn-note'));
  await openConnectionsDoc(page);
  await byId('conn-row').filter({ hasText: 'Lab MariaDB' }).click();
  await byId('conn-open').click();
  await visible(byId('server'), 40_000);
  await openTreePath([fixture.name]);
  await page.locator(`[data-testid="tree-container"][data-name=${css(fixture.name)}]`).last().click();
  await toConsole(page);
  await byId('sql-area').fill('SELECT CAST(1 AS SIGNED) AS i, CAST(12345.678 AS DECIMAL(10,3)) AS n, CAST(2.5 AS DOUBLE) AS f, CAST(18446744073709551615 AS UNSIGNED) AS b, id FROM items WHERE id <= 2');
  await byId('sql-run').click();
  await waitRunEnd();
  const out = await byId('sql-results').evaluate((root) => {
    const res: string[] = [];
    const heads = [...root.querySelectorAll('thead th')];
    heads.forEach((th, i) => {
      if (th.classList.contains('rn')) return; // the row numbers
      if (!th.classList.contains('num')) res.push(`column ${i} is not numeric`);
      const right = (th.querySelector('.name') ?? th).getBoundingClientRect().right;
      for (const tr of root.querySelectorAll('tbody tr')) {
        const cell = tr.children[i]?.querySelector('[data-cell]');
        if (cell && Math.abs(cell.getBoundingClientRect().right - right) > 2) res.push(`column ${i}: value ends at ${cell.getBoundingClientRect().right}, header at ${right}`);
      }
    });
    return res;
  });
  assert.deepEqual(out, []);
  await closeConnection();
  await clean('MariaDB numbers');
});
