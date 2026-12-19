import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ApiError, asideWords, Client, DOOR_HOLD, NO_ANSWER, NOT_SENT, type Env } from './api.ts';
import { DOOR_SENT } from './door.ts';
import { closeUnknown, ConsoleSession, MAX_REQUEST_BYTES, runRequestBytes, type Confirmation, type ConsoleClient } from './consoleSession.ts';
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
  const s = new ConsoleSession(p.client, 'c', ['app']);
  s.edit('DELETE FROM t');
  s.run();
  await settle();
  assert.deepEqual(s.state.confirm?.target, { connection: TARGET, openedPath: ['app'], place: { path: ['app'], search: [], user: 'u@h' }, placeUnknown: null });
  assert.equal(s.state.confirm?.again, false, 'the first question is not said to be a second one');
  assert.equal(s.state.confirm?.total, 1);
  assert.equal(s.state.confirm?.statements[0]?.index, 1);
});

const REVIEWER = 'DELETE FROM public.users /*‮ 1 = di EREHW ⁦*/⁩';

test('the window is built from the script the program asked about, and Confirm sends that very script with its token', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c', []);
  s.edit(REVIEWER);
  s.run();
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
  const s = new ConsoleSession(p.client, 'c', []);
  s.edit('DROP TABLE a');
  s.run();
  await settle();
  const shown = s.state.confirm;
  assert.ok(shown);
  // The text area behind the window is changed (by a script of the page, a
  // paste, anything): the window and what Confirm sends stay as they were.
  s.edit('DROP TABLE b');
  assert.deepEqual(s.state.confirm, shown, 'the window keeps showing what it was built from');
  s.run(); // Run is refused while the window is open
  await settle();
  assert.equal(p.runs().length, 1, 'nothing is sent while the window is open');
  s.confirmRun();
  await settle();
  assert.deepEqual(p.runs()[1]!.body, { script: 'DROP TABLE a', confirmation: shown.token });
  assert.equal(s.state.script, 'DROP TABLE b', 'the edit itself is kept in the text area');
});

test('Cancel sends nothing; a later Confirm sends nothing either', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c', []);
  s.edit('TRUNCATE t');
  s.run();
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
  const s = new ConsoleSession(p.client, 'c', ['db']);
  s.edit('DELETE FROM t');
  s.run();
  await settle();
  assert.equal(s.state.confirm?.marked, false);
  assert.deepEqual(p.sent[0], { path: '/api/v1/connections/c/consoles', body: { path: ['db'] } });
});

test('the console closes behind the open window: Confirm sends nothing again, the window closes and the screen says nothing ran', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c', []);
  s.edit('DELETE FROM t');
  s.run();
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
  const s = new ConsoleSession(p.client, 'c', []);
  s.edit('BEGIN');
  s.run();
  await settle();
  assert.equal(s.state.inTransaction, true);
  s.edit('DELETE FROM t');
  s.run();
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
  const s = new ConsoleSession(p.client, 'c', []);
  s.edit('DELETE FROM t');
  s.run();
  await settle();
  s.cancelConfirm();
  p.close('k1');
  s.run();
  await settle();
  assert.equal(p.runs().length, 2, 'tried once on the old console, and not sent again in a new one');
  assert.equal(s.state.note, 'closed', 'the screen says the session was closed and nothing ran');
  assert.equal(s.state.confirm, null);
  assert.equal(s.state.running, false);
  s.run();
  await settle();
  const runs = p.runs();
  assert.equal(runs.length, 3);
  assert.ok(runs[2]!.path.includes('/consoles/k2/'), 'Run pressed again runs in a new console');
  assert.deepEqual(runs[2]!.body, { script: 'DELETE FROM t' }, 'with no token');
  assert.ok(s.state.confirm, 'the new console asks again');

  const q = fakeProgram();
  const t = new ConsoleSession(q.client, 'c', []);
  t.edit('BEGIN');
  t.run();
  await settle();
  q.close('k1');
  t.edit('UPDATE t SET a = 1 WHERE id = 1');
  t.run();
  await settle();
  assert.equal(q.runs().length, 2, 'not run again in a new console, outside the transaction it was meant for');
  assert.equal(t.state.note, 'closed_tx');
  assert.equal(t.state.inTransaction, false);
});

test('a script whose request would pass 1 MiB is not sent, and the screen says how large it is', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c', []);
  const big = 'SELECT 1 -- ' + 'x'.repeat(MAX_REQUEST_BYTES);
  s.edit(big);
  s.run();
  await settle();
  assert.equal(p.sent.length, 0, 'nothing was sent');
  assert.equal(s.state.tooLarge, runRequestBytes(big));
  assert.ok(s.state.tooLarge! > MAX_REQUEST_BYTES);
  // Counted in bytes as sent: a script of two-byte letters just under the limit in characters is refused.
  const wide = 'ş'.repeat(MAX_REQUEST_BYTES / 2);
  assert.ok(wide.length < MAX_REQUEST_BYTES && runRequestBytes(wide) > MAX_REQUEST_BYTES);
  s.edit('SELECT 1');
  s.run();
  await settle();
  assert.equal(s.state.tooLarge, null, 'a script that fits clears the note');
});

test('the text area edited while the run is on its way: the window shows the script that was sent, not the edit', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c', []);
  s.edit('DELETE FROM a');
  s.run();
  s.edit('DELETE FROM b'); // before the program's answer
  await settle();
  assert.equal(s.state.confirm?.script, 'DELETE FROM a');
  s.confirmRun();
  await settle();
  assert.deepEqual(p.runs()[1]!.body, { script: 'DELETE FROM a', confirmation: s.state.confirm?.token ?? p.runs()[1]!.body?.confirmation });
});

test('a confirmed run asked again (the place changed meanwhile) shows the new question, says so, and runs only on a new press', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c', ['app']);
  s.edit('DELETE FROM t');
  s.run();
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
  const s = new ConsoleSession(p.client, 'c', []);
  s.edit('SELECT 1');
  p.refuse(busy());
  s.run();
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
  const s = new ConsoleSession(p.client, 'c', []);
  s.edit('DELETE FROM t');
  s.run();
  await settle();
  assert.ok(s.state.confirm);
  p.refuse(busy());
  s.confirmRun();
  await settle();
  assert.equal(s.state.note, 'refused_confirmed');
  assert.equal(s.state.confirm, null, 'the window closed');
  assert.equal(s.state.error, null);
  assert.equal(p.runs().length, 2);
  s.run();
  await settle();
  assert.deepEqual(p.runs()[2]!.body, { script: 'DELETE FROM t' }, 'the new Run carries no token');
  const asked = s.state.confirm as Confirmation | null;
  assert.ok(asked, 'the program asks again');
  assert.equal(asked.again, false, 'a new question, not one asked again after a confirmation');
  assert.equal(s.state.note, null, 'the note goes with the new run');
});

test('a run stopped before anything ran (the error "stopped" in place of an answer) says so, and is not a failure', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c', []);
  s.edit('DELETE FROM t');
  s.run();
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
  const s = new ConsoleSession(p.client, 'c', []);
  s.edit('UPDATE t SET a = 1');
  p.refuse(new ApiError(422, { code: 'not_stopped', message: 'the statement could not be stopped and ran to its end' }));
  s.run();
  await settle();
  assert.equal(s.state.note, null, 'not "stopped before anything ran"');
  assert.ok(s.state.error instanceof ApiError && s.state.error.code === 'not_stopped');
  assert.equal(s.state.running, false);
});

test('an engine error with another code is still shown as an error', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c', []);
  s.edit('SELECT 1');
  p.refuse(new ApiError(422, { code: 'permission_denied', message: 'no' }));
  s.run();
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
  const s = new ConsoleSession(p.client, 'c', []);
  s.edit('DELETE FROM t');
  s.run();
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
  s.run();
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
    const s = new ConsoleSession(p.client, 'c', []);
    s.edit('DELETE FROM t');
    s.run();
    await settle();
    const token = s.state.confirm?.token;
    assert.ok(token);
    p.refuse(err);
    s.confirmRun();
    await settle();
    assert.equal(s.state.error, err, `${err.code}: shown as it is`);
    assert.equal(s.state.confirmSpent, true, `${err.code}: said to be spent`);
    assert.equal(s.state.confirm, null);
    s.run();
    await settle();
    assert.equal(p.runs()[2]!.body?.confirmation, undefined, `${err.code}: the next Run carries no token`);
    assert.deepEqual(tokensSent(p), [token], `${err.code}: the token was sent once`);
  }
});

test('a run sent without a confirmation says nothing of one when it fails, is stopped or is refused; a confirmed run refused as busy keeps its own note', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c', []);
  s.edit('SELECT 1');
  p.refuse(new ApiError(422, { code: 'permission_denied', message: 'no' }));
  s.run();
  await settle();
  assert.equal(s.state.confirmSpent, false);
  p.refuse(new ApiError(422, { code: 'stopped', message: '' }));
  s.run();
  await settle();
  assert.equal(s.state.note, 'stopped_before');
  assert.equal(s.state.confirmSpent, false, 'nothing was confirmed');
  // The program's refusal of eight large answers leaves a token usable, but
  // the page does not use it again either; its note already says so.
  s.edit('DELETE FROM t');
  s.run();
  await settle();
  p.refuse(busy());
  s.confirmRun();
  await settle();
  assert.equal(s.state.note, 'refused_confirmed');
  assert.equal(s.state.confirmSpent, false, 'said once, by the refusal’s own text');
});

test('a confirmed run that ran, failed inside or was stopped while it ran leaves no token behind: the next Run is asked about again', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c', []);
  s.edit('DELETE FROM t');
  s.run();
  await settle();
  const first = s.state.confirm!.token;
  s.confirmRun();
  await settle();
  assert.ok(s.state.answer, 'it ran');
  assert.equal(s.state.confirmSpent, false, 'an answer of its statements says what happened by itself');
  s.run();
  await settle();
  assert.deepEqual(p.runs()[2]!.body, { script: 'DELETE FROM t' });
  const second = s.state.confirm!.token;
  s.confirmRun();
  await settle();
  assert.deepEqual(tokensSent(p), [first, second], 'each token went once, each with its own run');
});

// Closing: a close the person asks for (askClose) against one the page makes
// by itself (close). NOT_SENT and NO_ANSWER are the page's own errors while it
// gets no answer (lib/reach.ts); a close sent without an answer carries what
// it may have done, as the client says it (lib/routes.ts, unansweredOf).

const notSent = () => new ApiError(0, { code: NOT_SENT, message: '' });
const noAnswer = () => new ApiError(0, { code: NO_ANSWER, message: '' }, { unanswered: 'done' });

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
  const s = new ConsoleSession(p.client, 'c', ['app'], { onClosed, onRunning });
  s.edit('BEGIN');
  s.run();
  await settle();
  assert.equal(s.state.inTransaction, true);
  return s;
}

const K1 = '/api/v1/connections/c/consoles/k1';

test('what came of a close says it may have reached the program only when it got no answer, or the door held it after it may have passed it on', () => {
  assert.equal(closeUnknown('no_answer'), true);
  assert.equal(closeUnknown('held'), true);
  for (const why of ['not_sent', 'still_open', 'refused', null] as const) assert.equal(closeUnknown(why), false, String(why));
});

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

// The panel's door answers a hold also after it wrote the close to the
// program (the connection to it broke, or it refused the program's answer):
// such a close may have been done, as one sent without an answer.
const heldPassed = (status = 503) => new ApiError(status, { code: DOOR_HOLD, message: '' }, { unanswered: 'done', doorWords: { en: 'Held.', tr: 'Tutuldu.' } });

test('a close the panel\'s door held after it may have passed it on is not said as refused: the console stays, the screen says it may have reached the program, and it is read again', async () => {
  for (const status of [503, 429]) {
    // Found gone: the tab goes, without a second close.
    {
      const p = closeProgram();
      let closed = 0;
      const s = await openTx(p, () => closed++);
      const held = heldPassed(status);
      p.answers.del = () => held;
      assert.equal(await s.askClose(), false, 'the tab stays');
      assert.equal(s.state.closeAsked, 'held', 'never "refused", never "nothing was closed"');
      assert.equal(s.state.closeError, held, 'the hold itself, for the door\'s sentence');
      assert.equal(s.state.inTransaction, true);
      // Held again: decides nothing, read again later.
      p.answers.get = () => heldPassed(status);
      await s.closeAnswered();
      assert.equal(closed, 0);
      assert.equal(s.state.closeAsked, 'held');
      p.answers.get = () => new ApiError(404, { code: 'not_found', message: '' });
      await s.poll(); // the regular reading reads it
      assert.equal(closed, 1, 'found closed: the tab goes');
      assert.equal(p.sent.filter((x) => x.startsWith('DELETE')).length, 1, 'no second close');
    }
    // Found still open: said, and the hold is dropped.
    {
      const p = closeProgram();
      const s = await openTx(p);
      p.answers.del = () => heldPassed(status);
      await s.askClose();
      await s.closeAnswered();
      assert.equal(s.state.closeAsked, 'still_open');
      assert.equal(s.state.closeError, null);
    }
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
  // The door's hold of a close it said it did not pass on (lib/api.ts: unanswered 'nothing').
  new ApiError(503, { code: DOOR_HOLD, message: '' }, { unanswered: 'nothing' }),
  new ApiError(401, { code: DOOR_HOLD, message: '' }, { unanswered: 'nothing' }),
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
    s.run();
    await settle();
    assert.equal(p.sent.length, before, 'nothing sent');
    assert.equal(s.state.running, false);
    release();
    assert.equal(await closing, false);
    // The close was not sent: the console is the person's again, and a run goes.
    s.run();
    await settle();
    assert.equal(p.sent.at(-1), `POST ${K1}/run`);
  }
  // A confirmed run: the window stays as it was, and Confirm sends it once the close is over.
  {
    const p = fakeProgram();
    const s = new ConsoleSession(p.client, 'c', ['app']);
    s.edit('DROP TABLE t');
    s.run();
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
  const s = new ConsoleSession(p.client, 'c', ['app'], { onRunning: (r) => told.push(r) });
  s.edit('BEGIN');
  s.run();
  await settle();
  let release: () => void = () => undefined;
  p.hold(new Promise<void>((r) => (release = r)));
  s.edit('SELECT pg_sleep(60)');
  s.run();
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

// A second close after a close whose outcome is not known may be sent, but
// not sent or refused it settles nothing: the first may have been done. The
// screen keeps saying what it said of the first, and the console is still
// read; only an answer settles it.
test('a second close after one whose outcome is not known: not sent or refused, the first stays not known and is still read; answered gone, the tab goes', async () => {
  const notPassed = () => new ApiError(503, { code: DOOR_HOLD, message: '' }, { unanswered: 'nothing', doorSent: 'no', doorWords: { en: 'Busy.', tr: 'Meşgul.' } });
  for (const first of [noAnswer, () => heldPassed()]) {
    for (const second of ['not sent', 'held with 0', 'refused', 'gone'] as const) {
      const p = closeProgram();
      let closed = 0;
      const s = await openTx(p, () => closed++);
      const err1 = first();
      p.answers.del = () => err1;
      assert.equal(await s.askClose(), false);
      const said = { closeAsked: s.state.closeAsked, closeError: s.state.closeError };
      assert.ok(said.closeAsked === 'no_answer' || said.closeAsked === 'held');
      p.answers.del =
        second === 'not sent'
          ? notSent
          : second === 'held with 0'
            ? notPassed
            : second === 'refused'
              ? () => new ApiError(500, { code: 'internal_error', message: 'failed' })
              : () => new ApiError(404, { code: 'not_found', message: '' });
      const result = await s.askClose();
      const label = `${err1.code} then ${second}`;
      if (second === 'gone') {
        assert.equal(result, true, `${label}: the tab goes`);
        assert.equal(s.state.closeAsked, null);
        continue;
      }
      assert.equal(result, false, `${label}: the tab stays`);
      assert.equal(s.state.closeAsked, said.closeAsked, `${label}: still not known, never "nothing was closed"`);
      assert.equal(s.state.closeError, said.closeError, `${label}: the first close's error`);
      // Still read: found gone, the tab goes without a third close.
      p.answers.get = () => new ApiError(404, { code: 'not_found', message: '' });
      await s.poll();
      assert.equal(closed, 1, `${label}: settled by the reading`);
      assert.equal(p.sent.filter((x) => x.startsWith('DELETE')).length, 2, `${label}: no third close`);
    }
  }
  // A second close that is itself unanswered: the not-known state of the new one.
  {
    const p = closeProgram();
    const s = await openTx(p);
    p.answers.del = noAnswer;
    await s.askClose();
    const held = heldPassed();
    p.answers.del = () => held;
    await s.askClose();
    assert.equal(s.state.closeAsked, 'held');
    assert.equal(s.state.closeError, held);
  }
  // After a close that was refused (its outcome known), a second refusal is said as refused.
  {
    const p = closeProgram();
    const s = await openTx(p);
    p.answers.del = () => new ApiError(500, { code: 'internal_error', message: 'failed' });
    await s.askClose();
    const err = notPassed();
    p.answers.del = () => err;
    await s.askClose();
    assert.equal(s.state.closeAsked, 'refused');
    assert.equal(s.state.closeError, err);
  }
});

// While a close the person asked for is under way, no answer to a reading of
// the console decides anything, neither open nor gone: that close's own answer
// decides, or the next reading after it. A reading asked before a second close
// was sent that finds the console open after that close decides nothing
// either.
test('while a close the person asked for is under way, no answer to a reading decides anything, open or gone; that close\'s answer decides, or the next reading after it', async () => {
  const open = { running: false, in_transaction: true };
  const gone = () => new ApiError(404, { code: 'not_found', message: '' });
  /** The reading's answer, given when the test lets it. */
  const gated = () => {
    let let_: (v: unknown) => void = () => undefined;
    const gate = new Promise<unknown>((r) => (let_ = r));
    return { answer: () => gate.then((v) => (v instanceof Error ? Promise.reject(v) : v)), give: (v: unknown) => let_(v) };
  };
  const gets = (p: ReturnType<typeof closeProgram>) => p.sent.filter((x) => x === `GET ${K1}`).length;
  const deletes = (p: ReturnType<typeof closeProgram>) => p.sent.filter((x) => x.startsWith('DELETE')).length;
  // Asked before the second close, answered open after that close (held with 1) ended: decides nothing.
  {
    const p = closeProgram();
    let closed = 0;
    const s = await openTx(p, () => closed++);
    p.answers.del = () => heldPassed();
    assert.equal(await s.askClose(), false);
    const reading = gated();
    p.answers.get = reading.answer;
    const asked = s.closeAnswered();
    await settle();
    assert.equal(await s.askClose(), false, 'the second close: not known either');
    reading.give(open);
    await asked;
    assert.equal(s.state.closeAsked, 'held', 'an "open" asked before the second close says nothing of now');
    // The next reading, asked after it, decides: gone, the tab goes without a third close.
    p.answers.get = gone;
    await s.poll();
    assert.equal(closed, 1);
    assert.equal(deletes(p), 2);
  }
  // Answered open while the second close is still under way: decides nothing; a reading after it does.
  {
    const p = closeProgram();
    let closed = 0;
    const s = await openTx(p, () => closed++);
    p.answers.del = noAnswer;
    assert.equal(await s.askClose(), false);
    const reading = gated();
    p.answers.get = reading.answer;
    const asked = s.closeAnswered();
    await settle();
    let release: () => void = () => undefined;
    const closeOut = new Promise<void>((r) => (release = r));
    p.answers.del = () => closeOut.then(() => Promise.reject(noAnswer()));
    const second = s.askClose();
    await settle();
    reading.give(open);
    await asked;
    assert.equal(s.state.closeAsked, null, 'nothing said while a close is under way');
    assert.equal(s.state.closing, true);
    release();
    assert.equal(await second, false);
    assert.equal(s.state.closeAsked, 'no_answer', 'the second close, not known');
    // An "open" asked after the second close: the program has it open.
    p.answers.get = () => open;
    await s.poll();
    assert.equal(s.state.closeAsked, 'still_open');
    assert.equal(closed, 0);
  }
  // While the second close is under way, nothing is read at all.
  {
    const p = closeProgram();
    const s = await openTx(p);
    p.answers.del = noAnswer;
    assert.equal(await s.askClose(), false);
    let release: () => void = () => undefined;
    const closeOut = new Promise<void>((r) => (release = r));
    p.answers.del = () => closeOut.then(() => Promise.reject(noAnswer()));
    const second = s.askClose();
    await settle();
    const before = gets(p);
    await s.closeAnswered();
    await s.poll();
    assert.equal(gets(p), before, 'not read while a close is under way');
    release();
    assert.equal(await second, false);
    assert.equal(s.state.closeAsked, 'no_answer');
  }
  // The first close under way: the regular reading reads nothing, and one asked before it decides nothing, gone or open.
  for (const answer of [gone, () => ({ running: false, in_transaction: false })]) {
    const p = closeProgram();
    let closed = 0;
    const s = await openTx(p, () => closed++);
    const reading = gated();
    p.answers.get = reading.answer;
    const asked = s.poll();
    await settle();
    let release: () => void = () => undefined;
    const closeOut = new Promise<void>((r) => (release = r));
    p.answers.del = () => closeOut.then(() => Promise.reject(new ApiError(500, { code: 'internal_error', message: 'failed' })));
    const first = s.askClose();
    await settle();
    const before = gets(p);
    await s.poll();
    assert.equal(gets(p), before, 'not read while the close is under way');
    reading.give(answer());
    await asked;
    assert.equal(s.state.inTransaction, true, 'the reading\'s answer decides nothing');
    release();
    assert.equal(await first, false, 'refused: the tab stays');
    assert.equal(s.state.closeAsked, 'refused');
    assert.equal(closed, 0);
    // The console is still its own: it is read again.
    p.answers.get = () => ({ running: false, in_transaction: true });
    await s.poll();
    assert.equal(p.sent.at(-1), `GET ${K1}`);
    assert.equal(s.state.inTransaction, true);
  }
  // Found gone while the second close is under way: the tab does not go; that close's answer decides.
  for (const then of ['refused', 'held with 0', 'done'] as const) {
    const p = closeProgram();
    let closed = 0;
    const s = await openTx(p, () => closed++);
    const first = heldPassed();
    p.answers.del = () => first;
    assert.equal(await s.askClose(), false);
    const reading = gated();
    p.answers.get = reading.answer;
    const asked = s.closeAnswered();
    await settle();
    let release: () => void = () => undefined;
    const closeOut = new Promise<void>((r) => (release = r));
    p.answers.del = () =>
      closeOut.then(() =>
        then === 'done'
          ? undefined
          : Promise.reject(then === 'refused' ? new ApiError(500, { code: 'internal_error', message: 'failed' }) : new ApiError(503, { code: DOOR_HOLD, message: '' }, { unanswered: 'nothing', doorSent: 'no' })),
      );
    const second = s.askClose();
    await settle();
    reading.give(gone());
    await asked;
    assert.equal(closed, 0, `${then}: the tab does not go while a close is under way`);
    assert.equal(s.state.closing, true);
    release();
    if (then === 'done') {
      assert.equal(await second, true, 'the second close is done: the tab goes, once');
      assert.equal(closed, 0, 'by the close\'s own answer, not as found later');
      assert.equal(s.state.closeAsked, null);
      const before = p.sent.length;
      await s.poll();
      await s.closeAnswered();
      assert.equal(p.sent.length, before, 'settled: nothing more is read');
      continue;
    }
    assert.equal(await second, false, `${then}: the tab stays`);
    assert.equal(s.state.closeAsked, 'held', `${then}: still not known, as said before`);
    assert.equal(s.state.closeError, first, `${then}: the first close's hold`);
    assert.equal(s.state.inTransaction, true);
    // The next reading takes it away, without a third close.
    p.answers.get = gone;
    await s.poll();
    assert.equal(closed, 1, `${then}: settled by the next reading`);
    assert.equal(deletes(p), 2, `${then}: no third close`);
  }
});

// A request of the console already on its way when the person's close was
// sent (the regular reading, or a run) can find it gone after that close's
// outcome was said not known: the close went through, and the tab goes as a
// reading of the close makes it go, never left "not known" with nothing more
// to ask.
test('a reading or a run sent before a close whose outcome is not known that finds the console gone settles that close: the tab goes, with no "closed" note', async () => {
  const gone = () => new ApiError(404, { code: 'not_found', message: '' });
  const gated = () => {
    let let_: (v: unknown) => void = () => undefined;
    const gate = new Promise<unknown>((r) => (let_ = r));
    return { answer: () => gate.then((v) => (v instanceof Error ? Promise.reject(v) : v)), give: (v: unknown) => let_(v) };
  };
  for (const first of [noAnswer, () => heldPassed()]) {
    // The regular reading.
    {
      const p = closeProgram();
      let closed = 0;
      const s = await openTx(p, () => closed++);
      const reading = gated();
      p.answers.get = reading.answer;
      const asked = s.poll();
      await settle();
      p.answers.del = first;
      assert.equal(await s.askClose(), false);
      assert.ok(s.state.closeAsked === 'no_answer' || s.state.closeAsked === 'held');
      reading.give(gone());
      await asked;
      assert.equal(closed, 1, 'the close went through: the tab goes');
      assert.equal(s.state.note, null, 'not said as closed elsewhere');
      const before = p.sent.length;
      await s.poll();
      await s.closeAnswered();
      assert.equal(p.sent.length, before, 'nothing more is read');
      assert.equal(p.sent.filter((x) => x.startsWith('DELETE')).length, 1, 'no second close');
    }
    // A run on its way.
    {
      const p = closeProgram();
      let closed = 0;
      const told: boolean[] = [];
      const s = await openTx(p, () => closed++, (r) => told.push(r));
      const answer = gated();
      const post = p.client.post;
      p.client.post = (async (path: string, body?: unknown) => {
        if (path.endsWith('/run')) {
          p.sent.push(`POST ${path}`);
          return answer.answer();
        }
        return post(path, body);
      }) as ConsoleClient['post'];
      s.edit('SELECT 1');
      s.run();
      await settle();
      assert.equal(s.state.running, true);
      p.answers.del = first;
      assert.equal(await s.askClose(), false);
      answer.give(gone());
      await settle();
      assert.equal(closed, 1, 'the close went through: the tab goes');
      assert.notEqual(s.state.note, 'closed_tx', 'not said as a transaction lost elsewhere');
      assert.notEqual(s.state.note, 'closed');
      assert.equal(told.at(-1), false, 'the run ended');
      const before = p.sent.length;
      await s.poll();
      await s.closeAnswered();
      assert.equal(p.sent.length, before, 'nothing more is read');
    }
  }
  // Found gone with no close of unknown outcome: lost, as before, and said so.
  {
    const p = closeProgram();
    let closed = 0;
    const s = await openTx(p, () => closed++);
    p.answers.get = gone;
    await s.poll();
    assert.equal(closed, 0);
    assert.equal(s.state.note, 'closed_tx');
  }
  // A run on its way finds the console gone while a second close is under way:
  // the console is lost here (its id dropped), nothing goes by itself, and the
  // close then lets the tab go whatever it answers (refused here): the console
  // is gone either way. Nothing of the first close is left behind on a
  // session without a console.
  {
    const p = closeProgram();
    let closed = 0;
    const s = await openTx(p, () => closed++);
    const answer = gated();
    const post = p.client.post;
    p.client.post = (async (path: string, body?: unknown) => {
      if (path.endsWith('/run')) return answer.answer();
      return post(path, body);
    }) as ConsoleClient['post'];
    s.edit('SELECT 1');
    s.run();
    await settle();
    p.answers.del = () => heldPassed();
    assert.equal(await s.askClose(), false);
    let release: () => void = () => undefined;
    const closeOut = new Promise<void>((r) => (release = r));
    p.answers.del = () => closeOut.then(() => Promise.reject(new ApiError(500, { code: 'internal_error', message: 'failed' })));
    const second = s.askClose();
    await settle();
    answer.give(gone());
    await settle();
    assert.equal(closed, 0, 'nothing goes by itself while the close is under way');
    release();
    assert.equal(await second, true, 'the console was lost meanwhile: the close lets the tab go, though it was refused');
    assert.equal(closed, 0, 'not as a close found done later');
    // Nothing of the first close is left: a later word that the connection closed does not end the tab again.
    s.connectionClosed();
    assert.equal(closed, 0);
  }
});

/** An answer the test gives when it likes; an Error given is thrown. */
function later() {
  let give: (v: unknown) => void = () => undefined;
  const p = new Promise<unknown>((r) => (give = r));
  return { answer: () => p.then((v) => (v instanceof Error ? Promise.reject(v) : v)), give };
}

/**
 * A program whose answers are given by the test, per request: makes (POST
 * /consoles), runs, stops, readings and closes each take the next answer of
 * their queue, or answer at once when it is empty.
 */
function slowProgram() {
  const sent: string[] = [];
  const queue: Record<'make' | 'run' | 'stop' | 'get' | 'del', Array<() => Promise<unknown>>> = { make: [], run: [], stop: [], get: [], del: [] };
  let made = 0;
  const next = async (k: keyof typeof queue, now: () => unknown) => {
    const f = queue[k].shift();
    return f ? f() : now();
  };
  const client: ConsoleClient = {
    post: (async (path: string) => {
      sent.push(`POST ${path}`);
      if (path.endsWith('/consoles')) return next('make', () => ({ console: `k${++made}` }));
      if (path.endsWith('/stop')) return next('stop', () => undefined);
      return next('run', () => ({ ...done, in_transaction: false }));
    }) as ConsoleClient['post'],
    get: (async (path: string) => {
      sent.push(`GET ${path}`);
      return next('get', () => ({ running: false, in_transaction: false }));
    }) as ConsoleClient['get'],
    del: (async (path: string) => {
      sent.push(`DELETE ${path}`);
      return next('del', () => undefined);
    }) as ConsoleClient['del'],
  };
  return { client, sent, queue };
}

const C = '/api/v1/connections/c/consoles';

// A console whose making is answered after the page left (close), after its
// connection's close was found done (forget), or after its run was given up
// with its connection (connectionClosed), is closed at once and never becomes
// the session's. (Given up by the tab's own close, it becomes the session's:
// below.)
test('a console made after its session ended, or after its run was given up, is closed at once and sets nothing', async () => {
  for (const how of ['close', 'forget', 'connectionClosed'] as const) {
    const p = slowProgram();
    let closed = 0;
    const s = new ConsoleSession(p.client, 'c', ['app'], { onClosed: () => closed++ });
    const making = later();
    p.queue.make.push(making.answer);
    s.edit('SELECT 1');
    s.run();
    await settle();
    assert.ok(p.sent.includes(`POST ${C}`), `${how}: the console is being made`);
    if (how === 'close') s.close();
    else if (how === 'forget') s.forget();
    else s.connectionClosed();
    const view = s.state;
    let told = 0;
    s.subscribe(() => told++);
    making.give({ console: 'k9' });
    await settle();
    assert.equal(p.sent.filter((x) => x === `DELETE ${C}/k9`).length, 1, `${how}: the console made is closed, once`);
    assert.ok(!p.sent.some((x) => x.startsWith(`POST ${C}/k9`)), `${how}: nothing runs on it`);
    assert.equal(s.state, view, `${how}: the view is not touched`);
    assert.equal(told, 0, `${how}: nothing is said`);
    assert.equal(closed, 0);
    // Nothing of it is held: no reading, no close of it later.
    const before = p.sent.length;
    await s.poll();
    s.close();
    await settle();
    assert.ok(!p.sent.slice(before).some((x) => x.includes('/k9')), `${how}: it is not this session's console`);
  }
});

test('a session that ended sets nothing by a late answer: a run\'s (answered or refused), a Stop\'s, a close\'s', async () => {
  const gone = () => new ApiError(404, { code: 'not_found', message: '' });
  /** A session with a run on its way (its answer given by the test), on console k1. */
  const running = async () => {
    const p = slowProgram();
    const s = new ConsoleSession(p.client, 'c', ['app']);
    s.edit('SELECT 1');
    s.run();
    await settle();
    const run = later();
    p.queue.run.push(run.answer);
    s.edit('SELECT 2');
    s.run();
    await settle();
    assert.equal(s.state.running, true);
    return { p, s, run };
  };
  const quiet = (s: ConsoleSession) => {
    const view = s.state;
    let told = 0;
    s.subscribe(() => told++);
    return () => {
      assert.equal(s.state, view, 'the view is not touched');
      assert.equal(told, 0, 'nothing is said');
    };
  };
  // A run's answer, or its refusal, after the page left.
  for (const answer of [() => ({ ...done, in_transaction: true }), () => new ApiError(500, { code: 'internal_error', message: 'failed' }), gone]) {
    const { s, run } = await running();
    s.close();
    const check = quiet(s);
    run.give(answer());
    await settle();
    check();
  }
  // A Stop's refusal after the page left.
  {
    const { p, s, run } = await running();
    const stopOut = later();
    p.queue.stop.push(stopOut.answer);
    const stopping = s.stop();
    await settle();
    s.close();
    const check = quiet(s);
    stopOut.give(new ApiError(500, { code: 'internal_error', message: 'failed' }));
    await stopping;
    check();
    run.give(gone());
  }
  // The person's close, answered after the page left.
  for (const answer of [undefined, new ApiError(500, { code: 'internal_error', message: 'failed' })]) {
    const p = slowProgram();
    const s = new ConsoleSession(p.client, 'c', ['app']);
    s.edit('SELECT 1');
    s.run();
    await settle();
    const closeOut = later();
    p.queue.del.push(closeOut.answer);
    const closing = s.askClose();
    await settle();
    assert.equal(s.state.closing, true);
    s.close();
    const check = quiet(s);
    closeOut.give(answer);
    assert.equal(await closing, true, 'the page left meanwhile: nothing of it here');
    check();
  }
});

test('a run pressed again after its connection closed while the first making is on its way: each making is judged by its own run, in both orders of the answers', async () => {
  for (const order of ['first answered first', 'second answered first'] as const) {
    const p = slowProgram();
    const s = new ConsoleSession(p.client, 'c', ['app']);
    const first = later();
    const second = later();
    p.queue.make.push(first.answer, second.answer);
    s.edit('SELECT 1');
    s.run();
    await settle();
    s.connectionClosed();
    assert.equal(s.state.running, false, `${order}: the first run was given up`);
    s.run();
    await settle();
    assert.equal(p.sent.filter((x) => x === `POST ${C}`).length, 2, `${order}: two makings on their way`);
    if (order === 'first answered first') {
      first.give({ console: 'kA' });
      await settle();
      second.give({ console: 'kB' });
    } else {
      second.give({ console: 'kB' });
      await settle();
      first.give({ console: 'kA' });
    }
    await settle();
    assert.equal(p.sent.filter((x) => x === `DELETE ${C}/kA`).length, 1, `${order}: the console of the run given up is closed, once`);
    assert.ok(!p.sent.some((x) => x.startsWith(`POST ${C}/kA`)), `${order}: nothing runs on it`);
    assert.ok(p.sent.includes(`POST ${C}/kB/run`), `${order}: the second run goes to the second console`);
    assert.ok(!p.sent.includes(`DELETE ${C}/kB`), `${order}: the session's console is not closed`);
    assert.equal(s.state.running, false, `${order}: the second run ended`);
    s.close();
    await settle();
    assert.ok(p.sent.includes(`DELETE ${C}/kB`), `${order}: the second console is the session's: the page leaving closes it`);
  }
});

test('a making that fails after the session ended sets nothing, says nothing and closes nothing', async () => {
  const p = slowProgram();
  const s = new ConsoleSession(p.client, 'c', ['app']);
  const making = later();
  p.queue.make.push(making.answer);
  s.edit('SELECT 1');
  s.run();
  await settle();
  s.close();
  const view = s.state;
  let told = 0;
  s.subscribe(() => told++);
  making.give(new ApiError(500, { code: 'internal_error', message: 'failed' }));
  await settle();
  assert.equal(s.state, view, 'the view is not touched');
  assert.equal(told, 0, 'nothing is said');
  assert.ok(!p.sent.some((x) => x.startsWith('DELETE')), 'nothing to close');
});

test('a reading sent before a run that began since decides nothing of the transaction, whether that run ended or not; the next reading decides', async () => {
  for (const answer of [() => ({ running: false, in_transaction: false }), () => new ApiError(404, { code: 'not_found', message: '' })]) {
    const p = slowProgram();
    const s = new ConsoleSession(p.client, 'c', ['app']);
    s.edit('SELECT 1');
    s.run();
    await settle();
    const reading = later();
    p.queue.get.push(reading.answer);
    const asked = s.poll();
    await settle();
    // BEGIN is pressed and answered while the reading is out: a transaction is open.
    p.queue.run.push(async () => ({ ...done, in_transaction: true }));
    s.edit('BEGIN');
    s.run();
    await settle();
    assert.equal(s.state.running, false);
    assert.equal(s.state.inTransaction, true, 'the run opened a transaction');
    reading.give(answer());
    await asked;
    assert.equal(s.state.inTransaction, true, 'the run\'s answer stands');
    assert.equal(s.state.note, null, 'nothing said by the reading');
    // The next reading decides.
    p.queue.get.push(async () => {
      const a = answer();
      if (a instanceof Error) throw a;
      return a;
    });
    await s.poll();
    if (answer() instanceof Error) assert.equal(s.state.note, 'closed_tx', 'the next reading: the console was gone, its transaction rolled back');
    else assert.equal(s.state.inTransaction, false, 'the next reading: no transaction');
  }
});

test('the reading of a close not known sent during a run and answered after that run ended: it says the program has it open, and the run\'s answer of the transaction stands', async () => {
  const p = slowProgram();
  const s = new ConsoleSession(p.client, 'c', ['app']);
  s.edit('SELECT 1');
  s.run();
  await settle();
  const run = later();
  p.queue.run.push(run.answer);
  s.edit('BEGIN');
  s.run();
  await settle();
  assert.equal(s.state.running, true);
  p.queue.del.push(() => Promise.reject(new ApiError(0, { code: NO_ANSWER, message: '' }, { unanswered: 'done' })));
  assert.equal(await s.askClose(), false);
  assert.equal(s.state.closeAsked, 'no_answer');
  // The reading is sent while the run is under way.
  const reading = later();
  p.queue.get.push(reading.answer);
  const asked = s.poll();
  await settle();
  // The run ends first: a transaction is open.
  run.give({ ...done, in_transaction: true });
  await settle();
  assert.equal(s.state.running, false);
  assert.equal(s.state.inTransaction, true, 'the run opened a transaction');
  // Then the reading is answered with the state it read during the run.
  reading.give({ running: true, in_transaction: false });
  await asked;
  assert.equal(s.state.closeAsked, 'still_open', 'the program has it open');
  assert.equal(s.state.inTransaction, true, 'the run\'s answer stands, not a state read during the run');
});

test('a reading sent before a confirmed run that began since decides nothing of the transaction either', async () => {
  const p = fakeProgram();
  const s = new ConsoleSession(p.client, 'c', ['app']);
  s.edit('DROP TABLE t');
  s.run();
  await settle();
  assert.ok(s.state.confirm, 'the window asks');
  const reading = later();
  const get = p.client.get;
  p.client.get = (async (path: string) => (reading.answer() as Promise<unknown>).then(() => get(path)).then(() => ({ running: false, in_transaction: true }))) as ConsoleClient['get'];
  const asked = s.poll();
  await settle();
  s.confirmRun();
  await settle();
  assert.equal(s.state.running, false, 'the confirmed run ended');
  assert.equal(s.state.inTransaction, false, 'it says no transaction');
  reading.give(undefined);
  await asked;
  assert.equal(s.state.inTransaction, false, 'the reading from before the confirmed run says nothing of it');
});

test('the reading of a close not known is sent during a run too: open, it says so but sets nothing of the transaction; gone, the tab goes', async () => {
  for (const found of ['open', 'gone'] as const) {
    const p = slowProgram();
    let closed = 0;
    const s = new ConsoleSession(p.client, 'c', ['app'], { onClosed: () => closed++ });
    s.edit('SELECT 1');
    s.run();
    await settle();
    const run = later();
    p.queue.run.push(run.answer);
    s.edit('SELECT 2');
    s.run();
    await settle();
    assert.equal(s.state.running, true);
    p.queue.del.push(() => Promise.reject(new ApiError(0, { code: NO_ANSWER, message: '' }, { unanswered: 'done' })));
    assert.equal(await s.askClose(), false);
    assert.equal(s.state.closeAsked, 'no_answer');
    const gets = p.sent.filter((x) => x.startsWith('GET')).length;
    p.queue.get.push(async () => {
      if (found === 'gone') throw new ApiError(404, { code: 'not_found', message: '' });
      return { running: true, in_transaction: true };
    });
    await s.poll();
    assert.equal(p.sent.filter((x) => x.startsWith('GET')).length, gets + 1, 'read during the run');
    if (found === 'gone') {
      assert.equal(closed, 1, 'gone: the tab goes');
      continue;
    }
    assert.equal(s.state.closeAsked, 'still_open', 'the program has it open');
    assert.equal(s.state.inTransaction, false, 'nothing of the transaction from a reading taken during the run');
    run.give({ ...done, in_transaction: true });
    await settle();
    assert.equal(s.state.inTransaction, true, 'the run\'s own answer says it');
  }
});

test('a Stop that finds the console gone settles a close whose outcome is not known; with none, it shows no raw error', async () => {
  const gone = () => new ApiError(404, { code: 'not_found', message: '' });
  // With a close not known: the tab goes, as a reading would make it go.
  {
    const p = slowProgram();
    let closed = 0;
    const s = new ConsoleSession(p.client, 'c', ['app'], { onClosed: () => closed++ });
    const run = later();
    s.edit('SELECT 1');
    s.run();
    await settle();
    p.queue.run.push(run.answer);
    s.edit('SELECT 2');
    s.run();
    await settle();
    assert.equal(s.state.running, true);
    p.queue.del.push(() => Promise.reject(new ApiError(0, { code: NO_ANSWER, message: '' }, { unanswered: 'done' })));
    assert.equal(await s.askClose(), false);
    assert.equal(s.state.closeAsked, 'no_answer');
    const stopOut = later();
    p.queue.stop.push(stopOut.answer);
    const stopping = s.stop();
    await settle();
    assert.equal(s.state.stopping, true);
    let told = 0;
    s.subscribe(() => told++);
    stopOut.give(gone());
    await stopping;
    assert.equal(closed, 1, 'the close went through: the tab goes');
    // The tab going ends the run here (end, which tells no listener); nothing is set after it.
    assert.equal(told, 0, 'nothing is set or said after the tab went');
    assert.equal(s.state.error, null, 'no raw error');
    assert.equal(p.sent.filter((x) => x.startsWith('DELETE')).length, 1, 'no second close');
    run.give(gone());
  }
  // With none: no raw error; the run's own answer says what happened.
  {
    const p = slowProgram();
    let closed = 0;
    const s = new ConsoleSession(p.client, 'c', ['app'], { onClosed: () => closed++ });
    const run = later();
    s.edit('SELECT 1');
    s.run();
    await settle();
    p.queue.run.push(run.answer);
    s.edit('SELECT 2');
    s.run();
    await settle();
    p.queue.stop.push(() => Promise.reject(gone()));
    await s.stop();
    assert.equal(s.state.error, null, 'no raw error');
    assert.equal(s.state.stopping, false);
    assert.equal(s.state.running, true, 'the run waits for its own answer');
    assert.equal(closed, 0);
    run.give(gone());
    await settle();
    assert.equal(s.state.running, false);
    assert.equal(s.state.note, 'closed', 'the run\'s own answer says the console was closed');
    assert.equal(s.state.error, null);
    // Another refusal of the Stop is still shown, with its own words.
    const p2 = slowProgram();
    const s2 = new ConsoleSession(p2.client, 'c', ['app']);
    s2.edit('SELECT 1');
    s2.run();
    await settle();
    const run2 = later();
    p2.queue.run.push(run2.answer);
    s2.edit('SELECT 2');
    s2.run();
    await settle();
    const refusal = new ApiError(500, { code: 'internal_error', message: 'failed' });
    p2.queue.stop.push(() => Promise.reject(refusal));
    await s2.stop();
    assert.equal(s2.state.error, refusal);
    run2.give({ ...done });
  }
});

test('a reading\'s answer decides nothing while a run is under way: the run\'s own answer does', async () => {
  const gone = () => new ApiError(404, { code: 'not_found', message: '' });
  for (const answer of [gone, () => ({ running: false, in_transaction: true })]) {
    const p = slowProgram();
    const s = new ConsoleSession(p.client, 'c', ['app']);
    s.edit('SELECT 1');
    s.run();
    await settle();
    const reading = later();
    p.queue.get.push(reading.answer);
    const asked = s.poll();
    await settle();
    const run = later();
    p.queue.run.push(run.answer);
    s.edit('SELECT 2');
    s.run();
    await settle();
    assert.equal(s.state.running, true);
    reading.give(answer());
    await asked;
    assert.equal(s.state.note, null, 'nothing said by the reading');
    assert.equal(s.state.inTransaction, false, 'nothing set by the reading');
    run.give(gone());
    await settle();
    assert.equal(s.state.running, false);
    assert.equal(s.state.note, 'closed', 'the run\'s own answer: the console was closed, nothing ran');
    assert.equal(s.state.error, null, 'no raw not_found');
  }
});

// From the door's header, through the client, to what a close ends as: the
// same close held with 1, with no header, and with 0.
test('the door\'s header decides through the client what a held close ends as: 1 and none not known (the door\'s sentence beside it only with 1), 0 refused', async () => {
  for (const header of ['1', null, '0'] as const) {
    const env: Env = {
      fetch: async () =>
        new Response(JSON.stringify({ error: { code: 'DBM_NOT_ANSWERING', message: 'Held.', message_tr: 'Tutuldu.' } }), {
          status: 503,
          headers: { 'Content-Type': 'application/json', 'X-CelikPanel-Door': '1', 'Retry-After': '5', ...(header === null ? {} : { [DOOR_SENT]: header }) },
        }),
      storage: null,
    };
    const door = new Client(env);
    const p = closeProgram();
    // The console's own requests as the fake program answers them; its close through the client, answered by the door.
    const s = new ConsoleSession({ ...p.client, del: door.del.bind(door) as ConsoleClient['del'] }, 'c', ['app']);
    s.edit('BEGIN');
    s.run();
    await settle();
    assert.equal(s.state.inTransaction, true);
    assert.equal(await s.askClose(), false);
    if (header === '0') {
      assert.equal(s.state.closeAsked, 'refused', 'not passed on: nothing was closed');
      assert.equal(asideWords(s.state.closeError), null);
    } else {
      assert.equal(s.state.closeAsked, 'held', `${header}: it may have been done`);
      assert.deepEqual(asideWords(s.state.closeError), header === '1' ? { en: 'Held.', tr: 'Tutuldu.' } : null, `${header}: the door's sentence beside it only when it said it passed it on`);
    }
  }
});

// --- a making of unknown outcome ---------------------------------------------------

/** What the panel's door answers to a console's making when it holds it, with its header ('1', '0', or none), as the client makes it. */
async function doorHold(header: '1' | '0' | null): Promise<ApiError> {
  const env: Env = {
    fetch: async () =>
      new Response(JSON.stringify({ error: { code: 'DBM_NOT_ANSWERING', message: 'Held.', message_tr: 'Tutuldu.' } }), {
        status: 503,
        headers: { 'Content-Type': 'application/json', 'X-CelikPanel-Door': '1', 'Retry-After': '5', ...(header === null ? {} : { [DOOR_SENT]: header }) },
      }),
    storage: null,
  };
  const door = new Client(env);
  try {
    await door.post(C, { path: ['app'] });
  } catch (err) {
    assert.ok(err instanceof ApiError);
    return err;
  }
  throw new Error('the door did not hold it');
}

test('a making whose outcome is not known ends the run in place: nothing of the script ran, the screen says a session may have been opened, and the workspace is told', async () => {
  const errors: Array<[string, () => Promise<ApiError>]> = [
    ['no answer', async () => noAnswer()],
    ['held with 1', () => doorHold('1')],
    ['held unsaid', () => doorHold(null)],
  ];
  for (const [what, make] of errors) {
    const err = await make();
    const p = slowProgram();
    let unseen = 0;
    const s = new ConsoleSession(p.client, 'c', ['app'], { onUnseen: () => unseen++ });
    p.queue.make.push(async () => Promise.reject(err));
    s.edit('DELETE FROM t');
    s.run();
    assert.equal(s.holds(), true, `${what}: while the making is on its way the session may hold a console`);
    await settle();
    assert.equal(s.state.running, false, what);
    assert.equal(s.state.note, 'make_unknown', `${what}: said as the making's, not as a failure`);
    assert.equal(s.state.error, null, `${what}: not the run's own failure`);
    assert.equal(s.state.noteError, err, `${what}: the answer kept, for the door's sentence`);
    assert.equal(unseen, 1, `${what}: the workspace is told once`);
    assert.ok(!p.sent.some((x) => x.endsWith('/run')), `${what}: nothing of the script was sent`);
    assert.equal(s.holds(), false, `${what}: no console the page knows`);
    // Run pressed again: a new making, and the note goes.
    s.run();
    await settle();
    assert.equal(p.sent.filter((x) => x === `POST ${C}`).length, 2, `${what}: Run makes a console when pressed again`);
    assert.equal(s.state.note, null);
    assert.equal(s.state.noteError, null);
    assert.equal(unseen, 1);
  }
});

test('the run\'s own outcome not known, and a making refused with an answer, stay failures of the run: no making note, nobody told', async () => {
  const refusals: Array<[string, 'make' | 'run', () => Promise<ApiError>]> = [
    ['the run without an answer', 'run', async () => new ApiError(0, { code: NO_ANSWER, message: '' }, { unanswered: 'run' })],
    ['the making refused', 'make', async () => new ApiError(409, { code: 'too_many_consoles', message: 'too many' })],
    ['the making failed', 'make', async () => new ApiError(500, { code: 'internal_error', message: 'failed' })],
    ['the making held with 0', 'make', () => doorHold('0')],
    ['the making not sent', 'make', async () => notSent()],
  ];
  for (const [what, where, make] of refusals) {
    const err = await make();
    const p = slowProgram();
    let unseen = 0;
    const s = new ConsoleSession(p.client, 'c', ['app'], { onUnseen: () => unseen++ });
    p.queue[where].push(async () => Promise.reject(err));
    s.edit('SELECT 1');
    s.run();
    await settle();
    assert.equal(s.state.running, false, what);
    assert.equal(s.state.error, err, `${what}: said as the run's failure`);
    assert.notEqual(s.state.note, 'make_unknown', what);
    assert.equal(unseen, 0, `${what}: the workspace is not told`);
  }
});

test('a making of unknown outcome after the run was given up still tells the workspace, and sets nothing', async () => {
  const p = slowProgram();
  let unseen = 0;
  const s = new ConsoleSession(p.client, 'c', ['app'], { onUnseen: () => unseen++ });
  const making = later();
  p.queue.make.push(making.answer);
  s.edit('SELECT 1');
  s.run();
  await settle();
  s.connectionClosed();
  const view = s.state;
  making.give(noAnswer());
  await settle();
  assert.equal(unseen, 1, 'a console may hold the connection all the same');
  assert.equal(s.state, view, 'nothing is set');
});

// --- one place ---------------------------------------------------------------

test('a session has one place: every console it makes is made there, also the one made after the first was found closed', async () => {
  const p = slowProgram();
  const s = new ConsoleSession(p.client, 'c', ['db', 'sales']);
  const bodies: unknown[] = [];
  const post = p.client.post;
  p.client.post = (async (path: string, body?: unknown) => {
    if (path === C) bodies.push(body);
    return post(path, body);
  }) as ConsoleClient['post'];
  s.edit('SELECT 1');
  s.run();
  await settle();
  assert.deepEqual(s.state.scope, ['db', 'sales'], 'the console is in the session\'s place');
  // Found closed on the program's side (its time without use): Run pressed again makes a new one, in the same place.
  p.queue.get.push(async () => Promise.reject(new ApiError(404, { code: 'not_found', message: '' })));
  await s.poll();
  assert.equal(s.holds(), false);
  s.run();
  await settle();
  assert.deepEqual(bodies, [{ path: ['db', 'sales'] }, { path: ['db', 'sales'] }]);
  assert.ok(!p.sent.some((x) => x.startsWith('DELETE')), 'nothing is closed before a run');
});

test('Stop while the run\'s making is on its way sends nothing; a making left from a run given up does not keep Stop from the run that holds a console', async () => {
  {
    const p = slowProgram();
    const s = new ConsoleSession(p.client, 'c', ['app']);
    const making = later();
    p.queue.make.push(making.answer);
    s.edit('SELECT 1');
    s.run();
    await settle();
    await s.stop();
    assert.ok(!p.sent.some((x) => x.endsWith('/stop')), 'no console yet: nothing to stop');
    assert.equal(s.state.stopping, false);
    making.give({ console: 'k1' });
    await settle();
  }
  {
    const p = slowProgram();
    const s = new ConsoleSession(p.client, 'c', ['app']);
    const stale = later();
    const run = later();
    p.queue.make.push(stale.answer);
    p.queue.run.push(run.answer);
    s.edit('SELECT 1');
    s.run();
    await settle();
    // Given up with its connection's close while its making is on its way; Run pressed again, and that making answered first.
    s.connectionClosed();
    s.run();
    await settle();
    assert.equal(s.state.running, true, 'the second run runs on its console');
    assert.equal(s.holds(), true);
    await s.stop();
    assert.equal(p.sent.filter((x) => x.endsWith('/stop')).length, 1, 'Stop is sent to the console that runs');
    run.give({ ...done });
    stale.give({ console: 'kStale' });
    await settle();
    assert.equal(p.sent.filter((x) => x === `DELETE ${C}/kStale`).length, 1, 'the late console is closed at once');
  }
});

// --- the tab's close while its run's console is being made --------------------

/** A session whose run's making is on its way (answered by the test), and the tab's close asked meanwhile. */
async function closeWhileMaking() {
  const p = slowProgram();
  let unseen = 0;
  let closed = 0;
  const s = new ConsoleSession(p.client, 'c', ['app'], { onUnseen: () => unseen++, onClosed: () => closed++ });
  const making = later();
  p.queue.make.push(making.answer);
  s.edit('SELECT 1');
  s.run();
  await settle();
  let went: boolean | 'waiting' = 'waiting';
  const asked = s.askClose().then((v) => (went = v));
  await settle();
  assert.equal(went, 'waiting', 'the tab never goes while the making is on its way');
  assert.equal(s.state.running, false, 'the run is given up');
  assert.equal(s.state.closing, true);
  return { p, s, making, asked, went: () => went, unseen: () => unseen, closed: () => closed };
}

test('a console made while the tab\'s close waits becomes the tab\'s console: its close is sent first, and the tab goes only when that close is known done', async () => {
  const w = await closeWhileMaking();
  const del = later();
  w.p.queue.del.push(del.answer);
  w.making.give({ console: 'k9' });
  await settle();
  assert.equal(w.p.sent.filter((x) => x === `DELETE ${C}/k9`).length, 1, 'its close is sent');
  assert.equal(w.went(), 'waiting', 'the tab waits for that close');
  assert.equal(w.s.holds(), true, 'the session holds it meanwhile');
  del.give(undefined);
  await w.asked;
  assert.equal(w.went(), true, 'known done: the tab goes');
  assert.ok(!w.p.sent.some((x) => x.startsWith(`POST ${C}/k9`)), 'nothing of the run was sent on it');
  assert.equal(w.unseen(), 0, 'nobody told: the console is known, and closed');
  assert.equal(w.s.holds(), false);
});

test('a console made while the tab\'s close waits, whose close is then not sent, refused or not known: the tab stays, says so and keeps the console, as for any close of a tab', async () => {
  for (const [what, answer, said] of [
    ['not sent', notSent, 'not_sent'],
    ['refused', () => new ApiError(500, { code: 'internal_error', message: 'failed' }), 'refused'],
    ['not known', noAnswer, 'no_answer'],
  ] as const) {
    const w = await closeWhileMaking();
    w.p.queue.del.push(async () => Promise.reject(answer()));
    w.making.give({ console: 'k9' });
    await w.asked;
    assert.equal(w.went(), false, `${what}: the tab stays`);
    assert.equal(w.s.state.closeAsked, said, `${what}: and says why`);
    assert.equal(w.s.state.closing, false);
    assert.equal(w.s.holds(), true, `${what}: the console is the tab's`);
    assert.ok(!w.p.sent.some((x) => x.startsWith(`POST ${C}/k9`)), `${what}: nothing of the run was sent on it`);
    if (what === 'not known') {
      // What came of that close is read, on that console.
      await w.s.poll();
      assert.ok(w.p.sent.includes(`GET ${C}/k9`), `${what}: read`);
    } else {
      // Asked again, its close is sent again, to the same console.
      assert.equal(await w.s.askClose(), true);
      assert.equal(w.p.sent.filter((x) => x === `DELETE ${C}/k9`).length, 2, `${what}: closed when asked again`);
    }
  }
});

test('a making whose outcome is not known while the tab\'s close waits tells the workspace and lets the tab go; a making refused lets it go too; nothing is closed', async () => {
  for (const what of ['not known', 'refused'] as const) {
    const w = await closeWhileMaking();
    w.making.give(what === 'not known' ? noAnswer() : new ApiError(409, { code: 'too_many_consoles', message: '' }));
    await w.asked;
    assert.equal(w.went(), true, `${what}: the tab goes, nothing known to close`);
    assert.equal(w.unseen(), what === 'not known' ? 1 : 0, `${what}: the workspace told only when a console may exist`);
    assert.ok(!w.p.sent.some((x) => x.startsWith('DELETE')), `${what}: nothing to close`);
  }
});

test('a making given up another way while the tab\'s close waits is closed at once, best-effort; the session ended meanwhile, the close sets nothing', async () => {
  for (const how of ['connection closed', 'connection\'s close found done', 'page left'] as const) {
    const w = await closeWhileMaking();
    if (how === 'connection closed') w.s.connectionClosed();
    else if (how === 'connection\'s close found done') w.s.forget();
    else w.s.close();
    // Its close is not answered: best-effort, its failure not said.
    w.p.queue.del.push(async () => Promise.reject(noAnswer()));
    const view = w.s.state;
    w.making.give({ console: 'k9' });
    await w.asked;
    assert.equal(w.p.sent.filter((x) => x === `DELETE ${C}/k9`).length, 1, `${how}: closed at once, once`);
    assert.equal(w.s.holds(), false, `${how}: never the session's`);
    assert.equal(w.went(), true, `${how}: nothing kept`);
    if (how !== 'connection closed') assert.equal(w.s.state, view, `${how}: the session ended: nothing set`);
    else assert.equal(w.s.state.closing, false);
    assert.equal(w.closed(), 0);
  }
});

test('the tab\'s close does not wait for a stale making: with a console held it is the close of that console, at once; with none it goes at once; the stale console is closed when it answers', async () => {
  // A later run holds a console and runs a statement.
  {
    const p = slowProgram();
    const s = new ConsoleSession(p.client, 'c', ['app']);
    const stale = later();
    const run = later();
    const del = later();
    p.queue.make.push(stale.answer);
    p.queue.run.push(run.answer);
    p.queue.del.push(del.answer);
    s.edit('SELECT 1');
    s.run();
    await settle();
    s.connectionClosed();
    s.run();
    await settle();
    assert.equal(s.state.running, true);
    let went: boolean | 'waiting' = 'waiting';
    const asked = s.askClose().then((v) => (went = v));
    await settle();
    assert.ok(p.sent.includes(`DELETE ${C}/k1`), 'the console held is closed at once, the stale making not waited for');
    assert.equal(s.state.running, true, 'its run is not given up here: the program stops it with its console');
    del.give(undefined);
    await asked;
    assert.equal(went, true);
    run.give(new ApiError(404, { code: 'not_found', message: '' }));
    stale.give({ console: 'kStale' });
    await settle();
    assert.equal(p.sent.filter((x) => x === `DELETE ${C}/kStale`).length, 1, 'the stale console is closed at once');
  }
  // No run under way: the tab goes at once.
  {
    const p = slowProgram();
    const s = new ConsoleSession(p.client, 'c', ['app']);
    const stale = later();
    p.queue.make.push(stale.answer);
    s.edit('SELECT 1');
    s.run();
    await settle();
    s.connectionClosed();
    let went: boolean | 'waiting' = 'waiting';
    void s.askClose().then((v) => (went = v));
    await settle();
    assert.equal(went, true, 'nothing held, nothing under way: the tab goes at once');
    stale.give({ console: 'kStale' });
    await settle();
    assert.equal(p.sent.filter((x) => x === `DELETE ${C}/kStale`).length, 1, 'closed when it answers');
  }
});

test('a run the connection\'s guard gave up before it was sent, while the session goes on (its connection opened again or gone meanwhile), ends quietly: the tab no longer runs, nothing is said, and the next Run goes', async () => {
  const givenUp = () => Promise.reject(new DOMException('The connection was closed.', 'AbortError'));
  for (const where of ['the run', 'the making'] as const) {
    const p = slowProgram();
    const told: boolean[] = [];
    const s = new ConsoleSession(p.client, 'c', ['app'], { onRunning: (r) => told.push(r) });
    if (where === 'the run') p.queue.run.push(givenUp);
    else p.queue.make.push(givenUp);
    s.edit('SELECT 1');
    s.run();
    assert.equal(s.state.running, true);
    await settle();
    assert.equal(s.state.running, false, `${where}: the tab no longer says it runs`);
    assert.equal(s.state.error, null, `${where}: no failure is said`);
    assert.equal(s.state.note, null, `${where}: no note`);
    assert.equal(s.state.answer, null);
    assert.deepEqual(told, [true, false], `${where}: the statement is told ended, so the reads that wait for it go`);
    s.run();
    await settle();
    assert.equal(s.state.running, false);
    assert.ok(s.state.answer, `${where}: the next Run goes and is answered`);
  }
});