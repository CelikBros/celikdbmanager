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
//
// The page's own codes (a request it made no answer of, or did not send) are
// the tool's family: NO_ANSWER and DOOR_HOLD of a request whose outcome is not
// known are said as unknown (an open as an open: it is not known whether the
// connection was opened; ExplainContext.open); NOT_SENT and CLOSE_UNKNOWN (not
// sent while a close of the connection has an outcome that is not known,
// lib/guard.ts) as blocked, with nothing of the program's words.

import { ApiError, asideWords, BODY_TOO_LARGE, DOOR_HOLD, DOOR_LEFT, NO_ANSWER, NOT_SENT, unknownOutcome } from './api.ts';
import type { TextKey } from '../i18n/i18n.ts';
import type { DoorWords } from './door.ts';
import { CLOSE_UNKNOWN } from './guard.ts';
import { heldByUnseen } from './statementWait.ts';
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
  /** With privileged_user: each way the database user's rights reach further, in the driver's words. */
  rights: string[];
  /**
   * With DOOR_HOLD of a request whose outcome is no question (one the door
   * said it did not pass on, or one that changes nothing: a read, a plan),
   * when the door said it did not pass it on or did not say (lib/door.ts,
   * doorSent no or unsaid): the door's own sentence, said in place of the
   * title and the next step when it gives one in the person's language
   * (lib/door.ts, doorSentence). Null otherwise, also after a door that said
   * it passed the request on: its sentence speaks of a request that may have
   * been done, and the page's own words for it stand instead (the panel
   * could not bring the answer back: err.tool.door_hold.passed).
   */
  doorWords: DoorWords | null;
  /**
   * With DOOR_HOLD of a request whose outcome is not known (lib/api.ts,
   * unknownOutcome) that the door said it passed on: the door's own sentence,
   * said beside the page's own title and next step, never in their place;
   * null otherwise, also when the door did not say (lib/api.ts, asideWords).
   */
  doorAside: DoorWords | null;
  /**
   * What the person knows of the outcome: failed (nothing was done, or the
   * refusal says what was); unknown (a request was sent, or may have been,
   * and no answer says what came of it: it may or may not have been done);
   * blocked (it was not sent).
   */
  tone: 'failed' | 'unknown' | 'blocked';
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
  // A new administrator password (setup) that is one character repeated, or
  // holds fewer than five different characters (422, with field).
  password_one_character: 'you',
  password_few_characters: 'you',
  // The password is right, but the store of saved connections was changed
  // outside the program; nothing of it was opened (409, at sign-in).
  store_changed: 'you',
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
  // The page's own: not sent, for a request before it got no answer (lib/reach.ts).
  [NOT_SENT]: 'nobody',
  // The page's own: not sent, because it is not known whether a close of its connection went through (lib/guard.ts).
  [CLOSE_UNKNOWN]: 'nobody',
  // The panel way: the sign-in's connections to the database are all in use
  // (409); details say what holds them, and choose the fix (busyNext).
  connection_busy: 'you',
  // The panel way: the server refused a new connection at a limit on
  // connections (503): wait, then the server's administrator.
  connection_limit: 'nobody',
  // The panel way: a place, a plan or a console in a database the
  // registration did not list (403; internal/engine/listed.go).
  database_not_listed: 'you',
  // The page's own, from the door's marked answers (lib/door.ts, lib/api.ts).
  [DOOR_HOLD]: 'nobody',
  [DOOR_LEFT]: 'nobody',
  // The page's own: a body over 1 MiB, not sent (lib/api.ts, BODY_MAX).
  [BODY_TOO_LARGE]: 'you',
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
  // The request ended (stopped, or its time ran out) while a statement ran,
  // and the statement could not be stopped (engine.CodeNotStopped): it ran on
  // to its end, and what it did outside a transaction stands. Not the
  // person's doing: the engine's limit (a stop needs a free connection).
  not_stopped: 'nobody',
  connection_lost: 'you',
  not_supported: 'nobody',
  engine_error: 'you',
  // Set by the tool on a statement whose result passed the size the tool
  // returns; it arrives among a run's statement results.
  result_too_large: 'you',
  // The panel way: the database user's rights reach further than the tool
  // accepts there (422); details name each way, shown beside the fix.
  privileged_user: 'you',
};

/** The tool's own codes that come with status 422. */
const TOOL_422 = new Set(['password_too_short', 'password_too_long', 'password_one_character', 'password_few_characters', 'secret_required', 'script_too_long', 'database_not_listed']);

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
  'password_one_character',
  'password_few_characters',
  'store_changed',
  'not_open',
  'caution',
  'changed_elsewhere',
  'record_damaged',
  'edited_elsewhere',
  NO_ANSWER,
  NOT_SENT,
  CLOSE_UNKNOWN,
  DOOR_HOLD,
  DOOR_LEFT,
  BODY_TOO_LARGE,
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
  /**
   * The failed request is the open of a connection (lib/openConn.ts,
   * openUnknown): an outcome not known is said as an open, that it is not
   * known whether the connection was opened, and that opening again finds out
   * and opens nothing a second time; never "try again".
   */
  open?: boolean;
}

export const NO_PASSWORD_CHECK = 'no_password_check';
export const CONNECTION_BUSY = 'connection_busy';
export const PRIVILEGED_USER = 'privileged_user';

/** What holds a busy sign-in's connections, in the order the fix is chosen by. */
export const BUSY_DETAILS = ['console_transaction', 'console', 'request'] as const;

/**
 * The fix of connection_busy, chosen by what holds the connections; a refusal
 * marked as explained by a console this page may have made without knowing it
 * (lib/statementWait.ts, heldByUnseen) has its own.
 */
function busyNext(err: ApiError): TextKey {
  if (heldByUnseen(err)) return 'err.tool.connection_busy.next_unseen';
  const d = BUSY_DETAILS.find((w) => err.details.includes(w));
  return d ? (`err.tool.connection_busy.next_${d}` as TextKey) : 'err.tool.connection_busy.next';
}
export const LOCKED = 'locked';

/**
 * The detail of statement_rejected that marks a statement the tool ran as a
 * read, inside a read-only transaction, which the server refused because it
 * would write: nothing was changed, and the same statement run again is asked
 * about in the confirmation window (engine.DetailReadWrote,
 * internal/engine/wrote.go). Any other statement_rejected failed of itself.
 */
export const STATEMENT_REJECTED = 'statement_rejected';
export const READ_WROTE = 'read_wrote';

export function explain(err: unknown, context: ExplainContext = {}): Explained {
  if (!(err instanceof ApiError)) {
    return { title: 'err.tool.unknown.title', next: 'err.tool.unknown.next', who: 'you', words: '', wordsFrom: 'program', code: 'unknown', state: '', rights: [], doorWords: null, doorAside: null, tone: 'failed' };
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
      rights: [],
      doorWords: null,
      doorAside: null,
      tone: 'failed',
    };
  }
  const unknown = engine ? null : unknownOutcome(err);
  if (unknown !== null) {
    // Sent, or passed on by the panel's door (or perhaps), and no answer
    // says what came of it: the page cannot know whether it was done, and
    // says exactly that, never that it failed or was done, nor "try again".
    // The door's sentence of a hold is said beside it only when the door
    // said it passed the request on.
    const held = err.code === DOOR_HOLD;
    // An open: it is not known whether the connection was opened (ExplainContext.open).
    const what = context.open ? 'open' : unknown;
    return {
      title: held ? `err.tool.door_hold.${what}.title` : `err.tool.no_answer.${what}.title`,
      next: held ? `err.tool.door_hold.${what}.next` : `err.tool.no_answer.${what}.next`,
      who: 'nobody',
      words: '',
      wordsFrom: 'program',
      code: err.code,
      state: '',
      rights: [],
      doorWords: null,
      doorAside: asideWords(err),
      tone: 'unknown',
    };
  }
  if (engine && err.code === STATEMENT_REJECTED && err.details.includes(READ_WROTE)) {
    // The message is the driver's sentence with the server's words in it.
    return {
      title: 'err.engine.statement_rejected.read_wrote.title',
      next: 'err.engine.statement_rejected.read_wrote.next',
      who: 'you',
      words: err.detail,
      wordsFrom: 'program',
      code: err.code,
      state: err.state,
      rights: [],
      doorWords: null,
      doorAside: null,
      tone: 'failed',
    };
  }
  // A hold of a request the door said it passed on, whose outcome is no
  // question (a read, a plan, a change not sent): the panel passed it on and
  // could not bring the answer back. "Cannot pass this on" is not true of it.
  const passedBack = !engine && err.code === DOOR_HOLD && err.doorSent === 'yes';
  // A hold whose door did not say whether it passed the request on (a door of
  // an earlier build may have), or whose error carries no word of it at all
  // (as passedOn takes everything but 'no'): when its own sentence is not
  // said in place, the general words, never "cannot pass this on".
  const unsaid = !engine && err.code === DOOR_HOLD && err.doorSent !== 'no' && err.doorSent !== 'yes';
  return {
    title: passedBack ? 'err.tool.door_hold.passed.title' : unsaid ? 'err.tool.door_hold.unsaid.title' : (`err.${family}.${code}.title` as TextKey),
    next: passedBack ? 'err.tool.door_hold.passed.next' : !engine && err.code === CONNECTION_BUSY ? busyNext(err) : (`err.${family}.${code}.next` as TextKey),
    who: who ?? 'you',
    words: QUIET.has(err.code) ? '' : err.detail,
    // result_too_large arrives among the engine's answers but is the
    // program's own; no_password_check is said in the driver's words, not
    // the database's, and so is privileged_user (the driver's refusal after
    // its own question about the user's rights). locked comes with 409, not
    // 422, but its message is the engine's own (engine.Error.Message, written
    // as it is by the core's fail for CodeLocked, with the engine's state).
    wordsFrom:
      (engine && err.code !== 'result_too_large' && err.code !== NO_PASSWORD_CHECK && err.code !== PRIVILEGED_USER) || err.code === LOCKED ? 'database' : 'program',
    code: err.code,
    state: err.state,
    rights: engine && err.code === PRIVILEGED_USER ? err.details : [],
    // The door's sentence of a request it said it passed on speaks of a
    // request that may have been done: never in place under a read, a plan
    // or a change that was not sent, where the page's own words stand.
    doorWords: !engine && err.code === DOOR_HOLD && !passedBack ? err.doorWords : null,
    doorAside: null,
    tone: !engine && (err.code === NOT_SENT || err.code === CLOSE_UNKNOWN) ? 'blocked' : 'failed',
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
  for (const d of BUSY_DETAILS) keys.push(`err.tool.connection_busy.next_${d}`);
  keys.push('err.tool.connection_busy.next_unseen');
  keys.push('err.engine.privileged_user.rights');
  keys.push('err.engine.statement_rejected.read_wrote.title', 'err.engine.statement_rejected.read_wrote.next');
  for (const u of ['run', 'done', 'open']) keys.push(`err.tool.no_answer.${u}.title`, `err.tool.no_answer.${u}.next`, `err.tool.door_hold.${u}.title`, `err.tool.door_hold.${u}.next`);
  keys.push('err.tool.door_hold.passed.title', 'err.tool.door_hold.passed.next', 'err.tool.door_hold.unsaid.title');
  return keys;
}
