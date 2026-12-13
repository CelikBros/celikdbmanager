import { useI18n } from '../i18n/context.tsx';
import type { ReachView } from '../lib/reach.ts';
import { Guidance } from '../ui/Guidance.tsx';

/**
 * The page's one notice while its requests get no answer (lib/reach.ts): what
 * it means, what to do, and when the page last asked. Try again asks at once.
 */
export function ReachNotice({ view, onTryAgain }: { view: ReachView; onTryAgain: () => void }) {
  const { t, locale } = useI18n();
  const line = view.asking
    ? t('reach.asking')
    : view.lastMissed !== null
      ? t('reach.missed', { time: new Date(view.lastMissed).toLocaleTimeString(locale) })
      : null;
  return (
    <div className="door-hold">
      <Guidance
        tone="waiting"
        title={t('reach.title')}
        why={t('reach.why')}
        next={t('reach.next')}
        testId="reach"
        action={
          <button type="button" className="btn btn-primary" onClick={onTryAgain} disabled={view.asking} data-testid="reach-retry">
            {t('action.try_again')}
          </button>
        }
      >
        {line !== null && (
          <p className="muted" data-testid="reach-line">
            {line}
          </p>
        )}
      </Guidance>
    </div>
  );
}
