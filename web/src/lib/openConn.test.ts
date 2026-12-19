import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ApiError, asideWords, Client, connectionPath, DOOR_HOLD, NO_ANSWER, NOT_SENT, type Env } from './api.ts';
import { DOOR_SENT } from './door.ts';
import { CHANGED_ELSEWHERE } from './guard.ts';
import { CHECK_MS, elsewhere, fixedByEdit, offersOpen, offersOpenOn, OpenConnection, stateWords, type ConnPhase, type ConnTimers } from './openConn.ts';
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

test('after a close without an answer, only a read that succeeds (or is refused as busy: below) says the connection is still open; any other answer decides nothing, and the regular check asks again', async () => {
  for (const refusal of closeRefusals().filter((r) => r.code !== 'connection_busy')) {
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

/** The door's hold of a request, with its header ('1', '0', or none). */
const doorHeld = (header: '1' | '0' | null) =>
  new Response(JSON.stringify({ error: { code: 'DBM_NOT_ANSWERING', message: 'Held.', message_tr: 'Tutuldu.' } }), {
    status: 503,
    headers: { 'Content-Type': 'application/json', 'X-CelikPanel-Door': '1', 'Retry-After': '5', ...(header === null ? {} : { [DOOR_SENT]: header }) },
  });

test('an open whose outcome is not known (no answer, held with 1 or unsaid) is said so, with Open again; held with 0, not sent and every answered refusal stay as they were; a close from it is sent', async () => {
  const { openUnknown } = await import('./openConn.ts');
  const { explain } = await import('./explain.ts');
  const cases: Array<[string, () => Response | Promise<Response>, boolean]> = [
    ['no answer', () => Promise.reject(new TypeError('Failed to fetch')), true],
    ['held with 1', () => doorHeld('1'), true],
    ['held unsaid', () => doorHeld(null), true],
    ['held with 0', () => doorHeld('0'), false],
    ['refused', () => err(422, 'sign_in_refused'), false],
    ['failed', () => err(500, 'internal_error'), false],
  ];
  for (const [what, answer, unknown] of cases) {
    const { client, seen } = fake((m, url) => (m === 'GET' ? json(200, conn(3)) : url.endsWith('/open') ? answer() : new Response(null, { status: 204 })));
    const c = new OpenConnection(client, conn(3), null);
    await c.open();
    const phase = c.state.phase;
    assert.equal(phase.kind, 'failed', what);
    assert.equal(openUnknown(phase), unknown, what);
    if (phase.kind === 'failed') {
      const said = explain(phase.error, { open: true });
      if (unknown) assert.match(said.title, /\.open\.title$/, `${what}: the open's own words`);
      else assert.doesNotMatch(said.title, /\.open\.title$/, `${what}: as before`);
    }
    // A close asked from it is sent.
    assert.equal(c.sendsClose(), true, what);
    assert.equal(await c.askClose(), 'done', what);
    assert.equal(seen.filter((s) => s.endsWith('/close')).length, 1, `${what}: the close is sent`);
    c.dispose();
  }
  // Not sent (the page's gate while it gets no answer): as before.
  const gate = (inner: Client): Client => {
    const w = Object.create(inner) as Client;
    w.request = async <T>(method: Parameters<Client['request']>[0], path: string, body?: unknown, signal?: AbortSignal): Promise<T> => {
      if (path.endsWith('/open')) throw new ApiError(0, { code: NOT_SENT, message: '' });
      return inner.request<T>(method, path, body, signal);
    };
    return w;
  };
  const { client } = fake((m) => (m === 'GET' ? json(200, conn(3)) : new Response(null, { status: 204 })));
  const c = new OpenConnection(client, conn(3), null, gate);
  await c.open();
  assert.equal(c.state.phase.kind, 'failed');
  assert.equal(openUnknown(c.state.phase), false, 'not sent: as before');
  c.dispose();
});

test('after a close of unknown outcome, a request that could sign in is not sent before the close is settled: not open, it is given up and the connection goes; open, it goes on; nothing decided, it fails in place unsent', async () => {
  const { CLOSE_UNKNOWN } = await import('./guard.ts');
  for (const then of ['not open', 'open', 'no answer', 'held'] as const) {
    let kinds: () => Response | Promise<Response> = () => Promise.reject(new TypeError('Failed to fetch'));
    let kindsAsked = 0;
    const { client, seen } = fake((m, url) => {
      if (m === 'GET') return json(200, conn(3));
      if (url.endsWith('/open')) return json(200, opened(conn(3)));
      if (url.endsWith('/kinds')) {
        kindsAsked++;
        return kinds();
      }
      return json(200, { objects: [], more: false });
    });
    const gate = closeGate(NO_ANSWER);
    const c = new OpenConnection(client, conn(3), null, gate.outer);
    let closedLater = 0;
    c.onClosed(() => closedLater++);
    await c.open();
    gate.arm(true);
    assert.equal(await c.askClose(), 'kept');
    gate.arm(false);
    if (then === 'not open') kinds = () => err(409, 'not_open');
    if (then === 'open') kinds = () => json(200, { kinds: [] });
    if (then === 'held') kinds = () => doorHeld('1');
    seen.length = 0;
    const out = await c.work.post(connectionPath('c1', '/list'), { path: [] }).then(
      () => 'sent' as const,
      (e: unknown) => e,
    );
    assert.equal(kindsAsked, 1, `${then}: the close is asked about first, once`);
    if (then === 'not open') {
      assert.ok(out instanceof DOMException && out.name === 'AbortError', 'given up as a request the page stopped');
      assert.equal(c.state.phase.kind, 'idle', 'the connection went');
      assert.equal(closedLater, 1);
      assert.ok(!seen.some((s) => s.endsWith('/list')), 'nothing signed in');
    } else if (then === 'open') {
      assert.equal(out, 'sent');
      assert.equal(c.state.closeAsked, 'still_open');
      assert.deepEqual(seen.slice(-2), ['GET /api/v1/connections/c1', 'POST /api/v1/connections/c1/list'], 'then the usual check, then the request');
    } else {
      assert.ok(out instanceof ApiError && out.code === CLOSE_UNKNOWN, `${then}: fails in place with the page's own words`);
      assert.ok(!seen.some((s) => s.endsWith('/list') || s.startsWith('GET ')), `${then}: neither the check nor the request was sent`);
      assert.equal(c.state.phase.kind, 'open', `${then}: nothing decided`);
      assert.equal(closedLater, 0);
    }
    assert.equal(seen.filter((s) => s.endsWith('/close')).length, 0, 'no second close');
    c.dispose();
  }
  // A read the page makes by itself (open_only) is not held: it goes, and never signs in.
  {
    let kindsAsked = 0;
    const { client, seen } = fake((m, url) => {
      if (m === 'GET') return json(200, conn(3));
      if (url.endsWith('/open')) return json(200, opened(conn(3)));
      if (url.endsWith('/kinds')) {
        kindsAsked++;
        return Promise.reject(new TypeError('Failed to fetch'));
      }
      return json(200, { objects: [], more: false });
    });
    const gate = closeGate(NO_ANSWER);
    const c = new OpenConnection(client, conn(3), null, gate.outer);
    await c.open();
    gate.arm(true);
    await c.askClose();
    gate.arm(false);
    await c.work.post(connectionPath('c1', '/list'), { path: [], open_only: true });
    assert.equal(kindsAsked, 0, 'not held by the close');
    assert.ok(seen.includes('POST /api/v1/connections/c1/list'));
    c.dispose();
  }
  // Two requests at once: one question, both wait for it.
  {
    let release: () => void = () => undefined;
    let kindsAsked = 0;
    const { client, seen } = fake((m, url) => {
      if (m === 'GET') return json(200, conn(3));
      if (url.endsWith('/open')) return json(200, opened(conn(3)));
      if (url.endsWith('/kinds')) {
        kindsAsked++;
        return new Promise<Response>((r) => (release = () => r(err(409, 'not_open'))));
      }
      return json(200, { objects: [], more: false });
    });
    const gate = closeGate(NO_ANSWER);
    const c = new OpenConnection(client, conn(3), null, gate.outer);
    await c.open();
    gate.arm(true);
    await c.askClose();
    gate.arm(false);
    const a = c.work.post(connectionPath('c1', '/list'), { path: [] }).catch((e: unknown) => e);
    const b = c.work.post(connectionPath('c1', '/describe'), {}).catch((e: unknown) => e);
    for (let i = 0; i < 5; i++) await new Promise((r) => setImmediate(r));
    assert.equal(kindsAsked, 1, 'one question on its way, shared');
    release();
    for (const out of [await a, await b]) assert.ok(out instanceof DOMException && out.name === 'AbortError');
    assert.ok(!seen.some((s) => s.endsWith('/list') || s.endsWith('/describe')), 'neither was sent');
    c.dispose();
  }
});

test('a console this page may have made without knowing it is forgotten only when the connection is known not open on the program: a close known done, or an answer that it was closed, changed or deleted elsewhere', async () => {
  const { heldByUnseen } = await import('./statementWait.ts');
  const busyAnswer = () => json(409, { error: { code: 'connection_busy', message: '', details: ['console'] } });
  // forgotten: true where the connection is known not open on the program after the way; false where it may still be open there.
  const ways = [
    ['close done', true],
    ['close found done later', true],
    ['closed elsewhere', true],
    ['changed elsewhere', true],
    ['deleted elsewhere', true],
    ['the page\'s own close answered done', true],
    ['the page\'s own close answered not open', true],
    ['the page\'s own close not answered', false],
    ['the page\'s own close not sent', false],
    ['a failed open', false],
    ['a new open of the open connection', false],
  ] as const;
  for (const [how, forgotten] of ways) {
    let kinds: () => Response | Promise<Response> = () => Promise.reject(new TypeError('Failed to fetch'));
    let stored: () => Response = () => json(200, conn(3));
    let openAnswer: () => Response = () => json(200, opened(conn(3)));
    let closeAnswer: () => Response = () => new Response(null, { status: 204 });
    let work: () => Response = busyAnswer;
    const { client } = fake((m, url) => {
      if (m === 'GET') return stored();
      if (url.endsWith('/open')) return openAnswer();
      if (url.endsWith('/kinds')) return kinds();
      if (url.endsWith('/close')) return closeAnswer();
      return work();
    });
    const gate = closeGate(how === 'the page\'s own close not sent' ? NOT_SENT : NO_ANSWER);
    const c = new OpenConnection(client, conn(3), null, gate.outer);
    await c.open();
    c.statements.madeUnseen();
    const before = await c.work.post(connectionPath('c1', '/list'), { path: [] }).catch((e: unknown) => e);
    assert.equal(heldByUnseen(before), true, `${how}: remembered before`);
    if (how === 'close done') assert.equal(await c.askClose(), 'done');
    else if (how === 'close found done later') {
      gate.arm(true);
      await c.askClose();
      gate.arm(false);
      kinds = () => err(409, 'not_open');
      assert.equal(await c.closeAnswered(), 'gone');
    } else if (how === 'closed elsewhere') {
      work = () => err(409, 'not_open');
      await c.work.post(connectionPath('c1', '/list'), { path: [] }).catch(() => undefined);
      assert.equal(c.state.phase.kind, 'closed');
    } else if (how === 'changed elsewhere' || how === 'deleted elsewhere') {
      stored = how === 'changed elsewhere' ? () => json(200, conn(4)) : () => err(404, 'not_found');
      await c.check().catch(() => undefined);
      assert.equal(c.state.phase.kind, how === 'changed elsewhere' ? 'changed' : 'gone');
      stored = () => json(200, conn(3));
    } else if (how === 'a failed open') {
      openAnswer = () => err(422, 'sign_in_refused');
      await c.open();
      assert.equal(c.state.phase.kind, 'failed');
      openAnswer = () => json(200, opened(conn(3)));
    } else if (how.startsWith('the page\'s own close')) {
      if (how === 'the page\'s own close answered not open') closeAnswer = () => err(409, 'not_open');
      gate.arm(how === 'the page\'s own close not answered' || how === 'the page\'s own close not sent');
      await c.close();
      gate.arm(false);
      assert.equal(c.state.phase.kind, 'idle', `${how}: let go here all the same`);
    }
    // Open (again, or a second time: an open of a connection already open answers the open work that is there).
    await c.open();
    assert.equal(c.state.phase.kind, 'open');
    work = busyAnswer;
    const after = await c.work.post(connectionPath('c1', '/list'), { path: [] }).catch((e: unknown) => e);
    assert.equal(heldByUnseen(after), !forgotten, `${how}: ${forgotten ? 'forgotten' : 'still remembered'}`);
    c.dispose();
  }
  // A close that did not close (not sent, unknown) forgets nothing: the connection may still be open.
  for (const code of [NOT_SENT, NO_ANSWER]) {
    const { client } = fake((m, url) => (m === 'GET' ? json(200, conn(3)) : url.endsWith('/open') ? json(200, opened(conn(3))) : busyAnswer()));
    const gate = closeGate(code);
    const c = new OpenConnection(client, conn(3), null, gate.outer);
    await c.open();
    c.statements.madeUnseen();
    gate.arm(true);
    assert.equal(await c.askClose(), 'kept');
    gate.arm(false);
    const still = await c.work.post(connectionPath('c1', '/list'), { path: [], open_only: true }).catch((e: unknown) => e);
    assert.equal(heldByUnseen(still), true, `${code}: still remembered`);
    c.dispose();
  }
});

/**
 * A connection open on c1 whose first close of the person got no answer, with
 * a request of its work waiting on the question about that close: the
 * question's answer is given by the test (give), the next close's answer is set
 * by closeWith (an error thrown before the fake program, or null to let it
 * answer 204), and a later question answers at once with what nextKinds says.
 */
async function waitingOnQuestion() {
  let give: (r: Response) => void = () => undefined;
  let nextKinds: (() => Response) | null = null;
  let kindsAsked = 0;
  const { client, seen } = fake((m, url) => {
    if (m === 'GET') return json(200, conn(3));
    if (url.endsWith('/open')) return json(200, opened(conn(3)));
    if (url.endsWith('/kinds')) {
      kindsAsked++;
      if (nextKinds) return nextKinds();
      return new Promise<Response>((r) => (give = r));
    }
    if (url.endsWith('/close')) return new Response(null, { status: 204 });
    return json(200, { objects: [], more: false });
  });
  let closeWith: ApiError | null = new ApiError(0, { code: NO_ANSWER, message: '' }, { unanswered: 'done' });
  const outer = (inner: Client): Client => {
    const w = Object.create(inner) as Client;
    w.request = async <T>(method: Parameters<Client['request']>[0], path: string, body?: unknown, signal?: AbortSignal): Promise<T> => {
      if (path.endsWith('/close') && closeWith) throw closeWith;
      return inner.request<T>(method, path, body, signal);
    };
    return w;
  };
  const c = new OpenConnection(client, conn(3), null, outer);
  await c.open();
  assert.equal(await c.askClose(), 'kept', 'the first close got no answer');
  seen.length = 0;
  const waiting = c.work.post(connectionPath('c1', '/list'), { path: [] }).then(
    () => 'sent' as const,
    (e: unknown) => e,
  );
  for (let i = 0; i < 5; i++) await new Promise((r) => setImmediate(r));
  assert.equal(kindsAsked, 1, 'the request waits on the question');
  return {
    c,
    seen,
    waiting,
    give: (r: Response) => give(r),
    kindsAsked: () => kindsAsked,
    closeWith: (e: ApiError | null) => void (closeWith = e),
    nextKinds: (f: () => Response) => void (nextKinds = f),
  };
}

const listSent = (seen: string[]) => seen.some((s) => s.endsWith('/list'));

test('a question about a close asked before a later close was sent, answered open, does not let a waiting request through: it fails in place unsent, and the next request asks again', async () => {
  const { CLOSE_UNKNOWN } = await import('./guard.ts');
  for (const later of ['not known', 'not sent'] as const) {
    const w = await waitingOnQuestion();
    // A second close of the person is sent, and ends before the question's answer comes.
    w.closeWith(later === 'not known' ? new ApiError(0, { code: NO_ANSWER, message: '' }, { unanswered: 'done' }) : new ApiError(0, { code: NOT_SENT, message: '' }));
    assert.equal(await w.c.askClose(), 'kept', `${later}: the second close settled nothing`);
    w.give(json(200, { kinds: [] }));
    const out = await w.waiting;
    assert.ok(out instanceof ApiError && out.code === CLOSE_UNKNOWN, `${later}: open, asked before that close, says nothing of now`);
    assert.ok(!listSent(w.seen) && !w.seen.some((s) => s.startsWith('GET ')), `${later}: neither the check nor the request was sent`);
    assert.notEqual(w.c.state.closeAsked, 'still_open', `${later}: not said open`);
    // The next request asks again; answered open now, it goes.
    w.nextKinds(() => json(200, { kinds: [] }));
    const next = await w.c.work.post(connectionPath('c1', '/list'), { path: [] }).then(() => 'sent' as const, (e: unknown) => e);
    assert.equal(w.kindsAsked(), 2, `${later}: asked again`);
    assert.equal(next, 'sent', `${later}: asked after the later close, open lets it through`);
    w.c.dispose();
  }
});

test('a waiting request whose question decided nothing because the connection went meanwhile by another way is given up, not said as a close not known', async () => {
  const { CLOSE_UNKNOWN } = await import('./guard.ts');
  for (const how of ['the person\'s close answered', 'the page\'s own close'] as const) {
    for (const answer of ['open', 'no answer'] as const) {
      const w = await waitingOnQuestion();
      if (how === 'the person\'s close answered') {
        w.closeWith(null);
        assert.equal(await w.c.askClose(), 'done');
      } else await w.c.close();
      assert.equal(w.c.state.phase.kind, 'idle', `${how}: the connection went`);
      if (answer === 'open') w.give(json(200, { kinds: [] }));
      else w.give(doorHeld('1'));
      const out = await w.waiting;
      assert.ok(out instanceof DOMException && out.name === 'AbortError', `${how}, ${answer}: given up as a request the page stopped`);
      assert.ok(!(out instanceof ApiError && out.code === CLOSE_UNKNOWN));
      assert.ok(!listSent(w.seen), `${how}, ${answer}: not sent`);
      w.c.dispose();
    }
  }
});

test('the page leaving while a waiting request\'s question is on its way gives the request up when the question comes back, whatever it found', async () => {
  for (const answer of ['open', 'not open', 'no answer'] as const) {
    const w = await waitingOnQuestion();
    w.c.dispose();
    w.give(answer === 'open' ? json(200, { kinds: [] }) : answer === 'not open' ? err(409, 'not_open') : doorHeld('1'));
    const out = await w.waiting;
    assert.ok(out instanceof DOMException && out.name === 'AbortError', `${answer}: given up`);
    assert.ok(!listSent(w.seen) && !w.seen.some((s) => s.startsWith('GET ')), `${answer}: nothing sent`);
  }
});

/**
 * A connection open on c1 behind the page's real gate (lib/reach.ts), whose
 * close of the person got no answer; answers came again since. The program
 * answers while up; down, every request gets no answer, and so does the page's
 * own question. holdKinds: the question about the close waits until let go,
 * then gets no answer.
 */
async function behindGate(holdKinds = false) {
  const { Reach } = await import('./reach.ts');
  const state = { up: true };
  const seen: string[] = [];
  let letKindsGo: () => void = () => undefined;
  const env: Env = {
    fetch: async (url, init) => {
      const m = init.method ?? 'GET';
      seen.push(`${m} ${url}`);
      if (url.endsWith('/close')) throw new TypeError('Failed to fetch');
      if (url.endsWith('/kinds') && holdKinds) {
        await new Promise<void>((r) => (letKindsGo = r));
        throw new TypeError('Failed to fetch');
      }
      if (!state.up) throw new TypeError('Failed to fetch');
      if (m === 'GET') return json(200, conn(3));
      if (url.endsWith('/open')) return json(200, opened(conn(3)));
      if (url.endsWith('/kinds')) return json(200, { kinds: [] });
      return json(200, { ok: true });
    },
    storage: null,
  };
  const base = new Client(env);
  const reach = new Reach(base, { timers: { now: () => 0, setTimeout: () => 0, clearTimeout: () => undefined }, ask: async () => state.up });
  reach.start();
  const c = new OpenConnection(base, conn(3), null, (x) => reach.client(x));
  await c.open();
  assert.equal(await c.askClose(), 'kept', 'the close got no answer');
  await reach.askNow();
  assert.equal(reach.state.unreached, false, 'answers came again');
  seen.length = 0;
  return { c, reach, seen, state, letKindsGo: () => letKindsGo() };
}

const ticks = async () => {
  for (let i = 0; i < 10; i++) await new Promise((r) => setImmediate(r));
};

test('after a close of unknown outcome, a change asked while the page stops getting answers fails in place at once and is never sent later by itself', async () => {
  const { CLOSE_UNKNOWN } = await import('./guard.ts');
  const { c, reach, seen, state } = await behindGate();
  state.up = false;
  let settled = 'pending' as unknown;
  void c.work.post(connectionPath('c1', '/tables/run'), { plan: 'p1' }).then(
    () => (settled = 'sent'),
    (e: unknown) => (settled = e),
  );
  await ticks();
  assert.equal(reach.state.unreached, true, 'the question got no answer: the page says so');
  assert.ok(settled instanceof ApiError && settled.code === CLOSE_UNKNOWN, 'the change failed in place, unsent, at once');
  // A change asked now is not sent either.
  const other = await c.work.post(connectionPath('c1', '/changes/run'), { plan: 'p2' }).catch((e: unknown) => e);
  assert.ok(other instanceof ApiError && other.code === NOT_SENT);
  // Answers come again: nothing goes by itself.
  state.up = true;
  await reach.askNow();
  await ticks();
  assert.equal(reach.state.unreached, false);
  assert.ok(!seen.some((s) => s.endsWith('/tables/run') || s.endsWith('/changes/run')), 'no change was ever sent');
  c.dispose();
  reach.stop();
});

test('after a close of unknown outcome, a read sent with immediate() does not wait on the page behind the question: it ends at once', async () => {
  const { CLOSE_UNKNOWN } = await import('./guard.ts');
  const { immediate } = await import('./reach.ts');
  const { c, reach, seen, state } = await behindGate();
  state.up = false;
  let settled = 'pending' as unknown;
  void c.work.post(connectionPath('c1', '/tables/describe'), { path: [], kind: 'table', name: 't' }, immediate()).then(
    () => (settled = 'answered'),
    (e: unknown) => (settled = e),
  );
  await ticks();
  assert.equal(reach.state.unreached, true);
  assert.ok(settled instanceof ApiError && settled.code === CLOSE_UNKNOWN, 'the window waiting on it is not left busy');
  state.up = true;
  await reach.askNow();
  await ticks();
  assert.ok(!seen.some((s) => s.endsWith('/tables/describe')), 'not sent later');
  c.dispose();
  reach.stop();
});

test('a request that joins the regular question about a close already on its way fails in place when that question gets no answer, and is not sent later', async () => {
  const { CLOSE_UNKNOWN } = await import('./guard.ts');
  const { c, reach, seen, state, letKindsGo } = await behindGate(true);
  // The regular check asks about the close; its question is on its way.
  let asked = 'pending' as unknown;
  void c.closeAnswered().then((found) => (asked = found));
  await ticks();
  assert.equal(seen.filter((s) => s.endsWith('/kinds')).length, 1);
  let settled = 'pending' as unknown;
  void c.work.post(connectionPath('c1', '/tables/run'), { plan: 'p1' }).then(
    () => (settled = 'sent'),
    (e: unknown) => (settled = e),
  );
  await ticks();
  assert.equal(seen.filter((s) => s.endsWith('/kinds')).length, 1, 'the request joined the question on its way');
  assert.equal(settled, 'pending');
  // The page stops getting answers: the question gets none.
  state.up = false;
  letKindsGo();
  await ticks();
  assert.equal(asked, 'none', 'nothing decided, at once');
  assert.equal(reach.state.unreached, true, 'the page says it gets no answer');
  const failed: unknown = settled;
  assert.ok(failed instanceof ApiError && failed.code === CLOSE_UNKNOWN, 'the request failed in place');
  state.up = true;
  await reach.askNow();
  await ticks();
  assert.ok(!seen.some((s) => s.endsWith('/tables/run')), 'not sent later');
  assert.equal(seen.filter((s) => s.endsWith('/kinds')).length, 1, 'the question was not sent again by the gate itself');
  c.dispose();
  reach.stop();
});

// Nothing that could sign in is sent for a connection that is not open here
// (lib/guard.ts, the rule of that file): at the moment a request would be
// sent, the connection is open here and nothing has closed or opened it since
// the request entered.

const busyConsole = () => json(409, { error: { code: 'connection_busy', message: '', details: ['console'] } });
const givenUp = (e: unknown) => e instanceof DOMException && e.name === 'AbortError';
const sentOf = (seen: string[], route: string) => seen.filter((s) => s === `POST /api/v1/connections/c1${route}`).length;
const noAnswer = () => new ApiError(0, { code: NO_ANSWER, message: '' }, { unanswered: 'done' });

test('a read that waited for a statement of this page is given up, never sent, when the statement ends because the connection went: its close answered done, or found done by the question', async () => {
  for (const how of ['close done', 'close found done later'] as const) {
    const { client, seen } = fake((m, url) => {
      if (m === 'GET') return json(200, conn(3));
      if (url.endsWith('/open')) return json(200, opened(conn(3)));
      // The question about the close: the connection is not open (the close went through).
      if (url.endsWith('/kinds')) return err(409, 'not_open');
      if (url.endsWith('/list')) return busyConsole();
      return new Response(null, { status: 204 });
    });
    const gate = closeGate(NO_ANSWER);
    const c = new OpenConnection(client, conn(3), null, gate.outer);
    await c.open();
    // A statement of this page's SQL tab runs (app/Shell.tsx, onRunning).
    c.statements.mark('sql-1', true);
    // The person expands a tree node (a read that may sign in): refused as busy, it waits for the statement.
    const read = c.work.post(connectionPath('c1', '/list'), { path: ['db'] }).catch((e: unknown) => e);
    await ticks();
    assert.equal(sentOf(seen, '/list'), 1);
    assert.equal(c.statements.state.waiting, 1, `${how}: the read waits for the statement`);
    if (how === 'close done') {
      assert.equal(await c.askClose(), 'done');
      // As app/Shell.tsx: the documents go with the connection, and their sessions end (forget -> end -> onRunning(false)).
      c.statements.mark('sql-1', false);
    } else {
      // As app/Shell.tsx: a close found done later drops the documents, and their sessions end.
      c.onClosed(() => c.statements.mark('sql-1', false));
      gate.arm(true);
      assert.equal(await c.askClose(), 'kept', 'the close got no answer');
      gate.arm(false);
      assert.equal(await c.closeAnswered(), 'gone');
    }
    assert.equal(c.state.phase.kind, 'idle', `${how}: the page shows the connection closed`);
    seen.length = 0;
    const out = await read;
    await ticks();
    assert.ok(givenUp(out), `${how}: given up as a request the page stopped, nothing said where it was asked`);
    assert.deepEqual(seen, [], `${how}: neither the read nor its check was sent after the connection went`);
    c.dispose();
  }
});

test('several reads that waited for a statement of this page, let go at once after the connection went, are all given up: none is sent, and no check is read for them', async () => {
  const { client, seen } = fake((m, url) => {
    if (m === 'GET') return json(200, conn(3));
    if (url.endsWith('/open')) return json(200, opened(conn(3)));
    if (url.endsWith('/close')) return new Response(null, { status: 204 });
    return busyConsole();
  });
  const c = new OpenConnection(client, conn(3));
  await c.open();
  c.statements.mark('sql-1', true);
  const reads = ['/list', '/describe', '/outline'].map((route) => c.work.post(connectionPath('c1', route), { path: ['db'] }).catch((e: unknown) => e));
  await ticks();
  assert.equal(c.statements.state.waiting, 3, 'all three wait for the statement');
  assert.equal(await c.askClose(), 'done');
  seen.length = 0;
  c.statements.mark('sql-1', false);
  const outs = await Promise.all(reads);
  await ticks();
  for (const out of outs) assert.ok(givenUp(out), 'given up');
  assert.deepEqual(seen, [], 'nothing was sent: no read, no check');
  c.dispose();
});

test('a request that could sign in, entering while the connection is not open here, is given up at once: no question about an earlier close, no check', async () => {
  const { client, seen } = fake((m, url) => {
    if (m === 'GET') return json(200, conn(3));
    if (url.endsWith('/open')) return err(422, 'sign_in_refused');
    if (url.endsWith('/kinds')) return err(409, 'not_open');
    return json(200, { objects: [], more: false });
  });
  const gate = closeGate(NO_ANSWER);
  const c = new OpenConnection(client, conn(3), null, gate.outer);
  await c.open();
  assert.equal(c.state.phase.kind, 'failed');
  // A close from the failed open is sent, and gets no answer: its outcome is not known.
  gate.arm(true);
  assert.equal(await c.askClose(), 'kept');
  gate.arm(false);
  assert.equal(c.state.phase.kind, 'failed');
  seen.length = 0;
  const out = await c.work.post(connectionPath('c1', '/list'), { path: [] }).catch((e: unknown) => e);
  assert.ok(givenUp(out), 'given up');
  assert.deepEqual(seen, [], 'nothing was sent: no question, no check, no request');
  c.dispose();
});

test('a read that waited for a statement of this page, let go as the page leaves (the statement marked ended, then the page leaves at once), is given up and never sent', async () => {
  const { client, seen } = fake((m, url) => {
    if (m === 'GET') return json(200, conn(3));
    if (url.endsWith('/open')) return json(200, opened(conn(3)));
    return busyConsole();
  });
  const c = new OpenConnection(client, conn(3));
  await c.open();
  c.statements.mark('sql-1', true);
  const read = c.work.post(connectionPath('c1', '/list'), { path: [] }).catch((e: unknown) => e);
  await ticks();
  assert.equal(c.statements.state.waiting, 1);
  seen.length = 0;
  // app/Shell.tsx leaving: the sessions close first (their statements end), then the connections go.
  c.statements.mark('sql-1', false);
  c.dispose();
  assert.ok(givenUp(await read), 'given up');
  await ticks();
  assert.deepEqual(seen, [], 'nothing was sent');
});

/**
 * A connection open on c1 and a request of its work that could sign in (a
 * /list, ask) whose check (the reading of the saved record) is on its way
 * until letCheck. The next close of the person answers as closeWith says (an
 * error thrown before the fake program, or null: the program answers 204),
 * or waits for letClose after holdClose; the question about a close answers
 * as kinds says. The activity list (a read never checked first) answers
 * not_open: the connection was closed elsewhere.
 */
async function checkOnItsWay() {
  let holdGet = false;
  let letGet: () => void = () => undefined;
  let holdClose = false;
  let letClose: () => void = () => undefined;
  let kinds: () => Response | Promise<Response> = () => json(200, { kinds: [] });
  const { client, seen } = fake((m, url) => {
    if (url.endsWith('/activity')) return err(409, 'not_open');
    if (m === 'GET') {
      if (!holdGet) return json(200, conn(3));
      holdGet = false;
      return new Promise<Response>((r) => (letGet = () => r(json(200, conn(3)))));
    }
    if (url.endsWith('/open')) return json(200, opened(conn(3)));
    if (url.endsWith('/kinds')) return kinds();
    if (url.endsWith('/close')) {
      if (!holdClose) return new Response(null, { status: 204 });
      holdClose = false;
      return new Promise<Response>((r) => (letClose = () => r(new Response(null, { status: 204 }))));
    }
    return json(200, { objects: [], more: false });
  });
  let closeWith: ApiError | null = null;
  const outer = (inner: Client): Client => {
    const w = Object.create(inner) as Client;
    w.request = async <T>(method: Parameters<Client['request']>[0], path: string, body?: unknown, signal?: AbortSignal): Promise<T> => {
      if (path.endsWith('/close') && closeWith) throw closeWith;
      return inner.request<T>(method, path, body, signal);
    };
    return w;
  };
  const c = new OpenConnection(client, conn(3), null, outer);
  await c.open();
  assert.equal(c.state.phase.kind, 'open');
  const ask = async () => {
    holdGet = true;
    const out = c.work.post(connectionPath('c1', '/list'), { path: [] }).then(
      () => 'sent' as const,
      (e: unknown) => e,
    );
    await ticks();
    assert.equal(seen.at(-1), 'GET /api/v1/connections/c1', 'the check is on its way');
    return { out };
  };
  return {
    c,
    seen,
    ask,
    letCheck: () => letGet(),
    closeWith: (e: ApiError | null) => void (closeWith = e),
    holdClose: () => void (holdClose = true),
    letClose: () => letClose(),
    kinds: (f: () => Response | Promise<Response>) => void (kinds = f),
  };
}

test('a request whose check is on its way when the person\'s close is answered done is given up, not sent', async () => {
  const w = await checkOnItsWay();
  const { out } = await w.ask();
  assert.equal(await w.c.askClose(), 'done');
  assert.equal(w.c.state.phase.kind, 'idle', 'the page shows the connection closed');
  w.letCheck();
  assert.ok(givenUp(await out), 'given up, nothing said where it was asked');
  assert.equal(sentOf(w.seen, '/list'), 0, 'a request that may sign in is not sent after the close is known done');
  w.c.dispose();
});

test('a request whose check outlives a close of unknown outcome: found done by the question, it is given up; not settled, it fails in place unsent', async () => {
  const { CLOSE_UNKNOWN } = await import('./guard.ts');
  for (const found of ['not open', 'nothing decided'] as const) {
    const w = await checkOnItsWay();
    const { out } = await w.ask();
    w.closeWith(noAnswer());
    assert.equal(await w.c.askClose(), 'kept', `${found}: the close got no answer`);
    if (found === 'not open') {
      w.kinds(() => err(409, 'not_open'));
      assert.equal(await w.c.closeAnswered(), 'gone');
      assert.equal(w.c.state.phase.kind, 'idle');
    } else {
      w.kinds(() => Promise.reject(new TypeError('Failed to fetch')));
      assert.equal(await w.c.closeAnswered(), 'none');
      assert.equal(w.c.state.phase.kind, 'open', 'nothing decided: the connection stays as it was');
    }
    w.letCheck();
    const got = await out;
    if (found === 'not open') assert.ok(givenUp(got), 'found done by the question: given up');
    else assert.ok(got instanceof ApiError && got.code === CLOSE_UNKNOWN, 'not settled: fails in place with the page\'s own words');
    assert.equal(sentOf(w.seen, '/list'), 0, `${found}: not sent`);
    w.c.dispose();
  }
});

test('a request let through by the question about an earlier close (found open) whose check then outlives a second close answered done is given up, not sent', async () => {
  const w = await checkOnItsWay();
  w.closeWith(noAnswer());
  assert.equal(await w.c.askClose(), 'kept', 'the first close got no answer');
  w.closeWith(null);
  // The request asks about that close first: open, it goes on to its check, which is held.
  const { out } = await w.ask();
  assert.equal(sentOf(w.seen, '/kinds'), 1, 'the question was asked');
  assert.equal(w.c.state.closeAsked, 'still_open');
  assert.equal(await w.c.askClose(), 'done', 'the second close is answered done');
  w.letCheck();
  assert.ok(givenUp(await out), 'given up');
  assert.equal(sentOf(w.seen, '/list'), 0, 'not sent');
  w.c.dispose();
});

test('a request whose check is on its way when the connection is closed elsewhere, or closed here and opened again, is given up, not sent', async () => {
  for (const how of ['closed elsewhere', 'closed and opened again'] as const) {
    const w = await checkOnItsWay();
    const { out } = await w.ask();
    if (how === 'closed elsewhere') {
      // The activity list (never checked first) is answered not_open: the page says the connection was closed.
      await w.c.work.get(connectionPath('c1', '/activity')).catch(() => undefined);
      assert.equal(w.c.state.phase.kind, 'closed');
    } else {
      assert.equal(await w.c.askClose(), 'done');
      await w.c.open();
      assert.equal(w.c.state.phase.kind, 'open', 'open again, as another open');
    }
    w.letCheck();
    assert.ok(givenUp(await out), `${how}: given up`);
    assert.equal(sentOf(w.seen, '/list'), 0, `${how}: not sent`);
    w.c.dispose();
  }
});

test('a request whose check is on its way when the person\'s close is not sent or refused is sent: nothing closed the connection', async () => {
  for (const how of ['not sent', 'refused'] as const) {
    const w = await checkOnItsWay();
    const { out } = await w.ask();
    w.closeWith(how === 'not sent' ? new ApiError(0, { code: NOT_SENT, message: '' }) : new ApiError(500, { code: 'internal', message: '' }));
    assert.equal(await w.c.askClose(), 'kept');
    assert.equal(w.c.state.phase.kind, 'open');
    w.letCheck();
    assert.equal(await out, 'sent', `${how}: sent`);
    assert.equal(sentOf(w.seen, '/list'), 1);
    w.c.dispose();
  }
});

test('while a close the person asked for is under way, a request that could sign in is not sent: entering, it fails in place before its check; its check coming back, it fails in place; a read that says open_only goes', async () => {
  const { CLOSE_UNKNOWN } = await import('./guard.ts');
  const w = await checkOnItsWay();
  const { out: late } = await w.ask();
  w.holdClose();
  const closing = w.c.askClose();
  await ticks();
  assert.equal(w.c.state.phase.kind, 'closing', 'the close is under way');
  w.seen.length = 0;
  const entering = await w.c.work.post(connectionPath('c1', '/describe'), { path: [] }).catch((e: unknown) => e);
  assert.ok(entering instanceof ApiError && entering.code === CLOSE_UNKNOWN, 'entering: fails in place with the page\'s own words');
  assert.deepEqual(w.seen, [], 'entering: neither its check nor the request was sent');
  w.letCheck();
  const back = await late;
  assert.ok(back instanceof ApiError && back.code === CLOSE_UNKNOWN, 'its check coming back: fails in place');
  // A read that says open_only never signs in, and goes as before.
  await w.c.work.post(connectionPath('c1', '/list'), { path: [], open_only: true });
  assert.equal(sentOf(w.seen, '/list'), 1, 'the open_only read was sent, and only it');
  w.letClose();
  assert.equal(await closing, 'done');
  assert.equal(sentOf(w.seen, '/describe'), 0);
  w.c.dispose();
});

test('a check begun before a close and a new open is not shared with a request of the new open: that request asks its own', async () => {
  const w = await checkOnItsWay();
  // A request of the first open: its check is on its way.
  const { out: early } = await w.ask();
  assert.equal(await w.c.askClose(), 'done');
  await w.c.open();
  assert.equal(w.c.state.phase.kind, 'open', 'open again, as another open');
  const getsBefore = w.seen.filter((s) => s.startsWith('GET ')).length;
  // A request of the new open, while the first check is still on its way.
  let late: unknown = 'pending';
  void w.c.work.post(connectionPath('c1', '/describe'), { path: [] }).then(
    () => (late = 'sent'),
    (e: unknown) => (late = e),
  );
  await ticks();
  assert.equal(w.seen.filter((s) => s.startsWith('GET ')).length, getsBefore + 1, 'it read the connection itself');
  assert.equal(late, 'sent', 'and went, without waiting for the earlier check');
  w.letCheck();
  assert.ok(givenUp(await early), 'the request of the first open is given up');
  assert.equal(sentOf(w.seen, '/list'), 0);
  w.c.dispose();
});

test('a request that enters while a close of unknown outcome is asked about, when an open begins and is answered before the question\'s answer and the check come back, is given up, not sent', async () => {
  const w = await waitingOnQuestion();
  // An open begins and is answered while the question is on its way.
  await w.c.open();
  assert.equal(w.c.state.phase.kind, 'open');
  const getsBefore = w.seen.filter((s) => s.startsWith('GET ')).length;
  // The question's answer comes now: open.
  w.give(json(200, { kinds: [] }));
  const out = await w.waiting;
  assert.ok(givenUp(out), 'given up: the connection was opened again since it entered, not as it knew it');
  assert.ok(!listSent(w.seen), 'not sent');
  assert.equal(w.seen.filter((s) => s.startsWith('GET ')).length, getsBefore, 'no check was read for it');
  w.c.dispose();
});

test('the question about a close of unknown outcome refused as busy (a console holds the one connection) says the connection is open on the program, as success does: a waiting request goes on', async () => {
  for (const busy of [busyConsole, () => json(409, { error: { code: 'connection_busy', message: '' } })]) {
    const w = await waitingOnQuestion();
    w.give(busy());
    assert.equal(await w.waiting, 'sent', 'found open: the request goes on to its check, and is sent');
    assert.equal(w.c.state.closeAsked, 'still_open', 'the page says the program has it open');
    assert.equal(w.c.state.phase.kind, 'open');
    w.c.dispose();
  }
});

test('the question about a close of unknown outcome answered with another 409 refusal (locked: the engine waited on a lock) decides nothing: the waiting request fails in place, unsent', async () => {
  const { CLOSE_UNKNOWN } = await import('./guard.ts');
  // 409 locked: internal/engine/errors.go, CodeLocked; answered 409 by internal/core/httpapi/wire.go (engineFail).
  const w = await waitingOnQuestion();
  w.give(err(409, 'locked'));
  const out = await w.waiting;
  assert.ok(out instanceof ApiError && out.code === CLOSE_UNKNOWN, 'nothing decided: fails in place with the page\'s own words');
  assert.ok(!listSent(w.seen), 'not sent');
  assert.notEqual(w.c.state.closeAsked, 'still_open', 'not said open');
  assert.equal(w.c.state.phase.kind, 'open', 'and not said closed');
  w.c.dispose();
});

test('the list of saved connections says a connection\'s state as the tree does: closing while a close is under way, not known whether opened for an open of unknown outcome', () => {
  const ok = conn(3);
  const at: [ConnPhase, string][] = [
    [{ kind: 'idle' }, 'conn.state.closed'],
    [{ kind: 'opening' }, 'ws.opening'],
    [{ kind: 'open', opened: opened(ok) as never }, 'conn.state.open'],
    [{ kind: 'closing', was: { kind: 'open', opened: opened(ok) as never } }, 'ws.closing'],
    [{ kind: 'closing', was: { kind: 'failed', error: noAnswer() } }, 'ws.closing'],
    [{ kind: 'failed', error: noAnswer() }, 'err.tool.no_answer.open.title'],
    [{ kind: 'failed', error: new ApiError(503, { code: DOOR_HOLD, message: '' }, { unanswered: 'done', doorSent: 'yes' }) }, 'err.tool.door_hold.open.title'],
    [{ kind: 'failed', error: new ApiError(422, { code: 'sign_in_refused', message: '' }) }, 'conn.state.closed'],
    [{ kind: 'failed', error: new ApiError(0, { code: NOT_SENT, message: '' }) }, 'conn.state.closed'],
    [{ kind: 'closed' }, 'conn.state.closed'],
    [{ kind: 'changed', now: conn(4) }, 'conn.state.closed'],
    [{ kind: 'gone' }, 'conn.state.closed'],
  ];
  for (const [phase, key] of at) assert.equal(stateWords(phase), key, `${phase.kind}`);
});

test('Open is offered for a saved connection only when its driver is known and it is neither open nor opening here, nor closing (a close under way)', () => {
  const phases: ConnPhase['kind'][] = ['idle', 'opening', 'open', 'failed', 'closed', 'changed', 'gone', 'closing'];
  for (const p of phases) {
    assert.equal(offersOpen(p, true), p !== 'open' && p !== 'opening' && p !== 'closing', `${p}, driver known`);
    assert.equal(offersOpen(p, false), false, `${p}, driver not known`);
  }
});

/**
 * A connection open on c1 whose next close (the person's, or the page's own
 * best-effort one) is held on the program until letClose, which answers it
 * 204. The fake program records what it was sent, in order.
 */
async function closeHeld() {
  let letClose: () => void = () => undefined;
  const program: string[] = [];
  let hold = false;
  const { client } = fake((m, url) => {
    if (m === 'GET') return json(200, conn(3));
    if (url.endsWith('/open')) {
      program.push('open');
      return json(200, opened(conn(3)));
    }
    if (url.endsWith('/close')) {
      program.push('close');
      if (!hold) return new Response(null, { status: 204 });
      // The program ran the close at once; its answer reaches the page later.
      return new Promise<Response>((r) => (letClose = () => r(new Response(null, { status: 204 }))));
    }
    return json(200, {});
  });
  const c = new OpenConnection(client, conn(3));
  await c.open();
  program.length = 0;
  hold = true;
  return { c, program, letClose: () => letClose() };
}

test('while a close is under way (the person\'s, or the page\'s own), Open is not offered, and an open asked all the same is not sent: the page never shows closed a connection its own answered open holds open on the program', async () => {
  for (const how of ['the person\'s close', 'the page\'s own close'] as const) {
    const w = await closeHeld();
    const phase = (): ConnPhase['kind'] => w.c.state.phase.kind;
    const closing: Promise<unknown> = how === 'the person\'s close' ? w.c.askClose() : w.c.close();
    await ticks();
    assert.equal(phase(), 'closing', `${how}: under way`);
    assert.equal(offersOpen(phase(), true), false, `${how}: Open is not offered`);
    // An open asked all the same (a caller that did not look): nothing is sent, nothing changes.
    await w.c.open();
    assert.deepEqual(w.program, ['close'], `${how}: the open was not sent`);
    assert.equal(phase(), 'closing', `${how}: still closing`);
    w.letClose();
    const result = await closing;
    if (how === 'the person\'s close') assert.equal(result, 'done');
    assert.equal(phase(), 'idle', `${how}: closed here, and closed on the program: nothing holds it open there`);
    // Once the close is answered, Open is offered again, and opens.
    assert.equal(offersOpen(phase(), true), true, `${how}: offered again`);
    await w.c.open();
    assert.deepEqual(w.program, ['close', 'open']);
    assert.equal(phase(), 'open', `${how}: open again`);
    w.c.dispose();
  }
});
type CloseEnd = 'done' | 'refused' | 'unknown' | 'not_sent';

/**
 * A fake program whose stored record of c1 is `stored` (null: deleted); its
 * first open answers as firstOpen says (held: until letOpen). Every close is
 * held until endClose says how it ends: answered done (204), refused (500),
 * sent without an answer, or not sent. What reached the program is recorded
 * in order (an open counted when sent, a close when sent).
 */
async function closeAttacked(firstOpen: 'ok' | 'refused' | 'held') {
  const s = { stored: 3 as number | null, opens: 0, sent: [] as string[] };
  let letOpen: () => void = () => undefined;
  let endClose: (how: CloseEnd) => void = () => undefined;
  const { client } = fake((m, url) => {
    if (m === 'GET') return s.stored === null ? err(404, 'not_found') : json(200, conn(s.stored));
    if (url.endsWith('/open')) {
      s.opens++;
      s.sent.push('open');
      if (s.opens === 1 && firstOpen === 'refused') return err(422, 'sign_in_refused');
      if (s.opens === 1 && firstOpen === 'held') return new Promise<Response>((r) => (letOpen = () => r(json(200, opened(conn(3))))));
      return json(200, opened(conn(s.stored ?? 3)));
    }
    // A read that says open_only: answered.
    return json(200, {});
  });
  const outer = (inner: Client): Client => {
    const w = Object.create(inner) as Client;
    w.request = async <T>(method: Parameters<Client['request']>[0], path: string, body?: unknown, signal?: AbortSignal): Promise<T> => {
      if (!path.endsWith('/close')) return inner.request<T>(method, path, body, signal);
      s.sent.push('close');
      const how = await new Promise<CloseEnd>((r) => (endClose = r));
      if (how === 'done') return undefined as T;
      if (how === 'refused') throw new ApiError(500, { code: 'internal_error', message: '' });
      if (how === 'unknown') throw noAnswer();
      throw new ApiError(0, { code: NOT_SENT, message: '' });
    };
    return w;
  };
  const c = new OpenConnection(client, conn(3), null, outer);
  if (firstOpen === 'held') void c.open();
  else await c.open();
  await ticks();
  s.sent.length = 0;
  // A document's own quiet read (open_only), shown behind the closing cover: it is checked first.
  const quietRead = () => c.work.post(connectionPath('c1', '/describe'), { path: [], kind: 'table', name: 't', open_only: true }).then(() => 'sent' as const, (e: unknown) => e);
  return { s, c, quietRead, letOpen: () => letOpen(), endClose: (how: CloseEnd) => endClose(how), phase: (): ConnPhase['kind'] => c.state.phase.kind };
}

/** The edit or the deletion another window makes. */
const attack = (s: { stored: number | null }, found: 'changed' | 'gone') => void (s.stored = found === 'changed' ? 4 : null);

test('while the person\'s close is under way, a check that finds the connection changed or deleted elsewhere writes no phase: Open is not offered, an open asked is not sent, the read fails as ever', async () => {
  for (const found of ['changed', 'gone'] as const) {
    const w = await closeAttacked('ok');
    const closing = w.c.askClose();
    await ticks();
    assert.equal(w.phase(), 'closing');
    attack(w.s, found);
    const out = await w.quietRead();
    assert.ok(out instanceof ApiError && out.code === CHANGED_ELSEWHERE, `${found}: the read is not sent, as ever`);
    assert.equal(w.phase(), 'closing', `${found}: still closing`);
    assert.equal(offersOpen(w.phase(), true), false, `${found}: Open is not offered`);
    await w.c.open(conn(4));
    assert.deepEqual(w.s.sent, ['close'], `${found}: an open asked all the same is not sent`);
    w.endClose('done');
    assert.equal(await closing, 'done');
    assert.equal(w.phase(), 'idle', `${found}: known done, the connection goes`);
    w.c.dispose();
  }
});

test('the page\'s own best-effort close, from failed or from opening, keeps any open from being sent until it is answered, whatever a check finds meanwhile: its answer never says closed over an answered open', async () => {
  for (const from of ['failed', 'opening'] as const) {
    for (const found of ['changed', 'gone'] as const) {
      const w = await closeAttacked(from === 'failed' ? 'refused' : 'held');
      assert.equal(w.phase(), from);
      attack(w.s, found);
      // After an edit of the connection that did not open (app/Shell.tsx, onSaved), or any caller.
      const closing = w.c.close();
      await ticks();
      assert.equal(w.phase(), 'closing');
      const out = await w.quietRead();
      assert.ok(out instanceof ApiError && out.code === CHANGED_ELSEWHERE, `${from}, ${found}: the read is not sent`);
      assert.equal(w.phase(), 'closing', `${from}, ${found}: still closing`);
      assert.equal(offersOpen(w.phase(), true), false, `${from}, ${found}: Open is not offered`);
      await w.c.open(conn(4));
      assert.deepEqual(w.s.sent, ['close'], `${from}, ${found}: no open is sent while the close is under way`);
      // An open sent before the close: its answer, coming now, is dropped.
      w.letOpen();
      await ticks();
      assert.equal(w.phase(), 'closing', `${from}, ${found}: still closing`);
      w.endClose('done');
      await closing;
      assert.equal(w.phase(), 'idle', `${from}, ${found}: let go`);
      assert.deepEqual(w.s.sent, ['close'], `${from}, ${found}: the program got the close only: nothing holds it open`);
      w.c.dispose();
    }
  }
});

test('what a check found during the person\'s close is said once that close did not close (refused, not sent, not known); a close done lets the connection go', async () => {
  const said = { refused: 'refused', not_sent: 'not_sent', unknown: 'no_answer' } as const;
  for (const found of ['changed', 'gone'] as const) {
    for (const end of ['refused', 'not_sent', 'unknown', 'done'] as const) {
      const w = await closeAttacked('ok');
      const closing = w.c.askClose();
      await ticks();
      attack(w.s, found);
      await w.quietRead();
      assert.equal(w.phase(), 'closing');
      w.endClose(end);
      const result = await closing;
      if (end === 'done') {
        assert.equal(result, 'done');
        assert.equal(w.phase(), 'idle', `${found}, done: the connection goes`);
      } else {
        assert.equal(result, 'kept');
        assert.equal(w.phase(), found, `${found}, ${end}: said as it would have been`);
        const p = w.c.state.phase;
        if (p.kind === 'changed') assert.equal(p.now.version, 4, 'what it points at now');
        assert.equal(w.c.state.closeAsked, said[end], `${found}, ${end}: and what came of the close`);
      }
      // Nothing was found twice, nor kept for a later close.
      w.c.dispose();
    }
  }
});

test('Open on the problem a connection shows goes by the driver of the record it would open: in changed, the record as it is now', () => {
  const was = conn(3);
  const now: Connection = { ...conn(4), driver: 'other' };
  const known = (ids: string[]) => (c: Connection) => ids.includes(c.driver);
  assert.equal(offersOpenOn({ kind: 'changed', now }, was, known(['d'])), false, 'the new record\'s driver is not known here: not offered');
  assert.equal(offersOpenOn({ kind: 'changed', now }, was, known(['other'])), true, 'the new record\'s driver is known: offered');
  assert.equal(offersOpenOn({ kind: 'closed' }, was, known(['d'])), true);
  assert.equal(offersOpenOn({ kind: 'closed' }, was, known(['other'])), false);
  assert.equal(offersOpenOn({ kind: 'closing', was: { kind: 'failed', error: null } }, was, known(['d'])), false, 'never while a close is under way');
});

test('the page\'s own close asked while the person\'s close is under way does nothing: the phase stays closing, nothing is sent, and the person\'s close\'s answer decides (done: the connection goes; refused: it is back open as it was, not idle)', async () => {
  for (const end of ['done', 'refused'] as const) {
    const w = await closeAttacked('ok');
    const before = w.c.state.phase;
    assert.equal(before.kind, 'open');
    const closing = w.c.askClose();
    await ticks();
    assert.equal(w.phase(), 'closing', `${end}: the person's close is under way`);
    // The page's own close (app/Shell.tsx, after an edit), asked meanwhile.
    await w.c.close();
    await ticks();
    assert.equal(w.phase(), 'closing', `${end}: still closing: the page's own close wrote nothing`);
    assert.equal(offersOpen(w.phase(), true), false, `${end}: Open is not offered`);
    assert.deepEqual(w.s.sent, ['close'], `${end}: only the person's close was sent`);
    w.endClose(end);
    const result = await closing;
    assert.deepEqual(w.s.sent, ['close'], `${end}: nothing more was sent after its answer`);
    if (end === 'done') {
      assert.equal(result, 'done');
      assert.equal(w.phase(), 'idle', 'done: the connection goes');
    } else {
      assert.equal(result, 'kept');
      assert.equal(w.c.state.phase, before, 'refused: the connection is back as it was, open, the very same phase');
      assert.equal(w.c.state.closeAsked, 'refused', 'refused: and the page says the close was refused');
    }
    w.c.dispose();
  }
});

/**
 * A second close the person asks for, from open, refused: the page must show
 * the connection open as before that close, with the close said refused.
 */
async function secondCloseRefused(w: Awaited<ReturnType<typeof closeAttacked>>, why: string) {
  const before = w.c.state.phase;
  assert.equal(before.kind, 'open', `${why}: open before the second close`);
  const closing = w.c.askClose();
  await ticks();
  assert.equal(w.phase(), 'closing', `${why}: the second close is under way`);
  w.endClose('refused');
  assert.equal(await closing, 'kept');
  assert.equal(w.phase(), 'open', `${why}: the refused close leaves the connection open, not said changed by an old finding`);
  assert.equal(w.c.state.phase, before, `${why}: the very same phase as before that close`);
  assert.equal(w.c.state.closeAsked, 'refused', `${why}: and the page says the close was refused`);
}

test('what a check found during the person\'s close answered done is never said after a later close: opened again with the record as it is now, a second close refused leaves it open, not changed', async () => {
  const w = await closeAttacked('ok');
  const closing = w.c.askClose();
  await ticks();
  attack(w.s, 'changed');
  const out = await w.quietRead();
  assert.ok(out instanceof ApiError && out.code === CHANGED_ELSEWHERE, 'the read is not sent, as ever');
  assert.equal(w.phase(), 'closing');
  w.endClose('done');
  assert.equal(await closing, 'done');
  assert.equal(w.phase(), 'idle', 'known done: the connection goes');
  // The person opens it again, with the record as it is now.
  await w.c.open(conn(4));
  assert.equal(w.phase(), 'open');
  assert.equal(w.c.state.identity.version, 4, 'it names the record as it is now');
  await secondCloseRefused(w, 'after a close done');
  assert.deepEqual(w.s.sent, ['close', 'open', 'close'], 'the program got the first close, the open, and the refused second close');
  w.c.dispose();
});

test('what a check found during the page\'s own close is never said after a later close: opened again with the record as it is now, a close of the person refused leaves it open, not changed', async () => {
  for (const from of ['failed', 'open'] as const) {
    const w = await closeAttacked(from === 'failed' ? 'refused' : 'ok');
    assert.equal(w.phase(), from);
    const closing = w.c.close();
    await ticks();
    assert.equal(w.phase(), 'closing');
    attack(w.s, 'changed');
    const out = await w.quietRead();
    assert.ok(out instanceof ApiError && out.code === CHANGED_ELSEWHERE, `${from}: the read is not sent, as ever`);
    assert.equal(w.phase(), 'closing', `${from}: still closing`);
    w.endClose('done');
    await closing;
    assert.equal(w.phase(), 'idle', `${from}: let go`);
    await w.c.open(conn(4));
    assert.equal(w.phase(), 'open', `${from}: open again`);
    assert.equal(w.c.state.identity.version, 4, `${from}: it names the record as it is now`);
    await secondCloseRefused(w, `after the page's own close from ${from}`);
    assert.deepEqual(w.s.sent, ['close', 'open', 'close'], `${from}: the page's close, the open, the person's refused close`);
    w.c.dispose();
  }
});

test('a finding is said once: after a close refused said the connection changed, the person opens with the new settings, and a later close refused leaves it open, not changed again', async () => {
  const w = await closeAttacked('ok');
  const closing = w.c.askClose();
  await ticks();
  attack(w.s, 'changed');
  await w.quietRead();
  assert.equal(w.phase(), 'closing');
  w.endClose('refused');
  assert.equal(await closing, 'kept');
  const said = w.c.state.phase;
  assert.equal(said.kind, 'changed', 'the first close refused: the finding is said');
  if (said.kind === 'changed') assert.equal(said.now.version, 4);
  // Open with the new settings (screens/ConnProblem.tsx).
  assert.equal(offersOpen(w.phase(), true), true, 'Open with the new settings is offered');
  await w.c.open(conn(4));
  assert.equal(w.phase(), 'open');
  assert.equal(w.c.state.identity.version, 4);
  await secondCloseRefused(w, 'after the finding was said');
  assert.deepEqual(w.s.sent, ['close', 'open', 'close'], 'the refused close, the open with the new settings, the refused second close');
  w.c.dispose();
});
