import assert from 'node:assert/strict';
import { test } from 'node:test';

import { stillRuns, stopBody, stopStatement } from './activity.ts';
import { ApiError } from './api.ts';
import type { ActivityEntry } from './wire.ts';

const entry = (p: Partial<ActivityEntry>): ActivityEntry => ({
  id: 'run-1',
  user: 'u',
  container: 'db',
  statement: 'SELECT pg_sleep(4)',
  since: '2026-12-04T10:00:00.000Z',
  own: true,
  ...p,
});

test('the window follows the list by id alone: the next statement of the same connection has another id', () => {
  const first = entry({});
  assert.equal(stillRuns([first], first), true);
  assert.equal(stillRuns([entry({ id: 'run-2', statement: 'SELECT pg_sleep(4)' })], first), false, 'the same text run again is another run');
  assert.equal(stillRuns([entry({ statement: 'changed text', since: '2026-12-04T11:00:00Z' })], first), true, 'the id decides, not the text or the time');
  assert.equal(stillRuns([], first), false);
  assert.deepEqual(stopBody(first), { id: 'run-1' });
});

function fakeServer(lists: ActivityEntry[][], answer: 'ok' | 'not_found' | 'refused' = 'ok') {
  const sent: Array<{ id: string }> = [];
  let reads = 0;
  return {
    sent,
    reads: () => reads,
    io: {
      read: async () => ({ list: lists[Math.min(reads++, lists.length - 1)]! }),
      send: async (body: { id: string }) => {
        sent.push(body);
        if (answer === 'not_found') throw new ApiError(422, { code: 'not_found', message: 'no such statement' });
        if (answer === 'refused') throw new ApiError(422, { code: 'permission_denied', message: 'no' });
      },
    },
  };
}

test('Confirm reads the list once more and sends nothing for a statement that has ended', async () => {
  const target = entry({});
  const s = fakeServer([[entry({ id: 'run-2' })]]);
  assert.deepEqual(await stopStatement(target, s.io), { kind: 'ended' });
  assert.equal(s.reads(), 1, 'the list was read again');
  assert.deepEqual(s.sent, [], 'nothing was sent');
});

test('Confirm sends the id of a statement still running, and says it was stopped', async () => {
  const target = entry({});
  const s = fakeServer([[target]]);
  assert.deepEqual(await stopStatement(target, s.io), { kind: 'stopped' });
  assert.deepEqual(s.sent, [{ id: 'run-1' }]);
});

test('a statement that ends between the reading and the request: not_found means nothing was stopped, not an error', async () => {
  const target = entry({});
  const s = fakeServer([[target]], 'not_found');
  assert.deepEqual(await stopStatement(target, s.io), { kind: 'ended' });
  const r = fakeServer([[target]], 'refused');
  const out = await stopStatement(target, r.io);
  assert.equal(out.kind, 'failed');
});
