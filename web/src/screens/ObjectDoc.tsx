import { useCallback, useEffect, useRef, useState, type KeyboardEvent } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { numberText } from '../i18n/i18n.ts';
import { connectionPath, type Client } from '../lib/api.ts';
import { plainMarked } from '../lib/marks.ts';
import type { Column, Connection, Described, Feature, Ref } from '../lib/wire.ts';
import { Busy } from '../ui/Guidance.tsx';
import { Icon } from '../ui/Icon.tsx';
import { Shown } from '../ui/Shown.tsx';
import { Grid } from './Grid.tsx';

// A table or view as a document: its place and name, the engine's estimate
// of its rows where the engine gives one, and two tabs: Columns (what the
// program describes of each column) and Data (its rows, screens/Grid.tsx).
// The description is read once when the document opens (POST .../describe).
// Both tabs stay as they were while the other is shown.

type Tab = 'columns' | 'data';

/** The tab a newly opened table or view starts on: the one chosen last. */
let lastTab: Tab = 'data';

export function ObjectDoc({ work, connId, identity, relation, features, active }: {
  work: Client;
  connId: string;
  identity: Connection;
  relation: Ref;
  features: Feature[];
  active: boolean;
}) {
  const { t, lang } = useI18n();
  const [tab, setTab] = useState<Tab>(lastTab);
  const [described, setDescribed] = useState<Described | null>(null);
  // A failed description is shown as the error it is: without it the filter
  // and the key columns are missing, and the screen says why.
  const [describeError, setDescribeError] = useState<unknown>(null);
  const [round, setRound] = useState(0);
  const [estimate, setEstimate] = useState<number | null>(null);
  const tabsRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    let gone = false;
    setDescribed(null);
    setDescribeError(null);
    work
      .post<Described>(connectionPath(connId, '/describe'), relation)
      .then((d) => {
        if (!gone) setDescribed(d);
      })
      .catch((err: unknown) => {
        if (!gone) setDescribeError(err);
      });
    return () => {
      gone = true;
    };
  }, [work, connId, relation, round]);

  const choose = (next: Tab) => {
    setTab(next);
    lastTab = next;
  };
  const onTabKey = (e: KeyboardEvent<HTMLButtonElement>) => {
    if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight' && e.key !== 'Home' && e.key !== 'End') return;
    e.preventDefault();
    const next: Tab = e.key === 'Home' ? 'columns' : e.key === 'End' ? 'data' : tab === 'columns' ? 'data' : 'columns';
    choose(next);
    tabsRef.current?.querySelector<HTMLElement>(`[data-tab="${next}"]`)?.focus();
  };
  const onEstimate = useCallback((n: number | null) => setEstimate(n), []);

  const kindWord = relation.kind === 'view' ? t('kind.view') : relation.kind === 'table' ? t('kind.table') : plainMarked(relation.kind);

  return (
    <div className="objdoc" data-testid="object-doc" data-active={active ? 'true' : undefined}>
      <div className="objhead">
        <Icon name={relation.kind === 'view' ? 'view' : 'table'} className={relation.kind === 'view' ? 'k-view' : 'k-table'} />
        <span className="crumb">
          <Shown text={identity.name} oneLine />
          {relation.path.map((p, i) => (
            <span key={i} className="crumb-part">
              <Icon name="chev-r" size="xs" />
              <Shown text={p} oneLine />
            </span>
          ))}
          <Icon name="chev-r" size="xs" />
        </span>
        <h2 className="obj-title" data-testid="grid-title">
          <Shown text={relation.name} className="name" />
          <span className="kind">{kindWord}</span>
        </h2>
        {estimate !== null && (
          <span className="facts" data-testid="obj-estimate">
            {t('obj.estimate', { n: numberText(estimate, lang) })}
          </span>
        )}
      </div>
      <div className="tabs" role="tablist" aria-label={t('obj.tabs')} ref={tabsRef}>
        <button type="button" role="tab" className={`tab${tab === 'columns' ? ' on' : ''}`} aria-selected={tab === 'columns'} tabIndex={tab === 'columns' ? 0 : -1} onClick={() => choose('columns')} onKeyDown={onTabKey} data-tab="columns" data-testid="tab-columns">
          {t('obj.tab.columns')}
          {described && <span className="c">{numberText(described.columns.length, lang)}</span>}
        </button>
        <button type="button" role="tab" className={`tab${tab === 'data' ? ' on' : ''}`} aria-selected={tab === 'data'} tabIndex={tab === 'data' ? 0 : -1} onClick={() => choose('data')} onKeyDown={onTabKey} data-tab="data" data-testid="tab-data">
          {t('obj.tab.data')}
        </button>
      </div>
      <div className="tab-body" role="tabpanel" hidden={tab !== 'columns'} aria-label={t('obj.tab.columns')}>
        {described ? <ColumnsTab described={described} /> : describeError === null ? <Busy>{t('tree.loading')}</Busy> : <p className="muted pad">{t('obj.no_columns')}</p>}
      </div>
      <div className="tab-body" role="tabpanel" hidden={tab !== 'data'} aria-label={t('obj.tab.data')}>
        <Grid
          client={work}
          connId={connId}
          relation={relation}
          features={features}
          described={described}
          describeError={describeError}
          onRetryDescribe={() => setRound((n) => n + 1)}
          onEstimate={onEstimate}
        />
      </div>
    </div>
  );
}

/** The columns as the program describes them, and the picked one in full below. */
function ColumnsTab({ described }: { described: Described }) {
  const { t, lang } = useI18n();
  const [at, setAt] = useState(0);
  const bodyRef = useRef<HTMLTableSectionElement>(null);
  const keys = new Set(described.key);
  const cols = described.columns;
  const cur = cols[Math.min(at, cols.length - 1)];

  const move = (to: number) => {
    const next = Math.max(0, Math.min(cols.length - 1, to));
    setAt(next);
    bodyRef.current?.querySelector<HTMLElement>(`[data-row="${next}"]`)?.focus();
  };
  const onKey = (e: KeyboardEvent<HTMLTableSectionElement>) => {
    const to = e.key === 'ArrowDown' ? at + 1 : e.key === 'ArrowUp' ? at - 1 : e.key === 'Home' ? 0 : e.key === 'End' ? cols.length - 1 : e.key === 'PageDown' ? at + 10 : e.key === 'PageUp' ? at - 10 : null;
    if (to === null) return;
    e.preventDefault();
    move(to);
  };

  return (
    <div className="columns-tab">
      <div className="gridwrap">
        <table className="grid cols" data-testid="columns">
          <thead>
            <tr>
              <th className="rn" scope="col">
                <span className="sr-only">{t('cols.number')}</span>
              </th>
              <th className="i" scope="col" aria-hidden="true" />
              <th scope="col">{t('cols.name')}</th>
              <th scope="col">{t('cols.type')}</th>
              <th scope="col">{t('cols.not_null')}</th>
              <th scope="col">{t('cols.default')}</th>
              <th scope="col">{t('cols.generated')}</th>
              <th scope="col">{t('cols.comment')}</th>
            </tr>
          </thead>
          <tbody ref={bodyRef} onKeyDown={onKey}>
            {cols.map((c, i) => (
              <tr key={c.name} className={i === at ? 'sel' : undefined} tabIndex={i === at ? 0 : -1} data-row={i} onClick={() => setAt(i)} onFocus={() => setAt(i)} aria-selected={i === at} data-testid="column-row" data-name={c.name}>
                <td className="rn">{numberText(i + 1, lang)}</td>
                <td className="i">
                  <Icon name={keys.has(c.name) ? 'key' : 'column'} size="s" className={keys.has(c.name) ? 'k-key' : 'k-column'} />
                  {keys.has(c.name) && <span className="sr-only">{t('grid.key')}</span>}
                </td>
                <td>
                  <Shown text={c.name} oneLine className="name" />
                </td>
                <td>
                  <Shown text={c.type} oneLine className="mono" />
                  {c.type_cut && <span className="cut"> {t('cell.cut')}</span>}
                </td>
                <td className="c">{c.nullable ? '' : <Icon name="ok" size="s" className="tick" />}{!c.nullable && <span className="sr-only">{t('cols.yes')}</span>}</td>
                <td>
                  {c.default === null ? '' : <Shown text={c.default} oneLine className="mono" />}
                  {c.default_cut && <span className="cut"> {t('cell.cut')}</span>}
                </td>
                <td className="c">{c.generated ? <Icon name="ok" size="s" className="tick" /> : ''}{c.generated && <span className="sr-only">{t('cols.yes')}</span>}</td>
                <td>
                  {c.comment !== '' && <Shown text={c.comment} oneLine />}
                  {c.comment_cut && <span className="cut"> {t('cell.cut')}</span>}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {cur && <ColumnDetail column={cur} isKey={keys.has(cur.name)} index={Math.min(at, cols.length - 1) + 1} total={cols.length} />}
    </div>
  );
}

function ColumnDetail({ column: c, isKey, index, total }: { column: Column; isKey: boolean; index: number; total: number }) {
  const { t, lang } = useI18n();
  const yes = t('cols.yes');
  const no = t('cols.no');
  return (
    <section className="detail" aria-label={t('cols.detail')} data-testid="column-detail">
      <div className="panel-head">
        <Icon name="column" size="s" />
        <span className="title">
          {t('cols.detail_of')} <Shown text={c.name} oneLine className="name" />
        </span>
        <span className="muted">
          {numberText(index, lang)} / {numberText(total, lang)}
        </span>
      </div>
      <dl className="dl">
        <dt>{t('cols.type')}</dt>
        <dd>
          <Shown text={c.type} oneLine className="mono" />
          {c.type_cut && <span className="cut"> {t('cols.cut_text')}</span>}
          <span className="chip">{t(`class.${c.class}`)}</span>
        </dd>
        <dt>{t('cols.default')}</dt>
        <dd>
          {c.default === null ? <span className="muted">{t('cols.none')}</span> : <Shown text={c.default} className="mono" />}
          {c.default_cut && <span className="cut"> {t('cols.cut_text')}</span>}
        </dd>
        {c.choices.length > 0 && (
          <>
            <dt>{t('cols.choices')}</dt>
            <dd className="choices-line" data-testid="column-choices">
              {c.choices.map((x, i) => (
                <span key={i}>
                  {i > 0 && ' · '}
                  <Shown text={x} oneLine className="mono" />
                </span>
              ))}
              {c.choices_cut && <span className="cut"> {t('cols.choices_cut', { n: numberText(c.choices.length, lang) })}</span>}
            </dd>
          </>
        )}
        <dt>{t('cols.not_null')}</dt>
        <dd>{c.nullable ? no : yes}</dd>
        <dt>{t('cols.key')}</dt>
        <dd>{isKey ? yes : no}</dd>
        <dt>{t('cols.generated')}</dt>
        <dd>{c.generated ? yes : no}</dd>
        <dt>{t('cols.comment')}</dt>
        <dd>
          {c.comment === '' ? <span className="muted">{t('cols.none')}</span> : <Shown text={c.comment} />}
          {c.comment_cut && <span className="cut"> {t('cols.cut_text')}</span>}
        </dd>
      </dl>
    </section>
  );
}
