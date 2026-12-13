import { Fragment, useCallback, useEffect, useRef, useState, useSyncExternalStore, type ReactNode, type RefObject } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { numberText, type TextKey } from '../i18n/i18n.ts';
import { ApiError, connectionPath, NO_ANSWER, type Client } from '../lib/api.ts';
import { sizeText } from '../lib/cells.ts';
import { explain } from '../lib/explain.ts';
import type { Held, JobStore } from '../lib/jobStore.ts';
import { saveExport } from '../lib/save.ts';
import {
  afterStoppedSending,
  canCancel,
  canDownload,
  canRemove,
  canRun,
  canStop,
  confirmSays,
  CONTENTS,
  exportBody,
  failureCode,
  fileNameOf,
  importBody,
  jobPath,
  keepsWhatRan,
  listTables,
  nothingRanNote,
  openedOf,
  optionsOf,
  removedAt,
  routeCode,
  runToSend,
  saidOf,
  sendBlocked,
  shownFields,
  startValues,
  stopAsks,
  stopMetArriving,
  tableLabel,
  type Content,
  type DriverForms,
  type Job,
  type JobFailure,
  type Opened,
  type Said,
  type Sent,
  type TransferForms,
  type TransferKind,
} from '../lib/transfer.ts';
import type { Driver, Field, ListAnswer, Ref } from '../lib/wire.ts';
import { ConfirmDialog } from '../ui/Dialog.tsx';
import { Busy, ErrorGuide, Guidance, useWho } from '../ui/Guidance.tsx';
import { Icon, type IconName } from '../ui/Icon.tsx';
import { Say, Shown } from '../ui/Shown.tsx';
import '../styles/transfer.css';

// An export or an import of one database, in a tab of its own
// (lib/transfer.ts holds the rules). Until its job is made the tab is the
// start form, which needs its connection open: an export's content, tables
// and the driver's options; an import's file, checked against the program's
// bound before anything is sent. Once the job is made the tab stands on the
// job alone: it is rebuilt from the job's JSON (lib/jobStore.ts), whoever
// read it last, and works whether its connection is open or not.
//
// An import goes in steps, each said as what it is: the file is sent (its
// progress shown, stoppable); the program inspects it; a refused file shows
// every reason with its line, says plainly that nothing ran and offers no
// way to run; a ready file shows the plan in the driver's words, with the
// caution on code set apart, and runs only after the tool's own confirmation
// window, with the confirmation the job carries. A run or a stop that got no
// answer may or may not have happened: the tab reads the job and says what
// it says, and offers that run again only after a reading taken since. A
// sending this tab stopped is said as stopped in time, or as gone on, only
// from a reading of the job asked after the stop; until one comes the stop is
// said as being confirmed, and past a short wait as not known yet, the job
// read again. A tab closed while it sends stops the sending and reads nothing.

/** The most tables an export names (internal/core/transfer, MaxTables). */
export const MAX_TABLES = 1000;

/** The store's reading of a job; re-rendered on every change of the store. */
export function useHeld(store: JobStore, id: string | null): Held | null {
  const subscribe = useCallback((fn: () => void) => store.subscribe(fn), [store]);
  useSyncExternalStore(subscribe, () => store.stamp());
  return id === null ? null : store.get(id);
}

/**
 * Reads a job once into the store, with the mark it was asked with
 * (JobStore.ask); a job the program no longer has is forgotten. Null when it
 * was read, else the error.
 */
export async function readJob(client: Client, store: JobStore, id: string): Promise<unknown> {
  const asked = store.ask();
  try {
    store.seen(await client.get<Job>(jobPath(id)), asked);
    return null;
  } catch (err) {
    if (err instanceof ApiError && err.status === 404 && err.code === 'not_found') store.forget(id);
    return err;
  }
}

const isAbort = (err: unknown) => err instanceof DOMException && err.name === 'AbortError';

/** A whole number of minutes, or of seconds under one minute, as the reader reads it. */
export function useSpan(): (seconds: number) => string {
  const { t, lang } = useI18n();
  return (seconds) => (seconds >= 60 ? t('xfer.minutes', { n: numberText(Math.round(seconds / 60), lang) }) : t('xfer.seconds', { n: numberText(Math.max(0, Math.round(seconds)), lang) }));
}

/** A moment of the program's (RFC 3339), as the reader's date and time; '' for none. */
export function useWhen(): (iso: string) => string {
  const { locale } = useI18n();
  return (iso) => {
    const at = Date.parse(iso);
    return iso === '' || Number.isNaN(at) ? '' : new Date(at).toLocaleString(locale);
  };
}

const SAID_ICON: Record<Said, IconName> = {
  awaiting_file: 'import',
  arriving: 'import',
  inspecting: 'search',
  ready: 'ok',
  refused: 'err',
  running: 'run',
  done: 'ok',
  failed: 'err',
  cancelled: 'stop',
  not_stopped: 'warn',
};

const SAID_TONE: Record<Said, string> = {
  awaiting_file: '',
  arriving: 'acc',
  inspecting: 'acc',
  ready: 'acc',
  refused: 'danger',
  running: 'acc',
  done: 'ok',
  failed: 'danger',
  cancelled: 'warn',
  not_stopped: 'warn',
};

/** A job's state, as a chip. */
export function JobState({ job, sending = false }: { job: Job; sending?: boolean }) {
  const { t } = useI18n();
  const said = sending ? 'arriving' : saidOf(job);
  return (
    <span className={`chip xfer-state ${SAID_TONE[said]}`} data-testid="xfer-state" data-state={said}>
      <Icon name={SAID_ICON[said]} size="s" />
      {t(`xfer.state.${said}` as TextKey)}
    </span>
  );
}

/**
 * A failure of a job: the page's own words for the transfer's codes, the
 * engine's guidance otherwise; the client program and the driver's fix where
 * it names them; for an import, what a failure keeps, in the driver's words.
 */
export function JobFailureGuide({ job, failure }: { job: Job; failure: JobFailure }) {
  const { t, dt } = useI18n();
  const whoText = useWho();
  const own = failureCode(failure.code);
  const e = own ? null : explain(new ApiError(422, { code: failure.code, message: failure.message, state: failure.state, details: failure.details }));
  const unknown = failure.code === 'not_stopped';
  return (
    <Guidance
      tone={unknown ? 'unknown' : 'failed'}
      title={own ? t(`xfer.fail.${failure.code}.title` as TextKey) : t(e!.title)}
      who={own ? (unknown ? '' : whoText('you')) : whoText(e!.who)}
      next={own ? t(`xfer.fail.${failure.code}.next` as TextKey) : t(e!.next)}
      testId={unknown ? 'xfer-not-stopped' : 'xfer-failure'}
      details={
        <p className="mono">
          {t('guide.code')}: <Shown text={failure.code} oneLine />
          {failure.state !== '' && (
            <>
              {` · ${t('guide.state')}: `}
              <Shown text={failure.state} oneLine />
            </>
          )}
        </p>
      }
    >
      {failure.program !== '' && <ClientLine code={failure.code} program={failure.program} found={failure.found} least={failure.least} fix={failure.fix} />}
      {failure.code === 'privileged_user' && failure.details.length > 0 && (
        <p className="guide-words" data-testid="xfer-rights">
          <span className="muted">{t('err.engine.privileged_user.rights')} </span>
          <Shown text={failure.details.join(', ')} oneLine />
        </p>
      )}
      {failure.message !== '' && (
        <p className="guide-words">
          <span className="muted">{t(own || e?.wordsFrom !== 'database' ? 'guide.words' : 'guide.words_db')} </span>
          <Shown text={failure.message} className="engine-words" />
        </p>
      )}
      {job.state === 'refused' && <p data-testid="xfer-nothing-ran-refused">{t('xfer.refused.nothing')}</p>}
      {job.kind === 'import' && job.plan !== null && job.state !== 'refused' && (
        <p data-testid="xfer-kept">
          <span className="muted">{t('xfer.kept')} </span>
          {dt(job.plan.note)}
        </p>
      )}
    </Guidance>
  );
}

/**
 * The client program a failure names: which, the version found and the least
 * needed, and the driver's fix. One the system did not let the tool start
 * (client_blocked) is there: only its name is said, and no fix to install it.
 */
function ClientLine({ code, program, found, least, fix }: { code: string; program: string; found: string; least: string; fix: string }) {
  const { dt } = useI18n();
  if (code === 'client_blocked') {
    return (
      <div className="guide-words" data-testid="xfer-client">
        <p>
          <Say k="xfer.client.blocked" data={{ program }} />
        </p>
      </div>
    );
  }
  return (
    <div className="guide-words" data-testid="xfer-client">
      <p>
        {found !== '' && least !== '' ? (
          <Say k="xfer.client.old" data={{ program, found, least }} />
        ) : least !== '' ? (
          <Say k="xfer.client.missing_least" data={{ program, least }} />
        ) : (
          <Say k="xfer.client.missing" data={{ program }} />
        )}
      </p>
      {fix !== '' && <p data-testid="xfer-client-fix">{dt(fix)}</p>}
    </div>
  );
}

/**
 * An answer of a transfer route that refused or failed: the page's own words
 * for the transfer's codes, with the fix; the general guidance otherwise.
 * start: the start of a job, where not_found is the connection's, not a job's.
 */
export function TransferProblem({ error, start = false, upload = false, limits, onJobs, action }: {
  error: unknown;
  start?: boolean;
  /** The answer of the file route (PUT .../file): its 400 is an empty file. */
  upload?: boolean;
  limits: TransferForms['limits'] | null;
  onJobs?: () => void;
  action?: ReactNode;
}) {
  const { t, locale, lang } = useI18n();
  const whoText = useWho();
  if (upload && error instanceof ApiError && error.status === 400 && error.code === 'invalid_request') {
    // The file route takes any bytes; the one body it refuses is an empty one (transfer.go).
    return (
      <Guidance
        tone="failed"
        title={t('xfer.err.upload_empty.title')}
        who={whoText('you')}
        next={t('xfer.err.upload_empty.next')}
        testId="xfer-problem"
        action={action}
        details={
          <p className="mono">
            {t('guide.code')}: <Shown text={error.code} oneLine />
          </p>
        }
      >
        <span hidden data-testid="xfer-problem-code" data-code="upload_empty" />
      </Guidance>
    );
  }
  if (!(error instanceof ApiError) || error.status === 0 || !routeCode(error.code) || (start && error.code === 'not_found')) {
    if (error instanceof ApiError && error.code === NO_ANSWER && error.unanswered !== null && error.unanswered !== 'nothing') {
      return (
        <ErrorGuide error={error} testId="xfer-problem" action={action}>
          <p data-testid="xfer-unanswered">{t(start ? 'xfer.unanswered.start' : 'xfer.unanswered.read')}</p>
        </ErrorGuide>
      );
    }
    return <ErrorGuide error={error} testId="xfer-problem" action={action} />;
  }
  const code = error.code;
  let title: string;
  if (code === 'too_large') {
    title = error.status === 507 ? t('xfer.err.too_large.disk') : error.limit !== null ? t('xfer.err.too_large.limit', { size: sizeText(error.limit, locale) }) : t('xfer.err.too_large.title');
  } else if (code === 'too_many_jobs' && limits) {
    title = t('xfer.err.too_many_jobs.limit', { n: numberText(limits.max_jobs, lang) });
  } else if (code === 'too_many_working' && limits) {
    title = t('xfer.err.too_many_working.limit', { n: numberText(limits.max_working, lang) });
  } else {
    title = t(`xfer.err.${code}.title` as TextKey);
  }
  const next = code === 'too_large' && error.status === 507 ? t('xfer.err.too_large.disk_next') : t(`xfer.err.${code}.next` as TextKey);
  const toJobs = (code === 'too_many_jobs' || code === 'too_many_working') && onJobs;
  return (
    <Guidance
      tone="failed"
      title={title}
      who={whoText('you')}
      next={next}
      testId="xfer-problem"
      action={
        action ??
        (toJobs ? (
          <button type="button" className="btn btn-line" onClick={onJobs} data-testid="xfer-open-jobs">
            <Icon name="jobs" size="s" />
            {t('xfer.jobs.open')}
          </button>
        ) : undefined)
      }
      details={
        <p className="mono">
          {t('guide.code')}: <Shown text={code} oneLine />
        </p>
      }
    >
      <span hidden data-testid="xfer-problem-code" data-code={code} />
      {error.client && <ClientLine code={code} program={error.client.program} found={error.client.found} least={error.client.least} fix={error.client.fix} />}
    </Guidance>
  );
}

/**
 * A stop the program refused with wrong_state while the job said it was
 * reading its file: the file may still be arriving from another window, or
 * the job has just changed. Said as that; the job is read again.
 */
export function StopMetArriving() {
  const { t } = useI18n();
  return <Guidance tone="neutral" title={t('xfer.stop.arriving')} next={t('xfer.stop.arriving_next')} testId="xfer-stop-arriving" />;
}

/** A table as the start form and the job's facts name it: the containers below the database (a schema), then its name. */
function TableName({ table, database }: { table: Pick<Ref, 'path' | 'name'>; database: string[] }) {
  const label = tableLabel(table, database);
  return (
    <span data-testid="xfer-table-name">
      {label.below !== '' && (
        <span className="muted">
          <Shown text={label.below} oneLine />
          {' › '}
        </span>
      )}
      <Shown text={label.name} oneLine className="name" />
    </span>
  );
}

/** The file chosen for an import: its name and size, and why it is not sent where it is not. */
function ChosenFile({ file, limit }: { file: File; limit: number | null }) {
  const { t, locale } = useI18n();
  const blocked = sendBlocked(file.size, limit);
  return (
    <>
      <p data-testid="xfer-file-chosen">
        <span className="muted">{t('xfer.file.chosen')} </span>
        <Shown text={file.name} oneLine className="name" />
        {` · ${sizeText(file.size, locale)}`}
      </p>
      {blocked === 'empty' && <Guidance tone="blocked" title={t('xfer.file.empty')} next={t('xfer.file.empty_next')} testId="xfer-file-empty" />}
      {blocked === 'too_large' && limit !== null && (
        <Guidance tone="blocked" title={t('xfer.file.too_large', { size: sizeText(file.size, locale), bound: sizeText(limit, locale) })} next={t('xfer.file.too_large_next')} testId="xfer-too-large" />
      )}
    </>
  );
}

/** A job's log: the first lines and the last ones, with how many between are left out. */
function JobLog({ job }: { job: Job }) {
  const { t, lang } = useI18n();
  if (job.log.length === 0) return null;
  const head = job.log_cut > 0 ? job.log.slice(0, 20) : job.log;
  const tail = job.log_cut > 0 ? job.log.slice(20) : [];
  return (
    <section aria-label={t('xfer.log')}>
      <h3>{t('xfer.log')}</h3>
      <pre className="xfer-log" data-testid="xfer-log">
        {head.map((line, i) => (
          <span key={`h${i}`}>
            <Shown text={line} />
            {'\n'}
          </span>
        ))}
        {job.log_cut > 0 && <span className="cut">{t('xfer.log.cut', { n: numberText(job.log_cut, lang) })}</span>}
        {tail.map((line, i) => (
          <span key={`t${i}`}>
            <Shown text={line} />
            {'\n'}
          </span>
        ))}
      </pre>
    </section>
  );
}

/** The driver's options of a form: toggles and choices, with the driver's labels and help. */
function OptionFields({ fields, values, onChange, disabled }: { fields: Field[]; values: Record<string, string>; onChange: (key: string, value: string) => void; disabled: boolean }) {
  const { dt } = useI18n();
  return (
    <>
      {shownFields(fields, values).map((f) =>
        f.kind === 'toggle' ? (
          <div key={f.key} className="field-check">
            <input id={`xfer-opt-${f.key}`} type="checkbox" checked={values[f.key] === 'true'} disabled={disabled} onChange={(e) => onChange(f.key, e.target.checked ? 'true' : 'false')} data-testid={`xfer-option-${f.key}`} />
            <label htmlFor={`xfer-opt-${f.key}`}>{dt(f.label)}</label>
            {f.help !== '' && <span className="help muted">{dt(f.help)}</span>}
          </div>
        ) : f.kind === 'choice' ? (
          <div key={f.key} className="field">
            <label htmlFor={`xfer-opt-${f.key}`}>{dt(f.label)}</label>
            <select id={`xfer-opt-${f.key}`} value={values[f.key] ?? ''} disabled={disabled} onChange={(e) => onChange(f.key, e.target.value)} data-testid={`xfer-option-${f.key}`}>
              {f.choices.map((c) => (
                <option key={c.value} value={c.value}>
                  {dt(c.label)}
                </option>
              ))}
            </select>
            {f.help !== '' && <span className="help muted">{dt(f.help)}</span>}
          </div>
        ) : null,
      )}
    </>
  );
}

/** The options a job was made with, in the driver's words. */
function OptionsShown({ fields, options }: { fields: Field[]; options: Record<string, string> }) {
  const { t, dt } = useI18n();
  const shown = fields.filter((f) => options[f.key] !== undefined);
  if (shown.length === 0) return null;
  return (
    <>
      {shown.map((f) => (
        <p key={f.key}>
          <span className="k">{dt(f.label)}</span>
          <span className="v">{f.kind === 'toggle' ? t(options[f.key] === 'true' ? 'xfer.yes' : 'xfer.no') : dt(f.choices.find((c) => c.value === options[f.key])?.label ?? options[f.key] ?? '')}</span>
        </p>
      ))}
    </>
  );
}

type Busy = 'start' | 'upload' | 'run' | 'stop' | 'cancel' | 'remove' | 'download' | 'read' | null;

/** A note of the tab's own about the last thing done. */
type Note = 'removed' | 'saved' | 'fetch_stopped' | 'nothing_ran' | 'stop_arriving' | null;

/** How long the tab waits, at most, for the program to find that a stopped sending ended. */
const STOPPED_SENDING_MS = 5_000;
/** How often the tab reads the job again while what a stopped sending came to is not known. */
const STOPPED_REREAD_MS = 3_000;

/**
 * After this tab stopped its own sending: the store's mark taken at the stop
 * (only readings asked after it decide, lib/transfer.ts afterStoppedSending),
 * whether the wait for the program to find that the sending ended is over,
 * and whether a reading of the tab's since the stop failed.
 */
interface StoppedSending {
  mark: number;
  timeUp: boolean;
  failed: boolean;
  /** What the first reading that settled it said; kept, whatever is read after (a file sent again from elsewhere is the job's own matter). */
  settled?: 'stopped' | 'went_on' | 'none';
}

export function Transfer({ doc, client, work, connName, driver, forms, formsProblem, onRetryForms, store, active, onHold, onJobs }: {
  doc: { id: string; what: TransferKind; connId: string; path: string[]; job: string | null };
  /** The screens' client: a job's routes (read, file, run, stop, remove). */
  client: Client;
  /** The connection's work client while it is open: the start of a job and the list of its tables; null otherwise. */
  work: Client | null;
  connName: string;
  driver: Driver | null;
  forms: TransferForms | null;
  /** Why the program's forms could not be read; null when read or being read. */
  formsProblem: unknown;
  onRetryForms: () => void;
  store: JobStore;
  active: boolean;
  /** The tab now holds this job. */
  onHold: (job: string) => void;
  onJobs: () => void;
}) {
  const { t, dt, locale, lang } = useI18n();
  const span = useSpan();
  const when = useWhen();
  const held = useHeld(store, doc.job);
  const job = held?.job ?? null;
  const gone = doc.job !== null && store.gone(doc.job);
  const driverForms: DriverForms | null = forms && driver ? (forms.drivers.find((d) => d.driver === driver.id) ?? { driver: driver.id, export: [], import: [] }) : null;
  const fields = driverForms ? (doc.what === 'export' ? driverForms.export : driverForms.import) : [];
  const limits = forms?.limits ?? null;

  const [values, setValues] = useState<Record<string, string> | null>(null);
  const shownValues = values ?? startValues(fields);
  const [content, setContent] = useState<Content>('both');
  const [compress, setCompress] = useState(false);
  const [allTables, setAllTables] = useState(true);
  const [tables, setTables] = useState<{ list: Ref[]; cut: boolean } | null>(null);
  const [tablesProblem, setTablesProblem] = useState<unknown>(null);
  const [chosen, setChosen] = useState<Set<string>>(() => new Set());
  const [file, setFile] = useState<File | null>(null);
  const [upload, setUpload] = useState<{ sent: number; total: number } | null>(null);
  const [busy, setBusy] = useState<Busy>(null);
  const [problem, setProblem] = useState<unknown>(null);
  const [problemAt, setProblemAt] = useState<'start' | 'job' | 'upload'>('job');
  const [note, setNote] = useState<Note>(null);
  const [ask, setAsk] = useState<'run' | 'stop' | null>(null);
  /** What the confirmation window was opened with (and the reading it shows); it holds that, whatever is read meanwhile. */
  const [opened, setOpened] = useState<Opened | null>(null);
  const [shown, setShown] = useState<Job | null>(null);
  /** The file this tab sent and the program took: its name may be shown for the job's file. */
  const [sent, setSent] = useState<Sent | null>(null);
  /** When a run or a stop got no answer: nothing more is offered until a reading taken after it. */
  const [miss, setMiss] = useState<number | null>(null);
  /** This tab stopped its own sending of the job's file: what that came to is said from the readings since. */
  const [stoppedSending, setStoppedSending] = useState<StoppedSending | null>(null);
  const uploadStop = useRef<AbortController | null>(null);
  const saver = useSaveFile(client);
  const headRef = useRef<HTMLHeadingElement>(null);
  /** The tab was closed: what was under way reads nothing more and sets nothing. */
  const closed = useRef(false);

  // A file being sent, and a file being fetched, stop with their tab; a
  // sending stopped so is not followed (nothing is read for a tab that is gone).
  const stopFetch = saver.stop;
  useEffect(() => {
    closed.current = false;
    return () => {
      closed.current = true;
      uploadStop.current?.abort();
      stopFetch();
    };
  }, [stopFetch]);
  const read = useCallback(async (id: string) => {
    const err = await readJob(client, store, id);
    if (err !== null && !(err instanceof ApiError && err.code === 'not_found')) {
      setProblemAt('job');
      setProblem(err);
    }
  }, [client, store]);

  // Shown: the job is read at once (a working one is read again by the window's clock).
  useEffect(() => {
    if (active && doc.job !== null) void read(doc.job);
  }, [active, doc.job, read]);

  const fail = (err: unknown, at: 'start' | 'job' | 'upload') => {
    setProblemAt(at);
    setProblem(err);
  };
  /**
   * The start of an action. Nothing replaces this tab's own sending of a
   * file: while it goes, only its own stop is offered, and no other action
   * begins.
   */
  const begin = (what: Busy): boolean => {
    if (uploadStop.current !== null && what !== 'upload') return false;
    setBusy(what);
    setProblem(null);
    setNote(null);
    setStoppedSending(null);
    return true;
  };

  // --- the start ----------------------------------------------------------------
  const tableKey = (r: Ref) => JSON.stringify([...r.path, r.name]);
  const loadTables = async () => {
    if (!work || !driver) return;
    setTablesProblem(null);
    try {
      const out = await listTables(
        (path, kinds, after) => work.post<ListAnswer>(connectionPath(doc.connId, '/list'), kinds ? { path, kinds, after } : { path, after }),
        doc.path,
        driver.levels.length,
        MAX_TABLES,
      );
      setTables({ list: out.tables, cut: out.cut });
    } catch (err) {
      setTablesProblem(err);
    }
  };
  // The tables are listed once, when the person first chooses to name them.
  const listedOnce = useRef(false);
  useEffect(() => {
    if (allTables || listedOnce.current) return;
    listedOnce.current = true;
    void loadTables();
  });

  const startExport = async () => {
    if (!work || !begin('start')) return;
    try {
      const refs = allTables ? null : (tables?.list ?? []).filter((r) => chosen.has(tableKey(r)));
      const asked = store.ask();
      const out = await work.post<Job>(connectionPath(doc.connId, '/exports'), exportBody(doc.path, content, refs, compress, optionsOf(fields, shownValues)));
      store.seen(out, asked);
      onHold(out.id);
    } catch (err) {
      fail(err, 'start');
    } finally {
      setBusy(null);
    }
  };

  /**
   * After this tab stopped its sending: the job is read until a reading asked
   * since the stop says what came of it (lib/transfer.ts,
   * afterStoppedSending), while the wait of STOPPED_SENDING_MS lasts;
   * meanwhile the tab says the stop is being confirmed. The wait is the
   * clock's, set at the stop (below), not a reading's: a reading that waits
   * (the page gets no answer) does not hold it. When the wait ends unsettled
   * (the readings failed or wait, or the job still says its file is
   * arriving), the tab says that this is not known yet and keeps reading the
   * job (see below): the note follows the first reading that settles it.
   */
  const followStoppedSending = async (id: string, mark: number) => {
    const until = Date.now() + STOPPED_SENDING_MS;
    for (;;) {
      const err = await readJob(client, store, id);
      if (closed.current) return;
      if (err !== null) setStoppedSending((s) => (s !== null && s.mark === mark ? { ...s, failed: true } : s));
      const held = store.get(id);
      const reading = store.gone(id) ? 'gone' : held !== null && held.asked > mark ? held.job : err !== null ? 'failed' : null;
      if (afterStoppedSending(reading, false) !== 'confirming' || Date.now() >= until) break;
      await new Promise((r) => setTimeout(r, 300));
      if (closed.current) return;
    }
  };
  // The wait for what a stopped sending came to ends by the clock, set at the
  // stop: cleared when the tab closes or the stop's state is replaced.
  const stopMark = stoppedSending?.mark ?? null;
  useEffect(() => {
    if (stopMark === null) return;
    const timer = setTimeout(() => setStoppedSending((s) => (s !== null && s.mark === stopMark ? { ...s, timeUp: true } : s)), STOPPED_SENDING_MS);
    return () => clearTimeout(timer);
  }, [stopMark]);

  const send = async (id: string, f: File) => {
    if (sendBlocked(f.size, limits?.max_file_bytes) !== null) return;
    const stop = new AbortController();
    if (!begin('upload')) return;
    uploadStop.current = stop;
    setUpload({ sent: 0, total: f.size });
    let took: Job | null = null;
    try {
      const asked = store.ask();
      took = await client.upload<Job>(jobPath(id, '/file'), f, (sent, total) => setUpload({ sent, total }), stop.signal);
      // The chosen file's name stands for the job's file only when the program took this file.
      if (took.id === id && took.file !== null && took.file.size === f.size) setSent({ job: id, name: f.name, size: f.size });
      store.seen(took, asked);
      // The answer says "inspecting" as of the end of the sending; a reading
      // that came meanwhile may be newer (ready), and nothing in the job's
      // JSON orders the two. One reading asked now is newer than both.
      void readJob(client, store, id);
    } catch (err) {
      uploadStop.current = null;
      // The tab was closed (its sending stopped with it): nothing is read or set.
      if (closed.current) return;
      setUpload(null);
      if (isAbort(err)) {
        // Only readings asked from here on decide what came of the stop.
        const mark = store.ask();
        setStoppedSending({ mark, timeUp: false, failed: false });
        setBusy(null);
        setFile(null);
        await followStoppedSending(id, mark);
      } else {
        fail(err, 'upload');
        // What the job says now: it waits for its file again, or it has it.
        void readJob(client, store, id);
      }
    } finally {
      uploadStop.current = null;
      if (!closed.current) {
        setUpload(null);
        setBusy(null);
        // A file not taken is chosen again: the waiting section shows nothing chosen, and Send waits for a choice.
        if (took === null) setFile(null);
      }
    }
  };

  const startImport = async () => {
    if (!work || !file || sendBlocked(file.size, limits?.max_file_bytes) !== null || !begin('start')) return;
    let made: Job;
    try {
      const asked = store.ask();
      made = await work.post<Job>(connectionPath(doc.connId, '/imports'), importBody(doc.path, optionsOf(fields, shownValues)));
      store.seen(made, asked);
      onHold(made.id);
    } catch (err) {
      fail(err, 'start');
      setBusy(null);
      return;
    }
    await send(made.id, file);
  };

  // --- the job's actions ------------------------------------------------------------
  /** Opens the confirmation window on the reading shown now; the window holds it. */
  const askRun = () => {
    if (!job || !canRun(job)) return;
    setOpened(openedOf(job));
    setShown(job);
    setAsk('run');
  };
  const closeAsk = () => {
    setAsk(null);
    setOpened(null);
    setShown(null);
  };

  const run = async () => {
    // Only a job that may run now, still as the window showed it; what is
    // sent is the confirmation of the plan that was shown (lib/transfer.ts).
    const body = runToSend(job, opened);
    if (!job || body === null || !begin('run')) return;
    try {
      const asked = store.ask();
      store.seen(await client.post<Job>(jobPath(job.id, '/run'), body), asked);
    } catch (err) {
      if (err instanceof ApiError && err.code === NO_ANSWER) setMiss(Date.now());
      if (err instanceof ApiError && nothingRanNote(err.code)) setNote('nothing_ran');
      else fail(err, 'job');
      void read(job.id);
    } finally {
      setBusy(null);
      closeAsk();
    }
  };

  const stop = async (what: 'stop' | 'cancel') => {
    if (!job || !begin(what)) return;
    try {
      const asked = store.ask();
      store.seen(await client.post<Job>(jobPath(job.id, '/cancel'), {}), asked);
    } catch (err) {
      if (err instanceof ApiError && stopMetArriving(job, err.code)) setNote('stop_arriving');
      else fail(err, 'job');
      if (err instanceof ApiError && err.code === NO_ANSWER) setMiss(Date.now());
      void read(job.id);
    } finally {
      setBusy(null);
      setAsk(null);
    }
  };

  const remove = async () => {
    if (!job || !begin('remove')) return;
    try {
      await client.del(jobPath(job.id));
      store.forget(job.id);
      setNote('removed');
    } catch (err) {
      fail(err, 'job');
      void read(job.id);
    } finally {
      setBusy(null);
    }
  };

  const download = async () => {
    if (!job || !canDownload(job) || !begin('download')) return;
    const err = await saver.save(job);
    if (err === null) setNote('saved');
    else if (isAbort(err)) setNote('fetch_stopped');
    else fail(err, 'job');
    setBusy(null);
  };

  const fresh = miss === null || (held !== null && held.at > miss);
  /** What this tab's stopped sending came to, from the readings asked since the stop alone; null when it stopped none. */
  const sinceStop =
    stoppedSending === null
      ? null
      : (stoppedSending.settled ??
        afterStoppedSending(gone ? 'gone' : held !== null && held.asked > stoppedSending.mark ? held.job : stoppedSending.failed ? 'failed' : null, stoppedSending.timeUp));
  useEffect(() => {
    if (stoppedSending === null || stoppedSending.settled !== undefined) return;
    if (sinceStop === 'stopped' || sinceStop === 'went_on' || sinceStop === 'none') setStoppedSending({ ...stoppedSending, settled: sinceStop });
  }, [sinceStop, stoppedSending]);
  // Not known yet: the job is read again, while the tab is shown and the page
  // is visible, until a reading settles it (the head's "Read the job again"
  // reads it at once).
  const unsettled = sinceStop === 'unknown' && active;
  useEffect(() => {
    if (!unsettled || doc.job === null) return;
    const id = doc.job;
    const timer = setInterval(() => {
      if (document.visibilityState === 'visible') void read(id);
    }, STOPPED_REREAD_MS);
    return () => clearInterval(timer);
  }, [unsettled, doc.job, read]);
  const title = doc.what === 'export' ? 'xfer.title.export' : 'xfer.title.import';
  const dbName = doc.path.join(' › ');
  /** This tab sends the job's file now: the sending and its own stop are all that is shown of the job. */
  const sending = upload !== null || busy === 'upload';
  // While this tab sends, the program already says "inspecting" (it takes that
  // state as the file starts to arrive): said here as the file arriving.
  const said: Said | null = job ? (sending ? 'arriving' : saidOf(job)) : null;
  const working = busy !== null && busy !== 'read';

  const head = (
    <div className="tb">
      <h2 className="view-title" tabIndex={-1} ref={headRef} data-testid="xfer-heading">
        <Icon name={doc.what === 'export' ? 'export' : 'import'} />
        <Say k={title} data={{ database: dbName }} />
      </h2>
      <span className="sep" />
      <span className="muted">
        <Shown text={connName} oneLine className="name" />
      </span>
      {job && <JobState job={job} sending={sending} />}
      <div className="right">
        {job && (
          <button type="button" className="btn btn-icon" onClick={() => void read(job.id)} title={t('xfer.reread')} aria-label={t('xfer.reread')} data-testid="xfer-reread">
            <Icon name="refresh" />
          </button>
        )}
      </div>
    </div>
  );

  // --- before the job: the start form ------------------------------------------------
  if (doc.job === null) {
    const blocked = file !== null && sendBlocked(file.size, limits?.max_file_bytes) !== null;
    const noneChosen = !allTables && chosen.size === 0;
    return (
      <section className="xfer-view" aria-label={t(title, { database: dbName })} data-testid="transfer-view" data-what={doc.what} data-state="start">
        {head}
        <div className="xfer-body">
          {forms === null && formsProblem === null && <Busy>{t('xfer.forms.loading')}</Busy>}
          {forms === null && formsProblem !== null && (
            <ErrorGuide
              error={formsProblem}
              testId="xfer-forms-failed"
              action={
                <button type="button" className="btn btn-line" onClick={onRetryForms}>
                  {t('action.try_again')}
                </button>
              }
            />
          )}
          {forms !== null && work === null && <Guidance tone="blocked" title={t('xfer.start.not_open')} next={t('xfer.start.not_open_next')} testId="xfer-not-open" />}
          {forms !== null && doc.what === 'export' && (
            <section className="form-body" aria-label={t('xfer.export.form')}>
              <p className="muted" data-testid="xfer-lead">{t('xfer.export.lead')}</p>
              <fieldset className="field">
                <legend>{t('xfer.content')}</legend>
                <div className="segs" role="radiogroup">
                  {CONTENTS.map((c) => (
                    <label key={c} className={`seg${content === c ? ' on' : ''}`}>
                      <input type="radio" name={`xfer-content-${doc.id}`} checked={content === c} onChange={() => setContent(c)} data-testid={`xfer-content-${c}`} />
                      {t(`xfer.content.${c}` as TextKey)}
                    </label>
                  ))}
                </div>
              </fieldset>
              <fieldset className="field">
                <legend>{t('xfer.tables')}</legend>
                <div className="segs" role="radiogroup">
                  <label className={`seg${allTables ? ' on' : ''}`}>
                    <input type="radio" name={`xfer-tables-${doc.id}`} checked={allTables} onChange={() => setAllTables(true)} data-testid="xfer-tables-all" />
                    {t('xfer.tables.all')}
                  </label>
                  <label className={`seg${allTables ? '' : ' on'}`}>
                    <input type="radio" name={`xfer-tables-${doc.id}`} checked={!allTables} onChange={() => setAllTables(false)} data-testid="xfer-tables-chosen" />
                    {t('xfer.tables.chosen')}
                  </label>
                </div>
              </fieldset>
              {!allTables && (
                <div className="field">
                  <span className="lab" />
                  {tables === null && tablesProblem === null && <Busy>{t('xfer.tables.loading')}</Busy>}
                  {tablesProblem !== null && (
                    <ErrorGuide
                      error={tablesProblem}
                      testId="xfer-tables-failed"
                      action={
                        <button type="button" className="btn btn-line" onClick={() => void loadTables()}>
                          {t('action.try_again')}
                        </button>
                      }
                    />
                  )}
                  {tables !== null && tables.list.length === 0 && <p className="muted" data-testid="xfer-tables-none">{t('xfer.tables.none')}</p>}
                  {tables !== null && tables.list.length > 0 && (
                    <div className="xfer-tables" role="group" aria-label={t('xfer.tables')} data-testid="xfer-tables">
                      {tables.list.map((r) => {
                        const k = tableKey(r);
                        return (
                          <label key={k} data-testid="xfer-table" data-name={r.name}>
                            <input
                              type="checkbox"
                              checked={chosen.has(k)}
                              onChange={(e) =>
                                setChosen((s) => {
                                  const next = new Set(s);
                                  if (e.target.checked) next.add(k);
                                  else next.delete(k);
                                  return next;
                                })
                              }
                            />
                            <TableName table={r} database={doc.path} />
                          </label>
                        );
                      })}
                    </div>
                  )}
                  {tables !== null && tables.cut && <p className="muted" data-testid="xfer-tables-cut">{t('xfer.tables.cut', { n: numberText(MAX_TABLES, lang) })}</p>}
                  {tables !== null && <p className="muted">{t('xfer.tables.count', { n: numberText(chosen.size, lang) })}</p>}
                </div>
              )}
              <div className="field-check">
                <input id={`xfer-compress-${doc.id}`} type="checkbox" checked={compress} onChange={(e) => setCompress(e.target.checked)} data-testid="xfer-compress" />
                <label htmlFor={`xfer-compress-${doc.id}`}>{t('xfer.compress')}</label>
                <span className="help muted">{t('xfer.compress.help')}</span>
              </div>
              <OptionFields fields={fields} values={shownValues} onChange={(k, v) => setValues({ ...shownValues, [k]: v })} disabled={working} />
              {limits && <p className="muted" data-testid="xfer-time-limit">{t('xfer.limit.export', { time: span(limits.export_seconds) })}</p>}
              <div className="xfer-actions">
                <button type="button" className="btn btn-primary" disabled={work === null || working || noneChosen} onClick={() => void startExport()} data-testid="xfer-start">
                  <Icon name="export" size="s" />
                  {t('xfer.export.start')}
                </button>
                {busy === 'start' && <Busy>{t('xfer.starting')}</Busy>}
                {noneChosen && <span className="muted">{t('xfer.tables.choose')}</span>}
              </div>
            </section>
          )}
          {forms !== null && doc.what === 'import' && (
            <section className="form-body" aria-label={t('xfer.import.form')}>
              <p className="muted" data-testid="xfer-lead">{t('xfer.import.lead')}</p>
              <div className="field">
                <label htmlFor={`xfer-file-${doc.id}`}>{t('xfer.file')}</label>
                <input
                  id={`xfer-file-${doc.id}`}
                  type="file"
                  disabled={working}
                  onChange={(e) => {
                    setFile(e.target.files?.[0] ?? null);
                    setProblem(null);
                  }}
                  data-testid="xfer-file"
                />
                {limits && <span className="help muted">{t('xfer.file.bound', { size: sizeText(limits.max_file_bytes, locale) })}</span>}
              </div>
              {file && <ChosenFile file={file} limit={limits?.max_file_bytes ?? null} />}
              <OptionFields fields={fields} values={shownValues} onChange={(k, v) => setValues({ ...shownValues, [k]: v })} disabled={working} />
              <div className="xfer-actions">
                <button type="button" className="btn btn-primary" disabled={work === null || working || file === null || blocked} onClick={() => void startImport()} data-testid="xfer-send">
                  <Icon name="import" size="s" />
                  {t('xfer.import.send')}
                </button>
                {busy === 'start' && <Busy>{t('xfer.starting')}</Busy>}
              </div>
            </section>
          )}
          {problem !== null && <TransferProblem error={problem} start={problemAt === 'start'} limits={limits} onJobs={onJobs} />}
        </div>
      </section>
    );
  }

  // --- the job --------------------------------------------------------------------------
  const facts = job && (
    <section aria-label={t('xfer.facts')}>
      <div className="kv" data-testid="xfer-facts">
        <p>
          <span className="k">{t('xfer.fact.database')}</span>
          <span className="v">
            <Shown text={dbName} oneLine className="name" />
          </span>
        </p>
        <p>
          <span className="k">{t('xfer.fact.created')}</span>
          <span className="v">{when(job.created)}</span>
        </p>
        {job.ended !== '' && (
          <p>
            <span className="k">{t('xfer.fact.ended')}</span>
            <span className="v">{when(job.ended)}</span>
          </p>
        )}
        {removedAt(job) !== '' && (
          <p data-testid="xfer-expires">
            <span className="k">{t('xfer.fact.expires')}</span>
            <span className="v">{when(removedAt(job))}</span>
          </p>
        )}
        {job.kind === 'export' && (
          <>
            <p>
              <span className="k">{t('xfer.content')}</span>
              <span className="v">{t(`xfer.content.${job.content === 'structure' || job.content === 'data' ? job.content : 'both'}` as TextKey)}</span>
            </p>
            <p>
              <span className="k">{t('xfer.tables')}</span>
              <span className="v" data-testid="xfer-fact-tables">
                {job.tables.length === 0
                  ? t('xfer.tables.all')
                  : job.tables.map((r, i) => (
                      <Fragment key={i}>
                        {i > 0 && ', '}
                        <TableName table={r} database={job.path} />
                      </Fragment>
                    ))}
              </span>
            </p>
            <p>
              <span className="k">{t('xfer.compress')}</span>
              <span className="v">{t(job.compress ? 'xfer.yes' : 'xfer.no')}</span>
            </p>
          </>
        )}
        <OptionsShown fields={fields} options={job.options} />
        {job.file && (
          <p data-testid="xfer-fact-file">
            <span className="k">{t('xfer.fact.file')}</span>
            <span className="v">
              <Shown text={fileNameOf(job, sent)} oneLine className="name" />
              {` · ${sizeText(job.file.size, locale)}`}
            </span>
          </p>
        )}
      </div>
    </section>
  );

  const running = said === 'running' || said === 'inspecting';
  const limitText =
    job && limits
      ? said === 'inspecting'
        ? t('xfer.limit.inspect', { time: span(limits.inspect_seconds) })
        : said === 'running'
          ? t(job.kind === 'export' ? 'xfer.limit.export' : 'xfer.limit.import', { time: span(job.kind === 'export' ? limits.export_seconds : limits.import_seconds) })
          : null
      : null;

  const inspection = job?.inspection ?? null;
  const plan = job?.plan ?? null;
  /** Why the open confirmation window confirms nothing now; null while it confirms what it shows. */
  const windowSays = opened === null ? null : confirmSays(gone ? null : job, opened);

  return (
    <section className="xfer-view" aria-label={t(title, { database: dbName })} data-testid="transfer-view" data-what={doc.what} data-state={gone ? 'gone' : (said ?? 'reading')}>
      {head}
      {/* The link the browser saves a fetched file through (lib/save.ts); never shown. */}
      <a ref={saver.link} className="xfer-hidden-link" aria-hidden="true" tabIndex={-1} data-testid="xfer-save-link" />
      <div className="xfer-body">
        {gone && (
          <Guidance tone="neutral" title={t(note === 'removed' ? 'xfer.removed' : 'xfer.gone')} next={t('xfer.gone_next')} testId={note === 'removed' ? 'xfer-removed' : 'xfer-gone'} />
        )}
        {!gone && !job && <Busy>{t('xfer.reading')}</Busy>}
        {!gone && job && (
          <>
            {/* What the job says now, each state as what it is. */}
            {said === 'awaiting_file' && busy !== 'start' && (
              <section aria-label={t('xfer.file')}>
                <Guidance tone="waiting" title={t('xfer.awaiting')} next={t('xfer.awaiting_next')} testId="xfer-awaiting" />
                {/* The input and the file kept agree: this section starts with nothing chosen (a file not taken is let go, see send). */}
                <div className="xfer-file">
                  <input
                    type="file"
                    aria-label={t('xfer.file')}
                    disabled={working}
                    onChange={(e) => {
                      setFile(e.target.files?.[0] ?? null);
                      setProblem(null);
                    }}
                    data-testid="xfer-file"
                  />
                  <button
                    type="button"
                    className="btn btn-primary"
                    disabled={file === null || working || sendBlocked(file.size, limits?.max_file_bytes) !== null}
                    onClick={() => file && void send(job.id, file)}
                    data-testid="xfer-send"
                  >
                    <Icon name="import" size="s" />
                    {t('xfer.import.send_again')}
                  </button>
                </div>
                {file && <ChosenFile file={file} limit={limits?.max_file_bytes ?? null} />}
              </section>
            )}
            {upload !== null && (
              <section aria-label={t('xfer.sending')} data-testid="xfer-upload">
                <Busy testId="xfer-sending">
                  {t('xfer.sending.progress', { sent: sizeText(upload.sent, locale), total: sizeText(upload.total, locale) })}
                </Busy>
                <progress className="xfer-progress" max={Math.max(1, upload.total)} value={upload.sent} aria-label={t('xfer.sending')} />
                <div className="xfer-actions">
                  <button type="button" className="btn btn-line" onClick={() => uploadStop.current?.abort()} data-testid="xfer-upload-stop">
                    <Icon name="stop" size="s" />
                    {t('xfer.sending.stop')}
                  </button>
                </div>
              </section>
            )}
            {/* A file arriving that this tab does not send (after its own stop, the stop's note says what is known). */}
            {said === 'arriving' && !sending && sinceStop !== 'confirming' && sinceStop !== 'unknown' && (
              <section aria-label={t('xfer.state.arriving')}>
                <Busy testId="xfer-arriving">{t('xfer.state.arriving')}</Busy>
                <p className="muted" data-testid="xfer-arriving-elsewhere">{t('xfer.arriving.elsewhere')}</p>
              </section>
            )}
            {said === 'inspecting' && <Busy testId="xfer-inspecting">{t('xfer.inspecting')}</Busy>}
            {said === 'running' && (
              <section aria-label={t('xfer.state.running')}>
                <Busy testId="xfer-running">
                  {job.kind === 'export'
                    ? t('xfer.running.export', { size: sizeText(job.progress.bytes, locale) })
                    : job.progress.total > 0
                      ? t('xfer.running.import', { done: sizeText(job.progress.bytes, locale), total: sizeText(job.progress.total, locale) })
                      : t('xfer.running.import_plain')}
                </Busy>
                {job.kind === 'import' && job.progress.total > 0 && <progress className="xfer-progress" max={job.progress.total} value={job.progress.bytes} aria-label={t('xfer.state.running')} />}
              </section>
            )}
            {limitText && (
              <p className="muted" data-testid="xfer-time-limit">
                <Icon name="clock" size="s" /> {limitText}
              </p>
            )}
            {said === 'done' && job.kind === 'export' && (
              <Guidance
                tone="success"
                title={t('xfer.done.export')}
                next={t('xfer.done.export_next')}
                testId="xfer-done"
                action={
                  canDownload(job) ? (
                    <button type="button" className="btn btn-primary" disabled={working} onClick={() => void download()} data-testid="xfer-download">
                      <Icon name="download" size="s" />
                      {t('xfer.download')}
                    </button>
                  ) : undefined
                }
              >
                {job.file && (
                  <p data-testid="xfer-done-file">
                    <Shown text={job.file.name} oneLine className="name" />
                    {` · ${sizeText(job.file.size, locale)}`}
                    {job.file.compressed && ` · ${t('xfer.compressed')}`}
                  </p>
                )}
              </Guidance>
            )}
            {/* Said as done and no more: whether the tree was read again depends on what this page saw (lib/jobStore.ts). */}
            {said === 'done' && job.kind === 'import' && <Guidance tone="success" title={t('xfer.done.import')} testId="xfer-done" />}
            {said === 'cancelled' && (
              <Guidance tone="neutral" title={t(job.kind === 'export' ? 'xfer.cancelled.export' : 'xfer.cancelled.import')} testId="xfer-cancelled">
                {job.kind === 'import' && job.plan !== null && keepsWhatRan(job) && (
                  <p data-testid="xfer-kept">
                    <span className="muted">{t('xfer.kept')} </span>
                    {dt(job.plan.note)}
                  </p>
                )}
              </Guidance>
            )}
            {(said === 'failed' || said === 'not_stopped' || (said === 'refused' && job.error?.code !== 'refused')) && job.error && <JobFailureGuide job={job} failure={job.error} />}
            {said === 'refused' && (job.error?.code === 'refused' || (inspection?.refusals.length ?? 0) > 0) && (
              <Guidance tone="failed" title={t('xfer.refused')} next={t('xfer.refused_next')} testId="xfer-refused">
                {inspection && inspection.refusals.length > 0 && (
                  <ul className="xfer-refusals" data-testid="xfer-refusals">
                    {inspection.refusals.map((r, i) => (
                      <li key={i} data-testid="xfer-refusal" data-line={r.line} data-rule={r.rule}>
                        <span>
                          {r.line > 0 ? `${t('xfer.line', { n: numberText(r.line, lang) })}: ` : ''}
                          {dt(r.reason)}
                        </span>
                        {r.excerpt !== '' && <Shown text={r.excerpt} oneLine className="excerpt" />}
                      </li>
                    ))}
                  </ul>
                )}
                {inspection?.refusals_cut && <p className="muted" data-testid="xfer-refusals-cut">{t('xfer.refusals_cut')}</p>}
              </Guidance>
            )}

            {/* The inspection and the plan: what a run would do, in the driver's words. */}
            {job.kind === 'import' && inspection && (said === 'ready' || said === 'refused' || said === 'running' || said === 'done' || said === 'failed' || said === 'cancelled' || said === 'not_stopped') && (
              <section aria-label={t('xfer.inspection')} data-testid="xfer-inspection">
                <h3>{t('xfer.inspection')}</h3>
                <div className="kv">
                  <p>
                    <span className="k">{t('xfer.insp.statements')}</span>
                    <span className="v" data-testid="xfer-statements">{numberText(inspection.statements, lang)}</span>
                  </p>
                  {inspection.rows > 0 && (
                    <p>
                      <span className="k">{t('xfer.insp.rows')}</span>
                      <span className="v">{numberText(inspection.rows, lang)}</span>
                    </p>
                  )}
                  <p>
                    <span className="k">{t('xfer.insp.destructive')}</span>
                    <span className={`v${inspection.destructive > 0 ? ' warn' : ''}`} data-testid="xfer-destructive">{numberText(inspection.destructive, lang)}</span>
                  </p>
                  <p>
                    <span className="k">{t('xfer.insp.code')}</span>
                    <span className="v" data-testid="xfer-code-count">{numberText(inspection.code, lang)}</span>
                  </p>
                </div>
                {inspection.kinds.length > 0 && (
                  <table className="grid xfer-kinds" data-testid="xfer-kinds">
                    <thead>
                      <tr>
                        <th scope="col">{t('xfer.insp.kind')}</th>
                        <th scope="col" className="r">{t('xfer.insp.count')}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {inspection.kinds.map((k) => (
                        <tr key={k.words} data-testid="xfer-kind">
                          <td className="mono">
                            <Shown text={k.words} oneLine />
                          </td>
                          <td className="r num">{numberText(k.count, lang)}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                )}
                {inspection.kinds_cut && <p className="muted">{t('xfer.insp.kinds_cut')}</p>}
                {inspection.blank.length > 0 && (
                  <p className="muted" data-testid="xfer-blank">
                    {t('xfer.insp.blank', { lines: inspection.blank.map((n) => numberText(n, lang)).join(', ') })}
                  </p>
                )}
              </section>
            )}
            {job.kind === 'import' && plan && said !== 'refused' && (
              <section className="xfer-plan" aria-label={t('xfer.plan')} data-testid="xfer-plan">
                <h3>{t('xfer.plan')}</h3>
                {plan.code !== '' && (
                  <div className="xfer-caution" role="note" data-testid="xfer-code-caution">
                    <Icon name="warn" />
                    <div>
                      <p>
                        <strong>{t('xfer.plan.code')}</strong>
                      </p>
                      <p>{dt(plan.code)}</p>
                    </div>
                  </div>
                )}
                <PlanFacts plan={plan} />
                <p data-testid="xfer-note">
                  <span className="muted">{t('xfer.plan.note')} </span>
                  {dt(plan.note)}
                </p>
              </section>
            )}

            {/* The actions the state allows; nothing else is offered. */}
            <div className="xfer-actions" data-testid="xfer-actions">
              {said === 'ready' && canRun(job) && fresh && (
                <button type="button" className="btn btn-primary" disabled={working} onClick={askRun} data-testid="xfer-run">
                  <Icon name="run" size="s" />
                  {t('xfer.run')}
                </button>
              )}
              {canStop(job) && fresh && !sending && (
                <button type="button" className="btn btn-line" disabled={working} onClick={() => (stopAsks(job) ? setAsk('stop') : void stop('stop'))} data-testid="xfer-stop">
                  <Icon name="stop" size="s" />
                  {t('xfer.stop')}
                </button>
              )}
              {canCancel(job) && !sending && (
                <button type="button" className="btn btn-line" disabled={working} onClick={() => void stop('cancel')} data-testid="xfer-cancel">
                  <Icon name="x" size="s" />
                  {t(job.state === 'ready' ? 'xfer.cancel.ready' : 'xfer.cancel.awaiting')}
                </button>
              )}
              {canDownload(job) && said !== 'done' && (
                <button type="button" className="btn btn-line" disabled={working} onClick={() => void download()} data-testid="xfer-download">
                  <Icon name="download" size="s" />
                  {t('xfer.download')}
                </button>
              )}
              {canRemove(job) && !sending && (
                <button type="button" className="btn btn-line" disabled={working} onClick={() => void remove()} data-testid="xfer-remove">
                  <Icon name="trash" size="s" />
                  {t('xfer.remove')}
                </button>
              )}
              {busy === 'download' && <Busy testId="xfer-downloading">{t('xfer.downloading')}</Busy>}
              {busy === 'download' && (
                <button type="button" className="btn btn-line" onClick={() => saver.stop(job.id)} data-testid="xfer-fetch-stop">
                  <Icon name="stop" size="s" />
                  {t('xfer.fetch.stop')}
                </button>
              )}
              {(busy === 'stop' || busy === 'cancel') && <Busy>{t('xfer.stopping')}</Busy>}
              {busy === 'remove' && <Busy>{t('xfer.removing')}</Busy>}
              {busy === 'run' && <Busy>{t('xfer.run.sending')}</Busy>}
            </div>
            {!fresh && <Busy testId="xfer-rereading">{t('xfer.miss.reading')}</Busy>}
            {sinceStop === 'confirming' && <Busy testId="xfer-upload-confirming">{t('xfer.sending.confirming')}</Busy>}
            {sinceStop === 'unknown' && (
              <Guidance
                tone="unknown"
                title={t('xfer.sending.unknown')}
                next={t('xfer.sending.unknown_next')}
                testId="xfer-upload-unknown"
                action={
                  <button type="button" className="btn btn-line" onClick={() => void read(job.id)} data-testid="xfer-upload-reread">
                    {t('xfer.reread')}
                  </button>
                }
              />
            )}
            {sinceStop === 'stopped' && <Guidance tone="neutral" title={t('xfer.sending.stopped')} next={t('xfer.sending.stopped_next')} testId="xfer-upload-stopped" />}
            {sinceStop === 'went_on' && <p className="note" data-testid="xfer-upload-went-on">{t('xfer.sending.went_on')}</p>}
            {note === 'saved' && <Guidance tone="success" title={t('xfer.saved')} next={t('xfer.saved_next')} testId="xfer-saved" />}
            {note === 'fetch_stopped' && <Guidance tone="neutral" title={t('xfer.fetch.stopped')} next={t('xfer.fetch.stopped_next')} testId="xfer-fetch-stopped" />}
            {note === 'stop_arriving' && <StopMetArriving />}
            {note === 'nothing_ran' && (
              <Guidance
                tone="blocked"
                title={t('xfer.nothing_ran')}
                next={t('xfer.nothing_ran_next')}
                testId="xfer-nothing-ran"
                action={
                  <button type="button" className="btn btn-line" onClick={() => void read(job.id)} data-testid="xfer-inspect-again">
                    {t('xfer.reread')}
                  </button>
                }
              />
            )}
            {problem !== null && (
              <TransferProblem
                error={problem}
                start={problemAt === 'start'}
                upload={problemAt === 'upload'}
                limits={limits}
                onJobs={onJobs}
                action={
                  problem instanceof ApiError && problem.code === 'wrong_confirmation' ? (
                    <button type="button" className="btn btn-line" onClick={() => void read(job.id)} data-testid="xfer-inspect-again">
                      {t('xfer.reread')}
                    </button>
                  ) : undefined
                }
              />
            )}
            {problem instanceof ApiError && problem.code === NO_ANSWER && problem.unanswered === 'done' && busy === null && said === 'awaiting_file' && (
              <p className="muted" data-testid="xfer-upload-broken">{t('xfer.sending.broken')}</p>
            )}
            {running && <p className="muted">{t('xfer.watching')}</p>}
            <JobLog job={job} />
            {facts}
          </>
        )}
      </div>
      {ask === 'run' && shown && shown.plan && opened && (
        <ConfirmDialog
          title={t('xfer.confirm.title')}
          confirmLabel={t('xfer.confirm.yes')}
          danger={shown.plan.unknown || (shown.inspection?.destructive ?? 0) > 0}
          busy={busy === 'run'}
          onConfirm={() => void run()}
          onCancel={closeAsk}
          returnFocus={headRef}
          describedBy="xfer-confirm-what"
          testId="xfer-run-confirm"
          wide
          confirmDisabled={runToSend(job, opened) === null}
        >
          {/* The window shows the reading it was opened with, and only that; a later reading that differs, or a job no longer there, is said, and nothing is sent. */}
          {windowSays !== null && (
            <p className="note danger" data-testid={`xfer-confirm-${windowSays}`}>
              {t(`xfer.confirm.${windowSays}`)}
            </p>
          )}
          <p id="xfer-confirm-what" data-testid="xfer-confirm-what">
            <Say
              k="xfer.confirm.what"
              data={{ database: dbName, file: fileNameOf(shown, sent) }}
              vars={{ size: shown.file ? sizeText(shown.file.size, locale) : '' }}
            />
          </p>
          {shown.plan.code !== '' && (
            <div className="xfer-caution" role="note" data-testid="xfer-confirm-code">
              <Icon name="warn" />
              <div>
                <p>
                  <strong>{t('xfer.plan.code')}</strong>
                </p>
                <p>{dt(shown.plan.code)}</p>
              </div>
            </div>
          )}
          {shown.plan.unknown && <p className="note danger" data-testid="xfer-confirm-unknown">{t('xfer.confirm.unknown')}</p>}
          {shown.inspection && (
            <p data-testid="xfer-confirm-counts">
              {t('xfer.confirm.counts', {
                statements: numberText(shown.inspection.statements, lang),
                destructive: numberText(shown.inspection.destructive, lang),
                code: numberText(shown.inspection.code, lang),
              })}
            </p>
          )}
          <PlanFacts plan={shown.plan} />
          <p data-testid="xfer-confirm-note">
            <span className="muted">{t('xfer.plan.note')} </span>
            {dt(shown.plan.note)}
          </p>
        </ConfirmDialog>
      )}
      {ask === 'stop' && job && (
        <StopDialog job={job} busy={busy === 'stop'} onConfirm={() => void stop('stop')} onCancel={() => setAsk(null)} />
      )}
    </section>
  );
}

/** What the import runs: the program, its arguments and environment as given to it, the database and the user. */
function PlanFacts({ plan }: { plan: NonNullable<Job['plan']> }) {
  const { t } = useI18n();
  return (
    <div className="kv" data-testid="xfer-plan-facts">
      <p>
        <span className="k">{t('xfer.plan.program')}</span>
        <span className="v mono">
          <Shown text={plan.program} oneLine />
        </span>
      </p>
      {plan.args.length > 0 && (
        <div>
          <span className="k">{t('xfer.plan.args')}</span>
          <span className="v xfer-args" data-testid="xfer-args">
            {plan.args.map((a, i) => (
              <Fragment key={i}>
                {i > 0 && ' '}
                <span data-testid="xfer-arg">
                  <Shown text={a} oneLine />
                </span>
              </Fragment>
            ))}
          </span>
        </div>
      )}
      {plan.env.length > 0 && (
        <div>
          <span className="k">{t('xfer.plan.env')}</span>
          <span className="v xfer-args" data-testid="xfer-env">
            {plan.env.map((a, i) => (
              <Fragment key={i}>
                {i > 0 && ' '}
                <span data-testid="xfer-env-entry">
                  <Shown text={a} oneLine />
                </span>
              </Fragment>
            ))}
          </span>
        </div>
      )}
      <p>
        <span className="k">{t('xfer.fact.database')}</span>
        <span className="v">
          <Shown text={plan.database.join(' › ')} oneLine className="name" />
        </span>
      </p>
      <p>
        <span className="k">{t('xfer.plan.user')}</span>
        <span className="v">
          <Shown text={plan.user} oneLine className="name" />
        </span>
      </p>
      <p>
        <span className="k">{t('xfer.plan.atomic')}</span>
        <span className="v" data-testid="xfer-atomic" data-atomic={plan.atomic ? 'true' : 'false'}>{t(plan.atomic ? 'xfer.plan.atomic_yes' : 'xfer.plan.atomic_no')}</span>
      </p>
    </div>
  );
}

/** Stop of an import whose engine keeps what ran: asked in the tool's own window, with the driver's note. */
export function StopDialog({ job, busy, onConfirm, onCancel }: { job: Job; busy: boolean; onConfirm: () => void; onCancel: () => void }) {
  const { t, dt } = useI18n();
  return (
    <ConfirmDialog
      title={t('xfer.stop.title')}
      confirmLabel={t('xfer.stop.yes')}
      danger
      busy={busy}
      onConfirm={onConfirm}
      onCancel={onCancel}
      describedBy="xfer-stop-lead"
      testId="xfer-stop-confirm"
    >
      <p id="xfer-stop-lead">
        <Say k="xfer.stop.lead" data={{ database: job.path.join(' › ') }} />
      </p>
      {job.plan && (
        <p data-testid="xfer-stop-note">
          <span className="muted">{t('xfer.kept')} </span>
          {dt(job.plan.note)}
        </p>
      )}
    </ConfirmDialog>
  );
}

export interface SaveFile {
  link: RefObject<HTMLAnchorElement | null>;
  /** Fetches and saves the job's file: null when it was handed to the browser, else the error (an AbortError when it was stopped). */
  save: (job: Job) => Promise<unknown>;
  /** Stops the fetch of one job's file, or every fetch of this hook when no id is given. Stable. */
  stop: (id?: string) => void;
}

/** Fetches a finished export's file and hands it to the browser's saving (lib/save.ts); each fetch can be stopped by its own signal. */
export function useSaveFile(client: Client): SaveFile {
  const link = useRef<HTMLAnchorElement>(null);
  const fetches = useRef(new Map<string, AbortController>());
  const save = useCallback(
    async (job: Job): Promise<unknown> => {
      const own = new AbortController();
      fetches.current.get(job.id)?.abort();
      fetches.current.set(job.id, own);
      try {
        if (!link.current) return null;
        await saveExport((path, signal) => client.download(path, signal), link.current, job, own.signal);
        return null;
      } catch (err) {
        return err;
      } finally {
        if (fetches.current.get(job.id) === own) fetches.current.delete(job.id);
      }
    },
    [client],
  );
  const stop = useCallback((id?: string) => {
    if (id !== undefined) {
      fetches.current.get(id)?.abort();
      return;
    }
    for (const c of fetches.current.values()) c.abort();
  }, []);
  return { link, save, stop };
}
