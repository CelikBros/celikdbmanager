import { useEffect, useId, useState, type KeyboardEvent } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { clockText, numberText, type TextKey } from '../i18n/i18n.ts';
import { firstLine, lineAndColumn } from '../lib/cells.ts';
import { statementError } from '../lib/explain.ts';
import type { Effect, StatementResult } from '../lib/wire.ts';
import { CellDetail, ResultTable } from '../ui/Cells.tsx';
import { ConfirmDialog } from '../ui/Dialog.tsx';
import { Busy, ErrorGuide, Guidance } from '../ui/Guidance.tsx';
import type { ConsoleView } from './useConsole.ts';

// The SQL console: a plain text area, Run and Stop. Each statement says what
// it did. A destructive statement, or one the driver could not class, runs
// only after the tool's own confirmation window, which lists exactly the
// statements concerned and the whole script that will run.

export function effectKey(effect: Effect): TextKey {
  return `effect.${effect}`;
}

export function scopeText(scope: string[], fallback: string): string {
  return scope.length === 0 ? fallback : scope.join(' › ');
}

export function SqlConsole({ view, script, setScript, scope, selected, scopeFallback, onRun, onStop, onConfirm, onCancelConfirm }: {
  view: ConsoleView;
  script: string;
  setScript: (s: string) => void;
  /** Where the next run goes. */
  scope: string[];
  /** The container picked in the tree. */
  selected: string[];
  scopeFallback: string;
  onRun: () => void;
  onStop: () => void;
  onConfirm: () => void;
  onCancelConfirm: () => void;
}) {
  const { t } = useI18n();
  const [now, setNow] = useState(Date.now());
  const areaId = useId();
  const reasonId = useId();

  // The elapsed time while a script runs: a display only.
  useEffect(() => {
    if (!view.running) return;
    const timer = setInterval(() => setNow(Date.now()), 500);
    return () => clearInterval(timer);
  }, [view.running]);

  const empty = script.trim() === '';
  const runDisabled = view.running || empty;
  const onKey = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) {
      e.preventDefault();
      if (!runDisabled) onRun();
    }
  };
  const txElsewhere = view.inTransaction && view.scope !== null && JSON.stringify(view.scope) !== JSON.stringify(selected);

  return (
    <section className="sql-view" aria-label={t('sql.title')} data-testid="sql-view">
      <div className="view-head">
        <h2 className="view-title">{t('sql.title')}</h2>
        <p className="muted" data-testid="sql-scope">
          {t('sql.runs_in')} <span className="name">{scopeText(scope, scopeFallback)}</span>
        </p>
      </div>
      {txElsewhere && view.scope && (
        <Guidance tone="blocked" title={t('sql.tx_elsewhere.title', { place: scopeText(view.scope, scopeFallback), picked: scopeText(selected, scopeFallback) })} next={t('sql.tx_elsewhere.next')} />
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
        id={areaId}
        className="sql-area"
        value={script}
        onChange={(e) => setScript(e.target.value)}
        onKeyDown={onKey}
        spellCheck={false}
        autoCapitalize="off"
        autoComplete="off"
        rows={8}
        placeholder={t('sql.placeholder')}
        data-testid="sql-area"
      />
      <div className="actions">
        <button type="button" className="btn btn-primary" onClick={onRun} disabled={runDisabled} aria-describedby={runDisabled ? reasonId : undefined} data-testid="sql-run">
          {t('sql.run')}
        </button>
        {view.running && (
          <button type="button" className="btn btn-danger" onClick={onStop} disabled={view.stopping} data-testid="sql-stop">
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
      {view.note === 'closed_tx' && (
        <Guidance tone="failed" testId="sql-closed-tx" title={t('sql.closed_tx.title')} why={t('sql.closed_tx.why')} next={t('sql.closed_tx.next')} />
      )}
      {view.error !== null && <ErrorGuide error={view.error} testId="sql-failed" />}
      {view.answer && <Results results={view.answer.results} />}

      {view.confirm && (
        <ConfirmDialog
          title={t('sql.confirm.title')}
          confirmLabel={t('sql.confirm.yes')}
          danger
          busy={view.confirmBusy}
          onConfirm={onConfirm}
          onCancel={onCancelConfirm}
          testId="sql-confirm"
        >
          <p>{t('sql.confirm.lead', { n: view.confirm.statements.length })}</p>
          <ol className="confirm-list" data-testid="confirm-statements">
            {view.confirm.statements.map((s, i) => (
              <li key={i}>
                <span className={`effect effect-${s.effect}`}>{t(effectKey(s.effect))}</span>
                <pre className="sql-text">{s.text}</pre>
              </li>
            ))}
          </ol>
          <p>{t('sql.confirm.whole')}</p>
          <pre className="sql-text confirm-script" data-testid="confirm-script">
            {view.confirm.script}
          </pre>
          <p className="note">{t('sql.confirm.note')}</p>
        </ConfirmDialog>
      )}
    </section>
  );
}

function Results({ results }: { results: StatementResult[] }) {
  const { t, lang } = useI18n();
  const [picked, setPicked] = useState<{ result: number; set: number; row: number; col: number } | null>(null);
  const failedAt = results.findIndex((r) => r.error !== null);
  return (
    <div className="results" data-testid="sql-results">
      {results.map((r, i) => (
        <article key={i} className={`result${r.error ? ' result-failed' : ''}`} data-testid="sql-result">
          <header className="result-head">
            <span className="result-number">{t('sql.statement_n', { n: i + 1 })}</span>
            <span className={`effect effect-${r.statement.effect}`}>{t(effectKey(r.statement.effect))}</span>
            <code className="result-sql">{firstLine(r.statement.text)}</code>
          </header>
          {r.sets.map((s, j) => (
            <div key={j} className="result-set">
              {s.columns !== null ? (
                <>
                  <ResultTable columns={s.columns} rows={s.rows} onPick={(row, col) => setPicked({ result: i, set: j, row, col })} />
                  <p className="result-line" data-testid="result-rows">
                    {t('sql.rows', { n: numberText(s.rows.length, lang) })}
                    {s.more && <strong data-testid="result-more"> · {t('sql.more', { n: numberText(s.rows.length, lang) })}</strong>}
                  </p>
                  {picked && picked.result === i && picked.set === j && s.columns[picked.col] && s.rows[picked.row]?.[picked.col] && (
                    <CellDetail column={s.columns[picked.col]!} cell={s.rows[picked.row]![picked.col]!} onClose={() => setPicked(null)} />
                  )}
                </>
              ) : (
                <p className="result-line" data-testid="result-done">
                  {s.affected >= 0 ? t('sql.affected', { n: numberText(s.affected, lang) }) : t('sql.done')}
                </p>
              )}
              {s.messages.length > 0 && (
                <ul className="messages" aria-label={t('sql.messages')}>
                  {s.messages.map((m, k) => (
                    <li key={k} className="engine-words">
                      {m}
                    </li>
                  ))}
                </ul>
              )}
            </div>
          ))}
          {r.error && (
            <ErrorGuide error={statementError(r.error)} testId="statement-failed">
              <Position text={r.statement.text} position={r.error.position} />
              <p>{r.error.code === 'result_too_large' ? t('sql.after_cut') : t('sql.after_error')}</p>
            </ErrorGuide>
          )}
        </article>
      ))}
      {failedAt === -1 && results.length > 0 && (
        <p className="muted small" data-testid="sql-all-done">
          {t('sql.all_done', { n: results.length })}
        </p>
      )}
    </div>
  );
}

function Position({ text, position }: { text: string; position: number }) {
  const { t } = useI18n();
  const at = lineAndColumn(text, position);
  if (!at || position < 0) return null;
  return <p className="small">{t('sql.position', { line: at.line, column: at.column })}</p>;
}
