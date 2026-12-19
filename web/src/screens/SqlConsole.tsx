import { useEffect, useId, useMemo, useRef, useState, useSyncExternalStore, type KeyboardEvent, type ReactNode } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { clockText, numberText, type TextKey } from '../i18n/i18n.ts';
import { ApiError, asideWords } from '../lib/api.ts';
import { sizeText } from '../lib/cells.ts';
import { firstLine, lineAndColumn } from '../lib/cells.ts';
import { homeOf, noPlaceKey, openedVersusNow } from '../lib/consolePlace.ts';
import { closeUnknown, type ConsoleSession } from '../lib/consoleSession.ts';
import { engineMark } from '../lib/engines.ts';
import { statementError } from '../lib/explain.ts';
import { differs } from '../lib/guard.ts';
import { CONSOLE_ROWS, CONSOLE_SECONDS } from '../lib/limits.ts';
import { hasMarked, needsRuns } from '../lib/marks.ts';
import { confirmGroups } from '../lib/run.ts';
import { tokenLines, type TokenKind } from '../lib/sqltokens.ts';
import type { ConfirmTarget, Connection, Driver, Effect, RunAnswer, Statement } from '../lib/wire.ts';
import { ResultTable } from '../ui/Cells.tsx';
import { ConnectionIdentity } from '../ui/ConnectionIdentity.tsx';
import { ConfirmDialog } from '../ui/Dialog.tsx';
import { Busy, DoorAside, ErrorGuide, Guidance } from '../ui/Guidance.tsx';
import { EngineTag, Icon } from '../ui/Icon.tsx';
import { usePanelInfo } from '../ui/panelInfo.ts';
import { Shown } from '../ui/Shown.tsx';

// An SQL console as a document: an editor, Run and Stop, and below it the
// result of each statement and the messages. The console's session opens in
// the place it was made for, which the toolbar names. The editor colours the
// text for reading only (lib/sqltokens.ts): what is sent is always the text
// itself, and a text that holds characters which draw nothing or reorder
// their neighbours is not coloured at all.
//
// A destructive statement, or one the driver could not class, runs only after
// the program's own confirmation window. The window names the connection
// (its name, kind, server, user and database) and where the SQL runs, lists
// exactly the statements concerned, each with the line of the script it
// starts on, and shows the whole script that will run, every character that
// draws nothing, looks like another or reorders its neighbours shown as a
// mark (ui/Shown.tsx). The editor cannot mark them, so a notice under it says
// when the script holds any.
//
// The window names what the statements would run on from the program's own
// answer (target: the saved connection as the console's session was opened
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
//
// A run that ends in place before anything was sent to run because the
// console's making has an outcome not known says so in the results
// (lib/consoleSession.ts, ensure), apart from a run's own outcome not known.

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

const TOKEN_CLASS: Record<TokenKind, string> = {
  kw: 'q-kw',
  type: 'q-ty',
  fn: 'q-fn',
  str: 'q-s',
  name: 'q-nm',
  num: 'q-n',
  com: 'q-cm',
  punct: 'q-p',
  plain: '',
};

export function SqlConsole({ session, place, connection, drivers }: {
  session: ConsoleSession;
  /** Where the console's session opens. */
  place: string[];
  /** The connection the page shows. */
  connection: Connection;
  drivers: Driver[];
}) {
  const { t, locale, lang } = useI18n();
  // The panel way, when the window may hold one connection to the database:
  // the console says so before anything is refused (ui/panelInfo.ts).
  const panelInfo = usePanelInfo();
  const view = useSyncExternalStore(session.subscribe, () => session.state);
  const [now, setNow] = useState(Date.now());
  const reasonId = useId();
  const noticeId = useId();
  const whereId = useId();
  const leadId = useId();
  const againId = useId();
  const areaRef = useRef<HTMLTextAreaElement>(null);
  const preRef = useRef<HTMLPreElement>(null);
  const gutRef = useRef<HTMLDivElement>(null);

  // The elapsed time while a script runs: a display only.
  useEffect(() => {
    if (!view.running) return;
    const timer = setInterval(() => setNow(Date.now()), 500);
    return () => clearInterval(timer);
  }, [view.running]);

  const script = view.script;
  const empty = script.trim() === '';
  // While the tab's close is under way nothing is run on its console (lib/consoleSession.ts, run).
  const runDisabled = view.running || view.closing || empty;
  const marked = hasMarked(script);
  // A text the colouring cannot draw in the editor's own order is left plain.
  const coloured = !marked && !needsRuns(script);
  const lines = useMemo(() => (coloured ? tokenLines(script) : null), [coloured, script]);
  const lineCount = script.split('\n').length;
  const driverOf = (c: Connection) => drivers.find((d) => d.id === c.driver) ?? null;
  // An opened place that names nothing is where the connection signs in: its
  // database where its driver's form names one, else no database at all
  // (lib/consolePlace.ts).
  const scopeFallback = t(noPlaceKey(homeOf(driverOf(connection), connection)));
  const run = () => {
    if (!runDisabled) session.run();
  };
  const onKey = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) {
      e.preventDefault();
      run();
    }
  };
  const syncScroll = () => {
    const a = areaRef.current;
    if (!a) return;
    if (preRef.current) {
      preRef.current.scrollTop = a.scrollTop;
      preRef.current.scrollLeft = a.scrollLeft;
    }
    if (gutRef.current) gutRef.current.scrollTop = a.scrollTop;
  };
  useEffect(syncScroll, [script]);

  /** What the window names: the program's own answer when it gives one. */
  const runsOn = view.confirm?.target?.connection ?? connection;
  const runsOnHome = homeOf(driverOf(runsOn), runsOn);
  const confirmFallback = t(noPlaceKey(runsOnHome));
  const groups = confirmGroups(view.confirm?.statements ?? []);
  const gutter: ReactNode[] = [];
  for (let i = 1; i <= lineCount; i++) gutter.push(<div key={i}>{numberText(i, lang)}</div>);

  return (
    <section className="sql-view" aria-label={t('sql.title')} data-testid="sql-view">
      <div className="tb" role="toolbar" aria-label={t('sql.toolbar')}>
        <button type="button" className="btn btn-primary" onClick={run} disabled={runDisabled} aria-describedby={runDisabled ? reasonId : undefined} aria-keyshortcuts="Control+Enter" data-testid="sql-run">
          <Icon name="run" />
          {t('sql.run')}
          <span className="kbd">{t('kbd.run')}</span>
        </button>
        {view.running && (
          <button type="button" className="btn btn-danger" onClick={() => void session.stop()} disabled={view.stopping} data-testid="sql-stop">
            <Icon name="stop" />
            {view.stopping ? t('sql.stopping') : t('sql.stop')}
          </button>
        )}
        {runDisabled && (
          <span id={reasonId} className="reason">
            {view.running ? t('sql.reason.running') : view.closing ? t('sql.reason.closing') : t('sql.reason.empty')}
          </span>
        )}
        <div className="right">
          <span className="muted scope-line" data-testid="sql-scope">
            {/* The console does not ask the server where SQL runs: this is where its session was, or will be, opened. */}
            {t('sql.opened_in')} <ScopeText scope={place} fallback={scopeFallback} />
          </span>
          {view.inTransaction ? (
            <span className="chip warn" data-testid="tx-badge">
              {t('ws.tx_badge')}
            </span>
          ) : (
            <span className="chip">{t('sql.no_tx')}</span>
          )}
          <span className="muted">{t('status.limits.sql', { rows: numberText(CONSOLE_ROWS, lang), seconds: CONSOLE_SECONDS })}</span>
        </div>
      </div>
      {panelInfo?.connections === 1 && (
        <p className="note one-connection" data-testid="sql-one-connection">
          <Icon name="info" size="s" />
          <span>{t('panel.one_connection')}</span>
        </p>
      )}
      {view.inTransaction && (
        <div className="note tx-bar" role="status" data-testid="tx-open">
          <Icon name="warn" size="s" />
          <span>
            <strong>{t('sql.tx.title')}</strong> {t('sql.tx.body')}
          </span>
        </div>
      )}
      {/* A close of this tab that did not close (lib/consoleSession.ts, askClose): said here, where the tab stays. */}
      {view.closeAsked !== null && (
        <div className="sql-close-note">
          <Guidance
            tone={closeUnknown(view.closeAsked) ? 'unknown' : 'failed'}
            testId={`sql-close-${view.closeAsked.replace('_', '-')}`}
            title={t(`sql.close.${view.closeAsked}.title`)}
            next={t(`sql.close.${view.closeAsked}.next`)}
          >
            {/* A close the door held: its own sentence beside the page's words. */}
            {view.closeAsked === 'held' && <DoorAside words={asideWords(view.closeError)} />}
          </Guidance>
          {/* The refusal itself, as a refused request is said everywhere else. */}
          {view.closeAsked === 'refused' && view.closeError !== null && <ErrorGuide error={view.closeError} testId="sql-close-answer" />}
        </div>
      )}
      <div className="sql-split">
        <div className={`editor${coloured ? '' : ' plain'}`}>
          <div className="gut" ref={gutRef} aria-hidden="true">
            {gutter}
          </div>
          <div className="code-stack">
            {lines && (
              <pre className="hl" ref={preRef} aria-hidden="true">
                {lines.map((line, i) => (
                  <div key={i}>
                    {line.map((tok, j) => (tok.kind === 'plain' ? tok.text : <span key={j} className={TOKEN_CLASS[tok.kind]}>{tok.text}</span>))}
                    {'\n'}
                  </div>
                ))}
              </pre>
            )}
            <textarea
              ref={areaRef}
              className="sql-area"
              value={script}
              onChange={(e) => session.edit(e.target.value)}
              onKeyDown={onKey}
              onScroll={syncScroll}
              spellCheck={false}
              autoCapitalize="off"
              autoComplete="off"
              wrap="off"
              aria-label={t('sql.area')}
              placeholder={t('sql.placeholder')}
              aria-describedby={marked ? noticeId : undefined}
              data-testid="sql-area"
            />
          </div>
        </div>
        {marked && (
          <p id={noticeId} className="field-warning" data-testid="sql-marked-notice">
            {t('sql.marked.notice')}
          </p>
        )}

        <div className="sql-out">
          <div className="sql-results">
            <div className="panel-head">
              <span className="title">{t('sql.results')}</span>
            </div>
            <div className="out-body">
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
                <Guidance tone="failed" testId="sql-too-large" title={t('sql.too_large.title', { size: sizeText(view.tooLarge, locale) })} next={t('sql.too_large.next')} />
              )}
              {view.note === 'closed' && <Guidance tone="failed" testId="sql-closed" title={t('sql.closed.title')} why={t('sql.closed.why')} next={t('sql.closed.next')} />}
              {view.note === 'closed_tx' && (
                <Guidance tone="failed" testId="sql-closed-tx" title={t('sql.closed_tx.title')} why={t('sql.closed_tx.why')} next={t('sql.closed_tx.next')} />
              )}
              {view.note === 'refused' && <Guidance tone="failed" testId="sql-refused" title={t('sql.refused.title')} why={t('sql.refused.why')} next={t('sql.refused.next')} />}
              {view.note === 'refused_confirmed' && (
                <Guidance tone="failed" testId="sql-refused" title={t('sql.refused_confirmed.title')} why={t('sql.refused.why')} next={t('sql.refused_confirmed.next')} />
              )}
              {view.note === 'stopped_before' && (
                <Guidance tone="neutral" testId="sql-stopped-before" title={t('sql.stopped_before.title')} next={t('sql.stopped_before.next')} />
              )}
              {/* The console's making has an outcome not known (lib/consoleSession.ts, ensure): kept apart from a run's own. */}
              {view.note === 'make_unknown' && (
                <Guidance tone="unknown" testId="sql-make-unknown" title={t('sql.make_unknown.title')} why={t('sql.make_unknown.why')} next={t('sql.make_unknown.next')}>
                  <DoorAside words={asideWords(view.noteError)} />
                </Guidance>
              )}
              {/* A connection that is not open is said once, by the connection's own problem above the document (lib/guard.ts), not as this console's failure. */}
              {view.error !== null && !(view.error instanceof ApiError && view.error.code === 'not_open') && <ErrorGuide error={view.error} testId="sql-failed" />}
              {view.confirmSpent && (
                <p className="note" data-testid="sql-confirm-spent">
                  <Icon name="info" size="s" />
                  <span>{t('sql.confirm_spent')}</span>
                </p>
              )}
              {view.answer && <Results answer={view.answer} />}
              {!view.answer && !view.running && view.note === null && view.error === null && view.tooLarge === null && !view.confirmSpent && <p className="muted pad">{t('sql.nothing_yet')}</p>}
            </div>
          </div>
          <div className="sql-messages">
            <div className="panel-head">
              <span className="title">{t('sql.messages')}</span>
            </div>
            <div className="out-body">{view.answer ? <Messages answer={view.answer} /> : <p className="muted pad">{t('sql.no_messages')}</p>}</div>
          </div>
        </div>
      </div>

      {view.confirm && (
        <ConfirmDialog
          title={t('sql.confirm.title')}
          confirmLabel={t('sql.confirm.yes')}
          danger
          wide
          busy={view.confirmBusy || view.closing}
          onConfirm={() => session.confirmRun()}
          onCancel={() => session.cancelConfirm()}
          returnFocus={areaRef}
          describedBy={view.confirm.again ? `${againId} ${whereId} ${leadId}` : `${whereId} ${leadId}`}
          testId="sql-confirm"
          footNote={
            <>
              <Icon name="clock" size="s" />
              {t('status.limits.sql', { rows: numberText(CONSOLE_ROWS, lang), seconds: CONSOLE_SECONDS })}
            </>
          }
        >
          {view.confirm.again && (
            <p className="note" id={againId} data-testid="confirm-again">
              <Icon name="warn" size="s" />
              <span>{t('sql.confirm.again')}</span>
            </p>
          )}
          {runsOn !== connection && differs(runsOn, connection) && (
            <div className="note" data-testid="confirm-differs">
              <Icon name="warn" size="s" />
              <div>
                <p>{t('sql.confirm.differs')}</p>
                <p>
                  <span className="muted">{t('sql.confirm.page_shows')}</span> <Shown text={connection.name} oneLine className="name" /> · <ConnectionIdentity connection={connection} driver={driverOf(connection)} />
                </p>
              </div>
            </div>
          )}
          <div className="confirm-where kv" data-testid="confirm-where" id={whereId}>
            <p>
              <span className="k muted">{t('sql.confirm.connection')}</span>{' '}
              <span className="v">
                <EngineTag letters={engineMark(drivers, runsOn.driver).letters} tone={engineMark(drivers, runsOn.driver).tone} />
                <Shown text={runsOn.name} oneLine className="name" />
                <br />
                <ConnectionIdentity connection={runsOn} driver={driverOf(runsOn)} />
              </span>
            </p>
            <ConfirmPlaceLines target={view.confirm.target} opened={view.confirm.target?.openedPath ?? view.scope ?? place} scopeFallback={confirmFallback} unnamedHome={runsOnHome !== null} />
          </div>
          {view.confirm.marked && (
            <p className="note" data-testid="confirm-marked-notice">
              <Icon name="warn" size="s" />
              <span>{t('sql.confirm.marked')}</span>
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
          <div className="note danger">
            <Icon name="warn" size="s" />
            <div className="grow-1">
              <p id={leadId}>{t('sql.confirm.lead', { n: groups.asked.length })}</p>
              <ul className="confirm-list" data-testid="confirm-statements">
                {groups.asked.map((s, i) => (
                  <ConfirmStatement key={i} statement={s} script={view.confirm!.script} total={view.confirm!.total} testId="confirm-statement" />
                ))}
              </ul>
            </div>
          </div>
          <p>{t('sql.confirm.whole')}</p>
          <ScriptView script={view.confirm.script} asked={groups.asked} />
          <p className="note" data-testid="confirm-note">
            <Icon name="info" size="s" />
            <span>{t(view.inTransaction ? 'sql.confirm.note_tx' : 'sql.confirm.note')}</span>
          </p>
        </ConfirmDialog>
      )}
    </section>
  );
}

/**
 * The whole script in the confirmation window, exactly as the program returned
 * it, every hidden character a mark (ui/Shown.tsx). Line numbers stand beside
 * it, and the lines of the statements asked about are marked.
 */
function ScriptView({ script, asked }: { script: string; asked: Statement[] }) {
  const { lang } = useI18n();
  const lines = script.split('\n');
  const markedLines = new Set<number>();
  for (const s of asked) {
    const at = statementLine(script, s.offset);
    if (!at) continue;
    const span = s.text.split('\n').length;
    for (let l = at.line; l < at.line + span; l++) markedLines.add(l);
  }
  return (
    <div className="code box">
      <div className="gut" aria-hidden="true">
        {lines.map((_, i) => (
          <div key={i} className={markedLines.has(i + 1) ? 'mk' : undefined}>
            {numberText(i + 1, lang)}
          </div>
        ))}
      </div>
      <div className="src">
        <div className="marks" aria-hidden="true">
          {lines.map((_, i) => (
            <div key={i} className={markedLines.has(i + 1) ? 'mk' : undefined} />
          ))}
        </div>
        <pre className="sql-text confirm-script" data-testid="confirm-script">
          <Shown text={script} />
        </pre>
      </div>
    </div>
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
            <Icon name={r.error ? 'err' : 'ok'} size="s" className={r.error ? 'k-err' : 'k-ok'} />
            <span className="result-number">{t('sql.statement_n', { n: i + 1 })}</span>
            <span className={`chip effect effect-${r.statement.effect}`}>{t(effectKey(r.statement.effect))}</span>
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
        <p className="muted pad" data-testid="sql-all-done">
          {t('sql.all_done', { n: results.length })}
        </p>
      )}
      {failedAt === -1 && notRun !== null && notRun > 0 && (
        <p className="note" data-testid="sql-not-run">
          <Icon name="info" size="s" />
          <span>{t('sql.not_run', { n: numberText(notRun, lang) })}</span>
        </p>
      )}
    </div>
  );
}

/** The messages list: one line a statement, then the database's own messages, in order. */
function Messages({ answer }: { answer: RunAnswer }) {
  const { t, lang } = useI18n();
  return (
    <ul className="msgs" aria-label={t('sql.messages')} data-testid="sql-messages">
      {answer.results.map((r, i) => (
        <li key={i} className="msg-group">
          <div className={`msg${r.error ? ' failed' : ''}`}>
            <Icon name={r.error ? 'err' : 'ok'} size="s" className={r.error ? 'k-err' : 'k-ok'} />
            <span className="who">{t('sql.statement_n', { n: i + 1 })}</span>
            <span className="what">
              {r.error
                ? t('sql.msg.failed')
                : r.sets.map((s) => (s.columns !== null ? t('sql.rows', { n: numberText(s.rows.length, lang) }) : s.affected >= 0 ? t('sql.affected', { n: numberText(s.affected, lang) }) : t('sql.done'))).filter((x, k, all) => all.indexOf(x) === k).join(' · ')}
            </span>
          </div>
          {r.sets.some((s) => s.messages.length > 0) && (
            <ul className="messages" data-testid="result-messages">
              {r.sets.flatMap((s, j) =>
                s.messages.map((m, k) => (
                  <li key={`${j}.${k}`} className="msg engine-words">
                    <Icon name="info" size="s" />
                    <span className="who">{t('sql.msg.server')}</span>
                    <Shown text={m} className="what" />
                  </li>
                )),
              )}
            </ul>
          )}
        </li>
      ))}
    </ul>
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
function ConfirmPlaceLines({ target, opened, scopeFallback, unnamedHome }: { target: ConfirmTarget | null; opened: string[]; scopeFallback: string; unnamedHome: boolean }) {
  const { t } = useI18n();
  const place = target?.place ?? null;
  const openedLine = (
    <p data-testid="confirm-opened-in">
      <span className="k muted">{t('sql.confirm.opened_in')}</span> <span className="v"><ScopeText scope={opened} fallback={scopeFallback} /></span>
    </p>
  );
  if (place) {
    const own = place.path.length >= 2 ? place.path[place.path.length - 1] : null;
    const searchShown = place.search.some((name) => name !== own);
    // Opened with no place, on a connection that signs in to a database: the
    // page cannot tell that place from where a statement runs now (the names
    // the server gives it), so it says where it was opened and claims no move
    // (lib/consolePlace.ts, openedVersusNow).
    const versus = openedVersusNow(opened, place.path, unnamedHome);
    const unnamed = versus === 'unnamed';
    const moved = versus === 'moved';
    return (
      <>
        <p data-testid="confirm-runs-in">
          <span className="k muted">{t('sql.runs_in')}</span>{' '}
          <span className="v">{place.path.length > 0 ? <ScopeText scope={place.path} fallback={scopeFallback} /> : t('sql.confirm.no_database')}</span>
        </p>
        <p data-testid="confirm-as">
          <span className="k muted">{t('sql.confirm.as')}</span> <span className="v"><Shown text={place.user} oneLine className="name" /></span>
        </p>
        {searchShown && (
          <p data-testid="confirm-search">
            <span className="k muted">{t('sql.confirm.search')}</span> <span className="v"><NameList names={place.search} /></span>
          </p>
        )}
        {moved && (
          <p className="field-warning wide" data-testid="confirm-moved">
            {t('sql.confirm.moved')} <ScopeText scope={opened} fallback={scopeFallback} />
          </p>
        )}
        {unnamed && openedLine}
      </>
    );
  }
  if (target?.placeUnknown) {
    return (
      <>
        <p className="field-warning wide" data-testid="confirm-place-unknown">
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
      <span className={`chip effect effect-${s.effect}`}>{t(effectKey(s.effect))}</span>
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
      {numbered && <span data-testid="confirm-index">{t('sql.confirm.statement', { index: numberText(numbered.index, lang), total: numberText(numbered.total, lang) })}</span>}
      {numbered && at && ' · '}
      {at && <span data-testid="confirm-at">{t('sql.confirm.at', { line: numberText(at.line, lang), lines: numberText(at.lines, lang) })}</span>}
    </span>
  );
}

function Position({ text, position }: { text: string; position: number }) {
  const { t } = useI18n();
  const at = lineAndColumn(text, position);
  if (!at || position < 0) return null;
  return <p>{t('sql.position', { line: at.line, column: at.column })}</p>;
}
