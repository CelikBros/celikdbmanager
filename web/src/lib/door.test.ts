import assert from 'node:assert/strict';
import { test } from 'node:test';

import { DOOR_BACK, DOOR_ENDED, DOOR_SENT, doorSent, doorSentence, doorWords, endedAddress, heldAfter, heldBy, heldForm, isEndedAddress, passedOn, readDoor, readDoorAnswer, type Held } from './door.ts';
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
    assert.deepEqual(readDoorAnswer(503, marked({ 'Retry-After': '5' }), said(code)), { kind: 'hold', words: { en: `en ${code}`, tr: `tr ${code}` }, sent: 'unsaid' }, code);
  }
  for (const ra of ['60', '2']) {
    assert.deepEqual(readDoorAnswer(429, marked({ 'Retry-After': ra }), said('DBM_TOO_MANY')), { kind: 'hold', words: { en: 'en DBM_TOO_MANY', tr: 'tr DBM_TOO_MANY' }, sent: 'unsaid' });
  }
  // The status decides, not the code: a 429 without Retry-After is passing too.
  assert.deepEqual(readDoorAnswer(429, marked(), null), { kind: 'hold', words: null, sent: 'unsaid' });
  assert.deepEqual(readDoorAnswer(429, new Headers(), err('too_many_answers')), { kind: 'program' }, 'the program\'s own 429');
});

// A hold is not "not passed on": the door answers one also when the
// connection to the program broke after it wrote the request, and when it
// refused the program's answer. Its header says one of three: exactly 0, the
// request was certainly not written to the program; exactly 1, it was; none
// (a door of an earlier build) or anything else, the door does not say. Only
// 'no' is "not passed on". The code is never read for this.
test('a hold says whether the door passed the request on: exactly 0 no, exactly 1 yes, anything else unsaid', () => {
  assert.equal(DOOR_SENT, 'X-CelikPanel-Door-Sent');
  const sentOf = (r: ReturnType<typeof readDoorAnswer>) => (r.kind === 'hold' ? r.sent : `not a hold: ${r.kind}`);
  const hold = (status: number, sent: string | null, code = 'DBM_BUSY') =>
    readDoorAnswer(status, marked({ 'Retry-After': '5', ...(sent === null ? {} : { [DOOR_SENT]: sent }) }), said(code));
  for (const status of [429, 503]) {
    assert.deepEqual(hold(status, '0'), { kind: 'hold', words: { en: 'en DBM_BUSY', tr: 'tr DBM_BUSY' }, sent: 'no' }, `${status} 0`);
    assert.deepEqual(hold(status, '1'), { kind: 'hold', words: { en: 'en DBM_BUSY', tr: 'tr DBM_BUSY' }, sent: 'yes' }, `${status} 1`);
    for (const sent of [null, '', '00', '0.0', '01', 'no', 'yes', 'false', 'true', '2', '0 1']) {
      assert.equal(sentOf(hold(status, sent)), 'unsaid', `${status} ${JSON.stringify(sent)}`);
    }
  }
  // The header as an answer carries it: twice is no exact value; the
  // protocol's own spaces around a value are not part of it (the browser
  // takes them off), any other space is; the header's name is read in any case.
  const twice = (v: string) => {
    const h = marked({ 'Retry-After': '5' });
    h.append(DOOR_SENT, v);
    h.append(DOOR_SENT, v);
    return sentOf(readDoorAnswer(503, h, said('DBM_BUSY')));
  };
  assert.equal(twice('0'), 'unsaid', '0, 0');
  assert.equal(twice('1'), 'unsaid', '1, 1');
  assert.equal(sentOf(hold(503, ' 0 ')), 'no', 'spaces around the value');
  assert.equal(sentOf(hold(503, '\t1')), 'yes', 'a tab before the value');
  assert.equal(sentOf(hold(503, '0 0')), 'unsaid', 'a space inside the value');
  assert.equal(doorSent(' 0'), 'unsaid', 'a raw value is taken as it is');
  for (const name of ['x-celikpanel-door-sent', 'X-CELIKPANEL-DOOR-SENT']) {
    assert.equal(sentOf(readDoorAnswer(503, marked({ 'Retry-After': '5', [name]: '0' }), said('DBM_BUSY'))), 'no', name);
    assert.equal(sentOf(readDoorAnswer(503, marked({ 'Retry-After': '5', [name]: '1' }), said('DBM_BUSY'))), 'yes', name);
  }
  // The code says nothing of it.
  assert.equal(sentOf(hold(503, '1', 'DBM_BUSY')), 'yes');
  assert.equal(sentOf(hold(503, '0', 'DBM_NOT_ANSWERING')), 'no');
  // Only on a hold: the header changes nothing else the door says.
  assert.deepEqual(readDoorAnswer(401, marked({ [DOOR_SENT]: '0' }), said('DBM_ENDED_IDLE')), { kind: 'leave', to: `${DOOR_ENDED}?c=DBM_ENDED_IDLE` });
  assert.deepEqual(readDoorAnswer(503, new Headers({ 'Retry-After': '5', [DOOR_SENT]: '0' }), said('DBM_BUSY')), { kind: 'program' }, 'unmarked');
  // The first answer of a window is read alike, with or without it.
  assert.deepEqual(readDoor(503, true, true, said('DBM_BUSY')), { kind: 'hold', words: { en: 'en DBM_BUSY', tr: 'tr DBM_BUSY' }, sent: 'unsaid' });
  assert.equal(sentOf(readDoor(503, true, true, said('DBM_BUSY'), '0')), 'no');
  assert.equal(sentOf(readDoor(503, true, true, said('DBM_BUSY'), '1')), 'yes');
  // Passed on, or may have been: everything but 'no'.
  assert.ok(!passedOn('no'));
  assert.ok(passedOn('yes'));
  assert.ok(passedOn('unsaid'));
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
  const hold = { kind: 'hold', words, sent: 'no' } as const;
  // Request 3 is held while 1 to 4 have been sent: the notice counts from 4.
  let h: Held | null = heldAfter(null, hold, 3, 4);
  assert.deepEqual(h, { words, after: 4, sent: 'no', changes: false, unsure: false });
  // Requests sent before the hold say nothing of the door afterwards, whatever they answer.
  assert.equal(heldAfter(h, { kind: 'program' }, 4, 5), h);
  assert.equal(heldAfter(h, { kind: 'door' }, 1, 5), h);
  // The end of the window keeps it (the page leaves); a later hold renews it, with its own words.
  assert.equal(heldAfter(h, { kind: 'leave', to: DOOR_ENDED }, 6, 6), h);
  h = heldAfter(h, { kind: 'hold', words: null, sent: 'no' }, 5, 6);
  assert.deepEqual(h, { words: null, after: 6, sent: 'no', changes: false, unsure: false });
  assert.equal(heldAfter(h, { kind: 'program' }, 6, 7), h, 'sent before the last hold');
  // A request sent after it, which the door passed on, takes it away: the program's answer, whatever its status, or the door's own that is no error.
  assert.equal(heldAfter(h, { kind: 'program' }, 7, 7), null);
  assert.equal(heldAfter(h, { kind: 'door' }, 7, 9), null);
  // Nothing held stays nothing held.
  assert.equal(heldAfter(null, { kind: 'program' }, 1, 1), null);
  assert.equal(heldAfter(null, { kind: 'leave', to: DOOR_ENDED }, 1, 1), null);
});

// The notice's two forms: until a hold leaves an outcome not known, the
// first (the door's sentence in place, not after a 'yes'; Try again). A hold
// of a request that may change something, which did not say 'no', turns it to
// the second until the notice goes, also after later 'no' holds or held reads:
// the page's own words, the door's sentence beside them only when the latest
// hold was of such a request and said 'yes'. A held read or plan never turns it.
test('the notice is in its second form once a hold left an outcome not known, until it goes; a held read never turns it', () => {
  const busy = { en: 'Busy now.', tr: 'Şu an meşgul.' };
  const lost = { en: 'Lost it.', tr: 'Kayboldu.' };
  const hold = (words: typeof busy, sent: 'no' | 'yes' | 'unsaid') => ({ kind: 'hold', words, sent }) as const;
  // 'no' only, of changes and of reads: the first form, the door's sentence in place.
  let h: Held | null = heldAfter(null, hold(busy, 'no'), 1, 1, true);
  assert.deepEqual(heldForm(h!), { form: 'first', words: busy, general: false });
  h = heldAfter(h, hold(busy, 'no'), 2, 2, false);
  assert.deepEqual(heldForm(h!), { form: 'first', words: busy, general: false });
  // A read (or a plan) held with 'yes' or 'unsaid': still the first form; after 'yes' the page's own words, said as passed on.
  h = heldAfter(h, hold(lost, 'yes'), 3, 3, false);
  assert.deepEqual(heldForm(h!), { form: 'first', words: null, general: true }, 'a read held with yes: the page\'s own words, the general title');
  h = heldAfter(h, hold(lost, 'unsaid'), 4, 4, false);
  assert.deepEqual(heldForm(h!), { form: 'first', words: lost, general: true }, 'a read held unsaid: the door\'s sentence in place, the general title when it gives none in the page\'s language');
  // A change held with 'yes': the second form, with the door's sentence beside the page's words.
  h = heldAfter(h, hold(lost, 'yes'), 5, 5, true);
  assert.deepEqual(heldForm(h!), { form: 'second', aside: lost });
  // Then a 'no': still the second form, without a sentence beside it.
  h = heldAfter(h, hold(busy, 'no'), 6, 6, true);
  assert.deepEqual(heldForm(h!), { form: 'second', aside: null });
  // Then a read held with 'yes': still the second form, its sentence not beside it.
  h = heldAfter(h, hold(lost, 'yes'), 7, 7, false);
  assert.deepEqual(heldForm(h!), { form: 'second', aside: null });
  // A read of the door's own state held: the same.
  h = heldBy(h, busy, 'no', 7);
  assert.deepEqual(heldForm(h), { form: 'second', aside: null });
  // A change held 'unsaid': the second form, the door's sentence never beside it.
  const u = heldAfter(null, hold(lost, 'unsaid'), 1, 1, true);
  assert.deepEqual(heldForm(u!), { form: 'second', aside: null });
  // The notice goes (a request sent after the last hold passed the door); a new 'no': the first form again.
  h = heldAfter(h, { kind: 'program' }, 8, 8);
  assert.equal(h, null);
  h = heldAfter(h, hold(busy, 'no'), 9, 9, true);
  assert.deepEqual(heldForm(h!), { form: 'first', words: busy, general: false });
  assert.deepEqual(heldBy(null, busy, 'no', 0), { words: busy, after: 0, sent: 'no', changes: false, unsure: false });
});
