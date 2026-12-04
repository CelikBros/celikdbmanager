import { createContext, useContext, useMemo, type ReactNode } from 'react';

import type { Lang } from '../lib/look.ts';
import { localeOf, translate, type TextKey, type Vars } from './i18n.ts';

export interface I18n {
  lang: Lang;
  locale: string;
  /** One of the screens' own texts. */
  t: (key: TextKey, vars?: Vars) => string;
  /** One of the drivers' texts, by its key; the key itself when the program has no text for it. */
  dt: (key: string) => string;
}

const Ctx = createContext<I18n | null>(null);

export function I18nProvider({ lang, driverTexts, children }: { lang: Lang; driverTexts: Record<string, string>; children: ReactNode }) {
  const value = useMemo<I18n>(
    () => ({
      lang,
      locale: localeOf(lang),
      t: (key, vars) => translate(lang, key, vars),
      dt: (key) => driverTexts[key] ?? key,
    }),
    [lang, driverTexts],
  );
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

export function useI18n(): I18n {
  const value = useContext(Ctx);
  if (!value) throw new Error('useI18n outside I18nProvider');
  return value;
}
