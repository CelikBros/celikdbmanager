import assert from 'node:assert/strict';
import { test } from 'node:test';

import { closeDocs, docKey, docsOf, holdJob, NO_DOCS, openDoc, showDoc } from './docs.ts';

const orders = { path: ['shop', 'sales'], kind: 'table', name: 'orders' };

test('an object, an Activity and the list of connections open once; consoles each time, numbered per connection', () => {
  let d = openDoc(NO_DOCS, { kind: 'object', connId: 'a', ref: orders });
  const first = d.active;
  d = openDoc(d, { kind: 'connections' });
  d = openDoc(d, { kind: 'object', connId: 'a', ref: { ...orders, path: ['shop', 'sales'] } });
  assert.equal(d.list.length, 2, 'the same table shows its open document');
  assert.equal(d.active, first);
  assert.equal(openDoc(d, { kind: 'object', connId: 'b', ref: orders }).list.length, 3, 'the same name on another connection is another document');
  assert.equal(openDoc(d, { kind: 'object', connId: 'a', ref: { ...orders, kind: 'view' } }).list.length, 3);
  d = openDoc(d, { kind: 'sql', connId: 'a', place: ['shop'] });
  d = openDoc(d, { kind: 'sql', connId: 'a', place: ['shop'] });
  d = openDoc(d, { kind: 'sql', connId: 'b', place: [] });
  const consoles = d.list.filter((x) => x.kind === 'sql').map((x) => (x.kind === 'sql' ? `${x.connId}${x.n}` : ''));
  assert.deepEqual(consoles.sort(), ['a1', 'a2', 'b1']);
  d = openDoc(d, { kind: 'activity', connId: 'a' });
  assert.equal(openDoc(d, { kind: 'activity', connId: 'a' }).list.length, d.list.length);
});

test('a new document opens after the one shown; closing shows the right neighbour, else the left', () => {
  let d = openDoc(NO_DOCS, { kind: 'connections' });
  d = openDoc(d, { kind: 'sql', connId: 'a', place: [] });
  d = showDoc(d, d.list[0]!.id);
  d = openDoc(d, { kind: 'activity', connId: 'a' });
  assert.deepEqual(d.list.map((x) => x.kind), ['connections', 'activity', 'sql']);
  d = closeDocs(d, [d.active!]);
  assert.equal(d.list.find((x) => x.id === d.active)?.kind, 'sql');
  d = closeDocs(d, [d.active!]);
  assert.equal(d.list.find((x) => x.id === d.active)?.kind, 'connections');
  d = closeDocs(d, [d.active!]);
  assert.equal(d.active, null);
  assert.equal(d.list.length, 0);
});

test('a console number freed by a close is used again; closing many at once', () => {
  let d = openDoc(NO_DOCS, { kind: 'sql', connId: 'a', place: [] });
  d = openDoc(d, { kind: 'sql', connId: 'a', place: [] });
  d = openDoc(d, { kind: 'object', connId: 'b', ref: orders });
  d = closeDocs(d, [d.list[0]!.id]);
  d = openDoc(d, { kind: 'sql', connId: 'a', place: [] });
  assert.ok(d.list.some((x) => x.kind === 'sql' && x.n === 1));
  assert.equal(docsOf(d, 'a').length, 2);
  d = closeDocs(d, docsOf(d, 'a').map((x) => x.id));
  assert.deepEqual(d.list.map((x) => x.kind), ['object']);
  assert.equal(d.active, d.list[0]!.id);
});

test('keys move along the strip and go round', () => {
  let d = openDoc(NO_DOCS, { kind: 'connections' });
  d = openDoc(d, { kind: 'sql', connId: 'a', place: [] });
  d = openDoc(d, { kind: 'activity', connId: 'a' });
  const [a, b, c] = d.list.map((x) => x.id);
  assert.equal(docKey(d, a!, 'ArrowRight'), b);
  assert.equal(docKey(d, a!, 'ArrowLeft'), c);
  assert.equal(docKey(d, c!, 'ArrowRight'), a);
  assert.equal(docKey(d, b!, 'Home'), a);
  assert.equal(docKey(d, b!, 'End'), c);
  assert.equal(docKey(d, b!, 'x'), null);
  assert.equal(showDoc(d, 'nope'), d);
});

test('each Export or Import opens a tab of its own; the list of jobs opens once; a job is shown in one tab at most', () => {
  let d = openDoc(NO_DOCS, { kind: 'transfer', what: 'export', connId: 'a', path: ['shop'], job: null });
  const first = d.active!;
  d = openDoc(d, { kind: 'transfer', what: 'export', connId: 'a', path: ['shop'], job: null });
  const second = d.active!;
  assert.notEqual(first, second, 'several may be open');
  d = openDoc(d, { kind: 'jobs' });
  const jobs = d.active;
  d = openDoc(d, { kind: 'jobs' });
  assert.equal(d.active, jobs);
  assert.equal(d.list.filter((x) => x.kind === 'jobs').length, 1);

  // The first tab holds its job; the job opened again from the list shows that tab.
  d = holdJob(d, first, 'j1');
  const held = d.list.find((x) => x.id === first);
  assert.ok(held?.kind === 'transfer' && held.job === 'j1');
  d = openDoc(d, { kind: 'transfer', what: 'export', connId: 'a', path: ['shop'], job: 'j1' });
  assert.equal(d.active, first);
  const count = d.list.length;
  // A second tab told of the same job shows the first and stays as it was.
  d = holdJob(d, second, 'j1');
  assert.equal(d.active, first);
  assert.equal(d.list.length, count);
  const other = d.list.find((x) => x.id === second);
  assert.ok(other?.kind === 'transfer' && other.job === null);
  // A job's tab opened from the list when none shows it.
  d = openDoc(d, { kind: 'transfer', what: 'import', connId: 'b', path: ['crm'], job: 'j2' });
  assert.equal(d.list.length, count + 1);
});

test('a tab of a job stands on the job alone: it does not close with its connection; a start form and the list of jobs do not belong to one either way', () => {
  let d = openDoc(NO_DOCS, { kind: 'transfer', what: 'import', connId: 'a', path: ['shop'], job: null });
  const form = d.active!;
  d = openDoc(d, { kind: 'transfer', what: 'export', connId: 'a', path: ['shop'], job: 'j1' });
  const ofJob = d.active!;
  d = openDoc(d, { kind: 'jobs' });
  d = openDoc(d, { kind: 'object', connId: 'a', ref: orders });
  const belongs = docsOf(d, 'a').map((x) => x.id);
  assert.ok(belongs.includes(form), 'the start form closes with its connection');
  assert.ok(!belongs.includes(ofJob), 'the job\'s tab does not');
  assert.ok(!d.list.filter((x) => x.kind === 'jobs').some((x) => belongs.includes(x.id)));
});