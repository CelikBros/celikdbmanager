// The window's start code and its key, in the panel way. The door opens a
// window by sending the browser to "/#s=<start code>"; the page trades the
// code, once, for the window's key (POST /.celikpanel/start). This module, and
// nothing else, holds both:
//
//   - takeStart runs once, at start, before anything else runs and before any
//     wait (src/boot.ts, the first import of src/main.tsx). It reads "s" from
//     the address's fragment and replaces the tab's own history entry
//     (history.replaceState). That removes the code from the address bar, from
//     a reload, from a bookmark made afterwards and from the tab's back and
//     forward entries. It cannot remove what the browser recorded before any
//     script ran: the browser keeps "/#s=<code>" in its own history record
//     when the navigation commits (and so in a synced history), and an
//     extension may read the address before this runs. That code is spent by
//     then: the door takes it once, within 60 seconds, and only with the
//     window's set's cookie (HttpOnly, SameSite Strict); a second use, or a
//     late one, is answered 410 and opens nothing (the stand-in door's test,
//     lab/door/door_test.go, TestTheEnterGivesAStartCodeThatIsTradedOnceForTheKey,
//     and the browser test "the start code is taken once and the history
//     holds neither it alive nor the key", web/e2e/panel.spec.ts);
//   - the code leaves this module only as the header X-CDM-Start of the one
//     start request (startHeaders), and is dropped once the door has answered
//     it with anything but a passing answer (startAnswered). The key comes only from the start's answer (setKey);
//   - both live in variables in memory. They are never written to any
//     storage, never put in an address, a log, an error or a text;
//   - the key leaves this module only as the header X-CDM-Window of a request
//     to the page's own origin under /api/v1/ or /.celikpanel/
//     (windowHeaders), and as the form body k=<key> of the end beacon that
//     closes the window when the page goes away (endBeacon). hasKey and
//     hasStart say only whether there is one;
//   - dropKey forgets both: when the first answer shows that no door is there
//     (lib/way.ts) the page goes on as the stand-alone way and sends them
//     nowhere; when the window is over, nothing is sent with them again;
//   - a fragment that names "s" and arrives while the page lives (hashchange,
//     startArrived) leaves the address at once and is never traded or kept:
//     only the page's first address can carry a window's start;
//   - the end beacon forgets the key only once the browser took the beacon;
//     a page the browser brings back from its back/forward cache, once the
//     panel way was decided (panelWayDecided) or a key was taken, does not go
//     on as if it lived (restoredFromCache): a key still held ends the window
//     first, then both go. A page of the stand-alone way is never touched by
//     this, whatever its first address carried.

export const WINDOW_HEADER = 'X-CDM-Window';
export const START_HEADER = 'X-CDM-Start';
/** The door's end route: the key by its header, or by the beacon's form. */
export const END_ROUTE = '/.celikpanel/end';

/** A code or a key as the page accepts it: the door's letters (base64url), of a sane length (the door reads at most 128). */
const TOKEN_RULE = /^[A-Za-z0-9_-]{16,128}$/;

/** The start code a fragment carries ("#s=<code>"), or null when it carries none that is usable. */
export function startFromFragment(hash: string): string | null {
  if (!hash.startsWith('#')) return null;
  const s = new URLSearchParams(hash.slice(1)).get('s');
  return s !== null && TOKEN_RULE.test(s) ? s : null;
}

/** Whether a fragment names a start code at all (usable or not): then it leaves the address. */
function namesStart(hash: string): boolean {
  return hash.startsWith('#') && new URLSearchParams(hash.slice(1)).has('s');
}

/** The address as the history entry keeps it once the code is taken: the path and the query, no fragment. */
export function withoutFragment(href: string): string {
  const u = new URL(href);
  return `${u.pathname}${u.search}`;
}

/** Where the page stands, as the browser's location says it. */
export interface Place {
  href: string;
  hash: string;
  origin: string;
}

let start: string | null = null;
let key: string | null = null;
let ownOrigin: string | null = null;
/** The page began with a start code: it is (or was) a window of the door. */
let fromDoor = false;
/** The page's way is the panel's: its first answer was the door's, or it took a window's key. */
let panelWay = false;

/**
 * Takes the start code from the address and removes the fragment that
 * carried it (replace changes the history entry in place). Without a
 * fragment that names a code, nothing changes.
 */
export function takeStart(place: Place, replace: (address: string) => void): void {
  ownOrigin = place.origin;
  if (!namesStart(place.hash)) return;
  start = startFromFragment(place.hash);
  fromDoor = start !== null;
  replace(withoutFragment(place.href));
}

/** Whether the page holds a start code not yet traded. */
export function hasStart(): boolean {
  return start !== null;
}

/** The start request's one header: the code; none when there is none. */
export function startHeaders(): Record<string, string> {
  return start === null ? {} : { [START_HEADER]: start };
}

/** Takes the window's key from the start's answer; false when it is not a usable key. */
export function setKey(value: unknown): boolean {
  if (typeof value !== 'string' || !TOKEN_RULE.test(value)) return false;
  key = value;
  panelWay = true;
  return true;
}

/** The first answer decided the panel way (lib/way.ts, app/App.tsx). */
export function panelWayDecided(): void {
  panelWay = true;
}

/**
 * The start's answer, as the door's reading says whether it is passing: a
 * passing answer (the panel cannot pass the request on right now) keeps the
 * code for Try again, which sends the same code; any other answer spends it.
 */
export function startAnswered(passing: boolean): void {
  if (!passing) start = null;
}

/** Whether the page holds a window's key. */
export function hasKey(): boolean {
  return key !== null;
}

/** Whether the page began as a window of the door (a start code in its address). */
export function cameFromDoor(): boolean {
  return fromDoor;
}

/**
 * pageshow: the browser restored the page as it was (persisted). A page of
 * the panel way does not go on: its window ended when the page went away (its
 * end beacon); when the browser did not take that beacon the key is still
 * held, and end (POST /.celikpanel/end, the key in its header, sent so that
 * it goes on as the page leaves) is called first, while the key is still
 * here. Then its code and key go, and the answer is true: the page leaves for
 * the door's page. A page loaded anew, or one of the stand-alone way (whatever
 * its first address carried), is left as it is.
 */
export function restoredFromCache(persisted: boolean, end: () => void): boolean {
  if (!persisted || !panelWay) return false;
  if (key !== null) {
    try {
      end();
    } catch {
      // The door's sweep ends the window.
    }
  }
  dropKey();
  return true;
}

/** Forgets the code and the key for the rest of the page's life. */
export function dropKey(): void {
  start = null;
  key = null;
}

/** The window's headers for a request to address: the key, only to the page's own /api/v1/ and /.celikpanel/. */
export function windowHeaders(address: string): Record<string, string> {
  if (key === null || ownOrigin === null) return {};
  let u: URL;
  try {
    u = new URL(address, ownOrigin);
  } catch {
    return {};
  }
  if (u.origin !== ownOrigin) return {};
  if (!u.pathname.startsWith('/api/v1/') && !u.pathname.startsWith('/.celikpanel/')) return {};
  return { [WINDOW_HEADER]: key };
}

/**
 * The page goes away (pagehide): the door's end route is told with the
 * beacon's form k=<key> (application/x-www-form-urlencoded, the type a
 * URLSearchParams body is sent with). The key is forgotten once the browser
 * took the beacon; one it refused (false, or thrown) keeps the key, so that a
 * page brought back from the back/forward cache still ends the window
 * (restoredFromCache). Without a key nothing is sent. send is
 * navigator.sendBeacon.
 */
export function endBeacon(send: (address: string, body: URLSearchParams) => boolean): void {
  if (key === null) return;
  let taken = false;
  try {
    taken = send(END_ROUTE, new URLSearchParams({ k: key }));
  } catch {
    taken = false;
  }
  if (taken === true) dropKey();
}

/**
 * hashchange: a fragment that names a start code, arriving while the page
 * lives, leaves the address at once (replace changes the history entry in
 * place). It is never traded and never kept: only the page's first address
 * starts a window. Returns whether it named one.
 */
export function startArrived(place: Place, replace: (address: string) => void): boolean {
  if (!namesStart(place.hash)) return false;
  replace(withoutFragment(place.href));
  return true;
}

/** The browser's start: the page's own location and history. */
export function takeStartFromBrowser(): void {
  takeStart(window.location, replaceInBrowser);
}

/** The browser's hashchange: a start code arriving in a live page leaves the address. */
export function startArrivedInBrowser(): void {
  startArrived(window.location, replaceInBrowser);
}

function replaceInBrowser(address: string): void {
  window.history.replaceState(window.history.state, '', address);
}
