// The SQL console of an open connection, without the screen: the script being
// written, the run, the confirmation window's content, Stop, and the
// console's state on the program's side. The workspace holds one, so that a
// script keeps running, and an open transaction stays visible, while the
// person looks at another view (screens/useConsole.ts gives it to React).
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

import { ApiError, connectionPath, consolePath, type Client } from './api.ts';
import { hasMarked } from './marks.ts';
import { runScript } from './run.ts';
import type { ConsoleStatus, RunAnswer, Statement } from './wire.ts';

export type ConsoleNote = 'cancelled' | 'closed_tx' | null;

export interface Confirmation {
  /** The script the token was given for: what the window shows and what Confirm sends. */
  script: string;
  statements: Statement[];
  token: string;
  /** The script holds characters shown as marks (lib/marks.ts). */
  marked: boolean;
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
  stopping: boolean;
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
  stopping: false,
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
  private view: ConsoleView = EMPTY_CONSOLE;
  private id: string | null = null;
  private abort: AbortController | null = null;
  private readonly listeners = new Set<() => void>();

  constructor(client: ConsoleClient, connId: string, options: { now?: () => number; onFinished?: (answer: RunAnswer) => void } = {}) {
    this.client = client;
    this.connId = connId;
    this.now = options.now ?? Date.now;
    this.finished = options.onFinished ?? (() => undefined);
  }

  get state(): ConsoleView {
    return this.view;
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  };

  private set(p: Partial<ConsoleView>): void {
    this.view = { ...this.view, ...p };
    for (const l of this.listeners) l();
  }

  /** The text area changed. */
  edit(script: string): void {
    this.set({ script });
  }

  /** The console was found closed on the program's side. */
  private lost(): boolean {
    const hadTx = this.view.inTransaction;
    this.id = null;
    this.set({ scope: null, inTransaction: false, note: hadTx ? 'closed_tx' : this.view.note });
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

  private async go(script: string, scope: string[], token: string, retried = false): Promise<void> {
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
          confirm: { script: out.script, statements: out.statements, token: out.token, marked: hasMarked(out.script) },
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
        // began, so nothing of the script ran. Run it again in a new console
        // only if no transaction was lost with the old one: otherwise its
        // statements would run outside the transaction the person meant
        // them for. A confirmation token belongs to the old console; the new
        // one asks again.
        const hadTx = this.lost();
        if (!hadTx && !retried) return this.go(script, scope, '', true);
        this.fail(null);
        return;
      }
      this.fail(err);
    }
  }

  private fail(err: unknown): void {
    this.set({ running: false, startedAt: null, stopping: false, error: err, confirm: null, confirmBusy: false });
  }

  /** Runs the script in the text area, in scope. */
  run(scope: string[]): void {
    if (this.view.running || this.view.confirm) return;
    const script = this.view.script;
    if (script.trim() === '') return;
    this.set({ running: true, startedAt: this.now(), error: null, note: null, confirm: null, answer: null, stopping: false });
    void this.go(script, scope, '');
  }

  /** The person confirmed in the window: the script the window was built from runs, with its token. */
  confirmRun(): void {
    const c = this.view.confirm;
    const scope = this.view.scope;
    if (!c || scope === null || this.view.running) return;
    this.set({ confirm: null, running: true, startedAt: this.now(), error: null });
    void this.go(c.script, scope, c.token);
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
    if (id) void this.client.del(consolePath(this.connId, id)).catch(() => undefined);
  }
}
