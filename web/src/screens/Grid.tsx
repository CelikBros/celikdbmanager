import { useCallback, useEffect, useId, useState, type FormEvent } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { numberText } from '../i18n/i18n.ts';
import { isNumeric, nextSort, operatorsFor, pageRange, takesValue } from '../lib/cells.ts';
import { connectionPath, type Client } from '../lib/api.ts';
import { FEATURE, has } from '../lib/features.ts';
import type { Cell, Column, Condition, CountAnswer, Described, Feature, Operator, Order, ReadAnswer, Ref } from '../lib/wire.ts';
import { CellDetail, CellValue } from '../ui/Cells.tsx';
import { Busy, ErrorGuide } from '../ui/Guidance.tsx';

// A table or view, read page by page under the program's row limit
// (POST .../describe, .../read, .../count). A page may hold fewer rows than
// asked for while more exist (the program also limits a page's size in
// bytes): the next page starts after the rows received, never after the page
// size.

export const PAGE_SIZE = 100;

type CountState = { status: 'none' } | { status: 'busy' } | { status: 'done'; answer: CountAnswer; filtered: boolean } | { status: 'failed'; error: unknown };

export function Grid({ client, connId, relation, features }: { client: Client; connId: string; relation: Ref; features: Feature[] }) {
  const { t, lang } = useI18n();
  const [described, setDescribed] = useState<Described | null>(null);
  const [page, setPage] = useState<ReadAnswer | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<unknown>(null);
  const [sort, setSort] = useState<Order | null>(null);
  const [filter, setFilter] = useState<Condition | null>(null);
  const [offset, setOffset] = useState(0);
  const [history, setHistory] = useState<number[]>([]);
  const [count, setCount] = useState<CountState>({ status: 'none' });
  const [picked, setPicked] = useState<{ row: number; col: number } | null>(null);
  const estimate = has(features, FEATURE.countEstimate);

  // The filter being written, applied only with Apply.
  const [draftColumn, setDraftColumn] = useState('');
  const [draftOp, setDraftOp] = useState<Operator>('eq');
  const [draftValue, setDraftValue] = useState('');
  const filterId = useId();

  useEffect(() => {
    let gone = false;
    setDescribed(null);
    client
      .post<Described>(connectionPath(connId, '/describe'), relation)
      .then((d) => {
        if (gone) return;
        setDescribed(d);
        setDraftColumn(d.columns[0]?.name ?? '');
      })
      .catch(() => undefined);
    return () => {
      gone = true;
    };
  }, [client, connId, relation]);

  const read = useCallback(async () => {
    setLoading(true);
    setError(null);
    setPicked(null);
    try {
      const body: Record<string, unknown> = { relation, offset, page_size: PAGE_SIZE };
      if (sort) body.sort = [sort];
      if (filter) body.filter = [filter];
      const answer = await client.post<ReadAnswer>(connectionPath(connId, '/read'), body);
      setPage(answer);
    } catch (err) {
      setError(err);
    } finally {
      setLoading(false);
    }
  }, [client, connId, relation, offset, sort, filter]);

  useEffect(() => {
    void read();
  }, [read]);

  const countRows = useCallback(
    async (asEstimate: boolean) => {
      setCount({ status: 'busy' });
      try {
        const body: Record<string, unknown> = { relation, estimate: asEstimate };
        if (filter) body.filter = [filter];
        const answer = await client.post<CountAnswer>(connectionPath(connId, '/count'), body);
        setCount({ status: 'done', answer, filtered: filter !== null });
      } catch (err) {
        setCount({ status: 'failed', error: err });
      }
    },
    [client, connId, relation, filter],
  );

  // The engine's estimate costs nothing to ask for, where the driver says it has one.
  useEffect(() => {
    setCount({ status: 'none' });
    if (estimate && filter === null) void countRows(true);
  }, [estimate, filter, countRows]);

  const columns: Column[] = page?.columns ?? described?.columns ?? [];
  const keyColumns = new Set(described?.key ?? []);
  const draftCol = columns.find((c) => c.name === draftColumn);
  const ops = draftCol ? operatorsFor(draftCol) : [];

  const restart = () => {
    setOffset(0);
    setHistory([]);
  };

  const applyFilter = (event: FormEvent) => {
    event.preventDefault();
    if (!draftCol) return;
    const op = ops.includes(draftOp) ? draftOp : 'eq';
    setFilter({ column: draftCol.name, op, value: takesValue(op) ? draftValue : '' });
    restart();
  };

  const range = pageRange(offset, page?.rows.length ?? 0);
  const pickedCell: Cell | undefined = picked && page ? page.rows[picked.row]?.[picked.col] : undefined;
  const pickedColumn = picked ? columns[picked.col] : undefined;

  return (
    <section className="grid-view" aria-label={relation.name} data-testid="grid-view">
      <div className="view-head">
        <h2 className="view-title">
          <span className="name">{relation.name}</span>
          <span className="tree-kind">{relation.kind === 'view' ? t('kind.view') : relation.kind === 'table' ? t('kind.table') : relation.kind}</span>
        </h2>
        <div className="count" data-testid="count">
          {count.status === 'busy' && <Busy testId="count-busy">{t('grid.counting')}</Busy>}
          {count.status === 'done' && (
            <span data-testid={count.answer.estimated ? 'count-estimate' : 'count-exact'}>
              {count.answer.estimated
                ? t('grid.count.estimate', { n: numberText(count.answer.rows, lang) })
                : count.filtered
                  ? t('grid.count.exact_filtered', { n: numberText(count.answer.rows, lang) })
                  : t('grid.count.exact', { n: numberText(count.answer.rows, lang) })}
            </span>
          )}
          {count.status !== 'busy' && !(count.status === 'done' && !count.answer.estimated) && (
            <button type="button" className="btn btn-small" onClick={() => void countRows(false)} data-testid="count-exact-button">
              {filter ? t('grid.count.do_filtered') : count.status === 'done' ? t('grid.count.do_exact') : t('grid.count.do')}
            </button>
          )}
        </div>
      </div>
      {count.status === 'failed' && <ErrorGuide error={count.error} testId="count-failed" />}

      <form className="filter" onSubmit={applyFilter} aria-labelledby={filterId} data-testid="filter">
        <span id={filterId} className="filter-label">
          {t('grid.filter.label')}
        </span>
        <select aria-label={t('grid.filter.column')} value={draftColumn} onChange={(e) => setDraftColumn(e.target.value)} data-testid="filter-column">
          {columns.map((c) => (
            <option key={c.name} value={c.name}>
              {c.name}
            </option>
          ))}
        </select>
        <select aria-label={t('grid.filter.op')} value={ops.includes(draftOp) ? draftOp : 'eq'} onChange={(e) => setDraftOp(e.target.value as Operator)} data-testid="filter-op">
          {ops.map((op) => (
            <option key={op} value={op}>
              {t(`op.${op}`)}
            </option>
          ))}
        </select>
        {takesValue(ops.includes(draftOp) ? draftOp : 'eq') && (
          <input type="text" aria-label={t('grid.filter.value')} value={draftValue} onChange={(e) => setDraftValue(e.target.value)} spellCheck={false} data-testid="filter-value" />
        )}
        <button type="submit" className="btn btn-small" data-testid="filter-apply">
          {t('grid.filter.apply')}
        </button>
        {filter && (
          <>
            <span className="filter-on" data-testid="filter-on">
              {t('grid.filter.on', { column: filter.column, op: t(`op.${filter.op}`) })}
              {takesValue(filter.op) && <span className="mono"> “{filter.value}”</span>}
            </span>
            <button type="button" className="btn btn-small" onClick={() => { setFilter(null); restart(); }} data-testid="filter-clear">
              {t('grid.filter.clear')}
            </button>
          </>
        )}
      </form>

      {error !== null && (
        <ErrorGuide
          error={error}
          testId="grid-failed"
          action={
            <button type="button" className="btn" onClick={() => void read()}>
              {t('action.try_again')}
            </button>
          }
        />
      )}
      {loading && <Busy testId="grid-loading">{t('grid.loading')}</Busy>}

      {page && (
        <>
          <div className="table-wrap" tabIndex={0} role="region" aria-label={t('grid.rows_label', { name: relation.name })}>
            <table className="grid" data-testid="grid">
              <thead>
                <tr>
                  {columns.map((c, i) => {
                    const sorted = sort?.column === c.name ? (sort.descending ? 'descending' : 'ascending') : undefined;
                    return (
                      <th key={i} scope="col" aria-sort={sorted} className={isNumeric(c) ? 'num' : undefined}>
                        <button
                          type="button"
                          className="th-button"
                          onClick={() => {
                            setSort((s) => nextSort(s, c.name));
                            restart();
                          }}
                          title={t('grid.sort_hint')}
                          data-testid="sort"
                          data-column={c.name}
                        >
                          <span className="name">{c.name}</span>
                          {sorted && <span className="sort-mark">{sorted === 'ascending' ? ' ▲' : ' ▼'}</span>}
                          <span className="col-type">
                            {c.type}
                            {keyColumns.has(c.name) && ` · ${t('grid.key')}`}
                          </span>
                        </button>
                      </th>
                    );
                  })}
                </tr>
              </thead>
              <tbody>
                {page.rows.map((row, r) => (
                  <tr key={offset + r}>
                    {row.map((cell, c) => (
                      <td key={c} className={isNumeric(columns[c]) ? 'num' : undefined}>
                        <button
                          type="button"
                          className={`cell-button${picked?.row === r && picked.col === c ? ' is-picked' : ''}`}
                          onClick={() => setPicked({ row: r, col: c })}
                        >
                          <CellValue cell={cell} />
                        </button>
                      </td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {page.rows.length === 0 && <p className="muted" data-testid="grid-empty">{filter ? t('grid.empty_filtered') : t('grid.empty')}</p>}
          <div className="pager">
            <button
              type="button"
              className="btn btn-small"
              disabled={history.length === 0 || loading}
              onClick={() => {
                setOffset(history[history.length - 1] ?? 0);
                setHistory((h) => h.slice(0, -1));
              }}
              data-testid="page-prev"
            >
              {t('grid.prev')}
            </button>
            <span data-testid="page-range">
              {page.rows.length > 0
                ? t('grid.range', { from: numberText(range.from, lang), to: numberText(range.to, lang) })
                : ''}
              {page.more ? ` · ${t('grid.more')}` : page.rows.length > 0 ? ` · ${t('grid.end')}` : ''}
            </span>
            {page.size_limited === true && (
              <span className="muted" data-testid="page-size-limited">
                {t('grid.size_limited')}
              </span>
            )}
            <button
              type="button"
              className="btn btn-small"
              disabled={!page.more || loading || page.rows.length === 0}
              onClick={() => {
                setHistory((h) => [...h, offset]);
                // A page may hold fewer rows than asked while more exist (the
                // program keeps a page under a byte budget): continue from
                // the rows received.
                setOffset(typeof page.next_offset === 'number' && page.next_offset > offset ? page.next_offset : offset + page.rows.length);
              }}
              data-testid="page-next"
            >
              {t('grid.next')}
            </button>
          </div>
          {pickedCell && pickedColumn && <CellDetail column={pickedColumn} cell={pickedCell} onClose={() => setPicked(null)} />}
        </>
      )}
    </section>
  );
}
