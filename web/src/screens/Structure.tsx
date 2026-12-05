import { useEffect, useRef, useState, type KeyboardEvent, type ReactNode } from 'react';

import { numberText } from '../i18n/i18n.ts';
import { plainMarked } from '../lib/marks.ts';
import { cellCut, cellPlain, columnTitle, factTitle, noteText, refText, sectionTitle, wordText, type SectionPages, type Texts } from '../lib/structure.ts';
import type { CellKind, Fact, Ref, SectionCell, SectionColumn, SectionInfo } from '../lib/wire.ts';
import { Busy, ErrorGuide } from '../ui/Guidance.tsx';
import { Icon } from '../ui/Icon.tsx';
import { Shown } from '../ui/Shown.tsx';

// The structure of an object as the program answers it (lib/structure.ts):
// one section as a dense read-only grid whose columns, titles and words are
// the driver's declaration, and the object's facts as a list of properties.
// Names and texts are shown exactly as the engine stores them (ui/Shown.tsx);
// a cut text or list of names is marked as the data grid marks a shortened
// value; NULL is the screens' own label. A reference opens the object it
// names as a document.

/** One section cell. */
export function SectionCellView({ kind, cell, col, x, onOpenRef, whole = false }: {
  kind: CellKind;
  cell: SectionCell | undefined;
  col: SectionColumn | null;
  x: Texts;
  onOpenRef?: (ref: Ref) => void;
  /** In the detail: a text wraps and is shown whole (as far as the program gave it). */
  whole?: boolean;
}) {
  const { t } = x;
  if (!cell || cell.null) {
    return (
      <span className="cell-null" data-cell="null" data-label="" role="img" aria-label={t('cell.null.label')}>
        NULL
      </span>
    );
  }
  const cut = cellCut(cell) ? <span className="cell-cut">{kind === 'names' ? t('sec.names_cut') : t('cell.cut')}</span> : null;
  let body: ReactNode;
  switch (kind) {
    case 'text':
    case 'code':
      body = <Shown text={cell.text ?? ''} oneLine={!whole} className={kind === 'code' ? 'mono cell-content' : 'cell-content'} />;
      break;
    case 'names':
      body = (
        <span className="names">
          {(cell.names ?? []).map((n, i) => (
            <span key={i}>
              {i > 0 && ', '}
              <Shown text={n} oneLine className="name" />
            </span>
          ))}
        </span>
      );
      break;
    case 'ref': {
      const ref = cell.ref;
      body = ref ? (
        onOpenRef ? (
          <button type="button" className="linkish" onClick={() => onOpenRef(ref)} title={t('sec.open_ref', { name: plainMarked(refText(ref)) })} data-testid="sec-ref">
            <Shown text={refText(ref)} oneLine className="name" />
          </button>
        ) : (
          <Shown text={refText(ref)} oneLine className="name" />
        )
      ) : null;
      break;
    }
    case 'flag':
      // In a grid a tick or nothing; in a list of properties or a detail, the word.
      body = whole ? (
        <span>{cell.flag ? t('cols.yes') : t('cols.no')}</span>
      ) : cell.flag ? (
        <>
          <Icon name="ok" size="s" className="tick" />
          <span className="sr-only">{t('cols.yes')}</span>
        </>
      ) : (
        <span className="sr-only">{t('cols.no')}</span>
      );
      break;
    case 'word':
      body = <span className="word">{wordText(col, cell.text ?? '', x)}</span>;
      break;
    default:
      body = <span className="num">{cellPlain(kind, cell, col, x)}</span>;
  }
  return (
    <span className="cell-text" data-cell={cut ? 'cut' : 'text'}>
      {body}
      {cut}
    </span>
  );
}

export type Loaded<T> = { status: 'loading' } | { status: 'loaded'; value: T; loadingMore?: boolean; moreError?: unknown } | { status: 'failed'; error: unknown };

/** One section of an object: its rows as a dense grid, the picked row whole below, more pages on request. */
export function SectionView({ info, state, x, onMore, onRetry, onOpenRef }: {
  info: SectionInfo;
  state: Loaded<SectionPages> | undefined;
  x: Texts;
  onMore: () => void;
  onRetry: () => void;
  onOpenRef: (ref: Ref) => void;
}) {
  const { t, lang } = x;
  const [at, setAt] = useState(0);
  const bodyRef = useRef<HTMLTableSectionElement>(null);
  const title = sectionTitle(info, x);
  if (!state || state.status === 'loading') return <Busy testId="sec-loading">{t('sec.loading')}</Busy>;
  if (state.status === 'failed') {
    return (
      <div className="pad">
        <ErrorGuide
          error={state.error}
          testId="sec-failed"
          action={
            <button type="button" className="btn btn-line" onClick={onRetry} data-testid="sec-retry">
              {t('action.try_again')}
            </button>
          }
        />
      </div>
    );
  }
  const rows = state.value.rows;
  const cur = rows[Math.min(at, rows.length - 1)];
  const move = (to: number) => {
    const next = Math.max(0, Math.min(rows.length - 1, to));
    setAt(next);
    bodyRef.current?.querySelector<HTMLElement>(`[data-row="${next}"]`)?.focus();
  };
  const onKey = (e: KeyboardEvent<HTMLTableSectionElement>) => {
    const to = e.key === 'ArrowDown' ? at + 1 : e.key === 'ArrowUp' ? at - 1 : e.key === 'Home' ? 0 : e.key === 'End' ? rows.length - 1 : null;
    if (to === null) return;
    e.preventDefault();
    move(to);
  };
  return (
    <div className="section-tab" data-testid="section" data-section={info.id}>
      <div className="tb sec-tb">
        <span className="muted" data-testid="sec-count">
          {state.value.more ? t('sec.rows_more', { n: numberText(rows.length, lang) }) : t('sec.rows', { n: numberText(rows.length, lang) })}
        </span>
        <button type="button" className="btn btn-icon" onClick={onRetry} title={t('sec.refresh')} aria-label={t('sec.refresh')} data-testid="sec-refresh">
          <Icon name="refresh" />
        </button>
      </div>
      {rows.length === 0 ? (
        <p className="muted pad" data-testid="sec-empty">
          {t('sec.empty')}
        </p>
      ) : (
        <div className="gridwrap">
          <table className="grid sec" aria-label={title} data-testid="sec-grid">
            <thead>
              <tr>
                <th className="rn" scope="col">
                  <span className="sr-only">{t('cols.number')}</span>
                </th>
                {info.columns.map((c) => (
                  <th key={c.key} scope="col" data-col={c.key}>
                    {columnTitle(c, x)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody ref={bodyRef} onKeyDown={onKey}>
              {rows.map((r, i) => (
                <tr key={r.key} className={i === at ? 'sel' : undefined} tabIndex={i === at ? 0 : -1} data-row={i} onClick={() => setAt(i)} onFocus={() => setAt(i)} aria-selected={i === at} data-testid="sec-row">
                  <td className="rn">{numberText(i + 1, lang)}</td>
                  {info.columns.map((c) => (
                    <td key={c.key} className={c.kind === 'flag' ? 'c' : c.kind === 'number' || c.kind === 'bytes' ? 'n' : undefined} data-col={c.key}>
                      <SectionCellView kind={c.kind} cell={r.cells[c.key]} col={c} x={x} onOpenRef={onOpenRef} />
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {state.value.more && (
        <div className="more-row sec-more">
          <button type="button" className="btn btn-line" disabled={state.loadingMore === true} onClick={onMore} data-testid="sec-more">
            <Icon name="chev-d" size="s" />
            {state.loadingMore ? t('sec.loading') : t('sec.more')}
          </button>
          {state.moreError !== undefined && (
            <div className="problem compact">
              <ErrorGuide error={state.moreError} testId="sec-more-failed" />
            </div>
          )}
        </div>
      )}
      {cur && (
        <section className="detail" aria-label={t('sec.detail')} data-testid="sec-detail">
          <div className="panel-head">
            <Icon name="props" size="s" />
            <span className="title">{t('sec.detail')}</span>
            <span className="muted">
              {numberText(Math.min(at, rows.length - 1) + 1, lang)} / {numberText(rows.length, lang)}
            </span>
          </div>
          <dl className="dl">
            {info.columns.map((c) => (
              <DetailRow key={c.key} label={columnTitle(c, x)}>
                <SectionCellView kind={c.kind} cell={cur.cells[c.key]} col={c} x={x} onOpenRef={onOpenRef} whole />
              </DetailRow>
            ))}
          </dl>
        </section>
      )}
    </div>
  );
}

function DetailRow({ label, children }: { label: string; children: ReactNode }) {
  return (
    <>
      <dt>{label}</dt>
      <dd>{children}</dd>
    </>
  );
}

/** What is known of the object as a whole: every fact, a missing value said with why. */
export function PropertiesView({ state, x, onRetry }: { state: Loaded<{ facts: Fact[]; cut: boolean }> | undefined; x: Texts; onRetry: () => void }) {
  const { t } = x;
  if (!state || state.status === 'loading') return <Busy testId="props-loading">{t('obj.props.read')}</Busy>;
  if (state.status === 'failed') {
    return (
      <div className="pad">
        <ErrorGuide
          error={state.error}
          testId="props-failed"
          action={
            <button type="button" className="btn btn-line" onClick={onRetry} data-testid="props-retry">
              {t('action.try_again')}
            </button>
          }
        />
      </div>
    );
  }
  const { facts, cut } = state.value;
  return (
    <div className="props" data-testid="props">
      {facts.length === 0 && <p className="muted pad">{t('obj.props.none')}</p>}
      {facts.length > 0 && (
        <dl className="dl props-list">
          {facts.map((f) => (
            <DetailRow key={f.key} label={factTitle(f, x)}>
              <FactValue fact={f} x={x} />
            </DetailRow>
          ))}
        </dl>
      )}
      {cut && (
        <p className="muted pad" data-testid="props-cut">
          {t('obj.props.cut')}
        </p>
      )}
    </div>
  );
}

/** A fact's value; a value the engine has and could not give says why in words. */
export function FactValue({ fact, x }: { fact: Fact; x: Texts }) {
  if (fact.value.null && fact.note !== '') {
    return (
      <span className="muted fact-note" data-testid="fact-note" data-note={fact.note}>
        {noteText(fact.note, x)}
      </span>
    );
  }
  return (
    <span data-testid="fact-value" data-fact={fact.key}>
      <SectionCellView kind={fact.kind} cell={fact.value} col={null} x={x} whole />
    </span>
  );
}

/**
 * The facts the heading line shows, after the object's name: those the
 * driver puts there that have a value, each on one line. A fact without a
 * value says why in Properties.
 */
export function HeadingFacts({ facts, x }: { facts: Fact[]; x: Texts }) {
  const shown = facts.filter((f) => f.heading && !f.value.null);
  if (shown.length === 0) return null;
  return (
    <span className="facts" data-testid="obj-facts">
      {shown.map((f) => (
        <span key={f.key} className="fact" data-fact={f.key}>
          <span className="muted">{factTitle(f, x)}</span> <Shown text={cellPlain(f.kind, f.value, null, x)} oneLine />
        </span>
      ))}
    </span>
  );
}

/** Keeps a document's tab-switch requests: a part picked in the tree shows its tab. */
export function useTabAsk(ask: { n: number; tab: string } | null, apply: (tab: string) => void): void {
  const seen = useRef(0);
  useEffect(() => {
    if (!ask || ask.n === seen.current) return;
    seen.current = ask.n;
    apply(ask.tab);
  }, [ask, apply]);
}
