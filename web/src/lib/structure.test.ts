import assert from 'node:assert/strict';
import { test } from 'node:test';

import { translate, type TextKey } from '../i18n/i18n.ts';
import {
  afterKey,
  askedTab,
  docTabIds,
  keyMark,
  cellCut,
  cellPlain,
  columnTitle,
  factTitle,
  firstSectionPage,
  groupsOf,
  groupTitle,
  kindTitle,
  nextSectionPage,
  noteText,
  sectionTabs,
  sectionTitle,
  wordText,
  type Texts,
} from './structure.ts';
import type { DbObject, Driver, SectionColumn, SectionInfo } from './wire.ts';

// A driver as the program describes one: its sections and own kinds come with
// keys of its texts. "x" is a made-up driver; nothing here is an engine's.
const own: SectionInfo = {
  id: 'x:triggers',
  title: 'x.section.triggers',
  kinds: ['table'],
  columns: [
    { key: 'name', kind: 'text', title: '', words: [] },
    { key: 'x:timing', kind: 'word', title: 'x.column.timing', words: [{ word: 'x:before', title: 'x.word.before' }] },
  ],
};
const indexes: SectionInfo = {
  id: 'structure.indexes',
  title: '',
  kinds: ['table'],
  columns: [
    { key: 'name', kind: 'text', title: '', words: [] },
    { key: 'kind', kind: 'word', title: '', words: [{ word: 'x:exclusion', title: 'x.word.exclusion' }] },
    { key: 'columns', kind: 'names', title: '', words: [] },
  ],
};
const driver: Driver = {
  id: 'x',
  name: 'X',
  levels: [],
  form: [],
  features: [],
  own_features: [],
  sections: [indexes, own],
  own_kinds: [{ kind: 'x:matview', title: 'x.kind.matview', group: 'x.kind.matviews' }],
};
const driverTexts: Record<string, string> = {
  'x.section.triggers': 'Triggers',
  'x.column.timing': 'When',
  'x.word.before': 'before',
  'x.word.exclusion': 'exclusion',
  'x.kind.matview': 'stored view',
  'x.kind.matviews': 'Stored views',
};
const x = (lang: 'en' | 'tr' = 'en'): Texts => ({
  t: (k: TextKey, v) => translate(lang, k, v),
  dt: (k) => driverTexts[k] ?? k,
  lang,
  locale: lang === 'tr' ? 'tr-TR' : 'en-GB',
});

test('titles: a shared section, column, word and fact have the screens’ own, in both languages; the driver’s own have its texts', () => {
  assert.equal(sectionTitle(indexes, x()), 'Indexes');
  assert.equal(sectionTitle(indexes, x('tr')), 'Dizinler');
  assert.equal(sectionTitle(own, x()), 'Triggers');
  assert.equal(columnTitle(indexes.columns[2]!, x()), 'Columns');
  assert.equal(columnTitle(own.columns[1]!, x()), 'When');
  assert.equal(wordText(indexes.columns[1]!, 'primary', x()), 'primary key');
  assert.equal(wordText(indexes.columns[1]!, 'primary', x('tr')), 'birincil anahtar');
  assert.equal(wordText(indexes.columns[1]!, 'x:exclusion', x()), 'exclusion', 'a driver’s own word of a shared column');
  assert.equal(factTitle({ key: 'rows_estimate', title: '' }, x()), 'Rows (estimate)');
  assert.equal(factTitle({ key: 'x:fill', title: 'x.fact.fill' }, x()), 'fill', 'a text the program does not have: the key in words');
});

test('a text the program does not have is said in words, never as a raw key', () => {
  const bare: SectionColumn = { key: 'x:row_level', kind: 'flag', title: 'x.column.row_level', words: [] };
  assert.equal(columnTitle(bare, x()), 'row level');
  assert.equal(wordText(null, 'x:deferred_check', x()), 'deferred check');
});

test('notes say why a fact has no value, in words', () => {
  assert.match(noteText('locked', x()), /another session is changing this object/);
  assert.match(noteText('time_limit', x('tr')), /süre sınırından/);
  assert.match(noteText('denied', x()), /may not read it/);
  assert.equal(noteText('x.note.never', x()), 'never', 'the driver’s note without a text: its words');
  assert.equal(noteText('', x()), '');
});

test('groups: the shared kinds by the screens’ titles, a driver’s own kind by its texts', () => {
  assert.equal(groupTitle('sequence', driver, x()), 'Sequences');
  assert.equal(groupTitle('procedure', driver, x('tr')), 'Yordamlar');
  assert.equal(groupTitle('x:matview', driver, x()), 'Stored views');
  assert.equal(kindTitle('x:matview', driver, x()), 'stored view');
  assert.equal(groupTitle('x:other_thing', driver, x()), 'Other thing', 'not declared: its words');
});

test('the groups of a container come from the kinds answer, in its order, with its counts, 0 included', () => {
  const objects: DbObject[] = [
    { name: 'b', kind: 'table', container: false, comment: '' },
    { name: 'a', kind: 'table', container: false, comment: '' },
    { name: 'v', kind: 'view', container: false, comment: '' },
    { name: 'f(integer)', kind: 'function', container: false, comment: '' },
  ];
  const groups = groupsOf({ kinds: [{ kind: 'table', count: 2 }, { kind: 'view', count: 1 }, { kind: 'sequence', count: 0 }], cut: true }, objects);
  assert.deepEqual(groups.map((g) => [g.kind, g.count, g.objects.length]), [
    ['table', 2, 2],
    ['view', 1, 1],
    ['sequence', 0, 0],
    ['function', null, 1],
  ], 'a listed kind the cut answer did not name follows, without a count');
  assert.deepEqual(groupsOf(null, objects).map((g) => g.kind), ['table', 'view', 'function'], 'no answer: from the listing');
});

test('section tabs: only the sections the outline names and the driver declares, in the outline’s order, with their counts', () => {
  const tabs = sectionTabs(
    { parts: [{ section: 'x:triggers', count: null }, { section: 'structure.indexes', count: 3 }, { section: 'structure.checks', count: 1 }], cut: false },
    driver,
  );
  assert.deepEqual(tabs.map((t) => [t.info.id, t.count]), [['x:triggers', null], ['structure.indexes', 3]], 'checks: not declared, no tab; a null count stays null');
  assert.deepEqual(sectionTabs(null, driver), []);
});

test('a section’s pages: the next one is asked after the last row’s key, and a row held already is not shown twice', () => {
  const first = firstSectionPage({ rows: [{ key: 'k1', cells: {} }, { key: 'k2', cells: {} }], more: true });
  assert.equal(afterKey(first), 'k2');
  const both = nextSectionPage(first, { rows: [{ key: 'k2', cells: {} }, { key: 'k3', cells: {} }], more: false });
  assert.deepEqual(both.rows.map((r) => r.key), ['k1', 'k2', 'k3']);
  assert.equal(both.more, false);
  assert.equal(both.pages, 2);
  assert.equal(afterKey({ rows: [], more: false, pages: 1 }), '');
});

test('cells as plain text: each kind in the reader’s own format; NULL; cut marks', () => {
  const idx = indexes.columns[1]!;
  assert.equal(cellPlain('text', { null: true }, null, x()), 'NULL');
  assert.equal(cellPlain('number', { text: '1234567' }, null, x()), '1,234,567');
  assert.equal(cellPlain('number', { text: '1234567' }, null, x('tr')), '1.234.567');
  assert.equal(cellPlain('bytes', { text: '16384' }, null, x()), '16 KB');
  assert.equal(cellPlain('flag', { flag: true }, null, x()), 'yes');
  assert.equal(cellPlain('flag', {}, null, x('tr')), 'hayır', 'an absent flag is a no');
  assert.equal(cellPlain('names', { names: ['a', 'b'] }, null, x()), 'a, b');
  assert.equal(cellPlain('ref', { ref: { path: ['db', 'public'], kind: 'table', name: 'orders' } }, null, x()), 'public.orders');
  assert.equal(cellPlain('word', { text: 'unique' }, idx, x()), 'unique');
  assert.equal(cellPlain('word', { text: 'cascade' }, null, x('tr')), 'zincirleme');
  assert.equal(cellPlain('code', { text: '(a > 0)', cut: true }, null, x()), '(a > 0)');
  assert.ok(cellCut({ text: 'x', cut: true }));
  assert.ok(cellCut({ names: ['a'], names_cut: true }));
  assert.ok(!cellCut({ text: 'x' }));
  assert.ok(!cellCut(undefined));
});

test('an object’s tabs: Columns and Data for a table or a view, a tab per section between, Properties where structure is read', () => {
  const tabs = sectionTabs({ parts: [{ section: 'structure.indexes', count: 2 }, { section: 'x:triggers', count: null }], cut: false }, driver);
  assert.deepEqual(docTabIds(true, tabs, true), ['columns', 'sec:structure.indexes', 'sec:x:triggers', 'data', 'properties']);
  assert.deepEqual(docTabIds(false, tabs, true), ['sec:structure.indexes', 'sec:x:triggers', 'properties'], 'a function: no columns, no data');
  assert.deepEqual(docTabIds(true, [], false), ['columns', 'data'], 'no structure read: as before');
  assert.equal(askedTab('columns'), 'columns');
  assert.equal(askedTab('structure.checks'), 'sec:structure.checks');
});

test('a column’s keys: a short mark each, said whole in words with the constraint and the target', () => {
  const pk = keyMark({ kind: 'primary', constraint: 'orders_pkey', target: null, target_column: '' }, x());
  assert.deepEqual([pk.kind, pk.short], ['primary', 'PK']);
  assert.match(pk.long, /orders_pkey/);
  const fk = keyMark({ kind: 'foreign', constraint: 'fk_c', target: { path: ['db', 'public'], kind: 'table', name: 'customers' }, target_column: 'id' }, x('tr'));
  assert.equal(fk.short, 'YA');
  assert.match(fk.long, /fk_c/);
  assert.match(fk.long, /public\.customers\.id/);
  assert.equal(keyMark({ kind: 'unique', constraint: 'u', target: null, target_column: '' }, x()).short, 'UQ');
});

test('a read the page makes by itself says open_only; one the person asks for does not', async () => {
  const { readBody } = await import('./refresh.ts');
  assert.deepEqual(readBody({ path: ['db'] }, true), { path: ['db'], open_only: true });
  assert.deepEqual(readBody({ path: ['db'] }, false), { path: ['db'] });
});
