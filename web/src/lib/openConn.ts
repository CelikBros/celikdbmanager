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

import { ApiError, connectionPath, type Client } from './api.ts';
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
  | { kind: 'closing' };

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
  /** Counts opens: the answer of an open that a later one replaced is dropped. */
  private round = 0;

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
    this.view = { phase: { kind: 'idle' }, identity: connection };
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
    this.view = { ...this.view, ...p };
    // Closed elsewhere is read again too: the not_open answer may come before
    // the edit or the deletion that caused it can be read, or the reading
    // after it may fail; a later reading then says changed or deleted.
    if (this.view.phase.kind === 'open' || this.view.phase.kind === 'closed') this.startChecks();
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
    this.set({ phase: { kind: 'opening' } });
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
    if (this.view.phase.kind !== 'open') return Promise.resolve();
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
    const want = this.expected;
    const mine = this.round;
    const f = await readFresh(this.client, want.id, want.version);
    if (f.kind === 'same') return;
    // Not said over a later open or a close here.
    if (mine === this.round) this.notFresh(f);
    throw changedError();
  }

  /**
   * Closes the connection on the program's side and forgets it here. Closed,
   * changed or deleted elsewhere, nothing is sent: another window may use it
   * now.
   */
  async close(): Promise<void> {
    this.round++;
    const was = this.view.phase;
    if (was.kind === 'open' || was.kind === 'opening' || was.kind === 'failed') {
      this.set({ phase: { kind: 'closing' } });
      try {
        await this.client.post(connectionPath(this.id, '/close'));
      } catch {
        // Closed already, or the sign-in ended: either way the page lets it go.
      }
    }
    this.set({ phase: { kind: 'idle' } });
  }

  /** The page leaves (sign-out, the sign-in ended): no more checks, nothing sent. */
  dispose(): void {
    this.round++;
    this.stopChecks();
    this.statements.dispose();
    this.listeners.clear();
  }

  private startChecks(): void {
    if (this.timer !== null || !this.timers) return;
    const t = this.timers;
    this.timer = t.setInterval(() => {
      if (t.visible()) void this.check().catch(() => undefined);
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
