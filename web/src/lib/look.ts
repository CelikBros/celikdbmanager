// The look: one layout, two colour sets (styles/tokens.css), chosen by the
// attribute data-look on <html>. With no choice stored the device decides; the
// person's choice is kept in localStorage (it is not a secret). The density is
// a second attribute, data-density, chosen the same way: dense unless the
// person chose roomy.
//
// The same rule runs before the first paint in public/look.js, a same-origin
// script because the Content-Security-Policy allows no inline script. The unit
// test runs both and compares them.
//
// Taken from the owner's catalogue, entry M (looks over one layout): token
// sets over one layout, a before-paint script, the module and the script
// compared by a test. Written anew for two looks and no account storage.

export const LOOKS = ['light', 'dark'] as const;
export type Look = (typeof LOOKS)[number];
export type LookChoice = Look | 'device';

export const LOOK_STORAGE = 'cdm.look';
export const LANG_STORAGE = 'cdm.lang';
export const DENSITY_STORAGE = 'cdm.density';
export const DENSITIES = ['dense', 'roomy'] as const;
export type Density = (typeof DENSITIES)[number];
export const LANGS = ['en', 'tr'] as const;
export type Lang = (typeof LANGS)[number];

export function isLook(value: unknown): value is Look {
  return typeof value === 'string' && (LOOKS as readonly string[]).includes(value);
}

export function isLang(value: unknown): value is Lang {
  return typeof value === 'string' && (LANGS as readonly string[]).includes(value);
}

/** The look in effect: a stored choice wins over the device. */
export function effectiveLook(stored: string | null, deviceDark: boolean): Look {
  return isLook(stored) ? stored : deviceDark ? 'dark' : 'light';
}

export function isDensity(value: unknown): value is Density {
  return typeof value === 'string' && (DENSITIES as readonly string[]).includes(value);
}

/** The density in effect: a stored choice, else dense. */
export function effectiveDensity(stored: string | null): Density {
  return isDensity(stored) ? stored : 'dense';
}

/** The language in effect: a stored choice, or Turkish for a Turkish browser, or English. */
export function effectiveLang(stored: string | null, browserLanguage: string | undefined): Lang {
  if (isLang(stored)) return stored;
  return (browserLanguage ?? '').toLowerCase().startsWith('tr') ? 'tr' : 'en';
}

/**
 * The language in effect in the panel way: a choice made in this tool on this
 * origin wins; without one, the sign-in's language, when the screens have it;
 * without that, the same default as everywhere (effectiveLang).
 */
export function panelLang(stored: string | null, signinLanguage: string | null, browserLanguage: string | undefined): Lang {
  if (isLang(stored)) return stored;
  if (isLang(signinLanguage)) return signinLanguage;
  return effectiveLang(null, browserLanguage);
}

function local(): Storage | null {
  try {
    return window.localStorage;
  } catch {
    return null;
  }
}

function read(key: string): string | null {
  try {
    return local()?.getItem(key) ?? null;
  } catch {
    return null;
  }
}

function write(key: string, value: string | null): void {
  try {
    if (value === null) local()?.removeItem(key);
    else local()?.setItem(key, value);
  } catch {
    // Not kept: the choice still holds until the page is reloaded.
  }
}

const DARK_QUERY = '(prefers-color-scheme: dark)';

function deviceDark(): boolean {
  try {
    return window.matchMedia(DARK_QUERY).matches;
  } catch {
    return false;
  }
}

export function storedLookChoice(): LookChoice {
  const v = read(LOOK_STORAGE);
  return isLook(v) ? v : 'device';
}

/** Applies a choice to <html> and keeps it. */
export function chooseLook(choice: LookChoice): void {
  write(LOOK_STORAGE, choice === 'device' ? null : choice);
  applyLook();
}

export function applyLook(): void {
  document.documentElement.setAttribute('data-look', effectiveLook(read(LOOK_STORAGE), deviceDark()));
}

/** Follows the device while no choice is stored. Returns the function that stops following. */
export function followDevice(): () => void {
  let query: MediaQueryList;
  try {
    query = window.matchMedia(DARK_QUERY);
  } catch {
    return () => undefined;
  }
  const onChange = () => applyLook();
  query.addEventListener('change', onChange);
  return () => query.removeEventListener('change', onChange);
}

export function storedLang(): Lang {
  return effectiveLang(read(LANG_STORAGE), typeof navigator === 'undefined' ? undefined : navigator.language);
}

export function chooseLang(lang: Lang): void {
  write(LANG_STORAGE, lang);
  document.documentElement.setAttribute('lang', lang);
}

/** Whether a language was chosen in this tool on this origin (kept in this browser). */
export function langChosen(): boolean {
  return isLang(read(LANG_STORAGE));
}

/** The panel way's language (panelLang), applied to <html> and not kept: it is not the person's choice. */
export function signinLang(signinLanguage: string | null): Lang {
  const lang = panelLang(read(LANG_STORAGE), signinLanguage, typeof navigator === 'undefined' ? undefined : navigator.language);
  document.documentElement.setAttribute('lang', lang);
  return lang;
}

export function storedDensity(): Density {
  return effectiveDensity(read(DENSITY_STORAGE));
}

/** Applies a density to <html> and keeps it; dense is kept as no choice. */
export function chooseDensity(density: Density): void {
  write(DENSITY_STORAGE, density === 'dense' ? null : density);
  document.documentElement.setAttribute('data-density', density);
}

/**
 * Settings saved in another window of this browser apply here too: the
 * browser tells every other window of the page when stored settings change.
 * Returns the function that stops following.
 */
export function followOtherWindows(onChange: () => void): () => void {
  const keys = new Set([LOOK_STORAGE, LANG_STORAGE, DENSITY_STORAGE]);
  const on = (e: StorageEvent) => {
    if (e.key !== null && !keys.has(e.key)) return;
    document.documentElement.setAttribute('lang', storedLang());
    document.documentElement.setAttribute('data-density', storedDensity());
    applyLook();
    onChange();
  };
  window.addEventListener('storage', on);
  return () => window.removeEventListener('storage', on);
}
