// What an open connection's screens send goes only to the connection the page
// shows. Another window may edit, delete or close the same connection while
// this page works on it; the program then closes the connection's database
// session. Two things keep the page from working on something else without
// saying so:
//
//   - Before anything that may sign in to the database by itself (every POST
//     under the connection but /open, /close and a console's /stop), the page
//     reads the connection again and compares the stored version with the
//     version it showed. A different version or a missing connection stops the
//     request before it is sent: the program would sign in with the new
//     settings, to what may be another server or database.
//     A check that gets no answer stops the request too: it was not sent, and
//     fails as not sent (NOT_SENT), so that a change is never said as one that
//     may have run when it never left the page.
//   - Any answer not_open for the connection says that its session was closed.
//     An edit or a deletion elsewhere closes it too, so the page reads the
//     connection again first: changed or deleted, it says that; otherwise that
//     the connection was closed. Either way it opens nothing by itself. The
//     request rejects once the page has said which.
//   - The rule of this file, held for every request of the work client that
//     could sign in (couldSignIn: every request checked first but a read on a
//     route that reads open_only, whose body says it; lib/routes.ts,
//     OPEN_ONLY_READS; lib/refresh.ts: a read the page makes by itself; the
//     word on any other route is not read by the program, and exempts
//     nothing): it is sent only if, at the moment it would be sent (after
//     closeSettled, after the check), the connection is open here and nothing
//     has closed or opened it since the request entered this client. The
//     program signs in on the first request that needs it: one sent after the
//     page knows the connection is not open here would open it again on the
//     program, with nothing holding it and nothing to close it. Otherwise it
//     is not sent. Known not open here by then (closed here and known done,
//     found closed after a close of unknown outcome, closed, changed or
//     deleted elsewhere, a new open begun, the page left): given up, as a
//     request the page stopped (AbortError), nothing said where it was asked;
//     the place goes with the connection. A close the person asked for under
//     way (its answer not here yet), or one whose outcome is not known: not
//     sent, it fails in place with the page's own CLOSE_UNKNOWN. A close of
//     unknown outcome from before the request entered is first asked about,
//     by one question that never waits on the page (closeSettled; the request
//     ends within its one answer or refusal). lib/openConn.ts says what moves
//     the connection's state, and why its phase and its round of opens and
//     closes together carry "nothing has closed or opened it since".
//
// The connection is read from GET /api/v1/connections/{id}, which answers it
// exactly as an entry of the list, or 404 not_found when it is not saved
// (internal/core/httpapi/routes.go, getConnection). Unlike the list, it is not
// among the eight large answers the program makes at once, so the check is
// not refused while the program is busy with them. Reading extends nothing.

import { ApiError, connectionPath, NO_ANSWER, NOT_SENT, type Client, type Method } from './api.ts';
import { saysOpenOnly } from './refresh.ts';
import { OPEN_ONLY_READS } from './routes.ts';
import type { Connection } from './wire.ts';

/** The page's own code: the connection was changed or deleted since the page read it. */
export const CHANGED_ELSEWHERE = 'changed_elsewhere';

/**
 * The page's own code: a request that could sign in was not sent, because it
 * is not known whether a close of its connection went through: the close the
 * person asked for is under way, or its outcome is not known (lib/openConn.ts,
 * closeSettled and sendable). Nothing of it reached the program.
 */
export const CLOSE_UNKNOWN = 'close_unknown';

export type Fresh =
  | { kind: 'same'; connection: Connection }
  | { kind: 'changed'; connection: Connection }
  | { kind: 'gone' };

/** Reads one saved connection as it is stored now; null when it is not saved (any more). */
export async function readConnection(client: Pick<Client, 'get'>, id: string): Promise<Connection | null> {
  try {
    return await client.get<Connection>(connectionPath(id));
  } catch (err) {
    if (err instanceof ApiError && err.status === 404 && err.code === 'not_found') return null;
    throw err;
  }
}

/** Reads the connection as it is stored now and compares it with the version the page shows. */
export async function readFresh(client: Pick<Client, 'get'>, id: string, version: number): Promise<Fresh> {
  const now = await readConnection(client, id);
  if (!now) return { kind: 'gone' };
  return now.version === version ? { kind: 'same', connection: now } : { kind: 'changed', connection: now };
}

/** Whether a request may sign in to the database by itself, and so is checked first. */
export function needsCheck(method: Method, path: string, connId: string): boolean {
  const base = connectionPath(connId, '/');
  if (!path.startsWith(base) || method !== 'POST') return false;
  const rest = path.slice(base.length);
  if (rest === 'open' || rest === 'close') return false;
  // Stopping a console's own statement signs in to nothing, and must never wait.
  if (/^consoles\/[^/]+\/stop$/.test(rest)) return false;
  return true;
}

/**
 * Whether a request checked first could sign in: every one but a read on a
 * route that reads open_only (lib/routes.ts, OPEN_ONLY_READS) whose body says
 * it (lib/refresh.ts). The word on any other route is not read by the
 * program, and does not exempt the request.
 */
export function couldSignIn(method: Method, path: string, connId: string, body: unknown): boolean {
  if (!needsCheck(method, path, connId)) return false;
  const rest = path.slice(connectionPath(connId, '/').length);
  return !(OPEN_ONLY_READS.has(rest) && saysOpenOnly(body));
}

export interface GuardHooks {
  /** Resolves when the connection is still the one shown; rejects otherwise (and says so on the page). */
  check: () => Promise<void>;
  /**
   * When a request that could sign in (couldSignIn) enters, ahead of check:
   * resolves with a mark of this moment when the connection is open here and
   * no close of it has an outcome that is not known (or the question about
   * one found it open); rejects otherwise, and the request is not sent.
   */
  closeSettled?: () => Promise<unknown>;
  /**
   * At the moment that request would be sent (after closeSettled, after
   * check), with closeSettled's mark: returns when the connection is still
   * open here and nothing has closed or opened it since; throws otherwise
   * (AbortError, or CLOSE_UNKNOWN), and the request is not sent.
   */
  sendable?: (mark: unknown) => void;
  /**
   * The round of opens and closes the connection is in now (lib/openConn.ts):
   * a check is shared only among requests that ask for it in the same round.
   * A check begun before a close and a new open read the connection against
   * what the earlier open expected; a request of the new open asks its own.
   * Without it, every check on its way is shared.
   */
  round?: () => unknown;
  /** An answer said that the connection's session is closed; resolves once the page says why. */
  onNotOpen: () => void | Promise<void>;
}

/**
 * A client for one open connection's screens: the same as the page's client,
 * with the check before each request that may sign in, and the not_open
 * answers reported. Concurrent checks of the same round (GuardHooks.round)
 * share one reading.
 */
export function guardedClient(client: Client, connId: string, hooks: GuardHooks): Client {
  const guarded = Object.create(client) as Client;
  let inFlight: { round: unknown; reading: Promise<void> } | null = null;
  const check = () => {
    const round = hooks.round?.();
    if (inFlight && inFlight.round === round) return inFlight.reading;
    // A check of an earlier round still on its way is left to the requests that asked for it.
    const mine: { round: unknown; reading: Promise<void> } = {
      round,
      reading: hooks.check().finally(() => {
        if (inFlight === mine) inFlight = null;
      }),
    };
    inFlight = mine;
    return mine.reading;
  };
  guarded.request = async <T>(method: Method, path: string, body?: unknown, signal?: AbortSignal): Promise<T> => {
    if (needsCheck(method, path, connId)) {
      const signs = couldSignIn(method, path, connId, body);
      // Entering: open here, and a close whose outcome is not known settled first; its own error (or a request given up) is not the check's.
      const mark = signs && hooks.closeSettled ? await hooks.closeSettled() : undefined;
      try {
        await check();
      } catch (err) {
        if (err instanceof ApiError && err.status === 0 && err.code === NO_ANSWER) throw new ApiError(0, { code: NOT_SENT, message: '' });
        throw err;
      }
      // About to be sent: still open here, and nothing closed or opened it since it entered (head of this file).
      if (signs) hooks.sendable?.(mark);
    }
    try {
      return await client.request<T>(method, path, body, signal);
    } catch (err) {
      if (err instanceof ApiError && err.code === 'not_open' && path.startsWith(connectionPath(connId, '/'))) {
        await Promise.resolve(hooks.onNotOpen()).catch(() => undefined);
      }
      throw err;
    }
  };
  return guarded;
}

/** The error a stopped request rejects with. */
export function changedError(): ApiError {
  return new ApiError(409, { code: CHANGED_ELSEWHERE, message: '' });
}

/** The error of a request not sent because a close of its connection is under way or has an outcome that is not known. */
export function closeUnknownError(): ApiError {
  return new ApiError(409, { code: CLOSE_UNKNOWN, message: '' });
}

/** Whether two records of a connection differ in anything the page names: version, kind, name or a value. */
export function differs(a: Connection, b: Connection): boolean {
  const values = (c: Connection) => JSON.stringify(Object.keys(c.values).sort().map((k) => [k, c.values[k]]));
  return a.id !== b.id || a.version !== b.version || a.driver !== b.driver || a.name !== b.name || values(a) !== values(b);
}
