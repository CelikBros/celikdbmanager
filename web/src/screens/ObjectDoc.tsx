import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { numberText } from '../i18n/i18n.ts';
import { connectionPath, type Client } from '../lib/api.ts';
import { accept, fromDescribe, fromDescribeFailure, fromRefusal, UNKNOWN, type CautionState } from '../lib/caution.ts';
import { RELATION_KINDS } from '../lib/explorer.ts';
import { has } from '../lib/features.ts';
import { plainMarked } from '../lib/marks.ts';
import { readBody } from '../lib/refresh.ts';
import { afterKey, askedTab, docTabIds, firstSectionPage, keyMark, kindTitle, nextSectionPage, refText, sectionTabId as secTab, sectionTabs, sectionTitle, STRUCTURE_READ, type SectionPages, type Texts } from '../lib/structure.ts';
import type { Caution, Column, ColumnKey, Connection, Described, Driver, Feature, FactsAnswer, OutlineAnswer, Ref, SectionAnswer } from '../lib/wire.ts';
import { Busy, ErrorGuide } from '../ui/Guidance.tsx';
import { Icon } from '../ui/Icon.tsx';
import { Shown } from '../ui/Shown.tsx';
import { kindClass, kindIcon } from './Explorer.tsx';
import { Grid } from './Grid.tsx';
import { HeadingFacts, PropertiesView, SectionView, useTabAsk, type Loaded } from './Structure.tsx';

// An object as a document: its place and name, the facts the driver puts in
// the heading line, and its tabs. A table or a view has Columns (what the
// program describes of each column) and Data (its rows, screens/Grid.tsx);
// where the session reads structure, every object has a tab for each section
// its outline names (POST .../outline: in the driver's order, with its count,
// none where the engine does not count it) and Properties (POST .../facts).
// A section the outline does not name has no tab. A section is read when its
// tab is first shown, page by page (POST .../section, after the last row's
// key). The rows are read when the Data tab is first shown. Every tab stays
// as it was while another is shown.
//
// While the document is shown, its description, its outline, its facts and a
// section shown with one page are read again every 30 seconds, quietly: a
// read that fails keeps what is shown. Those reads say open_only
// (lib/refresh.ts): a connection closed elsewhere is said closed, and nothing
// opens it again by itself.
//
// A table's or view's caution (lib/caution.ts) is held here, for this
// document only: a description, a refused read or the person's choice
// changes it; closing the document forgets it.

/** How often a shown document reads its structure again. */
export const DOC_REFRESH_MS = 30_000;

/** The tab a newly opened table or view starts on: the one chosen last, where it has it. */
let lastTab = 'data';

export function ObjectDoc({ work, connId, identity, relation, features, driver, active, ask, onOpen }: {
  work: Client;
  connId: string;
  identity: Connection;
  relation: Ref;
  features: Feature[];
  driver: Driver | null;
  active: boolean;
  /** A part picked in the tree: the tab to show ('columns', 'data', 'properties' or a section's feature). */
  ask?: { n: number; tab: string } | null;
  /** Opens the object a reference names. */
  onOpen: (ref: Ref) => void;
}) {
  const { t, dt, lang, locale } = useI18n();
  const x = useMemo<Texts>(() => ({ t, dt, lang, locale }), [t, dt, lang, locale]);
  // A table or view opened by its name past the loaded pages of a listing
  // comes with no kind: it is read as a table or view (Describe finds it by
  // its name), and its structure, asked by kind, is not read.
  const isRelation = RELATION_KINDS.has(relation.kind) || relation.kind === '';
  const structured = has(features, STRUCTURE_READ) && relation.kind !== '';
  const [tab, setTab] = useState<string>(isRelation ? lastTab : 'properties');
  const [described, setDescribed] = useState<Described | null>(null);
  // A failed description is shown as the error it is: without it the filter
  // and the key columns are missing, and the screen says why.
  const [describeError, setDescribeError] = useState<unknown>(null);
  const [round, setRound] = useState(0);
  const [caution, setCaution] = useState<CautionState>(UNKNOWN);
  const [estimate, setEstimate] = useState<number | null>(null);
  const [outline, setOutline] = useState<Loaded<OutlineAnswer> | undefined>(undefined);
  const [facts, setFacts] = useState<Loaded<FactsAnswer> | undefined>(undefined);
  const [sections, setSections] = useState<Record<string, Loaded<SectionPages>>>({});
  const tabsRef = useRef<HTMLDivElement>(null);
  const asked = useRef(new Map<string, number>());
  const ask1 = (k: string) => {
    const n = (asked.current.get(k) ?? 0) + 1;
    asked.current.set(k, n);
    return () => asked.current.get(k) === n;
  };

  useEffect(() => {
    if (!isRelation) return;
    let gone = false;
    setDescribed(null);
    setDescribeError(null);
    work
      .post<Described>(connectionPath(connId, '/describe'), relation)
      .then((d) => {
        if (gone) return;
        setDescribed(d);
        setCaution((was) => fromDescribe(was, d.caution));
      })
      .catch((err: unknown) => {
        if (gone) return;
        setDescribeError(err);
        setCaution(fromDescribeFailure);
      });
    return () => {
      gone = true;
    };
  }, [work, connId, relation, round, isRelation]);

  /** The description again, by the page itself: a failure keeps what is shown. */
  const quietDescribe = useCallback(async () => {
    const mine = ask1('describe');
    try {
      const d = await work.post<Described>(connectionPath(connId, '/describe'), readBody(relation, true));
      if (!mine()) return;
      setDescribed(d);
      setDescribeError(null);
      setCaution((was) => fromDescribe(was, d.caution));
    } catch {
      // Kept as it was; the person's Try again asks again.
    }
  }, [work, connId, relation]);

  const readOutline = useCallback(
    async (quiet: boolean) => {
      if (!structured) return;
      const mine = ask1('outline');
      if (!quiet) setOutline({ status: 'loading' });
      try {
        const value = await work.post<OutlineAnswer>(connectionPath(connId, '/outline'), readBody(relation, quiet));
        if (mine()) setOutline({ status: 'loaded', value });
      } catch (error) {
        if (mine()) setOutline((was) => (quiet && was?.status === 'loaded' ? was : { status: 'failed', error }));
      }
    },
    [work, connId, relation, structured],
  );
  const readFacts = useCallback(
    async (quiet: boolean) => {
      if (!structured) return;
      const mine = ask1('facts');
      if (!quiet) setFacts({ status: 'loading' });
      try {
        const value = await work.post<FactsAnswer>(connectionPath(connId, '/facts'), readBody(relation, quiet));
        if (mine()) setFacts({ status: 'loaded', value });
      } catch (error) {
        if (mine()) setFacts((was) => (quiet && was?.status === 'loaded' ? was : { status: 'failed', error }));
      }
    },
    [work, connId, relation, structured],
  );
  /** The first page of a section (again). */
  const readSection = useCallback(
    async (id: string, quiet: boolean) => {
      const mine = ask1(`s:${id}`);
      if (!quiet) setSections((all) => ({ ...all, [id]: { status: 'loading' } }));
      try {
        const answer = await work.post<SectionAnswer>(connectionPath(connId, '/section'), readBody({ object: relation, section: id, after: '' }, quiet));
        if (mine()) setSections((all) => ({ ...all, [id]: { status: 'loaded', value: firstSectionPage(answer) } }));
      } catch (error) {
        if (mine()) setSections((all) => (quiet && all[id]?.status === 'loaded' ? all : { ...all, [id]: { status: 'failed', error } }));
      }
    },
    [work, connId, relation],
  );
  /** The next page of a section, after the last row's key. */
  const moreSection = useCallback(
    async (id: string) => {
      const held = sections[id];
      if (held?.status !== 'loaded' || held.loadingMore) return;
      const mine = ask1(`s:${id}`);
      setSections((all) => ({ ...all, [id]: { ...held, loadingMore: true, moreError: undefined } }));
      try {
        const answer = await work.post<SectionAnswer>(connectionPath(connId, '/section'), { object: relation, section: id, after: afterKey(held.value) });
        if (mine()) setSections((all) => ({ ...all, [id]: { status: 'loaded', value: nextSectionPage(held.value, answer) } }));
      } catch (error) {
        if (mine()) setSections((all) => ({ ...all, [id]: { ...held, loadingMore: false, moreError: error } }));
      }
    },
    [work, connId, relation, sections],
  );

  useEffect(() => {
    void readOutline(false);
    void readFacts(false);
  }, [readOutline, readFacts]);

  const tabsOf = sectionTabs(outline?.status === 'loaded' ? outline.value : null, driver);
  const ids = docTabIds(isRelation, tabsOf, structured);
  // A tab that is not there (an outline that does not name it) shows the first one.
  const shown = ids.includes(tab) ? tab : (ids[0] ?? '');

  // The rows are read when the Data tab is first shown: an object looked at
  // for its structure costs no read of its rows.
  const [dataSeen, setDataSeen] = useState(false);
  useEffect(() => {
    if (shown === 'data') setDataSeen(true);
  }, [shown]);

  // A section is read when its tab is first shown.
  useEffect(() => {
    if (!shown.startsWith('sec:')) return;
    const id = shown.slice(4);
    if (!sections[id]) void readSection(id, false);
  }, [shown, sections, readSection]);

  // The shown document reads its structure again by itself.
  const refresh = useRef<() => Promise<void>>(async () => undefined);
  refresh.current = async () => {
    if (isRelation && described !== null) void quietDescribe();
    if (!structured) return;
    void readOutline(true);
    void readFacts(true);
    if (shown.startsWith('sec:')) {
      const id = shown.slice(4);
      const s = sections[id];
      // A section paged further keeps its pages: the person reads them.
      if (s?.status === 'loaded' && !s.loadingMore && s.value.pages === 1) void readSection(id, true);
    }
  };
  useEffect(() => {
    if (!active) return;
    const timer = setInterval(() => void refresh.current(), DOC_REFRESH_MS);
    return () => clearInterval(timer);
  }, [active]);

  const choose = useCallback((next: string) => {
    setTab(next);
    if (next === 'columns' || next === 'data') lastTab = next;
  }, []);
  useTabAsk(ask ?? null, useCallback((want: string) => choose(askedTab(want)), [choose]));

  const onTabKey = (e: KeyboardEvent<HTMLButtonElement>) => {
    if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight' && e.key !== 'Home' && e.key !== 'End') return;
    e.preventDefault();
    const at = ids.indexOf(shown);
    const n = ids.length;
    const next = e.key === 'Home' ? ids[0] : e.key === 'End' ? ids[n - 1] : ids[(at + (e.key === 'ArrowRight' ? 1 : n - 1)) % n];
    if (!next) return;
    choose(next);
    tabsRef.current?.querySelector<HTMLElement>(`[data-tab="${CSS.escape(next)}"]`)?.focus();
  };
  const onEstimate = useCallback((n: number | null) => setEstimate(n), []);
  const onAccept = useCallback(() => setCaution(accept), []);
  const onRefused = useCallback((c: Caution, sent: string) => setCaution((was) => fromRefusal(was, c, sent)), []);

  const kindWord = kindTitle(relation.kind, driver, x);
  const factList = facts?.status === 'loaded' ? facts.value.facts : [];
  const factsSayRows = factList.some((f) => f.heading && f.key === 'rows_estimate' && !f.value.null);

  const tabButton = (id: string, label: string, count: number | null, testId: string, section?: string) => (
    <button
      key={id}
      type="button"
      role="tab"
      className={`tab${shown === id ? ' on' : ''}`}
      aria-selected={shown === id}
      tabIndex={shown === id ? 0 : -1}
      onClick={() => choose(id)}
      onKeyDown={onTabKey}
      data-tab={id}
      data-testid={testId}
      data-section={section}
    >
      {label}
      {count !== null && <span className="c">{numberText(count, lang)}</span>}
    </button>
  );

  return (
    <div className="objdoc" data-testid="object-doc" data-active={active ? 'true' : undefined}>
      <div className="objhead">
        <Icon name={kindIcon(relation.kind)} className={kindClass(relation.kind)} />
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
        {estimate !== null && !factsSayRows && (
          <span className="facts" data-testid="obj-estimate">
            {t('obj.estimate', { n: numberText(estimate, lang) })}
          </span>
        )}
        <HeadingFacts facts={factList} x={x} />
      </div>
      {outline?.status === 'failed' && (
        <div className="problem compact obj-problem">
          <ErrorGuide
            error={outline.error}
            testId="outline-failed"
            action={
              <button type="button" className="btn btn-line" onClick={() => void readOutline(false)} data-testid="outline-retry">
                {t('action.try_again')}
              </button>
            }
          />
        </div>
      )}
      {ids.length > 0 && (
        <div className="tabs" role="tablist" aria-label={t('obj.tabs')} ref={tabsRef}>
          {isRelation && tabButton('columns', t('obj.tab.columns'), described ? described.columns.length : null, 'tab-columns')}
          {tabsOf.map((s) => tabButton(secTab(s.info.id), sectionTitle(s.info, x), s.count, 'tab-section', s.info.id))}
          {isRelation && tabButton('data', t('obj.tab.data'), null, 'tab-data')}
          {structured && tabButton('properties', t('obj.tab.properties'), null, 'tab-properties')}
          {outline?.status === 'loading' && <span className="tab-wait" aria-hidden="true"><span className="busy-mark" /></span>}
        </div>
      )}
      {outline?.status === 'loaded' && outline.value.cut && (
        <p className="muted pad" data-testid="outline-cut">
          {t('obj.outline.cut')}
        </p>
      )}
      {ids.length === 0 && <p className="muted pad">{t('obj.no_data_tabs')}</p>}
      {isRelation && (
        <div className="tab-body" role="tabpanel" hidden={shown !== 'columns'} aria-label={t('obj.tab.columns')}>
          {described ? (
            <ColumnsTab described={described} onOpen={onOpen} />
          ) : describeError === null ? (
            <Busy>{t('tree.loading')}</Busy>
          ) : (
            <div className="pad">
              <ErrorGuide
                error={describeError}
                testId="columns-failed"
                action={
                  <button type="button" className="btn btn-line" onClick={() => setRound((n) => n + 1)} data-testid="columns-retry">
                    {t('action.try_again')}
                  </button>
                }
              />
            </div>
          )}
        </div>
      )}
      {tabsOf.map((s) => (
        <div key={s.info.id} className="tab-body" role="tabpanel" hidden={shown !== secTab(s.info.id)} aria-label={sectionTitle(s.info, x)}>
          {shown === secTab(s.info.id) || sections[s.info.id] ? (
            <SectionView
              info={s.info}
              state={sections[s.info.id]}
              x={x}
              onMore={() => void moreSection(s.info.id)}
              onRetry={() => void readSection(s.info.id, false)}
              onOpenRef={onOpen}
            />
          ) : null}
        </div>
      ))}
      {isRelation && (
        <div className="tab-body" role="tabpanel" hidden={shown !== 'data'} aria-label={t('obj.tab.data')}>
          {(dataSeen || shown === 'data') && <Grid
            client={work}
            connId={connId}
            relation={relation}
            features={features}
            described={described}
            describeError={describeError}
            onRetryDescribe={() => setRound((n) => n + 1)}
            onEstimate={onEstimate}
            caution={caution}
            onAccept={onAccept}
            onRefused={onRefused}
          />}
        </div>
      )}
      {structured && (
        <div className="tab-body" role="tabpanel" hidden={shown !== 'properties'} aria-label={t('obj.tab.properties')}>
          <PropertiesView state={facts} x={x} onRetry={() => void readFacts(false)} />
        </div>
      )}
    </div>
  );
}

/**
 * A column's keys in short marks: PK, UQ, FK; each said whole in its title and
 * to a reader. A foreign key's target opens from the column's detail (in the
 * grid the row is the keyboard's stop, so the button there is the mouse's).
 */
function KeyMarks({ keys, cut, onOpen, inDetail = false }: { keys: ColumnKey[]; cut: boolean; onOpen: (ref: Ref) => void; inDetail?: boolean }) {
  const { t, dt, lang, locale } = useI18n();
  const x: Texts = { t, dt, lang, locale };
  return (
    <span className="keymarks" data-testid="column-keys">
      {keys.map((k, i) => {
        const m = keyMark(k, x);
        const target = k.kind === 'foreign' ? k.target : null;
        return (
          <span key={i} className={`keymark key-${m.kind}`} title={m.long} data-key={m.kind}>
            <span aria-hidden="true">{m.short}</span>
            <span className="sr-only">{m.long}</span>
            {target && (
              <button
                type="button"
                className="linkish"
                tabIndex={inDetail ? 0 : -1}
                onClick={() => onOpen(target)}
                aria-label={t('sec.open_ref', { name: plainMarked(refText(target)) })}
                title={t('sec.open_ref', { name: plainMarked(refText(target)) })}
                data-testid="column-key-target"
              >
                <Icon name="chev-r" size="xs" />
              </button>
            )}
          </span>
        );
      })}
      {cut && <span className="cell-cut">{t('cols.keys_cut')}</span>}
    </span>
  );
}

/** The columns as the program describes them, and the picked one in full below. */
function ColumnsTab({ described, onOpen }: { described: Described; onOpen: (ref: Ref) => void }) {
  const { t, lang } = useI18n();
  const [at, setAt] = useState(0);
  const bodyRef = useRef<HTMLTableSectionElement>(null);
  const keys = new Set(described.key);
  const cols = described.columns;
  const cur = cols[Math.min(at, cols.length - 1)];
  // The Keys column is there only when the program says what keys a column takes part in.
  const keyed = cols.some((c) => (c.keys?.length ?? 0) > 0);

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
              {keyed && <th scope="col">{t('cols.keys')}</th>}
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
                {keyed && <td>{c.keys && c.keys.length > 0 && <KeyMarks keys={c.keys} cut={c.keys_cut === true} onOpen={onOpen} />}</td>}
                <td className="c">{c.nullable ? '' : <Icon name="ok" size="s" className="tick" />}{!c.nullable && <span className="sr-only">{t('cols.yes')}</span>}</td>
                <td>
                  {c.default === null ? (c.identity ?? '') !== '' ? <span className="muted">{t('cols.identity.short')}</span> : '' : <Shown text={c.default} oneLine className="mono" />}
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
      {cur && <ColumnDetail column={cur} isKey={keys.has(cur.name)} index={Math.min(at, cols.length - 1) + 1} total={cols.length} onOpen={onOpen} />}
    </div>
  );
}

function ColumnDetail({ column: c, isKey, index, total, onOpen }: { column: Column; isKey: boolean; index: number; total: number; onOpen: (ref: Ref) => void }) {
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
        {c.keys && c.keys.length > 0 && (
          <>
            <dt>{t('cols.keys')}</dt>
            <dd>
              <KeyMarks keys={c.keys} cut={c.keys_cut === true} onOpen={onOpen} inDetail />
            </dd>
          </>
        )}
        {(c.identity ?? '') !== '' && (
          <>
            <dt>{t('cols.identity')}</dt>
            <dd data-testid="column-identity">{c.identity === 'always' ? t('cols.identity.always') : c.identity === 'by_default' ? t('cols.identity.by_default') : t('cols.identity.auto')}</dd>
          </>
        )}
        <dt>{t('cols.generated')}</dt>
        <dd>{c.generated ? yes : no}</dd>
        {c.expression !== undefined && c.expression !== null && (
          <>
            <dt>{t('cols.expression')}</dt>
            <dd data-testid="column-expression">
              <Shown text={c.expression} className="mono" />
              {c.expression_cut && <span className="cut"> {t('cols.cut_text')}</span>}
              <span className="chip">{c.stored ? t('cols.stored') : t('cols.virtual')}</span>
            </dd>
          </>
        )}
        {(c.collation ?? '') !== '' && (
          <>
            <dt>{t('cols.collation')}</dt>
            <dd data-testid="column-collation">
              <Shown text={c.collation ?? ''} oneLine className="mono" />
            </dd>
          </>
        )}
        {(c.charset ?? '') !== '' && (
          <>
            <dt>{t('cols.charset')}</dt>
            <dd data-testid="column-charset">
              <Shown text={c.charset ?? ''} oneLine className="mono" />
            </dd>
          </>
        )}
        <dt>{t('cols.comment')}</dt>
        <dd>
          {c.comment === '' ? <span className="muted">{t('cols.none')}</span> : <Shown text={c.comment} />}
          {c.comment_cut && <span className="cut"> {t('cols.cut_text')}</span>}
        </dd>
      </dl>
    </section>
  );
}
