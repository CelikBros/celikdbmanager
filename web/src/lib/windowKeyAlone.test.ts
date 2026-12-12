import assert from 'node:assert/strict';
import { test } from 'node:test';

import { cameFromDoor, dropKey, hasKey, hasStart, panelWayDecided, restoredFromCache, startHeaders, takeStart } from './windowKey.ts';

// The stand-alone way and the back/forward cache, in a module of its own:
// lib/windowKey.ts keeps its state for the page's life, and no key is ever
// taken here. The tests run in order: the last one decides the panel way.

const CODE = 'Ab3_-cdEfGh1234567890abcdefghijklmnopqrstuv';

test('a stand-alone page opened with a crafted start code is left as it is when the browser restores it', () => {
  const replaced: string[] = [];
  takeStart({ href: `http://127.0.0.1:8080/#s=${CODE}`, hash: `#s=${CODE}`, origin: 'http://127.0.0.1:8080' }, (a) => replaced.push(a));
  assert.deepEqual(replaced, ['/'], 'the code left the address');
  assert.equal(hasStart(), true);
  assert.equal(cameFromDoor(), true);
  // The first answer was the stand-alone program's own (unmarked): the page drops the code and goes on stand-alone.
  dropKey();
  assert.equal(hasKey(), false);
  assert.deepEqual(startHeaders(), {});
  let ended = 0;
  assert.equal(restoredFromCache(true, () => void ended++), false, 'no panel way was decided: the page stays');
  assert.equal(ended, 0, 'and nothing is sent');
  assert.equal(restoredFromCache(false, () => void ended++), false);
});

test('once the panel way is decided (the start held, no key yet), a restored page leaves; with no key, nothing is sent', () => {
  takeStart({ href: `http://127.0.0.1:8080/#s=${CODE}`, hash: `#s=${CODE}`, origin: 'http://127.0.0.1:8080' }, () => undefined);
  panelWayDecided();
  let ended = 0;
  assert.equal(restoredFromCache(false, () => void ended++), false, 'loaded anew');
  assert.equal(hasStart(), true);
  assert.equal(restoredFromCache(true, () => void ended++), true);
  assert.equal(ended, 0, 'no key: no end to send');
  assert.equal(hasStart(), false, 'the code went');
});
