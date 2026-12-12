// How a value from a database is shown. Everything here is text: a cell's
// content is never read as markup, an address or code.

import type { Cell, Column, Operator, Order, TypeClass } from './wire.ts';

export type CellView =
  | { kind: 'null' }
  | { kind: 'binary'; size: number }
  | { kind: 'text'; text: string; cut: boolean; size: number; empty: boolean };

/** NULL, bytes and text stay different; a value cut by the program's cell limit is marked. */
export function cellView(cell: Cell): CellView {
  if (cell.null) return { kind: 'null' };
  if (cell.binary) return { kind: 'binary', size: cell.size };
  return { kind: 'text', text: cell.text, cut: cell.truncated, size: cell.size, empty: cell.text === '' };
}

const NUMERIC: ReadonlySet<TypeClass> = new Set(['integer', 'decimal', 'float']);

export function isNumeric(column: Pick<Column, 'class'> | undefined): boolean {
  return column !== undefined && NUMERIC.has(column.class);
}

/** A size in bytes, in the reader's own number format: "627 B", "3.6 KB". */
export function sizeText(bytes: number, locale: string): string {
  const num = (value: number, digits: number) =>
    value.toLocaleString(locale, { minimumFractionDigits: digits, maximumFractionDigits: digits });
  if (bytes < 1024) return `${bytes} B`;
  const kb = bytes / 1024;
  if (kb < 1024) return `${num(kb, kb < 10 ? 1 : 0)} KB`;
  const mb = kb / 1024;
  if (mb < 1024) return `${num(mb, mb < 10 ? 1 : 0)} MB`;
  return `${num(mb / 1024, 2)} GB`;
}

/** Sorting by a header: none, then ascending, then descending, then none again. */
export function nextSort(current: Order | null, column: string): Order | null {
  if (!current || current.column !== column) return { column, descending: false };
  if (!current.descending) return { column, descending: true };
  return null;
}

/**
 * The conditions the filter offers for a column: the ones the program says
 * the column accepts when it says so (filters); otherwise every condition,
 * NULL tests only where the column may hold NULL, and a refusal is explained
 * as the program answers it.
 */
export function operatorsFor(column: Pick<Column, 'nullable' | 'class' | 'filters'>): Operator[] {
  if (Array.isArray(column.filters)) return column.filters.filter((op) => OPERATORS.includes(op));
  const ops: Operator[] = ['eq', 'ne', 'lt', 'le', 'gt', 'ge'];
  if (column.class !== 'binary') ops.push('contains', 'starts_with');
  if (column.nullable) ops.push('is_null', 'is_not_null');
  return ops;
}

/** Every operator this page knows, in the order the filter offers them. */
export const OPERATORS: readonly Operator[] = ['eq', 'ne', 'lt', 'le', 'gt', 'ge', 'contains', 'starts_with', 'is_null', 'is_not_null'];

/** Whether a header offers sorting by its column: unless the program says it cannot be sorted. */
export function canSort(column: Pick<Column, 'sortable'>): boolean {
  return column.sortable !== false;
}

/** Whether a condition takes a typed value. */
export function takesValue(op: Operator): boolean {
  return op !== 'is_null' && op !== 'is_not_null';
}

/**
 * Where a byte offset into a statement falls, as a line and a column (both
 * from 1). The offset is what the program reports: a count of bytes into the
 * statement's text encoded as UTF-8. The column counts the characters a
 * person sees (extended grapheme clusters: "ğ" written as g and a combining
 * breve, a CJK ideograph or an emoji count one each), not UTF-16 code units
 * and not bytes. An offset inside a character points at that character.
 * Returns null for an offset outside the text.
 */
export function lineAndColumn(text: string, byteOffset: number): { line: number; column: number } | null {
  if (byteOffset < 0) return null;
  const encoder = new TextEncoder();
  let bytes = 0;
  let line = 1;
  let column = 1;
  for (const { segment } of new Intl.Segmenter(undefined, { granularity: 'grapheme' }).segment(text)) {
    const size = encoder.encode(segment).length;
    if (byteOffset < bytes + size) return { line, column };
    bytes += size;
    if (segment === '\n' || segment === '\r\n') {
      line += 1;
      column = 1;
    } else {
      column += 1;
    }
  }
  return bytes === byteOffset ? { line, column } : null;
}

/** "1–100" style range of the rows a page shows. */
export function pageRange(offset: number, shown: number): { from: number; to: number } {
  return { from: shown === 0 ? 0 : offset + 1, to: offset + shown };
}

/** The first line of a statement, for a heading. */
export function firstLine(text: string, max = 120): string {
  const line = text.trim().split(/\r?\n/, 1)[0] ?? '';
  return [...line].length > max ? `${[...line].slice(0, max).join('')}…` : line;
}
