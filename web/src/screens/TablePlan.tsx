import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore, type KeyboardEvent } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { numberText, type TextKey } from '../i18n/i18n.ts';
import { asideWords, connectionPath, type Client } from '../lib/api.ts';
import { outcomeUnknownCode, planExpired } from '../lib/change.ts';
import { destroyedBy, renameBody, wholeTableBody, type Destroyed, type TreeAct } from '../lib/design.ts';
import { immediate } from '../lib/reach.ts';
import { TABLE_PROBLEM_CODES, TableFlow, type TableFlowState, type TableProblem } from '../lib/tableFlow.ts';
import { TABLE_DESCRIBE_PATH, type TableDef, type TablePlan, type TablePlanBody, type TableResult } from '../lib/tableWire.ts';
import type { Caution, Ref } from '../lib/wire.ts';
import { ConfirmDialog } from '../ui/Dialog.tsx';
import { Busy, DoorAside, ErrorGuide, Guidance } from '../ui/Guidance.tsx';
import { Icon } from '../ui/Icon.tsx';
import { Say, Shown } from '../ui/Shown.tsx';
import '../styles/edit.css';
import '../styles/design.css';

// A change of a table's structure as the program planned it, in the tool's
// own window (ui/Dialog.tsx), never the browser's: each statement's exact
// text with its effect, whether it is all or nothing and what stays if it is
// not, the driver's notes, the caution accepted, and, where the plan destroys
// data, what is destroyed, named; the window is then the confirmation itself
// and its run button the destructive one. Cancel changes nothing. The plan
// runs by its identifier (lib/tableFlow.ts): the page never sends SQL. A
// refusal is said with its fix beside it.
//
// Below it, the host of what the tree asks for a table that exists: a rename
// (its new name asked in the tool's own window first), an emptying and a drop,
// each through the same plan, show, run. The window is no document of its
// connection: it goes when the connection goes (app/Shell.tsx), and a request
// it made that the page gave up (AbortError: the connection went, the page
// left) is no failure: the window closes and says nothing. Closing, it takes
// away only itself, never a newer window opened since (onClose, onDone:
// app/Shell.tsx, lib/tableFlow.ts withoutWindow). After a run whose
// outcome is not known, the tree reads its lists again by itself, quietly, as
// its own refresh does (onUnanswered), so that a drop or a rename that ran is
// shown; the window itself stays as it was (the plan is not offered again).

/** A change of structure runs within this many minutes (internal/engine, StructureRunTimeout). */
export const STRUCTURE_RUN_MINUTES = 5;

/** The change flow of one designer or one action of the tree (lib/tableFlow.ts). */
export function useTableFlow(client: Client, connId: string, onDone: (result: TableResult, body: TablePlanBody) => void, onUnanswered: (body: TablePlanBody) => void = () => undefined) {
  const machine = useMemo(() => new TableFlow({ post: (path, body) => client.post(connectionPath(connId, path), body), now: () => Date.now() }), [client, connId]);
  machine.onDone = onDone;
  machine.onUnanswered = onUnanswered;
  const subscribe = useCallback((listener: () => void) => machine.subscribe(listener), [machine]);
  const flow = useSyncExternalStore(subscribe, () => machine.get());
  return {
    flow,
    plan: (body: TablePlanBody) => machine.plan(body),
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

function Owners({ caution }: { caution: Caution }) {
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

const DESTROYED_KEY: Record<Destroyed['what'], TextKey> = {
  table: 'design.destroys.table',
  rows: 'design.destroys.rows',
  column: 'design.destroys.column',
  constraint: 'design.destroys.constraint',
  index: 'design.destroys.index',
  values: 'design.destroys.values',
};

function PlanBody({ plan, body, expired }: { plan: TablePlan; body: TablePlanBody; expired: boolean }) {
  const { t, lang } = useI18n();
  const driverText = useDriverText();
  const notes = [...new Set(plan.notes)];
  const total = plan.statements.length;
  const destroyed = plan.confirms ? destroyedBy(body, plan.statements.map((s) => s.effect)) : [];
  return (
    <>
      <p className={plan.confirms ? 'note danger' : 'note'} data-testid="plan-lead">
        <Icon name={plan.confirms ? 'warn' : 'info'} size="s" />
        <span>{t(plan.confirms ? 'design.plan.lead_destroys' : 'design.plan.lead')}</span>
      </p>
      {destroyed.length > 0 && (
        <div className="note danger" data-testid="plan-destroys">
          <Icon name="trash" size="s" />
          <div>
            <p className="lbl">{t('design.destroys.title')}</p>
            <ul>
              {destroyed.map((x, i) => (
                <li key={i} data-testid="plan-destroyed" data-what={x.what}>
                  {x.what === 'values' ? t(DESTROYED_KEY.values) : <Say k={DESTROYED_KEY[x.what]} data={{ name: x.name }} />}
                </li>
              ))}
            </ul>
          </div>
        </div>
      )}
      {plan.caution && (
        <div className="note" data-testid="plan-caution">
          <Icon name="warn" size="s" />
          <div>
            <p>{t('edit.plan.caution')}</p>
            <p data-testid="plan-caution-reason">{driverText(plan.caution.reason, 'caution.reason_unknown')}</p>
            <Owners caution={plan.caution} />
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
          </li>
        ))}
      </ol>
      <p className={plan.all_or_nothing ? 'note' : 'note danger'} data-testid="plan-atomic" data-all-or-nothing={plan.all_or_nothing ? 'true' : 'false'}>
        <Icon name={plan.all_or_nothing ? 'ok' : 'warn'} size="s" />
        <span>{t(plan.all_or_nothing ? 'edit.plan.all_or_nothing' : 'design.plan.not_all_or_nothing')}</span>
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

/** A refusal of the change, with its fix beside it. */
export function TableProblemView({ problem, plan }: { problem: TableProblem; plan: TablePlan | null }) {
  const { t } = useI18n();
  const driverText = useDriverText();
  if (problem.fix === 'general') return <ErrorGuide error={problem.error} testId="plan-problem" />;
  if (problem.fix === 'acknowledge' && problem.caution) {
    return (
      <div data-testid="plan-problem" data-code={problem.code} data-fix={problem.fix}>
        <Guidance tone="blocked" title={t('edit.problem.caution.title')} why={<span data-testid="plan-caution-reason">{driverText(problem.caution.reason, 'caution.reason_unknown')}</span>} next={t('design.problem.caution.next')}>
          <Owners caution={problem.caution} />
        </Guidance>
      </div>
    );
  }
  const code = (TABLE_PROBLEM_CODES as readonly string[]).includes(problem.code) ? problem.code : 'engine_error';
  // What a stopped run leaves is what its plan said: nothing, or what ran before the stop.
  const next: TextKey = problem.fix === 'stopped' ? (plan?.all_or_nothing === false ? 'design.problem.stopped.partial' : 'design.problem.stopped.nothing') : (`design.problem.${code}.next` as TextKey);
  return (
    <div data-testid="plan-problem" data-code={problem.code} data-fix={problem.fix}>
      <Guidance tone={outcomeUnknownCode(code) ? 'unknown' : 'failed'} title={t(`design.problem.${code}.title` as TextKey)} who={outcomeUnknownCode(code) ? undefined : t('who.you')} next={t(next)}>
        {/* The door's sentence of a hold it said it passed on, beside the page's own words (lib/api.ts, asideWords). */}
        <DoorAside words={asideWords(problem.error)} />
        {problem.words !== '' && (
          <p className="guide-words">
            <span className="muted">{t(problem.fix === 'correct' && problem.code === 'invalid_request' ? 'guide.words' : 'guide.words_db')} </span>
            <Shown text={problem.words} className="engine-words" />
          </p>
        )}
      </Guidance>
    </div>
  );
}

/**
 * The plan's window. Its one action follows the state: Run the plan shown
 * (where it destroys data, the destructive button), Prepare again for a plan
 * that expired, or the fix of a refusal.
 */
export function TablePlanWindow({ flow, title, runLabel, onRun, onAgain, onAccept, onReread, onBack, onClose }: {
  flow: TableFlowState;
  title: React.ReactNode;
  /** The run button's words: for a plan that destroys data, they say what goes. */
  runLabel: (plan: TablePlan) => string;
  onRun: () => void;
  onAgain: () => void;
  onAccept: () => void;
  onReread: () => void;
  /** Back to the edits, which are kept. */
  onBack: () => void;
  onClose: () => void;
}) {
  const { t } = useI18n();
  const [now, setNow] = useState(() => Date.now());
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

  // Once the window shows a plan or a problem, the focus starts again on
  // Cancel, the safe choice, never on the button that runs.
  const bodyRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (busy) return;
    bodyRef.current?.closest('dialog')?.querySelector<HTMLElement>('[data-testid="confirm-no"]')?.focus();
  }, [busy, flow.phase]);

  let label = t('edit.plan.again');
  let act = onAgain;
  let danger = false;
  if (flow.phase === 'shown' && plan && !expired) {
    act = onRun;
    danger = plan.confirms;
    label = runLabel(plan);
  } else if (flow.phase === 'failed' && flow.problem) {
    switch (flow.problem.fix) {
      case 'reread':
        label = t('design.fix.reread');
        act = onReread;
        break;
      case 'replan':
        label = flow.problem.code === 'locked' ? t('action.try_again') : t('edit.plan.again');
        break;
      case 'acknowledge':
        label = t('edit.fix.accept');
        act = onAccept;
        break;
      case 'stopped':
      case 'unanswered':
        label = t('action.close');
        act = onClose;
        break;
      case 'correct':
        label = t('design.fix.back');
        act = onBack;
        break;
      case 'general':
        break;
    }
  }
  // A plan shown while the program refused it is not shown as the plan to run.
  const showPlan = plan && (flow.phase !== 'failed' || flow.problem?.fix === 'stopped');
  return (
    <ConfirmDialog
      title={title}
      confirmLabel={label}
      danger={danger}
      busy={busy}
      wide
      onConfirm={act}
      onCancel={flow.phase === 'failed' && flow.problem?.fix === 'correct' ? onBack : onClose}
      testId="table-plan"
      footNote={
        <>
          <Icon name="clock" size="s" />
          {t('design.limits', { minutes: STRUCTURE_RUN_MINUTES })}
        </>
      }
    >
      <div ref={bodyRef} className="plan-window" data-phase={flow.phase} data-plan={plan?.plan ?? ''} data-confirms={plan?.confirms ? 'true' : 'false'}>
        {flow.phase === 'planning' && <Busy testId="plan-busy">{t('edit.plan.planning')}</Busy>}
        {flow.phase === 'failed' && flow.problem && <TableProblemView problem={flow.problem} plan={plan} />}
        {showPlan && <PlanBody plan={plan} body={flow.body} expired={expired} />}
        {flow.phase === 'running' && <Busy testId="plan-running">{t('edit.plan.running')}</Busy>}
      </div>
    </ConfirmDialog>
  );
}

// --- what the tree asks for a table ---------------------------------------------

/** An action of the tree on a table that exists (a new table and the designer open documents). */
export interface TableAct {
  kind: Exclude<TreeAct, 'new' | 'design'>;
  connId: string;
  ref: Ref;
  /** Counts the asks, so that the same action asked again starts again. */
  n: number;
}

/**
 * A rename, an emptying or a drop asked from the tree: the new name asked
 * first (rename), or the table described as it is now (it goes with the
 * request, so that a table changed since is refused), then planned, shown and
 * run. The caution accepted here lives with this action only.
 */
export function TableActHost({ act, client, onDone, onClose, onUnanswered }: {
  act: TableAct;
  client: Client;
  /** A run succeeded; also after this window closed (the screens read again). It takes away this window only, never a newer one. */
  onDone: (connId: string, was: Ref, result: TableResult) => void;
  /** This window ends; also called late, after a newer window was opened: it takes away this window only. */
  onClose: () => void;
  /** A run's outcome is not known: the tree reads its lists of the connection again, quietly. */
  onUnanswered?: (connId: string) => void;
}) {
  const { t } = useI18n();
  const f = useTableFlow(
    client,
    act.connId,
    (result) => onDone(act.connId, act.ref, result),
    () => onUnanswered?.(act.connId),
  );
  const [stage, setStage] = useState<'name' | 'reading' | 'failed' | 'flow'>(act.kind === 'rename' ? 'name' : 'reading');
  const [name, setName] = useState(act.ref.name);
  const [readError, setReadError] = useState<unknown>(null);
  const inputRef = useRef<HTMLInputElement>(null);

  /** The table as it is now, then its plan. */
  const readAndPlan = useCallback(async () => {
    if (act.kind === 'rename') return;
    setStage('reading');
    f.close();
    try {
      // The window waits on this read with its buttons disabled: it is not
      // left waiting while the page gets no answer (lib/reach.ts, immediate).
      const def = await client.post<TableDef>(connectionPath(act.connId, TABLE_DESCRIBE_PATH), { path: act.ref.path, kind: 'table', name: act.ref.name }, immediate());
      setStage('flow');
      void f.plan(wholeTableBody(act.ref, act.kind === 'drop' ? 'drop_table' : 'truncate_table', def, ''));
    } catch (error) {
      // Given up by the page (its connection went, the page left): no failure, the window goes.
      if (error instanceof DOMException && error.name === 'AbortError') {
        onClose();
        return;
      }
      setReadError(error);
      setStage('failed');
    }
    // The action is what is followed; the flow's functions are its own.
  }, [act, client]);

  useEffect(() => {
    if (act.kind !== 'rename') void readAndPlan();
    else inputRef.current?.select();
  }, [act, readAndPlan]);

  // A plan or a run the page gave up leaves the flow empty (lib/tableFlow.ts): the window goes, saying nothing.
  const emptied = stage === 'flow' && f.flow === null;
  useEffect(() => {
    if (emptied) onClose();
  }, [emptied, onClose]);

  const planRename = () => {
    if (name === '' || name === act.ref.name) return;
    setStage('flow');
    void f.plan(renameBody(act.ref, name, ''));
  };
  const close = () => {
    f.close();
    onClose();
  };

  const titleKey: TextKey = act.kind === 'rename' ? 'design.act.rename.title' : act.kind === 'drop' ? 'design.act.drop.title' : 'design.act.truncate.title';
  const title = <Say k={titleKey} data={{ name: act.ref.name }} />;

  if (stage === 'name') {
    const same = name === act.ref.name;
    return (
      <ConfirmDialog title={title} confirmLabel={t('design.review')} onConfirm={planRename} onCancel={close} testId="rename-window" describedBy="rename-lead">
        <p id="rename-lead">{t('design.act.rename.lead')}</p>
        <label className="design-field">
          <span className="lbl">{t('design.act.rename.name')}</span>
          <input
            ref={inputRef}
            type="text"
            value={name}
            onChange={(e) => setName(e.target.value)}
            onKeyDown={(e: KeyboardEvent<HTMLInputElement>) => {
              if (e.key === 'Enter') {
                e.preventDefault();
                planRename();
              }
            }}
            spellCheck={false}
            autoComplete="off"
            aria-invalid={name === '' ? true : undefined}
            data-testid="rename-name"
          />
        </label>
        {(name === '' || same) && <p className="muted" data-testid="rename-hint">{t(name === '' ? 'design.problem.key.name_empty' : 'design.act.rename.same')}</p>}
      </ConfirmDialog>
    );
  }
  if (stage === 'reading' || stage === 'failed') {
    return (
      <ConfirmDialog title={title} confirmLabel={t('action.try_again')} busy={stage === 'reading'} onConfirm={() => void readAndPlan()} onCancel={close} testId="table-plan">
        {stage === 'reading' ? <Busy testId="act-reading">{t('design.reading')}</Busy> : <ErrorGuide error={readError} testId="act-read-failed" />}
      </ConfirmDialog>
    );
  }
  if (!f.flow) return null;
  return (
    <TablePlanWindow
      flow={f.flow}
      title={title}
      runLabel={(plan) => (act.kind === 'rename' ? t('design.run.rename') : act.kind === 'drop' ? t('design.run.drop') : plan.confirms ? t('design.run.truncate') : t('design.run.change'))}
      onRun={() => void f.run()}
      onAgain={f.again}
      onAccept={f.accept}
      onReread={() => (act.kind === 'rename' ? f.again() : void readAndPlan())}
      onBack={act.kind === 'rename' ? () => setStage('name') : close}
      onClose={close}
    />
  );
}
