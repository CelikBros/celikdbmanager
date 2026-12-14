// Changing rows: plan, show, run (internal/core/httpapi/change.go). The
// screens describe a change (POST .../changes/plan), show the plan the program
// answers in the tool's own window, and run it by its identifier only once the
// person says so (POST .../changes/run): the page never sends SQL. This module
// is the pure part: what may be given to a column, how a request is made from
// the cells as the page read them, the limits, and what each refusal means.
//
// A row is named as the page read it: the whole values of the relation's key
// and, for a change, the value read of every column it sets, each in the shape
// the read gave it (null, text, binary, size, truncated). The program compares
// them with the row as it is when the change runs and refuses with row_changed
// where they differ, so a change never lands on a row the person did not see.
//
// NULL, the empty text and (for an insert) leaving a column to the engine are
// three different inputs. None is ever turned into another: a text field that
// was emptied is a problem to fix, not an empty text and not NULL.

import { ApiError, DOOR_HOLD, unknownOutcome } from './api.ts';
import type { Caution, Cell, ChangeBody, ChangeInput, ChangeKind, Column, Editing, Ref, RowValue } from './wire.ts';

/** The most rows one delete may name (internal/engine/change.go, MaxChangeRows). */
export const MAX_CHANGE_ROWS = 100;

/** How long the program keeps a plan when its answer does not say (work.PlanLife). */
export const PLAN_LIFE_SECONDS = 120;

/**
 * A plan is taken for expired this long before the program's own end of it,
 * so that a run never leaves the page with a plan about to die on the way.
 */
export const PLAN_MARGIN_SECONDS = 5;

/** A change runs under the program's engine time limit (httpapi, engineTimeout). */
export const CHANGE_SECONDS = 30;

/** A parameter's value is shown in the plan's window up to this many characters; the plan runs whole. */
export const SHOWN_VALUE_CHARS = 200;

/** What the person gives one column. keep: an update leaves it; default: an insert leaves it to the engine. */
export type Input = { mode: 'keep' } | { mode: 'default' } | { mode: 'null' } | { mode: 'empty' } | { mode: 'text'; text: string };

export type Mode = Input['mode'];

export const KEEP: Input = { mode: 'keep' };
export const LEAVE: Input = { mode: 'default' };

export type FormKind = 'insert' | 'update';

/**
 * The inputs a column offers in an insert or an update, the one that leaves
 * it first; none where the column takes nothing of its own: no description of
 * what a change may give it, not settable for this kind, or only NULL where it
 * cannot hold NULL. Text and the empty text where it takes a text; NULL where
 * it may hold NULL.
 */
export function choicesFor(column: Column, kind: FormKind): Mode[] {
  const s = column.settable;
  if (!s) return [];
  if (!(kind === 'insert' ? s.insert : s.update)) return [];
  const out: Mode[] = [kind === 'insert' ? 'default' : 'keep'];
  if (s.text) out.push('text', 'empty');
  if (column.nullable) out.push('null');
  return out.length > 1 ? out : [];
}

export type InputProblem = 'type_or_choose' | 'not_hex' | 'not_offered';

const HEX = /^(?:[0-9a-fA-F]{2})*$/;

/**
 * What is wrong with an input before it is planned: a text field left empty
 * (the empty text and NULL are chosen with their own controls), bytes not
 * written as pairs of hexadecimal digits, or an input the column does not
 * offer.
 */
export function inputProblem(column: Column, kind: FormKind, input: Input): InputProblem | null {
  if (input.mode === 'keep' || input.mode === 'default') return null;
  if (!choicesFor(column, kind).includes(input.mode)) return 'not_offered';
  if (input.mode !== 'text') return null;
  if (input.text === '') return 'type_or_choose';
  if (column.class === 'binary' && !HEX.test(input.text)) return 'not_hex';
  return null;
}

/** The input as the request sends it; null for one that leaves the column (keep, default). */
export function toWire(column: string, input: Input): ChangeInput | null {
  switch (input.mode) {
    case 'keep':
    case 'default':
      return null;
    case 'null':
      return { column, null: true, default: false, text: '' };
    case 'empty':
      return { column, null: false, default: false, text: '' };
    case 'text':
      return { column, null: false, default: false, text: input.text };
  }
}

/** A cell as the request gives it back: exactly the read's shape, nothing it does not hold. */
export function rowValue(column: string, cell: Cell): RowValue {
  if (cell.null) return { column, null: true, text: '', binary: false, size: 0, truncated: false };
  if (cell.binary) return { column, null: false, text: '', binary: true, size: cell.size, truncated: false };
  return { column, null: false, text: cell.text, binary: false, size: cell.size, truncated: cell.truncated };
}

/** Whether a cell was read whole, as text: only such a cell is edited in place. */
export function readWhole(cell: Cell): boolean {
  return !cell.null && !cell.binary && !cell.truncated;
}

/** The input a cell's editor starts with: what the cell holds. */
export function inputOfCell(cell: Cell): Input {
  if (cell.null) return { mode: 'null' };
  if (!cell.binary && !cell.truncated && cell.text === '') return { mode: 'empty' };
  return { mode: 'text', text: cell.binary || cell.truncated ? '' : cell.text };
}

/** Whether an input gives the column what the read showed it holds: nothing to change. */
export function sameAsRead(cell: Cell, input: Input): boolean {
  switch (input.mode) {
    case 'keep':
    case 'default':
      return true;
    case 'null':
      return cell.null;
    case 'empty':
      return readWhole(cell) && cell.text === '';
    case 'text':
      return readWhole(cell) && cell.text === input.text;
  }
}

/**
 * Whether one cell is edited in place: the relation takes changes, its column
 * takes a text in a change, and the cell was read whole as text. A cut value
 * or bytes are edited only in the row form, where the field starts empty.
 */
export function editsInPlace(editing: Editing | null | undefined, column: Column | undefined, cell: Cell | undefined): boolean {
  if (!editing?.update || !column || !cell) return false;
  if (column.class === 'binary' || !column.settable?.update || !column.settable.text) return false;
  return !cell.binary && !cell.truncated;
}

export type RowProblem = 'no_key' | 'key_not_whole';

/**
 * The key of a row as the page read it, or why the row cannot be named: the
 * relation has no key, or a value of its key was read NULL, cut, as bytes, or
 * not at all.
 */
export function keyOfRow(key: string[], columns: Column[], row: Cell[]): { texts: string[] } | { problem: RowProblem } {
  if (key.length === 0) return { problem: 'no_key' };
  const texts: string[] = [];
  for (const k of key) {
    const at = columns.findIndex((c) => c.name === k);
    const cell = at < 0 ? undefined : row[at];
    if (!cell || !readWhole(cell)) return { problem: 'key_not_whole' };
    texts.push(cell.text);
  }
  return { texts };
}

/** One string for a row's key, to find it again on a page read later. */
export function keyId(texts: string[]): string {
  return JSON.stringify(texts);
}

/** The row of a page whose key is id; -1 where it is not on the page. */
export function findRow(key: string[], columns: Column[], rows: Cell[][], id: string): number {
  return rows.findIndex((row) => {
    const k = keyOfRow(key, columns, row);
    return 'texts' in k && keyId(k.texts) === id;
  });
}

/** The values a request names a row by: the key's, then those of the columns set, each once, as read. */
function namedRow(key: string[], columns: Column[], row: Cell[], also: string[]): { values: RowValue[] } {
  const values: RowValue[] = [];
  for (const name of [...key, ...also]) {
    if (values.some((v) => v.column === name)) continue;
    const at = columns.findIndex((c) => c.name === name);
    const cell = at < 0 ? undefined : row[at];
    if (cell) values.push(rowValue(name, cell));
  }
  return { values };
}

export type Built =
  | { ok: true; body: ChangeBody }
  /** Inputs to fix first, by column. */
  | { ok: false; problems: Record<string, InputProblem> }
  /** Nothing would change. */
  | { ok: false; nothing: true }
  | { ok: false; row: RowProblem };

const describedOf = (described: Column[], name: string) => described.find((c) => c.name === name);

/**
 * An update of one row: the columns whose input gives something other than
 * what was read, each checked; the row named by its key and by the value read
 * of every column set. columns and row are the page's read; described are the
 * description's columns, which say what a change may give each.
 */
export function updateBody(
  relation: Ref,
  key: string[],
  described: Column[],
  columns: Column[],
  row: Cell[],
  inputs: Record<string, Input>,
  acknowledged: string,
): Built {
  const named = keyOfRow(key, columns, row);
  if ('problem' in named) return { ok: false, row: named.problem };
  const problems: Record<string, InputProblem> = {};
  const set: ChangeInput[] = [];
  columns.forEach((c, i) => {
    const input = inputs[c.name];
    const cell = row[i];
    if (!input || !cell || sameAsRead(cell, input)) return;
    const d = describedOf(described, c.name);
    const problem = d ? inputProblem(d, 'update', input) : 'not_offered';
    if (problem) {
      problems[c.name] = problem;
      return;
    }
    const wire = toWire(c.name, input);
    if (wire) set.push(wire);
  });
  if (Object.keys(problems).length > 0) return { ok: false, problems };
  if (set.length === 0) return { ok: false, nothing: true };
  return {
    ok: true,
    body: { relation, kind: 'update', rows: [namedRow(key, columns, row, set.map((s) => s.column))], set, acknowledged },
  };
}

/**
 * An insert: every column the person gave something, each checked; a column
 * left alone is not sent, and the engine gives it its default.
 */
export function insertBody(relation: Ref, described: Column[], inputs: Record<string, Input>, acknowledged: string): Built {
  const problems: Record<string, InputProblem> = {};
  const set: ChangeInput[] = [];
  for (const c of described) {
    const input = inputs[c.name];
    if (!input) continue;
    const problem = inputProblem(c, 'insert', input);
    if (problem) {
      problems[c.name] = problem;
      continue;
    }
    const wire = toWire(c.name, input);
    if (wire) set.push(wire);
  }
  if (Object.keys(problems).length > 0) return { ok: false, problems };
  return { ok: true, body: { relation, kind: 'insert', rows: [], set, acknowledged } };
}

/**
 * Whether the relation's rows are deleted one at a time: a driver says so with
 * its note that the table cannot roll a change back (the key ends in
 * ".change.no_rollback"), and refuses a delete of more than one row there.
 */
export function oneAtATime(editing: Editing | null | undefined): boolean {
  return (editing?.notes ?? []).some((n) => n.endsWith('.change.no_rollback'));
}

export type DeleteRefusal = { problem: 'none' } | { problem: 'too_many'; n: number } | { problem: 'one_at_a_time'; n: number } | { problem: RowProblem };

/** The most rows the person may delete at once in this relation. */
export function deleteLimit(editing: Editing | null | undefined): number {
  return oneAtATime(editing) ? 1 : MAX_CHANGE_ROWS;
}

/**
 * Why the chosen rows cannot be deleted in one plan, said before anything is
 * planned: none chosen, more than a plan takes, more than one where rows are
 * deleted one at a time, or a row that cannot be named.
 */
export function deleteRefusal(editing: Editing | null | undefined, key: string[], columns: Column[], rows: Cell[][]): DeleteRefusal | null {
  if (rows.length === 0) return { problem: 'none' };
  if (rows.length > 1 && oneAtATime(editing)) return { problem: 'one_at_a_time', n: rows.length };
  if (rows.length > MAX_CHANGE_ROWS) return { problem: 'too_many', n: rows.length };
  for (const row of rows) {
    const k = keyOfRow(key, columns, row);
    if ('problem' in k) return { problem: k.problem };
  }
  return null;
}

/** A delete of the chosen rows, each named by its key alone. */
export function deleteBody(relation: Ref, editing: Editing | null | undefined, key: string[], columns: Column[], rows: Cell[][], acknowledged: string): { ok: true; body: ChangeBody } | { ok: false; refusal: DeleteRefusal } {
  const refusal = deleteRefusal(editing, key, columns, rows);
  if (refusal) return { ok: false, refusal };
  return { ok: true, body: { relation, kind: 'delete', rows: rows.map((row) => namedRow(key, columns, row, [])), set: [], acknowledged } };
}

/** The body planned again with another caution token. */
export function withAcknowledged(body: ChangeBody, token: string): ChangeBody {
  return { ...body, acknowledged: token };
}

/** When the page takes a plan received at receivedAt (ms) for expired. */
export function planDeadline(receivedAt: number, expiresInSeconds: number): number {
  const life = Number.isFinite(expiresInSeconds) && expiresInSeconds > 0 ? expiresInSeconds : PLAN_LIFE_SECONDS;
  return receivedAt + Math.max(0, life - PLAN_MARGIN_SECONDS) * 1000;
}

export function planExpired(now: number, deadline: number): boolean {
  return now >= deadline;
}

/** A value for the plan's window: whole up to SHOWN_VALUE_CHARS characters, else its beginning, said cut. */
export function shownValue(text: string, max = SHOWN_VALUE_CHARS): { text: string; cut: boolean } {
  const chars = [...text];
  return chars.length > max ? { text: chars.slice(0, max).join(''), cut: true } : { text, cut: false };
}

/**
 * What the screen does about a refusal:
 *   reread       the row is no longer what was read (row_changed), or the run was sent and
 *                no answer came (unanswered), or the panel's door held it after passing
 *                it on or perhaps (unanswered_held): it may or may not have run; read the
 *                rows again;
 *   replan       another session holds the row (locked), or the plan expired or ran (404 at a run): plan again;
 *   acknowledge  a caution holds the change: show it, and plan again with its token once accepted;
 *   correct      the engine refused the values: its words, and the input kept to correct;
 *   report       the program refused the request itself (a defect of this page);
 *   general      anything else, explained as any failure is.
 */
export type Fix = 'reread' | 'replan' | 'acknowledge' | 'correct' | 'report' | 'general';

export interface ChangeProblem {
  code: string;
  fix: Fix;
  /** The program's or the engine's own words. */
  words: string;
  caution: Caution | null;
  error: unknown;
}

/** The engine's refusals of the values given, each with its words (422). */
export const CORRECTABLE: ReadonlySet<string> = new Set(['warning', 'statement_rejected', 'constraint_violated', 'time_limit', 'engine_error']);

export function changeProblem(error: unknown, phase: 'plan' | 'run'): ChangeProblem {
  if (!(error instanceof ApiError)) return { code: 'unknown', fix: 'general', words: '', caution: null, error };
  const base = { code: error.code, words: error.detail, caution: null, error };
  if (error.status === 409 && error.code === 'row_changed') return { ...base, fix: 'reread' };
  // Sent and no answer came, or held by the panel's door after it was (or
  // may have been) passed on: it may or may not have run. The rows say which;
  // the same plan is never offered again here.
  if (phase === 'run' && unknownOutcome(error) === 'run') return { ...base, code: error.code === DOOR_HOLD ? UNANSWERED_HELD : UNANSWERED, fix: 'reread' };
  if (error.status === 409 && error.code === 'locked') return { ...base, fix: 'replan' };
  if (error.status === 409 && error.code === 'caution' && error.caution) return { ...base, fix: 'acknowledge', caution: error.caution };
  if (error.status === 404 && error.code === 'not_found' && phase === 'run') return { ...base, code: 'plan_gone', fix: 'replan' };
  if (error.status === 422 && CORRECTABLE.has(error.code)) return { ...base, fix: 'correct' };
  if (error.status === 400 && error.code === 'invalid_request') return { ...base, fix: 'report' };
  return { ...base, fix: 'general' };
}

/** The page's own code of a run that was sent and got no answer. */
export const UNANSWERED = 'unanswered';
/**
 * The page's own code of a run the panel's door held after passing it on, or
 * without saying that it did not: as UNANSWERED, said in words of its own,
 * with the door's sentence beside them when it said it passed it on
 * (lib/api.ts, asideWords).
 */
export const UNANSWERED_HELD = 'unanswered_held';

/** Whether a problem's code says that the run's outcome is not known. */
export function outcomeUnknownCode(code: string): boolean {
  return code === UNANSWERED || code === UNANSWERED_HELD;
}

/** The refusals the plan's window explains in words of its own (edit.problem.<code>); any other is explained as every failure is. */
export const PROBLEM_CODES = [UNANSWERED, UNANSWERED_HELD, 'row_changed', 'locked', 'plan_gone', 'caution', 'warning', 'statement_rejected', 'constraint_violated', 'time_limit', 'engine_error', 'invalid_request'] as const;

/** The roles of a plan's parameters the window has words for (edit.role.<role>). */
export const PARAM_ROLES = ['value', 'key', 'read', 'read_start', 'read_length'] as const;

/** The kinds of change a described relation offers. */
export function offered(editing: Editing | null | undefined): Record<ChangeKind, boolean> {
  return { insert: editing?.insert === true, update: editing?.update === true, delete: editing?.delete === true };
}
