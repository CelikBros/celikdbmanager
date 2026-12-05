import { useCallback, useEffect, useRef, useState } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { connectionPath, type Client } from '../lib/api.ts';
import { nextRefusals, saysBusy, tooManyAnswers } from '../lib/busy.ts';
import { readConnection } from '../lib/guard.ts';
import type { Connection, Driver } from '../lib/wire.ts';
import { ConnectionIdentity } from '../ui/ConnectionIdentity.tsx';
import { ConfirmDialog } from '../ui/Dialog.tsx';
import { Busy, ErrorGuide, Guidance } from '../ui/Guidance.tsx';
import { Say, Shown } from '../ui/Shown.tsx';
import { ConnectionForm } from './ConnectionForm.tsx';

/**
 * The list refreshes by itself this often; reading it extends nothing. A
 * refresh the program refuses because it makes as many large answers as it
 * makes at once keeps the list shown, and the next refresh asks again; after
 * a few in a row the list says so (lib/busy.ts).
 */
const REFRESH_MS = 30_000;

type Editing = { kind: 'new' } | { kind: 'edit'; connection: Connection; round?: number } | null;

export function Connections({ client, drivers, onOpen, editFirst, onEditStarted }: {
  client: Client;
  drivers: Driver[];
  onOpen: (c: Connection) => void;
  /** A connection whose edit form opens at once. */
  editFirst?: Connection | null;
  onEditStarted?: () => void;
}) {
  const { t, locale } = useI18n();
  const [list, setList] = useState<Connection[] | null>(null);
  const [loadError, setLoadError] = useState<unknown>(null);
  const [readAt, setReadAt] = useState<number | null>(null);
  /** The list's own refreshes refused in a row (lib/busy.ts). */
  const [refusals, setRefusals] = useState(0);
  const shown = useRef(false);
  const [editing, setEditing] = useState<Editing>(editFirst ? { kind: 'edit', connection: editFirst } : null);
  const [note, setNote] = useState<{ key: 'conn.saved' | 'conn.deleted'; name: string } | null>(null);

  useEffect(() => {
    if (editFirst) onEditStarted?.();
  }, [editFirst, onEditStarted]);
  const [deleting, setDeleting] = useState<Connection | null>(null);
  const [deleteBusy, setDeleteBusy] = useState(false);
  const [deleteError, setDeleteError] = useState<unknown>(null);
  const headRef = useRef<HTMLHeadingElement>(null);
  /** After a delete, the row whose Open button takes the focus: the next one, or the last. */
  const focusRow = useRef<number | null>(null);

  /** Reads the list; own: the list's own refresh, which keeps what is shown when refused for being busy. */
  const load = useCallback(async (own = false) => {
    try {
      const l = await client.get<Connection[]>('/api/v1/connections');
      shown.current = true;
      setList(l);
      setReadAt(Date.now());
      setLoadError(null);
      setRefusals(0);
    } catch (err) {
      setRefusals((n) => nextRefusals(n, err));
      if (own && shown.current && tooManyAnswers(err)) return;
      setLoadError(err);
    }
  }, [client]);

  useEffect(() => {
    void load();
    const timer = setInterval(() => void load(true), REFRESH_MS);
    return () => clearInterval(timer);
  }, [load]);

  const driverOf = (c: Connection) => drivers.find((d) => d.id === c.driver);

  const remove = async () => {
    if (!deleting) return;
    setDeleteBusy(true);
    setDeleteError(null);
    try {
      await client.del(connectionPath(deleting.id));
      setNote({ key: 'conn.deleted', name: deleting.name });
      focusRow.current = Math.max(0, list?.findIndex((c) => c.id === deleting.id) ?? 0);
      await load();
      setDeleting(null);
    } catch (err) {
      setDeleteError(err);
      setDeleting(null);
    } finally {
      setDeleteBusy(false);
    }
  };

  // The deleted row took the focused button with it: the focus goes to the
  // next row's Open button, or to the list's heading when no row is left.
  useEffect(() => {
    const row = focusRow.current;
    if (row === null || deleting) return;
    focusRow.current = null;
    const opens = document.querySelectorAll<HTMLElement>('[data-testid="conn-open"]');
    (opens[Math.min(row, opens.length - 1)] ?? headRef.current)?.focus();
  }, [list, deleting]);

  // The connection was changed in another window while it was edited here:
  // the form starts again from the stored connection as it is now.
  const reloadEditing = async () => {
    if (editing?.kind !== 'edit') return;
    const id = editing.connection.id;
    const round = (editing.round ?? 0) + 1;
    // The one connection is read (not the list): that read is not among the
    // large answers the program may be busy with (lib/guard.ts).
    const fresh = await readConnection(client, id);
    void load(true);
    if (fresh) setEditing({ kind: 'edit', connection: fresh, round });
    else {
      setEditing(null);
      setNote({ key: 'conn.deleted', name: editing.connection.name });
    }
  };

  if (editing) {
    return (
      <ConnectionForm
        key={editing.kind === 'edit' ? `${editing.connection.id} ${editing.round ?? 0}` : 'new'}
        client={client}
        drivers={drivers}
        stored={editing.kind === 'edit' ? editing.connection : undefined}
        onReload={reloadEditing}
        onDone={(saved) => {
          setEditing(null);
          if (saved) {
            setNote({ key: 'conn.saved', name: saved.name });
            void load();
          }
        }}
      />
    );
  }

  return (
    <div className="page" data-testid="connections">
      <div className="page-head">
        <h1 tabIndex={-1} ref={headRef}>
          {t('conn.title')}
        </h1>
        <button type="button" className="btn btn-primary" onClick={() => { setNote(null); setEditing({ kind: 'new' }); }} data-testid="add-connection">
          {t('conn.add')}
        </button>
      </div>
      {note && (
        <Guidance tone="success" title={<Say k={note.key} data={{ name: note.name }} />} testId="conn-note" />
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
      {loadError === null && list !== null && readAt !== null && saysBusy(refusals) && (
        <p className="muted small" role="status" data-testid="conn-busy">
          {t('conn.busy', { time: new Date(readAt).toLocaleTimeString(locale) })}
        </p>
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
                  <Shown text={c.name} oneLine className="conn-name name" />
                  <ConnectionIdentity connection={c} driver={d ?? null} />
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
          title={<Say k="conn.delete.title" data={{ name: deleting.name }} />}
          confirmLabel={t('conn.delete.yes')}
          danger
          busy={deleteBusy}
          onConfirm={() => void remove()}
          onCancel={() => setDeleting(null)}
          describedBy="conn-delete-which conn-delete-lead"
        >
          <p data-testid="conn-delete-which" id="conn-delete-which">
            <ConnectionIdentity connection={deleting} driver={driverOf(deleting) ?? null} />
          </p>
          <p id="conn-delete-lead">{t('conn.delete.body')}</p>
        </ConfirmDialog>
      )}
    </div>
  );
}
