import { useCallback, useEffect, useRef, useState } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { clockText } from '../i18n/i18n.ts';
import { stillRuns, stopStatement, type StopOutcome } from '../lib/activity.ts';
import { connectionPath, type Client } from '../lib/api.ts';
import { nextRefusals, saysBusy, tooManyAnswers } from '../lib/busy.ts';
import type { ActivityEntry } from '../lib/wire.ts';
import { ConfirmDialog } from '../ui/Dialog.tsx';
import { Busy, ErrorGuide, Guidance } from '../ui/Guidance.tsx';
import { Say, Shown } from '../ui/Shown.tsx';

// The statements running on the server that this database user may see
// (GET .../activity), refreshed by itself while shown; reading it extends
// nothing. Stop asks in the program's own window (POST .../activity/stop),
// which names the statement, who runs it, where, and since when. The window
// follows the list by the statement's id (lib/activity.ts): when a refresh no
// longer shows it, it closes and says that the statement has already ended
// and nothing was stopped; Confirm reads the list once more and sends the
// request only if the statement is still in it. A refresh the program refuses
// because it makes as many large answers as it makes at once keeps the list
// shown, and the next refresh asks again; after a few in a row, the line that
// says how old the list is says so too (lib/busy.ts).

const REFRESH_MS = 3_000;


interface ActivityList {
  activity: ActivityEntry[];
  more?: boolean;
}

export function Activity({ client, connId }: { client: Client; connId: string }) {
  const { t, locale } = useI18n();
  const [list, setList] = useState<ActivityEntry[] | null>(null);
  const [more, setMore] = useState(false);
  const [readAt, setReadAt] = useState<number | null>(null);
  const [error, setError] = useState<unknown>(null);
  /** The list's own refreshes refused in a row (lib/busy.ts). */
  const [refusals, setRefusals] = useState(0);
  const shown = useRef(false);
  const [stopping, setStopping] = useState<ActivityEntry | null>(null);
  const [stopBusy, setStopBusy] = useState(false);
  const [stopResult, setStopResult] = useState<StopOutcome | null>(null);
  const [now, setNow] = useState(Date.now());
  const headRef = useRef<HTMLHeadingElement>(null);
  /** Where the focus goes when the window closes: the list's heading once its row is gone, else the Stop button. */
  const returnTo = useRef<HTMLElement | null>(null);
  const busyRef = useRef(false);

  /**
   * Reads the list; returns it, or why it could not be read. own: the list's
   * own refresh, which keeps what is shown when refused for being busy.
   */
  const load = useCallback(async (own = false): Promise<{ list: ActivityEntry[] } | { error: unknown }> => {
    try {
      const out = await client.get<ActivityList>(connectionPath(connId, '/activity'));
      shown.current = true;
      setList(out.activity);
      setMore(out.more === true);
      setReadAt(Date.now());
      setError(null);
      setRefusals(0);
      return { list: out.activity };
    } catch (err) {
      setRefusals((n) => nextRefusals(n, err));
      if (own && shown.current && tooManyAnswers(err)) return { error: err };
      // Not open: the workspace says so (lib/guard.ts); nothing is opened from here.
      setError(err);
      return { error: err };
    }
  }, [client, connId]);

  useEffect(() => {
    void load();
    const timer = setInterval(() => {
      if (document.visibilityState === 'visible' && !busyRef.current) void load(true);
      setNow(Date.now());
    }, REFRESH_MS);
    return () => clearInterval(timer);
  }, [load]);

  // The window follows the list: a refresh that no longer shows its
  // statement closes it.
  useEffect(() => {
    if (!stopping || stopBusy || list === null) return;
    if (!stillRuns(list, stopping)) {
      returnTo.current = headRef.current;
      setStopping(null);
      setStopResult({ kind: 'ended' });
    }
  }, [list, stopping, stopBusy]);

  const stop = async () => {
    const target = stopping;
    if (!target) return;
    setStopBusy(true);
    busyRef.current = true;
    try {
      // The request goes only for a statement seen in a refresh made now.
      setStopResult(await stopStatement(target, { read: () => load(), send: (body) => client.post(connectionPath(connId, '/activity/stop'), body) }));
    } finally {
      busyRef.current = false;
      returnTo.current = headRef.current;
      setStopBusy(false);
      setStopping(null);
      void load();
    }
  };

  const startedAt = (a: ActivityEntry) => {
    const started = Date.parse(a.since);
    return Number.isNaN(started) ? '' : new Date(started).toLocaleTimeString(locale);
  };

  const since = (a: ActivityEntry) => {
    const started = Date.parse(a.since);
    return Number.isNaN(started) ? '' : clockText((now - started) / 1000);
  };

  return (
    <section className="activity-view" aria-label={t('activity.title')} data-testid="activity-view">
      <div className="view-head">
        <h2 className="view-title" tabIndex={-1} ref={headRef} data-testid="activity-heading">
          {t('activity.title')}
        </h2>
        <p className="muted small">{t('activity.lead')}</p>
      </div>
      {stopResult?.kind === 'stopped' && <Guidance tone="success" title={t('activity.stopped')} testId="activity-stopped" />}
      {stopResult?.kind === 'ended' && <Guidance tone="neutral" title={t('activity.ended')} next={t('activity.ended_next')} testId="activity-ended" />}
      {stopResult?.kind === 'failed' && <ErrorGuide error={stopResult.error} testId="activity-stop-failed" />}
      {error !== null && (
        <ErrorGuide error={error} testId="activity-failed">
          {list !== null && readAt !== null && <p className="small">{t('activity.stale', { time: new Date(readAt).toLocaleTimeString(locale) })}</p>}
        </ErrorGuide>
      )}
      {error === null && list !== null && readAt !== null && saysBusy(refusals) && (
        <p className="small" role="status" data-testid="activity-busy">
          {t('activity.busy', { time: new Date(readAt).toLocaleTimeString(locale) })}
        </p>
      )}
      {list === null && error === null && <Busy>{t('activity.loading')}</Busy>}
      {list !== null && list.length === 0 && <p className="muted" data-testid="activity-empty">{t('activity.empty')}</p>}
      {list !== null && list.length > 0 && (
        <div className="table-wrap" role="region" aria-label={t('activity.title')}>
          <table className="grid activity" data-testid="activity">
            <thead>
              <tr>
                <th scope="col">{t('activity.col.statement')}</th>
                <th scope="col">{t('activity.col.time')}</th>
                <th scope="col">{t('activity.col.user')}</th>
                <th scope="col">{t('activity.col.where')}</th>
                <th scope="col">
                  <span className="sr-only">{t('activity.col.action')}</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {list.map((a) => (
                <tr key={a.id} data-testid="activity-row">
                  <td>
                    {a.statement !== '' ? (
                      <pre className="sql-text activity-sql">
                        <Shown text={a.statement} />
                      </pre>
                    ) : (
                      <span className="muted">{t('activity.hidden')}</span>
                    )}
                    {a.own && <span className="own">{t('activity.own')}</span>}
                  </td>
                  <td className="num">{since(a)}</td>
                  <td>
                    <Shown text={a.user} oneLine className="name" />
                  </td>
                  <td>
                    <Shown text={a.container} oneLine className="name" />
                  </td>
                  <td>
                    <button
                      type="button"
                      className="btn btn-small btn-danger"
                      onClick={() => {
                        returnTo.current = null;
                        setStopResult(null);
                        setStopping(a);
                      }}
                      data-testid="activity-stop"
                    >
                      {t('activity.stop')}
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {more && <p className="muted small" data-testid="activity-more">{t('activity.more')}</p>}
      {stopping && (
        <ConfirmDialog
          title={t('activity.confirm.title')}
          confirmLabel={t('activity.confirm.yes')}
          danger
          busy={stopBusy}
          onConfirm={() => void stop()}
          onCancel={() => setStopping(null)}
          returnFocus={returnTo}
          describedBy="activity-confirm-lead activity-confirm-who"
          testId="activity-confirm"
        >
          <p id="activity-confirm-lead">{t('activity.confirm.body')}</p>
          {stopping.statement !== '' && (
            <pre className="sql-text" data-testid="activity-confirm-statement">
              <Shown text={stopping.statement} />
            </pre>
          )}
          <p data-testid="activity-confirm-who" id="activity-confirm-who">
            <Say k="activity.confirm.who" data={{ user: stopping.user, container: stopping.container }} vars={{ time: startedAt(stopping) }} />
          </p>
          <p className="note">{t('activity.confirm.follows')}</p>
        </ConfirmDialog>
      )}
    </section>
  );
}
