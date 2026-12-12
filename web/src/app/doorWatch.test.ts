import assert from 'node:assert/strict';
import { test } from 'node:test';

import { endCause, endReason } from '../lib/doorClock.ts';
import { clockRead } from './doorWatch.ts';

// What the page's own end page says when the page's count of the door's
// clock reached zero: the door's state is read once (lib/doorClock.ts,
// onTick), and the window is said to be closed for want of use, or at its
// time limit, only when the door's own state says so.

const clock = (idle: number, life: number) => ({ idle_seconds_left: idle, idle_minutes: 28, life_seconds_left: life });

function reasonAfter(status: number, marked: boolean, retryAfter: boolean, data: unknown) {
  const left: string[] = [];
  const cause = endCause(clockRead({ status, marked, retryAfter, data }, (to) => left.push(to)));
  return { reason: cause === null ? null : endReason(cause), left };
}

test('at the page\'s own zero, idle or the time limit is said only when the door\'s state says so', () => {
  assert.deepEqual(reasonAfter(200, true, false, clock(0, 4000)), { reason: 'idle', left: [] });
  assert.deepEqual(reasonAfter(200, true, false, clock(900, 0)), { reason: 'life', left: [] });
  // The door says the window still has time: the page does not know why the program ended it.
  assert.deepEqual(reasonAfter(200, true, false, clock(900, 4000)), { reason: 'ended', left: [] });
  // A hold, an answer that is not the door's, no answer, a body that is not its clock.
  assert.deepEqual(reasonAfter(503, true, true, null), { reason: 'ended', left: [] });
  assert.deepEqual(reasonAfter(429, true, false, null), { reason: 'ended', left: [] });
  assert.deepEqual(reasonAfter(401, false, false, { error: { code: 'sign_in_required' } }), { reason: 'ended', left: [] });
  assert.deepEqual(reasonAfter(0, false, false, null), { reason: 'ended', left: [] });
  assert.deepEqual(reasonAfter(200, true, false, { idle_seconds_left: 0 }), { reason: 'ended', left: [] });
  // A marked refusal: the door's page, not the screens' own.
  assert.deepEqual(reasonAfter(401, true, false, { error: { code: 'NO_WINDOW' } }), { reason: null, left: ['/.celikpanel/ended?c=NO_WINDOW'] });
});
