import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ApiError, asideWords, Client, connectionPath, DOOR_HOLD, NO_ANSWER, NOT_SENT, type Env } from './api.ts';
import { DOOR_SENT } from './door.ts';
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

test('a read of the work waiting for a statement of this page is given up when the page leaves, never sent', async () => {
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
  const read = c.work.post(connectionPath('c1', '/list'), { path: [] }).catch((e: unknown) => e);
  for (let i = 0; i < 8; i++) await new Promise((r) => setTimeout(r, 0));
  assert.equal(lists, 1);
  assert.deepEqual(c.statements.state, { running: ['sql-1'], held: true, waiting: 1 }, 'the read waits on the page');

  c.dispose();
  const given = await read;
  assert.ok(given instanceof DOMException && given.name === 'AbortError', 'the page left: the read that waited is given up, as a request the page stopped');
  for (let i = 0; i < 8; i++) await new Promise((r) => setTimeout(r, 0));
  assert.equal(lists, 1, 'never sent again');
  assert.equal(seen.filter((s) => s.endsWith('/list')).length, 1);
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
 * (NOT_SENT: not sent; NO_ANSWER: sent without an answer, and what it may
 * have done, as the client says it of a close: lib/routes.ts, unansweredOf),
 * never reaching the fake program. One flag for every client it wraps (the connection's own and
 * its work client).
 */
function closeGate(code: string) {
  const state = { on: false };
  const outer = (c: Client): Client => {
    const w = Object.create(c) as Client;
    w.request = async <T>(method: Parameters<Client['request']>[0], path: string, body?: unknown, signal?: AbortSignal): Promise<T> => {
      if (state.on && path.endsWith('/close')) throw new ApiError(0, { code, message: '' }, code === NO_ANSWER ? { unanswered: 'done' } : {});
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
  // The door's hold of a close it said it did not pass on (lib/api.ts: unanswered 'nothing').
  new ApiError(503, { code: DOOR_HOLD, message: '' }, { unanswered: 'nothing' }),
  new ApiError(401, { code: DOOR_HOLD, message: '' }, { unanswered: 'nothing' }),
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

test('a close the panel\'s door held after it may have passed it on keeps the connection, says it may have reached the program, and asks the program again', async () => {
  for (const then of ['not open', 'open'] as const) {
    let kinds: ApiError[] = [];
    const held = new ApiError(503, { code: DOOR_HOLD, message: '' }, { unanswered: 'done', doorWords: { en: 'Held.', tr: 'Tutuldu.' } });
    const { client, seen } = fake((m, url) => (m === 'GET' ? json(200, conn(3)) : url.endsWith('/open') ? json(200, opened(conn(3))) : new Response(null, { status: 204 })));
    const gate = closeAnswer(() => held);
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
    assert.equal(await c.askClose(), 'kept', `${then}: it stays`);
    assert.equal(c.state.phase.kind, 'open');
    assert.equal(c.state.closeAsked, 'held', 'never "refused", never "nothing was closed"');
    assert.equal(c.state.closeError, held, 'the hold itself, for the door\'s sentence');
    gate.arm(false);
    // Held again: decides nothing.
    kinds = [held];
    await c.closeAnswered();
    assert.equal(c.state.closeAsked, 'held');
    assert.equal(closedLater, 0);
    kinds = then === 'not open' ? [new ApiError(409, { code: 'not_open', message: '' })] : [];
    t.fire();
    for (let i = 0; i < 8; i++) await new Promise((r) => setTimeout(r, 0));
    if (then === 'not open') {
      assert.equal(c.state.phase.kind, 'idle', 'asked again at the regular check: it went');
      assert.equal(closedLater, 1, 'its documents go');
    } else {
      assert.equal(c.state.closeAsked, 'still_open');
      assert.equal(c.state.closeError, null);
    }
    assert.equal(seen.filter((s) => s.endsWith('/close')).length, 0, 'no second close');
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

// A second close after a close whose outcome is not known may be sent, but
// not sent or refused it settles nothing: the first may have been done. The
// page keeps saying what it said of the first, and still asks the program;
// only an answer settles it.
test('a second close after one whose outcome is not known: not sent or refused, the first stays not known and is still asked about; answered not open, the connection goes', async () => {
  const notPassed = () => new ApiError(503, { code: DOOR_HOLD, message: '' }, { unanswered: 'nothing', doorSent: 'no', doorWords: { en: 'Busy.', tr: 'Meşgul.' } });
  const heldPassed = () => new ApiError(503, { code: DOOR_HOLD, message: '' }, { unanswered: 'done', doorSent: 'yes', doorWords: { en: 'Held.', tr: 'Tutuldu.' } });
  const noAnswer = () => new ApiError(0, { code: NO_ANSWER, message: '' }, { unanswered: 'done' });
  for (const first of [noAnswer, heldPassed]) {
    for (const second of ['not sent', 'held with 0', 'refused', 'not open'] as const) {
      let kinds: ApiError[] = [];
      const { client, seen } = fake((m, url) => (m === 'GET' ? json(200, conn(3)) : url.endsWith('/open') ? json(200, opened(conn(3))) : new Response(null, { status: 204 })));
      let closeErr: ApiError = first();
      const err1 = closeErr;
      let closes = 0;
      const outer = (c: Client): Client => {
        const w = Object.create(c) as Client;
        w.request = async <T>(method: Parameters<Client['request']>[0], path: string, body?: unknown, signal?: AbortSignal): Promise<T> => {
          if (path.endsWith('/close')) {
            closes++;
            throw closeErr;
          }
          const next = path.endsWith('/kinds') ? kinds.shift() : undefined;
          if (next) throw next;
          return c.request<T>(method, path, body, signal);
        };
        return w;
      };
      const t = fakeTimers();
      const c = new OpenConnection(client, conn(3), t.timers, outer);
      let closedLater = 0;
      c.onClosed(() => closedLater++);
      await c.open();
      assert.equal(await c.askClose(), 'kept');
      const said = { closeAsked: c.state.closeAsked, closeError: c.state.closeError };
      assert.ok(said.closeAsked === 'no_answer' || said.closeAsked === 'held');
      closeErr =
        second === 'not sent'
          ? new ApiError(0, { code: NOT_SENT, message: '' })
          : second === 'held with 0'
            ? notPassed()
            : second === 'refused'
              ? new ApiError(500, { code: 'internal_error', message: 'failed' })
              : new ApiError(409, { code: 'not_open', message: '' });
      const label = `${err1.code} then ${second}`;
      const result = await c.askClose();
      if (second === 'not open') {
        assert.equal(result, 'done', `${label}: it goes`);
        assert.equal(c.state.closeAsked, null);
        // Settled: nothing is asked about it any more.
        const before = seen.length;
        await c.closeAnswered();
        assert.equal(seen.length, before);
        continue;
      }
      assert.equal(result, 'kept', label);
      assert.equal(c.state.phase.kind, 'open');
      assert.equal(c.state.closeAsked, said.closeAsked, `${label}: still not known, never "nothing was closed"`);
      assert.equal(c.state.closeError, said.closeError, `${label}: the first close's error`);
      // Still asked: found not open, it goes without a third close.
      kinds = [new ApiError(409, { code: 'not_open', message: '' })];
      t.fire();
      for (let i = 0; i < 8; i++) await new Promise((r) => setTimeout(r, 0));
      assert.equal(c.state.phase.kind, 'idle', `${label}: settled by the question`);
      assert.equal(closedLater, 1);
      assert.equal(closes, 2, `${label}: no third close`);
    }
  }
});

// While a close the person asked for is under way, no answer to the question
// "still open?" decides anything, neither open nor not open: that close's own
// answer decides, or the next question after it. A question asked before a
// second close was sent that finds the connection open after that close
// decides nothing either. So a question can no longer make the connection go
// while a close is under way, for the person to open it again and that
// close's answer to end the new open.
test('while a close the person asked for is under way, no answer to the question decides anything, open or not open; that close\'s answer decides, or the next question after it', async () => {
  const held = () => new ApiError(503, { code: DOOR_HOLD, message: '' }, { unanswered: 'done', doorSent: 'yes', doorWords: { en: 'Held.', tr: 'Tutuldu.' } });
  const notOpen = () => new ApiError(409, { code: 'not_open', message: '' });
  const deleted = () => new ApiError(404, { code: 'not_found', message: '' });
  const tick = async () => {
    for (let i = 0; i < 8; i++) await new Promise((r) => setTimeout(r, 0));
  };
  /** An answer given when the test lets it (an Error is thrown). */
  const later = () => {
    let give: (v: unknown) => void = () => undefined;
    const p = new Promise<unknown>((r) => (give = r));
    return { answer: () => p.then((v) => (v instanceof Error ? Promise.reject(v) : v)), give };
  };
  const make = async () => {
    const answers: { close: Array<() => Promise<unknown>>; kinds: Array<() => Promise<unknown>> } = { close: [], kinds: [] };
    const { client } = fake((m, url) => (m === 'GET' ? json(200, conn(3)) : url.endsWith('/open') ? json(200, opened(conn(3))) : new Response(null, { status: 204 })));
    let closesSent = 0;
    let asked = 0;
    const outer = (inner: Client): Client => {
      const w = Object.create(inner) as Client;
      w.request = async <T>(method: Parameters<Client['request']>[0], path: string, body?: unknown, signal?: AbortSignal): Promise<T> => {
        if (path.endsWith('/close')) closesSent++;
        if (path.endsWith('/kinds')) asked++;
        const next = path.endsWith('/close') ? answers.close.shift() : path.endsWith('/kinds') ? answers.kinds.shift() : undefined;
        if (next) return (await next()) as T;
        return inner.request<T>(method, path, body, signal);
      };
      return w;
    };
    const t = fakeTimers();
    const c = new OpenConnection(client, conn(3), t.timers, outer);
    let closedLater = 0;
    c.onClosed(() => closedLater++);
    await c.open();
    // The first close, held after it may have been passed on: not known.
    answers.close.push(() => Promise.reject(held()));
    assert.equal(await c.askClose(), 'kept');
    assert.equal(c.state.closeAsked, 'held');
    const said = c.state.closeError;
    return { c, t, answers, said, closes: () => closesSent, asked: () => asked, closed: () => closedLater };
  };
  // Asked before the second close, answered open after that close (held with 1) ended: decides nothing.
  {
    const { c, answers, closed } = await make();
    const q = later();
    answers.kinds.push(q.answer);
    const asked = c.closeAnswered();
    await tick();
    answers.close.push(() => Promise.reject(held()));
    assert.equal(await c.askClose(), 'kept');
    q.give({ kinds: [] });
    await asked;
    assert.equal(c.state.closeAsked, 'held', 'an "open" asked before the second close says nothing of now');
    assert.equal(c.state.phase.kind, 'open');
    // The next question decides: not open, it goes, without a third close.
    answers.kinds.push(() => Promise.reject(notOpen()));
    await c.closeAnswered();
    assert.equal(c.state.phase.kind, 'idle');
    assert.equal(closed(), 1);
  }
  // Answered open while the second close is still under way: decides nothing; a question after it does.
  {
    const { c, answers, closed } = await make();
    const q = later();
    answers.kinds.push(q.answer);
    const asked = c.closeAnswered();
    await tick();
    const g = later();
    answers.close.push(g.answer);
    const second = c.askClose();
    await tick();
    q.give({ kinds: [] });
    await asked;
    assert.equal(c.state.phase.kind, 'closing', 'nothing said while a close is under way');
    assert.equal(c.state.closeAsked, null);
    g.give(held());
    assert.equal(await second, 'kept');
    assert.equal(c.state.closeAsked, 'held', 'the second close, not known');
    // A question asked after the second close that finds it open: the program has it open.
    answers.kinds.push(() => Promise.resolve({ kinds: [] }));
    await c.closeAnswered();
    assert.equal(c.state.closeAsked, 'still_open');
    assert.equal(closed(), 0);
  }
  // While the second close is under way, nothing is asked at all.
  {
    const { c, t, answers, asked } = await make();
    const g = later();
    answers.close.push(g.answer);
    const second = c.askClose();
    await tick();
    const before = asked();
    await c.closeAnswered();
    t.fire();
    await tick();
    assert.equal(asked(), before, 'not asked while a close is under way');
    g.give(held());
    assert.equal(await second, 'kept');
    assert.equal(c.state.closeAsked, 'held');
  }
  // Found not open (or deleted) while the second close is under way: nothing goes; that close's answer decides.
  for (const gone of [notOpen, deleted]) {
    for (const then of ['refused', 'held with 0', 'done'] as const) {
      const label = `${gone().status} then ${then}`;
      const { c, t, answers, said, closed, closes } = await make();
      const q = later();
      answers.kinds.push(q.answer);
      const asked = c.closeAnswered();
      await tick();
      const g = later();
      answers.close.push(g.answer);
      const second = c.askClose();
      await tick();
      q.give(gone());
      await asked;
      // The connection does not go: it cannot be opened again under the close's answer.
      assert.equal(c.state.phase.kind, 'closing', `${label}: nothing goes while the close is under way`);
      assert.equal(closed(), 0, `${label}: its documents stay`);
      if (then === 'done') {
        g.give({});
        assert.equal(await second, 'done', `${label}: the second close is done`);
        assert.equal(c.state.phase.kind, 'idle');
        assert.equal(c.state.closeAsked, null);
        assert.equal(closed(), 0, `${label}: done once, by the close's own answer`);
        // Settled: nothing is asked about it any more.
        t.fire();
        await c.closeAnswered();
        await tick();
        assert.equal(closed(), 0);
        assert.equal(closes(), 2);
        continue;
      }
      g.give(then === 'refused' ? new ApiError(500, { code: 'internal_error', message: 'failed' }) : new ApiError(503, { code: DOOR_HOLD, message: '' }, { unanswered: 'nothing', doorSent: 'no' }));
      assert.equal(await second, 'kept', label);
      assert.equal(c.state.phase.kind, 'open', `${label}: as it was`);
      assert.equal(c.state.closeAsked, 'held', `${label}: still not known, as said before`);
      assert.equal(c.state.closeError, said, `${label}: the first close's hold`);
      assert.equal(closed(), 0);
      // The next question takes it away, without a third close.
      answers.kinds.push(() => Promise.reject(gone()));
      t.fire();
      await tick();
      assert.equal((c.state.phase as ConnPhase).kind, 'idle', `${label}: settled by the next question`);
      assert.equal(closed(), 1, `${label}: its documents go, once`);
      assert.equal(closes(), 2, `${label}: no third close`);
    }
  }
});

// A close whose outcome is not known is asked about at the regular check in
// every phase, not only while open: also after a close sent from a failed
// open; the check stops when it is settled.
test('a close whose outcome is not known is asked about at the regular check whatever the phase; the check stops when it is settled', async () => {
  for (const answer of [() => new ApiError(0, { code: NO_ANSWER, message: '' }, { unanswered: 'done' }), () => new ApiError(503, { code: DOOR_HOLD, message: '' }, { unanswered: 'done', doorSent: 'yes' })]) {
    let kinds: ApiError[] = [];
    let asked = 0;
    const { client } = fake((m) => (m === 'GET' ? json(200, conn(3)) : err(422, 'sign_in_refused')));
    const outer = (inner: Client): Client => {
      const w = Object.create(inner) as Client;
      w.request = async <T>(method: Parameters<Client['request']>[0], path: string, body?: unknown, signal?: AbortSignal): Promise<T> => {
        if (path.endsWith('/close')) throw answer();
        if (path.endsWith('/kinds')) {
          asked++;
          const next = kinds.shift();
          if (next) throw next;
        }
        return inner.request<T>(method, path, body, signal);
      };
      return w;
    };
    const t = fakeTimers();
    const c = new OpenConnection(client, conn(3), t.timers, outer);
    let closedLater = 0;
    c.onClosed(() => closedLater++);
    await c.open();
    assert.equal(c.state.phase.kind, 'failed');
    assert.equal(t.handles.size, 0, 'no regular check on a failed open');
    assert.equal(await c.askClose(), 'kept');
    assert.equal(c.state.phase.kind, 'failed', 'as it was');
    assert.ok(c.state.closeAsked === 'no_answer' || c.state.closeAsked === 'held');
    assert.equal(t.handles.size, 1, 'the regular check runs while the close is not known');
    // Asked at the check: no answer decides nothing, the check goes on.
    kinds = [new ApiError(0, { code: NO_ANSWER, message: '' })];
    t.fire();
    for (let i = 0; i < 8; i++) await new Promise((r) => setTimeout(r, 0));
    assert.equal(asked, 1, 'asked in the failed phase');
    assert.equal(t.handles.size, 1);
    // Asked again: not open, it goes, and the check stops.
    kinds = [new ApiError(409, { code: 'not_open', message: '' })];
    t.fire();
    for (let i = 0; i < 8; i++) await new Promise((r) => setTimeout(r, 0));
    assert.equal(asked, 2);
    assert.equal(c.state.phase.kind, 'idle');
    assert.equal(closedLater, 1);
    assert.equal(t.handles.size, 0, 'settled: the check stops');
  }
});

// The page left a connection (dispose) while its close was on its way: the
// close's late answer (none, or a hold after it may have passed it on) starts
// no regular check again, and nothing is asked any more.
test('after the page left a connection, a late answer to its close starts no check and asks nothing', async () => {
  for (const answer of [() => new ApiError(0, { code: NO_ANSWER, message: '' }, { unanswered: 'done' }), () => new ApiError(503, { code: DOOR_HOLD, message: '' }, { unanswered: 'done', doorSent: 'yes' })]) {
    let asked = 0;
    let give: () => void = () => undefined;
    const out = new Promise<void>((r) => (give = r));
    const { client } = fake((m, url) => (m === 'GET' ? json(200, conn(3)) : url.endsWith('/open') ? json(200, opened(conn(3))) : json(200, { kinds: [] })));
    const outer = (inner: Client): Client => {
      const w = Object.create(inner) as Client;
      w.request = async <T>(method: Parameters<Client['request']>[0], path: string, body?: unknown, signal?: AbortSignal): Promise<T> => {
        if (path.endsWith('/close')) {
          await out;
          throw answer();
        }
        if (path.endsWith('/kinds')) asked++;
        return inner.request<T>(method, path, body, signal);
      };
      return w;
    };
    const t = fakeTimers();
    // Every timer ever started, kept even when cleared: fired below, one started after the page left would ask.
    const started: Array<() => void> = [];
    const timers: ConnTimers = { ...t.timers, setInterval: (fn, ms) => (started.push(fn), t.timers.setInterval(fn, ms)) };
    const c = new OpenConnection(client, conn(3), timers, outer);
    await c.open();
    assert.equal(t.handles.size, 1, 'checked while open');
    const closing = c.askClose();
    await new Promise((r) => setTimeout(r, 0));
    c.dispose();
    assert.equal(t.handles.size, 0, 'the page left it: no check');
    const before = started.length;
    give();
    assert.equal(await closing, 'kept');
    assert.equal(t.handles.size, 0, 'the late answer starts no check');
    assert.equal(started.length, before, 'no timer started after the page left');
    await c.closeAnswered();
    // Fire every timer ever started, the one of the open connection included: none asks.
    for (const fire of started) fire();
    for (let i = 0; i < 8; i++) await new Promise((r) => setTimeout(r, 0));
    assert.equal(asked, 0, 'nothing is asked');
  }
});

// After the page left a connection, a screen's request already on its way that
// is answered not_open makes the connection read nothing and change nothing,
// a check asks nothing (and lets no request through), and a read that waited
// for a statement of this page is given up, never sent.
test('after the page left a connection, it asks nothing of its own: no reading after a late not_open, no check; a waiting read is given up', async () => {
  let release: () => void = () => undefined;
  const late = new Promise<void>((r) => (release = r));
  let left = false;
  const after: string[] = [];
  let lists = 0;
  const { client } = fake(async (m, url) => {
    if (left) after.push(`${m} ${url}`);
    if (m === 'GET' && !url.endsWith('/activity')) return json(200, conn(3));
    if (url.endsWith('/open')) return json(200, opened(conn(3)));
    if (url.endsWith('/kinds')) {
      await late;
      return err(409, 'not_open');
    }
    if (url.endsWith('/activity')) {
      lists++;
      return json(409, { error: { code: 'connection_busy', message: '', details: ['console'] } });
    }
    return json(200, {});
  });
  const t = fakeTimers();
  const c = new OpenConnection(client, conn(3), t.timers);
  await c.open();
  const work = c.work.post(connectionPath('c1', '/kinds'), { path: [] }).catch(() => undefined);
  // A read refused because a statement of this page runs waits on the page: a GET, which the guarded client does not check first.
  c.statements.mark('sql-1', true);
  const waiting = c.work.get(connectionPath('c1', '/activity')).catch((e: unknown) => e);
  for (let i = 0; i < 8; i++) await new Promise((r) => setTimeout(r, 0));
  assert.equal(c.statements.state.waiting, 1, 'the read waits');
  const listsBefore = lists;
  const phase = c.state.phase;
  c.dispose();
  left = true;
  release();
  await work;
  const given = await waiting;
  assert.ok(given instanceof DOMException && given.name === 'AbortError', 'the waiting read is given up');
  const checked = await c.check().catch((e: unknown) => e);
  assert.ok(checked instanceof DOMException && checked.name === 'AbortError', 'a check after the page left sends nothing');
  for (let i = 0; i < 8; i++) await new Promise((r) => setTimeout(r, 0));
  assert.deepEqual(after.filter((x) => !x.endsWith('/kinds')), [], 'nothing of its own is sent after the page left');
  assert.equal(lists, listsBefore, 'the waiting read was never sent');
  assert.equal(c.state.phase, phase, 'its state does not change');
  assert.equal(t.handles.size, 0, 'no check started');
});

// A check on its way when the page left gives up the request that waited for
// it, whatever it finds: the request is not sent.
test('a check on its way when the page left gives up the request that waited for it', async () => {
  let release: () => void = () => undefined;
  let reading = false;
  let lists = 0;
  const { client } = fake(async (m, url) => {
    if (m === 'GET') {
      if (reading) await new Promise<void>((r) => (release = r));
      return json(200, conn(3));
    }
    if (url.endsWith('/open')) return json(200, opened(conn(3)));
    if (url.endsWith('/list')) lists++;
    return json(200, { objects: [], more: false });
  });
  const c = new OpenConnection(client, conn(3), fakeTimers().timers);
  await c.open();
  reading = true;
  const read = c.work.post(connectionPath('c1', '/list'), { path: [] }).catch((e: unknown) => e);
  for (let i = 0; i < 8; i++) await new Promise((r) => setTimeout(r, 0));
  c.dispose();
  release();
  const out = await read;
  assert.ok(out instanceof DOMException && out.name === 'AbortError', 'given up');
  assert.equal(lists, 0, 'the request that waited for the check is not sent');
});

// The screens keep a connection's open documents mounted through a close
// under way (app/Shell.tsx): the closing phase carries the very phase it came
// from, and a close that did not close gives that same phase back.
test('a close under way carries the phase it came from; a close that did not close gives back the very same phase', async () => {
  for (const answer of [() => new ApiError(500, { code: 'internal_error', message: 'failed' }), () => new ApiError(0, { code: NO_ANSWER, message: '' })]) {
    const { client } = fake((m, url) => (m === 'GET' ? json(200, conn(3)) : url.endsWith('/open') ? json(200, opened(conn(3))) : new Response(null, { status: 204 })));
    let release: () => void = () => undefined;
    const out = new Promise<void>((r) => (release = r));
    const outer = (inner: Client): Client => {
      const w = Object.create(inner) as Client;
      w.request = async <T>(method: Parameters<Client['request']>[0], path: string, body?: unknown, signal?: AbortSignal): Promise<T> => {
        if (path.endsWith('/close')) {
          await out;
          throw answer();
        }
        return inner.request<T>(method, path, body, signal);
      };
      return w;
    };
    const c = new OpenConnection(client, conn(3), fakeTimers().timers, outer);
    await c.open();
    const was = c.state.phase;
    assert.equal(was.kind, 'open');
    const closing = c.askClose();
    await new Promise((r) => setTimeout(r, 0));
    const during = c.state.phase;
    assert.equal(during.kind, 'closing');
    assert.equal(during.kind === 'closing' ? during.was : null, was, 'the very phase it came from');
    release();
    assert.equal(await closing, 'kept');
    assert.equal(c.state.phase, was, 'given back, the same object: nothing standing on it is made anew');
  }
});

// From the door's header, through the client, to what a close ends as.
test('the door\'s header decides through the client what a held connection close ends as: 1 and none not known (the door\'s sentence beside it only with 1), 0 refused', async () => {
  for (const header of ['1', null, '0'] as const) {
    const { client } = fake((m, url) => {
      if (m === 'GET') return json(200, conn(3));
      if (url.endsWith('/open')) return json(200, opened(conn(3)));
      if (url.endsWith('/close'))
        return new Response(JSON.stringify({ error: { code: 'DBM_NOT_ANSWERING', message: 'Held.', message_tr: 'Tutuldu.' } }), {
          status: 503,
          headers: { 'Content-Type': 'application/json', 'X-CelikPanel-Door': '1', 'Retry-After': '5', ...(header === null ? {} : { [DOOR_SENT]: header }) },
        });
      return new Response(null, { status: 204 });
    });
    const c = new OpenConnection(client, conn(3), null);
    await c.open();
    assert.equal(await c.askClose(), 'kept');
    if (header === '0') {
      assert.equal(c.state.closeAsked, 'refused', 'not passed on: nothing was closed');
      assert.equal(asideWords(c.state.closeError), null);
    } else {
      assert.equal(c.state.closeAsked, 'held', `${header}: it may have been done`);
      assert.deepEqual(asideWords(c.state.closeError), header === '1' ? { en: 'Held.', tr: 'Tutuldu.' } : null);
    }
    c.dispose();
  }
});
