// Guidance for a failure, chosen by its stable code (docs/DRIVER-MODEL.md,
// "Errors"): what happened, who acts, what to do next. The engine's own words
// are shown beside it, never instead of it.
//
// Two families of codes share the answers: the tool's own and the engine's.
// An engine's error comes with status 422; the tool also answers some of its
// own refusals with 422 (a password too short, a secret that must be given
// again, a script too long), and the same code not_found is the tool's with
// status 404 and the engine's with 422. So the family is chosen by the status
// and the code together.
//
// Pattern from the owner's catalogue, entry D (celikpanel, operation guidance:
// docs/OPERATION-GUIDANCE.md and web/src/components/kit/rows/Guidance.tsx at
// commit 10020d034, read here at 88d877b23 on 2026-12-04): a title, then Why,
// Who acts and Next step; an unknown code gets a neutral sentence and the code
// under the technical details.

import { ApiError, NO_ANSWER } from './api.ts';
import type { TextKey } from '../i18n/i18n.ts';
import type { ErrorBody } from './wire.ts';

export type Who = 'you' | 'dbadmin' | 'nobody';

export interface Explained {
  title: TextKey;
  next: TextKey;
  who: Who;
  /** The program's or the engine's own words, when they add something. */
  words: string;
  /** Whose words they are: the database's for an engine's error, else the program's. */
  wordsFrom: 'program' | 'database';
  /** For the technical details. */
  code: string;
  state: string;
}

const TOOL: Record<string, Who> = {
  setup_required: 'you',
  already_set_up: 'you',
  wrong_setup_code: 'you',
  sign_in_required: 'you',
  wrong_password: 'you',
  too_many_attempts: 'nobody',
  password_too_short: 'you',
  password_too_long: 'you',
  too_many_requests: 'nobody',
  secret_required: 'you',
  record_damaged: 'you',
  edited_elsewhere: 'you',
  invalid_request: 'you',
  not_found: 'you',
  not_open: 'you',
  // An engine's "not at this moment" (409): a statement of the console is
  // running or its outcome is open, or the server will not answer in the
  // console's present state. Nothing was changed.
  not_now: 'you',
  // The page's own: a request stopped because the connection was changed elsewhere (lib/guard.ts).
  changed_elsewhere: 'you',
  busy: 'you',
  too_many_consoles: 'you',
  too_many_connections: 'you',
  too_many_tests: 'you',
  script_too_long: 'you',
  forbidden: 'you',
  wrong_host: 'you',
  request_timeout: 'you',
  internal_error: 'you',
  [NO_ANSWER]: 'you',
};

const ENGINE: Record<string, Who> = {
  sign_in_refused: 'you',
  unreachable: 'you',
  tls_failed: 'you',
  permission_denied: 'dbadmin',
  not_found: 'you',
  statement_rejected: 'you',
  constraint_violated: 'you',
  time_limit: 'you',
  stopped: 'nobody',
  connection_lost: 'you',
  not_supported: 'nobody',
  engine_error: 'you',
  // Set by the tool on a statement whose result passed the size the tool
  // returns; it arrives among a run's statement results.
  result_too_large: 'you',
};

/** The tool's own codes that come with status 422. */
const TOOL_422 = new Set(['password_too_short', 'password_too_long', 'secret_required', 'script_too_long']);

export const TOOL_CODES = Object.keys(TOOL);
export const ENGINE_CODES = Object.keys(ENGINE);

/** Codes whose program message is a fixed sentence the screens already say better. */
const QUIET = new Set([
  'sign_in_required',
  'wrong_password',
  'wrong_setup_code',
  'too_many_attempts',
  'too_many_requests',
  'password_too_short',
  'password_too_long',
  'not_open',
  'changed_elsewhere',
  'record_damaged',
  'edited_elsewhere',
  NO_ANSWER,
]);

export function isEngineError(err: ApiError): boolean {
  return err.status === 422 && !TOOL_422.has(err.code);
}

export function explain(err: unknown): Explained {
  if (!(err instanceof ApiError)) {
    return { title: 'err.tool.unknown.title', next: 'err.tool.unknown.next', who: 'you', words: '', wordsFrom: 'program', code: 'unknown', state: '' };
  }
  const engine = isEngineError(err);
  const table = engine ? ENGINE : TOOL;
  const who = table[err.code];
  const family = engine ? 'engine' : 'tool';
  const code = who !== undefined ? err.code : 'unknown';
  return {
    title: `err.${family}.${code}.title` as TextKey,
    next: `err.${family}.${code}.next` as TextKey,
    who: who ?? 'you',
    words: QUIET.has(err.code) ? '' : err.detail,
    // result_too_large arrives among the engine's answers but is the program's own.
    wordsFrom: engine && err.code !== 'result_too_large' ? 'database' : 'program',
    code: err.code,
    state: err.state,
  };
}

/** The error of one statement inside a run's answer, as an engine's error. */
export function statementError(body: ErrorBody): ApiError {
  return new ApiError(422, body);
}

/** The keys explain() can return, for the catalogue tests. */
export function allExplainKeys(): string[] {
  const keys: string[] = [];
  for (const [family, codes] of [['tool', [...TOOL_CODES, 'unknown']], ['engine', [...ENGINE_CODES, 'unknown']]] as const) {
    for (const code of codes) keys.push(`err.${family}.${code}.title`, `err.${family}.${code}.next`);
  }
  return keys;
}
