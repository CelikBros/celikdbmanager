import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ApiError, Client, connectionPath, type Env } from './api.ts';
import { accept, fromDescribe, fromDescribeFailure, fromRefusal, gateOf, refusedBy, UNKNOWN, withToken, type CautionState } from './caution.ts';
import type { Caution } from './wire.ts';

const one: Caution = { owners: ['writer@%'], owners_cut: false, reason: 'mariadb.caution.invoker_view', token: 'aaaa' };
const other: Caution = { owners: ['root@localhost'], owners_cut: false, reason: 'mariadb.caution.invoker_view', token: 'bbbb' };

test('before the description no row is read; a description without a caution reads without a token', () => {
  assert.deepEqual(gateOf(UNKNOWN), { allowed: false, acknowledged: '' });
  for (const wire of [null, undefined]) {
    const s = fromDescribe(UNKNOWN, wire);
    assert.equal(s.kind, 'none');
    assert.deepEqual(gateOf(s), { allowed: true, acknowledged: '' });
    assert.deepEqual(withToken({ relation: 'r' }, gateOf(s)), { relation: 'r' }, 'no acknowledged field at all');
  }
});

test('a caution is asked, and only the person’s choice lets rows be read, every read then carrying its token', () => {
  const asked = fromDescribe(UNKNOWN, one);
  assert.deepEqual(asked, { kind: 'asked', caution: one, changed: false });
  assert.equal(gateOf(asked).allowed, false);
  const accepted = accept(asked);
  assert.deepEqual(gateOf(accepted), { allowed: true, acknowledged: 'aaaa' });
  assert.deepEqual(withToken({ relation: 'r', estimate: false }, gateOf(accepted)), { relation: 'r', estimate: false, acknowledged: 'aaaa' });
  // Accepting what is not asked changes nothing.
  assert.deepEqual(accept({ kind: 'none' }), { kind: 'none' });
});

test('a later description with the same token keeps the choice; another token asks again, said changed', () => {
  const accepted = accept(fromDescribe(UNKNOWN, one));
  assert.deepEqual(fromDescribe(accepted, { ...one, owners: ['writer@%', 'more@%'] }), { kind: 'accepted', caution: { ...one, owners: ['writer@%', 'more@%'] } });
  const changed = fromDescribe(accepted, other);
  assert.deepEqual(changed, { kind: 'asked', caution: other, changed: true });
  assert.equal(gateOf(changed).allowed, false);
  // Changed again before it was accepted: still said changed.
  assert.equal((fromDescribe(changed, one) as Extract<CautionState, { kind: 'asked' }>).changed, true);
  // A caution never accepted, changed: not said changed (nothing was accepted).
  assert.equal((fromDescribe(fromDescribe(UNKNOWN, one), other) as Extract<CautionState, { kind: 'asked' }>).changed, false);
  // The caution gone: nothing is asked.
  assert.equal(fromDescribe(changed, null).kind, 'none');
});

test('a refusal of the sent token takes the choice away and says the caution changed; a stale answer changes nothing', () => {
  const accepted = accept(fromDescribe(UNKNOWN, one));
  assert.deepEqual(fromRefusal(accepted, other, 'aaaa'), { kind: 'asked', caution: other, changed: true });
  // An answer to a request sent under a token no longer held.
  const again = accept(fromRefusal(accepted, other, 'aaaa'));
  assert.deepEqual(fromRefusal(again, one, 'aaaa'), again);
  // A described "none" whose read is refused: asked, not said changed (no token was sent).
  assert.deepEqual(fromRefusal({ kind: 'none' }, one, ''), { kind: 'asked', caution: one, changed: false });
});

test('a failed description lets the rows be read without a token (the program still refuses what a caution holds); what was known stays', () => {
  assert.equal(fromDescribeFailure(UNKNOWN).kind, 'none');
  const accepted = accept(fromDescribe(UNKNOWN, one));
  assert.equal(fromDescribeFailure(accepted), accepted);
});

test('a caution that is not whole is no caution; an empty token is not a token', () => {
  assert.equal(fromDescribe(UNKNOWN, { owners: ['x'], reason: 'r', token: '' }).kind, 'none');
  assert.equal(fromDescribe(UNKNOWN, { owners: 'x', reason: 'r', token: 't' }).kind, 'none');
  assert.equal(fromDescribe(UNKNOWN, 'caution').kind, 'none');
});

test('a 409 caution answer carries its caution into the error; other answers carry none', async () => {
  const answers: Array<[number, unknown]> = [
    [409, { error: { code: 'caution', message: 'not acknowledged', state: '', position: -1, caution: { ...other, owners_cut: true } } }],
    [409, { error: { code: 'locked', message: 'Lock wait timeout exceeded', state: '1205', position: -1 } }],
  ];
  const env: Env = {
    fetch: async () => {
      const [status, body] = answers.shift()!;
      return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
    },
    storage: null,
  };
  const c = new Client(env);
  const first = await c.post(connectionPath('c1', '/read'), {}).catch((e: unknown) => e);
  assert.ok(first instanceof ApiError);
  assert.deepEqual(refusedBy(first), { ...other, owners_cut: true });
  const second = await c.post(connectionPath('c1', '/read'), {}).catch((e: unknown) => e);
  assert.equal(refusedBy(second), null);
  assert.equal(refusedBy(new Error('x')), null);
});
