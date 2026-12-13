import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ApiError, Client, connectionPath, DOOR_HOLD, NO_ANSWER, NOT_SENT, type Env } from './api.ts';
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

// The person's close (askClose) against the page's own (close).

/**
 * The page's gate while it gets no answer (lib/reach.ts), reduced to what
 * these tests need: armed, a close is refused with the page's own error
 * (NOT_SENT: not sent; NO_ANSWER: sent without an answer), never reaching the
 * fake program. One flag for every client it wraps (the connection's own and
 * its work client).
 */
function closeGate(code: string) {
  const state = { on: false };
  const outer = (c: Client): Client => {
    const w = Object.create(c) as Client;
    w.request = async <T>(method: Parameters<Client['request']>[0], path: string, body?: unknown, signal?: AbortSignal): Promise<T> => {
      if (state.on && path.endsWith('/close')) throw new ApiError(0, { code, message: '' });
      return c.request<T>(method, path, body, signal);
    };
    return w;
  };
  return { outer, arm: (v: boolean) => void (state.on = v) };
}

test('a close the person asks for that is not sent keeps the connection as it was and says so; asked again it closes', async () => {
  const { client, seen } = fake((m, url) => (m === 'GET' ? json(200, conn(3)) : url.endsWith('/open') ? json(200, opened(conn(3))) : new Response(null, { status: 204 })));
  const gate = closeGate(NOT_SENT);
  const t = fakeTimers();
  const c = new OpenConnection(client, conn(3), t.timers, gate.outer);
  let closedLater = 0;
  c.onClosed(() => closedLater++);
  await c.open();
  gate.arm(true);
  assert.equal(await c.askClose(), 'kept', 'it stays');
  assert.equal(c.state.phase.kind, 'open', 'as it was');
  assert.equal(c.state.closeAsked, 'not_sent');
  assert.equal(t.handles.size, 1, 'still checked every 10 seconds');
  // Not sent: nothing is asked later by itself.
  const before = seen.length;
  await c.closeAnswered();
  assert.equal(seen.length, before);
  c.dismissCloseNote();
  assert.equal(c.state.closeAsked, null);
  gate.arm(false);
  assert.equal(await c.askClose(), 'done');
  assert.equal(c.state.phase.kind, 'idle');
  assert.equal(seen.filter((s) => s.endsWith('/close')).length, 1, 'sent once, when it could be');
  assert.equal(closedLater, 0);
});

test('a close sent without an answer keeps the connection, says so, and asks the program when an answer comes, by a read that never signs in', async () => {
  for (const then of ['not open', 'deleted', 'open', 'no answer, then not open'] as const) {
    let kinds: Response[] = [];
    const bodies: unknown[] = [];
    const seen: string[] = [];
    const env: Env = {
      fetch: async (url, init) => {
        seen.push(`${init.method} ${url}`);
        if (init.method === 'GET') return json(200, conn(3));
        if (url.endsWith('/open')) return json(200, opened(conn(3)));
        if (url.endsWith('/kinds')) {
          bodies.push(JSON.parse(String(init.body)));
          const next = kinds.shift();
          if (!next) throw new TypeError('Failed to fetch');
          return next;
        }
        return new Response(null, { status: 204 });
      },
      storage: null,
    };
    const gate = closeGate(NO_ANSWER);
    const c = new OpenConnection(new Client(env), conn(3), null, gate.outer);
    let closedLater = 0;
    c.onClosed(() => closedLater++);
    await c.open();
    gate.arm(true);
    assert.equal(await c.askClose(), 'kept', `${then}: it stays`);
    assert.equal(c.state.phase.kind, 'open');
    assert.equal(c.state.closeAsked, 'no_answer');
    gate.arm(false);
    if (then === 'not open') kinds = [err(409, 'not_open')];
    if (then === 'deleted') kinds = [err(404, 'not_found')];
    if (then === 'open') kinds = [json(200, { kinds: [] })];
    await c.closeAnswered();
    if (then === 'no answer, then not open') {
      assert.equal(c.state.closeAsked, 'no_answer', 'no answer again: asked at the next answer');
      assert.equal(c.state.phase.kind, 'open');
      assert.equal(closedLater, 0);
      kinds = [err(409, 'not_open')];
      await c.closeAnswered();
    }
    assert.ok(bodies.length >= 1);
    for (const b of bodies) assert.deepEqual(b, { path: [], open_only: true }, 'open_only: it answers only on an open connection, never signs in');
    if (then === 'open') {
      assert.equal(c.state.phase.kind, 'open');
      assert.equal(c.state.closeAsked, 'still_open');
      assert.equal(closedLater, 0);
      await c.closeAnswered();
      assert.equal(bodies.length, 1, 'settled: not asked again');
    } else {
      assert.equal(c.state.phase.kind, 'idle', `${then}: it went`);
      assert.equal(c.state.closeAsked, null);
      assert.equal(closedLater, 1, 'its documents go');
    }
    assert.equal(seen.filter((s) => s.endsWith('/close')).length, 0, 'no second close');
  }
});

test('a not_open answer to the work after the person\'s close got no answer: the close went through, not said as closed elsewhere', async () => {
  const { client } = fake((m, url) => {
    if (m === 'GET') return json(200, conn(3));
    if (url.endsWith('/open')) return json(200, opened(conn(3)));
    return err(409, 'not_open');
  });
  const gate = closeGate(NO_ANSWER);
  const c = new OpenConnection(client, conn(3), null, gate.outer);
  let closedLater = 0;
  c.onClosed(() => closedLater++);
  await c.open();
  gate.arm(true);
  await c.askClose();
  gate.arm(false);
  await c.work.post(connectionPath('c1', '/list'), { path: [] }).catch(() => undefined);
  assert.equal(c.state.phase.kind, 'idle');
  assert.equal(closedLater, 1);
});

test('the person\'s close lets the connection go only when it is known done or not open: done; not open or deleted (its consoles went with it); the sign-in ended; closed elsewhere nothing is sent', async () => {
  for (const [answer, result] of [
    [() => new Response(null, { status: 204 }), 'done'],
    [() => err(409, 'not_open'), 'done'],
    [() => err(404, 'not_found'), 'done'],
    [() => err(401, 'sign_in_required'), 'let_go'],
  ] as const) {
    const { client, seen } = fake((m, url) => (m === 'GET' ? json(200, conn(3)) : url.endsWith('/open') ? json(200, opened(conn(3))) : answer()));
    const c = new OpenConnection(client, conn(3));
    await c.open();
    assert.equal(await c.askClose(), result, `${result}`);
    assert.equal(c.state.phase.kind, 'idle');
    assert.equal(c.state.closeAsked, null);
    assert.equal(seen.filter((s) => s.endsWith('/close')).length, 1);
  }
  const other = fake((m) => (m === 'GET' ? json(200, conn(4)) : new Response(null, { status: 204 })));
  const d = new OpenConnection(other.client, conn(3));
  await d.open();
  assert.equal(d.state.phase.kind, 'changed');
  assert.equal(await d.askClose(), 'let_go', 'nothing sent: its consoles are closed each as before, never forgotten');
  assert.equal(other.seen.filter((s) => s.endsWith('/close')).length, 0);
});

/** The connection's own requests: the close answered with what the test gives; everything else as the fake program answers. */
function closeAnswer(make: () => ApiError) {
  const state = { on: false };
  const outer = (c: Client): Client => {
    const w = Object.create(c) as Client;
    w.request = async <T>(method: Parameters<Client['request']>[0], path: string, body?: unknown, signal?: AbortSignal): Promise<T> => {
      if (state.on && path.endsWith('/close')) throw make();
      return c.request<T>(method, path, body, signal);
    };
    return w;
  };
  return { outer, arm: (v: boolean) => void (state.on = v) };
}

const closeRefusals = () => [
  new ApiError(500, { code: 'internal_error', message: 'the close failed' }),
  new ApiError(503, { code: DOOR_HOLD, message: '' }),
  new ApiError(401, { code: DOOR_HOLD, message: '' }),
  new ApiError(429, { code: 'too_many_requests', message: 'slow down' }),
  new ApiError(409, { code: 'connection_busy', message: 'busy' }),
];

test('any other answer to the person\'s close (a failure, the panel\'s door holding it, too many requests, another refusal) keeps the connection, its phase and its documents, and says it was refused, with the answer', async () => {
  for (const refusal of closeRefusals()) {
    const { client, seen } = fake((m, url) => (m === 'GET' ? json(200, conn(3)) : url.endsWith('/open') ? json(200, opened(conn(3))) : new Response(null, { status: 204 })));
    const gate = closeAnswer(() => refusal);
    const t = fakeTimers();
    const c = new OpenConnection(client, conn(3), t.timers, gate.outer);
    let closedLater = 0;
    c.onClosed(() => closedLater++);
    await c.open();
    gate.arm(true);
    assert.equal(await c.askClose(), 'kept', `${refusal.status} ${refusal.code}: nothing goes, no console is forgotten`);
    assert.equal(c.state.phase.kind, 'open', 'its phase as it was');
    assert.equal(c.state.closeAsked, 'refused');
    assert.equal(c.state.closeError, refusal, 'the answer itself, for the page to show');
    assert.equal(t.handles.size, 1, 'still checked');
    // A refusal is an answer: nothing is asked about it later.
    const before = seen.length;
    await c.closeAnswered();
    assert.equal(seen.length, before);
    assert.equal(closedLater, 0);
    // Asked again and done.
    gate.arm(false);
    assert.equal(await c.askClose(), 'done');
    assert.equal(c.state.phase.kind, 'idle');
    assert.equal(c.state.closeError, null);
  }
});

test('after a close without an answer, only a read that succeeds says the connection is still open; any other answer decides nothing, and the regular check asks again', async () => {
  for (const refusal of closeRefusals()) {
    let kinds: ApiError[] = [];
    const { client } = fake((m, url) => (m === 'GET' ? json(200, conn(3)) : url.endsWith('/open') ? json(200, opened(conn(3))) : new Response(null, { status: 204 })));
    const gate = closeGate(NO_ANSWER);
    // The program's answers to the question "still open?", as the test gives them.
    const outer = (c: Client): Client => {
      const inner = gate.outer(c);
      const w = Object.create(inner) as Client;
      w.request = async <T>(method: Parameters<Client['request']>[0], path: string, body?: unknown, signal?: AbortSignal): Promise<T> => {
        const next = path.endsWith('/kinds') ? kinds.shift() : undefined;
        if (next) throw next;
        return inner.request<T>(method, path, body, signal);
      };
      return w;
    };
    const t = fakeTimers();
    const c = new OpenConnection(client, conn(3), t.timers, outer);
    let closedLater = 0;
    c.onClosed(() => closedLater++);
    await c.open();
    gate.arm(true);
    assert.equal(await c.askClose(), 'kept');
    gate.arm(false);
    kinds = [refusal];
    await c.closeAnswered();
    assert.equal(c.state.closeAsked, 'no_answer', `${refusal.status} ${refusal.code}: not said as still open`);
    assert.equal(c.state.phase.kind, 'open');
    assert.equal(closedLater, 0);
    // The regular check asks again; now the connection is not open: it went.
    kinds = [new ApiError(409, { code: 'not_open', message: '' })];
    t.fire();
    for (let i = 0; i < 8; i++) await new Promise((r) => setTimeout(r, 0));
    assert.equal(c.state.phase.kind, 'idle', 'asked again at the regular check');
    assert.equal(closedLater, 1);
  }
});

test('an open asked after a close without an answer: later answers belong to the open, not to that close', async () => {
  let workAnswer = () => json(200, { kinds: [] });
  const { client, seen } = fake((m, url) => {
    if (m === 'GET') return json(200, conn(3));
    if (url.endsWith('/open')) return json(200, opened(conn(3)));
    return workAnswer();
  });
  const gate = closeGate(NO_ANSWER);
  const c = new OpenConnection(client, conn(3), null, gate.outer);
  let closedLater = 0;
  c.onClosed(() => closedLater++);
  await c.open();
  gate.arm(true);
  assert.equal(await c.askClose(), 'kept');
  gate.arm(false);
  await c.open();
  assert.equal(c.state.closeAsked, null);
  const kinds = seen.filter((s) => s.endsWith('/kinds')).length;
  await c.closeAnswered();
  assert.equal(seen.filter((s) => s.endsWith('/kinds')).length, kinds, 'nothing is asked about that close any more');
  // A not_open answer now is the open's: said as closed elsewhere, never as the person's close.
  workAnswer = () => err(409, 'not_open');
  await c.work.post(connectionPath('c1', '/list'), { path: [] }).catch(() => undefined);
  for (let i = 0; i < 8; i++) await new Promise((r) => setTimeout(r, 0));
  assert.equal(c.state.phase.kind, 'closed');
  assert.equal(closedLater, 0);
});

test('the answer of an open asked before the person\'s close is dropped when it comes after the close is done', async () => {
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
  for (let i = 0; i < 8; i++) await new Promise((r) => setTimeout(r, 0));
  assert.equal(c.state.phase.kind, 'opening');
  assert.equal(await c.askClose(), 'done');
  release();
  await opening;
  assert.equal(c.state.phase.kind, 'idle', 'the late open is not said');
});

test('the page\'s own close is best-effort: not sent or not answered, it is still let go and nothing is said', async () => {
  for (const code of [NOT_SENT, NO_ANSWER]) {
    const { client } = fake((m, url) => (m === 'GET' ? json(200, conn(3)) : url.endsWith('/open') ? json(200, opened(conn(3))) : new Response(null, { status: 204 })));
    const gate = closeGate(code);
    const c = new OpenConnection(client, conn(3), null, gate.outer);
    await c.open();
    gate.arm(true);
    await c.close();
    assert.equal(c.state.phase.kind, 'idle');
    assert.equal(c.state.closeAsked, null);
  }
});

test('the page\'s gate is outermost: a read that waited for an answer is checked again when it is finally sent', async () => {
  // The order of the wrappers of the work client: the gate (lib/reach.ts),
  // then the statement's wait, then the check (lib/guard.ts). A read sent
  // after a check that passed, and given no answer, waits on the page; the
  // connection is edited elsewhere meanwhile; when the page is answered again
  // the read is sent through the check once more, which stops it. A gate
  // inside the check would send the read again unchecked.
  const { Reach } = await import('./reach.ts');
  let version = 3;
  let reads = 0;
  const { client, seen } = fake((m, url) => {
    if (m === 'GET') return json(200, conn(version));
    if (url.endsWith('/open')) return json(200, opened(conn(3)));
    if (url.endsWith('/read')) {
      reads++;
      if (reads === 1) throw new TypeError('Failed to fetch');
      return json(200, { rows: [] });
    }
    return err(404, 'x');
  });
  let answers = false;
  const reach = new Reach(client, { timers: { now: () => 0, setTimeout: () => 0, clearTimeout: () => undefined }, ask: async () => answers });
  reach.start();
  const c = new OpenConnection(client, conn(3), null, (x) => reach.client(x));
  await c.open();
  const read = c.work.post(connectionPath('c1', '/read'), {}).catch((e: unknown) => e);
  for (let i = 0; i < 8; i++) await new Promise((r) => setImmediate(r));
  assert.equal(reads, 1, 'checked, then sent once, without an answer');
  assert.equal(reach.state.unreached, true);
  assert.equal(reach.state.waiting, 1, 'the read waits on the page');

  version = 4;
  answers = true;
  const checksBefore = seen.filter((s) => s.startsWith('GET')).length;
  await reach.askNow();
  const out = await read;
  assert.ok(out instanceof ApiError && out.code === CHANGED_ELSEWHERE, 'the check sent with the read stopped it');
  assert.equal(reads, 1, 'the read was not sent again');
  assert.equal(seen.filter((s) => s.startsWith('GET')).length, checksBefore + 1, 'one check went with it');
  assert.equal(c.state.phase.kind, 'changed');
  reach.stop();
  c.dispose();
});
