import { useEffect, useRef } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { cellView, isNumeric, sizeText } from '../lib/cells.ts';
import type { Cell, Column } from '../lib/wire.ts';

// A cell's value is always rendered as a text node: whatever a database holds
// is shown, never interpreted.

export function CellValue({ cell }: { cell: Cell }) {
  const { t, locale } = useI18n();
  const v = cellView(cell);
  if (v.kind === 'null') {
    return (
      <span className="cell-null" data-cell="null">
        NULL
      </span>
    );
  }
  if (v.kind === 'binary') {
    return (
      <span className="cell-binary" data-cell="binary">
        {t('cell.binary', { size: sizeText(v.size, locale) })}
      </span>
    );
  }
  if (v.empty) {
    return (
      <span className="cell-empty" data-cell="empty">
        {t('cell.empty')}
      </span>
    );
  }
  return (
    <span className="cell-text" data-cell={v.cut ? 'cut' : 'text'}>
      <span className="cell-content">{v.text}</span>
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
        <span className="name">{column.name}</span>
        <span className="muted mono">{column.type}</span>
        <button type="button" className="btn btn-small" onClick={onClose}>
          {t('action.close')}
        </button>
      </div>
      {v.kind === 'null' && <p>{t('cell.detail.null')}</p>}
      {v.kind === 'binary' && <p>{t('cell.detail.binary', { size: sizeText(v.size, locale) })}</p>}
      {v.kind === 'text' && (
        <>
          {v.empty ? <p>{t('cell.detail.empty')}</p> : <pre className="cell-detail-value">{v.text}</pre>}
          {v.cut && <p className="note">{t('cell.detail.cut', { size: sizeText(v.size, locale) })}</p>}
        </>
      )}
    </section>
  );
}

/** A read-only table of a console result. */
export function ResultTable({ columns, rows, onPick }: { columns: Column[]; rows: Cell[][]; onPick?: (row: number, col: number) => void }) {
  const { t } = useI18n();
  return (
    <div className="table-wrap" tabIndex={0} role="region" aria-label={t('result.table')}>
      <table className="grid">
        <thead>
          <tr>
            {columns.map((c, i) => (
              <th key={i} scope="col" className={isNumeric(c) ? 'num' : undefined}>
                <span className="name">{c.name}</span>
                <span className="col-type">{c.type}</span>
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((row, r) => (
            <tr key={r}>
              {row.map((cell, c) => (
                <td key={c} className={isNumeric(columns[c]) ? 'num' : undefined}>
                  {onPick ? (
                    <button type="button" className="cell-button" onClick={() => onPick(r, c)}>
                      <CellValue cell={cell} />
                    </button>
                  ) : (
                    <CellValue cell={cell} />
                  )}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
