// The reading of an answer that may be the door's (the panel way). The door
// marks every answer it writes itself under /.celikpanel/ and /api/v1/ with
// the header X-CelikPanel-Door: 1; no answer of the program can carry it (the
// door takes it off). Only a marked answer is ever followed. The one rule, as
// the panel's door is built (its table "Every answer the door writes", 11
// December 2026):
//
//   - a marked 429, or a marked 503 that carries Retry-After, is passing (a
//     hold): the window lives, the panel cannot pass requests on right now.
//     The page says so in place, with the door's own sentence when the answer
//     carries one (error.message, error.message_tr), and stays (leaving would
//     lose the key). The door's passing codes: DBM_BUSY, DBM_BUSY_OTHERS,
//     DBM_START_UNKNOWN, DBM_CHECK_UNAVAILABLE, DBM_NOT_ANSWERING,
//     DBM_BAD_ANSWER, DBM_NOT_AVAILABLE and DBM_DOOR_FAULT (503 with
//     Retry-After), DBM_TOO_MANY (429). The page does not read the code to
//     decide: the status and Retry-After decide;
//   - a hold does not say by itself that the request was not passed on: the
//     door answers the same hold when the connection to the program broke
//     after the door had written the request (DBM_NOT_ANSWERING), and when
//     the program answered and the door refused the answer (DBM_BAD_ANSWER).
//     Every hold of the door carries the header X-CelikPanel-Door-Sent
//     (DOOR_SENT, doorSent): exactly 0, the request was certainly not passed
//     on to the program ('no'); exactly 1, it was passed on ('yes'); a door of
//     an earlier build sends none, and no header or any other value says
//     neither ('unsaid'). Everything but 'no' is "passed on, or may have
//     been" (passedOn), and a request that changes something may have run
//     (lib/api.ts, unknownOutcome). Where the door's own sentence goes:
//     under a request whose outcome is not known, beside the page's words
//     after 'yes' (lib/api.ts, asideWords), and not at all after 'unsaid',
//     since a door that does not say whether it passed the request on wrote
//     its sentence without knowing either; under a request whose outcome is
//     no question (one held with 'no', a read, a plan, a change not sent), in
//     place of the page's words after 'no' and after 'unsaid', and not at all
//     after 'yes', since that sentence speaks of a request that may have been
//     done (lib/explain.ts, doorWords). The workspace's notice follows the
//     same rule (Held, heldForm). The header's name and its values are kept
//     here and nowhere else in the page;
//   - every other marked error status is over: 400, 401, 403, 404, 405, 409
//     (DBM_DID_NOT_START among others), 410 (a key or a start code that names
//     no live window: DBM_OPEN_AGAIN, or the ended window's cause), 413
//     (DBM_ENDED_TOO_LARGE), 421, a 500, and a 502, 503 or 504 without
//     Retry-After. The door has ended the window (or there is none); the page
//     leaves for the door's page, /.celikpanel/ended?c=<code>, where the code
//     is error.code of the door's JSON when it is made of capital letters,
//     digits and "_" only (at most 64), and /.celikpanel/ended otherwise (the
//     421 is plain text). Nothing of the answer but that code goes into the
//     address, and the door's words of an end are never shown here: its page
//     says them;
//   - an answer without the mark is the program's, whatever code it carries,
//     and is never followed.
//
// The door's error is {"error":{"code","kind","who","next","message",
// "message_tr"}}. This file is the one reading of it (lib/door.test.ts holds
// every status of the table).

export const DOOR_MARK = 'X-CelikPanel-Door';

/** The header of a hold that says whether the door passed the request on to the program. */
export const DOOR_SENT = 'X-CelikPanel-Door-Sent';
/** Its value that names the request as certainly not passed on. */
const DOOR_NOT_SENT = '0';
/** Its value that names the request as passed on. */
const DOOR_WAS_SENT = '1';

/**
 * What a hold said of its request: 'no', certainly not passed on to the
 * program; 'yes', passed on; 'unsaid', neither (no header, or a value that is
 * not exactly 0 or 1).
 */
export type DoorSent = 'no' | 'yes' | 'unsaid';

/** What the header's value says; value is null when the answer carries none. */
export function doorSent(value: string | null): DoorSent {
  return value === DOOR_NOT_SENT ? 'no' : value === DOOR_WAS_SENT ? 'yes' : 'unsaid';
}

/** Whether a hold's request was passed on to the program, or may have been: everything but 'no'. */
export function passedOn(sent: DoorSent): boolean {
  return sent !== 'no';
}

/** A door's code as the page takes it into an address. */
export const DOOR_CODE = /^[A-Z0-9_]{1,64}$/;

export const DOOR_ENDED = '/.celikpanel/ended';
export const DOOR_BACK = '/.celikpanel/back';

/** The door's own sentence of a passing answer, in its two languages; '' where it gives none. */
export interface DoorWords {
  en: string;
  tr: string;
}

export type DoorReading =
  /** Not marked: the program's own answer. */
  | { kind: 'program' }
  /** Marked, and not an error. */
  | { kind: 'door' }
  /**
   * Marked 429, or 503 with Retry-After: said in place, with the door's
   * sentence; the page stays. sent: what the door said of the request
   * (doorSent; passedOn).
   */
  | { kind: 'hold'; words: DoorWords | null; sent: DoorSent }
  /** Marked error: the window is over; the page leaves for to. */
  | { kind: 'leave'; to: string };

export interface Headers {
  get(name: string): string | null;
}

export function isMarked(headers: Headers): boolean {
  return headers.get(DOOR_MARK) === '1';
}

function errorOf(body: unknown): Record<string, unknown> | null {
  const e = body && typeof body === 'object' ? (body as { error?: unknown }).error : undefined;
  return e && typeof e === 'object' && !Array.isArray(e) ? (e as Record<string, unknown>) : null;
}

/** The door's page for a window that is over, with the door's code when it is one. */
export function endedAddress(body: unknown): string {
  const code = errorOf(body)?.code;
  return typeof code === 'string' && DOOR_CODE.test(code) ? `${DOOR_ENDED}?c=${code}` : DOOR_ENDED;
}

/** The longest door sentence the page shows. */
const WORDS_MAX = 600;

const sentence = (v: unknown): string => (typeof v === 'string' && v.trim() !== '' && v.length <= WORDS_MAX ? v.trim() : '');

/** The door's sentence in its answer; null when it gives none in either language. */
export function doorWords(body: unknown): DoorWords | null {
  const e = errorOf(body);
  if (!e) return null;
  const words = { en: sentence(e.message), tr: sentence(e.message_tr) };
  return words.en === '' && words.tr === '' ? null : words;
}

/** The door's sentence in the person's language; '' when it gives none in that language (the page's own sentence is said then). */
export function doorSentence(words: DoorWords | null, lang: 'en' | 'tr'): string {
  return words === null ? '' : words[lang];
}

/**
 * The reading of one answer: its status, whether it is marked, whether it
 * carries Retry-After, its parsed body, and the value of DOOR_SENT (null when
 * absent; a raw read of the door's own routes carries none it needs).
 */
export function readDoor(status: number, marked: boolean, retryAfter: boolean, body: unknown, sent: string | null = null): DoorReading {
  if (!marked) return { kind: 'program' };
  if (status < 400) return { kind: 'door' };
  if (status === 429 || (status === 503 && retryAfter)) return { kind: 'hold', words: doorWords(body), sent: doorSent(sent) };
  return { kind: 'leave', to: endedAddress(body) };
}

export function readDoorAnswer(status: number, headers: Headers, body: unknown): DoorReading {
  return readDoor(status, isMarked(headers), headers.get('Retry-After') !== null, body, headers.get(DOOR_SENT));
}

/**
 * The workspace's notice that the panel cannot pass requests on right now:
 * the door's sentence of the latest hold, how many requests of the screens
 * had been sent when the door last said so (Client.sent()), what the latest
 * hold said of its request and whether that request may change something
 * (lib/routes.ts, unansweredOf: not 'nothing'), and whether a hold since the
 * notice came up left an outcome not known.
 *
 * Until a hold leaves an outcome not known, the notice is in its first form:
 * the door's sentence in place of the page's words (not after a hold that
 * said 'yes': that sentence speaks of a request that may have been done,
 * which a read or a plan is not), and Try again. Where the page's own words
 * stand (after 'yes', or when the door gives no sentence in the page's
 * language), their title is the general one, the panel cannot pass requests
 * on right now, after a hold that said 'yes' or did not say (a door of an
 * earlier build may have passed it on); only after 'no' does it say the
 * panel cannot pass this one on. The next step is the first form's, Wait a
 * moment, then try again (heldForm, general). A hold of a request that may
 * change something, which said anything but 'no', leaves its outcome not
 * known while places of the page say so: the notice is in its second form
 * until it goes, also when later holds are of reads or say 'no': the page's
 * own words always (the panel cannot pass requests on; nothing is sent again
 * by itself), the door's sentence beside them only when the latest hold was
 * of such a request and said 'yes' (heldForm). A held read or plan never
 * turns the notice, whatever the door said of it.
 */
export interface Held {
  words: DoorWords | null;
  after: number;
  sent: DoorSent;
  /** The latest hold's request may change something (its outcome is then not known unless the door said 'no'). */
  changes: boolean;
  unsure: boolean;
}

/**
 * The notice after a hold: words and sent are the hold's, changes whether its
 * request may change something, after how many requests had been sent then.
 * A hold of a read of the door's own state passes nothing on to the program,
 * and is given as 'no' of a request that changes nothing.
 */
export function heldBy(held: Held | null, words: DoorWords | null, sent: DoorSent, after: number, changes = false): Held {
  return { words, after, sent, changes, unsure: (held?.unsure ?? false) || (sent !== 'no' && changes) };
}

/**
 * How the notice is said: 'first', words the door's sentence to say in place
 * of the page's words (null: the page's own), general whether the page's
 * title is the general one (the panel cannot pass requests on right now): so
 * after a hold that said it passed its request on (a read or a plan, whose
 * outcome is no question), and after one that did not say (a door of an
 * earlier build may have passed it on); only after 'no' does it say the panel
 * cannot pass this one on. 'second', the page's own words, with aside the
 * door's sentence to show beside them (null when it is not shown).
 */
export function heldForm(held: Held): { form: 'first'; words: DoorWords | null; general: boolean } | { form: 'second'; aside: DoorWords | null } {
  if (!held.unsure) return held.sent === 'yes' ? { form: 'first', words: null, general: true } : { form: 'first', words: held.words, general: held.sent === 'unsaid' };
  return { form: 'second', aside: held.sent === 'yes' && held.changes ? held.words : null };
}

/**
 * The notice after one answer to a request of the screens (Client.onAnswer):
 * sent is that request's number in the order the requests were sent (from 1),
 * sentSoFar how many had been sent when its answer came, changes whether the
 * request may change something.
 *
 *   - A hold says it, with the door's sentence of this answer; a request
 *     sent before this hold proves nothing of the door afterwards, so only
 *     the ones sent after it count from now on (after = sentSoFar). A hold of
 *     a request that may change something, that did not say 'no', puts the
 *     notice in its second form (heldBy).
 *   - An answer the door passed on (the program's own, whatever its status,
 *     or the door's own answer that is no error) to a request sent after the
 *     last hold takes the notice away: the panel passes requests on again.
 *     A request sent before it was said changes nothing.
 *   - The end of the window changes nothing here: the page leaves.
 */
export function heldAfter(held: Held | null, reading: DoorReading, sent: number, sentSoFar: number, changes = false): Held | null {
  if (reading.kind === 'hold') return heldBy(held, reading.words, reading.sent, sentSoFar, changes);
  if (reading.kind === 'leave' || held === null) return held;
  return sent > held.after ? null : held;
}

/** Whether an address is one of the door's pages for a window that is over, as endedAddress makes them. */
export function isEndedAddress(to: string): boolean {
  return to === DOOR_ENDED || (to.startsWith(`${DOOR_ENDED}?c=`) && DOOR_CODE.test(to.slice(DOOR_ENDED.length + 3)));
}

/**
 * Leaves for one of the door's pages in this window: a page endedAddress
 * made, or the way back to the panel. The one place the screens go to an
 * address in code (src/safety.test.ts).
 */
export function goToDoorPage(to: string): void {
  if (!isEndedAddress(to) && to !== DOOR_BACK) return;
  window.location.assign(to);
}
