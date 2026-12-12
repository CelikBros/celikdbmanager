import assert from 'node:assert/strict';
import { test } from 'node:test';

import { DOOR_BACK, DOOR_ENDED, doorSentence, doorWords, endedAddress, heldAfter, isEndedAddress, readDoorAnswer, type Held } from './door.ts';
import { decideWay, firstAddress, readPanel } from './way.ts';

const marked = (extra: Record<string, string> = {}) => new Headers({ 'X-CelikPanel-Door': '1', ...extra });
const err = (code: unknown) => ({ error: { code } });
const said = (code: string, message = `en ${code}`, messageTr = `tr ${code}`) => ({
  error: { code, kind: 'unknown', who: 'nobody', next: 'wait', message, message_tr: messageTr },
});

test('only a marked answer is the door\'s', () => {
  assert.deepEqual(readDoorAnswer(401, new Headers(), err('DBM_ENDED_IDLE')), { kind: 'program' }, 'the program\'s answer copying a door code');
  assert.deepEqual(readDoorAnswer(401, new Headers({ 'X-CelikPanel-Door': 'true' }), err('DBM_ENDED_IDLE')), { kind: 'program' }, 'a mark that is not 1');
  assert.deepEqual(readDoorAnswer(503, new Headers({ 'Retry-After': '5' }), said('DBM_BUSY')), { kind: 'program' }, 'an unmarked 503');
  assert.deepEqual(readDoorAnswer(200, marked(), {}), { kind: 'door' });
  assert.deepEqual(readDoorAnswer(204, marked(), null), { kind: 'door' });
  assert.deepEqual(readDoorAnswer(303, marked(), null), { kind: 'door' });
});

// Every answer the door writes (its table, 11 December 2026): the passing
// codes with their one status, and every code that ends with the statuses the
// door sends it with. The status and Retry-After decide; the code only goes
// into the address of the door's page.
const PASSING_503 = ['DBM_BUSY', 'DBM_BUSY_OTHERS', 'DBM_START_UNKNOWN', 'DBM_CHECK_UNAVAILABLE', 'DBM_NOT_ANSWERING', 'DBM_BAD_ANSWER', 'DBM_NOT_AVAILABLE', 'DBM_DOOR_FAULT'];
const ENDS: Array<[number, string]> = [
  [400, 'DBM_UPGRADE'],
  [401, 'DBM_OPEN_AGAIN'],
  [401, 'DBM_ENDED_IDLE'],
  [401, 'DBM_ENDED_SIGNED_OUT'],
  [401, 'DBM_ENDED_NO_PANEL_COOKIE'],
  [403, 'DBM_ENDED_OTHER_SIGNIN'],
  [403, 'DBM_ENDED_ADDRESS'],
  [403, 'DBM_OPEN_AGAIN'],
  [403, 'DBM_CROSS_SITE'],
  [403, 'DBM_SERVICE_WORKER'],
  [403, 'DBM_ENDED_REFUSED'],
  [403, 'DBM_ENDED_LICENCE'],
  [403, 'DBM_ENDED_SUSPENDED'],
  [403, 'DBM_ENDED_TOOL_CHANGING'],
  [403, 'DBM_ENDED_TEAM_MEMBER'],
  [403, 'DBM_ENDED_ADDRESS_LIST'],
  [404, 'DBM_NOT_FOUND'],
  [404, 'DBM_PRESENCE'],
  [405, 'DBM_METHOD'],
  [409, 'DBM_DID_NOT_START'],
  [409, 'DBM_ENDED_WHILE_OPENING'],
  [410, 'DBM_OPEN_AGAIN'],
  [410, 'DBM_ENDED_REPLACED'],
  [410, 'DBM_ENDED_OLDEST'],
  [410, 'DBM_ENDED_PANEL_RESTARTED'],
  [410, 'DBM_ENDED_NOT_REACHABLE'],
  [410, 'DBM_ENDED_STOPPED'],
  [413, 'DBM_ENDED_TOO_LARGE'],
  [500, 'DBM_INTERNAL'],
  [502, 'DBM_BAD_ANSWER'],
  [503, 'DBM_NOT_ANSWERING'],
  [504, 'DBM_NOT_ANSWERING'],
];

test('the passing answers keep the page, with the door\'s sentence', () => {
  for (const code of PASSING_503) {
    assert.deepEqual(readDoorAnswer(503, marked({ 'Retry-After': '5' }), said(code)), { kind: 'hold', words: { en: `en ${code}`, tr: `tr ${code}` } }, code);
  }
  for (const ra of ['60', '2']) {
    assert.deepEqual(readDoorAnswer(429, marked({ 'Retry-After': ra }), said('DBM_TOO_MANY')), { kind: 'hold', words: { en: 'en DBM_TOO_MANY', tr: 'tr DBM_TOO_MANY' } });
  }
  // The status decides, not the code: a 429 without Retry-After is passing too.
  assert.deepEqual(readDoorAnswer(429, marked(), null), { kind: 'hold', words: null });
  assert.deepEqual(readDoorAnswer(429, new Headers(), err('too_many_answers')), { kind: 'program' }, 'the program\'s own 429');
});

test('every other marked error is over: the page leaves for the door\'s page with its code', () => {
  for (const [status, code] of ENDS) {
    assert.deepEqual(readDoorAnswer(status, marked(), said(code)), { kind: 'leave', to: `${DOOR_ENDED}?c=${code}` }, `${status} ${code}`);
    // Retry-After changes nothing but on a 503.
    if (status !== 503) assert.equal(readDoorAnswer(status, marked({ 'Retry-After': '5' }), said(code)).kind, 'leave', `${status} ${code} with Retry-After`);
  }
  // A 503 without Retry-After is over; with it, passing.
  assert.equal(readDoorAnswer(503, marked(), said('DBM_BUSY')).kind, 'leave');
  // The 421 for another host is plain text: the door's page without a code.
  assert.deepEqual(readDoorAnswer(421, marked(), null), { kind: 'leave', to: DOOR_ENDED });
});

test('the code goes into the address only when it is one', () => {
  for (const body of [err('idle'), err('A-B'), err('A B'), err('A'.repeat(65)), err(7), err(''), { error: 'IDLE' }, { code: 'IDLE' }, null, 'IDLE', err('IDLE&x=1'), err('<b>'), { error: [] }]) {
    assert.deepEqual(readDoorAnswer(401, marked(), body), { kind: 'leave', to: DOOR_ENDED }, JSON.stringify(body));
  }
  assert.equal(endedAddress(err('A'.repeat(64))), `${DOOR_ENDED}?c=${'A'.repeat(64)}`);
});

test('the door\'s sentence is taken as text, in the person\'s language, and only when given', () => {
  const words = doorWords(said('DBM_BUSY', 'The panel is busy <b>now</b>.', 'Panel şu anda meşgul.'));
  assert.deepEqual(words, { en: 'The panel is busy <b>now</b>.', tr: 'Panel şu anda meşgul.' });
  assert.equal(doorSentence(words, 'tr'), 'Panel şu anda meşgul.');
  assert.equal(doorSentence(words, 'en'), 'The panel is busy <b>now</b>.', 'as text: the screens show it as text content');
  // A language the body does not give: '' (the page's own sentence then).
  const enOnly = doorWords(said('DBM_BUSY', 'Busy.', ''));
  assert.deepEqual(enOnly, { en: 'Busy.', tr: '' });
  assert.equal(doorSentence(enOnly, 'tr'), '');
  for (const body of [err('DBM_BUSY'), said('DBM_BUSY', '', ' '), said('DBM_BUSY', 'x'.repeat(601), ''), { error: { message: 7, message_tr: null } }, null, 'Busy']) {
    assert.equal(doorWords(body), null, JSON.stringify(body));
  }
  assert.equal(doorSentence(null, 'en'), '');
});

test('the addresses the page may leave for are only the door\'s pages', () => {
  assert.ok(isEndedAddress(DOOR_ENDED));
  assert.ok(isEndedAddress(`${DOOR_ENDED}?c=DBM_ENDED_IDLE`));
  for (const bad of ['/', `${DOOR_ENDED}?c=idle`, `${DOOR_ENDED}?c=`, `${DOOR_ENDED}?c=A&b=1`, 'https://elsewhere.example/.celikpanel/ended', DOOR_BACK, `${DOOR_ENDED}x`]) {
    assert.ok(!isEndedAddress(bad), bad);
  }
});

test('the way is learnt from the first answer', () => {
  assert.equal(firstAddress(true), '/.celikpanel/start');
  assert.equal(firstAddress(false), '/api/v1/state');
  assert.deepEqual(decideWay(true, 'marked'), { way: 'panel', dropKey: false });
  assert.deepEqual(decideWay(true, 'unmarked'), { way: 'standalone', dropKey: true }, 'no door: the start code is dropped');
  assert.deepEqual(decideWay(false, 'marked'), { way: 'no_window' }, 'a door with no window: its page');
  assert.deepEqual(decideWay(false, 'unmarked'), { way: 'standalone', dropKey: false });
  assert.deepEqual(decideWay(true, 'none'), { way: 'undecided' });
  assert.deepEqual(decideWay(false, 'none'), { way: 'undecided' });
});

test('the panel part of the program\'s state answer', () => {
  const s = (panel: unknown, signedIn = true) => ({ product: 'P', signed_in: signedIn, panel });
  assert.deepEqual(readPanel(s({ language: 'tr', databases: ['shop', '', 3, 'blog'], connections: 1 })), { language: 'tr', databases: ['shop', 'blog'], connections: 1 });
  assert.deepEqual(readPanel(s({ language: 'de' })), { language: null, databases: [], connections: null });
  for (const n of [0, -1, 1.5, '1', null]) assert.equal(readPanel(s({ connections: n }))?.connections, null, String(n));
  assert.equal(readPanel(s({}, false)), null, 'no live sign-in');
  assert.equal(readPanel({ product: 'P', signed_in: true }), null, 'not the panel way\'s answer');
  assert.equal(readPanel(s([])), null);
  assert.equal(readPanel(null), null);
});

test('the notice that the panel cannot pass requests on goes once a request sent after it passes the door, and only then', () => {
  const words = { en: 'Busy now.', tr: 'Şu an meşgul.' };
  const hold = { kind: 'hold', words } as const;
  // Request 3 is held while 1 to 4 have been sent: the notice counts from 4.
  let h: Held | null = heldAfter(null, hold, 3, 4);
  assert.deepEqual(h, { words, after: 4 });
  // Requests sent before the hold say nothing of the door afterwards, whatever they answer.
  assert.equal(heldAfter(h, { kind: 'program' }, 4, 5), h);
  assert.equal(heldAfter(h, { kind: 'door' }, 1, 5), h);
  // The end of the window keeps it (the page leaves); a later hold renews it, with its own words.
  assert.equal(heldAfter(h, { kind: 'leave', to: DOOR_ENDED }, 6, 6), h);
  h = heldAfter(h, { kind: 'hold', words: null }, 5, 6);
  assert.deepEqual(h, { words: null, after: 6 });
  assert.equal(heldAfter(h, { kind: 'program' }, 6, 7), h, 'sent before the last hold');
  // A request sent after it, which the door passed on, takes it away: the program's answer, whatever its status, or the door's own that is no error.
  assert.equal(heldAfter(h, { kind: 'program' }, 7, 7), null);
  assert.equal(heldAfter(h, { kind: 'door' }, 7, 9), null);
  // Nothing held stays nothing held.
  assert.equal(heldAfter(null, { kind: 'program' }, 1, 1), null);
  assert.equal(heldAfter(null, { kind: 'leave', to: DOOR_ENDED }, 1, 1), null);
});
