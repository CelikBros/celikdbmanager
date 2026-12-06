import { useCallback, useEffect, useId, useRef, useState, type FormEvent } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { numberText } from '../i18n/i18n.ts';
import { canSort, nextSort, operatorsFor, pageRange, takesValue } from '../lib/cells.ts';
import { connectionPath, type Client } from '../lib/api.ts';
import { tooManyAnswers } from '../lib/busy.ts';
import { gateOf, refusedBy, withToken, type CautionState } from '../lib/caution.ts';
import { FEATURE, has } from '../lib/features.ts';
import { keyOf, Latest, shownFor, type Outcome } from '../lib/latest.ts';
import { PAGE_SIZE, PAGE_SIZES, READ_SECONDS } from '../lib/limits.ts';
import { plainMarked } from '../lib/marks.ts';
import type { Caution, Cell, Column, Condition, CountAnswer, Described, Feature, Operator, Order, ReadAnswer, Ref } from '../lib/wire.ts';
import { CellDetail, DataGrid } from '../ui/Cells.tsx';
import { Busy, ErrorGuide } from '../ui/Guidance.tsx';
import { Icon } from '../ui/Icon.tsx';
import { Shown } from '../ui/Shown.tsx';
import { CautionView } from './CautionView.tsx';
import { useGridEditing } from './GridEditing.tsx';

// The Data tab of a table or view: its rows read page by page under the
// program's row limit (POST .../read, .../count). A page may hold fewer rows
// than asked for while more exist (the program also limits a page's size in
// bytes): the next page starts after the rows received, never after the page
// size. Conditions (joined with "and") and the sort are the program's: the
// screen offers on each column only what the program says the column accepts,
// and everything when it does not say, a refusal then explained.
//
// Every answer is tied to the question it was asked for (lib/latest.ts): the
// rows shown are always those of the page, sort and conditions the screen
// names, and an earlier question's rows, count or failure are never shown
// under a later question's label. While a page is read, or when its read
// failed, no rows are shown.
//
// Where the relation has a caution (lib/caution.ts), no row is read until the
// person accepts it: the tab shows the caution in place of the rows, and every
// read and exact count then carries its token. A refusal of that token (the
// caution changed) takes the rows and the count away and asks again. The
// engine's estimate reads no rows and is asked either way.

type CountState = { status: 'none' } | { status: 'busy' } | { status: 'done'; answer: CountAnswer; filtered: boolean } | { status: 'failed'; error: unknown };

export function Grid({ client, connId, relation, features, described, describeError, onRetryDescribe, onEstimate, caution, onAccept, onRefused }: {
  client: Client;
  connId: string;
  relation: Ref;
  features: Feature[];
  described: Described | null;
  describeError: unknown;
  onRetryDescribe: () => void;
  /** The engine's estimate of the rows, for the document's heading. */
  onEstimate: (rows: number | null) => void;
  /** The document's caution: whether rows may be read, and with which token. */
  caution: CautionState;
  onAccept: () => void;
  /** A read or count was refused with caution; sent is the token it carried. */
  onRefused: (caution: Caution, sent: string) => void;
}) {
  const { t, lang } = useI18n();
  const [sort, setSort] = useState<Order | null>(null);
  const [filters, setFilters] = useState<Condition[]>([]);
  const [pageSize, setPageSize] = useState(PAGE_SIZE);
  const [offset, setOffset] = useState(0);
  const [history, setHistory] = useState<number[]>([]);
  const [picked, setPicked] = useState<{ row: number; col: number } | null>(null);
  const estimate = has(features, FEATURE.countEstimate);
  const { allowed, acknowledged } = gateOf(caution);

  // The condition being written, added only with Apply.
  const [adding, setAdding] = useState(false);
  const [draftColumn, setDraftColumn] = useState('');
  const [draftOp, setDraftOp] = useState<Operator>('eq');
  const [draftValue, setDraftValue] = useState('');
  const filterId = useId();

  // --- the page ------------------------------------------------------------
  const reads = useRef(new Latest());
  const [kept, setKept] = useState<Outcome<ReadAnswer> | null>(null);
  const [took, setTook] = useState<{ key: string; ms: number } | null>(null);
  const [asking, setAsking] = useState<string | null>(null);
  const pageKey = keyOf({ offset, sort, filters, pageSize, acknowledged });

  // Asked only while rows are allowed: by the effect below, and by the
  // buttons, which are shown only then. The answer, for a change that reads
  // the page again (screens/GridEditing.tsx).
  const read = useCallback(async (): Promise<ReadAnswer | null> => {
    const key = keyOf({ offset, sort, filters, pageSize, acknowledged });
    setAsking(key);
    setPicked(null);
    const body: Record<string, unknown> = { relation, offset, page_size: pageSize };
    if (sort) body.sort = [sort];
    if (filters.length > 0) body.filter = filters;
    const began = performance.now();
    const out = await reads.current.ask(key, () => client.post<ReadAnswer>(connectionPath(connId, '/read'), withToken(body, { allowed, acknowledged })));
    if (out === null) return null; // a later question was asked
    const refused = out.ok ? null : refusedBy(out.error);
    if (refused) {
      // The document asks again: the gate closes, and the effect below takes
      // the rows away.
      onRefused(refused, acknowledged);
      return null;
    }
    setKept(out);
    setTook({ key, ms: Math.round(performance.now() - began) });
    setAsking(null);
    return out.ok ? out.value : null;
  }, [client, connId, relation, offset, sort, filters, pageSize, allowed, acknowledged, onRefused]);

  // Rows not allowed (a caution asked) are taken away, and any read under
  // way is dropped; so is the heading's figure, which may have been counted
  // under the earlier acceptance (an estimate asked again replaces it).
  // Allowed, or with another token, the rows are read again.
  useEffect(() => {
    if (!allowed) {
      reads.current.drop();
      setKept(null);
      setAsking(null);
      setPicked(null);
      onEstimate(null);
      return;
    }
    void read();
  }, [read, allowed, onEstimate]);

  const shown = shownFor(kept, pageKey);
  const page = shown?.ok ? shown.value : null;
  const error = shown && !shown.ok ? shown.error : null;
  const loading = asking === pageKey;

  // --- the count -------------------------------------------------------------
  const counts = useRef(new Latest());
  const [count, setCount] = useState<{ key: string; state: CountState } | null>(null);
  const countKey = keyOf({ filters, acknowledged });

  /**
   * own: the estimate the page asks for by itself; failed, it says nothing,
   * and Count rows stays. An exact count waits for the caution to be
   * accepted (its button is shown only then); the estimate does not.
   */
  const countRows = useCallback(
    async (asEstimate: boolean, own = false) => {
      const key = keyOf({ filters, acknowledged });
      setCount({ key, state: { status: 'busy' } });
      const body: Record<string, unknown> = { relation, estimate: asEstimate };
      if (filters.length > 0) body.filter = filters;
      const out = await counts.current.ask(key, () => client.post<CountAnswer>(connectionPath(connId, '/count'), withToken(body, { allowed, acknowledged })));
      if (out === null) return;
      // Refused with caution: the document asks again (the person's count
      // with the rows; the page's own estimate changes nothing while the
      // caution is asked).
      const refused = out.ok ? null : refusedBy(out.error);
      if (refused) onRefused(refused, acknowledged);
      // The estimate the page asked by itself and that failed says nothing,
      // and Count the rows stays: the rows' own failure (refused because the
      // program is busy, a lock another session holds) is said once, where
      // the rows would be, with its Try again; a count the person asks for
      // says why it failed.
      if (refused || (own && !out.ok)) {
        setCount(null);
        return;
      }
      setCount({ key, state: out.ok ? { status: 'done', answer: out.value, filtered: filters.length > 0 } : { status: 'failed', error: out.error } });
    },
    [client, connId, relation, filters, allowed, acknowledged, onRefused],
  );

  // The engine's estimate costs nothing to ask for, where the driver says it
  // has one. Other conditions forget the count of the earlier ones.
  useEffect(() => {
    counts.current.drop();
    setCount(null);
    if (estimate && filters.length === 0) void countRows(true, true);
  }, [estimate, filters, countRows]);

  const countNow: CountState = count && count.key === countKey ? count.state : { status: 'none' };
  useEffect(() => {
    if (countNow.status === 'done' && !countNow.filtered) onEstimate(countNow.answer.rows);
  }, [countNow, onEstimate]);

  // --- changing rows, where offered ------------------------------------------
  const viewRef = useRef<HTMLElement>(null);
  const editing = useGridEditing({
    client,
    connId,
    relation,
    described,
    page,
    pageKey,
    valueShown: (at) => picked !== null && picked.row === at.row && picked.col === at.col,
    unpick: () => setPicked(null),
    read,
    onChanged: () => {
      counts.current.drop();
      setCount(null);
      if (estimate && filters.length === 0) void countRows(true, true);
    },
    viewRef,
  });

  // --- the screen ------------------------------------------------------------
  const columns: Column[] = page?.columns ?? described?.columns ?? [];
  const keyColumns = new Set(described?.key ?? []);
  // Only columns that accept a condition are offered for one.
  const filterable = columns.filter((c) => operatorsFor(c).length > 0);
  const draftCol = filterable.find((c) => c.name === draftColumn) ?? filterable[0];
  const ops = draftCol ? operatorsFor(draftCol) : [];
  const op = ops.includes(draftOp) ? draftOp : (ops[0] ?? 'eq');

  const restart = () => {
    setOffset(0);
    setHistory([]);
  };

  const addFilter = (event: FormEvent) => {
    event.preventDefault();
    if (!draftCol) return;
    setFilters((f) => [...f, { column: draftCol.name, op, value: takesValue(op) ? draftValue : '' }]);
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
  const tookMs = took && took.key === pageKey && page ? took.ms : null;
  const filtered = new Set(filters.map((f) => f.column));

  const goPrev = () => {
    if (prevOff) return;
    setOffset(history[history.length - 1] ?? 0);
    setHistory((h) => h.slice(0, -1));
  };
  const goNext = () => {
    if (nextOff || !page) return;
    setHistory((h) => [...h, offset]);
    // A page may hold fewer rows than asked while more exist (the program
    // keeps a page under a byte budget): continue from the rows received.
    setOffset(typeof page.next_offset === 'number' && page.next_offset > offset ? page.next_offset : offset + page.rows.length);
  };

  const countWords = (() => {
    if (countNow.status !== 'done') return null;
    const n = numberText(countNow.answer.rows, lang);
    if (countNow.answer.estimated) return t('grid.count.estimate', { n });
    return countNow.filtered ? t('grid.count.exact_filtered', { n }) : t('grid.count.exact', { n });
  })();
  const countText =
    countWords === null ? null : <span data-testid={countNow.status === 'done' && countNow.answer.estimated ? 'count-estimate' : 'count-exact'}>{countWords}</span>;

  // A caution asked, or the description still awaited: no row is read, and
  // the caution (or the wait) stands where the rows would.
  if (!allowed) {
    return (
      <section className="grid-view" aria-label={plainMarked(relation.name)} data-testid="grid-view">
        {caution.kind === 'asked' ? (
          <CautionView caution={caution.caution} changed={caution.changed} onAccept={onAccept} />
        ) : (
          <Busy testId="grid-loading">{t('grid.loading')}</Busy>
        )}
      </section>
    );
  }

  return (
    <section ref={viewRef} className="grid-view" aria-label={plainMarked(relation.name)} data-testid="grid-view">
      <div className="tb" role="toolbar" aria-label={t('grid.toolbar')}>
        <button type="button" className="btn btn-icon" aria-disabled={prevOff} onClick={goPrev} title={t('grid.prev')} aria-label={t('grid.prev')} data-testid="page-prev">
          <Icon name="prev" />
          <span className="tl">{t('grid.prev')}</span>
        </button>
        <span className="range" data-testid="page-range">
          {page && page.rows.length > 0 ? t('grid.range', { from: numberText(range.from, lang), to: numberText(range.to, lang) }) : ''}
          {page ? (page.more ? ` · ${t('grid.more')}` : page.rows.length > 0 ? ` · ${t('grid.end')}` : '') : ''}
        </span>
        <button type="button" className="btn btn-icon" aria-disabled={nextOff} onClick={goNext} title={t('grid.next')} aria-label={t('grid.next')} data-testid="page-next">
          <Icon name="next" />
          <span className="tl">{t('grid.next')}</span>
        </button>
        <span className="sep" />
        <button type="button" className="btn btn-icon" onClick={() => void read()} title={t('grid.refresh')} aria-label={t('grid.refresh')} data-testid="grid-refresh">
          <Icon name="refresh" />
          <span className="tl">{t('grid.refresh')}</span>
        </button>
        <button
          type="button"
          className={`btn btn-icon${adding ? ' on' : ''}`}
          aria-pressed={adding}
          onClick={() => setAdding((a) => !a)}
          title={t('grid.filter.add')}
          aria-label={t('grid.filter.add')}
          data-testid="filter-toggle"
        >
          <Icon name="filter" />
          <span className="tl">{t('grid.filter.add')}</span>
        </button>
        {editing.toolbar}
        <div className="right">
          <span className="count" data-testid="count">
            {countNow.status === 'busy' && <Busy testId="count-busy">{t('grid.counting')}</Busy>}
            {countText}
            {countNow.status !== 'busy' && !(countNow.status === 'done' && !countNow.answer.estimated) && (
              <button type="button" className="btn btn-line" onClick={() => void countRows(false)} data-testid="count-exact-button">
                {filters.length > 0 ? t('grid.count.do_filtered') : countNow.status === 'done' ? t('grid.count.do_exact') : t('grid.count.do')}
              </button>
            )}
          </span>
          <label className="lbl" htmlFor={`${filterId}-size`}>
            {t('grid.page_size')}
          </label>
          <select
            id={`${filterId}-size`}
            value={pageSize}
            onChange={(e) => {
              setPageSize(Number(e.target.value));
              restart();
            }}
            data-testid="page-size"
          >
            {PAGE_SIZES.map((n) => (
              <option key={n} value={n}>
                {numberText(n, lang)}
              </option>
            ))}
          </select>
        </div>
      </div>

      {(filters.length !== 0 || sort || adding) && (
        <div className="filters" data-testid="filters">
          {(filters.length !== 0 || adding) && (
            <span className="lbl">
              <Icon name="filter" size="s" />
              {t('grid.filter.label')}
            </span>
          )}
          {filters.map((f, i) => (
            <span key={i} className="cond" data-testid="filter-on">
              <span className="col">
                <Shown text={f.column} oneLine />
              </span>
              <span className="op">{t(`op.${f.op}`)}</span>
              {takesValue(f.op) && (
                <span className="val">
                  <Shown text={f.value} oneLine />
                </span>
              )}
              <button
                type="button"
                className="x"
                onClick={() => {
                  setFilters((all) => all.filter((_, j) => j !== i));
                  restart();
                }}
                aria-label={t('grid.filter.remove')}
                title={t('grid.filter.remove')}
                data-testid="filter-remove"
              >
                <Icon name="x" size="xs" />
              </button>
            </span>
          ))}
          {adding && (
            <form className="filter" onSubmit={addFilter} aria-labelledby={filterId} data-testid="filter">
              <span id={filterId} className="sr-only">
                {t('grid.filter.add')}
              </span>
              <select aria-label={t('grid.filter.column')} value={draftCol?.name ?? ''} onChange={(e) => setDraftColumn(e.target.value)} data-testid="filter-column">
                {filterable.map((c) => (
                  <option key={c.name} value={c.name}>
                    {plainMarked(c.name)}
                  </option>
                ))}
              </select>
              <select aria-label={t('grid.filter.op')} value={op} onChange={(e) => setDraftOp(e.target.value as Operator)} data-testid="filter-op">
                {ops.map((o) => (
                  <option key={o} value={o}>
                    {t(`op.${o}`)}
                  </option>
                ))}
              </select>
              {takesValue(op) && (
                <input type="text" aria-label={t('grid.filter.value')} value={draftValue} onChange={(e) => setDraftValue(e.target.value)} spellCheck={false} data-testid="filter-value" />
              )}
              <button type="submit" className="btn btn-line" disabled={!draftCol} data-testid="filter-apply">
                <Icon name="plus" size="s" />
                {t('grid.filter.apply')}
              </button>
            </form>
          )}
          {filters.length > 0 && (
            <button
              type="button"
              className="btn"
              onClick={() => {
                setFilters([]);
                restart();
              }}
              data-testid="filter-clear"
            >
              {t('grid.filter.clear')}
            </button>
          )}
          {sort && (
            <>
              <span className="sep" />
              <span className="lbl">{t('grid.sorting')}</span>
              <span className="cond" data-testid="sort-on">
                <span className="col">
                  <Shown text={sort.column} oneLine />
                </span>
                <span className="op">{sort.descending ? t('grid.desc') : t('grid.asc')}</span>
                <button
                  type="button"
                  className="x"
                  onClick={() => {
                    setSort(null);
                    restart();
                  }}
                  aria-label={t('grid.sort_off')}
                  title={t('grid.sort_off')}
                  data-testid="sort-remove"
                >
                  <Icon name="x" size="xs" />
                </button>
              </span>
            </>
          )}
        </div>
      )}

      {countNow.status === 'failed' && <ErrorGuide error={countNow.error} testId="count-failed" />}
      {describeError !== null && (
        <ErrorGuide
          error={describeError}
          testId="describe-failed"
          action={
            <button
              type="button"
              className="btn btn-line"
              onClick={() => {
                onRetryDescribe();
                if (bothBusy) void read();
              }}
            >
              {t('action.try_again')}
            </button>
          }
        />
      )}
      {error !== null && !bothBusy && (
        <ErrorGuide
          error={error}
          testId="grid-failed"
          action={
            <button type="button" className="btn btn-line" onClick={() => void read()}>
              {t('action.try_again')}
            </button>
          }
        >
          <p>{t('grid.failed_no_rows')}</p>
        </ErrorGuide>
      )}
      {loading && <Busy testId="grid-loading">{t('grid.loading')}</Busy>}

      <div className="gridwrap">
        {/* While a page is read the headers stay (and keep the focus of a
            person sorting by keyboard); the rows come with the answer. */}
        {(page || (loading && columns.length > 0)) && (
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
              canSort,
              onSort: (column) => {
                setSort((s) => nextSort(s, column));
                restart();
              },
            }}
            keyColumns={keyColumns}
            filtered={filtered}
            firstRow={offset + 1}
            testId="grid"
            edit={editing.edit}
          />
        )}
        {page && page.rows.length === 0 && (
          <p className="muted grid-empty" data-testid="grid-empty">
            {filters.length > 0 ? t('grid.empty_filtered') : t('grid.empty')}
          </p>
        )}
      </div>
      {pickedCell && pickedColumn && !editing.panel && <CellDetail column={pickedColumn} cell={pickedCell} onClose={() => setPicked(null)} />}
      {editing.panel}

      <div className="foot" data-testid="grid-foot">
        <span className="cell">
          {page && page.rows.length > 0 ? t('grid.range', { from: numberText(range.from, lang), to: numberText(range.to, lang) }) : t('grid.no_rows_shown')}
        </span>
        {countWords && <span className="cell">{countWords}</span>}
        {tookMs !== null && <span className="cell">{t('grid.took', { ms: numberText(tookMs, lang) })}</span>}
        {editing.foot}
        {page?.size_limited === true && (
          <span className="cell warn" data-testid="page-size-limited">
            {t('grid.size_limited')}
          </span>
        )}
        <span className="grow" />
        <span className="cell">{t('grid.limits', { rows: numberText(pageSize, lang), seconds: READ_SECONDS })}</span>
      </div>
      {editing.window}
    </section>
  );
}
