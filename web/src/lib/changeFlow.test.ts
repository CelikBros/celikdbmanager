import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ApiError } from './api.ts';
import { PLAN_MARGIN_SECONDS } from './change.ts';
import { ChangeFlow, PLAN_PATH, RUN_PATH } from './changeFlow.ts';
import type { ChangeAnswer, ChangeBody, Plan } from './wire.ts';

const body: ChangeBody = {
  relation: { path: ['db'], kind: 'table', name: 't' },
  kind: 'update',
  rows: [{ values: [{ column: 'id', null: false, text: '1', binary: false, size: 1, truncated: false }] }],
  set: [{ column: 'v', null: false, default: false, text: 'x' }],
  acknowledged: '',
};

function plan(id: string, over: Partial<Plan> = {}): Plan {
  return {
    plan: id,
    expires_in_seconds: 120,
    kind: 'update',
    relation: body.relation,
    rows: 1,
    statements: [{ text: 'UPDATE t SET v = $1 WHERE id = $2', effect: 'write', params: [] }],
    all_or_nothing: true,
    notes: [],
    caution: null,
    confirms: false,
    ...over,
  };
}

const answer: ChangeAnswer = { kind: 'update', columns: [], row: null, deleted: 0 };

/** A program answering from a script, and a clock the test moves. */
function rig(answers: Array<(path: string, sent: unknown) => unknown>) {
  const sent: Array<{ path: string; body: unknown }> = [];
  let clock = 1_000_000;
  const flow = new ChangeFlow({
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
  const done: Array<[ChangeAnswer, ChangeBody]> = [];
  flow.onDone = (a, b) => done.push([a, b]);
  return { flow, sent, done, advance: (ms: number) => (clock += ms) };
}

test('a change is planned and shown, and runs by the plan’s identifier only when asked', async () => {
  const r = rig([() => plan('p1'), () => answer]);
  await r.flow.plan(body);
  assert.equal(r.flow.get()?.phase, 'shown');
  assert.equal(r.flow.get()?.plan?.plan, 'p1');
  assert.deepEqual(r.sent, [{ path: PLAN_PATH, body }], 'nothing runs before the person says so');
  await r.flow.run();
  assert.deepEqual(r.sent[1], { path: RUN_PATH, body: { plan: 'p1' } }, 'the run sends the identifier, never SQL');
  assert.equal(r.flow.get(), null);
  assert.deepEqual(r.done, [[answer, body]]);
});

test('a plan the page takes for expired is planned again and shown, never run', async () => {
  const r = rig([() => plan('p1'), () => plan('p2'), () => answer]);
  await r.flow.plan(body);
  r.advance((120 - PLAN_MARGIN_SECONDS) * 1000);
  await r.flow.run();
  assert.deepEqual(r.sent.map((s) => s.path), [PLAN_PATH, PLAN_PATH], 'no run of the dead plan');
  assert.equal(r.flow.get()?.phase, 'shown');
  assert.equal(r.flow.get()?.plan?.plan, 'p2', 'the new plan is shown');
  assert.deepEqual(r.done, [], 'and waits for the person');
  await r.flow.run();
  assert.deepEqual(r.sent[2], { path: RUN_PATH, body: { plan: 'p2' } });
});

test('a plan the program no longer keeps (404 at the run) is said, and planned again on request', async () => {
  const r = rig([() => plan('p1'), () => new ApiError(404, { code: 'not_found', message: 'the plan is unknown' }), () => plan('p2')]);
  await r.flow.plan(body);
  await r.flow.run();
  const f = r.flow.get();
  assert.equal(f?.phase, 'failed');
  assert.equal(f?.problem?.fix, 'replan');
  assert.equal(f?.plan?.plan, 'p1', 'the plan that failed stays shown beside its problem');
  await r.flow.again();
  assert.equal(r.flow.get()?.plan?.plan, 'p2');
  assert.deepEqual(r.sent.map((s) => s.path), [PLAN_PATH, RUN_PATH, PLAN_PATH]);
});

test('a caution: shown, and once accepted every later plan of the document carries its token', async () => {
  const caution = { owners: ['owner'], owners_cut: false, reason: 'x.caution.write_owners', token: 'tok' };
  const r = rig([() => new ApiError(409, { code: 'caution', message: '', caution }), () => plan('p1', { caution }), () => plan('p2')]);
  await r.flow.plan(body);
  assert.equal(r.flow.get()?.problem?.fix, 'acknowledge');
  assert.equal((r.sent[0]!.body as ChangeBody).acknowledged, '');
  await r.flow.accept();
  assert.equal((r.sent[1]!.body as ChangeBody).acknowledged, 'tok');
  assert.equal(r.flow.get()?.plan?.caution?.token, 'tok');
  r.flow.close();
  await r.flow.plan(body);
  assert.equal((r.sent[2]!.body as ChangeBody).acknowledged, 'tok', 'the token stays for the document');
  assert.equal(r.flow.acknowledged(), 'tok');
});

test('accept does nothing without a caution', async () => {
  const r = rig([() => new ApiError(409, { code: 'locked', message: '' })]);
  await r.flow.plan(body);
  await r.flow.accept();
  assert.equal(r.sent.length, 1);
  assert.equal(r.flow.acknowledged(), '');
});

test('the engine refuses the values at the run: its words, and the change kept to correct', async () => {
  const r = rig([() => plan('p1'), () => new ApiError(422, { code: 'warning', message: "Data truncated for column 'num'" })]);
  await r.flow.plan(body);
  await r.flow.run();
  const f = r.flow.get();
  assert.equal(f?.problem?.fix, 'correct');
  assert.equal(f?.problem?.words, "Data truncated for column 'num'");
  assert.deepEqual(f?.body, body);
  assert.deepEqual(r.done, []);
});

test('row_changed and locked at the run have their fixes; a run is never repeated by itself', async () => {
  for (const [code, fix] of [['row_changed', 'reread'], ['locked', 'replan']] as const) {
    const r = rig([() => plan('p1'), () => new ApiError(409, { code, message: '' })]);
    await r.flow.plan(body);
    await r.flow.run();
    assert.equal(r.flow.get()?.problem?.fix, fix, code);
    await r.flow.run();
    assert.equal(r.sent.length, 2, `${code}: a failed plan is not run again`);
  }
});

test('an answer that comes after the window was closed, or after a later question, is dropped', async () => {
  let release: (v: unknown) => void = () => undefined;
  const r = rig([() => new Promise((resolve) => (release = resolve)), () => plan('p2')]);
  const first = r.flow.plan(body);
  r.flow.close();
  release(plan('p1'));
  await first;
  assert.equal(r.flow.get(), null, 'closed stays closed');
  await r.flow.plan(body);
  assert.equal(r.flow.get()?.plan?.plan, 'p2');
});

test('a run with nothing shown sends nothing', async () => {
  const r = rig([]);
  await r.flow.run();
  await r.flow.again();
  assert.equal(r.sent.length, 0);
});
