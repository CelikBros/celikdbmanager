import { useCallback, useEffect, useId, useRef, useState, type FormEvent } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { numberText } from '../i18n/i18n.ts';
import { nextSort, operatorsFor, pageRange, takesValue } from '../lib/cells.ts';
import { connectionPath, type Client } from '../lib/api.ts';
import { tooManyAnswers } from '../lib/busy.ts';
import { FEATURE, has } from '../lib/features.ts';
import { keyOf, Latest, shownFor, type Outcome } from '../lib/latest.ts';
import { plainMarked } from '../lib/marks.ts';
import type { Cell, Column, Condition, CountAnswer, Described, Feature, Operator, Order, ReadAnswer, Ref } from '../lib/wire.ts';
import { CellDetail, DataGrid } from '../ui/Cells.tsx';
import { Busy, ErrorGuide } from '../ui/Guidance.tsx';
import { Say, Shown } from '../ui/Shown.tsx';

// A table or view, read page by page under the program's row limit
// (POST .../describe, .../read, .../count). A page may hold fewer rows than
// asked for while more exist (the program also limits a page's size in
// bytes): the next page starts after the rows received, never after the page
// size.
//
// Every answer is tied to the question it was asked for (lib/latest.ts): the
// rows shown are always those of the page, sort and filter the screen names,
// and an earlier question's rows, count or failure are never shown under a
// later question's label. While a page is read, or when its read failed, no
// rows are shown.

export const PAGE_SIZE = 100;

type CountState = { status: 'none' } | { status: 'busy' } | { status: 'done'; answer: CountAnswer; filtered: boolean } | { status: 'failed'; error: unknown };

export function Grid({ client, connId, relation, features }: { client: Client; connId: string; relation: Ref; features: Feature[] }) {
  const { t, lang } = useI18n();
  const [described, setDescribed] = useState<Described | null>(null);
  // A failed description is shown as the error it is: without it the filter
  // and the key columns are missing, and the screen says why.
  const [describeError, setDescribeError] = useState<unknown>(null);
  const [describeRound, setDescribeRound] = useState(0);
  const [sort, setSort] = useState<Order | null>(null);
  const [filter, setFilter] = useState<Condition | null>(null);
  const [offset, setOffset] = useState(0);
  const [history, setHistory] = useState<number[]>([]);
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
    setDescribeError(null);
    client
      .post<Described>(connectionPath(connId, '/describe'), relation)
      .then((d) => {
        if (gone) return;
        setDescribed(d);
        setDraftColumn(d.columns[0]?.name ?? '');
      })
      .catch((err: unknown) => {
        if (!gone) setDescribeError(err);
      });
    return () => {
      gone = true;
    };
  }, [client, connId, relation, describeRound]);

  // --- the page ------------------------------------------------------------
  const reads = useRef(new Latest());
  const [kept, setKept] = useState<Outcome<ReadAnswer> | null>(null);
  const [asking, setAsking] = useState<string | null>(null);
  const pageKey = keyOf({ offset, sort, filter });

  const read = useCallback(async () => {
    const key = keyOf({ offset, sort, filter });
    setAsking(key);
    setPicked(null);
    const body: Record<string, unknown> = { relation, offset, page_size: PAGE_SIZE };
    if (sort) body.sort = [sort];
    if (filter) body.filter = [filter];
    const out = await reads.current.ask(key, () => client.post<ReadAnswer>(connectionPath(connId, '/read'), body));
    if (out === null) return; // a later question was asked
    setKept(out);
    setAsking(null);
  }, [client, connId, relation, offset, sort, filter]);

  useEffect(() => {
    void read();
  }, [read]);

  const shown = shownFor(kept, pageKey);
  const page = shown?.ok ? shown.value : null;
  const error = shown && !shown.ok ? shown.error : null;
  const loading = asking === pageKey;

  // --- the count -------------------------------------------------------------
  const counts = useRef(new Latest());
  const [count, setCount] = useState<{ key: string; state: CountState } | null>(null);
  const countKey = keyOf(filter);

  /** own: the estimate the page asks for by itself; refused because the program is busy, it says nothing, and Count rows stays. */
  const countRows = useCallback(
    async (asEstimate: boolean, own = false) => {
      const key = keyOf(filter);
      setCount({ key, state: { status: 'busy' } });
      const body: Record<string, unknown> = { relation, estimate: asEstimate };
      if (filter) body.filter = [filter];
      const out = await counts.current.ask(key, () => client.post<CountAnswer>(connectionPath(connId, '/count'), body));
      if (out === null) return;
      if (own && !out.ok && tooManyAnswers(out.error)) {
        setCount(null);
        return;
      }
      setCount({ key, state: out.ok ? { status: 'done', answer: out.value, filtered: filter !== null } : { status: 'failed', error: out.error } });
    },
    [client, connId, relation, filter],
  );

  // The engine's estimate costs nothing to ask for, where the driver says it
  // has one. Another filter forgets the count of the earlier one.
  useEffect(() => {
    counts.current.drop();
    setCount(null);
    if (estimate && filter === null) void countRows(true, true);
  }, [estimate, filter, countRows]);

  const countNow: CountState = count && count.key === countKey ? count.state : { status: 'none' };

  // --- the screen ------------------------------------------------------------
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

  // The table opened while the program was busy: its description and its
  // first page are refused alike, and said once, with one Try again for both.
  const bothBusy = tooManyAnswers(describeError) && tooManyAnswers(error);

  const range = pageRange(offset, page?.rows.length ?? 0);
  const pickedCell: Cell | undefined = picked && page ? page.rows[picked.row]?.[picked.col] : undefined;
  const pickedColumn = picked ? columns[picked.col] : undefined;
  const prevOff = history.length === 0 || loading;
  const nextOff = !page || !page.more || loading || page.rows.length === 0;

  return (
    <section className="grid-view" aria-label={plainMarked(relation.name)} data-testid="grid-view">
      <div className="view-head">
        <h2 className="view-title" data-testid="grid-title">
          <Shown text={relation.name} className="name" />
          <span className="tree-kind">{relation.kind === 'view' ? t('kind.view') : relation.kind === 'table' ? t('kind.table') : <Shown text={relation.kind} oneLine />}</span>
        </h2>
        <div className="count" data-testid="count">
          {countNow.status === 'busy' && <Busy testId="count-busy">{t('grid.counting')}</Busy>}
          {countNow.status === 'done' && (
            <span data-testid={countNow.answer.estimated ? 'count-estimate' : 'count-exact'}>
              {countNow.answer.estimated
                ? t('grid.count.estimate', { n: numberText(countNow.answer.rows, lang) })
                : countNow.filtered
                  ? t('grid.count.exact_filtered', { n: numberText(countNow.answer.rows, lang) })
                  : t('grid.count.exact', { n: numberText(countNow.answer.rows, lang) })}
            </span>
          )}
          {countNow.status !== 'busy' && !(countNow.status === 'done' && !countNow.answer.estimated) && (
            <button type="button" className="btn btn-small" onClick={() => void countRows(false)} data-testid="count-exact-button">
              {filter ? t('grid.count.do_filtered') : countNow.status === 'done' ? t('grid.count.do_exact') : t('grid.count.do')}
            </button>
          )}
        </div>
      </div>
      {countNow.status === 'failed' && <ErrorGuide error={countNow.error} testId="count-failed" />}
      {describeError !== null && (
        <ErrorGuide
          error={describeError}
          testId="describe-failed"
          action={
            <button
              type="button"
              className="btn"
              onClick={() => {
                setDescribeRound((n) => n + 1);
                if (bothBusy) void read();
              }}
            >
              {t('action.try_again')}
            </button>
          }
        />
      )}

      <form className="filter" onSubmit={applyFilter} aria-labelledby={filterId} data-testid="filter">
        <span id={filterId} className="filter-label">
          {t('grid.filter.label')}
        </span>
        <select aria-label={t('grid.filter.column')} value={draftColumn} onChange={(e) => setDraftColumn(e.target.value)} data-testid="filter-column">
          {columns.map((c) => (
            <option key={c.name} value={c.name}>
              {plainMarked(c.name)}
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
              <Say k="grid.filter.on" data={{ column: filter.column }} vars={{ op: t(`op.${filter.op}`) }} />
              {takesValue(filter.op) && (
                <span className="mono">
                  {' “'}
                  <Shown text={filter.value} oneLine />
                  {'”'}
                </span>
              )}
            </span>
            <button type="button" className="btn btn-small" onClick={() => { setFilter(null); restart(); }} data-testid="filter-clear">
              {t('grid.filter.clear')}
            </button>
          </>
        )}
      </form>

      {error !== null && !bothBusy && (
        <ErrorGuide
          error={error}
          testId="grid-failed"
          action={
            <button type="button" className="btn" onClick={() => void read()}>
              {t('action.try_again')}
            </button>
          }
        >
          <p className="small">{t('grid.failed_no_rows')}</p>
        </ErrorGuide>
      )}
      {loading && <Busy testId="grid-loading">{t('grid.loading')}</Busy>}

      {/* While a page is read the headers stay (and keep the focus of a
          person sorting by keyboard); the rows come with the answer. */}
      {(page || (loading && columns.length > 0)) && (
        <>
          <DataGrid
            columns={columns}
            rows={page?.rows ?? []}
            label={t('grid.rows_label', { name: plainMarked(relation.name) })}
            picked={picked}
            onPick={(row, col) => setPicked({ row, col })}
            onUnpick={() => setPicked(null)}
            sort={{
              current: sort,
              hint: t('grid.sort_hint'),
              onSort: (column) => {
                setSort((s) => nextSort(s, column));
                restart();
              },
            }}
            keyColumns={keyColumns}
            testId="grid"
          />
          {page && page.rows.length === 0 && <p className="muted" data-testid="grid-empty">{filter ? t('grid.empty_filtered') : t('grid.empty')}</p>}
        </>
      )}
      {(page || loading) && (
        <div className="pager">
          <button
            type="button"
            className="btn btn-small"
            aria-disabled={prevOff}
            onClick={() => {
              if (prevOff) return;
              setOffset(history[history.length - 1] ?? 0);
              setHistory((h) => h.slice(0, -1));
            }}
            data-testid="page-prev"
          >
            {t('grid.prev')}
          </button>
          <span data-testid="page-range">
            {page && page.rows.length > 0 ? t('grid.range', { from: numberText(range.from, lang), to: numberText(range.to, lang) }) : ''}
            {page ? (page.more ? ` · ${t('grid.more')}` : page.rows.length > 0 ? ` · ${t('grid.end')}` : '') : ''}
          </span>
          {page?.size_limited === true && (
            <span className="muted" data-testid="page-size-limited">
              {t('grid.size_limited')}
            </span>
          )}
          <button
            type="button"
            className="btn btn-small"
            aria-disabled={nextOff}
            onClick={() => {
              if (nextOff || !page) return;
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
      )}
      {pickedCell && pickedColumn && <CellDetail column={pickedColumn} cell={pickedCell} onClose={() => setPicked(null)} />}
    </section>
  );
}
