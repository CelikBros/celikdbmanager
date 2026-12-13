import assert from 'node:assert/strict';
import { test } from 'node:test';

import { JobStore } from './jobStore.ts';
import type { Job, JobState } from './transfer.ts';

function job(id: string, state: JobState, over: Partial<Job> = {}): Job {
  return {
    id,
    kind: 'import',
    connection: 'c1',
    path: ['db'],
    state,
    created: '2026-12-13T10:00:00Z',
    started: '',
    ended: '',
    expires: '',
    progress: { bytes: 0, total: 0 },
    tables: [],
    content: '',
    compress: false,
    options: {},
    file: null,
    log: [],
    log_cut: 0,
    error: null,
    inspection: null,
    plan: null,
    confirmation: '',
    ...over,
  };
}

test('an import seen running that ends re-reads its database\'s part of the tree, once, from whichever reading', () => {
  const tree: string[] = [];
  const s = new JobStore((j) => tree.push(`${j.connection}:${j.id}`));
  s.seen(job('a', 'ready'));
  s.seen(job('a', 'running'));
  assert.deepEqual(tree, []);
  s.seen(job('a', 'done'));
  assert.deepEqual(tree, ['c1:a']);
  s.seen(job('a', 'done'));
  assert.deepEqual(tree, ['c1:a'], 'a second reading of the end changes nothing');
  // The list's reading counts as any other.
  s.seen(job('b', 'running', { connection: 'c2' }));
  s.seenAll([job('b', 'failed', { connection: 'c2' })]);
  assert.deepEqual(tree, ['c1:a', 'c2:b']);
});

test('the list of every job removes from the store what it no longer names', () => {
  const s = new JobStore(() => {});
  s.seen(job('a', 'done'));
  s.seen(job('b', 'done', { created: '2026-12-13T11:00:00Z' }));
  assert.deepEqual(s.list().map((j) => j.id), ['b', 'a'], 'the newest first');
  s.seenAll([job('b', 'done', { created: '2026-12-13T11:00:00Z' })]);
  assert.equal(s.get('a'), null);
  assert.ok(s.gone('a'));
  assert.ok(!s.gone('b'));
  s.seen(job('a', 'done'));
  assert.ok(!s.gone('a'), 'a job read again is there again');
  s.forget('a');
  assert.ok(s.gone('a'));
});

test('the jobs that work are read again once their last reading is old enough', () => {
  let now = 1000;
  const s = new JobStore(() => {}, () => now);
  s.seen(job('w', 'running'));
  s.seen(job('i', 'inspecting'));
  s.seen(job('r', 'ready'));
  s.seen(job('d', 'done'));
  assert.deepEqual(s.due(1500), []);
  now = 2600;
  assert.deepEqual(s.due(1500).sort(), ['i', 'w'], 'only the jobs that work; a job waiting for the person is not read by itself');
  s.seen(job('w', 'running'));
  assert.deepEqual(s.due(1500), ['i']);
});

test('each reading keeps the mark it was asked with: a mark tells the readings asked after it from those asked before', () => {
  const s = new JobStore(() => {});
  const early = s.ask();
  const stop = s.ask();
  const late = s.ask();
  assert.ok(early < stop && stop < late, 'marks grow in the order they are taken');
  s.seen(job('a', 'awaiting_file'), early);
  assert.equal(s.get('a')!.asked, early);
  assert.ok(!(s.get('a')!.asked > stop), 'asked before the stop: answered after it or not, it was asked before');
  s.seen(job('a', 'awaiting_file'), late);
  assert.ok(s.get('a')!.asked > stop, 'asked after the stop');
  s.seen(job('a', 'ready'));
  assert.equal(s.get('a')!.asked, 0, 'a reading whose asking is not said counts as asked before any mark');
  s.seenAll([job('a', 'ready'), job('b', 'ready')], late);
  assert.equal(s.get('a')!.asked, late);
  assert.equal(s.get('b')!.asked, late, 'the list gives every job it names its own mark');
});

test('every change is told and stamped', () => {
  const s = new JobStore(() => {});
  let told = 0;
  const off = s.subscribe(() => told++);
  const before = s.stamp();
  s.seen(job('a', 'ready'));
  s.forget('a');
  s.seenAll([]);
  assert.equal(told, 3);
  assert.equal(s.stamp(), before + 3);
  off();
  s.seen(job('a', 'ready'));
  assert.equal(told, 3);
});
