import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ApiError } from './api.ts';
import { ConsoleSession, MAX_REQUEST_BYTES, runRequestBytes, type Confirmation, type ConsoleClient } from './consoleSession.ts';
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

/**
 * A program that asks to confirm every script it is sent without a token, and
 * runs it with the token it gave, on the console that gave it. A console can be
 * closed on its side (close()), as its 10 minutes without use do; a script
 * starting with BEGIN leaves a transaction open.
 */
function fakeProgram() {
  const sent: Sent[] = [];
  const tokens = new Map<string, { script: string; console: string }>();
  const closed = new Set<string>();
  const inTx = new Set<string>();
  let n = 0;
  let consoles = 0;
  /** Set: the place changes between the question and the confirmation, once. */
  let moveOnce = false;
  /** Set: the next run is answered with this error, before anything runs. */
  let refuseOnce: ApiError | null = null;
  const notFound = () => new ApiError(404, { code: 'not_found', message: 'no such console' });
  const consoleOf = (path: string) => /\/consoles\/([^/]+)/.exec(path)?.[1] ?? '';
  const client: ConsoleClient = {
    post: (async (path: string, body?: unknown) => {
      const b = body as Sent['body'];
      sent.push({ path, body: b });
      if (path.endsWith('/consoles')) return { console: `k${++consoles}` };
      if (path.endsWith('/run')) {
        const k = consoleOf(path);
        if (closed.has(k)) throw notFound();
        if (refuseOnce) {
          const e = refuseOnce;
          refuseOnce = null;
          throw e;
        }
        const script = b?.script ?? '';
        const given = b?.confirmation ? tokens.get(b.confirmation) : undefined;
        if (script.startsWith('BEGIN')) {
          inTx.add(k);
          return { ...done, in_transaction: true };
        }
        if (given && given.script === script && given.console === k && !moveOnce) return { ...done, in_transaction: inTx.has(k) };
        if (given) moveOnce = false;
        const token = `tok-${++n}`;
        tokens.set(token, { script, console: k });
        throw new ApiError(409, { code: 'confirmation_required', message: '' }, {
          statements: [{ text: script, offset: 0, effect: 'destructive', index: 1 }],
          confirmation: token,
          statementsTotal: 1,
          target: { connection: TARGET, opened_path: ['app'], place: { path: ['app'], search: [], user: 'u@h' } },
        });
      }
      return undefined;
    }) as ConsoleClient['post'],
    get: (async (path: string) => {
      const k = consoleOf(path);
      if (closed.has(k)) throw notFound();
      return { running: false, in_transaction: inTx.has(k) };
    }) as ConsoleClient['get'],
    del: (async () => undefined) as ConsoleClient['del'],
  };
  const runs = () => sent.filter((s) => s.path.endsWith('/run'));
  return { client, sent, runs, close: (k: string) => closed.add(k), move: () => (moveOnce = true), refuse: (e: ApiError) => (refuseOnce = e) };
}

const TARGET = { id: 'c', name: 'main', version: 3, driver: 'stub', values: { host: 'db' }, secrets_set: ['password'] };

test('the window carries what the program said the statements run on, and their number among the script’s', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c');
  s.edit('DELETE FROM t');
  s.run(['app']);
  await settle();
  assert.deepEqual(s.state.confirm?.target, { connection: TARGET, openedPath: ['app'], place: { path: ['app'], search: [], user: 'u@h' }, placeUnknown: null });
  assert.equal(s.state.confirm?.again, false, 'the first question is not said to be a second one');
  assert.equal(s.state.confirm?.total, 1);
  assert.equal(s.state.confirm?.statements[0]?.index, 1);
});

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

test('the console closes behind the open window: Confirm sends nothing again, the window closes and the screen says nothing ran', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c');
  s.edit('DELETE FROM t');
  s.run([]);
  await settle();
  assert.ok(s.state.confirm);
  p.close('k1');
  s.confirmRun();
  await settle();
  assert.equal(s.state.confirm, null, 'the window is closed');
  assert.equal(s.state.note, 'closed', 'the screen says the SQL window was closed and nothing ran');
  assert.equal(s.state.running, false);
  const runs = p.runs();
  assert.equal(runs.length, 2, 'the confirmed run was tried once, on the old console, and not sent again');
  assert.ok(runs.every((r) => r.path.includes('/consoles/k1/')), 'nothing was sent to a new console');
});

test('a status reading that finds the console closed closes the open window, and says whether a transaction was rolled back', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c');
  s.edit('BEGIN');
  s.run([]);
  await settle();
  assert.equal(s.state.inTransaction, true);
  s.edit('DELETE FROM t');
  s.run([]);
  await settle();
  assert.ok(s.state.confirm);
  p.close('k1');
  await s.poll();
  assert.equal(s.state.confirm, null, 'the window closes with its console');
  assert.equal(s.state.note, 'closed_tx');
  assert.equal(s.state.inTransaction, false);
  s.confirmRun();
  await settle();
  assert.equal(p.runs().length, 2, 'Confirm after that sends nothing');
});

test('a closed console runs nothing again by itself; Run pressed again opens a new console with no token, and a lost transaction is said', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c');
  s.edit('DELETE FROM t');
  s.run([]);
  await settle();
  s.cancelConfirm();
  p.close('k1');
  s.run([]);
  await settle();
  assert.equal(p.runs().length, 2, 'tried once on the old console, and not sent again in a new one');
  assert.equal(s.state.note, 'closed', 'the screen says the session was closed and nothing ran');
  assert.equal(s.state.confirm, null);
  assert.equal(s.state.running, false);
  s.run([]);
  await settle();
  const runs = p.runs();
  assert.equal(runs.length, 3);
  assert.ok(runs[2]!.path.includes('/consoles/k2/'), 'Run pressed again runs in a new console');
  assert.deepEqual(runs[2]!.body, { script: 'DELETE FROM t' }, 'with no token');
  assert.ok(s.state.confirm, 'the new console asks again');

  const q = fakeProgram();
  const t = new ConsoleSession(q.client, 'c');
  t.edit('BEGIN');
  t.run([]);
  await settle();
  q.close('k1');
  t.edit('UPDATE t SET a = 1 WHERE id = 1');
  t.run([]);
  await settle();
  assert.equal(q.runs().length, 2, 'not run again in a new console, outside the transaction it was meant for');
  assert.equal(t.state.note, 'closed_tx');
  assert.equal(t.state.inTransaction, false);
});

test('a script whose request would pass 1 MiB is not sent, and the screen says how large it is', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c');
  const big = 'SELECT 1 -- ' + 'x'.repeat(MAX_REQUEST_BYTES);
  s.edit(big);
  s.run([]);
  await settle();
  assert.equal(p.sent.length, 0, 'nothing was sent');
  assert.equal(s.state.tooLarge, runRequestBytes(big));
  assert.ok(s.state.tooLarge! > MAX_REQUEST_BYTES);
  // Counted in bytes as sent: a script of two-byte letters just under the limit in characters is refused.
  const wide = 'ş'.repeat(MAX_REQUEST_BYTES / 2);
  assert.ok(wide.length < MAX_REQUEST_BYTES && runRequestBytes(wide) > MAX_REQUEST_BYTES);
  s.edit('SELECT 1');
  s.run([]);
  await settle();
  assert.equal(s.state.tooLarge, null, 'a script that fits clears the note');
});

test('the text area edited while the run is on its way: the window shows the script that was sent, not the edit', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c');
  s.edit('DELETE FROM a');
  s.run([]);
  s.edit('DELETE FROM b'); // before the program's answer
  await settle();
  assert.equal(s.state.confirm?.script, 'DELETE FROM a');
  s.confirmRun();
  await settle();
  assert.deepEqual(p.runs()[1]!.body, { script: 'DELETE FROM a', confirmation: s.state.confirm?.token ?? p.runs()[1]!.body?.confirmation });
});

test('a confirmed run asked again (the place changed meanwhile) shows the new question, says so, and runs only on a new press', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c');
  s.edit('DELETE FROM t');
  s.run(['app']);
  await settle();
  const first = s.state.confirm;
  assert.ok(first);
  p.move();
  s.confirmRun();
  await settle();
  const second = s.state.confirm;
  assert.ok(second, 'the window shows the new answer');
  assert.equal(second.again, true, 'and says that the place changed and nothing ran');
  assert.notEqual(second.token, first.token, 'with the new token');
  assert.equal(p.runs().length, 2, 'nothing is sent again by itself');
  await settle();
  assert.equal(p.runs().length, 2, 'no loop without the person');
  s.confirmRun();
  await settle();
  assert.equal(p.runs().length, 3);
  assert.equal(p.runs()[2]!.body?.confirmation, second.token, 'the new press confirms the new question');
  assert.equal(s.state.confirm, null);
  assert.ok(s.state.answer, 'and it ran');
});

const busy = () => new ApiError(429, { code: 'too_many_answers', message: 'the program is making as many large answers as it makes at once' });

test('a run refused because the program makes eight large answers: nothing ran, the script stays, nothing is sent again by itself', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c');
  s.edit('SELECT 1');
  p.refuse(busy());
  s.run([]);
  await settle();
  assert.equal(s.state.note, 'refused');
  assert.equal(s.state.error, null, 'not shown as a failure of the database');
  assert.equal(s.state.running, false);
  assert.equal(s.state.answer, null);
  assert.equal(s.state.script, 'SELECT 1', 'the script stays in the text area');
  await settle();
  assert.equal(p.runs().length, 1, 'never sent again by itself');
});

test('a confirmed run refused for being busy says so; the next Run carries no token, so the program asks again', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c');
  s.edit('DELETE FROM t');
  s.run([]);
  await settle();
  assert.ok(s.state.confirm);
  p.refuse(busy());
  s.confirmRun();
  await settle();
  assert.equal(s.state.note, 'refused_confirmed');
  assert.equal(s.state.confirm, null, 'the window closed');
  assert.equal(s.state.error, null);
  assert.equal(p.runs().length, 2);
  s.run([]);
  await settle();
  assert.deepEqual(p.runs()[2]!.body, { script: 'DELETE FROM t' }, 'the new Run carries no token');
  const asked = s.state.confirm as Confirmation | null;
  assert.ok(asked, 'the program asks again');
  assert.equal(asked.again, false, 'a new question, not one asked again after a confirmation');
  assert.equal(s.state.note, null, 'the note goes with the new run');
});

test('a run stopped before anything ran (the error "stopped" in place of an answer) says so, and is not a failure', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c');
  s.edit('DELETE FROM t');
  s.run([]);
  await settle();
  p.refuse(new ApiError(422, { code: 'stopped', message: 'the script was stopped before it ran' }));
  s.confirmRun();
  await settle();
  assert.equal(s.state.note, 'stopped_before');
  assert.equal(s.state.error, null);
  assert.equal(s.state.answer, null, 'no results are shown');
  assert.equal(s.state.running, false);
});

test('a run whose statement could not be stopped (not_stopped) is never said as stopped before it ran: its error is shown, with its own words', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c');
  s.edit('UPDATE t SET a = 1');
  p.refuse(new ApiError(422, { code: 'not_stopped', message: 'the statement could not be stopped and ran to its end' }));
  s.run([]);
  await settle();
  assert.equal(s.state.note, null, 'not "stopped before anything ran"');
  assert.ok(s.state.error instanceof ApiError && s.state.error.code === 'not_stopped');
  assert.equal(s.state.running, false);
});

test('an engine error with another code is still shown as an error', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c');
  s.edit('SELECT 1');
  p.refuse(new ApiError(422, { code: 'permission_denied', message: 'no' }));
  s.run([]);
  await settle();
  assert.equal(s.state.note, null);
  assert.ok(s.state.error instanceof ApiError);
});

// A confirmation is spent by the run it is sent with, whatever becomes of the
// run (internal/core/work/console.go, begin): the page never
// sends a token twice, and after a confirmed run that ends without an answer
// of its statements it says that the next Run is asked about again.

/** Every token the page sent, in order. */
const tokensSent = (p: ReturnType<typeof fakeProgram>) => p.runs().map((r) => r.body?.confirmation).filter((t): t is string => t !== undefined);

test('a confirmed run stopped before anything ran spends the confirmation: the screen says so, and the next Run carries no token', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c');
  s.edit('DELETE FROM t');
  s.run([]);
  await settle();
  const token = s.state.confirm?.token;
  assert.ok(token);
  p.refuse(new ApiError(422, { code: 'stopped', message: 'the script was stopped before it ran' }));
  s.confirmRun();
  await settle();
  assert.equal(s.state.note, 'stopped_before');
  assert.equal(s.state.confirmSpent, true, 'the screen says what was confirmed is not used again');
  assert.equal(s.state.confirm, null);
  s.confirmRun(); // a stray press after it: nothing to confirm
  await settle();
  assert.equal(p.runs().length, 2, 'nothing is sent by a press with no window');
  s.run([]);
  assert.equal(s.state.confirmSpent, false, 'the note goes with the new run');
  await settle();
  assert.deepEqual(p.runs()[2]!.body, { script: 'DELETE FROM t' }, 'the next Run carries no token');
  const asked = s.state.confirm as Confirmation | null;
  assert.ok(asked, 'so the program asks again');
  assert.notEqual(asked.token, token);
  assert.deepEqual(tokensSent(p), [token], 'the old token was sent once');
});

test('a confirmed run that ends in an error (an engine error, the console busy, a malformed request, an unknown failure) spends it too', async () => {
  for (const err of [
    new ApiError(422, { code: 'permission_denied', message: 'no' }),
    new ApiError(409, { code: 'busy', message: 'the console is running a script' }),
    new ApiError(409, { code: 'not_now', message: 'later' }),
    new ApiError(400, { code: 'invalid_request', message: 'the script holds no statement' }),
    new ApiError(500, { code: 'internal_error', message: '' }),
  ]) {
    const p = fakeProgram();
    const s = new ConsoleSession(p.client, 'c');
    s.edit('DELETE FROM t');
    s.run([]);
    await settle();
    const token = s.state.confirm?.token;
    assert.ok(token);
    p.refuse(err);
    s.confirmRun();
    await settle();
    assert.equal(s.state.error, err, `${err.code}: shown as it is`);
    assert.equal(s.state.confirmSpent, true, `${err.code}: said to be spent`);
    assert.equal(s.state.confirm, null);
    s.run([]);
    await settle();
    assert.equal(p.runs()[2]!.body?.confirmation, undefined, `${err.code}: the next Run carries no token`);
    assert.deepEqual(tokensSent(p), [token], `${err.code}: the token was sent once`);
  }
});

test('a run sent without a confirmation says nothing of one when it fails, is stopped or is refused; a confirmed run refused as busy keeps its own note', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c');
  s.edit('SELECT 1');
  p.refuse(new ApiError(422, { code: 'permission_denied', message: 'no' }));
  s.run([]);
  await settle();
  assert.equal(s.state.confirmSpent, false);
  p.refuse(new ApiError(422, { code: 'stopped', message: '' }));
  s.run([]);
  await settle();
  assert.equal(s.state.note, 'stopped_before');
  assert.equal(s.state.confirmSpent, false, 'nothing was confirmed');
  // The program's refusal of eight large answers leaves a token usable, but
  // the page does not use it again either; its note already says so.
  s.edit('DELETE FROM t');
  s.run([]);
  await settle();
  p.refuse(busy());
  s.confirmRun();
  await settle();
  assert.equal(s.state.note, 'refused_confirmed');
  assert.equal(s.state.confirmSpent, false, 'said once, by the refusal’s own text');
});

test('a confirmed run that ran, failed inside or was stopped while it ran leaves no token behind: the next Run is asked about again', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c');
  s.edit('DELETE FROM t');
  s.run([]);
  await settle();
  const first = s.state.confirm!.token;
  s.confirmRun();
  await settle();
  assert.ok(s.state.answer, 'it ran');
  assert.equal(s.state.confirmSpent, false, 'an answer of its statements says what happened by itself');
  s.run([]);
  await settle();
  assert.deepEqual(p.runs()[2]!.body, { script: 'DELETE FROM t' });
  const second = s.state.confirm!.token;
  s.confirmRun();
  await settle();
  assert.deepEqual(tokensSent(p), [first, second], 'each token went once, each with its own run');
});
