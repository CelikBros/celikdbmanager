import assert from 'node:assert/strict';
import { test } from 'node:test';

import {
  cameFromDoor,
  dropKey,
  END_ROUTE,
  endBeacon,
  hasKey,
  hasStart,
  restoredFromCache,
  setKey,
  START_HEADER,
  startAnswered,
  startArrived,
  startFromFragment,
  startHeaders,
  takeStart,
  windowHeaders,
  withoutFragment,
  WINDOW_HEADER,
} from './windowKey.ts';

const CODE = 'Ab3_-cdEfGh1234567890abcdefghijklmnopqrstuv';
const KEY = 'Zy9_-kEyKeY0987654321zyxwvutsrqponmlkjihgfe';
const ORIGIN = 'http://127.0.0.1:8490';

function place(path: string) {
  const u = new URL(path, ORIGIN);
  return { href: u.href, hash: u.hash, origin: u.origin };
}

test('the start code is read from the fragment, and only a usable one; a key in the address is not read at all', () => {
  assert.equal(startFromFragment(`#s=${CODE}`), CODE);
  assert.equal(startFromFragment(`#x=1&s=${CODE}`), CODE);
  for (const bad of ['', '#', '#s=', '#s=short', `#s=${CODE}%3Cb%3E`, `#s=${CODE}.x`, `s=${CODE}`, `#s=${'a'.repeat(129)}`, `#k=${CODE}`]) {
    assert.equal(startFromFragment(bad), null, bad);
  }
  // The old way, a key in the address, opens nothing and changes nothing.
  const replaced: string[] = [];
  takeStart(place(`/#k=${KEY}`), (a: string) => replaced.push(a));
  assert.deepEqual(replaced, []);
  assert.equal(hasStart(), false);
  assert.equal(hasKey(), false);
  assert.deepEqual(windowHeaders('/api/v1/state'), {});
});

test('taking the code removes the fragment from the address at once, keeping the path and the query', () => {
  const replaced: string[] = [];
  takeStart(place(`/databases/x?y=1#s=${CODE}`), (a: string) => replaced.push(a));
  assert.deepEqual(replaced, ['/databases/x?y=1']);
  assert.equal(hasStart(), true);
  assert.equal(cameFromDoor(), true);
  assert.equal(withoutFragment(`${ORIGIN}/#s=${CODE}`), '/');
  dropKey();
  assert.equal(hasStart(), false);

  // A fragment that names an unusable code leaves the address too, and gives no code.
  const again: string[] = [];
  takeStart(place('/#s=<script>'), (a: string) => again.push(a));
  assert.deepEqual(again, ['/']);
  assert.equal(hasStart(), false);

  // No code in the fragment: nothing changes.
  const none: string[] = [];
  takeStart(place('/#section'), (a: string) => none.push(a));
  takeStart(place('/'), (a: string) => none.push(a));
  assert.deepEqual(none, []);
  assert.equal(hasStart(), false);
});

test('the code goes only as X-CDM-Start of the start request, once; the key only from the start\'s answer', () => {
  takeStart(place(`/#s=${CODE}`), () => undefined);
  assert.deepEqual(startHeaders(), { [START_HEADER]: CODE });
  assert.deepEqual(windowHeaders('/api/v1/state'), {}, 'no key before the start');
  assert.deepEqual(windowHeaders('/.celikpanel/start'), {});
  // A passing answer at the start keeps the code: Try again sends the same one.
  startAnswered(true);
  assert.deepEqual(startHeaders(), { [START_HEADER]: CODE }, 'held: the same code again');
  startAnswered(true);
  assert.deepEqual(startHeaders(), { [START_HEADER]: CODE });
  // Any other answer spends it.
  startAnswered(false);
  assert.deepEqual(startHeaders(), {}, 'a spent code goes nowhere');
  assert.equal(hasStart(), false);
  for (const bad of [null, 7, '', 'short', `${KEY}<`, 'a'.repeat(129), { window: KEY }]) {
    assert.equal(setKey(bad), false, JSON.stringify(bad));
  }
  assert.equal(hasKey(), false);
  assert.equal(setKey(KEY), true);
  assert.equal(hasKey(), true);
  dropKey();
});

test('the key goes only as X-CDM-Window to the page\'s own /api/v1/ and /.celikpanel/', () => {
  takeStart(place(`/#s=${CODE}`), () => undefined);
  setKey(KEY);
  assert.deepEqual(windowHeaders('/api/v1/state'), { [WINDOW_HEADER]: KEY });
  assert.deepEqual(windowHeaders('/.celikpanel/state'), { [WINDOW_HEADER]: KEY });
  assert.deepEqual(windowHeaders(`${ORIGIN}/api/v1/connections`), { [WINDOW_HEADER]: KEY });
  for (const other of ['/', '/assets/app.js', '/apix/v1/state', '/api/v2/state', '/look.js', 'http://127.0.0.1:8491/api/v1/state', 'https://elsewhere.example/api/v1/state', '//elsewhere.example/api/v1/state', 'http://[::1/api']) {
    assert.deepEqual(windowHeaders(other), {}, other);
  }
  dropKey();
  assert.equal(hasKey(), false);
  assert.equal(hasStart(), false);
  assert.deepEqual(windowHeaders('/api/v1/state'), {}, 'a dropped key is sent nowhere');
});

test('the end beacon: the key as the form k=<key> to the end route, once, and the key is forgotten once the browser took it', () => {
  const sent: Array<{ address: string; body: string; type: string }> = [];
  const send = (address: string, body: URLSearchParams) => {
    sent.push({ address, body: body.toString(), type: new Request('http://x/', { method: 'POST', body }).headers.get('Content-Type') ?? '' });
    return true;
  };
  endBeacon(send);
  assert.deepEqual(sent, [], 'no key: nothing is sent');
  takeStart(place(`/#s=${CODE}`), () => undefined);
  startAnswered(false);
  setKey(KEY);
  endBeacon(send);
  endBeacon(send);
  assert.deepEqual(sent, [{ address: END_ROUTE, body: `k=${KEY}`, type: 'application/x-www-form-urlencoded;charset=UTF-8' }]);
  assert.equal(END_ROUTE, '/.celikpanel/end');
  assert.equal(hasKey(), false);
  // A beacon the browser refuses (false, or thrown) keeps the key, for the end on a restore.
  setKey(KEY);
  let refused = 0;
  endBeacon(() => {
    refused++;
    return false;
  });
  assert.equal(hasKey(), true, 'refused with false: the key is kept');
  endBeacon(() => {
    refused++;
    throw new TypeError('refused');
  });
  assert.equal(hasKey(), true, 'refused with an error: the key is kept');
  assert.equal(refused, 2);
  // Taken at the next try: forgotten.
  endBeacon(send);
  assert.equal(hasKey(), false);
  assert.equal(sent.length, 2);
});

test('a page of the panel way the browser restored as it was (pageshow, persisted): a key still held ends the window first, then code and key go and the page leaves; a page loaded anew stays', () => {
  // The stand-alone way's side is held in windowKeyAlone.test.ts: this
  // module's state lives as long as the page, and here a key was taken.
  takeStart(place(`/#s=${CODE}`), () => undefined);
  setKey(KEY);
  const ends: Array<Record<string, string>> = [];
  const end = () => void ends.push(windowHeaders(END_ROUTE));
  assert.equal(restoredFromCache(false, end), false, 'loaded anew');
  assert.equal(hasKey(), true);
  assert.equal(hasStart(), true);
  assert.deepEqual(ends, []);
  // The beacon was refused: the key is still held, and the end goes with it before it is dropped.
  endBeacon(() => false);
  assert.equal(restoredFromCache(true, end), true, 'restored: it leaves');
  assert.deepEqual(ends, [{ [WINDOW_HEADER]: KEY }], 'the end, with the key in its header');
  assert.equal(hasKey(), false);
  assert.equal(hasStart(), false);
  assert.deepEqual(windowHeaders('/api/v1/state'), {});
  // The beacon was taken: nothing is held, nothing more is sent, and the page still leaves.
  setKey(KEY);
  endBeacon(() => true);
  assert.equal(restoredFromCache(true, end), true);
  assert.equal(ends.length, 1, 'no second end');
  // An end that throws still leaves, and drops the key.
  setKey(KEY);
  assert.equal(
    restoredFromCache(true, () => {
      throw new TypeError('refused');
    }),
    true,
  );
  assert.equal(hasKey(), false);
});

test('a start code arriving in a live page (hashchange) leaves the address at once and is neither traded nor kept', () => {
  takeStart(place('/'), () => undefined);
  setKey(KEY);
  const replaced: string[] = [];
  assert.equal(startArrived(place(`/x?y=1#s=${CODE}`), (a: string) => replaced.push(a)), true);
  assert.deepEqual(replaced, ['/x?y=1'], 'the fragment left the address, the path and query kept');
  assert.equal(hasStart(), false, 'not kept');
  assert.deepEqual(startHeaders(), {}, 'never traded');
  assert.deepEqual(windowHeaders('/api/v1/state'), { [WINDOW_HEADER]: KEY }, 'the window the page holds is untouched');
  // Unusable or encoded names of s leave too; other fragments stay.
  assert.equal(startArrived(place('/#s=<b>'), (a: string) => replaced.push(a)), true);
  assert.equal(startArrived(place(`/#%73=${CODE}`), (a: string) => replaced.push(a)), true, 'an encoded name is s');
  assert.equal(startArrived(place('/#main'), (a: string) => replaced.push(a)), false);
  assert.equal(startArrived(place('/'), (a: string) => replaced.push(a)), false);
  assert.deepEqual(replaced, ['/x?y=1', '/', '/']);
  assert.equal(hasStart(), false);
  dropKey();
});
