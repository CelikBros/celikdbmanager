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
// the page says the program has it open; any other answer decides nothing and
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
// settles it whenever it was asked. While a close is under way,
// and after one that did not close, the connection's open documents stay
// mounted as they were (the closing phase keeps what it came from); only a
// close known done takes them away. Its consoles are forgotten here (no close
// of their own) only when the connection's close is known done (askClose
// answers 'done').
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

import { ApiError, connectionPath, DOOR_HOLD, NOT_SENT, type Client } from './api.ts';
import { closeOutcome, type CloseAsked } from './consoleSession.ts';
import { changedError, guardedClient, readFresh, type Fresh } from './guard.ts';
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
    this.set({ phase: f.kind === 'gone' ? { kind: 'gone' } : { kind: 'changed', now: f.connection } });
  }

  /** Opens the connection the page expects (or the given record of it). */
  async open(want: Connection = this.expected): Promise<void> {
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
    if (this.closeUnanswered) return this.closeAnswered();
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
    // Not said over a later open or a close here.
    if (mine === this.round) this.notFresh(f);
    throw changedError();
  }

  /**
   * A close the page makes by itself (best-effort, never said): closes the
   * connection on the program's side and forgets it here. Closed, changed or
   * deleted elsewhere, nothing is sent: another window may use it now.
   */
  async close(): Promise<void> {
    this.round++;
    this.closeUnanswered = false;
    const was = this.view.phase;
    if (was.kind === 'open' || was.kind === 'opening' || was.kind === 'failed') {
      this.set({ phase: { kind: 'closing', was } });
      try {
        await this.client.post(connectionPath(this.id, '/close'));
      } catch {
        // Closed already, or the sign-in ended: either way the page lets it go.
      }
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
    if (this.closing || this.view.phase.kind === 'closing') return 'kept';
    if (!this.sendsClose()) {
      await this.close();
      return 'let_go';
    }
    const was = this.view.phase;
    this.closing = true;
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
        // As it was, unless an open's answer came meanwhile.
        // (Read again: the close was awaited, the phase may have moved.)
        const now = this.view.phase as ConnPhase;
        const phase = now.kind === 'closing' ? was : now;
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
    this.closeUnanswered = false;
    // An open's answer that comes after this close is dropped.
    this.round++;
    this.set({ phase: { kind: 'idle' }, closeAsked: null, closeError: null });
    return result;
  }

  /** A reading of what came of an unanswered close is under way. */
  private closeReading = false;

  /**
   * After a close the person asked for got no answer, when answers come again
   * and at each regular check until it is known: the program is asked whether
   * the connection is still open, by a read that answers only on an open
   * connection and never signs in (open_only, internal/core/httpapi/routes.go,
   * readCall). Not open (or deleted): the close went through, the connection
   * goes here, and its documents with it (onClosed), without a second close.
   * Answered with success: the program has it open, and the page says so,
   * unless a close was sent after the question was asked (closesSent): that
   * close may have closed it since, so the answer decides nothing. While a
   * close is under way nothing is asked, and an answer that comes then
   * decides nothing, not open as little as open: that close's own answer
   * decides, or the next question after it. Any other answer, or none,
   * decides nothing: asked again at the next check.
   */
  async closeAnswered(): Promise<void> {
    // While a close is under way nothing is asked: that close's own answer decides, or the next question after it.
    if (!this.closeUnanswered || this.closeReading || this.closing || this.disposed) return;
    const mine = this.round;
    const sentBefore = this.closesSent;
    this.closeReading = true;
    try {
      await this.client.post(connectionPath(this.id, '/kinds'), { path: [], open_only: true });
    } catch (err) {
      // An answer that comes while a close is under way decides nothing, not open as little as open.
      if (!this.closeUnanswered || mine !== this.round || this.closing) return;
      if (err instanceof ApiError && notOpenOrDeleted(err)) {
        this.closeUnanswered = false;
        this.round++;
        this.set({ phase: { kind: 'idle' }, closeAsked: null, closeError: null });
        for (const l of [...this.closedListeners]) l();
      }
      // Anything else (no answer, the door holding it, too many requests, a failure) decides nothing.
      return;
    } finally {
      this.closeReading = false;
    }
    if (!this.closeUnanswered || mine !== this.round) return;
    // Asked before a later close was sent (also one still under way: it was counted when it began): open then says nothing of now.
    if (this.closesSent !== sentBefore) return;
    this.closeUnanswered = false;
    this.set({ closeAsked: 'still_open', closeError: null });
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
