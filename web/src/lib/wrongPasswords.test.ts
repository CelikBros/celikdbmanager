import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ApiError, Client, PAGE_KEY_STORAGE, type Env } from './api.ts';
import { explain } from './explain.ts';
import { localTime, readWrongPasswords } from './wrongPasswords.ts';

// The stand-alone sign-in's answer: how many wrong passwords were tried since
// the last sign-in, and when the last was; and the codes the stand-alone
// screens may now meet at setup and sign-in.

function env(answer: Response): { env: Env; store: Map<string, string> } {
  const store = new Map<string, string>();
  return {
    store,
    env: {
      fetch: async () => answer,
      storage: {
        getItem: (k) => store.get(k) ?? null,
        setItem: (k, v) => void store.set(k, v),
        removeItem: (k) => void store.delete(k),
      },
    },
  };
}

test('the sign-in answers 200 with the count of wrong passwords: the client takes it, and keeps the page key as before', async () => {
  const body = { wrong_passwords: 3, last_wrong_password: '2026-12-08T21:04:05Z' };
  const e = env(new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json', 'X-CDM-Key': 'k-9' } }));
  const answer = await new Client(e.env).post<unknown>('/api/v1/sign-in', { password: 'a long password here' });
  assert.deepEqual(answer, body);
  assert.equal(e.store.get(PAGE_KEY_STORAGE), 'k-9');
  const wrong = readWrongPasswords(answer);
  assert.equal(wrong?.count, 3);
  assert.equal(wrong?.last?.toISOString(), '2026-12-08T21:04:05.000Z');
});

test('no wrong password, or an older program that answers 204: nothing to say', async () => {
  const e = env(new Response(null, { status: 204, headers: { 'X-CDM-Key': 'k-1' } }));
  assert.equal(readWrongPasswords(await new Client(e.env).post<unknown>('/api/v1/setup', { password: 'x' })), null);
  assert.equal(readWrongPasswords({ wrong_passwords: 0, last_wrong_password: null }), null);
});

test('the count is taken only as a positive whole number; the time only as RFC 3339', () => {
  for (const bad of [null, [], 'x', {}, { wrong_passwords: -1 }, { wrong_passwords: 1.5 }, { wrong_passwords: '2' }, { wrong_passwords: Number.MAX_VALUE }]) {
    assert.equal(readWrongPasswords(bad), null, JSON.stringify(bad));
  }
  assert.deepEqual(readWrongPasswords({ wrong_passwords: 1, last_wrong_password: null }), { count: 1, last: null });
  assert.deepEqual(readWrongPasswords({ wrong_passwords: 2, last_wrong_password: 'yesterday' }), { count: 2, last: null });
  assert.deepEqual(readWrongPasswords({ wrong_passwords: 2, last_wrong_password: '2026-12-08' }), { count: 2, last: null });
  assert.equal(readWrongPasswords({ wrong_passwords: 2, last_wrong_password: '2026-12-08T23:04:05+02:00' })?.last?.toISOString(), '2026-12-08T21:04:05.000Z');
});

test('the time is said in the person\'s own time zone and language', () => {
  const at = new Date('2026-12-08T21:04:05Z');
  const ist = localTime(at, 'tr-TR', 'Europe/Istanbul');
  assert.match(ist, /00:04/, 'UTC+3 in Istanbul: past midnight');
  assert.match(ist, /9 Ara 2026/);
  assert.match(localTime(at, 'en-GB', 'UTC'), /8 Dec 2026.*21:04/);
});

test('the new codes of setup and sign-in are the tool\'s own, with their own texts and no program sentence beside them', () => {
  for (const [status, code] of [[422, 'password_one_character'], [422, 'password_few_characters'], [409, 'store_changed']] as const) {
    const d = explain(new ApiError(status, { code, message: 'the program’s sentence', field: 'password' }));
    assert.equal(d.title, `err.tool.${code}.title`, code);
    assert.equal(d.next, `err.tool.${code}.next`, code);
    assert.equal(d.words, '', code);
  }
});
