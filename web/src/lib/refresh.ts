// A read the page makes by itself (a list refreshed every 30 seconds, a
// document reading its structure again) must never sign in to the database:
// after a close from another window it would open the connection again by
// itself. Such a read says "open_only" (internal/core/httpapi, readCall): the
// program then answers not_open instead of signing in when the connection is
// not open, and that answer goes the way any not_open goes (lib/guard.ts: the
// connection is read again, the page says what happened, nothing is opened).
// A read the person asks for (opening a node, Refresh, Try again, a tab
// shown for the first time) is sent as it is, and signs in where it must.

/** The body of a reading request: marked open_only when the page sends it by itself. */
export function readBody<T extends object>(body: T, self: boolean): T & { open_only?: true } {
  return self ? { ...body, open_only: true } : body;
}

/** Whether a request's body says open_only (readBody): such a read never signs in. */
export function saysOpenOnly(body: unknown): boolean {
  return typeof body === 'object' && body !== null && (body as { open_only?: unknown }).open_only === true;
}
