import { useCallback, useEffect, useState } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { ApiError, connectionPath, type Client } from '../lib/api.ts';
import { changesStructure } from '../lib/run.ts';
import { FEATURE, has } from '../lib/features.ts';
import type { Connection, Driver, Opened, Ref, RunAnswer } from '../lib/wire.ts';
import { ConnectionIdentity } from '../ui/ConnectionIdentity.tsx';
import { ConfirmDialog } from '../ui/Dialog.tsx';
import { Busy, ErrorGuide } from '../ui/Guidance.tsx';
import { Say, Shown } from '../ui/Shown.tsx';
import { Activity } from './Activity.tsx';
import { Grid } from './Grid.tsx';
import { ScopeText, SqlConsole } from './SqlConsole.tsx';
import { Tree } from './Tree.tsx';
import { useConsole } from './useConsole.ts';

// An open connection: the tree on one side, and on the other the one view the
// person picked: the table they opened, the SQL console, or the running
// statements. What is offered comes from the session's features as the
// program reports them when the connection opens.

type ViewName = 'table' | 'sql' | 'activity';

export function Workspace({ client, connection, driver, onLeave, onEdit }: {
  client: Client;
  connection: Connection;
  driver: Driver | null;
  onLeave: () => void;
  /** Leaves for the connection's edit form (its stored record no longer opens). */
  onEdit: () => void;
}) {
  const { t } = useI18n();
  const [opened, setOpened] = useState<Opened | null>(null);
  const [openError, setOpenError] = useState<unknown>(null);
  const [relation, setRelation] = useState<Ref | null>(null);
  const [container, setContainer] = useState<string[]>([]);
  const [view, setView] = useState<ViewName>('sql');
  const [treeVersion, setTreeVersion] = useState(0);
  const [askClose, setAskClose] = useState(false);
  const [closing, setClosing] = useState(false);

  const open = useCallback(async () => {
    setOpenError(null);
    try {
      const o = await client.post<Opened>(connectionPath(connection.id, '/open'));
      setOpened(o);
    } catch (err) {
      setOpenError(err);
      throw err;
    }
  }, [client, connection.id]);

  useEffect(() => {
    void open().catch(() => undefined);
  }, [open]);

  const onFinished = useCallback((answer: RunAnswer) => {
    if (changesStructure(answer)) setTreeVersion((v) => v + 1);
  }, []);
  const sql = useConsole(client, connection.id, onFinished);

  const close = async () => {
    setClosing(true);
    try {
      await client.post(connectionPath(connection.id, '/close'));
    } catch {
      // Closed already, or the sign-in ended: either way the page leaves.
    }
    setClosing(false);
    onLeave();
  };

  const leave = () => {
    if (sql.view.inTransaction || sql.view.running) setAskClose(true);
    else void close();
  };

  const features = opened?.features ?? [];
  const canSql = has(features, FEATURE.sqlRun);
  const canActivity = has(features, FEATURE.activityList);
  const canBrowse = has(features, FEATURE.treeBrowse);
  const canRead = has(features, FEATURE.dataRead);
  const scopeFallback = t('sql.scope.default');
  const runScope = sql.view.inTransaction && sql.view.scope ? sql.view.scope : container;
  const damaged = openError instanceof ApiError && openError.code === 'record_damaged';

  return (
    <div className="workspace" data-testid="workspace">
      <div className="ws-head">
        <div>
          <h1 className="ws-title" tabIndex={-1}>
            <Shown text={connection.name} className="name" />
          </h1>
          <p className="small" data-testid="ws-identity">
            <ConnectionIdentity connection={connection} driver={driver} />
          </p>
          {opened && (
            <p className="muted small" data-testid="server">
              <Say k="ws.server" data={{ product: opened.server.product, version: opened.server.version, user: opened.server.user }} />
            </p>
          )}
        </div>
        <div className="ws-status">
          {sql.view.inTransaction && (
            <span className="badge badge-warn" data-testid="tx-badge">
              {t('ws.tx_badge')}
            </span>
          )}
          {sql.view.running && view !== 'sql' && (
            <span className="badge" data-testid="run-badge">
              {t('ws.run_badge')}
            </span>
          )}
          <button type="button" className="btn" onClick={leave} disabled={closing} data-testid="ws-close">
            {closing ? t('ws.closing') : t('ws.close')}
          </button>
        </div>
      </div>

      {!opened && openError === null && <Busy testId="ws-opening">{t('ws.opening')}</Busy>}
      {!opened && openError !== null && (
        <div className="narrow">
          <ErrorGuide
            error={openError}
            testId="ws-open-failed"
            action={
              damaged ? (
                <button type="button" className="btn btn-primary" onClick={onEdit} data-testid="ws-edit">
                  {t('ws.edit_connection')}
                </button>
              ) : (
                <button type="button" className="btn btn-primary" onClick={() => void open().catch(() => undefined)}>
                  {t('action.try_again')}
                </button>
              )
            }
          >
            {!damaged && <p>{t('ws.open_failed_edit')}</p>}
          </ErrorGuide>
        </div>
      )}

      {opened && (
        <div className="ws-body">
          {canBrowse && (
            <aside className="ws-side">
              <Tree
                client={client}
                connId={connection.id}
                levels={opened.levels}
                version={treeVersion}
                selectedRelation={relation}
                selectedContainer={container}
                onContainer={setContainer}
                onRelation={(ref) => {
                  setRelation(ref);
                  setContainer(ref.path);
                  if (canRead) setView('table');
                }}
              />
            </aside>
          )}
          <div className="ws-main">
            <div className="view-switch" role="group" aria-label={t('ws.views')}>
              {relation && canRead && (
                <button type="button" className="switch-button" aria-pressed={view === 'table'} onClick={() => setView('table')} data-testid="view-table">
                  {t(relation.kind === 'view' ? 'ws.view.view' : 'ws.view.table')} <Shown text={relation.name} oneLine className="name" />
                </button>
              )}
              {canSql && (
                <button type="button" className="switch-button" aria-pressed={view === 'sql'} onClick={() => setView('sql')} data-testid="view-sql">
                  {t('ws.view.sql')}
                </button>
              )}
              {canActivity && (
                <button type="button" className="switch-button" aria-pressed={view === 'activity'} onClick={() => setView('activity')} data-testid="view-activity">
                  {t('ws.view.activity')}
                </button>
              )}
            </div>
            {view === 'table' && relation && canRead && <Grid key={JSON.stringify(relation)} client={client} connId={connection.id} relation={relation} features={features} />}
            {view === 'table' && !relation && <p className="muted">{t('ws.pick_table')}</p>}
            {view === 'sql' && canSql && (
              <SqlConsole
                view={sql.view}
                session={sql.session}
                scope={runScope}
                selected={container}
                scopeFallback={scopeFallback}
                connection={connection}
                driver={driver}
              />
            )}
            {view === 'activity' && canActivity && <Activity client={client} connId={connection.id} onReopen={open} />}
            {view === 'sql' && !canSql && <p className="muted">{t('ws.pick_table')}</p>}
          </div>
        </div>
      )}

      {askClose && (
        <ConfirmDialog
          title={t('ws.close_confirm.title')}
          confirmLabel={t('ws.close_confirm.yes')}
          danger
          busy={closing}
          onConfirm={() => void close()}
          onCancel={() => setAskClose(false)}
        >
          <p data-testid="ws-close-which">
            <Shown text={connection.name} oneLine className="name" /> · <ConnectionIdentity connection={connection} driver={driver} />
          </p>
          <p>{sql.view.running ? t('ws.close_confirm.running') : t('ws.close_confirm.tx')}</p>
          {sql.view.scope && (
            <p className="muted small">
              <ScopeText scope={sql.view.scope} fallback={scopeFallback} />
            </p>
          )}
        </ConfirmDialog>
      )}
    </div>
  );
}
