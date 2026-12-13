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
//
// The connection is read from GET /api/v1/connections/{id}, which answers it
// exactly as an entry of the list, or 404 not_found when it is not saved
// (internal/core/httpapi/routes.go, getConnection). Unlike the list, it is not
// among the eight large answers the program makes at once, so the check is
// not refused while the program is busy with them. Reading extends nothing.

import { ApiError, connectionPath, NO_ANSWER, NOT_SENT, type Client, type Method } from './api.ts';
import type { Connection } from './wire.ts';

/** The page's own code: the connection was changed or deleted since the page read it. */
export const CHANGED_ELSEWHERE = 'changed_elsewhere';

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

export interface GuardHooks {
  /** Resolves when the connection is still the one shown; rejects otherwise (and says so on the page). */
  check: () => Promise<void>;
  /** An answer said that the connection's session is closed; resolves once the page says why. */
  onNotOpen: () => void | Promise<void>;
}

/**
 * A client for one open connection's screens: the same as the page's client,
 * with the check before each request that may sign in, and the not_open
 * answers reported. Concurrent checks share one reading.
 */
export function guardedClient(client: Client, connId: string, hooks: GuardHooks): Client {
  const guarded = Object.create(client) as Client;
  let inFlight: Promise<void> | null = null;
  const check = () => {
    inFlight ??= hooks.check().finally(() => {
      inFlight = null;
    });
    return inFlight;
  };
  guarded.request = async <T>(method: Method, path: string, body?: unknown, signal?: AbortSignal): Promise<T> => {
    if (needsCheck(method, path, connId)) {
      try {
        await check();
      } catch (err) {
        if (err instanceof ApiError && err.status === 0 && err.code === NO_ANSWER) throw new ApiError(0, { code: NOT_SENT, message: '' });
        throw err;
      }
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

/** Whether two records of a connection differ in anything the page names: version, kind, name or a value. */
export function differs(a: Connection, b: Connection): boolean {
  const values = (c: Connection) => JSON.stringify(Object.keys(c.values).sort().map((k) => [k, c.values[k]]));
  return a.id !== b.id || a.version !== b.version || a.driver !== b.driver || a.name !== b.name || values(a) !== values(b);
}
