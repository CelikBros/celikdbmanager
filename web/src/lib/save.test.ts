import assert from 'node:assert/strict';
import { test } from 'node:test';

import { FALLBACK_GZIP_NAME, FALLBACK_NAME, fallbackName, KEEP_MS, saveBlob, saveExport } from './save.ts';
import { jobPath } from './transfer.ts';

function fakeLink() {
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
  return { link, attrs, clicks: () => clicks };
}

const urls = { createObjectURL: () => 'blob:own/1', revokeObjectURL: () => {} };
const timers = { setTimeout: () => 0 };

test('a fetched file is saved through the hidden link, and its address is given back later', () => {
  const made: Blob[] = [];
  const revoked: string[] = [];
  const later: Array<{ fn: () => void; ms: number }> = [];
  const { link, attrs, clicks } = fakeLink();
  const blob = new Blob(['CREATE TABLE t (a int);']);
  saveBlob(link, blob, 'export-0123456789ab.sql', {
    createObjectURL: (b) => {
      made.push(b);
      return 'blob:own/1';
    },
    revokeObjectURL: (u) => void revoked.push(u),
  }, { setTimeout: (fn, ms) => later.push({ fn, ms }) });
  assert.equal(made[0], blob, 'the address is made of the fetched bytes');
  assert.equal(link.download, 'export-0123456789ab.sql');
  assert.equal(link.href, 'blob:own/1');
  assert.equal(clicks(), 1);
  assert.deepEqual(revoked, [], 'kept while the browser takes it');
  assert.equal(later.length, 1);
  assert.equal(later[0]!.ms, KEEP_MS);
  later[0]!.fn();
  assert.deepEqual(revoked, ['blob:own/1']);
  assert.ok(!attrs.has('href'), 'the link points nowhere afterwards');
});

test('an export is saved under the name the answer offers; without one, the job’s own name through the same rule, else a plain name', async () => {
  const blob = new Blob(['x']);
  const asked: Array<{ path: string; signal: AbortSignal }> = [];
  const get = (name: string) => async (path: string, signal: AbortSignal) => {
    asked.push({ path, signal });
    return { blob, name };
  };
  const stop = new AbortController();
  const job = (name: string, compressed = false) => ({ id: 'a'.repeat(32), compress: compressed, file: { name, size: 1, sha256: '', compressed } });

  const offered = fakeLink();
  assert.equal(await saveExport(get('export-0123456789ab.sql'), offered.link, job('other.sql'), stop.signal, urls, timers), 'export-0123456789ab.sql');
  assert.equal(offered.link.download, 'export-0123456789ab.sql');
  assert.equal(asked[0]!.path, jobPath('a'.repeat(32), '/file'));
  assert.equal(asked[0]!.signal, stop.signal, 'the fetch is stoppable by the caller’s signal');

  const own = fakeLink();
  await saveExport(get(''), own.link, job('export-fedcba987654.sql'), stop.signal, urls, timers);
  assert.equal(own.link.download, 'export-fedcba987654.sql', 'the job’s own name when it keeps to the rule');

  for (const bad of ['../../evil.sql', 'a b.sql', 'name"with.sql', 'x/y.sql', '', '.', '..', '.hidden.sql', '-x.sql']) {
    const l = fakeLink();
    await saveExport(get(''), l.link, job(bad), stop.signal, urls, timers);
    assert.equal(l.link.download, FALLBACK_NAME, `the job’s name ${JSON.stringify(bad)} is not taken`);
  }
  const none = fakeLink();
  await saveExport(get(''), none.link, { id: 'b'.repeat(32), compress: false, file: null }, stop.signal, urls, timers);
  assert.equal(none.link.download, FALLBACK_NAME);
});

test('the page’s own name for an export’s file is true to its bytes: a compressed file is saved as one', async () => {
  const blob = new Blob(['x']);
  const get = async () => ({ blob, name: '' });
  const stop = new AbortController();
  assert.equal(FALLBACK_GZIP_NAME, 'export.sql.gz');
  for (const bad of ['', '../x.sql.gz', '.']) {
    const l = fakeLink();
    const saved = await saveExport(get, l.link, { id: 'c'.repeat(32), compress: true, file: { name: bad, size: 1, sha256: '', compressed: true } }, stop.signal, urls, timers);
    assert.equal(saved, FALLBACK_GZIP_NAME, `a compressed file whose name ${JSON.stringify(bad)} is not taken`);
    assert.equal(l.link.download, FALLBACK_GZIP_NAME);
  }
  // The file's own word decides; the export's choice only where there is no file.
  assert.equal(fallbackName({ compress: false, file: { name: '', size: 1, sha256: '', compressed: true } }), FALLBACK_GZIP_NAME);
  assert.equal(fallbackName({ compress: true, file: { name: '', size: 1, sha256: '', compressed: false } }), FALLBACK_NAME);
  assert.equal(fallbackName({ compress: true, file: null }), FALLBACK_GZIP_NAME);
  assert.equal(fallbackName({ compress: false, file: null }), FALLBACK_NAME);
});
