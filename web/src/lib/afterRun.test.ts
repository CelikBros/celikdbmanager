import assert from 'node:assert/strict';
import { test } from 'node:test';

import { afterRun, docsOfTable, sameTable } from './afterRun.ts';
import { findDoc, NO_DOCS, openDoc, type Docs } from './docs.ts';
import type { TableResult } from './tableWire.ts';
import type { Ref } from './wire.ts';

const t: Ref = { path: ['db', 'app'], kind: 'table', name: 't' };
const other: Ref = { path: ['db', 'app'], kind: 'table', name: 'other' };
const result = (table: Ref | null): TableResult => ({ container: ['db', 'app'], table, warnings: [], warnings_cut: false });

/** t's object document, t's designer, another table's document, a new table's designer, a console, and t on another connection. */
function workspace(): Docs {
  let d = openDoc(NO_DOCS, { kind: 'object', connId: 'c1', ref: t });
  d = openDoc(d, { kind: 'design', connId: 'c1', ref: t, fresh: false });
  d = openDoc(d, { kind: 'object', connId: 'c1', ref: other });
  d = openDoc(d, { kind: 'design', connId: 'c1', ref: { path: ['db', 'app'], kind: 'table', name: '' }, fresh: true });
  d = openDoc(d, { kind: 'sql', connId: 'c1', place: [] });
  d = openDoc(d, { kind: 'object', connId: 'c2', ref: t });
  return d;
}

test('one designer per table; a new table’s designer is never shared', () => {
  let d = openDoc(NO_DOCS, { kind: 'design', connId: 'c1', ref: t, fresh: false });
  d = openDoc(d, { kind: 'design', connId: 'c1', ref: t, fresh: false });
  assert.equal(d.list.length, 1);
  d = openDoc(d, { kind: 'object', connId: 'c1', ref: t });
  assert.equal(d.list.length, 2, 'the object document is another document');
  const fresh = { kind: 'design' as const, connId: 'c1', ref: { path: ['db'], kind: 'table', name: '' }, fresh: true };
  d = openDoc(openDoc(d, fresh), fresh);
  assert.equal(d.list.length, 4);
  assert.equal(findDoc(d, fresh), null);
  assert.deepEqual(d.list.at(-1), { id: 'd4', kind: 'design', connId: 'c1', ref: { path: ['db'], kind: 'table', name: '' }, fresh: true });
});

test('a change run from a designer reads the table’s other documents again', () => {
  const d = workspace();
  assert.deepEqual(docsOfTable(d, 'c1', t).map((x) => x.id), ['d1', 'd2']);
  const out = afterRun(d, 'c1', t, result(t), 'd2');
  assert.deepEqual(out.reread, ['d1'], 'the designer that ran reads again by itself');
  assert.deepEqual(out.closed, []);
  assert.deepEqual(out.tree, [t]);
  assert.equal(out.dropped, null);
  assert.deepEqual(out.docs.list, d.list);
});

test('a renamed table’s documents follow the new name', () => {
  const d = workspace();
  const u: Ref = { ...t, name: 'u' };
  const out = afterRun(d, 'c1', t, result(u), null);
  assert.deepEqual(out.reread, ['d1', 'd2']);
  assert.deepEqual(out.tree, [t, u]);
  const byId = Object.fromEntries(out.docs.list.map((x) => [x.id, x]));
  assert.deepEqual((byId.d1 as { ref: Ref }).ref, u);
  assert.deepEqual((byId.d2 as { ref: Ref }).ref, u);
  assert.deepEqual((byId.d3 as { ref: Ref }).ref, other, 'another table stays');
  assert.deepEqual((byId.d6 as { ref: Ref }).ref, t, 'the same name on another connection stays');
});

test('a dropped table’s documents close, and the line names it', () => {
  const d = { ...workspace(), active: 'd2' };
  const out = afterRun(d, 'c1', t, result(null), null);
  assert.deepEqual(out.closed, ['d1', 'd2']);
  assert.equal(out.dropped, 't');
  assert.deepEqual(out.docs.list.map((x) => x.id), ['d3', 'd4', 'd5', 'd6']);
  assert.equal(out.docs.active, 'd3');
});

test('a new table’s designer becomes the designer of the table it made', () => {
  const d = workspace();
  const made: Ref = { path: ['db', 'app'], kind: 'table', name: 'fresh' };
  const out = afterRun(d, 'c1', made, result(made), 'd4');
  const doc = out.docs.list.find((x) => x.id === 'd4');
  assert.deepEqual(doc, { id: 'd4', kind: 'design', connId: 'c1', ref: made, fresh: false });
  assert.deepEqual(out.reread, []);
});

test('a document opened by name alone (no kind) is the same table', () => {
  assert.ok(sameTable({ path: ['db'], kind: '', name: 't' }, { path: ['db'], kind: 'table', name: 't' }));
  assert.ok(!sameTable({ path: ['db'], kind: 'view', name: 't' }, { path: ['db'], kind: 'table', name: 't' }));
  assert.ok(!sameTable({ path: ['db', 'x'], kind: 'table', name: 't' }, { path: ['db'], kind: 'table', name: 't' }));
});
