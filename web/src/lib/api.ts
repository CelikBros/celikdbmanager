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

import type { Caution, ConfirmTarget, ConfirmTargetWire, ErrorBody, PlaceUnknown, Statement } from './wire.ts';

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

  constructor(
    status: number,
    body: Partial<ErrorBody>,
    extra: { statements?: Statement[]; confirmation?: string; statementsTotal?: number; target?: ConfirmTargetWire } = {},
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
  }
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

export type Method = 'GET' | 'POST' | 'PUT' | 'DELETE';

/** What the client needs from the browser; tests give their own. */
export interface Env {
  fetch: (input: string, init: RequestInit) => Promise<Response>;
  storage: Pick<Storage, 'getItem' | 'setItem' | 'removeItem'> | null;
}

function browserEnv(): Env {
  let storage: Env['storage'] = null;
  try {
    storage = window.sessionStorage;
  } catch {
    storage = null;
  }
  return { fetch: (input, init) => window.fetch(input, init), storage };
}

export class Client {
  private readonly env: Env;
  private memoryKey: string | null = null;
  private readonly endedListeners = new Set<() => void>();

  constructor(env?: Env) {
    this.env = env ?? browserEnv();
  }

  private key(): string | null {
    try {
      return this.env.storage?.getItem(PAGE_KEY_STORAGE) ?? this.memoryKey;
    } catch {
      return this.memoryKey;
    }
  }

  private keepKey(value: string): void {
    this.memoryKey = value;
    try {
      this.env.storage?.setItem(PAGE_KEY_STORAGE, value);
    } catch {
      // Storage refused (a private window may): the key lives in memory
      // until the page is reloaded.
    }
  }

  /** Forgets the page key: after sign-out, or when the sign-in has ended. */
  forgetKey(): void {
    this.memoryKey = null;
    try {
      this.env.storage?.removeItem(PAGE_KEY_STORAGE);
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
    const headers: Record<string, string> = { Accept: 'application/json' };
    const key = this.key();
    if (key) headers[PAGE_KEY_HEADER] = key;
    const init: RequestInit = { method, headers, credentials: 'same-origin', cache: 'no-store', redirect: 'error' };
    if (signal) init.signal = signal;
    if (method !== 'GET') {
      headers['Content-Type'] = 'application/json';
      headers['X-CDM-Request'] = '1';
      init.body = JSON.stringify(body ?? {});
    }

    let res: Response;
    try {
      res = await this.env.fetch(path, init);
    } catch (err) {
      if (err instanceof DOMException && err.name === 'AbortError') throw err;
      throw new ApiError(0, { code: NO_ANSWER, message: '' });
    }

    const newKey = res.headers.get(PAGE_KEY_HEADER);
    if (newKey) this.keepKey(newKey);

    if (res.status === 204) return undefined as T;
    let data: unknown = null;
    const text = await res.text();
    if (text !== '') {
      try {
        data = JSON.parse(text);
      } catch {
        data = null;
      }
    }
    if (res.ok) return data as T;

    const answer = (data ?? {}) as { error?: Partial<ErrorBody>; statements?: Statement[]; confirmation?: string; statements_total?: number; target?: ConfirmTargetWire };
    const err = new ApiError(res.status, answer.error ?? { code: 'unknown', message: '' }, {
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
