import assert from 'node:assert/strict';
import { test } from 'node:test';

import { treeKey, typeAhead, visibleRows, type TreeNode } from './treeModel.ts';

const n = (key: string, children: TreeNode<null>[] | null = null, status = false): TreeNode<null> => ({ key, label: key, children, status, data: null });

const tree = [
  n('shop', [n('Schemas', [n('public', [n('Tables', [n('orders', []), n('customers', []), n('carts', [])]), n('Views', [n('order_view')])]), n('sales', [n('Loading', null, true)])])]),
  n('blog', []),
];

const keys = (rows: { node: { key: string } }[]) => rows.map((r) => r.node.key);

test('only open nodes show their children, with depth, parent and place among siblings', () => {
  const open = new Set(['shop', 'Schemas']);
  const rows = visibleRows(tree, (x) => open.has(x.key));
  assert.deepEqual(keys(rows), ['shop', 'Schemas', 'public', 'sales', 'blog']);
  const pub = rows.find((r) => r.node.key === 'public')!;
  assert.deepEqual([pub.depth, pub.parent, pub.pos, pub.size, pub.expanded], [2, 'Schemas', 1, 2, false]);
  assert.equal(rows.find((r) => r.node.key === 'blog')!.pos, 2);
});

test('the search keeps matches and the way to them, opened; status rows only under a match', () => {
  const rows = visibleRows(tree, () => false, 'ORD');
  assert.deepEqual(keys(rows), ['shop', 'Schemas', 'public', 'Tables', 'orders', 'Views', 'order_view']);
  assert.ok(rows.filter((r) => r.node.key !== 'orders' && r.node.key !== 'order_view').every((r) => r.expanded));
  assert.deepEqual(keys(visibleRows(tree, () => false, 'sales')), ['shop', 'Schemas', 'sales']);
  assert.deepEqual(keys(visibleRows(tree, (x) => x.key === 'sales', 'sales')), ['shop', 'Schemas', 'sales', 'Loading'], 'an open match shows its status row');
  assert.deepEqual(keys(visibleRows(tree, () => true, 'loading')), [], 'a status row is never matched');
  assert.deepEqual(keys(visibleRows(tree, () => false, '  ')), ['shop', 'blog'], 'blank search: the tree as it is');
  assert.deepEqual(keys(visibleRows([n('İstanbul')], () => false, 'istanbul', 'tr')), ['İstanbul'], 'letter case in the chosen language');
});

test('the keys move as a tree does', () => {
  const open = new Set(['shop', 'Schemas', 'public']);
  const rows = visibleRows(tree, (x) => open.has(x.key));
  assert.deepEqual(treeKey(rows, 'shop', 'ArrowDown'), { kind: 'focus', key: 'Schemas' });
  assert.deepEqual(treeKey(rows, 'Schemas', 'ArrowUp'), { kind: 'focus', key: 'shop' });
  assert.equal(treeKey(rows, 'shop', 'ArrowUp'), null);
  assert.deepEqual(treeKey(rows, 'public', 'ArrowRight'), { kind: 'focus', key: 'Tables' }, 'open: to the first child');
  assert.deepEqual(treeKey(rows, 'Tables', 'ArrowRight'), { kind: 'expand', key: 'Tables' }, 'closed: opens');
  assert.deepEqual(treeKey(rows, 'public', 'ArrowLeft'), { kind: 'collapse', key: 'public' });
  assert.deepEqual(treeKey(rows, 'Tables', 'ArrowLeft'), { kind: 'focus', key: 'public' }, 'closed: to the parent');
  assert.deepEqual(treeKey(rows, 'sales', 'Home'), { kind: 'focus', key: 'shop' });
  assert.deepEqual(treeKey(rows, 'shop', 'End'), { kind: 'focus', key: 'blog' });
  assert.deepEqual(treeKey(rows, 'blog', 'Enter'), { kind: 'activate', key: 'blog' });
  assert.equal(treeKey(rows, 'shop', 'x'), null);
  const leaf = visibleRows([n('a', [n('b')])], () => true);
  assert.equal(treeKey(leaf, 'b', 'ArrowRight'), null, 'a leaf does not open');
});

test('type-ahead finds the next row that starts with what was typed', () => {
  const open = new Set(['shop', 'Schemas', 'public', 'Tables']);
  const rows = visibleRows(tree, (x) => open.has(x.key));
  assert.equal(typeAhead(rows, 'shop', 'c'), 'customers');
  assert.equal(typeAhead(rows, 'customers', 'c'), 'carts', 'the same letter again moves on');
  assert.equal(typeAhead(rows, 'carts', 'c'), 'customers', 'and goes round');
  assert.equal(typeAhead(rows, 'shop', 'ca'), 'carts');
  assert.equal(typeAhead(rows, 'orders', 'or'), 'orders', 'a longer text keeps a row that still matches');
  assert.equal(typeAhead(rows, 'shop', 'zz'), null);
  assert.equal(typeAhead(rows, 'shop', ''), null);
});
