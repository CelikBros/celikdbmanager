import { useCallback, useEffect, useMemo, useRef, useState } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { ApiError, connectionPath, type Client } from '../lib/api.ts';
import { changedError, guardedClient, readFresh, type Fresh } from '../lib/guard.ts';
import { needsPassword } from '../lib/explain.ts';
import { changesStructure } from '../lib/run.ts';
import { FEATURE, has } from '../lib/features.ts';
import type { Connection, Driver, Opened, Ref, RunAnswer } from '../lib/wire.ts';
import { ConnectionIdentity } from '../ui/ConnectionIdentity.tsx';
import { ConfirmDialog } from '../ui/Dialog.tsx';
import { Busy, ErrorGuide, Guidance } from '../ui/Guidance.tsx';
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
//
// What the page names (heading, top bar, every window) is the connection as
// the program stored it when it was opened here, read just before and checked
// again just after the open: never an older list. Opening, the page first
// reads the connection again and compares its version with the one the list
// showed; a connection changed meanwhile is not opened, and the page says
// what it now points at. While it is open, every request that could sign in to
// the database by itself is checked the same way first (lib/guard.ts), and the
// connection is read again every 10 seconds. When the program answers that the
// connection is not open (it was closed or changed from another window), the
// page says so and opens nothing by itself: Open again does, after the same
// reading. An open that meets a close or an edit from another window answers
// not_open, and is said the same way. Any 401 (the sign-in ended while a
// request was under way) ends the page (lib/api.ts).

type ViewName = 'table' | 'sql' | 'activity';

/** How often an open connection is read again, to see a change made in another window. */
const CHECK_MS = 10_000;

type Phase =
  | { kind: 'opening' }
  | { kind: 'open'; opened: Opened }
  | { kind: 'failed'; error: unknown }
  | { kind: 'closed' }
  | { kind: 'changed'; now: Connection }
  | { kind: 'gone' };

/** Engine and tool codes of a failed open that an edit of the connection may fix. */
const FIXED_BY_EDIT = new Set(['sign_in_refused', 'unreachable', 'tls_failed', 'not_found', 'permission_denied', 'secret_required', 'record_damaged']);

export function fixedByEdit(error: unknown): boolean {
  return error instanceof ApiError && FIXED_BY_EDIT.has(error.code) && (error.status === 422 || error.code === 'record_damaged');
}

export function Workspace({ client, connection, drivers, onLeave, onEdit, onIdentity }: {
  client: Client;
  /** The connection as the list showed it: its version is what the page expects to open. */
  connection: Connection;
  drivers: Driver[];
  onLeave: () => void;
  /** Leaves for the connection's edit form. */
  onEdit: () => void;
  /** The connection as it was read when it opened, for the top bar. */
  onIdentity: (c: Connection) => void;
}) {
  const { t } = useI18n();
  const [phase, setPhase] = useState<Phase>({ kind: 'opening' });
  /** The connection as read when it was opened here; until then, as the list showed it. */
  const [identity, setIdentity] = useState<Connection>(connection);
  const expected = useRef<Connection>(connection);
  const [relation, setRelation] = useState<Ref | null>(null);
  const [container, setContainer] = useState<string[]>([]);
  const [view, setView] = useState<ViewName>('sql');
  const [treeVersion, setTreeVersion] = useState(0);
  const [askClose, setAskClose] = useState(false);
  const [closing, setClosing] = useState(false);
  const headRef = useRef<HTMLHeadingElement>(null);
  const identityFn = useRef(onIdentity);
  identityFn.current = onIdentity;
  const driverOf = (c: Connection) => drivers.find((d) => d.id === c.driver) ?? null;

  const notFresh = useCallback((f: Exclude<Fresh, { kind: 'same' }>) => {
    setAskClose(false);
    setPhase(f.kind === 'gone' ? { kind: 'gone' } : { kind: 'changed', now: f.connection });
  }, []);

  const open = useCallback(
    async (want: Connection) => {
      expected.current = want;
      setPhase({ kind: 'opening' });
      try {
        const before = await readFresh(client, want.id, want.version);
        if (before.kind !== 'same') return notFresh(before);
        setIdentity(before.connection);
        identityFn.current(before.connection);
        const opened = await client.post<Opened>(connectionPath(want.id, '/open'));
        // What opened is what the program says it opened (an older program
        // does not say: the connection is read once more instead). Changed
        // while it opened: the page names the new settings and works on
        // nothing until asked.
        const now: Fresh = opened.connection
          ? opened.connection.version === want.version
            ? { kind: 'same', connection: opened.connection }
            : { kind: 'changed', connection: opened.connection }
          : await readFresh(client, want.id, want.version);
        if (now.kind !== 'same') return notFresh(now);
        setIdentity(now.connection);
        identityFn.current(now.connection);
        setPhase({ kind: 'open', opened });
      } catch (error) {
        // An open that met a close or an edit from another window answers
        // not_open, and one whose connection was deleted meanwhile answers
        // 404 not_found: the page says what happened (changed, deleted or
        // closed), never the raw error, and opens nothing by itself.
        const raced = error instanceof ApiError && (error.code === 'not_open' || (error.status === 404 && error.code === 'not_found'));
        if (raced) {
          try {
            const after = await readFresh(client, want.id, want.version);
            if (after.kind !== 'same') return notFresh(after);
          } catch {
            // Not read: the page says only what the answer said.
          }
          if (error.code === 'not_open') {
            setAskClose(false);
            setPhase({ kind: 'closed' });
            return;
          }
        }
        setPhase({ kind: 'failed', error });
      }
    },
    [client, notFresh],
  );

  useEffect(() => {
    void open(connection);
    // Opened once for the connection the list showed; later opens are asked for.
  }, []);

  const check = useCallback(async () => {
    const want = expected.current;
    const f = await readFresh(client, want.id, want.version);
    if (f.kind === 'same') return;
    notFresh(f);
    throw changedError();
  }, [client, notFresh]);

  const work = useMemo(
    () =>
      guardedClient(client, connection.id, {
        check,
        onNotOpen: () => {
          setAskClose(false);
          setPhase((p) => (p.kind === 'open' ? { kind: 'closed' } : p));
        },
      }),
    [client, connection.id, check],
  );

  const isOpen = phase.kind === 'open';
  useEffect(() => {
    if (!isOpen) return;
    const timer = setInterval(() => {
      if (document.visibilityState === 'visible') void check().catch(() => undefined);
    }, CHECK_MS);
    return () => clearInterval(timer);
  }, [isOpen, check]);

  // When the views go away (closed, changed), the focus goes to the heading.
  useEffect(() => {
    if (phase.kind === 'closed' || phase.kind === 'changed' || phase.kind === 'gone') {
      if (!document.activeElement || document.activeElement === document.body || !document.activeElement.isConnected) headRef.current?.focus();
    }
  }, [phase.kind]);

  const onFinished = useCallback((answer: RunAnswer) => {
    if (changesStructure(answer)) setTreeVersion((v) => v + 1);
  }, []);
  const sql = useConsole(work, connection.id, onFinished);

  // Closed, changed or deleted elsewhere: the SQL tab's session went with
  // the connection, and a confirmation window open for it closes.
  const leftElsewhere = phase.kind === 'closed' || phase.kind === 'changed' || phase.kind === 'gone';
  useEffect(() => {
    if (leftElsewhere) sql.session.connectionClosed();
  }, [leftElsewhere, sql.session]);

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
    if (isOpen && (sql.view.inTransaction || sql.view.running)) setAskClose(true);
    else void close();
  };

  const opened = phase.kind === 'open' ? phase.opened : null;
  const features = opened?.features ?? [];
  const canSql = has(features, FEATURE.sqlRun);
  const canActivity = has(features, FEATURE.activityList);
  const canBrowse = has(features, FEATURE.treeBrowse);
  const canRead = has(features, FEATURE.dataRead);
  const scopeFallback = t('sql.scope.default');
  const runScope = sql.view.inTransaction && sql.view.scope ? sql.view.scope : container;
  const driver = driverOf(identity);
  // Closed, changed or deleted elsewhere: this page sends nothing more to it,
  // and leaving closes nothing (another window may use it now).
  const elsewhere = phase.kind === 'closed' || phase.kind === 'changed' || phase.kind === 'gone';
  const failedError = phase.kind === 'failed' ? phase.error : null;
  const damaged = failedError instanceof ApiError && failedError.code === 'record_damaged';
  // Saved without a password: only an edit that gives one helps (lib/explain.ts).
  const noPassword = needsPassword(failedError, identity.secrets_set.length > 0);

  const backButton = (
    <button type="button" className="btn" onClick={onLeave} data-testid="ws-back">
      {t('ws.back')}
    </button>
  );

  return (
    <div className="workspace" data-testid="workspace">
      <div className="ws-head">
        <div className="ws-head-text">
          <h1 className="ws-title" tabIndex={-1} ref={headRef}>
            <Shown text={identity.name} className="name" />
          </h1>
          <p className="small" data-testid="ws-identity">
            <ConnectionIdentity connection={identity} driver={driver} />
          </p>
          {opened && (
            <p className="muted small" data-testid="server">
              <Say k="ws.server" data={{ product: opened.server.product, version: opened.server.version, user: opened.server.user }} />
            </p>
          )}
        </div>
        <div className="ws-status">
          {isOpen && sql.view.inTransaction && (
            <span className="badge badge-warn" data-testid="tx-badge">
              {t('ws.tx_badge')}
            </span>
          )}
          {isOpen && sql.view.running && view !== 'sql' && (
            <span className="badge" data-testid="run-badge">
              {t('ws.run_badge')}
            </span>
          )}
          {elsewhere ? (
            backButton
          ) : (
            <button type="button" className="btn" onClick={leave} disabled={closing} data-testid="ws-close">
              {closing ? t('ws.closing') : t('ws.close')}
            </button>
          )}
        </div>
      </div>

      {phase.kind === 'opening' && <Busy testId="ws-opening">{t('ws.opening')}</Busy>}
      {phase.kind === 'failed' && (
        <div className="narrow">
          <ErrorGuide
            error={phase.error}
            testId="ws-open-failed"
            passwordGiven={identity.secrets_set.length > 0}
            action={
              <>
                {!damaged && !noPassword && (
                  <button type="button" className="btn btn-primary" onClick={() => void open(expected.current)} data-testid="ws-try-again">
                    {t('action.try_again')}
                  </button>
                )}
                {(fixedByEdit(phase.error) || noPassword) && (
                  <button type="button" className={damaged || noPassword ? 'btn btn-primary' : 'btn'} onClick={onEdit} data-testid="ws-edit">
                    {t('ws.edit_connection')}
                  </button>
                )}
              </>
            }
          />
        </div>
      )}
      {phase.kind === 'closed' && (
        <div className="narrow">
          <Guidance
            tone="blocked"
            title={t('ws.closed.title')}
            why={t('ws.closed.why')}
            next={t('ws.closed.next')}
            testId="ws-closed"
            action={
              <>
                <button type="button" className="btn btn-primary" onClick={() => void open(expected.current)} data-testid="ws-open-again">
                  {t('ws.open_again')}
                </button>
                {backButton}
              </>
            }
          />
        </div>
      )}
      {phase.kind === 'changed' && (
        <div className="narrow">
          <Guidance
            tone="blocked"
            title={t('ws.changed.title')}
            next={t('ws.changed.next')}
            testId="ws-changed"
            action={
              <>
                <button type="button" className="btn btn-primary" onClick={() => void open(phase.now)} data-testid="ws-open-now">
                  {t('ws.open_now')}
                </button>
                {backButton}
              </>
            }
          >
            <p data-testid="ws-changed-now">
              {t('ws.changed.now')} <Shown text={phase.now.name} className="name" /> · <ConnectionIdentity connection={phase.now} driver={driverOf(phase.now)} />
            </p>
            <p className="muted small" data-testid="ws-changed-before">
              {t('ws.changed.before')} <Shown text={identity.name} className="name" /> · <ConnectionIdentity connection={identity} driver={driver} />
            </p>
          </Guidance>
        </div>
      )}
      {phase.kind === 'gone' && (
        <div className="narrow">
          <Guidance tone="blocked" title={t('ws.gone.title')} next={t('ws.gone.next')} testId="ws-gone" action={backButton} />
        </div>
      )}

      {opened && (
        <div className="ws-body">
          {canBrowse && (
            <aside className="ws-side">
              <Tree
                client={work}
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
            {view === 'table' && relation && canRead && <Grid key={JSON.stringify(relation)} client={work} connId={connection.id} relation={relation} features={features} />}
            {view === 'table' && !relation && <p className="muted">{t('ws.pick_table')}</p>}
            {view === 'sql' && canSql && (
              <SqlConsole
                view={sql.view}
                session={sql.session}
                scope={runScope}
                selected={container}
                scopeFallback={scopeFallback}
                connection={identity}
                drivers={drivers}
              />
            )}
            {view === 'activity' && canActivity && <Activity client={work} connId={connection.id} />}
            {view === 'sql' && !canSql && <p className="muted">{t('ws.pick_table')}</p>}
          </div>
        </div>
      )}

      {askClose && (
        <WsCloseDialog
          identity={identity}
          driver={driver}
          closing={closing}
          running={sql.view.running}
          scope={sql.view.scope}
          scopeFallback={scopeFallback}
          onConfirm={() => void close()}
          onCancel={() => setAskClose(false)}
        />
      )}
    </div>
  );
}

function WsCloseDialog({ identity, driver, closing, running, scope, scopeFallback, onConfirm, onCancel }: {
  identity: Connection;
  driver: Driver | null;
  closing: boolean;
  running: boolean;
  scope: string[] | null;
  scopeFallback: string;
  onConfirm: () => void;
  onCancel: () => void;
}) {
  const { t } = useI18n();
  const whichId = 'ws-close-which';
  const leadId = 'ws-close-lead';
  return (
    <ConfirmDialog
      title={t('ws.close_confirm.title')}
      confirmLabel={t('ws.close_confirm.yes')}
      danger
      busy={closing}
      onConfirm={onConfirm}
      onCancel={onCancel}
      describedBy={`${whichId} ${leadId}`}
    >
      <p data-testid="ws-close-which" id={whichId}>
        <Shown text={identity.name} className="name" /> · <ConnectionIdentity connection={identity} driver={driver} />
      </p>
      <p id={leadId}>{running ? t('ws.close_confirm.running') : t('ws.close_confirm.tx')}</p>
      {scope && (
        <p className="muted small">
          <ScopeText scope={scope} fallback={scopeFallback} />
        </p>
      )}
    </ConfirmDialog>
  );
}
