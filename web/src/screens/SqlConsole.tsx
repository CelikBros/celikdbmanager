import { useEffect, useId, useRef, useState, type KeyboardEvent } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { clockText, numberText, type TextKey } from '../i18n/i18n.ts';
import { sizeText } from '../lib/cells.ts';
import { firstLine, lineAndColumn } from '../lib/cells.ts';
import type { ConsoleSession, ConsoleView } from '../lib/consoleSession.ts';
import { statementError } from '../lib/explain.ts';
import { hasMarked } from '../lib/marks.ts';
import type { Connection, Driver, Effect, RunAnswer } from '../lib/wire.ts';
import { ResultTable } from '../ui/Cells.tsx';
import { ConnectionIdentity } from '../ui/ConnectionIdentity.tsx';
import { ConfirmDialog } from '../ui/Dialog.tsx';
import { Busy, ErrorGuide, Guidance } from '../ui/Guidance.tsx';
import { Say, Shown } from '../ui/Shown.tsx';

// The SQL console: a plain text area, Run and Stop. Each statement says what
// it did. A destructive statement, or one the driver could not class, runs
// only after the program's own confirmation window. The window names the
// connection (its name, kind, server, user and database) and where the SQL
// runs, lists exactly the statements concerned, each with the line of the
// script it starts on, and shows the whole script that will run, every
// character that draws nothing, looks like another or reorders its
// neighbours shown as a mark (ui/Shown.tsx). The text area cannot mark them,
// so a notice under it says when the script holds any.
//
// The program's answer gives each statement's place as a byte offset in the
// script, not its number among the script's statements, so the window says
// the line a statement starts on.

export function effectKey(effect: Effect): TextKey {
  return `effect.${effect}`;
}

/** The place a run goes to, as one line: names joined by "›", each shown as Shown shows it. */
export function ScopeText({ scope, fallback }: { scope: string[]; fallback: string }) {
  if (scope.length === 0) return <>{fallback}</>;
  return (
    <>
      {scope.map((name, i) => (
        <span key={i}>
          {i > 0 && ' › '}
          <Shown text={name} oneLine className="name" />
        </span>
      ))}
    </>
  );
}

/** Where a statement starts in its script, as a line of the script's lines. */
export function statementLine(script: string, offset: number): { line: number; lines: number } | null {
  const at = lineAndColumn(script, offset);
  if (!at) return null;
  return { line: at.line, lines: script.split('\n').length };
}

export function SqlConsole({ view, session, scope, selected, scopeFallback, connection, driver }: {
  view: ConsoleView;
  session: ConsoleSession;
  /** Where the next run goes. */
  scope: string[];
  /** The container picked in the tree. */
  selected: string[];
  scopeFallback: string;
  connection: Connection;
  driver: Driver | null;
}) {
  const { t, locale } = useI18n();
  const [now, setNow] = useState(Date.now());
  const areaId = useId();
  const reasonId = useId();
  const noticeId = useId();
  const areaRef = useRef<HTMLTextAreaElement>(null);

  // The elapsed time while a script runs: a display only.
  useEffect(() => {
    if (!view.running) return;
    const timer = setInterval(() => setNow(Date.now()), 500);
    return () => clearInterval(timer);
  }, [view.running]);

  const script = view.script;
  const empty = script.trim() === '';
  const runDisabled = view.running || empty;
  const marked = hasMarked(script);
  const run = () => {
    if (!runDisabled) session.run(scope);
  };
  const onKey = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) {
      e.preventDefault();
      run();
    }
  };
  const txElsewhere = view.inTransaction && view.scope !== null && JSON.stringify(view.scope) !== JSON.stringify(selected);

  return (
    <section className="sql-view" aria-label={t('sql.title')} data-testid="sql-view">
      <div className="view-head">
        <h2 className="view-title">{t('sql.title')}</h2>
        <p className="muted scope-line" data-testid="sql-scope">
          {t('sql.runs_in')} <ScopeText scope={scope} fallback={scopeFallback} />
        </p>
      </div>
      {txElsewhere && view.scope && (
        <Guidance
          tone="blocked"
          title={
            <Say
              k="sql.tx_elsewhere.title"
              nodes={{ place: <ScopeText scope={view.scope} fallback={scopeFallback} />, picked: <ScopeText scope={selected} fallback={scopeFallback} /> }}
            />
          }
          next={t('sql.tx_elsewhere.next')}
        />
      )}
      {view.inTransaction && (
        <div className="tx-bar" role="status" data-testid="tx-open">
          <strong>{t('sql.tx.title')}</strong> {t('sql.tx.body')}
        </div>
      )}
      <label htmlFor={areaId} className="sr-only">
        {t('sql.area')}
      </label>
      <textarea
        ref={areaRef}
        id={areaId}
        className="sql-area"
        value={script}
        onChange={(e) => session.edit(e.target.value)}
        onKeyDown={onKey}
        spellCheck={false}
        autoCapitalize="off"
        autoComplete="off"
        rows={8}
        placeholder={t('sql.placeholder')}
        aria-describedby={marked ? noticeId : undefined}
        data-testid="sql-area"
      />
      {marked && (
        <p id={noticeId} className="field-warning" data-testid="sql-marked-notice">
          {t('sql.marked.notice')}
        </p>
      )}
      <div className="actions">
        <button type="button" className="btn btn-primary" onClick={run} disabled={runDisabled} aria-describedby={runDisabled ? reasonId : undefined} data-testid="sql-run">
          {t('sql.run')}
        </button>
        {view.running && (
          <button type="button" className="btn btn-danger" onClick={() => void session.stop()} disabled={view.stopping} data-testid="sql-stop">
            {view.stopping ? t('sql.stopping') : t('sql.stop')}
          </button>
        )}
        {runDisabled && (
          <span id={reasonId} className="reason">
            {view.running ? t('sql.reason.running') : t('sql.reason.empty')}
          </span>
        )}
        {!runDisabled && <span className="muted small">{t('sql.shortcut')}</span>}
      </div>

      {view.running && (
        <Busy testId="sql-running">{t('sql.running', { time: clockText(view.startedAt ? (now - view.startedAt) / 1000 : 0) })}</Busy>
      )}
      {view.note === 'cancelled' && <Guidance tone="neutral" testId="sql-cancelled" title={t('sql.cancelled')} />}
      {view.tooLarge !== null && (
        <Guidance
          tone="failed"
          testId="sql-too-large"
          title={t('sql.too_large.title', { size: sizeText(view.tooLarge, locale) })}
          next={t('sql.too_large.next')}
        />
      )}
      {view.note === 'closed' && (
        <Guidance tone="failed" testId="sql-closed" title={t('sql.closed.title')} why={t('sql.closed.why')} next={t('sql.closed.next')} />
      )}
      {view.note === 'closed_tx' && (
        <Guidance tone="failed" testId="sql-closed-tx" title={t('sql.closed_tx.title')} why={t('sql.closed_tx.why')} next={t('sql.closed_tx.next')} />
      )}
      {view.error !== null && <ErrorGuide error={view.error} testId="sql-failed" />}
      {view.answer && <Results answer={view.answer} />}

      {view.confirm && (
        <ConfirmDialog
          title={t('sql.confirm.title')}
          confirmLabel={t('sql.confirm.yes')}
          danger
          busy={view.confirmBusy}
          onConfirm={() => session.confirmRun()}
          onCancel={() => session.cancelConfirm()}
          returnFocus={areaRef}
          testId="sql-confirm"
        >
          <div className="confirm-where" data-testid="confirm-where">
            <p>
              <span className="muted">{t('sql.confirm.connection')}</span> <Shown text={connection.name} oneLine className="name" />
              <br />
              <ConnectionIdentity connection={connection} driver={driver} />
            </p>
            <p>
              <span className="muted">{t('sql.runs_in')}</span> <ScopeText scope={view.scope ?? scope} fallback={scopeFallback} />
            </p>
          </div>
          {view.confirm.marked && (
            <p className="field-warning" data-testid="confirm-marked-notice">
              {t('sql.confirm.marked')}
            </p>
          )}
          <p>{t('sql.confirm.lead', { n: view.confirm.statements.length })}</p>
          <ul className="confirm-list" data-testid="confirm-statements">
            {view.confirm.statements.map((s, i) => (
              <li key={i} data-testid="confirm-statement">
                <StatementPlace script={view.confirm!.script} offset={s.offset} />
                <span className={`effect effect-${s.effect}`}>{t(effectKey(s.effect))}</span>
                <pre className="sql-text">
                  <Shown text={s.text} />
                </pre>
              </li>
            ))}
          </ul>
          <p>{t('sql.confirm.whole')}</p>
          <pre className="sql-text confirm-script" data-testid="confirm-script">
            <Shown text={view.confirm.script} />
          </pre>
          <p className="note">{t('sql.confirm.note')}</p>
        </ConfirmDialog>
      )}
    </section>
  );
}

/** What a set that carries only messages is: PostgreSQL's notices that came while rows were read. */
function messagesOnly(s: { columns: unknown; affected: number; rows: unknown[]; messages: string[] }): boolean {
  return s.columns === null && s.affected < 0 && s.rows.length === 0 && s.messages.length > 0;
}

function Results({ answer }: { answer: RunAnswer }) {
  const { t, lang } = useI18n();
  const results = answer.results;
  const failedAt = results.findIndex((r) => r.error !== null);
  // The program says how many statements the script was cut into; those
  // after the last result did not run.
  const notRun = typeof answer.statements === 'number' ? Math.max(0, answer.statements - results.length) : null;
  return (
    <div className="results" data-testid="sql-results">
      {results.map((r, i) => (
        <article key={i} className={`result${r.error ? ' result-failed' : ''}`} data-testid="sql-result">
          <header className="result-head">
            <span className="result-number">{t('sql.statement_n', { n: i + 1 })}</span>
            <span className={`effect effect-${r.statement.effect}`}>{t(effectKey(r.statement.effect))}</span>
            <code className="result-sql">
              <Shown text={firstLine(r.statement.text)} oneLine />
            </code>
          </header>
          {r.sets.map((s, j) => (
            <div key={j} className="result-set">
              {s.columns !== null ? (
                <>
                  <ResultTable columns={s.columns} rows={s.rows} />
                  <p className="result-line" data-testid="result-rows">
                    {t('sql.rows', { n: numberText(s.rows.length, lang) })}
                    {s.more && <strong data-testid="result-more"> · {t('sql.more', { n: numberText(s.rows.length, lang) })}</strong>}
                  </p>
                </>
              ) : messagesOnly(s) && j !== 0 ? null : (
                <p className="result-line" data-testid="result-done">
                  {s.affected >= 0 ? t('sql.affected', { n: numberText(s.affected, lang) }) : t('sql.done')}
                </p>
              )}
              {s.messages.length > 0 && (
                <ul className="messages" aria-label={t('sql.messages')} data-testid="result-messages">
                  {s.messages.map((m, k) => (
                    <li key={k} className="engine-words">
                      <Shown text={m} />
                    </li>
                  ))}
                </ul>
              )}
            </div>
          ))}
          {r.error && (
            <ErrorGuide error={statementError(r.error)} testId="statement-failed">
              <Position text={r.statement.text} position={r.error.position} />
              <p>{afterText(t, r.error.code === 'result_too_large', i === failedAt ? notRun : null)}</p>
            </ErrorGuide>
          )}
        </article>
      ))}
      {failedAt === -1 && results.length > 0 && !(notRun !== null && notRun > 0) && (
        <p className="muted small" data-testid="sql-all-done">
          {t('sql.all_done', { n: results.length })}
        </p>
      )}
      {failedAt === -1 && notRun !== null && notRun > 0 && (
        <p className="note" data-testid="sql-not-run">
          {t('sql.not_run', { n: numberText(notRun, lang) })}
        </p>
      )}
    </div>
  );
}

/** What became of the statements after the one that failed or was cut. */
function afterText(t: (key: TextKey, vars?: Record<string, string | number>) => string, cut: boolean, notRun: number | null): string {
  if (notRun === null) return cut ? t('sql.after_cut') : t('sql.after_error');
  if (notRun === 0) return cut ? t('sql.after_cut_last') : t('sql.after_error_last');
  return cut ? t('sql.after_cut_n', { n: notRun }) : t('sql.after_error_n', { n: notRun });
}

function StatementPlace({ script, offset }: { script: string; offset: number }) {
  const { t, lang } = useI18n();
  const at = statementLine(script, offset);
  if (!at) return null;
  return (
    <span className="statement-place" data-testid="confirm-at">
      {t('sql.confirm.at', { line: numberText(at.line, lang), lines: numberText(at.lines, lang) })}
    </span>
  );
}

function Position({ text, position }: { text: string; position: number }) {
  const { t } = useI18n();
  const at = lineAndColumn(text, position);
  if (!at || position < 0) return null;
  return <p className="small">{t('sql.position', { line: at.line, column: at.column })}</p>;
}
