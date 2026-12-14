import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ApiError, Client, connectionPath, consolePath, type Env } from './api.ts';
import { CHANGED_ELSEWHERE, changedError, differs, guardedClient, needsCheck, readConnection, readFresh } from './guard.ts';
import { explain } from './explain.ts';

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

function fakeClient(answer: (url: string, init: RequestInit) => Response) {
  const seen: string[] = [];
  const env: Env = {
    fetch: async (url, init) => {
      seen.push(`${init.method} ${url}`);
      return answer(url, init);
    },
    storage: null,
  };
  return { client: new Client(env), seen };
}

const conn = (version: number) => ({ id: 'c1', name: 'n', version, driver: 'd', values: {}, secrets_set: [] });

test('the connection is read again, alone, and compared by its version', async () => {
  // GET /connections/{id} answers the connection as an entry of the list, or
  // 404 not_found (internal/core/httpapi/routes.go, getConnection).
  let stored: ReturnType<typeof conn> | null = conn(3);
  const { client, seen } = fakeClient(() => (stored ? json(200, stored) : json(404, { error: { code: 'not_found', message: 'there is no such connection' } })));
  assert.equal((await readFresh(client, 'c1', 3)).kind, 'same');
  assert.deepEqual(seen, ['GET /api/v1/connections/c1'], 'the one connection is read, never the list');
  stored = conn(4);
  const changed = await readFresh(client, 'c1', 3);
  assert.equal(changed.kind, 'changed');
  assert.equal(changed.kind === 'changed' && changed.connection.version, 4);
  stored = null;
  assert.equal((await readFresh(client, 'c1', 3)).kind, 'gone');
  assert.equal(await readConnection(client, 'c1'), null);
});

test('reading one connection escapes its identifier, and any answer but not_found is an error, never "gone"', async () => {
  const { client, seen } = fakeClient(() => json(200, conn(1)));
  await readConnection(client, 'a/b?c');
  assert.deepEqual(seen, ['GET /api/v1/connections/a%2Fb%3Fc']);
  const busy = fakeClient(() => json(429, { error: { code: 'too_many_answers', message: '' } }));
  await assert.rejects(readFresh(busy.client, 'c1', 3), (err: unknown) => err instanceof ApiError && err.code === 'too_many_answers');
  const other404 = fakeClient(() => json(404, { error: { code: 'no_route', message: '' } }));
  await assert.rejects(readFresh(other404.client, 'c1', 3), 'a 404 with another code is not a deleted connection');
});

test('every request that may sign in to the database is checked first; reads, open, close and stopping are not', () => {
  const id = 'c1';
  for (const rest of ['/list', '/describe', '/read', '/count', '/consoles', '/activity/stop']) assert.equal(needsCheck('POST', connectionPath(id, rest), id), true, rest);
  assert.equal(needsCheck('POST', consolePath(id, 'k1', '/run'), id), true, 'a run');
  assert.equal(needsCheck('POST', consolePath(id, 'k1', '/stop'), id), false, 'stopping a run never waits');
  assert.equal(needsCheck('POST', connectionPath(id, '/open'), id), false);
  assert.equal(needsCheck('POST', connectionPath(id, '/close'), id), false);
  assert.equal(needsCheck('GET', connectionPath(id, '/activity'), id), false, 'a read signs in to nothing');
  assert.equal(needsCheck('DELETE', consolePath(id, 'k1'), id), false);
  assert.equal(needsCheck('POST', connectionPath('c2', '/list'), id), false, 'another connection');
  assert.equal(needsCheck('POST', '/api/v1/presence', id), false);
});

test('a changed connection stops the request before it is sent; the same one lets it go', async () => {
  let version = 3;
  const { client, seen } = fakeClient((url) => (url === '/api/v1/connections/c1' ? json(200, conn(version)) : json(200, { objects: [] })));
  let checks = 0;
  const guarded = guardedClient(client, 'c1', {
    check: async () => {
      checks++;
      const f = await readFresh(client, 'c1', 3);
      if (f.kind !== 'same') throw changedError();
    },
    onNotOpen: () => assert.fail('not called'),
  });
  await guarded.post(connectionPath('c1', '/list'), { path: [] });
  assert.deepEqual(seen, ['GET /api/v1/connections/c1', 'POST /api/v1/connections/c1/list']);
  version = 4;
  seen.length = 0;
  await assert.rejects(guarded.post(connectionPath('c1', '/list'), { path: [] }), (err: unknown) => err instanceof ApiError && err.code === CHANGED_ELSEWHERE);
  assert.deepEqual(seen, ['GET /api/v1/connections/c1'], 'the list request was never sent');
  // Reads and the console's status go without a check.
  seen.length = 0;
  await guarded.get(connectionPath('c1', '/activity'));
  assert.deepEqual(seen, ['GET /api/v1/connections/c1/activity']);
  assert.equal(checks, 2);
  assert.equal(explain(changedError()).title, 'err.tool.changed_elsewhere.title');
});

test('requests at the same moment share one check', async () => {
  const { client } = fakeClient(() => json(200, { objects: [] }));
  let checks = 0;
  let release: () => void = () => undefined;
  const gate = new Promise<void>((r) => (release = r));
  const guarded = guardedClient(client, 'c1', {
    check: async () => {
      checks++;
      await gate;
    },
    onNotOpen: () => undefined,
  });
  const both = Promise.all([guarded.post(connectionPath('c1', '/list'), {}), guarded.post(connectionPath('c1', '/describe'), {})]);
  release();
  await both;
  assert.equal(checks, 1);
  await guarded.post(connectionPath('c1', '/list'), {});
  assert.equal(checks, 2, 'a later request checks again');
});

test('a not_open answer for the connection is reported, and nothing is sent to open it', async () => {
  const { client, seen } = fakeClient(() => json(409, { error: { code: 'not_open', message: 'the connection is not open; open it first' } }));
  let reported = 0;
  const onNotOpen = () => {
    reported++;
  };
  const guarded = guardedClient(client, 'c1', { check: async () => undefined, onNotOpen });
  await assert.rejects(guarded.get(connectionPath('c1', '/activity')), (err: unknown) => err instanceof ApiError && err.code === 'not_open');
  assert.equal(reported, 1);
  assert.deepEqual(seen, ['GET /api/v1/connections/c1/activity'], 'no open request follows');
  await assert.rejects(guarded.get(connectionPath('c2', '/activity')));
  assert.equal(reported, 1, 'another connection’s answer is not this one’s');
});

test('the window says the connection differs when its version, kind, name or any value does', () => {
  const a = { id: 'c1', name: 'main', version: 2, driver: 'stub', values: { host: 'db', port: '5432' }, secrets_set: ['password'] };
  assert.equal(differs(a, { ...a, values: { port: '5432', host: 'db' } }), false, 'the order of the values does not matter');
  assert.equal(differs(a, { ...a, secrets_set: [] }), false, 'secrets are not named');
  assert.equal(differs(a, { ...a, version: 3 }), true);
  assert.equal(differs(a, { ...a, driver: 'other' }), true);
  assert.equal(differs(a, { ...a, name: 'main ' }), true);
  assert.equal(differs(a, { ...a, values: { host: 'db2', port: '5432' } }), true);
  assert.equal(differs(a, { ...a, values: { host: 'db' } }), true);
  assert.equal(differs(a, { ...a, id: 'c2' }), true);
});

test('a check that gets no answer stops the request: it was not sent, and says so', async () => {
  const { NOT_SENT } = await import('./api.ts');
  const { client, seen } = fakeClient(() => {
    throw new TypeError('Failed to fetch');
  });
  const g = guardedClient(client, 'c1', { check: () => readFresh(client, 'c1', 3).then(() => undefined), onNotOpen: () => undefined });
  const err = await g.post(connectionPath('c1', '/changes/run'), { plan: 'p' }).catch((e: unknown) => e);
  assert.ok(err instanceof ApiError && err.code === NOT_SENT && err.status === 0);
  assert.deepEqual(seen, ['GET /api/v1/connections/c1'], 'only the check went');
  assert.equal(explain(err).title, 'err.tool.not_sent.title');
});

test('a check the panel\'s door holds, even one it passed on, stops the request: the change was never sent, so it is not said as one that may have run', async () => {
  const { DOOR_HOLD, unknownOutcome } = await import('./api.ts');
  const { DOOR_SENT } = await import('./door.ts');
  const { changeProblem } = await import('./change.ts');
  const { client, seen } = fakeClient(
    () =>
      new Response(JSON.stringify({ error: { code: 'DBM_NOT_ANSWERING' } }), {
        status: 503,
        headers: { 'Content-Type': 'application/json', 'X-CelikPanel-Door': '1', 'Retry-After': '5', [DOOR_SENT]: '1' },
      }),
  );
  const g = guardedClient(client, 'c1', { check: () => readFresh(client, 'c1', 3).then(() => undefined), onNotOpen: () => undefined });
  const err = await g.post(connectionPath('c1', '/changes/run'), { plan: 'p' }).catch((e: unknown) => e);
  assert.ok(err instanceof ApiError && err.code === DOOR_HOLD);
  assert.deepEqual(seen, ['GET /api/v1/connections/c1'], 'only the check went');
  assert.equal(unknownOutcome(err), null, 'the held request is the check, a read');
  assert.equal(changeProblem(err, 'run').code, DOOR_HOLD, 'said as a hold: nothing ran, the plan may be run again');
});
