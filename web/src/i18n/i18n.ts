// The screens' own texts, in English and Turkish (en.ts, tr.ts). The drivers'
// texts (form labels, level titles) come from the program, GET /texts/{lang},
// in the chosen language.

import type { Lang } from '../lib/look.ts';
import { en } from './en.ts';
import { tr } from './tr.ts';

export type TextKey = keyof typeof en;
export type Vars = Record<string, string | number>;

export const catalogues: Record<Lang, Record<TextKey, string>> = { en, tr };

/** Fills {name} placeholders. A placeholder without a value stays as written, which the tests catch. */
export function fill(text: string, vars?: Vars): string {
  if (!vars) return text;
  return text.replace(/\{([a-z_]+)\}/g, (whole, name: string) => (name in vars ? String(vars[name]) : whole));
}

/** The product's name, as every text that names the product writes it ({product}). */
export const PRODUCT = en['app.title'];

export function translate(lang: Lang, key: TextKey, vars?: Vars): string {
  return fill(catalogues[lang][key] ?? catalogues.en[key] ?? key, { product: PRODUCT, ...vars });
}

/** The placeholders a text uses, sorted. */
export function placeholders(text: string): string[] {
  return [...new Set([...text.matchAll(/\{([a-z_]+)\}/g)].map((m) => m[1] ?? ''))].sort();
}

/** The locale tag for numbers and dates. */
export function localeOf(lang: Lang): string {
  return lang === 'tr' ? 'tr-TR' : 'en-GB';
}

/** A whole number in the reader's format. */
export function numberText(n: number, lang: Lang): string {
  return n.toLocaleString(localeOf(lang));
}

/** A duration in seconds as "m:ss" or "h:mm:ss". */
export function clockText(totalSeconds: number): string {
  const s = Math.max(0, Math.floor(totalSeconds));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const sec = String(s % 60).padStart(2, '0');
  return h > 0 ? `${h}:${String(m).padStart(2, '0')}:${sec}` : `${m}:${sec}`;
}
