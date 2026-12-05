import { useEffect, useId, useRef, useState, type KeyboardEvent } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { clockText, numberText, type TextKey } from '../i18n/i18n.ts';
import { sizeText } from '../lib/cells.ts';
import { firstLine, lineAndColumn } from '../lib/cells.ts';
import type { ConsoleSession, ConsoleView } from '../lib/consoleSession.ts';
import { statementError } from '../lib/explain.ts';
import { differs } from '../lib/guard.ts';
import { hasMarked } from '../lib/marks.ts';
import { confirmGroups } from '../lib/run.ts';
import type { ConfirmTarget, Connection, Driver, Effect, RunAnswer, Statement } from '../lib/wire.ts';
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
// The window names what the statements would run on from the program's own
// answer (target: the saved connection as the SQL tab's session was opened
// with it, and the place the session was opened in), never from what the page
// shows; when the two differ it says so before Confirm. The place is what the
// server said at the moment of asking (where a statement would run now, as
// which user, and the search order of unqualified names), with a plain note
// when the session was moved from where it was opened. When the server could
// not say it, the window says that the place is not known and why, and names
// where the session was opened as only that (ConfirmPlaceLines). A statement
// of the script itself may move the session (a USE, a SET search_path): every
// such statement before the last one that asks is listed first, in a group of
// its own (lib/run.ts, confirmGroups). Each statement is placed by its number
// among the script's statements and the line it starts on.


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

export function SqlConsole({ view, session, scope, selected, scopeFallback, connection, drivers }: {
  view: ConsoleView;
  session: ConsoleSession;
  /** Where the next run goes. */
  scope: string[];
  /** The container picked in the tree. */
  selected: string[];
  scopeFallback: string;
  /** The connection the page shows. */
  connection: Connection;
  drivers: Driver[];
}) {
  const { t, locale } = useI18n();
  const [now, setNow] = useState(Date.now());
  const areaId = useId();
  const reasonId = useId();
  const noticeId = useId();
  const whereId = useId();
  const leadId = useId();
  const againId = useId();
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
  const driverOf = (c: Connection) => drivers.find((d) => d.id === c.driver) ?? null;
  /** What the window names: the program's own answer when it gives one. */
  const runsOn = view.confirm?.target?.connection ?? connection;
  const groups = confirmGroups(view.confirm?.statements ?? []);
  const txElsewhere = view.inTransaction && view.scope !== null && JSON.stringify(view.scope) !== JSON.stringify(selected);

  return (
    <section className="sql-view" aria-label={t('sql.title')} data-testid="sql-view">
      <div className="view-head">
        <h2 className="view-title">{t('sql.title')}</h2>
        <p className="muted scope-line" data-testid="sql-scope">
          {/* The tab does not ask the server where SQL runs: this is where its session was, or will be, opened. */}
          {t('sql.opened_in')} <ScopeText scope={scope} fallback={scopeFallback} />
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
        // The live sentence stays still; the clock beside it is not announced at every tick.
        <div className="sql-running" data-testid="sql-running">
          <Busy testId="sql-running-live">{t('sql.running')}</Busy>
          <span className="muted" data-testid="sql-clock">
            {clockText(view.startedAt ? (now - view.startedAt) / 1000 : 0)}
          </span>
        </div>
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
      {view.note === 'refused' && (
        <Guidance tone="failed" testId="sql-refused" title={t('sql.refused.title')} why={t('sql.refused.why')} next={t('sql.refused.next')} />
      )}
      {view.note === 'refused_confirmed' && (
        <Guidance tone="failed" testId="sql-refused" title={t('sql.refused_confirmed.title')} why={t('sql.refused.why')} next={t('sql.refused_confirmed.next')} />
      )}
      {view.note === 'stopped_before' && (
        <Guidance tone="neutral" testId="sql-stopped-before" title={t('sql.stopped_before.title')} next={t('sql.stopped_before.next')} />
      )}
      {view.error !== null && <ErrorGuide error={view.error} testId="sql-failed" />}
      {view.confirmSpent && (
        <p className="note" data-testid="sql-confirm-spent">
          {t('sql.confirm_spent')}
        </p>
      )}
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
          describedBy={view.confirm.again ? `${againId} ${whereId} ${leadId}` : `${whereId} ${leadId}`}
          testId="sql-confirm"
        >
          {view.confirm.again && (
            <p className="field-warning" id={againId} data-testid="confirm-again">
              {t('sql.confirm.again')}
            </p>
          )}
          {runsOn !== connection && differs(runsOn, connection) && (
            <div className="field-warning" data-testid="confirm-differs">
              <p>{t('sql.confirm.differs')}</p>
              <p>
                <span className="muted">{t('sql.confirm.page_shows')}</span> <Shown text={connection.name} oneLine className="name" /> ·{' '}
                <ConnectionIdentity connection={connection} driver={driverOf(connection)} />
              </p>
            </div>
          )}
          <div className="confirm-where" data-testid="confirm-where" id={whereId}>
            <p>
              <span className="muted">{t('sql.confirm.connection')}</span> <Shown text={runsOn.name} oneLine className="name" />
              <br />
              <ConnectionIdentity connection={runsOn} driver={driverOf(runsOn)} />
            </p>
            <ConfirmPlaceLines target={view.confirm.target} opened={view.confirm.target?.openedPath ?? view.scope ?? scope} scopeFallback={scopeFallback} />
          </div>
          {view.confirm.marked && (
            <p className="field-warning" data-testid="confirm-marked-notice">
              {t('sql.confirm.marked')}
            </p>
          )}
          {groups.before.length > 0 && (
            <>
              <p data-testid="confirm-before-lead">{t('sql.confirm.before')}</p>
              <ul className="confirm-list confirm-before" data-testid="confirm-before">
                {groups.before.map((s, i) => (
                  <ConfirmStatement key={i} statement={s} script={view.confirm!.script} total={view.confirm!.total} testId="confirm-before-statement" />
                ))}
              </ul>
            </>
          )}
          <p id={leadId}>{t('sql.confirm.lead', { n: groups.asked.length })}</p>
          <ul className="confirm-list" data-testid="confirm-statements">
            {groups.asked.map((s, i) => (
              <ConfirmStatement key={i} statement={s} script={view.confirm!.script} total={view.confirm!.total} testId="confirm-statement" />
            ))}
          </ul>
          <p>{t('sql.confirm.whole')}</p>
          <pre className="sql-text confirm-script" data-testid="confirm-script">
            <Shown text={view.confirm.script} />
          </pre>
          <p className="note" data-testid="confirm-note">
            {t(view.inTransaction ? 'sql.confirm.note_tx' : 'sql.confirm.note')}
          </p>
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

/** The user and the names of the search order are the server's text: drawn as every other. */
function NameList({ names }: { names: string[] }) {
  return (
    <>
      {names.map((name, i) => (
        <span key={i}>
          {i > 0 && ', '}
          <Shown text={name} oneLine className="name" />
        </span>
      ))}
    </>
  );
}

/**
 * Where the window's statements would run. With the server's answer of the
 * moment (place): the place, the user, the search order when it holds more
 * than the place's own schema, and a plain note when the session was moved
 * from where it was opened. Without it: that the place is not known now, why,
 * and where the session was opened, said as that and nothing more.
 */
function ConfirmPlaceLines({ target, opened, scopeFallback }: { target: ConfirmTarget | null; opened: string[]; scopeFallback: string }) {
  const { t } = useI18n();
  const place = target?.place ?? null;
  const openedLine = (
    <p data-testid="confirm-opened-in">
      <span className="muted">{t('sql.confirm.opened_in')}</span> <ScopeText scope={opened} fallback={scopeFallback} />
    </p>
  );
  if (place) {
    const own = place.path.length >= 2 ? place.path[place.path.length - 1] : null;
    const searchShown = place.search.some((name) => name !== own);
    const moved = place.path.length !== opened.length || place.path.some((name, i) => name !== opened[i]);
    return (
      <>
        <p data-testid="confirm-runs-in">
          <span className="muted">{t('sql.runs_in')}</span>{' '}
          {place.path.length > 0 ? <ScopeText scope={place.path} fallback={scopeFallback} /> : t('sql.confirm.no_database')}
        </p>
        <p data-testid="confirm-as">
          <span className="muted">{t('sql.confirm.as')}</span> <Shown text={place.user} oneLine className="name" />
        </p>
        {searchShown && (
          <p data-testid="confirm-search">
            <span className="muted">{t('sql.confirm.search')}</span> <NameList names={place.search} />
          </p>
        )}
        {moved && (
          <p className="field-warning" data-testid="confirm-moved">
            {t('sql.confirm.moved')} <ScopeText scope={opened} fallback={scopeFallback} />
          </p>
        )}
      </>
    );
  }
  if (target?.placeUnknown) {
    return (
      <>
        <p className="field-warning" data-testid="confirm-place-unknown">
          {t('sql.confirm.place_unknown')} {t(`sql.confirm.place_unknown.${target.placeUnknown}`)}
        </p>
        {openedLine}
      </>
    );
  }
  return openedLine;
}

/** One statement of the confirmation window: where it stands, what it does, its text. */
function ConfirmStatement({ statement: s, script, total, testId }: { statement: Statement; script: string; total: number | null; testId: string }) {
  const { t } = useI18n();
  return (
    <li data-testid={testId} data-effect={s.effect}>
      <StatementPlace script={script} offset={s.offset} index={s.index} total={total} />
      <span className={`effect effect-${s.effect}`}>{t(effectKey(s.effect))}</span>
      <pre className="sql-text">
        <Shown text={s.text} />
      </pre>
    </li>
  );
}

function StatementPlace({ script, offset, index, total }: { script: string; offset: number; index: number | undefined; total: number | null }) {
  const { t, lang } = useI18n();
  const at = statementLine(script, offset);
  const numbered = typeof index === 'number' && index >= 1 && total !== null ? { index, total } : null;
  return (
    <span className="statement-place">
      {numbered && (
        <span data-testid="confirm-index">{t('sql.confirm.statement', { index: numberText(numbered.index, lang), total: numberText(numbered.total, lang) })}</span>
      )}
      {numbered && at && ' · '}
      {at && <span data-testid="confirm-at">{t('sql.confirm.at', { line: numberText(at.line, lang), lines: numberText(at.lines, lang) })}</span>}
    </span>
  );
}

function Position({ text, position }: { text: string; position: number }) {
  const { t } = useI18n();
  const at = lineAndColumn(text, position);
  if (!at || position < 0) return null;
  return <p className="small">{t('sql.position', { line: at.line, column: at.column })}</p>;
}
