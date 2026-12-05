import { useEffect, useRef, useState } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { isDensity, type Density, type Lang, type LookChoice } from '../lib/look.ts';
import { keepTabInside } from '../ui/keepTab.ts';
import { Icon } from '../ui/Icon.tsx';

// The settings window: language, colours and density, saved with Save (the
// product rule: settings are saved explicitly). It is the page's own modal
// <dialog>: the rest of the page cannot be reached while it is open, Escape and
// Cancel close it without saving, and the focus starts on its first choice.

export interface Prefs {
  lang: Lang;
  look: LookChoice;
  density: Density;
}

export function Settings({ value, onSave, onCancel }: { value: Prefs; onSave: (v: Prefs) => void; onCancel: () => void }) {
  const { t } = useI18n();
  const ref = useRef<HTMLDialogElement>(null);
  const firstRef = useRef<HTMLSelectElement>(null);
  const [draft, setDraft] = useState<Prefs>(value);

  useEffect(() => {
    const dialog = ref.current;
    if (!dialog) return;
    const before = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    if (!dialog.open) dialog.showModal();
    firstRef.current?.focus();
    return () => {
      if (dialog.open) dialog.close();
      if (before && before.isConnected) before.focus();
    };
  }, []);

  return (
    <dialog
      ref={ref}
      className="dialog dialog-settings"
      aria-labelledby="settings-title"
      data-testid="settings-dialog"
      onKeyDown={keepTabInside}
      onCancel={(e) => {
        e.preventDefault();
        onCancel();
      }}
    >
      <form
        onSubmit={(e) => {
          e.preventDefault();
          onSave(draft);
        }}
      >
        <div className="dh">
          <Icon name="sliders" />
          <h2 id="settings-title">{t('settings.title')}</h2>
        </div>
        <div className="db">
          <div className="form-grid">
            <label className="lab" htmlFor="set-lang">
              {t('switch.language')}
            </label>
            <select id="set-lang" ref={firstRef} value={draft.lang} data-testid="lang" onChange={(e) => setDraft({ ...draft, lang: e.target.value === 'tr' ? 'tr' : 'en' })}>
              <option value="en">English</option>
              <option value="tr">Türkçe</option>
            </select>
            <label className="lab" htmlFor="set-look">
              {t('switch.look')}
            </label>
            <select
              id="set-look"
              value={draft.look}
              data-testid="look"
              onChange={(e) => {
                const v = e.target.value;
                setDraft({ ...draft, look: v === 'light' || v === 'dark' ? v : 'device' });
              }}
            >
              <option value="device">{t('look.device')}</option>
              <option value="light">{t('look.light')}</option>
              <option value="dark">{t('look.dark')}</option>
            </select>
            <label className="lab" htmlFor="set-density">
              {t('switch.density')}
            </label>
            <select id="set-density" value={draft.density} data-testid="density" aria-describedby="set-density-help" onChange={(e) => setDraft({ ...draft, density: isDensity(e.target.value) ? e.target.value : 'dense' })}>
              <option value="dense">{t('density.dense')}</option>
              <option value="roomy">{t('density.roomy')}</option>
            </select>
            <p className="help" id="set-density-help">
              {t('density.help')}
            </p>
          </div>
        </div>
        <div className="df">
          <span className="left">{t('settings.kept')}</span>
          <button type="button" className="btn btn-line" onClick={onCancel} data-testid="settings-cancel">
            {t('action.cancel')}
          </button>
          <button type="submit" className="btn btn-primary" data-testid="settings-save">
            <Icon name="save" />
            {t('action.save')}
          </button>
        </div>
      </form>
    </dialog>
  );
}
