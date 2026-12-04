import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ApiError, Client, confirmTarget, connectionPath, consolePath, NO_ANSWER, PAGE_KEY_STORAGE, type Env } from './api.ts';
import { changesStructure, confirmGroups, runScript } from './run.ts';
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
