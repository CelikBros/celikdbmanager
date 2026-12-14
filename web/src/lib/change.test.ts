import assert from 'node:assert/strict';
import { test } from 'node:test';

import { en } from '../i18n/en.ts';
import { tr } from '../i18n/tr.ts';
import { ApiError } from './api.ts';
import {
  changeProblem,
  choicesFor,
  deleteBody,
  deleteLimit,
  editsInPlace,
  findRow,
  inputOfCell,
  inputProblem,
  insertBody,
  keyId,
  keyOfRow,
  MAX_CHANGE_ROWS,
  offered,
  oneAtATime,
  PARAM_ROLES,
  outcomeUnknownCode,
  planDeadline,
  planExpired,
  PLAN_MARGIN_SECONDS,
  PROBLEM_CODES,
  rowValue,
  sameAsRead,
  shownValue,
  SHOWN_VALUE_CHARS,
  toWire,
  updateBody,
  withAcknowledged,
  type Input,
  UNANSWERED,
  UNANSWERED_HELD,
} from './change.ts';
import { editKey } from './gridkeys.ts';
import type { Cell, Column, Editing, Ref, Settable } from './wire.ts';

const rel: Ref = { path: ['db', 'public'], kind: 'table', name: 'items' };
const all: Settable = { insert: true, update: true, text: true };

function col(name: string, over: Partial<Column> = {}): Column {
  return { name, type: 'text', class: 'text', nullable: true, default: null, generated: false, choices: [], comment: '', settable: all, ...over };
}

const text = (t: string, size = new TextEncoder().encode(t).length): Cell => ({ null: false, text: t, binary: false, size, truncated: false });
const NULL: Cell = { null: true, text: '', binary: false, size: 0, truncated: false };
const cut = (t: string, size: number): Cell => ({ null: false, text: t, binary: false, size, truncated: true });
const bytes = (size: number): Cell => ({ null: false, text: '', binary: true, size, truncated: false });

const described: Column[] = [
  col('id', { class: 'integer', nullable: false }),
  col('name', { nullable: false }),
  col('note'),
  col('big'),
  col('data', { class: 'binary', type: 'bytea' }),
  col('total', { class: 'decimal', generated: true, settable: { insert: false, update: false, text: false } }),
  col('shape', { class: 'other', settable: { insert: true, update: true, text: false } }),
];
// A read's columns carry no settable.
const read: Column[] = described.map((c) => ({ ...c, settable: null }));
const row: Cell[] = [text('7'), text('item 7'), NULL, cut('long value long', 6600), bytes(1200), text('3.50'), NULL];
const key = ['id'];
const editing: Editing = { insert: true, update: true, delete: true, reason: '', notes: [] };

test('what a column offers: left alone first, a text and the empty text where it takes a text, NULL only where it may hold NULL', () => {
  assert.deepEqual(choicesFor(described[2]!, 'update'), ['keep', 'text', 'empty', 'null']);
  assert.deepEqual(choicesFor(described[2]!, 'insert'), ['default', 'text', 'empty', 'null']);
  assert.deepEqual(choicesFor(described[1]!, 'update'), ['keep', 'text', 'empty'], 'NOT NULL: no NULL');
  assert.deepEqual(choicesFor(described[5]!, 'update'), [], 'a generated column has no editor');
  assert.deepEqual(choicesFor(described[5]!, 'insert'), [], 'and is not listed for an insert');
  assert.deepEqual(choicesFor(described[6]!, 'update'), ['keep', 'null'], 'a type not taken as text: only NULL');
  assert.deepEqual(choicesFor(col('x', { settable: { insert: true, update: true, text: false }, nullable: false }), 'update'), [], 'nothing to choose: no editor');
  assert.deepEqual(choicesFor(read[2]!, 'update'), [], 'a read’s column says nothing of what a change may give it');
  assert.deepEqual(choicesFor(col('x', { settable: { insert: true, update: false, text: true } }), 'update'), []);
  assert.deepEqual(choicesFor(col('x', { settable: { insert: false, update: true, text: true } }), 'insert'), []);
});

test('NULL, the empty text and leaving a column are three different inputs; none is turned into another', () => {
  assert.deepEqual(toWire('note', { mode: 'null' }), { column: 'note', null: true, default: false, text: '' });
  assert.deepEqual(toWire('note', { mode: 'empty' }), { column: 'note', null: false, default: false, text: '' });
  assert.deepEqual(toWire('note', { mode: 'text', text: 'x' }), { column: 'note', null: false, default: false, text: 'x' });
  assert.equal(toWire('note', { mode: 'keep' }), null);
  assert.equal(toWire('note', { mode: 'default' }), null, 'left to the engine: not sent at all');
  // An emptied text field is a problem to fix, never the empty text or NULL.
  assert.equal(inputProblem(described[2]!, 'update', { mode: 'text', text: '' }), 'type_or_choose');
  assert.equal(inputProblem(described[2]!, 'update', { mode: 'empty' }), null);
  assert.equal(inputProblem(described[2]!, 'update', { mode: 'null' }), null);
  assert.equal(inputProblem(described[1]!, 'update', { mode: 'null' }), 'not_offered', 'NULL where the column cannot hold it');
  assert.equal(inputProblem(described[6]!, 'update', { mode: 'text', text: 'x' }), 'not_offered', 'a text where only NULL is taken');
  assert.equal(inputProblem(described[5]!, 'update', { mode: 'null' }), 'not_offered');
});

test('bytes are written as pairs of hexadecimal digits', () => {
  const data = described[4]!;
  for (const ok of ['00ff', 'ABcd', '']) assert.equal(inputProblem(data, 'update', ok === '' ? { mode: 'empty' } : { mode: 'text', text: ok }), null, ok);
  for (const bad of ['0', '0g', 'zz', '00 ff', '0x00']) assert.equal(inputProblem(data, 'update', { mode: 'text', text: bad }), 'not_hex', bad);
  assert.equal(inputProblem(described[2]!, 'update', { mode: 'text', text: 'zz' }), null, 'only a column of bytes asks for hexadecimal digits');
});

test('a cell goes back exactly in the shape the read gave it', () => {
  assert.deepEqual(rowValue('a', text('x')), { column: 'a', null: false, text: 'x', binary: false, size: 1, truncated: false });
  assert.deepEqual(rowValue('a', { null: true, text: 'junk', binary: true, size: 9, truncated: true }), { column: 'a', null: true, text: '', binary: false, size: 0, truncated: false }, 'NULL holds nothing');
  assert.deepEqual(rowValue('a', { null: false, text: 'junk', binary: true, size: 9, truncated: true }), { column: 'a', null: false, text: '', binary: true, size: 9, truncated: false }, 'bytes: their length only');
  assert.deepEqual(rowValue('a', cut('abc', 5000)), { column: 'a', null: false, text: 'abc', binary: false, size: 5000, truncated: true }, 'a cut value: its beginning and its length');
});

test('a cell is edited in place only when read whole as text, in a column that takes a text in a change', () => {
  assert.equal(editsInPlace(editing, described[2], NULL), true, 'a NULL cell of a text column');
  assert.equal(editsInPlace(editing, described[1], text('a')), true);
  assert.equal(editsInPlace(editing, described[3], row[3]), false, 'a cut value: never in place');
  assert.equal(editsInPlace(editing, described[4], row[4]), false, 'bytes: never in place');
  assert.equal(editsInPlace(editing, described[4], NULL), false, 'a column of bytes: the row form');
  assert.equal(editsInPlace(editing, described[5], row[5]), false, 'generated');
  assert.equal(editsInPlace(editing, described[6], NULL), false, 'only NULL is taken: the row form');
  assert.equal(editsInPlace({ ...editing, update: false, reason: 'x.edit.view' }, described[1], text('a')), false);
  assert.equal(editsInPlace(null, described[1], text('a')), false, 'no changes on this connection');
  assert.equal(editsInPlace(editing, read[1], text('a')), false, 'a column without a description of what it takes');
});

test('an editor starts with what the cell holds, and an input equal to it changes nothing', () => {
  assert.deepEqual(inputOfCell(NULL), { mode: 'null' });
  assert.deepEqual(inputOfCell(text('')), { mode: 'empty' });
  assert.deepEqual(inputOfCell(text('a')), { mode: 'text', text: 'a' });
  assert.deepEqual(inputOfCell(cut('abc', 900)), { mode: 'text', text: '' }, 'a cut value starts empty');
  assert.deepEqual(inputOfCell(bytes(4)), { mode: 'text', text: '' }, 'bytes start empty');
  assert.equal(sameAsRead(NULL, { mode: 'null' }), true);
  assert.equal(sameAsRead(NULL, { mode: 'empty' }), false, 'NULL is not the empty text');
  assert.equal(sameAsRead(text(''), { mode: 'null' }), false, 'the empty text is not NULL');
  assert.equal(sameAsRead(text(''), { mode: 'empty' }), true);
  assert.equal(sameAsRead(text('a'), { mode: 'text', text: 'a' }), true);
  assert.equal(sameAsRead(cut('abc', 900), { mode: 'text', text: 'abc' }), false, 'the beginning of a cut value is not the value');
});

test('a row is named by its key read whole; a key NULL, cut or bytes cannot name it', () => {
  assert.deepEqual(keyOfRow(key, read, row), { texts: ['7'] });
  assert.deepEqual(keyOfRow([], read, row), { problem: 'no_key' });
  assert.deepEqual(keyOfRow(['big'], read, row), { problem: 'key_not_whole' });
  assert.deepEqual(keyOfRow(['data'], read, row), { problem: 'key_not_whole' });
  assert.deepEqual(keyOfRow(['note'], read, row), { problem: 'key_not_whole' });
  assert.deepEqual(keyOfRow(['gone'], read, row), { problem: 'key_not_whole' });
  const rows = [[text('1'), text('a')], [text('2'), text('b')]];
  const two = [col('a'), col('b')];
  assert.equal(findRow(['a'], two, rows, keyId(['2'])), 1);
  assert.equal(findRow(['a', 'b'], two, rows, keyId(['2', 'b'])), 1);
  assert.equal(findRow(['a'], two, rows, keyId(['3'])), -1);
  assert.notEqual(keyId(['a,b']), keyId(['a', 'b']), 'two keys never read as one');
});

test('an update names the row by its key and by the value read of each column it sets, and sets only what differs', () => {
  const one = updateBody(rel, key, described, read, row, { name: { mode: 'text', text: 'renamed' } }, 'tok');
  assert.ok(one.ok);
  assert.deepEqual(one.body, {
    relation: rel,
    kind: 'update',
    rows: [{ values: [rowValue('id', row[0]!), rowValue('name', row[1]!)] }],
    set: [{ column: 'name', null: false, default: false, text: 'renamed' }],
    acknowledged: 'tok',
  });
  // Several columns of one row; one left as read is not sent; an input equal to the read is not sent.
  const many = updateBody(rel, key, described, read, row, { name: { mode: 'text', text: 'item 7' }, note: { mode: 'empty' }, big: { mode: 'text', text: 'new' }, data: { mode: 'text', text: '00ff' }, shape: { mode: 'keep' } }, '');
  assert.ok(many.ok);
  assert.deepEqual(many.body.set.map((s) => s.column), ['note', 'big', 'data']);
  const values = many.body.rows[0]!.values;
  assert.deepEqual(values.map((v) => v.column), ['id', 'note', 'big', 'data']);
  assert.deepEqual(values[2], { column: 'big', null: false, text: 'long value long', binary: false, size: 6600, truncated: true }, 'a cut value read is given as read');
  assert.deepEqual(values[3], { column: 'data', null: false, text: '', binary: true, size: 1200, truncated: false }, 'bytes read are given by their length');
  assert.equal(many.body.rows.length, 1, 'a change names exactly one row');
});

test('an update with nothing to change, an input to fix or a row without a whole key is not planned', () => {
  assert.deepEqual(updateBody(rel, key, described, read, row, { note: { mode: 'null' } }, ''), { ok: false, nothing: true }, 'NULL over NULL');
  assert.deepEqual(updateBody(rel, key, described, read, row, {}, ''), { ok: false, nothing: true });
  assert.deepEqual(updateBody(rel, key, described, read, row, { name: { mode: 'text', text: '' }, data: { mode: 'text', text: 'xyz' } }, ''), { ok: false, problems: { name: 'type_or_choose', data: 'not_hex' } });
  assert.deepEqual(updateBody(rel, key, described, read, row, { total: { mode: 'text', text: '1' } }, ''), { ok: false, problems: { total: 'not_offered' } });
  assert.deepEqual(updateBody(rel, ['big'], described, read, row, { name: { mode: 'text', text: 'x' } }, ''), { ok: false, row: 'key_not_whole' });
  // A column the description does not know takes nothing.
  assert.deepEqual(updateBody(rel, key, described.slice(0, 2), read, row, { note: { mode: 'empty' } }, ''), { ok: false, problems: { note: 'not_offered' } });
});

test('an insert sends what the person gave and leaves out every column left to the engine', () => {
  const inputs: Record<string, Input> = { id: { mode: 'text', text: '9' }, name: { mode: 'default' }, note: { mode: 'null' }, big: { mode: 'empty' } };
  const b = insertBody(rel, described, inputs, '');
  assert.ok(b.ok);
  assert.deepEqual(b.body, {
    relation: rel,
    kind: 'insert',
    rows: [],
    set: [
      { column: 'id', null: false, default: false, text: '9' },
      { column: 'note', null: true, default: false, text: '' },
      { column: 'big', null: false, default: false, text: '' },
    ],
    acknowledged: '',
  });
  assert.ok(b.body.set.every((s) => !s.default), 'DEFAULT is never sent: a column left alone is left out');
  const none = insertBody(rel, described, {}, '');
  assert.ok(none.ok);
  assert.deepEqual(none.body.set, [], 'every column to the engine');
  assert.deepEqual(insertBody(rel, described, { name: { mode: 'text', text: '' } }, ''), { ok: false, problems: { name: 'type_or_choose' } });
  assert.deepEqual(insertBody(rel, described, { total: { mode: 'text', text: '1' } }, ''), { ok: false, problems: { total: 'not_offered' } });
});

test('a delete names each row by its key alone, at most 100 in one plan, one where the table cannot undo', () => {
  const rows = Array.from({ length: 101 }, (_, i) => [text(String(i + 1)), text(`item ${i + 1}`)]);
  const two = [col('id', { class: 'integer' }), col('name')];
  const b = deleteBody(rel, editing, ['id'], two, rows.slice(0, 2), '');
  assert.ok(b.ok);
  assert.deepEqual(b.body, { relation: rel, kind: 'delete', rows: [{ values: [rowValue('id', rows[0]![0]!)] }, { values: [rowValue('id', rows[1]![0]!)] }], set: [], acknowledged: '' });
  assert.ok(deleteBody(rel, editing, ['id'], two, rows.slice(0, MAX_CHANGE_ROWS), '').ok, 'exactly 100');
  assert.deepEqual(deleteBody(rel, editing, ['id'], two, rows, ''), { ok: false, refusal: { problem: 'too_many', n: 101 } });
  assert.deepEqual(deleteBody(rel, editing, ['id'], two, [], ''), { ok: false, refusal: { problem: 'none' } });
  assert.deepEqual(deleteBody(rel, editing, ['id'], two, [[NULL, text('x')]], ''), { ok: false, refusal: { problem: 'key_not_whole' } });
  const noUndo: Editing = { ...editing, notes: ['somedb.change.triggers', 'somedb.change.no_rollback'] };
  assert.equal(oneAtATime(noUndo), true);
  assert.equal(oneAtATime(editing), false);
  assert.equal(oneAtATime({ ...editing, notes: ['somedb.change.no_rollback_maybe'] }), false, 'the note’s key, whole');
  assert.equal(deleteLimit(noUndo), 1);
  assert.equal(deleteLimit(editing), MAX_CHANGE_ROWS);
  assert.deepEqual(deleteBody(rel, noUndo, ['id'], two, rows.slice(0, 2), ''), { ok: false, refusal: { problem: 'one_at_a_time', n: 2 } });
  assert.ok(deleteBody(rel, noUndo, ['id'], two, rows.slice(0, 1), '').ok, 'one row');
});

test('a caution’s token goes with the body planned again', () => {
  const b = insertBody(rel, described, {}, '');
  assert.ok(b.ok);
  assert.equal(withAcknowledged(b.body, 'tok').acknowledged, 'tok');
  assert.equal(b.body.acknowledged, '', 'the body itself is not changed');
});

test('a plan is taken for expired a margin before the program lets it go; an answer without a life uses the program’s', () => {
  const at = 1_000_000;
  const d = planDeadline(at, 120);
  assert.equal(d, at + (120 - PLAN_MARGIN_SECONDS) * 1000);
  assert.equal(planExpired(d - 1, d), false);
  assert.equal(planExpired(d, d), true);
  assert.equal(planDeadline(at, Number.NaN), d);
  assert.equal(planDeadline(at, 0), d);
  assert.equal(planDeadline(at, 2), at, 'a life shorter than the margin is expired at once');
});

test('a long value is cut for display only, by characters', () => {
  const long = 'ğ'.repeat(SHOWN_VALUE_CHARS + 5);
  assert.deepEqual(shownValue(long), { text: 'ğ'.repeat(SHOWN_VALUE_CHARS), cut: true });
  assert.deepEqual(shownValue('short'), { text: 'short', cut: false });
  assert.deepEqual(shownValue('😀'.repeat(SHOWN_VALUE_CHARS)), { text: '😀'.repeat(SHOWN_VALUE_CHARS), cut: false }, 'a character outside the basic plane counts once');
});

test('each refusal of a change has its fix', () => {
  const caution = { owners: ['a'], owners_cut: false, reason: 'x.caution.write_owners', token: 't1' };
  const cases: Array<[ApiError, 'plan' | 'run', string, string]> = [
    [new ApiError(409, { code: 'row_changed', message: 'the row changed' }), 'run', 'row_changed', 'reread'],
    [new ApiError(409, { code: 'row_changed', message: '' }), 'plan', 'row_changed', 'reread'],
    [new ApiError(409, { code: 'locked', message: 'held' }), 'run', 'locked', 'replan'],
    [new ApiError(409, { code: 'caution', message: '', caution }), 'plan', 'caution', 'acknowledge'],
    [new ApiError(409, { code: 'caution', message: '' }), 'plan', 'caution', 'general'],
    [new ApiError(404, { code: 'not_found', message: 'no such plan' }), 'run', 'plan_gone', 'replan'],
    [new ApiError(404, { code: 'not_found', message: 'no such connection' }), 'plan', 'not_found', 'general'],
    [new ApiError(422, { code: 'warning', message: 'Data truncated' }), 'run', 'warning', 'correct'],
    [new ApiError(422, { code: 'statement_rejected', message: 'invalid input' }), 'run', 'statement_rejected', 'correct'],
    [new ApiError(422, { code: 'constraint_violated', message: 'duplicate key' }), 'run', 'constraint_violated', 'correct'],
    [new ApiError(422, { code: 'time_limit', message: 'stopped' }), 'run', 'time_limit', 'correct'],
    [new ApiError(422, { code: 'engine_error', message: 'trigger said no' }), 'run', 'engine_error', 'correct'],
    [new ApiError(422, { code: 'not_supported', message: 'not taken' }), 'plan', 'not_supported', 'general'],
    [new ApiError(400, { code: 'invalid_request', message: 'rows: a delete names 1 to 100 rows', field: 'rows' }), 'plan', 'invalid_request', 'report'],
    [new ApiError(429, { code: 'too_many_answers', message: '' }), 'plan', 'too_many_answers', 'general'],
    [new ApiError(0, { code: 'no_answer', message: '' }), 'run', 'no_answer', 'general'],
    // Sent and not answered: it may or may not have run; the rows are read again before anything else.
    [new ApiError(0, { code: 'no_answer', message: '' }, { unanswered: 'run' }), 'run', 'unanswered', 'reread'],
    [new ApiError(0, { code: 'no_answer', message: '' }, { unanswered: 'nothing' }), 'plan', 'no_answer', 'general'],
    [new ApiError(0, { code: 'no_answer', message: '' }, { unanswered: 'run' }), 'plan', 'no_answer', 'general'],
    [new ApiError(0, { code: 'not_sent', message: '' }), 'run', 'not_sent', 'general'],
    // Held by the panel's door after it passed the run on, or without saying that it did not: as unanswered, in words of its own.
    [new ApiError(503, { code: 'door_hold', message: '' }, { unanswered: 'run' }), 'run', 'unanswered_held', 'reread'],
    [new ApiError(429, { code: 'door_hold', message: '' }, { unanswered: 'run' }), 'run', 'unanswered_held', 'reread'],
    // Held with the door's word that it did not pass it on: nothing ran, as any hold before.
    [new ApiError(503, { code: 'door_hold', message: '' }, { unanswered: 'nothing' }), 'run', 'door_hold', 'general'],
    [new ApiError(503, { code: 'door_hold', message: '' }, { unanswered: 'run' }), 'plan', 'door_hold', 'general'],
  ];
  for (const [err, phase, code, fix] of cases) {
    const p = changeProblem(err, phase);
    assert.equal(p.code, code, `${err.status} ${err.code} at ${phase}`);
    assert.equal(p.fix, fix, `${err.status} ${err.code} at ${phase}`);
    assert.equal(p.words, err.detail, 'the program’s or the engine’s own words are kept');
    assert.equal(p.error, err);
  }
  assert.deepEqual(changeProblem(new ApiError(409, { code: 'caution', message: '', caution }), 'run').caution, caution);
  assert.equal(changeProblem(new Error('x'), 'plan').fix, 'general');
});

test('a change whose outcome is not known: sent without an answer, or held by the door after it may have passed it on, and nothing else', () => {
  assert.equal(outcomeUnknownCode(UNANSWERED), true);
  assert.equal(outcomeUnknownCode(UNANSWERED_HELD), true);
  for (const code of ['door_hold', 'no_answer', 'not_sent', 'row_changed', 'engine_error']) assert.equal(outcomeUnknownCode(code), false, code);
});

test('the keys that change rows, and only without Ctrl, Alt or Cmd', () => {
  const none = { shift: false, ctrl: false, alt: false, meta: false };
  const shift = { ...none, shift: true };
  assert.equal(editKey('F2', none, false), 'edit');
  assert.equal(editKey('Enter', none, false), null, 'the first Enter shows the whole value');
  assert.equal(editKey('Enter', none, true), 'edit', 'Enter on a value shown edits it');
  assert.equal(editKey(' ', none, false), null, 'Space shows the value, as before');
  assert.equal(editKey(' ', shift, false), 'choose');
  assert.equal(editKey('ArrowDown', shift, false), 'choose-down');
  assert.equal(editKey('ArrowUp', shift, false), 'choose-up');
  assert.equal(editKey('ArrowDown', none, false), null, 'an arrow alone only moves');
  assert.equal(editKey('Delete', none, false), 'delete');
  assert.equal(editKey('Insert', none, false), 'insert');
  for (const mod of ['ctrl', 'alt', 'meta'] as const) {
    for (const k of ['F2', 'Delete', 'Insert', ' ', 'Enter']) assert.equal(editKey(k, { ...shift, [mod]: true }, true), null, `${mod}+${k}`);
    assert.equal(editKey('F2', { ...none, [mod]: true }, true), null);
  }
});

test('what a relation offers is what its editing says, and nothing where the connection offers no changes', () => {
  assert.deepEqual(offered(null), { insert: false, update: false, delete: false });
  assert.deepEqual(offered(undefined), { insert: false, update: false, delete: false });
  assert.deepEqual(offered({ insert: false, update: false, delete: false, reason: 'x.edit.view', notes: [] }), { insert: false, update: false, delete: false });
  assert.deepEqual(offered(editing), { insert: true, update: true, delete: true });
});

test('every problem, role and input the screens name has its words in both languages', () => {
  const keys = [
    ...PROBLEM_CODES.flatMap((c) => [`edit.problem.${c}.title`, `edit.problem.${c}.next`]),
    ...PARAM_ROLES.map((r) => `edit.role.${r}`),
    ...['keep', 'default', 'text', 'empty', 'null'].map((m) => `edit.mode.${m}`),
    ...['type_or_choose', 'not_hex', 'not_offered'].map((p) => `edit.input.${p}`),
  ];
  for (const k of keys) {
    assert.ok(k in en, `en ${k}`);
    assert.ok(k in tr, `tr ${k}`);
  }
});
