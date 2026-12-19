import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ApiError } from './api.ts';
import { afterGivenUp, buildTree, connKey, givenUp, groupKey, kindRank, kindWords, listedApart, listKey, refKey, type Node, type TreeInput } from './explorer.ts';
import type { Connection, Opened } from './wire.ts';

const conn = (id: string): Connection => ({ id, name: `conn ${id}`, version: 1, driver: 'x', values: {}, secrets_set: [] });
const levels2 = [{ kind: 'database', title: 'x.level.database' }, { kind: 'schema', title: 'x.level.schema' }];
const opened = (levels = levels2): Opened => ({ server: { product: 'P', version: '1', user: 'u' }, features: [], levels });
const obj = (name: string, kind: string, container = false) => ({ name, kind, container, comment: '' });

const base = (over: Partial<TreeInput> = {}): TreeInput => ({
  conns: [{ connection: conn('a'), phase: { kind: 'open', opened: opened() } }],
  lists: {},
  descs: {},
  groupTitle: (k) => `G:${k}`,
  partTitle: () => 'Columns',
  ...over,
});

const labels = (nodes: Node[] | null): string[] => (nodes ?? []).map((n) => (n.status ? `[${n.data.t === 'status' ? n.data.what : ''}]` : n.label));

test('a connection that is not open has nothing below it but what it is doing or what went wrong', () => {
  const t = buildTree(base({ conns: [
    { connection: conn('a'), phase: { kind: 'idle' } },
    { connection: conn('b'), phase: { kind: 'opening' } },
    { connection: conn('c'), phase: { kind: 'failed', error: new Error('x') } },
    { connection: conn('d'), phase: { kind: 'closed' } },
  ] }));
  assert.deepEqual(t.map((n) => n.key), [connKey('a'), connKey('b'), connKey('c'), connKey('d')]);
  assert.deepEqual(t.map((n) => labels(n.children)), [[], ['[opening]'], ['[problem]'], ['[problem]']]);
});

test('the top lists the databases; below a level, groups by kind in the driver’s order with counts', () => {
  const lists = {
    [listKey('a', [])]: { status: 'loaded' as const, objects: [obj('shop', 'database', true), obj('blog', 'database', true)], more: false },
    [listKey('a', ['shop'])]: { status: 'loaded' as const, objects: [obj('public', 'schema', true), obj('sales', 'schema', true)], more: false },
    [listKey('a', ['shop', 'sales'])]: {
      status: 'loaded' as const,
      objects: [obj('v1', 'view'), obj('orders', 'table'), obj('mv', 'x:materialized_view'), obj('carts', 'table'), obj('a_seq', 'x:sequence')],
      more: true,
    },
  };
  const [a] = buildTree(base({ lists }));
  assert.deepEqual(labels(a!.children), ['shop', 'blog']);
  const shop = a!.children![0]!;
  assert.deepEqual(labels(shop.children), ['G:schema']);
  const schemas = shop.children![0]!.data;
  assert.ok(schemas.t === 'group' && schemas.count === null && schemas.listed === 2, 'no kinds answer: what is listed, uncounted');
  const blog = a!.children![1]!;
  assert.deepEqual(blog.children, [], 'not listed yet: opens on demand');
  const sales = shop.children![0]!.children![1]!;
  assert.deepEqual(labels(sales.children), ['G:table', 'G:view', 'G:x:materialized_view', 'G:x:sequence', '[more]']);
  const tables = sales.children![0]!;
  assert.deepEqual(labels(tables.children), ['orders', 'carts'], 'the engine’s order is kept');
  assert.ok(tables.children!.every((n) => Array.isArray(n.children)), 'a table opens to its parts');
  const own = sales.children![2]!.children![0]!;
  assert.equal(own.children, null, 'a kind the core does not read has no parts and opens no document');
  assert.equal(own.data.t === 'object' && own.data.opens, false);
});

test('below a table: only Columns with its count, then the columns, the key marked', () => {
  const ref = { path: ['shop', 'sales'], kind: 'table', name: 'orders' };
  const lists = {
    [listKey('a', [])]: { status: 'loaded' as const, objects: [obj('shop', 'database', true)], more: false },
    [listKey('a', ['shop'])]: { status: 'loaded' as const, objects: [obj('sales', 'schema', true)], more: false },
    [listKey('a', ['shop', 'sales'])]: { status: 'loaded' as const, objects: [obj('orders', 'table')], more: false },
  };
  const column = (name: string) => ({ name, type: 'int', class: 'integer' as const, nullable: false, default: null, generated: false, choices: [], comment: '' });
  const descs = { [refKey('a', ref)]: { status: 'loaded' as const, described: { columns: [column('id'), column('total')], key: ['id'], comment: '' } } };
  const [a] = buildTree(base({ lists, descs }));
  const orders = a!.children![0]!.children![0]!.children![0]!.children![0]!.children![0]!;
  assert.equal(orders.label, 'orders');
  assert.deepEqual(labels(orders.children), ['Columns']);
  const part = orders.children![0]!;
  assert.equal(part.data.t === 'part' && part.data.count, 2);
  assert.deepEqual(labels(part.children), ['id', 'total']);
  assert.equal(part.children![0]!.data.t === 'column' && part.children![0]!.data.key, true);
  assert.deepEqual(labels(buildTree(base({ lists, descs: { [refKey('a', ref)]: { status: 'loading' } } }))[0]!.children![0]!.children![0]!.children![0]!.children![0]!.children![0]!.children), ['[loading]']);
});

test('a listing that is loading, failed or empty says so in place', () => {
  assert.deepEqual(labels(buildTree(base())[0]!.children), ['[loading]']);
  assert.deepEqual(labels(buildTree(base({ lists: { [listKey('a', [])]: { status: 'failed', error: 1 } } }))[0]!.children), ['[failed]']);
  assert.deepEqual(labels(buildTree(base({ lists: { [listKey('a', [])]: { status: 'loaded', objects: [], more: false } } }))[0]!.children), ['[empty]']);
  const oneLevel = buildTree(base({
    conns: [{ connection: conn('a'), phase: { kind: 'open', opened: opened([{ kind: 'database', title: 't' }]) } }],
    lists: {
      [listKey('a', [])]: { status: 'loaded', objects: [obj('blog', 'database', true)], more: false },
      [listKey('a', ['blog'])]: { status: 'loaded', objects: [obj('posts', 'table'), obj('s', 'x:sequence'), obj('v', 'view')], more: false },
    },
  }));
  assert.deepEqual(labels(oneLevel[0]!.children![0]!.children), ['G:table', 'G:view', 'G:x:sequence'], 'an engine without schemas: groups right below the database');
});

test('kinds in order and in words', () => {
  assert.ok(kindRank('schema', levels2)[0] < kindRank('table', levels2)[0]);
  assert.ok(kindRank('view', levels2)[0] < kindRank('x:sequence', levels2)[0]);
  assert.equal(kindWords('x:materialized_view'), 'materialized view');
  assert.equal(kindWords('table'), 'table');
});

test('with the kinds answer: the groups in its order with its counts, a group of 0 shown and opening to nothing; a cut answer says so', () => {
  const at = listKey('a', ['shop', 'sales']);
  const lists = {
    [listKey('a', [])]: { status: 'loaded' as const, objects: [obj('shop', 'database', true)], more: false },
    [listKey('a', ['shop'])]: { status: 'loaded' as const, objects: [obj('sales', 'schema', true)], more: false },
    [at]: { status: 'loaded' as const, objects: [obj('orders', 'table'), obj('f(integer)', 'function'), obj('v', 'view')], more: true },
  };
  const kinds = {
    [at]: { status: 'loaded' as const, answer: { kinds: [{ kind: 'table', count: 40 }, { kind: 'view', count: 1 }, { kind: 'sequence', count: 0 }, { kind: 'function', count: 2 }], cut: true } },
  };
  const [a] = buildTree(base({ lists, kinds }));
  const sales = a!.children![0]!.children![0]!.children![0]!;
  assert.deepEqual(labels(sales.children), ['G:table', 'G:view', 'G:sequence', 'G:function', '[kinds_cut]', '[more]']);
  const [tables, , seqs] = sales.children!;
  assert.ok(tables!.data.t === 'group' && tables!.data.count === 40 && tables!.data.listed === 1, 'the driver’s count, not the page’s');
  assert.ok(seqs!.data.t === 'group' && seqs!.data.count === 0);
  assert.equal(seqs!.children, null, 'a group of 0 opens to nothing');
});

test('below a table: Columns, then the sections its outline names that the driver declares, with their counts (null: none)', () => {
  const ref = { path: ['shop', 'sales'], kind: 'table', name: 'orders' };
  const lists = {
    [listKey('a', [])]: { status: 'loaded' as const, objects: [obj('shop', 'database', true)], more: false },
    [listKey('a', ['shop'])]: { status: 'loaded' as const, objects: [obj('sales', 'schema', true)], more: false },
    [listKey('a', ['shop', 'sales'])]: { status: 'loaded' as const, objects: [obj('orders', 'table')], more: false },
  };
  const descs = { [refKey('a', ref)]: { status: 'loaded' as const, described: { columns: [], key: [], comment: '' } } };
  const outlines = {
    [refKey('a', ref)]: { status: 'loaded' as const, answer: { parts: [{ section: 'structure.indexes', count: 2 }, { section: 'x:unknown', count: 1 }, { section: 'structure.referencing', count: null }], cut: false } },
  };
  const partTitle = (p: string) => (p === 'columns' ? 'Columns' : p === 'x:unknown' ? null : `S:${p}`);
  const [a] = buildTree(base({ lists, descs, outlines, partTitle }));
  const orders = a!.children![0]!.children![0]!.children![0]!.children![0]!.children![0]!;
  assert.deepEqual(labels(orders.children), ['Columns', 'S:structure.indexes', 'S:structure.referencing']);
  const counts = orders.children!.map((n) => (n.data.t === 'part' ? n.data.count : 'x'));
  assert.deepEqual(counts, [0, 2, null]);
  assert.equal(orders.children![1]!.children, null, 'a section part opens its tab, not a branch');
  const loading = buildTree(base({ lists, descs, outlines: { [refKey('a', ref)]: { status: 'loading' } }, partTitle }));
  assert.deepEqual(labels(loading[0]!.children![0]!.children![0]!.children![0]!.children![0]!.children![0]!.children), ['[loading]']);
});

test('a kind listed apart (its names kept apart from the tables’): asked on its own when counted and not in the listing; its group shows that listing, its pages and its failure', () => {
  const at = listKey('a', ['shop', 'sales']);
  const list = { status: 'loaded' as const, objects: [obj('orders', 'table'), obj('v', 'view')], more: false };
  const answer = { kinds: [{ kind: 'table', count: 1 }, { kind: 'view', count: 1 }, { kind: 'sequence', count: 0 }, { kind: 'function', count: 3 }, { kind: 'procedure', count: 1 }], cut: false };
  assert.deepEqual(listedApart(answer, list), ['function', 'procedure'], 'counted, none listed; a group of 0 is not asked');
  assert.deepEqual(listedApart(answer, { status: 'loading' }), [], 'not before the listing is known');
  assert.deepEqual(listedApart(null, list), []);
  const lists = {
    [listKey('a', [])]: { status: 'loaded' as const, objects: [obj('shop', 'database', true)], more: false },
    [listKey('a', ['shop'])]: { status: 'loaded' as const, objects: [obj('sales', 'schema', true)], more: false },
    [at]: list,
  };
  const groupLists = {
    [groupKey('a', ['shop', 'sales'], 'function')]: { status: 'loaded' as const, objects: [obj('f(integer)', 'function'), obj('g()', 'function')], more: true },
    [groupKey('a', ['shop', 'sales'], 'procedure')]: { status: 'failed' as const, error: 1 },
  };
  const [a] = buildTree(base({ lists, kinds: { [at]: { status: 'loaded', answer } }, groupLists }));
  const sales = a!.children![0]!.children![0]!.children![0]!;
  const fns = sales.children!.find((n) => n.data.t === 'group' && n.data.kind === 'function')!;
  assert.deepEqual(labels(fns.children), ['f(integer)', 'g()', '[more]']);
  assert.ok(fns.data.t === 'group' && fns.data.count === 3 && fns.data.listed === 2 && fns.data.more);
  const more = fns.children![2]!.data;
  assert.ok(more.t === 'status' && more.kind === 'function', 'its next page is the group’s own');
  const procs = sales.children!.find((n) => n.data.t === 'group' && n.data.kind === 'procedure')!;
  assert.deepEqual(labels(procs.children), ['[failed]']);
});

test('a request the page gave up is no failure in the tree: an entry still loading goes, so the next expand reads it as new; a loaded one only stops loading its next page; nothing failed is stored', () => {
  assert.equal(givenUp(new DOMException('The connection was closed.', 'AbortError')), true);
  assert.equal(givenUp(new DOMException('x', 'TimeoutError')), false);
  assert.equal(givenUp(new ApiError(409, { code: 'close_unknown', message: '' })), false, 'a request not sent for a close not known is said in place');
  type E = { status: 'loading' } | { status: 'loaded'; objects: string[]; loadingMore?: boolean; moreError?: unknown } | { status: 'failed'; error: unknown };
  const loaded: E = { status: 'loaded', objects: ['a'] };
  const more: E = { status: 'loaded', objects: ['a'], loadingMore: true };
  const failed: E = { status: 'failed', error: 'x' };
  const all: Record<string, E> = { l: { status: 'loading' }, d: loaded, m: more, f: failed };
  const gone = afterGivenUp(all, 'l');
  assert.deepEqual(Object.keys(gone).sort(), ['d', 'f', 'm'], 'the entry still loading goes; the others stay');
  assert.equal(afterGivenUp(all, 'd'), all, 'a loaded entry stays as it was');
  assert.deepEqual(afterGivenUp(all, 'm').m, { status: 'loaded', objects: ['a'], loadingMore: false }, 'no longer loading its next page, and no failure of it');
  assert.equal(afterGivenUp(all, 'f'), all, 'a failed entry stays as it was');
  assert.equal(afterGivenUp(all, 'nothing'), all, 'an entry already gone (the connection went) is not made again');
  assert.equal(all.l?.status, 'loading', 'what was given is not changed');
});