import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { numberText, type TextKey } from '../i18n/i18n.ts';
import { connectionPath, type Client } from '../lib/api.ts';
import {
  addColumn,
  addConstraint,
  addIndex,
  buildRequest,
  classOf,
  columnChoices,
  columnState,
  constraintState,
  DEFAULT_CHOICES,
  defaultChoice,
  editColumn,
  editConstraint,
  editIndex,
  editLines,
  freshDesign,
  indexState,
  offersOf,
  appliesTo,
  paramOfText,
  paramsOf,
  problemsOf,
  readDesign,
  renameIndex,
  revertRow,
  rowName,
  setColumnType,
  setComment,
  setName,
  setOption,
  setPlace,
  stagedCount,
  tableChanged,
  toggleDrop,
  typeInfo,
  typeKey,
  valuesOfText,
  withDefault,
  type ColRow,
  type ConRow,
  type DefaultChoice,
  type Design,
  type EditLine,
  type IdxRow,
  type KeyKind,
  type OpSource,
  type Param,
  type Part,
  type Problem,
  type RowState,
} from '../lib/design.ts';
import { isShown } from '../lib/form.ts';
import { outcomeUnknownCode } from '../lib/change.ts';
import type { TableProblem } from '../lib/tableFlow.ts';
import { TABLE_DESCRIBE_PATH, TABLE_FORM_PATH, type ColumnType, type TableDef, type TableForm, type TablePlanBody, type TableResult } from '../lib/tableWire.ts';
import type { Feature, Field, ListAnswer, Ref } from '../lib/wire.ts';
import { Busy, ErrorGuide } from '../ui/Guidance.tsx';
import { Icon } from '../ui/Icon.tsx';
import { Say, Shown } from '../ui/Shown.tsx';
import { DesignGrid, Options, type GridCol, type Opt } from './DesignGrid.tsx';
import { TablePlanWindow, useTableFlow } from './TablePlan.tsx';
import '../styles/design.css';

// A table's designer: one document per table being made or changed. The
// table is shown as the program describes it (POST .../tables/describe), in
// dense grids: its columns, its keys, its foreign keys, its checks (where the
// session offers them), its indexes, and the table's own comment and
// choices. Fields the connection's driver does not offer (a column's place,
// an index's condition or prefix lengths, an index's rename) do not exist
// here at all. The types come from the form (POST .../tables/form), the
// database's own types included; a parameter is asked only where the type
// takes it, within the form's bounds.
//
// Nothing reaches the program while the person edits: each edit is staged
// (lib/design.ts), shown in place (added, changed, dropped), and can be taken
// back; the status line counts them. Review SQL asks for the plan of the
// staged edits and shows it in the tool's own window (screens/TablePlan.tsx);
// the plan runs by its identifier only. A table changed elsewhere since it was
// read is refused by the program and said here with Read again; the staged
// edits are then listed so that they can be made again, never applied
// silently.
//
// After a run whose outcome is not known (sent without an answer, or held by
// the panel's door after it may have passed it on), no plan is made of an
// existing table until it has been read again (unsettled): the program's
// check of the parts as read stops a change of what exists, but not an
// addition its engine names itself (a check or an index without a name),
// which would be made twice. The page says so and offers Read again; Review
// SQL meanwhile says why it makes no plan. A new table is not held so: the
// program refuses to make a table that exists.

type Tab = 'columns' | 'keys' | 'foreign' | 'checks' | 'indexes' | 'table';

type Load = { status: 'loading' } | { status: 'loaded' } | { status: 'failed'; error: unknown };

const KEY_KINDS = new Set(['primary', 'unique']);
const keyTab = (kind: string): Tab => (kind === 'foreign' ? 'foreign' : kind === 'check' ? 'checks' : 'keys');

/** A column's type as the person reads it: its name as the engine writes it, its parameters, an array's brackets. */
export function typeText(t: ColumnType): string {
  if (t.name === '') return '';
  const name = t.schema !== '' ? `${t.schema}.${t.name}` : t.name;
  const params = [t.length ?? t.precision, t.precision !== null && t.length === null ? t.scale : null].filter((v): v is number => v !== null && !Number.isNaN(v));
  const values = t.values.length > 0 ? `(${t.values.map((v) => `'${v}'`).join(', ')})` : '';
  return `${name}${params.length > 0 ? `(${params.join(', ')})` : ''}${values}${t.array ? '[]' : ''}`;
}

/** Which grid column shows a problem's field. */
function colOfField(field: string): string {
  if (field === 'length' || field === 'precision' || field === 'scale' || field === 'values' || field === 'array') return 'type';
  return field;
}

export function Designer({ work, connId, connName, doc, features, active, outside, onRun }: {
  work: Client;
  connId: string;
  connName: string;
  doc: { id: string; ref: Ref; fresh: boolean };
  features: Feature[];
  active: boolean;
  /** Counts the changes made elsewhere on this page that reached this table. */
  outside: number;
  /** A change ran: what the program says to read again. */
  onRun: (docId: string, was: Ref, result: TableResult) => void;
}) {
  const { t, dt, lang } = useI18n();
  const offers = useMemo(() => offersOf(features), [features]);
  const [load, setLoad] = useState<Load>({ status: 'loading' });
  const [form, setForm] = useState<TableForm | null>(null);
  const [design, setDesign] = useState<Design | null>(null);
  const [round, setRound] = useState(0);
  const [tab, setTab] = useState<Tab>('columns');
  const [at, setAt] = useState<Record<string, { row: number; col: number }>>({});
  const [showProblems, setShowProblems] = useState(false);
  const [sources, setSources] = useState<OpSource[]>([]);
  const [refused, setRefused] = useState<{ source: OpSource | null; words: string; code: string } | null>(null);
  const [lost, setLost] = useState<EditLine[] | null>(null);
  const [changed, setChanged] = useState<'elsewhere' | 'page' | null>(null);
  const [result, setResult] = useState<TableResult | null>(null);
  /** A run's outcome is not known and the table has not been read since: the round it was so at, and whether Review SQL was asked meanwhile. */
  const [unsettled, setUnsettled] = useState<{ round: number; asked: boolean } | null>(null);
  const detailRef = useRef<HTMLElement>(null);
  const reviewRef = useRef<HTMLButtonElement>(null);

  const was = useRef(doc.ref);
  was.current = doc.ref;
  const fresh = doc.fresh;
  const onDone = (res: TableResult, _body: TablePlanBody) => {
    setResult(res);
    setLost(null);
    setRefused(null);
    setChanged(null);
    setShowProblems(false);
    onRun(doc.id, fresh ? (res.table ?? was.current) : was.current, res);
    setRound((n) => n + 1);
  };
  const f = useTableFlow(work, connId, onDone);

  // --- reading the table and its form -----------------------------------------
  const refKey = JSON.stringify([doc.ref.path, doc.ref.name, doc.fresh]);
  useEffect(() => {
    let gone = false;
    setLoad({ status: 'loading' });
    void (async () => {
      try {
        const fm = await work.post<TableForm>(connectionPath(connId, TABLE_FORM_PATH), { path: doc.ref.path });
        let d: Design;
        if (doc.fresh) d = freshDesign(doc.ref.path, fm);
        else {
          const def = await work.post<TableDef>(connectionPath(connId, TABLE_DESCRIBE_PATH), { path: doc.ref.path, kind: 'table', name: doc.ref.name });
          d = readDesign(doc.ref, def);
        }
        if (gone) return;
        // A read made after a run whose outcome is not known settles it.
        setUnsettled((u) => (u !== null && round > u.round ? null : u));
        setForm(fm);
        setDesign((before) => (doc.fresh && before && before.read === null && before.columns.length > 0 ? before : d));
        setLoad({ status: 'loaded' });
      } catch (error) {
        if (!gone) setLoad({ status: 'failed', error });
      }
    })();
    return () => {
      gone = true;
    };
    // The table's identity and the rounds asked are what is followed.
  }, [work, connId, refKey, round]);

  /** Reads the table again; staged edits are listed so that they can be made again. */
  const readAgain = () => {
    f.close();
    if (design && stagedCount(design) > 0) setLost(editLines(design));
    setChanged(null);
    setRefused(null);
    setShowProblems(false);
    setResult(null);
    setRound((n) => n + 1);
  };

  // A change made elsewhere on this page reached this table: read again at
  // once when nothing is staged; otherwise say so, and keep the staged edits.
  const seenOutside = useRef(outside);
  useEffect(() => {
    if (seenOutside.current === outside) return;
    seenOutside.current = outside;
    if (design && stagedCount(design) > 0) setChanged('page');
    else setRound((n) => n + 1);
  }, [outside]);

  // --- staging ---------------------------------------------------------------------
  const stage = (change: (d: Design) => Design) => {
    setDesign((d) => (d ? change(d) : d));
    setResult(null);
  };

  const flow = f.flow;
  // The plan's window says a run's outcome is not known: no plan of this table until it is read again.
  const runUnknown = !fresh && flow?.problem ? outcomeUnknownCode(flow.problem.code) : false;
  useEffect(() => {
    if (runUnknown) setUnsettled((u) => u ?? { round, asked: false });
  }, [runUnknown, round]);
  const problems = design && form ? problemsOf(design, form) : [];
  const staged = design ? stagedCount(design) : 0;
  const tableEdits = design ? tableChanged(design) : { name: false, comment: false, options: false };

  const review = () => {
    if (!design || !form) return;
    if (unsettled !== null) {
      setUnsettled({ ...unsettled, asked: true });
      return;
    }
    setRefused(null);
    const built = buildRequest(design, form, offers, '');
    if (!built.ok) {
      setShowProblems(true);
      const first = built.problems[0];
      if (first && first.part !== 'table') setTab(first.part === 'constraints' ? keyTab(design.constraints.find((c) => c.id === first.id)?.now.kind ?? '') : first.part);
      return;
    }
    setShowProblems(false);
    setSources(built.sources);
    void f.plan(built.body);
  };

  const backToEdits = (problem: TableProblem | null) => {
    if (problem) {
      const source = problem.op !== null ? (sources[problem.op] ?? null) : null;
      setRefused({ source, words: problem.words, code: problem.code });
      if (source && source.part !== 'table' && design) {
        setTab(source.part === 'constraints' ? keyTab(design.constraints.find((c) => c.id === source.id)?.now.kind ?? '') : source.part);
      } else if (source) setTab('table');
    }
    f.close();
    reviewRef.current?.focus();
  };

  const closeWindow = () => {
    if (flow?.phase === 'failed' && flow.problem?.code === 'structure_changed') setChanged('elsewhere');
    f.close();
  };

  // --- marks ----------------------------------------------------------------------
  const problemAt = (part: Part | 'table', id: string | null, col: string) =>
    showProblems && problems.some((p) => p.part === part && p.id === id && colOfField(p.field) === col);
  /** The person-written fields a refusal at a row points at, or the row's name. */
  const refusedAt = (part: Part, id: string, col: string) => {
    if (!refused?.source || refused.source.part !== part || refused.source.id !== id || !design) return false;
    if (part === 'columns') {
      const r = design.columns.find((c) => c.id === id);
      return r?.now.default?.kind === 'expression' ? col === 'default' : col === 'name';
    }
    if (part === 'constraints') {
      const r = design.constraints.find((c) => c.id === id);
      return r?.now.kind === 'check' ? col === 'expression' : col === 'name';
    }
    const r = design.indexes.find((c) => c.id === id);
    return r && r.now.condition !== '' && offers.condition ? col === 'condition' : col === 'name';
  };
  const marked = (part: Part) => (id: string, col: string) => problemAt(part, id, col) || refusedAt(part, id, col);

  // --- the detail's focus -------------------------------------------------------
  const focusDetail = (field: string) => {
    detailRef.current?.querySelector<HTMLElement>(`[data-field="${field}"]`)?.focus();
  };

  if (load.status === 'failed' && !design) {
    return (
      <div className="designer pad" data-testid="designer">
        <ErrorGuide
          error={load.error}
          testId="design-read-failed"
          action={
            <button type="button" className="btn btn-line" onClick={() => setRound((n) => n + 1)} data-testid="design-retry">
              {t('action.try_again')}
            </button>
          }
        />
      </div>
    );
  }
  if (!design || !form) return <Busy testId="design-loading">{t('design.reading')}</Busy>;

  const atOf = (k: string) => at[k] ?? { row: 0, col: 0 };
  const setAtOf = (k: string) => (p: { row: number; col: number }) => setAt((all) => ({ ...all, [k]: p }));
  const keysRows = design.constraints.filter((c) => keyTab(c.now.kind) === 'keys');
  const fkRows = design.constraints.filter((c) => c.now.kind === 'foreign');
  const checkRows = design.constraints.filter((c) => c.now.kind === 'check');
  const showChecks = offers.checks || checkRows.length > 0;
  const tabs: Array<{ id: Tab; label: string; count: number | null }> = [
    { id: 'columns', label: t('design.tab.columns'), count: design.columns.length },
    { id: 'keys', label: t('design.tab.keys'), count: keysRows.length },
    { id: 'foreign', label: t('design.tab.foreign'), count: fkRows.length },
    ...(showChecks ? [{ id: 'checks' as Tab, label: t('design.tab.checks'), count: checkRows.length }] : []),
    { id: 'indexes', label: t('design.tab.indexes'), count: design.indexes.length },
    { id: 'table', label: t('design.tab.table'), count: null },
  ];
  const shownTab = tabs.some((x) => x.id === tab) ? tab : 'columns';
  const hasPrimary = design.constraints.some((c) => c.now.kind === 'primary' && !c.dropped);

  // The row the detail shows: the current row of the grid shown.
  const curCol = design.columns[Math.min(atOf('columns').row, design.columns.length - 1)] ?? null;
  const curRows: Record<'keys' | 'foreign' | 'checks', ConRow[]> = { keys: keysRows, foreign: fkRows, checks: checkRows };
  const curKey = shownTab === 'keys' || shownTab === 'foreign' || shownTab === 'checks' ? (curRows[shownTab][Math.min(atOf(shownTab).row, curRows[shownTab].length - 1)] ?? null) : null;
  const curIdx = design.indexes[Math.min(atOf('indexes').row, design.indexes.length - 1)] ?? null;

  const tabFor: Record<Tab, Part | null> = { columns: 'columns', keys: 'constraints', foreign: 'constraints', checks: 'constraints', indexes: 'indexes', table: null };
  const curRowOf = (): { part: Part; id: string } | null => {
    if (shownTab === 'columns') return curCol ? { part: 'columns', id: curCol.id } : null;
    if (shownTab === 'indexes') return curIdx ? { part: 'indexes', id: curIdx.id } : null;
    if (curKey) return { part: 'constraints', id: curKey.id };
    return null;
  };
  const cur = curRowOf();
  const curState = cur ? stateOf(design, cur.part, cur.id) : null;

  const addFor = (k: Tab | KeyKind): void => {
    if (k === 'columns') {
      stage(addColumn);
      setAt((all) => ({ ...all, columns: { row: design.columns.length, col: 0 } }));
    } else if (k === 'indexes') {
      stage((d) => addIndex(d, form));
      setAt((all) => ({ ...all, indexes: { row: design.indexes.length, col: 0 } }));
    } else if (k === 'primary' || k === 'unique' || k === 'foreign' || k === 'check') {
      stage((d) => addConstraint(d, k));
      const tb = keyTab(k);
      setAt((all) => ({ ...all, [tb]: { row: curRows[tb as 'keys' | 'foreign' | 'checks'].length, col: 0 } }));
      setTab(tb);
    }
  };

  // --- the grids' columns ----------------------------------------------------------------
  const computed = (r: ColRow) => r.was?.generated != null;
  const columnCols: GridCol<ColRow>[] = [
    {
      key: 'name',
      title: t('design.col.name'),
      className: 'nm',
      view: (r) => <Shown text={r.now.name} oneLine className="mono" />,
      edit: (r) => ({ kind: 'text', value: r.now.name, mono: true, commit: (v) => stage((d) => editColumn(d, r.id, (c) => ({ ...c, name: v }))) }),
    },
    {
      key: 'type',
      title: t('design.col.type'),
      view: (r) => (
        <>
          <Shown text={typeText(r.now.type)} oneLine className="mono" />
          {computed(r) && <span className="chip">{t('design.computed')}</span>}
        </>
      ),
      edit: (r) => (computed(r) ? null : { kind: 'detail', field: 'type' }),
    },
    {
      key: 'nullable',
      title: t('design.col.nullable'),
      className: 'c',
      view: (r) => (
        <>
          {r.now.nullable && <Icon name="ok" size="xs" />}
          <span className="sr-only">{r.now.nullable ? t('design.yes') : t('design.no')}</span>
        </>
      ),
      edit: (r) => (computed(r) ? null : { kind: 'toggle', value: r.now.nullable, commit: (v) => stage((d) => editColumn(d, r.id, (c) => ({ ...c, nullable: v }))) }),
    },
    {
      key: 'default',
      title: t('design.col.default'),
      view: (r) => <DefaultView d={r.now.default} />,
      edit: (r) => (computed(r) ? null : { kind: 'detail', field: 'default' }),
    },
    ...(form.column.length > 0
      ? [
          {
            key: 'options',
            title: t('design.col.options'),
            view: (r: ColRow) => <span className="muted">{optionsText(form.column.filter((fd) => appliesTo(form, fd.key, classOf(form, r.now.type))), r.now.options, dt, t)}</span>,
            edit: (r: ColRow) => (computed(r) ? null : { kind: 'detail' as const, field: 'options' }),
          },
        ]
      : []),
    ...(offers.place
      ? [
          {
            key: 'place',
            title: t('design.col.place'),
            view: (r: ColRow) => <span className="muted">{placeText(design, r, t)}</span>,
            edit: (r: ColRow) => (computed(r) ? null : { kind: 'detail' as const, field: 'place' }),
          },
        ]
      : []),
    {
      key: 'comment',
      title: t('design.col.comment'),
      view: (r) => <Shown text={r.now.comment} oneLine />,
      edit: (r) => (computed(r) ? null : { kind: 'text', value: r.now.comment, commit: (v) => stage((d) => editColumn(d, r.id, (c) => ({ ...c, comment: v }))) }),
    },
  ];

  const names = (ids: string[]) => ids.map((id) => rowName(design, id)).join(', ');
  const keyCols: GridCol<ConRow>[] = [
    { key: 'kind', title: t('design.col.kind'), view: (r) => t(kindKey(r.now.kind)) },
    {
      key: 'name',
      title: t('design.col.name'),
      className: 'nm',
      view: (r) => <Shown text={r.now.name} oneLine className="mono" />,
      edit: (r) => (r.was ? null : { kind: 'text', value: r.now.name, mono: true, commit: (v) => stage((d) => editConstraint(d, r.id, (k) => ({ ...k, name: v }))) }),
    },
    {
      key: 'columns',
      title: t('design.col.columns'),
      view: (r) => (r.was && !KEY_KINDS.has(r.was.kind) ? <Shown text={r.was.definition ?? ''} oneLine className="mono" /> : <Shown text={names(r.now.columns)} oneLine className="mono" />),
      edit: (r) => (r.was ? null : { kind: 'detail', field: 'columns' }),
    },
  ];
  const fkCols: GridCol<ConRow>[] = [
    keyCols[1]!,
    keyCols[2]!,
    {
      key: 'target',
      title: t('design.col.target'),
      view: (r) => <Shown text={r.now.target ? r.now.target.name : ''} oneLine className="mono" />,
      edit: (r) => (r.was ? null : { kind: 'detail', field: 'target' }),
    },
    {
      key: 'target_columns',
      title: t('design.col.target_columns'),
      view: (r) => <Shown text={r.now.target_columns.join(', ')} oneLine className="mono" />,
      edit: (r) => (r.was ? null : { kind: 'detail', field: 'target_columns' }),
    },
    {
      key: 'on_update',
      title: t('design.col.on_update'),
      view: (r) => actionText(r.now.on_update, t),
      edit: (r) => (r.was ? null : { kind: 'select', value: r.now.on_update, options: actionOptions(form, t), commit: (v) => stage((d) => editConstraint(d, r.id, (k) => ({ ...k, on_update: v }))) }),
    },
    {
      key: 'on_delete',
      title: t('design.col.on_delete'),
      view: (r) => actionText(r.now.on_delete, t),
      edit: (r) => (r.was ? null : { kind: 'select', value: r.now.on_delete, options: actionOptions(form, t), commit: (v) => stage((d) => editConstraint(d, r.id, (k) => ({ ...k, on_delete: v }))) }),
    },
  ];
  const checkCols: GridCol<ConRow>[] = [
    keyCols[1]!,
    {
      key: 'expression',
      title: t('design.col.expression'),
      view: (r) => <Shown text={r.was ? (r.was.expression || r.was.definition || '') : r.now.expression} oneLine className="mono" />,
      edit: (r) => (r.was ? null : { kind: 'text', value: r.now.expression, mono: true, commit: (v) => stage((d) => editConstraint(d, r.id, (k) => ({ ...k, expression: v }))) }),
    },
  ];
  const indexCols: GridCol<IdxRow>[] = [
    {
      key: 'name',
      title: t('design.col.name'),
      className: 'nm',
      view: (r) => <Shown text={r.now.name} oneLine className="mono" />,
      edit: (r) =>
        r.was
          ? offers.renameIndex
            ? { kind: 'text', value: r.now.name, mono: true, commit: (v) => stage((d) => renameIndex(d, r.id, v)) }
            : null
          : { kind: 'text', value: r.now.name, mono: true, commit: (v) => stage((d) => editIndex(d, r.id, (x) => ({ ...x, name: v }))) },
    },
    {
      key: 'unique',
      title: t('design.col.unique'),
      className: 'c',
      view: (r) => (
        <>
          {r.now.unique && <Icon name="ok" size="xs" />}
          <span className="sr-only">{r.now.unique ? t('design.yes') : t('design.no')}</span>
        </>
      ),
      edit: (r) => (r.was ? null : { kind: 'toggle', value: r.now.unique, commit: (v) => stage((d) => editIndex(d, r.id, (x) => ({ ...x, unique: v }))) }),
    },
    {
      key: 'parts',
      title: t('design.col.parts'),
      view: (r) => <Shown text={partsText(design, r, t)} oneLine className="mono" />,
      edit: (r) => (r.was ? null : { kind: 'detail', field: 'parts' }),
    },
    ...(offers.condition
      ? [
          {
            key: 'condition',
            title: t('design.col.condition'),
            view: (r: IdxRow) => <Shown text={r.now.condition} oneLine className="mono" />,
            edit: (r: IdxRow) => (r.was ? null : { kind: 'text' as const, value: r.now.condition, mono: true, commit: (v: string) => stage((d) => editIndex(d, r.id, (x) => ({ ...x, condition: v }))) }),
          },
        ]
      : []),
    ...(form.index.length > 0
      ? [
          {
            key: 'options',
            title: t('design.col.options'),
            view: (r: IdxRow) => <span className="muted">{optionsText(form.index, r.now.options, dt, t)}</span>,
            edit: (r: IdxRow) => (r.was ? null : { kind: 'detail' as const, field: 'options' }),
          },
        ]
      : []),
  ];

  const grid = <R extends { id: string },>(k: Tab, part: Part, rows: R[], state: (r: R) => RowState, cols: GridCol<R>[], onAdd: (() => void) | null, label: string, empty: string) => (
    <DesignGrid
      part={k}
      label={label}
      rows={rows}
      rowId={(r) => r.id}
      rowState={state}
      cols={cols}
      at={atOf(k)}
      onAt={setAtOf(k)}
      onAdd={onAdd}
      onDrop={(r) => stage((d) => toggleDrop(d, part, r.id))}
      onRevert={(r) => stage((d) => revertRow(d, part, r.id))}
      onDetail={focusDetail}
      marked={marked(part)}
      empty={empty}
    />
  );

  const problemList = showProblems && problems.length > 0 && (
    <div className="note danger design-problems" role="alert" data-testid="design-problems">
      <Icon name="warn" size="s" />
      <div>
        <p>{t('design.problems.lead')}</p>
        <ul>
          {problems.map((p, i) => (
            <li key={i} data-testid="design-problem" data-part={p.part} data-id={p.id ?? ''} data-field={p.field} data-problem={p.problem}>
              <ProblemLine design={design} problem={p} />
            </li>
          ))}
        </ul>
      </div>
    </div>
  );

  const tabTools = (k: Tab) => {
    const part = tabFor[k];
    const curHere = part && cur && cur.part === part ? cur : null;
    return (
      <div className="tb design-tb" role="toolbar" aria-label={t('design.toolbar.rows')}>
        {k === 'columns' && (
          <AddButton what="column" label={t('design.add.column')} onClick={() => addFor('columns')} />
        )}
        {k === 'keys' && !hasPrimary && <AddButton what="primary" label={t('design.add.primary')} onClick={() => addFor('primary')} />}
        {k === 'keys' && <AddButton what="unique" label={t('design.add.unique')} onClick={() => addFor('unique')} />}
        {k === 'foreign' && <AddButton what="foreign" label={t('design.add.foreign')} onClick={() => addFor('foreign')} />}
        {k === 'checks' && offers.checks && <AddButton what="check" label={t('design.add.check')} onClick={() => addFor('check')} />}
        {k === 'indexes' && <AddButton what="index" label={t('design.add.index')} onClick={() => addFor('indexes')} />}
        {curHere && (
          <>
            <span className="sep" />
            <button
              type="button"
              className="btn btn-icon"
              onClick={() => stage((d) => toggleDrop(d, curHere.part, curHere.id))}
              title={t(curState === 'dropped' ? 'design.undrop_hint' : 'design.drop_hint')}
              data-testid="design-drop"
            >
              <Icon name="trash" />
              <span className="tl">{t(curState === 'dropped' ? 'design.undrop' : curState === 'added' ? 'design.remove' : 'design.drop')}</span>
            </button>
            <button
              type="button"
              className="btn btn-icon"
              disabled={curState === 'read'}
              onClick={() => stage((d) => revertRow(d, curHere.part, curHere.id))}
              title={t('design.revert_hint')}
              data-testid="design-revert"
            >
              <Icon name="x" />
              <span className="tl">{t('design.revert')}</span>
            </button>
          </>
        )}
        <span className="grow" />
        <span className="muted design-keys-hint">{t('design.keys_hint')}</span>
      </div>
    );
  };

  const title = fresh ? (design.name !== '' ? design.name : t('design.new_table')) : design.read?.name ?? doc.ref.name;
  const planWindow = flow && (
    <TablePlanWindow
      flow={flow}
      title={<Say k={fresh ? 'design.plan.title_new' : 'design.plan.title'} data={{ name: fresh ? design.name : (design.read?.name ?? doc.ref.name) }} />}
      runLabel={(plan) => (plan.confirms ? t('design.run.destroys') : fresh ? t('design.run.make') : t('design.run.change'))}
      onRun={() => void f.run()}
      onAgain={f.again}
      onAccept={f.accept}
      onReread={readAgain}
      onBack={() => backToEdits(flow.problem)}
      onClose={closeWindow}
    />
  );

  return (
    <div className="objdoc designer" data-testid="designer" data-fresh={fresh ? 'true' : 'false'} data-table={design.read?.name ?? ''} data-active={active ? 'true' : undefined}>
      <div className="objhead">
        <Icon name="edit" className="k-table" />
        <span className="crumb">
          <Shown text={connName} oneLine />
          {doc.ref.path.map((p, i) => (
            <span key={i} className="crumb-part">
              <Icon name="chev-r" size="xs" />
              <Shown text={p} oneLine />
            </span>
          ))}
          <Icon name="chev-r" size="xs" />
        </span>
        <h2 className="obj-title" data-testid="design-title">
          <Shown text={title} className="name" />
          <span className="kind">{fresh ? t('design.kind_new') : t('design.kind')}</span>
        </h2>
      </div>

      <div className="tb design-main-tb" role="toolbar" aria-label={t('design.toolbar')}>
        <label className="design-namefield">
          <span className="lbl">{t('design.name')}</span>
          <input
            type="text"
            value={design.name}
            onChange={(e) => stage((d) => setName(d, e.target.value))}
            spellCheck={false}
            autoComplete="off"
            className={tableEdits.name ? 'changed' : undefined}
            aria-invalid={problemAt('table', null, 'name') ? true : undefined}
            data-testid="design-name"
          />
        </label>
        <span className="sep" />
        <button ref={reviewRef} type="button" className="btn btn-primary" onClick={review} disabled={staged === 0 && !fresh} data-testid="design-review">
          <Icon name="run" size="s" />
          {t('design.review')}
        </button>
        <button
          type="button"
          className="btn btn-line"
          disabled={staged === 0}
          onClick={() => {
            setDesign(design.read ? readDesign(doc.ref, design.read) : freshDesign(doc.ref.path, form));
            setShowProblems(false);
            setRefused(null);
          }}
          data-testid="design-discard"
        >
          {t('design.discard')}
        </button>
        <button type="button" className="btn btn-icon" onClick={readAgain} disabled={fresh} title={t('design.reread_hint')} aria-label={t('design.reread')} data-testid="design-reread">
          <Icon name="refresh" />
          <span className="tl">{t('design.reread')}</span>
        </button>
        {load.status === 'loading' && <Busy testId="design-rereading">{t('design.reading')}</Busy>}
      </div>

      {load.status === 'failed' && (
        <div className="pad">
          <ErrorGuide
            error={load.error}
            testId="design-read-failed"
            action={
              <button type="button" className="btn btn-line" onClick={() => setRound((n) => n + 1)} data-testid="design-retry">
                {t('action.try_again')}
              </button>
            }
          />
        </div>
      )}
      {changed && (
        <div className="note danger strip" role="alert" data-testid="design-changed" data-why={changed}>
          <Icon name="warn" size="s" />
          <p>{t(changed === 'page' ? 'design.changed.page' : 'design.changed.elsewhere')}</p>
          <button type="button" className="btn btn-line" onClick={readAgain} data-testid="design-reread-now">
            {t('design.fix.reread')}
          </button>
        </div>
      )}
      {unsettled !== null && !flow && (
        <div className="note danger strip" role="alert" data-testid="design-unsettled" data-asked={unsettled.asked ? 'true' : 'false'}>
          <Icon name="warn" size="s" />
          <p>
            {t('design.unsettled')}
            {unsettled.asked && ` ${t('design.unsettled.asked')}`}
          </p>
          <button type="button" className="btn btn-line" onClick={readAgain} data-testid="design-unsettled-reread">
            {t('design.fix.reread')}
          </button>
        </div>
      )}
      {lost && lost.length > 0 && (
        <div className="note strip design-lost" data-testid="design-lost">
          <Icon name="info" size="s" />
          <div>
            <p>{t('design.lost.lead')}</p>
            <ul>
              {lost.map((l, i) => (
                <li key={i} data-testid="design-lost-edit" data-part={l.part} data-state={l.state}>
                  <LostLine line={l} />
                </li>
              ))}
            </ul>
          </div>
          <button type="button" className="btn btn-icon" onClick={() => setLost(null)} aria-label={t('note.dismiss')} title={t('note.dismiss')} data-testid="design-lost-close">
            <Icon name="x" size="s" />
          </button>
        </div>
      )}
      {result && (
        <div className={`note strip${result.warnings.length > 0 ? ' warn' : ' ok'}`} role="status" data-testid="design-result">
          <Icon name={result.warnings.length > 0 ? 'warn' : 'ok'} size="s" />
          <div>
            <p>{t(result.warnings.length > 0 ? 'design.done.warnings' : 'design.done')}</p>
            {result.warnings.length > 0 && (
              <ul>
                {result.warnings.map((w, i) => (
                  <li key={i} data-testid="design-warning">
                    <Shown text={w} className="engine-words" />
                  </li>
                ))}
                {result.warnings_cut && <li className="muted">{t('design.done.warnings_cut')}</li>}
              </ul>
            )}
          </div>
          <button type="button" className="btn btn-icon" onClick={() => setResult(null)} aria-label={t('note.dismiss')} title={t('note.dismiss')} data-testid="design-result-close">
            <Icon name="x" size="s" />
          </button>
        </div>
      )}
      {refused && (
        <div className="note danger strip" role="alert" data-testid="design-refused" data-code={refused.code}>
          <Icon name="warn" size="s" />
          <p>
            <span>{t(refused.source ? 'design.refused.at' : 'design.refused')} </span>
            {refused.source && refused.source.part !== 'table' && refused.source.id && (
              <>
                <Shown text={partName(design, refused.source.part, refused.source.id)} oneLine className="mono" />
                <span>: </span>
              </>
            )}
            <Shown text={refused.words} className="engine-words" />
          </p>
        </div>
      )}
      {problemList}

      <div className="tabs" role="tablist" aria-label={t('design.tabs')}>
        {tabs.map((x) => (
          <button
            key={x.id}
            type="button"
            role="tab"
            className={`tab${shownTab === x.id ? ' on' : ''}`}
            aria-selected={shownTab === x.id}
            tabIndex={shownTab === x.id ? 0 : -1}
            onClick={() => setTab(x.id)}
            onKeyDown={(e) => {
              if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
              e.preventDefault();
              const i = tabs.findIndex((y) => y.id === shownTab);
              const next = tabs[(i + (e.key === 'ArrowRight' ? 1 : tabs.length - 1)) % tabs.length]!;
              setTab(next.id);
              e.currentTarget.parentElement?.querySelector<HTMLElement>(`[data-tab="${next.id}"]`)?.focus();
            }}
            data-tab={x.id}
            data-testid="design-tab"
          >
            {x.label}
            {x.count !== null && <span className="c">{numberText(x.count, lang)}</span>}
            {tabStaged(design, x.id) > 0 && <span className="c staged">{numberText(tabStaged(design, x.id), lang)}</span>}
          </button>
        ))}
      </div>

      <div className="tab-body design-body" role="tabpanel" aria-label={tabs.find((x) => x.id === shownTab)?.label}>
        {shownTab !== 'table' && tabTools(shownTab)}
        {shownTab === 'columns' && grid('columns', 'columns', design.columns, columnState, columnCols, () => addFor('columns'), t('design.tab.columns'), t('design.empty.columns'))}
        {shownTab === 'keys' && grid('keys', 'constraints', keysRows, constraintState, keyCols, () => addFor('unique'), t('design.tab.keys'), t('design.empty.keys'))}
        {shownTab === 'foreign' && grid('foreign', 'constraints', fkRows, constraintState, fkCols, () => addFor('foreign'), t('design.tab.foreign'), t('design.empty.foreign'))}
        {shownTab === 'checks' && grid('checks', 'constraints', checkRows, constraintState, checkCols, offers.checks ? () => addFor('check') : null, t('design.tab.checks'), t('design.empty.checks'))}
        {shownTab === 'indexes' && grid('indexes', 'indexes', design.indexes, indexState, indexCols, () => addFor('indexes'), t('design.tab.indexes'), t('design.empty.indexes'))}
        {shownTab === 'table' && <TablePane design={design} form={form} changed={tableEdits} stage={stage} />}

        {shownTab === 'columns' && curCol && (
          <section ref={detailRef} className="detail design-detail" aria-label={t('design.detail')} data-testid="design-detail" data-id={curCol.id}>
            <ColumnDetail design={design} form={form} row={curCol} offers={offers} stage={stage} problems={showProblems ? problems : []} />
          </section>
        )}
        {(shownTab === 'keys' || shownTab === 'foreign' || shownTab === 'checks') && curKey && (
          <section ref={detailRef} className="detail design-detail" aria-label={t('design.detail')} data-testid="design-detail" data-id={curKey.id}>
            <KeyDetail work={work} connId={connId} design={design} form={form} row={curKey} stage={stage} />
          </section>
        )}
        {shownTab === 'indexes' && curIdx && (
          <section ref={detailRef} className="detail design-detail" aria-label={t('design.detail')} data-testid="design-detail" data-id={curIdx.id}>
            <IndexDetail design={design} form={form} row={curIdx} offers={offers} stage={stage} />
          </section>
        )}
      </div>

      <div className="foot" data-testid="design-status" data-staged={staged}>
        <span className="cell">{staged === 0 ? t('design.staged_none') : t('design.staged', { n: numberText(staged, lang) })}</span>
        {form.types_cut && (
          <span className="cell warn" data-testid="design-types-cut">
            {t('design.types_cut')}
          </span>
        )}
        <span className="grow" />
        <span className="cell">{t('design.foot.hint')}</span>
      </div>
      {planWindow}
    </div>
  );
}

function stateOf(d: Design, part: Part, id: string): RowState | null {
  if (part === 'columns') {
    const r = d.columns.find((c) => c.id === id);
    return r ? columnState(r) : null;
  }
  if (part === 'constraints') {
    const r = d.constraints.find((c) => c.id === id);
    return r ? constraintState(r) : null;
  }
  const r = d.indexes.find((c) => c.id === id);
  return r ? indexState(r) : null;
}

function tabStaged(d: Design, tab: Tab): number {
  if (tab === 'columns') return d.columns.filter((r) => columnState(r) !== 'read').length;
  if (tab === 'indexes') return d.indexes.filter((r) => indexState(r) !== 'read').length;
  if (tab === 'table') {
    const c = tableChanged(d);
    return (c.comment ? 1 : 0) + (c.options ? 1 : 0);
  }
  return d.constraints.filter((r) => keyTab(r.now.kind) === tab && constraintState(r) !== 'read').length;
}

function partName(d: Design, part: Part, id: string): string {
  if (part === 'columns') return d.columns.find((c) => c.id === id)?.now.name ?? '';
  if (part === 'constraints') return d.constraints.find((c) => c.id === id)?.now.name ?? '';
  return d.indexes.find((c) => c.id === id)?.now.name ?? '';
}

function kindKey(kind: string): TextKey {
  if (kind === 'primary' || kind === 'unique' || kind === 'foreign' || kind === 'check') return `design.kind.${kind}` as TextKey;
  return 'design.kind.other';
}

const ACTIONS = new Set(['no_action', 'restrict', 'cascade', 'set_null', 'set_default']);

function actionText(a: string, t: (k: TextKey) => string): string {
  if (a === '') return t('design.action.default');
  return ACTIONS.has(a) ? t(`design.action.${a}` as TextKey) : a;
}

function actionOptions(form: TableForm, t: (k: TextKey) => string): Opt[] {
  return [{ value: '', label: t('design.action.default') }, ...form.actions.map((a) => ({ value: a, label: actionText(a, t) }))];
}

/** A field's choice in the person's words: the driver's text, or the value itself, or the engine's default. */
function choiceText(f: Field, value: string, dt: (k: string) => string, t: (k: TextKey) => string): string {
  const c = f.choices.find((x) => x.value === value);
  if (c && c.label !== '') return dt(c.label);
  return value !== '' ? value : t('design.option.engine_default');
}

/** The engine's choices of a part that differ from their start, in short. */
function optionsText(fields: Field[], given: Record<string, string>, dt: (k: string) => string, t: (k: TextKey) => string): string {
  const out: string[] = [];
  for (const f of fields) {
    const v = given[f.key];
    if (v === undefined) continue;
    if (f.kind === 'toggle') {
      if (v === 'true') out.push(dt(f.label));
    } else if (v !== '' && v !== (f.default ?? '')) out.push(`${dt(f.label)}: ${choiceText(f, v, dt, t)}`);
  }
  return out.join(', ');
}

function placeText(d: Design, r: ColRow, t: (k: TextKey, v?: Record<string, string>) => string): string {
  if (!r.place) return '';
  if ('first' in r.place) return t('design.place.first');
  return t('design.place.after', { name: rowName(d, r.place.after) });
}

function partsText(d: Design, r: IdxRow, t: (k: TextKey) => string): string {
  if (r.was && r.was.parts.some((p) => p.expression)) return r.was.definition ?? r.was.parts.map((p) => p.expression || p.column).join(', ');
  return r.now.parts.map((p) => `${rowName(d, p.column)}${p.length !== null ? `(${p.length})` : ''}${p.descending ? ` ${t('design.part.desc_short')}` : ''}`).join(', ');
}

function DefaultView({ d }: { d: { kind: string; text: string } | null }) {
  const { t } = useI18n();
  if (!d) return null;
  if (d.kind === 'null') return <span className="mono">NULL</span>;
  return (
    <>
      <Shown text={d.text} oneLine className="mono" />
      <span className="chip">{t(d.kind === 'expression' ? 'design.default.expression_short' : 'design.default.value_short')}</span>
    </>
  );
}

function AddButton({ what, label, onClick }: { what: string; label: string; onClick: () => void }) {
  return (
    <button type="button" className="btn btn-icon" onClick={onClick} title={label} data-testid="design-add" data-what={what}>
      <Icon name="plus" />
      <span className="tl">{label}</span>
    </button>
  );
}

const PROBLEM_PARTS: Record<Problem['part'], TextKey> = {
  table: 'design.part.table',
  columns: 'design.part.column',
  constraints: 'design.part.constraint',
  indexes: 'design.part.index',
};

function ProblemLine({ design, problem }: { design: Design; problem: Problem }) {
  const { t } = useI18n();
  const name = problem.id ? partName(design, problem.part as Part, problem.id) : '';
  return (
    <>
      <span className="muted">{t(PROBLEM_PARTS[problem.part])} </span>
      {name !== '' && <Shown text={name} oneLine className="mono" />}
      <span>{name !== '' ? ': ' : ''}{t(`design.problem.key.${problem.problem}` as TextKey)}</span>
    </>
  );
}

const LOST_PARTS: Record<EditLine['part'], TextKey> = {
  table: 'design.part.table',
  name: 'design.lost.name',
  comment: 'design.lost.comment',
  options: 'design.lost.options',
  columns: 'design.part.column',
  constraints: 'design.part.constraint',
  indexes: 'design.part.index',
};

function LostLine({ line }: { line: EditLine }) {
  const { t } = useI18n();
  return (
    <>
      <span>{t(LOST_PARTS[line.part])} </span>
      {line.name !== '' && <Shown text={line.name} oneLine className="mono" />}
      <span className="chip">{t(`design.state.${line.state}` as TextKey)}</span>
    </>
  );
}

// --- the table's own comment and choices ------------------------------------------------------

function FieldInput({ field, value, onChange, testId, changed }: { field: Field; value: string; onChange: (v: string) => void; testId: string; changed?: boolean }) {
  const { t, dt } = useI18n();
  const help = field.help !== '' ? dt(field.help) : '';
  if (field.kind === 'toggle') {
    return (
      <label className={`design-field check${changed ? ' changed' : ''}`} title={help || undefined}>
        <input type="checkbox" checked={value === 'true'} onChange={(e) => onChange(e.target.checked ? 'true' : 'false')} data-testid={testId} data-key={field.key} data-field={`opt:${field.key}`} />
        <span>{dt(field.label)}</span>
      </label>
    );
  }
  if (field.kind === 'choice') {
    const opts: Opt[] = field.choices.map((c) => ({ value: c.value, label: choiceText(field, c.value, dt, t) }));
    if (!field.choices.some((c) => c.value === value)) opts.unshift({ value, label: choiceText(field, value, dt, t) });
    return (
      <label className={`design-field${changed ? ' changed' : ''}`} title={help || undefined}>
        <span className="lbl">{dt(field.label)}</span>
        <select value={value} onChange={(e) => onChange(e.target.value)} data-testid={testId} data-key={field.key} data-field={`opt:${field.key}`}>
          <Options options={opts} />
        </select>
      </label>
    );
  }
  return (
    <label className={`design-field${changed ? ' changed' : ''}`} title={help || undefined}>
      <span className="lbl">{dt(field.label)}</span>
      <input type="text" value={value} onChange={(e) => onChange(e.target.value)} spellCheck={false} autoComplete="off" data-testid={testId} data-key={field.key} data-field={`opt:${field.key}`} />
    </label>
  );
}

function TablePane({ design, form, changed, stage }: { design: Design; form: TableForm; changed: { comment: boolean; options: boolean }; stage: (c: (d: Design) => Design) => void }) {
  const { t } = useI18n();
  const shown = form.table.filter((f) => isShown(f, design.options, form.table));
  return (
    <div className="design-table pad" data-testid="design-table">
      <label className={`design-field wide${changed.comment ? ' changed' : ''}`}>
        <span className="lbl">{t('design.comment')}</span>
        <textarea value={design.comment} onChange={(e) => stage((d) => setComment(d, e.target.value))} rows={2} spellCheck={false} data-testid="design-comment" />
      </label>
      {shown.length > 0 && (
        <fieldset className="design-options">
          <legend>{t('design.table_options')}</legend>
          {shown.map((f) => (
            <FieldInput key={f.key} field={f} value={design.options[f.key] ?? ''} onChange={(v) => stage((d) => setOption(d, f.key, v))} testId="design-option" />
          ))}
        </fieldset>
      )}
    </div>
  );
}

// --- a column's detail -------------------------------------------------------------------------

/** A number typed as text: kept as typed while it is not a whole number, so the field can say why. */
function NumberField({ label, value, hint, bad, field, onChange }: { label: string; value: number | null; hint: string; bad: boolean; field: string; onChange: (v: number | null) => void }) {
  const [text, setText] = useState(value === null || Number.isNaN(value) ? '' : String(value));
  useEffect(() => {
    const now = paramOfText(text);
    if (!(now === value || (Number.isNaN(now) && Number.isNaN(value)))) setText(value === null || Number.isNaN(value) ? '' : String(value));
    // Follows the value from outside (a row taken back, another type).
  }, [value]);
  return (
    <label className="design-field small">
      <span className="lbl">{label}</span>
      <input
        type="text"
        inputMode="numeric"
        value={text}
        onChange={(e) => {
          setText(e.target.value);
          onChange(paramOfText(e.target.value));
        }}
        aria-invalid={bad ? true : undefined}
        spellCheck={false}
        autoComplete="off"
        data-testid="design-field"
        data-field={field}
      />
      <span className="muted hint">{hint}</span>
    </label>
  );
}

/** The values of an enum or a set, one a line. */
function ValuesField({ values, bad, onChange }: { values: string[]; bad: boolean; onChange: (v: string[]) => void }) {
  const { t } = useI18n();
  const [text, setText] = useState(values.join('\n'));
  useEffect(() => {
    const now = valuesOfText(text);
    if (now.length !== values.length || now.some((v, i) => v !== values[i])) setText(values.join('\n'));
  }, [values]);
  return (
    <label className="design-field wide">
      <span className="lbl">{t('design.values')}</span>
      <textarea
        value={text}
        rows={3}
        onChange={(e) => {
          setText(e.target.value);
          onChange(valuesOfText(e.target.value));
        }}
        aria-invalid={bad ? true : undefined}
        spellCheck={false}
        data-testid="design-field"
        data-field="values"
      />
      <span className="muted hint">{t('design.values_hint')}</span>
    </label>
  );
}

const PARAM_KEYS: Record<Param, TextKey> = { length: 'design.param.length', precision: 'design.param.precision', scale: 'design.param.scale' };

function ColumnDetail({ design, form, row, offers, stage, problems }: {
  design: Design;
  form: TableForm;
  row: ColRow;
  offers: { place: boolean };
  stage: (c: (d: Design) => Design) => void;
  problems: Problem[];
}) {
  const { t, lang } = useI18n();
  const c = row.now;
  const info = typeInfo(form, c.type);
  const cls = classOf(form, c.type);
  const state = columnState(row);
  const bad = (field: string) => problems.find((p) => p.part === 'columns' && p.id === row.id && p.field === field);
  const edit = (change: (x: typeof c) => typeof c) => stage((d) => editColumn(d, row.id, change));
  const say = (p: Problem | undefined) => (p ? <span className="err" data-testid="design-field-problem">{t(`design.problem.key.${p.problem}` as TextKey)}</span> : null);
  const head = (
    <div className="panel-head">
      <Icon name="column" size="s" />
      <span className="title">{t('design.detail.column')}</span>
      <Shown text={c.name} oneLine className="mono" />
      <span className="chip">{t(`design.state.${state}` as TextKey)}</span>
    </div>
  );
  if (state === 'dropped') {
    return (
      <>
        {head}
        <p className="muted pad">{t('design.detail.dropped')}</p>
      </>
    );
  }
  if (row.was?.generated != null) {
    return (
      <>
        {head}
        <div className="pad">
          <p className="muted">{t('design.computed_note')}</p>
          <pre className="sql-text">
            <Shown text={row.was.generated} />
          </pre>
        </div>
      </>
    );
  }
  const choice = defaultChoice(c.default);
  const options = form.column.filter((fd) => appliesTo(form, fd.key, cls) && isShown(fd, c.options, form.column));
  const others = columnChoices(design).filter((x) => x.id !== row.id);
  const placeValue = row.place === null ? '' : 'first' in row.place ? ':first' : row.place.after;
  const typeOpts: Opt[] = [];
  if (c.type.name === '') typeOpts.push({ value: '', label: t('design.type.choose') });
  else if (!info) typeOpts.push({ value: typeKey(c.type), label: typeText(c.type), group: t('design.types.as_read') });
  for (const x of form.types) typeOpts.push({ value: typeKey(x), label: x.own ? `${x.schema}.${x.name}` : x.name, group: x.own ? t('design.types.own') : t('design.types.engine') });
  const params = paramsOf(info);
  return (
    <>
      {head}
      <div className="design-fields">
        <label className="design-field">
          <span className="lbl">{t('design.col.type')}</span>
          <select
            value={c.type.name === '' ? '' : typeKey(c.type)}
            onChange={(e) => {
              const next = form.types.find((x) => typeKey(x) === e.target.value);
              if (next) stage((d) => setColumnType(d, form, row.id, next));
              else if (row.was && e.target.value === typeKey(row.was.type)) edit((x) => ({ ...x, type: { ...row.was!.type, values: [...row.was!.type.values] } }));
            }}
            aria-invalid={bad('type') ? true : undefined}
            data-testid="design-field"
            data-field="type"
          >
            <Options options={typeOpts} />
          </select>
          {say(bad('type'))}
        </label>
        {(Object.keys(params) as Param[]).map((p) => (
          <NumberField
            key={`${row.id}:${p}`}
            label={t(PARAM_KEYS[p])}
            value={c.type[p]}
            hint={t(params[p]!.required ? 'design.param.bounds_required' : 'design.param.bounds', { min: numberText(params[p]!.min, lang), max: numberText(params[p]!.max, lang) })}
            bad={bad(p) !== undefined}
            field={p}
            onChange={(v) => edit((x) => ({ ...x, type: { ...x.type, [p]: v } }))}
          />
        ))}
        {(Object.keys(params) as Param[]).map((p) => (bad(p) ? <span key={`e${p}`}>{say(bad(p))}</span> : null))}
        {info?.values && <ValuesField key={`${row.id}:values`} values={c.type.values} bad={bad('values') !== undefined} onChange={(v) => edit((x) => ({ ...x, type: { ...x.type, values: v } }))} />}
        {say(bad('values'))}
        {info?.array && (
          <label className="design-field check">
            <input type="checkbox" checked={c.type.array} onChange={(e) => edit((x) => ({ ...x, type: { ...x.type, array: e.target.checked } }))} data-testid="design-field" data-field="array" />
            <span>{t('design.array')}</span>
          </label>
        )}
        <label className="design-field check">
          <input type="checkbox" checked={c.nullable} onChange={(e) => edit((x) => ({ ...x, nullable: e.target.checked }))} data-testid="design-field" data-field="nullable" />
          <span>{t('design.col.nullable')}</span>
        </label>
        <label className="design-field">
          <span className="lbl">{t('design.col.default')}</span>
          <select
            value={choice}
            onChange={(e) => edit((x) => ({ ...x, default: withDefault(e.target.value as DefaultChoice, x.default?.text ?? '') }))}
            aria-invalid={bad('default') ? true : undefined}
            data-testid="design-field"
            data-field="default"
          >
            {DEFAULT_CHOICES.map((k) => (
              <option key={k} value={k}>
                {t(`design.default.${k}` as TextKey)}
              </option>
            ))}
          </select>
        </label>
        {(choice === 'value' || choice === 'expression') && (
          <label className="design-field wide">
            <span className="lbl">{t(choice === 'value' ? 'design.default.value_text' : 'design.default.expression_text')}</span>
            <input
              type="text"
              value={c.default?.text ?? ''}
              onChange={(e) => edit((x) => ({ ...x, default: withDefault(choice, e.target.value) }))}
              className="mono"
              spellCheck={false}
              autoComplete="off"
              aria-invalid={bad('default') ? true : undefined}
              data-testid="design-field"
              data-field="default_text"
            />
            <span className="muted hint">{t(choice === 'value' ? 'design.default.value_hint' : 'design.default.expression_hint')}</span>
          </label>
        )}
        {say(bad('default'))}
        {options.length > 0 && (
          <div className="design-options-row" data-field="options" tabIndex={-1}>
            {options.map((fd) => (
              <FieldInput key={fd.key} field={fd} value={c.options[fd.key] ?? ''} onChange={(v) => edit((x) => ({ ...x, options: { ...x.options, [fd.key]: v } }))} testId="design-field" />
            ))}
          </div>
        )}
        {offers.place && (
          <label className="design-field">
            <span className="lbl">{t('design.col.place')}</span>
            <select
              value={placeValue}
              onChange={(e) => {
                const v = e.target.value;
                stage((d) => setPlace(d, row.id, v === '' ? null : v === ':first' ? { first: true } : { after: v }));
              }}
              data-testid="design-field"
              data-field="place"
            >
              <option value="">{t(row.was ? 'design.place.keep' : 'design.place.last')}</option>
              <option value=":first">{t('design.place.first')}</option>
              {others.map((o) => (
                <option key={o.id} value={o.id}>
                  {t('design.place.after', { name: o.name })}
                </option>
              ))}
            </select>
          </label>
        )}
        <label className="design-field wide">
          <span className="lbl">{t('design.col.comment')}</span>
          <input type="text" value={c.comment} onChange={(e) => edit((x) => ({ ...x, comment: e.target.value }))} spellCheck={false} autoComplete="off" data-testid="design-field" data-field="comment" />
        </label>
      </div>
    </>
  );
}

// --- a key's detail ---------------------------------------------------------------------------------

/** Columns chosen in order: added from a list, taken out, moved up. */
function ColumnsPicker({ choices, chosen, field, onChange, extra }: {
  choices: Array<{ id: string; name: string }>;
  chosen: string[];
  field: string;
  onChange: (ids: string[]) => void;
  /** Controls beside each chosen column (an index part's order and length). */
  extra?: (id: string, i: number) => ReactNode;
}) {
  const { t } = useI18n();
  const nameOf = (id: string) => choices.find((c) => c.id === id)?.name ?? id.slice(2);
  const left = choices.filter((c) => !chosen.includes(c.id));
  return (
    <div className="design-picker" data-testid="design-picker" data-field-of={field}>
      <ol>
        {chosen.map((id, i) => (
          <li key={id} data-testid="design-picked">
            <Shown text={nameOf(id)} oneLine className="mono" />
            {extra?.(id, i)}
            <button type="button" className="btn btn-icon" disabled={i === 0} onClick={() => onChange([...chosen.slice(0, i - 1), id, chosen[i - 1]!, ...chosen.slice(i + 1)])} aria-label={t('design.pick.up')} title={t('design.pick.up')}>
              <Icon name="sortu" size="s" />
            </button>
            <button type="button" className="btn btn-icon" onClick={() => onChange(chosen.filter((x) => x !== id))} aria-label={t('design.pick.remove')} title={t('design.pick.remove')} data-testid="design-pick-remove">
              <Icon name="x" size="s" />
            </button>
          </li>
        ))}
      </ol>
      <select
        value=""
        onChange={(e) => {
          if (e.target.value !== '') onChange([...chosen, e.target.value]);
        }}
        aria-label={t('design.pick.add')}
        data-testid="design-field"
        data-field={field}
      >
        <option value="">{t('design.pick.add')}</option>
        {left.map((c) => (
          <option key={c.id} value={c.id}>
            {c.name}
          </option>
        ))}
      </select>
    </div>
  );
}

function KeyDetail({ work, connId, design, form, row, stage }: {
  work: Client;
  connId: string;
  design: Design;
  form: TableForm;
  row: ConRow;
  stage: (c: (d: Design) => Design) => void;
}) {
  const { t } = useI18n();
  const k = row.now;
  const state = constraintState(row);
  const edit = (change: (x: typeof k) => typeof k) => stage((d) => editConstraint(d, row.id, change));
  const head = (
    <div className="panel-head">
      <Icon name="key" size="s" />
      <span className="title">{t(kindKey(k.kind))}</span>
      <Shown text={k.name} oneLine className="mono" />
      <span className="chip">{t(`design.state.${state}` as TextKey)}</span>
    </div>
  );
  if (row.was) {
    return (
      <>
        {head}
        <div className="pad">
          {row.was.definition && (
            <pre className="sql-text">
              <Shown text={row.was.definition} />
            </pre>
          )}
          <p className="muted">{t(state === 'dropped' ? 'design.detail.dropped' : 'design.detail.key_read')}</p>
        </div>
      </>
    );
  }
  return (
    <>
      {head}
      <div className="design-fields">
        <label className="design-field">
          <span className="lbl">{t('design.col.name')}</span>
          <input type="text" value={k.name} onChange={(e) => edit((x) => ({ ...x, name: e.target.value }))} className="mono" spellCheck={false} autoComplete="off" placeholder={t('design.name_engine')} data-testid="design-field" data-field="name" />
        </label>
        {k.kind === 'check' ? (
          <label className="design-field wide">
            <span className="lbl">{t('design.col.expression')}</span>
            <textarea value={k.expression} onChange={(e) => edit((x) => ({ ...x, expression: e.target.value }))} rows={2} className="mono" spellCheck={false} data-testid="design-field" data-field="expression" />
          </label>
        ) : (
          <div className="design-field wide">
            <span className="lbl">{t('design.col.columns')}</span>
            <ColumnsPicker choices={columnChoices(design)} chosen={k.columns} field="columns" onChange={(ids) => edit((x) => ({ ...x, columns: ids }))} />
          </div>
        )}
        {k.kind === 'foreign' && <ForeignFields work={work} connId={connId} design={design} form={form} row={row} edit={edit} />}
      </div>
    </>
  );
}

function ForeignFields({ work, connId, design, form, row, edit }: {
  work: Client;
  connId: string;
  design: Design;
  form: TableForm;
  row: ConRow;
  edit: (change: (x: ConRow['now']) => ConRow['now']) => void;
}) {
  const { t } = useI18n();
  const k = row.now;
  const container = design.ref.path;
  const [tables, setTables] = useState<string[] | null>(null);
  const [targetCols, setTargetCols] = useState<Record<string, string[] | 'failed'>>({});
  const [name, setNameText] = useState(k.target?.name ?? '');
  const listId = `fk-${row.id}`;

  useEffect(() => {
    let gone = false;
    work
      .post<ListAnswer>(connectionPath(connId, '/list'), { path: container, kinds: ['table'] })
      .then((a) => {
        if (!gone) setTables(a.objects.filter((o) => !o.container).map((o) => o.name));
      })
      .catch(() => {
        if (!gone) setTables([]);
      });
    return () => {
      gone = true;
    };
    // The container is what is listed.
  }, [work, connId, JSON.stringify(container)]);

  const target = k.target?.name ?? '';
  const self = target !== '' && target === design.name;
  useEffect(() => {
    if (target === '' || self || targetCols[target]) return;
    let gone = false;
    work
      .post<TableDef>(connectionPath(connId, TABLE_DESCRIBE_PATH), { path: container, kind: 'table', name: target })
      .then((def) => {
        if (!gone) setTargetCols((all) => ({ ...all, [target]: def.columns.map((c) => c.name) }));
      })
      .catch(() => {
        if (!gone) setTargetCols((all) => ({ ...all, [target]: 'failed' }));
      });
    return () => {
      gone = true;
    };
  }, [target, self]);

  const known = self ? columnChoices(design).map((c) => c.name) : targetCols[target];
  const choose = (v: string) => {
    setNameText(v);
    edit((x) => ({ ...x, target: v === '' ? null : { path: [...container], kind: 'table', name: v }, target_columns: [] }));
  };
  return (
    <>
      <label className="design-field">
        <span className="lbl">{t('design.col.target')}</span>
        <input type="text" list={listId} value={name} onChange={(e) => choose(e.target.value)} className="mono" spellCheck={false} autoComplete="off" data-testid="design-field" data-field="target" />
        <datalist id={listId}>
          {(tables ?? []).map((n) => (
            <option key={n} value={n} />
          ))}
        </datalist>
      </label>
      {target !== '' && (
        <div className="design-field wide">
          <span className="lbl">{t('design.col.target_columns')}</span>
          <div className="design-targets" data-field="target_columns" tabIndex={-1}>
            {k.columns.map((id, i) => (
              <label key={id} className="design-field small">
                <span className="lbl">
                  <Say k="design.fk.refers" data={{ name: rowName(design, id) }} />
                </span>
                {Array.isArray(known) ? (
                  <select
                    value={k.target_columns[i] ?? ''}
                    onChange={(e) => edit((x) => ({ ...x, target_columns: x.columns.map((_, j) => (j === i ? e.target.value : (x.target_columns[j] ?? ''))) }))}
                    data-testid="design-field"
                    data-field={`target_column:${i}`}
                  >
                    <option value="">{t('design.pick.choose')}</option>
                    {known.map((n) => (
                      <option key={n} value={n}>
                        {n}
                      </option>
                    ))}
                  </select>
                ) : (
                  <input
                    type="text"
                    value={k.target_columns[i] ?? ''}
                    onChange={(e) => edit((x) => ({ ...x, target_columns: x.columns.map((_, j) => (j === i ? e.target.value : (x.target_columns[j] ?? ''))) }))}
                    className="mono"
                    spellCheck={false}
                    autoComplete="off"
                    data-testid="design-field"
                    data-field={`target_column:${i}`}
                  />
                )}
              </label>
            ))}
            {k.columns.length === 0 && <p className="muted">{t('design.fk.columns_first')}</p>}
          </div>
        </div>
      )}
      <label className="design-field">
        <span className="lbl">{t('design.col.on_update')}</span>
        <select value={k.on_update} onChange={(e) => edit((x) => ({ ...x, on_update: e.target.value }))} data-testid="design-field" data-field="on_update">
          <Options options={actionOptions(form, t)} />
        </select>
      </label>
      <label className="design-field">
        <span className="lbl">{t('design.col.on_delete')}</span>
        <select value={k.on_delete} onChange={(e) => edit((x) => ({ ...x, on_delete: e.target.value }))} data-testid="design-field" data-field="on_delete">
          <Options options={actionOptions(form, t)} />
        </select>
      </label>
    </>
  );
}

// --- an index's detail -----------------------------------------------------------------------------------

function IndexDetail({ design, form, row, offers, stage }: {
  design: Design;
  form: TableForm;
  row: IdxRow;
  offers: { condition: boolean; prefix: boolean; renameIndex: boolean };
  stage: (c: (d: Design) => Design) => void;
}) {
  const { t } = useI18n();
  const ix = row.now;
  const state = indexState(row);
  const edit = (change: (x: typeof ix) => typeof ix) => stage((d) => editIndex(d, row.id, change));
  const head = (
    <div className="panel-head">
      <Icon name="key" size="s" />
      <span className="title">{t('design.detail.index')}</span>
      <Shown text={ix.name} oneLine className="mono" />
      <span className="chip">{t(`design.state.${state}` as TextKey)}</span>
    </div>
  );
  if (row.was) {
    return (
      <>
        {head}
        <div className="pad">
          {row.was.definition && (
            <pre className="sql-text">
              <Shown text={row.was.definition} />
            </pre>
          )}
          {offers.renameIndex && state !== 'dropped' && (
            <label className="design-field">
              <span className="lbl">{t('design.index.rename')}</span>
              <input type="text" value={ix.name} onChange={(e) => stage((d) => renameIndex(d, row.id, e.target.value))} className="mono" spellCheck={false} autoComplete="off" data-testid="design-field" data-field="name" />
            </label>
          )}
          <p className="muted">{t(state === 'dropped' ? 'design.detail.dropped' : offers.renameIndex ? 'design.detail.index_read_rename' : 'design.detail.index_read')}</p>
        </div>
      </>
    );
  }
  const partOf = (id: string) => ix.parts.find((p) => p.column === id);
  return (
    <>
      {head}
      <div className="design-fields">
        <label className="design-field">
          <span className="lbl">{t('design.col.name')}</span>
          <input type="text" value={ix.name} onChange={(e) => edit((x) => ({ ...x, name: e.target.value }))} className="mono" spellCheck={false} autoComplete="off" placeholder={t('design.name_engine')} data-testid="design-field" data-field="name" />
        </label>
        <label className="design-field check">
          <input type="checkbox" checked={ix.unique} onChange={(e) => edit((x) => ({ ...x, unique: e.target.checked }))} data-testid="design-field" data-field="unique" />
          <span>{t('design.col.unique')}</span>
        </label>
        <div className="design-field wide">
          <span className="lbl">{t('design.col.parts')}</span>
          <ColumnsPicker
            choices={columnChoices(design)}
            chosen={ix.parts.map((p) => p.column)}
            field="parts"
            onChange={(ids) => edit((x) => ({ ...x, parts: ids.map((id) => x.parts.find((p) => p.column === id) ?? { column: id, descending: false, length: null }) }))}
            extra={(id) => (
              <>
                <label className="design-field check inline">
                  <input
                    type="checkbox"
                    checked={partOf(id)?.descending ?? false}
                    onChange={(e) => edit((x) => ({ ...x, parts: x.parts.map((p) => (p.column === id ? { ...p, descending: e.target.checked } : p)) }))}
                    data-testid="design-field"
                    data-field={`desc:${rowName(design, id)}`}
                  />
                  <span>{t('design.part.desc')}</span>
                </label>
                {offers.prefix && (
                  <PrefixField value={partOf(id)?.length ?? null} name={rowName(design, id)} onChange={(v) => edit((x) => ({ ...x, parts: x.parts.map((p) => (p.column === id ? { ...p, length: v } : p)) }))} />
                )}
              </>
            )}
          />
        </div>
        {offers.condition && (
          <label className="design-field wide">
            <span className="lbl">{t('design.col.condition')}</span>
            <input type="text" value={ix.condition} onChange={(e) => edit((x) => ({ ...x, condition: e.target.value }))} className="mono" spellCheck={false} autoComplete="off" data-testid="design-field" data-field="condition" />
            <span className="muted hint">{t('design.condition_hint')}</span>
          </label>
        )}
        {form.index.length > 0 && (
          <div className="design-options-row" data-field="options" tabIndex={-1}>
            {form.index
              .filter((fd) => isShown(fd, ix.options, form.index))
              .map((fd) => (
                <FieldInput key={fd.key} field={fd} value={ix.options[fd.key] ?? ''} onChange={(v) => edit((x) => ({ ...x, options: { ...x.options, [fd.key]: v } }))} testId="design-field" />
              ))}
          </div>
        )}
      </div>
    </>
  );
}

/** An index part's prefix length (where the session offers it): empty for the whole value. */
function PrefixField({ value, name, onChange }: { value: number | null; name: string; onChange: (v: number | null) => void }) {
  const { t } = useI18n();
  const [text, setText] = useState(value === null ? '' : String(value));
  return (
    <label className="design-field inline small">
      <span className="lbl">{t('design.part.prefix')}</span>
      <input
        type="text"
        inputMode="numeric"
        value={text}
        onChange={(e) => {
          setText(e.target.value);
          const v = paramOfText(e.target.value);
          onChange(v === null || Number.isNaN(v) ? null : v);
        }}
        spellCheck={false}
        autoComplete="off"
        data-testid="design-field"
        data-field={`prefix:${name}`}
      />
    </label>
  );
}
