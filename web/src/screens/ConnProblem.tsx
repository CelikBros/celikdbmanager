import { useI18n } from '../i18n/context.tsx';
import { ApiError } from '../lib/api.ts';
import { needsPassword } from '../lib/explain.ts';
import { fixedByEdit, offersOpenOn, openUnknown, type OpenConnection } from '../lib/openConn.ts';
import type { Connection, Driver } from '../lib/wire.ts';
import { ConnectionIdentity } from '../ui/ConnectionIdentity.tsx';
import { Busy, ErrorGuide, Guidance } from '../ui/Guidance.tsx';
import { Shown } from '../ui/Shown.tsx';

// What a connection that is not open says, with its fix beside it: under its
// node in the explorer (prefix "ws"), and in place of each of its documents
// (prefix "doc"). Opening failed: why, and Try again or Edit; an open whose
// outcome is not known (sent without an answer, or held by the panel's door
// after it passed it on or without saying that it did not) says that it is not
// known whether the connection was opened, and offers Open again, never "Try
// again" (lib/openConn.ts, openUnknown). Closed, changed or deleted in another
// window: this page sends nothing more to it, and opens nothing by itself
// (lib/openConn.ts).

export function ConnProblem({ ctl, driverOf, prefix, onEdit, onDismiss, compact }: {
  ctl: OpenConnection;
  /** The driver of a record of the connection, as this page knows it; null when it does not. */
  driverOf: (c: Connection) => Driver | null;
  prefix: 'ws' | 'doc';
  onEdit?: (c: Connection) => void;
  /** Lets the connection go here (closes its documents). */
  onDismiss: () => void;
  compact?: boolean;
}) {
  const { t } = useI18n();
  const { phase, identity } = ctl.state;
  const id = (s: string) => `${prefix}-${s}`;
  const dismiss = (
    <button type="button" className="btn btn-line" onClick={onDismiss} data-testid={id('dismiss')}>
      {t('ws.dismiss')}
    </button>
  );
  const cls = compact ? 'problem compact' : 'problem';
  const driver = driverOf(identity);
  // Open again, Try again and Open with the new settings go by the one rule, by the driver of the record they open (lib/openConn.ts, offersOpenOn).
  const canOpen = offersOpenOn(phase, identity, (c) => driverOf(c) !== null);

  if (phase.kind === 'opening') return <Busy testId={id('opening')}>{t('ws.opening')}</Busy>;
  if (phase.kind === 'closing') return <Busy testId={id('closing')}>{t('ws.closing')}</Busy>;
  if (phase.kind === 'failed') {
    const damaged = phase.error instanceof ApiError && phase.error.code === 'record_damaged';
    // Saved without a password: only an edit that gives one helps (lib/explain.ts).
    const noPassword = needsPassword(phase.error, identity.secrets_set.length > 0);
    // It may have opened: opening again is the way to find out, never "try again".
    const unknown = openUnknown(phase);
    return (
      <div className={cls}>
        <ErrorGuide
          error={phase.error}
          testId={id('open-failed')}
          passwordGiven={identity.secrets_set.length > 0}
          open
          action={
            <>
              {!canOpen ? null : unknown ? (
                <button type="button" className="btn btn-primary" onClick={() => void ctl.open()} data-testid={id('open-again')}>
                  {t('ws.open_again')}
                </button>
              ) : !damaged && !noPassword && (
                <button type="button" className="btn btn-primary" onClick={() => void ctl.open()} data-testid={id('try-again')}>
                  {t('action.try_again')}
                </button>
              )}
              {(fixedByEdit(phase.error) || noPassword) && onEdit && (
                <button type="button" className={damaged || noPassword ? 'btn btn-primary' : 'btn btn-line'} onClick={() => onEdit(identity)} data-testid={id('edit')}>
                  {t('ws.edit_connection')}
                </button>
              )}
              {dismiss}
            </>
          }
        />
      </div>
    );
  }
  if (phase.kind === 'closed') {
    return (
      <div className={cls}>
        <Guidance
          tone="blocked"
          title={t('ws.closed.title')}
          why={t('ws.closed.why')}
          next={t('ws.closed.next')}
          testId={id('closed')}
          action={
            <>
              {canOpen && (
                <button type="button" className="btn btn-primary" onClick={() => void ctl.open()} data-testid={id('open-again')}>
                  {t('ws.open_again')}
                </button>
              )}
              {dismiss}
            </>
          }
        />
      </div>
    );
  }
  if (phase.kind === 'changed') {
    return (
      <div className={cls}>
        <Guidance
          tone="blocked"
          title={t('ws.changed.title')}
          next={t('ws.changed.next')}
          testId={id('changed')}
          action={
            <>
              {canOpen && (
                <button type="button" className="btn btn-primary" onClick={() => void ctl.open(phase.now)} data-testid={id('open-now')}>
                  {t('ws.open_now')}
                </button>
              )}
              {dismiss}
            </>
          }
        >
          <p data-testid={id('changed-now')}>
            {t('ws.changed.now')} <Shown text={phase.now.name} className="name" /> · <ConnectionIdentity connection={phase.now} driver={driverOf(phase.now)} />
          </p>
          <p className="muted" data-testid={id('changed-before')}>
            {t('ws.changed.before')} <Shown text={identity.name} className="name" /> · <ConnectionIdentity connection={identity} driver={driver} />
          </p>
        </Guidance>
      </div>
    );
  }
  if (phase.kind === 'gone') {
    return (
      <div className={cls}>
        <Guidance tone="blocked" title={t('ws.gone.title')} next={t('ws.gone.next')} testId={id('gone')} action={dismiss} />
      </div>
    );
  }
  return null;
}
