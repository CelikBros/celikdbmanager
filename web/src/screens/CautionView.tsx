import { useI18n } from '../i18n/context.tsx';
import type { Caution } from '../lib/wire.ts';
import { Guidance } from '../ui/Guidance.tsx';
import { Shown } from '../ui/Shown.tsx';

// What the Data tab shows in place of the rows while a caution is asked
// (lib/caution.ts): the driver's reason in the person's language, the
// accounts it names (said plainly when there are more), and one button that
// reads the rows all the same. A warning, not an error: the person did
// nothing wrong, and nothing has been read.

export function CautionView({ caution, changed, onAccept }: { caution: Caution; changed: boolean; onAccept: () => void }) {
  const { t, dt } = useI18n();
  const said = dt(caution.reason);
  // A reason the driver's texts do not hold is not shown as its bare key.
  const reason = said === caution.reason ? t('caution.reason_unknown') : said;
  return (
    <div className="caution" data-testid="caution" data-changed={changed ? 'true' : undefined}>
      <Guidance
        tone="blocked"
        title={changed ? t('caution.title_changed') : t('caution.title')}
        why={<span data-testid="caution-reason">{reason}</span>}
        next={t('caution.next')}
        action={
          <button type="button" className="btn btn-line" onClick={onAccept} data-testid="caution-accept">
            {t('caution.read')}
          </button>
        }
      >
        <div className="caution-owners" data-testid="caution-owners">
          {caution.owners.length === 0 ? (
            <p className="muted">{t('caution.owners_none')}</p>
          ) : (
            <>
              <p className="lbl">{t('caution.owners')}</p>
              <ul>
                {caution.owners.map((o, i) => (
                  <li key={i} data-testid="caution-owner">
                    <Shown text={o} oneLine className="mono" />
                  </li>
                ))}
                {caution.owners_cut && (
                  <li className="muted" data-testid="caution-owners-cut">
                    {t('caution.owners_cut')}
                  </li>
                )}
              </ul>
            </>
          )}
        </div>
        <p className="muted">{t('caution.holds')}</p>
      </Guidance>
    </div>
  );
}
