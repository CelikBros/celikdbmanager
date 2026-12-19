import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ApiError } from './api.ts';
import { afterGivenUp, buildTree, connKey, givenUp, groupKey, kindRank, kindWords, listedApart, listKey, refKey, staleGroupLists, forgetAsked, type ListState, type Node, type TreeInput } from './explorer.ts';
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

test('a listing that is loading, failed or empty (at the top, or below it with no group answered) says so in place', () => {
  assert.deepEqual(labels(buildTree(base())[0]!.children), ['[loading]']);
  assert.deepEqual(labels(buildTree(base({ lists: { [listKey('a', [])]: { status: 'failed', error: 1 } } }))[0]!.children), ['[failed]']);
  assert.deepEqual(labels(buildTree(base({ lists: { [listKey('a', [])]: { status: 'loaded', objects: [], more: false } } }))[0]!.children), ['[empty]']);
  const emptyDb = buildTree(base({
    lists: {
      [listKey('a', [])]: { status: 'loaded', objects: [obj('blog', 'database', true)], more: false },
      [listKey('a', ['blog'])]: { status: 'loaded', objects: [], more: false },
    },
  }));
  assert.deepEqual(labels(emptyDb[0]!.children![0]!.children), ['[empty]'], 'below the top, without a kinds answer');
  const oneLevel = buildTree(base({
    conns: [{ connection: conn('a'), phase: { kind: 'open', opened: opened([{ kind: 'database', title: 't' }]) } }],
    lists: {
      [listKey('a', [])]: { status: 'loaded', objects: [obj('blog', 'database', true)], more: false },
      [listKey('a', ['blog'])]: { status: 'loaded', objects: [obj('posts', 'table'), obj('s', 'x:sequence'), obj('v', 'view')], more: false },
    },
  }));
  assert.deepEqual(labels(oneLevel[0]!.children![0]!.children), ['G:table', 'G:view', 'G:x:sequence'], 'an engine without schemas: groups right below the database');
});

test('a container below the top with no object shows its groups once the kinds answer names one: each with its 0, opening to nothing, and no "nothing here" beside them', () => {
  const at = listKey('a', ['shop', 'empty']);
  const lists = {
    [listKey('a', [])]: { status: 'loaded' as const, objects: [obj('shop', 'database', true)], more: false },
    [listKey('a', ['shop'])]: { status: 'loaded' as const, objects: [obj('empty', 'schema', true)], more: false },
    [at]: { status: 'loaded' as const, objects: [], more: false },
  };
  const answer = { kinds: [{ kind: 'table', count: 0 }, { kind: 'view', count: 0 }, { kind: 'x:materialized_view', count: 0 }, { kind: 'sequence', count: 0 }, { kind: 'function', count: 0 }], cut: false };
  const [a] = buildTree(base({ lists, kinds: { [at]: { status: 'loaded', answer } } }));
  const empty = a!.children![0]!.children![0]!.children![0]!;
  assert.equal(empty.label, 'empty');
  assert.deepEqual(labels(empty.children), ['G:table', 'G:view', 'G:x:materialized_view', 'G:sequence', 'G:function'], 'the groups in the answer’s order, and nothing else');
  for (const g of empty.children!) {
    assert.ok(g.data.t === 'group' && g.data.count === 0 && g.data.listed === 0 && g.data.path.join('/') === 'shop/empty', JSON.stringify(g.data));
    assert.equal(g.children, null, 'a group of 0 opens to nothing');
  }
  assert.deepEqual(listedApart(answer, lists[at]), [], 'nothing is listed apart where every count is 0');
  // A kind counted and listed apart (its names kept apart from the tables') still shows its own listing there.
  const counted = { kinds: [{ kind: 'table', count: 0 }, { kind: 'function', count: 2 }], cut: false };
  assert.deepEqual(listedApart(counted, lists[at]), ['function']);
  const groupLists = { [groupKey('a', ['shop', 'empty'], 'function')]: { status: 'loaded' as const, objects: [obj('f()', 'function'), obj('g()', 'function')], more: false } };
  const withOwn = buildTree(base({ lists, kinds: { [at]: { status: 'loaded', answer: counted } }, groupLists }))[0]!.children![0]!.children![0]!.children![0]!;
  assert.deepEqual(labels(withOwn.children), ['G:table', 'G:function']);
  assert.deepEqual(labels(withOwn.children![1]!.children), ['f()', 'g()']);
});

test('a container below the top with no object: the loading row while the kinds are asked for; "nothing here" when they failed, were not asked or name no kind', () => {
  const at = listKey('a', ['shop', 'empty']);
  const lists = {
    [listKey('a', [])]: { status: 'loaded' as const, objects: [obj('shop', 'database', true)], more: false },
    [listKey('a', ['shop'])]: { status: 'loaded' as const, objects: [obj('empty', 'schema', true)], more: false },
    [at]: { status: 'loaded' as const, objects: [], more: false },
  };
  const below = (kinds: TreeInput['kinds']) => labels(buildTree(base({ lists, kinds }))[0]!.children![0]!.children![0]!.children![0]!.children);
  assert.deepEqual(below({ [at]: { status: 'loading' } }), ['[loading]'], 'no "nothing here" before the groups come');
  assert.deepEqual(below({ [at]: { status: 'failed', error: 1 } }), ['[empty]'], 'the kinds failed');
  assert.deepEqual(below(undefined), ['[empty]'], 'no kinds asked (the connection does not read structure)');
  assert.deepEqual(below({}), ['[empty]'], 'no kinds answer for this container');
  assert.deepEqual(below({ [at]: { status: 'loaded', answer: { kinds: [], cut: false } } }), ['[empty]'], 'an answer that names no kind');
  // The kinds of another container say nothing of this one.
  assert.deepEqual(below({ [listKey('a', ['shop', 'other'])]: { status: 'loaded', answer: { kinds: [{ kind: 'table', count: 0 }], cut: false } } }), ['[empty]']);
});

test('a container below the top with no object keeps the kinds_cut and more rows where they apply', () => {
  const at = listKey('a', ['shop', 'empty']);
  const lists = {
    [listKey('a', [])]: { status: 'loaded' as const, objects: [obj('shop', 'database', true)], more: false },
    [listKey('a', ['shop'])]: { status: 'loaded' as const, objects: [obj('empty', 'schema', true)], more: false },
    [at]: { status: 'loaded' as const, objects: [], more: true },
  };
  const kinds = { [at]: { status: 'loaded' as const, answer: { kinds: [{ kind: 'table', count: 0 }, { kind: 'view', count: 0 }], cut: true } } };
  const empty = buildTree(base({ lists, kinds }))[0]!.children![0]!.children![0]!.children![0]!;
  assert.deepEqual(labels(empty.children), ['G:table', 'G:view', '[kinds_cut]', '[more]']);
  const notCut = buildTree(base({ lists: { ...lists, [at]: { status: 'loaded', objects: [], more: false } }, kinds: { [at]: { status: 'loaded', answer: { kinds: [{ kind: 'table', count: 0 }], cut: false } } } }))[0]!.children![0]!.children![0]!.children![0]!;
  assert.deepEqual(labels(notCut.children), ['G:table'], 'neither row where it does not apply');
});

test('a level that holds containers, with none in it, shows the group its kinds answer names (a database without schemas: Schemas, 0)', () => {
  const at = listKey('a', ['shop']);
  const lists = {
    [listKey('a', [])]: { status: 'loaded' as const, objects: [obj('shop', 'database', true)], more: false },
    [at]: { status: 'loaded' as const, objects: [], more: false },
  };
  const shop = buildTree(base({ lists, kinds: { [at]: { status: 'loaded', answer: { kinds: [{ kind: 'schema', count: 0 }], cut: false } } } }))[0]!.children![0]!;
  assert.deepEqual(labels(shop.children), ['G:schema']);
  const g = shop.children![0]!;
  assert.ok(g.data.t === 'group' && g.data.count === 0);
  assert.equal(g.children, null);
});

test('the top of a connection with nothing listed says so, whatever kinds are held', () => {
  const top = listKey('a', []);
  const t = buildTree(base({
    lists: { [top]: { status: 'loaded', objects: [], more: false } },
    kinds: { [top]: { status: 'loaded', answer: { kinds: [{ kind: 'database', count: 0 }], cut: false } } },
  }));
  assert.deepEqual(labels(t[0]!.children), ['[empty]'], 'no group of databases at the top');
  const loading = buildTree(base({ lists: { [top]: { status: 'loaded', objects: [], more: false } }, kinds: { [top]: { status: 'loading' } } }));
  assert.deepEqual(labels(loading[0]!.children), ['[empty]'], 'and no loading row for kinds the top never asks');
  const listed = buildTree(base({
    lists: { [top]: { status: 'loaded', objects: [obj('shop', 'database', true)], more: false } },
    kinds: { [top]: { status: 'loaded', answer: { kinds: [{ kind: 'database', count: 1 }], cut: true } } },
  }));
  assert.deepEqual(labels(listed[0]!.children), ['shop'], 'the databases themselves, no group and no kinds_cut row');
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
const sales = ['shop', 'sales'];
const salesAt = listKey('a', sales);
const salesTree = (over: Partial<TreeInput>): Node => buildTree(base({
  ...over,
  lists: {
    [listKey('a', [])]: { status: 'loaded', objects: [obj('shop', 'database', true)], more: false },
    [listKey('a', ['shop'])]: { status: 'loaded', objects: [obj('sales', 'schema', true)], more: false },
    ...over.lists,
  },
}))[0]!.children![0]!.children![0]!.children![0]!;
const groupOf = (n: Node, kind: string) => n.children!.find((c) => c.data.t === 'group' && c.data.kind === kind)!;
const counted = (...kc: [string, number][]) => ({ status: 'loaded' as const, answer: { kinds: kc.map(([kind, count]) => ({ kind, count })), cut: false } });
const listed = (objects: ReturnType<typeof obj>[], more = false) => ({ status: 'loaded' as const, objects, more });

test('a group’s own listing is named to drop once its container’s counts and listing agree that it is not listed apart', () => {
  const gkT = groupKey('a', sales, 'table');
  const gkF = groupKey('a', sales, 'function');
  const own = { [gkT]: listed([]), [gkF]: listed([obj('f()', 'function')]) };
  assert.deepEqual(staleGroupLists({ [salesAt]: counted(['table', 0], ['function', 3]) }, { [salesAt]: listed([]) }, own), [gkT], 'counted 0: dropped; a kind truly listed apart stays');
  assert.deepEqual(staleGroupLists({ [salesAt]: counted(['table', 1], ['function', 3]) }, { [salesAt]: listed([obj('t1', 'table')]) }, own), [gkT], 'the listing holds the kind: dropped');
  // Nothing while the counts or the listing are not both loaded.
  const answers = [{ status: 'loading' as const }, { status: 'failed' as const, error: 1 }, undefined];
  for (const k of answers) assert.deepEqual(staleGroupLists(k ? { [salesAt]: k } : {}, { [salesAt]: listed([]) }, own), [], `kinds ${k?.status ?? 'absent'}`);
  for (const l of answers) assert.deepEqual(staleGroupLists({ [salesAt]: counted(['table', 0]) }, l ? { [salesAt]: l } : {}, own), [], `listing ${l?.status ?? 'absent'}`);
  // An own listing still on its way is named as a loaded one is.
  assert.deepEqual(staleGroupLists({ [salesAt]: counted(['table', 0]) }, { [salesAt]: listed([]) }, { [gkT]: { status: 'loading' } }), [gkT]);
  // A kind on a later page of a long listing is listed apart while the pages loaded hold none of it.
  const gkV = groupKey('a', sales, 'view');
  assert.deepEqual(staleGroupLists({ [salesAt]: counted(['table', 40], ['view', 3]) }, { [salesAt]: listed([obj('t1', 'table')], true) }, { [gkV]: listed([obj('v1', 'view')]) }), []);
  const views = { [gkV]: listed([obj('v1', 'view'), obj('v2', 'view'), obj('v3', 'view')]) };
  assert.deepEqual(staleGroupLists({ [salesAt]: counted(['table', 40], ['view', 3]) }, { [salesAt]: listed([obj('t1', 'table'), obj('v1', 'view')], true) }, views), [], 'a page holds one, more pages follow: the own listing keeps the rows seen');
  assert.deepEqual(staleGroupLists({ [salesAt]: counted(['table', 40], ['view', 3]) }, { [salesAt]: listed([obj('t1', 'table'), obj('v1', 'view')], false) }, views), [gkV], 'the last page loaded: the container’s listing holds every view, and draws the group');
  assert.deepEqual(staleGroupLists({ [salesAt]: counted(['table', 40], ['view', 0]) }, { [salesAt]: listed([obj('t1', 'table')], true) }, views), [gkV], 'more pages follow, but counted 0: nothing to lose');
  assert.deepEqual(staleGroupLists({ [salesAt]: counted(['table', 40]) }, { [salesAt]: listed([obj('t1', 'table')], true) }, views), [gkV], 'more pages follow, but the answer names no view: nothing to lose');
  // Each group is judged by its own container's answers.
  const gkShop = groupKey('a', ['shop'], 'function');
  assert.deepEqual(
    staleGroupLists({ [listKey('a', ['shop'])]: counted(['schema', 1], ['function', 0]), [salesAt]: counted(['function', 3]) }, { [listKey('a', ['shop'])]: listed([obj('sales', 'schema', true)]), [salesAt]: listed([]) }, { [gkShop]: listed([]), [gkF]: listed([]) }),
    [gkShop],
  );
});

test('a group listed on its own that holds nothing and is counted 0 opens to nothing; with a count above 0 or a next page it keeps its branch', () => {
  const gkT = groupKey('a', sales, 'table');
  const at = (count: number, own: ListState) => groupOf(salesTree({ lists: { [salesAt]: listed([]) }, kinds: { [salesAt]: counted(['table', count]) }, groupLists: { [gkT]: own } }), 'table');
  const zero = at(0, listed([]));
  assert.equal(zero.children, null, 'Tables 0 with nothing under it is not expandable');
  assert.ok(zero.data.t === 'group' && zero.data.count === 0 && zero.data.listed === 0 && !zero.data.more);
  assert.deepEqual(at(3, listed([])).children, [], 'counted above 0: its own (empty) branch');
  assert.deepEqual(labels(at(0, listed([], true)).children), ['[more]'], 'a next page to ask');
  assert.deepEqual(labels(at(0, { status: 'loading' }).children), ['[loading]']);
});

test('a table dropped, its listing answered before the new counts: the own listing asked meanwhile is dropped once they agree, Tables 0 opens to nothing, and nothing is asked again; the mirror for a first table made', () => {
  const gkT = groupKey('a', sales, 'table');
  // The listing answered [] while the counts still say 1: the tables are listed apart, and asked.
  assert.deepEqual(listedApart(counted(['table', 1]).answer, listed([])), ['table']);
  let own: Record<string, ListState> = { [gkT]: { status: 'loading' } };
  assert.deepEqual(staleGroupLists({ [salesAt]: counted(['table', 1]) }, { [salesAt]: listed([]) }, own), [], 'not dropped while still listed apart');
  own = { [gkT]: listed([]) };
  // The new counts come: before the drop runs, the group opens to nothing already.
  const kinds = { [salesAt]: counted(['table', 0]) };
  assert.equal(groupOf(salesTree({ lists: { [salesAt]: listed([]) }, kinds, groupLists: own }), 'table').children, null);
  const stale = staleGroupLists(kinds, { [salesAt]: listed([]) }, own);
  assert.deepEqual(stale, [gkT]);
  const after = Object.fromEntries(Object.entries(own).filter(([k]) => !stale.includes(k)));
  assert.equal(groupOf(salesTree({ lists: { [salesAt]: listed([]) }, kinds, groupLists: after }), 'table').children, null);
  assert.deepEqual(listedApart(kinds[salesAt]!.answer, listed([])), [], 'not asked again');
  // The mirror: the first table made, its counts answered before the new listing.
  assert.deepEqual(listedApart(counted(['table', 1]).answer, listed([])), ['table']);
  const made = listed([obj('dz_first', 'table')]);
  assert.deepEqual(staleGroupLists({ [salesAt]: counted(['table', 1]) }, { [salesAt]: made }, { [gkT]: listed([obj('dz_first', 'table')]) }), [gkT], 'the listing holds it: dropped');
  assert.deepEqual(labels(groupOf(salesTree({ lists: { [salesAt]: made }, kinds: { [salesAt]: counted(['table', 1]) } }), 'table').children), ['dz_first'], 'then drawn from the container’s listing');
});

test('a dropped listing’s request counter moves on, so that an answer still on its way is not taken and a new request never takes its number', () => {
  const gk = groupKey('a', sales, 'table');
  const asked = new Map<string, number>([[gk, 1], ['other', 4]]);
  const onItsWay = asked.get(gk)!; // the number the request still on its way was sent with
  forgetAsked(asked, [gk]);
  assert.notEqual(asked.get(gk), onItsWay, 'its late answer is no longer the latest');
  const next = (asked.get(gk) ?? 0) + 1; // as the next request of that listing counts (screens/Explorer.tsx, loadGroup)
  assert.notEqual(next, onItsWay, 'a new request does not take its number');
  assert.equal(asked.get('other'), 4, 'nothing else moves');
  const fresh = new Map<string, number>();
  forgetAsked(fresh, [gk]);
  assert.equal(fresh.get(gk), 1, 'one never asked counts on from nothing');
});
