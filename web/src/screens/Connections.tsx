import { useCallback, useEffect, useState } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { connectionPath, type Client } from '../lib/api.ts';
import { summary } from '../lib/form.ts';
import type { Connection, Driver } from '../lib/wire.ts';
import { ConfirmDialog } from '../ui/Dialog.tsx';
import { Busy, ErrorGuide, Guidance } from '../ui/Guidance.tsx';
import { ConnectionForm } from './ConnectionForm.tsx';

/** The list refreshes by itself this often; reading it extends nothing. */
const REFRESH_MS = 30_000;

type Editing = { kind: 'new' } | { kind: 'edit'; connection: Connection } | null;

export function Connections({ client, drivers, onOpen }: { client: Client; drivers: Driver[]; onOpen: (c: Connection) => void }) {
  const { t } = useI18n();
  const [list, setList] = useState<Connection[] | null>(null);
  const [loadError, setLoadError] = useState<unknown>(null);
  const [editing, setEditing] = useState<Editing>(null);
  const [note, setNote] = useState<string | null>(null);
  const [deleting, setDeleting] = useState<Connection | null>(null);
  const [deleteBusy, setDeleteBusy] = useState(false);
  const [deleteError, setDeleteError] = useState<unknown>(null);

  const load = useCallback(async () => {
    try {
      const l = await client.get<Connection[]>('/api/v1/connections');
      setList(l);
      setLoadError(null);
    } catch (err) {
      setLoadError(err);
    }
  }, [client]);

  useEffect(() => {
    void load();
    const timer = setInterval(() => void load(), REFRESH_MS);
    return () => clearInterval(timer);
  }, [load]);

  const driverOf = (c: Connection) => drivers.find((d) => d.id === c.driver);

  const remove = async () => {
    if (!deleting) return;
    setDeleteBusy(true);
    setDeleteError(null);
    try {
      await client.del(connectionPath(deleting.id));
      setNote(t('conn.deleted', { name: deleting.name }));
      setDeleting(null);
      await load();
    } catch (err) {
      setDeleteError(err);
      setDeleting(null);
    } finally {
      setDeleteBusy(false);
    }
  };

  if (editing) {
    return (
      <ConnectionForm
        client={client}
        drivers={drivers}
        stored={editing.kind === 'edit' ? editing.connection : undefined}
        onDone={(saved) => {
          setEditing(null);
          if (saved) {
            setNote(t('conn.saved', { name: saved.name }));
            void load();
          }
        }}
      />
    );
  }

  return (
    <div className="page" data-testid="connections">
      <div className="page-head">
        <h1>{t('conn.title')}</h1>
        <button type="button" className="btn btn-primary" onClick={() => { setNote(null); setEditing({ kind: 'new' }); }} data-testid="add-connection">
          {t('conn.add')}
        </button>
      </div>
      {note && (
        <Guidance tone="success" title={note} testId="conn-note" />
      )}
      {deleteError !== null && <ErrorGuide error={deleteError} />}
      {loadError !== null && (
        <ErrorGuide
          error={loadError}
          action={
            <button type="button" className="btn" onClick={() => void load()}>
              {t('action.try_again')}
            </button>
          }
        />
      )}
      {list === null && loadError === null && <Busy>{t('conn.loading')}</Busy>}
      {list !== null && list.length === 0 && (
        <Guidance
          tone="neutral"
          testId="conn-empty"
          title={t('conn.empty.title')}
          next={t('conn.empty.next')}
        />
      )}
      {list !== null && list.length > 0 && (
        <ul className="conn-list" aria-label={t('conn.title')}>
          {list.map((c) => {
            const d = driverOf(c);
            return (
              <li key={c.id} className="conn-row" data-testid="conn-row">
                <div className="conn-main">
                  <span className="conn-name name">{c.name}</span>
                  <span className="conn-meta">
                    <span className="conn-engine">{d ? d.name : c.driver}</span>
                    {d && summary(d.form, c.values) !== '' && <span className="muted"> · {summary(d.form, c.values)}</span>}
                  </span>
                </div>
                <div className="conn-actions">
                  <button type="button" className="btn btn-primary" onClick={() => onOpen(c)} disabled={!d} data-testid="conn-open">
                    {t('action.open')}
                  </button>
                  <button type="button" className="btn" onClick={() => { setNote(null); setEditing({ kind: 'edit', connection: c }); }} disabled={!d} data-testid="conn-edit">
                    {t('action.edit')}
                  </button>
                  <button type="button" className="btn" onClick={() => { setNote(null); setDeleteError(null); setDeleting(c); }} data-testid="conn-delete">
                    {t('action.delete')}
                  </button>
                  {!d && <span className="reason">{t('conn.no_driver')}</span>}
                </div>
              </li>
            );
          })}
        </ul>
      )}
      {deleting && (
        <ConfirmDialog
          title={t('conn.delete.title', { name: deleting.name })}
          confirmLabel={t('conn.delete.yes')}
          danger
          busy={deleteBusy}
          onConfirm={() => void remove()}
          onCancel={() => setDeleting(null)}
        >
          <p>{t('conn.delete.body')}</p>
        </ConfirmDialog>
      )}
    </div>
  );
}
