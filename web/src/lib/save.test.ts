import assert from 'node:assert/strict';
import { test } from 'node:test';

import { KEEP_MS, saveBlob } from './save.ts';

test('a fetched file is saved through the hidden link, and its address is given back later', () => {
  const made: Blob[] = [];
  const revoked: string[] = [];
  const timers: Array<{ fn: () => void; ms: number }> = [];
  const attrs = new Set<string>(['href']);
  let clicks = 0;
  const link = {
    download: '',
    href: '',
    click: () => {
      clicks++;
    },
    removeAttribute: (name: string) => void attrs.delete(name),
  } as unknown as HTMLAnchorElement;
  const blob = new Blob(['CREATE TABLE t (a int);']);
  saveBlob(link, blob, 'export-0123456789ab.sql', {
    createObjectURL: (b) => {
      made.push(b);
      return 'blob:own/1';
    },
    revokeObjectURL: (u) => void revoked.push(u),
  }, { setTimeout: (fn, ms) => timers.push({ fn, ms }) });
  assert.equal(made[0], blob, 'the address is made of the fetched bytes');
  assert.equal(link.download, 'export-0123456789ab.sql');
  assert.equal(link.href, 'blob:own/1');
  assert.equal(clicks, 1);
  assert.deepEqual(revoked, [], 'kept while the browser takes it');
  assert.equal(timers.length, 1);
  assert.equal(timers[0]!.ms, KEEP_MS);
  timers[0]!.fn();
  assert.deepEqual(revoked, ['blob:own/1']);
  assert.ok(!attrs.has('href'), 'the link points nowhere afterwards');
});
