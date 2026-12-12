import type { ReactNode } from 'react';

import { useI18n } from '../i18n/context.tsx';
import type { LookChoice } from '../lib/look.ts';
import { Icon, Logo } from '../ui/Icon.tsx';

// The window's top bar: the product on the left over the explorer's width,
// then the workspace's actions (when signed in), and on the right the
// settings and Sign out (stand-alone way), or "Back to the panel" (panel way,
// in place). It stays usable when the page below is covered.

export function TopBar({ product, version, look, onSettings, actions, onSignOut, back }: {
  product: string;
  version: string;
  look: LookChoice;
  onSettings: () => void;
  actions?: ReactNode;
  onSignOut?: () => void;
  /** The panel way's way back (ui/PanelBack.tsx), shown before the settings. */
  back?: ReactNode;
}) {
  const { t, lang } = useI18n();
  return (
    <header className="top">
      <div className="brand">
        <Logo />
        <span className="product">{product}</span>
        {version !== '' && <span className="ver">{version}</span>}
      </div>
      {actions}
      <span className="spacer" />
      {back && <div className="group">{back}</div>}
      <div className="group">
        <button type="button" className="btn" onClick={onSettings} title={t('settings.title')} aria-label={t('settings.title')} data-testid="settings">
          <Icon name="globe" />
          <span className="lang-code">{lang.toUpperCase()}</span>
          <Icon name={look === 'dark' ? 'moon' : look === 'light' ? 'sun' : 'half'} />
        </button>
      </div>
      {onSignOut && (
        <div className="group">
          <button type="button" className="btn" onClick={onSignOut} data-testid="sign-out">
            <Icon name="signout" />
            {t('action.sign_out')}
          </button>
        </div>
      )}
    </header>
  );
}
