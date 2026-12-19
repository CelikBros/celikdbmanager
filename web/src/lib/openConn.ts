// One saved connection as this page works on it: opening it (signing in to the
// database), what it opened with, and the checks that keep the page from
// working on something else without saying so. Several connections may be
// open at a time; the explorer holds one of these per connection it touched.
// This is the logic the single workspace held before the screens were rebuilt
// (5 December 2026), unchanged in what it sends and when:
//
// What the page names (tree, documents, every window) is the connection as the
// program stored it when it was opened here, read just before and checked again
// just after the open: never an older list. Opening, the page first reads the
// connection again and compares its version with the one the list showed; a
// connection changed meanwhile is not opened, and the page says what it now
// points at. While it is open, every request that could sign in to the
// database by itself is checked the same way first (lib/guard.ts), and the
// connection is read again every 10 seconds while the page is visible. When
// the program answers that the connection is not open (it was closed or
// changed from another window), the page says so and opens nothing by itself:
// Open again does, after the same reading. A connection said closed is still
// read every 10 seconds: when the reading shows it changed or deleted (an
// answer that came first, a reading that failed), the page says that instead. An open that meets a close or an
// edit from another window answers not_open, and is said the same way. Any
// 401 (the sign-in ended while a request was under way) ends the page
// (lib/api.ts).
//
// An open sent without an answer, or held by the panel's door after it passed
// it on or without saying that it did not (lib/api.ts, unknownOutcome), may
// have opened the connection: it fails, and the page says that it is not
// known whether the connection was opened, that opening again is the way to
// find out and opens nothing a second time (the program's open answers the
// open work that is there), and offers Open again, never "Try again"
// (openUnknown; screens/ConnProblem.tsx; lib/explain.ts, the context open).
// Any other failed open (not sent, held with the word that the door did not
// pass it on, an answered refusal) is said as before. A close asked from a
// failed open is sent (sendsClose).
//
// Closing, as with a console (lib/consoleSession.ts): a close the person asks
// for (askClose) is sent first, and the connection goes only when the close
// is known done or the connection known not open: the close answered with
// success, or 409 not_open, or 404 (deleted), or 401 (the sign-in ended,
// which ends the page). Not sent while the page gets no answer, the
// connection stays as it was and the page says the close was not sent and
// nothing was closed. Sent without an answer, or held by the panel's door
// after it passed the close on or without saying that it did not (lib/api.ts,
// unknownOutcome): it stays too, the page says the close may or may not have
// reached the program (for a hold, with the door's own sentence), and asks
// the program whether the connection is still open (closeAnswered, a read
// that answers only on an open connection and never signs in) when answers
// come again (or the panel passes requests on again) and at its own regular
// check (every CHECK_MS while the page is shown, in every phase until it is
// settled): not open, the connection
// goes, with its tabs, without a second close (onClosed); read with success,
// or refused as busy (busyWhileOpen), the page says the program has it open; any other answer decides nothing and
// it is asked again at the next check. Any other answer of the close itself
// (the panel's door holding it with the word that it did not pass it on, too
// many requests, a failure of the program, another refusal): nothing goes,
// the connection keeps its phase and its documents, and the page says the
// close was refused, with the answer's own words, unless an earlier close's
// outcome is not known: then the page keeps saying that, and that close is
// still asked about; only an answer settles it. While a close the person
// asked for is under way, no answer to a question decides anything, neither
// open nor not open (nothing is asked then, and an answer already on its
// way is dropped): that close's own answer decides, or the next question
// after it. A question asked before a later close was sent that finds the
// connection open decides nothing either (that close may have closed it
// since); one that finds it not open, answered when no close is under way,
// settles it whenever it was asked. While a close is under way (the
// person's, or the page's own best-effort close), no open is offered
// (offersOpen) and none is sent (open): the page never says not open over a
// connection that its own answered open holds open on the program. That a
// close is under way is one fact for both kinds (closeUnderWay), held from
// the moment the close is sent until its answer is handled, and while it is,
// nothing but that answer (and the page leaving) writes the phase: a check
// that finds the connection changed or deleted elsewhere meanwhile fails its
// request as ever, and what it found is said once that close did not close
// (refused, not sent, not known); a close that did close, or the page's own,
// lets the connection go. Known and left: an open still under way when the
// person's close is sent (no screen offers a close while opening) answers
// into that close, and its answer is written as before. While a
// close is under way, and after one that did not close, the connection's open documents stay
// mounted as they were (the closing phase keeps what it came from); only a
// close known done takes them away. Its consoles are forgotten here (no close
// of their own) only when the connection's close is known done (askClose
// answers 'done'). A console this page may have made without knowing it
// (lib/statementWait.ts, forgetUnseen) is forgotten only when the connection
// is known not open on the program: a close known done (the person's close
// answered with success, 409 not_open or 404; the question below finding it
// not open; the page's own best-effort close answered so), or an answer that
// said the connection is closed, changed or deleted elsewhere (the phases
// closed, changed and gone): it ended with it. Not on an open begun (an open
// of a connection already open answers the open work that is there, with its
// consoles), not on a failed open, not on a close that was not sent or got no
// answer or was refused.
// A request of the work client that could sign in (lib/guard.ts,
// couldSignIn: not a read that says open_only) is sent only if, at the moment
// it would be sent, the connection is open here and nothing has closed or
// opened it since the request entered (lib/guard.ts, the rule of that file;
// closeSettled when it enters, sendable after the check). That is carried by
// two things together: the phase, which must be open, and the round, which
// must be the one it entered in. The round moves at every open, at every
// close known done (askClose answered done, the question finding the
// connection not open, the best-effort close) and when the page leaves; the
// phase leaves open on everything else that closes it (closed, changed or
// deleted elsewhere; a close under way). A close the person asked for under
// way, or one whose outcome is not known, keeps the phase open or brings it
// back to open: those are read from the close's own state (closing,
// closeUnanswered), and fail with CLOSE_UNKNOWN. Known not open here, the
// request is given up as one the page stopped (AbortError: nothing is said
// where it was asked; the place goes with the connection), without even the
// check: so is a read let go by a statement's end after the connection went
// (lib/statementWait.ts).
// While a close's outcome is not known, such a request entering is not sent
// before that close is settled: it asks about the close first
// (closeSettled), by the same question as above, or waits for the one
// already on its way. Found not open, the connection goes as that question
// makes it go, and the request is given up (AbortError). Found open, the
// request goes on to the usual check. Nothing decided (no answer, held, any
// other answer, a close under way), it is not sent and fails with the page's
// own CLOSE_UNKNOWN (lib/explain.ts). The
// question never waits on the page, whoever asks it: it is sent with
// immediate() (lib/reach.ts), so that while the page gets no answer it is not
// sent, or gets no answer once (which turns the page's notice on), and decides
// nothing at once. A request waiting on it so ends within one answer or one
// refusal, and is never held through a time without answers and sent later
// by itself. The reads
// the screens make by themselves say open_only and never sign in: they are
// not held so, and go as before (a not_open answer to one settles the close,
// as below). The regular check never signs in (it reads the saved
// connection), and is not held either.
// A close the page makes by itself (close: after an edit of a connection that
// did not open) stays as it was: best-effort, never said. After the page left
// the connection (dispose), the connection sends no question of its own (no
// regular check, no check before a request, no reading after a not_open
// answer, no question about a close) and its state changes no more, whatever
// answer comes late; the request that waited for a check already on its way
// is not sent: when the check's reading comes back it gives up (AbortError),
// and when that reading fails it ends with that failure; the reads that
// waited for a statement of this page are given up, never sent
// (lib/statementWait.ts).

import { ApiError, connectionPath, DOOR_HOLD, NOT_SENT, unknownOutcome, type Client } from './api.ts';
import type { TextKey } from '../i18n/i18n.ts';
import { closeOutcome, type CloseAsked } from './consoleSession.ts';
import { explain } from './explain.ts';
import { changedError, closeUnknownError, guardedClient, readFresh, type Fresh } from './guard.ts';
import { immediate } from './reach.ts';
import { StatementWatch } from './statementWait.ts';
import type { Connection, Opened } from './wire.ts';

/** How often an open connection is read again, to see a change made in another window. */
export const CHECK_MS = 10_000;

export type ConnPhase =
  /** Not opened on this page (or closed here). */
  | { kind: 'idle' }
  | { kind: 'opening' }
  | { kind: 'open'; opened: Opened }
  | { kind: 'failed'; error: unknown }
  /** Closed elsewhere: this page sends nothing more to it. */
  | { kind: 'closed' }
  /** Changed elsewhere since this page read it. */
  | { kind: 'changed'; now: Connection }
  /** Deleted elsewhere. */
  | { kind: 'gone' }
  /**
   * A close is under way. was: the phase it started from, the very object:
   * the screens keep what stood on it (an open connection's documents)
   * mounted, covered, until the close is known done (app/Shell.tsx), and a
   * close that did not close gives it back as it was.
   */
  | { kind: 'closing'; was: ConnPhase };

/** Engine and tool codes of a failed open that an edit of the connection may fix. */
const FIXED_BY_EDIT = new Set(['sign_in_refused', 'unreachable', 'tls_failed', 'not_found', 'permission_denied', 'secret_required', 'record_damaged']);

export function fixedByEdit(error: unknown): boolean {
  return error instanceof ApiError && FIXED_BY_EDIT.has(error.code) && (error.status === 422 || error.code === 'record_damaged');
}

/** Closed, changed or deleted elsewhere: nothing more is sent, and leaving closes nothing. */
export function elsewhere(phase: ConnPhase): boolean {
  return phase.kind === 'closed' || phase.kind === 'changed' || phase.kind === 'gone';
}

/**
 * Whether Open is offered for a saved connection: its driver is known here,
 * and it is neither open nor opening on this page, nor closing (a close the
 * person asked for, or the page's own best-effort close, under way). Every
 * place that offers or asks an open goes by this: screens/Connections.tsx
 * (its button, Enter on its row and a double-click on its row),
 * screens/StartPage.tsx (Open on a saved row), screens/Explorer.tsx (a
 * connection's node opened in the tree), screens/ConnProblem.tsx (Open
 * again, Try again, Open with the new settings). On one that is open or
 * opening, Enter and a double-click do what picking the row does and nothing
 * more: an open asked again would take its documents away while it opens,
 * and give up what its screens had asked and not yet sent. While a close is
 * under way, no open is offered, and the controller sends none either
 * (OpenConnection.open): that close's answer would say closed over an open
 * that the program may hold.
 */
export function offersOpen(phase: ConnPhase['kind'], driverKnown: boolean): boolean {
  return driverKnown && phase !== 'open' && phase !== 'opening' && phase !== 'closing';
}

/**
 * Whether an open is offered on the problem a connection shows
 * (screens/ConnProblem.tsx: Open again, Try again, Open with the new
 * settings): offersOpen, by the driver of the record that open would open:
 * in changed, the record as it is now (phase.now), which an edit may have
 * given another driver; otherwise the record the page names.
 */
export function offersOpenOn(phase: ConnPhase, identity: Connection, driverKnown: (c: Connection) => boolean): boolean {
  return offersOpen(phase.kind, driverKnown(phase.kind === 'changed' ? phase.now : identity));
}

/**
 * A failed open whose outcome is not known (head of this file): sent without
 * an answer, or held by the panel's door after it passed it on or without
 * saying that it did not. It may have opened the connection; Open again finds out.
 */
export function openUnknown(phase: ConnPhase): boolean {
  return phase.kind === 'failed' && unknownOutcome(phase.error) !== null;
}

/**
 * The words of a connection's state, one wording wherever it is said: the
 * list of saved connections (screens/Connections.tsx), the panel way's start
 * page (screens/StartPage.tsx, PanelStart) and the tree's connection node
 * (screens/Explorer.tsx, its words beside the state mark), as the tree's
 * row under the node says it (screens/ConnProblem.tsx): open; signing in while it
 * opens; closing while a close is under way; for an open whose outcome is not
 * known, that it is not known whether it was opened (lib/explain.ts, the
 * context open); otherwise closed.
 */
export function stateWords(phase: ConnPhase): TextKey {
  if (phase.kind === 'open') return 'conn.state.open';
  if (phase.kind === 'opening') return 'ws.opening';
  if (phase.kind === 'closing') return 'ws.closing';
  if (phase.kind === 'failed' && openUnknown(phase)) return explain(phase.error, { open: true }).title;
  return 'conn.state.closed';
}

/**
 * What a question about a close whose outcome is not known found (closeAnswered):
 * gone (not open, or deleted: the connection went), open (the program has it
 * open), or none (nothing was decided).
 */
export type CloseFound = 'gone' | 'open' | 'none';

export interface ConnTimers {
  setInterval: (fn: () => void, ms: number) => unknown;
  clearInterval: (handle: unknown) => void;
  /** Whether the page is shown: the regular check is skipped while it is not. */
  visible: () => boolean;
}

export interface ConnView {
  phase: ConnPhase;
  /** The connection as read when it was opened here; until then, as the list showed it. */
  identity: Connection;
  /** A close the person asked for did not close: why (lib/consoleSession.ts, CloseAsked). */
  closeAsked: CloseAsked;
  /** The answer that refused the close (closeAsked refused), or the door's hold of it (held); null otherwise. */
  closeError: unknown;
}

/**
 * What came of a close the person asked for (askClose). done: the close is
 * known done (answered with success, or the connection was not open or is
 * deleted): the connection goes, and its consoles went with it on the
 * program's side. let_go: nothing was sent (not opened here, or closed,
 * changed or deleted elsewhere), or the sign-in ended: the connection goes,
 * and its consoles are closed each as before. kept: not sent, not answered or
 * refused: nothing goes (closeAsked says why).
 */
export type CloseResult = 'done' | 'let_go' | 'kept';

/** The program says the connection is not open (409 not_open) or not there (404). */
function notOpenOrDeleted(err: ApiError): boolean {
  return (err.status === 409 && err.code === 'not_open') || err.status === 404;
}

/**
 * The answer 409 connection_busy to the question about a close (a read that
 * says open_only): the connection was open on the program when it answered,
 * as with success. The program decides not open before it asks for a
 * connection to the database: internal/core/httpapi/routes.go, kinds, calls
 * readCall (line 504) before the driver's Session.Kinds (line 513), the only
 * step that may be refused as busy (the driver's budget,
 * internal/budget/budget.go); readCall with open_only (lines 246-255) is
 * openCall, work.CallOpen (internal/core/work/work.go, lines 611-625), which
 * answers ErrNotOpen when the connection has no open session (lines 618-621),
 * and track (lines 627-642), ErrNotOpen when the session is gone or another;
 * a call cut by a close while it ran is answered not_open, whatever the
 * driver returned (routes.go, callFail, lines 271-277).
 */
function busyWhileOpen(err: unknown): boolean {
  return err instanceof ApiError && err.status === 409 && err.code === 'connection_busy';
}

export class OpenConnection {
  readonly id: string;
  /**
   * The client for this connection's work: checked before anything that may
   * sign in (lib/guard.ts); a read refused because a statement of this page's
   * console holds the connection waits for it (lib/statementWait.ts); and,
   * outermost, what the page does while it gets no answer (outer).
   */
  readonly work: Client;
  /** The statements of this page's consoles running on the connection, and the reads that wait for them. */
  readonly statements = new StatementWatch();
  private readonly client: Client;
  private readonly timers: ConnTimers | null;
  private expected: Connection;
  private view: ConnView;
  private timer: unknown = null;
  private readonly listeners = new Set<() => void>();
  private readonly closedListeners = new Set<() => void>();
  /** Counts opens: the answer of an open that a later one replaced is dropped. */
  private round = 0;
  /** A close the person asked for is under way. */
  private closing = false;
  /**
   * A close is under way, of either kind (the person's, askClose; the page's
   * own best-effort one, close): from the moment it is sent until its answer
   * is handled. While it is, nothing but that answer (and the page leaving)
   * writes the phase, and no open is sent (open).
   */
  private closeUnderWay = false;
  /**
   * What a check found while a close was under way (changed or deleted
   * elsewhere): not written then; said when that close did not close
   * (askClose), dropped when it did.
   */
  private foundDuringClose: Exclude<Fresh, { kind: 'same' }> | null = null;
  /**
   * A close the person asked for was sent and got no answer (or was held
   * after it may have been passed on): the program is asked when an answer
   * comes.
   */
  private closeUnanswered = false;
  /** What the page said of that close (its note and its error), said again when a later close settles nothing. */
  private closeUnknownSaid: { closeAsked: CloseAsked; closeError: unknown } = { closeAsked: null, closeError: null };
  /**
   * Counts the closes the person asked for that were sent: the question of
   * closeAnswered that finds the connection open says so only if no close was
   * sent after it was asked; otherwise it decides nothing, and the next
   * question does. Found not open, it is not open, whenever it was asked.
   * An answer that comes while a close is under way decides nothing at all.
   */
  private closesSent = 0;
  /** The page left it (dispose): it asks nothing of its own any more, and its state changes no more. */
  private disposed = false;

  /**
   * outer: the page's gate while it gets no answer (lib/reach.ts). It wraps
   * this connection's own requests (the open, the close, the check), and the
   * work client outermost, so that it sees each request as the screens ask
   * it, before the check that may come first.
   */
  constructor(client: Client, connection: Connection, timers: ConnTimers | null = null, outer: (c: Client) => Client = (c) => c) {
    this.client = outer(client);
    this.id = connection.id;
    this.expected = connection;
    this.timers = timers;
    this.view = { phase: { kind: 'idle' }, identity: connection, closeAsked: null, closeError: null };
    this.work = outer(
      this.statements.client(
        guardedClient(client, connection.id, {
          check: () => this.check(),
          closeSettled: () => this.closeSettled(),
          sendable: (mark) => this.sendable(mark as number),
          // A check is shared only within one round: one begun before a close and a new open is not the new open's.
          round: () => this.round,
          onNotOpen: () => this.notOpen(),
        }),
        connection.id,
      ),
    );
  }

  get state(): ConnView {
    return this.view;
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  };

  private set(p: Partial<ConnView>): void {
    // After the page left it, a late answer changes nothing, and starts no check.
    if (this.disposed) return;
    this.view = { ...this.view, ...p };
    // An answer said the connection is closed, changed or deleted elsewhere
    // (head of this file): a console this page may have made without knowing
    // it ended with it. (A close known done forgets it where it is known.)
    if (elsewhere(this.view.phase)) this.statements.forgetUnseen();
    // Closed elsewhere is read again too: the not_open answer may come before
    // the edit or the deletion that caused it can be read, or the reading
    // after it may fail; a later reading then says changed or deleted. A
    // close whose outcome is not known is asked about at the regular check
    // whatever the phase, until it is settled (closeAnswered); never again
    // after the page left it (above).
    if (this.view.phase.kind === 'open' || this.view.phase.kind === 'closed' || this.closeUnanswered) this.startChecks();
    else this.stopChecks();
    for (const l of this.listeners) l();
  }

  /** The list showed this record of the connection: what an open expects while nothing is open. */
  listed(connection: Connection): void {
    if (this.view.phase.kind !== 'idle' || connection.id !== this.id) return;
    this.expected = connection;
    this.set({ identity: connection });
  }

  private notFresh(f: Exclude<Fresh, { kind: 'same' }>): void {
    // While a close is under way only its answer writes the phase: what was
    // found is kept, said if that close does not close (askClose), dropped if
    // it does.
    if (this.closeUnderWay) {
      this.foundDuringClose = f;
      return;
    }
    this.set({ phase: f.kind === 'gone' ? { kind: 'gone' } : { kind: 'changed', now: f.connection } });
  }

  /**
   * Opens the connection the page expects (or the given record of it). While
   * a close is under way (closeUnderWay: the person's close or the page's own
   * best-effort close, whatever the phase says), nothing is sent and nothing
   * changes: that close's answer would put the connection back to not open
   * here over an open the program may then hold (sent after the close, it
   * may be done after it). The screens do not offer it then (offersOpen: the
   * phase stays closing while a close is under way); this keeps the rule for
   * any caller. Once the close is answered, an open may be asked again.
   */
  async open(want: Connection = this.expected): Promise<void> {
    if (this.closeUnderWay) return;
    const mine = ++this.round;
    this.expected = want;
    // What came of an earlier close that got no answer is not read any more: an answer from now on belongs to this open.
    this.closeUnanswered = false;
    this.set({ phase: { kind: 'opening' }, closeAsked: null, closeError: null });
    const current = () => mine === this.round;
    try {
      const before = await readFresh(this.client, want.id, want.version);
      if (!current()) return;
      if (before.kind !== 'same') return this.notFresh(before);
      this.set({ identity: before.connection });
      const opened = await this.client.post<Opened>(connectionPath(want.id, '/open'));
      if (!current()) return;
      // What opened is what the program says it opened (an older program
      // does not say: the connection is read once more instead). Changed
      // while it opened: the page names the new settings and works on
      // nothing until asked.
      const now: Fresh = opened.connection
        ? opened.connection.version === want.version
          ? { kind: 'same', connection: opened.connection }
          : { kind: 'changed', connection: opened.connection }
        : await readFresh(this.client, want.id, want.version);
      if (!current()) return;
      if (now.kind !== 'same') return this.notFresh(now);
      this.set({ identity: now.connection, phase: { kind: 'open', opened } });
    } catch (error) {
      if (!current()) return;
      // An open that met a close or an edit from another window answers
      // not_open, and one whose connection was deleted meanwhile answers
      // 404 not_found: the page says what happened (changed, deleted or
      // closed), never the raw error, and opens nothing by itself.
      const raced = error instanceof ApiError && (error.code === 'not_open' || (error.status === 404 && error.code === 'not_found'));
      if (raced) {
        try {
          const after = await readFresh(this.client, want.id, want.version);
          if (!current()) return;
          if (after.kind !== 'same') return this.notFresh(after);
        } catch {
          // Not read: the page says only what the answer said.
        }
        if (error.code === 'not_open') {
          this.set({ phase: { kind: 'closed' } });
          return;
        }
      }
      this.set({ phase: { kind: 'failed', error } });
    }
  }

  /** Several answers not_open at once share one reading. */
  private notOpenRead: Promise<void> | null = null;

  /**
   * An answer said the session is closed. An edit or a deletion elsewhere
   * closes it too: the connection is read again, and the page says changed,
   * deleted or closed, as it is. Nothing is opened.
   */
  private notOpen(): Promise<void> {
    // After the page left it, nothing is read.
    if (this.disposed || this.view.phase.kind !== 'open') return Promise.resolve();
    // The person's close that got no answer went through after all: not said as a close elsewhere.
    if (this.closeUnanswered) return this.closeAnswered().then(() => undefined);
    this.notOpenRead ??= (async () => {
      const mine = this.round;
      const want = this.expected;
      try {
        const f = await readFresh(this.client, want.id, want.version);
        if (mine !== this.round || this.view.phase.kind !== 'open') return;
        if (f.kind !== 'same') return this.notFresh(f);
      } catch {
        // Not read: the page says what the answer said.
      }
      if (mine === this.round && this.view.phase.kind === 'open') this.set({ phase: { kind: 'closed' } });
    })().finally(() => {
      this.notOpenRead = null;
    });
    return this.notOpenRead;
  }

  /** Resolves when the connection is still the one shown; otherwise says so and rejects. */
  async check(): Promise<void> {
    // After the page left it, nothing is read, and a request that waited for this check is not sent.
    if (this.disposed) throw new DOMException('The page left the connection.', 'AbortError');
    const want = this.expected;
    const mine = this.round;
    const f = await readFresh(this.client, want.id, want.version);
    // On its way when the page left and its reading came back: given up, so the request that waited for it is not sent.
    // (Had the reading failed, the check ended above with that failure; that request is not sent either.)
    if (this.disposed) throw new DOMException('The page left the connection.', 'AbortError');
    if (f.kind === 'same') return;
    // Not said over a later open or a close here; while a close is under way, kept for its answer (notFresh).
    if (mine === this.round) this.notFresh(f);
    // The request that asked for it fails as ever: not sent.
    throw changedError();
  }

  /**
   * When a request of the work that could sign in enters (lib/guard.ts,
   * closeSettled; head of this file): resolves with the round it entered in
   * when the connection is open here, no close the person asked for is under
   * way, and none has an outcome that is not known, or the question about it
   * found the connection open. Otherwise it is not sent (sendable says how it
   * fails): a close of unknown outcome is asked about first, by the one
   * question; nothing else is read.
   */
  private async closeSettled(): Promise<number> {
    const mark = this.round;
    this.sendable(mark, true);
    if (this.closeUnanswered) await this.closeAnswered();
    this.sendable(mark);
    return mark;
  }

  /**
   * At the moment a request of the work that could sign in would be sent
   * (lib/guard.ts, the rule of that file), with the round it entered in:
   * returns when the connection is open here and nothing has closed or opened
   * it since. Throws otherwise, and the request is not sent: given up
   * (AbortError) when the page left or the connection is known not open here
   * (any phase but open: closed here and known done, found closed by the
   * question, closed, changed or deleted elsewhere, opening or failed, a close
   * the page made by itself), or when the round moved (every open, every close
   * known done, the question finding it closed, the page leaving move it: so
   * the connection may be open again, but not as the request knew it);
   * CLOSE_UNKNOWN while a close the person asked for is under way (its answer
   * not here yet) or one has an outcome that is not known. The phase alone
   * would not do: it comes back to open after an open that followed a close.
   * The round alone would not either: a close elsewhere and a close of
   * unknown outcome leave it as it was. entering: a close of unknown outcome
   * from before is not counted yet (closeSettled asks about it).
   */
  private sendable(mark: number, entering = false): void {
    if (this.disposed) throw new DOMException('The page left the connection.', 'AbortError');
    if (this.closing) throw closeUnknownError();
    if (this.view.phase.kind !== 'open' || this.round !== mark) throw new DOMException('The connection was closed.', 'AbortError');
    if (this.closeUnanswered && !entering) throw closeUnknownError();
  }

  /**
   * A close the page makes by itself (best-effort, never said): closes the
   * connection on the program's side and forgets it here. Closed, changed or
   * deleted elsewhere, nothing is sent: another window may use it now. While
   * it is sent, a close is under way (closeUnderWay): no open is sent and
   * nothing else writes the phase; whatever was found meanwhile, its answer
   * lets the connection go. Asked while another close is under way, it does
   * nothing: that close's answer decides.
   */
  async close(): Promise<void> {
    if (this.closeUnderWay) return;
    this.round++;
    this.closeUnanswered = false;
    const was = this.view.phase;
    if (was.kind === 'open' || was.kind === 'opening' || was.kind === 'failed') {
      this.closeUnderWay = true;
      this.set({ phase: { kind: 'closing', was } });
      try {
        await this.client.post(connectionPath(this.id, '/close'));
        this.closedKnown();
      } catch (err) {
        // Not open or deleted: known not open on the program too. Not sent,
        // not answered, refused, or the sign-in ended: the page lets it go all
        // the same, and knows nothing of the program's side.
        if (err instanceof ApiError && notOpenOrDeleted(err)) this.closedKnown();
      }
      this.closeUnderWay = false;
      // Let go: what a check found meanwhile is said by the list of saved connections, as for any closed connection.
      this.foundDuringClose = null;
    }
    this.set({ phase: { kind: 'idle' }, closeAsked: null, closeError: null });
  }

  /** Whether a close of this connection would be sent (it is opened or opening here). */
  sendsClose(): boolean {
    const k = this.view.phase.kind;
    return k === 'open' || k === 'opening' || k === 'failed';
  }

  /**
   * The person closes the connection (head of this file; CloseResult). Closed,
   * changed or deleted elsewhere, or not opened here, nothing is sent and it
   * goes (let_go). A close asked after an earlier close whose outcome is not
   * known is sent too (answered, or not open, it settles the earlier one); not
   * sent or refused, it settles nothing: the earlier close stays not known,
   * as the page said it, and is still asked about (closeAnswered). Unanswered
   * or held itself, it is the one not known.
   */
  async askClose(): Promise<CloseResult> {
    if (this.closeUnderWay || this.view.phase.kind === 'closing') return 'kept';
    if (!this.sendsClose()) {
      await this.close();
      return 'let_go';
    }
    const was = this.view.phase;
    this.closing = true;
    this.closeUnderWay = true;
    // An earlier close whose outcome is not known stays so (closeUnanswered)
    // until an answer settles it.
    this.set({ phase: { kind: 'closing', was }, closeAsked: null, closeError: null });
    let result: CloseResult = 'done';
    this.closesSent++;
    try {
      await this.client.post(connectionPath(this.id, '/close'));
    } catch (err) {
      const outcome = err instanceof ApiError && err.code === NOT_SENT ? 'not_sent' : closeOutcome(err, notOpenOrDeleted);
      if (outcome === 'not_sent' || outcome === 'unknown' || outcome === 'refused') {
        this.closing = false;
        this.closeUnderWay = false;
        // As it was, unless an open's answer came meanwhile (an open begun
        // before this close, from opening); or, when a check found the
        // connection changed or deleted elsewhere meanwhile, that (notFresh).
        // (Read again: the close was awaited, the phase may have moved.)
        const now = this.view.phase as ConnPhase;
        const found = this.foundDuringClose;
        this.foundDuringClose = null;
        const phase: ConnPhase = found ? (found.kind === 'gone' ? { kind: 'gone' } : { kind: 'changed', now: found.connection }) : now.kind === 'closing' ? was : now;
        if (outcome === 'unknown') {
          // Sent, or passed on by the door (or perhaps), without an answer: what came of it is read (closeAnswered).
          this.closeUnanswered = true;
          const held = err instanceof ApiError && err.code === DOOR_HOLD;
          this.closeUnknownSaid = { closeAsked: held ? 'held' : 'no_answer', closeError: held ? err : null };
          this.set({ phase, ...this.closeUnknownSaid });
        } else if (this.closeUnanswered) {
          // After a close whose outcome is not known, this one settles nothing.
          this.set({ phase, ...this.closeUnknownSaid });
        } else {
          this.set({ phase, closeAsked: outcome, closeError: outcome === 'refused' ? err : null });
        }
        return 'kept';
      }
      // Not open any more, or deleted (done); or the sign-in ended (the page ends).
      result = outcome === 'gone' ? 'done' : 'let_go';
    }
    this.closing = false;
    this.closeUnderWay = false;
    // Known done: the connection goes; what a check found meanwhile is said by the list of saved connections.
    this.foundDuringClose = null;
    this.closeUnanswered = false;
    // An open's answer that comes after this close is dropped.
    this.round++;
    // Answered done, or not open or deleted: known not open on the program. (The sign-in ended: the page ends.)
    if (result === 'done') this.closedKnown();
    this.set({ phase: { kind: 'idle' }, closeAsked: null, closeError: null });
    return result;
  }

  /** The connection is known not open on the program (head of this file): a console this page may have made without knowing it ended with it. */
  private closedKnown(): void {
    this.statements.forgetUnseen();
  }

  /** The question about an unanswered close under way, shared by all who ask meanwhile. */
  private closeQuestion: Promise<CloseFound> | null = null;

  /**
   * After a close the person asked for got no answer, when answers come again
   * and at each regular check until it is known: the program is asked whether
   * the connection is still open, by a read that answers only on an open
   * connection and never signs in (open_only, internal/core/httpapi/routes.go,
   * readCall). Not open (or deleted): the close went through, the connection
   * goes here, and its documents with it (onClosed), without a second close.
   * Answered with success, or refused as busy (busyWhileOpen): the program
   * has it open, and the page says so,
   * unless a close was sent after the question was asked (closesSent): that
   * close may have closed it since, so the answer decides nothing. While a
   * close is under way nothing is asked, and an answer that comes then
   * decides nothing, not open as little as open: that close's own answer
   * decides, or the next question after it. Any other answer, or none,
   * decides nothing: asked again at the next check. One question at a time:
   * whoever asks while one is on its way gets that one's finding (CloseFound;
   * closeSettled waits for it).
   */
  closeAnswered(): Promise<CloseFound> {
    // While a close is under way nothing is asked: that close's own answer decides, or the next question after it.
    if (!this.closeUnanswered || this.closeUnderWay || this.disposed) return Promise.resolve('none');
    this.closeQuestion ??= this.askAboutClose().finally(() => {
      this.closeQuestion = null;
    });
    return this.closeQuestion;
  }

  private async askAboutClose(): Promise<CloseFound> {
    const mine = this.round;
    const sentBefore = this.closesSent;
    try {
      // Never waits on the page (lib/reach.ts, immediate): a request of the
      // person may wait on this question (closeSettled), and must never be
      // held through a time without answers and sent later by itself. Not sent
      // or without an answer, it decides nothing, at once; a miss still turns
      // the page's notice on (Client.onMiss).
      await this.client.post(connectionPath(this.id, '/kinds'), { path: [], open_only: true }, immediate());
    } catch (err) {
      // An answer that comes while a close is under way decides nothing, not open as little as open.
      if (!this.closeUnanswered || mine !== this.round || this.closeUnderWay) return 'none';
      if (err instanceof ApiError && notOpenOrDeleted(err)) {
        this.closeUnanswered = false;
        this.round++;
        this.closedKnown();
        this.set({ phase: { kind: 'idle' }, closeAsked: null, closeError: null });
        for (const l of [...this.closedListeners]) l();
        return 'gone';
      }
      // Anything else (no answer, the door holding it, too many requests, a failure) decides nothing.
      if (!busyWhileOpen(err)) return 'none';
      // Refused as busy: the connection was open on the program when it answered (busyWhileOpen), as with success.
    }
    if (!this.closeUnanswered || mine !== this.round) return 'none';
    // Asked before a later close was sent (also one still under way: it was counted when it began): open then says nothing of now.
    if (this.closesSent !== sentBefore) return 'none';
    this.closeUnanswered = false;
    this.set({ closeAsked: 'still_open', closeError: null });
    return 'open';
  }

  /** The note of a close that did not close is dismissed; what is read when an answer comes is still read. */
  dismissCloseNote(): void {
    if (this.view.closeAsked !== null) this.set({ closeAsked: null, closeError: null });
  }

  /** Told when a close the person asked for that got no answer is found done (closeAnswered). */
  onClosed = (listener: () => void): (() => void) => {
    this.closedListeners.add(listener);
    return () => this.closedListeners.delete(listener);
  };

  /**
   * The page leaves (sign-out, the sign-in ended): no question of its own is
   * sent any more and nothing changes (head of this file); the reads that
   * wait for a statement are given up.
   */
  dispose(): void {
    this.disposed = true;
    this.round++;
    this.stopChecks();
    this.statements.dispose();
    this.listeners.clear();
  }

  private startChecks(): void {
    if (this.timer !== null || !this.timers) return;
    const t = this.timers;
    this.timer = t.setInterval(() => {
      if (!t.visible()) return;
      const k = this.view.phase.kind;
      if (k === 'open' || k === 'closed') void this.check().catch(() => undefined);
      // A close the person asked for that got no answer is asked about again here too, in every phase.
      void this.closeAnswered();
    }, CHECK_MS);
  }

  private stopChecks(): void {
    if (this.timer === null || !this.timers) return;
    this.timers.clearInterval(this.timer);
    this.timer = null;
  }
}

/** The browser's timers for the regular check. */
export function browserConnTimers(): ConnTimers {
  return {
    setInterval: (fn, ms) => window.setInterval(fn, ms),
    clearInterval: (h) => window.clearInterval(h as number),
    visible: () => document.visibilityState === 'visible',
  };
}
