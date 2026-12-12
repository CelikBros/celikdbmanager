// The reading of an answer that may be the door's (the panel way). The door
// marks every answer it writes itself under /.celikpanel/ and /api/v1/ with
// the header X-CelikPanel-Door: 1; no answer of the program can carry it (the
// door takes it off). Only a marked answer is ever followed. The one rule, as
// the panel's door is built (its table "Every answer the door writes", 11
// December 2026):
//
//   - a marked 429, or a marked 503 that carries Retry-After, is passing: the
//     window lives, the panel cannot pass the request on right now. The page
//     says so in place, with the door's own sentence when the answer carries
//     one (error.message, error.message_tr), and stays (leaving would lose the
//     key). The door's passing codes: DBM_BUSY, DBM_BUSY_OTHERS,
//     DBM_START_UNKNOWN, DBM_CHECK_UNAVAILABLE, DBM_NOT_ANSWERING,
//     DBM_BAD_ANSWER, DBM_NOT_AVAILABLE and DBM_DOOR_FAULT (503 with
//     Retry-After), DBM_TOO_MANY (429). The page does not read the code to
//     decide: the status and Retry-After decide;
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
  /** Marked 429, or 503 with Retry-After: said in place, with the door's sentence; the page stays. */
  | { kind: 'hold'; words: DoorWords | null }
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

/** The reading of one answer: its status, whether it is marked, whether it carries Retry-After, and its parsed body. */
export function readDoor(status: number, marked: boolean, retryAfter: boolean, body: unknown): DoorReading {
  if (!marked) return { kind: 'program' };
  if (status < 400) return { kind: 'door' };
  if (status === 429 || (status === 503 && retryAfter)) return { kind: 'hold', words: doorWords(body) };
  return { kind: 'leave', to: endedAddress(body) };
}

export function readDoorAnswer(status: number, headers: Headers, body: unknown): DoorReading {
  return readDoor(status, isMarked(headers), headers.get('Retry-After') !== null, body);
}

/**
 * The workspace's notice that the panel cannot pass requests on right now:
 * the door's sentence, and how many requests of the screens had been sent
 * when the door last said so (Client.sent()).
 */
export interface Held {
  words: DoorWords | null;
  after: number;
}

/**
 * The notice after one answer to a request of the screens (Client.onAnswer):
 * sent is that request's number in the order the requests were sent (from 1),
 * sentSoFar how many had been sent when its answer came.
 *
 *   - A hold says it, with the door's sentence of this answer; a request
 *     sent before this hold proves nothing of the door afterwards, so only
 *     the ones sent after it count from now on (after = sentSoFar).
 *   - An answer the door passed on (the program's own, whatever its status,
 *     or the door's own answer that is no error) to a request sent after the
 *     last hold takes the notice away: the panel passes requests on again.
 *     A request sent before it was said changes nothing.
 *   - The end of the window changes nothing here: the page leaves.
 */
export function heldAfter(held: Held | null, reading: DoorReading, sent: number, sentSoFar: number): Held | null {
  if (reading.kind === 'hold') return { words: reading.words, after: sentSoFar };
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
