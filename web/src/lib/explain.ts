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
// Taken from the owner's catalogue, entry D (operation guidance): a title, then
// Why, Who acts and Next step; an unknown code gets a neutral sentence and the
// code under the technical details.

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
  // Eight answers that may be large are being made already (429).
  too_many_answers: 'you',
  // No more connections can be saved: the count, or the store's size (409).
  store_full: 'you',
  secret_required: 'you',
  record_damaged: 'you',
  edited_elsewhere: 'you',
  invalid_request: 'you',
  not_found: 'you',
  not_open: 'you',
  // An engine's "not at this moment" (409): nothing was changed, and it may
  // be answered later. The reasons are the driver's (engine.CodeNotNow,
  // internal/engine/query.go, Place): among them a statement of the console
  // running or its outcome open, a failed transaction, a session whose search
  // order holds more names than the program reads, or a statement time limit
  // shorter than the question's inside a transaction; the texts name none as
  // the only one.
  not_now: 'you',
  // A read of structure or of rows waited past its lock limit behind another
  // session's lock on the object (engine.CodeLocked, 409): nothing was
  // changed, and a later try may be answered.
  locked: 'you',
  // A read or count refused until the relation's caution is accepted
  // (engine.CodeCaution, 409). The Data tab asks with the caution the
  // answer carries (lib/caution.ts); this is said only when an answer
  // carries none the page can show.
  caution: 'you',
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
  // The server let the sign-in through without checking the password, or no
  // password was given (engine.CodeNoPasswordCheck, internal/engine/errors.go):
  // the remedy is the server's rule and the account, so its administrator's.
  // With no password at all, the person gives one (explain's passwordGiven).
  no_password_check: 'dbadmin',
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
  'too_many_answers',
  'store_full',
  'sign_in_required',
  'wrong_password',
  'wrong_setup_code',
  'too_many_attempts',
  'too_many_requests',
  'password_too_short',
  'password_too_long',
  'not_open',
  'caution',
  'changed_elsewhere',
  'record_damaged',
  'edited_elsewhere',
  NO_ANSWER,
]);

export function isEngineError(err: ApiError): boolean {
  return err.status === 422 && !TOOL_422.has(err.code);
}

/**
 * What the screen knows besides the error. passwordGiven: whether the sign-in
 * that failed had a password, typed or saved; when it had none, a
 * no_password_check says only that a password is needed (the driver refuses
 * a sign-in without one before any connection is made).
 */
export interface ExplainContext {
  passwordGiven?: boolean;
}

export const NO_PASSWORD_CHECK = 'no_password_check';
export const LOCKED = 'locked';

export function explain(err: unknown, context: ExplainContext = {}): Explained {
  if (!(err instanceof ApiError)) {
    return { title: 'err.tool.unknown.title', next: 'err.tool.unknown.next', who: 'you', words: '', wordsFrom: 'program', code: 'unknown', state: '' };
  }
  const engine = isEngineError(err);
  const table = engine ? ENGINE : TOOL;
  const who = table[err.code];
  const family = engine ? 'engine' : 'tool';
  const code = who !== undefined ? err.code : 'unknown';
  if (engine && err.code === NO_PASSWORD_CHECK && context.passwordGiven === false) {
    return {
      title: 'err.engine.no_password_check.none.title',
      next: 'err.engine.no_password_check.none.next',
      who: 'you',
      words: '',
      wordsFrom: 'program',
      code: err.code,
      state: err.state,
    };
  }
  return {
    title: `err.${family}.${code}.title` as TextKey,
    next: `err.${family}.${code}.next` as TextKey,
    who: who ?? 'you',
    words: QUIET.has(err.code) ? '' : err.detail,
    // result_too_large arrives among the engine's answers but is the
    // program's own; no_password_check is said in the driver's words, not
    // the database's. locked comes with 409, not 422, but its message is the
    // engine's own (engine.Error.Message, written as it is by the core's
    // fail for CodeLocked, with the engine's state).
    wordsFrom: (engine && err.code !== 'result_too_large' && err.code !== NO_PASSWORD_CHECK) || err.code === LOCKED ? 'database' : 'program',
    code: err.code,
    state: err.state,
  };
}

/**
 * Whether a failed sign-in is the driver's refusal of a connection that has no
 * password: then it is refused before anything is made (no_password_check),
 * and an edit of the connection gives it one. With a password, the remedy is
 * the server administrator's, and no edit helps.
 */
export function needsPassword(err: unknown, passwordGiven: boolean): boolean {
  return !passwordGiven && err instanceof ApiError && isEngineError(err) && err.code === NO_PASSWORD_CHECK;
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
  keys.push('err.engine.no_password_check.none.title', 'err.engine.no_password_check.none.next');
  return keys;
}
