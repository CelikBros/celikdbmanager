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
 * Whether an import's file is still arriving. The program takes the state
 * "inspecting" as soon as a file starts to arrive and names the job's file
 * only once all of it is in (internal/core/transfer, Upload), so an
 * inspecting job without a file is one whose file is being sent, from this
 * window or another. The program cannot stop that (its stop answers
 * wrong_state); the sending is stopped where it is sent from.
 */
export function arriving(job: Pick<Job, 'kind' | 'state' | 'file'>): boolean {
  return job.kind === 'import' && job.state === 'inspecting' && job.file === null;
}

/**
 * How a job's present state is said: each end as what it is and no more. A
 * stop that could not be confirmed is its own end, never cancelled or done; a
 * file still arriving is not said as being read.
 */
export type Said = 'awaiting_file' | 'arriving' | 'inspecting' | 'ready' | 'refused' | 'running' | 'done' | 'failed' | 'cancelled' | 'not_stopped';

export function saidOf(job: Pick<Job, 'kind' | 'state' | 'error' | 'file'>): Said {
  if (notStopped(job)) return 'not_stopped';
  if (arriving(job)) return 'arriving';
  return job.state;
}

/**
 * Whether a stop the program refused with wrong_state is one of a job whose
 * file may still be arriving: an inspecting job (its file may be on its way
 * from another window, or the job has just changed). The page says that, and
 * reads the job again, instead of the general sentence.
 */
export function stopMetArriving(job: Pick<Job, 'state'>, code: string): boolean {
  return job.state === 'inspecting' && code === 'wrong_state';
}

/**
 * What the page says after this tab stopped its own sending of a file.
 *   - stopped: the job waits for its file again (the sending was stopped in time);
 *   - went_on: the whole file had already arrived, and the job went on;
 *   - confirming: the stop is being confirmed (no reading has settled it yet);
 *   - unknown: the sending was stopped here, and what the program made of it
 *     is not known yet: the job is read again;
 *   - none: nothing is said of the sending (the job is gone, or was cancelled
 *     since: its own state says that).
 *
 * reading is the job's latest reading ASKED FOR after the stop: the job when
 * it succeeded, 'failed' when the readings since the stop failed, 'gone' when
 * the program has no such job, null when none came yet. A reading taken
 * before the stop never decides (lib/jobStore.ts, Held.asked). A job still
 * arriving (inspecting, no file) is not yet the answer: the program has not
 * yet found that the sending ended. timeUp: the page's wait for that is over.
 */
export type AfterStop = 'stopped' | 'went_on' | 'confirming' | 'unknown' | 'none';

export function afterStoppedSending(reading: Pick<Job, 'kind' | 'state' | 'file'> | 'failed' | 'gone' | null, timeUp: boolean): AfterStop {
  if (reading === 'gone') return 'none';
  if (reading !== null && reading !== 'failed') {
    if (reading.state === 'awaiting_file') return 'stopped';
    if (reading.state === 'cancelled') return 'none';
    if (!arriving(reading)) return 'went_on';
  }
  return timeUp ? 'unknown' : 'confirming';
}

/** What this tab sent: the file the person chose and the job the program took it for. */
export interface Sent {
  job: string;
  name: string;
  size: number;
}

/**
 * The name the page gives a job's file. The job's own reading names it (an
 * import's as the program keeps it); the name of the file chosen in this tab
 * only while it is known to be the file the job holds: this tab sent it to
 * this job, the program took it, and the job's file is of its size.
 */
export function fileNameOf(job: Pick<Job, 'id' | 'file'>, sent: Sent | null): string {
  if (!job.file) return '';
  if (sent !== null && sent.job === job.id && sent.size === job.file.size) return sent.name;
  return job.file.name;
}

/** Why a chosen file is not sent: it is empty, or past the program's bound; null to send it. */
export function sendBlocked(size: number, limit: number | null | undefined): 'empty' | 'too_large' | null {
  if (size <= 0) return 'empty';
  return tooLarge(size, limit) ? 'too_large' : null;
}

/**
 * Whether a refused run is said by the page's own note "nothing ran: what the
 * import would run changed": only for plan_changed. wrong_confirmation says
 * that nothing ran in its own words.
 */
export function nothingRanNote(code: string): boolean {
  return code === 'plan_changed';
}

/** What the confirmation window was opened with: the confirmation and the plan shown. */
export interface Opened {
  confirmation: string;
  plan: string;
}

/** The confirmation window's hold on the reading it was opened with. */
export function openedOf(job: Pick<Job, 'confirmation' | 'plan'>): Opened {
  return { confirmation: job.confirmation, plan: JSON.stringify(job.plan) };
}

/** Whether the job's present reading is still the one the window was opened with. */
export function stillOpened(opened: Opened, job: Pick<Job, 'confirmation' | 'plan'>): boolean {
  return opened.confirmation === job.confirmation && opened.plan === JSON.stringify(job.plan);
}

/**
 * The body of a run, or null when none may be sent: the job may run now
 * (canRun) and its reading is the one the window was opened with; what is
 * sent is the confirmation of the plan that was shown, never a later one.
 */
export function runToSend(job: Job | null, opened: Opened | null): { confirmation: string } | null {
  if (job === null || opened === null || !canRun(job) || !stillOpened(opened, job)) return null;
  return { confirmation: opened.confirmation };
}

/**
 * Why the open confirmation window confirms nothing now, said in the window:
 * the job is no longer there (gone, or no reading held), the reading differs
 * from the one it was opened with, or the job may no longer run; null while
 * it still confirms what it shows.
 */
export function confirmSays(job: Job | null, opened: Opened): 'gone' | 'changed' | 'cannot' | null {
  if (job === null) return 'gone';
  if (!stillOpened(opened, job)) return 'changed';
  return canRun(job) ? null : 'cannot';
}

/** A table as the page names it for a database: the containers below the database (a schema), then the name. */
export function tableLabel(ref: Pick<Ref, 'path' | 'name'>, database: string[]): { below: string; name: string } {
  const inside = ref.path.length > database.length && database.every((p, i) => ref.path[i] === p);
  return { below: inside ? ref.path.slice(database.length).join(' › ') : '', name: ref.name };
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

/**
 * Whether the person may stop the job now: it runs, or its file is being
 * read. A file still arriving is stopped where it is sent from, not here.
 */
export function canStop(job: Pick<Job, 'kind' | 'state' | 'file'>): boolean {
  return job.state === 'running' || (job.state === 'inspecting' && !arriving(job));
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

/**
 * The one rule a file name the page saves under is taken by, the answer's
 * offered name (lib/api.ts, offeredName) and the job's own alike: letters,
 * digits, "-" and "." only, at most 128, beginning with a letter or a digit
 * (so never ".", "..", a hidden name or one read as an option). The program
 * makes its names so (internal/core/transfer: "export-…", "import-…");
 * anything else is not taken.
 */
export function safeFileName(name: string): string {
  return /^[A-Za-z0-9][A-Za-z0-9.-]{0,127}$/.test(name) ? name : '';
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

/**
 * The codes of the transfer routes the page says in its own words (transfer.go).
 * client_blocked: the client program is there, but the system did not let the
 * tool start it (above all under the release's own service unit, whose
 * sandbox lets nothing but the tool itself be started); carried as
 * client_missing is, with the program's name.
 */
export const ROUTE_CODES = ['wrong_state', 'too_many_jobs', 'too_many_working', 'wrong_confirmation', 'plan_changed', 'too_large', 'request_timeout', 'client_missing', 'client_blocked', 'client_old', 'not_supported', 'not_found'] as const;

/** The codes of a job's failure the page says in its own words (transfer.Failure). */
export const FAILURE_CODES = [
  'client_missing',
  'client_blocked',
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
