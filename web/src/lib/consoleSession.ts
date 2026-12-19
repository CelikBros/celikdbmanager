// The SQL console of an open connection, without the screen: the script being
// written, the run, the confirmation window's content, Stop, and the
// console's state on the program's side. The window holds one per console
// document (app/Shell.tsx), so that a script keeps running, and an open
// transaction stays visible, while the person looks at another document
// (screens/SqlConsole.tsx subscribes to it).
//
// A console lives on the program side until it is closed, its connection is
// closed, or it goes 10 minutes without running anything; closing rolls back a
// transaction left open in it (internal/core/work/work.go, ConsoleIdle).
//
// The confirmation: a script that holds a destructive statement, or one the
// driver could not class, is answered with the statements concerned and a
// token for exactly that script (run.ts). The window is built from that
// answer alone, and Confirm sends that same script with the token. The script
// being written is a different thing: editing it while the window is open
// changes nothing that is sent.
//
// The window names what the statements would run on as the program says it
// in the same answer (target: the saved connection as the console's open work
// was opened with it, the place the console was opened in, and where a
// statement would run now when the server could say it), and each
// statement's number among the script's statements. A confirmed run can be
// answered with a new question (the place changed between the question and
// the confirmation; nothing ran): the window shows the new answer and says
// so, and only a new press confirms it. Nothing loops by itself.
//
// A confirmation is spent by the run it is sent with: once the console takes
// that run, the token confirms nothing more, whatever becomes of the run
// (stopped, the place changed, refused, an engine error;
// internal/core/work/console.go, begin). Only a request refused before the
// console takes it (too_many_answers, the console busy, a malformed request)
// leaves it usable, and the page does not use it again either: the window
// closes when Confirm is pressed, the token goes with that one run, and after
// any outcome but a new question the next Run is sent without one, so the
// program asks again. When a confirmed run ends without an answer of its
// statements, the screen says so (confirmSpent).
//
// When the console ends behind an open window (its 10 minutes without use,
// its connection closed, edited or deleted; found by a status reading or by
// the run itself), the window closes and the screen says that the SQL tab's
// session was closed and nothing ran, and whether an open transaction was
// rolled back with it. Nothing is sent again by itself, confirmed or not: a
// new console is opened only when the person presses Run again. Confirm
// never does nothing without saying why.
//
// A script whose request would pass the program's 1 MiB limit on a request's
// size (internal/core/httpapi, maxBody) is not sent: the screen says to split
// it.
//
// One place. A session has one place, given when it is made (its SQL tab's
// place, fixed when the tab is opened; app/Shell.tsx), and never another: a
// session that holds a console runs on it, and one that holds none makes one
// in its place. Nothing is ever moved: a console holds what the tab's
// statements left in it (an open transaction, the session's settings), and
// moving would close it first, a close that can be refused or have an outcome
// not known, leaving the tab's work in a console it no longer holds.
//
// Making the console. The script is sent only once the console's making is
// answered. A making sent without an answer, or held by the panel's door
// after it passed it on or without saying that it did not (lib/api.ts,
// unknownOutcome), may have made a console whose id the page does not know:
// the run ends in place, nothing of the script ran, and the screen says that
// it is not known whether a session was opened for this SQL tab, that such a
// session is not this tab's, runs nothing and ends by itself after its time
// without use or with its connection's close, and that Run can be pressed
// again (make_unknown). The run's own outcome not known is a different thing,
// said as the run's error. The workspace is told (onUnseen), so that a read of
// the connection refused as busy with a console, while this page holds none
// there, says why (lib/statementWait.ts, madeUnseen). Any other answer of the
// making (a refusal, a hold that did not pass it on, not sent) fails the run in
// place as any failure does. A close of the tab asked while the making of the
// run under way now is on its way (the session holds no console) gives the run
// up and waits for that making's answer: the tab never goes while it is on its
// way (a console made then would be held by nothing). A console that making
// then answers with becomes this session's console (nothing of the run is sent
// on it), and the close goes on with it as with any console: its close is sent
// first, and the tab goes only when that close is known done; not sent,
// refused or not known, the tab stays and says so, as for every close of a
// tab. A making whose own outcome is not known: the workspace is told (as
// above) and the tab goes, with nothing known to close; any other answer, the
// tab goes. A making of an earlier run given up another way (stale) is not
// waited for; with a console held, the close is as for any console. Stop does
// nothing while a making is on its way: no statement runs yet.
//
// Closing. Two kinds of close, kept apart:
//   - A close the person asks for (the SQL tab's close, askClose): the close
//     is sent first, and the tab goes only when the close is known done or
//     the console known gone: the close answered with success, or 404 (gone
//     already), or 401 (the sign-in ended, which ends the page). While the
//     page gets no answer (lib/reach.ts) it fails in place, as everything
//     else does then: not sent (NOT_SENT), the console stays as it was, with
//     its id, and the screen says the close was not sent and nothing was
//     closed, so the person can ask again. Sent without an answer
//     (NO_ANSWER), or held by the panel's door after it passed the close on
//     or without saying that it did not (lib/api.ts, unknownOutcome; the
//     door answers a hold also when the connection to the program broke after
//     it wrote the request): the console stays too, the screen says the close
//     may or may not have reached the program (and, for a hold, that the
//     panel answered that it cannot pass requests on, with the door's own
//     sentence), and its state is read again when answers come again (the
//     page's notice of no answer, or the panel's held notice, goes) and at
//     the regular reading (closeAnswered): gone (404), the tab goes without a
//     second close (onClosed); read (200), the screen says the program has it
//     open and nothing was closed; any other answer decides nothing, and it
//     is read again at the next regular reading. Any other answer of the
//     close itself (the panel's door holding it with the word that it did not
//     pass it on, too many requests, a failure of the program, another
//     refusal): nothing goes, the console keeps its id, and the screen says
//     the close was refused, with the answer's own words, unless an earlier
//     close's outcome is not known: then the screen keeps saying that, and
//     that close is still read; only an answer settles it (askClose). Nothing
//     is sent again by itself. While the close is under way, a run asked on
//     the console is not sent, the console is not read, and no answer to a
//     reading decides anything, gone as little as open: the close's own
//     answer decides, or the next reading after it. A request already on its
//     way when the close was sent (the regular reading, a run, a Stop) that
//     finds the console gone once the close is said not known, and no close
//     is under way, settles that close as a reading of it does: the tab goes
//     without a second close (closeGone). A run on its way that finds the
//     console gone while a close is under way ends the console here (lost):
//     the tab then goes whatever that close answers, since the console is
//     gone either way.
//   - A close the page makes by itself when everything ends anyway (the
//     sign-in ended or was signed out, the window leaves; close): best-effort,
//     never said on the screen. The program ends those consoles with the
//     sign-in, and its connection's close ends them with it (forget).
//
// The regular reading of the console's state is not sent while a run is under
// way, and its answer (open or gone) decides nothing when a run began since it
// was sent, ended or not (runsBegun): the run's own answer does, and the next
// reading after it. The reading of a close whose outcome is not known
// (closeAnswered) is sent during a run too: gone, the tab goes; read, the
// screen says the program has it open, but a reading sent while a run was
// under way never sets the transaction state (runsBegun). A run that begins
// after the reading was sent clears the close not known (run, confirmRun),
// so that reading's answer sets nothing at all, and a later close is counted
// apart (closesSent). Once the session has ended (end: the tab went, the
// page left, its connection's close was found done), no late answer sets
// anything; a console whose making is answered after that, or after its run
// was given up any other way than by the tab's close (connectionClosed), is
// closed at once, best-effort, and never becomes the session's console
// (ensure). A close of the tab that waited for a making and finds the session
// ended meanwhile sets nothing: whoever ended it took the tab away
// (app/Shell.tsx finds the session no longer its own, and does nothing).

import { ApiError, connectionPath, consolePath, DOOR_HOLD, DOOR_LEFT, NOT_SENT, unknownOutcome, type Client } from './api.ts';
import { tooManyAnswers } from './busy.ts';
import { hasMarked } from './marks.ts';
import { runScript } from './run.ts';
import type { ConfirmTarget, ConsoleStatus, RunAnswer, Statement } from './wire.ts';

/**
 * cancelled: the person cancelled the window. closed: the SQL window was closed
 * on the program's side and nothing of the script ran. closed_tx: the same,
 * and the transaction that was open in it was rolled back. refused: the
 * program was already making as many large answers as it makes at once
 * (lib/busy.ts) and refused the run before anything ran; refused_confirmed:
 * the same, for a run the person had confirmed. Neither is sent again by
 * itself: the script stays in the text area, and the next Run is a new run,
 * sent without the confirmation, so the program asks again before what it
 * asks about. stopped_before: the run was stopped while the program asked the
 * server where the statements would run, before any of them ran
 * (internal/core/work/console.go answers that alone with the error
 * "stopped" in place of a run's answer). make_unknown: the console's making
 * got no answer (or was held after it may have been passed on): it is not
 * known whether a session was opened, and nothing of the script ran
 * (noteError holds the answer, for the door's sentence).
 */
export type ConsoleNote = 'cancelled' | 'closed' | 'closed_tx' | 'refused' | 'refused_confirmed' | 'stopped_before' | 'make_unknown' | null;

/**
 * What came of a close the person asked for that did not close (askClose):
 * not_sent: not sent, the page gets no answer, nothing was closed; no_answer:
 * sent without an answer, it may or may not have reached the program, read
 * again when an answer comes; held: the same, for a close the panel's door
 * held after passing it on or without saying that it did not (closeError
 * holds the hold, for the door's sentence); still_open: read again, the
 * program says the console is still open, nothing was closed; refused: the
 * close was answered with a refusal (closeError holds the answer), nothing
 * was closed.
 */
export type CloseAsked = 'not_sent' | 'no_answer' | 'held' | 'still_open' | 'refused' | null;

/** Whether what came of a close says that it may or may not have reached the program. */
export function closeUnknown(why: CloseAsked): boolean {
  return why === 'no_answer' || why === 'held';
}

/**
 * What the answer to a close the person asked for means (head of this file,
 * and lib/openConn.ts): gone (it was not there any more), ended (the sign-in
 * ended: the page ends), unknown (sent without an answer, or held by the
 * panel's door after it passed the close on or perhaps: it may or may not
 * have reached the program; lib/api.ts, unknownOutcome), or refused (any
 * other answer: nothing was closed). gone takes the statuses of the thing
 * closed; a console is gone on 404. Any other answer of the panel's door (a
 * hold of a close it did not pass on, the window's end; lib/api.ts,
 * DOOR_HOLD, DOOR_LEFT) is never the program's: it closed nothing, whatever
 * its status.
 */
export function closeOutcome(err: unknown, gone: (err: ApiError) => boolean): 'gone' | 'ended' | 'unknown' | 'refused' {
  if (unknownOutcome(err) !== null) return 'unknown';
  if (!(err instanceof ApiError) || err.code === DOOR_HOLD || err.code === DOOR_LEFT) return 'refused';
  if (err.status === 401) return 'ended';
  if (gone(err)) return 'gone';
  return 'refused';
}

/** The program refuses a request body larger than this (internal/core/httpapi/server.go, maxBody). */
export const MAX_REQUEST_BYTES = 1 << 20;

/** The size in bytes of the run request that would carry this script. */
export function runRequestBytes(script: string, confirmation = ''): number {
  const body: { script: string; confirmation?: string } = { script };
  if (confirmation !== '') body.confirmation = confirmation;
  return new TextEncoder().encode(JSON.stringify(body)).length;
}

export interface Confirmation {
  /** The script the token was given for: what the window shows and what Confirm sends. */
  script: string;
  statements: Statement[];
  token: string;
  /** The script holds characters shown as marks (lib/marks.ts). */
  marked: boolean;
  /** How many statements the script holds, as the program counted them; null when not said. */
  total: number | null;
  /** What the statements would run on, as the program said; null when not said. */
  target: ConfirmTarget | null;
  /**
   * The program asked again when the person had confirmed: where the
   * statements would run changed between the question and the confirmation,
   * and nothing ran. The window says so; only a new press confirms.
   */
  again: boolean;
}

export interface ConsoleView {
  /** The script in the text area. */
  script: string;
  scope: string[] | null;
  running: boolean;
  startedAt: number | null;
  inTransaction: boolean;
  answer: RunAnswer | null;
  /** The script the shown answer belongs to. */
  answeredScript: string;
  error: unknown;
  confirm: Confirmation | null;
  confirmBusy: boolean;
  note: ConsoleNote;
  /** The answer behind the note (make_unknown), for the door's sentence; null otherwise. */
  noteError: unknown;
  /** The size of a script refused before sending because it is too large; null otherwise. */
  tooLarge: number | null;
  stopping: boolean;
  /**
   * A confirmed run ended without an answer of its statements (stopped before
   * anything ran, or refused with an error): what the person confirmed is
   * spent, and the next Run is asked about again. The screen says so.
   */
  confirmSpent: boolean;
  /** A close the person asked for did not close: why (CloseAsked). */
  closeAsked: CloseAsked;
  /** The answer that refused the close (closeAsked refused), or the door's hold of it (held); null otherwise. */
  closeError: unknown;
  /** A close the person asked for is under way: nothing is run meanwhile. */
  closing: boolean;
}

export const EMPTY_CONSOLE: ConsoleView = {
  script: '',
  scope: null,
  running: false,
  startedAt: null,
  inTransaction: false,
  answer: null,
  answeredScript: '',
  error: null,
  confirm: null,
  confirmBusy: false,
  note: null,
  noteError: null,
  tooLarge: null,
  stopping: false,
  confirmSpent: false,
  closeAsked: null,
  closeError: null,
  closing: false,
};

/** What a run given up throws: as a request the page stopped. */
function givenUp(): DOMException {
  return new DOMException('The run was given up.', 'AbortError');
}

export type ConsoleClient = Pick<Client, 'post' | 'get' | 'del'>;

export class ConsoleSession {
  private readonly client: ConsoleClient;
  private readonly connId: string;
  /** The session's one place: every console of it is made there (head of this file). */
  private readonly place: string[];
  private readonly now: () => number;
  private readonly finished: (answer: RunAnswer) => void;
  private readonly runningNow: (running: boolean) => void;
  private readonly closedLater: () => void;
  private view: ConsoleView = EMPTY_CONSOLE;
  private id: string | null = null;
  private abort: AbortController | null = null;
  private readonly listeners = new Set<() => void>();
  /** A close the person asked for is under way. */
  private closing = false;
  /**
   * A close the person asked for was sent and got no answer (or was held
   * after it may have been passed on): the console's state is read when an
   * answer comes.
   */
  private closeUnanswered = false;
  /**
   * The makings on their way without an answer (ensure): more than one when a
   * run given up with its connection's close is pressed again before the
   * first making is answered.
   */
  private makings = 0;
  /**
   * The making of the latest run (ensure), until it is answered: the tab's
   * close waits for it only while it is the run under way now (its signal not
   * given up) and the session holds no console. byTab: the tab's close gave its
   * run up and waits; a console it answers with then becomes this session's.
   */
  private making: { signal: AbortSignal; byTab: boolean; answered: Promise<void> } | null = null;
  /** The session has ended (end): nothing it is answered sets anything any more. */
  private over = false;
  /** What the screen said of that close (its note and its error), said again when a later close settles nothing. */
  private closeUnknownSaid: { closeAsked: CloseAsked; closeError: unknown } = { closeAsked: null, closeError: null };
  /**
   * Counts the closes sent: a reading of the console (closeAnswered) that
   * finds it open says so only if no close was sent after the reading was
   * asked; otherwise it decides nothing, and the next reading does. Found
   * gone, it is gone, whenever it was asked. An answer that comes while a
   * close is under way decides nothing at all.
   */
  private closesSent = 0;
  /**
   * Counts the runs begun (run, confirmRun): a reading of the console's state
   * says nothing of the transaction when a run began after it was sent, ended
   * or not; the run's own answer does.
   */
  private runsBegun = 0;

  /**
   * onRunning: told each time a run of this console begins (true) and ends
   * (false), whatever ends it, the console's close included; the connection's
   * reads wait for it (lib/statementWait.ts). onClosed: a close the person
   * asked for that got no answer was found done (closeAnswered): the tab goes.
   * onUnseen: a making of a console got no answer (or was held after it may
   * have been passed on): a console this page does not know may hold the
   * connection (lib/statementWait.ts, madeUnseen). Told whatever became of
   * the run meanwhile.
   */
  constructor(
    client: ConsoleClient,
    connId: string,
    place: string[],
    options: { now?: () => number; onFinished?: (answer: RunAnswer) => void; onRunning?: (running: boolean) => void; onClosed?: () => void; onUnseen?: () => void } = {},
  ) {
    this.client = client;
    this.connId = connId;
    this.place = [...place];
    this.now = options.now ?? Date.now;
    this.finished = options.onFinished ?? (() => undefined);
    this.runningNow = options.onRunning ?? (() => undefined);
    this.closedLater = options.onClosed ?? (() => undefined);
    this.unseen = options.onUnseen ?? (() => undefined);
  }

  private readonly unseen: () => void;

  get state(): ConsoleView {
    return this.view;
  }

  /** The connection this console belongs to. */
  get connection(): string {
    return this.connId;
  }

  /**
   * This session holds a console the page knows on the program, or one may be
   * on its way: it has an id, or a making is on its way without an answer.
   */
  holds(): boolean {
    return this.id !== null || this.makings > 0;
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  };

  private set(p: Partial<ConsoleView>): void {
    const was = this.view.running;
    this.view = { ...this.view, ...p };
    if (this.view.running !== was) this.runningNow(this.view.running);
    for (const l of this.listeners) l();
  }

  /** The text area changed. */
  edit(script: string): void {
    this.set({ script });
  }

  /**
   * The console was found closed on the program's side. An open window closes
   * with it, and the screen says what happened. Nothing of a close whose
   * outcome was not known is kept on a session without an id (closeGone
   * settles it first where a close's outcome may be what was found).
   */
  private lost(): boolean {
    const hadTx = this.view.inTransaction;
    const hadWindow = this.view.confirm !== null;
    this.id = null;
    this.closeUnanswered = false;
    this.set({
      scope: null,
      inTransaction: false,
      confirm: null,
      confirmBusy: false,
      note: hadTx ? 'closed_tx' : hadWindow ? 'closed' : this.view.note,
    });
    return hadTx;
  }

  /**
   * A request of this console (any reading, or a run) found it gone while a
   * close the person asked for has an outcome not known and none is under
   * way: that close went through. The tab goes as closeAnswered makes it go,
   * with no note that it was closed elsewhere; true. Otherwise false, and
   * nothing is done.
   */
  private closeGone(): boolean {
    if (!this.closeUnanswered || this.closing) return false;
    this.end();
    this.closedLater();
    return true;
  }

  /**
   * The console the run goes to: this one, or a new one made in the session's
   * place. null: the making's outcome is not known, the run ends in place,
   * nothing ran, and the note says so (make_unknown). The run is given up
   * (signal) when the session ends (end, any way it is reached), the console
   * is lost with its connection (connectionClosed), or the tab's close is
   * asked (askClose, which waits for the making's answer). Given up by the
   * tab's close, the console made becomes this session's, and that close goes
   * on with it (askClose). Given up any other way, the one made is closed at
   * once, best-effort like close() (its error not said), never becomes this
   * session's console and sets nothing: nothing else holds it, and behind the
   * panel it would hold the sign-in's connection to the database until its
   * time without use is over. The making itself carries no signal: a console
   * made by a request the page stopped waiting for would not be known, and
   * could not be closed.
   */
  private async ensure(signal: AbortSignal): Promise<string | null> {
    if (this.id) return this.id;
    const making = { signal, byTab: false, answered: Promise.resolve() };
    this.making = making;
    this.makings++;
    const work = this.make(making);
    making.answered = work.then(
      () => undefined,
      () => undefined,
    );
    try {
      return await work;
    } finally {
      this.makings--;
      if (this.making === making) this.making = null;
    }
  }

  /** Makes the console the run goes to, in the session's place (ensure). */
  private async make(making: { signal: AbortSignal; byTab: boolean }): Promise<string | null> {
    const { signal } = making;
    const scope = this.place;
    let made: { console: string };
    try {
      made = await this.client.post<{ console: string }>(connectionPath(this.connId, '/consoles'), { path: scope });
    } catch (err) {
      if (unknownOutcome(err) === null) throw err;
      // It may have made a console the page does not know: the workspace is told whatever became of the run.
      this.unseen();
      if (signal.aborted) throw givenUp();
      this.set({ note: 'make_unknown', noteError: err });
      return null;
    }
    if (signal.aborted) {
      // The tab's close waits for it: it becomes this session's console, and that close goes on with it. Nothing of the run is sent.
      if (making.byTab && !this.over && this.id === null) {
        this.id = made.console;
        this.set({ scope });
      } else void this.client.del(consolePath(this.connId, made.console)).catch(() => undefined);
      throw givenUp();
    }
    this.id = made.console;
    this.set({ scope });
    return made.console;
  }

  private async go(script: string, token: string): Promise<void> {
    const controller = new AbortController();
    this.abort = controller;
    try {
      const id = await this.ensure(controller.signal);
      if (id === null) {
        // Ended in place before anything was sent to run: the note says why.
        this.set({ running: false, startedAt: null, stopping: false, error: null, confirm: null, confirmBusy: false });
        return;
      }
      const out = await runScript(this.client, this.connId, id, script, token, controller.signal);
      // Given up meanwhile (the session ended, or the console was lost with its connection): an answer that came anyway sets nothing.
      if (controller.signal.aborted) return;
      if (out.kind === 'confirm') {
        // The window shows exactly what the program asked about, for
        // exactly the script it was asked with.
        this.set({
          running: false,
          startedAt: null,
          confirm: { script: out.script, statements: out.statements, token: out.token, marked: hasMarked(out.script), total: out.total, target: out.target, again: token !== '' },
          confirmBusy: false,
        });
        return;
      }
      this.set({
        running: false,
        startedAt: null,
        stopping: false,
        answer: out.answer,
        answeredScript: script,
        inTransaction: out.answer.in_transaction,
        error: null,
        confirm: null,
        confirmBusy: false,
      });
      this.finished(out.answer);
    } catch (err) {
      if (controller.signal.aborted) return;
      if (err instanceof DOMException && err.name === 'AbortError') {
        // Given up before it was sent while the session goes on (lib/guard.ts:
        // its connection was opened again, or went, since the run was asked;
        // whatever ends the session says the rest): nothing ran, nothing is
        // said, and the tab no longer says it runs.
        this.set({ running: false, startedAt: null, stopping: false, error: null, confirm: null, confirmBusy: false });
        return;
      }
      if (err instanceof ApiError && err.status === 404 && err.code === 'not_found' && this.id !== null) {
        // Found gone after a close whose outcome is not known: that close went through.
        if (this.closeGone()) return;
        // The console was closed on the program's side before this run
        // began (its time without use, or its connection closed, edited or
        // deleted), so nothing of the script ran. Nothing is sent again by
        // itself: a new console could sign in to the connection as it is
        // now, and a transaction the script was meant for is gone. The
        // screen says so; Run opens a new console when pressed again.
        const hadTx = this.lost();
        this.set({ running: false, startedAt: null, stopping: false, error: null, confirm: null, confirmBusy: false, note: hadTx ? 'closed_tx' : 'closed' });
        return;
      }
      if (tooManyAnswers(err)) {
        // Refused before the run began: nothing ran, and nothing is sent
        // again by itself.
        this.set({ running: false, startedAt: null, stopping: false, error: null, confirm: null, confirmBusy: false, note: token !== '' ? 'refused_confirmed' : 'refused' });
        return;
      }
      if (err instanceof ApiError && err.status === 422 && err.code === 'stopped') {
        // In place of a run's answer, "stopped" means the run was stopped
        // before any statement ran; a statement stopped while it ran is
        // said inside the answer instead.
        this.set({ running: false, startedAt: null, stopping: false, error: null, confirm: null, confirmBusy: false, note: 'stopped_before', confirmSpent: token !== '' });
        return;
      }
      this.fail(err, token !== '');
    }
  }

  private fail(err: unknown, confirmed = false): void {
    this.set({ running: false, startedAt: null, stopping: false, error: err, confirm: null, confirmBusy: false, confirmSpent: confirmed });
  }

  /** Runs the script in the text area, on the session's console (made in its place first when it holds none). */
  run(): void {
    // A close of this console is under way: nothing is sent on it (the screen offers no Run meanwhile).
    if (this.closing || this.view.running || this.view.confirm) return;
    const script = this.view.script;
    if (script.trim() === '') return;
    const bytes = runRequestBytes(script);
    if (bytes > MAX_REQUEST_BYTES) {
      this.set({ error: null, note: null, answer: null, tooLarge: bytes });
      return;
    }
    // A run asked after a close that did not close: the person goes on here, and what came of that close is not read any more.
    this.closeUnanswered = false;
    this.set({ running: true, startedAt: this.now(), error: null, note: null, noteError: null, tooLarge: null, confirm: null, answer: null, stopping: false, confirmSpent: false, closeAsked: null, closeError: null });
    this.runsBegun++;
    void this.go(script, '');
  }

  /** The person confirmed in the window: the script the window was built from runs, with its token. */
  confirmRun(): void {
    const c = this.view.confirm;
    if (!c) return; // no window, nothing to confirm
    // A close of this console is under way: nothing is sent; the window stays, its token unspent.
    if (this.closing) return;
    if (this.id === null) {
      // The console ended behind the window: say so instead of doing nothing.
      this.lost();
      return;
    }
    if (runRequestBytes(c.script, c.token) > MAX_REQUEST_BYTES) {
      this.set({ confirm: null, tooLarge: runRequestBytes(c.script, c.token) });
      return;
    }
    // The window closes before the run is sent: its token goes with this run
    // alone and is never sent again, whatever the answer.
    this.closeUnanswered = false;
    this.set({ confirm: null, running: true, startedAt: this.now(), error: null, note: null, noteError: null, confirmSpent: false, closeAsked: null, closeError: null });
    this.runsBegun++;
    void this.go(c.script, c.token);
  }

  /**
   * The connection was closed or changed elsewhere: its consoles went with
   * it. An open window closes, and the screen says what was lost; the next
   * run opens a new console, after the workspace has opened the connection
   * again.
   */
  connectionClosed(): void {
    if (this.closeUnanswered) {
      // The person had asked to close it, without an answer: it is closed now, and the tab goes.
      this.end();
      this.closedLater();
      return;
    }
    // A making on its way is given up with its connection: what it makes is closed at once, also while the tab's close waits.
    if (this.making) this.making.byTab = false;
    this.abort?.abort();
    this.lost();
    if (this.view.running) this.set({ running: false, startedAt: null, stopping: false });
  }

  cancelConfirm(): void {
    this.set({ confirm: null, note: 'cancelled', noteError: null });
  }

  /**
   * Stop asks the program to stop the run. Found gone (404): a close whose
   * outcome is not known went through, and the tab goes (closeGone); with no
   * such close nothing raw is shown: the run's own answer says what happened
   * (the program stops a run when its console is closed, and answers it with
   * the engine's "stopped", or 404 when the console was gone before it began;
   * internal/core/work/console.go, shut and Run). An answer after the session
   * ended, or after the console was replaced, sets nothing. While the run's
   * making is on its way the session holds no console and no statement runs:
   * nothing is sent.
   */
  async stop(): Promise<void> {
    const id = this.id;
    if (!id || !this.view.running) return;
    this.set({ stopping: true });
    try {
      await this.client.post(consolePath(this.connId, id, '/stop'));
    } catch (err) {
      if (this.id !== id) return;
      if (err instanceof ApiError && err.status === 404 && err.code === 'not_found') {
        if (!this.closeGone()) this.set({ stopping: false });
        return;
      }
      this.set({ stopping: false, error: err });
    }
  }

  /**
   * Reads the console's state; reading extends nothing. After a close whose
   * outcome is not known it is that close's reading (closeAnswered, sent also
   * while a run is under way). Otherwise it is not sent while a close or a run
   * is under way, and its answer decides nothing when one is under way when it
   * comes or a run began since it was sent (runsBegun): the close's or the
   * run's own answer decides, or the next reading.
   */
  async poll(): Promise<void> {
    if (this.closeUnanswered) return this.closeAnswered();
    const id = this.id;
    if (!id || this.view.running || this.closing) return;
    const runs = this.runsBegun;
    try {
      const s = await this.client.get<ConsoleStatus>(consolePath(this.connId, id));
      if (this.id === id && !this.closing && this.runsBegun === runs) this.set({ inTransaction: s.in_transaction });
    } catch (err) {
      // Found gone after a close whose outcome is not known (this reading was sent before that
      // close): the close went through, and the tab goes. Otherwise the console was lost.
      if (err instanceof ApiError && err.status === 404 && this.id === id && !this.closing && this.runsBegun === runs && !this.closeGone()) this.lost();
    }
  }

  /**
   * The person closes the SQL tab: the close is sent, and the tab goes (true)
   * only when the close is known done or the console known gone (head of this
   * file). Not sent, sent without an answer, held by the door after it passed
   * the close on (or perhaps), or refused, the console stays with its id and
   * the screen says why (closeAsked); false. A close asked after an earlier
   * close whose outcome is not known is sent too (answered, or gone, it
   * settles the earlier one); not sent or refused, it settles nothing: the
   * earlier close stays not known, as the screen said it, and is still read
   * (closeAnswered). Unanswered or held itself, it is the one not known.
   * Asked while the making of the run under way now is on its way, the
   * session holding no console: the run is given up, and this close waits
   * for the making's answer; a console it answers with becomes this
   * session's (ensure), and the close goes on with it as above; none, the tab
   * goes. The tab never goes before. A stale making (of a run given up
   * another way) is not waited for. Ended meanwhile (the page left, the
   * connection's close found done, its connection closed elsewhere after
   * the person's close of this tab had got no answer): nothing is set, and
   * true: whoever ended it took the tab away.
   */
  async askClose(): Promise<boolean> {
    if (this.closing) return false;
    const making = this.making;
    if (this.id === null && making && !making.signal.aborted) {
      this.closing = true;
      making.byTab = true;
      this.set({ closing: true, closeAsked: null, closeError: null });
      // The run is given up: nothing of it is sent; a console made meanwhile becomes this session's (ensure).
      this.abort?.abort();
      if (this.view.running) this.set({ running: false, startedAt: null, stopping: false });
      try {
        await making.answered;
      } finally {
        this.closing = false;
        if (!this.over && this.view.closing) this.set({ closing: false });
      }
      if (this.over) return true;
    }
    const id = this.id;
    if (!id) {
      this.end();
      return true;
    }
    this.closing = true;
    // An earlier close whose outcome is not known stays so (closeUnanswered)
    // until an answer settles it.
    this.set({ closing: true, closeAsked: null, closeError: null });
    this.closesSent++;
    try {
      await this.client.del(consolePath(this.connId, id));
    } catch (err) {
      // Ended meanwhile, not by a reading of its own (none decides while this close is under
      // way): a run already on its way when the close was asked found the console gone
      // (lost, from go), its connection's close was found done (forget), its connection
      // closed or changed elsewhere (connectionClosed), or the page left (close). Nothing
      // more of it here.
      if (this.id !== id) return true;
      const outcome = err instanceof ApiError && err.code === NOT_SENT ? 'not_sent' : closeOutcome(err, (e) => e.status === 404);
      if (outcome === 'unknown') {
        // It may have reached the program: what came of it is read (closeAnswered).
        this.closeUnanswered = true;
        const held = err instanceof ApiError && err.code === DOOR_HOLD;
        this.closeUnknownSaid = { closeAsked: held ? 'held' : 'no_answer', closeError: held ? err : null };
        this.set(this.closeUnknownSaid);
        return false;
      }
      if (outcome === 'not_sent' || outcome === 'refused') {
        // After a close whose outcome is not known, this one settles nothing.
        if (this.closeUnanswered) this.set(this.closeUnknownSaid);
        else this.set({ closeAsked: outcome, closeError: outcome === 'refused' ? err : null });
        return false;
      }
      // Gone already (404), or the sign-in ended (401, which ends the page): the tab goes.
    } finally {
      this.closing = false;
      // Ended meanwhile (above): nothing of it is set any more.
      if (this.view.closing && this.id === id) this.set({ closing: false });
    }
    this.end();
    return true;
  }

  /** A reading of what came of an unanswered close is under way. */
  private closeReading = false;

  /**
   * The page gets answers again after a close the person asked for got none
   * (or the panel passes requests on again after it held it), and at each
   * regular reading (poll) until it is known: the console's state
   * is read. Gone (404), the close went through: the tab goes, without a
   * second close (onClosed). Read (200): the screen says the program has it
   * open and nothing was closed, unless a close was sent after the reading
   * was asked (closesSent): that close may have closed it since, so the
   * answer decides nothing. While a close is under way nothing is read, and
   * an answer that comes then decides nothing, gone as little as open: that
   * close's own answer decides, or the next reading after it. Any other
   * answer, or none, decides nothing: it is read again at the next regular
   * reading.
   */
  async closeAnswered(): Promise<void> {
    const id = this.id;
    // While a close is under way nothing is read: that close's own answer decides, or the next reading after it.
    if (!this.closeUnanswered || !id || this.closeReading || this.closing) return;
    const sentBefore = this.closesSent;
    // Sent while a run is under way (-1): its answer never sets the transaction state. (A run that
    // begins after it was sent clears closeUnanswered, so that answer returns below before it sets anything.)
    const runs = this.view.running ? -1 : this.runsBegun;
    this.closeReading = true;
    let status: ConsoleStatus;
    try {
      status = await this.client.get<ConsoleStatus>(consolePath(this.connId, id));
    } catch (err) {
      // An answer that comes while a close is under way decides nothing, gone as little as open.
      if (!this.closeUnanswered || this.id !== id || this.closing) return;
      if (err instanceof ApiError && err.status === 404) {
        this.end();
        this.closedLater();
      }
      return;
    } finally {
      this.closeReading = false;
    }
    if (!this.closeUnanswered || this.id !== id) return;
    // Read before a later close was sent (also one still under way: it was counted when it began): open then says nothing of now.
    if (this.closesSent !== sentBefore) return;
    this.closeUnanswered = false;
    this.set({ closeAsked: 'still_open', closeError: null, ...(this.runsBegun === runs ? { inTransaction: status.in_transaction } : {}) });
  }

  /** This page holds nothing of the console any more; nothing is sent. */
  private end(): void {
    this.over = true;
    this.abort?.abort();
    this.id = null;
    this.closeUnanswered = false;
    // Nothing of this console runs any more: what waits for it may go.
    if (this.view.running) {
      this.view = { ...this.view, running: false, startedAt: null, stopping: false };
      this.runningNow(false);
    }
  }

  /**
   * The person's close of its connection went through: the console went with
   * it on the program's side (internal/core/work/work.go, CloseConnection).
   * Nothing is sent.
   */
  forget(): void {
    this.end();
  }

  /**
   * A close the page makes by itself, best-effort: leaving the workspace (the
   * sign-in ended or was signed out, the window leaves) ends a run that is
   * still waiting and closes the console, so that none is left open behind a
   * closed view (the program allows only a few per connection and per
   * sign-in). An error is not said: the program ends these consoles with the
   * sign-in.
   */
  close(): void {
    const id = this.id;
    this.end();
    if (id) void this.client.del(consolePath(this.connId, id)).catch(() => undefined);
  }
}
