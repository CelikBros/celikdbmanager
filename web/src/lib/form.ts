// The connection form, drawn from the driver's own fields (GET /drivers,
// "form"). The screen knows how to draw each kind of field and nothing about
// what a field means. The rules mirror the program's own check
// (internal/core/work/form.go, CheckConnection), so that a mistake is said at
// the field before Save is pressed.

import { ApiError } from './api.ts';
import type { Connection, Field } from './wire.ts';

export type Values = Record<string, string>;

/**
 * What the form does with one secret field:
 *   - new: no secret is stored; send what is typed, if anything;
 *   - keep: a secret is stored and stays; nothing is sent;
 *   - replace: send the typed value in its place;
 *   - clear: remove the stored secret (sent as "").
 */
export type SecretMode = 'new' | 'keep' | 'replace' | 'clear';

export interface SecretState {
  mode: SecretMode;
  value: string;
}

export type Secrets = Record<string, SecretState>;

/** Problems the form can find, as keys of the screens' texts. */
export type FieldProblem =
  | 'form.problem.required'
  | 'form.problem.number'
  | 'form.problem.choice'
  | 'form.problem.name_long'
  | 'form.problem.retype'
  | 'form.problem.damaged'
  | 'form.problem.too_long_at_most'
  | 'form.problem.stored_too_long';

export const NAME_LENGTH = 200;

const NUMBER = /^-?[0-9]+(\.[0-9]+)?$/;

/** The values an untouched form shows: the stored ones, or each field's default. */
export function initialValues(fields: Field[], stored?: Connection): Values {
  const values: Values = {};
  for (const f of fields) {
    if (f.kind === 'secret') continue;
    const have = stored?.values[f.key];
    if (have !== undefined) values[f.key] = have;
    else if (f.kind === 'toggle') values[f.key] = f.default === 'true' ? 'true' : 'false';
    else values[f.key] = f.default;
  }
  return values;
}

export function initialSecrets(fields: Field[], stored?: Connection): Secrets {
  const secrets: Secrets = {};
  for (const f of fields) {
    if (f.kind !== 'secret') continue;
    const set = stored?.secrets_set.includes(f.key) ?? false;
    secrets[f.key] = { mode: set ? 'keep' : 'new', value: '' };
  }
  return secrets;
}

/** Whether a field shows, by its own condition on another field's value. */
export function isShown(field: Field, values: Values, fields: Field[]): boolean {
  if (!field.shown_when) return true;
  const controller = fields.find((f) => f.key === field.shown_when?.key);
  const value = values[field.shown_when.key] ?? controller?.default ?? '';
  return field.shown_when.values.includes(value);
}

/** Whether a secret field holds, or will hold, a value after Save. */
function secretGiven(state: SecretState | undefined): boolean {
  if (!state) return false;
  if (state.mode === 'keep') return true;
  if (state.mode === 'clear') return false;
  return state.value !== '';
}

/** Problems by field key ("name" for the connection's own name). */
export function check(fields: Field[], name: string, values: Values, secrets: Secrets, retype: string[] = []): Record<string, FieldProblem> {
  const problems: Record<string, FieldProblem> = {};
  const trimmedName = name.trim();
  if (trimmedName === '') problems.name = 'form.problem.required';
  else if ([...trimmedName].length > NAME_LENGTH) problems.name = 'form.problem.name_long';

  for (const f of fields) {
    if (!isShown(f, values, fields)) continue;
    if (f.kind === 'secret') {
      if (retype.includes(f.key)) problems[f.key] = 'form.problem.retype';
      else if (f.required && !secretGiven(secrets[f.key])) problems[f.key] = 'form.problem.required';
      continue;
    }
    const v = (values[f.key] ?? '').trim();
    if (v === '') {
      if (f.required) problems[f.key] = 'form.problem.required';
      continue;
    }
    if (f.kind === 'number' && !NUMBER.test(v)) problems[f.key] = 'form.problem.number';
    if (f.kind === 'choice' && !f.choices.some((c) => c.value === values[f.key])) problems[f.key] = 'form.problem.choice';
  }
  return problems;
}

export interface ConnectionBody {
  name: string;
  driver: string;
  values: Values;
  secrets: Record<string, string>;
}

/**
 * The body of POST or PUT /connections. Only fields that show are sent, so a
 * value typed for another way of connecting is not stored. A secret is sent
 * only when it changes: a stored one that stays is left out (the program
 * keeps it), a cleared one is sent as "".
 */
export function buildBody(fields: Field[], driver: string, name: string, values: Values, secrets: Secrets, notKept: string[] = []): ConnectionBody {
  const out: ConnectionBody = { name: name.trim(), driver, values: {}, secrets: {} };
  for (const f of fields) {
    if (!isShown(f, values, fields)) {
      // A stored secret the program will not keep (notKept, from
      // secretsToRetype) that belongs to a field no longer shown is for a way
      // of connecting no longer chosen: it is cleared rather than asked for.
      if (f.kind === 'secret' && notKept.includes(f.key)) out.secrets[f.key] = '';
      continue;
    }
    if (f.kind === 'secret') {
      const s = secrets[f.key];
      if (!s) continue;
      if (s.mode === 'clear') out.secrets[f.key] = '';
      else if ((s.mode === 'new' || s.mode === 'replace') && s.value !== '') out.secrets[f.key] = s.value;
      continue;
    }
    const v = values[f.key] ?? '';
    out.values[f.key] = f.kind === 'toggle' ? (v === 'true' ? 'true' : 'false') : v.trim();
  }
  return out;
}

/**
 * Whether the stored secrets of an edited connection can be kept. The program
 * keeps a stored secret only while the driver and every value stay as they
 * were (a secret must not follow a connection to another server); otherwise
 * the edit is refused with secret_required unless each stored secret is typed
 * again or cleared. A change of name alone keeps them.
 */
export function storedSecretsKept(fields: Field[], stored: Connection | undefined, driver: string, values: Values, secrets: Secrets): boolean {
  if (!stored) return true;
  if (stored.driver !== driver) return false;
  const sent = buildBody(fields, driver, stored.name, values, secrets).values;
  const keys = new Set([...Object.keys(sent), ...Object.keys(stored.values)]);
  for (const k of keys) if ((sent[k] ?? '') !== (stored.values[k] ?? '') || (k in sent) !== (k in stored.values)) return false;
  return true;
}

/** The secret fields that still say "keep" although the program would not keep them. */
export function secretsToRetype(fields: Field[], stored: Connection | undefined, driver: string, values: Values, secrets: Secrets): string[] {
  if (storedSecretsKept(fields, stored, driver, values, secrets)) return [];
  return fields.filter((f) => f.kind === 'secret' && secrets[f.key]?.mode === 'keep').map((f) => f.key);
}

/**
 * Whether the connection can be tested as the form stands. A stored secret
 * never comes back to the page, so a test needs it typed again.
 */
export function testNeedsRetype(fields: Field[], values: Values, secrets: Secrets): string[] {
  return fields
    .filter((f) => f.kind === 'secret' && isShown(f, values, fields) && secrets[f.key]?.mode === 'keep')
    .map((f) => f.key);
}

/**
 * Whether the form offers to remove a stored secret. A required secret cannot
 * be removed: the program refuses one sent as "" as it refuses a missing one
 * (invalid_request, `the field "password" is required`;
 * internal/core/work/form.go, CheckConnection), so the form offers only to
 * keep it or to type another.
 */
export function canClear(field: Field): boolean {
  return field.kind === 'secret' && !field.required;
}

/**
 * The required secret fields an edited connection does not hold: a connection
 * an older version saved without a password. The program refuses every edit of
 * it, a change of name alone included, until each is typed
 * (internal/core/httpapi/routes.go, updateConnection), so the form says so at
 * the field from the start. [] for a new connection.
 */
export function secretsMissing(fields: Field[], stored: Connection | undefined, values: Values): string[] {
  if (!stored) return [];
  return fields
    .filter((f) => f.kind === 'secret' && f.required && isShown(f, values, fields) && !stored.secrets_set.includes(f.key))
    .map((f) => f.key);
}

/** The body of POST /connections/test: what the form holds, nothing stored. */
export function buildTestBody(fields: Field[], driver: string, values: Values, secrets: Secrets) {
  const body = buildBody(fields, driver, '', values, secrets);
  const sent: Record<string, string> = {};
  for (const [k, v] of Object.entries(body.secrets)) if (v !== '') sent[k] = v;
  return { driver, values: body.values, secrets: sent };
}

/** Whether the form differs from what it started with. */
export function changed(start: { name: string; values: Values; secrets: Secrets }, now: { name: string; values: Values; secrets: Secrets }): boolean {
  if (start.name !== now.name) return true;
  const keys = new Set([...Object.keys(start.values), ...Object.keys(now.values)]);
  for (const k of keys) if ((start.values[k] ?? '') !== (now.values[k] ?? '')) return true;
  for (const [k, s] of Object.entries(now.secrets)) {
    const was = start.secrets[k];
    if (!was || was.mode !== s.mode || s.value !== '') return true;
  }
  return false;
}

/**
 * A one-line description of a saved connection from its stored values: the
 * shown fields that are typed text, a number or a path, in the form's order.
 */
export function summary(fields: Field[], values: Values): string {
  return summaryParts(fields, values).join(' · ');
}

/** The parts of summary, each shown on its own so that one cannot reorder another. */
export function summaryParts(fields: Field[], values: Values): string[] {
  return summaryItems(fields, values).map((i) => i.value);
}

/**
 * The parts of summary with the field each comes from, so that a screen can
 * say which value is the server, the user and the database: two connections
 * with the same name are told apart by these.
 */
export function summaryItems(fields: Field[], values: Values): { key: string; label: string; value: string }[] {
  return fields
    .filter((f) => (f.kind === 'text' || f.kind === 'number' || f.kind === 'path') && isShown(f, values, fields))
    .map((f) => ({ key: f.key, label: f.label, value: values[f.key] ?? '' }))
    .filter((i) => i.value !== '');
}

/**
 * The edit of a saved connection whose stored record no longer opens (the
 * program answered record_damaged: it was changed outside the program, or
 * belongs to an older store). Its stored secrets cannot be kept: every secret
 * field that says "keep" asks for the secret again, and says why.
 */
export function damagedSecrets(fields: Field[], secrets: Secrets): { secrets: Secrets; problems: Record<string, FieldProblem> } {
  const next: Secrets = { ...secrets };
  const problems: Record<string, FieldProblem> = {};
  for (const f of fields) {
    if (f.kind !== 'secret') continue;
    const s = secrets[f.key];
    if (s && s.mode !== 'keep') continue;
    next[f.key] = { mode: 'replace', value: '' };
    problems[f.key] = 'form.problem.damaged';
  }
  return { secrets: next, problems };
}

/**
 * The body of PUT /connections/{id}: the connection, and the version of it the
 * edit was made from (required by the program), so that an edit made from an
 * older version is refused with edited_elsewhere rather than written over a
 * newer one.
 */
export function buildUpdateBody(body: ConnectionBody, stored: Pick<Connection, 'version'>): ConnectionBody & { version: number } {
  return { ...body, version: stored.version };
}

// What the program keeps of saved connections (internal/core/standalone,
// store.go): at most MaxSaved connections, and at most MaxStoreBytes for all
// of them together. A save past either is refused with 409 store_full, which
// says which bound (bound: "count" or "size") and its number (limit;
// internal/core/httpapi/wire.go, fail). These two are used only when an
// answer does not say its number.
export const STORE_FALLBACK_SAVED = 200;
export const STORE_FALLBACK_BYTES = 16 << 20;

/**
 * What a refused save is about, as the form says it:
 *   - field: a value (or the name, or a secret) typed too long to be stored,
 *     at that field, with the bound: in bytes, the name's in characters.
 *   - stored_secret: an edit that keeps a stored secret which an older version
 *     saved longer than this version saves; it is typed again, at its field.
 *   - record: the connection's values together are too long to be stored.
 *   - store_full: no more connections can be saved; bound and limit as the
 *     answer says them (null when it does not).
 * null for any other refusal, which is explained below the form as it is.
 *
 * The program answers a value too long with 400 invalid_request, the field's
 * name and the bound as a number (limit), and the connection too long as a
 * whole with the same code, no field and its limit; no other invalid_request
 * carries a limit (internal/core/httpapi/wire.go, apiError). So an
 * invalid_request without a limit is not about a length (a field the form
 * missed, more values than a connection holds) and is explained below the
 * form. A secret field the edit keeps sends nothing (kept): a length refused
 * there is the stored secret's. The page never reads the program's English
 * message.
 */
export type SaveProblem =
  | { kind: 'field'; field: string; limit: number }
  | { kind: 'stored_secret'; field: string; limit: number }
  | { kind: 'record'; limit: number }
  | { kind: 'store_full'; bound: 'count' | 'size' | null; limit: number | null };

export function saveProblem(err: unknown, fieldKeys: string[], kept: string[] = []): SaveProblem | null {
  if (!(err instanceof ApiError)) return null;
  if (err.status === 409 && err.code === 'store_full') {
    const bound = err.bound === 'count' || err.bound === 'size' ? err.bound : null;
    return { kind: 'store_full', bound, limit: bound === null ? null : err.limit };
  }
  if (err.status !== 400 || err.code !== 'invalid_request' || err.limit === null) return null;
  if (err.field === '') return { kind: 'record', limit: err.limit };
  if (kept.includes(err.field)) return { kind: 'stored_secret', field: err.field, limit: err.limit };
  if (err.field === 'name' || fieldKeys.includes(err.field)) return { kind: 'field', field: err.field, limit: err.limit };
  return null;
}

/** The secret fields whose stored secret an edit keeps: nothing is sent for them. */
export function keptSecrets(fields: Field[], secrets: Secrets): string[] {
  return fields.filter((f) => f.kind === 'secret' && secrets[f.key]?.mode === 'keep').map((f) => f.key);
}

/**
 * The edit after a stored secret was refused as too long: the field asks for
 * the secret to be typed again, and no longer says that one is kept.
 */
export function retypeStored(secrets: Secrets, field: string): Secrets {
  return { ...secrets, [field]: { mode: 'replace', value: '' } };
}

/**
 * How a full store is said: which bound, and the numbers to say. The bound is
 * the answer's; an answer that does not say it is worded by what can be
 * known: the count refuses only a new connection (store.go, Create), so an
 * edit passed the size, and a new connection is told both bounds.
 */
export function storeFull(problem: Extract<SaveProblem, { kind: 'store_full' }>, isNew: boolean): { which: 'count' | 'size' | 'either'; count: number; mib: number } {
  const which = problem.bound ?? (isNew ? 'either' : 'size');
  const count = problem.bound === 'count' && problem.limit !== null ? problem.limit : STORE_FALLBACK_SAVED;
  const bytes = problem.bound === 'size' && problem.limit !== null ? problem.limit : STORE_FALLBACK_BYTES;
  return { which, count, mib: Math.round((bytes / (1 << 20)) * 10) / 10 };
}

/**
 * Whether the form signs in with a secret: one typed, or a stored one that
 * stays. A driver refuses a sign-in without a password before it connects
 * (no_password_check), so the screen can say that a password is needed.
 */
export function anySecretGiven(secrets: Secrets): boolean {
  return Object.values(secrets).some((s) => secretGiven(s));
}
