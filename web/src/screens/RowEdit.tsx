import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore, type KeyboardEvent, type ReactNode, type RefObject } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { numberText, type TextKey } from '../i18n/i18n.ts';
import { asideWords, connectionPath, type Client } from '../lib/api.ts';
import {
  CHANGE_SECONDS,
  PARAM_ROLES,
  PROBLEM_CODES,
  outcomeUnknownCode,
  choicesFor,
  planExpired,
  shownValue,
  type ChangeProblem,
  type FormKind,
  type Input,
  type InputProblem,
  type Mode,
} from '../lib/change.ts';
import { ChangeFlow, type FlowState } from '../lib/changeFlow.ts';
import { plainMarked } from '../lib/marks.ts';
import type { Caution, Cell, ChangeAnswer, ChangeBody, ChangeKind, Column, Plan, PlanParam } from '../lib/wire.ts';
import { CellValue } from '../ui/Cells.tsx';
import { ConfirmDialog } from '../ui/Dialog.tsx';
import { Busy, DoorAside, ErrorGuide, Guidance } from '../ui/Guidance.tsx';
import { Icon } from '../ui/Icon.tsx';
import { Say, Shown } from '../ui/Shown.tsx';
import '../styles/edit.css';

// Changing rows on the screens (lib/change.ts): a cell edited in place, a row
// form for an update or an insert, and the plan's window. Every change is
// shown as the program planned it before it runs: each statement's exact
// text with its placeholders, its parameters beside it in order, the rows it
// acts on, whether it is all or nothing, the driver's notes and the caution
// accepted. The window is the tool's own (ui/Dialog.tsx), never the browser's,
// and for a delete it is the confirmation itself: its run button is the
// destructive one and says what goes. A plan the program no longer keeps is
// prepared again, never run.

/** The state of one change between the request and its result (lib/changeFlow.ts). */
export type Flow = FlowState;

/**
 * The change flow of one open document (lib/changeFlow.ts): planned, shown,
 * run once. The token of a caution the person accepted for changes lives in
 * it, in this document's memory only.
 */
export function useChangeFlow(client: Client, connId: string, onDone: (answer: ChangeAnswer, body: ChangeBody) => void) {
  const machine = useMemo(() => new ChangeFlow({ post: (path, body) => client.post(connectionPath(connId, path), body), now: () => Date.now() }), [client, connId]);
  machine.onDone = onDone;
  const subscribe = useCallback((listener: () => void) => machine.subscribe(listener), [machine]);
  const flow = useSyncExternalStore(subscribe, () => machine.get());
  return {
    flow,
    plan: (body: ChangeBody) => machine.plan(body),
    run: () => machine.run(),
    again: () => void machine.again(),
    accept: () => void machine.accept(),
    close: () => machine.close(),
  };
}

const EFFECTS = new Set(['read', 'write', 'structure', 'destructive', 'transaction', 'session', 'unknown']);

/** A driver's text by its key; a key the driver's texts do not hold is not shown bare. */
function useDriverText(): (key: string, unknown: TextKey) => string {
  const { t, dt } = useI18n();
  return (key, unknown) => {
    const said = dt(key);
    return said === key ? t(unknown) : said;
  };
}

/** A value as the plan's window shows it: NULL and the empty text as the screens' own labels, a long value cut for display. */
function ParamValue({ param }: { param: PlanParam }) {
  const { t } = useI18n();
  if (param.null)
    return (
      <span className="cell-null" role="img" aria-label={t('cell.null.label')} data-cell="null">
        NULL
      </span>
    );
  if (param.text === '')
    return (
      <span className="cell-empty" role="img" aria-label={t('cell.empty.label')} data-cell="empty">
        {t('cell.empty')}
      </span>
    );
  const v = shownValue(param.text);
  return (
    <span className="cell-text" data-cell={v.cut ? 'cut' : 'text'}>
      <Shown text={v.text} oneLine className="cell-content" />
      {v.cut && <span className="cell-cut">{t('edit.plan.value_cut')}</span>}
    </span>
  );
}

function CautionOwners({ caution }: { caution: Caution }) {
  const { t } = useI18n();
  if (caution.owners.length === 0) return <p className="muted">{t('caution.owners_none')}</p>;
  return (
    <>
      <p className="lbl">{t('caution.owners')}</p>
      <ul className="plan-owners">
        {caution.owners.map((o, i) => (
          <li key={i} data-testid="plan-caution-owner">
            <Shown text={o} oneLine className="mono" />
          </li>
        ))}
        {caution.owners_cut && <li className="muted">{t('caution.owners_cut')}</li>}
      </ul>
    </>
  );
}

/** A refusal of the change, with its fix beside it. */
function ProblemView({ problem, kind }: { problem: ChangeProblem; kind: ChangeKind }) {
  const { t } = useI18n();
  const driverText = useDriverText();
  if (problem.fix === 'general') return <ErrorGuide error={problem.error} testId="plan-problem" />;
  if (problem.fix === 'acknowledge' && problem.caution) {
    return (
      <div data-testid="plan-problem" data-code={problem.code} data-fix={problem.fix}>
        <Guidance
          tone="blocked"
          title={t('edit.problem.caution.title')}
          why={<span data-testid="plan-caution-reason">{driverText(problem.caution.reason, 'caution.reason_unknown')}</span>}
          next={t('edit.problem.caution.next')}
        >
          <CautionOwners caution={problem.caution} />
        </Guidance>
      </div>
    );
  }
  const code = (PROBLEM_CODES as readonly string[]).includes(problem.code) ? problem.code : 'engine_error';
  const next: TextKey = problem.fix === 'correct' && kind === 'delete' ? 'edit.problem.delete_next' : (`edit.problem.${code}.next` as TextKey);
  return (
    <div data-testid="plan-problem" data-code={problem.code} data-fix={problem.fix}>
      <Guidance tone={outcomeUnknownCode(code) ? 'unknown' : 'failed'} title={t(`edit.problem.${code}.title` as TextKey)} who={outcomeUnknownCode(code) ? undefined : t('who.you')} next={t(next)}>
        {/* The door's sentence of a hold it said it passed on, beside the page's own words (lib/api.ts, asideWords). */}
        <DoorAside words={asideWords(problem.error)} />
        {problem.words !== '' && (
          <p className="guide-words">
            <span className="muted">{t(problem.fix === 'report' || problem.code === 'plan_gone' ? 'guide.words' : 'guide.words_db')} </span>
            <Shown text={problem.words} className="engine-words" />
          </p>
        )}
      </Guidance>
    </div>
  );
}

/** The plan as the program answered it: what will run, exactly. */
function PlanBody({ plan, expired }: { plan: Plan; expired: boolean }) {
  const { t, lang } = useI18n();
  const driverText = useDriverText();
  const notes = [...new Set(plan.notes)];
  const total = plan.statements.length;
  return (
    <>
      <p className={plan.confirms ? 'note danger' : 'note'} data-testid="plan-lead">
        <Icon name={plan.confirms ? 'warn' : 'info'} size="s" />
        <span>{t(plan.kind === 'delete' ? 'edit.plan.lead_delete' : 'edit.plan.lead', { n: numberText(plan.rows, lang) })}</span>
      </p>
      {plan.caution && (
        <div className="note" data-testid="plan-caution">
          <Icon name="warn" size="s" />
          <div>
            <p>{t('edit.plan.caution')}</p>
            <p data-testid="plan-caution-reason">{driverText(plan.caution.reason, 'caution.reason_unknown')}</p>
            <CautionOwners caution={plan.caution} />
          </div>
        </div>
      )}
      <ol className="plan-statements" data-testid="plan-statements">
        {plan.statements.map((st, i) => (
          <li key={i} className="plan-statement" data-testid="plan-statement" data-effect={st.effect}>
            <div className="plan-st-head">
              <span className="lbl">{t('edit.plan.statement', { n: numberText(i + 1, lang), total: numberText(total, lang) })}</span>
              <span className={`chip${st.effect === 'destructive' || st.effect === 'unknown' ? ' danger' : ''}`}>{t(`effect.${EFFECTS.has(st.effect) ? st.effect : 'unknown'}` as TextKey)}</span>
            </div>
            <pre className="sql-text plan-sql" data-testid="plan-statement-text">
              <Shown text={st.text} />
            </pre>
            {st.params.length === 0 ? (
              <p className="muted">{t('edit.plan.no_params')}</p>
            ) : (
              <table className="grid plan-params" data-testid="plan-params" aria-label={t('edit.plan.params')}>
                <thead>
                  <tr>
                    <th scope="col" className="r">
                      {t('edit.plan.param.n')}
                    </th>
                    <th scope="col">{t('edit.plan.param.column')}</th>
                    <th scope="col">{t('edit.plan.param.role')}</th>
                    <th scope="col">{t('edit.plan.param.value')}</th>
                  </tr>
                </thead>
                <tbody>
                  {st.params.map((p, j) => (
                    <tr key={j} data-testid="plan-param" data-role={p.role} data-column={p.column}>
                      <td className="r">{numberText(j + 1, lang)}</td>
                      <td>
                        <Shown text={p.column} oneLine className="name" />
                      </td>
                      <td className="muted">{(PARAM_ROLES as readonly string[]).includes(p.role) ? t(`edit.role.${p.role}` as TextKey) : t('edit.role.unknown')}</td>
                      <td className="plan-value" data-testid="plan-param-value">
                        <ParamValue param={p} />
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </li>
        ))}
      </ol>
      <p className={plan.all_or_nothing ? 'note' : 'note danger'} data-testid="plan-atomic" data-all-or-nothing={plan.all_or_nothing ? 'true' : 'false'}>
        <Icon name={plan.all_or_nothing ? 'ok' : 'warn'} size="s" />
        <span>{t(plan.all_or_nothing ? 'edit.plan.all_or_nothing' : 'edit.plan.not_all_or_nothing')}</span>
      </p>
      {notes.length > 0 && (
        <div className="note" data-testid="plan-notes">
          <Icon name="info" size="s" />
          <div>
            <p className="lbl">{t('edit.plan.notes')}</p>
            <ul>
              {notes.map((n) => (
                <li key={n} data-testid="plan-note" data-key={n}>
                  {driverText(n, 'edit.plan.note_unknown')}
                </li>
              ))}
            </ul>
          </div>
        </div>
      )}
      {expired ? (
        <p className="note danger" data-testid="plan-expired">
          <Icon name="clock" size="s" />
          <span>{t('edit.plan.expired')}</span>
        </p>
      ) : (
        <p className="muted plan-life" data-testid="plan-life">
          {t('edit.plan.life', { seconds: numberText(plan.expires_in_seconds, lang) })}
        </p>
      )}
    </>
  );
}

/**
 * The plan's window. Its one action follows the state: Run the plan shown
 * (for a delete the destructive button, saying what goes), Prepare again for
 * a plan that expired, or the fix of a refusal.
 */
export function PlanWindow({ flow, relationName, onRun, onAgain, onAccept, onReread, onBack, onClose }: {
  flow: Flow;
  relationName: string;
  onRun: () => void;
  onAgain: () => void;
  onAccept: () => void;
  onReread: () => void;
  /** Back to the input, which is kept. */
  onBack: () => void;
  onClose: () => void;
}) {
  const { t, lang } = useI18n();
  const [now, setNow] = useState(() => Date.now());
  const kind = flow.body.kind;
  const plan = flow.plan;

  // The window says, by itself, when the plan it shows has expired.
  useEffect(() => {
    if (flow.phase !== 'shown') return;
    setNow(Date.now());
    const wait = flow.deadline - Date.now();
    if (wait <= 0) return;
    const timer = setTimeout(() => setNow(Date.now()), wait + 50);
    return () => clearTimeout(timer);
  }, [flow.phase, flow.deadline]);

  const expired = flow.phase === 'shown' && planExpired(now, flow.deadline);
  const busy = flow.phase === 'planning' || flow.phase === 'running';

  // While the window works its buttons are disabled and hold no focus: once
  // it shows a plan or a problem, the focus starts again on Cancel, the safe
  // choice, never on the button that runs.
  const bodyRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (busy) return;
    bodyRef.current?.closest('dialog')?.querySelector<HTMLElement>('[data-testid="confirm-no"]')?.focus();
  }, [busy, flow.phase]);
  const rows = plan?.rows ?? flow.body.rows.length;

  let label = t('edit.plan.again');
  let act = onAgain;
  let danger = false;
  if (flow.phase === 'shown' && plan && !expired) {
    act = onRun;
    danger = plan.confirms;
    label = kind === 'insert' ? t('edit.plan.run.insert') : kind === 'update' ? t('edit.plan.run.update') : rows === 1 ? t('edit.plan.run.delete_one') : t('edit.plan.run.delete', { n: numberText(rows, lang) });
  } else if (flow.phase === 'failed' && flow.problem) {
    switch (flow.problem.fix) {
      case 'reread':
        label = t('edit.fix.reread');
        act = onReread;
        break;
      case 'replan':
        label = flow.problem.code === 'locked' ? t('action.try_again') : t('edit.plan.again');
        break;
      case 'acknowledge':
        label = t('edit.fix.accept');
        act = onAccept;
        break;
      case 'correct':
        label = kind === 'delete' ? t('action.close') : t('edit.fix.back');
        act = kind === 'delete' ? onClose : onBack;
        break;
      case 'report':
        label = t('action.close');
        act = onClose;
        break;
      case 'general':
        break;
    }
  }

  const titleKey: TextKey = kind === 'insert' ? 'edit.plan.title.insert' : kind === 'update' ? 'edit.plan.title.update' : 'edit.plan.title.delete';
  return (
    <ConfirmDialog
      title={<Say k={titleKey} data={{ name: relationName }} />}
      confirmLabel={label}
      danger={danger}
      busy={busy}
      wide
      onConfirm={act}
      onCancel={flow.phase === 'failed' && flow.problem?.fix === 'correct' ? onBack : onClose}
      testId="plan-window"
      footNote={
        <>
          <Icon name="clock" size="s" />
          {t('edit.limits', { seconds: CHANGE_SECONDS })}
        </>
      }
    >
      <div ref={bodyRef} className="plan-window" data-phase={flow.phase} data-kind={kind} data-plan={plan?.plan ?? ''}>
        {flow.phase === 'planning' && <Busy testId="plan-busy">{t('edit.plan.planning')}</Busy>}
        {plan && <PlanBody plan={plan} expired={expired} />}
        {flow.phase === 'running' && <Busy testId="plan-running">{t('edit.plan.running')}</Busy>}
        {flow.phase === 'failed' && flow.problem && <ProblemView problem={flow.problem} kind={kind} />}
      </div>
    </ConfirmDialog>
  );
}

const MODE_KEY: Record<Mode, TextKey> = {
  keep: 'edit.mode.keep',
  default: 'edit.mode.default',
  text: 'edit.mode.text',
  empty: 'edit.mode.empty',
  null: 'edit.mode.null',
};

/** What an input problem says. */
export const INPUT_PROBLEM_KEY: Record<InputProblem, TextKey> = {
  type_or_choose: 'edit.input.type_or_choose',
  not_hex: 'edit.input.not_hex',
  not_offered: 'edit.input.not_offered',
};

/**
 * One cell edited in place: a text field with the value read, and a button
 * each for the empty text and for NULL where the column takes them. Typing
 * makes the input a text; an emptied field stays a text with nothing in it,
 * which is refused, never turned into the empty text or NULL. Enter plans the
 * change, Escape leaves it.
 */
export function CellEditor({ column, input, problem, onInput, onCommit, onCancel }: {
  column: Column;
  input: Input;
  problem: InputProblem | null;
  onInput: (input: Input) => void;
  onCommit: () => void;
  onCancel: () => void;
}) {
  const { t } = useI18n();
  const ref = useRef<HTMLInputElement>(null);
  const choices = choicesFor(column, 'update');
  useEffect(() => {
    ref.current?.focus();
    ref.current?.select();
  }, []);
  const onKey = (e: KeyboardEvent<HTMLDivElement>) => {
    e.stopPropagation();
    if (e.key === 'Enter' && !e.altKey && !e.ctrlKey && !e.metaKey && !e.shiftKey) {
      e.preventDefault();
      onCommit();
    } else if (e.key === 'Escape') {
      e.preventDefault();
      onCancel();
    }
  };
  const choose = (mode: 'empty' | 'null') => {
    onInput(input.mode === mode ? { mode: 'text', text: '' } : { mode });
    ref.current?.focus();
  };
  return (
    <div className="cell-editor" data-editor="" data-testid="cell-editor" data-mode={input.mode} onKeyDown={onKey}>
      <input
        ref={ref}
        type="text"
        className={input.mode === 'null' || input.mode === 'empty' ? 'is-label' : undefined}
        value={input.mode === 'text' ? input.text : ''}
        placeholder={input.mode === 'null' ? 'NULL' : input.mode === 'empty' ? t('edit.mode.empty') : ''}
        onChange={(e) => onInput({ mode: 'text', text: e.target.value })}
        aria-label={t('edit.cell.label', { column: plainMarked(column.name) })}
        aria-invalid={problem ? true : undefined}
        title={problem ? t(INPUT_PROBLEM_KEY[problem]) : t('edit.cell.hint')}
        spellCheck={false}
        autoComplete="off"
        data-testid="cell-editor-input"
      />
      {choices.includes('empty') && (
        <button type="button" className="btn btn-small" aria-pressed={input.mode === 'empty'} onClick={() => choose('empty')} title={t('edit.mode.empty')} data-testid="cell-editor-empty">
          {t('edit.mode.empty_short')}
        </button>
      )}
      {choices.includes('null') && (
        <button type="button" className="btn btn-small" aria-pressed={input.mode === 'null'} onClick={() => choose('null')} title={t('cell.null.label')} data-testid="cell-editor-null">
          NULL
        </button>
      )}
    </div>
  );
}

/** What the insert form says a column is given when it is left to the engine. */
function LeftTo({ column }: { column: Column }) {
  const { t } = useI18n();
  if (column.default !== null) return <Say k="edit.form.default_is" data={{ value: column.default }} />;
  if ((column.identity ?? '') !== '') return <>{t('edit.form.identity')}</>;
  return <>{t('edit.form.no_default')}</>;
}

/**
 * A row form: for an update, every column of the row with the value read
 * beside its input, each starting as read; for an insert, every column a value
 * may be given, each starting left to the engine. A value read cut or as
 * bytes starts empty, says so, and is sent only when a whole new value is
 * typed. A column the engine gives its value has no input.
 */
export function RowForm({ kind, described, columns, row, keyText, inputs, problems, last, onInput, onPlan, onClose, planRef, focusColumn }: {
  kind: FormKind;
  /** The description's columns: what a change may give each. */
  described: Column[];
  /** The read's columns and the row as read (update only). */
  columns: Column[];
  row: Cell[] | null;
  /** The row's key as read, column by column (update only). */
  keyText: Array<[string, string]>;
  inputs: Record<string, Input>;
  problems: Record<string, InputProblem>;
  /** The engine's words of the last refusal, kept beside the input. */
  last: ChangeProblem | null;
  onInput: (column: string, input: Input) => void;
  onPlan: () => void;
  onClose: () => void;
  planRef: RefObject<HTMLButtonElement | null>;
  /** The column whose field takes the focus when the form opens. */
  focusColumn: string | null;
}) {
  const { t, lang } = useI18n();
  const bodyRef = useRef<HTMLDivElement>(null);
  const listed = kind === 'update' ? columns.map((c) => described.find((d) => d.name === c.name) ?? c) : described.filter((c) => choicesFor(c, 'insert').length > 0);
  const notListed = kind === 'insert' ? described.length - listed.length : 0;

  useEffect(() => {
    const body = bodyRef.current;
    if (!body) return;
    const want = focusColumn === null ? null : body.querySelector<HTMLElement>(`[data-column="${CSS.escape(focusColumn)}"] input:not([disabled]), [data-column="${CSS.escape(focusColumn)}"] select`);
    (want ?? body.querySelector<HTMLElement>('select, input'))?.focus();
    // Only when the form opens, or opens on another column.
  }, [focusColumn, kind]);

  const onKey = (e: KeyboardEvent<HTMLElement>) => {
    if (e.key === 'Escape') {
      e.preventDefault();
      onClose();
    } else if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) {
      e.preventDefault();
      onPlan();
    }
  };

  return (
    <section className="detail row-form" aria-label={t(kind === 'update' ? 'edit.form.update_title' : 'edit.form.insert_title')} data-testid="row-form" data-kind={kind} onKeyDown={onKey}>
      <div className="panel-head">
        <Icon name={kind === 'update' ? 'edit' : 'plus'} size="s" />
        <span className="title">{t(kind === 'update' ? 'edit.form.update_title' : 'edit.form.insert_title')}</span>
        {keyText.map(([k, v], i) => (
          <span key={i} className="muted row-form-key" data-testid="row-form-key">
            <Shown text={k} oneLine className="name" />
            {' = '}
            <Shown text={v} oneLine className="mono" />
          </span>
        ))}
        <span className="grow" />
        <span className="muted row-form-hint">{t('edit.form.hint')}</span>
        <button ref={planRef} type="button" className="btn btn-primary" onClick={onPlan} data-testid="form-plan">
          {t('edit.form.plan')}
        </button>
        <button type="button" className="btn btn-icon" onClick={onClose} aria-label={t('action.close')} title={t('action.close')} data-testid="form-close">
          <Icon name="x" size="s" />
        </button>
      </div>
      <div className="detail-body row-form-body" ref={bodyRef}>
        {last && last.words !== '' && (
          <p className="note danger" data-testid="form-last-problem">
            <Icon name="warn" size="s" />
            <span>
              <span className="muted">{t('edit.form.last')} </span>
              <Shown text={last.words} className="engine-words" />
            </span>
          </p>
        )}
        <table className="grid row-form-grid">
          <thead>
            <tr>
              <th scope="col" className="row-form-name">{t('edit.form.column')}</th>
              {kind === 'update' && <th scope="col" className="row-form-read">{t('edit.form.read')}</th>}
              <th scope="col">{t('edit.form.input')}</th>
            </tr>
          </thead>
          <tbody>
            {listed.map((c) => {
              const at = columns.findIndex((x) => x.name === c.name);
              const cell = row && at >= 0 ? row[at] : undefined;
              return (
                <FormField
                  key={c.name}
                  kind={kind}
                  column={c}
                  cell={cell}
                  input={inputs[c.name] ?? { mode: kind === 'update' ? 'keep' : 'default' }}
                  problem={problems[c.name] ?? null}
                  onInput={(input) => onInput(c.name, input)}
                />
              );
            })}
          </tbody>
        </table>
        {notListed > 0 && (
          <p className="muted" data-testid="form-not-listed">
            {t('edit.form.not_listed', { n: numberText(notListed, lang) })}
          </p>
        )}
      </div>
    </section>
  );
}

function FormField({ kind, column, cell, input, problem, onInput }: {
  kind: FormKind;
  column: Column;
  cell: Cell | undefined;
  input: Input;
  problem: InputProblem | null;
  onInput: (input: Input) => void;
}) {
  const { t } = useI18n();
  const textRef = useRef<HTMLInputElement>(null);
  const choices = choicesFor(column, kind);
  const cut = kind === 'update' && cell !== undefined && !cell.null && cell.truncated;
  const bytes = (kind === 'update' && cell !== undefined && cell.binary) || column.class === 'binary';
  const label = plainMarked(column.name);
  let note: ReactNode = null;
  if (choices.length === 0) note = t('edit.form.fixed');
  else if (problem) note = <span className="err">{t(INPUT_PROBLEM_KEY[problem])}</span>;
  else if (cut) note = t('edit.form.cut');
  else if (kind === 'update' && cell?.binary) note = t('edit.form.bytes');
  else if (bytes && input.mode === 'text') note = t('edit.form.hex');
  else if (input.mode === 'default') note = <LeftTo column={column} />;
  return (
    <tr data-testid="form-field" data-column={column.name} data-mode={input.mode} aria-invalid={problem ? true : undefined}>
      <th scope="row">
        <Shown text={column.name} oneLine className="name" />
        <span className="ty">
          <Shown text={column.type} oneLine />
        </span>
      </th>
      {kind === 'update' && <td className="row-form-read">{cell && <CellValue cell={cell} />}</td>}
      <td className="row-form-input">
        <div className="row-form-cell">
        {choices.length > 0 && (
          <span className="row-form-controls">
            <select
              aria-label={t('edit.form.mode_of', { column: label })}
              value={input.mode}
              onChange={(e) => {
                const mode = e.target.value as Mode;
                onInput(mode === 'text' ? { mode, text: input.mode === 'text' ? input.text : '' } : ({ mode } as Input));
                if (mode === 'text') textRef.current?.focus();
              }}
              data-testid="form-mode"
            >
              {choices.map((m) => (
                <option key={m} value={m}>
                  {t(MODE_KEY[m])}
                </option>
              ))}
            </select>
            {choices.includes('text') && (
              <input
                ref={textRef}
                type="text"
                value={input.mode === 'text' ? input.text : ''}
                placeholder={input.mode === 'null' ? 'NULL' : input.mode === 'empty' ? t('edit.mode.empty') : ''}
                onChange={(e) => onInput({ mode: 'text', text: e.target.value })}
                aria-label={t('edit.cell.label', { column: label })}
                aria-invalid={problem ? true : undefined}
                spellCheck={false}
                autoComplete="off"
                data-testid="form-text"
              />
            )}
          </span>
        )}
        {note !== null && (
          <span className={`row-form-note${problem ? ' bad' : ''}`} data-testid="form-note">
            {note}
          </span>
        )}
        </div>
      </td>
    </tr>
  );
}
