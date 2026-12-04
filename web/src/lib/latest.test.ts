import assert from 'node:assert/strict';
import { test } from 'node:test';

import { keyOf, Latest, shownFor, type Outcome } from './latest.ts';

// Answers that arrive out of order: the screens keep only the answer to the
// latest question, and show it only under the label of the question it
// answers (screens/Grid.tsx for the page and the count,
// screens/ConnectionForm.tsx for the test).

function deferred<T>() {
  let resolve!: (v: T) => void;
  let reject!: (e: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

test('the grid: the unfiltered first page arriving after the filtered one is dropped', async () => {
  const reads = new Latest();
  const shown: Array<Outcome<string>> = [];
  const keep = (o: Outcome<string> | null) => {
    if (o) shown.push(o);
  };
  const first = deferred<string>();
  const second = deferred<string>();
  const unfiltered = keyOf({ offset: 0, sort: null, filter: null });
  const filtered = keyOf({ offset: 0, sort: null, filter: { column: 'id', op: 'eq', value: '1' } });
  const a = reads.ask(unfiltered, () => first.promise).then(keep);
  const b = reads.ask(filtered, () => second.promise).then(keep);
  second.resolve('row 1');
  await b;
  first.resolve('rows 1–100');
  await a;
  assert.deepEqual(shown, [{ key: filtered, ok: true, value: 'row 1' }]);
  assert.equal(shownFor(shown.at(-1)!, filtered)?.ok, true);
  assert.equal(shownFor(shown.at(-1)!, unfiltered), null);
});

test('the grid: a failed read never leaves the earlier rows under the new label', async () => {
  const reads = new Latest();
  const page1 = keyOf({ offset: 0, filter: null });
  const page2 = keyOf({ offset: 0, filter: { column: 'id', op: 'eq', value: 'abc' } });
  const kept1 = await reads.ask(page1, async () => 'rows 1–100');
  assert.ok(kept1);
  // The filter is applied: until its answer, the kept rows are not the
  // answer to what the label names, so they are not shown.
  assert.equal(shownFor(kept1, page2), null);
  const kept2 = await reads.ask(page2, async () => {
    throw new Error('invalid input syntax for type integer');
  });
  assert.ok(kept2 && !kept2.ok);
  assert.equal(shownFor(kept2, page2)?.ok, false, 'the failure is shown, and no rows');
});

test('the count: an earlier count arriving after the filter changed is dropped', async () => {
  const counts = new Latest();
  const estimate = deferred<number>();
  const all = keyOf(null);
  const p = counts.ask(all, () => estimate.promise);
  counts.drop(); // the filter changed
  estimate.resolve(250);
  assert.equal(await p, null);
  const filtered = keyOf({ column: 'note', op: 'is_null', value: '' });
  const got = await counts.ask(filtered, async () => 50);
  assert.deepEqual(got, { key: filtered, ok: true, value: 50 });
});

test('the connection test: an earlier test’s success arriving after the fields changed is dropped', async () => {
  const tests = new Latest();
  const slow = deferred<string>();
  const p = tests.ask('0', () => slow.promise);
  tests.drop(); // a field changed
  slow.resolve('PostgreSQL 17, signed in as u');
  assert.equal(await p, null);
  // Two tests at once: only the later one's answer is kept, whatever the order.
  const first = deferred<string>();
  const second = deferred<string>();
  const a = tests.ask('1', () => first.promise);
  const b = tests.ask('1', () => second.promise);
  first.reject(new Error('refused'));
  second.resolve('ok');
  assert.equal(await a, null);
  assert.deepEqual(await b, { key: '1', ok: true, value: 'ok' });
});

test('an aborted request is dropped, not shown as a failure', async () => {
  const l = new Latest();
  const got = await l.ask('k', async () => {
    throw new DOMException('aborted', 'AbortError');
  });
  assert.equal(got, null);
});
