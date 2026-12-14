import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ApiError, Client, NO_ANSWER, NOT_SENT, type Env, type Method } from './api.ts';
import { ASK_LIMIT_MS, doorQuestion, immediate, noAnswer, PAUSES_MS, pauseAfter, programQuestion, Reach, reachAfter } from './reach.ts';

const settle = async () => {
  for (let i = 0; i < 12; i++) await new Promise((r) => setImmediate(r));
};

/** Timers the test moves by hand. */
function fakeTimers() {
  let now = 1_000_000;
  let next = 1;
  const due = new Map<number, { at: number; fn: () => void }>();
  return {
    now: () => now,
    setTimeout: (fn: () => void, ms: number) => {
      const id = next++;
      due.set(id, { at: now + ms, fn });
      return id;
    },
    clearTimeout: (h: unknown) => void due.delete(h as number),
    pending: () => [...due.values()].map((d) => d.at - now).sort((a, b) => a - b),
    /** Moves the clock by ms, running what falls due on the way, in order. */
    async advance(ms: number) {
      const end = now + ms;
      for (;;) {
        const first = [...due.entries()].sort((a, b) => a[1].at - b[1].at)[0];
        if (!first || first[1].at > end) break;
        due.delete(first[0]);
        now = first[1].at;
        first[1].fn();
        await settle();
      }
      now = end;
      await settle();
    },
  };
}

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

/**
 * A program the test switches off and on: while down, every request is
 * refused at the network level (the fetch rejects, as a closed port does).
 */
function fakeProgram() {
  const sent: string[] = [];
  let down = false;
  let hang: Array<() => void> = [];
  const env: Env = {
    fetch: async (url, init) => {
      sent.push(`${init.method} ${url}`);
      if (down) throw new TypeError('Failed to fetch');
      if (url.endsWith('/slow')) await new Promise<void>((r) => hang.push(r));
      if (url === '/api/v1/state') return json(200, { signed_in: true });
      return json(200, { path: url, n: sent.length });
    },
    storage: null,
  };
  const client = new Client(env);
  return {
    client,
    sent,
    count: (what: string) => sent.filter((s) => s === what).length,
    set down(v: boolean) {
      down = v;
    },
    release() {
      for (const r of hang.splice(0)) r();
    },
  };
}

/** A program, a page's reach over it, and the page's question: the program's state. */
function setUp() {
  const p = fakeProgram();
  const timers = fakeTimers();
  let asks = 0;
  const reach = new Reach(p.client, {
    timers,
    ask: () => {
      asks += 1;
      return programQuestion(p.client, timers)();
    },
  });
  reach.start();
  const screens = reach.client(p.client);
  return { p, timers, reach, screens, asks: () => asks };
}

const READ = '/api/v1/connections/c1/read';
const RUN = '/api/v1/connections/c1/changes/run';

/** Settles within ms, or fails: a read that must go at once never hangs the test. */
function within<T>(p: Promise<T>, ms = 1_000): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const late = new Promise<never>((_, reject) => {
    timer = setTimeout(() => reject(new Error(`still waiting after ${ms} ms`)), ms);
  });
  return Promise.race([p, late]).finally(() => clearTimeout(timer));
}

test('the pauses grow 2, 4, 8, 16, 32 seconds, then stay at one minute, never shorter than 2 seconds', () => {
  assert.deepEqual([0, 1, 2, 3, 4, 5, 6, 50].map(pauseAfter), [2_000, 4_000, 8_000, 16_000, 32_000, 60_000, 60_000, 60_000]);
  assert.equal(pauseAfter(-3), 2_000);
  for (let i = 1; i < PAUSES_MS.length; i++) assert.ok(PAUSES_MS[i]! > PAUSES_MS[i - 1]!);
  assert.ok(Math.min(...PAUSES_MS) >= 2_000);
});

test('a miss marks the page unreached; only an answer to a request sent after the miss marks it reached', () => {
  assert.equal(reachAfter(null, 'miss', 3, 5), 5);
  assert.equal(reachAfter(7, 'miss', 3, 5), 7, 'a later mark is kept');
  assert.equal(reachAfter(5, 'answer', 4, 9), 5, 'sent before the miss: proves nothing of afterwards');
  assert.equal(reachAfter(5, 'answer', 5, 9), 5, 'the request that missed itself');
  assert.equal(reachAfter(5, 'answer', 6, 9), null);
  assert.equal(reachAfter(null, 'answer', 1, 1), null);
});

test('no answer and not sent are told apart from an answer', () => {
  assert.ok(noAnswer(new ApiError(0, { code: NO_ANSWER })));
  assert.ok(noAnswer(new ApiError(0, { code: NOT_SENT })));
  assert.ok(!noAnswer(new ApiError(500, { code: NO_ANSWER })));
  assert.ok(!noAnswer(new ApiError(409, { code: 'connection_busy' })));
  assert.ok(!noAnswer(new DOMException('x', 'AbortError')));
});

test('a hold of the panel\'s door is an answer, also one that may have passed the request on: never "no answer", the page stays reached and asks nothing', async () => {
  const { DOOR_HOLD, unknownOutcome } = await import('./api.ts');
  const { DOOR_SENT } = await import('./door.ts');
  for (const sent of ['1', null, '0']) {
    const timers = fakeTimers();
    const env: Env = {
      fetch: async () =>
        new Response(JSON.stringify({ error: { code: 'DBM_NOT_ANSWERING' } }), {
          status: 503,
          headers: { 'Content-Type': 'application/json', 'X-CelikPanel-Door': '1', 'Retry-After': '5', ...(sent === null ? {} : { [DOOR_SENT]: sent }) },
        }),
      storage: null,
    };
    const client = new Client(env);
    let asks = 0;
    const reach = new Reach(client, { timers, ask: async () => (asks++, true) });
    reach.start();
    const err = await reach.client(client).post(RUN, {}).catch((e: unknown) => e);
    assert.ok(err instanceof ApiError && err.code === DOOR_HOLD, `${sent}`);
    assert.equal(noAnswer(err), false);
    assert.equal(unknownOutcome(err), sent === '0' ? null : 'run');
    assert.equal(reach.state.unreached, false, `${sent}: the "no answer" notice does not come up`);
    assert.deepEqual(timers.pending(), [], 'nothing is asked');
    assert.equal(asks, 0);
    reach.stop();
  }
});

test('a request of the screens that gets no answer marks the page unreached, and the page asks by itself after growing pauses, one question at a time', async () => {
  const { p, timers, reach, screens, asks } = setUp();
  assert.equal(reach.state.unreached, false);
  p.down = true;
  await screens.post(RUN, {}).catch(() => undefined);
  assert.equal(reach.state.unreached, true);
  assert.equal(asks(), 0, 'nothing asked at once');
  assert.deepEqual(timers.pending(), [2_000]);
  const at: number[] = [];
  let last = timers.now();
  for (const pause of [2_000, 4_000, 8_000, 16_000, 32_000, 60_000, 60_000]) {
    await timers.advance(pause - 1);
    assert.equal(asks(), at.length, `not before ${pause} ms`);
    await timers.advance(1);
    at.push(timers.now() - last);
    last = timers.now();
    assert.equal(asks(), at.length);
    assert.equal(reach.state.lastMissed, timers.now(), 'the time of the last question without an answer');
    assert.equal(timers.pending().length, 1, 'one question waits at a time');
  }
  assert.deepEqual(at, [2_000, 4_000, 8_000, 16_000, 32_000, 60_000, 60_000]);
  assert.equal(p.count('GET /api/v1/state'), 7, 'the question is the program\'s state');
  reach.stop();
});

test('an answer to the page\'s question marks it reached: the notice goes, the pauses start again from the shortest, nothing more is asked', async () => {
  const { p, timers, reach, screens, asks } = setUp();
  p.down = true;
  await screens.post(RUN, {}).catch(() => undefined);
  await timers.advance(2_000);
  await timers.advance(4_000);
  assert.equal(asks(), 2);
  p.down = false;
  await timers.advance(8_000);
  assert.equal(asks(), 3);
  assert.equal(reach.state.unreached, false);
  assert.equal(reach.state.lastMissed, null);
  assert.deepEqual(timers.pending(), [], 'nothing is asked while it answers');
  await timers.advance(600_000);
  assert.equal(asks(), 3);
  p.down = true;
  await screens.post(RUN, {}).catch(() => undefined);
  assert.deepEqual(timers.pending(), [2_000], 'the next time, from the shortest pause again');
  reach.stop();
});

test('an answer to any request sent after the miss marks the page reached, the program\'s own refusal too', async () => {
  const p = fakeProgram();
  const timers = fakeTimers();
  const reach = new Reach(p.client, { timers, ask: async () => false });
  reach.start();
  p.down = true;
  await p.client.get('/api/v1/state').catch(() => undefined);
  assert.equal(reach.state.unreached, true);
  p.down = false;
  await p.client.get('/api/v1/connections');
  assert.equal(reach.state.unreached, false);
  assert.deepEqual(timers.pending(), []);
  reach.stop();
});

test('an answer to a request sent before the miss does not mark the page reached', async () => {
  const p = fakeProgram();
  const timers = fakeTimers();
  const reach = new Reach(p.client, { timers, ask: async () => false });
  reach.start();
  const early = p.client.get('/api/v1/connections/slow');
  await settle();
  p.down = true;
  await p.client.get('/api/v1/state').catch(() => undefined);
  assert.equal(reach.state.unreached, true);
  p.release();
  await early;
  assert.equal(reach.state.unreached, true, 'sent before the miss');
  reach.stop();
});

test('while unreached, a change is not sent: it fails at once with not sent, and nothing reaches the program', async () => {
  const { p, screens, reach } = setUp();
  p.down = true;
  await screens.get('/api/v1/state').catch(() => undefined);
  p.down = false;
  const before = p.sent.length;
  for (const path of [RUN, '/api/v1/connections/c1/changes/plan', '/api/v1/connections/c1/consoles/k/run', '/api/v1/connections', '/api/v1/sign-out']) {
    const err = await screens.post(path, {}).catch((e: unknown) => e);
    assert.ok(err instanceof ApiError && err.status === 0 && err.code === NOT_SENT, path);
  }
  const del = await screens.request('DELETE', '/api/v1/connections/c1', undefined).catch((e: unknown) => e);
  assert.ok(del instanceof ApiError && del.code === NOT_SENT);
  assert.equal(p.sent.length, before, 'nothing was sent');
  assert.equal(reach.state.unreached, true);
  reach.stop();
});

test('while unreached, a file is neither sent nor fetched: both fail at once with not sent, and never wait', async () => {
  const { p, screens, reach } = setUp();
  const JOB = '/api/v1/transfers/0123456789abcdef0123456789abcdef';
  // Reached, a file is fetched as asked.
  const got = await screens.download(`${JOB}/file`);
  assert.ok(got.blob instanceof Blob);
  assert.equal(p.count(`GET ${JOB}/file`), 1);
  p.down = true;
  await screens.get('/api/v1/state').catch(() => undefined);
  p.down = false;
  const before = p.sent.length;
  const up = await screens.upload(`${JOB}/file`, new Blob(['x']), () => {}, new AbortController().signal).catch((e: unknown) => e);
  assert.ok(up instanceof ApiError && up.status === 0 && up.code === NOT_SENT, 'a file is never sent while unreached');
  const down = await screens.download(`${JOB}/file`).catch((e: unknown) => e);
  assert.ok(down instanceof ApiError && down.code === NOT_SENT, 'a file is fetched only when asked, never later by itself');
  assert.equal(p.sent.length, before, 'nothing was sent');
  reach.stop();
});

test('a read the screens show by itself waits while unreached, each the same read once, and is answered once an answer comes', async () => {
  const { p, timers, screens, reach } = setUp();
  p.down = true;
  await screens.post(RUN, {}).catch(() => undefined);
  const a = screens.post<{ path: string }>(READ, { page: 1 });
  const b = screens.post<{ path: string }>(READ, { page: 1 });
  const c = screens.post<{ path: string }>(READ, { page: 2 });
  const list = screens.get<{ path: string }>('/api/v1/connections');
  let settled = 0;
  for (const x of [a, b, c, list]) void x.then(() => (settled += 1));
  await settle();
  assert.equal(reach.state.waiting, 3, 'the same read asked twice waits once');
  assert.equal(p.count(`POST ${READ}`), 0, 'not sent while unreached');
  await timers.advance(2_000);
  assert.equal(settled, 0, 'still waiting: no answer');
  p.down = false;
  await timers.advance(4_000);
  assert.equal(settled, 4);
  assert.equal((await a).path, READ);
  assert.equal((await list).path, '/api/v1/connections');
  assert.equal(p.count(`POST ${READ}`), 2, 'two different reads, each sent once');
  assert.equal(p.count('GET /api/v1/connections'), 1);
  assert.equal(reach.state.waiting, 0);
  reach.stop();
});

test('a read that gets no answer while the page counted itself reached waits too, and is not sent again at once', async () => {
  const { p, timers, screens, reach } = setUp();
  p.down = true;
  let done = false;
  const a = screens.post(READ, {}).then(() => (done = true));
  await settle();
  assert.equal(done, false, 'not failed in place: it waits');
  assert.equal(reach.state.unreached, true);
  assert.equal(p.count(`POST ${READ}`), 1);
  await timers.advance(1_999);
  assert.equal(p.count(`POST ${READ}`), 1, 'not sent again while nothing answers');
  p.down = false;
  await timers.advance(1);
  await a;
  assert.equal(done, true);
  assert.equal(p.count(`POST ${READ}`), 2);
  reach.stop();
});

test('a read whose no-answer the page did not hear, or heard and saw cleared before the read\'s failure came back, marks the page unreached itself and is answered once the question is', async () => {
  // A miss the page did not hear: the page's ears are on another client.
  {
    const p = fakeProgram();
    const timers = fakeTimers();
    let asks = 0;
    const deaf = { onAnswer: () => () => undefined, onMiss: () => () => undefined };
    const reach = new Reach(deaf, { timers, ask: () => ((asks += 1), programQuestion(p.client, timers)()) });
    reach.start();
    const screens = reach.client(p.client);
    p.down = true;
    let done = false;
    const a = screens.post<{ path: string }>(READ, {}).then((v) => ((done = true), v));
    await settle();
    assert.equal(done, false, 'it waits');
    assert.equal(reach.state.unreached, true, 'the read\'s own failure marks the page');
    assert.deepEqual(timers.pending(), [2_000], 'the question is set');
    p.down = false;
    await timers.advance(1_999);
    assert.equal(done, false, 'nothing answered before the question');
    assert.equal(p.count(`POST ${READ}`), 1);
    await timers.advance(1);
    assert.equal(asks, 1);
    assert.equal((await a).path, READ);
    assert.equal(p.count(`POST ${READ}`), 2, 'sent once more, after the question was answered');
    assert.equal(reach.state.unreached, false);
    assert.equal(reach.state.waiting, 0);
    reach.stop();
  }
  // A miss heard, then cleared by an answer to a request sent after it, before the read's failure is handled.
  {
    const p = fakeProgram();
    const timers = fakeTimers();
    let asks = 0;
    const reach = new Reach(p.client, { timers, ask: () => ((asks += 1), programQuestion(p.client, timers)()) });
    reach.start();
    let reads = 0;
    const inner = Object.create(p.client) as Client;
    inner.request = async <T,>(method: Method, path: string, body?: unknown, signal?: AbortSignal): Promise<T> => {
      if (path !== READ) return p.client.request<T>(method, path, body, signal);
      reads += 1;
      if (reads > 1) return p.client.request<T>(method, path, body, signal);
      p.down = true;
      const err = await p.client.request<T>(method, path, body, signal).catch((e: unknown) => e);
      assert.equal(reach.state.unreached, true, 'the miss is heard');
      p.down = false;
      await p.client.get('/api/v1/connections');
      assert.equal(reach.state.unreached, false, 'and cleared by a later request\'s answer');
      throw err;
    };
    const screens = reach.client(inner);
    let done = false;
    const a = screens.post<{ path: string }>(READ, {}).then((v) => ((done = true), v));
    await settle();
    assert.equal(done, false, 'it waits');
    assert.equal(reach.state.unreached, true, 'the read\'s own failure marks the page again');
    assert.deepEqual(timers.pending(), [2_000], 'the question is set');
    await timers.advance(1_999);
    assert.equal(done, false);
    assert.equal(reads, 1);
    await timers.advance(1);
    assert.equal(asks, 1);
    assert.equal((await a).path, READ);
    assert.equal(reads, 2, 'sent once more, after the question was answered');
    assert.equal(reach.state.unreached, false);
    assert.equal(reach.state.waiting, 0);
    reach.stop();
  }
});

test('a waiting read sent again that gets no answer again goes back to waiting; it is never sent again in a loop', async () => {
  const p = fakeProgram();
  const timers = fakeTimers();
  // The question is answered, the read is not: as if only the read's way were broken.
  let ok = true;
  const reach = new Reach(p.client, { timers, ask: async () => ok });
  reach.start();
  const screens = reach.client(p.client);
  p.down = true;
  ok = false;
  const a = screens.post(READ, {});
  await settle();
  ok = true;
  await timers.advance(2_000);
  assert.equal(p.count(`POST ${READ}`), 2, 'sent once more after the answer');
  assert.equal(reach.state.unreached, true, 'its miss marks the page again');
  assert.equal(reach.state.waiting, 1);
  await settle();
  assert.equal(p.count(`POST ${READ}`), 2, 'not again at once');
  assert.deepEqual(timers.pending(), [2_000]);
  p.down = false;
  await timers.advance(2_000);
  await a;
  assert.equal(p.count(`POST ${READ}`), 3);
  reach.stop();
});

test('a read a window waits on is sent with immediate(): while unreached it fails at once with not sent', async () => {
  const { p, screens, reach } = setUp();
  p.down = true;
  await screens.post(RUN, {}).catch(() => undefined);
  p.down = false;
  const err = await within(screens.post(READ, {}, immediate())).catch((e: unknown) => e);
  assert.ok(err instanceof ApiError && err.code === NOT_SENT);
  assert.equal(reach.state.waiting, 0);
  assert.equal(p.count(`POST ${READ}`), 0);
  reach.stop();
  // Reached, it goes as any request.
  const r2 = setUp();
  const ok = await within(r2.screens.post<{ path: string }>(READ, {}, immediate()));
  assert.equal(ok.path, READ);
  r2.reach.stop();
});

test('a waiting read whose caller stops it leaves the page\'s count and rejects as stopped', async () => {
  const { p, screens, reach } = setUp();
  p.down = true;
  await screens.post(RUN, {}).catch(() => undefined);
  const stop = new AbortController();
  const a = screens.post(READ, {}, stop.signal).catch((e: unknown) => e);
  await settle();
  assert.equal(reach.state.waiting, 1);
  stop.abort();
  const err = await a;
  assert.ok(err instanceof DOMException && err.name === 'AbortError');
  assert.equal(reach.state.waiting, 0);
  reach.stop();
});

test('Try again asks at once, and the pauses after it go on growing', async () => {
  const { p, timers, screens, reach, asks } = setUp();
  p.down = true;
  await screens.post(RUN, {}).catch(() => undefined);
  await timers.advance(2_000);
  assert.equal(asks(), 1);
  await reach.askNow();
  await settle();
  assert.equal(asks(), 2);
  assert.deepEqual(timers.pending(), [8_000], 'the third pause, not the first');
  // Asked while a question is under way: nothing more is sent.
  const hanging = new Reach(p.client, { timers, ask: () => new Promise<boolean>(() => undefined) });
  hanging.start();
  await p.client.post(RUN, {}).catch(() => undefined);
  let questions = 0;
  const counted = new Reach(p.client, { timers, ask: () => ((questions += 1), new Promise<boolean>(() => undefined)) });
  counted.start();
  await p.client.post(RUN, {}).catch(() => undefined);
  void counted.askNow();
  void counted.askNow();
  await settle();
  assert.equal(counted.state.asking, true);
  assert.equal(questions, 1, 'one question at a time');
  counted.stop();
  void hanging.askNow();
  await settle();
  assert.equal(hanging.state.asking, true);
  hanging.stop();
  reach.stop();
});

test('stopped (the page left the signed-in screens), it asks nothing more, waiting reads stop, and requests pass as they are', async () => {
  const { p, timers, screens, reach, asks } = setUp();
  p.down = true;
  await screens.post(RUN, {}).catch(() => undefined);
  const a = screens.post(READ, {}).catch((e: unknown) => e);
  await settle();
  reach.stop();
  const err = await a;
  assert.ok(err instanceof DOMException && err.name === 'AbortError');
  assert.deepEqual(timers.pending(), []);
  await timers.advance(600_000);
  assert.equal(asks(), 0);
  assert.equal(reach.state.unreached, false);
  // Stopped, the gate sends everything as it is, and hears nothing.
  const run = await screens.post(RUN, {}).catch((e: unknown) => e);
  assert.ok(run instanceof ApiError && run.code === NO_ANSWER, 'sent, not held back');
  assert.equal(reach.state.unreached, false);
});

test('the stand-alone question reads the program\'s state only, and stops after its limit', async () => {
  const p = fakeProgram();
  const timers = fakeTimers();
  assert.equal(await programQuestion(p.client, timers)(), true);
  assert.deepEqual(p.sent, ['GET /api/v1/state']);
  p.down = true;
  assert.equal(await programQuestion(p.client, timers)(), false);
  // A refusal is an answer.
  const refusing = new Client({ fetch: async () => json(401, { error: { code: 'sign_in_required' } }), storage: null });
  assert.equal(await programQuestion(refusing, timers)(), true);
  // A question that hangs is stopped at its limit and counts as no answer.
  let seenSignal: AbortSignal | undefined;
  const hanging = new Client({
    fetch: (_u, init) =>
      new Promise<Response>((_r, reject) => {
        seenSignal = init.signal ?? undefined;
        init.signal?.addEventListener('abort', () => reject(new DOMException('stopped', 'AbortError')));
      }),
    storage: null,
  });
  const q = programQuestion(hanging, timers)();
  await settle();
  assert.deepEqual(timers.pending(), [ASK_LIMIT_MS]);
  await timers.advance(ASK_LIMIT_MS);
  assert.equal(await q, false);
  assert.equal(seenSignal?.aborted, true);
});

test('the panel way\'s question reads the door\'s state only; a marked refusal leaves, a hold is said, any answer counts', async () => {
  const asked: string[] = [];
  const answers: Array<{ status: number; marked: boolean; retryAfter: boolean; data: unknown }> = [];
  const raw = async (method: 'GET' | 'POST', path: string) => {
    asked.push(`${method} ${path}`);
    return answers.shift()!;
  };
  const left: string[] = [];
  const held: unknown[] = [];
  const q = doorQuestion({ raw } as Pick<Client, 'raw'>, { leave: (to) => left.push(to), hold: (w) => held.push(w) });
  answers.push({ status: 0, marked: false, retryAfter: false, data: null });
  assert.equal(await q(), false);
  answers.push({ status: 200, marked: true, retryAfter: false, data: {} });
  assert.equal(await q(), true);
  answers.push({ status: 503, marked: true, retryAfter: true, data: null });
  assert.equal(await q(), true);
  assert.equal(held.length, 1);
  answers.push({ status: 401, marked: true, retryAfter: false, data: null });
  assert.equal(await q(), true);
  assert.equal(left.length, 1);
  assert.deepEqual([...new Set(asked)], ['GET /.celikpanel/state']);
});
