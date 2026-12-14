import assert from 'node:assert/strict';
import { test } from 'node:test';

import {
  ApiError,
  asideWords,
  BODY_MAX,
  BODY_TOO_LARGE,
  bodyBytes,
  Client,
  clientProgramOf,
  confirmTarget,
  connectionPath,
  consolePath,
  DOOR_HOLD,
  DOOR_LEFT,
  NO_ANSWER,
  offeredName,
  unknownOutcome,
  PAGE_KEY_STORAGE,
  PANEL_IN_FLIGHT,
  RAW_LIMIT_MS,
  type Env,
  type UploadAnswer,
} from './api.ts';
import { DOOR_SENT, type DoorReading } from './door.ts';
import { changesStructure, confirmGroups, runScript } from './run.ts';
import { safeFileName } from './transfer.ts';
import type { RunAnswer } from './wire.ts';

interface Seen {
  url: string;
  init: RequestInit;
}

function fakeEnv(answer: (url: string, init: RequestInit) => Response | Promise<Response>) {
  const store = new Map<string, string>();
  const seen: Seen[] = [];
  const env: Env = {
    fetch: async (url, init) => {
      seen.push({ url, init });
      return answer(url, init);
    },
    storage: {
      getItem: (k) => store.get(k) ?? null,
      setItem: (k, v) => void store.set(k, v),
      removeItem: (k) => void store.delete(k),
    },
  };
  return { env, store, seen };
}

const json = (status: number, body: unknown, headers: Record<string, string> = {}) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json', ...headers } });

const headersOf = (s: Seen) => s.init.headers as Record<string, string>;

test('the page key from sign-in is kept in session storage and sent back in a header, never in the address', async () => {
  const { env, store, seen } = fakeEnv((url) =>
    url.endsWith('/sign-in') ? new Response(null, { status: 204, headers: { 'X-CDM-Key': 'k-123' } }) : json(200, []),
  );
  const c = new Client(env);
  await c.post('/api/v1/sign-in', { password: 'a long password' });
  assert.equal(store.get(PAGE_KEY_STORAGE), 'k-123');
  await c.get('/api/v1/connections');
  const last = seen.at(-1)!;
  assert.equal(headersOf(last)['X-CDM-Key'], 'k-123');
  for (const s of seen) assert.ok(!s.url.includes('k-123'), 'the key is never in an address');
});

test('a request that changes something carries JSON and X-CDM-Request; a read carries neither', async () => {
  const { env, seen } = fakeEnv(() => new Response(null, { status: 204 }));
  const c = new Client(env);
  await c.post('/api/v1/presence');
  await c.del('/api/v1/connections/x');
  await c.put('/api/v1/connections/x', { name: 'n' });
  await c.get('/api/v1/state');
  for (const s of seen.slice(0, 3)) {
    assert.equal(headersOf(s)['Content-Type'], 'application/json');
    assert.equal(headersOf(s)['X-CDM-Request'], '1');
    assert.equal(typeof s.init.body, 'string');
  }
  assert.equal(seen[0]!.init.body, '{}');
  assert.equal(headersOf(seen[3]!)['X-CDM-Request'], undefined);
  assert.equal(seen[3]!.init.body, undefined);
  for (const s of seen) assert.equal(s.init.credentials, 'same-origin');
});

test('an error carries its status, code and words; the end of the sign-in forgets the key and tells the page', async () => {
  const { env, store } = fakeEnv((url) => {
    if (url.endsWith('/sign-in')) return json(429, { error: { code: 'too_many_attempts', message: 'm', state: '', position: -1, retry_after_seconds: 3 } });
    if (url.endsWith('/connections')) return json(401, { error: { code: 'sign_in_required', message: 'sign in to continue', state: '', position: -1 } });
    return json(422, { error: { code: 'not_found', message: 'relation "x" does not exist', state: '42P01', position: 15 } });
  });
  store.set(PAGE_KEY_STORAGE, 'k');
  const c = new Client(env);
  let ended = 0;
  c.onSignInEnded(() => ended++);

  const locked = await c.post('/api/v1/sign-in', { password: 'p' }).catch((e: unknown) => e);
  assert.ok(locked instanceof ApiError);
  assert.equal(locked.retryAfter, 3);
  assert.equal(ended, 0);

  const engine = await c.post('/api/v1/connections/a/read').catch((e: unknown) => e);
  assert.ok(engine instanceof ApiError);
  assert.equal(engine.status, 422);
  assert.equal(engine.code, 'not_found');
  assert.equal(engine.state, '42P01');
  assert.equal(engine.position, 15);

  const gone = await c.get('/api/v1/connections').catch((e: unknown) => e);
  assert.ok(gone instanceof ApiError);
  assert.equal(ended, 1);
  assert.equal(store.has(PAGE_KEY_STORAGE), false);
});

test('an invalid_request keeps the answer’s index, the place in the plan’s list it is about; anything but a whole number from 0 is none', async () => {
  const { env } = fakeEnv(() =>
    json(400, { error: { code: 'invalid_request', message: 'ops[0]: names no column', state: '', position: -1, field: 'rows', index: 4 } }),
  );
  const err = await new Client(env).post('/api/v1/connections/a/tables/plan', {}).catch((e: unknown) => e);
  assert.ok(err instanceof ApiError);
  assert.equal(err.index, 4);
  assert.equal(err.field, 'rows');
  const at = (index: unknown) => new ApiError(400, { code: 'invalid_request', message: '', index } as never).index;
  assert.equal(at(0), 0);
  for (const bad of [undefined, -1, 1.5, '2', null, Number.MAX_SAFE_INTEGER + 1]) assert.equal(at(bad), null, String(bad));
});

test('a program that does not answer is its own code, without the request in the message', async () => {
  const { env } = fakeEnv(() => {
    throw new TypeError('Failed to fetch');
  });
  const err = await new Client(env).post('/api/v1/sign-in', { password: 'secret words here' }).catch((e: unknown) => e);
  assert.ok(err instanceof ApiError);
  assert.equal(err.code, NO_ANSWER);
  assert.ok(!String(err.message).includes('secret'));
  assert.ok(!JSON.stringify(err).includes('secret'));
});

test('a request with no answer says what it may have done: a read nothing, a run that it may have run, anything else that it may have been done', async () => {
  const { env } = fakeEnv(() => {
    throw new TypeError('Failed to fetch');
  });
  const c = new Client(env);
  const of = async (p: Promise<unknown>) => ((await p.catch((e: unknown) => e)) as ApiError).unanswered;
  assert.equal(await of(c.get('/api/v1/connections')), 'nothing');
  assert.equal(await of(c.post('/api/v1/connections/a/read', {})), 'nothing');
  assert.equal(await of(c.post('/api/v1/connections/a/changes/plan', {})), 'nothing');
  assert.equal(await of(c.post('/api/v1/connections/a/changes/run', {})), 'run');
  assert.equal(await of(c.post('/api/v1/connections/a/consoles/k/run', {})), 'run');
  assert.equal(await of(c.post('/api/v1/connections', {})), 'done');
  // An answer, even a refusal, carries none.
  const answering = new Client(fakeEnv(() => json(500, { error: { code: 'internal' } })).env);
  assert.equal(await of(answering.post('/api/v1/connections/a/changes/run', {})), null);
});

test('a request of the screens with no answer is heard with its number and how many were sent by then; an answer, a stop, a raw read and a closed client are not', async () => {
  let down = true;
  const { env } = fakeEnv(async (_url, init) => {
    if (init.signal?.aborted) throw new DOMException('stopped', 'AbortError');
    if (down) throw new TypeError('Failed to fetch');
    return json(200, {});
  });
  const c = new Client(env);
  const heard: Array<[number, number]> = [];
  const off = c.onMiss((sent, soFar) => heard.push([sent, soFar]));
  await c.get('/api/v1/a').catch(() => undefined);
  await c.post('/api/v1/b', {}).catch(() => undefined);
  assert.deepEqual(heard, [
    [1, 1],
    [2, 2],
  ]);
  const stop = new AbortController();
  stop.abort();
  await c.get('/api/v1/c', stop.signal).catch(() => undefined);
  assert.equal((await c.raw('GET', '/.celikpanel/state')).status, 0);
  assert.equal(heard.length, 2, 'a stop and a raw read are not heard');
  down = false;
  await c.get('/api/v1/d');
  assert.equal(heard.length, 2, 'an answer is not a miss');
  down = true;
  off();
  await c.get('/api/v1/e').catch(() => undefined);
  assert.equal(heard.length, 2, 'not heard once unsubscribed');
  const closed = new Client(env);
  const after: number[] = [];
  closed.onMiss((sent) => after.push(sent));
  const going = closed.get('/api/v1/f').catch(() => undefined);
  closed.close();
  await going;
  assert.deepEqual(after, [], 'nothing heard once closed');
});

test('identifiers in a route are escaped', () => {
  assert.equal(connectionPath('a/b', '/open'), '/api/v1/connections/a%2Fb/open');
  assert.equal(consolePath('c', 'k?x', '/run'), '/api/v1/connections/c/consoles/k%3Fx/run');
});

test('a script that needs confirmation runs only when repeated with the token, unchanged', async () => {
  const done: RunAnswer = { results: [], in_transaction: false };
  const bodies: { script: string; confirmation?: string }[] = [];
  const { env } = fakeEnv((_url, init) => {
    const body = JSON.parse(String(init.body)) as { script: string; confirmation?: string };
    bodies.push(body);
    if (body.confirmation === 'tok' && body.script === 'DELETE FROM t') return json(200, done);
    return json(409, {
      error: { code: 'confirmation_required', message: '', state: '', position: -1 },
      statements: [{ text: 'DELETE FROM t', offset: 0, effect: 'destructive' }],
      confirmation: 'tok',
    });
  });
  const c = new Client(env);
  const first = await runScript(c, 'c', 'k', 'DELETE FROM t');
  assert.equal(first.kind, 'confirm');
  if (first.kind !== 'confirm') return;
  assert.equal(first.script, 'DELETE FROM t');
  assert.deepEqual(first.statements.map((s) => s.effect), ['destructive']);
  assert.deepEqual(bodies[0], { script: 'DELETE FROM t' }, 'the first request carries no confirmation');
  const second = await runScript(c, 'c', 'k', first.script, first.token);
  assert.equal(second.kind, 'done');
  assert.deepEqual(bodies[1], { script: 'DELETE FROM t', confirmation: 'tok' });
});

test('a busy console is an error, not a confirmation', async () => {
  const { env } = fakeEnv(() => json(409, { error: { code: 'busy', message: 'm', state: '', position: -1 } }));
  const err = await runScript(new Client(env), 'c', 'k', 'SELECT 1').catch((e: unknown) => e);
  assert.ok(err instanceof ApiError && err.code === 'busy');
});

test('a run that may change the structure lists the tree again', () => {
  const r = (effect: string): RunAnswer => ({
    results: [{ statement: { text: '', offset: 0, effect: effect as 'read' }, sets: [], error: null }],
    in_transaction: false,
  });
  assert.equal(changesStructure(r('read')), false);
  assert.equal(changesStructure(r('write')), false);
  assert.equal(changesStructure(r('structure')), true);
  assert.equal(changesStructure(r('destructive')), true);
  assert.equal(changesStructure(r('unknown')), true);
});

test('any 401 ends the signed-in page at once, whatever its code says', async () => {
  for (const code of ['sign_in_required', 'unknown_code', '']) {
    const { env, store } = fakeEnv(() => json(401, { error: { code, message: '', state: '', position: -1 } }));
    store.set(PAGE_KEY_STORAGE, 'k');
    const c = new Client(env);
    let ended = 0;
    c.onSignInEnded(() => ended++);
    await c.get('/api/v1/connections').catch(() => undefined);
    assert.equal(ended, 1, `code ${JSON.stringify(code)}`);
    assert.equal(store.has(PAGE_KEY_STORAGE), false);
  }
  const { env } = fakeEnv(() => json(403, { error: { code: 'forbidden', message: '', state: '', position: -1 } }));
  const c = new Client(env);
  let ended = 0;
  c.onSignInEnded(() => ended++);
  await c.get('/api/v1/connections').catch(() => undefined);
  assert.equal(ended, 0, 'a 403 is not the end of the sign-in');
});

test('no request follows a redirect: each one fails instead of going to another address', async () => {
  const { env, seen } = fakeEnv(() => json(200, {}));
  const c = new Client(env);
  await c.get('/api/v1/state');
  await c.post('/api/v1/connections/a/read', {});
  await c.put('/api/v1/connections/a', {});
  await c.del('/api/v1/connections/a');
  assert.equal(seen.length, 4);
  for (const s of seen) assert.equal(s.init.redirect, 'error', `${s.init.method} ${s.url}`);
});

test('a confirmation answer carries each statement’s number, the total and what the statements run on', async () => {
  const connection = { id: 'c1', name: 'main', version: 2, driver: 'stub', values: { host: 'db' }, secrets_set: ['password'] };
  const place = { path: ['app', 'b'], search: ['pg_catalog', 'b'], user: 'u' };
  const { env } = fakeEnv(() =>
    json(409, {
      error: { code: 'confirmation_required', message: '', state: '', position: -1 },
      statements: [{ text: 'DELETE FROM t', offset: 9, effect: 'destructive', index: 2 }],
      statements_total: 2,
      target: { connection, opened_path: ['app', 'public'], place },
      confirmation: 'tok',
    }),
  );
  const out = await runScript(new Client(env), 'c1', 'k1', 'SELECT 1; DELETE FROM t');
  assert.equal(out.kind, 'confirm');
  if (out.kind !== 'confirm') return;
  assert.equal(out.statements[0]!.index, 2);
  assert.equal(out.total, 2);
  assert.deepEqual(out.target, { connection, openedPath: ['app', 'public'], place, placeUnknown: null });
  // An answer without them (an older program) says nothing rather than guessing.
  const { env: old } = fakeEnv(() => json(409, { error: { code: 'confirmation_required', message: '' }, statements: [], confirmation: 't' }));
  const before = await runScript(new Client(old), 'c1', 'k1', 'DELETE FROM t');
  assert.equal(before.kind === 'confirm' && before.total, null);
  assert.equal(before.kind === 'confirm' && before.target, null);
});

test('the place of a confirmation: known, not known and why, and an incomplete one never taken as a place', () => {
  const connection = { id: 'c1', name: 'main', version: 2, driver: 'stub', values: {}, secrets_set: [] };
  assert.deepEqual(confirmTarget({ connection, opened_path: [], place_unknown: 'not_now' }), { connection, openedPath: [], place: null, placeUnknown: 'not_now' });
  assert.deepEqual(confirmTarget({ connection, opened_path: ['d'], place_unknown: 'error' })?.placeUnknown, 'error');
  assert.equal(confirmTarget({ connection, opened_path: ['d'], place_unknown: 'later' })?.placeUnknown, 'other', 'a reason the page does not know is still said as not known');
  // A place without its user is not taken as a place.
  const partial = confirmTarget({ connection, opened_path: ['d'], place: { path: ['d'], search: [] } });
  assert.equal(partial?.place, null);
  assert.equal(partial?.placeUnknown, 'other');
  assert.equal(confirmTarget({ connection, opened_path: ['d'], place: { path: ['d'], search: [1], user: 'u' } })?.place, null, 'names are texts');
  // An empty path is a place (no default database), not a missing one.
  assert.deepEqual(confirmTarget({ connection, opened_path: [], place: { path: [], search: [], user: 'u@h' } })?.place, { path: [], search: [], user: 'u@h' });
  // Without the opened path the answer is not a target the window can name.
  assert.equal(confirmTarget({ connection }), null);
  assert.equal(confirmTarget({ connection, opened_path: [1] as unknown as string[] }), null);
  assert.equal(confirmTarget(undefined), null);
});

test('the confirmation’s session statements are a group of their own, before the statements that ask, none left out', async () => {
  const { env } = fakeEnv(() =>
    json(409, {
      error: { code: 'confirmation_required', message: '' },
      statements: [
        { text: 'set search_path to b', offset: 0, effect: 'session', index: 1 },
        { text: 'begin', offset: 22, effect: 'transaction', index: 2 },
        { text: 'drop table t', offset: 29, effect: 'destructive', index: 3 },
        { text: 'set role r', offset: 43, effect: 'session', index: 4 },
        { text: 'frob', offset: 55, effect: 'unknown', index: 5 },
      ],
      statements_total: 6,
      confirmation: 'tok',
    }),
  );
  const out = await runScript(new Client(env), 'c1', 'k1', 'set search_path to b; begin; drop table t; set role r; frob; select 1');
  assert.equal(out.kind, 'confirm');
  if (out.kind !== 'confirm') return;
  const groups = confirmGroups(out.statements);
  assert.deepEqual(groups.before.map((s) => s.index), [1, 2, 4], 'every session and transaction statement, in script order');
  assert.deepEqual(groups.asked.map((s) => s.index), [3, 5], 'only the statements that ask');
  assert.equal(groups.before.length + groups.asked.length, out.statements.length, 'none left out');
  assert.ok(groups.before.every((s) => s.effect === 'session' || s.effect === 'transaction'));
});

test('a 401 that answers a call sent under an earlier sign-in ends nothing of the present one', async () => {
  let releaseRead: (r: Response) => void = () => undefined;
  const { env, store } = fakeEnv((url) => {
    if (url.endsWith('/sign-in')) return new Response(null, { status: 204, headers: { 'X-CDM-Key': 'new' } });
    if (url.endsWith('/read')) return new Promise<Response>((resolve) => (releaseRead = resolve));
    return json(401, { error: { code: 'sign_in_required', message: '' } });
  });
  store.set(PAGE_KEY_STORAGE, 'old');
  const c = new Client(env);
  let ended = 0;
  c.onSignInEnded(() => ended++);
  // A read under way under the old sign-in; the page signs in again meanwhile.
  const read = c.post('/api/v1/connections/a/read').catch((e: unknown) => e);
  await c.post('/api/v1/sign-in', { password: 'p' });
  // The new sign-in cut the old one's read: it answers 401, late.
  releaseRead(json(401, { error: { code: 'sign_in_required', message: '' } }));
  const err = await read;
  assert.ok(err instanceof ApiError && err.status === 401, 'the late call still fails');
  assert.equal(ended, 0, 'the present sign-in is not ended');
  assert.equal(store.get(PAGE_KEY_STORAGE), 'new', 'its key is kept');
  // A 401 to a call of the present sign-in still ends it.
  await c.get('/api/v1/connections').catch(() => undefined);
  assert.equal(ended, 1);
  assert.equal(store.get(PAGE_KEY_STORAGE), undefined);
});

// --- the panel way: the door in front of the program ------------------------

const MARK = { 'X-CelikPanel-Door': '1' };

test('a marked refusal is the door\'s: it is followed, and never ends the sign-in as the program\'s 401 does', async () => {
  const { env } = fakeEnv(() => json(401, { error: { code: 'IDLE', message: 'the door\'s own words' } }, MARK));
  const c = new Client(env);
  const door: DoorReading[] = [];
  let ended = 0;
  c.onDoor((r) => door.push(r));
  c.onSignInEnded(() => ended++);
  await assert.rejects(c.get('/api/v1/connections'), (e: unknown) => e instanceof ApiError && e.code === DOOR_LEFT && e.detail === '' && !e.message.includes('own words'));
  assert.deepEqual(door, [{ kind: 'leave', to: '/.celikpanel/ended?c=IDLE' }]);
  assert.equal(ended, 0);
});

test('a marked 429, or 503 with Retry-After, is held in place; a marked 204 or 200 is passed', async () => {
  for (const res of [() => json(429, { error: { code: 'HELD' } }, MARK), () => json(503, { error: { code: 'HELD' } }, { ...MARK, 'Retry-After': '5' })]) {
    const c = new Client(fakeEnv(res).env);
    const door: DoorReading[] = [];
    c.onDoor((r) => door.push(r));
    await assert.rejects(c.get('/api/v1/x'), (e: unknown) => e instanceof ApiError && e.code === DOOR_HOLD && e.doorWords === null);
    assert.deepEqual(door, [{ kind: 'hold', words: null, sent: 'unsaid' }]);
  }
  // The door's sentence goes with the hold, to be said in place; the error's own words stay empty.
  const said = new Client(fakeEnv(() => json(503, { error: { code: 'DBM_BUSY', message: 'Busy now.', message_tr: 'Şu an meşgul.' } }, { ...MARK, 'Retry-After': '5' })).env);
  await assert.rejects(said.get('/api/v1/x'), (e: unknown) => e instanceof ApiError && e.code === DOOR_HOLD && e.detail === '' && e.doorWords?.en === 'Busy now.' && e.doorWords.tr === 'Şu an meşgul.');
  const ok = new Client(fakeEnv(() => json(200, { a: 1 }, MARK)).env);
  assert.deepEqual(await ok.get('/api/v1/x'), { a: 1 });
});

test('every answer to a request of the screens is heard with its number and how many were sent by then; raw reads and no answer are not', async () => {
  let release: (r: Response) => void = () => undefined;
  const answers: Array<() => Response | Promise<Response>> = [
    () => new Promise<Response>((r) => (release = r)),
    () => json(429, { error: { code: 'DBM_TOO_MANY' } }, MARK),
    () => json(409, { error: { code: 'connection_busy', message: '' } }),
  ];
  let fail = false;
  const c = new Client(
    fakeEnv((url) => {
      if (fail) throw new TypeError('no answer');
      return url === '/.celikpanel/state' ? json(200, {}, MARK) : answers.shift()!();
    }).env,
  );
  const heard: Array<[string, number, number]> = [];
  c.onAnswer((r, sent, soFar) => heard.push([r.kind, sent, soFar]));
  assert.equal(c.sent(), 0);
  const first = c.get('/api/v1/a');
  await assert.rejects(c.get('/api/v1/b'), (e: unknown) => e instanceof ApiError && e.code === DOOR_HOLD);
  await assert.rejects(c.get('/api/v1/c'), (e: unknown) => e instanceof ApiError && e.code === 'connection_busy');
  release(json(200, {}));
  await first;
  await c.raw('GET', '/.celikpanel/state');
  fail = true;
  await assert.rejects(c.get('/api/v1/d'), (e: unknown) => e instanceof ApiError && e.code === NO_ANSWER);
  assert.deepEqual(heard, [
    ['hold', 2, 2],
    ['program', 3, 3],
    ['program', 1, 3],
  ]);
  assert.equal(c.sent(), 4, 'the request with no answer was sent, and counts');
});

test('every answer is heard with whether its request may change something: a run or a change yes, a read or a plan no', async () => {
  const c = new Client(fakeEnv(() => json(503, { error: { code: 'DBM_NOT_ANSWERING' } }, { ...MARK, 'Retry-After': '5', [DOOR_SENT]: '1' })).env);
  const heard: Array<[string, boolean]> = [];
  c.onAnswer((_r, _sent, _soFar, changes) => heard.push(['', changes]));
  const cases: Array<[string, () => Promise<unknown>, boolean]> = [
    ['a read', () => c.post(connectionPath('c1', '/list'), { path: [] }), false],
    ['a plan', () => c.post(connectionPath('c1', '/changes/plan'), {}), false],
    ['a console run', () => c.post(connectionPath('c1', '/consoles/k1/run'), {}), true],
    ['a change run', () => c.post(connectionPath('c1', '/changes/run'), {}), true],
    ['a close', () => c.post(connectionPath('c1', '/close'), {}), true],
    ['a GET', () => c.get(connectionPath('c1', '')), false],
  ];
  for (const [label, send, changes] of cases) {
    heard.length = 0;
    await assert.rejects(send(), (e: unknown) => e instanceof ApiError && e.code === DOOR_HOLD, label);
    assert.deepEqual(heard, [['', changes]], label);
  }
});

test('an answer of the program that copies a door\'s code is the program\'s own error, never followed', async () => {
  const { env } = fakeEnv(() => json(401, { error: { code: 'IDLE', message: 'm' } }));
  const c = new Client(env);
  const door: DoorReading[] = [];
  let ended = 0;
  c.onDoor((r) => door.push(r));
  c.onSignInEnded(() => ended++);
  await assert.rejects(c.get('/api/v1/connections'), (e: unknown) => e instanceof ApiError && e.code === 'IDLE' && e.status === 401);
  assert.deepEqual(door, []);
  assert.equal(ended, 1, 'the program\'s 401 ends the sign-in as always');
  const too = new Client(fakeEnv(() => json(429, { error: { code: 'too_many_answers', message: 'm' } }, { 'Retry-After': '2' })).env);
  const tooDoor: DoorReading[] = [];
  too.onDoor((r) => tooDoor.push(r));
  await assert.rejects(too.get('/api/v1/x'), (e: unknown) => e instanceof ApiError && e.code === 'too_many_answers');
  assert.equal(tooDoor.length, 0);
});

test('the window\'s headers go with every request and raw read; the client adds nothing of its own to them', async () => {
  const { env, seen } = fakeEnv(() => json(200, {}));
  env.windowHeaders = (path): Record<string, string> => (path.startsWith('/api/v1/') || path.startsWith('/.celikpanel/') ? { 'X-CDM-Window': 'w-key' } : {});
  const c = new Client(env);
  await c.get('/api/v1/state');
  await c.post('/api/v1/connections/x/open');
  await c.raw('GET', '/.celikpanel/state');
  await c.raw('POST', '/.celikpanel/activity');
  assert.deepEqual(seen.map((s) => headersOf(s)['X-CDM-Window']), ['w-key', 'w-key', 'w-key', 'w-key']);
  for (const s of seen) assert.ok(!s.url.includes('w-key'));
});

test('raw reads say the status, the mark and Retry-After, and count as no request of the screens', async () => {
  let release: () => void = () => undefined;
  const { env } = fakeEnv((url) =>
    url === '/slow' ? new Promise<Response>((r) => (release = () => r(json(200, {})))) : json(503, { error: { code: 'HELD' } }, { ...MARK, 'Retry-After': '1' }),
  );
  const c = new Client(env);
  assert.deepEqual(await c.raw('GET', '/.celikpanel/state'), { status: 503, marked: true, retryAfter: true, data: { error: { code: 'HELD' } } });
  const nothing = new Client({ ...env, fetch: async () => Promise.reject(new TypeError('failed')) });
  assert.deepEqual(await nothing.raw('GET', '/.celikpanel/state'), { status: 0, marked: false, retryAfter: false, data: null });
  assert.equal(c.busy(), false);
  const slow = c.get('/slow');
  assert.equal(c.busy(), true, 'a request of the screens under way');
  release();
  await slow;
  assert.equal(c.busy(), false);
});

test('memory only: nothing goes to session storage, and what was there is removed', async () => {
  const { env, store } = fakeEnv(() => new Response(null, { status: 204, headers: { 'X-CDM-Key': 'k-9' } }));
  store.set(PAGE_KEY_STORAGE, 'left-by-the-stand-alone-way');
  const c = new Client(env);
  c.memoryOnly();
  assert.equal(store.has(PAGE_KEY_STORAGE), false);
  await c.post('/api/v1/x');
  assert.equal(store.size, 0);
});

test('once closed, nothing more is sent and a late answer changes nothing', async () => {
  let release: () => void = () => undefined;
  const { env, seen } = fakeEnv(() => new Promise<Response>((r) => (release = () => r(json(200, { late: true })))));
  const c = new Client(env);
  const late = c.get('/api/v1/x');
  c.close();
  release();
  await assert.rejects(late, (e: unknown) => e instanceof ApiError && e.code === 'sign_in_required');
  await assert.rejects(c.get('/api/v1/y'), (e: unknown) => e instanceof ApiError && e.code === 'sign_in_required');
  // A read that went out would wait on a fetch this test never answers: it would lose the race.
  const sent = new Promise((r) => setTimeout(() => r('sent'), 50));
  assert.deepEqual(await Promise.race([c.raw('GET', '/.celikpanel/state'), sent]), { status: 0, marked: false, retryAfter: false, data: null });
  assert.equal(seen.length, 1);
  // Only the one read asked even when closed goes: the door's state after the program's end.
  const asked = c.raw('GET', '/.celikpanel/state', { evenClosed: true });
  release();
  assert.deepEqual(await asked, { status: 200, marked: false, retryAfter: false, data: { late: true } });
  assert.equal(seen.length, 2);
});

test('the door\'s start and end: the request\'s own headers, no body at all, and the end goes on when the page leaves', async () => {
  const { env, seen } = fakeEnv(() => new Response(null, { status: 204, headers: MARK }));
  const c = new Client(env);
  await c.raw('POST', '/.celikpanel/start', { headers: { 'X-CDM-Start': 'code' }, noBody: true });
  await c.raw('POST', '/.celikpanel/end', { noBody: true, keepalive: true });
  for (const s of seen) {
    assert.equal(s.init.body, undefined);
    assert.equal(headersOf(s)['Content-Type'], undefined);
  }
  assert.equal(headersOf(seen[0]!)['X-CDM-Start'], 'code');
  assert.equal(seen[0]!.init.keepalive, undefined);
  assert.equal(seen[1]!.init.keepalive, true);
  for (const s of seen) assert.ok(!s.url.includes('code'));
});

/** Timers the test moves by hand: only setTimeout and clearTimeout, which raw() uses. */
function handTimers() {
  let now = 0;
  let seq = 0;
  const jobs = new Map<number, { at: number; fn: () => void }>();
  return {
    timers: {
      setTimeout: (fn: () => void, ms: number) => {
        jobs.set(++seq, { at: now + ms, fn });
        return seq;
      },
      clearTimeout: (h: unknown) => void jobs.delete(h as number),
    },
    pending: () => jobs.size,
    async advance(ms: number) {
      now += ms;
      for (const [id, j] of [...jobs]) {
        if (j.at <= now) {
          jobs.delete(id);
          j.fn();
        }
      }
      for (let i = 0; i < 10; i++) await Promise.resolve();
    },
  };
}

test('a raw read has a time limit: past it, it is stopped and answers as no answer', async () => {
  assert.equal(RAW_LIMIT_MS, 15_000);
  const clock = handTimers();
  let stopped = 0;
  // The door (or the network) never answers, and this fetch does not even heed the stop.
  const { env } = fakeEnv((_url, init) => {
    init.signal?.addEventListener('abort', () => stopped++);
    return new Promise<Response>(() => undefined);
  });
  env.timers = clock.timers;
  const c = new Client(env);
  let got: unknown = 'none yet';
  void c.raw('GET', '/.celikpanel/state').then((a) => (got = a));
  await clock.advance(RAW_LIMIT_MS - 1);
  assert.equal(got, 'none yet', 'within the limit the read is waited for');
  await clock.advance(1);
  assert.deepEqual(got, { status: 0, marked: false, retryAfter: false, data: null });
  assert.equal(stopped, 1, 'the request itself is stopped');

  // An answer whose body never ends is no answer either.
  const body = new ReadableStream<Uint8Array>({ start: () => undefined });
  const half = fakeEnv(() => new Response(body, { status: 200, headers: MARK }));
  half.env.timers = clock.timers;
  let gotHalf: unknown = 'none yet';
  void new Client(half.env).raw('POST', '/.celikpanel/activity').then((a) => (gotHalf = a));
  await clock.advance(RAW_LIMIT_MS);
  assert.deepEqual(gotHalf, { status: 0, marked: false, retryAfter: false, data: null });

  // A slow read that answers within the limit is taken as it is, and leaves no timer behind.
  let release: () => void = () => undefined;
  const slow = fakeEnv(() => new Promise<Response>((r) => (release = () => r(json(200, { idle_seconds_left: 5 }, MARK)))));
  slow.env.timers = clock.timers;
  const asked = new Client(slow.env).raw('GET', '/.celikpanel/state');
  await clock.advance(RAW_LIMIT_MS - 1_000);
  release();
  assert.deepEqual(await asked, { status: 200, marked: true, retryAfter: false, data: { idle_seconds_left: 5 } });
  assert.equal(clock.pending(), 0);
});

test('neither a raw read nor a request of the screens follows a redirect: it fails as no answer', async () => {
  // A fetch asked with redirect "error" rejects on a redirect; this one does so only when asked that way.
  const redirecting = fakeEnv((_url, init) => (init.redirect === 'error' ? Promise.reject(new TypeError('redirect')) : json(200, { followed: true })));
  const c = new Client(redirecting.env);
  assert.deepEqual(await c.raw('GET', '/.celikpanel/state'), { status: 0, marked: false, retryAfter: false, data: null });
  await assert.rejects(c.get('/api/v1/state'), (e: unknown) => e instanceof ApiError && e.code === NO_ANSWER);
  for (const s of redirecting.seen) assert.equal(s.init.redirect, 'error');
});

test('a body over 1 MiB, counted in UTF-8 bytes, is never sent: the page\'s own error, in both ways', async () => {
  assert.equal(BODY_MAX, 1_048_576);
  assert.equal(bodyBytes('a'), 1);
  assert.equal(bodyBytes('ş'), 2, 'one character, two bytes');
  assert.equal(bodyBytes('😀'), 4);
  const { env, seen } = fakeEnv(() => json(200, {}));
  const c = new Client(env);
  // The body is the JSON text: {"sql":"…"} adds 10 bytes around the statement.
  const around = bodyBytes(JSON.stringify({ sql: '' }));
  await c.post('/api/v1/run', { sql: 'a'.repeat(BODY_MAX - around) });
  assert.equal(seen.length, 1, 'exactly 1 MiB goes');
  assert.equal(bodyBytes(seen[0]!.init.body as string), BODY_MAX);
  // One more byte: nothing goes.
  await assert.rejects(c.post('/api/v1/run', { sql: 'a'.repeat(BODY_MAX - around + 1) }), (e: unknown) => e instanceof ApiError && e.code === BODY_TOO_LARGE && e.status === 413);
  // Fewer characters than the bound, more bytes: refused by bytes.
  const chars = Math.floor((BODY_MAX - around) / 2) + 1;
  assert.ok(chars < BODY_MAX);
  await assert.rejects(c.put('/api/v1/x', { sql: 'ş'.repeat(chars) }), (e: unknown) => e instanceof ApiError && e.code === BODY_TOO_LARGE);
  assert.equal(seen.length, 1, 'nothing more was sent');
  assert.equal(c.busy(), false);
  // The panel way: the same, and the door never hears of it.
  const panel = new Client(env);
  panel.memoryOnly();
  panel.inFlightLimit(PANEL_IN_FLIGHT);
  const door: DoorReading[] = [];
  panel.onDoor((r) => door.push(r));
  await assert.rejects(panel.post('/api/v1/run', { sql: 'x'.repeat(BODY_MAX) }), (e: unknown) => e instanceof ApiError && e.code === BODY_TOO_LARGE);
  assert.equal(seen.length, 1);
  assert.deepEqual(door, []);
  // Every body is a string of known length, never a stream.
  await c.post('/api/v1/x', { a: 1 });
  assert.equal(typeof seen.at(-1)!.init.body, 'string');
});

test('the panel way keeps at most six requests under way; the others wait their turn in order', async () => {
  const pending: Array<{ url: string; answer: () => void }> = [];
  let most = 0;
  let under = 0;
  const env: Env = {
    fetch: (url) =>
      new Promise<Response>((resolve) => {
        under += 1;
        most = Math.max(most, under);
        pending.push({
          url,
          answer: () => {
            under -= 1;
            resolve(json(200, { url }));
          },
        });
      }),
    storage: null,
  };
  const c = new Client(env);
  c.inFlightLimit(PANEL_IN_FLIGHT);
  assert.equal(PANEL_IN_FLIGHT, 6);
  assert.ok(PANEL_IN_FLIGHT < 8, 'below the door\'s eight');
  const stop = new AbortController();
  const asked = Array.from({ length: 20 }, (_, i) => c.get(`/api/v1/r${i}`, i === 8 ? stop.signal : undefined).catch((e: unknown) => e));
  await settle();
  assert.equal(pending.length, 6, 'six went');
  assert.equal(c.busy(), true);
  // One waiting is stopped: it leaves the line and never goes.
  stop.abort();
  await settle();
  const order: string[] = pending.map((p) => p.url);
  while (pending.length > 0) {
    pending.shift()!.answer();
    await settle();
    for (const p of pending) if (!order.includes(p.url)) order.push(p.url);
    assert.ok(under <= PANEL_IN_FLIGHT);
  }
  const answers = await Promise.all(asked);
  assert.equal(most, PANEL_IN_FLIGHT, 'never more than six at once');
  assert.deepEqual(order, Array.from({ length: 20 }, (_, i) => `/api/v1/r${i}`).filter((u) => u !== '/api/v1/r8'), 'in the order they were asked');
  assert.ok(answers[8] instanceof DOMException && answers[8].name === 'AbortError');
  assert.equal(c.busy(), false);
  // The stopped one took no place: six go at once again.
  const again = Array.from({ length: 7 }, (_, i) => c.get(`/api/v1/a${i}`));
  await settle();
  assert.equal(pending.length, 6, 'all six places are free again');
  while (pending.length > 0) {
    pending.shift()!.answer();
    await settle();
  }
  await Promise.all(again);
  // The stand-alone way has no such limit.
  const free = new Client(env);
  for (let i = 0; i < 10; i++) void free.get(`/api/v1/f${i}`);
  await settle();
  assert.equal(pending.length, 10);
  for (const p of pending.splice(0)) p.answer();
});

test('a 429 of the door that comes anyway is held in place, and the request can be asked again', async () => {
  let n = 0;
  const { env } = fakeEnv(() => (++n === 1 ? json(429, { error: { code: 'DBM_TOO_MANY', message: 'Too many.', message_tr: 'Çok fazla.' } }, { ...MARK, 'Retry-After': '2' }) : json(200, { ok: true })));
  const c = new Client(env);
  c.inFlightLimit(PANEL_IN_FLIGHT);
  const door: DoorReading[] = [];
  c.onDoor((r) => door.push(r));
  await assert.rejects(c.get('/api/v1/x'), (e: unknown) => e instanceof ApiError && e.code === DOOR_HOLD);
  assert.deepEqual(door, [{ kind: 'hold', words: { en: 'Too many.', tr: 'Çok fazla.' }, sent: 'unsaid' }]);
  assert.deepEqual(await c.get('/api/v1/x'), { ok: true });
  assert.equal(c.busy(), false);
});

async function settle(): Promise<void> {
  for (let i = 0; i < 20; i++) await Promise.resolve();
}

test('details are kept only as plain words', () => {
  const e = new ApiError(409, { code: 'connection_busy', message: 'm', details: ['console_transaction', 'Console', 'a b', 'request', 7 as unknown as string] });
  assert.deepEqual(e.details, ['console_transaction', 'request']);
  assert.deepEqual(new ApiError(409, { code: 'busy', message: 'm' }).details, []);
});

const JOB = '/api/v1/transfers/0123456789abcdef0123456789abcdef';

// The door answers a hold also after it wrote the request to the program
// (the connection to it broke, or the door refused its answer): only its
// header's exact 0 says the request was certainly not passed on.
test('a hold of the door carries what the request may have done, unless the door said it did not pass it on', async () => {
  let sent: string | null = null;
  const { env } = fakeEnv(() =>
    json(503, { error: { code: 'DBM_NOT_ANSWERING', message: 'Held.', message_tr: 'Tutuldu.' } }, { ...MARK, 'Retry-After': '5', ...(sent === null ? {} : { [DOOR_SENT]: sent }) }),
  );
  const c = new Client(env);
  const missed: number[] = [];
  c.onMiss((n) => missed.push(n));
  const of = async (p: Promise<unknown>) => (await p.catch((e: unknown) => e)) as ApiError;
  for (const value of ['1', null, 'yes']) {
    sent = value;
    const run = await of(c.post('/api/v1/connections/a/changes/run', {}));
    assert.equal(run.code, DOOR_HOLD, 'a hold stays a hold');
    assert.equal(run.unanswered, 'run', `${value}: it may have run`);
    assert.equal(unknownOutcome(run), 'run');
    assert.equal(run.doorWords?.en, 'Held.', 'the door\'s sentence goes with it');
    assert.equal(run.doorSent, value === '1' ? 'yes' : 'unsaid', `${value}: what the door said goes with it`);
    // Beside the page's words only when the door said it passed it on.
    assert.deepEqual(asideWords(run), value === '1' ? { en: 'Held.', tr: 'Tutuldu.' } : null, `${value}`);
    const read = await of(c.get('/api/v1/connections/a'));
    assert.equal(asideWords(read), null, `${value}: a held read is said as before, never beside`);
    assert.equal(read.doorWords?.en, 'Held.');
    assert.equal((await of(c.post('/api/v1/connections/a/consoles/k/run', {}))).unanswered, 'run');
    assert.equal((await of(c.del('/api/v1/connections/a/consoles/k'))).unanswered, 'done');
    assert.equal((await of(c.post('/api/v1/connections/a/close', {}))).unanswered, 'done');
    assert.equal((await of(c.post('/api/v1/connections/a/read', {}))).unanswered, 'nothing', 'a read changed nothing');
    assert.equal((await of(c.get('/api/v1/connections/a'))).unanswered, 'nothing');
    assert.equal(unknownOutcome(await of(c.get('/api/v1/connections/a'))), null);
  }
  sent = '0';
  for (const [method, path] of [['POST', '/api/v1/connections/a/changes/run'], ['DELETE', '/api/v1/connections/a/consoles/k'], ['POST', '/api/v1/connections/a/close']] as const) {
    const e = await of(method === 'POST' ? c.post(path, {}) : c.del(path));
    assert.equal(e.code, DOOR_HOLD);
    assert.equal(e.unanswered, 'nothing', `${method} ${path}: not passed on, so it did nothing`);
    assert.equal(e.doorSent, 'no');
    assert.equal(unknownOutcome(e), null);
    assert.equal(asideWords(e), null, 'its sentence is said in place, as before');
  }
  assert.deepEqual(missed, [], 'a hold is an answer, never a miss');
});

test('the one question "may it have run or been done": a request sent without an answer, or held by the door after it may have passed it on', () => {
  for (const u of ['run', 'done'] as const) {
    assert.equal(unknownOutcome(new ApiError(0, { code: NO_ANSWER, message: '' }, { unanswered: u })), u);
    assert.equal(unknownOutcome(new ApiError(503, { code: DOOR_HOLD, message: '' }, { unanswered: u })), u);
    assert.equal(unknownOutcome(new ApiError(429, { code: DOOR_HOLD, message: '' }, { unanswered: u })), u);
    // Any other answer is an answer: what it says decides.
    assert.equal(unknownOutcome(new ApiError(500, { code: 'internal_error', message: '' }, { unanswered: u })), null);
    assert.equal(unknownOutcome(new ApiError(401, { code: DOOR_LEFT, message: '' }, { unanswered: u })), null);
  }
  for (const extra of [{ unanswered: 'nothing' as const }, {}]) {
    assert.equal(unknownOutcome(new ApiError(0, { code: NO_ANSWER, message: '' }, extra)), null);
    assert.equal(unknownOutcome(new ApiError(503, { code: DOOR_HOLD, message: '' }, extra)), null);
  }
  assert.equal(unknownOutcome(new TypeError('x')), null);
  assert.equal(unknownOutcome(null), null);
});

test('a file sent and held by the door after it may have passed it on may or may not have arrived; a file fetched and held changed nothing', async () => {
  const { env } = fakeEnv(() => json(503, { error: { code: 'DBM_BAD_ANSWER' } }, { ...MARK, 'Retry-After': '5', [DOOR_SENT]: '1' }));
  let header = '1';
  env.upload = async () => ({ status: 503, headers: new Headers({ ...MARK, 'Retry-After': '5', [DOOR_SENT]: header }), text: JSON.stringify({ error: { code: 'DBM_BAD_ANSWER' } }) });
  const c = new Client(env);
  // Each hold is heard with whether its request may change something: a file sent yes, a file fetched no.
  const heard: Array<[string, boolean]> = [];
  c.onAnswer((r, _sent, _soFar, changes) => heard.push([r.kind, changes]));
  const put = await c.upload(`${JOB}/file`, new Blob(['x']), () => {}, new AbortController().signal).catch((e: unknown) => e);
  assert.ok(put instanceof ApiError && put.code === DOOR_HOLD && put.unanswered === 'done');
  assert.deepEqual(heard, [['hold', true]], 'a file sent may change something');
  header = '0';
  const notSent = await c.upload(`${JOB}/file`, new Blob(['x']), () => {}, new AbortController().signal).catch((e: unknown) => e);
  assert.ok(notSent instanceof ApiError && notSent.code === DOOR_HOLD && notSent.unanswered === 'nothing');
  assert.deepEqual(heard[1], ['hold', true], 'a file sent may change something, also when the door says it kept it back');
  heard.length = 0;
  const got = await c.download(`${JOB}/file`).catch((e: unknown) => e);
  assert.ok(got instanceof ApiError && got.code === DOOR_HOLD && got.unanswered === 'nothing');
  assert.deepEqual(heard, [['hold', false]], 'a file fetched changes nothing');
});

test('a file is sent as the body of a PUT with the page key, its progress told, and its answer read as any other', async () => {
  const sent: Array<{ path: string; headers: Record<string, string>; size: number }> = [];
  const { env } = fakeEnv(() => json(200, []));
  env.storage!.setItem(PAGE_KEY_STORAGE, 'k-1');
  env.upload = async (path, headers, body, progress) => {
    sent.push({ path, headers, size: body.size });
    progress(2, 4);
    progress(4, 4);
    return { status: 202, headers: new Headers({ 'Content-Type': 'application/json' }), text: JSON.stringify({ id: 'j', state: 'inspecting' }) };
  };
  const c = new Client(env);
  const told: string[] = [];
  const out = await c.upload<{ state: string }>(`${JOB}/file`, new Blob(['abcd']), (s, n) => told.push(`${s}/${n}`), new AbortController().signal);
  assert.equal(out.state, 'inspecting');
  assert.deepEqual(told, ['2/4', '4/4']);
  assert.equal(sent[0]!.headers['X-CDM-Key'], 'k-1');
  assert.equal(sent[0]!.headers['Content-Type'], 'application/octet-stream');
  assert.equal(sent[0]!.headers['X-CDM-Request'], '1');
  assert.equal(sent[0]!.size, 4);
  assert.equal(c.sent(), 1, 'counted as a request of the screens');
});

test('a file sent without an answer may or may not have arrived; one the page stopped is stopped; a refusal is the program\'s', async () => {
  const { env } = fakeEnv(() => json(200, []));
  let mode: 'none' | 'abort' | 'refuse' = 'none';
  env.upload = async (): Promise<UploadAnswer> => {
    if (mode === 'none') throw new TypeError('no answer');
    if (mode === 'abort') throw new DOMException('stopped', 'AbortError');
    return { status: 413, headers: new Headers(), text: JSON.stringify({ error: { code: 'too_large', message: 'm', limit: 1024 } }) };
  };
  const c = new Client(env);
  const missed: number[] = [];
  c.onMiss((n) => missed.push(n));
  const none = await c.upload(`${JOB}/file`, new Blob(['x']), () => {}, new AbortController().signal).catch((e: unknown) => e);
  assert.ok(none instanceof ApiError && none.code === NO_ANSWER && none.unanswered === 'done', 'never said as failed, nor sent again');
  assert.deepEqual(missed, [1]);
  mode = 'abort';
  const stopped = await c.upload(`${JOB}/file`, new Blob(['x']), () => {}, new AbortController().signal).catch((e: unknown) => e);
  assert.ok(stopped instanceof DOMException && stopped.name === 'AbortError');
  assert.deepEqual(missed, [1], 'a stop of the page\'s own is not a miss');
  mode = 'refuse';
  const refused = await c.upload(`${JOB}/file`, new Blob(['x']), () => {}, new AbortController().signal).catch((e: unknown) => e);
  assert.ok(refused instanceof ApiError && refused.status === 413 && refused.code === 'too_large' && refused.limit === 1024);
});

test('a 401 to a file sent ends the page\'s sign-in, as any request\'s does', async () => {
  const { env } = fakeEnv(() => json(200, []));
  env.upload = async () => ({ status: 401, headers: new Headers(), text: JSON.stringify({ error: { code: 'sign_in_required', message: '' } }) });
  const c = new Client(env);
  let ended = 0;
  c.onSignInEnded(() => ended++);
  await c.upload(`${JOB}/file`, new Blob(['x']), () => {}, new AbortController().signal).catch(() => undefined);
  assert.equal(ended, 1);
});

test('a file is fetched whole with the page key and the name the answer offers; an error answer is the program\'s', async () => {
  const { env, seen } = fakeEnv((url) =>
    url.endsWith('/file')
      ? new Response('CREATE TABLE t (a int);\n', { status: 200, headers: { 'Content-Type': 'application/octet-stream', 'Content-Disposition': 'attachment; filename="export-0123456789ab.sql"' } })
      : json(404, { error: { code: 'not_found', message: 'gone' } }),
  );
  env.storage!.setItem(PAGE_KEY_STORAGE, 'k-2');
  const c = new Client(env);
  const heard: Array<[string, boolean]> = [];
  c.onAnswer((r, _sent, _soFar, changes) => heard.push([r.kind, changes]));
  const got = await c.download(`${JOB}/file`);
  assert.deepEqual(heard, [['program', false]], 'a file fetched is heard as a request that changes nothing');
  assert.equal(got.name, 'export-0123456789ab.sql');
  assert.equal(await got.blob.text(), 'CREATE TABLE t (a int);\n');
  assert.equal(headersOf(seen[0]!)['X-CDM-Key'], 'k-2');
  assert.equal(seen[0]!.init.method, 'GET');
  const err = await c.download(`${JOB}/other`).catch((e: unknown) => e);
  assert.ok(err instanceof ApiError && err.status === 404 && err.code === 'not_found');
});

test('a file fetched without an answer changed nothing', async () => {
  const { env } = fakeEnv(() => {
    throw new TypeError('Failed to fetch');
  });
  const c = new Client(env);
  const err = await c.download(`${JOB}/file`).catch((e: unknown) => e);
  assert.ok(err instanceof ApiError && err.code === NO_ANSWER && err.unanswered === 'nothing');
});

test('the offered name is taken only as the program makes it', () => {
  assert.equal(offeredName('attachment; filename="export-0123456789ab.sql.gz"'), 'export-0123456789ab.sql.gz');
  assert.equal(offeredName('attachment; filename="../x"'), '');
  assert.equal(offeredName('attachment; filename="a b.sql"'), '');
  assert.equal(offeredName(null), '');
  // The one rule of a saved name (lib/transfer.ts, safeFileName): never ".", "..", hidden or option-like.
  for (const bad of ['.', '..', '.hidden.sql', '-x.sql', '', 'x'.repeat(129)]) {
    assert.equal(offeredName(`attachment; filename="${bad}"`), '', JSON.stringify(bad));
    assert.equal(safeFileName(bad), '', `the saved name's rule says the same of ${JSON.stringify(bad)}`);
  }
  for (const good of ['export-0123456789ab.sql', 'import-0123456789ab', 'x'.repeat(128)]) {
    assert.equal(offeredName(`attachment; filename="${good}"`), good);
    assert.equal(safeFileName(good), good);
  }
});

test('a transfer route\'s client program is kept only when it names one', () => {
  assert.deepEqual(clientProgramOf({ code: 'client_old', program: 'dump', found: '1.0', least: '2.0', fix: 'drv.fix' } as never), { program: 'dump', found: '1.0', least: '2.0', fix: 'drv.fix' });
  assert.equal(clientProgramOf({ code: 'client_missing' }), null);
  const e = new ApiError(422, { code: 'client_missing', message: '', program: 'dump', fix: 7 } as never);
  assert.deepEqual(e.client, { program: 'dump', found: '', least: '', fix: '' }, 'a member that is not text is left empty');
});