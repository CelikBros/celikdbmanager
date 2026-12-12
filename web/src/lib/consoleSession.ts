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

import { ApiError, connectionPath, consolePath, type Client } from './api.ts';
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
 * "stopped" in place of a run's answer).
 */
export type ConsoleNote = 'cancelled' | 'closed' | 'closed_tx' | 'refused' | 'refused_confirmed' | 'stopped_before' | null;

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
  /** The size of a script refused before sending because it is too large; null otherwise. */
  tooLarge: number | null;
  stopping: boolean;
  /**
   * A confirmed run ended without an answer of its statements (stopped before
   * anything ran, or refused with an error): what the person confirmed is
   * spent, and the next Run is asked about again. The screen says so.
   */
  confirmSpent: boolean;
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
  tooLarge: null,
  stopping: false,
  confirmSpent: false,
};

function samePath(a: string[] | null, b: string[]): boolean {
  return a !== null && a.length === b.length && a.every((x, i) => x === b[i]);
}

export type ConsoleClient = Pick<Client, 'post' | 'get' | 'del'>;

export class ConsoleSession {
  private readonly client: ConsoleClient;
  private readonly connId: string;
  private readonly now: () => number;
  private readonly finished: (answer: RunAnswer) => void;
  private readonly runningNow: (running: boolean) => void;
  private view: ConsoleView = EMPTY_CONSOLE;
  private id: string | null = null;
  private abort: AbortController | null = null;
  private readonly listeners = new Set<() => void>();

  /**
   * onRunning: told each time a run of this console begins (true) and ends
   * (false), whatever ends it, the console's close included; the connection's
   * reads wait for it (lib/statementWait.ts).
   */
  constructor(client: ConsoleClient, connId: string, options: { now?: () => number; onFinished?: (answer: RunAnswer) => void; onRunning?: (running: boolean) => void } = {}) {
    this.client = client;
    this.connId = connId;
    this.now = options.now ?? Date.now;
    this.finished = options.onFinished ?? (() => undefined);
    this.runningNow = options.onRunning ?? (() => undefined);
  }

  get state(): ConsoleView {
    return this.view;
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
   * with it, and the screen says what happened.
   */
  private lost(): boolean {
    const hadTx = this.view.inTransaction;
    const hadWindow = this.view.confirm !== null;
    this.id = null;
    this.set({
      scope: null,
      inTransaction: false,
      confirm: null,
      confirmBusy: false,
      note: hadTx ? 'closed_tx' : hadWindow ? 'closed' : this.view.note,
    });
    return hadTx;
  }

  private async ensure(scope: string[]): Promise<string> {
    const current = this.id;
    if (current && samePath(this.view.scope, scope)) return current;
    if (current) {
      this.id = null;
      try {
        await this.client.del(consolePath(this.connId, current));
      } catch {
        // Already closed.
      }
    }
    const made = await this.client.post<{ console: string }>(connectionPath(this.connId, '/consoles'), { path: scope });
    this.id = made.console;
    this.set({ scope });
    return made.console;
  }

  private async go(script: string, scope: string[], token: string): Promise<void> {
    const controller = new AbortController();
    this.abort = controller;
    try {
      const id = await this.ensure(scope);
      const out = await runScript(this.client, this.connId, id, script, token, controller.signal);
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
      if (err instanceof DOMException && err.name === 'AbortError') return;
      if (err instanceof ApiError && err.status === 404 && err.code === 'not_found' && this.id !== null) {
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

  /** Runs the script in the text area, in scope. */
  run(scope: string[]): void {
    if (this.view.running || this.view.confirm) return;
    const script = this.view.script;
    if (script.trim() === '') return;
    const bytes = runRequestBytes(script);
    if (bytes > MAX_REQUEST_BYTES) {
      this.set({ error: null, note: null, answer: null, tooLarge: bytes });
      return;
    }
    this.set({ running: true, startedAt: this.now(), error: null, note: null, tooLarge: null, confirm: null, answer: null, stopping: false, confirmSpent: false });
    void this.go(script, scope, '');
  }

  /** The person confirmed in the window: the script the window was built from runs, with its token. */
  confirmRun(): void {
    const c = this.view.confirm;
    if (!c) return; // no window, nothing to confirm
    const scope = this.view.scope;
    if (scope === null || this.id === null) {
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
    this.set({ confirm: null, running: true, startedAt: this.now(), error: null, note: null, confirmSpent: false });
    void this.go(c.script, scope, c.token);
  }

  /**
   * The connection was closed or changed elsewhere: its consoles went with
   * it. An open window closes, and the screen says what was lost; the next
   * run opens a new console, after the workspace has opened the connection
   * again.
   */
  connectionClosed(): void {
    this.abort?.abort();
    this.lost();
    if (this.view.running) this.set({ running: false, startedAt: null, stopping: false });
  }

  cancelConfirm(): void {
    this.set({ confirm: null, note: 'cancelled' });
  }

  async stop(): Promise<void> {
    const id = this.id;
    if (!id || !this.view.running) return;
    this.set({ stopping: true });
    try {
      await this.client.post(consolePath(this.connId, id, '/stop'));
    } catch (err) {
      this.set({ stopping: false, error: err });
    }
  }

  /** Reads the console's state while nothing runs; reading extends nothing. */
  async poll(): Promise<void> {
    const id = this.id;
    if (!id || this.view.running) return;
    try {
      const s = await this.client.get<ConsoleStatus>(consolePath(this.connId, id));
      if (this.id === id) this.set({ inTransaction: s.in_transaction });
    } catch (err) {
      if (err instanceof ApiError && err.status === 404 && this.id === id) this.lost();
    }
  }

  /**
   * Leaving the workspace ends a run that is still waiting and closes the
   * console, so that none is left open behind a closed view (the program
   * allows only a few per connection and per sign-in).
   */
  close(): void {
    this.abort?.abort();
    const id = this.id;
    this.id = null;
    // Nothing of this console runs any more: what waits for it may go.
    if (this.view.running) {
      this.view = { ...this.view, running: false, startedAt: null, stopping: false };
      this.runningNow(false);
    }
    if (id) void this.client.del(consolePath(this.connId, id)).catch(() => undefined);
  }
}
