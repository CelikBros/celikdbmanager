import { useCallback, useEffect, useRef, useState } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { clockText } from '../i18n/i18n.ts';
import { ApiError, connectionPath, type Client } from '../lib/api.ts';
import type { ActivityEntry } from '../lib/wire.ts';
import { ConfirmDialog } from '../ui/Dialog.tsx';
import { Busy, ErrorGuide, Guidance } from '../ui/Guidance.tsx';

// The statements running on the server that this database user may see
// (GET .../activity), refreshed by itself while shown; reading it extends
// nothing. Stop asks in the tool's own window (POST .../activity/stop).

const REFRESH_MS = 3_000;

export function Activity({ client, connId, onReopen }: { client: Client; connId: string; onReopen: () => Promise<void> }) {
  const { t } = useI18n();
  const [list, setList] = useState<ActivityEntry[] | null>(null);
  const [readAt, setReadAt] = useState<number | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [stopping, setStopping] = useState<ActivityEntry | null>(null);
  const [stopBusy, setStopBusy] = useState(false);
  const [stopResult, setStopResult] = useState<{ ok: true } | { ok: false; error: unknown } | null>(null);
  const [now, setNow] = useState(Date.now());
  const reopenRef = useRef(onReopen);
  reopenRef.current = onReopen;

  const load = useCallback(async () => {
    try {
      const out = await client.get<{ activity: ActivityEntry[] }>(connectionPath(connId, '/activity'));
      setList(out.activity);
      setReadAt(Date.now());
      setError(null);
    } catch (err) {
      if (err instanceof ApiError && err.status === 409 && err.code === 'not_open') {
        // The list is read only on an open connection: open it, then read.
        try {
          await reopenRef.current();
          return;
        } catch (openErr) {
          setError(openErr);
          return;
        }
      }
      setError(err);
    }
  }, [client, connId]);

  useEffect(() => {
    void load();
    const timer = setInterval(() => {
      if (document.visibilityState === 'visible') void load();
      setNow(Date.now());
    }, REFRESH_MS);
    return () => clearInterval(timer);
  }, [load]);

  const stop = async () => {
    if (!stopping) return;
    setStopBusy(true);
    try {
      await client.post(connectionPath(connId, '/activity/stop'), { id: stopping.id });
      setStopResult({ ok: true });
    } catch (err) {
      setStopResult({ ok: false, error: err });
    } finally {
      setStopBusy(false);
      setStopping(null);
      void load();
    }
  };

  const since = (a: ActivityEntry) => {
    const started = Date.parse(a.since);
    return Number.isNaN(started) ? '' : clockText((now - started) / 1000);
  };

  return (
    <section className="activity-view" aria-label={t('activity.title')} data-testid="activity-view">
      <div className="view-head">
        <h2 className="view-title">{t('activity.title')}</h2>
        <p className="muted small">{t('activity.lead')}</p>
      </div>
      {stopResult?.ok === true && <Guidance tone="success" title={t('activity.stopped')} testId="activity-stopped" />}
      {stopResult?.ok === false && <ErrorGuide error={stopResult.error} testId="activity-stop-failed" />}
      {error !== null && (
        <ErrorGuide error={error} testId="activity-failed">
          {list !== null && readAt !== null && <p className="small">{t('activity.stale', { time: new Date(readAt).toLocaleTimeString() })}</p>}
        </ErrorGuide>
      )}
      {list === null && error === null && <Busy>{t('activity.loading')}</Busy>}
      {list !== null && list.length === 0 && <p className="muted" data-testid="activity-empty">{t('activity.empty')}</p>}
      {list !== null && list.length > 0 && (
        <div className="table-wrap" tabIndex={0} role="region" aria-label={t('activity.title')}>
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
                    {a.statement !== '' ? <pre className="sql-text activity-sql">{a.statement}</pre> : <span className="muted">{t('activity.hidden')}</span>}
                    {a.own && <span className="own">{t('activity.own')}</span>}
                  </td>
                  <td className="num">{since(a)}</td>
                  <td>
                    <span className="name">{a.user}</span>
                  </td>
                  <td>
                    <span className="name">{a.container}</span>
                  </td>
                  <td>
                    <button type="button" className="btn btn-small btn-danger" onClick={() => { setStopResult(null); setStopping(a); }} data-testid="activity-stop">
                      {t('activity.stop')}
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {stopping && (
        <ConfirmDialog
          title={t('activity.confirm.title')}
          confirmLabel={t('activity.confirm.yes')}
          danger
          busy={stopBusy}
          onConfirm={() => void stop()}
          onCancel={() => setStopping(null)}
          testId="activity-confirm"
        >
          <p>{t('activity.confirm.body')}</p>
          {stopping.statement !== '' && <pre className="sql-text">{stopping.statement}</pre>}
        </ConfirmDialog>
      )}
    </section>
  );
}
