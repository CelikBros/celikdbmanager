import { useEffect, useRef, useState, type KeyboardEvent, type ReactNode } from 'react';

import type { ConnList } from '../app/Shell.tsx';
import { useI18n } from '../i18n/context.tsx';
import { numberText } from '../i18n/i18n.ts';
import { connectionPath, type Client } from '../lib/api.ts';
import { saysBusy } from '../lib/busy.ts';
import { engineMark } from '../lib/engines.ts';
import { summaryParts } from '../lib/form.ts';
import { offersOpen, stateWords, type OpenConnection } from '../lib/openConn.ts';
import type { Connection, Driver } from '../lib/wire.ts';
import { ConnectionIdentity } from '../ui/ConnectionIdentity.tsx';
import { ConfirmDialog } from '../ui/Dialog.tsx';
import { Busy, ErrorGuide } from '../ui/Guidance.tsx';
import { EngineTag, Icon } from '../ui/Icon.tsx';
import { Say, Shown } from '../ui/Shown.tsx';

// The saved connections as a document: one row each, the toolbar acting on
// the row picked (Add, Open, Edit, Delete). The list is the window's own
// (app/Shell.tsx), which refreshes by itself every 30 seconds; reading it
// extends nothing. Delete asks in the program's own window and removes only
// the saved connection, never anything in the database.

export function Connections({ client, drivers, conns, onReload, onAdd, onEdit, onOpen, onDeleted, ctlOf, note }: {
  client: Client;
  drivers: Driver[];
  conns: ConnList;
  onReload: () => Promise<void>;
  onAdd: () => void;
  onEdit: (c: Connection) => void;
  onOpen: (c: Connection) => void;
  /** Said by the window (app/Shell.tsx), which shows it here as the note. */
  onDeleted: (name: string) => void;
  ctlOf: (id: string) => OpenConnection | undefined;
  active: boolean;
  /** What the last add, edit or delete done from this document came to. */
  note?: ReactNode;
}) {
  const { t, lang, locale } = useI18n();
  const list = conns.list;
  const [pickedId, setPickedId] = useState<string | null>(null);
  const [deleting, setDeleting] = useState<Connection | null>(null);
  const [deleteBusy, setDeleteBusy] = useState(false);
  const [deleteError, setDeleteError] = useState<unknown>(null);
  const bodyRef = useRef<HTMLTableSectionElement>(null);
  /** After a delete, the row that takes the focus: the next one, or the last. */
  const focusRow = useRef<number | null>(null);

  const picked = list?.find((c) => c.id === pickedId) ?? list?.[0] ?? null;
  const driverOf = (c: Connection) => drivers.find((d) => d.id === c.driver);
  const pickedDriver = picked ? driverOf(picked) : undefined;
  const pickedPhase = picked ? (ctlOf(picked.id)?.state.phase.kind ?? 'idle') : 'idle';

  const remove = async () => {
    if (!deleting) return;
    setDeleteBusy(true);
    setDeleteError(null);
    try {
      await client.del(connectionPath(deleting.id));
      onDeleted(deleting.name);
      focusRow.current = Math.max(0, list?.findIndex((c) => c.id === deleting.id) ?? 0);
      await onReload();
      setDeleting(null);
    } catch (err) {
      setDeleteError(err);
      setDeleting(null);
    } finally {
      setDeleteBusy(false);
    }
  };

  // The deleted row took the focus with it: the next row takes it, or the
  // toolbar's Add when no row is left.
  useEffect(() => {
    const row = focusRow.current;
    if (row === null || deleting || !list) return;
    focusRow.current = null;
    const next = list[Math.min(row, list.length - 1)];
    if (next) {
      setPickedId(next.id);
      bodyRef.current?.querySelector<HTMLElement>(`[data-row="${Math.min(row, list.length - 1)}"]`)?.focus();
    } else document.querySelector<HTMLElement>('[data-testid="add-connection"]')?.focus();
  }, [list, deleting]);

  const onKey = (e: KeyboardEvent<HTMLTableSectionElement>) => {
    if (!list || list.length === 0) return;
    const at = Math.max(0, list.findIndex((c) => c.id === picked?.id));
    // On a connection open or opening here, Enter does what picking it does (lib/openConn.ts, offersOpen).
    if (e.key === 'Enter' && picked && offersOpen(pickedPhase, pickedDriver !== undefined)) {
      e.preventDefault();
      onOpen(picked);
      return;
    }
    const to = e.key === 'ArrowDown' ? at + 1 : e.key === 'ArrowUp' ? at - 1 : e.key === 'Home' ? 0 : e.key === 'End' ? list.length - 1 : null;
    if (to === null) return;
    e.preventDefault();
    const n = Math.max(0, Math.min(list.length - 1, to));
    setPickedId(list[n]!.id);
    bodyRef.current?.querySelector<HTMLElement>(`[data-row="${n}"]`)?.focus();
  };

  return (
    <div className="conns-doc" data-testid="connections">
      <div className="tb" role="toolbar" aria-label={t('conn.title')}>
        <h1 className="sr-only">{t('conn.title')}</h1>
        <button type="button" className="btn btn-primary" onClick={onAdd} data-testid="add-connection">
          <Icon name="plus" />
          {t('conn.add')}
        </button>
        <button type="button" className="btn" onClick={() => picked && onOpen(picked)} disabled={!picked || !offersOpen(pickedPhase, pickedDriver !== undefined)} data-testid="conn-open">
          <Icon name="open" />
          {t('action.open')}
        </button>
        <button type="button" className="btn" onClick={() => picked && onEdit(picked)} disabled={!picked || !pickedDriver} data-testid="conn-edit">
          <Icon name="edit" />
          {t('action.edit')}
        </button>
        <button
          type="button"
          className="btn"
          onClick={() => {
            if (!picked) return;
            setDeleteError(null);
            setDeleting(picked);
          }}
          disabled={!picked}
          data-testid="conn-delete"
        >
          <Icon name="trash" />
          {t('action.delete')}
        </button>
        {picked && !pickedDriver && <span className="reason">{t('conn.no_driver')}</span>}
        <div className="right muted">{list && t('start.saved_n', { n: numberText(list.length, lang) })}</div>
      </div>
      <div className="notes">
        {note}
        {deleteError !== null && <ErrorGuide error={deleteError} />}
        {conns.error !== null && (
          <ErrorGuide
            error={conns.error}
            action={
              <button type="button" className="btn btn-line" onClick={() => void onReload()}>
                {t('action.try_again')}
              </button>
            }
          />
        )}
        {conns.error === null && list !== null && conns.readAt !== null && saysBusy(conns.refusals) && (
          <p className="muted pad" role="status" data-testid="conn-busy">
            {t('conn.busy', { time: new Date(conns.readAt).toLocaleTimeString(locale) })}
          </p>
        )}
      </div>
      {list === null && conns.error === null && <Busy>{t('conn.loading')}</Busy>}
      {list !== null && list.length === 0 && (
        <p className="muted pad" data-testid="conn-empty">
          {t('conn.empty.title')} {t('conn.empty.next')}
        </p>
      )}
      <div className="gridwrap">
        {list !== null && list.length > 0 && (
          <table className="grid conns" aria-label={t('conn.title')}>
            <thead>
              <tr>
                <th className="i" scope="col" aria-hidden="true" />
                <th scope="col">{t('conn.col.name')}</th>
                <th scope="col">{t('conn.col.engine')}</th>
                <th scope="col">{t('conn.col.where')}</th>
                <th scope="col">{t('conn.col.password')}</th>
                <th scope="col">{t('conn.col.state')}</th>
              </tr>
            </thead>
            <tbody ref={bodyRef} onKeyDown={onKey}>
              {list.map((c, i) => {
                const d = driverOf(c);
                const mark = engineMark(drivers, c.driver);
                const on = c.id === picked?.id;
                const state = ctlOf(c.id)?.state.phase ?? ({ kind: 'idle' } as const);
                const phase = state.kind;
                return (
                  <tr
                    key={c.id}
                    className={on ? 'sel' : undefined}
                    tabIndex={on ? 0 : -1}
                    aria-selected={on}
                    data-row={i}
                    onClick={() => setPickedId(c.id)}
                    onFocus={() => setPickedId(c.id)}
                    onDoubleClick={() => offersOpen(phase, d !== undefined) && onOpen(c)}
                    data-testid="conn-row"
                    data-name={c.name}
                  >
                    <td className="i">
                      <EngineTag letters={mark.letters} tone={mark.tone} />
                    </td>
                    <td>
                      <Shown text={c.name} oneLine className="conn-name name" />
                    </td>
                    <td>{d ? d.name : <Shown text={c.driver} oneLine />}</td>
                    <td className="mono">
                      <span className="sr-only">
                        <ConnectionIdentity connection={c} driver={d ?? null} />
                      </span>
                      <span aria-hidden="true">{d ? summaryParts(d.form, c.values).join(' · ') : ''}</span>
                    </td>
                    <td>{c.secrets_set.length > 0 ? t('conn.password.saved') : t('conn.password.none')}</td>
                    <td className={phase === 'open' ? 'ok-t' : 'muted'} data-testid="conn-state">{t(stateWords(state))}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </div>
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
