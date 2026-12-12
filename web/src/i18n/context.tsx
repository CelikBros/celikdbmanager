import { createContext, useContext, useMemo, type ReactNode } from 'react';

import type { Lang } from '../lib/look.ts';
import type { Way } from '../lib/way.ts';
import { localeOf, translate, type TextKey, type Vars } from './i18n.ts';
import { panelKey } from './panel.ts';

export interface I18n {
  lang: Lang;
  locale: string;
  /** The way the page runs in: in the panel way a text with a stand-alone fix is said with the panel's (panel.ts). */
  way: Way;
  /** One of the screens' own texts. */
  t: (key: TextKey, vars?: Vars) => string;
  /** One of the drivers' texts, by its key; the key itself when the program has no text for it. */
  dt: (key: string) => string;
}

const Ctx = createContext<I18n | null>(null);

export function I18nProvider({ lang, driverTexts, way = 'standalone', children }: { lang: Lang; driverTexts: Record<string, string>; way?: Way; children: ReactNode }) {
  const value = useMemo<I18n>(
    () => ({
      lang,
      locale: localeOf(lang),
      way,
      t: way === 'panel' ? (key, vars) => translate(lang, panelKey(key), vars) : (key, vars) => translate(lang, key, vars),
      dt: (key) => driverTexts[key] ?? key,
    }),
    [lang, driverTexts, way],
  );
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

export function useI18n(): I18n {
  const value = useContext(Ctx);
  if (!value) throw new Error('useI18n outside I18nProvider');
  return value;
}
