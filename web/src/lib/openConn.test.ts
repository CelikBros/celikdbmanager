import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ApiError, Client, connectionPath, type Env } from './api.ts';
import { CHANGED_ELSEWHERE } from './guard.ts';
import { CHECK_MS, elsewhere, fixedByEdit, OpenConnection, type ConnPhase, type ConnTimers } from './openConn.ts';
import type { Connection } from './wire.ts';

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
const err = (status: number, code: string) => json(status, { error: { code, message: '' } });

const conn = (version: number, name = 'n'): Connection => ({ id: 'c1', name, version, driver: 'd', values: {}, secrets_set: [] });
const opened = (c: Connection | null) => ({ server: { product: 'P', version: '1', user: 'u' }, features: [], levels: [], connection: c });

function fake(answer: (method: string, url: string) => Response | Promise<Response>) {
  const seen: string[] = [];
  const env: Env = {
    fetch: async (url, init) => {
      seen.push(`${init.method} ${url}`);
      return answer(init.method ?? 'GET', url);
    },
    storage: null,
  };
  return { client: new Client(env), seen };
}

function fakeTimers() {
  const handles = new Map<number, () => void>();
  let n = 0;
  let shown = true;
  const timers: ConnTimers = {
    setInterval: (fn) => {
      handles.set(++n, fn);
      return n;
    },
    clearInterval: (h) => void handles.delete(h as number),
    visible: () => shown,
  };
  return { timers, handles, hide: () => void (shown = false), fire: () => [...handles.values()].forEach((f) => f()) };
}

test('opening reads the connection first, opens it, and names what the program opened', async () => {
  const { client, seen } = fake((m, url) => (m === 'GET' ? json(200, conn(3, 'stored')) : url.endsWith('/open') ? json(200, opened(conn(3, 'opened'))) : err(404, 'x')));
  const c = new OpenConnection(client, conn(3, 'listed'));
  assert.equal(c.state.phase.kind, 'idle');
  await c.open();
  assert.equal(c.state.phase.kind, 'open');
  assert.equal(c.state.identity.name, 'opened', 'the name is the one the program opened with');
  assert.deepEqual(seen, ['GET /api/v1/connections/c1', 'POST /api/v1/connections/c1/open']);
});

test('a connection changed before the open is not opened; the page says what it points at now', async () => {
  const { client, seen } = fake((m) => (m === 'GET' ? json(200, conn(4, 'moved')) : json(200, opened(conn(4)))));
  const c = new OpenConnection(client, conn(3));
  await c.open();
  assert.equal(c.state.phase.kind, 'changed');
  assert.equal(c.state.phase.kind === 'changed' && c.state.phase.now.name, 'moved');
  assert.deepEqual(seen, ['GET /api/v1/connections/c1'], 'nothing is opened');
  assert.ok(elsewhere(c.state.phase));
});

test('a connection changed while it opened is not worked on', async () => {
  const { client } = fake((m) => (m === 'GET' ? json(200, conn(3)) : json(200, opened(conn(5)))));
  const c = new OpenConnection(client, conn(3));
  await c.open();
  assert.equal(c.state.phase.kind, 'changed');
});

test('an older program that does not say what it opened: the connection is read once more', async () => {
  let reads = 0;
  const { client } = fake((m) => {
    if (m === 'GET') return json(200, conn(++reads === 1 ? 3 : 4));
    return json(200, opened(null));
  });
  const c = new OpenConnection(client, conn(3));
  await c.open();
  assert.equal(reads, 2);
  assert.equal(c.state.phase.kind, 'changed');
});

test('an open that meets a close elsewhere says the connection was closed; one whose connection was deleted says gone', async () => {
  const closed = fake((m) => (m === 'GET' ? json(200, conn(3)) : err(409, 'not_open')));
  const a = new OpenConnection(closed.client, conn(3));
  await a.open();
  assert.equal(a.state.phase.kind, 'closed');

  let deleted = false;
  const gone = fake((m) => {
    if (m === 'GET') return deleted ? err(404, 'not_found') : json(200, conn(3));
    deleted = true;
    return err(404, 'not_found');
  });
  const b = new OpenConnection(gone.client, conn(3));
  await b.open();
  assert.equal(b.state.phase.kind, 'gone');
});

test('an engine refusal is a failure; an edit fixes some of them', async () => {
  const { client } = fake((m) => (m === 'GET' ? json(200, conn(3)) : err(422, 'sign_in_refused')));
  const c = new OpenConnection(client, conn(3));
  await c.open();
  assert.equal(c.state.phase.kind, 'failed');
  assert.ok(c.state.phase.kind === 'failed' && fixedByEdit(c.state.phase.error));
  assert.equal(fixedByEdit(new ApiError(422, { code: 'time_limit' })), false);
  assert.equal(fixedByEdit(new ApiError(409, { code: 'record_damaged' })), true);
});

test('work that may sign in is checked first; a change elsewhere stops it before it is sent', async () => {
  let version = 3;
  const { client, seen } = fake((m, url) => {
    if (m === 'GET') return json(200, conn(version));
    if (url.endsWith('/open')) return json(200, opened(conn(3)));
    return json(200, { objects: [], more: false });
  });
  const c = new OpenConnection(client, conn(3));
  await c.open();
  seen.length = 0;
  await c.work.post(connectionPath('c1', '/list'), { path: [] });
  assert.deepEqual(seen, ['GET /api/v1/connections/c1', 'POST /api/v1/connections/c1/list']);
  version = 4;
  seen.length = 0;
  await assert.rejects(c.work.post(connectionPath('c1', '/list'), { path: [] }), (e: unknown) => e instanceof ApiError && e.code === CHANGED_ELSEWHERE);
  assert.deepEqual(seen, ['GET /api/v1/connections/c1'], 'the list is never asked');
  assert.equal(c.state.phase.kind, 'changed');
});

test('a not_open answer to the work says the connection was closed; nothing is opened by itself', async () => {
  const { client, seen } = fake((m, url) => {
    if (m === 'GET') return json(200, conn(3));
    if (url.endsWith('/open')) return json(200, opened(conn(3)));
    return err(409, 'not_open');
  });
  const c = new OpenConnection(client, conn(3));
  await c.open();
  await assert.rejects(c.work.post(connectionPath('c1', '/describe'), {}));
  assert.equal(c.state.phase.kind, 'closed');
  assert.equal(seen.filter((s) => s.endsWith('/open')).length, 1);
});

test('a not_open answer after an edit or a deletion elsewhere says changed or deleted, not closed', async () => {
  let version = 3;
  let saved = true;
  const { client, seen } = fake((m, url) => {
    if (m === 'GET' && url.endsWith('/activity')) return err(409, 'not_open');
    if (m === 'GET') return saved ? json(200, conn(version)) : err(404, 'not_found');
    if (url.endsWith('/open')) return json(200, opened(conn(3)));
    return err(409, 'not_open');
  });
  const c = new OpenConnection(client, conn(3));
  await c.open();
  version = 4;
  // A request that is not checked first (a GET), answered not_open: the page reads the connection again.
  await assert.rejects(c.work.get(connectionPath('c1', '/activity')));
  assert.equal(c.state.phase.kind, 'changed');
  assert.equal(seen.filter((s) => s.endsWith('/open')).length, 1, 'nothing is opened by itself');

  version = 3;
  const d = new OpenConnection(client, conn(3));
  await d.open();
  saved = false;
  await assert.rejects(d.work.get(connectionPath('c1', '/activity')));
  assert.equal(d.state.phase.kind, 'gone');
});

test('a connection said closed is read again: when the not_open answer came before the edit could be read, or the reading after it failed, the next reading says changed or deleted', async () => {
  const tick = () => new Promise((r) => setTimeout(r, 0));
  // The order: an answer not_open; the reading after it shows the connection
  // as it was (or fails); only then can the edit (or the deletion) be read.
  for (const first of ['same', 'failed'] as const) {
    for (const after of ['edited', 'deleted'] as const) {
      const t = fakeTimers();
      let state: 'as-was' | 'failing' | 'edited' | 'deleted' = 'as-was';
      const { client, seen } = fake((m, url) => {
        if (m === 'GET' && url.endsWith('/activity')) return err(409, 'not_open');
        if (m === 'GET') {
          if (state === 'failing') return err(503, 'unavailable');
          if (state === 'deleted') return err(404, 'not_found');
          return json(200, conn(state === 'edited' ? 4 : 3, state === 'edited' ? 'moved' : 'n'));
        }
        return url.endsWith('/open') ? json(200, opened(conn(3))) : err(409, 'not_open');
      });
      const c = new OpenConnection(client, conn(3), t.timers);
      // Read through a call: each assertion below must not narrow the next one's reading.
      const phase = (): ConnPhase => c.state.phase;
      await c.open();
      state = first === 'same' ? 'as-was' : 'failing';
      await assert.rejects(c.work.get(connectionPath('c1', '/activity')));
      assert.equal(phase().kind, 'closed', `${first}: what the page could read says closed`);
      assert.equal(t.handles.size, 1, `${first}: a connection said closed is still read every ${CHECK_MS / 1000} seconds`);
      t.fire();
      await tick();
      assert.equal(phase().kind, 'closed', `${first}: read again as it was, it stays closed`);
      state = after;
      t.fire();
      await tick();
      assert.equal(phase().kind, after === 'edited' ? 'changed' : 'gone', `${first}, then ${after}: the next reading says so`);
      const end = phase();
      if (end.kind === 'changed') assert.equal(end.now.name, 'moved');
      assert.equal(t.handles.size, 0, 'changed or deleted: no more readings');
      assert.equal(seen.filter((s) => s.startsWith('POST')).length, 1, 'nothing but the first open is sent');
    }
  }
});

test('closing sends close once; closed elsewhere it sends nothing', async () => {
  const { client, seen } = fake((m, url) => (m === 'GET' ? json(200, conn(3)) : url.endsWith('/open') ? json(200, opened(conn(3))) : new Response(null, { status: 204 })));
  const c = new OpenConnection(client, conn(3));
  await c.open();
  await c.close();
  assert.equal(c.state.phase.kind, 'idle');
  assert.equal(seen.filter((s) => s.endsWith('/close')).length, 1);

  const other = fake((m) => (m === 'GET' ? json(200, conn(4)) : new Response(null, { status: 204 })));
  const d = new OpenConnection(other.client, conn(3));
  await d.open();
  assert.equal(d.state.phase.kind, 'changed');
  await d.close();
  assert.equal(other.seen.filter((s) => s.endsWith('/close')).length, 0, 'changed elsewhere: nothing is closed from here');
});

test('the connection is read again every 10 seconds while open and shown, never while hidden or closed', async () => {
  const t = fakeTimers();
  let reads = 0;
  const { client } = fake((m, url) => {
    if (m === 'GET') {
      reads++;
      return json(200, conn(3));
    }
    return url.endsWith('/open') ? json(200, opened(conn(3))) : new Response(null, { status: 204 });
  });
  const c = new OpenConnection(client, conn(3), t.timers);
  assert.equal(t.handles.size, 0, 'no check before the open');
  await c.open();
  assert.equal(t.handles.size, 1);
  assert.equal(CHECK_MS, 10_000);
  const before = reads;
  t.fire();
  await new Promise((r) => setTimeout(r, 0));
  assert.equal(reads, before + 1);
  t.hide();
  t.fire();
  await new Promise((r) => setTimeout(r, 0));
  assert.equal(reads, before + 1, 'a hidden page reads nothing');
  await c.close();
  assert.equal(t.handles.size, 0, 'closed: no more checks');
});

test('the answer of an open that a close replaced is dropped', async () => {
  let release: () => void = () => undefined;
  const { client } = fake(async (m, url) => {
    if (m === 'GET') return json(200, conn(3));
    if (url.endsWith('/open')) {
      await new Promise<void>((r) => (release = r));
      return json(200, opened(conn(3)));
    }
    return new Response(null, { status: 204 });
  });
  const c = new OpenConnection(client, conn(3));
  const opening = c.open();
  await new Promise((r) => setTimeout(r, 0));
  await c.close();
  release();
  await opening;
  assert.equal(c.state.phase.kind, 'idle');
});

test('a reading that a close here or a later open replaced is not said', async () => {
  // The order: a regular reading leaves; the person closes the connection
  // here (or opens it again); then the reading answers that the connection
  // changed. What it found belongs to what was shown before: nothing is said.
  for (const then of ['close', 'open again'] as const) {
    const t = fakeTimers();
    let version = 3;
    let hold = false;
    let release: () => void = () => undefined;
    const { client } = fake(async (m, url) => {
      if (m === 'GET') {
        if (hold) {
          hold = false;
          await new Promise<void>((r) => (release = r));
          return json(200, conn(4, 'moved'));
        }
        return json(200, conn(version));
      }
      return url.endsWith('/open') ? json(200, opened(conn(version))) : new Response(null, { status: 204 });
    });
    const c = new OpenConnection(client, conn(3), t.timers);
    await c.open();
    hold = true;
    const checking = c.check().catch(() => undefined);
    await new Promise((r) => setTimeout(r, 0));
    if (then === 'close') await c.close();
    else await c.open();
    release();
    await checking;
    assert.equal(c.state.phase.kind, then === 'close' ? 'idle' : 'open', `${then}: the earlier reading is not said`);
  }
});

test('a read of the work waiting for a statement of this page is let go when the page leaves', async () => {
  let lists = 0;
  const { client, seen } = fake((m, url) => {
    if (m === 'GET') return json(200, conn(3));
    if (url.endsWith('/open')) return json(200, opened(conn(3)));
    if (url.endsWith('/list')) {
      lists++;
      if (lists === 1) return json(409, { error: { code: 'connection_busy', message: '', details: ['console'] } });
      return json(200, { objects: [], more: false });
    }
    return err(404, 'x');
  });
  const c = new OpenConnection(client, conn(3));
  await c.open();
  c.statements.mark('sql-1', true);
  let answered: unknown = null;
  const read = c.work.post(connectionPath('c1', '/list'), { path: [] }).then((a) => (answered = a));
  for (let i = 0; i < 8; i++) await new Promise((r) => setTimeout(r, 0));
  assert.equal(lists, 1);
  assert.deepEqual(c.statements.state, { running: ['sql-1'], held: true, waiting: 1 }, 'the read waits on the page');

  c.dispose();
  for (let i = 0; i < 8; i++) await new Promise((r) => setTimeout(r, 0));
  assert.deepEqual(answered, { objects: [], more: false }, 'the page left: the read that waited is sent once more and answered');
  await read;
  assert.equal(lists, 2);
  assert.equal(seen.filter((s) => s.endsWith('/list')).length, 2);
});

test('the listed record is what an open expects, only while nothing is open', async () => {
  const { client, seen } = fake((m) => (m === 'GET' ? json(200, conn(7, 'renamed')) : json(200, opened(conn(7, 'renamed')))));
  const c = new OpenConnection(client, conn(3));
  c.listed(conn(7, 'renamed'));
  assert.equal(c.state.identity.name, 'renamed');
  await c.open();
  assert.equal(c.state.phase.kind, 'open');
  c.listed(conn(9, 'later'));
  assert.equal(c.state.identity.name, 'renamed', 'an open connection keeps the record it opened with');
  assert.ok(seen.length > 0);
});

test('with the page\'s gate while it gets no answer: no check goes by itself, a change is not sent and no check goes before it, a read waits', async () => {
  const { Reach } = await import('./reach.ts');
  const { NOT_SENT } = await import('./api.ts');
  let down = false;
  const { client, seen } = fake((m, url) => {
    if (down) throw new TypeError('Failed to fetch');
    return m === 'GET' ? json(200, conn(3)) : url.endsWith('/open') ? json(200, opened(conn(3))) : json(200, { ok: true });
  });
  const t = fakeTimers();
  const reach = new Reach(client, { timers: { now: () => 0, setTimeout: () => 0, clearTimeout: () => undefined }, ask: async () => false });
  reach.start();
  const c = new OpenConnection(client, conn(3), t.timers, (x) => reach.client(x));
  await c.open();
  assert.equal(c.state.phase.kind, 'open');
  down = true;
  t.fire();
  await new Promise((r) => setImmediate(r));
  assert.equal(reach.state.unreached, true, 'the check got no answer');
  const before = seen.length;
  t.fire();
  t.fire();
  await new Promise((r) => setImmediate(r));
  assert.equal(seen.length, before, 'no check is sent while the page gets no answer');
  const run = await c.work.post(connectionPath('c1', '/changes/run'), { plan: 'p' }).catch((e: unknown) => e);
  assert.ok(run instanceof ApiError && run.code === NOT_SENT);
  assert.equal(seen.length, before, 'neither the change nor a check before it was sent');
  let read = false;
  const waiting = c.work.post(connectionPath('c1', '/read'), {}).then(() => (read = true));
  await new Promise((r) => setImmediate(r));
  assert.equal(read, false);
  assert.equal(reach.state.waiting, 1, 'the read waits on the page');
  assert.equal(seen.length, before);
  reach.stop();
  const stopped = await waiting.catch((e: unknown) => e);
  assert.ok(stopped instanceof DOMException && stopped.name === 'AbortError', 'stopped with the page\'s signed-in screens');
  c.dispose();
});
