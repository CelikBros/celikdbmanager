// The panel way's screens, checked in an installed browser against the real
// program started the panel way inside the lab machine, behind the stand-in
// door (lab/door), which serves the built screens, on the lab's real
// PostgreSQL and MariaDB. A window is entered as the panel does it: the
// stand-in panel's page posts a form to the door, which answers 303 to
// /#s=<start code>; the page trades the code, once, for the window's key
// (POST /.celikpanel/start).
//
// What is checked: the start exchange is the page's first request, and a
// second use of the code is refused; the address keeps no fragment, and the
// browser's history holds no key and no code that is still alive; the
// window's key goes with every request of the page to /api/v1/ and
// /.celikpanel/ and with no other; the panel user is shown as text; the
// workspace at once with nothing of the stand-alone way; the language; the
// way back ends the window at the door and at the program; closing the tab,
// a reload and going back after leaving end it too (the end beacon) and show
// the door's page; a second window in the same browser acts only on its own;
// the warning before the door's idle end, and its going away on input; the
// door's end while a document is open and a statement runs; the program's
// own end (the door ends the window), and the door's end crossing an answer
// of the program (the door's page wins); an answer of the program that copies
// a door's code is not followed; each passing answer of the door keeps the
// page and says the door's own sentence, and Try again works; an open the
// door held after it passed it on is said as not known, with Open again; a
// read asked after a connection's close of unknown outcome is not sent before
// that close is settled, and the tree's action window opened then goes with
// the connection once that close is found done, saying no failure; an answer that
// is not passing leaves; a statement over 1 MiB is not sent; a database that
// refuses the sign-in; storage after a whole visit; no call to the presence
// route; the policy header on and no violation; no service worker; the page
// asks the door only for its embedded files, /api/v1/ and the door's routes
// (the harness's guard), and the door answers no 404 in a whole run. And what
// the program's panel way answers: the door's touch restarts the program's
// own idle clock (its state answer says so), while the page's requests do
// not; an object in a database the panel did not name is refused
// (database_not_listed); with one connection the console says it holds it,
// and what waits is told what holds it (connection_busy); the server's own
// limit on connections (connection_limit); a database user that came to hold
// more rights is refused when the connection is opened again
// (privileged_user). Run with `npm run e2e:panel` after `npm run build`.

import assert from 'node:assert/strict';
import { randomBytes } from 'node:crypto';
import { rmSync } from 'node:fs';
import { join } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import { after, afterEach, before, describe, test } from 'node:test';

import { chromium, type Locator, type Page } from 'playwright-core';

import { en } from '../src/i18n/en.ts';
import { tr } from '../src/i18n/tr.ts';

import {
  buildPanelBins,
  cspViolations,
  current,
  cutFixtureSessions,
  dropFixture,
  expandPath,
  fixtureSessions,
  keyedPath,
  labUntil,
  labValue,
  leftovers,
  makeFixture,
  openBrowser,
  openRelationDoc,
  openWindow,
  prefs,
  removePanelBins,
  setFixtureConnectionLimit,
  setFixturePassword,
  setFixtureReach,
  shot,
  startPanel,
  textMatches,
  toConsole,
  visible,
  work,
  type DoorCounts,
  type DoorWindow,
  type Fixture,
  type Guarded,
  type PanelRun,
} from './harness.ts';

// The door's policy (lab/door), the same as the program's.
const CSP = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'";
const OTHER_DB = 'panel_named_other';
const MARK = 'x-celikpanel-door';
/** The panel user's name the door gives: markup and quotes in it are text. */
const PANEL_USER = 'Ayşe <b>Öz</b> & "Co" \'x\'';
/** The stand-in door's sentence for a passing code, in Turkish (lab/door/main.go, words). */
const heldWords = (code: string) => `Deneme kapısı bu isteği şimdilik bekletiyor (${code}). Bir şey yapmanız gerekmez; biraz bekleyin, sonra yeniden deneyin.`;
const heldWordsEn = (code: string) => `The stand-in door holds this request for now (${code}). Nothing to do; wait a moment, then try again.`;
/** The stand-in door's sentence, in Turkish, for a hold of a request it passed on to the program (lab/door/main.go, passedWords). */
const passedWords = (code: string) => `Deneme kapısı bu isteğin yanıtını geri getiremedi (${code}). İstek yerine getirilmiş olabilir.`;
/** A pattern that finds the text s, as it is, inside another. */
const within = (s: string) => new RegExp(s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'));

/** One state of the page as the browser would paint it: when, the html element's language, and the text shown. */
interface Shown {
  t: number;
  lang: string;
  text: string;
}

/**
 * Run in the page before any of its scripts: records every state of the page
 * from the document's start (a change is recorded before the browser can paint
 * it), and the moment the page read the body of the program's state answer,
 * the first moment it can know the sign-in's language.
 */
function recordShown() {
  const w = window as unknown as { __shown?: Shown[]; __stateRead?: number };
  const shown: Shown[] = [];
  w.__shown = shown;
  const snap = () => {
    if (shown.length < 5000) shown.push({ t: performance.now(), lang: document.documentElement?.getAttribute('lang') ?? '', text: document.body ? document.body.innerText : '' });
  };
  new MutationObserver(snap).observe(document, { subtree: true, childList: true, characterData: true, attributes: true, attributeFilter: ['lang'] });
  const text = Response.prototype.text;
  Response.prototype.text = function (this: Response) {
    const out = text.call(this);
    if (w.__stateRead === undefined && new URL(this.url).pathname === '/api/v1/state') void out.then(() => (w.__stateRead ??= performance.now()));
    return out;
  };
}

/**
 * The sentences of the screens' catalogue of the other language found in a
 * text: each text of it with a space in it, at least 8 characters, that is not
 * the same in this language and is no part of any text of this one.
 */
function foreignSentences(text: string, lang: 'en' | 'tr'): string[] {
  const mine: Record<string, string> = lang === 'en' ? en : tr;
  const theirs: Record<string, string> = lang === 'en' ? tr : en;
  const own = Object.values(mine);
  return Object.entries(theirs)
    .filter(([k, v]) => v.length >= 8 && v.includes(' ') && !v.includes('{') && mine[k] !== v && !own.some((o) => o.includes(v)))
    .map(([, v]) => v)
    .filter((v) => text.includes(v));
}

interface Engine {
  id: 'postgresql' | 'mariadb';
  label: string;
  home: (f: Fixture) => string[];
  sleep: string;
  /** A second database the fixture's user may open, for a second window; null when the engine's connection names none. */
  second: string | null;
}

const ENGINES: Engine[] = [
  { id: 'postgresql', label: 'PostgreSQL', home: (f) => [f.name, 'public'], sleep: 'SELECT pg_sleep(120)', second: 'postgres' },
  { id: 'mariadb', label: 'MariaDB', home: (f) => [f.name], sleep: 'SELECT SLEEP(120)', second: null },
];

/** Controls only the stand-alone way has. */
const STANDALONE_IDS = ['setup', 'signin', 'sign-out', 'open-connections', 'connections', 'tree-add', 'add-connection', 'start-manage', 'conn-form', 'conn-edit', 'conn-delete', 'conn-test', 'ws-edit', 'doc-edit'];

let fixture: Fixture | null = null;

before(() => {
  buildPanelBins();
  fixture = makeFixture();
});

after(() => {
  removePanelBins();
  const problems = dropFixture(fixture);
  const left = leftovers();
  assert.deepEqual(problems, [], 'dropping the fixture');
  assert.equal(left, '', 'something the run made is left in the lab');
});

for (const e of ENGINES) {
  describe(`the panel way on ${e.label}`, () => {
    let run: PanelRun;
    let g: Guarded;
    let page: Page;
    let passwordChanged = false;
    let reached = false;
    let limited = false;
    let portClosed = false;
    const byId = (id: string, p: Page = page): Locator => p.locator(`[data-testid=${JSON.stringify(id)}]:not([hidden] *)`);
    const f = () => {
      assert.ok(fixture);
      return fixture;
    };

    async function clean(label: string, expected: RegExp[] = [], p: Page = page) {
      const csp = await cspViolations(p);
      const left = g.problems.filter((x) => !expected.some((re) => re.test(x)));
      g.problems.length = 0;
      assert.deepEqual([...left, ...csp.map((c) => `CSP violation: ${c}`)], [], `after ${label}`);
    }

    /** The workspace of a live window: the one connection open, its tree shown. */
    async function workspace(p: Page = page, db: string = f().name) {
      await visible(byId('start', p), 40_000);
      assert.equal(await byId('start', p).getAttribute('data-way'), 'panel');
      await visible(byId('server', p), 40_000);
      await visible(p.locator(`[data-testid="tree-container"][data-name=${JSON.stringify(db)}]`), 40_000);
    }

    /** The page leaves the screens, every window still open is ended, and a new one is entered in it. */
    async function fresh(p: Page = page, db: string = f().name) {
      await p.goto(`${run.base}/.celikpanel/back`);
      await run.endOpen();
      await run.enter(p);
      await workspace(p, db);
    }

    /** The door's page for a window that is over, with the code it was given. */
    async function atDoorsEnd(p: Page, code: string | null, timeout = 30_000) {
      await p.waitForURL((u) => u.pathname === '/.celikpanel/ended', { timeout });
      assert.equal(new URL(p.url()).search, code === null ? '' : `?c=${code}`);
      await textMatches(p.locator('h1'), /^This window is over$/);
    }

    const storage = (p: Page = page) =>
      p.evaluate(() => ({
        session: Object.keys(sessionStorage).sort(),
        local: Object.keys(localStorage).sort(),
        lang: localStorage.getItem('cdm.lang'),
      }));

    /** Nothing of the stand-alone way in the page, and no password field at all. */
    async function nothingStandalone(where: string, p: Page = page) {
      assert.equal(await p.locator('input[type="password"]').count(), 0, `${where}: no password is asked`);
      for (const id of STANDALONE_IDS) assert.equal(await p.locator(`[data-testid=${JSON.stringify(id)}]`).count(), 0, `${where}: ${id}`);
    }

    /** Runs a script in the SQL console shown, and waits until it no longer runs. */
    async function runSql(script: string) {
      await current(page).locator('[data-testid="sql-area"]').fill(script);
      await current(page).locator('[data-testid="sql-run"]').click();
      await page.locator('[data-testid="sql-running"]').waitFor({ state: 'detached', timeout: 60_000 });
    }

    /**
     * The program's own idle clock for the page's window, as its state answer
     * says it (idle_remaining_seconds): read by the page, through the door,
     * with the window's key the page last sent.
     */
    async function programIdle(p: Page = page): Promise<number> {
      const key = g.requests.filter((r) => r.page === p && r.key !== null).at(-1)?.key;
      assert.ok(key, 'the page sent its window’s key');
      const a = await p.evaluate(async (k) => {
        const res = await fetch('/api/v1/state', { headers: { Accept: 'application/json', 'X-CDM-Window': k } });
        return { status: res.status, marked: res.headers.get('X-CelikPanel-Door'), body: (await res.json()) as { idle_remaining_seconds?: unknown } };
      }, key);
      assert.equal(a.status, 200);
      assert.equal(a.marked, null, 'the program’s answer');
      const n = a.body.idle_remaining_seconds;
      assert.ok(typeof n === 'number' && Number.isSafeInteger(n), `the state answer’s idle_remaining_seconds: ${String(n)}`);
      return n;
    }

    /** The requests of one page since a moment. */
    const requestsOf = (p: Page, since: number) => g.requests.filter((r) => r.page === p && r.at >= since);

    /** Window n as the door's hook lists it. */
    async function windowOf(n: number): Promise<DoorWindow> {
      const w = (await run.windows()).find((x) => x.n === n);
      assert.ok(w, `the door lists window ${n}`);
      return w;
    }

    /** Window n once it is over (it may end a moment after the page went: the end beacon). */
    async function endedWindow(n: number, timeout = 15_000): Promise<DoorWindow> {
      const until = Date.now() + timeout;
      let w = await windowOf(n);
      while (w.ended === '' && Date.now() < until) {
        await new Promise((r) => setTimeout(r, 200));
        w = await windowOf(n);
      }
      return w;
    }

    /** The page's window was ended by the page itself (its end route or its beacon), and the program ended its live sign-in. */
    async function endedByPage(n: number, what: string) {
      let w = await endedWindow(n);
      // The door marks the window ended first and then asks the program to end
      // its sign-in: the program's answer may come a moment later.
      const until = Date.now() + 10_000;
      while (w.ended !== '' && w.program_end === -1 && Date.now() < until) {
        await new Promise((r) => setTimeout(r, 200));
        w = await windowOf(n);
      }
      assert.deepEqual({ ended: w.ended, by: w.by, program_end: w.program_end }, { ended: 'DBM_OPEN_AGAIN', by: 'page', program_end: 1 }, what);
    }

    /**
     * The program's own problem page of the panel way: what it said it no
     * longer holds, with its fix and the way back; the workspace and its
     * data off the screen; the door's state read once (n's state count
     * since stateBefore); the window alive at the door, and no end sent.
     */
    async function problemShown(kind: 'signin' | 'connection', n: number, stateBefore: number, before: DoorCounts, since: number) {
      const shown = await visible(byId('panel-problem'), 60_000);
      assert.equal(await shown.getAttribute('data-kind'), kind);
      // Without the sign-in the page never learns the registration's language,
      // so it speaks the browser's own (English here); with it, the registration's.
      if (kind === 'signin') {
        await textMatches(shown, within('The program no longer holds this window’s sign-in.'));
        await textMatches(shown, within('Open the database again from the panel.'));
      } else {
        await textMatches(shown, within('Programda bu pencerenin bağlantısı artık yok'));
        await textMatches(shown, within('Veritabanını panelden yeniden açın.'));
      }
      await visible(shown.getByTestId('panel-back'));
      assert.equal(await page.locator('[data-testid="server"]').count(), 0, 'the workspace is off the screen');
      assert.equal(await page.locator('[data-testid="doc-tab"]').count(), 0, 'no document is shown');
      assert.equal(await page.locator('[data-testid="tree-container"]').count(), 0, 'no tree is shown');
      const until = Date.now() + 10_000;
      while ((await windowOf(n)).state <= stateBefore && Date.now() < until) await page.waitForTimeout(200);
      await page.waitForTimeout(1_000);
      const w = await windowOf(n);
      assert.equal(w.state - stateBefore, 1, 'the door’s state was read once');
      assert.equal(w.ended, '', 'the window lives at the door');
      assert.equal(new URL(page.url()).pathname, '/', 'the page stays');
      assert.equal((await run.counts()).end_route - before.end_route, 0, 'no end was sent');
      assert.deepEqual(requestsOf(page, since).filter((r) => r.path === '/.celikpanel/end'), []);
    }

    before(async () => {
      run = await startPanel(e.id, { driver: e.id, fixture: f(), language: 'tr', databases: [OTHER_DB], panelUser: PANEL_USER });
      // The browser's own language is English: the registration's must win.
      g = await openBrowser(run, { panel: true, locale: 'en-GB' });
      page = g.page;
    });

    after(async () => {
      try {
        if (passwordChanged) setFixturePassword(e.id, f(), f().password);
        if (reached) setFixtureReach(e.id, f(), false);
        if (limited) setFixtureConnectionLimit(e.id, f(), null);
        if (g) await g.close();
        // The page asked the door for no address it does not serve, in the whole run.
        if (run) assert.equal((await run.counts()).not_found, 0, 'the door’s 404s over the whole run');
      } finally {
        if (run) await run.stop();
      }
    });

    afterEach(async (t) => {
      // A hold of one request asked for and never taken waits for no later test.
      await run.holdNext(null).catch(() => undefined);
      if (t.passed) return;
      await shot(page, `failed-panel-${e.id}-${t.name.slice(0, 40).replace(/[^A-Za-z0-9]+/g, '-')}`).catch(() => undefined);
      await run.hold(null).catch(() => undefined);
      if (portClosed) {
        await run.openPort().catch(() => undefined);
        portClosed = false;
      }
      await page.unrouteAll({ behavior: 'ignoreErrors' }).catch(() => undefined);
      if (passwordChanged) {
        setFixturePassword(e.id, f(), f().password);
        passwordChanged = false;
      }
      if (reached) {
        setFixtureReach(e.id, f(), false);
        reached = false;
      }
      if (limited) {
        setFixtureConnectionLimit(e.id, f(), null);
        limited = false;
      }
      g.problems.length = 0;
    });

    test('with no window: the screens’ address leads to the door’s page; every answer carries the policy and no-store', async () => {
      const res = await page.goto('/');
      assert.equal(res?.headers()['content-security-policy'], CSP, 'the screens’ document');
      assert.equal(res?.headers()['cache-control'], 'no-store');
      await atDoorsEnd(page, 'DBM_OPEN_AGAIN');
      const state = await fetch(`${run.base}/.celikpanel/state`);
      assert.equal(state.status, 401);
      assert.equal(state.headers.get(MARK), '1');
      assert.equal(state.headers.get('content-security-policy'), CSP);
      assert.equal(state.headers.get('cache-control'), 'no-store');
      assert.equal(((await state.json()) as { error: { code: string } }).error.code, 'DBM_OPEN_AGAIN');
      await clean('no window');
    });

    test('opened from the panel: the start code traded first, no fragment in the address, the key only where it may go, the panel user as text, the workspace at once, the panel’s language, its databases, and the way back ends the window at the door and at the program', async () => {
      await page.goto(`${run.base}/.celikpanel/back`);
      await run.endOpen();
      const since = Date.now();
      await run.enter(page);
      await workspace();
      const w = await run.last();
      assert.equal(w.started, true, 'the start code was traded');
      const code = run.lastStart()?.replace(/^\/#s=/, '') ?? '';
      assert.match(code, /^[A-Za-z0-9_-]{43}$/, 'the door answered 303 to /#s=<code>');
      assert.equal(new URL(page.url()).hash, '', 'the fragment is gone from the address');
      assert.equal(await page.evaluate(() => location.hash), '');
      await nothingStandalone('signed in');
      assert.equal(await page.locator('html').getAttribute('lang'), 'tr', 'the registration’s language');
      // The first request of the page is the start, with the code and no key;
      // every later fetch of the page's own /api/v1/ and /.celikpanel/
      // carried one and the same key; nothing else carried one, and the code
      // went with nothing else (the harness's guard).
      const seen = requestsOf(page, since);
      const fetched = seen.filter((r) => r.type === 'fetch' || r.type === 'xhr');
      assert.deepEqual(
        { path: fetched[0]?.path, method: fetched[0]?.method, start: fetched[0]?.start, key: fetched[0]?.key, size: fetched[0]?.size },
        { path: '/.celikpanel/start', method: 'POST', start: code, key: null, size: 0 },
        'the first request is the door’s start: the code in its header, no key, no body',
      );
      assert.deepEqual(seen.filter((r) => r.start !== null).length, 1, 'the code went once');
      const keyed = fetched.slice(1).filter((r) => keyedPath(r.path));
      assert.ok(keyed.length >= 2, `the page asked the program (${keyed.length})`);
      const keys = new Set(keyed.map((r) => r.key));
      assert.equal(keys.size, 1, 'one key');
      const key = [...keys][0];
      assert.ok(typeof key === 'string' && /^[A-Za-z0-9_-]{43}$/.test(key));
      assert.deepEqual(seen.filter((r) => !(keyedPath(r.path) && r.type === 'fetch') && r.key !== null), []);
      const content = await page.content();
      assert.equal(content.includes(key), false, 'the key is not in the page');
      assert.equal(content.includes(code), false, 'the code is not in the page');
      // The panel user the door names: shown beside the connection, as text.
      const user = await visible(byId('status-panel-user'));
      assert.equal(await user.locator('.shown').textContent(), PANEL_USER);
      assert.equal(await user.locator('b').count(), 0, 'no markup of it became an element');
      const kept = await storage();
      assert.deepEqual(kept.session, [], 'nothing in session storage');
      assert.equal(JSON.stringify(await page.evaluate(() => ({ ...localStorage }))).includes(key), false);
      assert.equal(kept.lang, null, 'the registration’s language is not stored as a choice');
      // The way back: an ordinary link to the door's fixed address, in the door's words.
      const back = await visible(byId('panel-back'));
      assert.equal(await back.evaluate((el) => el.tagName), 'A');
      assert.equal(await back.getAttribute('href'), '/.celikpanel/back');
      assert.equal(await back.getAttribute('target'), null, 'an ordinary link, in this window');
      await textMatches(back, /^Panelin veritabanlarına dön$/);
      assert.deepEqual(await page.getByTestId('panel-database').allTextContents(), [f().name, OTHER_DB]);
      // The connection's state in the words the tree and the list of saved connections use (lib/openConn.ts, stateWords).
      await textMatches(byId('start-state'), new RegExp(`^${tr['conn.state.open']}$`));
      // Both layouts and both looks: the way back is a control of the bar's
      // own height, never an underlined text link.
      for (const density of ['dense', 'roomy'] as const) {
        for (const look of ['light', 'dark'] as const) {
          await prefs(page, { look, density });
          const [b, s] = await Promise.all([back.boundingBox(), byId('settings').boundingBox()]);
          assert.ok(b && s && Math.abs(b.height - s.height) < 0.5 && Math.abs(b.y - s.y) < 0.5, `${density} ${look}: the same height as the settings button`);
          assert.equal(await back.evaluate((el) => getComputedStyle(el).textDecorationLine), 'none');
          await shot(page, `panel-${e.id}-workspace-tr-${density}-${look}`);
        }
      }
      await prefs(page, { look: 'device', density: 'dense' });
      assert.equal((await storage()).lang, null, 'saving the looks chose no language');
      assert.deepEqual(g.presence, [], 'no call to the presence route');
      assert.equal((await run.counts()).presence_refused, 0);
      // The way back: the window ends at the door (its end route, the key in
      // its header) and so at the program, then the door's way back leads to
      // the panel's page.
      const before = await run.counts();
      const leaving = Date.now();
      await back.click();
      await page.waitForURL((u) => u.origin === run.panel && u.pathname === '/databases');
      await endedByPage(w.n, 'the way back ended the window at the door and at the program');
      const now = await run.counts();
      assert.equal(now.end_route_ended - before.end_route_ended, 1, 'one end, by the end route');
      const ends = requestsOf(page, leaving).filter((r) => r.path === '/.celikpanel/end');
      assert.deepEqual(ends.map((r) => [r.type, r.method, r.key]), [['fetch', 'POST', key]], 'the end route, with the key in its header');
      await clean('workspace');
    });

    test('the start code is taken once: a second use is refused (410) and changes nothing', async () => {
      await fresh();
      const w = await run.last();
      const code = run.lastStart()?.replace(/^\/#s=/, '') ?? '';
      assert.match(code, /^[A-Za-z0-9_-]{43}$/);
      const before = await run.counts();
      const again = await page.evaluate(async (c) => {
        const res = await fetch('/.celikpanel/start', { method: 'POST', headers: { 'X-CDM-Start': c } });
        return { status: res.status, marked: res.headers.get('X-CelikPanel-Door'), body: (await res.json()) as { error?: { code?: string } } };
      }, code);
      assert.deepEqual({ status: again.status, marked: again.marked, code: again.body.error?.code }, { status: 410, marked: '1', code: 'DBM_OPEN_AGAIN' });
      assert.equal((await run.counts()).start_refused - before.start_refused, 1);
      assert.equal((await windowOf(w.n)).ended, '', 'the window lives');
      await expandPath(page, e.home(f()));
      await openRelationDoc(page, 'items');
      assert.equal(new URL(page.url()).pathname, '/');
      await clean('second use');
    });

    test('the browser’s history holds no key, and any start code it keeps is spent', async () => {
      // A browser with a profile on disk, so that its history is written
      // where it can be read; the same guards on the hosts it may ask.
      const profile = join(work, `history-${process.pid}-${e.id}`);
      rmSync(profile, { recursive: true, force: true });
      const ctx = await chromium.launchPersistentContext(profile, { channel: process.env.CDM_WEB_BROWSER ?? 'msedge', headless: true, locale: 'en-GB', args: ['--lang=en-GB'] });
      const hosts = new Set([new URL(run.base).host, new URL(run.panel).host]);
      const elsewhere: string[] = [];
      const keys = new Set<string>();
      ctx.on('request', (r) => {
        const u = new URL(r.url());
        if (u.protocol !== 'data:' && !hosts.has(u.host)) elsewhere.push(r.url());
        const k = r.headers()['x-cdm-window'];
        if (k) keys.add(k);
      });
      let urls: string[] = [];
      try {
        const p = ctx.pages()[0] ?? (await ctx.newPage());
        await run.endOpen();
        await run.enter(p);
        await workspace(p);
        await expandPath(p, e.home(f()));
        await openRelationDoc(p, 'items');
        await byId('panel-back', p).click();
        await p.waitForURL((u) => u.origin === run.panel);
      } finally {
        await ctx.close();
      }
      try {
        const db = new DatabaseSync(join(profile, 'Default', 'History'), { readOnly: true });
        try {
          urls = db.prepare('SELECT url FROM urls').all().map((row) => String(row.url));
        } finally {
          db.close();
        }
      } finally {
        rmSync(profile, { recursive: true, force: true });
      }
      assert.deepEqual(elsewhere, []);
      assert.equal(keys.size, 1, 'the page sent one key');
      const key = [...keys][0]!;
      assert.ok(urls.some((u) => u.startsWith(run.base)), 'the history holds the screens’ address');
      assert.deepEqual(urls.filter((u) => u.includes(key)), [], 'no address in the history holds the key');
      const codes = urls.flatMap((u) => {
        const m = /[#&]s=([A-Za-z0-9_-]+)/.exec(u);
        return m ? [m[1]!] : [];
      });
      // What the browser recorded before the page's first script ran: the
      // door takes such a code once, so it opens nothing again.
      for (const c of codes) {
        const res = await fetch(`${run.base}/.celikpanel/start`, { method: 'POST', headers: { 'X-CDM-Start': c } });
        assert.equal(res.status, 410, 'a code the history holds is spent');
        assert.equal(((await res.json()) as { error: { code: string } }).error.code, 'DBM_OPEN_AGAIN');
      }
      console.log(`history: ${urls.length} addresses, ${codes.length} of them with a spent start code`);
    });

    test('Try again on the drivers’ reading clears the error once the reading succeeds', async () => {
      await page.goto(`${run.base}/.celikpanel/back`);
      await run.endOpen();
      await page.route('**/api/v1/drivers', (route) => route.abort());
      await run.enter(page);
      const error = await visible(byId('error'), 30_000);
      await textMatches(error, /Araca şu anda panel üzerinden ulaşılamıyor\./);
      await page.unroute('**/api/v1/drivers');
      await byId('setup-try-again').click();
      await workspace();
      assert.equal(await page.locator('[data-testid="error"]').count(), 0, 'the earlier error is gone');
      await clean('drivers again', [/ERR_FAILED/]);
    });

    test('a language chosen here wins over the panel’s; without a choice, the panel’s again', async () => {
      await fresh();
      await prefs(page, { lang: 'en' });
      assert.equal(await page.locator('html').getAttribute('lang'), 'en');
      assert.equal((await storage()).lang, 'en');
      await fresh();
      assert.equal(await page.locator('html').getAttribute('lang'), 'en', 'the choice made here wins in the next window');
      await page.evaluate(() => localStorage.removeItem('cdm.lang'));
      await fresh();
      assert.equal(await page.locator('html').getAttribute('lang'), 'tr', 'without a choice, the registration’s language again');
      await clean('language');
    });

    test('the language from the first paint after the start: the registration’s from the moment the page has read it, in a browser of the other language', async () => {
      await page.goto(`${run.base}/.celikpanel/back`);
      await run.endOpen();
      for (const c of [
        { language: 'tr', locale: 'en-GB', browser: 'en' },
        { language: 'en', locale: 'tr-TR', browser: 'tr' },
      ] as const) {
        const other = await openBrowser(run, { panel: true, locale: c.locale });
        try {
          const p = other.page;
          await p.addInitScript(recordShown);
          await run.prepare({ language: c.language });
          await run.enter(p);
          await workspace(p);
          // The workspace, a table's document and the SQL console: the whole page in the registration's language.
          await expandPath(p, e.home(f()));
          await openRelationDoc(p, 'items');
          await toConsole(p);
          const seen = await p.evaluate(() => {
            const w = window as unknown as { __shown?: Shown[]; __stateRead?: number };
            return { shown: w.__shown ?? [], stateRead: w.__stateRead ?? null };
          });
          assert.ok(seen.stateRead !== null, 'the page read the program’s state answer');
          const read = seen.stateRead;
          const before = seen.shown.filter((s) => s.t < read);
          const after = seen.shown.filter((s) => s.t >= read);
          assert.ok(after.length > 0, 'the page changed after it read the state answer');
          // From the moment the page has read the registration's language, every
          // state of the page it shows is in that language: the html element's
          // and every sentence's.
          for (const s of after) {
            assert.equal(s.lang, c.language, `the html element's language at ${Math.round(s.t)} ms`);
            assert.deepEqual(foreignSentences(s.text, c.language), [], `no sentence of the other language at ${Math.round(s.t)} ms`);
          }
          // Before it, the page cannot know it (the door's start answer carries
          // no language): it speaks the browser's, as the stand-alone way does.
          // (A state with no text yet, before the look's script set the html
          // element's language, shows nothing.)
          for (const s of before.filter((x) => x.text.trim() !== '')) assert.equal(s.lang, c.browser, `before the state answer, the browser's language at ${Math.round(s.t)} ms`);
          const said = [...new Set(before.map((s) => s.text.trim()).filter((x) => x !== ''))];
          console.log(`registration ${c.language}, browser ${c.locale}: the state answer was read ${Math.round(read)} ms after the document began; before it ${before.length} states in ${c.browser} (${said.map((x) => JSON.stringify(x.replace(/\s+/g, ' '))).join(', ') || 'no text'}); after it ${after.length} states, all in ${c.language}`);
          assert.equal(await p.evaluate(() => localStorage.getItem('cdm.lang')), null, 'no language was stored as a choice');
          await byId('panel-back', p).click();
          await p.waitForURL((u) => u.origin === run.panel);
          assert.deepEqual([...other.problems, ...(await cspViolations(p).catch(() => []))], [], `${c.locale}: the browser's guards`);
        } finally {
          await other.close();
        }
      }
      await clean('language at the start');
    });

    test('a console opened from the toolbar with nothing picked: where the connection signs in to no database, in the first database the panel named; the line and the window say where', async () => {
      await fresh();
      // Nothing is picked in the tree: the console's place is the page's own choice.
      await page.getByTestId('new-sql').click();
      await current(page).locator('[data-testid="sql-area"]').waitFor({ state: 'visible' });
      const scope = await visible(current(page).locator('[data-testid="sql-scope"]'));
      // The connection's driver says whether it signs in to a database: the
      // PostgreSQL connection names one, the MariaDB connection none.
      if (e.id === 'mariadb') await textMatches(scope, new RegExp(`^Açıldığı yer: ${f().name}$`));
      else await textMatches(scope, /^Açıldığı yer: bağlantının giriş yaptığı veritabanı$/);
      await shot(page, `panel-${e.id}-console-place`);
      await runSql(e.id === 'mariadb' ? 'SELECT DATABASE() AS db' : 'SELECT current_database() AS db');
      await visible(current(page).locator('[data-testid="result-rows"]'), 30_000);
      const cell = current(page).locator('[data-testid="sql-results"] tbody tr').first().locator('td.cell').first();
      assert.equal((await cell.textContent())?.trim(), f().name, 'the database the console is in');
      assert.equal(await current(page).locator('[data-testid="statement-failed"]').count(), 0, 'no error of the engine: a database is selected');
      // The confirmation window names where the statements would run.
      await current(page).locator('[data-testid="sql-area"]').fill('DROP TABLE IF EXISTS cdm_never_made');
      await current(page).locator('[data-testid="sql-run"]').click();
      await visible(byId('sql-confirm'), 30_000);
      await textMatches(byId('confirm-runs-in'), new RegExp(`^Çalışacağı yer: ${f().name}( › public)?$`));
      // Nothing moved the session: the window does not say it did.
      assert.equal(await byId('confirm-moved').count(), 0, 'no move is claimed');
      if (e.id === 'mariadb') assert.equal(await byId('confirm-opened-in').count(), 0, 'opened where it runs: said once, as where it runs');
      else await textMatches(byId('confirm-opened-in'), /^SQL sekmesinin oturumunun açıldığı yer: bağlantının giriş yaptığı veritabanı$/);
      await page.keyboard.press('Escape');
      await byId('sql-confirm').waitFor({ state: 'detached' });
      await clean('console place');
    });

    test('a reload: the window ends as the page goes (the end beacon), and the reloaded page shows the door’s page; the key lived in memory only', async () => {
      await fresh();
      const w = await run.last();
      const since = Date.now();
      await page.reload();
      await atDoorsEnd(page, 'DBM_OPEN_AGAIN');
      await endedByPage(w.n, 'the end beacon ended the window at the door and at the program');
      const state = requestsOf(page, since).filter((r) => r.path === '/api/v1/state');
      assert.equal(state.length, 1, 'the page asked the program’s state as the stand-alone way does');
      assert.equal(state[0]?.key, null, 'with no key: there was none left');
      assert.equal(requestsOf(page, since).some((r) => r.key !== null || r.start !== null), false);
      await clean('reload');
    });

    test('closing the tab ends its window at the door and at the program (the end beacon); the other tab’s window lives', async () => {
      await fresh();
      const first = await run.last();
      await run.prepare({ database: e.second ?? OTHER_DB });
      const other = await openWindow(g);
      try {
        await run.enter(other);
        await workspace(other, e.second ?? f().name);
      } catch (err) {
        await other.close();
        throw err;
      }
      const w = await run.last();
      assert.notEqual(w.n, first.n);
      const before = await run.counts();
      await other.close({ runBeforeUnload: true });
      await endedByPage(w.n, 'the closed tab’s window');
      assert.equal((await run.counts()).end_route_ended - before.end_route_ended, 1);
      assert.equal((await windowOf(first.n)).ended, '', 'the first tab’s window lives');
      await expandPath(page, e.home(f()));
      await openRelationDoc(page, 'items');
      assert.equal((await windowOf(first.n)).ended, '');
      await clean('tab closed');
    });

    test('going back to the screens after leaving them without the way back: the window ended as the page went, and the page shows the door’s page', async () => {
      await fresh();
      const w = await run.last();
      await page.goto(`${run.panel}/databases`);
      await endedByPage(w.n, 'leaving ended the window (the end beacon)');
      const since = Date.now();
      await page.goBack();
      // The browser loads the screens again (their answers are no-store, so
      // it keeps no copy to restore): no code and no key, the door's page.
      // Were the page restored as it was, it would drop its key and show the
      // door's page as well (src/boot.ts, pageshow).
      await page.waitForURL((u) => u.pathname === '/.celikpanel/ended', { timeout: 30_000 });
      const search = new URL(page.url()).search;
      assert.ok(search === '' || search === '?c=DBM_OPEN_AGAIN', `the door's page for no window (${search})`);
      await textMatches(page.locator('h1'), /^This window is over$/);
      assert.equal(requestsOf(page, since).some((r) => r.key !== null || r.start !== null), false, 'nothing went with a key or a code');
      console.log(`going back: ${search === '' ? 'restored, then the door’s page' : 'loaded again, then the door’s page'}`);
      await clean('going back');
    });

    test('a second window in the same browser acts only on its own', async () => {
      await fresh();
      const first = await run.last();
      // Another database: a window of the same set for the same database replaces the first.
      await run.prepare({ language: 'en', database: e.second ?? OTHER_DB });
      const other = await openWindow(g);
      const since = Date.now();
      try {
        await run.enter(other);
        await workspace(other, e.second ?? f().name);
        const second = await run.last();
        assert.equal(second.n, first.n + 1);
        assert.equal(second.database, e.second ?? OTHER_DB);
        assert.equal((await windowOf(first.n)).ended, '', 'not replaced: another database');
        assert.equal(await other.locator('html').getAttribute('lang'), 'en', 'the second window’s own sign-in');
        assert.equal(await page.locator('html').getAttribute('lang'), 'tr', 'the first window’s, unchanged');
        assert.deepEqual(
          await other.getByTestId('panel-database').allTextContents(),
          e.second ? [e.second, f().name, OTHER_DB] : [f().name, OTHER_DB],
          'the databases the panel named for the second window',
        );
        assert.deepEqual(await page.getByTestId('panel-database').allTextContents(), [f().name, OTHER_DB]);
        const keyOf = (p: Page) => new Set(requestsOf(p, since).filter((r) => r.key !== null).map((r) => r.key));
        await expandPath(page, e.home(f()));
        await openRelationDoc(page, 'items');
        const k1 = keyOf(page);
        const k2 = keyOf(other);
        assert.equal(k1.size, 1);
        assert.equal(k2.size, 1);
        assert.notDeepEqual([...k1], [...k2], 'each window sends its own key');
        // The door ends the second window: only the second page leaves; the
        // first goes on.
        await run.end(second.n);
        await other.locator(`[data-testid="tree-container"][data-name=${JSON.stringify(e.second ?? f().name)}]`).first().getByTestId('tree-twisty').click();
        await atDoorsEnd(other, 'DBM_ENDED_REFUSED');
        await openRelationDoc(page, 'items_view');
        assert.equal(new URL(page.url()).pathname, '/');
        assert.equal((await run.windows()).find((w) => w.n === first.n)?.ended, '');
      } finally {
        await other.close();
      }
      await clean('second window');
    });

    test('the warning two minutes before the door’s idle end, without a request of the page’s own; input takes it away at once', async () => {
      // A registered idle of 270 seconds: the window's own is 150; the warning
      // comes 30 seconds after the window opened.
      await run.prepare({ idle: 270 });
      await fresh();
      const w = await run.last();
      const warning = await visible(byId('idle-warning'), 90_000);
      await textMatches(warning, /Bu pencere 2 dakika kullanılmazsa kapanacak\. Açık tutmak için imleci oynatın ya da bir tuşa basın\./);
      let now = (await run.windows()).find((x) => x.n === w.n);
      assert.equal(now?.activity, 0, 'no activity without the person');
      // The start answered the first; the state is read before the warning,
      // once more when the door's whole seconds give a little more time, and at
      // most once again when a read lands on the second's edge.
      assert.ok(now !== undefined && now.state >= 1 && now.state <= 3, `the state read before the warning (${now?.state})`);
      await shot(page, `panel-${e.id}-warning`);
      await page.mouse.move(300, 300);
      await page.mouse.move(320, 340);
      await byId('idle-warning').waitFor({ state: 'detached', timeout: 10_000 });
      for (let i = 0; i < 6; i++) {
        await page.mouse.move(100 + i * 20, 200);
        await page.keyboard.press('Shift');
        await page.waitForTimeout(200);
      }
      now = (await run.windows()).find((x) => x.n === w.n);
      assert.equal(now?.activity, 1, 'one activity call, at once, and no more within the minute');
      assert.equal(now?.ended, '');
      assert.deepEqual(g.presence, []);
      await clean('warning');
    });

    test('the door ends the window while a document is open and a statement runs: the page leaves for the door’s page and the engine session ends', async () => {
      const mark = `door-end-${Math.random().toString(36).slice(2)}`;
      await fresh();
      const w = await run.last();
      await expandPath(page, e.home(f()));
      await openRelationDoc(page, 'items');
      await toConsole(page);
      await current(page).locator('[data-testid="sql-area"]').fill(`/* ${mark} */ ${e.sleep}`);
      await byId('sql-run').click();
      const started = Date.now();
      await visible(byId('sql-running'));
      assert.ok(fixtureSessions(e.id, f()) >= 1, 'the statement runs in the engine');
      await run.end(w.n, 'DBM_ENDED_IDLE');
      await atDoorsEnd(page, 'DBM_ENDED_IDLE', 60_000);
      assert.equal((await page.content()).includes(mark), false);
      // PostgreSQL cancels the statement without a connection of the
      // sign-in's own. MariaDB stops it only with KILL QUERY on another
      // connection, which the window's one connection (the panel's default)
      // leaves no room for: the driver ends the session, and the statement
      // goes on in the server until its time limit, the console's 60 seconds
      // and two more (internal/engine/mariadb/budget.go and change.go).
      const consoleSeconds = 60; // CONSOLE_SECONDS in src/lib/limits.ts
      const deadline = e.id === 'postgresql' ? Date.now() + 30_000 : started + (consoleSeconds + 15) * 1000;
      while (fixtureSessions(e.id, f()) > 0 && Date.now() < deadline) await page.waitForTimeout(500);
      assert.equal(fixtureSessions(e.id, f()), 0, `no engine session is left (${Math.round((Date.now() - started) / 1000)} s after the statement started)`);
      await clean('door end');
    });

    test('the program’s end that crosses the door’s end: the door is asked, and its page wins over the screens’ own', async () => {
      // An answer already under way when the door ended the window comes back
      // as the program's own 401. Here every answer of the program is that 401
      // once the door has ended the window; only the door's state can say why.
      await fresh();
      const w = await run.last();
      await expandPath(page, e.home(f()));
      await openRelationDoc(page, 'items');
      let ended = false;
      await page.route('**/api/v1/**', (route) =>
        ended ? route.fulfill({ status: 401, contentType: 'application/json', body: '{"error":{"code":"sign_in_required"}}' }) : route.continue(),
      );
      await run.end(w.n, 'DBM_ENDED_IDLE');
      ended = true;
      try {
        await page.locator(`[data-testid="tree-relation"][data-name="items_view"]`).first().dblclick();
        await atDoorsEnd(page, 'DBM_ENDED_IDLE');
        assert.equal(await page.locator('[data-testid="panel-end"]').count(), 0);
      } finally {
        await page.unroute('**/api/v1/**');
      }
      await clean('crossing ends');
    });

    test('the program ends the window’s sign-in on its own: the door ends the window, and the page leaves for the door’s page', async () => {
      // The door answers the program's 401 sign_in_required itself, marked
      // (DBM_OPEN_AGAIN), and ends the window first: the program's own 401
      // never reaches the page behind the door.
      await fresh();
      const w = await run.last();
      await expandPath(page, e.home(f()));
      await openRelationDoc(page, 'items');
      await run.endProgram(w.n);
      await page.locator(`[data-testid="tree-relation"][data-name="items_view"]`).first().dblclick();
      await atDoorsEnd(page, 'DBM_OPEN_AGAIN');
      const now = await windowOf(w.n);
      assert.deepEqual({ ended: now.ended, by: now.by, program_end: now.program_end }, { ended: 'DBM_OPEN_AGAIN', by: 'door', program_end: 0 }, 'the program held no sign-in any more');
      assert.equal(await page.locator('[data-testid="panel-end"]').count(), 0);
      await clean('program end');
    });

    test('an answer of the program that copies a door’s code is the program’s own, never followed', async () => {
      // Unmarked 403 with the code IDLE: an error of the program, said in place.
      await page.goto(`${run.base}/.celikpanel/back`);
      await run.endOpen();
      await page.route('**/api/v1/drivers', (route) => route.fulfill({ status: 403, contentType: 'application/json', body: '{"error":{"code":"IDLE"}}' }));
      await run.enter(page);
      await visible(byId('error'), 30_000);
      await page.waitForTimeout(1_000);
      assert.equal(new URL(page.url()).pathname, '/', 'not followed');
      await page.unroute('**/api/v1/drivers');
      await byId('setup-try-again').click();
      await workspace();
      // Unmarked 401 with the code IDLE: the program's own problem, said in
      // place; only a marked answer ends a window, so nothing leaves or ends.
      await page.goto(`${run.base}/.celikpanel/back`);
      await run.endOpen();
      await page.route('**/api/v1/drivers', (route) => route.fulfill({ status: 401, contentType: 'application/json', body: '{"error":{"code":"IDLE"}}' }));
      await run.enter(page);
      const w = await run.last();
      await visible(byId('error'), 30_000);
      await page.waitForTimeout(1_000);
      assert.equal(new URL(page.url()).pathname, '/', 'not followed');
      assert.equal(await page.locator('[data-testid="panel-end"]').count(), 0, 'not the screens’ end page either');
      assert.equal((await windowOf(w.n)).ended, '', 'the window lives');
      await page.unroute('**/api/v1/drivers');
      await byId('setup-try-again').click();
      await workspace();
      await clean('copied code');
    });

    test('an unmarked 401 sign_in_required of the program: its own problem in place, with its fix; nothing leaves and nothing ends', async () => {
      await fresh();
      const w = await run.last();
      await expandPath(page, e.home(f()));
      await openRelationDoc(page, 'items');
      const before = await run.counts();
      await page.route('**/api/v1/connections/**', (route) =>
        route.request().postData()?.includes('items_view')
          ? route.fulfill({ status: 401, contentType: 'application/json', body: '{"error":{"code":"sign_in_required","message":"m"}}' })
          : route.continue(),
      );
      try {
        await page.locator('[data-testid="tree-relation"][data-name="items_view"]').first().dblclick();
        await visible(current(page).getByText('Oturumunuz sona erdi.'), 30_000);
        await visible(current(page).getByText('Veritabanını panelden yeniden açın.'));
        await page.waitForTimeout(1_000);
      } finally {
        await page.unroute('**/api/v1/connections/**');
      }
      await shot(page, `panel-${e.id}-unmarked-401`);
      assert.equal(new URL(page.url()).pathname, '/', 'the page stays');
      assert.equal(await page.locator('[data-testid="panel-end"]').count(), 0, 'no end page');
      assert.ok((await page.locator('[data-testid="doc-tab"]').count()) > 0, 'the documents are still open');
      const now = await windowOf(w.n);
      assert.equal(now.ended, '', 'the window lives at the door');
      assert.equal((await run.counts()).end_route - before.end_route, 0, 'the page did not end it');
      await openRelationDoc(page, 'Mixed Case  Table');
      await clean('unmarked 401', [/status of 401/]);
    });

    test('a state of the program without the window’s sign-in (unmarked): its problem in place with its fix and the way back; the door is asked once, nothing ends until the person takes the way back', async () => {
      await page.goto(`${run.base}/.celikpanel/back`);
      await run.endOpen();
      const before = await run.counts();
      const since = Date.now();
      await page.route('**/api/v1/state', async (route) => {
        const res = await route.fetch();
        const body = (await res.json()) as Record<string, unknown>;
        delete body.panel;
        await route.fulfill({ status: res.status(), contentType: 'application/json', body: JSON.stringify(body) });
      });
      let w: DoorWindow | null = null;
      try {
        await run.enter(page);
        w = await run.last();
        await problemShown('signin', w.n, 0, before, since);
      } finally {
        await page.unroute('**/api/v1/state');
      }
      assert.ok(w);
      await shot(page, `panel-${e.id}-problem-signin`);
      // The way back ends the window, when the person takes it.
      const leaving = Date.now();
      await byId('panel-back').click();
      await page.waitForURL((u) => u.origin === run.panel && u.pathname === '/databases');
      await endedByPage(w.n, 'the way back from the problem page ended the window');
      assert.equal((await run.counts()).end_route_ended - before.end_route_ended, 1);
      assert.deepEqual(
        requestsOf(page, leaving)
          .filter((r) => r.path === '/.celikpanel/end')
          .map((r) => [r.type, r.method, r.key !== null]),
        [['fetch', 'POST', true]],
      );
      await clean('state without the sign-in');
    });

    test('the window’s connection said deleted or changed elsewhere by the program (unmarked): its problem in place, the workspace off the screen; the door is asked once and nothing ends', async () => {
      for (const how of ['gone', 'changed'] as const) {
        await page.goto(`${run.base}/.celikpanel/back`);
        await run.endOpen();
        const before = await run.counts();
        const since = Date.now();
        // The program's reading of the one connection, as the page checks it before it opens it.
        await page.route('**/api/v1/connections/*', async (route) => {
          if (route.request().method() !== 'GET') return route.continue();
          if (how === 'gone') return route.fulfill({ status: 404, contentType: 'application/json', body: '{"error":{"code":"not_found","message":"m"}}' });
          const res = await route.fetch();
          const body = (await res.json()) as { version?: number };
          return route.fulfill({ status: res.status(), contentType: 'application/json', body: JSON.stringify({ ...body, version: (body.version ?? 0) + 1 }) });
        });
        try {
          await run.enter(page);
          const w = await run.last();
          await problemShown('connection', w.n, 0, before, since);
        } finally {
          await page.unroute('**/api/v1/connections/*');
        }
        await shot(page, `panel-${e.id}-problem-${how}`);
      }
      await clean('connection gone or changed');
    });

    test('a list of the program without the window’s connection (unmarked), at first or later: its problem in place; a marked refusal of the door’s state is followed', async () => {
      // At first: the list holds nothing.
      await page.goto(`${run.base}/.celikpanel/back`);
      await run.endOpen();
      const before = await run.counts();
      const since = Date.now();
      await page.route('**/api/v1/connections', (route) =>
        route.request().method() === 'GET' ? route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }) : route.continue(),
      );
      try {
        await run.enter(page);
        const w = await run.last();
        await problemShown('connection', w.n, 0, before, since);
      } finally {
        await page.unroute('**/api/v1/connections');
      }
      // Later: the list read again (every 30 seconds) no longer holds it, and
      // the door ended the window meanwhile. Nothing of the program's reaches
      // the door here, so only the door's state can say that the window is
      // over: the page follows it, never the program's list.
      await fresh();
      const w = await run.last();
      await page.route('**/api/v1/**', (route) => {
        const u = new URL(route.request().url());
        if (u.pathname === '/api/v1/connections' && route.request().method() === 'GET') return route.fulfill({ status: 200, contentType: 'application/json', body: '[]' });
        return route.abort();
      });
      try {
        await run.end(w.n);
        await atDoorsEnd(page, 'DBM_ENDED_REFUSED', 60_000);
      } finally {
        await page.unroute('**/api/v1/**');
      }
      assert.equal(await page.locator('[data-testid="panel-problem"]').count(), 0);
      await clean('list without the connection', [/ERR_FAILED/]);
    });

    test('a start code arriving in the live page (a changed fragment) leaves the address at once and is neither traded nor kept', async () => {
      await fresh();
      const w = await run.last();
      const since = Date.now();
      await page.evaluate((c) => {
        location.hash = `s=${c}`;
      }, 'A'.repeat(43));
      await page.waitForFunction(() => location.hash === '', undefined, { timeout: 10_000 });
      assert.equal(new URL(page.url()).hash, '');
      await expandPath(page, e.home(f()));
      await openRelationDoc(page, 'items');
      assert.deepEqual(requestsOf(page, since).filter((r) => r.start !== null || r.path === '/.celikpanel/start'), [], 'nothing was traded');
      assert.equal((await windowOf(w.n)).ended, '', 'the window lives');
      await clean('a start code later');
    });

    test('a start code that loses (a marked 410 DBM_OPEN_AGAIN at the start): the page leaves for the door’s page, which says the door’s sentence, and never tries the code again', async () => {
      await page.goto(`${run.base}/.celikpanel/back`);
      await run.endOpen();
      const before = await run.counts();
      const since = Date.now();
      await run.hold('DBM_OPEN_AGAIN', 410);
      try {
        await run.enter(page);
        await atDoorsEnd(page, 'DBM_OPEN_AGAIN');
      } finally {
        await run.hold(null);
      }
      await page.waitForTimeout(1_000);
      const starts = requestsOf(page, since).filter((r) => r.start !== null);
      assert.equal(starts.length, 1, 'the code went once');
      assert.equal((await run.counts()).start - before.start, 1, 'the door saw one start');
      const w = await run.last();
      assert.deepEqual({ ended: w.ended, started: w.started }, { ended: 'DBM_OPEN_AGAIN', started: false });
      // The door's page says the door's own sentence for its code.
      await textMatches(page.locator('p').first(), /^The stand-in door holds no open window for this page\. Open the database again from the panel\.$/);
      await clean('start lost');
    });

    test('each passing answer of the door keeps the page and says the door’s own sentence in place; Try again works once the door passes requests on', async () => {
      for (const code of ['DBM_CHECK_UNAVAILABLE', 'DBM_TOO_MANY']) {
        await fresh();
        const w = await run.last();
        await expandPath(page, e.home(f()));
        await openRelationDoc(page, 'items');
        await run.hold(code);
        await page.locator(`[data-testid="tree-relation"][data-name="items_view"]`).first().dblclick();
        const held = await visible(byId('door-hold'), 30_000);
        await textMatches(held, within(heldWords(code)));
        assert.equal((await held.textContent())?.includes('Panel bunu şu anda iletemiyor'), false, `${code}: the door’s sentence, not the page’s own`);
        assert.equal(new URL(page.url()).pathname, '/', `${code}: the page stays`);
        await shot(page, `panel-${e.id}-held-${code}`);
        await byId('door-hold-retry').click();
        await page.waitForTimeout(1_000);
        assert.equal(await byId('door-hold').count(), 1, `${code}: still held, still said`);
        await run.hold(null);
        await byId('door-hold-retry').click();
        await byId('door-hold').waitFor({ state: 'detached', timeout: 10_000 });
        assert.ok((await page.locator('[data-testid="doc-tab"]').count()) > 0, `${code}: the documents are still open`);
        await openRelationDoc(page, 'Mixed Case  Table');
        assert.equal((await windowOf(w.n)).ended, '', `${code}: the window lives`);
      }
      // The start itself held: the code is kept for Try again within its minute.
      await page.goto(`${run.base}/.celikpanel/back`);
      await run.endOpen();
      await run.hold('DBM_BUSY');
      const heldSince = Date.now();
      await run.enter(page);
      const held = await visible(byId('door-hold'), 30_000);
      const said = (await held.textContent()) ?? '';
      assert.ok(said.includes(heldWords('DBM_BUSY')) || said.includes(heldWordsEn('DBM_BUSY')), `the door’s sentence at the start: ${said}`);
      assert.equal((await run.last()).started, false, 'the code is not traded yet');
      await run.hold(null);
      await byId('door-hold-retry').click();
      await workspace();
      assert.equal((await run.last()).started, true);
      const code = run.lastStart()?.replace(/^\/#s=/, '') ?? '';
      assert.deepEqual(
        requestsOf(page, heldSince)
          .filter((r) => r.start !== null)
          .map((r) => r.start),
        [code, code],
        'the held start kept its code, and Try again sent the same one',
      );
      await clean('held', [/status of 503/]);
    });

    test('the door’s passing sentence goes with the next answer the door passes on, without Try again, and stays while requests are still held', async () => {
      for (const code of ['DBM_TOO_MANY', 'DBM_BUSY']) {
        await fresh();
        const w = await run.last();
        await expandPath(page, e.home(f()));
        await openRelationDoc(page, 'items');
        await visible(current(page).getByText('item 001', { exact: true }), 30_000);
        const refresh = current(page).locator('[data-testid="grid-refresh"]');
        await run.hold(code);
        await refresh.click();
        // Said in place, where the rows were asked, and above the documents.
        const held = await visible(byId('door-hold'), 30_000);
        await textMatches(held, within(heldWords(code)));
        await textMatches(await visible(current(page).locator('[data-testid="grid-failed"]')), within(heldWords(code)));
        // Asked again while the door still holds: both stay.
        const sends = requestsOf(page, 0).filter((r) => r.path.endsWith('/read')).length;
        await refresh.click();
        const until = Date.now() + 10_000;
        while (requestsOf(page, 0).filter((r) => r.path.endsWith('/read')).length === sends && Date.now() < until) await page.waitForTimeout(100);
        await page.waitForTimeout(1_000);
        assert.equal(await byId('door-hold').count(), 1, `${code}: still held, still said above`);
        assert.equal(await current(page).locator('[data-testid="grid-failed"]').count(), 1, `${code}: still said where the rows were asked`);
        // The door passes requests on again: the next Refresh's rows take both
        // sentences away at once, with no Try again pressed.
        await run.hold(null);
        await refresh.click();
        await visible(current(page).getByText('item 001', { exact: true }), 30_000);
        assert.equal(await byId('door-hold').count(), 0, `${code}: the notice above the documents went with the rows`);
        assert.equal(await current(page).locator('[data-testid="grid-failed"]').count(), 0, `${code}: the grid's own sentence went with the rows`);
        assert.equal((await windowOf(w.n)).ended, '', `${code}: the window lives`);
      }
      await clean('held, then passed', [/status of 503/]);
    });

    // The door answers a hold also after it passed the request on to the
    // program (the connection to it broke, or it refused the program's
    // answer): X-CelikPanel-Door-Sent 1, or no such header, says the request
    // may have been done; only 0 says it was not passed on.
    /** The fixture's items table, as a statement in the lab names it. */
    const itemsTable = () => (e.id === 'postgresql' ? 'public.items' : `\`${f().name}\`.items`);
    const noteOf = (id: string) => labValue(e.id, f(), `SELECT note FROM ${itemsTable()} WHERE id = ${id}`);
    /** The note as it is, NULL told apart from the empty text. */
    const noteRaw = (id: string) => labValue(e.id, f(), `SELECT CASE WHEN note IS NULL THEN '-null-' ELSE note END FROM ${itemsTable()} WHERE id = ${id}`);

    test('a row change the door held after it may have passed it on is said as not known to have run: no Try again, the same plan never offered again, and the row is changed; held with 0 it is said as before and can be run again', async () => {
      await fresh();
      await expandPath(page, e.home(f()));
      await openRelationDoc(page, 'items');
      await visible(current(page).getByText('item 001', { exact: true }), 30_000);
      const cellAt = (r: number, c: number) => current(page).locator(`[data-testid="grid"] [data-pos="${r},${c}"]`);
      const RUN = '/api/v1/connections/*/changes/run';
      const runs = () => requestsOf(page, 0).filter((r) => r.method === 'POST' && /\/changes\/run$/.test(r.path)).length;
      const restore: Array<[string, string]> = [];
      try {
        /** Changes the note of row r to value; the run is held as the door is told. */
        const changeHeld = async (r: number, value: string, sent: '1' | '0' | 'none', code?: string) => {
          const id = ((await cellAt(r, 0).textContent()) ?? '').trim();
          assert.match(id, /^\d+$/, `row ${r}: its key`);
          restore.push([id, noteRaw(id)]);
          await cellAt(r, 2).dblclick();
          const input = current(page).locator('[data-testid="cell-editor-input"]');
          await visible(input);
          await input.fill(value);
          await input.press('Enter');
          const win = await visible(page.getByTestId('plan-window'));
          await win.locator('[data-testid="plan-statement"]').first().waitFor();
          await textMatches(win.getByTestId('confirm-yes'), new RegExp(`^${tr['edit.plan.run.update']}$`));
          await run.holdNext({ path: RUN, method: 'POST', sent, code });
          const before = runs();
          await win.getByTestId('confirm-yes').click();
          const problem = await visible(win.getByTestId('plan-problem'), 30_000);
          assert.equal(runs(), before + 1, 'the run was sent once');
          return { id, win, problem };
        };
        /**
         * Said as one whose outcome is not known; the door's sentence beside
         * it only when the door said it passed the run on (1), and nowhere when
         * it did not say (none); the program ran it.
         */
        const notKnown = async (r: number, sent: '1' | 'none') => {
          const value = `held ${sent} ${randomBytes(3).toString('hex')}`;
          const { id, win, problem } = await changeHeld(r, value, sent);
          // The notice at the top in its second form: the page's own words, never "try again".
          const notice = await visible(byId('door-hold'));
          const noticeSaid = (await notice.textContent()) ?? '';
          assert.ok(noticeSaid.includes(tr['door.hold.unsure.title']) && noticeSaid.includes(tr['door.hold.unsure.next']), `${sent}: the notice's second form: ${noticeSaid}`);
          assert.ok(!noticeSaid.includes('yeniden deneyin'), `${sent}: the notice never says "try again": ${noticeSaid}`);
          await textMatches(byId('door-hold-retry'), new RegExp(`^${tr['door.hold.ask_again']}$`));
          assert.equal(await problem.getAttribute('data-code'), 'unanswered_held', `${sent}: not said as a plain hold`);
          assert.equal(await problem.getAttribute('data-fix'), 'reread');
          assert.equal(await problem.locator('[data-guidance]').first().getAttribute('data-guidance'), 'unknown');
          await textMatches(problem, within(tr['edit.problem.unanswered_held.title']));
          if (sent === '1') {
            await textMatches(problem.getByTestId('door-aside'), within(passedWords('DBM_NOT_ANSWERING')));
            await textMatches(notice.getByTestId('door-aside'), within(passedWords('DBM_NOT_ANSWERING')));
          } else {
            // A door that does not say whether it passed the run on: its sentence (its usual one, "try again") is nowhere.
            assert.equal(await page.locator('[data-testid="door-aside"]').count(), 0, 'none: no sentence beside the page\'s words');
            const all = (await page.locator('body').textContent()) ?? '';
            assert.ok(!all.includes(heldWords('DBM_NOT_ANSWERING')) && !all.includes(passedWords('DBM_NOT_ANSWERING')), `none: the door's sentence is not on the screen: ${all}`);
          }
          const said = (await problem.textContent()) ?? '';
          assert.ok(!said.includes('yeniden deneyin'), `${sent}: never "try again": ${said}`);
          assert.ok(!said.includes(tr['err.tool.door_hold.next']), `${sent}: not the hold's own next step`);
          // The same plan is not offered again: the one action reads the rows.
          await textMatches(win.getByTestId('confirm-yes'), new RegExp(`^${tr['edit.fix.reread']}$`));
          // A hold is not a page without answers: that notice does not come up; the door's does.
          assert.equal(await page.locator('[data-testid="reach"]').count(), 0, `${sent}: no "no answer" notice`);
          await shot(page, `panel-${e.id}-held-passed-${sent}`);
          // The program ran it.
          await labUntil(e.id, f(), `SELECT note FROM ${itemsTable()} WHERE id = ${id}`, new RegExp(`^${value}$`));
          // Read again: the window goes, and the row shows what the program holds.
          await win.getByTestId('confirm-yes').click();
          await win.waitFor({ state: 'detached' });
          await page.keyboard.press('Escape');
          await textMatches(cellAt(r, 2), new RegExp(`^${value}$`), 30_000);
          await byId('door-hold').waitFor({ state: 'detached', timeout: 30_000 });
          assert.equal(noteOf(id), value, `${sent}: changed once, and only by that run`);
        };
        await notKnown(5, '1');
        await notKnown(6, 'none');

        // Held with 0: not passed on. Said as a hold always was ("try again"),
        // nothing ran, and the change can be prepared and run again: once.
        const value = `held 0 ${randomBytes(3).toString('hex')}`;
        const { id, win, problem } = await changeHeld(7, value, '0', 'DBM_BUSY');
        const was = restore.at(-1)![1];
        await textMatches(problem, within(heldWords('DBM_BUSY')));
        // The notice at the top as it always was: the door's sentence, and Try again.
        const notice = await visible(byId('door-hold'));
        await textMatches(notice, within(heldWords('DBM_BUSY')));
        await textMatches(byId('door-hold-retry'), new RegExp(`^${tr['action.try_again']}$`));
        assert.ok(!((await problem.textContent()) ?? '').includes(tr['edit.problem.unanswered_held.title']), 'not said as one that may have run');
        assert.equal(await page.locator('[data-testid="reach"]').count(), 0);
        assert.equal(noteRaw(id), was, 'nothing ran');
        await textMatches(win.getByTestId('confirm-yes'), new RegExp(`^${tr['edit.plan.again']}$`));
        await shot(page, `panel-${e.id}-held-not-passed`);
        await win.getByTestId('confirm-yes').click();
        await textMatches(win.getByTestId('confirm-yes'), new RegExp(`^${tr['edit.plan.run.update']}$`), 30_000);
        const before = runs();
        await win.getByTestId('confirm-yes').click();
        await win.waitFor({ state: 'detached', timeout: 30_000 });
        assert.equal(runs(), before + 1, 'run once more');
        assert.equal(noteOf(id), value, 'changed, once');
        await textMatches(cellAt(7, 2), new RegExp(`^${value}$`), 30_000);
        await clean('row changes held', [/status of 503/]);
      } finally {
        for (const [id, note] of restore) {
          const v = note === '-null-' ? 'NULL' : `'${note.replace(/'/g, "''")}'`;
          labValue(e.id, f(), `UPDATE ${itemsTable()} SET note = ${v} WHERE id = ${id}`);
        }
      }
    });

    test('a read the door held after it passed it on (1): in place, the panel could not bring the answer back; the notice’s first form with the general title, its own next step and Try again; the door’s sentence of a request that may have been done nowhere', async () => {
      await fresh();
      await expandPath(page, e.home(f()));
      await openRelationDoc(page, 'items');
      await visible(current(page).getByText('item 001', { exact: true }), 30_000);
      await run.holdNext({ path: '/api/v1/connections/*/read', method: 'POST', sent: '1' });
      await current(page).locator('[data-testid="grid-refresh"]').click();
      const failed = await visible(current(page).locator('[data-testid="grid-failed"]'), 30_000);
      await textMatches(failed, within(tr['err.tool.door_hold.passed.title']));
      await textMatches(failed, within(tr['err.tool.door_hold.passed.next']));
      const failedSaid = (await failed.textContent()) ?? '';
      assert.ok(!failedSaid.includes(tr['err.tool.door_hold.title']), `not "cannot pass this on": ${failedSaid}`);
      const notice = await visible(byId('door-hold'));
      await textMatches(notice, within(tr['door.hold.unsure.title']));
      await textMatches(notice, within(tr['door.hold.next']));
      const noticeSaid = (await notice.textContent()) ?? '';
      assert.ok(!noticeSaid.includes(tr['door.hold.title']) && !noticeSaid.includes(tr['door.hold.unsure.next']), `the first form, its title the general one: ${noticeSaid}`);
      await textMatches(byId('door-hold-retry'), new RegExp(`^${tr['action.try_again']}$`));
      assert.equal(await page.locator('[data-testid="door-aside"]').count(), 0, 'no sentence beside the page\'s words');
      const all = (await page.locator('body').textContent()) ?? '';
      assert.ok(!all.includes(passedWords('DBM_NOT_ANSWERING')) && !all.includes(heldWords('DBM_NOT_ANSWERING')), `the door's sentence is not on the screen: ${all}`);
      await shot(page, `panel-${e.id}-held-read-1`);
      // Try again reads the rows: both go.
      await byId('door-hold-retry').click();
      await byId('door-hold').waitFor({ state: 'detached', timeout: 30_000 });
      await current(page).locator('[data-testid="grid-refresh"]').click();
      await visible(current(page).getByText('item 001', { exact: true }), 30_000);
      await clean('a read held with 1', [/status of 503/]);
    });

    test('a read the door held without saying whether it passed it on, with no sentence in the page’s language: in place the general title and Wait a moment, then try again; the notice’s first form with the general title, its own next step and Try again', async () => {
      await fresh();
      await expandPath(page, e.home(f()));
      await openRelationDoc(page, 'items');
      await visible(current(page).getByText('item 001', { exact: true }), 30_000);
      await run.holdNext({ path: '/api/v1/connections/*/read', method: 'POST', sent: 'none', code: 'DBM_BUSY', words: 'en' });
      await current(page).locator('[data-testid="grid-refresh"]').click();
      const failed = await visible(current(page).locator('[data-testid="grid-failed"]'), 30_000);
      await textMatches(failed, within(tr['err.tool.door_hold.unsaid.title']));
      await textMatches(failed, within(tr['err.tool.door_hold.next']));
      const failedSaid = (await failed.textContent()) ?? '';
      assert.ok(!failedSaid.includes(tr['err.tool.door_hold.title']), `not "cannot pass this on": ${failedSaid}`);
      const notice = await visible(byId('door-hold'));
      await textMatches(notice, within(tr['door.hold.unsure.title']));
      await textMatches(notice, within(tr['door.hold.next']));
      const noticeSaid = (await notice.textContent()) ?? '';
      assert.ok(!noticeSaid.includes(tr['door.hold.title']) && !noticeSaid.includes(tr['door.hold.unsure.next']), `the first form, its title the general one: ${noticeSaid}`);
      await textMatches(byId('door-hold-retry'), new RegExp(`^${tr['action.try_again']}$`));
      const all = (await page.locator('body').textContent()) ?? '';
      assert.ok(!all.includes(heldWordsEn('DBM_BUSY')) && !all.includes(heldWords('DBM_BUSY')), `no sentence of the door is on the screen: ${all}`);
      await shot(page, `panel-${e.id}-held-read-unsaid`);
      await byId('door-hold-retry').click();
      await byId('door-hold').waitFor({ state: 'detached', timeout: 30_000 });
      await current(page).locator('[data-testid="grid-refresh"]').click();
      await visible(current(page).getByText('item 001', { exact: true }), 30_000);
      await clean('a read held without the header', [/status of 503/]);
    });

    test('a console statement the door held after it may have passed it on is said as not known to have run, with the door’s sentence; it ran once, and nothing runs it again', async () => {
      const id = String(9000 + Math.floor(Math.random() * 900));
      const count = () => labValue(e.id, f(), `SELECT count(*) FROM ${itemsTable()} WHERE id = ${id}`);
      try {
        await fresh();
        await expandPath(page, e.home(f()));
        await openRelationDoc(page, 'items');
        await toConsole(page);
        await runSql('SELECT 1');
        await run.holdNext({ path: '/api/v1/connections/*/consoles/*/run', method: 'POST', sent: '1' });
        const runsOf = () => requestsOf(page, 0).filter((r) => r.method === 'POST' && /\/consoles\/[^/]+\/run$/.test(r.path)).length;
        const before = runsOf();
        await current(page).locator('[data-testid="sql-area"]').fill(`INSERT INTO ${itemsTable()} (id, name) VALUES (${id}, 'held insert')`);
        await current(page).locator('[data-testid="sql-run"]').click();
        const unknown = await visible(current(page).locator('[data-testid="sql-failed"]'), 30_000);
        assert.equal(await unknown.getAttribute('data-guidance'), 'unknown');
        await textMatches(unknown, within(tr['err.tool.door_hold.run.title']));
        await textMatches(unknown, within(tr['err.tool.door_hold.run.next']));
        await textMatches(unknown.getByTestId('door-aside'), within(passedWords('DBM_NOT_ANSWERING')));
        assert.ok(!((await unknown.textContent()) ?? '').includes('yeniden deneyin'), 'never "try again"');
        assert.equal(await page.locator('[data-testid="reach"]').count(), 0, 'no "no answer" notice');
        await shot(page, `panel-${e.id}-held-console-run`);
        await labUntil(e.id, f(), `SELECT count(*) FROM ${itemsTable()} WHERE id = ${id}`, /^1$/);
        // What the page offers: look at the data before running it again.
        await runSql(`SELECT count(*) AS n FROM ${itemsTable()} WHERE id = ${id}`);
        await visible(current(page).locator('[data-testid="result-rows"]'), 30_000);
        await page.waitForTimeout(2_000);
        assert.equal(runsOf(), before + 2, 'the insert once, then the look; nothing ran it again by itself');
        assert.equal(count(), '1', 'one row, not two');
        await current(page).locator('[data-testid="sql-area"]').fill('');
        await page.locator('[data-testid="doc-tab"][data-kind="sql"]').first().getByTestId('doc-close').click();
        await page.locator('[data-testid="doc-tab"][data-kind="sql"]').waitFor({ state: 'detached', timeout: 30_000 });
        await clean('a console run held', [/status of 503/]);
      } finally {
        labValue(e.id, f(), `DELETE FROM ${itemsTable()} WHERE id = ${id}`);
      }
    });

    test('a row added and held after it may have passed it on: until a read of the rows succeeds no plan is made, and the screen keeps saying it is not known; the program holds one row', { timeout: 180_000 }, async () => {
      const id = String(9100 + Math.floor(Math.random() * 800));
      const count = () => labValue(e.id, f(), `SELECT count(*) FROM ${itemsTable()} WHERE id = ${id}`);
      try {
        await fresh();
        await expandPath(page, e.home(f()));
        await openRelationDoc(page, 'items');
        await visible(current(page).getByText('item 001', { exact: true }), 30_000);
        const plans = () => requestsOf(page, 0).filter((r) => r.method === 'POST' && /\/changes\/plan$/.test(r.path)).length;
        const reads = () => requestsOf(page, 0).filter((r) => r.method === 'POST' && /\/read$/.test(r.path)).length;
        const field = (c: string) => current(page).locator(`[data-testid="row-form"] [data-testid="form-field"][data-column="${c}"]`);
        await current(page).locator('[data-testid="row-add"]').click();
        await visible(current(page).locator('[data-testid="row-form"][data-kind="insert"]'));
        await field('id').getByTestId('form-text').fill(id);
        await field('name').getByTestId('form-text').fill('held add');
        await current(page).locator('[data-testid="form-plan"]').click();
        const win = await visible(page.getByTestId('plan-window'));
        await textMatches(win.getByTestId('confirm-yes'), new RegExp(`^${tr['edit.plan.run.insert']}$`), 30_000);
        // The run passed on and held (1); the read of the rows after it held without passing it on (0).
        await run.holdNext({ path: '/api/v1/connections/*/changes/run', method: 'POST', sent: '1' });
        await run.holdNext({ path: '/api/v1/connections/*/read', method: 'POST', sent: '0', code: 'DBM_BUSY' });
        await win.getByTestId('confirm-yes').click();
        const problem = await visible(win.getByTestId('plan-problem'), 30_000);
        assert.equal(await problem.getAttribute('data-code'), 'unanswered_held');
        await labUntil(e.id, f(), `SELECT count(*) FROM ${itemsTable()} WHERE id = ${id}`, /^1$/);
        const readsBefore = reads();
        await textMatches(win.getByTestId('confirm-yes'), new RegExp(`^${tr['edit.fix.reread']}$`));
        await win.getByTestId('confirm-yes').click();
        await win.waitFor({ state: 'detached' });
        const until = Date.now() + 30_000;
        while (reads() === readsBefore && Date.now() < until) await page.waitForTimeout(100);
        assert.equal(reads(), readsBefore + 1, 'the rows were asked for');
        await current(page).locator('[data-testid="edit-status"][data-note="edit.note.rereading"]').waitFor({ state: 'detached', timeout: 30_000 });
        // Held: the screen still says that it is not known, and that the rows were not read since.
        const unsettled = await visible(current(page).locator('[data-testid="edit-unsettled"]'));
        await textMatches(unsettled, within(tr['edit.unsettled']));
        assert.equal(await current(page).locator('[data-testid="edit-status"][data-note="edit.note.reread_failed"]').count(), 0, 'not "your input is kept: review the change"');
        // The same input asked to be planned again: no plan is made, and the screen says why.
        const plansBefore = plans();
        await visible(current(page).locator('[data-testid="row-form"][data-kind="insert"]'));
        await current(page).locator('[data-testid="form-plan"]').click();
        await textMatches(current(page).locator('[data-testid="edit-status"][data-note="edit.note.unsettled_plan"]'), within(tr['edit.note.unsettled_plan']));
        await page.waitForTimeout(1_000);
        assert.equal(plans(), plansBefore, 'no plan was asked');
        assert.equal(await page.getByTestId('plan-window').count(), 0, 'no window');
        assert.equal(count(), '1', 'one row');
        await shot(page, `panel-${e.id}-held-unsettled`);
        // A read that succeeds: planning works again.
        await current(page).locator('[data-testid="edit-unsettled-reread"]').click();
        await current(page).locator('[data-testid="edit-unsettled"]').waitFor({ state: 'detached', timeout: 30_000 });
        await textMatches(current(page).locator('[data-testid="edit-status"]'), within(tr['edit.note.reread']));
        await current(page).locator('[data-testid="form-plan"]').click();
        const again = await visible(page.getByTestId('plan-window'));
        await textMatches(again.getByTestId('confirm-yes'), new RegExp(`^${tr['edit.plan.run.insert']}$`), 30_000);
        assert.equal(plans(), plansBefore + 1, 'planned again once the rows were read');
        await again.getByTestId('confirm-no').click();
        await again.waitFor({ state: 'detached' });
        await current(page).locator('[data-testid="form-close"]').click();
        assert.equal(count(), '1', 'still one row');
        await clean('a row added and held', [/status of 503/]);
      } finally {
        labValue(e.id, f(), `DELETE FROM ${itemsTable()} WHERE id = ${id}`);
      }
    });

    test('a table’s structure run the door held after it may have passed it on is said as not known to have run: the same plan is not offered, no plan is made until the table is read again, and the change was made once', { timeout: 180_000 }, async () => {
      const table = 'held_design';
      const q = e.id === 'postgresql' ? `public.${table}` : `\`${f().name}\`.${table}`;
      const schema = e.id === 'postgresql' ? 'public' : f().name;
      const made = () => labValue(e.id, f(), `SELECT count(*) FROM information_schema.columns WHERE table_schema = '${schema}' AND table_name = '${table}' AND column_name = 'held_c'`);
      labValue(e.id, f(), `CREATE TABLE ${q} (id ${e.id === 'postgresql' ? 'integer' : 'INT'} PRIMARY KEY)`);
      try {
        await fresh();
        await expandPath(page, e.home(f()));
        const rel = page.locator(`[data-testid="tree-relation"][data-name="${table}"]`).first();
        await visible(rel, 30_000);
        await rel.locator('.lb').first().click();
        await rel.getByTestId('tree-act-menu').click();
        await visible(byId('tree-menu'));
        await byId('tree-act-design').click();
        const designer = await visible(current(page).locator('[data-testid="designer"]'), 30_000);
        await designer.locator('[data-testid="design-grid"]').first().waitFor({ state: 'visible' });
        await current(page).locator('[data-testid="design-add"][data-what="column"]').click();
        const added = current(page).locator('[data-testid="design-grid"][data-part="columns"] [data-testid="design-row"]').last();
        await added.locator('[data-testid="design-cell"][data-col="name"]').dblclick();
        const input = current(page).locator('[data-testid="design-input"]');
        await visible(input);
        await input.fill('held_c');
        await input.press('Enter');
        await input.waitFor({ state: 'detached' });
        await current(page).locator('[data-testid="design-detail"] [data-field="type"]').selectOption({ label: e.id === 'postgresql' ? 'integer' : 'int' });
        const runs = () => requestsOf(page, 0).filter((r) => r.method === 'POST' && /\/tables\/run$/.test(r.path)).length;
        const plans = () => requestsOf(page, 0).filter((r) => r.method === 'POST' && /\/tables\/plan$/.test(r.path)).length;
        await current(page).locator('[data-testid="design-review"]').click();
        const win = await visible(byId('table-plan'), 30_000);
        await win.locator('[data-testid="plan-statement"]').first().waitFor();
        await run.holdNext({ path: '/api/v1/connections/*/tables/run', method: 'POST', sent: '1' });
        await win.getByTestId('confirm-yes').click();
        const problem = await visible(win.getByTestId('plan-problem'), 30_000);
        assert.equal(await problem.getAttribute('data-code'), 'unanswered_held');
        assert.equal(await problem.locator('[data-guidance]').first().getAttribute('data-guidance'), 'unknown');
        await textMatches(problem, within(tr['design.problem.unanswered_held.title']));
        await textMatches(problem.getByTestId('door-aside'), within(passedWords('DBM_NOT_ANSWERING')));
        assert.ok(!((await problem.textContent()) ?? '').includes('yeniden deneyin'), 'never "try again"');
        // The same plan is not offered again: the one action closes the window.
        await textMatches(win.getByTestId('confirm-yes'), new RegExp(`^${tr['action.close']}$`));
        assert.equal(runs(), 1);
        await labUntil(e.id, f(), `SELECT count(*) FROM information_schema.columns WHERE table_schema = '${schema}' AND table_name = '${table}' AND column_name = 'held_c'`, /^1$/);
        await shot(page, `panel-${e.id}-held-design`);
        await win.getByTestId('confirm-yes').click();
        await win.waitFor({ state: 'detached' });
        // Until the table is read again, Review SQL makes no plan, and says why.
        const unsettled = await visible(current(page).locator('[data-testid="design-unsettled"]'));
        await textMatches(unsettled, within(tr['design.unsettled']));
        const plansBefore = plans();
        await current(page).locator('[data-testid="design-review"]').click();
        await textMatches(unsettled, within(tr['design.unsettled.asked']));
        await page.waitForTimeout(1_000);
        assert.equal(plans(), plansBefore, 'no plan was asked');
        assert.equal(await byId('table-plan').count(), 0, 'no window');
        // Read again: the table as it is now holds the column, made once.
        await current(page).locator('[data-testid="design-unsettled-reread"]').click();
        await current(page).locator('[data-testid="design-unsettled"]').waitFor({ state: 'detached', timeout: 30_000 });
        await visible(current(page).locator('[data-testid="design-grid"][data-part="columns"] [data-testid="design-row"][data-state="read"]').filter({ hasText: 'held_c' }), 30_000);
        assert.equal(runs(), 1, 'run once');
        assert.equal(made(), '1', 'the column was made once');
        await clean('a structure run held', [/status of 503/]);
      } finally {
        labValue(e.id, f(), `DROP TABLE IF EXISTS ${q}`);
      }
    });

    /** The notice at the top in its second form: an outcome is not known, nothing is sent again by itself. */
    const noticeSecondForm = async (label: string) => {
      const notice = await visible(byId('door-hold'), 30_000);
      await textMatches(notice, within(tr['door.hold.unsure.title']));
      await textMatches(notice, within(tr['door.hold.unsure.next']));
      await textMatches(byId('door-hold-retry'), new RegExp(`^${tr['door.hold.ask_again']}$`));
      const said = (await notice.textContent()) ?? '';
      assert.ok(!said.includes(tr['door.hold.title']) && !said.includes(tr['door.hold.next']), `${label}: the notice's second form: ${said}`);
    };

    test('an SQL tab’s close the door held after it may have passed it on, then a second close held with 0: still not known, never "nothing was closed"; the program asked, the tab goes without a third close; a close held with 0 alone is refused, and a second one closes', { timeout: 240_000 }, async () => {
      await fresh();
      await expandPath(page, e.home(f()));
      await openRelationDoc(page, 'items');
      const docs = page.locator('[data-testid="doc-tab"]');
      /** A new SQL tab with a transaction open in it; its console's path. */
      const newTab = async () => {
        const made = page.waitForResponse((r) => r.request().method() === 'POST' && /\/consoles$/.test(new URL(r.url()).pathname));
        await page.getByTestId('new-sql').click();
        await current(page).locator('[data-testid="sql-area"]').fill(e.id === 'postgresql' ? 'BEGIN' : 'START TRANSACTION');
        await current(page).locator('[data-testid="sql-run"]').click();
        const path = new URL((await made).url()).pathname + '/' + ((await (await made).json()) as { console: string }).console;
        await visible(current(page).locator('[data-testid="tx-open"]'), 30_000);
        return path;
      };
      const closeTab = async () => {
        await page.locator('[data-testid="doc-tab"].on [data-testid="doc-close"]').click();
        await (await visible(page.getByTestId('doc-close-confirm'))).getByTestId('confirm-yes').click();
      };
      const path = await newTab();
      const tabs = await docs.count();
      const deletes = (p: string) => requestsOf(page, 0).filter((r) => r.method === 'DELETE' && r.path === p).length;
      const since = Date.now();
      const reads = () => requestsOf(page, 0).filter((r) => r.method === 'GET' && r.path === path).length;
      const readsBefore = reads();
      await run.holdNext({ path, method: 'DELETE', sent: '1' });
      // The console is really closed by the first close (passed on), and the
      // page reads it when the door passes a request on again and at its own
      // regular reading: those readings are held (0), asked for before the
      // first close, for as long as the test needs the outcome not known, so
      // that the second close goes first whatever the timing.
      const READINGS = 20;
      for (let i = 0; i < READINGS; i++) await run.holdNext({ path, method: 'GET', sent: '0', code: 'DBM_BUSY' });
      await closeTab();
      const note = await visible(current(page).locator('[data-testid="sql-close-held"]'), 30_000);
      /** Said as not known, never "nothing was closed", never refused; the tab stays. */
      const stillNotKnown = async (label: string) => {
        assert.equal(await note.getAttribute('data-guidance'), 'unknown', label);
        await textMatches(note, within(tr['sql.close.held.title']));
        await textMatches(note.getByTestId('door-aside'), within(passedWords('DBM_NOT_ANSWERING')));
        const said = (await note.textContent()) ?? '';
        assert.ok(!said.includes('Hiçbir şey kapatılmadı'), `${label}: never "nothing was closed": ${said}`);
        assert.equal(await current(page).locator('[data-testid="sql-close-refused"]').count(), 0, `${label}: not said as refused`);
        assert.equal(await docs.count(), tabs, `${label}: the tab stays until it is known`);
      };
      await stillNotKnown('the first close');
      await noticeSecondForm('an SQL tab\'s close held with 1');
      assert.equal(await page.locator('[data-testid="reach"]').count(), 0, 'no "no answer" notice');
      await shot(page, `panel-${e.id}-held-close`);
      // A second close, which the door holds without passing it on (0): it settles nothing.
      await run.holdNext({ path, method: 'DELETE', sent: '0', code: 'DBM_BUSY' });
      await closeTab();
      const until = Date.now() + 30_000;
      while (deletes(path) < 2 && Date.now() < until) await page.waitForTimeout(100);
      assert.equal(deletes(path), 2, 'the second close was sent');
      await page.waitForTimeout(1_000);
      await stillNotKnown('after the second close');
      await shot(page, `panel-${e.id}-held-close-again`);
      assert.ok(reads() - readsBefore < READINGS, `the readings held outlasted the test's need (${reads() - readsBefore} asked)`);
      // The readings are no longer held: the program is asked again (when the
      // door passes requests on, or at the regular reading), finds the console
      // gone, and the tab goes.
      await run.holdNext(null);
      await page.waitForFunction((n) => document.querySelectorAll('[data-testid="doc-tab"]').length === n, tabs - 1, { timeout: 90_000 });
      assert.equal(deletes(path), 2, 'no third close');
      assert.ok(
        requestsOf(page, since).some((r) => r.method === 'GET' && r.path === path),
        'the console was read again',
      );
      const key = g.requests.filter((r) => r.page === page && r.key !== null).at(-1)?.key;
      const status = await page.evaluate(
        async ([p, k]) => (await fetch(p!, { headers: { Accept: 'application/json', 'X-CDM-Window': k! } })).status,
        [path, key],
      );
      assert.equal(status, 404, 'gone on the program');

      // A close the door holds without passing it on (0), alone: said as
      // refused, as before; asked again, it closes.
      const path2 = await newTab();
      const tabs2 = await docs.count();
      await run.holdNext({ path: path2, method: 'DELETE', sent: '0', code: 'DBM_BUSY' });
      await closeTab();
      const refused = await visible(current(page).locator('[data-testid="sql-close-refused"]'), 30_000);
      await textMatches(refused, within(tr['sql.close.refused.title']));
      assert.equal(await current(page).locator('[data-testid="sql-close-held"]').count(), 0);
      assert.equal(await docs.count(), tabs2);
      await closeTab();
      await page.waitForFunction((n) => document.querySelectorAll('[data-testid="doc-tab"]').length === n, tabs2 - 1, { timeout: 30_000 });
      assert.equal(deletes(path2), 2, 'closed by the second close');
      await clean('a close held', [/status of 503/, /status of 404/]);
    });

    test('a connection’s close the door held after it may have passed it on, then a second close held with 0: still not known, never "nothing was closed"; the program asked, it goes without a third close; a close held with 0 alone is refused, and a second one closes', { timeout: 240_000 }, async () => {
      const CLOSE = /^\/api\/v1\/connections\/[^/]+\/close$/;
      const closes = () => requestsOf(page, 0).filter((r) => r.method === 'POST' && CLOSE.test(r.path)).length;
      const server = page.locator('[data-testid="server"]');
      /** Said as not known, never "nothing was closed", never refused; the connection stays. */
      const stillNotKnown = async (label: string) => {
        const note = await visible(byId('conn-close-held'), 30_000);
        assert.equal(await note.getAttribute('data-guidance'), 'unknown', label);
        await textMatches(note, within(tr['ws.close.held.title']));
        await textMatches(note.getByTestId('door-aside'), within(passedWords('DBM_NOT_ANSWERING')));
        const said = (await note.textContent()) ?? '';
        assert.ok(!said.includes('Hiçbir şey kapatılmadı'), `${label}: never "nothing was closed": ${said}`);
        assert.equal(await byId('conn-close-refused').count(), 0, `${label}: not said as refused`);
        assert.ok((await server.count()) > 0, `${label}: the connection stays until it is known`);
      };
      await fresh();
      await visible(server.first(), 40_000);
      const KINDS = /^\/api\/v1\/connections\/[^/]+\/kinds$/;
      const kinds = () => requestsOf(page, 0).filter((r) => r.method === 'POST' && KINDS.test(r.path)).length;
      const kindsBefore = kinds();
      await run.holdNext({ path: '/api/v1/connections/*/close', method: 'POST', sent: '1' });
      // The page asks the program whether the connection is still open as
      // soon as the door passes a request on again, and the close did go
      // through: those questions are held (0) for as long as the test needs the
      // outcome not known, so that the second close goes first.
      const QUESTIONS = 20;
      for (let i = 0; i < QUESTIONS; i++) await run.holdNext({ path: '/api/v1/connections/*/kinds', method: 'POST', sent: '0', code: 'DBM_BUSY' });
      await byId('ws-close').click();
      await stillNotKnown('the first close');
      await noticeSecondForm('a connection\'s close held with 1');
      await shot(page, `panel-${e.id}-held-conn-close`);
      // A second close, held without passing it on (0): it settles nothing.
      await run.holdNext({ path: '/api/v1/connections/*/close', method: 'POST', sent: '0', code: 'DBM_BUSY' });
      await byId('ws-close').click();
      const until = Date.now() + 30_000;
      while (closes() < 2 && Date.now() < until) await page.waitForTimeout(100);
      assert.equal(closes(), 2, 'the second close was sent');
      await page.waitForTimeout(1_000);
      await stillNotKnown('after the second close');
      assert.ok(kinds() - kindsBefore < QUESTIONS, `the questions held outlasted the test's need (${kinds() - kindsBefore} asked)`);
      // The questions are no longer held: asked again (when the door passes a
      // request on, or at the regular check), not open, it goes without a third close.
      await run.holdNext(null);
      await server.first().waitFor({ state: 'detached', timeout: 60_000 });
      assert.equal(closes(), 2, 'no third close');
      assert.equal(await byId('conn-close-held').count(), 0, 'settled');

      // A close held without passing it on (0), alone: refused, as before; asked again, it closes.
      await fresh();
      await visible(server.first(), 40_000);
      const before = closes();
      await run.holdNext({ path: '/api/v1/connections/*/close', method: 'POST', sent: '0', code: 'DBM_BUSY' });
      await byId('ws-close').click();
      const refused = await visible(byId('conn-close-refused'), 30_000);
      await textMatches(refused, within(tr['ws.close.refused.title']));
      assert.ok((await server.count()) > 0, 'the connection stays');
      await byId('ws-close').click();
      await server.first().waitFor({ state: 'detached', timeout: 30_000 });
      assert.equal(closes(), before + 2, 'closed by the second close');
      await clean('a connection close held', [/status of 503/]);
    });

    test('a connection’s close under way and one that did not close keep its open table document as the person left it, and nothing of it is read again: no read that signs in is sent, so a close that went through is found so', { timeout: 240_000 }, async () => {
      const CLOSE = /^\/api\/v1\/connections\/[^/]+\/close$/;
      const READ = /^\/api\/v1\/connections\/[^/]+\/(describe|outline|facts|section|read|count|list|kinds)$/;
      const closes = () => requestsOf(page, 0).filter((r) => r.method === 'POST' && CLOSE.test(r.path)).length;
      const server = page.locator('[data-testid="server"]');
      /** Every reading request the page sends from now on, with whether its body says open_only. */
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
      /** The items table open in a tab, sorted by id descending (something the person did in it); what it shows. */
      const sortedTable = async () => {
        await fresh();
        await expandPath(page, e.home(f()));
        await openRelationDoc(page, 'items');
        await visible(current(page).getByText('item 001', { exact: true }), 30_000);
        const sortId = current(page).locator('[data-testid="sort"][data-column="id"]');
        await sortId.click();
        await visible(current(page).locator('[data-testid="sort-on"]'), 30_000);
        await sortId.click();
        await page.waitForTimeout(1_000);
        const sortSaid = ((await current(page).locator('[data-testid="sort-on"]').textContent()) ?? '').trim();
        const first = ((await current(page).locator('[data-testid="grid"] [data-pos="0,0"]').textContent()) ?? '').trim();
        assert.notEqual(first, '1', 'sorted by id, the highest first');
        return { sortSaid, first };
      };
      page.on('request', listen);
      try {
        // Held with 1: the close went through. Nothing of the document signs in
        // again; the question finds the connection not open, and it goes with
        // its tabs, without a second close.
        await sortedTable();
        const tabsBefore = await page.locator('[data-testid="doc-tab"][data-kind="object"]').count();
        assert.ok(tabsBefore > 0);
        readings.length = 0;
        const before = closes();
        await run.holdNext({ path: '/api/v1/connections/*/close', method: 'POST', sent: '1' });
        await byId('ws-close').click();
        await server.first().waitFor({ state: 'detached', timeout: 60_000 });
        assert.equal(closes(), before + 1, 'no second close');
        assert.equal(await page.locator('[data-testid="doc-tab"][data-kind="object"]').count(), 0, 'its table document went with it');
        assert.equal(await byId('conn-close-still-open').count(), 0, 'never said open');
        const signing = readings.filter((r) => !r.openOnly);
        assert.deepEqual(signing, [], 'no read that may sign in was sent after the close');
        assert.ok(readings.some((r) => r.path.endsWith('/kinds')), 'the question was asked (open_only)');

        // Held with 0: refused. The document is back as the person left it,
        // and nothing of it was read.
        const left = await sortedTable();
        readings.length = 0;
        await run.holdNext({ path: '/api/v1/connections/*/close', method: 'POST', sent: '0', code: 'DBM_BUSY' });
        await byId('ws-close').click();
        await visible(byId('conn-close-refused'), 30_000);
        await visible(current(page).locator('[data-testid="sort-on"]'), 30_000);
        assert.equal(((await current(page).locator('[data-testid="sort-on"]').textContent()) ?? '').trim(), left.sortSaid, 'the same sort');
        assert.equal(((await current(page).locator('[data-testid="grid"] [data-pos="0,0"]').textContent()) ?? '').trim(), left.first, 'the same rows');
        await page.waitForTimeout(1_500);
        assert.deepEqual(readings.filter((r) => !r.openOnly), [], 'nothing of it was read again');
        assert.equal(readings.filter((r) => r.path.endsWith('/read')).length, 0, 'its rows were not read');
        await shot(page, `panel-${e.id}-close-refused-kept`);
        await clean('a connection close kept its document', [/status of 503/]);
      } finally {
        page.off('request', listen);
      }
    });

    test('an open the door held after it passed it on: not known whether it opened, Open again and never Try again; opened again, it opens', { timeout: 120_000 }, async () => {
      const OPEN = /^\/api\/v1\/connections\/[^/]+\/open$/;
      const opens = () => requestsOf(page, 0).filter((r) => r.method === 'POST' && OPEN.test(r.path)).length;
      await fresh();
      await page.getByTestId('ws-close').first().click();
      await page.locator('[data-testid="tree-container"]').first().waitFor({ state: 'detached', timeout: 20_000 });
      const before = opens();
      await run.holdNext({ path: '/api/v1/connections/*/open', method: 'POST', sent: '1' });
      const conn = page.getByTestId('tree-conn').first();
      if ((await conn.getAttribute('aria-expanded')) === 'true') await conn.getByTestId('tree-twisty').click();
      await conn.getByTestId('tree-twisty').click();
      const failed = await visible(byId('ws-open-failed'), 40_000);
      assert.equal(await failed.getAttribute('data-guidance'), 'unknown');
      await textMatches(failed, within(tr['err.tool.door_hold.open.title']));
      await textMatches(failed, within(tr['err.tool.door_hold.open.next']));
      await textMatches(failed.getByTestId('door-aside'), within(passedWords('DBM_NOT_ANSWERING')));
      assert.equal(await byId('ws-try-again').count(), 0, 'never "try again"');
      await textMatches(byId('ws-open-again'), new RegExp(`^${tr['ws.open_again']}$`));
      assert.equal(opens(), before + 1);
      await shot(page, `panel-${e.id}-held-open`);
      await byId('ws-open-again').click();
      await visible(page.locator(`[data-testid="tree-container"][data-name=${JSON.stringify(f().name)}]`), 40_000);
      assert.equal(opens(), before + 2, 'opened by the second open');
      assert.equal(await byId('ws-open-failed').count(), 0);
      await clean('an open held', [/status of 503/]);
    });

    test('after a connection’s close the door held after it passed it on, a read asked from the tree is not sent before the close is settled: said in place, nothing signs in; settled, the connection goes', { timeout: 180_000 }, async () => {
      const CLOSE = /^\/api\/v1\/connections\/[^/]+\/close$/;
      const READ = /^\/api\/v1\/connections\/[^/]+\/(describe|outline|facts|section|read|count|list|kinds)$/;
      const closes = () => requestsOf(page, 0).filter((r) => r.method === 'POST' && CLOSE.test(r.path)).length;
      const server = page.locator('[data-testid="server"]');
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
      await fresh();
      await visible(server.first(), 40_000);
      const db = page.locator(`[data-testid="tree-container"][data-name=${JSON.stringify(f().name)}]`).first();
      await visible(db, 30_000);
      if ((await db.getAttribute('aria-expanded')) === 'true') await db.getByTestId('tree-twisty').click();
      page.on('request', listen);
      try {
        const before = closes();
        await run.holdNext({ path: '/api/v1/connections/*/close', method: 'POST', sent: '1' });
        // The questions about the close are held (0) while the test needs its outcome not known.
        const QUESTIONS = 20;
        for (let i = 0; i < QUESTIONS; i++) await run.holdNext({ path: '/api/v1/connections/*/kinds', method: 'POST', sent: '0', code: 'DBM_BUSY' });
        await byId('ws-close').click();
        await visible(byId('conn-close-held'), 30_000);
        readings.length = 0;
        // A read asked from the tree: the database's list.
        await db.getByTestId('tree-twisty').click();
        const failed = await visible(page.getByTestId('tree-failed'), 30_000);
        await textMatches(failed, within(tr['err.tool.close_unknown.title']));
        await page.waitForTimeout(1_500);
        assert.deepEqual(readings.filter((r) => !r.openOnly), [], 'nothing that may sign in was sent');
        // That the read asks about the close before it fails is not claimed
        // here: from the outside, its question cannot be told from the same
        // question the regular check asks, nor from one a not_open answer to the
        // tree's own refresh asks. src/lib/openConn.test.ts proves it.
        assert.ok((await server.count()) > 0, 'nothing decided: the connection stays');
        await shot(page, `panel-${e.id}-held-close-read`);
        // The questions go through: the close went through, and the connection goes without a second close.
        await run.holdNext(null);
        await server.first().waitFor({ state: 'detached', timeout: 60_000 });
        assert.equal(closes(), before + 1, 'no second close');
        assert.deepEqual(readings.filter((r) => !r.openOnly), [], 'nothing signed in again');
        await clean('a read after a close held', [/status of 503/]);
      } finally {
        page.off('request', listen);
      }
    });

    test('the tree’s action window of a connection whose close the door held after it passed it on goes with the connection when the question finds it not open: no failure, no try again, nothing signs in', { timeout: 180_000 }, async () => {
      const table = 'held_tree';
      const q = e.id === 'postgresql' ? `public.${table}` : `\`${f().name}\`.${table}`;
      const SIGNS = /^\/api\/v1\/connections\/[^/]+\/(tables\/(describe|plan|run)|list|describe|kinds)$/;
      const server = page.locator('[data-testid="server"]');
      const sent: Array<{ path: string; openOnly: boolean }> = [];
      const listen = (r: import('playwright-core').Request) => {
        const path = new URL(r.url()).pathname;
        if (r.method() !== 'POST' || !SIGNS.test(path)) return;
        let openOnly = false;
        try {
          openOnly = (JSON.parse(r.postData() ?? 'null') as { open_only?: unknown } | null)?.open_only === true;
        } catch {
          // Not JSON: not open_only.
        }
        sent.push({ path, openOnly });
      };
      labValue(e.id, f(), `CREATE TABLE ${q} (id ${e.id === 'postgresql' ? 'integer' : 'INT'} PRIMARY KEY)`);
      labValue(e.id, f(), `INSERT INTO ${q} (id) VALUES (1)`);
      try {
        await fresh();
        await visible(server.first(), 40_000);
        await expandPath(page, e.home(f()));
        const rel = page.locator(`[data-testid="tree-relation"][data-name="${table}"]`).first();
        await visible(rel, 30_000);
        page.on('request', listen);
        await run.holdNext({ path: '/api/v1/connections/*/close', method: 'POST', sent: '1' });
        // The questions about the close are held (0) while the test needs its outcome not known.
        for (let i = 0; i < 20; i++) await run.holdNext({ path: '/api/v1/connections/*/kinds', method: 'POST', sent: '0', code: 'DBM_BUSY' });
        await byId('ws-close').click();
        await visible(byId('conn-close-held'), 30_000);
        sent.length = 0;
        // The window opened from the tree: its first read is not sent, and says why in place.
        await rel.locator('.lb').first().click();
        await rel.getByTestId('tree-act-menu').click();
        await visible(byId('tree-menu'));
        await byId('tree-act-truncate').click();
        const win = await visible(byId('table-plan'), 30_000);
        await textMatches(await visible(win.getByTestId('act-read-failed'), 30_000), within(tr['err.tool.close_unknown.title']));
        assert.deepEqual(sent.filter((r) => !r.openOnly), [], 'nothing that may sign in was sent');
        await shot(page, `panel-${e.id}-held-close-tree-window`);
        // From now on, a failure said in the window is recorded.
        await page.evaluate(() => {
          const w = window as unknown as { saidFailed: string[] };
          w.saidFailed = [];
          new MutationObserver((changes) => {
            for (const c of changes)
              for (const n of c.addedNodes) {
                if (!(n instanceof HTMLElement)) continue;
                const hit = n.matches('[data-testid="act-read-failed"]') ? n : n.querySelector('[data-testid="act-read-failed"]');
                if (hit) w.saidFailed.push(hit.textContent ?? '');
              }
          }).observe(document.body, { childList: true, subtree: true });
        });
        // The questions go through: the close went through. The window goes with the connection.
        await run.holdNext(null);
        await server.first().waitFor({ state: 'detached', timeout: 60_000 });
        await win.waitFor({ state: 'detached', timeout: 10_000 });
        await page.waitForTimeout(1_500);
        assert.deepEqual(await page.evaluate(() => (window as unknown as { saidFailed: string[] }).saidFailed), [], 'no failure was said in the window');
        assert.equal(await byId('table-plan').count(), 0, 'no window is left to try again from');
        assert.deepEqual(sent.filter((r) => !r.openOnly), [], 'nothing signed in');
        assert.equal(labValue(e.id, f(), `SELECT count(*) FROM ${q}`), '1', 'nothing ran');
        await clean('a tree window after a close held', [/status of 503/]);
      } finally {
        page.off('request', listen);
        labValue(e.id, f(), `DROP TABLE IF EXISTS ${q}`);
      }
    });

    test('an answer of the door that is not passing ends the window: the page leaves for the door’s page', async () => {
      for (const [code, status] of [
        ['DBM_ENDED_REFUSED', undefined],
        ['DBM_DID_NOT_START', 409],
      ] as const) {
        await fresh();
        const w = await run.last();
        await expandPath(page, e.home(f()));
        await openRelationDoc(page, 'items');
        await run.hold(code, status);
        try {
          await page.locator(`[data-testid="tree-relation"][data-name="items_view"]`).first().dblclick();
          await atDoorsEnd(page, code);
        } finally {
          await run.hold(null);
        }
        const now = await windowOf(w.n);
        assert.deepEqual({ ended: now.ended, by: now.by, program_end: now.program_end }, { ended: code, by: 'door', program_end: 1 }, code);
      }
      await clean('over');
    });

    /** What the browser says of a request to a closed port, and nothing else. */
    const CLOSED = [/ERR_CONNECTION_REFUSED|ERR_CONNECTION_RESET|ERR_CONNECTION_CLOSED|ERR_EMPTY_RESPONSE|ERR_FAILED|Failed to load resource/];

    test('the door’s port closed: one notice in the panel way’s words, reads wait, nothing else is sent, nothing restarts a clock; opened again, the notice goes by itself and what waited is read', { timeout: 240_000 }, async () => {
      await fresh();
      const w = await run.last();
      await expandPath(page, e.home(f()));
      await openRelationDoc(page, 'items');
      await visible(current(page).getByText('item 001', { exact: true }), 30_000);
      await clean('ready');

      await run.closePort();
      portClosed = true;
      await current(page).locator('[data-testid="grid-refresh"]').click();
      const n = await visible(byId('reach'), 20_000);
      assert.equal(await n.getAttribute('data-guidance'), 'waiting');
      await textMatches(n, /Bu sayfa yanıt alamıyor\./);
      await textMatches(n, /araç durdurulmuş ya da aradaki panel veya ağ çalışmıyor olabilir/);
      await textMatches(n, /panele dönüp veritabanını yeniden açın/);
      assert.equal(((await n.textContent()) ?? '').includes('hâlâ çalıştığına'), false, 'no fix of the stand-alone way');
      assert.equal(await page.locator('[data-testid="reach"]').count(), 1, 'one notice for the page');
      assert.equal(await current(page).locator('[data-testid="grid-failed"]').count(), 0, 'the read waits; nothing failed in place');
      await shot(page, `panel-${e.id}-port-closed`);

      // A statement is not sent, and says so.
      await toConsole(page);
      await current(page).locator('[data-testid="sql-area"]').fill('SELECT 1');
      await current(page).locator('[data-testid="sql-run"]').click();
      const notSent = await visible(current(page).locator('[data-testid="sql-failed"]'));
      assert.equal(await notSent.getAttribute('data-guidance'), 'blocked');
      await textMatches(notSent, /Gönderilmedi: bu sayfa şu anda yanıt alamıyor\. Hiçbir şey yapılmadı\./);
      await page.locator('[data-testid="doc-tab"][data-kind="object"]').first().getByRole('tab').click();

      // Left alone: the page asks the door's state ("never use") after growing
      // pauses, and calls nothing that restarts a clock.
      const since = Date.now();
      await page.waitForTimeout(20_000);
      const seen = requestsOf(page, since);
      assert.deepEqual(seen.filter((r) => r.path === '/.celikpanel/activity' || r.path === '/api/v1/presence').map((r) => r.path), [], 'nothing restarts a clock');
      const asked = seen.filter((r) => r.method === 'GET' && r.path === '/.celikpanel/state').length;
      assert.ok(asked >= 1 && asked <= 5, `the door's state was asked ${asked} times in 20 s`);
      assert.deepEqual(
        seen.filter((r) => !(r.method === 'GET' && r.path === '/.celikpanel/state')).map((r) => `${r.method} ${r.path}`),
        [],
        'the lists that refresh by themselves wait unsent',
      );
      assert.equal(new URL(page.url()).pathname, '/', 'the page stays');
      assert.equal(await byId('reach').count(), 1, 'still said');

      // Opened again: the notice goes by itself, and the rows that waited are read.
      await run.openPort();
      portClosed = false;
      await byId('reach').waitFor({ state: 'detached', timeout: 60_000 });
      await visible(current(page).getByText('item 001', { exact: true }), 30_000);
      assert.equal(await current(page).locator('[data-testid="grid-failed"]').count(), 0);
      assert.equal((await windowOf(w.n)).ended, '', 'the window lives');
      await clean('the door’s port closed and opened again', CLOSED);
    });

    test('the door’s port closed while the door ends the window: opened again, the page finds the window over by itself and leaves for the door’s page', { timeout: 180_000 }, async () => {
      await fresh();
      const w = await run.last();
      await run.closePort();
      portClosed = true;
      await byId('tree-refresh').first().click();
      await visible(byId('reach'), 20_000);
      await run.end(w.n);
      await run.openPort();
      portClosed = false;
      await atDoorsEnd(page, 'DBM_ENDED_REFUSED', 90_000);
      await clean('the door’s port closed while the window ended', [...CLOSED, /status of 4\d\d/]);
    });

    test('a statement larger than 1 MiB is not sent: the problem and its fix in place, and the window lives', async () => {
      await fresh();
      const w = await run.last();
      await expandPath(page, e.home(f()));
      await openRelationDoc(page, 'items');
      await toConsole(page);
      const before = await run.counts();
      const since = Date.now();
      // 600 000 letters, 1.2 MB in UTF-8: the bound is the encoded body's bytes, not its characters.
      await current(page).locator('[data-testid="sql-area"]').fill(`SELECT '${'ş'.repeat(600_000)}'`);
      await byId('sql-run').click();
      // The console measures its own request first (lib/consoleSession.ts,
      // runRequestBytes) and says it with the size; the client's bound behind
      // it (lib/api.ts) is held by the unit tests.
      const said = await visible(current(page).locator('[data-testid="sql-too-large"]'), 30_000);
      await textMatches(said, /^Bu SQL bir kerede gönderilemeyecek kadar büyük: 1,1 MB\. Program bir çalıştırmada en fazla 1 MiB kabul eder\..*Hiçbir şey gönderilmedi\.$/s);
      assert.deepEqual(requestsOf(page, since).filter((r) => r.size > 1 << 20).map((r) => r.path), [], 'nothing that large was sent');
      const now = await run.counts();
      assert.equal(now.too_large, before.too_large, 'the door saw no body over its bound');
      assert.equal((await windowOf(w.n)).ended, '', 'the window lives');
      await shot(page, `panel-${e.id}-too-large`);
      await runSql('SELECT 1');
      await visible(current(page).locator('[data-testid="result-rows"]'), 30_000);
      await clean('too large');
    });

    test('a database that refuses the sign-in inside an open window: said in the panel way’s words', async () => {
      await fresh();
      await expandPath(page, e.home(f()));
      setFixturePassword(e.id, f(), randomBytes(18).toString('hex'));
      passwordChanged = true;
      cutFixtureSessions(e.id, f());
      await page.locator(`[data-testid="tree-relation"][data-name="items_view"]`).first().dblclick();
      const said = await visible(page.getByText('Veritabanı girişi kabul etmedi.'), 40_000);
      await textMatches(said.locator('xpath=..'), /Veritabanını panelden yeniden açın\./);
      await shot(page, `panel-${e.id}-db-refused`);
      setFixturePassword(e.id, f(), f().password);
      passwordChanged = false;
      await clean('database refused');
    });

    test('the door’s touch restarts the program’s own idle clock: the page’s requests do not, the person’s input does', { timeout: 240_000 }, async () => {
      await fresh();
      const w = await run.last();
      const first = await programIdle();
      assert.ok(first > 1770 && first <= 1800, `the registered 1800 seconds at the start (${first})`);
      await expandPath(page, e.home(f()));
      await openRelationDoc(page, 'items');
      // More than the page's minute between two activity calls passes with
      // the page's own requests and no input: the program's clock runs on.
      // The page's minute is this computer's, the program's clock the lab
      // machine's, and the lab's steady clock can run several per cent slower
      // (measured 59.98 s there for 65.29 s here). So both must pass: this
      // computer's 65 seconds, then the program's own clock is read until it
      // has run a minute, bounded generously. A clock that a page's request
      // restarted would never get there.
      await page.waitForTimeout(65_000);
      let quiet = await programIdle();
      const bound = Date.now() + 120_000;
      while (quiet > first - 60 && Date.now() < bound) {
        await page.waitForTimeout(2_000);
        quiet = await programIdle();
      }
      assert.ok(quiet <= first - 60, `the program's idle clock ran while nobody used the window (${first} -> ${quiet})`);
      let now = (await run.windows()).find((x) => x.n === w.n);
      assert.equal(now?.activity, 0, 'no activity without the person');
      assert.equal(now?.touches, 0, 'no touch without activity');
      // The person moves the pointer: the page tells the door, the door
      // touches the program, and the program's own clock starts again.
      await page.mouse.move(250, 260);
      await page.mouse.move(270, 290);
      const deadline = Date.now() + 15_000;
      while (((now = (await run.windows()).find((x) => x.n === w.n))?.activity ?? 0) < 1 && Date.now() < deadline) await page.waitForTimeout(200);
      const touched = await programIdle();
      assert.ok(touched >= 1790 && touched - quiet >= 55, `the program's idle clock started again (${quiet} -> ${touched})`);
      now = (await run.windows()).find((x) => x.n === w.n);
      assert.equal(now?.activity, 1, 'one activity call');
      assert.equal(now?.touches, 1, 'one touch, answered');
      assert.equal(now?.touched, 1, 'a live sign-in held the binding');
      assert.equal(now?.touch_idle, 1800, 'the program restarted its whole idle limit');
      assert.ok((now?.touch_life ?? 0) > 43_000 && (now?.touch_life ?? 0) <= 43_200, `its life is not moved (${now?.touch_life})`);
      assert.equal((await run.counts()).touch_failed, 0);
      assert.deepEqual(g.presence, [], 'no call to the presence route');
      await clean('touch');
    });

    test('an object in a database the panel did not name: the program refuses it, said in the panel way’s words', async () => {
      await fresh();
      await expandPath(page, e.home(f()));
      const outside = e.id === 'postgresql' ? 'postgres' : 'mysql';
      assert.equal(await page.locator(`[data-testid="tree-container"][data-name=${JSON.stringify(outside)}]`).count(), 0, 'the tree lists only the databases the panel named');
      // The page is made to ask for items_view in that database instead of
      // its own, in every request that names it; what the program answers
      // comes back through the door.
      let moved = 0;
      const move = (v: unknown): boolean => {
        if (!v || typeof v !== 'object') return false;
        let any = false;
        for (const [k, x] of Object.entries(v as Record<string, unknown>)) {
          if (k === 'path' && Array.isArray(x) && x[0] === f().name) {
            x[0] = outside;
            any = true;
          } else if (move(x)) any = true;
        }
        return any;
      };
      await page.route('**/api/v1/connections/**', async (route) => {
        const r = route.request();
        const body = r.method() === 'POST' ? r.postData() : null;
        if (body !== null && body.includes('items_view')) {
          const j: unknown = JSON.parse(body);
          if (move(j)) {
            moved++;
            return route.continue({ postData: JSON.stringify(j) });
          }
        }
        return route.continue();
      });
      const answered = page.waitForResponse((res) => res.status() === 403 && new URL(res.url()).pathname.startsWith('/api/v1/'), { timeout: 30_000 });
      try {
        await page.locator('[data-testid="tree-relation"][data-name="items_view"]').first().dblclick();
        const res = await answered;
        assert.equal(res.headers()[MARK], undefined, 'the program’s answer, not the door’s');
        assert.equal(((await res.json()) as { error: { code: string } }).error.code, 'database_not_listed');
        await visible(current(page).getByText('Bu veritabanı, panelin bu pencereyi açtığı veritabanlarından biri değil.'), 20_000);
        await visible(current(page).getByText('Onu panelin veritabanlarından açın: panel her veritabanı için bir pencere açar.'));
        await shot(page, `panel-${e.id}-not-listed`);
      } finally {
        await page.unroute('**/api/v1/connections/**');
      }
      assert.ok(moved >= 1);
      assert.equal(await current(page).getByText('item 001', { exact: true }).count(), 0, 'no row of it is shown');
      assert.equal(new URL(page.url()).pathname, '/', 'the page stays');
      assert.equal((await run.last()).ended, '');
      await clean('not listed');
    });

    test('a window that may hold one connection: the console says so, and what waits for it is told what holds it; with two, no note', async () => {
      await fresh();
      await expandPath(page, e.home(f()));
      await openRelationDoc(page, 'items');
      await toConsole(page);
      const note = await visible(byId('sql-one-connection'));
      await textMatches(note, /^Bu konsol açık olduğu sürece bu pencerenin veritabanına tek bağlantısını tutar\. İşiniz bitince kapatın ki ağaç ve diğer sekmeler yeniden okuyabilsin\.$/);
      await shot(page, `panel-${e.id}-one-connection`);
      // A statement run in the console: it holds the window's only connection.
      await runSql('SELECT 1');
      await visible(current(page).locator('[data-testid="result-rows"]'), 30_000);
      await page.locator('[data-testid="tree-relation"][data-name="items_view"]').first().dblclick();
      await visible(current(page).getByText('Bu pencerenin veritabanına açabileceği bağlantıların hepsi kullanımda.'), 40_000);
      await visible(current(page).getByText('Açık bir SQL konsolu bağlantıyı tutuyor. Kullanmadığınız SQL konsolunu kapatın, sonra yeniden deneyin.'));
      await shot(page, `panel-${e.id}-busy-console`);
      // A transaction open in the console: the fix names it.
      await toConsole(page);
      await runSql(e.id === 'postgresql' ? 'BEGIN' : 'START TRANSACTION');
      await visible(byId('tx-open'));
      await page.locator('[data-testid="tree-relation"][data-name="Mixed Case  Table"]').first().dblclick();
      await visible(current(page).getByText('Bir SQL konsolunda açık bir işlem (transaction) var. Onu orada COMMIT ya da ROLLBACK ile bitirin veya o konsolu kapatın, sonra yeniden deneyin.'), 40_000);
      await toConsole(page);
      await runSql('ROLLBACK');
      await current(page).locator('[data-testid="tx-open"]').waitFor({ state: 'detached' });
      await page.locator('[data-testid="doc-tab"][data-kind="sql"]').first().getByTestId('doc-close').click();
      // The console closed, the tree reads again.
      await page.locator('[data-testid="doc-tab"]').filter({ hasText: 'items_view' }).first().getByTestId('doc-close').click();
      await openRelationDoc(page, 'items_view');
      await clean('one connection');

      // A window that may hold two: no note, and the tree reads while the console holds one.
      await run.prepare({ connections: 2 });
      await fresh();
      await expandPath(page, e.home(f()));
      await openRelationDoc(page, 'items');
      await toConsole(page);
      await runSql('SELECT 1');
      await visible(current(page).locator('[data-testid="result-rows"]'), 30_000);
      assert.equal(await byId('sql-one-connection').count(), 0, 'no note with two connections');
      await openRelationDoc(page, 'items_view');
      await clean('two connections');
    });

    test('a statement of this page’s console holds the one connection: said once, calmly, with the way to its console; what waited is read when it ends and the console is closed', async () => {
      await fresh();
      await expandPath(page, e.home(f()));
      await openRelationDoc(page, 'items');
      await toConsole(page);
      // MariaDB stops a statement only from a second connection, which a
      // window of one connection does not have (the driver's budget.go): there
      // the statement is let end by itself, within the test's time.
      await current(page).locator('[data-testid="sql-area"]').fill(e.id === 'mariadb' ? 'SELECT SLEEP(30)' : e.sleep);
      await current(page).locator('[data-testid="sql-run"]').click();
      await visible(current(page).locator('[data-testid="sql-stop"]'), 30_000);
      const busyTitle = 'Bu pencerenin veritabanına açabileceği bağlantıların hepsi kullanımda.';
      // A table opened while the statement runs: its reads wait for the one
      // connection and are refused after the program's wait.
      await page.locator('[data-testid="tree-relation"][data-name="items_view"]').first().dblclick();
      const notice = await visible(byId('statement-held'), 40_000);
      await textMatches(notice, within('Bu bağlantı, SQL 1 içinde çalışan komutla meşgul.'));
      await textMatches(notice, within('Bu arada okunamayanlar bekler; komut bitince ya da SQL 1 kapatılınca kendiliğinden yeniden istenir. Açık bir SQL konsolu, kapatılana kadar bağlantısını tutar.'));
      assert.equal(await notice.getAttribute('data-guidance'), 'waiting', 'a waiting notice, not a failure');
      await shot(page, `panel-${e.id}-statement-held`);
      // Another table opened now: its reads wait on the page and are not sent.
      const reads = () => requestsOf(page, 0).filter((r) => /\/connections\/[^/]+\/(list|describe|kinds|outline|facts|section|read|count)$/.test(r.path)).length;
      const sentBefore = reads();
      await page.locator('[data-testid="tree-relation"][data-name="Mixed Case  Table"]').first().dblclick();
      await page.waitForTimeout(3_000);
      assert.equal(reads(), sentBefore, 'nothing more is sent while the statement runs');
      // Said once, and nowhere as an error.
      assert.equal(await byId('statement-held').count(), 1, 'said once');
      assert.equal(await page.getByText(busyTitle).count(), 0, 'no refusal is said where a read was asked');
      assert.equal(await page.locator('[data-testid$="-failed"]:not([hidden] *)').count(), 0, 'no place says it failed');
      // The way to the console, where the statement is stopped.
      await byId('statement-held-show').click();
      await visible(current(page).locator('[data-testid="sql-stop"]'));
      const consoleTab = page.locator('[data-testid="doc-tab"][data-kind="sql"]').first();
      if (e.id === 'postgresql') {
        // Stopped there; the console holds the window's one connection while
        // it is open: closed, what waited is read (the program waits up to 10
        // seconds for the connection).
        await current(page).locator('[data-testid="sql-stop"]').click();
        await page.locator('[data-testid="sql-running"]').waitFor({ state: 'detached', timeout: 30_000 });
        await consoleTab.getByTestId('doc-close').click();
      } else {
        // The statement ends by itself; then the console is closed.
        await page.locator('[data-testid="sql-running"]').waitFor({ state: 'detached', timeout: 60_000 });
        await consoleTab.getByTestId('doc-close').click();
      }
      await byId('statement-held').waitFor({ state: 'detached', timeout: 10_000 });
      for (const name of ['items_view', 'Mixed Case']) {
        await page.locator('[data-testid="doc-tab"]').filter({ hasText: name }).first().getByRole('tab').click();
        await current(page).locator('[data-testid="grid"] tbody tr').first().waitFor({ state: 'visible', timeout: 30_000 });
        assert.equal(await current(page).locator('[data-testid$="-failed"]').count(), 0, `${name}: read, with no error`);
      }
      assert.equal(await page.getByText(busyTitle).count(), 0);
      await clean('statement held');
    });

    test('the database server refuses a further connection at the user’s own limit: said as such', async () => {
      await run.prepare({ connections: 2 });
      await fresh();
      await expandPath(page, e.home(f()));
      await openRelationDoc(page, 'items');
      await toConsole(page);
      // The window may hold two connections; from now on the server allows
      // the user one. Its sessions are cut, so that the program connects
      // again: the first connection is let in, the second, for the console or
      // for the tree, is refused.
      setFixtureConnectionLimit(e.id, f(), 1);
      limited = true;
      cutFixtureSessions(e.id, f());
      const title = 'Veritabanı sunucusu yeni bir bağlantıyı reddetti: bağlantı sayısı sınırına ulaşıldı.';
      await runSql('SELECT 1');
      await current(page).getByText(title).or(current(page).locator('[data-testid="result-rows"]')).first().waitFor({ state: 'visible', timeout: 40_000 });
      if ((await current(page).getByText(title).count()) === 0) await page.locator('[data-testid="tree-relation"][data-name="items_view"]').first().dblclick();
      await visible(current(page).getByText(title), 40_000);
      await visible(current(page).getByText(/^Biraz bekleyip yeniden deneyin\. Sık oluyorsa veritabanı kullanıcısı, veritabanı ya da sunucu çok az bağlantıya izin veriyordur/));
      await shot(page, `panel-${e.id}-connection-limit`);
      setFixtureConnectionLimit(e.id, f(), null);
      limited = false;
      assert.equal((await run.last()).ended, '');
      await clean('connection limit', [/status of 503/]);
    });

    test('a database user that came to hold more rights: opened again, the sign-in is refused with those rights, in the panel way’s words', async () => {
      await fresh();
      await expandPath(page, e.home(f()));
      await page.getByTestId('ws-close').first().click();
      await page.locator('[data-testid="tree-container"]').first().waitFor({ state: 'detached', timeout: 20_000 });
      setFixtureReach(e.id, f(), true);
      reached = true;
      const conn = page.getByTestId('tree-conn').first();
      if ((await conn.getAttribute('aria-expanded')) === 'true') await conn.getByTestId('tree-twisty').click();
      await conn.getByTestId('tree-twisty').click();
      await visible(page.getByText('Veritabanı kullanıcısının yetkileri, araç panelden açıldığında kabul ettiğinden fazla.'), 40_000);
      await visible(page.getByText('Veritabanını panelden, yalnızca gereken yetkileri olan bir veritabanı kullanıcısıyla açın.'));
      await textMatches(byId('error-rights'), e.id === 'postgresql' ? /^Daha ileri giden yetkileri: create_database$/ : /^Daha ileri giden yetkileri: global_right$/);
      await shot(page, `panel-${e.id}-privileged`);
      setFixtureReach(e.id, f(), false);
      reached = false;
      await byId('ws-try-again').click();
      await visible(page.locator(`[data-testid="tree-container"][data-name=${JSON.stringify(f().name)}]`), 40_000);
      assert.equal((await run.last()).ended, '');
      await clean('privileged');
    });

    // MariaDB has no cheap place for it here: the panel's account reaches only
    // the databases the panel names, and the fixture's own is not empty
    // (e2e/design.spec.ts holds it in the stand-alone way).
    if (e.id === 'postgresql') {
      test('a schema with nothing in it: its tables’ group with 0 and a + seen at all times, which opens a new table’s designer there', async () => {
        const schema = 'panel_empty';
        labValue(e.id, f(), `CREATE SCHEMA ${schema};`);
        try {
          await fresh();
          await expandPath(page, [f().name, schema]);
          const group = page.locator('[data-testid="tree-group"][data-kind="table"]').first();
          await visible(group, 30_000);
          assert.equal(await page.locator('[data-testid="tree-group"][data-kind="table"]').count(), 1, 'one container is open');
          await textMatches(group.getByTestId('tree-group-count'), /^0$/);
          assert.equal(await byId('tree-empty').count(), 0, 'no "nothing here" beside the groups');
          const plus = group.getByTestId('tree-new');
          assert.equal(await plus.getAttribute('aria-label'), tr['design.act.new'], 'named in the panel’s language, as the menu’s item');
          await page.mouse.move(1, 1);
          assert.equal(await plus.evaluate((el) => getComputedStyle(el).opacity), '1', 'seen without a hover');
          await plus.click();
          const designer = await visible(current(page).locator('[data-testid="designer"]'), 30_000);
          assert.equal(await designer.getAttribute('data-fresh'), 'true');
          assert.deepEqual(await designer.locator('.crumb-part').allTextContents(), [f().name, schema], 'a new table in the empty schema');
          await shot(page, `panel-${e.id}-empty-schema`);
          await clean('an empty schema');
        } finally {
          labValue(e.id, f(), `DROP SCHEMA IF EXISTS ${schema} CASCADE;`);
        }
      });
    }

    test('no export and no import anywhere: no entry on the database, no menu, no jobs button, and the page never asks the program’s transfer routes', async () => {
      const since = Date.now();
      await fresh();
      await expandPath(page, e.home(f()));
      const db = page.locator(`[data-testid="tree-container"][data-name=${JSON.stringify(f().name)}]`).first();
      await db.locator('.lb').first().click();
      assert.equal(await db.getByTestId('tree-act-menu').count(), 0, 'no menu button on the database');
      // The other mouse button on the database opens no menu of ours either.
      await db.locator('.lb').first().click({ button: 'right' });
      await page.waitForTimeout(300);
      assert.equal(await page.getByTestId('tree-menu').count(), 0, 'no menu on the database');
      for (const id of ['tree-act-export', 'tree-act-import', 'open-jobs', 'transfer-view', 'jobs-view']) {
        assert.equal(await page.locator(`[data-testid=${JSON.stringify(id)}]`).count(), 0, id);
      }
      await page.keyboard.press('Escape');
      const asked = requestsOf(page, since).filter((r) => r.path.startsWith('/api/v1/transfers') || /\/(exports|imports)$/.test(r.path));
      assert.deepEqual(asked.map((r) => `${r.method} ${r.path}`), [], 'no request to the transfer routes');
      await clean('no transfers');
    });

    test('a whole visit: session storage stays empty and local storage holds the look, the language and the density only; no presence call, no service worker, no policy violation', async () => {
      // What an earlier visit of the stand-alone way on this origin left in
      // this tab is neither used nor left (the door's own page is on that origin).
      await page.goto(`${run.base}/.celikpanel/ended`);
      await page.evaluate(() => {
        sessionStorage.setItem('cdm.key', 'left-from-before');
        sessionStorage.setItem('cdm.presence', String(Date.now()));
      });
      await run.endOpen();
      await run.enter(page);
      await workspace();
      await expandPath(page, e.home(f()));
      await openRelationDoc(page, 'items');
      await toConsole(page);
      await current(page).locator('[data-testid="sql-area"]').fill('SELECT 1');
      await byId('sql-run').click();
      await byId('sql-running').waitFor({ state: 'detached', timeout: 30_000 });
      await prefs(page, { look: 'dark', density: 'roomy', lang: 'en' });
      const kept = await storage();
      assert.deepEqual(kept.session, []);
      assert.deepEqual(kept.local, ['cdm.density', 'cdm.lang', 'cdm.look']);
      assert.deepEqual(g.presence, []);
      assert.equal((await run.counts()).presence_refused, 0);
      const sw = await page.evaluate(async () => {
        let registered = 'no';
        try {
          await navigator.serviceWorker.register('/sw.js');
          registered = 'yes';
        } catch {
          registered = 'refused';
        }
        return { registered, count: (await navigator.serviceWorker.getRegistrations()).length };
      });
      assert.deepEqual(sw, { registered: 'refused', count: 0 });
      await prefs(page, { look: 'device', density: 'dense' });
      await page.evaluate(() => localStorage.removeItem('cdm.lang'));
      // The door refused the worker's script itself (the Service-Worker header), as the browser says.
      const refusedScript = /bad HTTP response code \(403\) was received when fetching the script/;
      assert.ok(g.problems.some((p) => refusedScript.test(p)), 'the door refused the script');
      // The script the test asked for is no file of the build: the guard says so, as it should.
      await clean('whole visit', [refusedScript, /did not embed: \w+ GET \/sw\.js$/]);
    });
  });
}
