import { useCallback, useEffect, useRef, useState } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { ApiError, type Client } from '../lib/api.ts';
import type { JobStore } from '../lib/jobStore.ts';
import { canDownload, canRemove, canStop, jobPath, removedAt, stopAsks, TRANSFERS, working, type Job, type TransferForms } from '../lib/transfer.ts';
import type { Connection } from '../lib/wire.ts';
import { Busy, ErrorGuide, Guidance } from '../ui/Guidance.tsx';
import { Icon } from '../ui/Icon.tsx';
import { Shown } from '../ui/Shown.tsx';
import { JobState, StopDialog, TransferProblem, useHeld, useSaveFile, useSpan, useWhen } from './Transfer.tsx';
import '../styles/transfer.css';

// The sign-in's jobs of export and import (GET /transfers): what each is, its
// database, its state and when it is removed, with Open, Download, Stop and
// Remove as its state allows. The list refreshes by itself while a job works
// and is shown; reading it extends nothing. A job's tab is rebuilt from its
// JSON alone, so a job is found again here after its tab was closed or the
// page was loaded again. Jobs and their files are removed when the sign-in
// ends, and a while after they end.

/** How often the list is read while a job works, and while none does. */
const WORKING_MS = 3_000;
const IDLE_MS = 20_000;

export function Jobs({ client, store, forms, conns, active, onOpen }: {
  client: Client;
  store: JobStore;
  forms: TransferForms | null;
  /** The saved connections, to name a job's connection; a job of one no longer listed shows none. */
  conns: Connection[] | null;
  active: boolean;
  onOpen: (job: Job) => void;
}) {
  const { t, locale } = useI18n();
  const span = useSpan();
  const when = useWhen();
  useHeld(store, null);
  const [readAt, setReadAt] = useState<number | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [problem, setProblem] = useState<unknown>(null);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [stopping, setStopping] = useState<Job | null>(null);
  const saver = useSaveFile(client);
  const activeRef = useRef(active);
  activeRef.current = active;
  const reading = useRef(false);

  const load = useCallback(async () => {
    if (reading.current) return;
    reading.current = true;
    try {
      const out = await client.get<{ jobs: Job[] }>(TRANSFERS);
      store.seenAll(out.jobs);
      setReadAt(Date.now());
      setError(null);
    } catch (err) {
      setError(err);
    } finally {
      reading.current = false;
    }
  }, [client, store]);

  useEffect(() => {
    if (active) void load();
  }, [active, load]);

  const jobs = store.list();
  const anyWorking = jobs.some(working);
  useEffect(() => {
    const timer = setInterval(() => {
      // Read only while shown and the page is visible.
      if (document.visibilityState === 'visible' && activeRef.current) void load();
    }, anyWorking ? WORKING_MS : IDLE_MS);
    return () => clearInterval(timer);
  }, [anyWorking, load]);

  const act = async (job: Job, what: 'stop' | 'remove' | 'download') => {
    setBusyId(job.id);
    setProblem(null);
    try {
      if (what === 'stop') store.seen(await client.post<Job>(jobPath(job.id, '/cancel'), {}));
      else if (what === 'remove') {
        await client.del(jobPath(job.id));
        store.forget(job.id);
      } else {
        const err = await saver.save(job);
        if (err !== null) throw err;
      }
    } catch (err) {
      setProblem(err);
      if (err instanceof ApiError && err.status === 404) store.forget(job.id);
    } finally {
      setBusyId(null);
      setStopping(null);
      void load();
    }
  };

  const connName = (id: string) => conns?.find((c) => c.id === id)?.name ?? null;

  return (
    <section className="jobs-view" aria-label={t('jobs.title')} data-testid="jobs-view">
      <div className="tb">
        <h2 className="view-title" tabIndex={-1} data-testid="jobs-heading">
          <Icon name="jobs" />
          {t('jobs.title')}
        </h2>
        <span className="sep" />
        <span className="muted" data-testid="jobs-lead">
          {forms ? t('jobs.lead', { time: span(forms.limits.keep_seconds) }) : t('jobs.lead_plain')}
        </span>
        <div className="right">
          {readAt !== null && <span className="muted">{t('activity.read_at', { time: new Date(readAt).toLocaleTimeString(locale) })}</span>}
          <button type="button" className="btn btn-icon" onClick={() => void load()} title={t('grid.refresh')} aria-label={t('grid.refresh')} data-testid="jobs-refresh">
            <Icon name="refresh" />
          </button>
        </div>
      </div>
      {/* The link the browser saves a fetched file through (lib/save.ts); never shown. */}
      <a ref={saver.link} className="xfer-hidden-link" aria-hidden="true" tabIndex={-1} />
      <div className="notes">
        {error !== null && <ErrorGuide error={error} testId="jobs-failed" />}
        {problem !== null && <TransferProblem error={problem} limits={forms?.limits ?? null} />}
      </div>
      {readAt === null && error === null && <Busy>{t('jobs.loading')}</Busy>}
      {readAt !== null && jobs.length === 0 && <Guidance tone="neutral" title={t('jobs.empty')} next={t('jobs.empty_next')} testId="jobs-empty" />}
      <div className="gridwrap">
        {jobs.length > 0 && (
          <table className="grid" data-testid="jobs">
            <thead>
              <tr>
                <th scope="col">{t('jobs.col.what')}</th>
                <th scope="col">{t('jobs.col.database')}</th>
                <th scope="col">{t('jobs.col.connection')}</th>
                <th scope="col">{t('jobs.col.state')}</th>
                <th scope="col">{t('jobs.col.created')}</th>
                <th scope="col">{t('jobs.col.expires')}</th>
                <th scope="col">
                  <span className="sr-only">{t('activity.col.action')}</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {jobs.map((j) => {
                const name = connName(j.connection);
                return (
                  <tr key={j.id} data-testid="jobs-row" data-id={j.id} data-kind={j.kind} data-state={j.state}>
                    <td>
                      <Icon name={j.kind === 'export' ? 'export' : 'import'} size="s" />
                      {t(j.kind === 'export' ? 'jobs.export' : 'jobs.import')}
                    </td>
                    <td>
                      <Shown text={j.path.join(' › ')} oneLine className="name" />
                    </td>
                    <td>{name !== null ? <Shown text={name} oneLine className="name" /> : <span className="muted">{t('jobs.conn_gone')}</span>}</td>
                    <td>
                      <JobState job={j} />
                    </td>
                    <td>{when(j.created)}</td>
                    <td data-testid="jobs-expires">{removedAt(j) !== '' ? when(removedAt(j)) : <span className="muted">{t('jobs.expires_after')}</span>}</td>
                    <td className="act">
                      <button type="button" className="btn btn-line" onClick={() => onOpen(j)} data-testid="jobs-open">
                        <Icon name="open" size="s" />
                        {t('jobs.open')}
                      </button>
                      {canDownload(j) && (
                        <button type="button" className="btn btn-line" disabled={busyId !== null} onClick={() => void act(j, 'download')} data-testid="jobs-download">
                          <Icon name="download" size="s" />
                          {t('xfer.download')}
                        </button>
                      )}
                      {canStop(j) && (
                        <button type="button" className="btn btn-line" disabled={busyId !== null} onClick={() => (stopAsks(j) ? setStopping(j) : void act(j, 'stop'))} data-testid="jobs-stop">
                          <Icon name="stop" size="s" />
                          {t('xfer.stop')}
                        </button>
                      )}
                      {canRemove(j) && (
                        <button type="button" className="btn btn-line" disabled={busyId !== null} onClick={() => void act(j, 'remove')} data-testid="jobs-remove">
                          <Icon name="trash" size="s" />
                          {t('xfer.remove')}
                        </button>
                      )}
                      {busyId === j.id && <Busy>{t('jobs.working')}</Busy>}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </div>
      {stopping && <StopDialog job={stopping} busy={busyId === stopping.id} onConfirm={() => void act(stopping, 'stop')} onCancel={() => setStopping(null)} />}
    </section>
  );
}
