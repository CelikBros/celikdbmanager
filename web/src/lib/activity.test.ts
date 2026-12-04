import assert from 'node:assert/strict';
import { test } from 'node:test';

import { SAME_START_MS, sameStatement, stillRuns, stopBody, STOP_SENDS_START } from './activity.ts';
import type { ActivityEntry } from './wire.ts';

const entry = (p: Partial<ActivityEntry>): ActivityEntry => ({
  id: '4242',
  user: 'u',
  container: 'db',
  statement: 'SELECT pg_sleep(4)',
  since: '2026-12-04T10:00:00.000Z',
  own: true,
  ...p,
});

test('the same process running its next statement is not the statement the window was opened for', () => {
  const first = entry({});
  const second = entry({ statement: 'SELECT pg_sleep(30)', since: '2026-12-04T10:00:04.010Z' });
  assert.equal(sameStatement(first, second), false);
  assert.equal(stillRuns([second], first), false, 'the window closes');
  // The same text run again later by the same process is another statement too.
  assert.equal(stillRuns([entry({ since: '2026-12-04T10:00:04.010Z' })], first), false);
});

test('the same statement read again is the same, also when its start time is worked out from the time it ran so far', () => {
  const first = entry({});
  assert.equal(stillRuns([first], first), true);
  assert.equal(stillRuns([entry({ since: '2026-12-04T10:00:00.004Z' })], first), true, 'a few milliseconds');
  assert.equal(stillRuns([entry({ since: '2026-12-04T10:00:00.999Z' })], first), true, 'a whole second of rounding');
  assert.equal(stillRuns([entry({ since: new Date(Date.parse(first.since) + SAME_START_MS + 1).toISOString() })], first), false);
  assert.equal(stillRuns([entry({ id: '4243' })], first), false, 'another process');
  assert.equal(stillRuns([], first), false);
});

test('the stop request names the statement; the start time goes as soon as the program takes it', () => {
  const e = entry({});
  assert.equal(STOP_SENDS_START, false, 'the program does not take the start time yet');
  assert.deepEqual(stopBody(e), { id: '4242' });
  assert.deepEqual(stopBody(e, true), { id: '4242', since: '2026-12-04T10:00:00.000Z' });
});
