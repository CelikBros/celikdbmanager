import { useI18n } from '../i18n/context.tsx';
import { ApiError } from '../lib/api.ts';
import { needsPassword } from '../lib/explain.ts';
import { fixedByEdit, type OpenConnection } from '../lib/openConn.ts';
import type { Connection, Driver } from '../lib/wire.ts';
import { ConnectionIdentity } from '../ui/ConnectionIdentity.tsx';
import { Busy, ErrorGuide, Guidance } from '../ui/Guidance.tsx';
import { Shown } from '../ui/Shown.tsx';

// What a connection that is not open says, with its fix beside it: under its
// node in the explorer (prefix "ws"), and in place of each of its documents
// (prefix "doc"). Opening failed: why, and Try again or Edit. Closed, changed
// or deleted in another window: this page sends nothing more to it, and opens
// nothing by itself (lib/openConn.ts).

export function ConnProblem({ ctl, driver, prefix, onEdit, onDismiss, compact }: {
  ctl: OpenConnection;
  driver: Driver | null;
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

  if (phase.kind === 'opening') return <Busy testId={id('opening')}>{t('ws.opening')}</Busy>;
  if (phase.kind === 'closing') return <Busy testId={id('closing')}>{t('ws.closing')}</Busy>;
  if (phase.kind === 'failed') {
    const damaged = phase.error instanceof ApiError && phase.error.code === 'record_damaged';
    // Saved without a password: only an edit that gives one helps (lib/explain.ts).
    const noPassword = needsPassword(phase.error, identity.secrets_set.length > 0);
    return (
      <div className={cls}>
        <ErrorGuide
          error={phase.error}
          testId={id('open-failed')}
          passwordGiven={identity.secrets_set.length > 0}
          action={
            <>
              {!damaged && !noPassword && (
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
              <button type="button" className="btn btn-primary" onClick={() => void ctl.open()} data-testid={id('open-again')}>
                {t('ws.open_again')}
              </button>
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
              <button type="button" className="btn btn-primary" onClick={() => void ctl.open(phase.now)} data-testid={id('open-now')}>
                {t('ws.open_now')}
              </button>
              {dismiss}
            </>
          }
        >
          <p data-testid={id('changed-now')}>
            {t('ws.changed.now')} <Shown text={phase.now.name} className="name" /> · <ConnectionIdentity connection={phase.now} driver={driver} />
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
