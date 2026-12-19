// What a request of the screens does on the program's side, by its method and
// path alone (internal/core/httpapi/routes.go, tables.go, definitions.go,
// standalone.go): a read changes nothing; a plan changes nothing either (it
// is shown, and runs only by its identifier); a run runs a change or a
// statement; everything else (saving, deleting, opening, closing, stopping,
// signing out) does something. The page never asks the engine which.

/** The reads of a connection: POST routes under /api/v1/connections/{id}/ that change nothing (paths and names travel in the body). */
export const CONNECTION_READS: ReadonlySet<string> = new Set(['list', 'describe', 'kinds', 'outline', 'facts', 'section', 'read', 'count', 'tables/form', 'tables/describe', 'definitions/kinds', 'definitions/read']);

/**
 * The reading routes whose body's open_only the program reads: asked so, they
 * answer not_open instead of signing in (internal/core/httpapi/routes.go,
 * readCall). On any other route the word is not read, and the request may sign in.
 */
export const OPEN_ONLY_READS: ReadonlySet<string> = new Set(['list', 'kinds', 'outline', 'facts', 'section', 'describe', 'read', 'count']);

/** The plans of a connection: they are shown and run only by their identifier, so asking for one changes nothing. */
const CONNECTION_PLANS: ReadonlySet<string> = new Set(['changes/plan', 'tables/plan', 'definitions/plan']);

/** The runs of a connection: a change, a structure, a definition. A console's run is matched apart. */
const CONNECTION_RUNS: ReadonlySet<string> = new Set(['changes/run', 'tables/run', 'definitions/run']);

const UNDER_CONNECTION = /^\/api\/v1\/connections\/[^/]+\/(.+)$/;

/** The part of a path after /api/v1/connections/{id}/; null for a path outside one connection. */
export function connectionRest(path: string): string | null {
  return UNDER_CONNECTION.exec(path)?.[1] ?? null;
}

/** A job of exports and imports, its routes (internal/core/httpapi/transfer.go): 32 hex digits. */
const JOB = /^\/api\/v1\/transfers\/([0-9a-f]{32})(\/.+)?$/;

/**
 * The reads of exports and imports the page shows by itself: the forms, the
 * sign-in's jobs, and one job. A job's file is not one: it is fetched when
 * the person asks, and never goes later by itself.
 */
export function transferRead(method: string, path: string): boolean {
  if (method !== 'GET') return false;
  if (path === '/api/v1/transfers' || path === '/api/v1/transfers/forms') return true;
  const m = JOB.exec(path);
  return m !== null && m[2] === undefined;
}

/**
 * Whether a request is a read the page shows by itself: the saved connections,
 * the drivers and their texts, a connection's activity list, the POST reads of
 * a connection, and the reads of exports and imports (transferRead). Such a
 * read may wait on the page while the program cannot be reached, and be sent
 * again once it answers (lib/reach.ts): sending it again changes nothing, and
 * none of them extends a sign-in (routes.go: only POST /presence does; in the
 * panel way only the door's activity call). A connection read alone (GET
 * /api/v1/connections/{id}) is not one: it is the check before a change
 * (lib/guard.ts), which must never wait and go later.
 */
export function waitsForAnswer(method: string, path: string): boolean {
  const rest = connectionRest(path);
  if (transferRead(method, path)) return true;
  if (method === 'GET') return path === '/api/v1/connections' || path === '/api/v1/drivers' || /^\/api\/v1\/texts\/[^/]+$/.test(path) || rest === 'activity';
  return method === 'POST' && rest !== null && CONNECTION_READS.has(rest);
}

/**
 * What a request that was sent and got no answer may have done:
 *   nothing  a read or a plan: nothing was changed by it;
 *   run      a run of a change, of a console's statements, of an import, or
 *            the start of an export: it may or may not have run;
 *   done     anything else (the start of an import, a file sent, a stop, a
 *            removal): it may or may not have been done.
 */
export type Unanswered = 'nothing' | 'run' | 'done';

export function unansweredOf(method: string, path: string): Unanswered {
  if (method === 'GET') return 'nothing';
  if (method === 'POST' && path === '/api/v1/connections/test') return 'nothing';
  const rest = connectionRest(path);
  if (method === 'POST' && rest !== null) {
    if (CONNECTION_READS.has(rest) || CONNECTION_PLANS.has(rest)) return 'nothing';
    if (CONNECTION_RUNS.has(rest) || /^consoles\/[^/]+\/run$/.test(rest) || rest === 'exports') return 'run';
  }
  if (method === 'POST' && JOB.exec(path)?.[2] === '/run') return 'run';
  return 'done';
}
