import assert from 'node:assert/strict';
import { test } from 'node:test';

import { canSort, cellView, firstLine, lineAndColumn, nextSort, OPERATORS, operatorsFor, pageRange, sizeText, takesValue } from './cells.ts';
import { explain, statementError } from './explain.ts';
import { ApiError } from './api.ts';
import { IdleClock, POLL_MS, WARN_BEFORE_MS } from './idle.ts';
import { FEATURE, has } from './features.ts';

const cell = (p: Partial<{ null: boolean; text: string; binary: boolean; size: number; truncated: boolean }>) => ({
  null: false,
  text: '',
  binary: false,
  size: 0,
  truncated: false,
  ...p,
});

test('NULL, an empty text, a cut value and bytes stay different', () => {
  assert.deepEqual(cellView(cell({ null: true })), { kind: 'null' });
  assert.equal(cellView(cell({ text: '' })).kind, 'text');
  assert.equal((cellView(cell({ text: '' })) as { empty: boolean }).empty, true);
  assert.deepEqual(cellView(cell({ text: 'abc', truncated: true, size: 9000 })), { kind: 'text', text: 'abc', cut: true, size: 9000, empty: false });
  assert.deepEqual(cellView(cell({ binary: true, size: 2400 })), { kind: 'binary', size: 2400 });
  // A text that looks like markup is still only text.
  assert.equal((cellView(cell({ text: '<img src=x onerror=alert(1)>' })) as { text: string }).text, '<img src=x onerror=alert(1)>');
});

test('sizes are said honestly in the reader’s format', () => {
  assert.equal(sizeText(627, 'en-GB'), '627 B');
  assert.equal(sizeText(2400, 'en-GB'), '2.3 KB');
  assert.equal(sizeText(2400, 'tr-TR'), '2,3 KB');
  assert.equal(sizeText(5 * 1024 * 1024, 'en-GB'), '5.0 MB');
});

test('sorting by a header goes ascending, descending, then off', () => {
  let s = nextSort(null, 'a');
  assert.deepEqual(s, { column: 'a', descending: false });
  s = nextSort(s, 'a');
  assert.deepEqual(s, { column: 'a', descending: true });
  assert.equal(nextSort(s, 'a'), null);
  assert.deepEqual(nextSort(s, 'b'), { column: 'b', descending: false });
});

test('the filter offers the program’s conditions; NULL tests only where NULL can be', () => {
  assert.deepEqual(operatorsFor({ nullable: false, class: 'integer' }), ['eq', 'ne', 'lt', 'le', 'gt', 'ge', 'contains', 'starts_with']);
  assert.ok(operatorsFor({ nullable: true, class: 'text' }).includes('is_null'));
  assert.ok(!operatorsFor({ nullable: true, class: 'binary' }).includes('contains'));
  assert.equal(takesValue('is_null'), false);
  assert.equal(takesValue('eq'), true);
});

test('when the program says which conditions a column accepts, and whether it sorts, the screen offers only that', () => {
  assert.deepEqual(operatorsFor({ nullable: true, class: 'json', filters: ['is_null', 'is_not_null'] }), ['is_null', 'is_not_null']);
  assert.deepEqual(operatorsFor({ nullable: false, class: 'text', filters: [] }), [], 'no condition at all');
  assert.deepEqual(operatorsFor({ nullable: false, class: 'text', filters: ['eq', 'bogus' as never] }), ['eq'], 'an operator this page does not know is not offered');
  assert.equal(canSort({}), true, 'not said: offered, and a refusal is explained');
  assert.equal(canSort({ sortable: true }), true);
  assert.equal(canSort({ sortable: false }), false);
  assert.equal(OPERATORS.length, 10);
});

test('the engine’s byte offset becomes a line and a character', () => {
  assert.deepEqual(lineAndColumn('SELECT x', 7), { line: 1, column: 8 });
  assert.deepEqual(lineAndColumn('SELECT\n  ğx', 9), { line: 2, column: 3 });
  assert.deepEqual(lineAndColumn('SELECT\n  ğx', 11), { line: 2, column: 4 }, 'ğ is two bytes');
  assert.equal(lineAndColumn('abc', -1), null);
  // The program's offset counts bytes of UTF-8; the column counts what a
  // person sees: neither UTF-16 units nor bytes.
  const before = "SELECT 'ğüşıöç', '中文', 'ğ', '\u{1F600}' FORM";
  const at = new TextEncoder().encode(before.slice(0, before.lastIndexOf('FORM'))).length;
  assert.deepEqual(lineAndColumn(before, at), { line: 1, column: 33 }, 'six Turkish letters, two CJK ideographs, g with a combining breve and an emoji count one each');
  assert.deepEqual(lineAndColumn('中\n  文 x', new TextEncoder().encode('中\n  文 ').length), { line: 2, column: 5 });
  assert.deepEqual(lineAndColumn('a\r\nb', 3), { line: 2, column: 1 }, 'CR LF is one line break');
  assert.deepEqual(lineAndColumn('ğx', 1), { line: 1, column: 1 }, 'an offset inside a character points at it');
  assert.equal(lineAndColumn('abc', 99), null);
});

test('a page range and the first line of a statement', () => {
  assert.deepEqual(pageRange(0, 100), { from: 1, to: 100 });
  assert.deepEqual(pageRange(100, 37), { from: 101, to: 137 });
  assert.deepEqual(pageRange(0, 0), { from: 0, to: 0 });
  assert.equal(firstLine('  SELECT 1\nFROM t'), 'SELECT 1');
  assert.equal(firstLine('x'.repeat(200), 10), `${'x'.repeat(10)}…`);
});

test('a failure is explained by its family: not_found is the tool’s with 404 and the engine’s with 422', () => {
  const tool = explain(new ApiError(404, { code: 'not_found', message: 'there is no such connection' }));
  assert.equal(tool.title, 'err.tool.not_found.title');
  const engine = explain(new ApiError(422, { code: 'not_found', message: 'relation does not exist' }));
  assert.equal(engine.title, 'err.engine.not_found.title');
  assert.equal(engine.words, 'relation does not exist');
  // The tool's own refusals that come with 422.
  assert.equal(explain(new ApiError(422, { code: 'secret_required' })).title, 'err.tool.secret_required.title');
  assert.equal(explain(new ApiError(422, { code: 'script_too_long' })).title, 'err.tool.script_too_long.title');
  assert.equal(explain(new ApiError(422, { code: 'password_too_short' })).title, 'err.tool.password_too_short.title');
  // An unknown code gets a neutral sentence and keeps the code for the details.
  const odd = explain(new ApiError(500, { code: 'something_new' }));
  assert.equal(odd.title, 'err.tool.unknown.title');
  assert.equal(odd.code, 'something_new');
  assert.equal(explain(statementError({ code: 'result_too_large', message: '', state: '', position: -1 })).title, 'err.engine.result_too_large.title');
  assert.equal(explain(new ApiError(422, { code: 'permission_denied' })).who, 'dbadmin');
  // An engine's "not at this moment" comes as 409 not_now, said in the page's own words.
  assert.equal(explain(new ApiError(409, { code: 'not_now', message: 'a statement of this console is running' })).title, 'err.tool.not_now.title');
});

test('the idle clock warns before the limit and tells an idle end from another', () => {
  const c = new IdleClock();
  assert.equal(c.reason(0), 'ended', 'nothing known');
  c.observe(900, 0);
  assert.equal(c.limitMinutes(), 15);
  assert.equal(c.shouldWarn(0), false);
  assert.equal(c.shouldWarn(900_000 - WARN_BEFORE_MS), true);
  assert.equal(c.nextPoll(0), POLL_MS);
  assert.ok(c.nextPoll(900_000 - WARN_BEFORE_MS) <= 5_000, 'read more often near the limit');
  assert.equal(c.reason(60_000), 'ended', 'ended long before the limit: another sign-in or a restart');
  assert.equal(c.reason(900_000), 'idle');
  c.observe(600, 300_000);
  assert.equal(c.limitMinutes(), 15, 'the limit is the longest remaining time seen');
});

test('a feature is offered only when the session answers supported or differs', () => {
  const set = [
    { id: FEATURE.countEstimate, support: 'not_supported' as const, note: '' },
    { id: FEATURE.activityList, support: 'differs' as const, note: 'own statements only' },
    { id: FEATURE.sqlRun, support: 'supported' as const, note: '' },
  ];
  assert.equal(has(set, FEATURE.countEstimate), false);
  assert.equal(has(set, FEATURE.activityList), true);
  assert.equal(has(set, FEATURE.sqlRun), true);
  assert.equal(has(set, FEATURE.dataRead), false, 'a feature the set does not name is not offered');
});
