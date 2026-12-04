import { useEffect, useRef, useState, type FocusEvent, type KeyboardEvent } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { cellView, isNumeric, sizeText } from '../lib/cells.ts';
import { gridMove, type GridPos } from '../lib/gridkeys.ts';
import type { Cell, Column, Order } from '../lib/wire.ts';
import { Shown } from './Shown.tsx';

// A cell's value is always rendered as text (ui/Shown.tsx): whatever a
// database holds is shown, never interpreted. In a grid a value stays on one
// line, its line breaks shown as marks; the cell detail shows it whole.
//
// NULL, the empty text and binary data are the screens' own labels, not
// text: each is boxed, read aloud as an image with a name of its own
// ("NULL, no value"), which no value can have, and copied as nothing (ui/copy.ts).

export function CellValue({ cell }: { cell: Cell }) {
  const { t, locale } = useI18n();
  const v = cellView(cell);
  if (v.kind === 'null') {
    return (
      <span className="cell-null" data-cell="null" data-label="" role="img" aria-label={t('cell.null.label')}>
        NULL
      </span>
    );
  }
  if (v.kind === 'binary') {
    return (
      <span className="cell-binary" data-cell="binary" data-label="" role="img" aria-label={t('cell.binary.label', { size: sizeText(v.size, locale) })}>
        {t('cell.binary', { size: sizeText(v.size, locale) })}
      </span>
    );
  }
  if (v.empty) {
    return (
      <span className="cell-empty" data-cell="empty" data-label="" role="img" aria-label={t('cell.empty.label')}>
        {t('cell.empty')}
      </span>
    );
  }
  return (
    <span className="cell-text" data-cell={v.cut ? 'cut' : 'text'}>
      <Shown text={v.text} oneLine className="cell-content" />
      {v.cut && <span className="cell-cut">{t('cell.cut')}</span>}
    </span>
  );
}

/** The full value of one cell, below a table. */
export function CellDetail({ column, cell, onClose }: { column: Column; cell: Cell; onClose: () => void }) {
  const { t, locale } = useI18n();
  const v = cellView(cell);
  const ref = useRef<HTMLElement>(null);
  // The detail opens below the table: bring it into view with each cell.
  useEffect(() => {
    ref.current?.scrollIntoView({ block: 'nearest' });
  }, [cell]);
  return (
    <section ref={ref} className="cell-detail" aria-label={t('cell.detail.label')} data-testid="cell-detail">
      <div className="cell-detail-head">
        <Shown text={column.name} oneLine className="name" />
        <Shown text={column.type} oneLine className="muted mono" />
        <button type="button" className="btn btn-small" onClick={onClose} data-testid="cell-detail-close">
          {t('action.close')}
        </button>
      </div>
      {v.kind === 'null' && <p>{t('cell.detail.null')}</p>}
      {v.kind === 'binary' && <p>{t('cell.detail.binary', { size: sizeText(v.size, locale) })}</p>}
      {v.kind === 'text' && (
        <>
          {v.empty ? (
            <p>{t('cell.detail.empty')}</p>
          ) : (
            <pre className="cell-detail-value" data-testid="cell-detail-value">
              <Shown text={v.text} />
            </pre>
          )}
          {v.cut && (
            <p className="note" data-testid="cell-detail-cut">
              {t('cell.detail.cut', { shown: sizeText(new TextEncoder().encode(v.text).length, locale), size: sizeText(v.size, locale) })}
            </p>
          )}
        </>
      )}
    </section>
  );
}

const posKey = (p: GridPos) => `${p.row},${p.col}`;

/**
 * A table of rows: one Tab stop. Inside it the arrow keys move between the
 * headers and the cells (Home, End, Page Up, Page Down and Ctrl+Home/End
 * too); Enter or Space on a cell shows its whole value below, on a header
 * sorts by it where sorting is offered; Escape closes the value.
 */
export function DataGrid({ columns, rows, label, picked, onPick, onUnpick, sort, keyColumns, testId }: {
  columns: Column[];
  rows: Cell[][];
  /** The name read aloud for the table. */
  label: string;
  picked: { row: number; col: number } | null;
  onPick: (row: number, col: number) => void;
  onUnpick: () => void;
  /** Sorting by a header, where offered. */
  sort?: { current: Order | null; onSort: (column: string) => void; hint: string };
  keyColumns?: Set<string>;
  testId?: string;
}) {
  const { t } = useI18n();
  const tableRef = useRef<HTMLTableElement>(null);
  const [active, setActive] = useState<GridPos>({ row: rows.length > 0 ? 0 : -1, col: 0 });
  // A new page or a new result keeps the active place inside what is shown.
  const at: GridPos = {
    row: Math.min(active.row, rows.length - 1),
    col: Math.max(0, Math.min(active.col, columns.length - 1)),
  };

  const focusAt = (p: GridPos) => {
    tableRef.current?.querySelector<HTMLElement>(`[data-pos="${posKey(p)}"]`)?.focus();
  };

  const onKey = (e: KeyboardEvent<HTMLTableElement>) => {
    if (e.key === 'Escape' && picked) {
      e.preventDefault();
      onUnpick();
      return;
    }
    if ((e.key === 'Enter' || e.key === ' ') && !e.altKey && !e.ctrlKey && !e.metaKey) {
      e.preventDefault();
      if (at.row >= 0) onPick(at.row, at.col);
      else if (sort && columns[at.col]) sort.onSort(columns[at.col]!.name);
      return;
    }
    const next = gridMove(at, e.key, e.ctrlKey || e.metaKey, rows.length, columns.length);
    if (!next) return;
    e.preventDefault();
    setActive(next);
    focusAt(next);
  };

  // A cell focused by the pointer becomes the active one.
  const onFocus = (e: FocusEvent<HTMLTableElement>) => {
    const pos = (e.target as HTMLElement).getAttribute('data-pos');
    if (!pos) return;
    const [row, col] = pos.split(',').map(Number) as [number, number];
    if (row !== at.row || col !== at.col) setActive({ row, col });
  };

  const tab = (p: GridPos) => (p.row === at.row && p.col === at.col ? 0 : -1);

  return (
    <div className="table-wrap" role="region" aria-label={label}>
      <table ref={tableRef} className="grid" role="grid" aria-label={label} aria-rowcount={rows.length + 1} onKeyDown={onKey} onFocus={onFocus} data-testid={testId}>
        <thead>
          <tr>
            {columns.map((c, i) => {
              const sorted = sort?.current?.column === c.name ? (sort.current.descending ? 'descending' : 'ascending') : undefined;
              const pos = { row: -1, col: i };
              const head = (
                <>
                  <Shown text={c.name} oneLine className="name" />
                  {sorted && <span className="sort-mark">{sorted === 'ascending' ? ' ▲' : ' ▼'}</span>}
                  <span className="col-type">
                    <Shown text={c.type} oneLine />
                    {keyColumns?.has(c.name) && ` · ${t('grid.key')}`}
                  </span>
                </>
              );
              return (
                <th key={i} scope="col" aria-sort={sorted} className={isNumeric(c) ? 'num' : undefined}>
                  {sort ? (
                    <button
                      type="button"
                      className="th-button"
                      tabIndex={tab(pos)}
                      data-pos={posKey(pos)}
                      onClick={() => sort.onSort(c.name)}
                      title={sort.hint}
                      data-testid="sort"
                      data-column={c.name}
                    >
                      {head}
                    </button>
                  ) : (
                    <span className="th-label" tabIndex={tab(pos)} data-pos={posKey(pos)}>
                      {head}
                    </span>
                  )}
                </th>
              );
            })}
          </tr>
        </thead>
        <tbody>
          {rows.map((row, r) => (
            <tr key={r}>
              {row.map((cell, c) => {
                const pos = { row: r, col: c };
                const isPicked = picked?.row === r && picked.col === c;
                return (
                  <td
                    key={c}
                    className={`cell${isNumeric(columns[c]) ? ' num' : ''}${isPicked ? ' is-picked' : ''}`}
                    tabIndex={tab(pos)}
                    data-pos={posKey(pos)}
                    aria-selected={isPicked}
                    onClick={() => onPick(r, c)}
                  >
                    <div className="cell-box">
                      <CellValue cell={cell} />
                    </div>
                  </td>
                );
              })}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** A read-only table of a console result, with the whole value of a cell below it. */
export function ResultTable({ columns, rows }: { columns: Column[]; rows: Cell[][] }) {
  const { t } = useI18n();
  const [picked, setPicked] = useState<{ row: number; col: number } | null>(null);
  const pickedCell = picked ? rows[picked.row]?.[picked.col] : undefined;
  const pickedColumn = picked ? columns[picked.col] : undefined;
  return (
    <>
      <DataGrid columns={columns} rows={rows} label={t('result.table')} picked={picked} onPick={(row, col) => setPicked({ row, col })} onUnpick={() => setPicked(null)} />
      {pickedCell && pickedColumn && <CellDetail column={pickedColumn} cell={pickedCell} onClose={() => setPicked(null)} />}
    </>
  );
}
