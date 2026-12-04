import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ApiError } from './api.ts';
import { ConsoleSession, type ConsoleClient } from './consoleSession.ts';
import type { RunAnswer } from './wire.ts';

// The confirmation flow of the SQL console, driven without a screen: what the
// window is built from (state.confirm) and what Confirm sends.

interface Sent {
  path: string;
  body: { script?: string; confirmation?: string; path?: string[] } | undefined;
}

const settle = async () => {
  for (let i = 0; i < 5; i++) await new Promise((r) => setImmediate(r));
};

const done: RunAnswer = { statements: 1, results: [], in_transaction: false };

/** A program that asks to confirm every script it is sent without a token, and runs it with the token it gave. */
function fakeProgram() {
  const sent: Sent[] = [];
  const tokens = new Map<string, string>();
  let n = 0;
  const client: ConsoleClient = {
    post: (async (path: string, body?: unknown) => {
      const b = body as Sent['body'];
      sent.push({ path, body: b });
      if (path.endsWith('/consoles')) return { console: 'k1' };
      if (path.endsWith('/run')) {
        const script = b?.script ?? '';
        if (b?.confirmation && tokens.get(b.confirmation) === script) return done;
        const token = `tok-${++n}`;
        tokens.set(token, script);
        throw new ApiError(409, { code: 'confirmation_required', message: '' }, {
          statements: [{ text: script, offset: 0, effect: 'destructive' }],
          confirmation: token,
        });
      }
      return undefined;
    }) as ConsoleClient['post'],
    get: (async () => ({ running: false, in_transaction: false })) as ConsoleClient['get'],
    del: (async () => undefined) as ConsoleClient['del'],
  };
  const runs = () => sent.filter((s) => s.path.endsWith('/run'));
  return { client, sent, runs };
}

const REVIEWER = 'DELETE FROM public.users /*‮ 1 = di EREHW ⁦*/⁩';

test('the window is built from the script the program asked about, and Confirm sends that very script with its token', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c');
  s.edit(REVIEWER);
  s.run([]);
  await settle();
  const c = s.state.confirm;
  assert.ok(c, 'the window opens');
  assert.equal(c.script, REVIEWER, 'the window shows the script that was sent');
  assert.equal(c.marked, true, 'the window says the script holds marked characters');
  assert.deepEqual(p.runs()[0]!.body, { script: REVIEWER }, 'the first run carries no token');

  s.confirmRun();
  await settle();
  const second = p.runs()[1]!.body;
  assert.deepEqual(second, { script: c.script, confirmation: c.token }, 'Confirm sends the script the window was built from, with its token');
  assert.equal(s.state.confirm, null);
  assert.deepEqual(s.state.answer, done);
});

test('editing the text area while the window is open changes nothing that Confirm sends', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c');
  s.edit('DROP TABLE a');
  s.run([]);
  await settle();
  const shown = s.state.confirm;
  assert.ok(shown);
  // The text area behind the window is changed (by a script of the page, a
  // paste, anything): the window and what Confirm sends stay as they were.
  s.edit('DROP TABLE b');
  assert.deepEqual(s.state.confirm, shown, 'the window keeps showing what it was built from');
  s.run([]); // Run is refused while the window is open
  await settle();
  assert.equal(p.runs().length, 1, 'nothing is sent while the window is open');
  s.confirmRun();
  await settle();
  assert.deepEqual(p.runs()[1]!.body, { script: 'DROP TABLE a', confirmation: shown.token });
  assert.equal(s.state.script, 'DROP TABLE b', 'the edit itself is kept in the text area');
});

test('Cancel sends nothing; a later Confirm sends nothing either', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c');
  s.edit('TRUNCATE t');
  s.run([]);
  await settle();
  s.cancelConfirm();
  assert.equal(s.state.confirm, null);
  assert.equal(s.state.note, 'cancelled');
  s.confirmRun();
  await settle();
  assert.equal(p.runs().length, 1);
});

test('a script without marked characters does not say it has them', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c');
  s.edit('DELETE FROM t');
  s.run(['db']);
  await settle();
  assert.equal(s.state.confirm?.marked, false);
  assert.deepEqual(p.sent[0], { path: '/api/v1/connections/c/consoles', body: { path: ['db'] } });
});
