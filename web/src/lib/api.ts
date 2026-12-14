// How the page talks to the program (internal/core/httpapi/server.go):
//
//   - Setup and sign-in answer with a cookie and, in the response header
//     X-CDM-Key, a second value. The page keeps that value in sessionStorage
//     (kept apart per origin, port included) and sends it back in the same
//     header on every request. It never travels in an address and is never
//     written to the console, to localStorage or into an error.
//   - Every request that may change something carries
//     Content-Type: application/json and X-CDM-Request: 1.
//   - Errors are {"error": {code, message, state, position}}, with "field"
//     when the error is about one input, "limit" when a value is too long (and
//     with store_full, beside "bound") and "retry_after_seconds" with
//     too_many_attempts; a script that needs confirmation adds "statements"
//     and "confirmation"; a read or count refused with caution carries the
//     caution as it stands now.
//
// No request here extends the sign-in; only POST /presence does, and only the
// presence reporter (presence.ts) sends it.
//
// In the panel way (lib/way.ts) the page stands behind the panel's door:
//
//   - every request to /api/v1/ and /.celikpanel/ carries the window's key
//     (lib/windowKey.ts, the header X-CDM-Window), and no other request does;
//   - an answer the door marks as its own is read by lib/door.ts and only
//     such an answer is followed: the window over (DOOR_LEFT), or the panel
//     unable to pass requests on right now (DOOR_HOLD, with the door's own
//     sentence). A hold does not mean that the request was not passed on: it
//     carries what the request may have done, as a request that got no answer
//     does (ApiError.unanswered), unless the door named it as certainly not
//     passed on (lib/door.ts, doorSent); unknownOutcome is the one question
//     the screens ask of both, and asideWords says whether the door's own
//     sentence stands beside the page's words of it. A marked 401 is the
//     door's, not the program's, and does not end the sign-in here;
//   - at most six requests of the screens are under way at once (the door
//     takes eight of a window and answers the ninth 429); the others wait
//     their turn, in the order they were asked (inFlightLimit);
//   - nothing goes to session storage (memoryOnly), and once the sign-in is
//     over (close) nothing more is sent and a late answer changes nothing.
//
// In both ways a request's body is a string of known length, measured in
// UTF-8 bytes before it is sent: over 1 MiB (the program's bound; the door
// ends the window on a body much over it, or of unknown length) nothing is
// sent and the request fails with the page's own code BODY_TOO_LARGE, said in
// place with its fix.

import { isMarked, passedOn, readDoorAnswer, type DoorReading, type DoorSent, type DoorWords } from './door.ts';
import { unansweredOf, type Unanswered } from './routes.ts';
import { safeFileName } from './transfer.ts';
import type { Caution, ConfirmTarget, ConfirmTargetWire, ErrorBody, PlaceUnknown, Statement } from './wire.ts';
import type { Timers } from './watch.ts';
import { windowHeaders } from './windowKey.ts';

export const PAGE_KEY_HEADER = 'X-CDM-Key';
/** The sessionStorage entry that holds the page key. */
export const PAGE_KEY_STORAGE = 'cdm.key';

/** An error answer of the program, or the program not answering at all. */
export class ApiError extends Error {
  /** The HTTP status; 0 when the program did not answer. */
  readonly status: number;
  /** The stable code: the tool's own, or the engine's with status 422. */
  readonly code: string;
  /** The program's or the engine's own words. */
  readonly detail: string;
  /** The engine's own error code (an SQLSTATE or a number), if any. */
  readonly state: string;
  readonly position: number;
  /** The request field the error is about, or ''. */
  readonly field: string;
  /** Seconds to wait, with too_many_attempts and too_many_answers. */
  readonly retryAfter: number | null;
  /**
   * The bound a value passed, when the program says it; null otherwise. In
   * bytes, except for a connection's name (characters); with store_full, the
   * bound that bound names (a number of connections, or bytes).
   */
  readonly limit: number | null;
  /** With store_full: which bound was passed, 'count' or 'size'; '' when not said. */
  readonly bound: string;
  /** With confirmation_required: the statements that need it. */
  readonly statements: Statement[];
  /** With confirmation_required: the token that confirms the script. */
  readonly confirmation: string;
  /** With confirmation_required: how many statements the script holds; null when not said. */
  readonly statementsTotal: number | null;
  /** With confirmation_required: what the statements would run on; null when not said. */
  readonly target: ConfirmTarget | null;
  /** With caution: the caution that refused the read or count; null when absent or not whole. */
  readonly caution: Caution | null;
  /** With connection_busy and privileged_user: the words the guidance is chosen by (lower-case letters and _ only). */
  readonly details: string[];
  /**
   * With an invalid_request about one entry of a list of a change's plan: its
   * place in the list, from 0; null when not said or not a whole number.
   */
  readonly index: number | null;
  /** With DOOR_HOLD: the door's own sentence, shown as text in the person's language; null when it gave none. */
  readonly doorWords: DoorWords | null;
  /** With DOOR_HOLD: what the door said of the request (lib/door.ts, doorSent); null otherwise. */
  readonly doorSent: DoorSent | null;
  /**
   * With NO_ANSWER for a request that was sent: what it may have done
   * (lib/routes.ts, unansweredOf). With DOOR_HOLD: the same, for a request
   * the door passed on or may have passed on; 'nothing' when the door named
   * it as certainly not passed on (lib/door.ts, passedOn). null when no
   * request of the screens says. Read through unknownOutcome.
   */
  readonly unanswered: Unanswered | null;
  /**
   * With client_missing and client_old (the transfer routes): the engine's
   * client program, the version it said and the least the work needs, and a
   * text key of the connection's driver that says how to get a fitting one;
   * null otherwise.
   */
  readonly client: ClientProgram | null;

  constructor(
    status: number,
    body: Partial<ErrorBody>,
    extra: { statements?: Statement[]; confirmation?: string; statementsTotal?: number; target?: ConfirmTargetWire; doorWords?: DoorWords | null; doorSent?: DoorSent; unanswered?: Unanswered } = {},
  ) {
    super(body.code ?? 'unknown');
    this.name = 'ApiError';
    this.status = status;
    this.code = body.code ?? 'unknown';
    this.detail = body.message ?? '';
    this.state = body.state ?? '';
    this.position = typeof body.position === 'number' ? body.position : -1;
    this.field = typeof body.field === 'string' ? body.field : '';
    this.retryAfter = typeof body.retry_after_seconds === 'number' ? body.retry_after_seconds : null;
    this.limit = typeof body.limit === 'number' && Number.isSafeInteger(body.limit) && body.limit > 0 ? body.limit : null;
    this.bound = body.bound === 'count' || body.bound === 'size' ? body.bound : '';
    this.statements = extra.statements ?? [];
    this.confirmation = extra.confirmation ?? '';
    this.statementsTotal = typeof extra.statementsTotal === 'number' ? extra.statementsTotal : null;
    this.target = confirmTarget(extra.target);
    this.caution = cautionOf(body.caution);
    this.details = Array.isArray(body.details) ? body.details.filter((d): d is string => typeof d === 'string' && /^[a-z_]{1,64}$/.test(d)).slice(0, 32) : [];
    this.index = typeof body.index === 'number' && Number.isSafeInteger(body.index) && body.index >= 0 ? body.index : null;
    this.doorWords = extra.doorWords ?? null;
    this.doorSent = extra.doorSent ?? null;
    this.unanswered = extra.unanswered ?? null;
    this.client = clientProgramOf(body);
  }
}

/** The client program an error of the transfer routes names (transferErrorJSON). */
export interface ClientProgram {
  program: string;
  found: string;
  least: string;
  /** A text key of the connection's driver; '' when none is known. */
  fix: string;
}

/** The client program of an error body, taken only when it names one and every member is text. */
export function clientProgramOf(body: Partial<ErrorBody>): ClientProgram | null {
  const b = body as Partial<Record<'program' | 'found' | 'least' | 'fix', unknown>>;
  if (typeof b.program !== 'string' || b.program === '') return null;
  const text = (v: unknown) => (typeof v === 'string' ? v : '');
  return { program: b.program, found: text(b.found), least: text(b.least), fix: text(b.fix) };
}

const strings = (v: unknown): v is string[] => Array.isArray(v) && v.every((s) => typeof s === 'string');

/**
 * A caution as the page keeps it, taken only when it is whole: accounts, a
 * reason and a token that is not empty. A caution that is not whole is
 * treated as none here; the program still refuses a read it holds, and the
 * screen says that refusal as the error it is.
 */
export function cautionOf(wire: unknown): Caution | null {
  if (!wire || typeof wire !== 'object') return null;
  const c = wire as Partial<Record<keyof Caution, unknown>>;
  if (!strings(c.owners) || typeof c.reason !== 'string' || typeof c.token !== 'string' || c.token === '') return null;
  return { owners: c.owners, owners_cut: c.owners_cut === true, reason: c.reason, token: c.token };
}

/**
 * The confirmation's target as the page keeps it (internal/core/httpapi,
 * wire.go): the opened path always, and either the place the server said at
 * the moment of asking or why it did not say one. The place is taken only
 * when it is whole (a path, a search order and a user); otherwise the window
 * says that where the statements would run is not known, and never shows the
 * opened path in its stead.
 */
export function confirmTarget(wire: ConfirmTargetWire | undefined): ConfirmTarget | null {
  if (!wire || typeof wire !== 'object' || !strings(wire.opened_path)) return null;
  const p = wire.place;
  const place = p && typeof p === 'object' && strings(p.path) && strings(p.search) && typeof p.user === 'string' ? { path: p.path, search: p.search, user: p.user } : null;
  const placeUnknown: PlaceUnknown | null =
    place !== null ? null : wire.place_unknown === 'not_now' || wire.place_unknown === 'error' ? wire.place_unknown : 'other';
  return { connection: wire.connection ?? null, openedPath: wire.opened_path, place, placeUnknown };
}

/** The code used when the program does not answer at all. */
export const NO_ANSWER = 'no_answer';

/**
 * The page's own code: a request that was not sent, because a request before
 * it got no answer and none has been answered since (lib/reach.ts). Nothing of
 * it reached the program.
 */
export const NOT_SENT = 'not_sent';

/**
 * The page's own codes for an answer of the door (the panel way, lib/door.ts):
 * the panel cannot pass requests on right now (a marked 429, or a marked 503
 * with Retry-After; the request may still have been passed on, see
 * ApiError.unanswered), or the window is over and the page is leaving for the
 * door's page. The door's words of an end are never kept or shown.
 */
export const DOOR_HOLD = 'door_hold';
export const DOOR_LEFT = 'door_left';

/**
 * The one question every screen asks of a failed request that may have
 * changed something: was it sent, or may it have been, without an answer
 * that says what came of it, and if so what may it have done ('run': it may
 * or may not have run; 'done': it may or may not have been done)? So for a
 * request that was sent and got no answer at all (NO_ANSWER), and for one the
 * panel's door held after passing it on or without saying that it did not
 * (DOOR_HOLD, lib/door.ts, passedOn). null otherwise: it was not sent, the
 * door said it did not pass it on, it changes nothing (a read, a plan), or the
 * answer says what happened. A request with an unknown outcome is never said
 * as failed or as done, and the same thing is never offered again as if it
 * had not run.
 */
export function unknownOutcome(err: unknown): 'run' | 'done' | null {
  if (!(err instanceof ApiError) || (err.code !== NO_ANSWER && err.code !== DOOR_HOLD)) return null;
  return err.unanswered === 'run' || err.unanswered === 'done' ? err.unanswered : null;
}

/**
 * The door's own sentence to show beside the page's words of a request whose
 * outcome is not known (unknownOutcome): only when the door said that it
 * passed the request on ('yes'). A door that did not say ('unsaid') wrote its
 * sentence without knowing either, and it never stands beside "it is not
 * known whether it ran". null otherwise.
 */
export function asideWords(err: unknown): DoorWords | null {
  return err instanceof ApiError && err.code === DOOR_HOLD && err.doorSent === 'yes' && unknownOutcome(err) !== null ? err.doorWords : null;
}

/** The page's own code: a body over BODY_MAX, which was not sent. */
export const BODY_TOO_LARGE = 'body_too_large';
/** The largest body the page sends, in UTF-8 bytes: the program's own bound (maxBody, internal/core/httpapi/server.go). */
export const BODY_MAX = 1 << 20;

/** A body's size as it is sent: UTF-8 bytes, not characters. */
export function bodyBytes(body: string): number {
  return new TextEncoder().encode(body).length;
}

/** The most requests of the screens under way at once in the panel way (the door takes eight of a window). */
export const PANEL_IN_FLIGHT = 6;

export type Method = 'GET' | 'POST' | 'PUT' | 'DELETE';

/** The answer to a file sent (Env.upload). */
export interface UploadAnswer {
  status: number;
  headers: Headers;
  text: string;
}

/**
 * Sends a file as a PUT request's body, telling its progress: sent bytes of
 * total. It rejects with a TypeError when no answer came, and with an
 * AbortError when the signal stopped it.
 */
export type UploadFn = (path: string, headers: Record<string, string>, body: Blob, progress: (sent: number, total: number) => void, signal: AbortSignal) => Promise<UploadAnswer>;

/** What the client needs from the browser; tests give their own. */
export interface Env {
  fetch: (input: string, init: RequestInit) => Promise<Response>;
  storage: Pick<Storage, 'getItem' | 'setItem' | 'removeItem'> | null;
  /** The window's headers for a request (lib/windowKey.ts); none when absent. */
  windowHeaders?: (path: string) => Record<string, string>;
  /** The timers raw()'s time limit runs on; the browser's when absent. */
  timers?: Pick<Timers, 'setTimeout' | 'clearTimeout'>;
  /** Sends a file with its progress; the browser's XMLHttpRequest when absent (fetch tells no progress of a body). */
  upload?: UploadFn;
}

/** The headers of an XMLHttpRequest's answer, as fetch's Headers. */
function headersOf(raw: string): Headers {
  const h = new Headers();
  for (const line of raw.trim().split(/[\r\n]+/)) {
    const at = line.indexOf(':');
    if (at <= 0) continue;
    try {
      h.append(line.slice(0, at).trim(), line.slice(at + 1).trim());
    } catch {
      // A header fetch would not take is left out.
    }
  }
  return h;
}

/** The browser's way to send a file with its progress. */
const xhrUpload: UploadFn = (path, headers, body, progress, signal) =>
  new Promise<UploadAnswer>((resolve, reject) => {
    if (signal.aborted) {
      reject(new DOMException('The request was stopped.', 'AbortError'));
      return;
    }
    const x = new XMLHttpRequest();
    x.open('PUT', path);
    for (const [k, v] of Object.entries(headers)) x.setRequestHeader(k, v);
    x.upload.onprogress = (e) => progress(e.loaded, e.lengthComputable ? e.total : body.size);
    x.onload = () => resolve({ status: x.status, headers: headersOf(x.getAllResponseHeaders()), text: x.responseText });
    x.onerror = () => reject(new TypeError('no answer'));
    x.onabort = () => reject(new DOMException('The request was stopped.', 'AbortError'));
    signal.addEventListener('abort', () => x.abort(), { once: true });
    x.send(body);
  });

/**
 * The file name a download's answer offers (Content-Disposition), or ''.
 * Taken only by the one rule of a saved name (lib/transfer.ts, safeFileName).
 */
export function offeredName(disposition: string | null): string {
  // The quotes are written \x22: a quote before the expression's closing
  // slash would read as a path to the check of the built page's addresses.
  const m = /filename=\x22([^\x22]*)\x22/.exec(disposition ?? '');
  return m ? safeFileName(m[1]!) : '';
}

/**
 * How long a raw read (the way's first request, the door's clock, the end
 * before the way back) may take, its answer's body included. Past it the
 * read is stopped and counts as no answer: a read that never answers never
 * holds the page (lib/doorClock.ts).
 */
export const RAW_LIMIT_MS = 15_000;

const ownTimers: Pick<Timers, 'setTimeout' | 'clearTimeout'> = {
  setTimeout: (fn, ms) => globalThis.setTimeout(fn, ms),
  clearTimeout: (handle) => globalThis.clearTimeout(handle as ReturnType<typeof globalThis.setTimeout>),
};

const NOTHING: RawAnswer = { status: 0, marked: false, retryAfter: false, data: null };

function browserEnv(): Env {
  let storage: Env['storage'] = null;
  try {
    storage = window.sessionStorage;
  } catch {
    storage = null;
  }
  return { fetch: (input, init) => window.fetch(input, init), storage, windowHeaders };
}

/** One answer as the way and the door's clock read it: status 0 when nothing answered. */
export interface RawAnswer {
  status: number;
  marked: boolean;
  retryAfter: boolean;
  data: unknown;
}

export interface RawOptions {
  /** Sent even after close(): the door's state, asked once after the program's own end. */
  evenClosed?: boolean;
  /** Headers of the request's own (the start code, lib/windowKey.ts). */
  headers?: Record<string, string>;
  /** A POST with no body at all (the door's start and end routes). */
  noBody?: boolean;
  /** The request goes on when the page leaves (the end before the way back). */
  keepalive?: boolean;
}

export class Client {
  private readonly env: Env;
  private storage: Env['storage'];
  private memoryKey: string | null = null;
  private readonly endedListeners = new Set<() => void>();
  private readonly doorListeners = new Set<(reading: DoorReading) => void>();
  private readonly answerListeners = new Set<(reading: DoorReading, sent: number, sentSoFar: number, changes: boolean) => void>();
  private readonly missListeners = new Set<(sent: number, sentSoFar: number) => void>();
  /** Requests of the screens sent so far (each numbered as it goes). */
  private sentCount = 0;
  /** Requests of the screens asked and not yet answered: under way, or waiting their turn. */
  private inFlight = 0;
  /** Requests of the screens under way. */
  private active = 0;
  private limit = Number.POSITIVE_INFINITY;
  private readonly waiting: Array<() => void> = [];
  private closed = false;

  constructor(env?: Env) {
    this.env = env ?? browserEnv();
    this.storage = this.env.storage;
  }

  /**
   * The panel way: nothing of this client goes to session storage from now
   * on, and what an earlier run of the stand-alone way on this origin kept
   * there is neither used nor left.
   */
  memoryOnly(): void {
    this.forgetKey();
    this.storage = null;
  }

  /** The sign-in is over for this page: nothing more is sent, and a late answer changes nothing. */
  close(): void {
    this.closed = true;
    this.forgetKey();
  }

  /** The panel way: at most n requests of the screens under way at once; the others wait their turn, in order. */
  inFlightLimit(n: number): void {
    this.limit = n;
  }

  /** Whether a request of the screens is under way (or waits its turn). */
  busy(): boolean {
    return this.inFlight > 0;
  }

  /** Called with the door's reading of a marked answer to a request of the screens (lib/door.ts). */
  onDoor(listener: (reading: DoorReading) => void): () => void {
    this.doorListeners.add(listener);
    return () => this.doorListeners.delete(listener);
  }

  /**
   * Called with the door's reading of every answer to a request of the
   * screens, marked or not: sent is the request's number in the order the
   * requests were sent (from 1), sentSoFar how many had been sent when the
   * answer came, changes whether the request may change something (its
   * route's unansweredOf is not 'nothing'). A request that got no answer is
   * not heard. What passed the door after it last held is read from this
   * (lib/door.ts, heldAfter).
   */
  onAnswer(listener: (reading: DoorReading, sent: number, sentSoFar: number, changes: boolean) => void): () => void {
    this.answerListeners.add(listener);
    return () => this.answerListeners.delete(listener);
  }

  /**
   * Called for every request of the screens that got no answer at all (the
   * network refused or dropped it; a request the page stopped itself is not
   * one): sent is its number, sentSoFar how many had been sent when it failed
   * (lib/reach.ts).
   */
  onMiss(listener: (sent: number, sentSoFar: number) => void): () => void {
    this.missListeners.add(listener);
    return () => this.missListeners.delete(listener);
  }

  /** How many requests of the screens were sent so far. */
  sent(): number {
    return this.sentCount;
  }

  /**
   * One request whose answer the caller reads itself, mark and all: the
   * first request that learns the way (lib/way.ts), the door's clock
   * (lib/doorClock.ts) and the end before the way back. It is not a request
   * of the screens: busy() does not count it, it waits for no turn, and no
   * listener hears it. After close() it sends nothing, except the one read
   * asked with evenClosed: the door's state, asked once after the program's
   * own end to learn whether the door ended the window. Every raw read has
   * a time limit (RAW_LIMIT_MS): past it, it is stopped and answers as no
   * answer (status 0). A redirect is never followed: it fails as no answer.
   */
  async raw(method: 'GET' | 'POST', path: string, options: RawOptions = {}): Promise<RawAnswer> {
    if (this.closed && !options.evenClosed) return NOTHING;
    const headers: Record<string, string> = { Accept: 'application/json', ...this.env.windowHeaders?.(path), ...options.headers };
    const stopper = new AbortController();
    const init: RequestInit = { method, headers, credentials: 'same-origin', cache: 'no-store', redirect: 'error', signal: stopper.signal };
    if (options.keepalive) init.keepalive = true;
    if (method !== 'GET' && !options.noBody) {
      headers['Content-Type'] = 'application/json';
      headers['X-CDM-Request'] = '1';
      init.body = '{}';
    }
    const timers = this.env.timers ?? ownTimers;
    let late: unknown = null;
    // The limit holds even against a fetch that does not heed the stop.
    const limit = new Promise<RawAnswer>((resolve) => {
      late = timers.setTimeout(() => {
        stopper.abort();
        resolve(NOTHING);
      }, RAW_LIMIT_MS);
    });
    try {
      return await Promise.race([this.rawAnswer(path, init), limit]);
    } finally {
      timers.clearTimeout(late);
    }
  }

  private async rawAnswer(path: string, init: RequestInit): Promise<RawAnswer> {
    let res: Response;
    try {
      res = await this.env.fetch(path, init);
    } catch {
      return NOTHING;
    }
    let data: unknown = null;
    try {
      const text = await res.text();
      data = text === '' ? null : JSON.parse(text);
    } catch {
      data = null;
    }
    return { status: res.status, marked: isMarked(res.headers), retryAfter: res.headers.get('Retry-After') !== null, data };
  }

  private key(): string | null {
    try {
      return this.storage?.getItem(PAGE_KEY_STORAGE) ?? this.memoryKey;
    } catch {
      return this.memoryKey;
    }
  }

  private keepKey(value: string): void {
    this.memoryKey = value;
    try {
      this.storage?.setItem(PAGE_KEY_STORAGE, value);
    } catch {
      // Storage refused (a private window may): the key lives in memory
      // until the page is reloaded.
    }
  }

  /** Forgets the page key: after sign-out, or when the sign-in has ended. */
  forgetKey(): void {
    this.memoryKey = null;
    try {
      this.storage?.removeItem(PAGE_KEY_STORAGE);
    } catch {
      // Nothing to forget.
    }
  }

  /** Called when a request answers that the sign-in has ended. */
  onSignInEnded(listener: () => void): () => void {
    this.endedListeners.add(listener);
    return () => this.endedListeners.delete(listener);
  }

  async request<T>(method: Method, path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
    if (this.closed) throw new ApiError(401, { code: 'sign_in_required', message: '' });
    // The body is measured before the request waits or goes: one over the
    // bound never leaves the page.
    let text: string | null = null;
    if (method !== 'GET') {
      text = JSON.stringify(body ?? {});
      if (bodyBytes(text) > BODY_MAX) throw new ApiError(413, { code: BODY_TOO_LARGE, message: '' });
    }
    return this.inTurn(signal, () => this.send<T>(method, path, text, signal));
  }

  /** Runs one request of the screens in its turn, counted as under way. */
  private async inTurn<T>(signal: AbortSignal | undefined, go: () => Promise<T>): Promise<T> {
    this.inFlight += 1;
    try {
      // With room, the request goes at once (in this same turn of the event
      // loop); otherwise it waits behind the ones asked before it.
      if (this.active < this.limit && this.waiting.length === 0) this.active += 1;
      else await this.turn(signal);
      try {
        if (this.closed) throw new ApiError(401, { code: 'sign_in_required', message: '' });
        return await go();
      } finally {
        // A request stopped under way frees its place at once, though the
        // door may count it a moment longer. Kept so on purpose: at worst
        // the door answers a request over its eight a 429, which is passing
        // (shown in place, the window kept), and the screens are not held
        // back by a request nobody waits for.
        this.done();
      }
    } finally {
      this.inFlight -= 1;
    }
  }

  /**
   * Sends a file as the body of a PUT (the import's file, internal/core/
   * httpapi/transfer.go: application/octet-stream), telling its progress. It
   * is a request of the screens as any other: counted, heard by the
   * listeners, its answer read as request() reads one. It is never sent again
   * by itself: one that got no answer fails with NO_ANSWER, "done" (it may or
   * may not have arrived).
   */
  upload<T>(path: string, body: Blob, progress: (sent: number, total: number) => void, signal: AbortSignal): Promise<T> {
    if (this.closed) return Promise.reject(new ApiError(401, { code: 'sign_in_required', message: '' }));
    return this.inTurn(signal, async () => {
      const { headers, key } = this.headersFor(path);
      headers['Content-Type'] = 'application/octet-stream';
      headers['X-CDM-Request'] = '1';
      const number = ++this.sentCount;
      let a: UploadAnswer;
      try {
        a = await (this.env.upload ?? xhrUpload)(path, headers, body, progress, signal);
      } catch (err) {
        if (err instanceof DOMException && err.name === 'AbortError') throw err;
        if (!this.closed) for (const listener of this.missListeners) listener(number, this.sentCount);
        throw new ApiError(0, { code: NO_ANSWER, message: '' }, { unanswered: unansweredOf('PUT', path) });
      }
      if (this.closed) throw new ApiError(401, { code: 'sign_in_required', message: '' });
      return this.answered<T>(a.status, a.headers, a.status === 204 ? '' : a.text, key, number, unansweredOf('PUT', path));
    });
  }

  /**
   * Fetches a file the program offers (an export's, GET /transfers/{id}/file)
   * whole, with the name the answer offers. A request of the screens as any
   * other; an error answer is read as request() reads one.
   */
  download(path: string, signal?: AbortSignal): Promise<{ blob: Blob; name: string }> {
    if (this.closed) return Promise.reject(new ApiError(401, { code: 'sign_in_required', message: '' }));
    return this.inTurn(signal, async () => {
      const { headers, key } = this.headersFor(path);
      const init: RequestInit = { method: 'GET', headers, credentials: 'same-origin', cache: 'no-store', redirect: 'error' };
      if (signal) init.signal = signal;
      const number = ++this.sentCount;
      let res: Response;
      let blob: Blob | null = null;
      try {
        res = await this.env.fetch(path, init);
        if (res.ok && !isMarked(res.headers)) blob = await res.blob();
      } catch (err) {
        if (err instanceof DOMException && err.name === 'AbortError') throw err;
        if (!this.closed) for (const listener of this.missListeners) listener(number, this.sentCount);
        throw new ApiError(0, { code: NO_ANSWER, message: '' }, { unanswered: 'nothing' });
      }
      if (this.closed) throw new ApiError(401, { code: 'sign_in_required', message: '' });
      if (blob !== null) {
        const door = readDoorAnswer(res.status, res.headers, null);
        for (const listener of this.answerListeners) listener(door, number, this.sentCount, false);
        return { blob, name: offeredName(res.headers.get('Content-Disposition')) };
      }
      await this.answered<unknown>(res.status, res.headers, res.status === 204 ? '' : await res.text(), key, number, 'nothing');
      // An answer that is neither the file nor an error is not one the page can use.
      throw new ApiError(res.status, { code: 'unknown', message: '' });
    });
  }

  /** The headers of a request of the screens: the window's, and the page key. */
  private headersFor(path: string): { headers: Record<string, string>; key: string | null } {
    const headers: Record<string, string> = { Accept: 'application/json', ...this.env.windowHeaders?.(path) };
    const key = this.key();
    if (key) headers[PAGE_KEY_HEADER] = key;
    return { headers, key };
  }

  /** Waits for the request's turn, after the ones asked before it. */
  private turn(signal?: AbortSignal): Promise<void> {
    if (signal?.aborted) return Promise.reject(new DOMException('The request was stopped.', 'AbortError'));
    return new Promise<void>((resolve, reject) => {
      const go = () => {
        signal?.removeEventListener('abort', stop);
        this.active += 1;
        resolve();
      };
      const stop = () => {
        const at = this.waiting.indexOf(go);
        if (at >= 0) this.waiting.splice(at, 1);
        reject(new DOMException('The request was stopped.', 'AbortError'));
      };
      signal?.addEventListener('abort', stop, { once: true });
      this.waiting.push(go);
    });
  }

  /** A request is answered (or failed): the next one waiting takes its turn. */
  private done(): void {
    this.active -= 1;
    if (this.active < this.limit) this.waiting.shift()?.();
  }

  private async send<T>(method: Method, path: string, text: string | null, signal?: AbortSignal): Promise<T> {
    const { headers, key } = this.headersFor(path);
    const init: RequestInit = { method, headers, credentials: 'same-origin', cache: 'no-store', redirect: 'error' };
    if (signal) init.signal = signal;
    if (text !== null) {
      headers['Content-Type'] = 'application/json';
      headers['X-CDM-Request'] = '1';
      init.body = text;
    }

    const number = ++this.sentCount;
    let res: Response;
    try {
      res = await this.env.fetch(path, init);
    } catch (err) {
      if (err instanceof DOMException && err.name === 'AbortError') throw err;
      if (!this.closed) for (const listener of this.missListeners) listener(number, this.sentCount);
      throw new ApiError(0, { code: NO_ANSWER, message: '' }, { unanswered: unansweredOf(method, path) });
    }

    // An answer that comes after the page's sign-in is over changes nothing.
    if (this.closed) throw new ApiError(401, { code: 'sign_in_required', message: '' });
    return this.answered<T>(res.status, res.headers, res.status === 204 ? '' : await res.text(), key, number, unansweredOf(method, path));
  }

  /**
   * Reads one answer to a request of the screens: its key, the door's mark,
   * the program's error, a 401. unanswered: what the request may have done
   * when its outcome is not known (lib/routes.ts, unansweredOf).
   */
  private answered<T>(status: number, resHeaders: Headers, answered: string, key: string | null, number: number, unanswered: Unanswered): T {
    const newKey = resHeaders.get(PAGE_KEY_HEADER);
    if (newKey) this.keepKey(newKey);

    let data: unknown = null;
    if (answered !== '') {
      try {
        data = JSON.parse(answered);
      } catch {
        data = null;
      }
    }
    // The door's answer (lib/door.ts): only a marked one is followed, and
    // never reaches the program's error handling below. A hold carries what
    // the request may have done, unless the door said it did not pass it on.
    const door = readDoorAnswer(status, resHeaders, data);
    for (const listener of this.answerListeners) listener(door, number, this.sentCount, unanswered !== 'nothing');
    if (door.kind === 'hold') {
      for (const listener of this.doorListeners) listener(door);
      throw new ApiError(status, { code: DOOR_HOLD, message: '' }, { doorWords: door.words, doorSent: door.sent, unanswered: passedOn(door.sent) ? unanswered : 'nothing' });
    }
    if (door.kind === 'leave') {
      for (const listener of this.doorListeners) listener(door);
      throw new ApiError(status, { code: DOOR_LEFT, message: '' });
    }
    if (status === 204) return undefined as T;
    if (status >= 200 && status < 300) return data as T;

    const answer = (data ?? {}) as { error?: Partial<ErrorBody>; statements?: Statement[]; confirmation?: string; statements_total?: number; target?: ConfirmTargetWire };
    const err = new ApiError(status, answer.error ?? { code: 'unknown', message: '' }, {
      statements: answer.statements,
      confirmation: answer.confirmation,
      statementsTotal: answer.statements_total,
      target: answer.target,
    });
    // Any 401 means this page is not signed in (any more): the page ends
    // its signed-in screens at once, whatever the code says. The listeners
    // exist only while the page is signed in, so a wrong password on the
    // sign-in screen ends nothing. A 401 that answers a request sent under
    // an earlier sign-in (a call the next sign-in cut while it was under
    // way) says nothing of the present one, and ends nothing.
    if (err.status === 401 && this.key() === key) {
      this.forgetKey();
      for (const listener of this.endedListeners) listener();
    }
    throw err;
  }

  get<T>(path: string, signal?: AbortSignal): Promise<T> {
    return this.request<T>('GET', path, undefined, signal);
  }

  post<T>(path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
    return this.request<T>('POST', path, body, signal);
  }

  put<T>(path: string, body?: unknown): Promise<T> {
    return this.request<T>('PUT', path, body);
  }

  del<T>(path: string): Promise<T> {
    return this.request<T>('DELETE', path);
  }
}

/** The path of a route under a saved connection. Identifiers are escaped. */
export function connectionPath(id: string, rest = ''): string {
  return `/api/v1/connections/${encodeURIComponent(id)}${rest}`;
}

export function consolePath(connId: string, consoleId: string, rest = ''): string {
  return connectionPath(connId, `/consoles/${encodeURIComponent(consoleId)}${rest}`);
}
