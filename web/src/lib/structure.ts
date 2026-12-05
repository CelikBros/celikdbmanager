// An object's structure as the program answers it in parts
// (internal/engine/structure.go; POST .../kinds, .../outline, .../facts,
// .../section): the groups of a container with their counts, the sections an
// object has, what is known of it as a whole, and the pages of one section.
//
// What a screen shows comes from the connected engine's driver: the sections,
// their columns, their own words and the titles of the driver's own sections,
// columns, facts and kinds are the driver's (its texts by key); the shared ones
// (sections, columns, words, facts and notes the contract fixes) have the
// screens' own titles. Nothing here names an engine or compares an engine's
// identifier: a section exists on the screen only where the outline names it
// and the driver declares it.

import { catalogues, numberText, type TextKey } from '../i18n/i18n.ts';
import { sizeText } from './cells.ts';
import { plainMarked } from './marks.ts';
import type { Lang } from './look.ts';
import type { CellKind, ColumnKey, DbObject, Driver, Fact, KindsAnswer, OutlineAnswer, Ref, SectionAnswer, SectionCell, SectionColumn, SectionInfo, SectionRow } from './wire.ts';

/** The feature every structure read needs; the sections are features of their own. */
export const STRUCTURE_READ = 'structure.read';

/** The kinds the core itself knows: their titles are the screens' own. */
export const SHARED_KINDS: readonly string[] = ['database', 'schema', 'table', 'view', 'sequence', 'function', 'procedure'];

/** The texts a structure screen needs: the screens' own (t) and the drivers' (dt). */
export interface Texts {
  t: (key: TextKey, vars?: Record<string, string | number>) => string;
  dt: (key: string) => string;
  lang: Lang;
  locale: string;
}

/** Whether the screens have a text of this key. */
export function isTextKey(key: string): key is TextKey {
  return Object.prototype.hasOwnProperty.call(catalogues.en, key);
}

/** A key said in words when no text exists for it: its last part, "x:row_level" or "x.note.row_level" becoming "row level". */
export function keyWords(key: string): string {
  const last = key.split(/[:.]/).at(-1) ?? key;
  return last.replace(/_/g, ' ');
}

function own(dt: Texts['dt'], key: string, fallback: string): string {
  if (key === '') return fallback;
  const text = dt(key);
  return text === key ? fallback : text;
}

/** The screens' own text of key, or the words of the last part when there is none. */
function shared(t: Texts['t'], key: string, words: string): string {
  return isTextKey(key) ? t(key) : words;
}

/** The section a driver declares under this feature, if it does. */
export function sectionInfo(driver: Driver | null | undefined, id: string): SectionInfo | null {
  return driver?.sections?.find((s) => s.id === id) ?? null;
}

/** A section's title: the driver's text for its own section, the screens' own for a shared one. */
export function sectionTitle(info: SectionInfo, x: Texts): string {
  return info.title !== '' ? own(x.dt, info.title, keyWords(info.id)) : shared(x.t, `section.${info.id}`, keyWords(info.id));
}

/** A section column's title: the driver's text for its own column, the screens' own for a shared one. */
export function columnTitle(col: SectionColumn, x: Texts): string {
  return col.title !== '' ? own(x.dt, col.title, keyWords(col.key)) : shared(x.t, `scol.${col.key}`, keyWords(col.key));
}

/** A word cell's text: the driver's own word by its text, a shared word by the screens' own. */
export function wordText(col: SectionColumn | null, word: string, x: Texts): string {
  const mine = col?.words.find((w) => w.word === word);
  if (mine) return own(x.dt, mine.title, keyWords(word));
  return shared(x.t, `word.${word}`, keyWords(word));
}

/** A fact's title: the driver's text for its own fact, the screens' own for a shared one. */
export function factTitle(f: Pick<Fact, 'key' | 'title'>, x: Texts): string {
  return f.title !== '' ? own(x.dt, f.title, keyWords(f.key)) : shared(x.t, `fact.${f.key}`, keyWords(f.key));
}

/** Why a fact has no value, in words: a shared note by the screens' own text, the driver's by its. */
export function noteText(note: string, x: Texts): string {
  if (note === '') return '';
  if (isTextKey(`note.${note}`)) return x.t(`note.${note}` as TextKey);
  return own(x.dt, note, keyWords(note));
}

/** The title of a kind's group in the tree ("Tables"): the screens' own for a shared kind, the driver's for its own. */
export function groupTitle(kind: string, driver: Driver | null | undefined, x: Texts): string {
  if (SHARED_KINDS.includes(kind) && isTextKey(`group.${kind}`)) return x.t(`group.${kind}` as TextKey);
  const mine = driver?.own_kinds?.find((k) => k.kind === kind);
  const words = keyWords(kind);
  const fallback = words.charAt(0).toLocaleUpperCase(x.locale) + words.slice(1);
  return mine ? own(x.dt, mine.group, fallback) : fallback;
}

/** The name of one object of a kind ("table"): the screens' own for a shared kind, the driver's for its own. */
export function kindTitle(kind: string, driver: Driver | null | undefined, x: Texts): string {
  if (SHARED_KINDS.includes(kind) && isTextKey(`kind.${kind}`)) return x.t(`kind.${kind}` as TextKey);
  const mine = driver?.own_kinds?.find((k) => k.kind === kind);
  return mine ? own(x.dt, mine.title, keyWords(kind)) : keyWords(kind);
}

/** One group of a container in the tree: its kind, its count, and the listed objects of it. */
export interface Group {
  kind: string;
  /** How many objects of the kind the container holds; null when only the listing says (no count was answered). */
  count: number | null;
  objects: DbObject[];
}

/**
 * The groups of a container: those the kinds answer names, in its order and
 * with its counts (0 included), each with the listed objects of its kind;
 * then, for a listing that holds a kind the answer did not name (an answer
 * cut short, or none), a group of it with no count. Without a kinds answer the
 * groups come from the listing alone, in the order given.
 */
export function groupsOf(kinds: KindsAnswer | null, objects: DbObject[], order: (a: string, b: string) => number = () => 0): Group[] {
  const named = kinds?.kinds ?? [];
  const out: Group[] = named.map((k) => ({ kind: k.kind, count: k.count, objects: objects.filter((o) => o.kind === k.kind) }));
  const known = new Set(named.map((k) => k.kind));
  const rest = [...new Set(objects.map((o) => o.kind))].filter((k) => !known.has(k)).sort(order);
  for (const kind of rest) out.push({ kind, count: null, objects: objects.filter((o) => o.kind === kind) });
  return out;
}

/** One tab of an object's document from its outline: the section, its declaration, and its count (null: not counted). */
export interface SectionTab {
  info: SectionInfo;
  count: number | null;
}

/**
 * The section tabs of an object: the sections the outline names, in its order
 * (the driver's), that the driver declares. A section the outline does not
 * name has no tab; one the driver does not declare cannot be drawn and has
 * none either.
 */
export function sectionTabs(outline: OutlineAnswer | null, driver: Driver | null | undefined): SectionTab[] {
  if (!outline) return [];
  const out: SectionTab[] = [];
  for (const p of outline.parts) {
    const info = sectionInfo(driver, p.section);
    if (info && !out.some((x) => x.info.id === info.id)) out.push({ info, count: p.count });
  }
  return out;
}

/** The pages of a section read so far. */
export interface SectionPages {
  rows: SectionRow[];
  more: boolean;
  /** How many pages were read: a section paged further is not read again by itself. */
  pages: number;
}

/** The first page of a section. */
export function firstSectionPage(answer: SectionAnswer): SectionPages {
  return { rows: answer.rows, more: answer.more, pages: 1 };
}

/** The next page joined to those read: rows already held (by key) are not shown twice. */
export function nextSectionPage(held: SectionPages, answer: SectionAnswer): SectionPages {
  const keys = new Set(held.rows.map((r) => r.key));
  return { rows: [...held.rows, ...answer.rows.filter((r) => !keys.has(r.key))], more: answer.more, pages: held.pages + 1 };
}

/** Where the next page starts: after the last row's key. */
export function afterKey(held: SectionPages): string {
  return held.rows.at(-1)?.key ?? '';
}

/** A ref cell said as a place and a name: "public.orders". */
export function refText(ref: Ref): string {
  return [...ref.path.slice(1), ref.name].join('.');
}

/**
 * A cell as one line of plain text, as the screens say it (the grid draws the
 * marks and the NULL itself; this is for a title, a copy and the tests). A
 * cut text keeps its beginning; a cut list of names says so in the screen's
 * own words where it is drawn.
 */
export function cellPlain(kind: CellKind, cell: SectionCell | undefined, col: SectionColumn | null, x: Texts): string {
  if (!cell || cell.null) return 'NULL';
  switch (kind) {
    case 'flag':
      return cell.flag ? x.t('cols.yes') : x.t('cols.no');
    case 'number':
      return cell.text ? numberText(Number(cell.text), x.lang) : '';
    case 'bytes':
      return cell.text ? sizeText(Number(cell.text), x.locale) : '';
    case 'names':
      return (cell.names ?? []).join(', ');
    case 'ref':
      return cell.ref ? refText(cell.ref) : '';
    case 'word':
      return wordText(col, cell.text ?? '', x);
    case 'time':
      return cell.text ? timeText(cell.text, x.locale) : '';
    default:
      return cell.text ?? '';
  }
}

/** An instant in the reader's own date and time format. */
export function timeText(rfc3339: string, locale: string): string {
  const d = new Date(rfc3339);
  if (Number.isNaN(d.getTime())) return rfc3339;
  return d.toLocaleString(locale, { year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });
}

/** Whether a cell was cut: its text, or its list of names. */
export function cellCut(cell: SectionCell | undefined): boolean {
  return cell !== undefined && (cell.cut === true || cell.names_cut === true);
}

/** The tab of a section in an object's document. */
export const sectionTabId = (id: string): string => `sec:${id}`;

/**
 * The tabs of an object's document, in order: Columns for a table or a view,
 * a tab for each section its outline names, Data for a table or a view, and
 * Properties where the session reads structure.
 */
export function docTabIds(relation: boolean, sections: SectionTab[], structured: boolean): string[] {
  return [...(relation ? ['columns'] : []), ...sections.map((s) => sectionTabId(s.info.id)), ...(relation ? ['data'] : []), ...(structured ? ['properties'] : [])];
}

/** The tab a request from the tree names ('columns', 'data', 'properties' or a section's feature). */
export function askedTab(want: string): string {
  return want === 'columns' || want === 'data' || want === 'properties' ? want : sectionTabId(want);
}

/**
 * A key a column takes part in: its short mark, and the whole of it in words
 * as plain text for a title and a reader, its names with their hidden
 * characters named (lib/marks.ts).
 */
export function keyMark(k: ColumnKey, x: Texts): { short: string; long: string; kind: 'primary' | 'unique' | 'foreign' } {
  const name = plainMarked(k.constraint);
  if (k.kind === 'primary') return { kind: 'primary', short: x.t('cols.key.primary'), long: x.t('cols.key.primary_long', { name }) };
  if (k.kind === 'unique') return { kind: 'unique', short: x.t('cols.key.unique'), long: x.t('cols.key.unique_long', { name }) };
  const target = k.target ? plainMarked(`${refText(k.target)}${k.target_column ? `.${k.target_column}` : ''}`) : '';
  return { kind: 'foreign', short: x.t('cols.key.foreign'), long: x.t('cols.key.foreign_long', { name, target }) };
}
