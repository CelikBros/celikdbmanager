import assert from 'node:assert/strict';
import { test } from 'node:test';

import { afterOf, byteCompare, firstPage, nextPage } from './paging.ts';

const o = (name: string) => ({ name, kind: 'table', container: false, comment: '' });
const names = (p: { objects: { name: string }[] }) => p.objects.map((x) => x.name);

test('names are ordered by their bytes, not by a language', () => {
  const sorted = ['b', 'Z', 'a', 'Ä', 'ä', 'aa', 'İ', 'i'].sort(byteCompare);
  assert.deepEqual(sorted, ['Z', 'a', 'aa', 'b', 'i', 'Ä', 'ä', 'İ']);
  assert.equal(byteCompare('x', 'x'), 0);
  assert.ok(byteCompare('a', 'ab') < 0);
});

test('a next page is asked after the last name and added after it', () => {
  let p = firstPage(null, { objects: [o('a'), o('b')], more: true });
  assert.deepEqual([names(p), p.more, p.pages, afterOf(p)], [['a', 'b'], true, 1, 'b']);
  p = nextPage(p, { objects: [o('b'), o('c'), o('d')], more: false });
  assert.deepEqual([names(p), p.more, p.pages], [['a', 'b', 'c', 'd'], false, 2], 'a name already held is not repeated');
  assert.equal(afterOf(firstPage(null, { objects: [], more: false })), '');
});

test('a refresh keeps the later pages for the names after the new first page', () => {
  let p = firstPage(null, { objects: [o('a'), o('b')], more: true });
  p = nextPage(p, { objects: [o('c'), o('d')], more: true });
  const r = firstPage(p, { objects: [o('a'), o('a2')], more: true });
  assert.deepEqual([names(r), r.more, r.pages], [['a', 'a2', 'b', 'c', 'd'], true, 2]);
  const shrunk = firstPage(p, { objects: [o('a')], more: false });
  assert.deepEqual([names(shrunk), shrunk.more, shrunk.pages], [['a'], false, 1], 'nothing follows: the first page is all');
  const past = firstPage(p, { objects: [o('a'), o('z')], more: true });
  assert.deepEqual([names(past), past.more, past.pages], [['a', 'z'], true, 1], 'the later pages fall before: only the first page, and more follows');
});
