import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ApiError, DOOR_HOLD, NO_ANSWER, NOT_SENT } from './api.ts';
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

// Closing: a close the person asks for (askClose) against one the page makes
// by itself (close). NOT_SENT and NO_ANSWER are the page's own errors while it
// gets no answer (lib/reach.ts).

const notSent = () => new ApiError(0, { code: NOT_SENT, message: '' });
const noAnswer = () => new ApiError(0, { code: NO_ANSWER, message: '' });

/** A program whose answers to a console's close and to its reading are set by the test. */
function closeProgram() {
  const sent: string[] = [];
  const answers: { del: () => unknown; get: () => unknown } = { del: () => undefined, get: () => ({ running: false, in_transaction: true }) };
  /** Set: the run is answered only when the test lets it. */
  let hold: Promise<void> | null = null;
  const reply = (f: () => unknown) => {
    const out = f();
    if (out instanceof Error) throw out;
    return out;
  };
  const client: ConsoleClient = {
    post: (async (path: string) => {
      sent.push(`POST ${path}`);
      if (path.endsWith('/consoles')) return { console: 'k1' };
      if (hold) await hold;
      return { ...done, in_transaction: true };
    }) as ConsoleClient['post'],
    get: (async (path: string) => {
      sent.push(`GET ${path}`);
      return reply(answers.get);
    }) as ConsoleClient['get'],
    del: (async (path: string) => {
      sent.push(`DELETE ${path}`);
      return reply(answers.del);
    }) as ConsoleClient['del'],
  };
  return { client, sent, answers, hold: (p: Promise<void> | null) => (hold = p) };
}

/** A console with a transaction open in it, on console k1. */
async function openTx(p: ReturnType<typeof closeProgram>, onClosed: () => void = () => undefined, onRunning: (r: boolean) => void = () => undefined) {
  const s = new ConsoleSession(p.client, 'c', { onClosed, onRunning });
  s.edit('BEGIN');
  s.run(['app']);
  await settle();
  assert.equal(s.state.inTransaction, true);
  return s;
}

const K1 = '/api/v1/connections/c/consoles/k1';

test('a close the person asks for that is not sent keeps the console, with its id, and says so; asked again it is sent for the same console', async () => {
  const p = closeProgram();
  let closed = 0;
  const s = await openTx(p, () => closed++);
  p.answers.del = notSent;
  assert.equal(await s.askClose(), false, 'the tab stays');
  assert.equal(s.state.closeAsked, 'not_sent');
  assert.equal(s.state.inTransaction, true, 'nothing was closed: the transaction is still said');
  // Not sent: nothing is read or sent later by itself.
  await s.closeAnswered();
  assert.deepEqual(p.sent.filter((x) => !x.startsWith('POST')), [`DELETE ${K1}`]);
  // The id is kept: the regular reading still reads this console.
  await s.poll();
  assert.equal(p.sent.at(-1), `GET ${K1}`);

  p.answers.del = () => undefined;
  assert.equal(await s.askClose(), true, 'asked again and done: the tab goes');
  assert.deepEqual(p.sent.filter((x) => x.startsWith('DELETE')), [`DELETE ${K1}`, `DELETE ${K1}`], 'the same console both times');
  assert.equal(closed, 0, 'gone by the person\'s own close, not found later');
  const before = p.sent.length;
  await s.poll();
  s.close();
  assert.equal(p.sent.length, before, 'nothing of it is held any more: nothing more is read or closed');
});

test('a close sent without an answer keeps the console and says it may or may not have reached the program; read again when an answer comes', async () => {
  // Found gone: the tab goes, without a second close.
  {
    const p = closeProgram();
    let closed = 0;
    const s = await openTx(p, () => closed++);
    p.answers.del = noAnswer;
    assert.equal(await s.askClose(), false);
    assert.equal(s.state.closeAsked, 'no_answer');
    // Still no answer: it is read again at the next answer.
    p.answers.get = notSent;
    await s.closeAnswered();
    assert.equal(closed, 0);
    assert.equal(s.state.closeAsked, 'no_answer');
    p.answers.get = () => new ApiError(404, { code: 'not_found', message: '' });
    await s.closeAnswered();
    assert.equal(closed, 1, 'found closed: the tab goes');
    assert.equal(p.sent.filter((x) => x.startsWith('DELETE')).length, 1, 'no second close');
    const before = p.sent.length;
    await s.closeAnswered();
    await s.poll();
    assert.equal(p.sent.length, before, 'nothing more is read');
  }
  // Found still open: said, nothing closed; nothing more is read for it.
  {
    const p = closeProgram();
    let closed = 0;
    const s = await openTx(p, () => closed++);
    p.answers.del = noAnswer;
    assert.equal(await s.askClose(), false);
    await s.poll(); // the regular reading reads it too
    assert.equal(s.state.closeAsked, 'still_open');
    assert.equal(s.state.inTransaction, true);
    assert.equal(closed, 0);
    const gets = p.sent.filter((x) => x.startsWith('GET')).length;
    await s.closeAnswered();
    assert.equal(p.sent.filter((x) => x.startsWith('GET')).length, gets, 'settled: not read again for the close');
  }
  // Its connection found closed meanwhile: the tab goes, without a close.
  {
    const p = closeProgram();
    let closed = 0;
    const s = await openTx(p, () => closed++);
    p.answers.del = noAnswer;
    await s.askClose();
    s.connectionClosed();
    assert.equal(closed, 1);
    assert.equal(p.sent.filter((x) => x.startsWith('DELETE')).length, 1);
  }
});

test('the person\'s close lets the tab go only when it is known done or the console known gone: done, gone already (404), the sign-in ended (401)', async () => {
  for (const answer of [() => undefined, () => new ApiError(404, { code: 'not_found', message: '' }), () => new ApiError(401, { code: 'sign_in_required', message: '' })]) {
    const p = closeProgram();
    const s = await openTx(p);
    p.answers.del = answer;
    assert.equal(await s.askClose(), true, 'the tab goes');
    assert.equal(s.state.closeAsked, null);
    const before = p.sent.length;
    await s.poll();
    assert.equal(p.sent.length, before, 'nothing of it is held any more');
  }
});

const refusals = () => [
  new ApiError(500, { code: 'internal_error', message: 'the close failed' }),
  new ApiError(503, { code: DOOR_HOLD, message: '' }),
  new ApiError(401, { code: DOOR_HOLD, message: '' }),
  new ApiError(429, { code: 'too_many_requests', message: 'slow down' }),
  new ApiError(409, { code: 'console_busy', message: 'busy' }),
];

test('any other answer to the person\'s close (a failure, the panel\'s door holding it, too many requests, another refusal) keeps the tab and its console, says it was refused, and shows the answer', async () => {
  for (const err of refusals()) {
    const p = closeProgram();
    let closed = 0;
    const s = await openTx(p, () => closed++);
    p.answers.del = () => err;
    assert.equal(await s.askClose(), false, `${err.status} ${err.code}: the tab stays`);
    assert.equal(s.state.closeAsked, 'refused');
    assert.equal(s.state.closeError, err, 'the answer itself, for the screen to show');
    assert.equal(s.state.inTransaction, true, 'nothing was closed');
    assert.equal(s.state.closing, false);
    // The id is kept: the regular reading still reads this console, and the
    // refusal is not taken for a close without an answer.
    await s.poll();
    assert.equal(p.sent.at(-1), `GET ${K1}`);
    assert.equal(s.state.closeAsked, 'refused', 'a reading does not replace what the refusal said');
    assert.equal(closed, 0);
    // Asked again and done: the same console, then the tab goes.
    p.answers.del = () => undefined;
    assert.equal(await s.askClose(), true);
    assert.deepEqual(p.sent.filter((x) => x.startsWith('DELETE')), [`DELETE ${K1}`, `DELETE ${K1}`]);
    assert.equal(s.state.closeError, null);
  }
});

test('after a close without an answer, only a reading that succeeds says the console is still open; any other answer decides nothing and it is read again at the next regular reading', async () => {
  for (const err of [...refusals(), notSent(), noAnswer()]) {
    const p = closeProgram();
    let closed = 0;
    const s = await openTx(p, () => closed++);
    p.answers.del = noAnswer;
    assert.equal(await s.askClose(), false);
    p.answers.get = () => err;
    await s.closeAnswered();
    assert.equal(s.state.closeAsked, 'no_answer', `${err.status} ${err.code}: not said as still open`);
    assert.equal(closed, 0);
    // The next regular reading asks again; it succeeds: still open.
    p.answers.get = () => ({ running: false, in_transaction: true });
    const gets = p.sent.filter((x) => x === `GET ${K1}`).length;
    await s.poll();
    assert.equal(p.sent.filter((x) => x === `GET ${K1}`).length, gets + 1, 'read again');
    assert.equal(s.state.closeAsked, 'still_open');
  }
});

test('a second close asked while one is under way sends nothing: one close for the console', async () => {
  const p = closeProgram();
  const s = await openTx(p);
  let release: () => void = () => undefined;
  const held = new Promise<void>((r) => (release = r));
  p.answers.del = () => undefined;
  const del = p.client.del;
  p.client.del = (async (path: string) => {
    await held;
    return del(path);
  }) as ConsoleClient['del'];
  const first = s.askClose();
  await settle();
  assert.equal(s.state.closing, true, 'said as being closed');
  // Bounded: a second close that were sent would wait with the first.
  const second = await Promise.race([s.askClose(), new Promise<'still waiting'>((r) => setTimeout(() => r('still waiting'), 1_000))]);
  assert.equal(second, false, 'the second is not sent');
  release();
  assert.equal(await first, true);
  assert.equal(p.sent.filter((x) => x.startsWith('DELETE')).length, 1, 'one close');
});

test('a run or a confirmed run asked while the console\'s close is under way is not sent; the window stays, its token unspent', async () => {
  // A plain run.
  {
    const p = closeProgram();
    const s = await openTx(p);
    let release: () => void = () => undefined;
    const held = new Promise<void>((r) => (release = r));
    const del = p.client.del;
    p.client.del = (async (path: string) => {
      await held;
      return del(path);
    }) as ConsoleClient['del'];
    p.answers.del = notSent;
    const closing = s.askClose();
    await settle();
    const before = p.sent.length;
    s.edit('UPDATE t SET a = 1 WHERE b = 2');
    s.run(['app']);
    await settle();
    assert.equal(p.sent.length, before, 'nothing sent');
    assert.equal(s.state.running, false);
    release();
    assert.equal(await closing, false);
    // The close was not sent: the console is the person's again, and a run goes.
    s.run(['app']);
    await settle();
    assert.equal(p.sent.at(-1), `POST ${K1}/run`);
  }
  // A confirmed run: the window stays as it was, and Confirm sends it once the close is over.
  {
    const p = fakeProgram();
    const s = new ConsoleSession(p.client, 'c');
    s.edit('DROP TABLE t');
    s.run(['app']);
    await settle();
    assert.ok(s.state.confirm);
    let release: () => void = () => undefined;
    const held = new Promise<void>((r) => (release = r));
    p.client.del = (async () => {
      await held;
      throw notSent();
    }) as ConsoleClient['del'];
    const closing = s.askClose();
    await settle();
    const runs = p.runs().length;
    s.confirmRun();
    await settle();
    assert.equal(p.runs().length, runs, 'nothing sent');
    assert.ok(s.state.confirm, 'the window stays');
    release();
    assert.equal(await closing, false);
    s.confirmRun();
    await settle();
    assert.equal(p.runs().length, runs + 1);
    assert.ok(p.runs().at(-1)?.body?.confirmation, 'sent with its token');
  }
});

test('a console forgotten (its connection\'s close done) is closed by nothing of its own: no close is sent, nothing more is read', async () => {
  const p = closeProgram();
  const told: boolean[] = [];
  const s = await openTx(p, () => undefined, (r) => told.push(r));
  const before = p.sent.length;
  s.forget();
  await settle();
  await s.poll();
  await s.closeAnswered();
  assert.equal(p.sent.length, before, 'nothing sent');
  assert.equal(p.sent.filter((x) => x.startsWith('DELETE')).length, 0);
});

test('a console whose statement runs: a close not answered keeps the run; a close done ends it and lets the reads that wait go', async () => {
  const p = closeProgram();
  const told: boolean[] = [];
  const s = new ConsoleSession(p.client, 'c', { onRunning: (r) => told.push(r) });
  s.edit('BEGIN');
  s.run(['app']);
  await settle();
  let release: () => void = () => undefined;
  p.hold(new Promise<void>((r) => (release = r)));
  s.edit('SELECT pg_sleep(60)');
  s.run(['app']);
  await settle();
  assert.equal(s.state.running, true);
  p.answers.del = notSent;
  assert.equal(await s.askClose(), false);
  assert.equal(s.state.running, true, 'not closed: the run goes on');
  assert.deepEqual(told, [true, false, true]);
  p.answers.del = () => undefined;
  assert.equal(await s.askClose(), true);
  assert.equal(s.state.running, false);
  assert.deepEqual(told, [true, false, true, false], 'the run ended with the close');
  release();
});

test('the page\'s own close (leaving) is best-effort: an error is not said, and nothing is kept', async () => {
  for (const err of [notSent(), noAnswer(), new ApiError(404, { code: 'not_found', message: '' })]) {
    const p = closeProgram();
    const s = await openTx(p);
    p.answers.del = () => err;
    s.close();
    await settle();
    assert.equal(s.state.closeAsked, null);
    assert.equal(p.sent.filter((x) => x.startsWith('DELETE')).length, 1);
    const before = p.sent.length;
    await s.poll();
    await s.closeAnswered();
    assert.equal(p.sent.length, before, 'nothing of it is read again');
  }
});
