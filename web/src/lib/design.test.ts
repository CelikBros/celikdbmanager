import assert from 'node:assert/strict';
import { test } from 'node:test';

import {
  addColumn,
  addConstraint,
  addIndex,
  buildRequest,
  clickActs,
  columnOptions,
  columnState,
  defaultChoice,
  defaultProblem,
  designKey,
  destroyedBy,
  editColumn,
  editConstraint,
  editIndex,
  editLines,
  freshDesign,
  offersOf,
  paramOfText,
  paramsOf,
  readDesign,
  renameBody,
  renameIndex,
  revertRow,
  rowButtonAct,
  setColumnType,
  setComment,
  setName,
  setOption,
  setPlace,
  stagedCount,
  toggleDrop,
  treeActs,
  typeProblems,
  valuesOfText,
  wholeTableBody,
  withDefault,
  withType,
  type Design,
  type Offers,
} from './design.ts';
import type { ColumnDef, TableDef, TableForm, TypeInfo } from './tableWire.ts';
import type { Feature, Field } from './wire.ts';

const info = (name: string, over: Partial<TypeInfo> = {}): TypeInfo => ({ schema: '', name, class: 'text', own: false, length: null, precision: null, scale: null, values: false, array: false, ...over });

const toggle = (key: string, dflt = 'false'): Field => ({ key, kind: 'toggle', label: `drv.${key}`, help: '', required: false, default: dflt, choices: [], shown_when: null });
const choice = (key: string, values: string[], dflt = ''): Field => ({ key, kind: 'choice', label: `drv.${key}`, help: '', required: false, default: dflt, choices: values.map((v) => ({ value: v, label: '' })), shown_when: null });

const form: TableForm = {
  types: [
    info('integer', { class: 'integer', array: true }),
    info('varchar', { length: { min: 1, max: 100, required: true } }),
    info('numeric', { class: 'decimal', precision: { min: 1, max: 65, required: false }, scale: { min: 0, max: 30, required: false } }),
    info('enum', { class: 'enum', values: true }),
    info('mood', { schema: 'app', class: 'enum', own: true }),
  ],
  types_cut: false,
  table: [toggle('fast')],
  column: [choice('numbered', ['', 'always']), toggle('unsigned')],
  index: [choice('method', ['btree', 'hash'], 'btree')],
  column_for: { numbered: ['integer'], unsigned: ['integer', 'decimal'] },
  actions: ['cascade'],
};

const col = (name: string, over: Partial<ColumnDef> = {}): ColumnDef => ({
  name,
  type: { schema: '', name: 'integer', length: null, precision: null, scale: null, values: [], array: false },
  nullable: false,
  default: null,
  comment: '',
  options: { numbered: '', unsigned: 'false' },
  generated: null,
  extra: '',
  ...over,
});

const table: TableDef = {
  name: 't',
  columns: [col('id'), col('name', { type: { schema: '', name: 'varchar', length: 20, precision: null, scale: null, values: [], array: false }, nullable: true, options: {} }), col('note', { nullable: true, options: {} , type: { schema: '', name: 'varchar', length: 50, precision: null, scale: null, values: [], array: false } })],
  constraints: [{ kind: 'primary', name: 't_pkey', columns: ['id'], target: null, target_columns: [], on_update: '', on_delete: '', expression: '', definition: 'PRIMARY KEY (id)' }],
  indexes: [{ name: 't_name', unique: false, parts: [{ column: 'name', descending: false, length: null, expression: '' }], condition: '', options: { method: 'btree' }, definition: 'CREATE INDEX t_name ON t (name)' }],
  comment: 'the table',
  options: { fast: 'false' },
};

const ref = { path: ['db', 'app'], kind: 'table', name: 't' };
const all: Offers = { place: true, condition: true, prefix: true, renameIndex: true, checks: true };
const none: Offers = { place: false, condition: false, prefix: false, renameIndex: false, checks: false };

const read = () => readDesign(ref, table);
const ok = (d: Design, offers: Offers = all) => {
  const b = buildRequest(d, form, offers, '');
  assert.ok(b.ok, `the request is refused: ${JSON.stringify(b)}`);
  return b;
};
const colId = (d: Design, name: string) => d.columns.find((c) => c.now.name === name)!.id;

test('features: what the driver offers decides what exists, and nothing does without structure.change', () => {
  const f = (ids: string[]): Feature[] => ids.map((id) => ({ id, support: 'supported', note: '' }));
  assert.deepEqual(offersOf(f(['structure.change', 'structure.index_condition'])), { place: false, condition: true, prefix: false, renameIndex: false, checks: false });
  assert.deepEqual(offersOf(f(['structure.column_place', 'structure.index_prefix', 'structure.index_rename', 'structure.checks'])), { place: true, condition: false, prefix: true, renameIndex: true, checks: true });
  assert.deepEqual(treeActs(f(['structure.change']), { t: 'group', kind: 'table' }), ['new']);
  assert.deepEqual(treeActs(f(['structure.change']), { t: 'object', kind: 'table' }), ['design', 'rename', 'truncate', 'drop']);
  assert.deepEqual(treeActs(f(['structure.change']), { t: 'object', kind: 'view' }), [], 'a view is not changed here');
  assert.deepEqual(treeActs(f(['structure.change']), { t: 'group', kind: 'view' }), []);
  // A connection whose driver does not offer changes shows none of the controls.
  for (const set of [f([]), f(['tree.browse', 'structure.read']), [{ id: 'structure.change', support: 'not_supported', note: '' } as Feature], null]) {
    assert.deepEqual(treeActs(set, { t: 'group', kind: 'table' }), []);
    assert.deepEqual(treeActs(set, { t: 'object', kind: 'table' }), []);
  }
});

test('the button always on a row is a new table, and only where the row’s actions hold one', () => {
  const f = (ids: string[]): Feature[] => ids.map((id) => ({ id, support: 'supported', note: '' }));
  const change = f(['structure.change']);
  assert.equal(rowButtonAct(treeActs(change, { t: 'group', kind: 'table' })), 'new', 'the tables’ group of a connection that changes tables');
  assert.equal(rowButtonAct(treeActs(change, { t: 'object', kind: 'table' })), null, 'a table keeps its actions in the menu');
  assert.equal(rowButtonAct(treeActs(change, { t: 'group', kind: 'view' })), null);
  assert.equal(rowButtonAct(treeActs(change, { t: 'group', kind: 'sequence' })), null);
  for (const set of [f([]), f(['tree.browse', 'structure.read']), [{ id: 'structure.change', support: 'not_supported', note: '' } as Feature], null]) {
    assert.equal(rowButtonAct(treeActs(set, { t: 'group', kind: 'table' })), null, 'no button, not even a greyed one, where tables are not changed');
  }
  assert.equal(rowButtonAct(['export', 'import']), null, 'a database’s export and import stay in its menu');
  assert.equal(rowButtonAct([]), null);
});

test('the second click of a double click on that button does nothing; a click and the keyboard act', () => {
  assert.equal(clickActs(0), true, 'Enter or Space on the button');
  assert.equal(clickActs(1), true);
  assert.equal(clickActs(2), false, 'a double click opens one designer');
  assert.equal(clickActs(3), false);
});

test('a type asks for a parameter only where it takes one, within the form’s bounds', () => {
  assert.deepEqual(Object.keys(paramsOf(form.types[0]!)), []);
  assert.deepEqual(Object.keys(paramsOf(form.types[1]!)), ['length']);
  assert.deepEqual(Object.keys(paramsOf(form.types[2]!)), ['precision', 'scale']);
  assert.deepEqual(Object.keys(paramsOf(null)), []);
  const t = (name: string, over: object = {}) => ({ schema: '', name, length: null, precision: null, scale: null, values: [], array: false, ...over });
  assert.deepEqual(typeProblems(form, t('varchar'), null), { length: 'param_required' });
  assert.deepEqual(typeProblems(form, t('varchar', { length: 101 }), null), { length: 'param_bounds' });
  assert.deepEqual(typeProblems(form, t('varchar', { length: 0 }), null), { length: 'param_bounds' });
  assert.deepEqual(typeProblems(form, t('varchar', { length: Number.NaN }), null), { length: 'param_bounds' });
  assert.deepEqual(typeProblems(form, t('varchar', { length: 100 }), null), {});
  assert.deepEqual(typeProblems(form, t('integer', { length: 3 }), null), { length: 'param_not_taken' });
  assert.deepEqual(typeProblems(form, t('numeric'), null), {}, 'an optional parameter may be left out');
  assert.deepEqual(typeProblems(form, t('enum'), null), { values: 'values_required' });
  assert.deepEqual(typeProblems(form, t('enum', { values: ['a', 'a'] }), null), { values: 'values_twice' });
  assert.deepEqual(typeProblems(form, t('varchar', { length: 3, array: true }), null), { array: 'array_not_taken' });
  assert.deepEqual(typeProblems(form, t('money'), null), { type: 'type_choose' });
  assert.deepEqual(typeProblems(form, t(''), null), { type: 'type_choose' }, 'no type chosen yet');
  // A type kept exactly as read needs nothing of the form, even one it does not offer.
  assert.deepEqual(typeProblems(form, t('money'), t('money')), {});
  assert.equal(paramOfText(''), null);
  assert.equal(paramOfText(' 12 '), 12);
  assert.ok(Number.isNaN(paramOfText('1.5')));
  assert.deepEqual(valuesOfText('a\n\nb c\r\nd'), ['a', 'b c', 'd']);
});

test('another type keeps only the parameters, values and choices it takes', () => {
  const c = col('x', { type: { schema: '', name: 'varchar', length: 50, precision: null, scale: null, values: [], array: false }, options: {} });
  const asInt = withType(form, c, form.types[0]!, null);
  assert.equal(asInt.type.length, null);
  assert.deepEqual(asInt.options, { numbered: '', unsigned: 'false' }, 'the choices of an integer at their start');
  const asNum = withType(form, { ...asInt, options: { numbered: 'always', unsigned: 'true' } }, form.types[2]!, null);
  assert.deepEqual(asNum.options, { unsigned: 'true' }, 'a choice that does not apply goes; one that does keeps its value');
  const own = withType(form, c, form.types[4]!, null);
  assert.deepEqual([own.type.schema, own.type.name], ['app', 'mood'], 'a type the database holds is named by its schema');
  // Back to the type it was read with: exactly as read.
  const back = withType(form, asInt, form.types[1]!, c);
  assert.equal(back.type.length, 50);
  assert.deepEqual(columnOptions(form, null, { numbered: 'always' }), { numbered: 'always', unsigned: 'false' }, 'an unknown class keeps every field');
});

test('a default is none, NULL, a value or an expression, never one turned into another', () => {
  assert.equal(defaultChoice(null), 'none');
  assert.deepEqual(withDefault('none', 'x'), null);
  assert.deepEqual(withDefault('null', 'x'), { kind: 'null', text: '' });
  assert.deepEqual(withDefault('value', ''), { kind: 'value', text: '' }, 'the empty text is a value');
  assert.deepEqual(withDefault('expression', 'now()'), { kind: 'expression', text: 'now()' });
  assert.equal(defaultProblem(col('x', { default: { kind: 'expression', text: '  ' } })), 'expression_empty');
  assert.equal(defaultProblem(col('x', { nullable: false, default: { kind: 'null', text: '' } })), 'null_not_nullable');
  assert.equal(defaultProblem(col('x', { nullable: true, default: { kind: 'null', text: '' } })), null);
  assert.equal(defaultProblem(col('x', { default: { kind: 'value', text: '' } })), null);
});

test('nothing staged asks for nothing; each edit is counted and can be taken back', () => {
  let d = read();
  assert.equal(stagedCount(d), 0);
  const b = buildRequest(d, form, all, '');
  assert.ok(!b.ok && b.problems.some((p) => p.problem === 'nothing'));
  d = editColumn(d, colId(d, 'note'), (c) => ({ ...c, comment: 'x' }));
  assert.equal(columnState(d.columns[2]!), 'changed');
  d = toggleDrop(d, 'columns', colId(d, 'name'));
  d = addColumn(d);
  d = setComment(d, 'new comment');
  assert.equal(stagedCount(d), 4);
  // Back to what was read: no longer an edit.
  d = editColumn(d, colId(d, 'note'), (c) => ({ ...c, comment: '' }));
  assert.equal(columnState(d.columns[2]!), 'read');
  d = toggleDrop(d, 'columns', 'c:name');
  assert.equal(columnState(d.columns[1]!), 'read', 'a drop is taken back');
  const added = d.columns[3]!.id;
  d = toggleDrop(d, 'columns', added);
  assert.equal(d.columns.length, 3, 'an added row dropped goes');
  d = revertRow(setComment(d, 'the table'), 'columns', 'c:id');
  assert.equal(stagedCount(d), 0);
});

test('every operation on a part that exists carries it exactly as read', () => {
  let d = read();
  d = editColumn(d, 'c:note', (c) => ({ ...c, nullable: false, comment: 'n' }));
  d = toggleDrop(d, 'constraints', 'k:0');
  d = toggleDrop(d, 'indexes', 'i:0');
  d = setComment(d, 'other');
  d = setOption(d, 'fast', 'true');
  const b = ok(d);
  assert.deepEqual(b.body.table, ref);
  assert.deepEqual(b.body.ops, [
    { kind: 'change_column', was_column: table.columns[2], column: { name: 'note', type: table.columns[2]!.type, nullable: false, default: null, comment: 'n', options: {} } },
    { kind: 'drop_constraint', was_constraint: table.constraints[0] },
    { kind: 'drop_index', was_index: table.indexes[0] },
    { kind: 'table_comment', comment: 'other', was_comment: 'the table' },
    { kind: 'table_options', options: { fast: 'true' }, was_options: { fast: 'false' } },
  ]);
  assert.ok(!('generated' in b.body.ops[0]!.column!) && !('extra' in b.body.ops[0]!.column!), 'a request gives nothing the engine computes');
  assert.deepEqual(b.sources.map((s) => s.part), ['columns', 'constraints', 'indexes', 'table', 'table']);
});

test('the operations go in the order the edits were made; a rename of the table goes last', () => {
  let d = read();
  d = setName(d, 'u');
  d = setComment(d, 'later');
  d = toggleDrop(d, 'indexes', 'i:0');
  d = toggleDrop(d, 'columns', 'c:note');
  const b = ok(d);
  assert.deepEqual(b.body.ops.map((o) => o.kind), ['table_comment', 'drop_index', 'drop_column', 'rename_table']);
  assert.equal(b.body.ops[3]!.name, 'u');
  assert.deepEqual(b.body.table.name, 't', 'the request names the table as it is');
  // An edit taken back and made again is placed where it was made again.
  let e = setComment(read(), 'x');
  e = toggleDrop(e, 'columns', 'c:note');
  e = setComment(e, 'the table');
  e = setComment(e, 'y');
  assert.deepEqual(ok(e).body.ops.map((o) => o.kind), ['drop_column', 'table_comment']);
});

test('a column renamed alone is renamed; any other edit changes it; a place where the session offers it', () => {
  let d = editColumn(read(), 'c:note', (c) => ({ ...c, name: 'remark' }));
  assert.deepEqual(ok(d).body.ops, [{ kind: 'rename_column', was_column: table.columns[2], name: 'remark' }]);
  d = setPlace(d, 'c:note', { first: true });
  assert.deepEqual(ok(d).body.ops[0]!.place, { first: true, after: '' });
  assert.equal(ok(d).body.ops[0]!.kind, 'change_column');
  d = setPlace(d, 'c:note', { after: 'c:id' });
  assert.deepEqual(ok(d).body.ops[0]!.place, { first: false, after: 'id' });
});

test('a column a key, an index or a place names is named as it is at that point of the request', () => {
  // A new index on a column renamed after the index was staged: the old name.
  let d = addIndex(read(), form);
  const ix = d.indexes[1]!.id;
  d = editIndex(d, ix, (i) => ({ ...i, parts: [{ column: 'c:note', descending: true, length: 4 }] }));
  d = editColumn(d, 'c:note', (c) => ({ ...c, name: 'remark' }));
  let ops = ok(d).body.ops;
  assert.deepEqual(ops.map((o) => o.kind), ['make_index', 'rename_column']);
  assert.deepEqual(ops[0]!.index!.parts, [{ column: 'note', descending: true, length: 4 }]);
  // Renamed before the key was staged: the new name.
  d = editColumn(read(), 'c:name', (c) => ({ ...c, name: 'title' }));
  d = addConstraint(d, 'unique');
  d = editConstraint(d, d.constraints[1]!.id, (k) => ({ ...k, columns: ['c:name', 'c:id'] }));
  ops = ok(d).body.ops;
  assert.deepEqual(ops.map((o) => o.kind), ['rename_column', 'add_constraint']);
  assert.deepEqual(ops[1]!.constraint, { kind: 'unique', name: '', columns: ['title', 'id'], target: null, target_columns: [], on_update: '', on_delete: '', expression: '' });
  // An added column a later key names, whose name is changed after the key: the add carries the last name, and so does the key.
  d = addColumn(read());
  const n = d.columns[3]!.id;
  d = setColumnType(editColumn(d, n, (c) => ({ ...c, name: 'a' })), form, n, form.types[0]!);
  d = addConstraint(d, 'foreign');
  const fk = d.constraints[1]!.id;
  d = editConstraint(d, fk, (k) => ({ ...k, columns: [n], target: { path: ['db', 'app'], kind: 'table', name: 'other' }, target_columns: ['id'], on_delete: 'cascade' }));
  d = editColumn(d, n, (c) => ({ ...c, name: 'b' }));
  ops = ok(d).body.ops;
  assert.deepEqual(ops.map((o) => o.kind), ['add_column', 'add_constraint']);
  assert.equal(ops[0]!.column!.name, 'b');
  assert.deepEqual(ops[1]!.constraint!.columns, ['b']);
  assert.deepEqual(ops[1]!.constraint!.target, { path: ['db', 'app'], kind: 'table', name: 'other' });
  assert.equal(ops[1]!.constraint!.on_delete, 'cascade');
  assert.deepEqual(ops[0]!.column!.options, { numbered: '', unsigned: 'false' }, 'the new column’s choices for its class');
});

test('a constraint holds only what its kind takes; an index only what the session offers', () => {
  let d = addConstraint(read(), 'check');
  d = editConstraint(d, d.constraints[1]!.id, (k) => ({ ...k, expression: 'id > 0', columns: ['c:id'], on_update: 'cascade' }));
  assert.deepEqual(ok(d).body.ops[0]!.constraint, { kind: 'check', name: '', columns: [], target: null, target_columns: [], on_update: '', on_delete: '', expression: 'id > 0' });
  d = addIndex(read(), form);
  d = editIndex(d, d.indexes[1]!.id, (i) => ({ ...i, name: 'ix', unique: true, parts: [{ column: 'c:name', descending: false, length: 3 }], condition: 'id > 0' }));
  assert.deepEqual(ok(d, none).body.ops[0]!.index, { name: 'ix', unique: true, parts: [{ column: 'name', descending: false, length: null }], condition: '', options: { method: 'btree' } });
  assert.deepEqual(ok(d, all).body.ops[0]!.index, { name: 'ix', unique: true, parts: [{ column: 'name', descending: false, length: 3 }], condition: 'id > 0', options: { method: 'btree' } });
  // A constraint that exists is only dropped; an index that exists only dropped or renamed.
  const e = editConstraint(read(), 'k:0', (k) => ({ ...k, name: 'other' }));
  assert.equal(e.constraints[0]!.now.name, 't_pkey');
  const f = editIndex(read(), 'i:0', (i) => ({ ...i, unique: true }));
  assert.equal(f.indexes[0]!.now.unique, false);
  const g = renameIndex(read(), 'i:0', 't_title');
  assert.deepEqual(ok(g).body.ops, [{ kind: 'rename_index', was_index: table.indexes[0], name: 't_title' }]);
});

test('what must be fixed is said at its row and field before anything is asked', () => {
  let d = addColumn(read());
  const n = d.columns[3]!.id;
  let b = buildRequest(d, form, all, '');
  assert.ok(!b.ok);
  assert.deepEqual(b.problems.map((p) => [p.id, p.field, p.problem]), [[n, 'name', 'name_empty'], [n, 'type', 'type_choose']]);
  d = setColumnType(editColumn(d, n, (c) => ({ ...c, name: 'v', default: { kind: 'expression', text: '' } })), form, n, form.types[1]!);
  b = buildRequest(d, form, all, '');
  assert.ok(!b.ok);
  assert.deepEqual(b.problems.map((p) => [p.field, p.problem]), [['length', 'param_required'], ['default', 'expression_empty']]);
  d = addConstraint(addConstraint(addIndex(read(), form), 'foreign'), 'check');
  b = buildRequest(d, form, all, '');
  assert.ok(!b.ok);
  assert.deepEqual(b.problems.map((p) => [p.part, p.field, p.problem]), [['constraints', 'columns', 'columns_none'], ['constraints', 'target', 'target_none'], ['constraints', 'expression', 'expression_empty'], ['indexes', 'parts', 'parts_none']]);
  b = buildRequest(setName(read(), ''), form, all, '');
  assert.ok(!b.ok && b.problems[0]!.problem === 'name_empty' && b.problems[0]!.part === 'table');
});

test('a new table is one operation with every part, named as it is', () => {
  let d = freshDesign(['db', 'app'], form);
  assert.deepEqual(d.options, { fast: 'false' }, 'the table’s own choices at their start');
  let b = buildRequest(d, form, all, '');
  assert.ok(!b.ok);
  assert.deepEqual(b.problems.map((p) => p.problem), ['name_empty', 'no_columns']);
  d = setName(d, 'fresh');
  d = addColumn(d);
  const a = d.columns[0]!.id;
  d = setColumnType(editColumn(d, a, (c) => ({ ...c, name: 'id', nullable: false })), form, a, form.types[0]!);
  d = editColumn(d, a, (c) => ({ ...c, options: { ...c.options, numbered: 'always' } }));
  d = addColumn(d);
  const v = d.columns[1]!.id;
  d = setColumnType(editColumn(d, v, (c) => ({ ...c, name: 'tag', default: { kind: 'value', text: "it's" } })), form, v, form.types[3]!);
  d = editColumn(d, v, (c) => ({ ...c, type: { ...c.type, values: ['a', 'b'] } }));
  d = addConstraint(d, 'primary');
  d = editConstraint(d, d.constraints[0]!.id, (k) => ({ ...k, columns: [a] }));
  d = addIndex(d, form);
  d = editIndex(d, d.indexes[0]!.id, (i) => ({ ...i, parts: [{ column: v, descending: false, length: null }] }));
  d = editColumn(d, a, (c) => ({ ...c, name: 'key' }));
  d = setComment(d, 'made here');
  assert.equal(stagedCount(d), 4);
  b = ok(d);
  assert.deepEqual(b.body.table, { path: ['db', 'app'], kind: 'table', name: 'fresh' });
  assert.equal(b.body.ops.length, 1);
  const op = b.body.ops[0]!;
  assert.equal(op.kind, 'make_table');
  assert.deepEqual(op.table!.columns.map((c) => c.name), ['key', 'tag']);
  assert.deepEqual(op.table!.columns[0]!.options, { numbered: 'always', unsigned: 'false' });
  assert.deepEqual(op.table!.columns[1]!.options, {}, 'no choice that does not apply to the class');
  assert.deepEqual(op.table!.columns[1]!.default, { kind: 'value', text: "it's" });
  assert.deepEqual(op.table!.constraints[0]!.columns, ['key']);
  assert.deepEqual(op.table!.indexes[0]!.parts, [{ column: 'tag', descending: false, length: null }]);
  assert.equal(op.table!.comment, 'made here');
  assert.deepEqual(op.table!.options, { fast: 'false' });
  assert.deepEqual(b.sources, [{ part: 'table', id: null }]);
});

test('a drop, an emptying and a rename from the tree carry what they need; the confirmation names what goes', () => {
  const drop = wholeTableBody(ref, 'drop_table', table, 'tok');
  assert.deepEqual(drop, { table: ref, ops: [{ kind: 'drop_table', was_table: table }], acknowledged: 'tok' });
  assert.deepEqual(destroyedBy(drop, ['destructive']), [{ what: 'table', name: 't' }]);
  assert.deepEqual(destroyedBy(wholeTableBody(ref, 'truncate_table', table, ''), ['destructive']), [{ what: 'rows', name: 't' }]);
  assert.deepEqual(renameBody(ref, 'u', ''), { table: ref, ops: [{ kind: 'rename_table', name: 'u' }], acknowledged: '' });
  let d = toggleDrop(read(), 'columns', 'c:note');
  d = toggleDrop(d, 'indexes', 'i:0');
  d = editColumn(d, 'c:name', (c) => ({ ...c, type: { ...c.type, length: 5 } }));
  const b = ok(d);
  assert.deepEqual(destroyedBy(b.body, ['destructive', 'destructive', 'destructive']), [{ what: 'column', name: 'note' }, { what: 'index', name: 't_name' }, { what: 'values', name: '' }]);
  assert.deepEqual(destroyedBy(b.body, ['destructive', 'destructive', 'structure']), [{ what: 'column', name: 'note' }, { what: 'index', name: 't_name' }]);
  // A statement the program cannot class counts as one that destroys.
  assert.deepEqual(destroyedBy(b.body, ['destructive', 'destructive', 'unknown']), [{ what: 'column', name: 'note' }, { what: 'index', name: 't_name' }, { what: 'values', name: '' }]);
});

test('the staged edits are said back in the order they were made', () => {
  let d = toggleDrop(read(), 'indexes', 'i:0');
  d = editColumn(d, 'c:name', (c) => ({ ...c, name: 'title' }));
  d = setName(d, 'u');
  d = addConstraint(d, 'check');
  assert.deepEqual(editLines(d), [
    { part: 'indexes', name: 't_name', state: 'dropped' },
    { part: 'columns', name: 'title', state: 'changed' },
    { part: 'name', name: 'u', state: 'changed' },
    { part: 'constraints', name: '', state: 'added' },
  ]);
});

test('the grids’ keys: edit, flip, add, drop, take back; Alt and Cmd are the browser’s', () => {
  const m = { shift: false, ctrl: false, alt: false, meta: false };
  assert.deepEqual(designKey('F2', m, false), { kind: 'edit' });
  assert.deepEqual(designKey('Enter', m, false), { kind: 'edit' });
  assert.deepEqual(designKey('Enter', m, true), { kind: 'toggle' });
  assert.deepEqual(designKey(' ', m, true), { kind: 'toggle' });
  assert.equal(designKey(' ', m, false), null);
  assert.deepEqual(designKey('Insert', m, false), { kind: 'add' });
  assert.deepEqual(designKey('Delete', m, false), { kind: 'drop' });
  assert.deepEqual(designKey('z', { ...m, ctrl: true }, false), { kind: 'revert' });
  assert.equal(designKey('Delete', { ...m, alt: true }, false), null);
  assert.equal(designKey('Delete', { ...m, meta: true }, false), null);
  assert.equal(designKey('Delete', { ...m, shift: true }, false), null);
  assert.equal(designKey('a', m, false), null);
});
