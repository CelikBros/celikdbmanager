// A container's listing, page by page (POST .../list). The program hands out
// at most 5,000 names a page, in the order of the names' bytes (UTF-8), and
// says "more" when names follow: the next page is asked for with the last name
// shown as "after". A refresh asks for the first page again; pages loaded
// after it are kept for the names that sort after the refreshed first page,
// so that a refresh does not take away what the person paged to.

import type { DbObject, ListAnswer } from './wire.ts';

export interface Paged {
  objects: DbObject[];
  /** Names follow the last one loaded. */
  more: boolean;
  /** Pages loaded. */
  pages: number;
}

const enc = new TextEncoder();

/** The program's order of names: by their UTF-8 bytes (engine.NameLess). */
export function byteCompare(a: string, b: string): number {
  if (a === b) return 0;
  const x = enc.encode(a);
  const y = enc.encode(b);
  const n = Math.min(x.length, y.length);
  for (let i = 0; i < n; i++) if (x[i] !== y[i]) return x[i]! - y[i]!;
  return x.length - y.length;
}

/** The first page, asked for anew (an open or a refresh). */
export function firstPage(prev: Paged | null, page: ListAnswer): Paged {
  const more = page.more === true;
  if (!prev || prev.pages <= 1 || !more || page.objects.length === 0) return { objects: page.objects, more, pages: 1 };
  // Later pages stay for the names after the new first page's last one.
  const last = page.objects[page.objects.length - 1]!.name;
  const rest = prev.objects.filter((o) => byteCompare(o.name, last) > 0);
  return { objects: [...page.objects, ...rest], more: prev.more || rest.length === 0, pages: rest.length > 0 ? prev.pages : 1 };
}

/** A next page, asked for with afterOf(prev). Names already held are not repeated. */
export function nextPage(prev: Paged, page: ListAnswer): Paged {
  const after = afterOf(prev);
  const fresh = page.objects.filter((o) => byteCompare(o.name, after) > 0);
  return { objects: [...prev.objects, ...fresh], more: page.more === true, pages: prev.pages + 1 };
}

/** What a next page is asked for after: the last name loaded. */
export function afterOf(p: Paged): string {
  return p.objects.length > 0 ? p.objects[p.objects.length - 1]!.name : '';
}
