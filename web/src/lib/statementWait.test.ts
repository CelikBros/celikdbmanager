import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ApiError, Client, type Method } from './api.ts';
import { ConsoleSession, type ConsoleClient } from './consoleSession.ts';
import { immediate } from './reach.ts';
import { deferrable, heldByConsole, StatementWatch } from './statementWait.ts';
import type { RunAnswer } from './wire.ts';

const settle = async () => {
  for (let i = 0; i < 8; i++) await new Promise((r) => setImmediate(r));
};

const busy = (...details: string[]) => new ApiError(409, { code: 'connection_busy', message: '', details });
const BASE = '/api/v1/connections/c1';

/** Settles within ms, or fails: a read that must go at once never hangs the test. */
function within<T>(p: Promise<T>, ms = 1_000): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const late = new Promise<never>((_, reject) => {
    timer = setTimeout(() => reject(new Error(`still waiting after ${ms} ms`)), ms);
  });
  return Promise.race([p, late]).finally(() => clearTimeout(timer));
}

/** A program whose every answer is decided by answer(path, n): n counts the requests of that path, from 1. */
function fakeInner(answer: (path: string, n: number) => unknown) {
  // An answer may be a promise: it is awaited, and a promise rejected is a refusal.
  const sent: string[] = [];
  // The client's own get and post, over a request of the fake's.
  const inner = Object.create(Client.prototype) as Client;
  inner.request = async <T>(method: Method, path: string): Promise<T> => {
    sent.push(`${method} ${path}`);
    const n = sent.filter((s) => s === `${method} ${path}`).length;
    const out = await answer(path, n);
    if (out instanceof Error) throw out;
    return out as T;
  };
  return { inner, sent };
}

test('only the reads of the connection may wait for its statement', () => {
  for (const r of ['list', 'describe', 'kinds', 'outline', 'facts', 'section', 'read', 'count', 'tables/form', 'tables/describe', 'definitions/kinds', 'definitions/read']) {
    assert.ok(deferrable('POST', `${BASE}/${r}`, 'c1'), r);
  }
  assert.ok(deferrable('GET', `${BASE}/activity`, 'c1'));
  for (const r of ['open', 'close', 'consoles', 'consoles/k/run', 'consoles/k/stop', 'activity/stop', 'changes/plan', 'changes/run', 'tables/plan', 'tables/run', 'definitions/plan', 'definitions/run']) {
    assert.ok(!deferrable('POST', `${BASE}/${r}`, 'c1'), r);
  }
  assert.ok(!deferrable('GET', `${BASE}/consoles/k`, 'c1'));
  assert.ok(!deferrable('DELETE', `${BASE}/consoles/k`, 'c1'));
  assert.ok(!deferrable('POST', '/api/v1/connections/c2/list', 'c1'), 'another connection');
  assert.ok(!deferrable('GET', '/api/v1/connections', 'c1'));
});

test('a refusal is the statement\'s only when the program says a console holds the connection', () => {
  assert.ok(heldByConsole(busy('console')));
  assert.ok(heldByConsole(busy('request', 'console_transaction')));
  assert.ok(!heldByConsole(busy('request')));
  assert.ok(!heldByConsole(busy()));
  assert.ok(!heldByConsole(new ApiError(409, { code: 'conflict', message: '', details: ['console'] })));
  assert.ok(!heldByConsole(new Error('console')));
});

test('a read refused while a statement of this page runs waits, said once; later reads wait unsent; when it ends the first goes alone, then the others', async () => {
  let running = true;
  let gate: (() => void) | null = null;
  const { inner, sent } = fakeInner((path) => {
    if (running) return busy('console');
    // The first read sent again is answered only when the test lets it.
    if (path.endsWith('/list')) return new Promise((r) => (gate = () => r({ path })));
    return { path };
  });
  const w = new StatementWatch();
  const work = w.client(inner, 'c1');
  let told = 0;
  w.subscribe(() => told++);
  w.mark('sql-1', true);
  assert.deepEqual(w.state, { running: ['sql-1'], held: false, waiting: 0 }, 'not held before anything was refused');

  const first = work.post(`${BASE}/list`, { path: [] });
  await settle();
  assert.deepEqual(w.state, { running: ['sql-1'], held: true, waiting: 1 });
  assert.equal(sent.length, 1);
  // Held: a further read waits on the page and is not sent.
  const second = work.post(`${BASE}/describe`, {});
  await settle();
  assert.equal(sent.length, 1, 'nothing more is sent while the statement runs');
  assert.equal(w.state.waiting, 2);
  // Nothing else waits: a change goes as it is, and fails as it is.
  await assert.rejects(work.post(`${BASE}/changes/run`, {}), (e: unknown) => heldByConsole(e));
  assert.equal(sent.length, 2);

  // The statement ends: the first waiting read goes alone; the second, and a read asked now, wait for its answer.
  running = false;
  w.mark('sql-1', false);
  await settle();
  assert.deepEqual(sent.slice(2), [`POST ${BASE}/list`]);
  assert.deepEqual(w.state, { running: [], held: false, waiting: 1 });
  const third = work.post(`${BASE}/count`, {});
  await settle();
  assert.equal(sent.length, 3, 'asked while the first goes alone: it waits too');
  assert.ok(gate);
  (gate as () => void)();
  assert.deepEqual(await first, { path: `${BASE}/list` });
  assert.deepEqual(await second, { path: `${BASE}/describe` });
  assert.deepEqual(await third, { path: `${BASE}/count` });
  assert.deepEqual(w.state, { running: [], held: false, waiting: 0 });
  assert.deepEqual(sent, [`POST ${BASE}/list`, `POST ${BASE}/changes/run`, `POST ${BASE}/list`, `POST ${BASE}/describe`, `POST ${BASE}/count`]);
  assert.ok(told > 0);
});

test('a read sent with immediate() (the stop window\'s) never waits for this page\'s statement: it is sent at once and answers what the program answers', async () => {
  let answer: unknown = busy('console');
  const { inner, sent } = fakeInner(() => answer);
  const w = new StatementWatch();
  const work = w.client(inner, 'c1');
  w.mark('sql-1', true);

  // Not held yet: the refusal naming the console is the read's own answer; nothing is marked held, nothing waits.
  await assert.rejects(within(work.get(`${BASE}/activity`, immediate())), (e: unknown) => heldByConsole(e));
  assert.deepEqual(w.state, { running: ['sql-1'], held: false, waiting: 0 });

  // A read of the screens is refused so: it waits, and the connection is held.
  const waiting = work.get(`${BASE}/activity`);
  await settle();
  assert.deepEqual(w.state, { running: ['sql-1'], held: true, waiting: 1 });
  assert.equal(sent.length, 2);

  // Held: the stop window's read is still sent at once, and its answer is given as it is.
  await assert.rejects(within(work.get(`${BASE}/activity`, immediate())), (e: unknown) => heldByConsole(e));
  assert.equal(sent.length, 3);
  answer = { statements: [] };
  assert.deepEqual(await within(work.get(`${BASE}/activity`, immediate())), { statements: [] });
  assert.equal(sent.length, 4);
  assert.deepEqual(w.state, { running: ['sql-1'], held: true, waiting: 1 }, 'the read that waits still waits');

  w.mark('sql-1', false);
  assert.deepEqual(await waiting, { statements: [] });
});

test('two statements of this page run on the connection: when one ends nothing is sent; when the last ends the first read goes alone, then the others', async () => {
  let running = 2;
  let gate: (() => void) | null = null;
  const { inner, sent } = fakeInner((path) => {
    if (running > 0) return busy('console');
    if (path.endsWith('/list')) return new Promise((r) => (gate = () => r({ path })));
    return { path };
  });
  const w = new StatementWatch();
  const work = w.client(inner, 'c1');
  w.mark('sql-1', true);
  w.mark('sql-2', true);
  const first = work.post(`${BASE}/list`, {});
  await settle();
  const second = work.post(`${BASE}/describe`, {});
  await settle();
  assert.deepEqual(w.state, { running: ['sql-1', 'sql-2'], held: true, waiting: 2 });
  assert.equal(sent.length, 1);

  // One ends; the other still holds the connection: nothing goes.
  running = 1;
  w.mark('sql-1', false);
  await settle();
  assert.equal(sent.length, 1, 'nothing is sent while a statement of this page still runs');
  assert.deepEqual(w.state, { running: ['sql-2'], held: true, waiting: 2 });

  // The last ends: the first goes alone, the other waits for its answer.
  running = 0;
  w.mark('sql-2', false);
  await settle();
  assert.deepEqual(sent, [`POST ${BASE}/list`, `POST ${BASE}/list`]);
  assert.deepEqual(w.state, { running: [], held: false, waiting: 1 });
  assert.ok(gate);
  (gate as () => void)();
  assert.deepEqual(await first, { path: `${BASE}/list` });
  assert.deepEqual(await second, { path: `${BASE}/describe` });
  assert.deepEqual(sent, [`POST ${BASE}/list`, `POST ${BASE}/list`, `POST ${BASE}/describe`]);
  assert.deepEqual(w.state, { running: [], held: false, waiting: 0 });
});

test('read again after the statement and refused again with no statement running: that refusal is what every waiting read answers, sent once, never again by itself', async () => {
  const { inner, sent } = fakeInner(() => busy('console'));
  const w = new StatementWatch();
  const work = w.client(inner, 'c1');
  w.mark('sql-1', true);
  const read = work.post(`${BASE}/read`, {}).catch((e: unknown) => e);
  await settle();
  const other = work.post(`${BASE}/describe`, {}).catch((e: unknown) => e);
  await settle();
  assert.equal(sent.length, 1);
  w.mark('sql-1', false);
  const [err, err2] = await Promise.all([read, other]);
  assert.ok(heldByConsole(err), 'the open console still holds the one connection: its refusal is shown');
  assert.equal(err2, err, 'the read that waited behind it answers the same refusal');
  assert.deepEqual(sent, [`POST ${BASE}/read`, `POST ${BASE}/read`], 'the second was not sent');
  assert.equal(w.state.waiting, 0);
  await settle();
  assert.equal(sent.length, 2);
});

test('the read sent first after the statement fails for its own reason: the others go', async () => {
  let running = true;
  const { inner, sent } = fakeInner((path) => (running ? busy('console') : path.endsWith('/read') ? new ApiError(422, { code: 'permission_denied', message: '' }) : { path }));
  const w = new StatementWatch();
  const work = w.client(inner, 'c1');
  w.mark('sql-1', true);
  const read = work.post(`${BASE}/read`, {}).catch((e: unknown) => e);
  await settle();
  const other = work.post(`${BASE}/describe`, {});
  await settle();
  running = false;
  w.mark('sql-1', false);
  const err = await read;
  assert.ok(err instanceof ApiError && err.code === 'permission_denied');
  assert.deepEqual(await other, { path: `${BASE}/describe` });
  assert.equal(sent.length, 3);
});

test('a refusal no statement of this page explains is shown at once', async () => {
  // A console holds it but runs nothing here (an idle console, another tab's).
  const idle = fakeInner(() => busy('console'));
  const w1 = new StatementWatch();
  await assert.rejects(w1.client(idle.inner, 'c1').post(`${BASE}/list`, {}), (e: unknown) => heldByConsole(e));
  assert.equal(w1.state.held, false);
  // A statement runs, but what holds the connection is another request.
  const other = fakeInner(() => busy('request'));
  const w2 = new StatementWatch();
  w2.mark('sql-1', true);
  await assert.rejects(w2.client(other.inner, 'c1').post(`${BASE}/list`, {}), (e: unknown) => e instanceof ApiError && e.details.join() === 'request');
  assert.equal(w2.state.held, false);
  assert.equal(other.sent.length, 1);
});

test('a statement that ended while the read waited on the program\'s side: the read is sent again once', async () => {
  const w = new StatementWatch();
  let release: () => void = () => undefined;
  const { inner, sent } = fakeInner((_path, n) => {
    if (n === 1) return new Promise((_, reject) => (release = () => reject(busy('console'))));
    return { ok: true };
  });
  w.mark('sql-1', true);
  const read = w.client(inner, 'c1').post(`${BASE}/count`, {});
  await settle();
  w.mark('sql-1', false);
  release();
  assert.deepEqual(await read, { ok: true });
  assert.equal(sent.length, 2);
});

test('a waiting read can be stopped, and the page leaving gives up what waits, never sending it', async () => {
  const { inner, sent } = fakeInner((_p, n) => (n === 1 ? busy('console') : { ok: n }));
  const w = new StatementWatch();
  const work = w.client(inner, 'c1');
  w.mark('sql-1', true);
  const stopper = new AbortController();
  const stopped = work.post(`${BASE}/list`, {}, stopper.signal).catch((e: unknown) => e);
  await settle();
  assert.equal(w.state.waiting, 1);
  stopper.abort();
  const e = await stopped;
  assert.ok(e instanceof DOMException && e.name === 'AbortError');
  assert.equal(w.state.waiting, 0);
  // Another read waits; the page leaves: it is given up, as a request the page stopped, and never sent.
  const late = work.post(`${BASE}/list`, {}).catch((e: unknown) => e);
  await settle();
  assert.equal(sent.length, 1, 'held: not sent');
  w.dispose();
  const given = await late;
  assert.ok(given instanceof DOMException && given.name === 'AbortError', 'given up');
  await settle();
  assert.equal(sent.length, 1, 'never sent');
  w.mark('sql-2', true);
  assert.deepEqual(w.state.running, [], 'nothing is marked after the page left');
});

// The workspace leaves in this order (app/Shell.tsx): each console is closed
// first, which ends its statement here and lets the first waiting read go
// alone, and only then is the connection disposed. The read let go resumes
// after that: it is given up, never sent. A read refused as busy after the page
// left is given up too, instead of waiting or going again.
test('the page leaving in the workspace\'s order sends no read that waited; a read refused as busy after it is given up', async () => {
  {
    const { inner, sent } = fakeInner((_p, n) => (n === 1 ? busy('console') : { ok: n }));
    const w = new StatementWatch();
    const work = w.client(inner, 'c1');
    w.mark('sql-1', true);
    const read = work.get(`${BASE}/activity`).catch((e: unknown) => e);
    await settle();
    assert.equal(sent.length, 1, 'refused once, now waiting');
    assert.equal(w.state.waiting, 1);
    w.mark('sql-1', false);
    w.dispose();
    const out = await read;
    await settle();
    assert.ok(out instanceof DOMException && out.name === 'AbortError', 'given up');
    assert.equal(sent.length, 1, `never sent after the page left: ${JSON.stringify(sent)}`);
  }
  {
    let refuse: (e: unknown) => void = () => undefined;
    const answer = new Promise<unknown>((r) => (refuse = r));
    const { inner, sent } = fakeInner(() => answer);
    const w = new StatementWatch();
    const work = w.client(inner, 'c1');
    w.mark('sql-1', true);
    const read = work.get(`${BASE}/activity`).catch((e: unknown) => e);
    await settle();
    assert.equal(sent.length, 1, 'on its way');
    w.dispose();
    refuse(busy('console'));
    const out = await read;
    await settle();
    assert.ok(out instanceof DOMException && out.name === 'AbortError', 'refused as busy after the page left: given up');
    assert.equal(sent.length, 1, 'not sent again');
  }
});

test('a console tells when its run begins and ends, also when it is closed while it runs', async () => {
  const done: RunAnswer = { statements: 1, results: [], in_transaction: false };
  let finish: (a: RunAnswer) => void = () => undefined;
  const client: ConsoleClient = {
    post: (async (path: string) => {
      if (path.endsWith('/consoles')) return { console: 'k1' };
      if (path.endsWith('/run')) return new Promise<RunAnswer>((r) => (finish = r));
      return undefined;
    }) as ConsoleClient['post'],
    get: (async () => ({ in_transaction: false })) as ConsoleClient['get'],
    del: (async () => undefined) as ConsoleClient['del'],
  };
  const marks: boolean[] = [];
  const s = new ConsoleSession(client, 'c1', [], { onRunning: (r) => marks.push(r) });
  s.edit('SELECT 1');
  s.run();
  await settle();
  assert.deepEqual(marks, [true]);
  finish(done);
  await settle();
  assert.deepEqual(marks, [true, false]);
  s.run();
  await settle();
  assert.deepEqual(marks, [true, false, true]);
  s.close();
  assert.deepEqual(marks, [true, false, true, false], 'closed while it ran: its end is told');
  assert.equal(s.state.running, false);
  s.close();
  assert.deepEqual(marks, [true, false, true, false], 'told once');
});

test('a busy refusal naming a console, after a making of unknown outcome, with no console of this page there, is marked as a session this page cannot see; nothing waits for it', async () => {
  const { heldByUnseen } = await import('./statementWait.ts');
  let consoles = 0;
  const make = () => {
    const { inner, sent } = fakeInner(() => busy('console'));
    const w = new StatementWatch();
    w.seeConsoles(() => consoles);
    return { w, work: w.client(inner, 'c1'), sent };
  };
  // Not remembered: said as every such refusal is.
  {
    const { work } = make();
    const err = await within(work.post(`${BASE}/list`, { path: [] }).catch((e: unknown) => e));
    assert.ok(heldByConsole(err));
    assert.equal(heldByUnseen(err), false, 'no making of unknown outcome: not marked');
  }
  // Remembered: marked, sent once, nothing waits; also a read sent with immediate().
  {
    const { w, work, sent } = make();
    w.madeUnseen();
    const err = await within(work.post(`${BASE}/list`, { path: [] }).catch((e: unknown) => e));
    assert.equal(heldByUnseen(err), true, 'marked');
    assert.equal(sent.length, 1, 'sent once, never again by itself');
    assert.equal(w.state.waiting, 0, 'nothing waits');
    const now = await within(work.post(`${BASE}/describe`, {}, immediate()).catch((e: unknown) => e));
    assert.equal(heldByUnseen(now), true, 'a read a window waits on: marked too');
    // A busy refusal not naming a console is not marked.
    const other = make();
    other.w.madeUnseen();
    const { inner } = fakeInner(() => busy('request'));
    const plain = await within(other.w.client(inner, 'c1').post(`${BASE}/list`, { path: [] }).catch((e: unknown) => e));
    assert.equal(heldByUnseen(plain), false, 'not a console: not marked');
    // A console of this page open or being made there: it explains the refusal, not marked.
    consoles = 1;
    const seen = await within(work.post(`${BASE}/list`, { path: [] }).catch((e: unknown) => e));
    assert.equal(heldByUnseen(seen), false, 'a console of this page holds it');
    consoles = 0;
    // Forgotten when the connection is known not open (lib/openConn.ts).
    w.forgetUnseen();
    const after = await within(work.post(`${BASE}/list`, { path: [] }).catch((e: unknown) => e));
    assert.equal(heldByUnseen(after), false, 'forgotten after the close');
  }
  // A statement of this page runs: the read waits for it as before, not marked.
  {
    const { w, work } = make();
    w.madeUnseen();
    w.mark('sql-1', true);
    const waiting = work.post(`${BASE}/list`, { path: [] }).catch((e: unknown) => e);
    await settle();
    assert.equal(w.state.waiting, 1, 'it waits for the statement');
    w.mark('sql-1', false);
    const err = await within(waiting);
    assert.ok(heldByConsole(err));
    // Refused again with no statement running: now nothing of this page explains it.
    assert.equal(heldByUnseen(err), true, 'refused again after the statement ended, with no console of the page: marked');
  }
  // The page left: nothing is remembered.
  {
    const { w } = make();
    w.madeUnseen();
    w.dispose();
    w.madeUnseen();
    const { inner } = fakeInner(() => busy('console'));
    const err = await within(w.client(inner, 'c1').post(`${BASE}/describe`, {}, immediate()).catch((e: unknown) => e));
    assert.equal(heldByUnseen(err), false, 'after the page left nothing is marked');
  }
});

test('a making of unknown outcome is remembered for a console\'s time without use and one minute: marked just before that bound, not after it; a later making moves the bound', async () => {
  const { heldByUnseen, UNSEEN_FOR_MS, CONSOLE_IDLE_MS } = await import('./statementWait.ts');
  assert.equal(CONSOLE_IDLE_MS, 10 * 60 * 1000, 'internal/core/work/work.go, ConsoleIdle');
  assert.equal(UNSEEN_FOR_MS, CONSOLE_IDLE_MS + 60 * 1000);
  let clock = 1_000_000;
  const w = new StatementWatch(() => clock);
  const { inner } = fakeInner(() => busy('console'));
  const work = w.client(inner, 'c1');
  const refused = () => within(work.post(`${BASE}/list`, { path: [] }).catch((e: unknown) => e));
  w.madeUnseen();
  clock += UNSEEN_FOR_MS;
  assert.equal(heldByUnseen(await refused()), true, 'at the bound: marked');
  clock += 1;
  assert.equal(heldByUnseen(await refused()), false, 'past the bound: no such console can exist any more, not marked');
  // A second making moves the bound from its own time.
  w.madeUnseen();
  clock += UNSEEN_FOR_MS - 1;
  assert.equal(heldByUnseen(await refused()), true, 'within the bound of the later making: marked');
  w.madeUnseen();
  clock += UNSEEN_FOR_MS;
  assert.equal(heldByUnseen(await refused()), true, 'the latest making counts, not the first');
  clock += 1;
  assert.equal(heldByUnseen(await refused()), false);
});

test('a read sent with immediate() while a statement of this page runs on the connection, refused as busy with a console, is not marked: that statement explains it; after the page left nothing is marked', async () => {
  const { heldByUnseen } = await import('./statementWait.ts');
  const w = new StatementWatch();
  const { inner, sent } = fakeInner(() => busy('console'));
  const work = w.client(inner, 'c1');
  w.madeUnseen();
  w.mark('sql-1', true);
  const during = await within(work.post(`${BASE}/describe`, {}, immediate()).catch((e: unknown) => e));
  assert.ok(heldByConsole(during));
  assert.equal(heldByUnseen(during), false, 'a statement of this page runs: not marked');
  assert.equal(sent.length, 1, 'sent once, at once');
  w.mark('sql-1', false);
  const after = await within(work.post(`${BASE}/describe`, {}, immediate()).catch((e: unknown) => e));
  assert.equal(heldByUnseen(after), true, 'none runs any more: marked');
  // The page left: a making told after it is not kept, and nothing is marked.
  w.dispose();
  w.madeUnseen();
  const left = await within(work.post(`${BASE}/describe`, {}, immediate()).catch((e: unknown) => e));
  assert.equal(heldByUnseen(left), false, 'after the page left: not marked');
});

test('a busy refusal naming a console with an open transaction is never marked: a console this page made without knowing it ran nothing, and the refusal keeps its own advice', async () => {
  const { heldByUnseen } = await import('./statementWait.ts');
  const { explain } = await import('./explain.ts');
  for (const details of [['console_transaction'], ['console', 'console_transaction']]) {
    const w = new StatementWatch();
    w.madeUnseen();
    const { inner } = fakeInner(() => busy(...details));
    const work = w.client(inner, 'c1');
    for (const err of [
      await within(work.post(`${BASE}/list`, { path: [] }).catch((e: unknown) => e)),
      await within(work.post(`${BASE}/describe`, {}, immediate()).catch((e: unknown) => e)),
      await within(work.post(`${BASE}/consoles`, { path: [] }).catch((e: unknown) => e)),
    ]) {
      assert.equal(heldByUnseen(err), false, `${details.join(',')}: not marked`);
      assert.equal(explain(err).next, 'err.tool.connection_busy.next_console_transaction', `${details.join(',')}: the advice about the open transaction stays`);
    }
  }
  // Naming a console alone, it is marked, and said so.
  const w = new StatementWatch();
  w.madeUnseen();
  const { inner } = fakeInner(() => busy('console'));
  const err = await within(w.client(inner, 'c1').post(`${BASE}/list`, { path: [] }).catch((e: unknown) => e));
  assert.equal(explain(err).next, 'err.tool.connection_busy.next_unseen');
});

test('an SQL tab\'s own making refused as busy with a console, while a making of unknown outcome is remembered and no other console of this page is open or being made there, is marked; it is never held or sent again', async () => {
  const { heldByUnseen } = await import('./statementWait.ts');
  const making = async (w: StatementWatch, ...details: string[]) => {
    const { inner, sent } = fakeInner(() => busy(...details));
    const err = await within(w.client(inner, 'c1').post(`${BASE}/consoles`, { path: [] }).catch((e: unknown) => e));
    assert.equal(sent.length, 1, 'sent once, never again by itself');
    assert.equal(w.state.waiting, 0, 'nothing waits');
    return err;
  };
  let consoles = 1;
  const w = new StatementWatch();
  w.seeConsoles(() => consoles);
  assert.equal(heldByUnseen(await making(w, 'console')), false, 'nothing remembered: not marked');
  w.madeUnseen();
  // The session making it counts as being made: alone, it is marked.
  assert.equal(heldByUnseen(await making(w, 'console')), true, 'the session itself alone: marked');
  consoles = 2;
  assert.equal(heldByUnseen(await making(w, 'console')), false, 'another console of this page there: it explains the refusal');
  consoles = 1;
  w.mark('sql-2', true);
  assert.equal(heldByUnseen(await making(w, 'console')), false, 'a statement of this page runs there: not marked');
  w.mark('sql-2', false);
  assert.equal(heldByUnseen(await making(w, 'request')), false, 'not a console: not marked');
  // A read is marked only with no console of this page at all.
  const { inner } = fakeInner(() => busy('console'));
  assert.equal(heldByUnseen(await within(w.client(inner, 'c1').post(`${BASE}/list`, { path: [] }).catch((e: unknown) => e))), false, 'a read while a console is being made: not marked');
  // Another request than the making is not marked either.
  const other = fakeInner(() => busy('console'));
  assert.equal(heldByUnseen(await within(w.client(other.inner, 'c1').post(`${BASE}/consoles/k1/run`, { script: 'x' }).catch((e: unknown) => e))), false, 'a run: not marked');
});

test('an SQL tab whose making is refused as busy after a making of unknown outcome says so with the words of a session this page cannot see', async () => {
  const { explain } = await import('./explain.ts');
  const w = new StatementWatch();
  let n = 0;
  const { inner } = fakeInner((path) => {
    if (path.endsWith('/consoles')) {
      n++;
      // The first making gets no answer; the next is refused as busy with a console.
      return n === 1 ? new ApiError(0, { code: 'no_answer', message: '' }, { unanswered: 'done' }) : busy('console');
    }
    return undefined;
  });
  const work = w.client(inner, 'c1');
  const sessions: ConsoleSession[] = [];
  w.seeConsoles(() => sessions.filter((x) => x.holds()).length);
  const s = new ConsoleSession(work, 'c1', [], { onUnseen: () => w.madeUnseen() });
  sessions.push(s);
  s.edit('SELECT 1');
  s.run();
  await settle();
  assert.equal(s.state.note, 'make_unknown');
  s.run();
  await settle();
  assert.equal(explain(s.state.error).next, 'err.tool.connection_busy.next_unseen', 'the tab\'s own making: said as the session it cannot see');
  // With another tab holding a console there, it is that tab's console.
  const theirs = fakeInner((path) => (path.endsWith('/consoles') ? { console: 'k7' } : { statements: 1, results: [], in_transaction: false }));
  const t = new ConsoleSession(theirs.inner, 'c1', [], {});
  sessions.push(t);
  t.edit('SELECT 2');
  t.run();
  await settle();
  assert.equal(t.holds(), true);
  s.run();
  await settle();
  assert.equal(explain(s.state.error).next, 'err.tool.connection_busy.next_console');
});
