import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ApiError } from './api.ts';
import { PLAN_MARGIN_SECONDS } from './change.ts';
import { refusedOp, TableFlow, tableProblem, withoutWindow } from './tableFlow.ts';
import { TABLE_PLAN_PATH, TABLE_RUN_PATH, type TablePlan, type TablePlanBody, type TableResult } from './tableWire.ts';

const body: TablePlanBody = { table: { path: ['db'], kind: 'table', name: 't' }, ops: [{ kind: 'rename_table', name: 'u' }], acknowledged: '' };

function plan(id: string, over: Partial<TablePlan> = {}): TablePlan {
  return { plan: id, expires_in_seconds: 120, table: body.table, statements: [{ text: 'ALTER TABLE t RENAME TO u', effect: 'structure', params: [] }], all_or_nothing: true, notes: [], caution: null, confirms: false, ...over };
}

const result: TableResult = { container: ['db'], table: { path: ['db'], kind: 'table', name: 'u' }, warnings: [], warnings_cut: false };

function rig(answers: Array<(path: string, sent: unknown) => unknown>) {
  const sent: Array<{ path: string; body: unknown }> = [];
  let clock = 1_000_000;
  const flow = new TableFlow({
    post: async <T,>(path: string, b: unknown) => {
      sent.push({ path, body: b });
      const next = answers.shift();
      if (!next) throw new Error(`nothing scripted for ${path}`);
      const out = next(path, b);
      if (out instanceof Error) throw out;
      return out as T;
    },
    now: () => clock,
  });
  const done: Array<[TableResult, TablePlanBody]> = [];
  flow.onDone = (a, b) => done.push([a, b]);
  return { flow, sent, done, advance: (ms: number) => (clock += ms) };
}

test('a change of structure is planned and shown, and runs by the plan’s identifier only, once', async () => {
  const r = rig([() => plan('p1'), () => result]);
  await r.flow.plan(body);
  assert.equal(r.flow.get()?.phase, 'shown');
  assert.deepEqual(r.sent, [{ path: TABLE_PLAN_PATH, body }], 'nothing runs before the person says so');
  await r.flow.run();
  assert.deepEqual(r.sent[1], { path: TABLE_RUN_PATH, body: { plan: 'p1' } }, 'the run sends the identifier, never SQL');
  assert.equal(r.flow.get(), null);
  assert.deepEqual(r.done, [[result, body]]);
  await r.flow.run();
  assert.equal(r.sent.length, 2, 'nothing more is sent');
});

test('a plan about to expire is planned again and shown, never run', async () => {
  const r = rig([() => plan('p1', { expires_in_seconds: 20 }), () => plan('p2')]);
  await r.flow.plan(body);
  r.advance((20 - PLAN_MARGIN_SECONDS) * 1000);
  await r.flow.run();
  assert.deepEqual(r.sent.map((s) => s.path), [TABLE_PLAN_PATH, TABLE_PLAN_PATH]);
  assert.equal(r.flow.get()?.plan?.plan, 'p2');
});

test('a caution is accepted for this flow only and goes with every later plan', async () => {
  const caution = { owners: ['other'], owners_cut: false, reason: 'drv.caution', token: 'tok' };
  const r = rig([() => new ApiError(409, { code: 'caution', message: 'm', caution }), () => plan('p1'), () => plan('p2')]);
  await r.flow.plan(body);
  assert.equal(r.flow.get()?.problem?.fix, 'acknowledge');
  await r.flow.accept();
  assert.equal((r.sent[1]!.body as TablePlanBody).acknowledged, 'tok');
  await r.flow.plan({ ...body, acknowledged: '' });
  assert.equal((r.sent[2]!.body as TablePlanBody).acknowledged, 'tok', 'the accepted token is the flow’s, whatever the body says');
  assert.equal(new TableFlow({ post: async () => plan('x') as never, now: () => 0 }).acknowledged(), '', 'another flow holds none');
});

test('each refusal has its fix: changed elsewhere, locked, gone, stopped, refused at an operation', async () => {
  const cases: Array<[ApiError, 'plan' | 'run', string, string]> = [
    [new ApiError(409, { code: 'structure_changed', message: 'the column is no longer what the page showed; read the table again' }), 'plan', 'structure_changed', 'reread'],
    [new ApiError(409, { code: 'structure_changed', message: '' }), 'run', 'structure_changed', 'reread'],
    [new ApiError(409, { code: 'locked', message: 'lock' }), 'run', 'locked', 'replan'],
    [new ApiError(404, { code: 'not_found', message: 'no plan' }), 'run', 'plan_gone', 'replan'],
    [new ApiError(404, { code: 'not_found', message: 'no table' }), 'plan', 'not_found', 'general'],
    [new ApiError(422, { code: 'time_limit', message: 'slow' }), 'run', 'time_limit', 'stopped'],
    [new ApiError(422, { code: 'time_limit', message: 'slow' }), 'plan', 'time_limit', 'replan'],
    [new ApiError(400, { code: 'invalid_request', message: 'ops[1]: gives a default expression that the tool does not take as one expression: it holds a comment', field: 'ops' }), 'plan', 'invalid_request', 'correct'],
    [new ApiError(422, { code: 'constraint_violated', message: 'dup' }), 'run', 'constraint_violated', 'correct'],
    [new ApiError(422, { code: 'engine_error', message: 'no' }), 'run', 'engine_error', 'correct'],
    [new ApiError(0, { code: 'no_answer', message: '' }), 'run', 'no_answer', 'general'],
    // Sent and not answered: it may or may not have run; the window offers only Close.
    [new ApiError(0, { code: 'no_answer', message: '' }, { unanswered: 'run' }), 'run', 'unanswered', 'unanswered'],
    [new ApiError(0, { code: 'no_answer', message: '' }, { unanswered: 'nothing' }), 'plan', 'no_answer', 'general'],
    [new ApiError(0, { code: 'not_sent', message: '' }), 'run', 'not_sent', 'general'],
    // Held by the panel's door after it passed the run on, or without saying that it did not: as unanswered, in words of its own.
    [new ApiError(503, { code: 'door_hold', message: '' }, { unanswered: 'run' }), 'run', 'unanswered_held', 'unanswered'],
    // Held with the door's word that it did not pass it on: nothing ran.
    [new ApiError(503, { code: 'door_hold', message: '' }, { unanswered: 'nothing' }), 'run', 'door_hold', 'general'],
  ];
  for (const [error, phase, code, fix] of cases) {
    const p = tableProblem(error, phase);
    assert.equal(p.code, code, `${error.code} ${phase}`);
    assert.equal(p.fix, fix, `${error.code} ${phase}`);
  }
  const refused = tableProblem(cases[7]![0], 'plan');
  assert.equal(refused.op, 1, 'the operation the program names');
  assert.equal(refused.words, 'gives a default expression that the tool does not take as one expression: it holds a comment', 'the driver’s reason without its place');
  assert.equal(tableProblem(new Error('x'), 'plan').fix, 'general');
});

test('the operation of a refusal comes from the answer’s index where it is given, else from the program’s message', () => {
  const withIndex = new ApiError(400, { code: 'invalid_request', message: 'ops[3]: x', index: 2 });
  assert.deepEqual(refusedOp(withIndex), { op: 2, words: 'x' });
  assert.deepEqual(refusedOp(new ApiError(400, { code: 'invalid_request', message: 'ops[0]: gives a name' })), { op: 0, words: 'gives a name' });
  assert.deepEqual(refusedOp(new ApiError(400, { code: 'invalid_request', message: 'table: has a name longer than 63 bytes' })), { op: null, words: 'table: has a name longer than 63 bytes' });
  assert.deepEqual(refusedOp(new ApiError(400, { code: 'invalid_request', message: 'ops: holds 1 to 64 operations' })), { op: null, words: 'ops: holds 1 to 64 operations' });
});

test('a refused run keeps the plan beside the refusal; Try again plans the same change again', async () => {
  const r = rig([() => plan('p1', { all_or_nothing: false }), () => new ApiError(422, { code: 'time_limit', message: 'stopped' }), () => plan('p2')]);
  await r.flow.plan(body);
  await r.flow.run();
  const s = r.flow.get();
  assert.equal(s?.phase, 'failed');
  assert.equal(s?.plan?.plan, 'p1', 'what a stopped run leaves is what its plan said');
  assert.equal(s?.plan?.all_or_nothing, false);
  await r.flow.again();
  assert.equal(r.flow.get()?.plan?.plan, 'p2');
  assert.equal(r.done.length, 0);
});

test('an answer that comes after the flow was closed changes nothing', async () => {
  let release: (v: unknown) => void = () => undefined;
  const flow = new TableFlow({ post: <T,>() => new Promise<T>((res) => (release = res as (v: unknown) => void)), now: () => 0 });
  const planned = flow.plan(body);
  flow.close();
  release(plan('late'));
  await planned;
  assert.equal(flow.get(), null);
});

test('a run that succeeds after the window was closed is still said, so the screens read again; a refusal then is not', async () => {
  const answers: Array<(v: unknown) => void> = [];
  const failures: Array<(e: unknown) => void> = [];
  const flow = new TableFlow({
    post: <T,>() =>
      new Promise<T>((res, rej) => {
        answers.push(res as (v: unknown) => void);
        failures.push(rej);
      }),
    now: () => 0,
  });
  const done: TableResult[] = [];
  flow.onDone = (a) => done.push(a);
  const p1 = flow.plan(body);
  answers.shift()!(plan('p1'));
  failures.shift();
  await p1;
  const ran = flow.run();
  flow.close();
  answers.shift()!(result);
  failures.shift();
  await ran;
  assert.equal(flow.get(), null, 'the closed window stays closed');
  assert.deepEqual(done, [result]);
  // A change asked meanwhile is not touched by the earlier run's answer.
  const p0 = flow.plan(body);
  const ran2 = (async () => {
    answers.shift()!(plan('p0'));
    failures.shift();
    await p0;
    const r = flow.run();
    flow.close();
    const next = flow.plan(body);
    answers.shift()!(result);
    failures.shift();
    await r;
    assert.equal(flow.get()?.phase, 'planning', 'the change asked after the close keeps its window');
    answers.shift()!(plan('p0b'));
    failures.shift();
    await next;
    flow.close();
  })();
  await ran2;
  assert.equal(done.length, 2);

  const p2 = flow.plan(body);
  answers.shift()!(plan('p2'));
  failures.shift();
  await p2;
  const refused = flow.run();
  flow.close();
  answers.shift();
  failures.shift()!(new ApiError(409, { code: 'locked', message: 'held' }));
  await refused;
  assert.equal(flow.get(), null, 'a refusal after the close changes nothing');
  assert.equal(done.length, 2);
});

test('a plan or a run the page gave up before sending it is no failure: nothing is said, and the flow holds nothing', async () => {
  const givenUp = () => new DOMException('The connection was closed.', 'AbortError');
  {
    const r = rig([() => givenUp()]);
    await r.flow.plan(body);
    assert.equal(r.flow.get(), null, 'a plan given up: no problem shown');
  }
  {
    const r = rig([() => plan('p1'), () => givenUp()]);
    const unanswered: TablePlanBody[] = [];
    r.flow.onUnanswered = (b) => unanswered.push(b);
    await r.flow.plan(body);
    await r.flow.run();
    assert.equal(r.flow.get(), null, 'a run given up: no problem shown');
    assert.deepEqual(r.done, [], 'not said as done');
    assert.deepEqual(unanswered, [], 'nor as one whose outcome is not known: it was never sent');
  }
  // Any other failure that is no answer of the program stays a failure.
  {
    const r = rig([() => new TypeError('boom')]);
    await r.flow.plan(body);
    assert.equal(r.flow.get()?.problem?.fix, 'general');
  }
});

test('a run whose outcome is not known is said (onUnanswered), also after the window was closed; the window stays as it was', async () => {
  const unknown = () => new ApiError(0, { code: 'no_answer', message: '' }, { unanswered: 'run' });
  for (const closed of [false, true]) {
    let answer: (v: unknown) => void = () => undefined;
    const r = rig([() => plan('p1'), () => new Promise((_, reject) => (answer = reject))]);
    const unanswered: TablePlanBody[] = [];
    r.flow.onUnanswered = (b) => unanswered.push(b);
    await r.flow.plan(body);
    const running = r.flow.run();
    if (closed) r.flow.close();
    answer(unknown());
    await running;
    assert.deepEqual(unanswered, [body], `closed ${closed}: said once, with its body`);
    if (closed) assert.equal(r.flow.get(), null);
    else assert.equal(r.flow.get()?.problem?.fix, 'unanswered', 'the window says it may or may not have run, and offers Close only');
  }
  // An answered refusal of the run is not said so.
  const r = rig([() => plan('p1'), () => new ApiError(409, { code: 'locked', message: '' })]);
  let said = 0;
  r.flow.onUnanswered = () => said++;
  await r.flow.plan(body);
  await r.flow.run();
  assert.equal(said, 0);
});

test('a window of the tree\'s actions that ends takes away only itself: an end that comes late, after a newer window was opened, leaves that one shown', () => {
  type Act = { kind: 'drop'; n: number };
  const a: Act = { kind: 'drop', n: 1 };
  const b: Act = { kind: 'drop', n: 2 };
  assert.equal(withoutWindow<Act>(1)(a), null, 'its own end takes it away');
  assert.equal(withoutWindow<Act>(1)(b), b, 'the older window\'s late end leaves the newer one');
  assert.equal(withoutWindow<Act>(2)(a), a, 'and the other way round');
  assert.equal(withoutWindow<Act>(1)(null), null, 'nothing shown: nothing changes');
});