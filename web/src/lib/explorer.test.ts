import assert from 'node:assert/strict';
import { test } from 'node:test';

import { buildTree, connKey, kindRank, kindWords, listKey, refKey, type Node, type TreeInput } from './explorer.ts';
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
  assert.equal(shop.children![0]!.data.t === 'group' && shop.children![0]!.data.count, 2);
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
