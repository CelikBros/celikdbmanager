// Exports and imports without the screen (screens/Transfer.tsx, screens/Jobs.tsx):
// the JSON of the transfer routes (internal/core/httpapi/transfer.go), what a
// job's state lets a person do, and what each end is said as.
//
// The rules, from the routes and the job manager (internal/core/transfer):
//   - an entry exists only where the connection's features offer the work
//     (transfer.export, transfer.import), and only on a database: a container
//     of the first level of the driver's hierarchy;
//   - a job is rebuilt from its JSON alone: nothing here needs the tab that
//     started it;
//   - an import runs only from "ready", with the confirmation the job carries
//     then; nothing else offers a run;
//   - "failed" with the code not_stopped is a stop whose end on the server
//     could not be confirmed: it is never said as cancelled, nor as done;
//   - Stop asks first in the tool's own window where what already ran is kept:
//     an import whose plan is not atomic (the driver's note says what a
//     failure or a stop keeps).

import { has } from './features.ts';
import type { Feature, Field, Ref } from './wire.ts';

/** The shared features of the transfer stage (internal/engine/transfer.go). */
export const TRANSFER_FEATURE = { export: 'transfer.export', import: 'transfer.import' } as const;

export type TransferKind = 'export' | 'import';

export type JobState = 'awaiting_file' | 'inspecting' | 'ready' | 'refused' | 'running' | 'done' | 'failed' | 'cancelled';

/** Why a job failed or was refused (failureJSON). */
export interface JobFailure {
  code: string;
  message: string;
  state: string;
  /** A text key of the connection's driver that says how to get a fitting client program; '' when none. */
  fix: string;
  program: string;
  found: string;
  least: string;
  details: string[];
}

export interface Refusal {
  /** The line the refused statement starts on, from 1; 0 when the route does not say. */
  line: number;
  rule: string;
  /** A text key of the connection's driver. */
  reason: string;
  excerpt: string;
}

export interface Inspection {
  statements: number;
  kinds: { words: string; count: number }[];
  kinds_cut: boolean;
  rows: number;
  destructive: number;
  code: number;
  refusals: Refusal[];
  refusals_cut: boolean;
  blank: number[];
}

export interface ImportPlan {
  program: string;
  args: string[];
  env: string[];
  database: string[];
  user: string;
  atomic: boolean;
  /** A text key of the connection's driver: what a failure or a stop leaves. */
  note: string;
  /** A text key of the connection's driver: the caution on code; '' for a plain file. */
  code: string;
  unknown: boolean;
}

export interface JobFile {
  name: string;
  size: number;
  sha256: string;
  compressed: boolean;
}

export interface Job {
  id: string;
  kind: TransferKind;
  connection: string;
  path: string[];
  state: JobState;
  created: string;
  started: string;
  ended: string;
  expires: string;
  progress: { bytes: number; total: number };
  tables: Ref[];
  content: string;
  compress: boolean;
  options: Record<string, string>;
  file: JobFile | null;
  log: string[];
  log_cut: number;
  error: JobFailure | null;
  inspection: Inspection | null;
  plan: ImportPlan | null;
  confirmation: string;
}

export interface TransferLimits {
  max_file_bytes: number;
  max_expanded_bytes: number;
  export_seconds: number;
  inspect_seconds: number;
  import_seconds: number;
  keep_seconds: number;
  max_jobs: number;
  max_working: number;
  max_disk_bytes: number;
}

export interface DriverForms {
  driver: string;
  export: Field[];
  import: Field[];
}

/** GET /transfers/forms. */
export interface TransferForms {
  offered: boolean;
  limits: TransferLimits;
  drivers: DriverForms[];
}

export const TRANSFERS = '/api/v1/transfers';
export const FORMS_PATH = `${TRANSFERS}/forms`;

/** The path of one job, or of one of its routes. */
export function jobPath(id: string, rest = ''): string {
  return `${TRANSFERS}/${encodeURIComponent(id)}${rest}`;
}

/**
 * What the tree offers on a row: Export and Import on a database alone (a
 * container whose path has one name), each only with its feature. Nothing
 * anywhere else, and nothing at all where the connection offers neither.
 */
export function transferActs(features: Feature[] | null | undefined, path: string[]): TransferKind[] {
  if (!features || path.length !== 1) return [];
  const out: TransferKind[] = [];
  if (has(features, TRANSFER_FEATURE.export)) out.push('export');
  if (has(features, TRANSFER_FEATURE.import)) out.push('import');
  return out;
}

/** The forms of a driver; none when the program names none for it. */
export function formsOf(forms: TransferForms | null, driver: string | null | undefined): DriverForms | null {
  if (!forms || !driver) return null;
  return forms.drivers.find((d) => d.driver === driver) ?? null;
}

/** A job that works on the server now: it cannot be removed, only stopped. */
export function working(job: Pick<Job, 'state'>): boolean {
  return job.state === 'running' || job.state === 'inspecting';
}

/**
 * When the job goes away by its time, as the page says it: '' while it works
 * (the program never sweeps a working job, and sets its time again when it
 * ends), and when the program names none.
 */
export function removedAt(job: Pick<Job, 'state' | 'expires'>): string {
  return working(job) ? '' : job.expires;
}

/** The code of a stop whose end on the server could not be confirmed (engine.CodeNotStopped). */
export const NOT_STOPPED = 'not_stopped';

/** A job whose stop could not be confirmed ended on the server. */
export function notStopped(job: Pick<Job, 'state' | 'error'>): boolean {
  return job.state === 'failed' && job.error?.code === NOT_STOPPED;
}

/**
 * How a job's present state is said: each end as what it is and no more. A
 * stop that could not be confirmed is its own end, never cancelled or done.
 */
export type Said = 'awaiting_file' | 'inspecting' | 'ready' | 'refused' | 'running' | 'done' | 'failed' | 'cancelled' | 'not_stopped';

export function saidOf(job: Pick<Job, 'state' | 'error'>): Said {
  return notStopped(job) ? 'not_stopped' : job.state;
}

/**
 * Whether what an import ran before a stop or a failure is kept: its plan is
 * not the atomic one. Without a plan nothing is known, and the page says what
 * keeps more.
 */
export function keepsWhatRan(job: Pick<Job, 'kind' | 'plan'>): boolean {
  return job.kind === 'import' && (job.plan === null || !job.plan.atomic);
}

/** Whether Stop asks first in the confirmation window: an import running on an engine that keeps what ran. */
export function stopAsks(job: Pick<Job, 'kind' | 'state' | 'plan'>): boolean {
  return job.kind === 'import' && job.state === 'running' && keepsWhatRan(job);
}

/** Whether the person may stop the job now. An upload under way is stopped in the page, not here. */
export function canStop(job: Pick<Job, 'state'>): boolean {
  return job.state === 'running' || job.state === 'inspecting';
}

/** Whether the job may be removed now: anything that does not work on the server. */
export function canRemove(job: Pick<Job, 'state'>): boolean {
  return !working(job);
}

/** Whether a job waiting for the person (its file, its confirmation) may be ended without running. */
export function canCancel(job: Pick<Job, 'state'>): boolean {
  return job.state === 'awaiting_file' || job.state === 'ready';
}

/** Whether the job's file can be fetched: a finished export that holds one. */
export function canDownload(job: Pick<Job, 'kind' | 'state' | 'file'>): boolean {
  return job.kind === 'export' && job.state === 'done' && job.file !== null;
}

/**
 * Whether a run may be offered: only a ready import with its plan, its
 * inspection without refusals, and the confirmation it carries.
 */
export function canRun(job: Pick<Job, 'kind' | 'state' | 'plan' | 'inspection' | 'confirmation'>): boolean {
  return (
    job.kind === 'import' &&
    job.state === 'ready' &&
    job.plan !== null &&
    job.confirmation !== '' &&
    (job.inspection === null || job.inspection.refusals.length === 0)
  );
}

/** The body of a run: the confirmation the job carries now, and nothing else. */
export function runBody(job: Pick<Job, 'confirmation'>): { confirmation: string } {
  return { confirmation: job.confirmation };
}

/** Whether a job is one of the ends. */
export function ended(job: Pick<Job, 'state'>): boolean {
  return job.state === 'done' || job.state === 'failed' || job.state === 'cancelled' || job.state === 'refused';
}

/**
 * Whether the tree reads the database again after a reading of a job: an
 * import that was seen running has ended, done, failed (a stop not confirmed
 * included), or cancelled where what ran is kept.
 */
export function treeAfter(before: Pick<Job, 'state'> | null | undefined, now: Job): boolean {
  if (now.kind !== 'import' || before?.state !== 'running' || now.state === 'running') return false;
  if (now.state === 'done' || now.state === 'failed') return true;
  return now.state === 'cancelled' && keepsWhatRan(now);
}

/** Whether a file is past the program's bound, before it is sent. */
export function tooLarge(size: number, limit: number | null | undefined): boolean {
  return typeof limit === 'number' && limit > 0 && size > limit;
}

/** What an export holds. */
export type Content = 'both' | 'structure' | 'data';
export const CONTENTS: Content[] = ['both', 'structure', 'data'];

/** The fields of a form shown with these values: a field shown only for some values of another follows it. */
export function shownFields(fields: Field[], values: Record<string, string>): Field[] {
  return fields.filter((f) => !f.shown_when || f.shown_when.values.includes(values[f.shown_when.key] ?? ''));
}

/** The values a form starts with: each field's default; a toggle without one is off. */
export function startValues(fields: Field[]): Record<string, string> {
  const out: Record<string, string> = {};
  for (const f of fields) out[f.key] = f.default !== '' ? f.default : f.kind === 'toggle' ? 'false' : (f.choices[0]?.value ?? '');
  return out;
}

/** The options a request carries: the shown fields' values, nothing of a field not shown. */
export function optionsOf(fields: Field[], values: Record<string, string>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const f of shownFields(fields, values)) if (values[f.key] !== undefined) out[f.key] = values[f.key]!;
  return out;
}

/** POST /connections/{id}/exports's body. tables null: the whole database. */
export function exportBody(path: string[], content: Content, tables: Ref[] | null, compress: boolean, options: Record<string, string>) {
  return { path: [...path], tables: tables ? tables.map((t) => ({ path: [...t.path], kind: t.kind, name: t.name })) : [], content, compress, options };
}

/** POST /connections/{id}/imports's body. */
export function importBody(path: string[], options: Record<string, string>) {
  return { path: [...path], options };
}

/** The codes of the transfer routes the page says in its own words (transfer.go). */
export const ROUTE_CODES = ['wrong_state', 'too_many_jobs', 'too_many_working', 'wrong_confirmation', 'plan_changed', 'too_large', 'request_timeout', 'client_missing', 'client_old', 'not_supported', 'not_found'] as const;

/** The codes of a job's failure the page says in its own words (transfer.Failure). */
export const FAILURE_CODES = [
  'client_missing',
  'client_old',
  'client_failed',
  'too_large',
  'time_limit',
  'file_changed',
  'not_open',
  'sign_in_required',
  'refused',
  'internal_error',
  'not_supported',
  NOT_STOPPED,
  'privileged_user',
  'database_not_listed',
] as const;

/** Whether the route's error is one of the page's own words for transfers. */
export function routeCode(code: string): code is (typeof ROUTE_CODES)[number] {
  return (ROUTE_CODES as readonly string[]).includes(code);
}

export function failureCode(code: string): code is (typeof FAILURE_CODES)[number] {
  return (FAILURE_CODES as readonly string[]).includes(code);
}

/**
 * The tables of a database, from the tree's own reads: the containers below
 * the database down to the driver's deepest level, then the tables of each.
 * list(path, kinds, after) is POST .../list; bound stops it.
 */
export async function listTables(
  list: (path: string[], kinds: string[] | null, after: string) => Promise<{ objects: { name: string; kind: string; container: boolean }[]; more?: boolean }>,
  database: string[],
  depth: number,
  bound: number,
): Promise<{ tables: Ref[]; cut: boolean }> {
  const tables: Ref[] = [];
  let cut = false;
  const walk = async (path: string[]): Promise<void> => {
    let after = '';
    for (;;) {
      if (tables.length >= bound) {
        cut = true;
        return;
      }
      const deepest = path.length >= depth;
      const page = await list(path, deepest ? ['table'] : null, after);
      for (const o of page.objects) {
        if (deepest) {
          if (o.kind === 'table') {
            if (tables.length >= bound) {
              cut = true;
              return;
            }
            tables.push({ path: [...path], kind: 'table', name: o.name });
          }
        } else if (o.container) {
          await walk([...path, o.name]);
          if (cut) return;
        }
      }
      if (page.more !== true || page.objects.length === 0) return;
      after = page.objects[page.objects.length - 1]!.name;
    }
  };
  await walk([...database]);
  return { tables, cut };
}
